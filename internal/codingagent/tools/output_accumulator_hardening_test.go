package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutputAccumulatorSurvivesUnwritableTempDir guards Pi 1.6.1 #10585:
// when /tmp is full or unwritable, OutputAccumulator must keep the truncated
// tail output without crashing or exposing a broken FullOutputPath.
func TestOutputAccumulatorSurvivesUnwritableTempDir(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", blocker)

	acc := newOutputAccumulator(5, 64, "test-unwritable")
	chunk := []byte(strings.Repeat("line of output\n", 20))
	if err := acc.Append(chunk); err != nil {
		t.Fatalf("Append: %v", err)
	}
	acc.Finish()

	snap := acc.Snapshot(true)
	if !snap.Truncation.Truncated {
		t.Fatalf("expected truncated snapshot")
	}
	if snap.FullOutputPath != "" {
		t.Fatalf("expected empty FullOutputPath when temp dir is unwritable, got %q", snap.FullOutputPath)
	}
	if !strings.Contains(snap.Content, "line of output") {
		t.Fatalf("expected truncated tail output to be preserved, got %q", snap.Content)
	}
}

// TestOutputAccumulatorCapsTempFileSize guards Pi-Bolt 1.4.0:
// writeTempBytes stops writing once maxTempFileBytes is reached so runaway
// command output cannot fill /tmp.
func TestOutputAccumulatorCapsTempFileSize(t *testing.T) {
	acc := newOutputAccumulator(5, 32, "test-cap")
	defer func() {
		_ = acc.CloseTempFile()
		if acc.tempFilePath != "" {
			_ = os.Remove(acc.tempFilePath)
		}
	}()

	if err := acc.Append([]byte(strings.Repeat("a", 64))); err != nil {
		t.Fatal(err)
	}
	acc.mu.Lock()
	acc.tempFileBytes = maxTempFileBytes - 10
	acc.writeTempBytes([]byte("0123456789EXTRA_DROPPED"))
	capped := acc.tempFileCapped
	written := acc.tempFileBytes
	acc.mu.Unlock()

	if !capped {
		t.Fatalf("expected tempFileCapped to become true at maxTempFileBytes")
	}
	if written != maxTempFileBytes {
		t.Fatalf("tempFileBytes = %d, want %d", written, maxTempFileBytes)
	}
}
