package subprocess_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent"
)

// PiG's host and an extension's SettingsManager share settings files: the
// runtime resolves PiG's agent directory from the environment exactly as the
// host does, a setting PiG writes is what the extension reads, and a setting
// the extension writes is what PiG reads back.
func TestNodeSettingsManagerSharesPigSettings(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required: %v", err)
	}
	shim, err := filepath.Abs(filepath.Join("runtime-node", "shims", "pi-coding-agent.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	runNode := func(script string, env ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "--eval",
			`const pig = await import(process.argv[1]);`+script, "file://"+filepath.ToSlash(shim))
		cmd.Env = append(os.Environ(), env...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		return strings.TrimSpace(string(output))
	}
	for _, env := range [][2]string{
		{"PIG_HOME", filepath.Join(home, "pighome")},
		{"XDG_CONFIG_HOME", filepath.Join(home, "xdg")},
		{"PIG_CODING_AGENT_DIR", "~/custom-agent"},
		{"", ""},
	} {
		for _, key := range []string{"PIG_HOME", "XDG_CONFIG_HOME", "PIG_CODING_AGENT_DIR"} {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
		if env[0] != "" {
			t.Setenv(env[0], env[1])
		}
		want := codingagent.DefaultAgentDir()
		if configured := os.Getenv(codingagent.ENV_AGENT_DIR); configured != "" {
			want = codingagent.ExpandTildePath(configured)
		}
		if got := runNode(`console.log(pig.getAgentDir());`); got != want {
			t.Errorf("with %s=%q the runtime's agent directory is %q, PiG's %q", env[0], env[1], got, want)
		}
	}

	agentDir := filepath.Join(home, "agent")
	cwd := filepath.Join(home, "project")
	if err := os.MkdirAll(filepath.Join(cwd, codingagent.CONFIG_DIR_NAME), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, codingagent.CONFIG_DIR_NAME, "settings.json"), []byte(`{"piVim":{"exCommand":{"piDispatch":false}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	host := codingagent.NewSettingsManager(cwd, agentDir)
	if err := host.SetTheme("light"); err != nil {
		t.Fatal(err)
	}
	env := []string{"PIG_CODING_AGENT_DIR=" + agentDir}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "--eval", `
const pig = await import(process.argv[1]);
const s = pig.SettingsManager.create(process.argv[2]);
console.log(JSON.stringify([s.getTheme(), s.getProjectSettings().piVim]));
s.setTheme("dark");
await s.flush();
const errors = s.drainErrors();
if (errors.length) throw errors[0].error;
`, "file://"+filepath.ToSlash(shim), cwd)
	cmd.Env = append(os.Environ(), env...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if got := strings.TrimSpace(string(output)); got != `["light",{"exCommand":{"piDispatch":false}}]` {
		t.Fatalf("the extension read %s", got)
	}
	host.Reload()
	if got := host.GetTheme(); got != "dark" {
		t.Fatalf("PiG reads theme %q after the extension set dark", got)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "settings.json.lock")); !os.IsNotExist(err) {
		t.Fatalf("settings lock left behind: %v", err)
	}
}
