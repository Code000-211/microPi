// SPDX-License-Identifier: MIT

package ciimages

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/testenv"
)

// TestLightPRChangedRunAlwaysIncludesTreeWideGuardPackages proves that when ci-test-changed runs
// test-grouped.sh in changed mode with TEST_CHANGED_FOR=fast-parallel, the three tree-wide
// invariant guard packages (./internal/testenv, ./test/ci-images, ./test/docs-drift) always run
// even when changed-packages.py reports only an unrelated package.
func TestLightPRChangedRunAlwaysIncludesTreeWideGuardPackages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture fake go is a bash script found through PATH")
	}
	root := groupedTestFixture(t)
	copyCIFixture(t, root, "automation/ci/test-json-report.py")
	// Fake changed-packages.py reports only ./alpha as affected (none of the guard packages).
	writeCIFixture(t, root, "automation/ci/changed-packages.py", "print(\"direct ./alpha\")\nprint(\"affected ./alpha\")\n")
	// Extend the fixture fake go to list the three guard packages as part of ./....
	fakeGoPath := filepath.Join(root, "bin", "go")
	fakeGoBytes, err := os.ReadFile(fakeGoPath)
	if err != nil {
		t.Fatal(err)
	}
	fakeGo := strings.Replace(
		string(fakeGoBytes),
		"printf '%s\\n' ./alpha ./beta ./coding/cli ./coding/extension/host/subprocess ./test/extension-conformance",
		"printf '%s\\n' ./alpha ./beta ./internal/testenv ./test/ci-images ./test/docs-drift ./coding/cli ./coding/extension/host/subprocess ./test/extension-conformance",
		1,
	)
	if fakeGo == string(fakeGoBytes) {
		t.Fatal("could not patch fixture fake go list output")
	}
	if err := os.WriteFile(fakeGoPath, []byte(fakeGo), 0o755); err != nil {
		t.Fatal(err)
	}
	pkgLog := filepath.Join(root, "packages")
	writeCIFixture(t, root, "packages", "")
	cmd := exec.CommandContext(t.Context(), testenv.Bash(t), filepath.Join(root, "automation/ci/test-grouped.sh"), "changed")
	cmd.Dir = root
	cmd.Env = append(
		os.Environ(),
		"PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TMPDIR="+t.TempDir(),
		"TEST_LOG="+pkgLog,
		"TEST_BASE=HEAD",
		"TEST_CHANGED_FOR=fast-parallel",
		"TEST_CHANGED_RACE=none",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test-grouped.sh changed (TEST_CHANGED_FOR=fast-parallel): %v\n%s", err, out)
	}
	loggedBytes, err := os.ReadFile(pkgLog)
	if err != nil {
		t.Fatal(err)
	}
	ran := strings.Fields(string(loggedBytes))
	for _, want := range []string{"./alpha", "./internal/testenv", "./test/ci-images", "./test/docs-drift"} {
		if !slices.Contains(ran, want) {
			t.Errorf("light PR changed run did not run %s; ran = %v", want, ran)
		}
	}
	if slices.Contains(ran, "./beta") {
		t.Errorf("light PR changed run unexpectedly ran unaffected ./beta; ran = %v", ran)
	}
}

// TestNightlyWindowsConcurrencyStressJobWired checks that nightly.yml defines the dedicated
// windows-concurrency-stress job on windows-latest and invokes automation/ci/windows-concurrency-stress.sh.
func TestNightlyWindowsConcurrencyStressJobWired(t *testing.T) {
	nightly := readWorkflow(t, "nightly.yml")
	job, ok := nightly.Jobs["windows-concurrency-stress"]
	if !ok {
		t.Fatal("nightly.yml has no windows-concurrency-stress job")
	}
	if job.TimeoutMinutes < 30 || job.TimeoutMinutes > 90 {
		t.Errorf("windows-concurrency-stress timeout-minutes = %d, want 30..90", job.TimeoutMinutes)
	}
	ranScript := false
	for _, step := range job.Steps {
		if strings.Contains(step.Run, "automation/ci/windows-concurrency-stress.sh") {
			ranScript = true
		}
	}
	if !ranScript {
		t.Error("windows-concurrency-stress job does not invoke automation/ci/windows-concurrency-stress.sh")
	}
}
