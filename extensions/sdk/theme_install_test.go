package sdk

import (
	"encoding/json"
	"testing"
)

// The installed theme stands until the host's own theme changes, and a state snapshot that repeats the host's palette leaves it.
func TestInstalledThemeLastsUntilTheHostsThemeChanges(t *testing.T) {
	hostTheme.Store(nil)
	installedTheme.Store(nil)
	dark := json.RawMessage(`{"name":"dark","foregrounds":{"accent":"<dark>"},"backgrounds":{}}`)
	light := json.RawMessage(`{"name":"light","foregrounds":{"accent":"<light>"},"backgrounds":{}}`)
	other := json.RawMessage(`{"name":"other","foregrounds":{"accent":"<other>"},"backgrounds":{}}`)
	decode := func(raw json.RawMessage) UITheme { theme, _ := decodeUITheme(raw); return theme }
	setHostTheme(decode(dark), dark)
	SetHostHelpers(&HostHelpers{LoadTheme: func(*string) ([]byte, error) { return other, nil }})
	t.Cleanup(func() { SetHostHelpers(nil); installedTheme.Store(nil) })
	if err := InitTheme("other"); err != nil {
		t.Fatal(err)
	}
	setHostTheme(decode(dark), dark)
	if got := currentHostTheme().Fg("accent", "x"); got != "<other>x\x1b[39m" {
		t.Fatalf("a repeated host palette replaced the installed theme: %q", got)
	}
	setHostTheme(decode(light), light)
	if got := currentHostTheme().Fg("accent", "x"); got != "<light>x\x1b[39m" {
		t.Fatalf("a changed host palette left the installed theme: %q", got)
	}
}
