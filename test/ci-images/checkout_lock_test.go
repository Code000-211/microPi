package ciimages

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/MichaelKinsy/PiG/internal/testenv"
)

// A wedged run keeps the checkout flock forever, and every later test-grouped.sh run in the
// checkout waited on it silently. The wait must be bounded by PIG_TEST_LOCK_TIMEOUT and must
// name the holder and fail at the ceiling instead.
func TestCheckoutLockWaitIsBoundedAndNamesTheHolder(t *testing.T) {
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skipf("no flock command on PATH: %v", err)
	}
	root := groupedTestFixture(t)
	lockPath := filepath.Join(root, "tmp", "test-grouped.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Hold the lock the way another run does: an exclusive flock on the checkout's lock file.
	holder := flock.New(lockPath)
	locked, err := holder.TryLock()
	if err != nil || !locked {
		t.Fatalf("hold the checkout lock: %v", err)
	}
	t.Cleanup(func() { _ = holder.Unlock() })

	// The script's own bound is what the test exercises; this context only keeps a regression
	// that blocks forever from hanging the suite.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, testenv.Bash(t), filepath.Join(root, "automation", "ci", "test-grouped.sh"), "default")
	cmd.Env = append(os.Environ(), "PIG_TEST_LOCK_TIMEOUT=2")
	start := time.Now()
	output, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("test-grouped.sh succeeded while another run held the checkout lock:\n%s", output)
	}
	if !strings.Contains(string(output), "still held") || !strings.Contains(string(output), lockPath) {
		t.Errorf("output does not report the held checkout lock:\n%s", output)
	}
	if !strings.Contains(string(output), "Holder:") {
		t.Errorf("output does not report the lock holder:\n%s", output)
	}
	if elapsed < time.Second {
		t.Errorf("the run gave up after %s; want it to honor PIG_TEST_LOCK_TIMEOUT=2", elapsed)
	}
	if elapsed > 2*time.Minute {
		t.Errorf("the run took %s; the bounded wait did not fire", elapsed)
	}
}
