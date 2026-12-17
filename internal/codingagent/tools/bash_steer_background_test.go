package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// µPi: guards that a steering request immediately moves a running foreground bash command
// to the background (without killing it) so the steering message can be delivered right away.
func TestBashMovesToBackgroundOnSteeringRequest(t *testing.T) {
	mgr := jobs.NewManager()
	t.Cleanup(mgr.KillAll)

	tool := CreateBashTool(t.TempDir(), &BashToolOptions{
		BackgroundJobs: mgr,
	})
	raw, _ := json.Marshal(map[string]any{"command": "echo started; sleep 10; echo finished"})

	type execOut struct {
		resText string
		err     error
	}
	done := make(chan execOut, 1)
	start := time.Now()
	go func() {
		res, err := tool.Execute(context.Background(), "call-1", raw, nil)
		text := ""
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(ai.TextContent); ok {
				text = tc.Text
			}
		}
		done <- execOut{resText: text, err: err}
	}()

	// Wait until the foreground bash call registers.
	deadline := time.Now().Add(3 * time.Second)
	for !mgr.HasForeground("") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !mgr.HasForeground("") {
		t.Fatal("expected foreground bash call to register on jobs.Manager")
	}

	if n := mgr.RequestBackground(""); n != 1 {
		t.Fatalf("RequestBackground(\"\") = %d, want 1", n)
	}

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("Execute error: %v", out.err)
		}
		if elapsed := time.Since(start); elapsed > 4*time.Second {
			t.Fatalf("took %v; expected immediate backgrounding on steering", elapsed)
		}
		if !strings.Contains(out.resText, "Steering message received while command was running") || !strings.Contains(out.resText, MovedToBackgroundNote) {
			t.Fatalf("unexpected tool result text: %q", out.resText)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bash tool did not move to background after RequestBackground")
	}

	running := mgr.Running()
	if len(running) != 1 {
		t.Fatalf("expected 1 running background job, got %d", len(running))
	}
	if mgr.HasForeground("") {
		t.Fatal("expected foreground registration cleared after moving to background")
	}
}

// µPi: guards that steering-triggered backgrounding is scoped by ownerAgentID so a root
// steering message does not prematurely background a subagent's foreground command.
func TestBashSteeringRequestIsOwnerScoped(t *testing.T) {
	mgr := jobs.NewManager()
	t.Cleanup(mgr.KillAll)

	tool := CreateBashTool(t.TempDir(), &BashToolOptions{
		BackgroundJobs: mgr,
		OwnerAgentID:   "sub-1",
	})
	raw, _ := json.Marshal(map[string]any{"command": "sleep 10"})

	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(context.Background(), "call-sub", raw, nil)
		done <- err
	}()

	deadline := time.Now().Add(3 * time.Second)
	for !mgr.HasForeground("sub-1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !mgr.HasForeground("sub-1") {
		t.Fatal("expected foreground bash call for sub-1")
	}

	if n := mgr.RequestBackground(""); n != 0 {
		t.Fatalf("RequestBackground(\"\") = %d, want 0 for sub-1 owned command", n)
	}
	select {
	case err := <-done:
		t.Fatalf("sub-1 command exited unexpectedly after root RequestBackground: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	if n := mgr.RequestBackground("sub-1"); n != 1 {
		t.Fatalf("RequestBackground(\"sub-1\") = %d, want 1", n)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sub-1 command did not move to background after scoped RequestBackground")
	}
}

type delayedSpawnOps struct {
	allowSpawn chan struct{}
	releaseCmd chan struct{}
}

func (d *delayedSpawnOps) Exec(ctx context.Context, _ string, _ string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	<-d.allowSpawn
	if opts.OnSpawn != nil {
		opts.OnSpawn(424242)
	}
	select {
	case <-ctx.Done():
		return BashOperationsResult{}, ctx.Err()
	case <-d.releaseCmd:
		code := 0
		return BashOperationsResult{ExitCode: &code}, nil
	}
}

// µPi: guards that a steering request arriving before OnSpawn still moves the command to
// the background as soon as the process spawns.
func TestBashSteeringRequestBeforeSpawnStillBackgrounds(t *testing.T) {
	mgr := jobs.NewManager()
	t.Cleanup(mgr.KillAll)

	ops := &delayedSpawnOps{
		allowSpawn: make(chan struct{}),
		releaseCmd: make(chan struct{}),
	}
	defer close(ops.releaseCmd)

	tool := CreateBashTool(t.TempDir(), &BashToolOptions{
		Operations:     ops,
		BackgroundJobs: mgr,
	})
	raw, _ := json.Marshal(map[string]any{"command": "echo hi"})

	done := make(chan string, 1)
	go func() {
		res, err := tool.Execute(context.Background(), "call-pre", raw, nil)
		if err != nil {
			done <- "ERR:" + err.Error()
			return
		}
		done <- res.Content[0].(ai.TextContent).Text
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !mgr.HasForeground("") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := mgr.RequestBackground(""); n != 1 {
		t.Fatalf("RequestBackground before spawn = %d, want 1", n)
	}
	close(ops.allowSpawn)

	select {
	case text := <-done:
		if !strings.Contains(text, "Steering message received while command was running") {
			t.Fatalf("unexpected result: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command did not move to background after delayed spawn")
	}
}
