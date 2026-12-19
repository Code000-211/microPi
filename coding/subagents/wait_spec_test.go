package subagents

// Spec-coverage tests for the background-job hub claims (formal/Hub,
// 'Hardened wait' S4/S5). Each test exercises the real jobs.Manager behavior
// the corresponding Lean theorem models and carries the claim via
// speccov.SatisfiesLeanClaim, so TestSpecCoverage (coding/workflows) resolves
// the manifest `tests` entries against a scanned package. The heavier
// behavioral suites in internal/codingagent/{jobs,tools} remain the primary
// coverage; these tests pin the manager-level contract the theorems quantify
// over (board N25/N26: manifest tests entries must resolve in the scanned
// packages coding/workflows, coding/subagents, coding root only).

import (
	"context"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
	"github.com/MichaelKinsy/PiG/internal/speccov"
)

// waitForWaiters polls until the manager has at least one parked waiter or the
// deadline passes, then reports failure: the scoped-wait registration must be
// observable before the test fires its event, or the event could race ahead of
// the registration and the assertion would prove nothing.
func waitForWaiters(t *testing.T, mgr *jobs.Manager) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !mgr.HasWaiters() {
		if time.Now().After(deadline) {
			t.Fatal("scoped waiter never registered")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestHubSpecWaitScopedBindingPreserved covers HU-WAIT-WELL-DEFINED (Lean:
// Hub.waitWellDefined_preservation + Hub.waitBeginBinds). The model's WaitBegin
// binder registers a parked waiter holding its own copy of the scope (F3):
// caller-side mutation of the map AFTER registration cannot change who the
// waiter follows. Go counterpart: WaitAndTakeUnreportedScoped copies the
// caller's JobScope at registration (jobs.go registeredScope); a job added to
// the caller's map after registration must NOT wake the parked waiter, while
// the registered watched job's end must wake it and yield its report. The
// final take runs with the caller's CURRENT map (documented in
// TestWaiterScopeCopiedAtRegistration), so the claim assertion pins the
// watched job, not exclusivity.
func TestHubSpecWaitScopedBindingPreserved(t *testing.T) {
	speccov.SatisfiesLeanClaim(t, "HU-WAIT-WELL-DEFINED:c64b8a9828b1")
	mgr := jobs.NewManager()
	bg := mgr.Add(jobs.JobSpec{IDPrefix: "bg", Command: "true"}, time.Now())
	late := mgr.Add(jobs.JobSpec{IDPrefix: "late", Command: "true"}, time.Now())

	scope := jobs.JobScope{bg.Job.ID: true}
	type scopedWait struct {
		outcome jobs.WaitOutcome
		ended   []jobs.Job
	}
	resCh := make(chan scopedWait, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(context.Background(), 8*time.Second, jobs.ReportedWait, "sub8", scope)
		resCh <- scopedWait{o, e}
	}()
	waitForWaiters(t, mgr)

	// Mutate the caller's map AFTER registration: the registered waiter follows
	// its own copy, so late's end must NOT wake it (F3 / waitBeginBinds binder).
	scope[late.Job.ID] = true
	exit := 0
	late.End(jobs.StatusDone, &exit, "late output")
	time.Sleep(150 * time.Millisecond)
	if !mgr.HasWaiters() {
		t.Fatal("waiter woke on a post-registration scope mutation (registered scope was not copied)")
	}

	// The registered watched job's end wakes the waiter and yields its report.
	bg.End(jobs.StatusDone, &exit, "finished")
	select {
	case res := <-resCh:
		if res.outcome != jobs.OutcomeEnded {
			t.Fatalf("scoped wait outcome = %q, want ended (waiter must follow the scope it registered with)", res.outcome)
		}
		found := false
		for _, j := range res.ended {
			if j.ID == bg.Job.ID && j.ReportedBy == jobs.ReportedWait {
				found = true
			}
		}
		if !found {
			t.Fatalf("claimed = %+v, want the watched job %q claimed by wait", res.ended, bg.Job.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scoped wait never returned after the watched job ended")
	}
}

// TestHubSpecInterruptCoverageWakesAudience covers HU-INTERRUPT-COVERAGE (Lean:
// Hub.interruptCoverage_preservation): every interrupt class targeting agent a
// — a hub message addressed to a, a direct wake addressed to a (the Go
// WakeAgent entry point behind user input), or the end of a job a watches —
// wakes a's parked waiter. The negative control pins the targeting: a wake
// addressed to another agent must NOT interrupt the parked waiter (Bug A's
// fix: hub-wide Wake() is root-scoped and cannot steal a subagent's wait).
func TestHubSpecInterruptCoverageWakesAudience(t *testing.T) {
	speccov.SatisfiesLeanClaim(t, "HU-INTERRUPT-COVERAGE:86d94b063e5c")
	mgr := jobs.NewManager()

	// Recipient agent a: a live hub job with a Deliver callback so addressed
	// hub messages can be recorded as claimable entries on its job (Bug B/D6).
	delivered := make(chan jobs.HubMessage, 4)
	rcp := mgr.Add(jobs.JobSpec{
		IDPrefix: "rcp",
		Kind:     jobs.KindSubagent,
		Deliver:  func(m jobs.HubMessage) error { delivered <- m; return nil },
	}, time.Now())
	watched := mgr.Add(jobs.JobSpec{IDPrefix: "w", Command: "true"}, time.Now())

	type scopedWait struct {
		outcome jobs.WaitOutcome
		ended   []jobs.Job
	}
	park := func() chan scopedWait {
		ch := make(chan scopedWait, 1)
		go func() {
			o, e := mgr.WaitAndTakeUnreportedScoped(context.Background(), 8*time.Second, jobs.ReportedWait, rcp.Job.ID, jobs.JobScope{watched.Job.ID: true})
			ch <- scopedWait{o, e}
		}()
		waitForWaiters(t, mgr)
		return ch
	}

	// Class 1 — AgentMessage(to a): the addressed hub message wakes a's waiter
	// AND its final take in the same call claims the entry (upgrade to ended).
	ch := park()
	if _, err := mgr.SendMessage("root", rcp.Job.ID, "ping"); err != nil {
		t.Fatalf("SendMessage to recipient: %v", err)
	}
	select {
	case res := <-ch:
		if res.outcome != jobs.OutcomeEnded {
			t.Fatalf("outcome after addressed message = %q, want ended (wake + same-call claim)", res.outcome)
		}
		var got []string
		for _, j := range res.ended {
			for _, m := range j.PendingAddressed {
				got = append(got, m.Body)
			}
		}
		if len(got) != 1 || got[0] != "ping" {
			t.Fatalf("claimed addressed entries = %v, want [ping]", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter never woke on the addressed hub message")
	}
	select {
	case m := <-delivered:
		if m.Body != "ping" {
			t.Fatalf("inbox delivery body = %q, want ping", m.Body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("addressed message was never inbox-delivered")
	}

	// Negative control — a wake addressed to another agent must not interrupt.
	ch = park()
	mgr.WakeAgent("somebody-else")
	time.Sleep(100 * time.Millisecond)
	if !mgr.HasWaiters() {
		t.Fatal("wake addressed to another agent interrupted the parked waiter")
	}

	// Class 2 — direct wake addressed to a (WakeAgent, the UserInput path):
	// the waiter wakes with nothing to claim (outcome woken, no ended jobs).
	mgr.WakeAgent(rcp.Job.ID)
	select {
	case res := <-ch:
		if res.outcome != jobs.OutcomeWoken || len(res.ended) != 0 {
			t.Fatalf("outcome after WakeAgent = (%q, %+v), want (woken, none)", res.outcome, res.ended)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter never woke on the targeted wake")
	}

	// Class 3 — EndJob of a watched job: the waiter wakes and claims the report.
	ch = park()
	exit := 0
	watched.End(jobs.StatusDone, &exit, "done")
	select {
	case res := <-ch:
		if res.outcome != jobs.OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != watched.Job.ID {
			t.Fatalf("outcome after watched job ended = (%q, %+v), want (ended, [%s])", res.outcome, res.ended, watched.Job.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("waiter never woke on the watched job's end")
	}
}

// TestHubSpecNoScopedStealReporterBlocked covers HU-NO-SCOPED-STEAL (Lean:
// Hub.noScopedSteal_preservation + Hub.reporterBlocked_of_allPendingClaimed,
// per-job F5): root's JobReporter claim goes through takeUnreportedIfNoWaiters,
// which holds back only reports that a parked waiter's audience can claim while
// reporting unrelated root jobs immediately. Go counterpart: while a scoped
// waiter (owner "sub8", watching its own job) is parked, an unrelated root job
// finishes and is claimed promptly by JobReporter (no root starvation), whereas
// a job inside sub8's audience is never stolen by JobReporter during sub8's
// wait/settle window and is claimed by sub8 instead.
func TestHubSpecNoScopedStealReporterBlocked(t *testing.T) {
	speccov.SatisfiesLeanClaim(t, "HU-NO-SCOPED-STEAL:7b1adc423e75")
	mgr := jobs.NewManager()
	sent := make(chan []jobs.Job, 8)
	rep := jobs.NewJobReporter(mgr, func(js []jobs.Job) { sent <- js })
	defer rep.Dispose()

	// Keep one unrelated job running so sub8's wait enters its full settle window
	// after its watched job ends, giving JobReporter a chance to race.
	_ = mgr.Add(jobs.JobSpec{IDPrefix: "keep", Command: "sleep 60", ParentID: "sub9"}, time.Now())
	watched := mgr.Add(jobs.JobSpec{IDPrefix: "watched", Command: "true", ParentID: "sub8"}, time.Now())

	type waitRes struct {
		outcome jobs.WaitOutcome
		ended   []jobs.Job
	}
	resCh := make(chan waitRes, 1)
	go func() {
		o, ended := mgr.WaitAndTakeUnreportedScoped(context.Background(), 10*time.Second, jobs.ReportedWait, "sub8", jobs.JobScope{watched.Job.ID: true})
		resCh <- waitRes{outcome: o, ended: ended}
	}()
	waitForWaiters(t, mgr)

	// 1. An unrelated root job finishes while sub8 is parked: JobReporter must
	// claim it promptly so the idle root wakes without waiting for sub8.
	rootJob := mgr.Add(jobs.JobSpec{IDPrefix: "root", Command: "true"}, time.Now())
	exit := 0
	rootJob.End(jobs.StatusDone, &exit, "done")
	select {
	case js := <-sent:
		if len(js) != 1 || js[0].ID != rootJob.Job.ID || js[0].ReportedBy != jobs.ReportedMessage {
			t.Fatalf("root job reporter claim = %+v, want only %q claimed by message", js, rootJob.Job.ID)
		}
	case <-time.After(2*jobs.JobSettleWindow + time.Second):
		t.Fatal("root job report held back by unrelated scoped waiter")
	}

	// 2. Now sub8's watched job finishes: sub8's waiter must claim it without
	// JobReporter stealing it during the settle window.
	watched.End(jobs.StatusDone, &exit, "watched-done")
	select {
	case res := <-resCh:
		if res.outcome != jobs.OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != watched.Job.ID {
			t.Fatalf("sub8 waiter got (%q, %+v), want only %q", res.outcome, res.ended, watched.Job.ID)
		}
	case <-time.After(2*jobs.JobSettleWindow + time.Second):
		t.Fatal("sub8 waiter did not claim its watched job")
	}
	select {
	case js := <-sent:
		t.Fatalf("JobReporter stole sub8's job %+v while its scoped waiter was parked (scoped steal)", js)
	case <-time.After(jobs.JobSettleWindow + 200*time.Millisecond):
	}
}
