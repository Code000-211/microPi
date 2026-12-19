// SPDX-License-Identifier: MIT

package ciimages

import (
	"strings"
	"testing"
)

// The Pi parity apparatus is removed: the nightly jobs that used to prepare the Pi oracle by hand (race, allocations,
// strip-matrix) must no longer mirror the pinned source, install the oracle, or install the oracle's npm trees themselves.
func TestNightlyJobsDoNotPrepareThePiOracle(t *testing.T) {
	nightly := readWorkflow(t, "nightly.yml")
	for _, name := range []string{"race", "allocations", "strip-matrix"} {
		job, ok := nightly.Jobs[name]
		if !ok {
			t.Fatalf("nightly.yml has no %s job", name)
		}
		for _, step := range job.Steps {
			for _, removed := range []string{"make upstream-mirror", "pin.py install-oracle", "mirror-upstream.sh", "npm-locked.py"} {
				if strings.Contains(step.Run, removed) {
					t.Errorf("nightly.yml job %s step %q still references the removed parity machinery: %s", name, step.Name, removed)
				}
			}
		}
	}
}

// cmd/pig's TestReplacedSession2860AcrossSDKs starts every SDK's realization of the Lisp one too and fails without sbcl, which is the nightly's cli shard 4/4 on both
// operating systems. ci.yml's Linux and macOS jobs install the pinned SBCL with automation/ci/install-sbcl.sh; the nightly race job does too, on the same cache key.
func TestNightlyRaceJobInstallsThePinnedSBCL(t *testing.T) {
	job, ok := readWorkflow(t, "nightly.yml").Jobs["race"]
	if !ok {
		t.Fatal("nightly.yml has no race job")
	}
	installs, caches := false, false
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "automation/ci/install-sbcl.sh") {
			installs = true
			for _, want := range []string{`PIG_SBCL=$prefix/bin/sbcl" >> "$GITHUB_ENV"`, `SBCL_HOME=$prefix/lib/sbcl" >> "$GITHUB_ENV"`, `echo "$prefix/bin" >> "$GITHUB_PATH"`} {
				if !strings.Contains(step.Run, want) {
					t.Errorf("the SBCL step does not run %s:\n%s", want, step.Run)
				}
			}
		}
		if (strings.HasPrefix(step.Uses, "actions/cache@") || strings.HasPrefix(step.Uses, "actions/cache/restore@")) && step.With["path"] == "~/.cache/pig-sbcl" {
			caches = true
		}
	}
	if !installs {
		t.Error("the nightly race job does not run automation/ci/install-sbcl.sh, so the Lisp SDK realization of TestReplacedSession2860AcrossSDKs fails with sbcl missing")
	}
	if !caches {
		t.Error("the nightly race job does not cache ~/.cache/pig-sbcl, so every shard builds SBCL (from source on arm64 macOS)")
	}
}
