package codingagent

import (
	"strings"
	"testing"
)

// packages/coding-agent/test/changelog.test.ts, ported with the same inputs and expected results.
func TestNormalizeChangelogLinksPortedUpstreamCases(t *testing.T) {
	entry := ChangelogEntry{Major: 0, Minor: 79, Patch: 0}
	got := NormalizeChangelogLinks(strings.Join([]string{
		"[Project Trust](README.md#project-trust)",
		"[Extensions](docs/extensions.md#project_trust)",
		"[Examples](examples/extensions/)",
		"[Root README](../../README.md#supply-chain-hardening)",
	}, "\n"), entry.Version())
	want := strings.Join([]string{
		"[Project Trust](https://github.com/earendil-works/pi/blob/v0.79.0/packages/coding-agent/README.md#project-trust)",
		"[Extensions](https://github.com/earendil-works/pi/blob/v0.79.0/packages/coding-agent/docs/extensions.md#project_trust)",
		"[Examples](https://github.com/earendil-works/pi/tree/v0.79.0/packages/coding-agent/examples/extensions/)",
		"[Root README](https://github.com/earendil-works/pi/blob/v0.79.0/README.md#supply-chain-hardening)",
	}, "\n")
	if got != want {
		t.Errorf("package-relative links:\n got %q\nwant %q", got, want)
	}
	got = NormalizeChangelogLinks(strings.Join([]string{
		"[#5167](https://github.com/earendil-works/pi-mono/pull/5167)",
		"[#4163](https://github.com/badlogic/pi-mono/issues/4163)",
		"[Agent README](https://github.com/badlogic/pi-mono/blob/main/packages/agent/README.md)",
		"[External](https://example.com/docs)",
		"[Local anchor](#settings)",
	}, "\n"), "0.79.0")
	want = strings.Join([]string{
		"[#5167](https://github.com/earendil-works/pi/pull/5167)",
		"[#4163](https://github.com/earendil-works/pi/issues/4163)",
		"[Agent README](https://github.com/earendil-works/pi/blob/v0.79.0/packages/agent/README.md)",
		"[External](https://example.com/docs)",
		"[Local anchor](#settings)",
	}, "\n")
	if got != want {
		t.Errorf("canonicalized repository URLs:\n got %q\nwant %q", got, want)
	}
}
