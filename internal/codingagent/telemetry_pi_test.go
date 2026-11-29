package codingagent

import (
	"os"
	"testing"
)

// µPi: guards that install telemetry and analytics stay permanently disabled across all env spellings
// and never generate or expose a trackingId.
func TestInstallTelemetryAndAnalyticsDisabledInMicroPi(t *testing.T) {
	sm := NewSettingsManager(t.TempDir(), t.TempDir())
	if err := sm.SetEnableAnalytics(true); err != nil {
		t.Fatalf("SetEnableAnalytics: %v", err)
	}
	if err := sm.SetEnableInstallTelemetry(true); err != nil {
		t.Fatalf("SetEnableInstallTelemetry: %v", err)
	}
	if sm.GetEnableAnalytics() {
		t.Fatal("GetEnableAnalytics = true, want false")
	}
	if id := sm.GetTrackingID(); id != "" {
		t.Fatalf("GetTrackingID = %q, want empty", id)
	}
	if sm.GetEnableInstallTelemetry() {
		t.Fatal("GetEnableInstallTelemetry = true, want false")
	}
	for _, v := range []string{"", "1", "0", "true", "TRUE", "yes", "YES"} {
		t.Setenv("PI_TELEMETRY", v)
		t.Setenv("PIG_TELEMETRY", v)
		if sm.IsInstallTelemetryEnabled() {
			t.Fatalf("IsInstallTelemetryEnabled with env=%q = true, want false", v)
		}
	}
	_ = os.Unsetenv("PI_TELEMETRY")
	_ = os.Unsetenv("PIG_TELEMETRY")
	if sm.IsInstallTelemetryEnabled() {
		t.Fatal("IsInstallTelemetryEnabled with unset env = true, want false")
	}
}
