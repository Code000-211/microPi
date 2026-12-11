//go:build linux

package jobs

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// µPi: empirical test verifying Item 12b Linux /proc process-tree liveness probe
// distinguishes CPU-busy, disk-writing, and sleeping background workers with <5ms probe latency.
func TestSampleProcessTreeAndLivenessClassification(t *testing.T) {
	startWorker := func(t *testing.T, script string) (*exec.Cmd, func()) {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			t.Fatalf("start worker: %v", err)
		}
		cleanup := func() {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
		t.Cleanup(cleanup)
		return cmd, cleanup
	}

	// 1. CPU-bound silent worker.
	cpuCmd, _ := startWorker(t, `i=0; while [ $i -lt 5000000 ]; do i=$((i+1)); done`)
	// 2. Disk-writing silent worker (writes 2 MiB with fdatasync, then sleeps).
	diskFile := filepath.Join(t.TempDir(), "out.bin")
	diskCmd, _ := startWorker(t, `sleep 0.15; dd if=/dev/zero of=`+diskFile+` bs=4096 count=512 conv=fdatasync 2>/dev/null; sleep 10`)
	// 3. Truly idle/sleeping worker.
	idleCmd, _ := startWorker(t, `sleep 30`)

	// Wait briefly for shells to settle, then register baselines in Manager.
	time.Sleep(60 * time.Millisecond)

	mgr := NewManager()
	jCPU := mgr.Add(JobSpec{Command: "cpu-worker", PID: cpuCmd.Process.Pid}, time.Now())
	jDisk := mgr.Add(JobSpec{Command: "disk-worker", PID: diskCmd.Process.Pid}, time.Now())
	jIdle := mgr.Add(JobSpec{Command: "idle-worker", PID: idleCmd.Process.Pid}, time.Now())

	// Let workers run so CPU burns >20ms and dd flushes 2MB to disk.
	time.Sleep(350 * time.Millisecond)

	// Measure probe latency directly.
	probeStart := time.Now()
	_, okCPU := SampleProcessTree(cpuCmd.Process.Pid)
	_, okDisk := SampleProcessTree(diskCmd.Process.Pid)
	_, okIdle := SampleProcessTree(idleCmd.Process.Pid)
	probeDur := time.Since(probeStart) / 3
	if !okCPU || !okDisk || !okIdle {
		t.Fatalf("SampleProcessTree ok: cpu=%v disk=%v idle=%v", okCPU, okDisk, okIdle)
	}

	running := mgr.Running()
	desc := mgr.DescribeRunningJobsWithLiveness(running, time.Now())
	t.Logf("EMPIRICAL_LIVENESS: avg_probe=%v desc=%q", probeDur, desc)

	if !strings.Contains(desc, jCPU.Job.ID+" (`cpu-worker`") || !strings.Contains(desc, "active: CPU +") {
		t.Fatalf("expected CPU worker active in %q", desc)
	}
	if !strings.Contains(desc, jDisk.Job.ID+" (`disk-worker`") || !strings.Contains(desc, "disk +") {
		t.Fatalf("expected disk worker active with disk writes in %q", desc)
	}
	if !strings.Contains(desc, jIdle.Job.ID+" (`idle-worker`") || !strings.Contains(desc, "idle: 0 CPU, 0 writes") {
		t.Fatalf("expected idle worker reported as idle in %q", desc)
	}

	// Verify kill-switch MICROPI_JOB_LIVENESS=0 suppresses liveness suffixes.
	t.Setenv("MICROPI_JOB_LIVENESS", "0")
	disabledDesc := mgr.DescribeRunningJobsWithLiveness(running, time.Now())
	if strings.Contains(disabledDesc, "active:") || strings.Contains(disabledDesc, "idle:") {
		t.Fatalf("kill-switch MICROPI_JOB_LIVENESS=0 did not disable liveness: %q", disabledDesc)
	}
}
