package codingagent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoreSkillMetadataUsesYAMLTypes(t *testing.T) {
	for _, tc := range []struct {
		name, metadata string
		count          int
		wantName       string
		disabled       bool
	}{
		{"boolean description is not a string", "description: true", 0, "", false},
		{"boolean name falls back to directory", "name: true\ndescription: valid", 1, "typed", false},
		{"string true does not disable invocation", "description: valid\ndisable-model-invocation: \"true\"", 1, "typed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "typed")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\n"+tc.metadata+"\n---\nbody"), 0o600); err != nil {
				t.Fatal(err)
			}
			result := LoadSkillsFromDir(LoadSkillsFromDirOptions{Dir: dir, Source: "test"})
			if len(result.Skills) != tc.count {
				t.Fatalf("result=%#v", result)
			}
			if tc.count > 0 && (result.Skills[0].Name != tc.wantName || result.Skills[0].DisableModelInvocation != tc.disabled) {
				t.Fatalf("skill=%#v", result.Skills[0])
			}
		})
	}
}

// Leaf discovery guard using sdk-skills.test.ts's fixture. It does not prove default discovery by a native SDK Session, which must own and invoke the loader.
func TestUpstreamSDKSkillsDefaultDiscovery(t *testing.T) {
	tempDir := t.TempDir()
	skillsDir := filepath.Join(tempDir, "skills", "test-skill")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillsDir, "SKILL.md"), []byte("---\nname: test-skill\ndescription: A test skill for SDK tests.\n---\n\n# Test Skill\n\nThis is a test skill.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := LoadSkills(LoadSkillsOptions{CWD: tempDir, AgentDir: tempDir, IncludeDefaults: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Skills) == 0 {
		t.Fatalf("no skills discovered: %#v", result)
	}
	found := false
	for _, skill := range result.Skills {
		found = found || skill.Name == "test-skill"
	}
	if !found {
		t.Fatalf("test-skill missing: %#v", result.Skills)
	}
}
