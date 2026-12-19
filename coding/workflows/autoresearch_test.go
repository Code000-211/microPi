package workflows

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension/extensiontest"
	"github.com/MichaelKinsy/PiG/internal/speccov"
	"github.com/MichaelKinsy/PiG/internal/specsexp"
)

// µPi: /autoresearch B1 unit tests. Guard fixtures mirror the Model.lean demo
// traces (capS*, dpS*, keepS*, xbS*, dupS*, saS*, twActive) so the Go guards
// and the Lean model are checked against the same witnesses; B4's oracle
// differential consumes the same guard primitives.

func arIntPtr(v int) *int { return &v }

func arRun(id string, segment int, stage AutoresearchRunStage) AutoresearchRun {
	return AutoresearchRun{ID: id, Segment: segment, Stage: stage}
}

// openState builds a started state with a session open on branch "main".
func openState() AutoresearchState {
	s := AutoresearchState{ActiveBranch: "main"}
	s = startAutoresearchEffect(s, "goal")
	s.Sessions = append(s.Sessions, AutoresearchSession{Branch: "main", Closed: false})
	return s
}

// µPi: guards the AR-* guard predicates 1:1 against the Model.lean demo
// traces (startAutoresearchGuard, runExperimentGuard incl. D1 double-pending
// and dup-id, logExperimentGuard incl. segment-scoped cap + keep-gate,
// continueLoopGuard, clearAutoresearchGuard).
func TestAutoresearchGuardFixtures(t *testing.T) {
	// spec-coverage (B5): the subtests below mirror the Model.lean demo traces
	// 1:1; the calls stay at the top level because the runtime catalog records
	// t.Name() and subtest names would not match the static scan.
	speccov.SatisfiesLeanClaim(t, "AR-ONE-PENDING:b7b8d0195912")
	speccov.SatisfiesLeanClaim(t, "AR-CAP-BOUNDED:239f3f20568a")
	speccov.SatisfiesLeanClaim(t, "AR-KEEP-CLEAN:bf01a2b43c52")
	speccov.SatisfiesLeanClaim(t, "AR-RESUME-ARMED:d5793af8f9b5")
	speccov.SatisfiesLeanClaim(t, "AR-NUDGE-BOUNDED:06a819cff7d3")
	speccov.SatisfiesLeanClaim(t, "AR-MODE-EXCLUSIVITY-START:cd3d7c54a5e1")
	speccov.SatisfiesLeanClaim(t, "AR-BRANCH-SCOPED-CLEAR:bb0aab0e56a8")

	base := openState()

	t.Run("mode exclusivity (AR-MODE-EXCLUSIVITY)", func(t *testing.T) {
		if !startAutoresearchGuard(AutoresearchState{}) {
			t.Fatal("fresh state must allow start")
		}
		for _, blocked := range []AutoresearchState{
			{SessionOpened: true},                        // restart while on (note 11)
			{SessionOpened: false, TeamworkActive: true}, // teamwork active
			{SessionOpened: false, SwarmActive: true},    // swarm active
			{SessionOpened: true, TeamworkActive: true},  // both
		} {
			if startAutoresearchGuard(blocked) {
				t.Fatalf("startAutoresearchGuard(%+v) = true, want false", blocked)
			}
		}
	})

	t.Run("cap block (AR-CAP-BOUNDED, capS*)", func(t *testing.T) {
		s := base
		s.MaxIterations = arIntPtr(2)
		s = runExperimentEffect(s, "r1")
		s = runCompleteEffect(s, "r1", 0, arIntPtr(10))
		s = logExperimentEffect(s, "r1", AutoresearchDiscard) // count 1 < 2: mode stays on
		if !s.SessionOpened {
			t.Fatal("mode must stay on below cap")
		}
		s = runExperimentEffect(s, "r2")
		s = runCompleteEffect(s, "r2", 0, arIntPtr(9))
		s = logExperimentEffect(s, "r2", AutoresearchDiscard) // count reaches cap: mode auto-off
		if s.SessionOpened {
			t.Fatal("cap-reached log must flip the mode off (log-experiment.ts:215-224)")
		}
		// Isolate the cap conjunct: force the mode back on (capS8); a third
		// completed run is still blocked by the cap guard.
		forced := s
		forced.SessionOpened = true
		forced = runExperimentEffect(forced, "r3")
		forced = runCompleteEffect(forced, "r3", 0, arIntPtr(8))
		if logExperimentGuard(forced, "r3", AutoresearchDiscard, nil, true) {
			t.Fatal("over-cap log must be blocked even with mode forced on")
		}
		// Cap re-supply (note 5): re-init without a cap clears it.
		recapped := initExperimentEffect(forced, AutoresearchLower, nil)
		if !logExperimentGuard(recapped, "r3", AutoresearchDiscard, nil, true) {
			t.Fatal("re-init without cap must lift the cap")
		}
	})

	t.Run("double-pending block (AR-ONE-PENDING, dpS*)", func(t *testing.T) {
		s := runExperimentEffect(base, "r1")
		if runExperimentGuard(s, "r2") {
			t.Fatal("second run while r1 is Pending must be blocked (D1 hardening)")
		}
		s = runCompleteEffect(s, "r1", 0, arIntPtr(7))
		if !runExperimentGuard(s, "r2") {
			t.Fatal("only in-flight Pending blocks; completed-but-unlogged stays resumable (note 2)")
		}
		// InitExperiment reconfigure abandons the pending run (the remaining abandon path).
		s2 := runExperimentEffect(s, "r2")
		s2 = initExperimentEffect(s2, AutoresearchHigher, nil)
		if autoresearchPendingRunCount(s2) != 0 {
			t.Fatalf("re-init must abandon pending runs: pending=%d", autoresearchPendingRunCount(s2))
		}
	})

	t.Run("duplicate run-id (iter-2 hardening, dupS*)", func(t *testing.T) {
		s := runExperimentEffect(base, "r1")
		s = runCompleteEffect(s, "r1", 0, arIntPtr(5))
		if runExperimentGuard(s, "r1") {
			t.Fatal("re-run of an existing id must be blocked (setRun rewrites all matching rows)")
		}
	})

	t.Run("cross-segment log block (dupS*)", func(t *testing.T) {
		s := runExperimentEffect(base, "r1")
		s = runCompleteEffect(s, "r1", 0, arIntPtr(5))
		s = newSegmentEffect(s, "base42") // r1 stays on segment 0, current segment is 1
		if logExperimentGuard(s, "r1", AutoresearchDiscard, nil, true) {
			t.Fatal("old-segment completed run must not pass the new segment's cap gate")
		}
		s = runExperimentEffect(s, "r2")
		s = runCompleteEffect(s, "r2", 0, arIntPtr(4))
		if !logExperimentGuard(s, "r2", AutoresearchDiscard, nil, true) {
			t.Fatal("same-segment run must log fine after NewSegment")
		}
	})

	t.Run("keep-gate (AR-KEEP-CLEAN, keepS*)", func(t *testing.T) {
		s := base
		// Dirty run: exit 1, no parsed metric (keepS3).
		s = runExperimentEffect(s, "r1")
		s = runCompleteEffect(s, "r1", 1, nil)
		if logExperimentGuard(s, "r1", AutoresearchKeep, nil, true) {
			t.Fatal("keep on a dirty run must be blocked (D3 hardening)")
		}
		if !logExperimentGuard(s, "r1", AutoresearchCrash, nil, true) {
			t.Fatal("crash on the same run must be accepted")
		}
		s = logExperimentEffect(s, "r1", AutoresearchCrash)
		// Exit 0 but no parsed primary metric (keepS6): keep still blocked.
		s = runExperimentEffect(s, "r2")
		s = runCompleteEffect(s, "r2", 0, nil)
		if logExperimentGuard(s, "r2", AutoresearchKeep, nil, true) {
			t.Fatal("keep without a parsed primary metric must be blocked")
		}
		// Clean run (keepS8): gate passes.
		s = runExperimentEffect(s, "r3")
		s = runCompleteEffect(s, "r3", 0, arIntPtr(5))
		if !logExperimentGuard(s, "r3", AutoresearchKeep, nil, true) {
			t.Fatal("clean run keep must pass the gate")
		}
	})

	t.Run("resume gates (AR-RESUME-ARMED, AR-NUDGE-BOUNDED, saS*)", func(t *testing.T) {
		s := base
		s.ArmedResume = true
		if !continueLoopGuard(s) {
			t.Fatal("armed state must allow resume")
		}
		// ContinueLoop consumes the arm: a stale arm cannot resume again (note 9).
		consumed := continueLoopEffect(s)
		if continueLoopGuard(consumed) {
			t.Fatal("stale arm must block a second resume")
		}
		// Stop 1: pending user input pauses resume without leaving the mode.
		paused := s
		paused.PendingInput = true
		if continueLoopGuard(paused) {
			t.Fatal("pending input must pause resume")
		}
		if !paused.SessionOpened {
			t.Fatal("pending input must not leave the mode")
		}
		// Nudge cap (note 10).
		exhausted := s
		exhausted.NudgeCount = maxAutoresearchNudges
		if continueLoopGuard(exhausted) {
			t.Fatal("exhausted nudge budget must block resume")
		}
		// Opaque budget stop (note 12): ends the mode; no resume can fire.
		stopped := budgetExhaustedEffect(s)
		if continueLoopGuard(stopped) || stopped.SessionOpened {
			t.Fatal("budget stop must end the mode and block resume")
		}
	})

	t.Run("branch-scoped clear (AR-BRANCH-SCOPED-CLEAR, xbS*)", func(t *testing.T) {
		s := openState()
		s.Sessions = append(s.Sessions, AutoresearchSession{Branch: "autoresearch/other", Closed: false})
		if !clearAutoresearchGuard(s, "autoresearch/other") {
			t.Fatal("clear guard must accept a branch with an open session")
		}
		if clearAutoresearchGuard(s, "autoresearch/nope") {
			t.Fatal("clear guard must reject a branch with no open session")
		}
		// Clearing another branch closes only that session (D2 fix).
		cleared := clearAutoresearchEffect(s, "autoresearch/other")
		if autoresearchHasOpenSessionOn(cleared, "autoresearch/other") {
			t.Fatal("cleared branch session must be closed")
		}
		if !autoresearchHasOpenSessionOn(cleared, "main") || !cleared.SessionOpened {
			t.Fatal("clearing another branch must leave the active session and mode untouched")
		}
		// Clearing the active branch stops the mode and disarms.
		clearedActive := clearAutoresearchEffect(s, "main")
		if clearedActive.SessionOpened || clearedActive.ArmedResume {
			t.Fatal("clearing the active branch must stop the mode and disarm")
		}
		if !autoresearchHasOpenSessionOn(clearedActive, "autoresearch/other") {
			t.Fatal("clearing the active branch must not touch other branches' sessions")
		}
	})

	t.Run("mode-off tool guards", func(t *testing.T) {
		s := openState()
		if !newSegmentGuard(s) {
			t.Fatal("newSegmentGuard must allow segment start with the mode on")
		}
		s = stopAutoresearchEffect(s)
		if initExperimentGuard(s) || updateNotesGuard(s) || runExperimentGuard(s, "r9") ||
			newSegmentGuard(s) || logExperimentGuard(s, "r9", AutoresearchKeep, nil, true) || continueLoopGuard(s) ||
			budgetExhaustedGuard(s) || stopAutoresearchGuard(s) {
			t.Fatal("all mode-gated guards must be false with the mode off")
		}
		// RunComplete is not mode-gated (note 13): a pending run completes after `off`.
		pending := openState()
		pending = stopAutoresearchEffect(runExperimentEffect(pending, "r1"))
		if !runCompleteGuard(pending, "r1") {
			t.Fatal("RunComplete must not be mode-gated")
		}
		if runCompleteGuard(pending, "missing") {
			t.Fatal("RunComplete guard must reject unknown ids")
		}
	})
}

// µPi: guards the effect functions against the Model.lean trace demos and
// their purity contract (Go effects must not mutate the input state's slices).
func TestAutoresearchEffectTraces(t *testing.T) {
	speccov.SatisfiesLeanClaim(t, "AR-BASELINE-STABLE:ebd0601aeb59")
	// Weak-witness note (honest scope): the AR-MODE-EXCLUSIVITY witness below
	// is single-trace/endpoint-only — it asserts TeamworkActive/SwarmActive
	// stay false across the happy-path trace rather than pinning the property
	// at every trace step.
	speccov.SatisfiesLeanClaim(t, "AR-MODE-EXCLUSIVITY:cf2899f4a0a2")

	t.Run("happy path", func(t *testing.T) {
		s := AutoresearchState{}
		s = startAutoresearchEffect(s, "minimize val_bpb")
		if !s.SessionOpened || s.Goal != "minimize val_bpb" {
			t.Fatalf("start effect: %+v", s)
		}
		s = initExperimentEffect(s, AutoresearchLower, arIntPtr(5))
		if s.MetricDirection != AutoresearchLower || s.MaxIterations == nil || *s.MaxIterations != 5 {
			t.Fatalf("init effect: %+v", s)
		}
		if len(s.Sessions) != 1 || s.Sessions[0].Branch != "" || s.Sessions[0].Closed {
			t.Fatalf("init effect must append one open session for the active branch: %+v", s.Sessions)
		}
		s = runExperimentEffect(s, "r1")
		if len(s.Runs) != 1 || s.Runs[0].Stage != AutoresearchStagePending || s.Runs[0].Segment != 0 {
			t.Fatalf("run effect: %+v", s.Runs)
		}
		if !s.ArmedResume {
			t.Fatal("run effect must arm resume")
		}
		s = runCompleteEffect(s, "r1", 0, arIntPtr(120))
		if s.Runs[0].Stage != AutoresearchStageCompleted || *s.Runs[0].ExitCode != 0 || *s.Runs[0].ParsedMetric != 120 {
			t.Fatalf("complete effect: %+v", s.Runs[0])
		}
		s = logExperimentEffect(s, "r1", AutoresearchKeep)
		if s.Runs[0].Stage != AutoresearchStageLogged || s.Runs[0].LogStatus != AutoresearchKeep {
			t.Fatalf("log effect: %+v", s.Runs[0])
		}
		s = continueLoopEffect(s)
		if s.ArmedResume || s.NudgeCount != 1 {
			t.Fatalf("continue effect: %+v", s)
		}
		s = updateNotesEffect(s, "try weight decay 0.1")
		if s.Notes != "try weight decay 0.1" {
			t.Fatalf("notes effect: %+v", s)
		}
		s = stopAutoresearchEffect(s)
		if s.SessionOpened || s.ArmedResume {
			t.Fatalf("stop effect: %+v", s)
		}
		if len(s.Runs) != 1 || len(s.Sessions) != 1 {
			t.Fatal("stop must keep the run ledger and session records (re-entry preserves the run count)")
		}
		// AR-MODE-EXCLUSIVITY (trace-level): no effect of an autoresearch run
		// activates Teamwork or Swarm; the flags stay off across the whole trace.
		if s.TeamworkActive || s.SwarmActive {
			t.Fatalf("autoresearch effects must never activate another mode: teamwork=%v swarm=%v", s.TeamworkActive, s.SwarmActive)
		}
	})

	t.Run("effects do not mutate the input state", func(t *testing.T) {
		s := openState()
		s = runExperimentEffect(s, "r1")
		before := s
		_ = runCompleteEffect(s, "r1", 0, arIntPtr(1))
		_ = logExperimentEffect(s, "r1", AutoresearchKeep)
		_ = clearAutoresearchEffect(s, "main")
		_ = initExperimentEffect(s, AutoresearchHigher, nil)
		if len(before.Runs) != len(s.Runs) || len(before.Sessions) != len(s.Sessions) {
			t.Fatalf("effects mutated the input state: before=%+v after=%+v", before, s)
		}
		for i := range s.Runs {
			if before.Runs[i] != s.Runs[i] {
				t.Fatalf("effects mutated a run row: %v vs %v", before.Runs[i], s.Runs[i])
			}
		}
	})

	t.Run("new segment is the only baseline writer", func(t *testing.T) {
		s := openState()
		if s.Baseline != "" {
			t.Fatal("fresh state has no baseline")
		}
		s = newSegmentEffect(s, "base123")
		if s.Segment != 1 || s.Baseline != "base123" {
			t.Fatalf("new segment effect: %+v", s)
		}
	})
}

// µPi: guards the /autoresearch argument classification (A0 anchor table §1:
// <goal> | empty | off | status | clear with elided tree flags).
func TestAutoresearchCommandClass(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{"minimize val_bpb", "start"},
		{"  Minimize loss  ", "start"},
		{"off", "stop"},
		{"OFF", "stop"},
		{"stop", "stop"},
		{"status", "status"},
		{"STATUS", "status"},
		{"clear", "clear"},
		{"clear --keep-tree", "clear"},
		{"clear --reset-tree", "clear"},
		{"", "empty"},
		{"   ", "empty"},
		{"offside", "start"}, // not a keyword
		{"plan", "plan"},
		{"PLAN", "plan"},
		{"plan faster search", "plan"},
		{"  plan   reduce latency  ", "plan"},
		{"plan\twith tab", "plan"},
		{"plan\nwith newline", "plan"},
		{"planning", "start"},
		{"planet", "start"},
	} {
		if got := parseAutoresearchCommandClass(tc.args); got != tc.want {
			t.Errorf("parseAutoresearchCommandClass(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestAutoresearchPlanMessage(t *testing.T) {
	required := []string{
		"Do NOT start /autoresearch yet.",
		"ask_question",
		"METRIC <name>=<value>",
		"lower",
		"higher",
		"max_iterations",
		"autoresearch/<slug>",
		"autoresearch.sh",
		"do NOT call `update_notes` during planning",
		"Once `/autoresearch <goal>` is started, call `update_notes`",
		"final confirmation",
	}

	emptyMsg := autoresearchPlanMessage("   ")
	if strings.Contains(emptyMsg, "for: ") {
		t.Fatalf("empty/whitespace idea should not include 'for: ': %q", emptyMsg)
	}
	for _, want := range required {
		if !strings.Contains(emptyMsg, want) {
			t.Fatalf("empty plan message missing %q:\n%s", want, emptyMsg)
		}
	}

	withIdea := autoresearchPlanMessage("  Reduce Latency  ")
	if !strings.Contains(withIdea, "for: Reduce Latency") {
		t.Fatalf("plan message with idea missing trimmed 'for: Reduce Latency': %q", withIdea)
	}
	for _, want := range required {
		if !strings.Contains(withIdea, want) {
			t.Fatalf("plan message with idea missing %q:\n%s", want, withIdea)
		}
	}
}

func TestAutoresearchCommandPlanDispatch(t *testing.T) {
	_, ctx, ctrl := autoresearchToolSetup(t, "")
	pi := extensiontest.NewFake()
	registerAutoresearchCommand(pi)

	if len(pi.RegisterCommandCalls) != 1 || pi.RegisterCommandCalls[0].Name != "autoresearch" {
		t.Fatalf("expected autoresearch command registration, got %+v", pi.RegisterCommandCalls)
	}
	cmd := pi.RegisterCommandCalls[0]
	if !strings.Contains(cmd.Options.Description, "plan") {
		t.Fatalf("command description %q should mention plan", cmd.Options.Description)
	}

	if err := cmd.Options.Handler(ctx, "plan   Reduce Latency"); err != nil {
		t.Fatalf("plan with idea failed: %v", err)
	}
	if err := cmd.Options.Handler(ctx, "PLAN"); err != nil {
		t.Fatalf("bare PLAN failed: %v", err)
	}
	if len(pi.SendUserMessageCalls) != 2 {
		t.Fatalf("SendUserMessageCalls = %d, want 2", len(pi.SendUserMessageCalls))
	}
	if got := pi.SendUserMessageCalls[0].Content; got != autoresearchPlanMessage("Reduce Latency") {
		t.Fatalf("first SendUserMessage content = %q, want %q", got, autoresearchPlanMessage("Reduce Latency"))
	}
	if got := pi.SendUserMessageCalls[1].Content; got != autoresearchPlanMessage("") {
		t.Fatalf("second SendUserMessage content = %q, want %q", got, autoresearchPlanMessage(""))
	}

	ctrl.mu.Lock()
	activeMode := ctrl.activeMode
	sessionOpened := ctrl.autoresearch != nil && ctrl.autoresearch.SessionOpened
	ctrl.mu.Unlock()
	if activeMode != "" || sessionOpened {
		t.Fatalf("plan must not open autoresearch mode: activeMode=%q sessionOpened=%v", activeMode, sessionOpened)
	}
	if blocked, reason := ctrl.checkAutoresearchAskQuestionToolCall("ask_question"); blocked {
		t.Fatalf("ask_question must remain unblocked during plan, got blocked: %q", reason)
	}

	if err := ctrl.startAutoresearch("minimize val_bpb"); err != nil {
		t.Fatalf("startAutoresearch failed: %v", err)
	}
	if err := cmd.Options.Handler(ctx, "plan another idea"); err == nil {
		t.Fatal("plan while autoresearch is active must return an error")
	}
	if len(pi.SendUserMessageCalls) != 2 {
		t.Fatalf("SendUserMessageCalls = %d, want 2 (must not send when active)", len(pi.SendUserMessageCalls))
	}
}

func arGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// arGitInitRepo creates a git repo with one commit (rev-parse needs a born
// HEAD, so the branch gate fixtures must not stay unborn).
func arGitInitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	arGit(t, dir, "init", "-b", "main")
	arGit(t, dir, "config", "user.email", "test@example.com")
	arGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	arGit(t, dir, "add", "seed.txt")
	arGit(t, dir, "commit", "-m", "seed")
	return dir
}

// µPi: guards the git branch gate (OMP ensureAutoresearchBranch git.ts:37-95
// mirror): autoresearch/* accepted, dirty off-branch refused, clean off-branch
// gets autoresearch/<slug>-<date> created and checked out, pure-jj refused,
// no-VCS warns and continues.
func TestAutoresearchBranchGate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	ctx := context.Background()

	t.Run("clean off-branch creates and checks out", func(t *testing.T) {
		dir := arGitInitRepo(t)
		branch, created, warn, err := ensureAutoresearchBranch(ctx, dir, "Minimize val_bpb!")
		if err != nil || !created || warn != "" {
			t.Fatalf("branch=%q created=%v warn=%q err=%v", branch, created, warn, err)
		}
		if !strings.HasPrefix(branch, "autoresearch/minimize-val-bpb-") {
			t.Fatalf("unexpected branch name %q", branch)
		}
		if got := strings.TrimSpace(arGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != branch {
			t.Fatalf("HEAD = %q, want %q", got, branch)
		}
	})

	t.Run("already on autoresearch branch is accepted", func(t *testing.T) {
		dir := arGitInitRepo(t)
		arGit(t, dir, "checkout", "-b", "autoresearch/exists")
		branch, created, _, err := ensureAutoresearchBranch(ctx, dir, "goal")
		if err != nil || created || branch != "autoresearch/exists" {
			t.Fatalf("branch=%q created=%v err=%v", branch, created, err)
		}
	})

	t.Run("dirty off-branch is refused", func(t *testing.T) {
		dir := arGitInitRepo(t)
		if err := os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := ensureAutoresearchBranch(ctx, dir, "goal"); err == nil {
			t.Fatal("dirty off-branch must be refused")
		}
	})

	t.Run("pure jj is refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".jj"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := ensureAutoresearchBranch(ctx, dir, "goal"); err == nil {
			t.Fatal("pure-jj workspace must be refused")
		}
	})

	t.Run("no VCS warns and continues", func(t *testing.T) {
		dir := t.TempDir()
		branch, created, warn, err := ensureAutoresearchBranch(ctx, dir, "goal")
		if err != nil || created || branch != "" || warn == "" {
			t.Fatalf("branch=%q created=%v warn=%q err=%v", branch, created, warn, err)
		}
	})

	t.Run("empty workspace warns and continues", func(t *testing.T) {
		branch, created, warn, err := ensureAutoresearchBranch(ctx, "", "goal")
		if err != nil || created || branch != "" || warn == "" {
			t.Fatalf("branch=%q created=%v warn=%q err=%v", branch, created, warn, err)
		}
	})

	t.Run("branch name allocator suffixes", func(t *testing.T) {
		taken := map[string]bool{"autoresearch/g-20260101": true, "autoresearch/g-20260101-2": true}
		got := allocateAutoresearchBranchName("autoresearch/g-20260101", func(name string) bool { return taken[name] })
		if got != "autoresearch/g-20260101-3" {
			t.Fatalf("allocator = %q, want -3 suffix", got)
		}
		if got := allocateAutoresearchBranchName("autoresearch/free", func(string) bool { return false }); got != "autoresearch/free" {
			t.Fatalf("allocator = %q, want base", got)
		}
	})

	t.Run("slug", func(t *testing.T) {
		for in, want := range map[string]string{
			"Minimize val_bpb!": "minimize-val-bpb",
			"  ??  ":            "experiment",
			"abc":               "abc",
		} {
			if got := autoresearchSlug(in); got != want {
				t.Errorf("autoresearchSlug(%q) = %q, want %q", in, got, want)
			}
		}
	})
}

// µPi: guards artifact persistence round-trip (board.json + RESULTS.md,
// writeAtomicFile pattern) including the optional cap and parsed metric.
func TestAutoresearchPersistenceRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := &AutoresearchState{
		SessionOpened:   true,
		Goal:            "minimize val_bpb",
		MetricDirection: AutoresearchLower,
		MaxIterations:   arIntPtr(0), // cap of zero must survive the round trip (not nil)
		Segment:         2,
		Runs: []AutoresearchRun{
			{ID: "r1", Segment: 1, Stage: AutoresearchStageLogged, ExitCode: arIntPtr(0), ParsedMetric: arIntPtr(120), LogStatus: AutoresearchKeep},
			{ID: "r2", Segment: 2, Stage: AutoresearchStagePending},
		},
		Baseline:     "abc123",
		Notes:        "try weight decay",
		ArmedResume:  true,
		NudgeCount:   1,
		Sessions:     []AutoresearchSession{{Branch: "autoresearch/x", Closed: false}},
		ActiveBranch: "autoresearch/x",
	}
	if err := writeAutoresearchArtifacts(dir, st); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, ok := readAutoresearchBoard(dir)
	if !ok {
		t.Fatal("readAutoresearchBoard failed")
	}
	if !reflect.DeepEqual(got, st) {
		t.Fatalf("round trip mismatch:\n got=%+v\nwant=%+v", got, st)
	}
	md, err := os.ReadFile(filepath.Join(dir, "RESULTS.md"))
	if err != nil {
		t.Fatalf("RESULTS.md: %v", err)
	}
	for _, want := range []string{"minimize val_bpb", "try weight decay", "| r1 |", "abc123", "autoresearch/x"} {
		if !strings.Contains(string(md), want) {
			t.Fatalf("RESULTS.md missing %q:\n%s", want, md)
		}
	}
}

// µPi: M6 pair-atomic persistence carry-forward. board.json + RESULTS.md are
// two atomic writes, not atomic together: the view is written first and the
// board last, so a crash between them leaves the view ahead of a stale board,
// and an external edit or deletion can leave the view missing or stale. Any
// such divergence is healed on the next load: readAutoresearchBoard
// re-renders the view from the authoritative board. The two scenarios below
// simulate the resulting missing/stale view states directly (they do not
// reproduce a real mid-write crash).
func TestAutoresearchArtifactPairHeal(t *testing.T) {
	dir := t.TempDir()
	st := &AutoresearchState{SessionOpened: true, Goal: "minimize val_bpb", MetricDirection: AutoresearchLower}
	if err := writeAutoresearchArtifacts(dir, st); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Simulated divergence 1: RESULTS.md missing while board.json is present
	// (e.g. deleted externally, or a write-order inversion that never landed
	// the view). The read heals it from the board.
	if err := os.Remove(filepath.Join(dir, "RESULTS.md")); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAutoresearchBoard(dir); !ok {
		t.Fatal("readAutoresearchBoard failed")
	}
	healed, err := os.ReadFile(filepath.Join(dir, "RESULTS.md"))
	if err != nil {
		t.Fatalf("RESULTS.md must be regenerated on read: %v", err)
	}
	if !strings.Contains(string(healed), "minimize val_bpb") {
		t.Fatalf("healed RESULTS.md missing the goal:\n%s", healed)
	}

	// Simulated divergence 2: RESULTS.md stale (an older state's view
	// survived). The read re-renders it from the authoritative board.
	st.Notes = "heal me"
	if err := writeAutoresearchArtifacts(dir, st); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "RESULTS.md"), []byte("# stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAutoresearchBoard(dir); !ok {
		t.Fatal("readAutoresearchBoard failed")
	}
	healed2, err := os.ReadFile(filepath.Join(dir, "RESULTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(healed2), "heal me") {
		t.Fatalf("stale RESULTS.md must be re-rendered from the board:\n%s", healed2)
	}
}

// µPi: guards the B1 command lifecycle on a headless controller: start opens
// the mode, restart is blocked, off stops the mode but keeps sessions and the
// run ledger, and a teamwork-active controller refuses the start
// (AR-MODE-EXCLUSIVITY).
func TestAutoresearchControllerLifecycle(t *testing.T) {
	speccov.SatisfiesLeanClaim(t, "AR-MODE-EXCLUSIVITY-START:cd3d7c54a5e1")

	c := &Controller{}
	if err := c.startAutoresearch("minimize val_bpb"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if c.activeMode != "autoresearch" || c.autoresearch == nil || !c.autoresearch.SessionOpened {
		t.Fatalf("start did not open the mode: activeMode=%q state=%+v", c.activeMode, c.autoresearch)
	}
	if err := c.startAutoresearch("other goal"); err == nil {
		t.Fatal("restart while on must be blocked")
	}

	// Simulate B2 session state, then stop: sessions and runs must survive.
	c.autoresearch.Sessions = []AutoresearchSession{{Branch: "autoresearch/x", Closed: false}}
	c.autoresearch.Runs = []AutoresearchRun{arRun("r1", 0, AutoresearchStageLogged)}
	c.stopAutoresearch("test")
	if c.activeMode != "" || c.autoresearch.SessionOpened {
		t.Fatalf("stop did not close the mode: activeMode=%q", c.activeMode)
	}
	if len(c.autoresearch.Sessions) != 1 || len(c.autoresearch.Runs) != 1 {
		t.Fatal("stop must keep sessions and the run ledger (StopAutoresearch semantics)")
	}

	// Mode exclusivity: an active teamwork session blocks the start.
	tw := &Controller{activeMode: "teamwork", teamwork: &teamworkState{snap: coding.TeamworkSnapshot{Active: true}}}
	if err := tw.startAutoresearch("goal"); err == nil {
		t.Fatal("start must be refused while teamwork is active (AR-MODE-EXCLUSIVITY)")
	}
	sw := &Controller{activeMode: "swarm", swarm: &swarmState{board: SwarmBoard{Active: true}}}
	if err := sw.startAutoresearch("goal"); err == nil {
		t.Fatal("start must be refused while swarm is active (AR-MODE-EXCLUSIVITY)")
	}

	// deactivateOtherModes teardown path must handle autoresearch.
	teardown := &Controller{activeMode: "autoresearch", autoresearch: &AutoresearchState{SessionOpened: true}}
	teardown.deactivateOtherModes("goal")
	if teardown.activeMode != "" || teardown.autoresearch.SessionOpened {
		t.Fatal("deactivateOtherModes must stop autoresearch")
	}
}

// TestAutoresearchPlateauEscalation covers the slice G1 additions (Model.lean
// note 16/17): the plateau streak, the escalate guard/effect, and the
// justification keep-gate. Guards: plateauStreak folds from the LEDGER TAIL of
// the CURRENT segment (a trailing streak must not count runs past a keep);
// escalate requires directions at plateau and disarms like `off`; a keep that
// does not STRICTLY improve the direction-aware best metric needs a
// justification (a tie is not an improvement, T2 finding M1).
func TestAutoresearchPlateauEscalation(t *testing.T) {
	// spec-coverage (G5): the streak mechanism (ledger-local fold) and the
	// direction-aware best-metric fold. Calls stay at the top level (runtime
	// catalog records t.Name(); subtest names would be dangling by
	// construction). The non-terminal half of the plateau row and the
	// escalation tool path are witnessed by TestAutoresearchBeforeSettleTable
	// / TestAutoresearchEscalateTool and the fixture differential.
	speccov.SatisfiesLeanClaim(t, "AR-PLATEAU-LEDGER_LOCAL:28dfe250a1cb")
	speccov.SatisfiesLeanClaim(t, "AR-BEST-METRIC:64c015ef546e")
	arLogged := func(id string, segment int, status AutoresearchLogStatus, metric *int) AutoresearchRun {
		return AutoresearchRun{ID: id, Segment: segment, Stage: AutoresearchStageLogged, LogStatus: status, ParsedMetric: metric}
	}
	arStr := func(s string) *string { return &s }
	base := AutoresearchState{SessionOpened: true, Goal: "g", MetricDirection: AutoresearchLower}
	lower := func(v int) *int { return &v }

	t.Run("plateauStreak folds from the ledger tail", func(t *testing.T) {
		s := base
		s.Segment = 1
		s.Runs = []AutoresearchRun{
			arLogged("old", 0, AutoresearchDiscard, lower(9)),            // other segment: skipped
			arLogged("c", 1, AutoresearchCrash, lower(9)),                // trailing streak: 3
			arLogged("d", 1, AutoresearchDiscard, lower(9)),              //               2
			arLogged("k", 1, AutoresearchKeep, lower(1)),                 // keep: stop
			arLogged("b", 1, AutoresearchDiscard, lower(9)),              // past the keep: NOT counted
			{ID: "pending", Segment: 1, Stage: AutoresearchStagePending}, // not logged: skipped
		}
		if got := plateauStreak(s); got != 1 {
			t.Fatalf("plateauStreak = %d, want 1 (tail fold stops at the keep)", got)
		}
		s.Runs = s.Runs[:3]
		if got := plateauStreak(s); got != 2 {
			t.Fatalf("plateauStreak = %d, want 2 (other-segment run skipped)", got)
		}
		// None (only direct construction) counts as != keep.
		noStatus := arLogged("n", 1, "", nil)
		noStatus.LogStatus = ""
		s.Runs = append(s.Runs[:3], noStatus)
		if got := plateauStreak(s); got != 3 {
			t.Fatalf("plateauStreak = %d, want 3 (no status counts as != keep)", got)
		}
	})

	t.Run("escalate guard requires directions at plateau", func(t *testing.T) {
		if !escalateGuard(base, nil) {
			t.Fatal("escalation below the plateau threshold passes without directions")
		}
		if !escalateGuard(base, []string{"a"}) {
			t.Fatal("escalation with directions passes")
		}
		s := base
		s.Segment = 1
		s.Runs = []AutoresearchRun{arLogged("a", 1, AutoresearchDiscard, nil), arLogged("b", 1, AutoresearchCrash, nil), arLogged("c", 1, AutoresearchChecksFailed, nil)}
		if plateauStreak(s) < plateauThreshold {
			t.Fatal("test precondition: three non-keep logged runs must be at plateau")
		}
		if escalateGuard(s, nil) {
			t.Fatal("escalation at plateau without directions must be blocked")
		}
		if !escalateGuard(s, []string{"a"}) {
			t.Fatal("escalation at plateau with directions must pass")
		}
		if escalateGuard(AutoresearchState{}, nil) {
			t.Fatal("escalateGuard must be false with the mode off")
		}
	})

	t.Run("escalate effect is terminal and surveyed", func(t *testing.T) {
		s := base
		s.Segment = 1
		s.ArmedResume = true
		s.PendingInput = true
		s.Runs = []AutoresearchRun{arLogged("a", 1, AutoresearchDiscard, lower(5))}
		s.Sessions = []AutoresearchSession{{Branch: "autoresearch/x", Closed: false}}
		before := s
		out := escalateEffect(s, "stuck on the parser", []string{"sweep grammar"})
		if out.SessionOpened || out.ArmedResume {
			t.Fatal("escalateEffect must turn the mode off and disarm the resume (T1 finding M1)")
		}
		if len(out.Escalations) != 1 || out.Escalations[0].Summary != "stuck on the parser" ||
			len(out.Escalations[0].Directions) != 1 || out.Escalations[0].Directions[0] != "sweep grammar" {
			t.Fatalf("escalateEffect must append the surveyed record: %+v", out.Escalations)
		}
		// Runs and session records stay for re-entry; the input state is
		// untouched (the append copies the record slice).
		if len(out.Runs) != 1 || out.Runs[0].ID != "a" || len(out.Sessions) != 1 || out.Sessions[0].Branch != "autoresearch/x" {
			t.Fatal("escalateEffect must leave the ledger and sessions untouched")
		}
		if before.Escalations != nil || before.SessionOpened != true {
			t.Fatal("escalateEffect must not mutate the input state")
		}
	})

	t.Run("keep-gate justification (note 17)", func(t *testing.T) {
		completed := func(id string, segment int, metric int) AutoresearchRun {
			return AutoresearchRun{ID: id, Segment: segment, Stage: AutoresearchStageCompleted, ExitCode: lower(0), ParsedMetric: lower(metric)}
		}
		// The first keep of the ledger needs no justification (no prior kept
		// run with a parsed metric — nothing to improve on).
		s := AutoresearchState{SessionOpened: true, MetricDirection: AutoresearchLower, Segment: 0}
		s.Runs = []AutoresearchRun{completed("r1", 0, 5)}
		if !logExperimentGuard(s, "r1", AutoresearchKeep, nil, true) {
			t.Fatal("the first keep must pass without a justification")
		}
		// Lower direction: a TIE at the best (5) is not an improvement.
		s2 := AutoresearchState{SessionOpened: true, MetricDirection: AutoresearchLower, Segment: 1}
		s2.Runs = []AutoresearchRun{arLogged("r1", 0, AutoresearchKeep, lower(5)), completed("r2", 1, 5)}
		if logExperimentGuard(s2, "r2", AutoresearchKeep, nil, true) {
			t.Fatal("a tie at the best metric must be blocked without a justification")
		}
		if !logExperimentGuard(s2, "r2", AutoresearchKeep, arStr("tie at best, simpler code"), true) {
			t.Fatal("a tie WITH a justification must pass")
		}
		// some "" is present (Lean Option semantics: distinct from none).
		if !logExperimentGuard(s2, "r2", AutoresearchKeep, arStr(""), true) {
			t.Fatal(`some empty-string justification is present (Lean some "" semantics) and must pass`)
		}
		// Strict improvement passes without a justification.
		s3 := s2
		s3.Runs = append([]AutoresearchRun(nil), s2.Runs...)
		s3.Runs[1] = completed("r2", 1, 4)
		if !logExperimentGuard(s3, "r2", AutoresearchKeep, nil, true) {
			t.Fatal("a strict improvement (lower 4 < best 5) must pass without a justification")
		}
		// Higher direction: strictness folds the other way (best < m).
		s4 := AutoresearchState{SessionOpened: true, MetricDirection: AutoresearchHigher, Segment: 0}
		s4.Runs = []AutoresearchRun{arLogged("r1", 0, AutoresearchKeep, arIntPtr(7)),
			{ID: "r2", Stage: AutoresearchStageCompleted, ExitCode: arIntPtr(0), ParsedMetric: arIntPtr(9)}}
		if !logExperimentGuard(s4, "r2", AutoresearchKeep, nil, true) {
			t.Fatal("higher direction: 9 > best 7 must pass without a justification")
		}
		s4.Runs[1] = AutoresearchRun{ID: "r2", Stage: AutoresearchStageCompleted, ExitCode: arIntPtr(0), ParsedMetric: arIntPtr(7)}
		if logExperimentGuard(s4, "r2", AutoresearchKeep, nil, true) {
			t.Fatal("higher direction: a tie at best 7 must be blocked without a justification")
		}
		// bestMetric folds direction-aware over kept runs with parsed metrics.
		best, ok := autoresearchBestMetric(AutoresearchState{MetricDirection: AutoresearchHigher,
			Runs: []AutoresearchRun{arLogged("a", 0, AutoresearchKeep, arIntPtr(3)), arLogged("b", 0, AutoresearchDiscard, arIntPtr(99)), arLogged("c", 0, AutoresearchKeep, arIntPtr(7))}})
		if !ok || best != 7 {
			t.Fatalf("bestMetric(higher) = %d/%v, want 7/true", best, ok)
		}
		_, ok = autoresearchBestMetric(AutoresearchState{Runs: []AutoresearchRun{arLogged("a", 0, AutoresearchDiscard, arIntPtr(1))}})
		if ok {
			t.Fatal("bestMetric must be none when no kept run has a parsed metric")
		}
	})
}

// TestAutoresearchEscalateEffectCopiesDirections guards the G1 fix-commit M1:
// escalateEffect must NOT alias the caller's directions slice. The recorded
// escalation stores a copy, so mutating the caller's slice (or its elements)
// after the call cannot change what the state persists — a shared backing
// array would let a later caller edit corrupt the recorded survey.
func TestAutoresearchEscalateEffectCopiesDirections(t *testing.T) {
	dirs := []string{"sweep grammar", "shrink the eval"}
	out := escalateEffect(AutoresearchState{SessionOpened: true}, "stuck", dirs)
	if len(out.Escalations) != 1 {
		t.Fatalf("want one escalation, got %d", len(out.Escalations))
	}
	dirs[0] = "mutated after the call"
	dirs[1] = "also mutated"
	if out.Escalations[0].Directions[0] != "sweep grammar" || out.Escalations[0].Directions[1] != "shrink the eval" {
		t.Fatalf("recorded escalation aliases the caller's directions slice: %v", out.Escalations[0].Directions)
	}
	// Appending through the original slice must not grow the record either.
	dirs = append(dirs, "extra")
	if len(out.Escalations[0].Directions) != 2 || dirs[2] != "extra" {
		t.Fatalf("recorded escalation grew with the caller's append: %v", out.Escalations[0].Directions)
	}
}

// TestAutoresearchOracleKeywordWithoutValueErrors guards the G1 fix-commit
// M2: the oracle decoder must hard-error on a keyword PRESENT WITHOUT VALUE
// (e.g. a trailing :justification), mirroring SpecOracle.lean fieldOptStr
// ("has no value"). A malformed event must never silently decode as absent
// (none) — that would mask a malformed fixture instead of failing the
// differential.
func TestAutoresearchOracleKeywordWithoutValueErrors(t *testing.T) {
	if _, err := oracleArgOptString(specsexp.List{specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"), specsexp.Keyword("status"), specsexp.Symbol("keep"),
		specsexp.Keyword("justification")}, "justification"); err == nil || !strings.Contains(err.Error(), "has no value") {
		t.Fatalf("dangling :justification must be a 'has no value' error, got %v", err)
	}
	// End to end through the oracle step: the malformed event errors instead
	// of stepping with a silently-absent justification.
	st := AutoresearchState{SessionOpened: true, MetricDirection: AutoresearchLower}
	st.Runs = []AutoresearchRun{{ID: "r1", Segment: 0, Stage: AutoresearchStageCompleted, ExitCode: intPtr(0), ParsedMetric: intPtr(1)}}
	_, err := autoresearchOracleStep(st, specsexp.List{specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"), specsexp.Keyword("status"), specsexp.Symbol("keep"),
		specsexp.Keyword("justification")}, nil)
	if err == nil || !strings.Contains(err.Error(), "has no value") {
		t.Fatalf("oracle step must reject the dangling keyword, got %v", err)
	}
	// Absent keyword still decodes as none (the fix must not over-error).
	v, err := oracleArgOptString(specsexp.List{specsexp.Symbol("LogExperiment")}, "justification")
	if v != nil || err != nil {
		t.Fatalf("absent :justification must decode as nil/nil, got %v/%v", v, err)
	}
}

// TestAutoresearchLogExperimentJudgeApproved guards the judgeApproved gate on
// logExperimentGuard and the LogExperiment oracle step (:judgeApproved opt bool).
func TestAutoresearchLogExperimentJudgeApproved(t *testing.T) {
	st := AutoresearchState{
		SessionOpened:   true,
		MetricDirection: AutoresearchLower,
		Segment:         0,
		Runs: []AutoresearchRun{
			{ID: "r0", Segment: 0, Stage: AutoresearchStageLogged, ExitCode: intPtr(0), ParsedMetric: intPtr(10), LogStatus: AutoresearchKeep},
			{ID: "r1", Segment: 0, Stage: AutoresearchStageCompleted, ExitCode: intPtr(0), ParsedMetric: intPtr(5)},
		},
	}

	// Clean, strictly improving, justified keep is still blocked when judgeApproved == false.
	justification := "justified"
	if logExperimentGuard(st, "r1", AutoresearchKeep, &justification, false) {
		t.Fatal("keep must be blocked when judgeApproved is false even when clean, improving, and justified")
	}
	if !logExperimentGuard(st, "r1", AutoresearchKeep, nil, true) {
		t.Fatal("keep must pass when judgeApproved is true on a clean improving run")
	}

	// Non-keep statuses are not blocked by judgeApproved == false.
	for _, status := range []AutoresearchLogStatus{AutoresearchDiscard, AutoresearchCrash, AutoresearchChecksFailed} {
		if !logExperimentGuard(st, "r1", status, nil, false) {
			t.Fatalf("%s must be allowed when judgeApproved is false", status)
		}
	}

	toState := specsexp.List{specsexp.Symbol("State")}

	// Oracle: :judgeApproved false blocks keep and allows discard.
	out, err := autoresearchOracleStep(st, specsexp.List{
		specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"),
		specsexp.Keyword("status"), specsexp.Symbol("keep"),
		specsexp.Keyword("judgeApproved"), specsexp.Bool(false),
	}, toState)
	if err != nil {
		t.Fatalf("oracle keep with :judgeApproved false unexpected error: %v", err)
	}
	if b, ok := out.(specsexp.Bool); !ok || bool(b) {
		t.Fatalf("oracle keep with :judgeApproved false = %v, want Bool(false)", out)
	}

	out, err = autoresearchOracleStep(st, specsexp.List{
		specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"),
		specsexp.Keyword("status"), specsexp.Symbol("discard"),
		specsexp.Keyword("judgeApproved"), specsexp.Bool(false),
	}, toState)
	if err != nil {
		t.Fatalf("oracle discard with :judgeApproved false unexpected error: %v", err)
	}
	if head, ok := oracleTermHeadSymbol(out); !ok || head != "AutoresearchState" {
		t.Fatalf("oracle discard with :judgeApproved false = %v, want AutoresearchState", out)
	}

	// Oracle: omitting :judgeApproved defaults to true (keep succeeds).
	out, err = autoresearchOracleStep(st, specsexp.List{
		specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"),
		specsexp.Keyword("status"), specsexp.Symbol("keep"),
	}, toState)
	if err != nil {
		t.Fatalf("oracle keep with omitted :judgeApproved unexpected error: %v", err)
	}
	if head, ok := oracleTermHeadSymbol(out); !ok || head != "AutoresearchState" {
		t.Fatalf("oracle keep with omitted :judgeApproved = %v, want AutoresearchState", out)
	}

	// Oracle: dangling or non-bool :judgeApproved errors cleanly.
	if _, err := autoresearchOracleStep(st, specsexp.List{
		specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"),
		specsexp.Keyword("status"), specsexp.Symbol("keep"),
		specsexp.Keyword("judgeApproved"),
	}, toState); err == nil || !strings.Contains(err.Error(), "has no value") {
		t.Fatalf("dangling :judgeApproved must error with 'has no value', got %v", err)
	}
	if _, err := autoresearchOracleStep(st, specsexp.List{
		specsexp.Symbol("LogExperiment"),
		specsexp.Keyword("runId"), specsexp.String("r1"),
		specsexp.Keyword("status"), specsexp.Symbol("keep"),
		specsexp.Keyword("judgeApproved"), specsexp.String("false"),
	}, toState); err == nil || !strings.Contains(err.Error(), "must be a boolean") {
		t.Fatalf("non-bool :judgeApproved must error with 'must be a boolean', got %v", err)
	}
}
