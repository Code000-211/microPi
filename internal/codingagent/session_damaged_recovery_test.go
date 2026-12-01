package codingagent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSessionRecoversBranchAcrossDamagedJSONLLine guards Pi-Bolt #343:
// a truncated/corrupted JSONL line in the middle of a persisted session file
// must not sever the branch from earlier messages back to the original prompt.
func TestSessionRecoversBranchAcrossDamagedJSONLLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "damaged.jsonl")
	raw := strings.Join([]string{
		`{"type":"session","version":3,"id":"sess-dmg","timestamp":"2026-11-30T00:00:00.000Z","cwd":"/tmp/demo"}`,
		`{"type":"message","id":"e1","parentId":null,"timestamp":"2026-11-30T00:00:01.000Z","message":{"role":"user","content":"original prompt","timestamp":1000}}`,
		`{"type":"message","id":"e2","parentId":"e1","timestamp":"2026-11-30T00:00:02.000Z","message":{"role":"assistant","content":[{"type":"text","text":"truncated mid-write`,
		`{"type":"message","id":"e3","parentId":"e2","timestamp":"2026-11-30T00:00:03.000Z","message":{"role":"user","content":"follow-up after crash","timestamp":3000}}`,
		`{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-11-30T00:00:04.000Z","message":{"role":"assistant","api":"anthropic-messages","provider":"anthropic","model":"claude","stopReason":"stop","content":[{"type":"text","text":"recovered"}],"usage":{"input":10,"output":5,"totalTokens":15},"timestamp":4000}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	sm := NewSessionManagerWithDir("/tmp/demo", dir)
	sess, err := sm.Open(path)
	if err != nil {
		t.Fatalf("Open damaged session: %v", err)
	}

	branch := sess.GetBranch()
	ids := make([]string, len(branch))
	for i, e := range branch {
		ids[i] = e.Base().ID
	}
	want := []string{"e1", "e3", "e4"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("recovered branch = %v, want %v", ids, want)
	}

	// File itself must remain byte-for-byte unchanged on load.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != raw {
		t.Fatalf("loading damaged session modified file on disk")
	}
}

// TestSessionBranchWalkSurvivesCycles guards Pi-Bolt 1.4.0:
// cyclic parentId pointers in corrupted session files must terminate cleanly
// in both Session.walkPathLocked and BuildSessionContext without hanging/OOM.
func TestSessionBranchWalkSurvivesCycles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cycle.jsonl")
	raw := strings.Join([]string{
		`{"type":"session","version":3,"id":"sess-cyc","timestamp":"2026-11-30T00:00:00.000Z","cwd":"/tmp/demo"}`,
		`{"type":"message","id":"a","parentId":"b","timestamp":"2026-11-30T00:00:01.000Z","message":{"role":"user","content":"one","timestamp":1000}}`,
		`{"type":"message","id":"b","parentId":"a","timestamp":"2026-11-30T00:00:02.000Z","message":{"role":"user","content":"two","timestamp":2000}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	sm := NewSessionManagerWithDir("/tmp/demo", dir)
	sess, err := sm.Open(path)
	if err != nil {
		t.Fatalf("Open cyclic session: %v", err)
	}

	branch := sess.GetBranch()
	if len(branch) != 2 {
		t.Fatalf("cyclic branch len = %d, want 2", len(branch))
	}

	ctx := BuildSessionContext(branch, LastLeaf(), nil)
	if len(ctx.Messages) != 2 {
		t.Fatalf("BuildSessionContext cyclic messages = %d, want 2", len(ctx.Messages))
	}
}

// TestAppendSessionLineTerminatesPartialTrailingLine guards Pi-Bolt #343:
// appending to a session file whose last write stopped mid-line without '\n'
// must insert a newline first so the new JSONL record stays valid on its own line.
func TestAppendSessionLineTerminatesPartialTrailingLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "partial.jsonl")
	initial := `{"type":"session","version":3,"id":"s1","timestamp":"2026-11-30T00:00:00.000Z","cwd":"/tmp"}` + "\n" + `{"type":"message","id":"broken`
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	nextRecord := `{"type":"message","id":"ok1","parentId":null,"timestamp":"2026-11-30T00:00:05.000Z","message":{"role":"user","content":"after crash","timestamp":5000}}`
	if _, err := appendSessionLine(path, []byte(nextRecord)); err != nil {
		t.Fatalf("appendSessionLine: %v", err)
	}

	records, err := LoadEntriesFromFile(path)
	if err != nil {
		t.Fatalf("LoadEntriesFromFile: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected header + valid appended record (2), got %d", len(records))
	}
}
