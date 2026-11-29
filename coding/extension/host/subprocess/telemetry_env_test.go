package subprocess

import (
	"slices"
	"testing"
)

// µPi: guards that all extension subprocesses (including those spawned by library embedders
// such as upi-daemon) always receive PI_TELEMETRY=0 and PIG_TELEMETRY=0.
func TestWithTelemetryDisabledEnv(t *testing.T) {
	in := []string{"PATH=/usr/bin", "PI_TELEMETRY=1", "PIG_TELEMETRY=yes", "HOME=/tmp"}
	got := withTelemetryDisabledEnv(in)

	if slices.Contains(got, "PI_TELEMETRY=1") || slices.Contains(got, "PIG_TELEMETRY=yes") {
		t.Fatalf("caller telemetry overrides were not stripped: %v", got)
	}
	if !slices.Contains(got, "PI_TELEMETRY=0") || !slices.Contains(got, "PIG_TELEMETRY=0") {
		t.Fatalf("expected PI_TELEMETRY=0 and PIG_TELEMETRY=0 in %v", got)
	}
	if !slices.Contains(got, "PATH=/usr/bin") || !slices.Contains(got, "HOME=/tmp") {
		t.Fatalf("unrelated env vars were lost: %v", got)
	}
}
