package pilock

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirectoryLockReleaseStaleAndRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	createLockTarget(t, path)
	lease, err := AcquireSync(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + ".lock"); err != nil || !info.IsDir() {
		t.Fatalf("lock = %v, %v", info, err)
	}
	if _, err := AcquireSync(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("contended lock = %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("released lock remains: %v", err)
	}
	if err := os.Mkdir(path+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	lease, err = AcquireSync(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".lock", []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireSync(path); err == nil {
		t.Fatal("regular lockfile was treated as a removable directory")
	}
	if got, err := os.ReadFile(path + ".lock"); err != nil || string(got) != "not a directory" {
		t.Fatalf("regular file changed: %q, %v", got, err)
	}
}

func TestHeartbeatCompromiseAndCallerCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	createLockTarget(t, path)
	// Exercise the timer state machine with a short private test interval.
	lease, err := tryAcquire(t.Context(), path, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	changed := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path+".lock", changed, changed); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lease.Context().Done():
	case <-t.Context().Done():
		t.Fatal("compromise did not cancel the operation")
	}
	if err := lease.Release(); !errors.Is(err, errCompromised) {
		t.Fatalf("release = %v", err)
	}
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("compromised lock was removed: %v", err)
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	lease, err = Acquire(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("caller stopped")
	cancel(cause)
	if !errors.Is(context.Cause(lease.Context()), cause) {
		t.Fatalf("lock context cause = %v, want the caller's", context.Cause(lease.Context()))
	}
	// The protocol's release knows nothing of the caller's abort; it reports only the removal.
	if err := lease.Release(); err != nil {
		t.Fatalf("release = %v", err)
	}
	if _, err := os.Stat(path + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled owner's lock remains: %v", err)
	}
}
