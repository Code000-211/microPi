package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
)

// TOOL-18: upstream's tool definitions set no executionMode, so every built-in runs in parallel batches.
// µPi: shell tools (bash, powershell) stay sequential barriers so orderedCallsRule holds across edits
// and test commands; edit and write run in parallel batches with per-canonical-path FileLockParticipant
// serialization against conflicting reads, searches, and writes.
func TestBuiltinToolsExecutionModes(t *testing.T) {
	dir := t.TempDir()
	sequential := map[string]bool{"bash": true, "powershell": true}
	lockWriters := map[string]bool{"edit": true, "write": true}
	lockReaders := map[string]bool{"read": true, "grep": true, "find": true, "ls": true}
	for _, tool := range CreateAllTools(dir, nil) {
		want := agent.ToolModeParallel
		if sequential[tool.Name()] {
			want = agent.ToolModeSequential
		}
		if mode := tool.ExecutionMode(); mode != want {
			t.Errorf("%s execution mode = %q, want %q", tool.Name(), mode, want)
		}
		participant, hasLock := tool.(agent.FileLockParticipant)
		if lockWriters[tool.Name()] || lockReaders[tool.Name()] {
			if !hasLock {
				t.Errorf("%s should implement agent.FileLockParticipant", tool.Name())
				continue
			}
			args := json.RawMessage(`{"path":"sub/file.go"}`)
			if tool.Name() == "grep" || tool.Name() == "find" || tool.Name() == "ls" {
				args = json.RawMessage(`{"path":"."}`)
			}
			access, ok := participant.FileLockAccess(context.Background(), args)
			if !ok {
				t.Errorf("%s FileLockAccess returned ok=false for valid path", tool.Name())
				continue
			}
			if access.Write != lockWriters[tool.Name()] {
				t.Errorf("%s FileLockAccess.Write = %v, want %v", tool.Name(), access.Write, lockWriters[tool.Name()])
			}
			if !filepath.IsAbs(access.Path) {
				t.Errorf("%s FileLockAccess.Path = %q, want absolute path", tool.Name(), access.Path)
			}
			wantDir := tool.Name() == "grep" || tool.Name() == "find" || tool.Name() == "ls"
			if access.IsDir != wantDir {
				t.Errorf("%s FileLockAccess.IsDir = %v, want %v", tool.Name(), access.IsDir, wantDir)
			}
		}
	}
}
