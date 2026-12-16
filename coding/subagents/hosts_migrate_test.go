package subagents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSubagentHostsSettings(t *testing.T, agentDir string, hosts []HostSpec) {
	t.Helper()
	cfg := map[string]any{
		"subagents": map[string]any{
			"maxConcurrent": 6,
			"hosts":         hosts,
		},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestSubagentHostPoolAndAutoSelection guards µPi's subagent host pool:
// named SSH hosts, per-host maxConcurrent tracking, host: "auto" picking the
// host with the most free slots, and manage_subagents action "hosts".
func TestSubagentHostPoolAndAutoSelection(t *testing.T) {
	installFakeSSHForSubagentTest(t)

	localDir := t.TempDir()
	remoteDirA := t.TempDir()
	remoteDirB := t.TempDir()
	agentDir := t.TempDir()

	writeSubagentHostsSettings(t, agentDir, []HostSpec{
		{Name: "gpu-a", Target: "hosta:" + remoteDirA, MaxConcurrent: 1},
		{Name: "gpu-b", Target: "hostb:" + remoteDirB, MaxConcurrent: 2},
	})

	rootSess, _ := newTestRootSession(t, localDir, agentDir)
	mgr := ForSession(rootSess)

	// Initial hosts report both configured hosts as available.
	hosts := mgr.Hosts()
	var sawA, sawB bool
	for _, h := range hosts {
		if h.Name == "gpu-a" && h.MaxConcurrent == 1 && h.Free == 1 && h.Available {
			sawA = true
		}
		if h.Name == "gpu-b" && h.MaxConcurrent == 2 && h.Free == 2 && h.Available {
			sawB = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("unexpected initial Hosts(): %+v", hosts)
	}

	// host: "auto" should pick gpu-b (2 free > 1 free).
	resAuto, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "Auto Scout",
		Prompt:   "ping auto",
		Host:     "auto",
	})
	if err != nil {
		t.Fatalf("Invoke(auto) failed: %v", err)
	}
	if resAuto.Host != "gpu-b" {
		t.Fatalf("Invoke(auto) host = %q, want gpu-b", resAuto.Host)
	}
	instB := mgr.lookup(resAuto.ID)
	if instB == nil || instB.sess == nil || !instB.sess.Remote().Active() {
		t.Fatal("expected gpu-b subagent to have an active remote.Manager")
	}

	// Simulate gpu-a at capacity by holding a running instance on gpu-a.
	resA, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "Host A Worker",
		Prompt:   "ping a",
		Host:     "gpu-a",
	})
	if err != nil {
		t.Fatalf("Invoke(gpu-a) failed: %v", err)
	}
	if resA.Host != "gpu-a" {
		t.Fatalf("Invoke(gpu-a) host = %q, want gpu-a", resA.Host)
	}
	instA := mgr.lookup(resA.ID)
	instA.mu.Lock()
	instA.running = true
	instA.closed = false
	instA.mu.Unlock()

	// Second launch on gpu-a must be rejected by per-host maxConcurrent=1.
	if _, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "Overflow A",
		Prompt:   "should fail",
		Host:     "gpu-a",
	}); err == nil || !strings.Contains(err.Error(), "at capacity") {
		t.Fatalf("expected capacity error on gpu-a, got %v", err)
	}

	// manage_subagents("hosts") reflects gpu-a as unavailable (1/1).
	toolRes, err := mgr.executeManage(context.Background(), json.RawMessage(`{"action":"hosts"}`))
	if err != nil {
		t.Fatalf("executeManage(hosts) failed: %v", err)
	}
	if len(toolRes.Content) == 0 {
		t.Fatal("expected non-empty manage_subagents(hosts) output")
	}

	// Clean up running flag so Dispose finishes cleanly.
	instA.mu.Lock()
	instA.running = false
	instA.mu.Unlock()
}

// TestSubagentMigrateCompactAndMove guards µPi's manage_subagents("migrate"):
// compacts/summarizes an idle subagent, stops the old one, and relaunches it
// on the target host with the migrated context.
func TestSubagentMigrateCompactAndMove(t *testing.T) {
	installFakeSSHForSubagentTest(t)

	localDir := t.TempDir()
	remoteDir := t.TempDir()
	agentDir := t.TempDir()

	writeSubagentHostsSettings(t, agentDir, []HostSpec{
		{Name: "remote-1", Target: "host1:" + remoteDir, MaxConcurrent: 2},
	})

	rootSess, _ := newTestRootSession(t, localDir, agentDir)
	mgr := ForSession(rootSess)

	// Launch initial subagent locally and wait for it to settle into idle.
	res, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "Migrating Scout",
		Prompt:   "initial investigation on local",
		Host:     "local",
	})
	if err != nil {
		t.Fatalf("initial Invoke failed: %v", err)
	}
	inst := mgr.lookup(res.ID)
	if inst == nil {
		t.Fatalf("missing instance %s", res.ID)
	}
	// Wait briefly for the fake-model turn to settle into idle.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		inst.mu.Lock()
		running := inst.running
		inst.mu.Unlock()
		if !running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	inst.mu.Lock()
	inst.running = false
	inst.lastOutput = "Found root cause in auth.go line 42."
	inst.mu.Unlock()

	migRes, err := mgr.Migrate(context.Background(), MigrateSpec{
		ID:     res.ID,
		Host:   "remote-1",
		Prompt: "Continue fixing auth.go on remote-1",
	})
	if err != nil {
		t.Fatalf("Migrate failed: %v", err)
	}
	if migRes.OldID != res.ID || migRes.NewID == "" || migRes.NewID == res.ID {
		t.Fatalf("unexpected migrate IDs: %+v", migRes)
	}
	if migRes.Host != "remote-1" {
		t.Fatalf("migrated host = %q, want remote-1", migRes.Host)
	}
	newInst := mgr.lookup(migRes.NewID)
	if newInst == nil || newInst.sess == nil || !newInst.sess.Remote().Active() {
		t.Fatal("expected migrated subagent to run on active remote-1 connection")
	}
	// Verify old subagent was stopped.
	inst.mu.Lock()
	oldStopped := inst.killed || inst.closed
	inst.mu.Unlock()
	if !oldStopped {
		t.Fatal("expected old subagent to be stopped after migration")
	}
}
