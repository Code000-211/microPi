//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// µPi: empirical test measuring Item 12a post-exit stdio grace cap on quiet vs noisy background descendants.
func TestBashPostExitGraceQuietVsNoisy(t *testing.T) {
	mgr := jobs.NewManager()
	t.Cleanup(mgr.KillAll)

	bt := &BashTool{CWD: t.TempDir(), BackgroundJobs: mgr}

	// 1. Quiet background child: settles via upstream 100ms idle grace without MaxGrace note.
	qArgs, _ := json.Marshal(map[string]any{"command": "echo started-quiet; sleep 30 &"})
	t0 := time.Now()
	qRes, err := bt.Execute(context.Background(), "q1", qArgs, nil)
	qElapsed := time.Since(t0)
	if err != nil || qRes.IsError {
		t.Fatalf("quiet bg err=%v res=%+v", err, qRes)
	}
	if !strings.Contains(qRes.Text(), "started-quiet") {
		t.Fatalf("quiet output = %q, want started-quiet", qRes.Text())
	}
	if strings.Contains(qRes.Text(), "background processes still holding stdio") {
		t.Fatalf("quiet background child unexpectedly triggered MaxGrace note: %q", qRes.Text())
	}

	// 2. Noisy background child (writing every 20ms for ~3s) with default 1s MaxGrace cap:
	// settles in ~1s instead of hanging until 120s auto-background.
	noisyCmd := `echo started-noisy; (i=0; while [ $i -lt 150 ]; do echo tick; sleep 0.02; i=$((i+1)); done) &`
	nArgs, _ := json.Marshal(map[string]any{"command": noisyCmd})
	t1 := time.Now()
	nRes, err := bt.Execute(context.Background(), "n1", nArgs, nil)
	nElapsed := time.Since(t1)
	if err != nil || nRes.IsError {
		t.Fatalf("noisy bg err=%v res=%+v", err, nRes)
	}
	if !strings.Contains(nRes.Text(), "started-noisy") {
		t.Fatalf("noisy output = %q, want started-noisy", nRes.Text())
	}
	if !strings.Contains(nRes.Text(), "[Command exited; background processes still holding stdio]") {
		t.Fatalf("noisy output missing MaxGrace note: %q", nRes.Text())
	}
	if nElapsed > 4*time.Second {
		t.Fatalf("noisy bg took %v, expected ~1s MaxGrace cap", nElapsed)
	}

	// 3. Custom MICROPI_POST_EXIT_GRACE_MS=250 override.
	t.Setenv("MICROPI_POST_EXIT_GRACE_MS", "250")
	noisyCmdShort := `echo started-noisy-short; (i=0; while [ $i -lt 100 ]; do echo tick; sleep 0.02; i=$((i+1)); done) &`
	cArgs, _ := json.Marshal(map[string]any{"command": noisyCmdShort})
	t2 := time.Now()
	cRes, err := bt.Execute(context.Background(), "n2", cArgs, nil)
	cElapsed := time.Since(t2)
	if err != nil || cRes.IsError {
		t.Fatalf("custom grace err=%v res=%+v", err, cRes)
	}
	if !strings.Contains(cRes.Text(), "started-noisy-short") {
		t.Fatalf("custom grace output = %q, want started-noisy-short", cRes.Text())
	}
	if !strings.Contains(cRes.Text(), "[Command exited; background processes still holding stdio]") {
		t.Fatalf("custom grace missing note: %q", cRes.Text())
	}
	t.Logf("EMPIRICAL_POST_EXIT_GRACE: quiet=%v noisy_1s=%v noisy_250ms=%v", qElapsed, nElapsed, cElapsed)
}
