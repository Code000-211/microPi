package jobs

import (
	"sync"
	"testing"
	"time"
)

// endJob ends a job deterministically with exit code 0.
func endJob(t *testing.T, h *JobHandle, tail string) {
	t.Helper()
	code := 0
	h.End(StatusDone, &code, tail)
}

// waitCount blocks until the manager has at least n registered waiters. A previous waiter can
// still be unregistering when the next one registers, so an exact count would race.
func waitCount(t *testing.T, mgr *Manager, n int) {
	t.Helper()
	for {
		mgr.mu.Lock()
		got := len(mgr.waiters)
		mgr.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// µPi: 'Hardened wait' D5 audience-aware take. Owner claims its own job's report, a watching
// agent claims a watched job's report, a non-owner non-watcher claims nothing, and root claims
// whatever is left as the fallback sink.
func TestScopedTakeAudience(t *testing.T) {
	mgr := NewManager()
	// bg1 belongs to sub8 (a bash job sub8 spawned); bg2 belongs to root.
	own := mgr.Add(JobSpec{Command: "sub8 job", ParentID: "sub8"}, time.Now())
	rootJob := mgr.Add(JobSpec{Command: "root job"}, time.Now())
	endJob(t, own, "own output")
	endJob(t, rootJob, "root output")

	// sub8 claims its own job's report.
	outcome, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "sub8", nil)
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].ID != own.Job.ID || ended[0].ReportedBy != ReportedWait {
		t.Fatalf("sub8 scoped take = (%q, %+v), want (ended, [%s])", outcome, ended, own.Job.ID)
	}

	// A non-owner non-watcher claims nothing: the fast-path take skips jobs outside its audience.
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "sub7", JobScope{})
	if outcome != OutcomeTimeout || len(ended) != 0 {
		t.Fatalf("sub7 scoped take = (%q, %+v), want (timeout, nil)", outcome, ended)
	}

	// A watching agent claims the job it watches.
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "sub9", JobScope{rootJob.Job.ID: true})
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].ID != rootJob.Job.ID {
		t.Fatalf("sub9 watching scoped take = (%q, %+v), want (ended, [%s])", outcome, ended, rootJob.Job.ID)
	}

	// Root is the fallback sink: everything claimed, nothing left.
	if mgr.HasUnreported() {
		t.Fatal("expected no unreported reports left after scoped takes")
	}
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "", nil)
	if outcome != OutcomeTimeout || len(ended) != 0 {
		t.Fatalf("root scoped take = (%q, %+v), want (timeout, nil): nothing left to claim", outcome, ended)
	}
}

// µPi: 'Hardened wait' D4. A hub-wide Wake must not interrupt a subagent session's scoped
// waiter, and a wake aimed at another agent must not either; only the owner's targeted wake
// (or an event in the waiter's audience) releases it.
func TestScopedWakeTargeting(t *testing.T) {
	mgr := NewManager()
	own := mgr.Add(JobSpec{Command: "sub8 job", ParentID: "sub8"}, time.Now())
	other := mgr.Add(JobSpec{Command: "root job"}, time.Now())

	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	ch := make(chan waitRes, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, "sub8", JobScope{own.Job.ID: true})
		ch <- waitRes{o, e}
	}()
	waitCount(t, mgr, 1)

	// Hub-wide wake (root user input) leaves the scoped waiter parked.
	mgr.Wake()
	select {
	case res := <-ch:
		t.Fatalf("hub-wide Wake released the scoped waiter: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}

	// A wake aimed at another agent leaves it parked.
	mgr.WakeAgent("sub7")
	select {
	case res := <-ch:
		t.Fatalf("WakeAgent(sub7) released the scoped waiter: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}

	// An event outside the audience (root's job ends) leaves it parked.
	endJob(t, other, "root output")
	select {
	case res := <-ch:
		t.Fatalf("root job end released the scoped waiter: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}

	// The owner's targeted wake releases it.
	mgr.WakeAgent("sub8")
	select {
	case res := <-ch:
		if res.outcome != OutcomeWoken {
			t.Fatalf("WakeAgent(sub8) outcome = %q, want woken", res.outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WakeAgent(sub8) did not release the scoped waiter")
	}

	// Drain the root job's unreported report so the legacy waiter below parks: a pending
	// report short-circuits WaitForEnd's fast path instead of registering a waiter.
	if outcome, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "", nil); len(ended) != 1 || ended[0].ID != other.Job.ID {
		t.Fatalf("root drain take = (%q, %+v), want (ended, [%s])", outcome, ended, other.Job.ID)
	}

	// The mirror case: a root legacy waiter is woken by the hub-wide Wake and untouched by a
	// wake aimed at a subagent.
	rootCh := make(chan WaitOutcome, 1)
	go func() {
		rootCh <- mgr.WaitForEnd(t.Context(), 5*time.Second)
	}()
	waitCount(t, mgr, 1)
	mgr.WakeAgent("sub8")
	select {
	case o := <-rootCh:
		t.Fatalf("WakeAgent(sub8) released the root waiter: %q", o)
	case <-time.After(100 * time.Millisecond):
	}
	mgr.Wake()
	select {
	case o := <-rootCh:
		if o != OutcomeWoken {
			t.Fatalf("hub-wide Wake outcome = %q, want woken", o)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("hub-wide Wake did not release the root waiter")
	}
}

// µPi: 'Hardened wait' D4. A job event wakes exactly the waiters whose audience includes it:
// waiters watching the job and its owner; hub-wide legacy waiters still see every event.
// When several audient waiters wake on one event, the report is claimed exactly once, by one
// of them (the claim is serialized under the manager lock).
func TestScopedWaiterWokenByAudienceEvents(t *testing.T) {
	mgr := NewManager()
	mgr.settleWindow = 5 * time.Millisecond
	own := mgr.Add(JobSpec{Command: "sub8 job", ParentID: "sub8"}, time.Now())
	unwatched := mgr.Add(JobSpec{Command: "sub7 job", ParentID: "sub7"}, time.Now())

	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	ownerCh := make(chan waitRes, 1)
	watcherCh := make(chan waitRes, 1)
	legacyCh := make(chan waitRes, 1)
	var (
		claimsMu sync.Mutex
		claims   []string
	)
	record := func(res waitRes, by string) {
		for _, j := range res.ended {
			claimsMu.Lock()
			claims = append(claims, by+":"+j.ID)
			claimsMu.Unlock()
		}
	}
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, "sub8", JobScope{own.Job.ID: true})
		res := waitRes{o, e}
		record(res, "owner")
		ownerCh <- res
	}()
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, "sub9", JobScope{own.Job.ID: true})
		res := waitRes{o, e}
		record(res, "watcher")
		watcherCh <- res
	}()
	go func() {
		o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
		res := waitRes{o, e}
		record(res, "legacy")
		legacyCh <- res
	}()
	waitCount(t, mgr, 3)

	// A job outside every scoped audience ends: only the legacy waiter is released, and it
	// claims that job.
	endJob(t, unwatched, "sub7 output")
	select {
	case res := <-legacyCh:
		if res.outcome != OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != unwatched.Job.ID {
			t.Fatalf("legacy waiter = (%q, %+v), want (ended, [%s])", res.outcome, res.ended, unwatched.Job.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("legacy waiter was not released by an out-of-scope job end")
	}
	select {
	case res := <-ownerCh:
		t.Fatalf("owner waiter released by an unwatched job end: (%q, %+v)", res.outcome, res.ended)
	case res := <-watcherCh:
		t.Fatalf("watcher waiter released by an unwatched job end: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}

	// The audience job ends: both scoped waiters are released and the report is claimed
	// exactly once by one of them.
	endJob(t, own, "sub8 output")
	var ownerRes, watcherRes waitRes
	select {
	case ownerRes = <-ownerCh:
	case <-time.After(2 * time.Second):
		t.Fatal("owner waiter was not released by its job's end")
	}
	select {
	case watcherRes = <-watcherCh:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher waiter was not released by its job's end")
	}
	if ownerRes.outcome != OutcomeEnded || watcherRes.outcome != OutcomeEnded {
		t.Fatalf("audience waiters = (%q, %+v) and (%q, %+v), want ended", ownerRes.outcome, ownerRes.ended, watcherRes.outcome, watcherRes.ended)
	}
	claimsMu.Lock()
	defer claimsMu.Unlock()
	var ownClaims int
	for _, c := range claims {
		if c == "owner:"+own.Job.ID || c == "watcher:"+own.Job.ID {
			ownClaims++
		}
	}
	if ownClaims != 1 {
		t.Fatalf("audience job report claimed %d times, want exactly 1 (claims: %v)", ownClaims, claims)
	}
}

// µPi: 'Hardened wait' D6/Bug B. An addressed hub message wakes the recipient session's scoped
// waiters only, leaves inbox delivery unchanged, and records a claimable addressed entry the
// recipient's next scoped take claims; root claims no one's addressed messages.
func TestAddressedMessageWakesRecipientOnlyAndIsClaimable(t *testing.T) {
	mgr := NewManager()
	var delivered []HubMessage
	var mu sync.Mutex
	sub := mgr.Add(JobSpec{
		Kind:    KindSubagent,
		Role:    "worker",
		Command: "sub8 session",
		Deliver: func(msg HubMessage) error {
			mu.Lock()
			delivered = append(delivered, msg)
			mu.Unlock()
			return nil
		},
	}, time.Now())

	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}

	msg, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "check the race conditions too")
	if err != nil {
		t.Fatalf("SendMessage(root->sub): %v", err)
	}
	mu.Lock()
	gotDelivered := len(delivered)
	mu.Unlock()
	if gotDelivered != 1 {
		t.Fatalf("inbox deliveries = %d, want 1: addressed delivery must stay unchanged", gotDelivered)
	}

	// Root cannot claim the addressed entry: it belongs to the recipient session.
	outcome, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, "", nil)
	if outcome != OutcomeTimeout || len(ended) != 0 {
		t.Fatalf("root claimed an addressed entry: (%q, %+v)", outcome, ended)
	}

	// The recipient's scoped take claims the addressed entry and clears it.
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, sub.Job.ID, nil)
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].ID != sub.Job.ID {
		t.Fatalf("recipient take = (%q, %+v), want (ended, [%s])", outcome, ended, sub.Job.ID)
	}
	if len(ended[0].PendingAddressed) != 1 || ended[0].PendingAddressed[0].ID != msg.ID || ended[0].PendingAddressed[0].Body != msg.Body {
		t.Fatalf("claimed addressed entry = %+v, want [%+v]", ended[0].PendingAddressed, msg)
	}
	if snap, ok := mgr.Get(sub.Job.ID); !ok || len(snap.PendingAddressed) != 0 {
		t.Fatalf("manager still holds the addressed entry: %+v", snap)
	}
	outcome, ended = mgr.WaitAndTakeUnreportedScoped(t.Context(), 0, ReportedWait, sub.Job.ID, nil)
	if outcome != OutcomeTimeout || len(ended) != 0 {
		t.Fatalf("second recipient take = (%q, %+v), want (timeout, nil): entry claimed once", outcome, ended)
	}

	// A parked recipient waiter is woken by the addressed message and claims the entry in the
	// same call; no other session's waiter is released.
	recipientCh2 := make(chan waitRes, 1)
	otherCh := make(chan waitRes, 1)
	legacyCh := make(chan waitRes, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, sub.Job.ID, nil)
		recipientCh2 <- waitRes{o, e}
	}()
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, "sub7", JobScope{"bg-unwatched": true})
		otherCh <- waitRes{o, e}
	}()
	go func() {
		o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
		legacyCh <- waitRes{o, e}
	}()
	waitCount(t, mgr, 3)

	msg2, err := mgr.SendMessage(RootAgentID, sub.Job.ID, "second message")
	if err != nil {
		t.Fatalf("SendMessage(root->sub) second: %v", err)
	}
	select {
	case res := <-recipientCh2:
		if res.outcome != OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != sub.Job.ID {
			t.Fatalf("recipient waiter = (%q, %+v), want (ended, [%s] with the addressed entry)", res.outcome, res.ended, sub.Job.ID)
		}
		if len(res.ended[0].PendingAddressed) != 1 || res.ended[0].PendingAddressed[0].ID != msg2.ID {
			t.Fatalf("woken recipient claimed %+v, want [%+v]", res.ended[0].PendingAddressed, msg2)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("addressed message did not wake the recipient's scoped waiter")
	}
	select {
	case res := <-otherCh:
		t.Fatalf("message to another agent released sub7's waiter: (%q, %+v)", res.outcome, res.ended)
	case res := <-legacyCh:
		t.Fatalf("addressed message to a subagent released root's legacy waiter: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}

	// Release the remaining waiters so the test does not leak parked goroutines.
	mgr.WakeAgent("sub7")
	mgr.Wake()
	<-otherCh
	<-legacyCh
}

// µPi: 'Hardened wait' D4. A subagent's report to root wakes root's legacy waiters (unchanged)
// but not a scoped waiter whose audience excludes the sender.
func TestMessageToRootWakesAudienceOnly(t *testing.T) {
	mgr := NewManager()
	sender := mgr.Add(JobSpec{Kind: KindSubagent, Role: "worker", Command: "sub8 session"}, time.Now())

	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	legacyCh := make(chan waitRes, 1)
	scopedCh := make(chan waitRes, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
		legacyCh <- waitRes{o, e}
	}()
	go func() {
		o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, "sub7", JobScope{"bg-some-other": true})
		scopedCh <- waitRes{o, e}
	}()
	waitCount(t, mgr, 2)

	if _, err := mgr.SendMessage(sender.Job.ID, RootAgentID, "report from sub8"); err != nil {
		t.Fatalf("SendMessage(sub8->root): %v", err)
	}
	select {
	case res := <-legacyCh:
		if res.outcome != OutcomeEnded {
			t.Fatalf("legacy waiter outcome = %q, want ended", res.outcome)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message to root did not wake root's legacy waiter")
	}
	select {
	case res := <-scopedCh:
		t.Fatalf("scoped waiter outside the sender's audience was released: (%q, %+v)", res.outcome, res.ended)
	case <-time.After(100 * time.Millisecond):
	}
	// µPi: 'Hardened wait' test nit: the scoped waiter's owner is "sub7", so the cleanup
	// wake must target sub7; WakeAgent("root") would not release it and the test would ride
	// the full 5s timeout.
	mgr.WakeAgent("sub7")
	<-scopedCh
}

// µPi: 'Hardened wait' D4 race stress. Concurrent scoped waits, wakes, and job ends on one
// shared hub: every report is claimed at most once per claimant kind, no deadlock, and -race
// stays clean.
func TestScopedWaitRaceStress(t *testing.T) {
	mgr := NewManager()
	mgr.settleWindow = 2 * time.Millisecond

	type claim struct {
		jobID string
		by    string
	}
	var (
		mu     sync.Mutex
		claims []claim
	)
	record := func(jobs []Job, by string) {
		mu.Lock()
		for _, j := range jobs {
			claims = append(claims, claim{j.ID, by})
		}
		mu.Unlock()
	}

	const rounds = 60
	agents := []string{"subA", "subB"}
	for i := range rounds {
		owner := agents[i%len(agents)]
		j := mgr.Add(JobSpec{Command: "job", ParentID: owner}, time.Now())

		// One scoped waiter for the owner, one legacy waiter, both parked on this job.
		var waitWG sync.WaitGroup
		waitWG.Add(3)
		go func() {
			defer waitWG.Done()
			o, e := mgr.WaitAndTakeUnreportedScoped(t.Context(), 2*time.Second, ReportedWait, owner, JobScope{j.Job.ID: true})
			if o == OutcomeEnded {
				record(e, owner)
			}
		}()
		go func() {
			defer waitWG.Done()
			o, e := mgr.WaitAndTakeUnreported(t.Context(), 2*time.Second, ReportedWait)
			if o == OutcomeEnded {
				record(e, "legacy")
			}
		}()
		// Both waiters park before the job ends, so endJob's signal cannot be missed and no
		// round waits out a full timeout.
		waitCount(t, mgr, 2)

		// Concurrent noise: wakes aimed at every agent race the job end. A woken waiter returns
		// without claiming; the report is still claimed exactly once by whoever takes it, so the
		// claim bookkeeping below holds in every interleaving. The noise stays inside this round
		// (waitWG) so it cannot wake a later round's waiters before they park.
		go func() {
			defer waitWG.Done()
			for _, id := range agents {
				mgr.WakeAgent(id)
			}
		}()

		endJob(t, j, "done")
		waitWG.Wait()
	}

	// Each job report is claimed at most once per claimant kind: a second claimant of the same
	// report would find nothing to take.
	seen := map[string]int{}
	for _, c := range claims {
		seen[c.jobID+"|"+c.by]++
	}
	for key, n := range seen {
		if n > 1 {
			t.Fatalf("job report claimed %d times by the same audience: %s", n, key)
		}
	}
	if len(claims) == 0 {
		t.Fatal("no reports claimed during the stress run")
	}
}
