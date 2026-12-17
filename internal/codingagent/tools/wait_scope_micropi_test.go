package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// waitForExecute runs one WaitTool call in a goroutine and fails if it parks longer than the
// grace window; empty-scope waits must return immediately ('Hardened wait' P1).
func waitForExecute(t *testing.T, wt *WaitTool, params json.RawMessage, grace time.Duration) string {
	t.Helper()
	type resPair struct {
		text string
		err  error
	}
	ch := make(chan resPair, 1)
	go func() {
		res, err := wt.Execute(context.Background(), "w", params, nil)
		ch <- resPair{text: res.Text(), err: err}
	}()
	select {
	case rp := <-ch:
		if rp.err != nil {
			t.Fatalf("WaitTool err: %v", rp.err)
		}
		return rp.text
	case <-time.After(grace):
		t.Fatal("WaitTool parked on an empty wait scope; P1 requires an immediate honest return")
		return ""
	}
}

// µPi: 'Hardened wait' incident regression (the sub7/bg2/sub8 case). sub7 owns bg2 and is idle;
// sub8 waits on bg2 via on and must be woken by its end and claim the report itself. The root
// JobReporter must not steal the completion while sub8's scoped waiter is parked.
func TestWaitScopeIncidentSub8WaitsOnSub7Job(t *testing.T) {
	mgr := jobs.NewManager()
	var stolen atomic.Int32
	rep := jobs.NewJobReporter(mgr, func(ended []jobs.Job) {
		stolen.Add(int32(len(ended)))
	})
	defer rep.Dispose()

	bg2 := mgr.Add(jobs.JobSpec{Command: "build", ParentID: "sub7"}, time.Now())
	wt8 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: "sub8"})
	params := json.RawMessage(fmt.Sprintf(`{"on":[%q]}`, bg2.Job.ID))

	type resPair struct {
		text string
		err  error
	}
	ch := make(chan resPair, 1)
	go func() {
		res, err := wt8.Execute(context.Background(), "w", params, nil)
		ch <- resPair{text: res.Text(), err: err}
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	code := 0
	bg2.End(jobs.StatusDone, &code, "built ok")
	select {
	case rp := <-ch:
		if rp.err != nil {
			t.Fatalf("WaitTool err: %v", rp.err)
		}
		if !strings.Contains(rp.text, bg2.Job.ID) {
			t.Fatalf("WaitTool result = %q, want the report of %s", rp.text, bg2.Job.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sub8's scoped wait was not woken by the watched job's end")
	}
	if got, ok := mgr.Get(bg2.Job.ID); !ok || got.ReportedBy != jobs.ReportedWait {
		t.Fatalf("job %s ReportedBy = %+v, want claimed by sub8's wait", bg2.Job.ID, got)
	}
	if s := stolen.Load(); s != 0 {
		t.Fatalf("root JobReporter stole %d completions from sub8's scoped wait", s)
	}
}

// µPi: 'Hardened wait' P1. A subagent whose wait scope holds no live event returns immediately
// with an honest message; it must never park on an empty scope, not even for one ladder rung.
func TestWaitScopeEmptyReturnsImmediately(t *testing.T) {
	origLadder := WaitLadder
	t.Cleanup(func() { WaitLadder = origLadder })
	WaitLadder = [3]time.Duration{time.Hour, 2 * time.Hour, 3 * time.Hour}

	mgr := jobs.NewManager()
	// An unrelated job of a sibling session is running; it is not sub8's event.
	mgr.Add(jobs.JobSpec{Command: "sibling-build", ParentID: "sub7"}, time.Now())
	wt8 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: "sub8"})

	text := waitForExecute(t, wt8, json.RawMessage(`{}`), 2*time.Second)
	if !strings.Contains(text, "Nothing to wait for") {
		t.Fatalf("empty-scope wait text = %q, want an honest nothing-to-wait-for message", text)
	}
	if mgr.HasWaiters() {
		t.Fatal("empty-scope wait parked a waiter in the hub")
	}
}

// µPi: 'Hardened wait' D7. After a genuine scoped timeout, unrelated sibling activity must not
// hold or advance the WaitLadder: the next wait over an emptied scope returns immediately and
// leaves no ladder state behind.
func TestWaitScopeUnrelatedActivityDoesNotAdvanceLadder(t *testing.T) {
	origLadder := WaitLadder
	t.Cleanup(func() { WaitLadder = origLadder })
	WaitLadder = [3]time.Duration{30 * time.Millisecond, 50 * time.Millisecond, 70 * time.Millisecond}

	mgr := jobs.NewManager()
	own := mgr.Add(jobs.JobSpec{Command: "mine", ParentID: "sub8"}, time.Now())
	wt8 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: "sub8"})

	res, err := wt8.Execute(context.Background(), "w-0", json.RawMessage(`{}`), nil)
	if err != nil {
		t.Fatalf("first wait err: %v", err)
	}
	if !strings.Contains(res.Text(), "No background job ended within") || !strings.Contains(res.Text(), "Running: "+own.Job.ID) {
		t.Fatalf("first wait text = %q, want a genuine scoped timeout", res.Text())
	}

	// The scoped job finishes and is claimed elsewhere; a sibling's job starts running.
	code := 0
	own.End(jobs.StatusDone, &code, "done")
	mgr.TakeUnreported(jobs.ReportedWait)
	sibling := mgr.Add(jobs.JobSpec{Command: "sibling-build", ParentID: "sub7"}, time.Now())

	text := waitForExecute(t, wt8, json.RawMessage(`{}`), 2*time.Second)
	if !strings.Contains(text, "Nothing to wait for") {
		t.Fatalf("post-timeout text = %q, want an immediate honest return", text)
	}
	if strings.Contains(text, sibling.Job.ID) {
		t.Fatalf("unrelated sibling job %s leaked into the wait message: %q", sibling.Job.ID, text)
	}
	wt8.mu.Lock()
	idle := wt8.idle
	wt8.mu.Unlock()
	if idle != nil {
		t.Fatalf("WaitLadder state = %+v after unrelated activity, want nil (ladder not advanced)", idle)
	}
}

// µPi: 'Hardened wait' D3. An on target that names no known hub job fails the call instead of
// parking or silently widening the scope.
func TestWaitScopeUnknownIDIsError(t *testing.T) {
	mgr := jobs.NewManager()
	mgr.Add(jobs.JobSpec{Command: "known", ParentID: "sub7"}, time.Now())
	wt8 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: "sub8"})

	res, err := wt8.Execute(context.Background(), "w", json.RawMessage(`{"on":["nope"]}`), nil)
	if err != nil {
		t.Fatalf("WaitTool err: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Text(), "nope") {
		t.Fatalf("unknown on target result = (isError: %v, %q), want a tool error naming nope", res.IsError, res.Text())
	}
}

// µPi: 'Hardened wait' D3. Watching a subagent transitively covers the subagent's own jobs:
// sub7 watches sub8's session job, and sub8's own background job ending wakes and claims for
// sub7 without sub7 owning it.
func TestWaitScopeWatchedSubagentCoversOwnJobs(t *testing.T) {
	mgr := jobs.NewManager()
	sub8 := mgr.Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: "worker", Command: "sub8 session"}, time.Now())
	bgX := mgr.Add(jobs.JobSpec{Command: "sub8 build", ParentID: sub8.Job.ID}, time.Now())
	wt7 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: "sub7"})
	params := json.RawMessage(fmt.Sprintf(`{"on":[%q]}`, sub8.Job.ID))

	type resPair struct {
		text string
		err  error
	}
	ch := make(chan resPair, 1)
	go func() {
		res, err := wt7.Execute(context.Background(), "w", params, nil)
		ch <- resPair{text: res.Text(), err: err}
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	code := 0
	bgX.End(jobs.StatusDone, &code, "built ok")
	select {
	case rp := <-ch:
		if rp.err != nil {
			t.Fatalf("WaitTool err: %v", rp.err)
		}
		if !strings.Contains(rp.text, bgX.Job.ID) {
			t.Fatalf("WaitTool result = %q, want the report of watched subagent's job %s", rp.text, bgX.Job.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watching sub7's wait was not woken by the watched subagent's own job ending")
	}
}

// µPi: 'Hardened wait' D6. A hub message addressed to a subagent wakes its parked scoped wait
// and the same call claims the addressed entry; the message body surfaces in the wait result.
func TestWaitScopeAddressedMessageWakesSubagentWait(t *testing.T) {
	mgr := jobs.NewManager()
	bg2 := mgr.Add(jobs.JobSpec{Command: "build", ParentID: "sub7"}, time.Now())
	sub8 := mgr.Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: "worker", Command: "sub8 session", Deliver: func(jobs.HubMessage) error { return nil }}, time.Now())
	wt8 := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr, AgentID: sub8.Job.ID})
	params := json.RawMessage(fmt.Sprintf(`{"on":[%q]}`, bg2.Job.ID))

	type resPair struct {
		text string
		err  error
	}
	ch := make(chan resPair, 1)
	go func() {
		res, err := wt8.Execute(context.Background(), "w", params, nil)
		ch <- resPair{text: res.Text(), err: err}
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	if _, err := mgr.SendMessage(jobs.RootAgentID, sub8.Job.ID, "check the race conditions too"); err != nil {
		t.Fatalf("SendMessage(root->sub8): %v", err)
	}
	select {
	case rp := <-ch:
		if rp.err != nil {
			t.Fatalf("WaitTool err: %v", rp.err)
		}
		if !strings.Contains(rp.text, "check the race conditions too") {
			t.Fatalf("WaitTool result = %q, want the addressed message body", rp.text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("addressed message did not wake sub8's parked scoped wait")
	}
	if snap, ok := mgr.Get(sub8.Job.ID); !ok || len(snap.PendingAddressed) != 0 {
		t.Fatalf("addressed entry not claimed by the wait: %+v", snap)
	}
}

// µPi: 'Hardened wait' N4. Root's own join filters by EffectiveKind: a root-launched subagent
// job (ParentID "") is not one of root's background jobs, so root's bare wait over an empty
// own scope returns immediately instead of parking on the subagent's session job.
func TestWaitScopeRootOwnJoinExcludesSubagentKind(t *testing.T) {
	origLadder := WaitLadder
	t.Cleanup(func() { WaitLadder = origLadder })
	WaitLadder = [3]time.Duration{time.Hour, 2 * time.Hour, 3 * time.Hour}

	mgr := jobs.NewManager()
	mgr.Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: "worker", Command: "sub1 session"}, time.Now())
	wt := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr})

	text := waitForExecute(t, wt, json.RawMessage(`{}`), 2*time.Second)
	if !strings.Contains(text, "Nothing to wait for") {
		t.Fatalf("root bare-wait text = %q, want an honest nothing-to-wait-for message", text)
	}
	if mgr.HasWaiters() {
		t.Fatal("root bare wait parked a waiter on a subagent-kind job")
	}
}

// µPi: 'Hardened wait' D7. The timeout message names the scope waited on and splits scoped jobs
// still running from scoped jobs that already reported.
func TestWaitScopeTimeoutNamesScopeAndSplitsReported(t *testing.T) {
	origLadder := WaitLadder
	t.Cleanup(func() { WaitLadder = origLadder })
	WaitLadder = [3]time.Duration{30 * time.Millisecond, 50 * time.Millisecond, 70 * time.Millisecond}

	mgr := jobs.NewManager()
	done := mgr.Add(jobs.JobSpec{Command: "early"}, time.Now())
	code := 0
	done.End(jobs.StatusDone, &code, "ok")
	mgr.TakeUnreported(jobs.ReportedWait)
	slow := mgr.Add(jobs.JobSpec{Command: "slow"}, time.Now())

	wt := CreateWaitTool(&WaitToolOptions{BackgroundJobs: mgr})
	params := json.RawMessage(fmt.Sprintf(`{"on":[%q]}`, done.Job.ID))
	res, err := wt.Execute(context.Background(), "w", params, nil)
	if err != nil {
		t.Fatalf("WaitTool err: %v", err)
	}
	text := res.Text()
	for _, want := range []string{
		"No background job ended within",
		"Waited on: " + done.Job.ID + ", " + slow.Job.ID,
		"Running: " + slow.Job.ID,
		"Already reported: " + done.Job.ID,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("timeout text = %q, want it to contain %q", text, want)
		}
	}
}
