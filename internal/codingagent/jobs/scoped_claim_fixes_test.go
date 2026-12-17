package jobs

import (
	"errors"
	"testing"
	"time"
)

// µPi: 'Hardened wait' F1. Addressed messages are claimed independently of the report-pending
// gate: a job whose pending report is outside the audience must not hide addressed messages on
// the same job from their recipient. Before the fix, claimUnreportedLocked skipped the whole job
// when the report was pending but unclaimable, deferring the addressed entry indefinitely.
func TestClaimAddressedIndependentOfReportGate(t *testing.T) {
	mgr := NewManager()
	// sub7's own session job carries a pending report it cannot claim (ParentID "" belongs to
	// root) plus a hub message addressed to sub7.
	sub := mgr.Add(JobSpec{Kind: KindSubagent, Role: "worker", Command: "sub7 session", Deliver: func(HubMessage) error { return nil }}, time.Now())
	sub.Update(func(j *Job) {
		j.PendingReport = "child turn report"
		j.Tail = "sub7 session tail"
	})
	msg, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "hello sub7")
	if err != nil {
		t.Fatalf("SendMessage(root->sub7): %v", err)
	}

	outcome, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, sub.Job.ID, JobScope{})
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].ID != sub.Job.ID {
		t.Fatalf("sub7 scoped take = (%q, %+v), want (ended, [%s])", outcome, ended, sub.Job.ID)
	}
	if len(ended[0].PendingAddressed) != 1 || ended[0].PendingAddressed[0].ID != msg.ID {
		t.Fatalf("claimed addressed entries = %+v, want [%+v]", ended[0].PendingAddressed, msg)
	}
	// µPi: 'Hardened wait' M3 MAJOR-1: an addressed-only claim must not carry the unclaimed
	// report body (or tail) into the caller's snapshot; rendering it there would disclose a
	// report that is still pending for its rightful audience.
	if ended[0].PendingReport != "" || ended[0].Tail != "" {
		t.Fatalf("addressed-only claim carried the unclaimed report/tail: PendingReport=%q Tail=%q", ended[0].PendingReport, ended[0].Tail)
	}
	// The report outside the audience stays pending for its rightful audience (root).
	if snap, ok := mgr.Get(sub.Job.ID); !ok || snap.PendingReport != "child turn report" || snap.Tail != "sub7 session tail" {
		t.Fatalf("unclaimable report/tail was consumed by the addressed-only claim: %+v", snap)
	}
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "", nil)
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].PendingReport != "child turn report" {
		t.Fatalf("root fallback take = (%q, %+v), want the pending report claimed with its body", outcome, ended)
	}
	if snap, ok := mgr.Get(sub.Job.ID); !ok || snap.PendingReport != "" {
		t.Fatalf("root did not clear the pending report: %+v", snap)
	}
}

// µPi: 'Hardened wait' F2. When inbox delivery fails, the addressed entry appended before the
// delivery is rolled back, so no claimable entry outlives a message that was never delivered.
func TestSendMessageDeliverErrorRollsBackAddressed(t *testing.T) {
	mgr := NewManager()
	failDelivery := true
	deliverErr := errors.New("inbox full")
	sub := mgr.Add(JobSpec{Kind: KindSubagent, Role: "worker", Command: "sub session", Deliver: func(HubMessage) error {
		if failDelivery {
			return deliverErr
		}
		return nil
	}}, time.Now())
	if _, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "doomed"); err == nil {
		t.Fatal("SendMessage with a failing Deliver must return the delivery error")
	}
	if snap, ok := mgr.Get(sub.Job.ID); !ok || len(snap.PendingAddressed) != 0 {
		t.Fatalf("addressed entry outlived the failed delivery: %+v", snap)
	}
	// A later successful delivery still records exactly one claimable entry.
	failDelivery = false
	if _, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "retry"); err != nil {
		t.Fatalf("retry SendMessage: %v", err)
	}
	if snap, ok := mgr.Get(sub.Job.ID); !ok || len(snap.PendingAddressed) != 1 {
		t.Fatalf("addressed entries after retry = %+v, want 1", snap)
	}
}

// µPi: 'Hardened wait' F2, M3 MAJOR-2. Rollback of a failed delivery removes the addressed
// entry by its unique message ID, not the slice tail: a concurrent send appended after the
// failed one must not be removed, and the failed message must not leave a ghost entry.
func TestSendMessageConcurrentRollbackRemovesByID(t *testing.T) {
	mgr := NewManager()
	deliverStarted := make(chan struct{})
	release := make(chan struct{})
	var startedOnce bool
	sub := mgr.Add(JobSpec{Kind: KindSubagent, Role: "worker", Command: "sub session", Deliver: func(msg HubMessage) error {
		if msg.Body == "first" {
			if !startedOnce {
				startedOnce = true
				close(deliverStarted)
			}
			<-release
			return errors.New("inbox full")
		}
		return nil
	}}, time.Now())

	firstErr := make(chan error, 1)
	go func() {
		_, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "first")
		firstErr <- err
	}()
	<-deliverStarted // "first" is appended and in delivery; append order is fixed.
	if _, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "second"); err != nil {
		t.Fatalf("concurrent SendMessage(second): %v", err)
	}
	close(release)
	if err := <-firstErr; err == nil {
		t.Fatal("SendMessage(first) with a failing Deliver must return the delivery error")
	}

	// The failed "first" entry is gone; the concurrently appended "second" entry survives
	// (a tail-only rollback would have removed "second" and left a ghost "first").
	snap, ok := mgr.Get(sub.Job.ID)
	if !ok || len(snap.PendingAddressed) != 1 || snap.PendingAddressed[0].Body != "second" {
		t.Fatalf("addressed entries after failed first delivery = %+v, want exactly the \"second\" entry", snap.PendingAddressed)
	}
}

// µPi: 'Hardened wait' F3. The waiter's scope is copied at registration: later mutation of the
// caller's JobScope map cannot change which jobs wake the parked waiter.
func TestWaiterScopeCopiedAtRegistration(t *testing.T) {
	mgr := NewManager()
	j1 := mgr.Add(JobSpec{Command: "job1"}, time.Now())
	j2 := mgr.Add(JobSpec{Command: "job2"}, time.Now())
	scope := JobScope{j1.Job.ID: true}

	res := make(chan []Job, 1)
	go func() {
		_, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 2*time.Second, ReportedWait, "sub8", scope)
		res <- ended
	}()
	waitCount(t, mgr, 1)

	// The caller mutates its map after registration: the parked waiter must not see it.
	scope[j2.Job.ID] = true
	endJob(t, j2, "output2")
	select {
	case ended := <-res:
		t.Fatalf("waiter woke on a post-registration scope mutation: %+v", ended)
	case <-time.After(100 * time.Millisecond):
	}

	endJob(t, j1, "output1")
	select {
	case ended := <-res:
		// The wake came from the registered scope (j1); the take may also claim j2 because
		// the take runs synchronously in the caller's goroutine with the caller's current map.
		found := false
		for _, j := range ended {
			if j.ID == j1.Job.ID {
				found = true
			}
		}
		if !found {
			t.Fatalf("claimed = %+v, want to include %s", ended, j1.Job.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not wake on its registered scope job")
	}
}
