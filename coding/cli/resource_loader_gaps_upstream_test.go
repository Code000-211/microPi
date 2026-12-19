package cli

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
)

func resourceLoaderFixture(t *testing.T) (root, cwd, agentDir string) {
	t.Helper()
	root = t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("PIG_HOME", filepath.Join(root, "config"))
	t.Setenv("PIG_CODING_AGENT_DIR", filepath.Join(root, "agent"))
	t.Setenv("PI_OFFLINE", "")
	t.Setenv("PIG_OFFLINE", "")
	cwd, agentDir = filepath.Join(root, "project"), filepath.Join(root, "agent")
	for _, dir := range []string{cwd, agentDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, cwd, agentDir
}

// Ports packages/coding-agent/test/resource-loader.test.ts:645 for print, JSON
// and RPC mode: a file: URL returned by resources_discover (with an encoded
// space) loads the skill at its file path and records the extension source.
func TestUpstreamHeadlessExtendResourcesLoadsFileURLs(t *testing.T) {
	root, cwd, agentDir := resourceLoaderFixture(t)
	skillDir := filepath.Join(root, "extra skills", "file-url-skill")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	writePackageResource(t, skillPath, "---\nname: file-url-skill\ndescription: File URL skill\n---\nExtra content")
	urlPath := filepath.ToSlash(skillDir)
	if runtime.GOOS == "windows" {
		urlPath = "/" + urlPath
	}
	fileURL := (&url.URL{Scheme: "file", Path: urlPath}).String()
	loader := newCLIResourceLoader(cwd, agentDir)
	if err := startSessionWithLoader(t, cwd, agentDir, loader, []extension.Extension{{
		Path: filepath.Join(root, "extensions", "file-url.ts"),
		Handlers: map[string][]extension.HandlerFn{
			codingagent.EventResourcesDiscover: {func(...any) (any, error) {
				return &extension.ResourcesDiscoverResult{SkillPaths: []string{fileURL}}, nil
			}},
		},
	}}); err != nil {
		t.Fatalf("session_start discovery = %v", err)
	}
	skills := loader.GetSkills().Skills
	i := slices.IndexFunc(skills, func(s *codingagent.SkillDef) bool { return s.Name == "file-url-skill" })
	if i < 0 || skills[i].FilePath != skillPath {
		t.Fatalf("skills = %#v, want file-url-skill at %s", skills, skillPath)
	}
	if info, ok := loader.sourceInfo[skillDir]; !ok || info.Source != "extension:file-url" {
		t.Fatalf("source info = %#v", loader.sourceInfo)
	}
}

// resource-loader.ts:341-343,658-670: an invalid file URL from resources_discover
// makes fileURLToPath throw, so the headless bind fails for skills, prompts and
// themes alike (the prompt case used to be dropped silently).
func TestUpstreamHeadlessExtendResourcesRejectsInvalidFileURLs(t *testing.T) {
	root, cwd, agentDir := resourceLoaderFixture(t)
	const invalid = "file:///a%2Fb"
	for name, result := range map[string]extension.ResourcesDiscoverResult{
		"skills":  {SkillPaths: []string{invalid}},
		"prompts": {PromptPaths: []string{invalid}},
		"themes":  {ThemePaths: []string{invalid}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := startSessionWithLoader(t, cwd, agentDir, newCLIResourceLoader(cwd, agentDir), []extension.Extension{{
				Path: filepath.Join(root, "extensions", "bad.ts"),
				Handlers: map[string][]extension.HandlerFn{
					codingagent.EventResourcesDiscover: {func(...any) (any, error) { return &result, nil }},
				},
			}}); err == nil {
				t.Fatal("invalid file URL was accepted")
			}
		})
	}
}

// print-mode.ts:158-160: a throw while binding extensions prints error.message
// and exits 1 without sending a prompt. The message is Node's bare fileURLToPath text.
func TestPrintModeInvalidDiscoveredFileURLFailsBind(t *testing.T) {
	provider := ai.NewFauxProvider(ai.FauxConfig{})
	host := printModeTestHost(t, provider)
	host.Extensions = []extension.Extension{{Path: "bad-discover", Handlers: map[string][]extension.HandlerFn{
		codingagent.EventResourcesDiscover: {func(...any) (any, error) {
			return &extension.ResourcesDiscoverResult{PromptPaths: []string{"file:///a%2Fb"}}, nil
		}},
	}}}
	result := runPrintModeForTest(t, host, printModeOptions{Mode: "text", InitialMessage: "hello", Messages: []string{"again"}})
	if !errors.Is(result.err, errPrintModeHandled) {
		t.Fatalf("err = %v, want the handled failure exit", result.err)
	}
	if want := invalidFileURLMessage() + "\n"; result.stderr != want {
		t.Fatalf("stderr = %q, want %q", result.stderr, want)
	}
	if calls := provider.CallCount(); calls != 0 {
		t.Fatalf("provider calls = %d, want 0", calls)
	}
}

// agent-session.ts bindExtensions extends the resource loader with what resources_discover returns before print-mode.ts sends its first prompt, and AgentSession.prompt expands a template the extension contributed. Probed with Pi 1.1.0 in print mode: `-p /dp` sends the discovered template's body.
// mutation-checked: a print-mode command catalog left as it was before session_start's discovery sends "/dp main.go" unexpanded.
func TestPrintAndJSONModeExpandATemplateDiscoveredAtStartup(t *testing.T) {
	for _, mode := range []string{"text", "json"} {
		t.Run(mode, func(t *testing.T) {
			template := filepath.Join(t.TempDir(), "dp.md")
			if err := os.WriteFile(template, []byte("---\ndescription: Discovered\n---\nDiscovered body: $ARGUMENTS"), 0o600); err != nil {
				t.Fatal(err)
			}
			captured := make(chan []ai.Message, 1)
			provider := ai.NewFauxProvider(ai.FauxConfig{})
			provider.SetResponses([]ai.FauxResponseStep{ai.FauxFactoryStep(func(context ai.TranscriptContext, _ ai.StreamOptions, _ *ai.FauxProviderState, _ *ai.Model) (ai.AssistantMessage, error) {
				captured <- context.Messages()
				return fauxTextResponse("done").AssistantMessage(), nil
			})})
			host := printModeTestHost(t, provider)
			host.Extensions = []extension.Extension{{Path: "discover", Handlers: map[string][]extension.HandlerFn{
				codingagent.EventResourcesDiscover: {func(...any) (any, error) {
					return &extension.ResourcesDiscoverResult{PromptPaths: []string{template}}, nil
				}},
			}}}
			result := runPrintModeForTest(t, host, printModeOptions{Mode: mode, InitialMessage: "/dp main.go"})
			if result.err != nil {
				t.Fatalf("run = %v, stderr %q", result.err, result.stderr)
			}
			messages := <-captured
			user, ok := messages[len(messages)-1].(ai.UserMessage)
			if !ok {
				t.Fatalf("last provider message = %T", messages[len(messages)-1])
			}
			if text := userMessageText(user); text != "Discovered body: main.go" {
				t.Fatalf("prompt sent = %q, want the discovered template expanded", text)
			}
		})
	}
}

// invalidFileURLMessage is Node's fileURLToPath text for file:///a%2Fb.
func invalidFileURLMessage() string {
	if runtime.GOOS == "windows" {
		return `File URL path must not include encoded \ or / characters`
	}
	return "File URL path must not include encoded / characters"
}

// resource-loader.ts extendResources keeps a missing skill path ("Skill path does not exist") and each skill's diagnostics in
// getSkills().diagnostics, which only interactive mode shows: print, JSON and RPC mode write nothing to stderr for them.
func TestUpstreamHeadlessExtendResourcesReportsNoSkillDiagnostics(t *testing.T) {
	root, cwd, agentDir := resourceLoaderFixture(t)
	mismatchDir := filepath.Join(root, "extra", "mismatch")
	writePackageResource(t, filepath.Join(mismatchDir, "SKILL.md"), "---\nname: Bad--Name\ndescription: Badly named skill\n---\nBody")
	missing := filepath.Join(root, "extra", "missing-skill")
	if len(codingagent.SkillDiagnostics(mustLoadSkill(t, mismatchDir))) == 0 {
		t.Fatal("the fixture skill has no diagnostic, so the test proves nothing")
	}
	loader := newCLIResourceLoader(cwd, agentDir)
	var err error
	stderr := captureStderr(t, func() {
		err = loader.ExtendResources(coding.ResourceExtensionPaths{SkillPaths: []coding.ExtensionResourcePath{{Path: missing}, {Path: mismatchDir}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if skills := loader.GetSkills().Skills; len(skills) != 1 {
		t.Fatalf("skills = %d; want the mismatched skill added", len(skills))
	}
	if stderr != "" {
		t.Fatalf("headless extendResources wrote skill diagnostics to stderr, which Pi keeps for interactive mode only:\n%s", stderr)
	}
}

func mustLoadSkill(t *testing.T, dir string) *codingagent.SkillDef {
	t.Helper()
	loaded, err := codingagent.LoadSkillsFromPath(dir)
	if err != nil || len(loaded) != 1 {
		t.Fatalf("LoadSkillsFromPath(%s) = %d skills, %v", dir, len(loaded), err)
	}
	return loaded[0]
}
