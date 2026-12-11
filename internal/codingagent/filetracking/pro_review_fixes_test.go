//go:build !windows

package filetracking

import (
	"os"
	"path/filepath"
	"testing"
)

// µPi: guards Pro-review Blocker 3 — nested instruction discovery must reject symlinks that
// resolve outside the workspace root.
func TestNestedInstructionsBlocksSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET_OUTSIDE_WORKSPACE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	workspace := t.TempDir()
	subDir := filepath.Join(workspace, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(subDir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	readTarget := filepath.Join(subDir, "main.go")
	if err := os.WriteFile(readTarget, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ni := NewNestedInstructions()
	if files := ni.Discover(readTarget, workspace); len(files) != 0 {
		t.Fatalf("symlink escaping workspace was loaded: %+v", files)
	}
}
