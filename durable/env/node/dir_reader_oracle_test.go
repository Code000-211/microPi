//go:build !windows

package node

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// packages/durable/src/env/node.ts:1128 openDirReader calls opendir, which refuses a FIFO with ENOTDIR at once. Opening it read-only and blocking waited
// for a writer, so the call never returned and ignored its context.
// mutation-checked: os.Open in place of the nonblocking open leaves the call waiting and fails this test by its deadline.
func TestOpenDirReaderOnAFIFOReturnsNotDirectory(t *testing.T) {
	env, root := newTestEnv(t)
	mustDo(t, syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600))
	done := make(chan error, 1)
	go func() {
		_, err := env.OpenDirReader(background, "pipe")
		done <- err
	}()
	select {
	case err := <-done:
		if code := fileErrorCode(t, err); code != "not_directory" {
			t.Fatalf("OpenDirReader(FIFO) = %s, want not_directory", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OpenDirReader on a FIFO is waiting for a writer")
	}
}
