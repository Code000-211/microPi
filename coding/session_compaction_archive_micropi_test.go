// SPDX-License-Identifier: MIT

package coding

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/host/inproc"
	"github.com/MichaelKinsy/PiG/internal/codingagent/compaction"
)

// µPi: session-level integration tests for the compaction disk archive
// (<sessionDir>/compaction/<sessionID>/segment_NNN.md + INDEX.md).

// Guards manual compaction writing segment_001.md + INDEX.md, appending a single
// <compaction-archive> hint, and a second compaction writing segment_002.md without
// duplicating the hint or INDEX.md header.
func TestSessionCompactionArchiveManualAndRepeated(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{settings: `{"compaction":{"keepRecentTokens":1}}`},
		fauxReply("first answer", ai.StopReasonStop, 0),
		fauxReply("second answer", ai.StopReasonStop, 0),
		fauxReply("## Progress\nCompleted FirstMilestone.", ai.StopReasonStop, 0),
		fauxReply("third answer", ai.StopReasonStop, 0),
		fauxReply("fourth answer", ai.StopReasonStop, 0),
		fauxReply("## Progress\nCompleted SecondMilestone.\n\n<compaction-archive>\nstale hint\n</compaction-archive>", ai.StopReasonStop, 0),
	)
	promptHarness(t, h, "first question about FirstMilestone")
	promptHarness(t, h, "second question")

	res1, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}
	in := h.session.inner.Load()
	archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
	if archiveDir == "" {
		t.Fatal("expected non-empty archiveDir for persisted session")
	}
	if !strings.Contains(res1.Summary, "<compaction-archive>") || !strings.Contains(res1.Summary, filepath.Join(archiveDir, compaction.ArchiveIndexFile)) {
		t.Fatalf("res1.Summary missing archive hint:\n%s", res1.Summary)
	}
	seg1Bytes, err := os.ReadFile(filepath.Join(archiveDir, "segment_001.md"))
	if err != nil {
		t.Fatalf("read segment_001.md: %v", err)
	}
	if !strings.Contains(string(seg1Bytes), "first question about FirstMilestone") {
		t.Fatalf("segment_001.md missing displaced user message:\n%s", string(seg1Bytes))
	}

	// Second compaction on the same session.
	promptHarness(t, h, "third question about SecondMilestone")
	promptHarness(t, h, "fourth question")

	res2, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if count := strings.Count(res2.Summary, "<compaction-archive>"); count != 1 {
		t.Fatalf("expected exactly 1 <compaction-archive> block in res2.Summary, got %d:\n%s", count, res2.Summary)
	}
	if strings.Contains(res2.Summary, "stale hint") {
		t.Fatalf("stale <compaction-archive> block was not stripped:\n%s", res2.Summary)
	}
	if _, err := os.Stat(filepath.Join(archiveDir, "segment_002.md")); err != nil {
		t.Fatalf("expected segment_002.md: %v", err)
	}
	idxBytes, err := os.ReadFile(filepath.Join(archiveDir, compaction.ArchiveIndexFile))
	if err != nil {
		t.Fatalf("read INDEX.md: %v", err)
	}
	idxText := string(idxBytes)
	if count := strings.Count(idxText, "# Compaction Segment Index"); count != 1 {
		t.Fatalf("INDEX.md header count = %d, want 1", count)
	}
	if !strings.Contains(idxText, "| 001 | segment_001.md |") || !strings.Contains(idxText, "| 002 | segment_002.md |") {
		t.Fatalf("INDEX.md missing both rows:\n%s", idxText)
	}
}

// Guards NoSession (in-memory) mode writing zero archive files and appending no hint.
func TestSessionCompactionArchiveNoSessionWritesNothing(t *testing.T) {
	provider := &scriptedProvider{}
	for range 6 {
		provider.responses = append(provider.responses, fauxReply("in-memory summary", ai.StopReasonStop, 0))
	}
	model := fakeModelWithProvider(provider)
	model.Capabilities.ContextWindow = 200000
	model.Capabilities.MaxOutputTokens = 8192

	services := newTestServicesSmallKeep(t)
	s, err := NewSession(services, SessionOptions{Model: model, NoSession: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Events()
	t.Cleanup(func() { _ = s.Close() })

	if _, err := s.Send(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	_ = drainEvents(t, s)
	if _, err := s.Send(t.Context(), "world"); err != nil {
		t.Fatal(err)
	}
	_ = drainEvents(t, s)

	res, err := s.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("NoSession Compact: %v", err)
	}
	if strings.Contains(res.Summary, "<compaction-archive>") {
		t.Fatalf("NoSession should not append archive hint:\n%s", res.Summary)
	}
	if s.inner.Load().GetSessionDir() != "" {
		t.Fatalf("expected empty sessionDir for NoSession, got %q", s.inner.Load().GetSessionDir())
	}
}

// Guards best-effort degradation when the compaction archive directory cannot be created (read-only).
func TestSessionCompactionArchiveReadOnlyDegradesGracefully(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores chmod 0500 permissions")
	}
	h := newRecoveryHarness(t, harnessOptions{settings: `{"compaction":{"keepRecentTokens":1}}`},
		fauxReply("first answer", ai.StopReasonStop, 0),
		fauxReply("second answer", ai.StopReasonStop, 0),
		fauxReply("## Progress\nDone.", ai.StopReasonStop, 0),
	)
	promptHarness(t, h, "first question")
	promptHarness(t, h, "second question")

	// Pre-create <sessionDir>/compaction as read-only so session JSONL append still succeeds
	// while WriteArchiveSegment fails on MkdirAll(<sessionDir>/compaction/<sessionID>).
	in := h.session.inner.Load()
	compactionRoot := filepath.Join(in.GetSessionDir(), compaction.ArchiveDirName)
	if err := os.MkdirAll(compactionRoot, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(compactionRoot, 0o700) })

	res, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("Compact must succeed even when archive write fails: %v", err)
	}
	if strings.Contains(res.Summary, "<compaction-archive>") {
		t.Fatalf("footer hint must NOT be appended when archive write failed:\n%s", res.Summary)
	}
}

// Guards Pi parity: extension-provided compaction (fromExtension == true) leaves Summary untouched and writes no archive.
func TestSessionCompactionArchiveSkippedForExtensionCompaction(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{settings: `{"compaction":{"keepRecentTokens":1}}`},
		fauxReply("first answer", ai.StopReasonStop, 0),
		fauxReply("second answer", ai.StopReasonStop, 0),
	)
	ext := extension.Extension{
		Path: "custom-compactor",
		Handlers: map[string][]extension.HandlerFn{
			"session_before_compact": {func(args ...any) (any, error) {
				ev := args[0].(extension.SessionBeforeCompactEvent)
				return extension.SessionBeforeCompactResult{
					Compaction: &extension.CompactionResult{
						Summary:          "exact extension summary",
						FirstKeptEntryID: ev.Preparation.FirstKeptEntryID,
						TokensBefore:     ev.Preparation.TokensBefore,
					},
				}, nil
			}},
		},
	}
	h.session.ReplaceRunner(inproc.NewRunner([]extension.Extension{ext}, h.session.CWD()))

	promptHarness(t, h, "first question")
	promptHarness(t, h, "second question")

	res, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("extension Compact: %v", err)
	}
	if res.Summary != "exact extension summary" {
		t.Fatalf("extension summary mutated: got %q, want %q", res.Summary, "exact extension summary")
	}
	in := h.session.inner.Load()
	archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
	if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("extension compaction must not write archive dir, stat err = %v", err)
	}
}

// Guards CompactionAhead: zero files written on Update()/Cancel(), and on Take() archives
// the exact ahead displaced messages (excluding newer turns added after Update).
func TestSessionCompactionArchiveCompactionAhead(t *testing.T) {
	t.Run("writes exact ahead displaced messages on Take", func(t *testing.T) {
		a := newAheadHarness(t, "")
		a.check(a.turn("turn-one-marker "+aheadLong, 50_000))
		a.check(a.turn("turn-two-marker "+aheadLong, 90_000))
		if !a.s.compactionAhead.Pending() {
			t.Fatal("expected compaction ahead to start at 90k")
		}
		a.wait()

		in := a.s.inner.Load()
		archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
		if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
			t.Fatalf("archive dir must not exist before Take/commit, stat err = %v", err)
		}

		// Turn 3 crosses threshold and takes the ahead summary.
		a.check(a.turn("turn-three-after-ahead", 99_500))

		segBytes, err := os.ReadFile(filepath.Join(archiveDir, "segment_001.md"))
		if err != nil {
			t.Fatalf("expected segment_001.md after ahead Take: %v", err)
		}
		segText := string(segBytes)
		if !strings.Contains(segText, "turn-one-marker") {
			t.Fatalf("segment_001.md missing displaced turn-one-marker")
		}
		if strings.Contains(segText, "turn-three-after-ahead") {
			t.Fatalf("segment_001.md must NOT contain turn-three-after-ahead (kept by ahead cut point)")
		}
		entries := a.compactions()
		if len(entries) != 1 || !strings.Contains(entries[0].Summary, "<compaction-archive>") {
			t.Fatalf("ahead compaction entry missing archive hint: %+v", entries)
		}
	})

	t.Run("cancelled CompactionAhead writes zero files", func(t *testing.T) {
		a := newAheadHarness(t, "")
		a.check(a.turn("turn-one "+aheadLong, 50_000))
		a.check(a.turn("turn-two "+aheadLong, 90_000))
		a.wait()
		a.s.compactionAhead.Cancel()

		in := a.s.inner.Load()
		archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
		if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
			t.Fatalf("cancelled CompactionAhead must not create archive dir, stat err = %v", err)
		}
	})
}

// Guards CompactOnCachedPrefix path writing the archive and appending the hint.
func TestSessionCompactionArchiveCachedPrefix(t *testing.T) {
	if !compaction.CachedPrefixEnabled() {
		t.Fatal("expected CachedPrefixEnabled by default")
	}
	h := newRecoveryHarness(t, harnessOptions{settings: `{"compaction":{"keepRecentTokens":1}}`},
		fauxReply("first answer", ai.StopReasonStop, 0),
		fauxReply("second answer", ai.StopReasonStop, 0),
		fauxReply("## Progress\nCachedPrefixSummaryMarker.", ai.StopReasonStop, 0),
	)
	promptHarness(t, h, "cached-prefix-displaced-prompt")
	promptHarness(t, h, "second prompt")

	res, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("Compact on cached prefix: %v", err)
	}
	if !strings.Contains(res.Summary, "CachedPrefixSummaryMarker.") || !strings.Contains(res.Summary, "<compaction-archive>") {
		t.Fatalf("unexpected cached-prefix summary:\n%s", res.Summary)
	}
	in := h.session.inner.Load()
	archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
	segBytes, err := os.ReadFile(filepath.Join(archiveDir, "segment_001.md"))
	if err != nil {
		t.Fatalf("read segment_001.md: %v", err)
	}
	if !strings.Contains(string(segBytes), "cached-prefix-displaced-prompt") {
		t.Fatal("segment_001.md missing displaced prompt from cached-prefix compaction")
	}
}

// Guards SetDiskArchive(false) disabling both disk writes and summary footer hints.
func TestSessionCompactionArchiveDisabledFlag(t *testing.T) {
	t.Cleanup(compaction.SetDiskArchive(false))

	h := newRecoveryHarness(t, harnessOptions{settings: `{"compaction":{"keepRecentTokens":1}}`},
		fauxReply("first answer", ai.StopReasonStop, 0),
		fauxReply("second answer", ai.StopReasonStop, 0),
		fauxReply("## Progress\nSummary without archive.", ai.StopReasonStop, 0),
	)
	promptHarness(t, h, "first question")
	promptHarness(t, h, "second question")

	res, err := h.session.Compact(t.Context(), "")
	if err != nil {
		t.Fatalf("Compact with disk archive disabled: %v", err)
	}
	if strings.Contains(res.Summary, "<compaction-archive>") {
		t.Fatalf("archive hint appended despite SetDiskArchive(false):\n%s", res.Summary)
	}
	in := h.session.inner.Load()
	archiveDir := compaction.ArchiveDir(in.GetSessionDir(), in.ID())
	if _, err := os.Stat(archiveDir); !os.IsNotExist(err) {
		t.Fatalf("archive dir created despite SetDiskArchive(false), stat err = %v", err)
	}
}
