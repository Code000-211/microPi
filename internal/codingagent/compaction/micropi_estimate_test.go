package compaction

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
)

// TestEstimateTokensExcludesBangBangBashCommands guards Pi 1.7.0 #12513:
// !! bash execution messages (excludeFromContext: true) are never sent to the
// model and must contribute 0 tokens to context estimation so they cannot
// trigger premature auto-compaction.
func TestEstimateTokensExcludesBangBangBashCommands(t *testing.T) {
	bigOutput := strings.Repeat("build log line\n", 4000)

	excluded := agent.AgentMessage{
		Custom: map[string]any{
			"role":               agent.RoleBashExecution,
			"command":            "cat huge.log",
			"output":             bigOutput,
			"excludeFromContext": true,
		},
	}
	if got := EstimateTokens(excluded); got != 0 {
		t.Fatalf("EstimateTokens(excluded !! bash) = %d, want 0", got)
	}

	included := agent.AgentMessage{
		Custom: map[string]any{
			"role":               agent.RoleBashExecution,
			"command":            "cat huge.log",
			"output":             bigOutput,
			"excludeFromContext": false,
		},
	}
	if got := EstimateTokens(included); got == 0 {
		t.Fatalf("EstimateTokens(included ! bash) = 0, want > 0")
	}
}
