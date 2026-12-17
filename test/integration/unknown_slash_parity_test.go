//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"
)

// TestParity_UnknownSlashCommand sends a slash command that exists on
// neither the builtin nor the extension surface. The dispatcher must
// not reject it with a pig-specific error: the literal text is treated
// as a user message and forwarded to the LLM.
func TestParity_UnknownSlashCommand(t *testing.T) {
	config := pigConfigWithHome(t, t.TempDir())
	session, cleanup := launchSystem(t, config)
	defer cleanup()

	// /help is convenient because the builtin surface no longer has it.
	// The expected behavior is: forward to LLM, get a reasonable reply.
	pane := sendSlashAndCapture(t, session, "/help", 12*time.Second)
	t.Logf("after /help:\n%s", lastN(pane, 12))

	// Hard rule: never show a pig-specific dispatcher error.
	if strings.Contains(pane, "unknown command:") {
		t.Errorf("dispatcher rejected /help with 'unknown command:': pane:\n%s", pane)
	}

	// Self-referential bug: error message points at /help even
	// though /help isn't a builtin. Catch this specifically so
	// it shows up clearly in CI logs.
	if strings.Contains(pane, "try /help") {
		t.Errorf("dispatcher error references non-existent /help builtin. Pane:\n%s", pane)
	}

	_ = tmuxCommand("send-keys", "-t", session, "C-d").Run()
}
