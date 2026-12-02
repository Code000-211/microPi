package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/checks"
)

type observingBashOps struct {
	inner       BashOperations
	onExecEnter func()
	execCalls   atomic.Int32
}

func (o *observingBashOps) Exec(ctx context.Context, command, cwd string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	o.execCalls.Add(1)
	if o.onExecEnter != nil {
		o.onExecEnter()
	}
	return o.inner.Exec(ctx, command, cwd, opts)
}

// µPi: guards that BashTool awaits BackgroundChecks.AwaitBaseline on watched files before running mutating shell commands (e.g. sed -i).
func TestBashToolAwaitsBaselineBeforeWatchedFileWrite(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "a.go")
	if err := os.WriteFile(filePath, []byte("package main\nconst v = \"old\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	baselineStarted := make(chan struct{})
	releaseBaseline := make(chan struct{})
	var baselineMu sync.Mutex
	var baselineObserved string
	var baselineOnce sync.Once

	spy := &spyChecker{
		name: "baseline-spy",
		runFn: func(ctx context.Context, unit *checks.CheckUnit) ([]checks.Diagnostic, error) {
			var isFirst bool
			baselineOnce.Do(func() { isFirst = true })
			if isFirst {
				close(baselineStarted)
				select {
				case <-releaseBaseline:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				b, _ := os.ReadFile(filePath)
				baselineMu.Lock()
				baselineObserved = string(b)
				baselineMu.Unlock()
			}
			return nil, nil
		},
	}

	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      dir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	// Trigger baseline via OnRead and wait until baseline Run is blocked inside spy.
	bgChecks.OnRead(filePath)
	select {
	case <-baselineStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for baseline checker to start")
	}

	execEntered := make(chan struct{}, 1)
	obs := &observingBashOps{
		inner: CreateLocalBashOperations(nil),
		onExecEnter: func() {
			select {
			case execEntered <- struct{}{}:
			default:
			}
		},
	}

	// Wrap observingBashOps inside RemoteBashOperations{Remote: nil} so cfg.local is true while still observing Exec!
	bt := CreateBashTool(dir, &BashToolOptions{
		Operations:     &RemoteBashOperations{Remote: nil, Local: obs},
		Checks:         bgChecks,
		EditToolActive: func() bool { return true },
	})

	done := make(chan agent.AgentToolResult, 1)
	errCh := make(chan error, 1)
	go func() {
		args, _ := json.Marshal(map[string]any{"command": `sed -i.bak 's/old/new/' a.go`})
		res, err := bt.Execute(context.Background(), "b1", args, nil)
		errCh <- err
		done <- res
	}()

	// Exec must NOT fire while baseline is still running.
	select {
	case <-execEntered:
		close(releaseBaseline)
		t.Fatal("BashTool executed sed -i BEFORE AwaitBaseline completed")
	case <-time.After(100 * time.Millisecond):
	}
	if b, _ := os.ReadFile(filePath); !strings.Contains(string(b), `"old"`) {
		close(releaseBaseline)
		t.Fatalf("file changed before baseline completed: %q", b)
	}

	close(releaseBaseline)

	if err := <-errCh; err != nil {
		t.Fatalf("BashTool.Execute err: %v", err)
	}
	res := <-done
	if res.IsError {
		t.Fatalf("BashTool.Execute returned error: %q", res.Text())
	}
	baselineMu.Lock()
	observed := baselineObserved
	baselineMu.Unlock()
	if !strings.Contains(observed, `"old"`) {
		t.Fatalf("baseline observed %q, want pre-edit \"old\"", observed)
	}
	afterBytes, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterBytes), `"new"`) {
		t.Fatalf("file after sed -i = %q, want \"new\"", afterBytes)
	}
}

// µPi: guards clean abort (with shellUpdates teardown and zero Exec invocation) when ctx cancels during AwaitBaseline.
func TestBashToolAbortsCleanlyWhenCancelledDuringAwaitBaseline(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "a.go")
	if err := os.WriteFile(filePath, []byte("package main\nconst v = \"old\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	baselineStarted := make(chan struct{})
	releaseBaseline := make(chan struct{})
	defer close(releaseBaseline)
	var baselineOnce sync.Once

	spy := &spyChecker{
		name: "abort-spy",
		runFn: func(ctx context.Context, _ *checks.CheckUnit) ([]checks.Diagnostic, error) {
			baselineOnce.Do(func() { close(baselineStarted) })
			select {
			case <-releaseBaseline:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return nil, nil
		},
	}

	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      dir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	bgChecks.OnRead(filePath)
	select {
	case <-baselineStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for baseline checker to start")
	}

	obs := &observingBashOps{inner: CreateLocalBashOperations(nil)}
	bt := CreateBashTool(dir, &BashToolOptions{
		Operations:     &RemoteBashOperations{Remote: nil, Local: obs},
		Checks:         bgChecks,
		EditToolActive: func() bool { return true },
	})

	ctx, cancel := context.WithCancel(context.Background())
	updateSeen := make(chan struct{}, 1)
	done := make(chan agent.AgentToolResult, 1)
	errCh := make(chan error, 1)
	go func() {
		args, _ := json.Marshal(map[string]any{"command": `sed -i.bak 's/old/new/' a.go`})
		res, err := bt.Execute(ctx, "b-abort", args, func(agent.AgentToolResult) {
			select {
			case updateSeen <- struct{}{}:
			default:
			}
		})
		errCh <- err
		done <- res
	}()

	// Wait for initial empty update (proving startShellUpdates started its scheduler) then cancel.
	select {
	case <-updateSeen:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for initial shell update")
	}
	time.Sleep(30 * time.Millisecond)
	cancel()

	if err := <-errCh; err != nil {
		t.Fatalf("BashTool.Execute err: %v", err)
	}
	res := <-done
	if !res.IsError || !strings.Contains(res.Text(), "Command aborted") {
		t.Fatalf("abort result = (%v, %q), want (true, Command aborted)", res.IsError, res.Text())
	}
	if obs.execCalls.Load() != 0 {
		t.Fatalf("Exec ran %d times despite abort during AwaitBaseline", obs.execCalls.Load())
	}
	if b, _ := os.ReadFile(filePath); !strings.Contains(string(b), `"old"`) {
		t.Fatalf("file mutated despite abort: %q", b)
	}
}

// µPi: guards that WriteTool and EditTool abort before writing if ctx cancels while waiting on AwaitBaseline.
func TestWriteAndEditAbortWhenCancelledDuringAwaitBaseline(t *testing.T) {
	dir := t.TempDir()
	wPath := filepath.Join(dir, "w.go")
	ePath := filepath.Join(dir, "e.go")
	if err := os.WriteFile(wPath, []byte("old-write\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ePath, []byte("old-edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	wStarted := make(chan struct{})
	eStarted := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var wOnce, eOnce sync.Once

	spy := &spyChecker{
		name: "we-abort-spy",
		runFn: func(ctx context.Context, unit *checks.CheckUnit) ([]checks.Diagnostic, error) {
			switch unit.File {
			case wPath:
				wOnce.Do(func() { close(wStarted) })
			case ePath:
				eOnce.Do(func() { close(eStarted) })
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return nil, nil
		},
	}

	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      dir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	bgChecks.OnRead(wPath)
	bgChecks.OnRead(ePath)
	<-wStarted
	<-eStarted

	// WriteTool cancels during AwaitBaseline -> file stays "old-write\n".
	wt := CreateWriteTool(dir, &WriteToolOptions{Checks: bgChecks})
	wCtx, wCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer wCancel()
	wArgs, _ := json.Marshal(map[string]any{"path": "w.go", "content": "new-write\n"})
	wRes, err := wt.Execute(wCtx, "w1", wArgs, nil)
	if err != nil {
		t.Fatalf("WriteTool err: %v", err)
	}
	if !wRes.IsError || wRes.Text() != "Operation aborted" {
		t.Fatalf("WriteTool result = (%v, %q), want Operation aborted", wRes.IsError, wRes.Text())
	}
	if b, _ := os.ReadFile(wPath); string(b) != "old-write\n" {
		t.Fatalf("WriteTool wrote %q despite abort during AwaitBaseline", b)
	}

	// EditTool cancels during AwaitBaseline -> file stays "old-edit\n".
	et := CreateEditTool(dir, &EditToolOptions{Checks: bgChecks})
	eCtx, eCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer eCancel()
	eArgs, _ := json.Marshal(map[string]any{
		"path":  "e.go",
		"edits": []map[string]string{{"oldText": "old-edit", "newText": "new-edit"}},
	})
	eRes, err := et.Execute(eCtx, "e1", eArgs, nil)
	if err != nil {
		t.Fatalf("EditTool err: %v", err)
	}
	if !eRes.IsError || eRes.Text() != "Operation aborted" {
		t.Fatalf("EditTool result = (%v, %q), want Operation aborted", eRes.IsError, eRes.Text())
	}
	if b, _ := os.ReadFile(ePath); string(b) != "old-edit\n" {
		t.Fatalf("EditTool wrote %q despite abort during AwaitBaseline", b)
	}
}
