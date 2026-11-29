package micropiext

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// µPi: guards BuiltInExtensions order and `-builtin:<name>` opt-out resolution for DesktopResourceLoaderOptions.
func TestDesktopResourceLoaderOptionsHonorsDisablePatterns(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()

	opts := DesktopResourceLoaderOptions(cwd, agentDir)
	if len(opts.ExtensionFactories) != 2 {
		t.Fatalf("got %d factories, want 2", len(opts.ExtensionFactories))
	}
	wantAll := []string{"builtin:subagents", "builtin:workflows"}
	if !slices.Equal(opts.AdditionalExtensionPaths, wantAll) {
		t.Fatalf("default paths = %v, want %v", opts.AdditionalExtensionPaths, wantAll)
	}

	// Disable builtin:workflows via settings.json exclusion pattern.
	settings := `{"extensions": ["-builtin:workflows"]}`
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
	opts2 := DesktopResourceLoaderOptions(cwd, agentDir)
	wantFiltered := []string{"builtin:subagents"}
	if !slices.Equal(opts2.AdditionalExtensionPaths, wantFiltered) {
		t.Fatalf("filtered paths = %v, want %v", opts2.AdditionalExtensionPaths, wantFiltered)
	}
}
