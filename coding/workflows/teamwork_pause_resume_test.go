package workflows

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/subagents"
)

// µPi: guards /teamwork pause: stops active mode and watchdog, preserves board tasks, gates,
// shared board notes, and worktree branch references, resets in_progress tasks to pending,
// lifts the Sentinel read-only guard, and persists paused=true to team-board.json.
func TestTeamworkPausePreservesBoardGatesNotesAndLiftsGuard(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, nil)

	if err := ctrl.startTeamwork(context.Background(), "Ship pause and resume", nil, ""); err != nil {
		t.Fatalf("startTeamwork failed: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.teamwork.snap.Tasks = []coding.TeamTaskSnapshot{
		{ID: "T1", Title: "Finished slice", Status: "done", Role: "implementer"},
		{ID: "T2", Title: "In-flight slice", Status: "in_progress", Role: "implementer", Assignee: "sub2", WorktreeBranch: "upi/sub2", Notes: "halfway done"},
	}
	ctrl.teamwork.snap.BoardNotes = []coding.BoardNote{
		{ID: "N1", Kind: "finding", Topic: "API", Body: "Keep schema stable", Author: "research"},
	}
	ctrl.teamwork.gates.Verdicts = []TeamworkGateVerdict{
		{Milestone: "M1", Iteration: 1, Role: "reviewer", Verdict: "APPROVE", Summary: "clean"},
	}
	ctrl.persistTeamworkLocked()
	ctrl.persistTeamworkGatesLocked()
	boardPath := ctrl.teamwork.snap.ArtifactPath
	ctrl.mu.Unlock()

	// While active, Sentinel is blocked from mutating edits.
	if blocked, _ := ctrl.checkTeamworkSentinelToolCall("edit", nil); !blocked {
		t.Fatal("expected Sentinel edit to be blocked while teamwork is active")
	}

	if err := ctrl.pauseTeamwork("backend update"); err != nil {
		t.Fatalf("pauseTeamwork failed: %v", err)
	}

	snap := ctrl.Snapshot()
	if snap.ActiveMode != "" {
		t.Fatalf("ActiveMode = %q, want empty while paused", snap.ActiveMode)
	}
	if snap.Teamwork == nil || snap.Teamwork.Active || !snap.Teamwork.Paused {
		t.Fatalf("expected Active=false Paused=true, got %+v", snap.Teamwork)
	}
	if snap.Teamwork.OrchestratorID != "" {
		t.Fatalf("expected OrchestratorID cleared on pause, got %q", snap.Teamwork.OrchestratorID)
	}
	if len(snap.Teamwork.Tasks) != 2 {
		t.Fatalf("expected 2 preserved tasks, got %d", len(snap.Teamwork.Tasks))
	}
	if snap.Teamwork.Tasks[0].Status != "done" {
		t.Fatalf("T1 status = %q, want done", snap.Teamwork.Tasks[0].Status)
	}
	if snap.Teamwork.Tasks[1].Status != "pending" || snap.Teamwork.Tasks[1].Assignee != "" {
		t.Fatalf("T2 should be reset to pending/unassigned, got status=%q assignee=%q", snap.Teamwork.Tasks[1].Status, snap.Teamwork.Tasks[1].Assignee)
	}
	if snap.Teamwork.Tasks[1].WorktreeBranch != "upi/sub2" || snap.Teamwork.Tasks[1].Notes != "halfway done" {
		t.Fatalf("T2 worktree/notes should be preserved, got %+v", snap.Teamwork.Tasks[1])
	}
	if len(snap.Teamwork.BoardNotes) != 1 || snap.Teamwork.BoardNotes[0].Body != "Keep schema stable" {
		t.Fatalf("BoardNotes should be preserved, got %+v", snap.Teamwork.BoardNotes)
	}

	// Sentinel read-only guard is lifted while paused.
	if blocked, _ := ctrl.checkTeamworkSentinelToolCall("edit", nil); blocked {
		t.Fatal("expected Sentinel edit guard to be lifted while teamwork is paused")
	}

	// Verify paused=true persisted to team-board.json.
	raw, err := os.ReadFile(boardPath)
	if err != nil {
		t.Fatalf("read team-board.json: %v", err)
	}
	var disk coding.TeamworkSnapshot
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal team-board.json: %v", err)
	}
	if disk.Active || !disk.Paused {
		t.Fatalf("persisted board should have Active=false Paused=true, got Active=%v Paused=%v", disk.Active, disk.Paused)
	}
}

// µPi: guards /teamwork resume both in-session after pause and after a cold reload from disk,
// verifying that the resumed orchestrator receives the saved objective, tasks, board notes,
// and gate verdicts, and that restarts/settleNudges reset cleanly.
func TestTeamworkResumeAfterPauseAndColdReload(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, nil)

	if err := ctrl.startTeamwork(context.Background(), "Build feature X", nil, ""); err != nil {
		t.Fatalf("startTeamwork failed: %v", err)
	}
	ctrl.mu.Lock()
	ctrl.teamwork.snap.Restarts = 2
	ctrl.teamwork.settleNudges = 5
	ctrl.teamwork.snap.Tasks = []coding.TeamTaskSnapshot{
		{ID: "T1", Title: "Setup", Status: "done", Role: "implementer"},
		{ID: "T2", Title: "Core", Status: "in_progress", Role: "implementer", Assignee: "sub4", WorktreeBranch: "upi/sub4"},
	}
	ctrl.teamwork.snap.BoardNotes = []coding.BoardNote{
		{ID: "N1", Kind: "decision", Topic: "Storage", Body: "Use atomic writes", Author: "architect"},
	}
	ctrl.teamwork.gates.Verdicts = []TeamworkGateVerdict{
		{Milestone: "M1", Iteration: 1, Role: "reviewer", Verdict: "APPROVE", Summary: "looks good"},
	}
	ctrl.persistTeamworkLocked()
	ctrl.persistTeamworkGatesLocked()
	ctrl.mu.Unlock()

	if err := ctrl.pauseTeamwork("model switch"); err != nil {
		t.Fatalf("pauseTeamwork failed: %v", err)
	}

	// Simulate cold reload: build a fresh controller on the same session/workspace and load from disk.
	reloaded := newController(sess, nil)
	defer reloaded.Dispose()
	reloadedSnap := reloaded.Snapshot()
	if reloadedSnap.Teamwork == nil || reloadedSnap.Teamwork.Active || !reloadedSnap.Teamwork.Paused {
		t.Fatalf("cold reload expected Active=false Paused=true, got %+v", reloadedSnap.Teamwork)
	}
	if reloadedSnap.ActiveMode != "" {
		t.Fatalf("cold reload expected empty ActiveMode, got %q", reloadedSnap.ActiveMode)
	}

	// Verify resume prompt builder includes objective, tasks, board notes, and gates.
	reloaded.mu.Lock()
	prompt := buildTeamworkResumePrompt(
		reloaded.teamwork.snap.OriginalObjective,
		reloaded.teamwork.snap.ArtifactPath,
		reloaded.teamworkRunDir(),
		reloaded.teamwork.snap.Tasks,
		reloaded.teamwork.snap.BoardNotes,
		reloaded.teamwork.gates,
		reloaded.config().Teamwork,
	)
	reloaded.mu.Unlock()
	for _, want := range []string{"Build feature X", "Setup", "Core", "Use atomic writes", "M1", "APPROVE", "Do NOT redo tasks already marked \"done\""} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("resume prompt missing %q:\n%s", want, prompt)
		}
	}

	// Resume from the cold-reloaded controller.
	if err := reloaded.resumeTeamwork(context.Background()); err != nil {
		t.Fatalf("resumeTeamwork failed: %v", err)
	}
	defer reloaded.stopTeamwork("")

	resumed := reloaded.Snapshot()
	if resumed.ActiveMode != "teamwork" {
		t.Fatalf("ActiveMode = %q, want teamwork", resumed.ActiveMode)
	}
	if resumed.Teamwork == nil || !resumed.Teamwork.Active || resumed.Teamwork.Paused {
		t.Fatalf("expected Active=true Paused=false after resume, got %+v", resumed.Teamwork)
	}
	if resumed.Teamwork.OrchestratorID == "" {
		t.Fatal("expected fresh OrchestratorID after resume")
	}
	if resumed.Teamwork.Restarts != 0 {
		t.Fatalf("Restarts = %d, want 0 after resume", resumed.Teamwork.Restarts)
	}
	if reloaded.teamwork.settleNudges != 0 {
		t.Fatalf("settleNudges = %d, want 0 after resume", reloaded.teamwork.settleNudges)
	}
	if len(resumed.Teamwork.Tasks) != 2 || resumed.Teamwork.Tasks[0].Status != "done" || resumed.Teamwork.Tasks[1].Status != "pending" {
		t.Fatalf("unexpected resumed tasks: %+v", resumed.Teamwork.Tasks)
	}
	if len(resumed.Teamwork.BoardNotes) != 1 {
		t.Fatalf("expected preserved BoardNotes after resume, got %+v", resumed.Teamwork.BoardNotes)
	}
	if _, err := os.Stat(filepath.Join(reloaded.teamworkRunDir(), "gates.json")); err != nil {
		t.Fatalf("expected gates.json preserved after resume: %v", err)
	}
}

// µPi: guards rollback on resumeTeamwork Invoke failure and rejects invalid pause/resume transitions.
func TestTeamworkPauseResumeGuardsAndRollback(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, nil)

	// Cannot pause or resume when no teamwork board exists.
	if err := ctrl.pauseTeamwork("test"); err == nil {
		t.Fatal("expected error pausing with no active teamwork")
	}
	if err := ctrl.resumeTeamwork(context.Background()); err == nil {
		t.Fatal("expected error resuming with no saved teamwork board")
	}

	ctrl.mu.Lock()
	ctrl.teamwork = &teamworkState{
		snap: coding.TeamworkSnapshot{
			Active:            false,
			Paused:            true,
			OriginalObjective: "Resumable task",
			Objective:         "Resumable task",
		},
		gates: &TeamworkGateLedger{},
	}
	ctrl.mu.Unlock()

	// Force mgr.Invoke to fail deterministically by disposing the subagent manager.
	subagents.ForSession(sess).Dispose()
	if err := ctrl.resumeTeamwork(context.Background()); err == nil {
		t.Fatal("expected resumeTeamwork to fail when subagent manager is disposed")
	}
	snap := ctrl.Snapshot()
	if snap.ActiveMode != "" || snap.Teamwork == nil || snap.Teamwork.Active || !snap.Teamwork.Paused {
		t.Fatalf("expected rollback to Paused=true Active=false on failed resume, got mode=%q tw=%+v", snap.ActiveMode, snap.Teamwork)
	}

	// Victory-confirmed sessions cannot be resumed.
	ctrl.mu.Lock()
	ctrl.teamwork.victoryConfirmed = true
	ctrl.mu.Unlock()
	if err := ctrl.resumeTeamwork(context.Background()); err == nil {
		t.Fatal("expected error resuming a victory-confirmed teamwork session")
	}
}

// µPi: guards /swarm pause and /swarm resume (in-session and after cold reload): preserves done/failed/pending
// units, shared board notes, and worktree branch refs; resets running units to pending; blocks resume after synthesis.
func TestSwarmPauseResumeAndColdReload(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, nil)

	if err := ctrl.pauseSwarm("none"); err == nil {
		t.Fatal("expected error pausing with no active swarm")
	}
	if err := ctrl.resumeSwarm(); err == nil {
		t.Fatal("expected error resuming with no saved swarm board")
	}

	ctrl.startSwarm("Audit all modules")
	ctrl.mu.Lock()
	ctrl.swarm.board.Units = []SwarmUnit{
		{ID: "U1", Title: "Done unit", TypeName: "research", Status: "done", Summary: "checked"},
		{ID: "U2", Title: "Running unit", TypeName: "implementer", Status: "running", WorkerID: "sub9", WorktreeBranch: "upi/sub9"},
		{ID: "U3", Title: "Pending unit", TypeName: "research", Status: "pending"},
	}
	ctrl.swarm.board.BoardNotes = []coding.BoardNote{
		{ID: "N1", Kind: "finding", Topic: "Lint", Body: "No issues", Author: "research"},
	}
	ctrl.swarm.settleNudges = 4
	ctrl.persistSwarmLocked()
	boardJSON := filepath.Join(ctrl.swarmRunDir(), "board.json")
	ctrl.mu.Unlock()

	if err := ctrl.pauseSwarm("radiance update"); err != nil {
		t.Fatalf("pauseSwarm failed: %v", err)
	}

	snap := ctrl.Snapshot()
	if snap.ActiveMode != "" {
		t.Fatalf("ActiveMode = %q, want empty while paused", snap.ActiveMode)
	}
	if snap.Swarm == nil || snap.Swarm.Active || !snap.Swarm.Paused {
		t.Fatalf("expected Active=false Paused=true, got %+v", snap.Swarm)
	}
	if len(snap.Swarm.Units) != 3 {
		t.Fatalf("expected 3 units, got %d", len(snap.Swarm.Units))
	}
	if snap.Swarm.Units[0].Status != "done" {
		t.Fatalf("U1 status = %q, want done", snap.Swarm.Units[0].Status)
	}
	if snap.Swarm.Units[1].Status != "pending" || snap.Swarm.Units[1].WorkerID != "" || snap.Swarm.Units[1].WorktreeBranch != "upi/sub9" {
		t.Fatalf("U2 should reset to pending with WorkerID cleared and WorktreeBranch preserved, got %+v", snap.Swarm.Units[1])
	}
	if len(snap.Swarm.BoardNotes) != 1 || snap.Swarm.BoardNotes[0].Body != "No issues" {
		t.Fatalf("BoardNotes should be preserved, got %+v", snap.Swarm.BoardNotes)
	}

	raw, err := os.ReadFile(boardJSON)
	if err != nil {
		t.Fatalf("read swarm/board.json: %v", err)
	}
	var disk SwarmBoard
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal swarm/board.json: %v", err)
	}
	if disk.Active || !disk.Paused {
		t.Fatalf("persisted swarm board should have Active=false Paused=true, got Active=%v Paused=%v", disk.Active, disk.Paused)
	}

	// Simulate cold reload from disk.
	reloaded := newController(sess, nil)
	defer reloaded.Dispose()
	reloadedSnap := reloaded.Snapshot()
	if reloadedSnap.Swarm == nil || reloadedSnap.Swarm.Active || !reloadedSnap.Swarm.Paused {
		t.Fatalf("cold reload expected Active=false Paused=true, got %+v", reloadedSnap.Swarm)
	}

	if err := reloaded.resumeSwarm(); err != nil {
		t.Fatalf("resumeSwarm failed: %v", err)
	}
	defer reloaded.stopSwarm("")

	resumed := reloaded.Snapshot()
	if resumed.ActiveMode != "swarm" {
		t.Fatalf("ActiveMode = %q, want swarm", resumed.ActiveMode)
	}
	if resumed.Swarm == nil || !resumed.Swarm.Active || resumed.Swarm.Paused {
		t.Fatalf("expected Active=true Paused=false after resume, got %+v", resumed.Swarm)
	}
	if reloaded.swarm.settleNudges != 0 {
		t.Fatalf("settleNudges = %d, want 0 after resume", reloaded.swarm.settleNudges)
	}

	// Cannot resume an already-active swarm.
	if err := reloaded.resumeSwarm(); err == nil {
		t.Fatal("expected error resuming an already-active swarm")
	}

	// Completed + synthesized swarm cannot be resumed.
	reloaded.stopSwarm("")
	reloaded.mu.Lock()
	reloaded.swarm.board.Units = []SwarmUnit{{ID: "U1", Title: "Done", TypeName: "research", Status: "done"}}
	reloaded.swarm.board.SynthesisPath = filepath.Join(reloaded.swarmRunDir(), "SWARM_SYNTHESIS.md")
	reloaded.mu.Unlock()
	if err := reloaded.resumeSwarm(); err == nil {
		t.Fatal("expected error resuming a completed and synthesized swarm")
	}
}
