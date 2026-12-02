//go:build !windows

package remote

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// µPi: guards that cancelling Exec kills the entire SSH process group (reaping grandchildren holding stdout/stderr open).
func TestExecCancelKillsProcessGroup(t *testing.T) {
	writeFakeSSH(t, "")
	remoteDir := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")

	mgr := NewManager(t.TempDir())
	if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer mgr.Disconnect()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := mgr.Exec(ctx, "sleep 30 & echo $! > "+ShellQuote(pidFile)+"; wait", nil, func([]byte) {})
		done <- err
	}()

	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			if pid, parseErr := strconv.Atoi(strings.TrimSpace(string(b))); parseErr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == 0 {
		cancel()
		t.Fatal("timed out waiting for background child pidfile")
	}

	startCancel := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Exec err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Exec hung after context cancellation")
	}
	if elapsed := time.Since(startCancel); elapsed > 2*time.Second {
		t.Fatalf("Exec took %v to return after cancel, want < 2s", elapsed)
	}

	// Verify grandchild process in the process group was killed.
	reapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(reapDeadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("child pid %d survived process-group cancel", childPID)
}
