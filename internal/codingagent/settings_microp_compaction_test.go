package codingagent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func settingsManagerOf(t *testing.T, text string) *SettingsManager {
	t.Helper()
	var settings Settings
	if err := json.Unmarshal([]byte(text), &settings); err != nil {
		t.Fatal(err)
	}
	return NewInMemorySettingsManager(settings)
}

// µPi (ade455a6): ports "reads its settings with defaults" of tool-result-pruning.test.ts.
func TestToolResultPruningSettingsWithDefaults(t *testing.T) {
	if got := settingsManagerOf(t, `{}`).GetToolResultPruningSettings(); got != (ToolResultPruningConfig{Enabled: true, TriggerTokens: 40000, KeepRecent: 8, MinChars: 2000}) {
		t.Fatalf("defaults = %+v", got)
	}
	got := settingsManagerOf(t, `{"toolResultPruning":{"enabled":false,"keepRecent":0,"minChars":500}}`).GetToolResultPruningSettings()
	if got != (ToolResultPruningConfig{Enabled: false, TriggerTokens: 40000, KeepRecent: 8, MinChars: 500}) {
		t.Fatalf("settings = %+v", got)
	}
	got = settingsManagerOf(t, `{"toolResultPruning":{"enabled":null,"triggerTokens":1.5,"keepRecent":3,"minChars":"9"}}`).GetToolResultPruningSettings()
	if got != (ToolResultPruningConfig{Enabled: true, TriggerTokens: 40000, KeepRecent: 3, MinChars: 2000}) {
		t.Fatalf("settings = %+v", got)
	}
}

// µPi (710e4993): ports the maxContextTokens cases of compaction-window-scaling.test.ts that PiG's settings model has (it has no
// thresholdPercent, summaryMaxTokens or window-scaled keepRecentTokens).
func TestCompactionMaxContextTokensSetting(t *testing.T) {
	model := &ai.Model{ID: "model-1000000", Provider: cycleTestProvider{id: "provider"}}
	cases := []struct {
		settings string
		want     int
	}{
		{`{}`, 128000},
		{`{"compaction":{"maxContextTokens":300000}}`, 300000},
		// An explicit reserveTokens asks for a threshold of its own: the default gives way, an explicit cap stays.
		{`{"compaction":{"reserveTokens":16384}}`, 0},
		{`{"compaction":{"reserveTokens":16384,"maxContextTokens":64000}}`, 64000},
		{`{"compaction":{"modelOverrides":{"provider/model-1000000":{"maxContextTokens":80000}}}}`, 80000},
		{`{"compaction":{"modelOverrides":{"provider/model-1000000":{"reserveTokens":1000}}}}`, 0},
	}
	for _, tc := range cases {
		got, err := settingsManagerOf(t, tc.settings).GetCompactionMaxContextTokens(model)
		if err != nil {
			t.Fatalf("%s: %v", tc.settings, err)
		}
		if got != tc.want {
			t.Fatalf("%s: maxContextTokens = %d, want %d", tc.settings, got, tc.want)
		}
	}
	for _, invalid := range []string{
		`{"compaction":{"maxContextTokens":0}}`,
		`{"compaction":{"maxContextTokens":"many"}}`,
		`{"compaction":{"modelOverrides":{"provider/model-1000000":{"maxContextTokens":1.5}}}}`,
	} {
		_, err := settingsManagerOf(t, invalid).GetCompactionMaxContextTokens(model)
		if err == nil || !strings.Contains(err.Error(), "maxContextTokens setting:") || !strings.HasSuffix(err.Error(), "Expected an integer from 1 to 9007199254740991.") {
			t.Fatalf("%s: error %v", invalid, err)
		}
	}
	// The setting survives a write of the settings.
	var settings Settings
	if err := json.Unmarshal([]byte(`{"compaction":{"maxContextTokens":90000}}`), &settings); err != nil {
		t.Fatal(err)
	}
	if raw, err := json.Marshal(settings); err != nil || !strings.Contains(string(raw), `"maxContextTokens":90000`) {
		t.Fatalf("written settings %s (%v)", raw, err)
	}
}

// µPi: guards SettingsManager compaction token setters and the /settings "compaction-limit" row,
// including 0 ("model window" = no cap), custom values, and persistence across reloads.
func TestSetCompactionTokenSettersAndSettingsRow(t *testing.T) {
	dir := t.TempDir()
	sm := NewSettingsManager(dir, dir)

	if err := sm.SetCompactionMaxContextTokens(250_000); err != nil {
		t.Fatalf("SetCompactionMaxContextTokens(250000): %v", err)
	}
	if got, err := sm.GetCompactionMaxContextTokens(); err != nil || got != 250_000 {
		t.Fatalf("GetCompactionMaxContextTokens() = %d, %v; want 250000", got, err)
	}
	// Custom value stays in the /settings cycle list and formats cleanly.
	rows, _ := settingsRowsFor(t, sm)
	row, ok := rows["compaction-limit"]
	if !ok {
		t.Fatal("missing compaction-limit row in /settings")
	}
	if row.CurrentValue != "250k" {
		t.Fatalf("compaction-limit CurrentValue = %q, want 250k", row.CurrentValue)
	}

	// Setting 0 removes the cap ("model window") without writing invalid maxContextTokens: 0.
	if err := sm.SetCompactionMaxContextTokens(0); err != nil {
		t.Fatalf("SetCompactionMaxContextTokens(0): %v", err)
	}
	reloaded := NewSettingsManager(dir, dir)
	if got, err := reloaded.GetCompactionMaxContextTokens(); err != nil || got != 0 {
		t.Fatalf("reloaded GetCompactionMaxContextTokens() = %d, %v; want 0", got, err)
	}
	rows, _ = settingsRowsFor(t, reloaded)
	if got := rows["compaction-limit"].CurrentValue; got != "model window" {
		t.Fatalf("reloaded compaction-limit CurrentValue = %q, want %q", got, "model window")
	}

	// Setting a positive limit again restores the cap even though reserveTokens is present.
	if err := reloaded.SetCompactionMaxContextTokens(96_000); err != nil {
		t.Fatalf("SetCompactionMaxContextTokens(96000): %v", err)
	}
	if err := reloaded.SetCompactionReserveTokens(12_000); err != nil {
		t.Fatalf("SetCompactionReserveTokens(12000): %v", err)
	}
	if err := reloaded.SetCompactionKeepRecentTokens(15_000); err != nil {
		t.Fatalf("SetCompactionKeepRecentTokens(15000): %v", err)
	}
	final := NewSettingsManager(dir, dir)
	if got, err := final.GetCompactionMaxContextTokens(); err != nil || got != 96_000 {
		t.Fatalf("final maxContextTokens = %d, %v; want 96000", got, err)
	}
	cfg, err := final.GetCompactionSettings()
	if err != nil {
		t.Fatalf("final GetCompactionSettings: %v", err)
	}
	if cfg.ReserveTokens != 12_000 || cfg.KeepRecentTokens != 15_000 {
		t.Fatalf("final compaction settings = %+v, want reserve=12000 keepRecent=15000", cfg)
	}

	if err := final.SetCompactionMaxContextTokens(-1); err == nil {
		t.Fatal("expected error for negative maxContextTokens")
	}
	if err := final.SetCompactionReserveTokens(-1); err == nil {
		t.Fatal("expected error for negative reserveTokens")
	}
	if err := final.SetCompactionKeepRecentTokens(-1); err == nil {
		t.Fatal("expected error for negative keepRecentTokens")
	}
}
