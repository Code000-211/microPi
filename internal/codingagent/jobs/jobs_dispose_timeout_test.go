package jobs

import (
	"testing"
	"time"
)

// µPi: guards that JobReporter.Dispose bounds its wait so a stalled send callback
// (e.g. SendCustomMessage waiting on a provider turn) cannot deadlock Session.Close / /new.
func TestJobReporterDisposeBoundsStalledSend(t *testing.T) {
	orig := jobReporterDisposeTimeout
	jobReporterDisposeTimeout = 60 * time.Millisecond
	t.Cleanup(func() { jobReporterDisposeTimeout = orig })

	mgr := NewManager()
	mgr.settleWindow = 5 * time.Millisecond

	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	reporter := NewJobReporter(mgr, func(_ []Job) {
		close(entered)
		<-release
	})

	h := mgr.Add(JobSpec{Command: "sleep 1"}, time.Now())
	code := 0
	h.End(StatusDone, &code, "")

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for reporter send callback")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		reporter.Dispose()
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("JobReporter.Dispose hung on stalled send callback")
	}
}
