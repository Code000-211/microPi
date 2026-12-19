package configschema_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent/configschema"
)

// pi: packages/coding-agent/test/references.test.ts "generated reference pages > matches the committed pages" (regression for #10790: models.json
// fields lost their reference documentation). Pi renders the reference of the models.json fields from its schemas with
// scripts/generate-references.ts and compares the result with the committed docs/models-configuration.md. PiG has no TypeScript to run: the
// renderer is configschema.RenderReferences, over the Go schema trees, and the committed page is docs/site/docs/models-configuration.md.

func TestReferencesRenderTheModelsConfigurationPageOnly(t *testing.T) {
	rendered := configschema.RenderReferences()
	if len(rendered) != 1 || rendered[configschema.ModelsConfigurationReferencePath] == "" {
		t.Fatalf("rendered pages = %v, want only %s", keys(rendered), configschema.ModelsConfigurationReferencePath)
	}
}

func TestModelsConfigurationReferenceMatchesTheCommittedPage(t *testing.T) {
	for path, want := range configschema.RenderReferences() {
		got, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "site", "docs", path))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("docs/site/docs/%s is stale; run make generate-schemas", path)
		}
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
