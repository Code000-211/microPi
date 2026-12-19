package jobs

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestManagerLifecycleAndReports(t *testing.T) {
	mgr := NewManager()
	killed := false
	h1 := mgr.Add(JobSpec{
		Command:    "sleep 10",
		CWD:        "/tmp",
		PID:        101,
		OutputFile: "/tmp/bg1.log",
		Output:     func() string { return "live out" },
		Kill:       func() { killed = true },
	}, time.Now())
	if h1.Job.ID != "bg1" {
		t.Fatalf("got ID %q, want bg1", h1.Job.ID)
	}
	if out := mgr.Output("bg1"); out != "live out" {
		t.Fatalf("live output = %q, want live out", out)
	}
	if len(mgr.Running()) != 1 {
		t.Fatalf("running = %d, want 1", len(mgr.Running()))
	}

	code := 0
	h1.End(StatusDone, &code, "final tail")
	if len(mgr.Running()) != 0 {
		t.Fatalf("running after end = %d, want 0", len(mgr.Running()))
	}
	if !mgr.HasUnreported() {
		t.Fatal("expected HasUnreported = true")
	}
	ended := mgr.TakeUnreported(ReportedWait)
	if len(ended) != 1 || ended[0].ID != "bg1" {
		t.Fatalf("ended = %+v", ended)
	}
	report := FormatJobReport(ended)
	if !strings.Contains(report, "bg1") || !strings.Contains(report, "final tail") || !strings.Contains(report, "/tmp/bg1.log") {
		t.Fatalf("unexpected report: %s", report)
	}
	if mgr.HasUnreported() {
		t.Fatal("expected HasUnreported = false after take")
	}
	_ = killed
}

func TestManagerKillMarksKilled(t *testing.T) {
	mgr := NewManager()
	var h *JobHandle
	h = mgr.Add(JobSpec{
		Command: "long cmd",
		Kill: func() {
			code := 143
			h.End(StatusFailed, &code, "")
		},
	}, time.Now())
	if !mgr.Kill("bg1") {
		t.Fatal("Kill returned false")
	}
	j, ok := mgr.Get("bg1")
	if !ok || j.Status != StatusKilled {
		t.Fatalf("got %+v, want killed", j)
	}
}

func TestWaitForEndAndWake(t *testing.T) {
	mgr := NewManager()
	h := mgr.Add(JobSpec{Command: "sleep 1"}, time.Now())
	go func() {
		time.Sleep(30 * time.Millisecond)
		code := 0
		h.End(StatusDone, &code, "ok")
	}()
	outcome := mgr.WaitForEnd(context.Background(), 2*time.Second)
	if outcome != OutcomeEnded {
		t.Fatalf("outcome = %q, want ended", outcome)
	}
	mgr.TakeUnreported(ReportedWait)

	_ = mgr.Add(JobSpec{Command: "sleep 10"}, time.Now())
	go func() {
		time.Sleep(30 * time.Millisecond)
		mgr.Wake()
	}()
	outcome2 := mgr.WaitForEnd(context.Background(), 2*time.Second)
	if outcome2 != OutcomeWoken {
		t.Fatalf("outcome2 = %q, want woken", outcome2)
	}
}

func TestJobReporterBatchesAndSends(t *testing.T) {
	mgr := NewManager()
	var mu sync.Mutex
	var got [][]Job
	rep := NewJobReporter(mgr, func(ended []Job) {
		mu.Lock()
		got = append(got, ended)
		mu.Unlock()
	})
	defer rep.Dispose()

	h := mgr.Add(JobSpec{Command: "echo hi"}, time.Now())
	code := 0
	h.End(StatusDone, &code, "hi")

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || len(got[0]) != 1 || got[0][0].ID != "bg1" {
		t.Fatalf("unexpected reporter batches: %+v", got)
	}
}

// µPi: background-jobs.ts seconds(): JavaScript number text, tenths rounded, minutes from 60 s on.
func TestFormatSecondsMatchesMicroPi(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{12 * time.Second, "12 s"},
		{1540 * time.Millisecond, "1.5 s"},
		{1550 * time.Millisecond, "1.6 s"},
		{0, "0 s"},
		{59960 * time.Millisecond, "1 min 0 s"},
		{125400 * time.Millisecond, "2 min 5 s"},
		{125600 * time.Millisecond, "2 min 6 s"},
	} {
		if got := formatSeconds(tc.d); got != tc.want {
			t.Errorf("formatSeconds(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
	end := time.Now()
	start := end.Add(-12 * time.Second)
	code := 0
	report := FormatJobReport([]Job{{ID: "bg1", Command: "make", StartedAt: start, EndedAt: &end, ExitCode: &code, Status: StatusDone}})
	if report != "Background job bg1 (`make`) ended with exit code 0 after 12 s." {
		t.Fatalf("report = %q", report)
	}
}

// µPi: guards WaitAndTakeUnreported fast-path for already-ended bash jobs, non-positive timeouts, and pending subagent parent reports.
func TestWaitAndTakeUnreportedAlreadyEnded(t *testing.T) {
	mgr := NewManager()
	h1 := mgr.Add(JobSpec{Command: "echo 1"}, time.Now())
	code := 0
	h1.End(StatusDone, &code, "one")

	start := time.Now()
	outcome, ended := mgr.WaitAndTakeUnreported(t.Context(), 2*time.Second, ReportedWait)
	if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
		t.Fatalf("already-ended WaitAndTakeUnreported blocked for %v", elapsed)
	}
	if outcome != OutcomeEnded || len(ended) != 1 || ended[0].ID != "bg1" || ended[0].ReportedBy != ReportedWait {
		t.Fatalf("got (%q, %+v), want (ended, [bg1 reported by wait])", outcome, ended)
	}
	if mgr.HasUnreported() || mgr.HasWaiters() {
		t.Fatalf("post-condition failed: HasUnreported=%v HasWaiters=%v", mgr.HasUnreported(), mgr.HasWaiters())
	}

	// Non-positive timeout still claims already-ended jobs immediately.
	h2 := mgr.Add(JobSpec{Command: "echo 2"}, time.Now())
	h2.End(StatusDone, &code, "two")
	outcome2, ended2 := mgr.WaitAndTakeUnreported(t.Context(), 0, "")
	if outcome2 != OutcomeEnded || len(ended2) != 1 || ended2[0].ID != "bg2" || ended2[0].ReportedBy != ReportedWait {
		t.Fatalf("d=0 already-ended got (%q, %+v), want (ended, [bg2 reported by wait])", outcome2, ended2)
	}

	// Subagent pending parent report is returned with PendingReport preserved in snapshot and cleared in manager.
	sub := mgr.Add(JobSpec{Kind: KindSubagent, Role: "worker"}, time.Now())
	sub.NotifyParent("milestone finished")
	outcome3, ended3 := mgr.WaitAndTakeUnreported(t.Context(), time.Second, ReportedBash)
	if outcome3 != OutcomeEnded || len(ended3) != 1 || ended3[0].ID != sub.Job.ID || ended3[0].PendingReport != "milestone finished" || ended3[0].ReportedBy != ReportedBash {
		t.Fatalf("subagent notify got (%q, %+v)", outcome3, ended3)
	}
	if mgr.HasUnreported() {
		t.Fatal("expected PendingReport cleared after WaitAndTakeUnreported")
	}
	if snap, ok := mgr.Get(sub.Job.ID); !ok || snap.PendingReport != "" {
		t.Fatalf("manager still holds PendingReport: %+v", snap)
	}
}

// µPi: guards WaitAndTakeUnreported timeout, non-positive durations, Wake, and abort semantics (never consuming unreported jobs on abort).
func TestWaitAndTakeUnreportedTimeoutWakeAbort(t *testing.T) {
	mgr := NewManager()
	_ = mgr.Add(JobSpec{Command: "sleep 60"}, time.Now())

	// Short timeout returns OutcomeTimeout and cleans up waiter.
	outcome, ended := mgr.WaitAndTakeUnreported(t.Context(), 20*time.Millisecond, ReportedWait)
	if outcome != OutcomeTimeout || len(ended) != 0 || mgr.HasWaiters() {
		t.Fatalf("timeout got (%q, %+v) HasWaiters=%v", outcome, ended, mgr.HasWaiters())
	}

	// Zero and negative durations return OutcomeTimeout immediately.
	for _, d := range []time.Duration{0, -time.Second} {
		o, e := mgr.WaitAndTakeUnreported(t.Context(), d, ReportedWait)
		if o != OutcomeTimeout || len(e) != 0 || mgr.HasWaiters() {
			t.Fatalf("d=%v got (%q, %+v) HasWaiters=%v", d, o, e, mgr.HasWaiters())
		}
	}

	// Wake unblocks waiting caller with OutcomeWoken.
	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	wakeCh := make(chan waitRes, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreported(t.Context(), 2*time.Second, ReportedWait)
		wakeCh <- waitRes{o, e}
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	mgr.Wake()
	res := <-wakeCh
	if res.outcome != OutcomeWoken || len(res.ended) != 0 || mgr.HasWaiters() {
		t.Fatalf("wake got (%q, %+v) HasWaiters=%v", res.outcome, res.ended, mgr.HasWaiters())
	}

	// Canceled ctx during wait returns OutcomeAborted without leaving a waiter.
	ctx, cancel := context.WithCancel(t.Context())
	abortCh := make(chan waitRes, 1)
	go func() {
		o, e := mgr.WaitAndTakeUnreported(ctx, 2*time.Second, ReportedWait)
		abortCh <- waitRes{o, e}
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	cancel()
	abortRes := <-abortCh
	if abortRes.outcome != OutcomeAborted || len(abortRes.ended) != 0 || mgr.HasWaiters() {
		t.Fatalf("abort during wait got (%q, %+v) HasWaiters=%v", abortRes.outcome, abortRes.ended, mgr.HasWaiters())
	}

	// Already-canceled ctx with pre-ended job must NOT consume the unreported job.
	hEnded := mgr.Add(JobSpec{Command: "done"}, time.Now())
	code := 0
	hEnded.End(StatusDone, &code, "ok")
	oPre, ePre := mgr.WaitAndTakeUnreported(ctx, time.Second, ReportedWait)
	if oPre != OutcomeAborted || len(ePre) != 0 {
		t.Fatalf("pre-canceled got (%q, %+v), want (aborted, nil)", oPre, ePre)
	}
	if !mgr.HasUnreported() {
		t.Fatal("pre-canceled WaitAndTakeUnreported consumed unreported job")
	}
}

// µPi: guards settle-window batching, early exit when all running jobs finish, and Wake cutting settle short while preventing JobReporter theft.
func TestWaitAndTakeUnreportedSettleBatchingEarlyExitAndWake(t *testing.T) {
	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	code := 0

	t.Run("batching while another job stays running", func(t *testing.T) {
		mgr := NewManager()
		mgr.settleWindow = 120 * time.Millisecond

		var repMu sync.Mutex
		var stolen [][]Job
		rep := NewJobReporter(mgr, func(ended []Job) {
			repMu.Lock()
			stolen = append(stolen, ended)
			repMu.Unlock()
		})
		defer rep.Dispose()

		j1 := mgr.Add(JobSpec{Command: "j1"}, time.Now())
		j2 := mgr.Add(JobSpec{Command: "j2"}, time.Now())
		j3 := mgr.Add(JobSpec{Command: "j3"}, time.Now())

		ch := make(chan waitRes, 1)
		go func() {
			o, e := mgr.WaitAndTakeUnreported(t.Context(), 2*time.Second, ReportedWait)
			ch <- waitRes{o, e}
		}()
		for !mgr.HasWaiters() {
			runtime.Gosched()
		}
		j1.End(StatusDone, &code, "1")
		time.Sleep(20 * time.Millisecond)
		j2.End(StatusDone, &code, "2")

		res := <-ch
		if res.outcome != OutcomeEnded || len(res.ended) != 2 {
			t.Fatalf("batching got (%q, %+v), want 2 ended jobs", res.outcome, res.ended)
		}
		if res.ended[0].ID != j1.Job.ID || res.ended[1].ID != j2.Job.ID {
			t.Fatalf("batching IDs = [%s, %s], want [%s, %s]", res.ended[0].ID, res.ended[1].ID, j1.Job.ID, j2.Job.ID)
		}
		if len(mgr.Running()) != 1 || mgr.Running()[0].ID != j3.Job.ID {
			t.Fatalf("running = %+v, want only %s", mgr.Running(), j3.Job.ID)
		}

		repMu.Lock()
		defer repMu.Unlock()
		if len(stolen) != 0 {
			t.Fatalf("JobReporter stole %d batches: %+v", len(stolen), stolen)
		}
	})

	t.Run("early exit when last running job finishes", func(t *testing.T) {
		mgr := NewManager()
		mgr.settleWindow = 2 * time.Second

		var repMu sync.Mutex
		var stolen [][]Job
		rep := NewJobReporter(mgr, func(ended []Job) {
			repMu.Lock()
			stolen = append(stolen, ended)
			repMu.Unlock()
		})
		defer rep.Dispose()

		j4 := mgr.Add(JobSpec{Command: "j4"}, time.Now())
		j5 := mgr.Add(JobSpec{Command: "j5"}, time.Now())
		start := time.Now()
		ch := make(chan waitRes, 1)
		go func() {
			o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
			ch <- waitRes{o, e}
		}()
		for !mgr.HasWaiters() {
			runtime.Gosched()
		}
		j4.End(StatusDone, &code, "4")
		time.Sleep(20 * time.Millisecond)
		j5.End(StatusDone, &code, "5")
		res := <-ch
		if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
			t.Fatalf("early settle exit took %v, want < 500ms", elapsed)
		}
		if res.outcome != OutcomeEnded || len(res.ended) != 2 {
			t.Fatalf("early exit got (%q, %+v), want 2 jobs", res.outcome, res.ended)
		}

		repMu.Lock()
		defer repMu.Unlock()
		if len(stolen) != 0 {
			t.Fatalf("JobReporter stole %d batches: %+v", len(stolen), stolen)
		}
	})

	t.Run("wake cuts settle window short", func(t *testing.T) {
		mgr := NewManager()
		mgr.settleWindow = 2 * time.Second

		var repMu sync.Mutex
		var stolen [][]Job
		rep := NewJobReporter(mgr, func(ended []Job) {
			repMu.Lock()
			stolen = append(stolen, ended)
			repMu.Unlock()
		})
		defer rep.Dispose()

		j6 := mgr.Add(JobSpec{Command: "j6"}, time.Now())
		_ = mgr.Add(JobSpec{Command: "j7"}, time.Now())
		start := time.Now()
		ch := make(chan waitRes, 1)
		go func() {
			o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
			ch <- waitRes{o, e}
		}()
		for !mgr.HasWaiters() {
			runtime.Gosched()
		}
		j6.End(StatusDone, &code, "6")
		time.Sleep(20 * time.Millisecond)
		mgr.Wake()
		res := <-ch
		if elapsed := time.Since(start); elapsed >= 500*time.Millisecond {
			t.Fatalf("wake during settle took %v, want < 500ms", elapsed)
		}
		if res.outcome != OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != j6.Job.ID {
			t.Fatalf("wake during settle got (%q, %+v), want [j6]", res.outcome, res.ended)
		}

		repMu.Lock()
		defer repMu.Unlock()
		if len(stolen) != 0 {
			t.Fatalf("JobReporter stole %d batches: %+v", len(stolen), stolen)
		}
	})
}

// µPi: stress-tests atomic WaitAndTakeUnreported against concurrent JobReporter timers and direct report() hammering to prove 0 stolen jobs under -race.
func TestWaitAndTakeUnreportedNoJobReporterTheftRace(t *testing.T) {
	mgr := NewManager()
	mgr.settleWindow = 2 * time.Millisecond

	var repMu sync.Mutex
	var reportedByReporter []Job
	delivered := make(chan []Job, 4)
	rep := NewJobReporter(mgr, func(ended []Job) {
		repMu.Lock()
		reportedByReporter = append(reportedByReporter, ended...)
		repMu.Unlock()
		select {
		case delivered <- ended:
		default:
		}
	})
	defer rep.Dispose()

	stopHammer := make(chan struct{})
	var hammerWG sync.WaitGroup
	for range 2 {
		hammerWG.Go(func() {
			for {
				select {
				case <-stopHammer:
					return
				default:
					rep.report()
					runtime.Gosched()
				}
			}
		})
	}

	type waitRes struct {
		outcome WaitOutcome
		ended   []Job
	}
	waitOne := func(expectedID string, endFn func()) {
		t.Helper()
		ch := make(chan waitRes, 1)
		go func() {
			o, e := mgr.WaitAndTakeUnreported(t.Context(), 5*time.Second, ReportedWait)
			ch <- waitRes{o, e}
		}()
		for !mgr.HasWaiters() {
			runtime.Gosched()
		}
		endFn()
		res := <-ch
		if res.outcome != OutcomeEnded || len(res.ended) != 1 || res.ended[0].ID != expectedID || res.ended[0].ReportedBy != ReportedWait {
			t.Fatalf("expected (ended, [%s by wait]), got (%q, %+v)", expectedID, res.outcome, res.ended)
		}
	}

	code := 0
	for i := range 150 {
		if i%2 == 1 {
			j1 := mgr.Add(JobSpec{Command: "odd"}, time.Now())
			waitOne(j1.Job.ID, func() {
				j1.End(StatusDone, &code, "ok")
			})
			continue
		}
		// Even iterations keep j2 running when j1 ends so WaitAndTakeUnreported enters the 2ms settle window
		// and collides directly with JobReporter's 2ms timer and the hammer goroutines.
		j1 := mgr.Add(JobSpec{Command: "even1"}, time.Now())
		j2 := mgr.Add(JobSpec{Command: "even2"}, time.Now())
		waitOne(j1.Job.ID, func() {
			j1.End(StatusDone, &code, "ok1")
		})
		waitOne(j2.Job.ID, func() {
			j2.End(StatusDone, &code, "ok2")
		})
	}

	close(stopHammer)
	hammerWG.Wait()

	repMu.Lock()
	stolenCount := len(reportedByReporter)
	repMu.Unlock()
	if stolenCount != 0 {
		t.Fatalf("JobReporter stole %d jobs during WaitAndTakeUnreported", stolenCount)
	}

	// Liveness: when no waiter is active, JobReporter still delivers completions normally.
	jFinal := mgr.Add(JobSpec{Command: "final"}, time.Now())
	jFinal.End(StatusDone, &code, "done")
	select {
	case batch := <-delivered:
		if len(batch) != 1 || batch[0].ID != jFinal.Job.ID || batch[0].ReportedBy != ReportedMessage {
			t.Fatalf("unexpected idle JobReporter batch: %+v", batch)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for idle JobReporter delivery")
	}
}

// µPi: guards the idle root waking for its own background job while a subagent is parked in wait: the subagent's
// waiter cannot claim a root job, so it must not hold back the root's JobReporter (the agent only learned of a finished
// run when the user asked again).
func TestJobReporterNotBlockedBySubagentWaiter(t *testing.T) {
	mgr := NewManager()
	mgr.settleWindow = 10 * time.Millisecond
	delivered := make(chan []Job, 4)
	rep := NewJobReporter(mgr, func(ended []Job) { delivered <- ended })
	defer rep.Dispose()

	sub := mgr.Add(JobSpec{Kind: KindSubagent, Command: "sub"}, time.Now())
	ctx, cancel := context.WithCancel(t.Context())
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		// A subagent's wait tool registers a scoped waiter (computeWaitScope), which a root job's end does not wake.
		mgr.WaitAndTakeUnreportedScoped(ctx, time.Minute, ReportedWait, sub.Job.ID, JobScope{"bg-other": true})
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}

	code := 0
	root := mgr.Add(JobSpec{Command: "train"}, time.Now())
	root.End(StatusDone, &code, "ok")

	select {
	case ended := <-delivered:
		if len(ended) != 1 || ended[0].ID != root.Job.ID {
			t.Fatalf("reported %+v, want only %s", ended, root.Job.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("root job report held back by a subagent's waiter")
	}
	cancel()
	<-waitDone
}

// µPi: a subagent's own job stays with its parked waiter; the root reporter keeps it until the waiter claims it.
func TestJobReporterLeavesSubagentJobToItsWaiter(t *testing.T) {
	mgr := NewManager()
	mgr.settleWindow = 10 * time.Millisecond
	delivered := make(chan []Job, 4)
	rep := NewJobReporter(mgr, func(ended []Job) { delivered <- ended })
	defer rep.Dispose()

	sub := mgr.Add(JobSpec{Kind: KindSubagent, Command: "sub"}, time.Now())
	child := mgr.Add(JobSpec{Command: "child", ParentID: sub.Job.ID}, time.Now())
	got := make(chan []Job, 1)
	go func() {
		_, ended := mgr.WaitAndTakeUnreportedScoped(t.Context(), 5*time.Second, ReportedWait, sub.Job.ID, nil)
		got <- ended
	}()
	for !mgr.HasWaiters() {
		runtime.Gosched()
	}
	code := 0
	child.End(StatusDone, &code, "ok")
	ended := <-got
	if len(ended) != 1 || ended[0].ID != child.Job.ID {
		t.Fatalf("subagent waiter got %+v, want %s", ended, child.Job.ID)
	}
	select {
	case stolen := <-delivered:
		t.Fatalf("JobReporter took the subagent's job: %+v", stolen)
	case <-time.After(50 * time.Millisecond):
	}
}
