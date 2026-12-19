package generate_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Run the actual drift gate against a tiny fixture. This checks the failure status and the contributor's repair
// command without changing the tree. The gate is automation/ci/check-generated.sh: `make generate`'s generated-file
// comparisons call it with the generated path, the committed path and the target that regenerates the file, and its
// failure must name that target.
func TestGeneratedFileGateNamesRepairCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh is not on PATH; the test runs the check-generated.sh drift gate: %v", err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "automation/ci/check-generated.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	fixture := t.TempDir()
	const target = "example-target"
	for _, state := range []string{"stale", "fresh", "missing"} {
		t.Run(state, func(t *testing.T) {
			generated := filepath.Join(fixture, state+"-generated.txt")
			committed := filepath.Join(fixture, state+"-committed.txt")
			if err := os.WriteFile(committed, []byte("fresh\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			switch state {
			case "fresh":
				if err := os.WriteFile(generated, []byte("fresh\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "stale":
				if err := os.WriteFile(generated, []byte("stale\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing":
				// No generated file at all: the gate must fail, not pass vacuously.
			}
			cmd := exec.CommandContext(t.Context(), "sh", script, generated, committed, target)
			output, err := cmd.CombinedOutput()
			if state == "fresh" {
				if err != nil {
					t.Fatalf("clean gate failed: %v\n%s", err, output)
				}
				return
			}
			if err == nil {
				t.Fatalf("%s artifact passed the gate", state)
			}
			for _, want := range []string{"run: make generate", "make " + target, committed} {
				if !strings.Contains(string(output), want) {
					t.Errorf("missing %q in failure:\n%s", want, output)
				}
			}
		})
	}
}
