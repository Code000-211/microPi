package workflows

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/extensiontest"
	"github.com/MichaelKinsy/PiG/internal/speccov"
)

// µPi B3: settle-loop tests for the autoresearch continuation hook. They pin
// the model's decision table (Model.lean continueLoopGuard + notes 7, 9, 10,
// 12) and the carry-forward fixes M4/M5/M8/M9.

func arSettleEvent(outcome extension.AgentActivityOutcome, entries ...extension.SessionBoundaryDraft) *extension.AgentBeforeSettleEvent {
	return &extension.AgentBeforeSettleEvent{
		BoundaryState: extension.BoundaryState{
			Outcome: outcome,
			Entries: entries,
		},
	}
}

// arArmSettleState arms the resume the way the B2 tools do (init/run/log arm
// via their effects; completed-unlogged runs arm on the completion path) and
// makes the mode active, so the settle hook's guard sees a live loop.
func arArmSettleState(ctrl *Controller) {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	if ctrl.autoresearch == nil {
		ctrl.autoresearch = &AutoresearchState{MetricDirection: AutoresearchLower, ActiveBranch: "autoresearch/test"}
	}
	st := *ctrl.autoresearch
	st.SessionOpened = true
	st.ArmedResume = true
	ctrl.autoresearch = &st
	ctrl.activeMode = "autoresearch"
}

func arSettleMutate(ctrl *Controller, fn func(st *AutoresearchState)) {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	if ctrl.autoresearch == nil {
		ctrl.autoresearch = &AutoresearchState{}
	}
	st := *ctrl.autoresearch
	fn(&st)
	ctrl.autoresearch = &st
}

// arState snapshots the autoresearch state without leaking the lock.
func arState(ctrl *Controller) AutoresearchState {
	ctrl.mu.Lock()
	defer ctrl.mu.Unlock()
	if ctrl.autoresearch == nil {
		return AutoresearchState{}
	}
	return *ctrl.autoresearch
}

// TestAutoresearchBeforeSettleTable drives onAutoresearchBeforeSettle through
// the guard's decision table: continue when armed (consuming the arm and
// bumping the nudge), quiet on the Stop 1/2/4 and nudge-cap paths, and the
// M8 settle-path cap backstop.
func TestAutoresearchBeforeSettleTable(t *testing.T) {
	// spec-coverage (B5): the decision-table cases below pin the settle hook
	// against continueLoopGuard (Model.lean notes 7, 9, 10, 12); calls stay at
	// the top level (runtime catalog records t.Name()).
	speccov.SatisfiesLeanClaim(t, "AR-RESUME-ARMED:d5793af8f9b5")
	speccov.SatisfiesLeanClaim(t, "AR-NUDGE-BOUNDED:06a819cff7d3")
	speccov.SatisfiesLeanClaim(t, "AR-CAP-BOUNDED:239f3f20568a")
	cases := []struct {
		name        string
		outcome     extension.AgentActivityOutcome
		wantHandled bool
		setup       func(t *testing.T, ctrl *Controller)
		check       func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult)
	}{
		{
			name:    "mode off no-ops",
			outcome: extension.AgentActivityCompleted,
			setup:   func(t *testing.T, ctrl *Controller) {},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if ctrl.activeMode != "" {
					t.Fatalf("activeMode = %q, want untouched", ctrl.activeMode)
				}
			},
		},
		{
			name:    "state present but mode flag off no-ops",
			outcome: extension.AgentActivityCompleted,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				ctrl.mu.Lock()
				ctrl.activeMode = ""
				ctrl.mu.Unlock()
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if !arState(ctrl).ArmedResume {
					t.Fatal("arm must survive untouched when the mode flag is off")
				}
			},
		},
		{
			name:        "armed continues: consume arm, bump nudge, inject hidden nudge",
			outcome:     extension.AgentActivityCompleted,
			wantHandled: true,
			setup:       func(t *testing.T, ctrl *Controller) { arArmSettleState(ctrl) },
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if res.Continue == nil || !*res.Continue {
					t.Fatal("continue must be proposed")
				}
				if res.Entries == nil || len(*res.Entries) == 0 {
					t.Fatal("entries must be proposed")
				}
				last := (*res.Entries)[len(*res.Entries)-1]
				if last.Type != extension.SessionBoundaryDraftCustomMessage ||
					last.CustomType != autoresearchContinueCustomType || last.Display {
					t.Fatalf("unexpected nudge draft %+v", last)
				}
				content, _ := last.Content.(string)
				if content == "" {
					t.Fatal("nudge content empty")
				}
				st := arState(ctrl)
				if st.ArmedResume {
					t.Fatal("arm must be consumed (note 9: one resume per arming)")
				}
				if st.NudgeCount != 1 || !st.SessionOpened {
					t.Fatalf("state after continue = %+v, want nudge 1, session open", st)
				}
				// The effect must be persisted (board.json mirrors the state).
				board, ok := readAutoresearchBoard(ctrl.autoresearchRunDir())
				if !ok || board.NudgeCount != 1 {
					t.Fatalf("persisted board = %+v (ok=%v)", board, ok)
				}
			},
		},
		{
			name:        "existing entries preserved before the nudge",
			outcome:     extension.AgentActivityCompleted,
			wantHandled: true,
			setup:       func(t *testing.T, ctrl *Controller) { arArmSettleState(ctrl) },
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				entries := *res.Entries
				if len(entries) != 2 || entries[0].CustomType != "pre-existing" {
					t.Fatalf("entries = %+v, want the pre-existing draft first", entries)
				}
			},
		},
		{
			name:    "unarmed quiet (Stop 4)",
			outcome: extension.AgentActivityCompleted,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				arSettleMutate(ctrl, func(st *AutoresearchState) { st.ArmedResume = false })
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if arState(ctrl).NudgeCount != 0 {
					t.Fatal("a quiet settle must not bump the nudge counter")
				}
			},
		},
		{
			name:    "nudge cap stops continuation, mode stays on (note 10)",
			outcome: extension.AgentActivityCompleted,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				arSettleMutate(ctrl, func(st *AutoresearchState) { st.NudgeCount = maxAutoresearchNudges })
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				st := arState(ctrl)
				// The guard blocks at the cap BEFORE the effect runs, so neither
				// the counter nor the arm is consumed (stale-armed, note 9).
				if st.NudgeCount != maxAutoresearchNudges || !st.ArmedResume {
					t.Fatalf("state = %+v, want nudge cap held and arm untouched", st)
				}
				if ctrl.activeMode != "autoresearch" {
					t.Fatalf("activeMode = %q, want the mode to stay on at the nudge cap", ctrl.activeMode)
				}
			},
		},
		{
			name:        "second nudge still fires below the cap",
			outcome:     extension.AgentActivityCompleted,
			wantHandled: true,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				arSettleMutate(ctrl, func(st *AutoresearchState) { st.NudgeCount = maxAutoresearchNudges - 1 })
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if arState(ctrl).NudgeCount != maxAutoresearchNudges {
					t.Fatalf("nudge = %d, want %d", arState(ctrl).NudgeCount, maxAutoresearchNudges)
				}
			},
		},
		{
			// Guards the AR-PLATEAU-LEDGER_LOCAL non-terminal half AT THE HOOK:
			// any plateau-terminal regression in onAutoresearchBeforeSettle (a
			// branch that reads plateauStreak to stop the loop) must fail this
			// case. Plateau conditions escalation only; it never terminates
			// (tenet 3). Armed, at streak == threshold, cap NOT reached — the
			// plateau-continue-ok semantics (nudge 0->1) on the Go hook side.
			name:        "plateau is not terminal: armed continue at plateauStreak >= threshold",
			outcome:     extension.AgentActivityCompleted,
			wantHandled: true,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				arSettleMutate(ctrl, func(st *AutoresearchState) {
					st.Segment = 1
					st.Runs = []AutoresearchRun{
						{ID: "a", Segment: 1, Stage: AutoresearchStageLogged, LogStatus: AutoresearchDiscard},
						{ID: "b", Segment: 1, Stage: AutoresearchStageLogged, LogStatus: AutoresearchDiscard},
						{ID: "c", Segment: 1, Stage: AutoresearchStageLogged, LogStatus: AutoresearchCrash},
					}
				})
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				// The continue path never touches the ledger, so the streak is
				// still the seeded one: the precondition held at the decision.
				if got := plateauStreak(arState(ctrl)); got < plateauThreshold {
					t.Fatalf("plateauStreak = %d, want >= %d (precondition must hold at the hook decision)", got, plateauThreshold)
				}
				if res.Continue == nil || !*res.Continue {
					t.Fatal("the hook must CONTINUE at plateau (plateau is a stimulus, not a terminal)")
				}
				st := arState(ctrl)
				if !st.SessionOpened || st.ArmedResume || st.NudgeCount != 1 {
					t.Fatalf("state after the plateau continue = %+v, want session open, arm consumed, nudge 0->1", st)
				}
			},
		},
		{
			name:    "budget stop blocks the resume (note 12)",
			outcome: extension.AgentActivityCompleted,
			setup: func(t *testing.T, ctrl *Controller) {
				arArmSettleState(ctrl)
				arSettleMutate(ctrl, func(st *AutoresearchState) { st.BudgetStop = true })
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if arState(ctrl).NudgeCount != 0 {
					t.Fatal("budget stop must block continuation entirely")
				}
			},
		},
		{
			name:    "aborted settle is quiet",
			outcome: extension.AgentActivityAborted,
			setup:   func(t *testing.T, ctrl *Controller) { arArmSettleState(ctrl) },
			check:   func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {},
		},
		{
			name:    "error settle is quiet",
			outcome: extension.AgentActivityError,
			setup:   func(t *testing.T, ctrl *Controller) { arArmSettleState(ctrl) },
			check:   func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {},
		},
		{
			name:    "M8 settle path: cap reached auto-offs the mode, clears activeMode, detaches tools",
			outcome: extension.AgentActivityCompleted,
			setup: func(t *testing.T, ctrl *Controller) {
				pi := &fakeToolSyncAPI{}
				ctrl.mu.Lock()
				ctrl.pi = pi
				ctrl.mu.Unlock()
				if err := ctrl.startAutoresearch("minimize val"); err != nil {
					t.Fatal(err)
				}
				capVal := 1
				arSettleMutate(ctrl, func(st *AutoresearchState) {
					st.MaxIterations = &capVal
					st.Runs = []AutoresearchRun{
						{ID: "r1", Segment: 0, Stage: AutoresearchStageLogged, LogStatus: AutoresearchKeep},
					}
				})
			},
			check: func(t *testing.T, ctrl *Controller, res extension.AgentBeforeSettleEventResult) {
				if arState(ctrl).SessionOpened {
					t.Fatal("cap backstop must stop the mode (Stop 2)")
				}
				if ctrl.activeMode != "" {
					t.Fatalf("activeMode = %q, want cleared (M8 settle path)", ctrl.activeMode)
				}
				// Tools must be detached in the same step as the mode clear.
				pi, ok := ctrl.pi.(*fakeToolSyncAPI)
				if !ok {
					t.Fatal("test wiring missing")
				}
				for _, name := range []string{"init_experiment", "run_experiment", "log_experiment", "update_notes"} {
					if containsString(pi.active, name) {
						t.Fatalf("tool %s still active after the cap backstop", name)
					}
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ctx, ctrl := autoresearchToolSetup(t, "")
			var evt *extension.AgentBeforeSettleEvent
			if tc.name == "existing entries preserved before the nudge" {
				evt = arSettleEvent(tc.outcome, extension.SessionBoundaryDraft{
					Type:       extension.SessionBoundaryDraftCustomMessage,
					CustomType: "pre-existing",
				})
			} else {
				evt = arSettleEvent(tc.outcome)
			}
			tc.setup(t, ctrl)

			res, handled := ctrl.onAutoresearchBeforeSettle(ctx, evt)
			if handled != tc.wantHandled {
				t.Fatalf("handled = %v, want %v", handled, tc.wantHandled)
			}
			tc.check(t, ctrl, res)
		})
	}

	// Pending user input needs the live session queue, so it runs outside the
	// table (the setup closure has no *coding.Session handle).
	t.Run("pending user input pauses the resume, mode stays on (Stop 1)", func(t *testing.T) {
		sess, ctx, ctrl := autoresearchToolSetup(t, "")
		arArmSettleState(ctrl)
		sess.QueueFollowUp("user typing mid-run", nil)
		if _, handled := ctrl.onAutoresearchBeforeSettle(ctx, arSettleEvent(extension.AgentActivityCompleted)); handled {
			t.Fatal("pending user input must block the resume (Stop 1)")
		}
		st := arState(ctrl)
		if !st.SessionOpened || !st.ArmedResume {
			t.Fatalf("Stop 1 is non-terminal: state = %+v, want mode on and arm kept", st)
		}
		if ctrl.activeMode != "autoresearch" {
			t.Fatalf("activeMode = %q, want the mode to stay on", ctrl.activeMode)
		}
	})

	t.Run("nil event no-ops", func(t *testing.T) {
		_, ctx, ctrl := autoresearchToolSetup(t, "")
		arArmSettleState(ctrl)
		if _, handled := ctrl.onAutoresearchBeforeSettle(ctx, nil); handled {
			t.Fatal("nil event must no-op")
		}
	})
}

// TestAutoresearchBudgetStopOneWay pins note 12: the opaque budget stop is
// one-way. budgetExhaustedEffect records the flag permanently; after a
// re-entry the tools work again (guard is sessionOpened) but the loop can
// never resume.
func TestAutoresearchBudgetStopOneWay(t *testing.T) {
	_, _, ctrl := autoresearchToolSetup(t, "")
	pi := &fakeToolSyncAPI{}
	ctrl.mu.Lock()
	ctrl.pi = pi
	ctrl.mu.Unlock()
	if err := ctrl.startAutoresearch("minimize val"); err != nil {
		t.Fatal(err)
	}

	ctrl.autoresearchBudgetStop("cost cap")
	st := arState(ctrl)
	if !st.BudgetStop || st.SessionOpened {
		t.Fatalf("state = %+v, want budgetExhausted recorded and session closed", st)
	}
	if ctrl.activeMode != "" {
		t.Fatalf("activeMode = %q, want cleared", ctrl.activeMode)
	}
	for _, name := range []string{"init_experiment", "run_experiment", "log_experiment", "update_notes"} {
		if containsString(pi.active, name) {
			t.Fatalf("tool %s still active after the budget stop", name)
		}
	}

	// Re-entry (StartAutoresearch) restores the tools — its guard is
	// sessionOpened — but the loop must stay stopped forever (note 12).
	if err := ctrl.startAutoresearch("second attempt"); err != nil {
		t.Fatal(err)
	}
	st = arState(ctrl)
	if !st.SessionOpened || !st.BudgetStop {
		t.Fatalf("state = %+v, want session reopened and budget stop kept", st)
	}
	if !initExperimentGuard(st) {
		t.Fatal("tools must work again after re-entry")
	}
	// Arm the resume the way a tool would; the settle hook must stay quiet.
	arSettleMutate(ctrl, func(st *AutoresearchState) { st.ArmedResume = true })
	if _, handled := ctrl.onAutoresearchBeforeSettle(context.Background(), arSettleEvent(extension.AgentActivityCompleted)); handled {
		t.Fatal("continueLoop can never fire after the budget stop (note 12)")
	}
	if arState(ctrl).NudgeCount != 0 {
		t.Fatal("nudge counter must stay untouched")
	}
	// The stop is idempotent and one-way.
	ctrl.autoresearchBudgetStop("again")
	if !arState(ctrl).BudgetStop {
		t.Fatal("budget stop must be permanent")
	}
}

// TestAutoresearchBeforeSettleBranchRefresh is the M4 carry-forward: the
// settle decision and the arming are separated by an unlocked git read, so
// ActiveBranch must be refreshed from git before arming when the branch
// changed meanwhile. The git read itself runs under a bounded context (M9).
func TestAutoresearchBeforeSettleBranchRefresh(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	sess, ctx, ctrl := autoresearchToolSetup(t, "")
	// The test session cwd is a plain temp dir; make it a repo so the branch
	// gate and the refresh read real branches.
	arGit(t, sess.CWD(), "init", "-b", "main")
	arGit(t, sess.CWD(), "config", "user.email", "test@example.com")
	arGit(t, sess.CWD(), "config", "user.name", "Test")
	if err := os.WriteFile(sess.CWD()+"/seed.txt", []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	arGit(t, sess.CWD(), "add", "seed.txt")
	arGit(t, sess.CWD(), "commit", "-m", "seed")

	if err := ctrl.startAutoresearch("minimize val"); err != nil {
		t.Fatal(err)
	}
	started := arState(ctrl).ActiveBranch
	if started == "" {
		t.Fatal("branch gate did not produce an autoresearch branch")
	}
	// The branch changes while the loop is live (the race the refresh guards).
	arGit(t, sess.CWD(), "checkout", "-b", "autoresearch/switched")

	arArmSettleState(ctrl)
	if _, handled := ctrl.onAutoresearchBeforeSettle(ctx, arSettleEvent(extension.AgentActivityCompleted)); !handled {
		t.Fatal("armed loop must continue")
	}
	if got := arState(ctrl).ActiveBranch; got != "autoresearch/switched" {
		t.Fatalf("ActiveBranch = %q, want refreshed to the live branch before arming (M4)", got)
	}

	// Non-git workspace: the refresh read fails, the recorded branch survives.
	_, ctx2, ctrl2 := autoresearchToolSetup(t, "")
	arSettleMutate(ctrl2, func(st *AutoresearchState) { st.ActiveBranch = "main" })
	arArmSettleState(ctrl2)
	if _, handled := ctrl2.onAutoresearchBeforeSettle(ctx2, arSettleEvent(extension.AgentActivityCompleted)); !handled {
		t.Fatal("armed loop must continue without git too")
	}
	if got := arState(ctrl2).ActiveBranch; got != "main" {
		t.Fatalf("ActiveBranch = %q, want %q kept when the git read fails", got, "main")
	}
}

// TestAutoresearchStopAutoresearchDisposed is the M5 carry-forward: a disposed
// controller (session teardown) must not run stopAutoresearch's side effects,
// and the settle hook must no-op there as well.
func TestAutoresearchStopAutoresearchDisposed(t *testing.T) {
	_, ctx, ctrl := autoresearchToolSetup(t, "")
	if err := ctrl.startAutoresearch("minimize val"); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	ctrl.disposed = true
	ctrl.mu.Unlock()

	ctrl.stopAutoresearch("teardown")
	if !arState(ctrl).SessionOpened {
		t.Fatal("disposed controller must not mutate state via stopAutoresearch (M5)")
	}
	if ctrl.activeMode != "autoresearch" {
		t.Fatalf("activeMode = %q, want untouched", ctrl.activeMode)
	}
	arArmSettleState(ctrl)
	if _, handled := ctrl.onAutoresearchBeforeSettle(ctx, arSettleEvent(extension.AgentActivityCompleted)); handled {
		t.Fatal("settle hook must no-op on a disposed controller")
	}
}

// TestAutoresearchGitContextTimeout is the M9 carry-forward: settle-loop git
// invocations run under a bounded context; a shorter parent wins over the
// loop timeout. (A nil parent is treated as context.Background by
// autoresearchGitContext; it is defensive and not exercised here because
// staticcheck SA1012 forbids passing a nil Context.)
func TestAutoresearchGitContextTimeout(t *testing.T) {
	ctx, cancel := autoresearchGitContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > autoresearchGitTimeout || time.Until(deadline) < autoresearchGitTimeout-time.Second {
		t.Fatalf("deadline ok=%v remaining=%v", ok, time.Until(deadline))
	}

	parent, parentCancel := context.WithTimeout(context.Background(), time.Second)
	defer parentCancel()
	ctx2, cancel2 := autoresearchGitContext(parent)
	defer cancel2()
	deadline2, ok := ctx2.Deadline()
	if !ok || time.Until(deadline2) > time.Second {
		t.Fatalf("shorter parent must win: ok=%v remaining=%v", ok, time.Until(deadline2))
	}
}

// TestAutoresearchSettleLoopNoDeadlock hammers the settle hook concurrently
// with the state mutations that take the same lock (arming, run seeding, the
// budget stop). It must complete under -race without deadlocking or racing.
func TestAutoresearchSettleLoopNoDeadlock(t *testing.T) {
	_, ctx, ctrl := autoresearchToolSetup(t, "")
	if err := ctrl.startAutoresearch("minimize val"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done := make(chan struct{})

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				arArmSettleState(ctrl)
				ctrl.onAutoresearchBeforeSettle(ctx, arSettleEvent(extension.AgentActivityCompleted))
			}
		}()
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				arSettleMutate(ctrl, func(st *AutoresearchState) {
					st.Runs = append(st.Runs, AutoresearchRun{ID: "r", Stage: AutoresearchStageCompleted})
				})
				ctrl.autoresearchBudgetStop("cost cap")
			}
		}()
	}
	// The Wait must start after every Add (a Wait observing counter 0 races
	// with a concurrent Add).
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("settle loop deadlocked under concurrent tool-path mutations")
	}
	// After the one-way budget stop the hook must stay quiet for good.
	arArmSettleState(ctrl)
	if _, handled := ctrl.onAutoresearchBeforeSettle(ctx, arSettleEvent(extension.AgentActivityCompleted)); handled {
		t.Fatal("hook must stay quiet after the budget stop")
	}
}

// TestAutoresearchAskQuestionBlock guards the G4 ask_question block: a
// tool_call event for ask_question must be blocked with the doctrine redirect
// (notes for findings, escalate for directions, /autoresearch off, NEVER STOP
// applies to unattended runs) while the mode is on, and untouched while it is
// off. This is the tool-layer enforcement of the unattended-run guarantee;
// without it a blocking question stalls the loop (the cram incident class).
func TestAutoresearchAskQuestionBlock(t *testing.T) {
	_, ctx, ctrl := autoresearchToolSetup(t, "")
	// Drive the real workflows tool_call handler through a recording fake so
	// the test emits a tool_call event the way the host would; Fake does not
	// implement ReadOnlyTransparentToolCallRegistrar, so the factory's
	// OnToolCall fallback lands here.
	pi := extensiontest.NewFake()
	if err := Factory()(pi); err != nil {
		t.Fatal(err)
	}
	if len(pi.OnToolCallHandlers) == 0 {
		t.Fatal("workflows factory registered no tool_call handler")
	}
	handler := pi.OnToolCallHandlers[0]
	emit := func(name string) extension.ToolCallEventResult {
		t.Helper()
		res, err := handler(ctx, extension.CustomToolCallEvent{ToolName: name, Input: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// Mode off: ask_question untouched.
	if res := emit("ask_question"); res.Block {
		t.Fatalf("ask_question blocked while mode off: %+v", res)
	}

	// Mode on: blocked with a redirect carrying the doctrine markers.
	ctrl.mu.Lock()
	ctrl.activeMode = "autoresearch"
	ctrl.mu.Unlock()
	res := emit("ask_question")
	if !res.Block {
		t.Fatal("ask_question must be blocked while /autoresearch mode is on")
	}
	for _, m := range []string{"notes", "escalate", "/autoresearch off", "NEVER STOP", "unattended"} {
		if !strings.Contains(res.Reason, m) {
			t.Fatalf("redirect reason missing marker %q: %q", m, res.Reason)
		}
	}

	// Other tools stay untouched while the mode is on.
	if res := emit("run_experiment"); res.Block {
		t.Fatalf("run_experiment must be untouched while mode on: %+v", res)
	}

	// Mode off again: untouched.
	ctrl.mu.Lock()
	ctrl.activeMode = ""
	ctrl.mu.Unlock()
	if res := emit("ask_question"); res.Block {
		t.Fatalf("ask_question blocked after mode off: %+v", res)
	}
}

// TestAutoresearchResearcherDoctrine guards the G3 doctrine prompts: the start
// SendUserMessage and the continuation nudge must carry the researcher clause
// (Karpathy philosophy). Without it the loop reads as a pure comparator —
// freeze-everything, plateau means stop — which is exactly the cram incident
// class the doctrine fixes. The markers are stable substrings of
// autoresearchResearcherClause; if the clause is reworded, keep the markers or
// update this test deliberately.
func TestAutoresearchResearcherDoctrine(t *testing.T) {
	markers := []string{"NEVER STOP", "plateau", "escalate"}
	start := autoresearchStartMessage("make CRAM pass >= 20% of ARC AGI")
	if !strings.Contains(start, "make CRAM pass >= 20% of ARC AGI") {
		t.Fatalf("start message lost the goal: %q", start)
	}
	st := AutoresearchState{SessionOpened: true, Goal: "minimize val", MetricDirection: AutoresearchLower}
	nudge := autoresearchContinueNudge(&st, 1)
	for _, text := range []struct{ label, body string }{{"start message", start}, {"nudge", nudge}} {
		for _, m := range markers {
			if !strings.Contains(text.body, m) {
				t.Fatalf("%s missing doctrine marker %q", text.label, m)
			}
		}
	}
	// The existing nudge semantics must survive: loop facts stay on top.
	for _, frag := range []string{"continuation", "Goal: minimize val", "run_experiment", "log_experiment"} {
		if !strings.Contains(nudge, frag) {
			t.Fatalf("nudge lost loop fact %q: %q", frag, nudge)
		}
	}
}
