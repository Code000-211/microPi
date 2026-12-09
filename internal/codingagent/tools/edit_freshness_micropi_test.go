package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
)

// µPi: guards post-edit freshness note when Tracker != nil and exact PiG parity when Tracker == nil.
func TestEditFreshnessNoteAndParity(t *testing.T) {
	ws := t.TempDir()
	target := filepath.Join(ws, "app.go")
	if err := os.WriteFile(target, []byte("package main\n\nconst version = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(editParams{
		Path:  "app.go",
		Edits: []editEntry{{OldText: "const version = 1", NewText: "const version = 2"}},
	})

	// Tracker == nil -> PiG parity (no freshness note).
	etParity := &EditTool{CWD: ws, Queue: NewFileMutationQueue()}
	resParity, err := etParity.Execute(context.Background(), "", args, nil)
	if err != nil || resParity.IsError {
		t.Fatalf("parity edit failed: err=%v res=%s", err, resParity.Text())
	}
	if resParity.Text() != "Successfully replaced 1 block(s) in app.go." {
		t.Fatalf("Tracker==nil parity broken: got %q", resParity.Text())
	}

	// Tracker != nil -> freshness note present.
	tr := filetracking.NewTracker()
	etTracked := &EditTool{CWD: ws, Queue: NewFileMutationQueue(), Tracker: tr}
	args2, _ := json.Marshal(editParams{
		Path:  "app.go",
		Edits: []editEntry{{OldText: "const version = 2", NewText: "const version = 3"}},
	})
	resTracked, err := etTracked.Execute(context.Background(), "", args2, nil)
	if err != nil || resTracked.IsError {
		t.Fatalf("tracked edit failed: err=%v res=%s", err, resTracked.Text())
	}
	const wantNote = "The file on disk matches this edit; no need to read it back."
	if !strings.Contains(resTracked.Text(), wantNote) {
		t.Fatalf("expected freshness note %q in %q", wantNote, resTracked.Text())
	}
}

// µPi: empirically tests already-applied detection (>=20 chars = 100% detection, <20 chars = 0% false positives)
// and verifies Tracker==nil PiG parity.
func TestEditAlreadyAppliedDiagnosticAndParity(t *testing.T) {
	ws := t.TempDir()
	target := filepath.Join(ws, "service.go")
	var sb strings.Builder
	sb.WriteString("package service\n\n")
	longBlocks := make([]string, 10)
	shortBlocks := make([]string, 10)
	for i := range 10 {
		longBlocks[i] = fmt.Sprintf("func handleRequest_%02d(ctx context.Context) error { return nil }", i)
		shortBlocks[i] = fmt.Sprintf("val_%02d := %d", i, i) // 11-12 chars (< 20)
		sb.WriteString(longBlocks[i] + "\n")
		sb.WriteString(shortBlocks[i] + "\n")
	}
	content := sb.String()
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := filetracking.NewTracker()
	rt := &ReadTool{CWD: ws, Tracker: tr}
	readArgs, _ := json.Marshal(readParams{Path: "service.go"})
	if res, err := rt.Execute(context.Background(), "", readArgs, nil); err != nil || res.IsError {
		t.Fatalf("prime read failed: err=%v res=%s", err, res.Text())
	}
	et := &EditTool{CWD: ws, Queue: NewFileMutationQueue(), Tracker: tr}
	const alreadyNote = "Note: the replacement text is already present in the file; this edit appears to have already been applied."

	longDetected := 0
	for i, blk := range longBlocks {
		args, _ := json.Marshal(editParams{
			Path: "service.go",
			Edits: []editEntry{{
				OldText: fmt.Sprintf("func handleRequest_%02d(ctx context.Context) error { return errOld }", i),
				NewText: blk,
			}},
		})
		res, err := et.Execute(context.Background(), "", args, nil)
		if err != nil || !res.IsError {
			t.Fatalf("expected EditNotFoundError for case %d, got err=%v isErr=%v", i, err, res.IsError)
		}
		if strings.Contains(res.Text(), alreadyNote) {
			longDetected++
		}
	}

	shortFalsePos := 0
	for i, blk := range shortBlocks {
		args, _ := json.Marshal(editParams{
			Path: "service.go",
			Edits: []editEntry{{
				OldText: fmt.Sprintf("val_%02d := 999", i),
				NewText: blk,
			}},
		})
		res, err := et.Execute(context.Background(), "", args, nil)
		if err != nil || !res.IsError {
			t.Fatalf("expected EditNotFoundError for short case %d, got err=%v isErr=%v", i, err, res.IsError)
		}
		if strings.Contains(res.Text(), alreadyNote) {
			shortFalsePos++
		}
	}

	t.Logf("EMPIRICAL EditAlreadyApplied: >=20 chars detected=%d/%d (%.1f%%), <20 chars false_positives=%d/%d (%.1f%%)",
		longDetected, len(longBlocks), 100.0*float64(longDetected)/float64(len(longBlocks)),
		shortFalsePos, len(shortBlocks), 100.0*float64(shortFalsePos)/float64(len(shortBlocks)))

	if longDetected != len(longBlocks) {
		t.Fatalf("expected 100%% detection for >=20 chars, got %d/%d", longDetected, len(longBlocks))
	}
	if shortFalsePos != 0 {
		t.Fatalf("expected 0%% false positives for <20 chars, got %d/%d", shortFalsePos, len(shortBlocks))
	}

	// CRLF newText normalized to LF still triggers detection on LF file.
	crlfArgs, _ := json.Marshal(editParams{
		Path: "service.go",
		Edits: []editEntry{{
			OldText: "nonexistent old block",
			NewText: longBlocks[0] + "\r\n" + shortBlocks[0],
		}},
	})
	resCRLF, err := et.Execute(context.Background(), "", crlfArgs, nil)
	if err != nil || !resCRLF.IsError || !strings.Contains(resCRLF.Text(), alreadyNote) {
		t.Fatalf("expected CRLF-normalized already-applied note, got %q", resCRLF.Text())
	}

	// Whitespace-only newText (>=20 spaces) present in an indented file must NOT trigger already-applied note.
	indentedPath := filepath.Join(ws, "indented.go")
	spaces20 := strings.Repeat(" ", 20)
	if err := os.WriteFile(indentedPath, []byte("package service\n\n"+spaces20+"return nil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	readIndentedArgs, _ := json.Marshal(readParams{Path: "indented.go"})
	if res, err := rt.Execute(context.Background(), "", readIndentedArgs, nil); err != nil || res.IsError {
		t.Fatalf("prime read indented.go failed: err=%v res=%s", err, res.Text())
	}
	wsArgs, _ := json.Marshal(editParams{
		Path: "indented.go",
		Edits: []editEntry{{
			OldText: "nonexistent old block",
			NewText: spaces20,
		}},
	})
	resWS, err := et.Execute(context.Background(), "", wsArgs, nil)
	if err != nil || !resWS.IsError {
		t.Fatalf("expected EditNotFoundError for whitespace-only newText, got err=%v isErr=%v", err, resWS.IsError)
	}
	if strings.Contains(resWS.Text(), alreadyNote) {
		t.Fatalf("whitespace-only 20-space newText must not trigger already-applied note: %q", resWS.Text())
	}

	// PiG parity: Tracker == nil must NOT emit the already-applied note.
	etParity := &EditTool{CWD: ws, Queue: NewFileMutationQueue()}
	parityArgs, _ := json.Marshal(editParams{
		Path: "service.go",
		Edits: []editEntry{{
			OldText: "func handleRequest_00(ctx context.Context) error { return errOld }",
			NewText: longBlocks[0],
		}},
	})
	resParity, err := etParity.Execute(context.Background(), "", parityArgs, nil)
	if err != nil || !resParity.IsError {
		t.Fatalf("expected parity EditNotFoundError, got err=%v isErr=%v", err, resParity.IsError)
	}
	if strings.Contains(resParity.Text(), alreadyNote) {
		t.Fatalf("Tracker==nil must not include µPi already-applied note: %q", resParity.Text())
	}
}

// µPi: guards Item 7 edit.go nested instruction emission on already-read files when AGENTS.md
// is created after the read or after ResetNestedInstructions() (post-compaction).
func TestEditNestedInstructionsOnAlreadyReadFile(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(sub, "worker.go")
	if err := os.WriteFile(target, []byte("package sub\n\nconst state = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := filetracking.NewTracker()
	rt := &ReadTool{CWD: ws, Tracker: tr}
	et := &EditTool{CWD: ws, Queue: NewFileMutationQueue(), Tracker: tr}

	// 1. Read file before sub/AGENTS.md exists.
	readArgs, _ := json.Marshal(readParams{Path: "pkg/sub/worker.go"})
	if res, err := rt.Execute(context.Background(), "", readArgs, nil); err != nil || res.IsError {
		t.Fatalf("initial read failed: err=%v res=%s", err, res.Text())
	}

	// 2. Create sub/AGENTS.md after the read; edit on already-read file must emit reminder.
	if err := os.WriteFile(filepath.Join(sub, "AGENTS.md"), []byte("sub worker rule\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	editArgs1, _ := json.Marshal(editParams{
		Path:  "pkg/sub/worker.go",
		Edits: []editEntry{{OldText: "const state = 1", NewText: "const state = 2"}},
	})
	res1, err := et.Execute(context.Background(), "", editArgs1, nil)
	if err != nil || res1.IsError {
		t.Fatalf("edit 1 failed: err=%v res=%s", err, res1.Text())
	}
	if !strings.Contains(res1.Text(), "sub worker rule") {
		t.Fatalf("expected nested instruction reminder on already-read edit, got %q", res1.Text())
	}

	// 3. ResetNestedInstructions (compaction) -> next edit on already-read file re-emits reminder.
	tr.ResetNestedInstructions()
	editArgs2, _ := json.Marshal(editParams{
		Path:  "pkg/sub/worker.go",
		Edits: []editEntry{{OldText: "const state = 2", NewText: "const state = 3"}},
	})
	res2, err := et.Execute(context.Background(), "", editArgs2, nil)
	if err != nil || res2.IsError {
		t.Fatalf("edit 2 failed: err=%v res=%s", err, res2.Text())
	}
	if !strings.Contains(res2.Text(), "sub worker rule") {
		t.Fatalf("expected nested instruction reminder after ResetNestedInstructions, got %q", res2.Text())
	}
}
