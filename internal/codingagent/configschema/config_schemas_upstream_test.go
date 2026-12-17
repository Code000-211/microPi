package configschema_test

// pi: packages/coding-agent/src/core/key-id-schema.ts
// pi: packages/coding-agent/src/core/keybindings-schema.ts
// pi: packages/coding-agent/src/core/settings-defaults.ts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/configschema"
)

// Ports packages/coding-agent/test/config-schemas.test.ts, "generated configuration schemas". The cases that Pi runs through TypeBox's
// Compile(schema).Check run here through the pinned Pi's typebox over the schemas Pig renders, so the artifact is judged by Pi's validator.

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func renderedSchemas(t *testing.T) map[string]string {
	t.Helper()
	rendered, err := configschema.Render(codingagent.KeybindingsSchemaArtifact())
	if err != nil {
		t.Fatal(err)
	}
	return rendered
}

func renderedJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(renderedSchemas(t)[path]), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func at(t *testing.T, value any, path ...string) any {
	t.Helper()
	for _, key := range path {
		object, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("%v: not an object at %q", path, key)
		}
		if value, ok = object[key]; !ok {
			t.Fatalf("%v: missing %q", path, key)
		}
	}
	return value
}

func contains(t *testing.T, value any, want string, path ...string) {
	t.Helper()
	got, _ := at(t, value, path...).(string)
	if !strings.Contains(got, want) {
		t.Errorf("%v = %q, want it to contain %q", path, got, want)
	}
}

// "matches the four committed artifacts"
func TestCommittedSchemasMatchTheRenderedArtifacts(t *testing.T) {
	want := []string{"schemas/models.schema.json", "schemas/settings.schema.json", "schemas/keybindings.schema.json", "schemas/theme.schema.json"}
	if got := configschema.ArtifactPaths(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("artifact paths = %v, want %v", got, want)
	}
	for path, expected := range renderedSchemas(t) {
		committed, err := os.ReadFile(filepath.Join(repoRoot(t), path))
		if err != nil {
			t.Fatal(err)
		}
		if string(committed) != expected {
			t.Errorf("%s is stale; run make generate-schemas", path)
		}
	}
}

// "preserves editor guidance in the generated theme schema"
func TestThemeSchemaPreservesEditorGuidance(t *testing.T) {
	schema := renderedJSON(t, "schemas/theme.schema.json")
	if at(t, schema, "title") != "Pi Coding Agent Theme" || at(t, schema, "description") != "Theme schema for Pi coding agent" {
		t.Errorf("title or description differ: %v %v", schema["title"], schema["description"])
	}
	contains(t, schema, "use compatible fallbacks", "properties", "colors", "description")
	contains(t, schema, "falls back to muted", "properties", "colors", "properties", "scrollbarTrack", "description")
	if got := at(t, schema, "properties", "colors", "properties", "accent", "description"); got != "Primary accent color (logo, selected items, cursor)" {
		t.Errorf("accent description = %v", got)
	}
	contains(t, schema, "defaults derived from userMessageBg", "properties", "export", "description")
	accent := at(t, schema, "properties", "colors", "properties", "accent").(map[string]any)
	colorValue := any(accent)
	if _, ref := accent["$ref"]; ref {
		colorValue = at(t, schema, "$defs", "ColorValue")
	}
	anyOf := at(t, colorValue, "anyOf").([]any)
	contains(t, anyOf[0], "Hex color", "description")
	if _, ok := anyOf[1].(map[string]any); !ok {
		t.Errorf("second alternative is not an object: %v", anyOf[1])
	}
}

// "preserves moved model and settings guidance"
func TestModelAndSettingsSchemasPreserveMovedGuidance(t *testing.T) {
	models := renderedJSON(t, "schemas/models.schema.json")
	contains(t, models, "USD per million tokens", "$defs", "ModelCost", "properties", "input", "description")
	contains(t, models, "highest matching input threshold", "$defs", "ModelCost", "properties", "tiers", "description")
	contains(t, models, "serialized provider request size", "$defs", "ModelInputLimits", "properties", "maxRequestBytes", "description")
	settings := renderedJSON(t, "schemas/settings.schema.json")
	contains(t, settings, "hide all startup output", "properties", "quietStartup", "description")
	contains(t, settings, "+name and -name", "properties", "defaultTools", "description")
	contains(t, settings, "1 to 100", "properties", "fullscreenWheelScrollLines", "description")
}

// "describes legacy settings migrations accurately"
func TestSettingsSchemaDescribesLegacyMigrations(t *testing.T) {
	schema := renderedJSON(t, "schemas/settings.schema.json")
	contains(t, schema, "provider.maxRetryDelayMs", "properties", "retry", "properties", "maxDelayMs", "description")
	if got := at(t, schema, "properties", "queueMode", "description"); got != "Legacy setting migrated to steeringMode." {
		t.Errorf("queueMode description = %v", got)
	}
}
