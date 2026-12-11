package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
)

// µPi: guards Item 7 WriteTool nested instruction discovery on newly created subdirectory files,
// unread existing subdirectory files, post-compaction resets, kill-switches, and Tracker==nil PiG parity.
func TestWriteNestedInstructionsNewAndExistingFiles(t *testing.T) {
	ws := t.TempDir()
	subA := filepath.Join(ws, "dirA")
	subB := filepath.Join(ws, "dirB")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subA, "AGENTS.md"), []byte("dirA agents rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subB, "CLAUDE.md"), []byte("dirB claude rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingB := filepath.Join(subB, "existing.txt")
	if err := os.WriteFile(existingB, []byte("old content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := filetracking.NewTracker()
	wt := &WriteTool{CWD: ws, Queue: NewFileMutationQueue(), Tracker: tr}

	// 1. Writing a brand-new file in dirA emits dirA/AGENTS.md reminder.
	newArgs, _ := json.Marshal(writeParams{Path: "dirA/new.go", Content: "package dirA\n"})
	resNew, err := wt.Execute(context.Background(), "", newArgs, nil)
	if err != nil || resNew.IsError {
		t.Fatalf("write new file failed: err=%v res=%s", err, resNew.Text())
	}
	if !strings.Contains(resNew.Text(), "Successfully wrote to dirA/new.go") || !strings.Contains(resNew.Text(), "dirA agents rule") {
		t.Fatalf("expected nested reminder on newly created file, got %q", resNew.Text())
	}

	// 2. Writing over an unread existing file in dirB preserves dirB/CLAUDE.md reminder on refusal.
	existArgs, _ := json.Marshal(writeParams{Path: "dirB/existing.txt", Content: "new content\n"})
	resRefuse, err := wt.Execute(context.Background(), "", existArgs, nil)
	if err != nil || !resRefuse.IsError {
		t.Fatalf("expected unread refusal, got err=%v isErr=%v", err, resRefuse.IsError)
	}
	if !strings.Contains(resRefuse.Text(), "Not written:") || !strings.Contains(resRefuse.Text(), "dirB claude rule") {
		t.Fatalf("expected nested reminder preserved on unread write refusal, got %q", resRefuse.Text())
	}

	// 3. Second write to dirB/existing.txt succeeds without duplicating dirB/CLAUDE.md.
	resOverwrite, err := wt.Execute(context.Background(), "", existArgs, nil)
	if err != nil || resOverwrite.IsError {
		t.Fatalf("second write failed: err=%v res=%s", err, resOverwrite.Text())
	}
	if strings.Contains(resOverwrite.Text(), "dirB claude rule") {
		t.Fatalf("expected deduplicated reminder on second write, got %q", resOverwrite.Text())
	}

	// 4. After ResetNestedInstructions (compaction), overwriting dirB/existing.txt re-emits dirB/CLAUDE.md.
	tr.ResetNestedInstructions()
	existArgs2, _ := json.Marshal(writeParams{Path: "dirB/existing.txt", Content: "newer content\n"})
	resAfterReset, err := wt.Execute(context.Background(), "", existArgs2, nil)
	if err != nil || resAfterReset.IsError {
		t.Fatalf("write after reset failed: err=%v res=%s", err, resAfterReset.Text())
	}
	if !strings.Contains(resAfterReset.Text(), "dirB claude rule") {
		t.Fatalf("expected nested reminder re-emitted after ResetNestedInstructions, got %q", resAfterReset.Text())
	}

	// 5. SetNestedInstructionsDisabled(true) suppresses reminder.
	tr.ResetNestedInstructions()
	tr.SetNestedInstructionsDisabled(true)
	existArgs3, _ := json.Marshal(writeParams{Path: "dirB/existing.txt", Content: "quiet content\n"})
	resDisabled, err := wt.Execute(context.Background(), "", existArgs3, nil)
	if err != nil || resDisabled.IsError {
		t.Fatalf("write while disabled failed: err=%v res=%s", err, resDisabled.Text())
	}
	if resDisabled.Text() != "Successfully wrote to dirB/existing.txt" {
		t.Fatalf("expected 0 reminder bytes when disabled, got %q", resDisabled.Text())
	}

	// 6. PiG parity: Tracker == nil emits no reminder.
	wtParity := &WriteTool{CWD: ws, Queue: NewFileMutationQueue()}
	parityArgs, _ := json.Marshal(writeParams{Path: "dirA/parity.go", Content: "package dirA\n"})
	resParity, err := wtParity.Execute(context.Background(), "", parityArgs, nil)
	if err != nil || resParity.IsError {
		t.Fatalf("parity write failed: err=%v res=%s", err, resParity.Text())
	}
	if resParity.Text() != "Successfully wrote to dirA/parity.go" {
		t.Fatalf("Tracker==nil parity broken: got %q", resParity.Text())
	}
}
