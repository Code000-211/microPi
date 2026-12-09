package jobs

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// µPi: process-tree CPU/write liveness probe for quiet background jobs (kill-switch: MICROPI_JOB_LIVENESS=0).

// MinCPUGrowthNs is one standard Linux USER_HZ (100 Hz) tick, avoiding single-wakeup noise.
const MinCPUGrowthNs uint64 = 10 * uint64(time.Millisecond)

// ActivitySample records cumulative process-tree CPU time and disk writes for a background job.
type ActivitySample struct {
	CPUTimeNs  uint64
	WriteBytes uint64
	Procs      int
}

// JobLivenessEnabled reports whether process-tree liveness probing is active (default true; MICROPI_JOB_LIVENESS=0 disables).
func JobLivenessEnabled() bool {
	return os.Getenv("MICROPI_JOB_LIVENESS") != "0"
}

// FormatActivityDelta summarizes CPU and disk-write growth between two process-tree samples.
func FormatActivityDelta(prev, cur ActivitySample) string {
	var cpuDelta uint64
	if cur.CPUTimeNs > prev.CPUTimeNs {
		cpuDelta = cur.CPUTimeNs - prev.CPUTimeNs
	}
	var writeDelta uint64
	if cur.WriteBytes > prev.WriteBytes {
		writeDelta = cur.WriteBytes - prev.WriteBytes
	}
	activeCPU := cpuDelta >= MinCPUGrowthNs
	activeWrite := writeDelta > 0
	if !activeCPU && !activeWrite {
		return "idle: 0 CPU, 0 writes"
	}
	var parts []string
	if activeCPU {
		parts = append(parts, fmt.Sprintf("CPU +%dms", cpuDelta/uint64(time.Millisecond)))
	}
	if activeWrite {
		parts = append(parts, "disk +"+formatBytesCompact(writeDelta))
	}
	return "active: " + strings.Join(parts, ", ")
}

func formatBytesCompact(n uint64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/float64(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%dKB", (n+512)/1024)
	default:
		return fmt.Sprintf("%dB", n)
	}
}
