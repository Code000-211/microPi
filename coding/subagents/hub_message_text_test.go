package subagents

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// Guards µPi's header on messages between agents: they arrive as user messages, so the text names the sender and says the user did
// not write it.
func TestHubMessageTextSaysItIsNotFromTheUser(t *testing.T) {
	got := hubMessageText(jobs.HubMessage{From: "orchestrator", Body: "run the tests"})
	for _, want := range []string{"Message from agent orchestrator", "The user did not write it", "run the tests"} {
		if !strings.Contains(got, want) {
			t.Errorf("message %q lacks %q", got, want)
		}
	}
}

// Guards µPi's anti-polling guideline on invoke_subagent so models wait for automatic hub messages instead of polling manage_subagents.
func TestInvokeSubagentToolHasAntiPollingGuideline(t *testing.T) {
	tool := rootInvokeTool()
	joined := strings.Join(tool.PromptGuidelines, "\n")
	if !strings.Contains(joined, "do not poll manage_subagents") {
		t.Fatalf("invoke_subagent PromptGuidelines = %q, want anti-polling guidance", tool.PromptGuidelines)
	}
}
