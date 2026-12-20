package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Propose submits a persistent memory candidate on behalf of the agent.
// Every agent write enters as StatusCandidate and requires human approval before recall.
func (h *ScopedHandle) Propose(ctx context.Context, in ProposalInput) (ProposalResult, error) {
	return h.writeMemory(ctx, ActorAgent, in, StatusCandidate)
}

// AddHuman records a human-authored persistent memory directly as StatusVerified.
// Tombstone checks still apply so a previously rejected value cannot sneak back without lifting the tombstone.
func (h *ScopedHandle) AddHuman(ctx context.Context, in ProposalInput) (ProposalResult, error) {
	return h.writeMemory(ctx, ActorHuman, in, StatusVerified)
}

func (h *ScopedHandle) writeMemory(ctx context.Context, actor Actor, in ProposalInput, initialStatus Status) (ProposalResult, error) {
	if !in.Kind.Valid() {
		return ProposalResult{}, fmt.Errorf("%w: unsupported kind %q", ErrInvalidInput, in.Kind)
	}
	if !in.SourceKind.Valid() {
		return ProposalResult{}, fmt.Errorf("%w: unsupported source_kind %q", ErrInvalidInput, in.SourceKind)
	}
	in.Subject = strings.TrimSpace(in.Subject)
	in.Predicate = strings.TrimSpace(in.Predicate)
	in.Value = strings.TrimSpace(in.Value)
	in.EvidenceBody = strings.TrimSpace(in.EvidenceBody)
	if in.Subject == "" || in.Predicate == "" || in.Value == "" || in.EvidenceBody == "" {
		return ProposalResult{}, fmt.Errorf("%w: subject, predicate, value, and evidence_body are required", ErrInvalidInput)
	}
	if ContainsSelfScaffolding(in.Subject) || ContainsSelfScaffolding(in.Predicate) ||
		ContainsSelfScaffolding(in.Value) || ContainsSelfScaffolding(in.EvidenceBody) {
		return ProposalResult{}, ErrSelfCapture
	}
	for _, p := range in.FilePaths {
		if ContainsSelfScaffolding(p) {
			return ProposalResult{}, ErrSelfCapture
		}
	}
	for k := range in.FileHashes {
		if ContainsSelfScaffolding(k) {
			return ProposalResult{}, ErrSelfCapture
		}
	}
	if initialStatus == StatusVerified && actor != ActorHuman {
		return ProposalResult{}, ErrUnauthorizedActor
	}

	now := h.store.now()
	validFrom := in.ValidFrom.UTC()
	if validFrom.IsZero() {
		validFrom = now
	}
	canonicalKey := CanonicalKey(in.Subject, in.Predicate)
	normalizedVal := NormalizeText(in.Value)

	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return ProposalResult{}, err
	}

	// 1. Tombstone check before writing any claim (blocks re-assertion and laundering).
	blocked, err := isTombstonedConn(ctx, conn, h.scopeKey, canonicalKey, normalizedVal, now)
	if err != nil {
		rollbackConn(conn)
		return ProposalResult{}, err
	}
	if blocked {
		rollbackConn(conn)
		return ProposalResult{}, ErrTombstoned
	}

	// 2. Persist raw evidence first (Evidence before belief).
	evID := "ev_" + uuid.NewString()[:12]
	pathsJSON, _ := json.Marshal(in.FilePaths)
	if in.FilePaths == nil {
		pathsJSON = []byte("[]")
	}
	hashesJSON, _ := json.Marshal(in.FileHashes)
	if in.FileHashes == nil {
		hashesJSON = []byte("{}")
	}
	ev := Evidence{
		ID:         evID,
		ScopeKey:   h.scopeKey,
		SourceKind: in.SourceKind,
		Body:       in.EvidenceBody,
		SessionID:  in.SessionID,
		EntryID:    in.EntryID,
		FilePaths:  in.FilePaths,
		FileHashes: in.FileHashes,
		CreatedAt:  now,
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO evidence(id, scope_key, source_kind, body, session_id, entry_id, file_paths_json, file_hashes_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.ScopeKey, string(ev.SourceKind), ev.Body, ev.SessionID, ev.EntryID,
		string(pathsJSON), string(hashesJSON), formatTime(ev.CreatedAt),
	); err != nil {
		rollbackConn(conn)
		return ProposalResult{}, fmt.Errorf("memory: insert evidence: %w", err)
	}

	// 3. Find any existing verified conflicts for the same canonical key in this scope.
	conflictIDs, err := findActiveConflictsConn(ctx, conn, h.scopeKey, canonicalKey)
	if err != nil {
		rollbackConn(conn)
		return ProposalResult{}, err
	}

	// 4. Create the derived memory claim.
	memID := "mem_" + uuid.NewString()[:12]
	reviewDays := in.ReviewIntervalDays
	if reviewDays <= 0 {
		reviewDays = DefaultReviewIntervalDays
	}
	var approvedBy Actor
	var approvedAt *time.Time
	var lastReviewedAt *time.Time
	var approvedAtSQL any
	var lastReviewedAtSQL any
	if initialStatus == StatusVerified {
		approvedBy = ActorHuman
		approvedAt = &now
		lastReviewedAt = &now
		approvedAtSQL = formatTime(now)
		lastReviewedAtSQL = formatTime(now)
	}
	mem := Memory{
		ID:                 memID,
		ScopeKey:           h.scopeKey,
		Kind:               in.Kind,
		Subject:            in.Subject,
		Predicate:          in.Predicate,
		Value:              in.Value,
		CanonicalKey:       canonicalKey,
		Status:             initialStatus,
		ValidFrom:          validFrom,
		RecordedAt:         now,
		CreatedBy:          actor,
		ApprovedBy:         approvedBy,
		ApprovedAt:         approvedAt,
		LastReviewedAt:     lastReviewedAt,
		ReviewIntervalDays: reviewDays,
		SupersedesID:       in.SupersedesID,
		EvidenceIDs:        []string{ev.ID},
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO memories(
			id, scope_key, kind, subject, predicate, value, canonical_key, status,
			valid_from, recorded_at, created_by, approved_by, approved_at,
			last_reviewed_at, review_interval_days, supersedes_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		mem.ID, mem.ScopeKey, string(mem.Kind), mem.Subject, mem.Predicate, mem.Value,
		mem.CanonicalKey, string(mem.Status), formatTime(mem.ValidFrom), formatTime(mem.RecordedAt),
		string(mem.CreatedBy), string(mem.ApprovedBy), approvedAtSQL,
		lastReviewedAtSQL, mem.ReviewIntervalDays, mem.SupersedesID,
	); err != nil {
		rollbackConn(conn)
		return ProposalResult{}, fmt.Errorf("memory: insert memory: %w", err)
	}

	// 5. Append-only provenance link.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO memory_evidence(memory_id, evidence_id, linked_at) VALUES (?, ?, ?)`,
		mem.ID, ev.ID, formatTime(now),
	); err != nil {
		rollbackConn(conn)
		return ProposalResult{}, fmt.Errorf("memory: link evidence: %w", err)
	}

	// 6. If human-verified and superseding an earlier memory, retire the predecessor atomically.
	if initialStatus == StatusVerified {
		if in.SupersedesID != "" {
			if err := supersedeConn(ctx, conn, h.scopeKey, in.SupersedesID, mem.ID, actor, now); err != nil {
				rollbackConn(conn)
				return ProposalResult{}, err
			}
		}
		if err := indexMemoryConn(ctx, conn, mem, ev.Body); err != nil {
			rollbackConn(conn)
			return ProposalResult{}, err
		}
	}

	action := "propose"
	if initialStatus == StatusVerified {
		action = "add_human"
	}
	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, action, h.scopeKey, mem.ID, "", string(afterJSON), ""); err != nil {
		rollbackConn(conn)
		return ProposalResult{}, err
	}

	if err := commitConn(ctx, conn); err != nil {
		return ProposalResult{}, err
	}
	return ProposalResult{Memory: mem, Evidence: ev, ConflictIDs: conflictIDs}, nil
}

// Approve transitions a candidate memory to StatusVerified. Only ActorHuman is permitted.
func (h *ScopedHandle) Approve(ctx context.Context, actor Actor, memoryID, supersedesID string) (Memory, error) {
	if actor != ActorHuman {
		return Memory{}, ErrUnauthorizedActor
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return Memory{}, err
	}

	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if mem.Status != StatusCandidate {
		rollbackConn(conn)
		return Memory{}, fmt.Errorf("%w: only candidate memories can be approved (got %s)", ErrInvalidInput, mem.Status)
	}
	beforeJSON, _ := json.Marshal(mem)

	// Re-check tombstones at approval time so a pre-existing candidate cannot launder a rejected value.
	blocked, err := isTombstonedConn(ctx, conn, h.scopeKey, mem.CanonicalKey, NormalizeText(mem.Value), now)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if blocked {
		rollbackConn(conn)
		return Memory{}, ErrTombstoned
	}

	if supersedesID == "" {
		supersedesID = mem.SupersedesID
	}
	if supersedesID == mem.ID {
		rollbackConn(conn)
		return Memory{}, fmt.Errorf("%w: memory cannot supersede itself", ErrInvalidInput)
	}
	if supersedesID != "" {
		if err := supersedeConn(ctx, conn, h.scopeKey, supersedesID, mem.ID, actor, now); err != nil {
			rollbackConn(conn)
			return Memory{}, err
		}
	}

	if _, err := conn.ExecContext(ctx, `
		UPDATE memories
		SET status = ?, approved_by = ?, approved_at = ?, last_reviewed_at = ?, supersedes_id = ?, stale_reason = ''
		WHERE id = ? AND scope_key = ?`,
		string(StatusVerified), string(ActorHuman), formatTime(now), formatTime(now), supersedesID, mem.ID, h.scopeKey,
	); err != nil {
		rollbackConn(conn)
		return Memory{}, fmt.Errorf("memory: approve: %w", err)
	}

	mem.Status = StatusVerified
	mem.ApprovedBy = ActorHuman
	mem.ApprovedAt = &now
	mem.LastReviewedAt = &now
	mem.SupersedesID = supersedesID
	mem.StaleReason = ""

	evBody, err := concatEvidenceBodiesConn(ctx, conn, mem.ID)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if err := indexMemoryConn(ctx, conn, mem, evBody); err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}

	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, "approve", h.scopeKey, mem.ID, string(beforeJSON), string(afterJSON), ""); err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}

	if err := commitConn(ctx, conn); err != nil {
		return Memory{}, err
	}
	return mem, nil
}

// Reject marks a memory as StatusRejected and writes a permanent rejected-value tombstone.
// Only ActorHuman is permitted.
func (h *ScopedHandle) Reject(ctx context.Context, actor Actor, memoryID, reason string) error {
	if actor != ActorHuman {
		return ErrUnauthorizedActor
	}
	return h.rejectOrRetract(ctx, actor, memoryID, StatusRejected, "reject", reason)
}

// Retract withdraws an active memory without requiring a replacement value, writing a
// permanent rejected-value tombstone and refreshing exported copies. Only ActorHuman is permitted.
func (h *ScopedHandle) Retract(ctx context.Context, actor Actor, memoryID, reason string) error {
	if actor != ActorHuman {
		return ErrUnauthorizedActor
	}
	return h.rejectOrRetract(ctx, actor, memoryID, StatusRetracted, "retract", reason)
}

func (h *ScopedHandle) rejectOrRetract(ctx context.Context, actor Actor, memoryID string, newStatus Status, action, reason string) error {
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}

	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return err
	}
	beforeJSON, _ := json.Marshal(mem)

	var validToSQL any
	if newStatus == StatusRetracted {
		validToSQL = formatTime(now)
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE memories
		SET status = ?, expired_at = ?, valid_to = COALESCE(?, valid_to)
		WHERE id = ? AND scope_key = ?`,
		string(newStatus), formatTime(now), validToSQL, mem.ID, h.scopeKey,
	); err != nil {
		rollbackConn(conn)
		return fmt.Errorf("memory: %s: %w", action, err)
	}

	if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, mem.ID); err != nil {
		rollbackConn(conn)
		return fmt.Errorf("memory: remove from fts: %w", err)
	}

	// Write permanent rejected-value tombstone keyed on normalized key + value.
	tombID := "tomb_" + uuid.NewString()[:12]
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO rejected_values(id, scope_key, canonical_key, normalized_value, reason, rejected_by, rejected_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL)`,
		tombID, h.scopeKey, mem.CanonicalKey, NormalizeText(mem.Value), reason, string(actor), formatTime(now),
	); err != nil {
		rollbackConn(conn)
		return fmt.Errorf("memory: insert tombstone: %w", err)
	}

	mem.Status = newStatus
	mem.ExpiredAt = &now
	if newStatus == StatusRetracted {
		mem.ValidTo = &now
	}
	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, action, h.scopeKey, mem.ID, string(beforeJSON), string(afterJSON), reason); err != nil {
		rollbackConn(conn)
		return err
	}

	if err := commitConn(ctx, conn); err != nil {
		return err
	}
	return h.syncExportedCopies(ctx)
}

// FlagStale records a staleness note on an existing memory for human review.
// Agents may flag stale memories, but cannot alter verified status or delete records.
func (h *ScopedHandle) FlagStale(ctx context.Context, actor Actor, memoryID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fmt.Errorf("%w: stale reason is required", ErrInvalidInput)
	}
	if ContainsSelfScaffolding(reason) {
		return ErrSelfCapture
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}
	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return err
	}
	beforeJSON, _ := json.Marshal(mem)

	if actor == ActorHuman {
		if _, err := conn.ExecContext(ctx,
			`UPDATE memories SET status = ?, stale_reason = ? WHERE id = ? AND scope_key = ?`,
			string(StatusStale), reason, mem.ID, h.scopeKey,
		); err != nil {
			rollbackConn(conn)
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, mem.ID); err != nil {
			rollbackConn(conn)
			return err
		}
		mem.Status = StatusStale
	} else {
		if _, err := conn.ExecContext(ctx,
			`UPDATE memories SET stale_reason = ? WHERE id = ? AND scope_key = ?`,
			reason, mem.ID, h.scopeKey,
		); err != nil {
			rollbackConn(conn)
			return err
		}
	}
	mem.StaleReason = reason
	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, "flag_stale", h.scopeKey, mem.ID, string(beforeJSON), string(afterJSON), reason); err != nil {
		rollbackConn(conn)
		return err
	}
	if err := commitConn(ctx, conn); err != nil {
		return err
	}
	if actor == ActorHuman {
		_ = h.syncExportedCopies(ctx)
	}
	return nil
}

// ForgetMemory permanently deletes a memory, its FTS entry, and any orphaned evidence,
// then refreshes registered exported copies. Audit write is a precondition for deletion.
func (h *ScopedHandle) ForgetMemory(ctx context.Context, actor Actor, memoryID, reason string) error {
	if actor != ActorHuman {
		return ErrUnauthorizedActor
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}
	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return err
	}
	beforeJSON, _ := json.Marshal(mem)

	// Audit is written BEFORE destruction so an unwritable audit aborts the delete.
	if err := appendAuditConn(ctx, conn, now, actor, "forget_memory", h.scopeKey, mem.ID, string(beforeJSON), "", reason); err != nil {
		rollbackConn(conn)
		return err
	}

	if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, mem.ID); err != nil {
		rollbackConn(conn)
		return err
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM memories WHERE id = ? AND scope_key = ?`, mem.ID, h.scopeKey); err != nil {
		rollbackConn(conn)
		return err
	}
	// Clean up evidence rows in this scope that no longer back any memory.
	if _, err := conn.ExecContext(ctx, `
		DELETE FROM evidence
		WHERE scope_key = ?
		  AND id NOT IN (SELECT evidence_id FROM memory_evidence)`, h.scopeKey); err != nil {
		rollbackConn(conn)
		return err
	}

	if err := commitConn(ctx, conn); err != nil {
		return err
	}
	return h.syncExportedCopies(ctx)
}

// ForgetEvidence deletes a raw evidence record and cascades deletion to every memory derived
// from it (plus their FTS entries and exported copies). Only ActorHuman is permitted.
func (h *ScopedHandle) ForgetEvidence(ctx context.Context, actor Actor, evidenceID, reason string) error {
	if actor != ActorHuman {
		return ErrUnauthorizedActor
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}

	var exists string
	err = conn.QueryRowContext(ctx, `SELECT id FROM evidence WHERE id = ? AND scope_key = ?`, evidenceID, h.scopeKey).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		rollbackConn(conn)
		return ErrNotFound
	}
	if err != nil {
		rollbackConn(conn)
		return err
	}

	// Collect all memories derived from this evidence record.
	rows, err := conn.QueryContext(ctx, `
		SELECT m.id FROM memories m
		JOIN memory_evidence me ON me.memory_id = m.id
		WHERE me.evidence_id = ? AND m.scope_key = ?`, evidenceID, h.scopeKey)
	if err != nil {
		rollbackConn(conn)
		return err
	}
	var derivedIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			rollbackConn(conn)
			return err
		}
		derivedIDs = append(derivedIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		rollbackConn(conn)
		return err
	}
	_ = rows.Close()

	beforePayload, _ := json.Marshal(map[string]any{"evidence_id": evidenceID, "derived_memory_ids": derivedIDs})
	if err := appendAuditConn(ctx, conn, now, actor, "forget_evidence", h.scopeKey, evidenceID, string(beforePayload), "", reason); err != nil {
		rollbackConn(conn)
		return err
	}

	for _, mid := range derivedIDs {
		if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, mid); err != nil {
			rollbackConn(conn)
			return err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM memories WHERE id = ? AND scope_key = ?`, mid, h.scopeKey); err != nil {
			rollbackConn(conn)
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM evidence WHERE id = ? AND scope_key = ?`, evidenceID, h.scopeKey); err != nil {
		rollbackConn(conn)
		return err
	}

	if err := commitConn(ctx, conn); err != nil {
		return err
	}
	return h.syncExportedCopies(ctx)
}

// PruneOldCandidates deletes unapproved candidates older than maxAge within this scope.
// Rejected-value tombstones are never touched by pruning.
func (h *ScopedHandle) PruneOldCandidates(ctx context.Context, maxAge time.Duration) (int64, error) {
	now := h.store.now()
	cutoff := formatTime(now.Add(-maxAge))
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return 0, err
	}
	res, err := conn.ExecContext(ctx, `
		DELETE FROM memories
		WHERE scope_key = ? AND status = ? AND recorded_at < ?`,
		h.scopeKey, string(StatusCandidate), cutoff,
	)
	if err != nil {
		rollbackConn(conn)
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := conn.ExecContext(ctx, `
			DELETE FROM evidence
			WHERE scope_key = ? AND id NOT IN (SELECT evidence_id FROM memory_evidence)`, h.scopeKey); err != nil {
			rollbackConn(conn)
			return 0, err
		}
		if err := appendAuditConn(ctx, conn, now, ActorSystem, "prune_candidates", h.scopeKey, "", "", fmt.Sprintf(`{"pruned":%d}`, n), ""); err != nil {
			rollbackConn(conn)
			return 0, err
		}
	}
	if err := commitConn(ctx, conn); err != nil {
		return 0, err
	}
	return n, nil
}

// RunScopedMaintenance expires verified memories whose valid_to has passed strictly within
// this handle's scope, without reading or mutating any other scope.
func (h *ScopedHandle) RunScopedMaintenance(ctx context.Context) (int, error) {
	now := h.store.now()
	nowStr := formatTime(now)
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT id FROM memories
		WHERE scope_key = ? AND status = ? AND valid_to IS NOT NULL AND valid_to <= ?`,
		h.scopeKey, string(StatusVerified), nowStr,
	)
	if err != nil {
		rollbackConn(conn)
		return 0, err
	}
	var expiredIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			rollbackConn(conn)
			return 0, err
		}
		expiredIDs = append(expiredIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		rollbackConn(conn)
		return 0, err
	}
	_ = rows.Close()

	for _, id := range expiredIDs {
		if _, err := conn.ExecContext(ctx, `
			UPDATE memories SET status = ?, expired_at = ? WHERE id = ? AND scope_key = ?`,
			string(StatusStale), nowStr, id, h.scopeKey,
		); err != nil {
			rollbackConn(conn)
			return 0, err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, id); err != nil {
			rollbackConn(conn)
			return 0, err
		}
		if err := appendAuditConn(ctx, conn, now, ActorSystem, "expire_valid_to", h.scopeKey, id, "", "", "valid_to reached"); err != nil {
			rollbackConn(conn)
			return 0, err
		}
	}
	if err := commitConn(ctx, conn); err != nil {
		return 0, err
	}
	if len(expiredIDs) > 0 {
		_ = h.syncExportedCopies(ctx)
	}
	return len(expiredIDs), nil
}

// RebuildIndex drops and rebuilds the FTS5 projection for this scope exclusively from
// currently verified memories and their retained evidence.
func (h *ScopedHandle) RebuildIndex(ctx context.Context) error {
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE scope_key = ?`, h.scopeKey); err != nil {
		rollbackConn(conn)
		return err
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT id, scope_key, kind, subject, predicate, value, canonical_key, status,
		       valid_from, valid_to, recorded_at, expired_at, created_by, approved_by,
		       approved_at, last_reviewed_at, review_interval_days, supersedes_id, stale_reason
		FROM memories
		WHERE scope_key = ? AND status = ?`,
		h.scopeKey, string(StatusVerified),
	)
	if err != nil {
		rollbackConn(conn)
		return err
	}
	var verified []Memory
	for rows.Next() {
		m, err := scanMemoryRow(rows)
		if err != nil {
			_ = rows.Close()
			rollbackConn(conn)
			return err
		}
		verified = append(verified, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		rollbackConn(conn)
		return err
	}
	_ = rows.Close()

	for _, m := range verified {
		evBody, err := concatEvidenceBodiesConn(ctx, conn, m.ID)
		if err != nil {
			rollbackConn(conn)
			return err
		}
		if err := indexMemoryConn(ctx, conn, m, evBody); err != nil {
			rollbackConn(conn)
			return err
		}
	}
	return commitConn(ctx, conn)
}

// ExportScope writes all verified memories for this scope to targetPath and registers the
// path so subsequent deletions or retractions propagate to the exported copy.
func (h *ScopedHandle) ExportScope(ctx context.Context, targetPath string) error {
	absPath, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM export_copies WHERE scope_key = ? AND target_path = ?`, h.scopeKey, absPath); err != nil {
		rollbackConn(conn)
		return err
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO export_copies(id, scope_key, target_path, exported_at) VALUES (?, ?, ?, ?)`,
		"exp_"+uuid.NewString()[:12], h.scopeKey, absPath, formatTime(now),
	); err != nil {
		rollbackConn(conn)
		return err
	}
	if err := commitConn(ctx, conn); err != nil {
		return err
	}
	return h.writeExportFile(ctx, absPath)
}

func (h *ScopedHandle) syncExportedCopies(ctx context.Context) error {
	rows, err := h.store.db.QueryContext(ctx, `SELECT target_path FROM export_copies WHERE scope_key = ?`, h.scopeKey)
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return err
		}
		paths = append(paths, p)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	var errs []error
	for _, p := range paths {
		if err := h.writeExportFile(ctx, p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *ScopedHandle) writeExportFile(ctx context.Context, absPath string) error {
	mems, err := h.List(ctx, StatusVerified)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(mems, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".memory-export-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, absPath)
}

// Get returns a single memory in this scope along with its linked evidence IDs.
func (h *ScopedHandle) Get(ctx context.Context, memoryID string) (Memory, error) {
	conn, err := h.store.db.Conn(ctx)
	if err != nil {
		return Memory{}, err
	}
	defer func() { _ = conn.Close() }()
	return getMemoryConn(ctx, conn, h.scopeKey, memoryID)
}

// GetEvidence returns a raw evidence record within this scope.
func (h *ScopedHandle) GetEvidence(ctx context.Context, evidenceID string) (Evidence, error) {
	var ev Evidence
	var sourceKind, pathsJSON, hashesJSON, createdAt string
	err := h.store.db.QueryRowContext(ctx, `
		SELECT id, scope_key, source_kind, body, session_id, entry_id, file_paths_json, file_hashes_json, created_at
		FROM evidence WHERE id = ? AND scope_key = ?`, evidenceID, h.scopeKey,
	).Scan(&ev.ID, &ev.ScopeKey, &sourceKind, &ev.Body, &ev.SessionID, &ev.EntryID, &pathsJSON, &hashesJSON, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Evidence{}, ErrNotFound
	}
	if err != nil {
		return Evidence{}, err
	}
	ev.SourceKind = SourceKind(sourceKind)
	ev.CreatedAt = parseTime(createdAt)
	_ = json.Unmarshal([]byte(pathsJSON), &ev.FilePaths)
	_ = json.Unmarshal([]byte(hashesJSON), &ev.FileHashes)
	return ev, nil
}

// List returns memories in this scope, optionally filtered by status (empty returns all).
func (h *ScopedHandle) List(ctx context.Context, status Status) ([]Memory, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if status == "" {
		rows, err = h.store.db.QueryContext(ctx, `
			SELECT id, scope_key, kind, subject, predicate, value, canonical_key, status,
			       valid_from, valid_to, recorded_at, expired_at, created_by, approved_by,
			       approved_at, last_reviewed_at, review_interval_days, supersedes_id, stale_reason
			FROM memories WHERE scope_key = ? ORDER BY recorded_at DESC`, h.scopeKey)
	} else {
		rows, err = h.store.db.QueryContext(ctx, `
			SELECT id, scope_key, kind, subject, predicate, value, canonical_key, status,
			       valid_from, valid_to, recorded_at, expired_at, created_by, approved_by,
			       approved_at, last_reviewed_at, review_interval_days, supersedes_id, stale_reason
			FROM memories WHERE scope_key = ? AND status = ? ORDER BY recorded_at DESC`, h.scopeKey, string(status))
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Memory
	for rows.Next() {
		m, err := scanMemoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// IsReviewDue reports whether a verified memory has passed its periodic review cadence
// or was explicitly flagged stale. Retrieval frequency never refreshes LastReviewedAt.
func IsReviewDue(m Memory, now time.Time) bool {
	if m.Status != StatusVerified {
		return false
	}
	if m.StaleReason != "" {
		return true
	}
	days := m.ReviewIntervalDays
	if days <= 0 {
		days = DefaultReviewIntervalDays
	}
	anchor := m.RecordedAt
	if m.LastReviewedAt != nil && !m.LastReviewedAt.IsZero() {
		anchor = *m.LastReviewedAt
	} else if m.ApprovedAt != nil && !m.ApprovedAt.IsZero() {
		anchor = *m.ApprovedAt
	}
	return !now.Before(anchor.Add(time.Duration(days) * 24 * time.Hour))
}

// ListDueForReview returns verified memories in this scope that are due for periodic human review.
func (h *ScopedHandle) ListDueForReview(ctx context.Context) ([]Memory, error) {
	verified, err := h.List(ctx, StatusVerified)
	if err != nil {
		return nil, err
	}
	now := h.store.now()
	var due []Memory
	for _, m := range verified {
		if IsReviewDue(m, now) {
			due = append(due, m)
		}
	}
	return due, nil
}

// ConfirmReviewed marks a verified memory as re-confirmed still valid by a human, resetting
// its review timer and clearing any stale flag. Only ActorHuman is permitted.
func (h *ScopedHandle) ConfirmReviewed(ctx context.Context, actor Actor, memoryID string) (Memory, error) {
	if actor != ActorHuman {
		return Memory{}, ErrUnauthorizedActor
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return Memory{}, err
	}
	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	beforeJSON, _ := json.Marshal(mem)
	if _, err := conn.ExecContext(ctx, `
		UPDATE memories SET last_reviewed_at = ?, stale_reason = '' WHERE id = ? AND scope_key = ?`,
		formatTime(now), mem.ID, h.scopeKey,
	); err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	mem.LastReviewedAt = &now
	mem.StaleReason = ""
	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, "confirm_reviewed", h.scopeKey, mem.ID, string(beforeJSON), string(afterJSON), ""); err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if err := commitConn(ctx, conn); err != nil {
		return Memory{}, err
	}
	return mem, nil
}

// Edit updates a memory's value in place as a human editing surface, checking tombstones,
// updating the FTS5 projection if verified, and recording the before/after audit entry.
func (h *ScopedHandle) Edit(ctx context.Context, actor Actor, memoryID, newValue, reason string) (Memory, error) {
	if actor != ActorHuman {
		return Memory{}, ErrUnauthorizedActor
	}
	newValue = strings.TrimSpace(newValue)
	if newValue == "" {
		return Memory{}, fmt.Errorf("%w: new value is required", ErrInvalidInput)
	}
	if ContainsSelfScaffolding(newValue) {
		return Memory{}, ErrSelfCapture
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return Memory{}, err
	}
	mem, err := getMemoryConn(ctx, conn, h.scopeKey, memoryID)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	blocked, err := isTombstonedConn(ctx, conn, h.scopeKey, mem.CanonicalKey, NormalizeText(newValue), now)
	if err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if blocked {
		rollbackConn(conn)
		return Memory{}, ErrTombstoned
	}
	beforeJSON, _ := json.Marshal(mem)
	if mem.Status == StatusVerified {
		if _, err := conn.ExecContext(ctx, `
			UPDATE memories SET value = ?, last_reviewed_at = ?, stale_reason = '' WHERE id = ? AND scope_key = ?`,
			newValue, formatTime(now), mem.ID, h.scopeKey,
		); err != nil {
			rollbackConn(conn)
			return Memory{}, err
		}
		mem.LastReviewedAt = &now
		mem.StaleReason = ""
	} else {
		if _, err := conn.ExecContext(ctx, `
			UPDATE memories SET value = ? WHERE id = ? AND scope_key = ?`,
			newValue, mem.ID, h.scopeKey,
		); err != nil {
			rollbackConn(conn)
			return Memory{}, err
		}
	}
	mem.Value = newValue
	if mem.Status == StatusVerified {
		evBody, err := concatEvidenceBodiesConn(ctx, conn, mem.ID)
		if err != nil {
			rollbackConn(conn)
			return Memory{}, err
		}
		if err := indexMemoryConn(ctx, conn, mem, evBody); err != nil {
			rollbackConn(conn)
			return Memory{}, err
		}
	}
	afterJSON, _ := json.Marshal(mem)
	if err := appendAuditConn(ctx, conn, now, actor, "edit", h.scopeKey, mem.ID, string(beforeJSON), string(afterJSON), reason); err != nil {
		rollbackConn(conn)
		return Memory{}, err
	}
	if err := commitConn(ctx, conn); err != nil {
		return Memory{}, err
	}
	if mem.Status == StatusVerified {
		if err := h.syncExportedCopies(ctx); err != nil {
			return mem, err
		}
	}
	return mem, nil
}

// AuditLog returns the append-only mutation audit entries for this scope in sequence order.
func (h *ScopedHandle) AuditLog(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := h.store.db.QueryContext(ctx, `
		SELECT seq, ts, actor, action, scope_key, target_id, before_json, after_json, reason
		FROM mutation_audit WHERE scope_key = ? ORDER BY seq ASC LIMIT ?`, h.scopeKey, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var ts, actor string
		if err := rows.Scan(&e.Seq, &ts, &actor, &e.Action, &e.ScopeKey, &e.TargetID, &e.BeforeJSON, &e.AfterJSON, &e.Reason); err != nil {
			return nil, err
		}
		e.Timestamp = parseTime(ts)
		e.Actor = Actor(actor)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Tombstones returns active rejected-value tombstones for this scope.
func (h *ScopedHandle) Tombstones(ctx context.Context) ([]RejectedValue, error) {
	rows, err := h.store.db.QueryContext(ctx, `
		SELECT id, scope_key, canonical_key, normalized_value, reason, rejected_by, rejected_at, expires_at
		FROM rejected_values WHERE scope_key = ? ORDER BY rejected_at DESC`, h.scopeKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []RejectedValue
	for rows.Next() {
		var rv RejectedValue
		var actor, rejectedAt string
		var expiresAt sql.NullString
		if err := rows.Scan(&rv.ID, &rv.ScopeKey, &rv.CanonicalKey, &rv.NormalizedValue, &rv.Reason, &actor, &rejectedAt, &expiresAt); err != nil {
			return nil, err
		}
		rv.RejectedBy = Actor(actor)
		rv.RejectedAt = parseTime(rejectedAt)
		rv.ExpiresAt = parseNullableTime(expiresAt)
		out = append(out, rv)
	}
	return out, rows.Err()
}

// LiftTombstone removes a rejected-value tombstone so a human can explicitly allow a previously
// rejected value again. Only ActorHuman is permitted and audit logging is a precondition.
func (h *ScopedHandle) LiftTombstone(ctx context.Context, actor Actor, tombstoneID, reason string) error {
	if actor != ActorHuman {
		return ErrUnauthorizedActor
	}
	now := h.store.now()
	conn, err := h.store.beginImmediate(ctx)
	if err != nil {
		return err
	}
	var rv RejectedValue
	var rejActor, rejAt string
	var expAt sql.NullString
	err = conn.QueryRowContext(ctx, `
		SELECT id, scope_key, canonical_key, normalized_value, reason, rejected_by, rejected_at, expires_at
		FROM rejected_values WHERE id = ? AND scope_key = ?`, tombstoneID, h.scopeKey,
	).Scan(&rv.ID, &rv.ScopeKey, &rv.CanonicalKey, &rv.NormalizedValue, &rv.Reason, &rejActor, &rejAt, &expAt)
	if errors.Is(err, sql.ErrNoRows) {
		rollbackConn(conn)
		return ErrNotFound
	}
	if err != nil {
		rollbackConn(conn)
		return err
	}
	rv.RejectedBy = Actor(rejActor)
	rv.RejectedAt = parseTime(rejAt)
	rv.ExpiresAt = parseNullableTime(expAt)
	beforeJSON, _ := json.Marshal(rv)

	if err := appendAuditConn(ctx, conn, now, actor, "lift_tombstone", h.scopeKey, rv.ID, string(beforeJSON), "", reason); err != nil {
		rollbackConn(conn)
		return err
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM rejected_values WHERE id = ? AND scope_key = ?`, rv.ID, h.scopeKey); err != nil {
		rollbackConn(conn)
		return err
	}
	return commitConn(ctx, conn)
}

func isTombstonedConn(ctx context.Context, conn *sql.Conn, scopeKey, canonicalKey, normalizedVal string, now time.Time) (bool, error) {
	var count int
	err := conn.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM rejected_values
		WHERE scope_key = ? AND canonical_key = ? AND normalized_value = ?
		  AND (expires_at IS NULL OR expires_at > ?)`,
		scopeKey, canonicalKey, normalizedVal, formatTime(now),
	).Scan(&count)
	return count > 0, err
}

func findActiveConflictsConn(ctx context.Context, conn *sql.Conn, scopeKey, canonicalKey string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `
		SELECT id FROM memories
		WHERE scope_key = ? AND canonical_key = ? AND status = ?`,
		scopeKey, canonicalKey, string(StatusVerified),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func supersedeConn(ctx context.Context, conn *sql.Conn, scopeKey, oldID, newID string, actor Actor, now time.Time) error {
	oldMem, err := getMemoryConn(ctx, conn, scopeKey, oldID)
	if err != nil {
		return err
	}
	beforeJSON, _ := json.Marshal(oldMem)
	nowStr := formatTime(now)
	if _, err := conn.ExecContext(ctx, `
		UPDATE memories
		SET status = ?, valid_to = COALESCE(valid_to, ?), expired_at = ?
		WHERE id = ? AND scope_key = ?`,
		string(StatusSuperseded), nowStr, nowStr, oldID, scopeKey,
	); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, oldID); err != nil {
		return err
	}
	oldMem.Status = StatusSuperseded
	if oldMem.ValidTo == nil {
		oldMem.ValidTo = &now
	}
	oldMem.ExpiredAt = &now
	afterJSON, _ := json.Marshal(oldMem)
	return appendAuditConn(ctx, conn, now, actor, "supersede", scopeKey, oldID, string(beforeJSON), string(afterJSON), "superseded by "+newID)
}

func indexMemoryConn(ctx context.Context, conn *sql.Conn, m Memory, evidenceBody string) error {
	if _, err := conn.ExecContext(ctx, `DELETE FROM memories_fts WHERE memory_id = ?`, m.ID); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, `
		INSERT INTO memories_fts(memory_id, scope_key, kind, subject, predicate, value, evidence_body)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ScopeKey, string(m.Kind), m.Subject, m.Predicate, m.Value, evidenceBody,
	)
	return err
}

func appendAuditConn(ctx context.Context, conn *sql.Conn, ts time.Time, actor Actor, action, scopeKey, targetID, beforeJSON, afterJSON, reason string) error {
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO mutation_audit(ts, actor, action, scope_key, target_id, before_json, after_json, reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		formatTime(ts), string(actor), action, scopeKey, targetID, beforeJSON, afterJSON, reason,
	); err != nil {
		return fmt.Errorf("%w: %w", ErrAuditFailed, err)
	}
	return nil
}

func getMemoryConn(ctx context.Context, conn *sql.Conn, scopeKey, memoryID string) (Memory, error) {
	row := conn.QueryRowContext(ctx, `
		SELECT id, scope_key, kind, subject, predicate, value, canonical_key, status,
		       valid_from, valid_to, recorded_at, expired_at, created_by, approved_by,
		       approved_at, last_reviewed_at, review_interval_days, supersedes_id, stale_reason
		FROM memories WHERE id = ? AND scope_key = ?`, memoryID, scopeKey)
	m, err := scanMemoryRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Memory{}, ErrNotFound
	}
	if err != nil {
		return Memory{}, err
	}
	evRows, err := conn.QueryContext(ctx, `SELECT evidence_id FROM memory_evidence WHERE memory_id = ? ORDER BY linked_at ASC`, m.ID)
	if err != nil {
		return Memory{}, err
	}
	defer func() { _ = evRows.Close() }()
	for evRows.Next() {
		var evID string
		if err := evRows.Scan(&evID); err != nil {
			return Memory{}, err
		}
		m.EvidenceIDs = append(m.EvidenceIDs, evID)
	}
	return m, evRows.Err()
}

func concatEvidenceBodiesConn(ctx context.Context, conn *sql.Conn, memoryID string) (string, error) {
	rows, err := conn.QueryContext(ctx, `
		SELECT e.body FROM evidence e
		JOIN memory_evidence me ON me.evidence_id = e.id
		WHERE me.memory_id = ?`, memoryID)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	var parts []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return "", err
		}
		parts = append(parts, body)
	}
	return strings.Join(parts, "\n"), rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanMemoryRow(row rowScanner) (Memory, error) {
	var m Memory
	var kind, status, validFrom, recordedAt, createdBy, approvedBy string
	var validTo, expiredAt, approvedAt, lastReviewedAt sql.NullString
	if err := row.Scan(
		&m.ID, &m.ScopeKey, &kind, &m.Subject, &m.Predicate, &m.Value, &m.CanonicalKey,
		&status, &validFrom, &validTo, &recordedAt, &expiredAt, &createdBy, &approvedBy,
		&approvedAt, &lastReviewedAt, &m.ReviewIntervalDays, &m.SupersedesID, &m.StaleReason,
	); err != nil {
		return Memory{}, err
	}
	m.Kind = Kind(kind)
	m.Status = Status(status)
	m.ValidFrom = parseTime(validFrom)
	m.ValidTo = parseNullableTime(validTo)
	m.RecordedAt = parseTime(recordedAt)
	m.ExpiredAt = parseNullableTime(expiredAt)
	m.CreatedBy = Actor(createdBy)
	m.ApprovedBy = Actor(approvedBy)
	m.ApprovedAt = parseNullableTime(approvedAt)
	m.LastReviewedAt = parseNullableTime(lastReviewedAt)
	return m, nil
}
