//go:build !pig_strip_node_extensions

package subprocess

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Ports packages/coding-agent/test/suite/regressions/6260-inline-extension-naming.test.ts:36,56,79,99.
// The imported DefaultResourceLoader is the shipped independent Node SDK, not a mock of the parent host's resource state.
func TestNodeInlineExtensionNamingUpstream(t *testing.T) {
	nodeCellRequireNode(t)
	shortSockDir(t)
	fixture, err := os.ReadFile(filepath.Join("testdata", "inline-naming.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, isolation := range []string{"strict", "shared-ok"} {
		t.Run(isolation, func(t *testing.T) {
			root := t.TempDir()
			entry := filepath.Join(root, "inline-naming.mjs")
			if err := os.WriteFile(entry, fixture, 0o644); err != nil {
				t.Fatal(err)
			}
			peer := filepath.Join(root, "peer.mjs")
			if err := os.WriteFile(peer, []byte("export default function () {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			host := NewHost(root)
			t.Cleanup(func() {
				host.Shutdown("test complete")
				if pids := nodeCellProcessesForMarker(t, root); len(pids) != 0 {
					t.Errorf("Node processes remain after shutdown: %v", pids)
				}
			})
			configs := []ExtConfig{
				{Name: "inline-naming", Source: entry, Enabled: true, Isolation: isolation},
				{Name: "peer", Source: peer, Enabled: true, Isolation: isolation},
			}
			loaded, errs := host.LoadAll(t.Context(), configs)
			if len(errs) != 0 || len(loaded) != len(configs) {
				t.Fatalf("load inline-naming and peer: extensions=%d errors=%v", len(loaded), errs)
			}
			wantProcesses := len(configs)
			if isolation == "shared-ok" {
				wantProcesses = 1
			}
			if pids := nodeCellProcessesForMarker(t, root); len(pids) != wantProcesses {
				t.Fatalf("Node processes=%v, want %d for %s", pids, wantProcesses, isolation)
			}
			command, ok := loaded[0].Commands["inline-naming"]
			if !ok {
				t.Fatal("inline-naming command was not registered")
			}
			for _, scenario := range []string{"bare", "named", "hidden", "mixed"} {
				t.Run(scenario, func(t *testing.T) {
					args, err := json.Marshal(map[string]string{"root": t.TempDir(), "scenario": scenario})
					if err != nil {
						t.Fatal(err)
					}
					if err := command.Handler(t.Context(), string(args)); err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}

func TestNodeRuntimeLoader_SupportsLegacyAndCurrentNamespaces(t *testing.T) {
	t.Parallel()

	modRoot := findModuleRoot(t)
	loaderPath := filepath.Join(modRoot, "coding", "extension", "host", "subprocess", "runtime-node", "loader.mjs")
	data, err := os.ReadFile(loaderPath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", loaderPath, err)
	}
	text := string(data)

	for _, spec := range []string{
		`"@earendil-works/pi-coding-agent"`,
		`"@mariozechner/pi-coding-agent"`,
		`"@earendil-works/pi-tui"`,
		`"@mariozechner/pi-tui"`,
		`"@earendil-works/pi-ai"`,
		`"@mariozechner/pi-ai"`,
	} {
		if !strings.Contains(text, spec) {
			t.Fatalf("loader missing shim alias %s", spec)
		}
	}
}

func TestNodeRuntimeLoaderProvidesUpstreamHelloExampleExports(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required for the loader fixture: %v", err)
	}
	modRoot := findModuleRoot(t)
	runtimeRoot := filepath.Join(modRoot, "coding", "extension", "host", "subprocess", "runtime-node")
	command := exec.Command(node,
		"--import", registerLoaderURL(t, runtimeRoot),
		"--input-type=module",
		"--eval", `import { Type, uuidv7 } from "@earendil-works/pi-ai"; import { defineTool } from "@earendil-works/pi-coding-agent"; import { CURSOR_MARKER, isKeyRelease } from "@earendil-works/pi-tui"; const tool = { name: "hello", parameters: Type.Object({ value: Type.String() }) }; if (defineTool(tool) !== tool || !/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(uuidv7()) || CURSOR_MARKER !== "\x1b_pi:c\x07" || !isKeyRelease("\x1b[65;1:3u")) process.exit(1);`,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("upstream hello example exports: %v\n%s", err, output)
	}
}

func TestTSFixture_UsesCurrentPiAINamespace(t *testing.T) {
	t.Parallel()

	modRoot := findModuleRoot(t)
	fixturePath := filepath.Join(modRoot, "coding", "extension", "host", "subprocess", "testdata", "ts-fixture.ts")
	data, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", fixturePath, err)
	}
	text := string(data)
	if !strings.Contains(text, `from "@earendil-works/pi-ai"`) {
		t.Fatalf("fixture missing current pi-ai namespace: %s", fixturePath)
	}
	if strings.Contains(text, `from "@mariozechner/pi-ai"`) {
		t.Fatalf("fixture still imports legacy pi-ai namespace: %s", fixturePath)
	}
}

// registerLoaderURL names the runtime's loader hooks the way the launcher does:
// --import takes a module specifier, not a platform path.
func registerLoaderURL(t *testing.T, runtimeRoot string) string {
	t.Helper()
	loaderURL, err := nodeFileURL(filepath.Join(runtimeRoot, "register-loader.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	return loaderURL
}

// Pi resolves the pi-ai root and its compat entry point to one module, and
// the type-only pi-ai/oauth entry point still links as a bare import.
func TestNodeRuntimeLoaderServesPiAiCompatAndOAuth(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required for the loader fixture: %v", err)
	}
	runtimeRoot := filepath.Join(findModuleRoot(t), "coding", "extension", "host", "subprocess", "runtime-node")
	command := exec.Command(node,
		"--import", registerLoaderURL(t, runtimeRoot),
		"--input-type=module",
		"--eval", `import * as root from "@earendil-works/pi-ai"; import * as compat from "@earendil-works/pi-ai/compat"; import * as legacy from "@mariozechner/pi-ai/compat"; import "@earendil-works/pi-ai/oauth"; import * as oauth from "@mariozechner/pi-ai/oauth"; if (compat !== root || legacy !== root || typeof compat.uuidv7 !== "function" || Object.keys(oauth).length !== 0) process.exit(1);`,
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("pi-ai virtual modules: %v\n%s", err, output)
	}
}
