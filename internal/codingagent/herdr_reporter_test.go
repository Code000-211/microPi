package codingagent

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/tui"
)

// TestHerdrReporterDisabledOutsideHerdr guards that NewHerdrReporter returns nil
// when HERDR_ENV != 1 or required Herdr variables are missing.
func TestHerdrReporterDisabledOutsideHerdr(t *testing.T) {
	noop := func(context.Context, string, []string) error { return nil }
	now := func() int64 { return 1000 }

	if r := newHerdrReporterWith(func(string) string { return "" }, nil, noop, now); r != nil {
		t.Fatal("expected nil reporter when HERDR_ENV is unset")
	}
	if r := newHerdrReporterWith(func(k string) string {
		if k == "HERDR_ENV" {
			return "1"
		}
		return ""
	}, nil, noop, now); r != nil {
		t.Fatal("expected nil reporter when HERDR_PANE_ID / HERDR_BIN_PATH are missing")
	}
}

// TestHerdrReporterLifecycleAndResume guards µPi's native Herdr integration:
// state mapping (working/blocked/idle), resume command flags, monotonic --seq,
// and pane release on exit.
func TestHerdrReporterLifecycleAndResume(t *testing.T) {
	env := map[string]string{
		"HERDR_ENV":      "1",
		"HERDR_PANE_ID":  "w1:p2",
		"HERDR_BIN_PATH": "/usr/local/bin/herdr",
	}

	var (
		mu    sync.Mutex
		calls [][]string
		done  = make(chan struct{}, 8)
	)
	runner := func(_ context.Context, bin string, args []string) error {
		if bin != "/usr/local/bin/herdr" {
			t.Errorf("bin = %q, want /usr/local/bin/herdr", bin)
		}
		mu.Lock()
		calls = append(calls, slices.Clone(args))
		mu.Unlock()
		done <- struct{}{}
		return nil
	}
	waitCall := func(wantCount int) []string {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			mu.Lock()
			if len(calls) >= wantCount {
				got := calls[wantCount-1]
				mu.Unlock()
				return got
			}
			mu.Unlock()
			select {
			case <-done:
			case <-deadline:
				t.Fatalf("timed out waiting for herdr call #%d", wantCount)
			}
		}
	}

	var clock int64 = 5000
	r := newHerdrReporterWith(
		func(k string) string { return env[k] },
		func() (string, string) { return "sess-42", "/home/u/.micropi/sessions/s42.jsonl" },
		runner,
		func() int64 { return clock }, // constant clock verifies monotonic seq bump
	)
	if r == nil {
		t.Fatal("expected non-nil HerdrReporter inside Herdr env")
	}

	r.Report(tui.ProgramStatus{State: tui.ProgramStateWorking})
	call1 := waitCall(1)
	if !slices.Contains(call1, "report-agent") || !slices.Contains(call1, "working") {
		t.Fatalf("call1 = %v, want report-agent working", call1)
	}
	if !slices.Contains(call1, "--agent-session-id") || !slices.Contains(call1, "sess-42") {
		t.Fatalf("call1 missing session id: %v", call1)
	}
	if !slices.Contains(call1, "--") || !slices.Contains(call1, "--session") {
		t.Fatalf("call1 missing resume argv: %v", call1)
	}

	r.Report(tui.ProgramStatus{State: tui.ProgramStateBlocked, Message: "Approve deploy?"})
	call2 := waitCall(2)
	if !slices.Contains(call2, "blocked") || !slices.Contains(call2, "--message") || !slices.Contains(call2, "Approve deploy?") {
		t.Fatalf("call2 = %v, want blocked with --message", call2)
	}

	r.Report(tui.ProgramStatus{State: tui.ProgramStateDone})
	call3 := waitCall(3)
	if !slices.Contains(call3, "idle") {
		t.Fatalf("call3 = %v, want Done mapped to idle", call3)
	}

	r.Release()
	call4 := waitCall(4)
	if !slices.Contains(call4, "release-agent") || !slices.Contains(call4, "w1:p2") {
		t.Fatalf("call4 = %v, want release-agent w1:p2", call4)
	}

	// Verify strictly increasing --seq across all 4 calls.
	var prevSeq int64
	for i, c := range [][]string{call1, call2, call3, call4} {
		idx := slices.Index(c, "--seq")
		if idx < 0 || idx+1 >= len(c) {
			t.Fatalf("call %d missing --seq: %v", i+1, c)
		}
		seq, err := strconv.ParseInt(c[idx+1], 10, 64)
		if err != nil || seq <= prevSeq {
			t.Fatalf("call %d seq=%q not strictly greater than %d", i+1, c[idx+1], prevSeq)
		}
		prevSeq = seq
	}
}

// TestBuildHerdrResumeArgvValidation guards Herdr's resume_argv rules:
// apostrophes and control characters must be omitted rather than causing invalid_resume_argv.
func TestBuildHerdrResumeArgvValidation(t *testing.T) {
	if got := buildHerdrResumeArgv("/tmp/good-session.jsonl"); len(got) != 3 || got[0] != "upi" || got[1] != "--session" {
		t.Fatalf("valid path: got %v", got)
	}
	if got := buildHerdrResumeArgv("/tmp/bob's-session.jsonl"); got != nil {
		t.Fatalf("path with apostrophe must be omitted, got %v", got)
	}
	if got := buildHerdrResumeArgv("/tmp/bad\nline.jsonl"); got != nil {
		t.Fatalf("path with control char must be omitted, got %v", got)
	}
}
