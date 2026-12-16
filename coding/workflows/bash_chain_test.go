package workflows

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: guards bash_chain passing multi-step execution, guard short-circuiting (exit_code + output_contains),
// on_fail fallback execution, exit_nonzero recovery steps, and read-only mode blocking.
func TestBashChainGuardedExecutionAndFallbacks(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctx := sessionTestCtx(sess)
	ctrl := forSession(sess, nil)
	tool := ctrl.makeBashChainTool()

	// 1. Passing 3-step chain saves 2 LLM roundtrips.
	res, err := tool.Execute(ctx, "bc1", json.RawMessage(`{
		"steps": [
			{"id": "build", "command": "echo BUILD_OK"},
			{"id": "test", "command": "echo TEST_PASS", "when": {"exit_code": 0, "output_contains": "BUILD_OK"}},
			{"id": "lint", "command": "echo LINT_CLEAN", "when": {"output_contains": "TEST_PASS"}}
		]
	}`), nil)
	if err != nil {
		t.Fatalf("passing bash_chain failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected IsError=false on passing chain, got %+v", res)
	}
	details, _ := res.Details.(map[string]any)
	if ran, _ := details["ran"].(int); ran != 3 {
		t.Fatalf("ran = %v, want 3", details["ran"])
	}
	if saved, _ := details["savedTurns"].(int); saved != 2 {
		t.Fatalf("savedTurns = %v, want 2", details["savedTurns"])
	}
	if allPassed, _ := details["allPassed"].(bool); !allPassed {
		t.Fatalf("expected allPassed=true, got %+v", details)
	}

	// 2. Failing step with on_fail runs diagnostic command and skips remaining steps.
	res2, err := tool.Execute(ctx, "bc2", json.RawMessage(`{
		"steps": [
			{"id": "build", "command": "echo ERR_COMPILE && exit 2", "on_fail": "echo DIAG_INFO"},
			{"id": "test", "command": "echo SHOULD_NOT_RUN"}
		]
	}`), nil)
	if err != nil {
		t.Fatalf("on_fail bash_chain returned error: %v", err)
	}
	if !res2.IsError {
		t.Fatal("expected IsError=true when step failed")
	}
	d2, _ := res2.Details.(map[string]any)
	txt2 := res2.Content[0].(ai.TextContent).Text
	if ran, _ := d2["ran"].(int); ran != 1 {
		t.Fatalf("expected ran=1 on on_fail chain, got %v", d2["ran"])
	}
	if skipped, _ := d2["skipped"].(int); skipped != 1 {
		t.Fatalf("expected skipped=1 on on_fail chain, got %v", d2["skipped"])
	}
	if !strings.Contains(txt2, "DIAG_INFO") || !strings.Contains(txt2, "[test] SKIPPED") {
		t.Fatalf("unexpected on_fail output:\n%s", txt2)
	}

	// 3. output_contains guard mismatch skips step 2 without running it.
	res3, err := tool.Execute(ctx, "bc3", json.RawMessage(`{
		"steps": [
			{"id": "check", "command": "echo NOTHING_MATCHING"},
			{"id": "next", "command": "echo SHOULD_SKIP", "when": {"output_contains": "EXPECTED_TOKEN"}}
		]
	}`), nil)
	if err != nil {
		t.Fatalf("guard mismatch bash_chain returned error: %v", err)
	}
	d3, _ := res3.Details.(map[string]any)
	if skipped, _ := d3["skipped"].(int); skipped != 1 {
		t.Fatalf("expected skipped=1 on output_contains mismatch, got %+v", d3)
	}

	// 4. exit_nonzero recovery branch runs after a failing step while skipping exit_code=0 step.
	res4, err := tool.Execute(ctx, "bc4", json.RawMessage(`{
		"steps": [
			{"id": "s1", "command": "exit 1"},
			{"id": "s2", "command": "echo SKIP_ME"},
			{"id": "recover", "command": "echo RECOVERED", "when": {"exit_nonzero": true}}
		]
	}`), nil)
	if err != nil {
		t.Fatalf("exit_nonzero bash_chain returned error: %v", err)
	}
	txt4 := res4.Content[0].(ai.TextContent).Text
	if !strings.Contains(txt4, "[s2] SKIPPED") || !strings.Contains(txt4, "RECOVERED") {
		t.Fatalf("unexpected exit_nonzero output:\n%s", txt4)
	}

	// 5. Read-only mode blocks mutating bash_chain commands and on_fail commands.
	ctrl.startPlan("Read-only plan")
	if blocked, _ := ctrl.checkPlanToolCall("bash_chain", map[string]any{
		"steps": []any{map[string]any{"command": "git status"}},
	}); blocked {
		t.Fatal("expected read-only bash_chain to be allowed in /plan")
	}
	if blocked, _ := ctrl.checkPlanToolCall("bash_chain", map[string]any{
		"steps": []any{map[string]any{"command": "git status", "on_fail": "rm -rf /tmp/x"}},
	}); !blocked {
		t.Fatal("expected mutating on_fail in bash_chain to be blocked in /plan")
	}
}
