package codingagent

import "testing"

// µPi: install telemetry is permanently disabled regardless of PI_TELEMETRY or settings.json.
func TestInstallTelemetryEnvFlag(t *testing.T) {
	enabled := true
	manager := &SettingsManager{merged: Settings{EnableInstallTelemetry: &enabled}}
	for _, value := range []string{"1", "true", "TRUE", "True", "yes", "YES", "Yes", "", "0", "false", "no"} {
		t.Setenv("PI_TELEMETRY", value)
		if got := manager.IsInstallTelemetryEnabled(); got {
			t.Errorf("PI_TELEMETRY=%q with the setting enabled: got true, want false (µPi disables telemetry)", value)
		}
	}
}
