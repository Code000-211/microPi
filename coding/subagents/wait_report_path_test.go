package subagents

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// µPi: 'Hardened wait' D6 end-to-end at the manager report path: a child's turn report to a
// subagent parent goes through hub.SendMessage (manager.go runPrompt), which records a claimable
// addressed entry on the parent's hub job and wakes the parent's scoped waiters (the parent's
// wait tool registers owner = its hub ID, S3). The parked scoped waiter must be woken and claim
// the entry in the same call.
func TestChildTurnReportWakesSubagentParentScopedWait(t *testing.T) {
	cwd, agentDir := t.TempDir(), t.TempDir()
	sess, _ := newTestRootSession(t, cwd, agentDir)
	mgr := ForSession(sess)
	if mgr == nil {
		t.Fatal("ForSession returned nil manager")
	}
	hub := sess.BackgroundJobs()
	if hub == nil {
		t.Fatal("root session has no background-jobs hub")
	}
	ctx := context.Background()

	// Launch the orchestrator (a subagent parent) and drain its Turn 1 report to root so the
	// orchestrator's job carries no pending report when the child's addressed message lands.
	orch, err := mgr.Invoke(ctx, InvokeSpec{
		TypeName: "orchestrator",
		Role:     "Orchestrator",
		Prompt:   "Hold still; a child will report to you.",
	})
	if err != nil {
		t.Fatalf("Invoke orchestrator: %v", err)
	}
	if outcome := hub.WaitForEnd(ctx, 5*time.Second); outcome != jobs.OutcomeEnded {
		t.Fatalf("orchestrator Turn 1 WaitForEnd = %q, want ended", outcome)
	}
	if reports := hub.TakeUnreported(jobs.ReportedWait); len(reports) != 1 || reports[0].ID != orch.ID {
		t.Fatalf("orchestrator Turn 1 report = %+v, want [%s]", reports, orch.ID)
	}

	// Launch a child under the orchestrator. Its turn report must route to the orchestrator.
	child, err := mgr.Invoke(ctx, InvokeSpec{
		TypeName: "research",
		Role:     "Researcher",
		ParentID: orch.ID,
		Prompt:   "Do the child turn that reports to the orchestrator.",
	})
	if err != nil {
		t.Fatalf("Invoke child under orchestrator: %v", err)
	}

	// Wait for the child's hub job to exist, then park the orchestrator's scoped waiter the way
	// its wait tool would (owner = the orchestrator's hub job ID, watching the child's job).
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := hub.Get(child.ID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child hub job %q never registered", child.ID)
		}
		time.Sleep(time.Millisecond)
	}

	type waitRes struct {
		outcome jobs.WaitOutcome
		ended   []jobs.Job
	}
	resCh := make(chan waitRes, 1)
	go func() {
		o, e := hub.WaitAndTakeUnreportedScoped(ctx, 10*time.Second, jobs.ReportedWait, orch.ID, jobs.JobScope{child.ID: true})
		resCh <- waitRes{o, e}
	}()
	for !hub.HasWaiters() {
		// If the child turn completed before the waiter goroutine parked, WaitAndTakeUnreportedScoped
		// may already have claimed the report and returned without leaving a registered waiter.
		if len(resCh) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("orchestrator scoped waiter never registered")
		}
		time.Sleep(time.Millisecond)
	}

	// The child's faux turn completes; manager.go runPrompt routes the report to the subagent
	// parent via hub.SendMessage, which wakes the orchestrator's scoped waiter.
	select {
	case res := <-resCh:
		if res.outcome != jobs.OutcomeEnded {
			t.Fatalf("orchestrator scoped wait = (%q, %+v), want ended", res.outcome, res.ended)
		}
		// µPi: 'Hardened wait' M3 MINOR-6b: the child's job may go terminal before the final
		// take, so its (root-routed, in-scope) report can ride the same claim and ended may
		// hold 2 entries. Assert on the orchestrator's entry specifically instead of the slice
		// length: it must be present, exactly once, carrying the child's addressed report.
		var orchEntries int
		var addressed []jobs.HubMessage
		for i := range res.ended {
			if res.ended[i].ID == orch.ID {
				orchEntries++
				addressed = res.ended[i].PendingAddressed
			}
		}
		if orchEntries != 1 {
			t.Fatalf("claimed jobs = %+v, want the orchestrator job %q exactly once", res.ended, orch.ID)
		}
		if len(addressed) != 1 {
			t.Fatalf("claimed addressed entries = %+v, want the child's turn report", addressed)
		}
		got := addressed[0]
		if got.From != child.ID {
			t.Fatalf("addressed entry From = %q, want the child %q", got.From, child.ID)
		}
		if !strings.Contains(got.Body, "reports to the orchestrator") {
			t.Fatalf("addressed entry body = %q, want the child's turn report body", got.Body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the child's turn report did not wake the orchestrator's scoped waiter")
	}
	if snap, ok := hub.Get(orch.ID); !ok || len(snap.PendingAddressed) != 0 {
		t.Fatalf("addressed entry not claimed by the scoped wait: %+v", snap)
	}
}
