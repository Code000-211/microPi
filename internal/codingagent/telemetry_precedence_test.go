package codingagent

import (
	"os"
	"testing"
)

// µPi: telemetry is permanently disabled regardless of PIG_TELEMETRY, PI_TELEMETRY, or settings.json,
// and InstallTelemetryEnvOverride always exports "0" to subprocesses and the Node extension runtime.
func TestInstallTelemetryPermanentlyDisabledAcrossEnvAndSettings(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name    string
		pig, pi *string
		setting bool
	}{
		{"neither, setting on", nil, nil, true},
		{"neither, setting off", nil, nil, false},
		{"PIG=1 PI=1 setting on", str("1"), str("1"), true},
		{"PIG=yes PI=0 setting off", str("yes"), str("0"), false},
		{"PIG=0 PI=1 setting on", str("0"), str("1"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for name, value := range map[string]*string{"PIG_TELEMETRY": tc.pig, "PI_TELEMETRY": tc.pi} {
				t.Setenv(name, "")
				if value == nil {
					_ = os.Unsetenv(name)
				} else {
					t.Setenv(name, *value)
				}
			}
			setting := tc.setting
			sm := &SettingsManager{merged: Settings{EnableInstallTelemetry: &setting}}
			if sm.IsInstallTelemetryEnabled() {
				t.Fatal("IsInstallTelemetryEnabled = true, want false")
			}
			if sm.GetEnableInstallTelemetry() {
				t.Fatal("GetEnableInstallTelemetry = true, want false")
			}
			if value, ok := InstallTelemetryEnvOverride(); !ok || value != "0" {
				t.Fatalf("InstallTelemetryEnvOverride = (%q, %v), want (\"0\", true)", value, ok)
			}
		})
	}
}
