package memory

import (
	"errors"
	"time"
)

// Kind classifies a persistent project memory. Only durable knowledge belongs in the store;
// ephemeral session notes are intentionally excluded.
type Kind string

const (
	// KindFact is a durable factual statement about the repository, build, or environment.
	KindFact Kind = "fact"
	// KindDecision is an architectural or design decision with lasting effect.
	KindDecision Kind = "decision"
	// KindLesson is a verified procedural lesson describing what works in this project.
	KindLesson Kind = "lesson"
	// KindDeadEnd is a verified procedural dead-end describing an approach that failed.
	KindDeadEnd Kind = "dead_end"
)

// Valid reports whether k is one of the allowed persistent memory kinds.
func (k Kind) Valid() bool {
	switch k {
	case KindFact, KindDecision, KindLesson, KindDeadEnd:
		return true
	default:
		return false
	}
}

// Status is the discrete epistemic state of a memory record.
type Status string

const (
	// StatusCandidate is proposed (typically by an agent) and excluded from recall until approved.
	StatusCandidate Status = "candidate"
	// StatusVerified is human-approved and eligible for recall.
	StatusVerified Status = "verified"
	// StatusRejected was refused by a human and paired with a rejected-value tombstone.
	StatusRejected Status = "rejected"
	// StatusStale was flagged for review because underlying facts or files may have changed.
	StatusStale Status = "stale"
	// StatusSuperseded was replaced by a newer verified memory.
	StatusSuperseded Status = "superseded"
	// StatusRetracted was withdrawn without a replacement value.
	StatusRetracted Status = "retracted"
)

// Actor identifies who initiated a memory mutation. Authority is enforced by the gateway,
// never supplied as an untrusted argument by the model.
type Actor string

const (
	// ActorAgent is the coding agent operating through model-visible tools.
	ActorAgent Actor = "agent"
	// ActorHuman is an interactive user operating through /memory or the CLI.
	ActorHuman Actor = "human"
	// ActorSystem is an internal maintenance or rebuild pass.
	ActorSystem Actor = "system"
)

// SourceKind identifies where a raw evidence record originated.
type SourceKind string

const (
	// SourceUserPrompt captures a verbatim user statement.
	SourceUserPrompt SourceKind = "user_prompt"
	// SourceToolResult captures verified output from a tool execution.
	SourceToolResult SourceKind = "tool_result"
	// SourceFileQuote captures a verbatim excerpt from a repository file.
	SourceFileQuote SourceKind = "file_quote"
	// SourceManual captures evidence entered directly by a human operator.
	SourceManual SourceKind = "manual"
)

// Valid reports whether s is a supported evidence source kind.
func (s SourceKind) Valid() bool {
	switch s {
	case SourceUserPrompt, SourceToolResult, SourceFileQuote, SourceManual:
		return true
	default:
		return false
	}
}

// Sentinel errors returned by the governed write gateway and recall paths.
var (
	// ErrTombstoned is returned when a proposed or written value matches an active rejected-value tombstone.
	ErrTombstoned = errors.New("memory: value blocked by rejected-value tombstone")
	// ErrUnauthorizedActor is returned when an actor attempts a state transition reserved for humans.
	ErrUnauthorizedActor = errors.New("memory: actor lacks authority for this operation")
	// ErrSelfCapture is returned when evidence or memory text contains memory recall scaffolding.
	ErrSelfCapture = errors.New("memory: refusing to capture own recall scaffolding as evidence")
	// ErrNotFound is returned when a memory or evidence record does not exist in the bound scope.
	ErrNotFound = errors.New("memory: record not found in scope")
	// ErrInvalidInput is returned when required fields are empty or invalid.
	ErrInvalidInput = errors.New("memory: invalid input")
	// ErrAuditFailed is returned when a mutation's required audit record could not be written.
	ErrAuditFailed = errors.New("memory: mutation aborted because audit write failed")
)

// Evidence is an immutable raw source record persisted before any derived memory claim.
type Evidence struct {
	ID         string            `json:"id"`
	ScopeKey   string            `json:"scope_key"`
	SourceKind SourceKind        `json:"source_kind"`
	Body       string            `json:"body"`
	SessionID  string            `json:"session_id,omitempty"`
	EntryID    string            `json:"entry_id,omitempty"`
	FilePaths  []string          `json:"file_paths,omitempty"`
	FileHashes map[string]string `json:"file_hashes,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
}

// ScopeSystem is the reserved scope key for system-wide persistent facts (e.g. local
// infrastructure layout, token storage locations) readable across all projects.
const ScopeSystem = "system"

// Memory is a derived persistent claim linked to one or more raw evidence records.
type Memory struct {
	ID                 string     `json:"id"`
	ScopeKey           string     `json:"scope_key"`
	Kind               Kind       `json:"kind"`
	Subject            string     `json:"subject"`
	Predicate          string     `json:"predicate"`
	Value              string     `json:"value"`
	CanonicalKey       string     `json:"canonical_key"`
	Status             Status     `json:"status"`
	ValidFrom          time.Time  `json:"valid_from"`
	ValidTo            *time.Time `json:"valid_to,omitempty"`
	RecordedAt         time.Time  `json:"recorded_at"`
	ExpiredAt          *time.Time `json:"expired_at,omitempty"`
	CreatedBy          Actor      `json:"created_by"`
	ApprovedBy         Actor      `json:"approved_by,omitempty"`
	ApprovedAt         *time.Time `json:"approved_at,omitempty"`
	LastReviewedAt     *time.Time `json:"last_reviewed_at,omitempty"`
	ReviewIntervalDays int        `json:"review_interval_days"`
	SupersedesID       string     `json:"supersedes_id,omitempty"`
	StaleReason        string     `json:"stale_reason,omitempty"`
	EvidenceIDs        []string   `json:"evidence_ids,omitempty"`
}

// DefaultReviewIntervalDays is the default cadence after which a verified memory becomes due for human re-review.
const DefaultReviewIntervalDays = 30

// ProposalInput is the payload for proposing a persistent memory candidate or adding one as a human.
type ProposalInput struct {
	Kind               Kind
	Subject            string
	Predicate          string
	Value              string
	SourceKind         SourceKind
	EvidenceBody       string
	SessionID          string
	EntryID            string
	FilePaths          []string
	FileHashes         map[string]string
	ValidFrom          time.Time
	SupersedesID       string
	ReviewIntervalDays int
}

// ProposalResult reports the created memory, its evidence, and any active verified conflicts.
type ProposalResult struct {
	Memory      Memory   `json:"memory"`
	Evidence    Evidence `json:"evidence"`
	ConflictIDs []string `json:"conflict_ids,omitempty"`
}

// RecallQuery configures a scoped memory search.
type RecallQuery struct {
	Query        string
	Kind         Kind
	Limit        int
	MaxChars     int
	AsOfValid    *time.Time
	AsOfRecorded *time.Time
	// IncludeSystem fans reads out to both the bound project scope and ScopeSystem.
	// Other projects remain strictly isolated.
	IncludeSystem bool
	// RepoRoot, when non-empty, enables non-destructive file-hash staleness checks on recall.
	RepoRoot string
}

// RecallHit is a single verified memory returned by Recall.
type RecallHit struct {
	Memory       Memory   `json:"memory"`
	Score        float64  `json:"score"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	ReviewDue    bool     `json:"review_due,omitempty"`
}

// RecallResult holds bounded, fenced recall output along with telemetry counts.
type RecallResult struct {
	Hits         []RecallHit `json:"hits"`
	DroppedCount int         `json:"dropped_count"`
	FencedBlock  string      `json:"fenced_block"`
}

// RejectedValue is a tombstone preventing a rejected or retracted value from re-entering active memory.
type RejectedValue struct {
	ID              string     `json:"id"`
	ScopeKey        string     `json:"scope_key"`
	CanonicalKey    string     `json:"canonical_key"`
	NormalizedValue string     `json:"normalized_value"`
	Reason          string     `json:"reason"`
	RejectedBy      Actor      `json:"rejected_by"`
	RejectedAt      time.Time  `json:"rejected_at"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
}

// AuditEntry is an append-only record of a single memory state mutation.
type AuditEntry struct {
	Seq        int64     `json:"seq"`
	Timestamp  time.Time `json:"ts"`
	Actor      Actor     `json:"actor"`
	Action     string    `json:"action"`
	ScopeKey   string    `json:"scope_key"`
	TargetID   string    `json:"target_id"`
	BeforeJSON string    `json:"before_json,omitempty"`
	AfterJSON  string    `json:"after_json,omitempty"`
	Reason     string    `json:"reason,omitempty"`
}

// ExportCopy records a downstream exported or synced copy so deletion can invalidate it.
type ExportCopy struct {
	ID         string    `json:"id"`
	ScopeKey   string    `json:"scope_key"`
	TargetPath string    `json:"target_path"`
	ExportedAt time.Time `json:"exported_at"`
}
