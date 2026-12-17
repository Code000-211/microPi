// Package compactiontypes holds the compaction types that both the extension API and the compaction pipeline name:
// Pi's CompactionPreparation, CompactionSettings and FileOperations (core/compaction). It imports no coding package, so
// coding/extension can use them without an import cycle.
package compactiontypes

import (
	"encoding/json"
	"maps"
	"slices"
	"unicode/utf16"

	"github.com/MichaelKinsy/PiG/agent"
)

// CompactionSettings controls when and how compaction runs.
// Mirrors upstream CompactionSettings (compaction.ts:115).
type CompactionSettings struct {
	Enabled          bool `json:"enabled"`
	ReserveTokens    int  `json:"reserveTokens"`    // tokens reserved for response; default 16384
	KeepRecentTokens int  `json:"keepRecentTokens"` // tokens to keep from recent history; default 20000
	// MaxContextTokens also caps the threshold, whatever the window; 0 is no cap (µPi compaction.ts maxContextTokens, default 128000).
	MaxContextTokens int `json:"maxContextTokens,omitempty"`
	// µPi: MaxContextPercent caps the threshold as a percentage (1..100) of the active model's context window; 0 is unset.
	MaxContextPercent int `json:"maxContextPercent,omitempty"`
	// SummaryMaxTokens is the output cap of the summary (a split turn's prefix summary gets half); 0 derives it from ReserveTokens (µPi
	// compaction.ts summaryMaxTokens).
	SummaryMaxTokens int `json:"summaryMaxTokens,omitempty"`
	// ScaleSummaryWithContextWindow lets the summary cap derived from ReserveTokens grow with the summarizer's context window: to 3.2% of
	// it (1.6% for a split turn's prefix), the window capped at MaxContextTokens (µPi compaction.ts scaleSummaryWithContextWindow).
	ScaleSummaryWithContextWindow bool `json:"scaleSummaryWithContextWindow,omitempty"`
}

// FileOperations tracks files read/written/edited during a session segment.
// Mirrors upstream FileOperations (utils.ts): three Sets of paths.
type FileOperations struct {
	Read    map[string]struct{}
	Written map[string]struct{}
	Edited  map[string]struct{}
}

// MarshalJSON carries each Set on the subprocess wire as a sorted string array.
func (ops FileOperations) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Read    []string `json:"read"`
		Written []string `json:"written"`
		Edited  []string `json:"edited"`
	}{SortedPaths(ops.Read), SortedPaths(ops.Written), SortedPaths(ops.Edited)})
}

// SortedPaths returns the Set's paths in JavaScript sort order (UTF-16 code units).
func SortedPaths(set map[string]struct{}) []string {
	paths := slices.Collect(maps.Keys(set))
	if paths == nil {
		paths = []string{}
	}
	slices.SortFunc(paths, func(a, b string) int { return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b))) })
	return paths
}

// CompactionPreparation is the output of PrepareCompaction.
// Mirrors upstream CompactionPreparation (compaction.ts:600).
//
// Extensions receive it in session_before_compact, so the JSON keys are
// upstream's field names.
type CompactionPreparation struct {
	FirstKeptEntryID    string               `json:"firstKeptEntryId"`
	MessagesToSummarize []agent.AgentMessage `json:"messagesToSummarize"`
	TurnPrefixMessages  []agent.AgentMessage `json:"turnPrefixMessages"`
	IsSplitTurn         bool                 `json:"isSplitTurn"`
	TokensBefore        int                  `json:"tokensBefore"`
	PreviousSummary     string               `json:"previousSummary,omitempty"`
	FileOps             FileOperations       `json:"fileOps"`
	Settings            CompactionSettings   `json:"settings"`
	// tokenRatio is the provider's real token count over the four-characters-per-token estimate, measured on the session's latest assistant usage; 0
	// when the session has none. It sizes the summary requests (D167). It is unexported, so Pi's field set is all the extension API
	// type shows; SetTokenRatio and TokenRatioOf are the compaction pipeline's only way to it.
	tokenRatio float64
	// keptUserMessages are the user's messages before the kept part that Pi's own compaction carries verbatim beside its summary, and
	// keptUserMessagesIncomplete reports that some did not fit (left out, or cut) (µPi compaction.ts CompactionPreparation.keptUserMessages,
	// keptUserMessagesComplete). Unexported like tokenRatio; SetKeptUserMessages and KeptUserMessagesOf reach them.
	keptUserMessages           []string
	keptUserMessagesIncomplete bool
}

// SetKeptUserMessages records the user's messages a compaction carries beside its summary (see CompactionPreparation.keptUserMessages).
func SetKeptUserMessages(prep *CompactionPreparation, kept []string, complete bool) {
	prep.keptUserMessages, prep.keptUserMessagesIncomplete = kept, !complete
}

// KeptUserMessagesOf returns what SetKeptUserMessages recorded on prep; complete is true when nothing was recorded.
func KeptUserMessagesOf(prep CompactionPreparation) (kept []string, complete bool) {
	return prep.keptUserMessages, !prep.keptUserMessagesIncomplete
}

// SetTokenRatio records the measured token ratio on a preparation (see CompactionPreparation.tokenRatio).
func SetTokenRatio(prep *CompactionPreparation, ratio float64) { prep.tokenRatio = ratio }

// TokenRatioOf is the token ratio SetTokenRatio recorded on prep; 0 when the session had no trusted usage.
func TokenRatioOf(prep CompactionPreparation) float64 { return prep.tokenRatio }
