// SPDX-License-Identifier: MIT

package ciimages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Pi parity apparatus is removed: ci.yml must no longer mirror the pinned Pi source, install the Pi oracle, or
// tell the tests that an oracle is required. A reintroduction of any of it fails here.
func TestCiYmlDoesNotPrepareThePiOracle(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "jobs:") {
		t.Fatal("ci.yml has no jobs")
	}
	for _, removed := range []string{
		"make upstream-mirror",
		"pin.py install-oracle",
		"PIG_REQUIRE_PI_ORACLE",
	} {
		if strings.Contains(text, removed) {
			t.Errorf("ci.yml still references the removed parity machinery: %q", removed)
		}
	}
}
