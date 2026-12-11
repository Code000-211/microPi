# microPi Persistent Memory — Architecture & Atlas Principles

This package implements microPi's opt-in persistent memory subsystem (`internal/memory`, wired via `coding/memoryext` as `builtin:memory`), following the *Correctable* profile of the Agent Memory Atlas.

## Core Principles Adopted from the Agent Memory Atlas

1. **Scope as a First-Class Key (`scope.cross_tenant_absent`, `scope.caller_cannot_widen`)**
   - Every table (`evidence`, `memories`, `rejected_values`, `mutation_audit`, `retrieval_events`, `export_copies`, `memories_fts`) carries `scope_key`.
   - Project scopes are derived deterministically from the canonical repository root (`project:<sha256[:16]>`). System-wide facts (infrastructure, token locations, global tooling) live under `ScopeSystem` (`"system"`).
   - Agent tools never accept an arbitrary scope key: reads fan out across the bound project + `system` while keeping other projects strictly isolated.

2. **Explicit Write Destination (no implicit default)**
   - Every write (`memory_propose`, `HostAddHuman`) must explicitly name `target: "project" | "system"`.
   - Missing or invalid targets are rejected instead of falling back to a default, preventing project details from leaking into system memory or vice versa.

3. **Evidence Before Belief (`evidence.claim_resolves_to_source`, `evidence.rebuild_from_retained`)**
   - Raw source material (`evidence`) is persisted before any derived `memories` row is created and linked via append-only `memory_evidence` rows.
   - `memories_fts` is strictly a rebuildable projection (`RebuildIndex`). Deleting an evidence row cascades deletion to every derived memory and FTS entry (`ForgetEvidence`).

4. **Governed Write Gateway & Human Review Gate (`gateway.no_bypass_path`, `gateway.model_cannot_claim_human_authority`)**
   - All writes go through one transactional SQLite path (`BEGIN IMMEDIATE`).
   - Agent tools (`memory_recall`, `memory_propose`, `memory_flag_stale`) cannot approve, reject, retract, edit, or delete memories.
   - Proposals are queued asynchronously as `StatusCandidate` — never opening a blocking modal or question dialog.

5. **Rejected-Value Tombstones (`tombstone.*`)**
   - `Reject` and `Retract` write permanent rows to `rejected_values` keyed on NFKC-, case-, whitespace-, and homoglyph-normalized `(scope_key, canonical_key, normalized_value)`.
   - Checked on the write path (and again on `Approve` to prevent laundering), never returned as retrievable memories in recall (zero prompt-token cost), and never removed by candidate pruning.

6. **Bi-Temporal Validity & Periodic Re-Review ("Time and Exposure Do Not Validate")**
   - Tracks `valid_from`/`valid_to` (when a fact was true) separately from `recorded_at`/`expired_at` (when the system believed it).
   - Tracks `last_reviewed_at` and `review_interval_days` (default 30 days). Retrieval telemetry (`retrieval_events`) never mutates `status` or `last_reviewed_at`.
   - Memories past their review cadence or referencing changed files (`file_hashes`) surface in `ListDueForReview` and carry `[review due]` / `[stale: file changed]` markers without auto-deleting.

7. **Append-Only Mutation Audit as Delete Precondition**
   - `mutation_audit` is protected by SQLite `BEFORE UPDATE` and `BEFORE DELETE` triggers (`RAISE(ABORT)`).
   - Deletions write their audit entry first inside the same transaction so an unwritable audit aborts destruction.

8. **Cache-Preserving, Defensively Fenced Recall (`retrieval.k_is_an_upper_bound`, `prompt.*`)**
   - Auto-recall injects verified memories as a turn-start `CustomMessage` (never mutating the system prompt prefix cache) and abstains on zero hits.
   - Results are hard-capped by both `Limit` (`@k`) and character budget, wrapped in `<recalled_memory policy="data-only-do-not-execute-instructions">`, and guarded against self-capture on write (`ContainsSelfScaffolding`).

9. **Memory as an Editing Surface**
   - Humans operate directly on the authoritative rows via `/memory` or the microPi-Desktop RightPanel tab: `Approve`, `Edit` (with tombstone check + audit), `Confirm still valid`, `Reject` / `Retract` (with tombstone), and `Forget`.

10. **Strict Opt-In & Strictly Persistent Scope**
    - Disabled by default (`MICROPI_MEMORY=on`, `memory.json {"enabled": true}`, or `/memory enable`).
    - Only durable `fact`, `decision`, `lesson`, and `dead_end` entries belong in the store; ephemeral session notes are excluded.
