package filetracking

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type fakeFileInfo struct {
	sys any
}

func (f fakeFileInfo) Name() string       { return "fake" }
func (f fakeFileInfo) Size() int64        { return 10 }
func (f fakeFileInfo) Mode() os.FileMode  { return 0o644 }
func (f fakeFileInfo) ModTime() time.Time { return time.Now() }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return f.sys }

// µPi: guards cross-platform FileIdentity fail-closed behavior and real Unix inode extraction.
func TestFileIdentityFailClosedAndUnix(t *testing.T) {
	if dev, ino, ok := FileIdentity(nil); ok || dev != 0 || ino != 0 {
		t.Fatalf("FileIdentity(nil) = (%d, %d, %v), want (0, 0, false)", dev, ino, ok)
	}
	if dev, ino, ok := FileIdentity(fakeFileInfo{sys: nil}); ok || dev != 0 || ino != 0 {
		t.Fatalf("FileIdentity(nil sys) = (%d, %d, %v), want (0, 0, false)", dev, ino, ok)
	}

	p := filepath.Join(t.TempDir(), "id.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	dev, ino, ok := FileIdentity(info)
	if !ok || ino == 0 {
		t.Fatalf("expected valid Unix FileIdentity, got dev=%d ino=%d ok=%v", dev, ino, ok)
	}
}

// µPi: guards read-dedup matching, stale-mutation rejection, OnFileModified reset,
// and InvalidateHistoryResidency decoupling from HasBeenRead (qwen-code #4239).
func TestReadDedupAndInvalidateHistoryResidency(t *testing.T) {
	tr := NewTracker()
	p := filepath.Join(t.TempDir(), "sample.go")
	content := "line1\nline2\nline3\nline4\nline5\n"
	mtime := 1000.0

	tr.OnFileRead(p, content, mtime, filepath.Dir(p), []byte(content), true)
	tr.RecordReadDedup(p, ReadDedupMeta{
		Dev:       7,
		Ino:       42,
		MtimeMs:   mtime,
		SizeBytes: int64(len(content)),
		WasFull:   true,
		StartLine: 1,
		EndLine:   6,
	})

	// Full read hit.
	hit, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), true, 0, 0)
	if !ok || hit.StartLine != 1 || hit.EndLine != 6 || hit.SizeBytes != int64(len(content)) {
		t.Fatalf("expected full dedup hit, got %+v ok=%v", hit, ok)
	}

	// Sub-range read on resident full file hits with clamped range.
	hit, ok = tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), false, 2, 3)
	if !ok || hit.StartLine != 2 || hit.EndLine != 4 {
		t.Fatalf("expected ranged dedup hit (lines 2-4), got %+v ok=%v", hit, ok)
	}

	// Out-of-bounds offset must NOT dedup so ReadTool returns standard EOF error.
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), false, 100, 10); ok {
		t.Fatal("expected out-of-bounds offset to bypass dedup")
	}

	// Mutations must fail closed (0% stale false positives).
	if _, ok := tr.CheckReadDedup(p, 7, 43, mtime, int64(len(content)), true, 0, 0); ok {
		t.Fatal("inode change must miss dedup")
	}
	if _, ok := tr.CheckReadDedup(p, 8, 42, mtime, int64(len(content)), true, 0, 0); ok {
		t.Fatal("device change must miss dedup")
	}
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime+1, int64(len(content)), true, 0, 0); ok {
		t.Fatal("mtime change must miss dedup")
	}
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content))+1, true, 0, 0); ok {
		t.Fatal("size change must miss dedup")
	}
	if _, ok := tr.CheckReadDedup(p, 7, 0, mtime, int64(len(content)), true, 0, 0); ok {
		t.Fatal("ino == 0 must fail closed")
	}

	// InvalidateHistoryResidency clears residency WITHOUT clearing HasBeenRead or edit permission.
	tr.InvalidateHistoryResidency()
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), true, 0, 0); ok {
		t.Fatal("expected dedup miss after InvalidateHistoryResidency")
	}
	if !tr.StateTracker().HasBeenRead(p) {
		t.Fatal("HasBeenRead must remain true after InvalidateHistoryResidency")
	}
	if err := tr.AssertCanModifyExistingFile(p, &mtime, &content); err != nil {
		t.Fatalf("edit permission must survive InvalidateHistoryResidency, got %v", err)
	}

	// Ranged-only read only matches exact same (offset, limit).
	tr.RecordReadDedup(p, ReadDedupMeta{
		Dev:       7,
		Ino:       42,
		MtimeMs:   mtime,
		SizeBytes: int64(len(content)),
		WasFull:   false,
		Offset:    2,
		Limit:     3,
		StartLine: 2,
		EndLine:   4,
	})
	if hit, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), false, 2, 3); !ok || hit.StartLine != 2 || hit.EndLine != 4 {
		t.Fatalf("expected exact ranged dedup hit, got %+v ok=%v", hit, ok)
	}
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), false, 2, 4); ok {
		t.Fatal("different limit must miss ranged dedup")
	}
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime, int64(len(content)), true, 0, 0); ok {
		t.Fatal("full read must miss when only a range was resident")
	}

	// OnFileModified clears ResidentInHistory while keeping HasBeenRead true.
	tr.OnFileModified(FileModifiedParams{
		AbsolutePath: p,
		NewContent:   content + "line6\n",
		NewMtimeMs:   mtime + 50,
	})
	if _, ok := tr.CheckReadDedup(p, 7, 42, mtime+50, int64(len(content)+6), true, 0, 0); ok {
		t.Fatal("expected dedup miss after OnFileModified")
	}
	if !tr.StateTracker().HasBeenRead(p) {
		t.Fatal("HasBeenRead must remain true after OnFileModified")
	}
}

// µPi: guards race-safety of concurrent CheckReadDedup, RecordReadDedup, and InvalidateHistoryResidency.
func TestReadDedupConcurrentRace(t *testing.T) {
	tr := NewTracker()
	p := filepath.Join(t.TempDir(), "race.go")
	tr.OnFileRead(p, "abc\n", 100, filepath.Dir(p), []byte("abc\n"), true)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 50 {
				tr.RecordReadDedup(p, ReadDedupMeta{
					Dev:       1,
					Ino:       uint64(100 + id),
					MtimeMs:   100,
					SizeBytes: 4,
					WasFull:   true,
					StartLine: 1,
					EndLine:   2,
				})
				_, _ = tr.CheckReadDedup(p, 1, uint64(100+id), 100, 4, true, 0, 0)
				if j%10 == 0 {
					tr.InvalidateHistoryResidency()
				}
				_ = tr.StateTracker().HasBeenRead(p)
			}
		}(i)
	}
	wg.Wait()
}

// µPi: guards Item 7 nested instruction hardening: SetNestedInstructionsDisabled,
// MICROPI_NESTED_INSTRUCTIONS=0, ResetNestedInstructions, 32 KiB UTF-8-safe cap,
// and discovery of newly created subdirectory AGENTS.md files.
func TestNestedInstructionsHardening(t *testing.T) {
	ws := t.TempDir()
	sub := filepath.Join(ws, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(sub, "file.go")
	if err := os.WriteFile(target, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Newly created AGENTS.md after an initial read is discovered (no stale negative cache).
	tr := NewTracker()
	if r := tr.OnFileRead(target, "package sub\n", 100, ws, nil, true); r != "" {
		t.Fatalf("expected empty reminder before AGENTS.md exists, got %q", r)
	}
	agentsPath := filepath.Join(sub, "AGENTS.md")
	if err := os.WriteFile(agentsPath, []byte("sub rule v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := tr.DiscoverNestedInstructions(target, ws); !strings.Contains(r, "sub rule v1") {
		t.Fatalf("expected newly created AGENTS.md to be discovered, got %q", r)
	}
	// Already sent -> empty on repeat.
	if r := tr.DiscoverNestedInstructions(target, ws); r != "" {
		t.Fatalf("expected deduped empty reminder, got %q", r)
	}

	// 2. ResetNestedInstructions clears sent state and reloads updated disk content.
	if err := os.WriteFile(agentsPath, []byte("sub rule v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.ResetNestedInstructions()
	if r := tr.DiscoverNestedInstructions(target, ws); !strings.Contains(r, "sub rule v2") {
		t.Fatalf("expected post-reset reminder with v2 content, got %q", r)
	}

	// 3. SetNestedInstructionsDisabled(true) injects 0 bytes.
	tr.ResetNestedInstructions()
	tr.SetNestedInstructionsDisabled(true)
	if r := tr.DiscoverNestedInstructions(target, ws); r != "" {
		t.Fatalf("expected 0 bytes when disabled, got %q", r)
	}
	tr.SetNestedInstructionsDisabled(false)
	if r := tr.DiscoverNestedInstructions(target, ws); !strings.Contains(r, "sub rule v2") {
		t.Fatalf("expected reminder after re-enabling, got %q", r)
	}

	// 4. WithNestedInstructionsDisabled(true) injects 0 bytes.
	disabledTr := NewTracker(WithNestedInstructionsDisabled(true))
	if r := disabledTr.OnFileRead(target, "package sub\n", 100, ws, nil, true); r != "" {
		t.Fatalf("expected 0 bytes with WithNestedInstructionsDisabled(true), got %q", r)
	}

	// 5. MICROPI_NESTED_INSTRUCTIONS=0 kill-switch injects 0 bytes.
	tr.ResetNestedInstructions()
	t.Setenv("MICROPI_NESTED_INSTRUCTIONS", "0")
	if r := tr.DiscoverNestedInstructions(target, ws); r != "" {
		t.Fatalf("expected 0 bytes with MICROPI_NESTED_INSTRUCTIONS=0, got %q", r)
	}
	t.Setenv("MICROPI_NESTED_INSTRUCTIONS", "")

	// 6. 1 MiB nested AGENTS.md with multi-byte UTF-8 runes is capped to <= 32 KiB (+ notice) and stays valid UTF-8.
	hugeDir := filepath.Join(ws, "huge")
	if err := os.MkdirAll(hugeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 3-byte rune "日" repeated to > 1 MiB with a 1-byte prefix so 32 KiB boundary lands mid-rune.
	hugeContent := "x" + strings.Repeat("日", 350*1024)
	if err := os.WriteFile(filepath.Join(hugeDir, "AGENTS.md"), []byte(hugeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	hugeTarget := filepath.Join(hugeDir, "code.go")
	ni := NewNestedInstructions()
	files := ni.Discover(hugeTarget, ws)
	if len(files) != 1 {
		t.Fatalf("expected 1 instruction file, got %d", len(files))
	}
	got := files[0].Content
	if !strings.HasSuffix(got, nestedInstructionTruncatedNotice) {
		t.Fatalf("expected truncation notice suffix, got tail: %q", got[max(0, len(got)-60):])
	}
	body := strings.TrimSuffix(got, nestedInstructionTruncatedNotice)
	if len(body) > MaxNestedInstructionBytes {
		t.Fatalf("body length %d exceeds 32 KiB cap %d", len(body), MaxNestedInstructionBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatal("truncated nested instruction content split a UTF-8 rune mid-sequence")
	}
}
