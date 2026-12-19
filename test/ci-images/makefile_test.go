package ciimages

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The Pi parity machinery (parity-deps, interface-deps, the pin tooling, the divergence and port-map gates) was removed:
// make must no longer define those targets, and the gate targets that used to depend on them must still exist and parse.
func TestParityMachineryIsGone(t *testing.T) {
	prerequisites, recipes := makeDatabase(t)
	for _, target := range []string{
		"parity", "parity-fast", "parity-live", "parity-perf", "parity-deps", "parity-bin",
		"interface-deps", "pin-bump", "pin-sync", "pin-check", "pin-show", "upstream-mirror",
		"divergences", "divergences-drift", "divergence-consistency", "divergence-quality", "divergence-guard",
		"port-map-drift", "coverage-drift", "vendor-pi-dist", "model-catalogs", "journeys",
	} {
		if _, ok := prerequisites[target]; ok {
			t.Errorf("make still defines the removed parity target %q", target)
		}
		if _, ok := recipes[target]; ok {
			t.Errorf("make still has a recipe for the removed parity target %q", target)
		}
	}
	for _, target := range []string{"test", "check", "check-core", "release-check", "test-sdk-ts", "examples-check"} {
		if _, ok := prerequisites[target]; !ok {
			t.Errorf("make has no target %q", target)
		}
	}
	for _, target := range []string{"test", "test-changed"} {
		for _, prereq := range prerequisites[target] {
			switch prereq {
			case "parity-deps", "interface-deps", "durable-interop-deps":
				t.Errorf("make %s still depends on the removed %q", target, prereq)
			}
		}
	}
}

// makeDatabase reads make's own database (make -qp): each target's prerequisites and its recipe (unexpanded, one line per
// recipe line). Reading the database instead of the rule text keeps the checks valid wherever a rule lives.
func makeDatabase(t *testing.T) (prerequisites map[string][]string, recipes map[string]string) {
	t.Helper()
	out, err := exec.Command("make", "-C", repoRoot(t), "-qp").Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 { // -q exits 1 when targets are out of date, which is the normal case
			t.Fatalf("make -qp: %v", err)
		}
	}
	return parseMakeDatabase(string(out))
}

// parseMakeDatabase reads each target's prerequisites and recipe from make's printed database (make -p). A line
// "target: VAR = value" (also := and the other assignment operators) sets a target-specific variable; its words are not
// prerequisites.
func parseMakeDatabase(database string) (prerequisites map[string][]string, recipes map[string]string) {
	prerequisites, recipes = map[string][]string{}, map[string]string{}
	current := ""
	for line := range strings.SplitSeq(database, "\n") {
		if recipe, ok := strings.CutPrefix(line, "\t"); ok && current != "" {
			recipes[current] += recipe + "\n"
			continue
		}
		if line == "" {
			current = ""
			continue
		}
		target, rest, ok := strings.Cut(line, ":")
		if !ok || strings.ContainsAny(target, " \t=%#$") {
			continue
		}
		if strings.Contains(rest, "=") {
			current = ""
			continue
		}
		current = target
		prerequisites[target] = append(prerequisites[target], strings.Fields(rest)...)
	}
	return prerequisites, recipes
}

func TestMakePrerequisitesSkipTargetSpecificVariables(t *testing.T) {
	got, recipes := parseMakeDatabase("# Files\nbuild-bin: node-runtime\nbuild-bin: TOOL := node-runtime\ndrift: LC_ALL := C\ndrift: node-runtime fixture-guard\nX := 1\n\t@echo a: b\n")
	if want := []string{"node-runtime"}; !slices.Equal(got["build-bin"], want) {
		t.Errorf("build-bin prerequisites = %q, want %q", got["build-bin"], want)
	}
	if want := []string{"node-runtime", "fixture-guard"}; !slices.Equal(got["drift"], want) {
		t.Errorf("drift prerequisites = %q, want %q", got["drift"], want)
	}
	if len(got) != 2 {
		t.Errorf("targets = %v, want build-bin and drift", got)
	}
	if want := "@echo a: b\n"; recipes["drift"] != want {
		t.Errorf("drift recipe = %q, want %q", recipes["drift"], want)
	}
}

// readMakeSources returns the root Makefile followed by the fragments it
// includes from automation/make, so assertions hold wherever a rule lives.
func readMakeSources(t *testing.T, root string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(root, "automation", "make", "*.mk"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, path := range append([]string{filepath.Join(root, "Makefile")}, paths...) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteString("\n")
	}
	return b.String()
}
