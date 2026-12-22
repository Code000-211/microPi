// SPDX-License-Identifier: MIT

package workflows

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

func TestGoalMaxTokensBudgetGuardrail(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)

	// Verify LoadConfig reads workflows.goal.maxTokens from settings.json.
	agentDir := sess.Services().AgentDir()
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"workflows":{"goal":{"maxTokens":500}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sm := sess.Services().SettingsManager()
	sm.Reload()
	cfg := LoadConfig(sm)
	if cfg.Goal.MaxTokens != 500 {
		t.Fatalf("LoadConfig Goal.MaxTokens = %d, want 500", cfg.Goal.MaxTokens)
	}

	ctrl := forSession(sess, nil)
	ctrl.mu.Lock()
	ctrl.activeMode = "goal"
	ctrl.goal = &goalState{
		snap: coding.GoalSnapshot{
			Active:    true,
			Objective: "finish task",
			Round:     1,
			MaxTokens: 500,
		},
		initialTokens: -600, // simulates 600 tokens spent since goal start
	}
	ctrl.mu.Unlock()

	res, handled := ctrl.onGoalBeforeSettle(context.Background(), &extension.AgentBeforeSettleEvent{
		Type:    "agent_before_settle",
		Outcome: extension.AgentActivityCompleted,
	})
	if handled {
		t.Fatalf("expected handled=false when MaxTokens exceeded, got res=%+v", res)
	}
	snap := ctrl.Snapshot()
	if snap.Goal == nil || snap.Goal.Active {
		t.Fatalf("expected goal paused when MaxTokens exceeded, got %+v", snap.Goal)
	}
	if snap.ActiveMode != "" {
		t.Fatalf("expected activeMode cleared, got %q", snap.ActiveMode)
	}
	if snap.Goal.VerifierSummary != "reached max token budget (600 / 500 tokens)" {
		t.Fatalf("unexpected VerifierSummary: %q", snap.Goal.VerifierSummary)
	}
}
