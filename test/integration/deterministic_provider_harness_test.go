//go:build integration

package integration

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const deterministicScenario = "parity-basic"
const deterministicModel = "test-faux/faux-1"

// deterministicGopiConfig launches pig against the test-only built-in
// provider hook. This is a deterministic test harness, not a live-model test.
func deterministicGopiConfig(t *testing.T) systemConfig {
	t.Helper()
	pigHome := t.TempDir()
	// Without a settings.json in the agent directory pig opens its first-time setup (D88), which blocks readiness.
	seedIntegrationSettings(t, pigHome)
	// cli/args.ts --approve selects trust for this run without touching user state.
	return systemConfig{
		name:   "pig",
		bin:    buildBinary(t),
		args:   []string{"--model", deterministicModel, "--no-extensions", "--approve", "--offline"},
		env:    []string{"PIG_HOME=" + pigHome, "PIG_QUIET_STARTUP=1", "PIG_TEST_FAUX=1", "PIG_TEST_FAUX_SCENARIO=" + deterministicScenario},
		prompt: interactiveReadyMarker,
	}
}

type deterministicPrintSystem struct {
	name         string
	bin          string
	args         []string
	env          []string
	cwd          string
	sessionsRoot string
}

func deterministicPrintGopi(t *testing.T) deterministicPrintSystem {
	t.Helper()
	pigHome := t.TempDir()
	return deterministicPrintSystem{
		name:         "pig",
		bin:          buildBinary(t),
		args:         []string{"--model", deterministicModel, "--no-extensions"},
		env:          []string{"PIG_HOME=" + pigHome, "PIG_CODING_AGENT_DIR=" + filepath.Join(pigHome, "agent"), "PIG_CODING_AGENT_SESSION_DIR=", "PIG_TEST_FAUX=1", "PIG_TEST_FAUX_SCENARIO=" + deterministicScenario},
		cwd:          t.TempDir(),
		sessionsRoot: filepath.Join(pigHome, "agent", "sessions"),
	}
}

func runDeterministicPrint(t *testing.T, sys deterministicPrintSystem, extraArgs ...string) string {
	t.Helper()
	cmd := exec.Command(sys.bin, append(sys.args, extraArgs...)...)
	cmd.Env = mergeEnv(defaultEnv(), sys.env)
	cmd.Dir = sys.cwd
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s print run failed: %v\nstdout: %s\nstderr: %s", sys.name, err, out, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func mergeEnv(base, overrides []string) []string {
	m := map[string]string{}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	for _, kv := range overrides {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}
