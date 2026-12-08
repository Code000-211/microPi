// SPDX-License-Identifier: MIT

package compaction

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
)

// µPi: tests for pre-compaction disk archive (segment_NNN.md + INDEX.md),
// CompactionAhead.TakeWithMessages, empirical write benchmarks, and compaction-amnesia recovery.

func makeUserMsg(text string) agent.AgentMessage {
	return agent.AgentMessage{User: &agent.UserMessage{
		Role:    agent.RoleUser,
		Content: ai.UserText(text),
	}}
}

func makeAssistantMsg(text, thinking string, calls ...ai.ToolCall) agent.AgentMessage {
	var blocks []ai.AssistantContentBlock
	if thinking != "" {
		blocks = append(blocks, ai.ThinkingContent{Thinking: thinking})
	}
	if text != "" {
		blocks = append(blocks, ai.TextContent{Text: text})
	}
	for _, c := range calls {
		blocks = append(blocks, c)
	}
	return agent.AgentMessage{Assistant: &agent.AssistantMessage{
		Role:    agent.RoleAssistant,
		Content: blocks,
	}}
}

func makeToolResultMsg(toolName, text string, isError bool, extra ...ai.ToolResultMessageContent) agent.AgentMessage {
	blocks := []ai.ToolResultMessageContent{ai.TextContent{Text: text}}
	blocks = append(blocks, extra...)
	return agent.AgentMessage{ToolResult: &agent.ToolResultMessage{
		Role:       agent.RoleToolResult,
		ToolCallID: "call_" + toolName,
		ToolName:   toolName,
		Content:    blocks,
		IsError:    isError,
	}}
}

// Guards ArchiveDir path traversal validation and per-session scoping.
func TestArchiveDirValidation(t *testing.T) {
	if got := ArchiveDir("/tmp/sessions", "abc-123"); got != filepath.Join("/tmp/sessions", ArchiveDirName, "abc-123") {
		t.Fatalf("ArchiveDir valid = %q", got)
	}
	badCases := [][2]string{
		{"", "abc"},
		{"/tmp/sessions", ""},
		{"/tmp/sessions", "."},
		{"/tmp/sessions", ".."},
		{"/tmp/sessions", "a/b"},
		{"/tmp/sessions", `a\b`},
		{"/tmp/sessions", "../escape"},
		{"/tmp/sessions", "foo..bar"},
		{"/tmp/sessions", "sess\x00evil"},
		{"/tmp/sessions", "\x00"},
	}
	for _, tc := range badCases {
		if got := ArchiveDir(tc[0], tc[1]); got != "" {
			t.Fatalf("ArchiveDir(%q, %q) = %q, want empty", tc[0], tc[1], got)
		}
	}
}

// Guards ParseSegmentIndex on valid and invalid filenames.
func TestParseSegmentIndex(t *testing.T) {
	if idx, ok := ParseSegmentIndex("segment_001.md"); !ok || idx != 1 {
		t.Fatalf("segment_001.md -> (%d, %v)", idx, ok)
	}
	if idx, ok := ParseSegmentIndex("segment_042.md"); !ok || idx != 42 {
		t.Fatalf("segment_042.md -> (%d, %v)", idx, ok)
	}
	for _, bad := range []string{"INDEX.md", "segment_.md", "segment_abc.md", "segment_-1.md", "other_001.md"} {
		if idx, ok := ParseSegmentIndex(bad); ok {
			t.Fatalf("ParseSegmentIndex(%q) = (%d, true), want false", bad, idx)
		}
	}
}

// Guards ExtractKeywords section scoping, stopword filtering, deduplication, 8-cap, and full-summary fallback.
func TestExtractKeywords(t *testing.T) {
	t.Run("scoped to Progress and Critical Context", func(t *testing.T) {
		summary := `## Goal
Refactor IgnoredGoalSymbol in legacy_module.

## Progress
### Done
- Updated CompactionAhead and disk_archive_writer.
- Fixed CompactionAhead race condition.

## Critical Context
- Preserved RenderSegmentMarkdown and segment_index_parser.
- Watch out for TokenBudgetCalculator, StreamHandler, SessionManager, FileTracker, ExtraOne, ExtraTwo, ExtraThree.
`
		got := ExtractKeywords(summary)
		if slices.Contains(got, "IgnoredGoalSymbol") || slices.Contains(got, "legacy_module") {
			t.Fatalf("leaked keyword outside Progress/Critical Context: %v", got)
		}
		if !slices.Contains(got, "CompactionAhead") || !slices.Contains(got, "disk_archive_writer") {
			t.Fatalf("missing expected scoped keywords: %v", got)
		}
		if len(got) != 8 {
			t.Fatalf("len(keywords) = %d, want cap 8: %v", len(got), got)
		}
		// Verify no duplicates.
		seen := map[string]bool{}
		for _, k := range got {
			if seen[k] {
				t.Fatalf("duplicate keyword %q in %v", k, got)
			}
			seen[k] = true
		}
	})

	t.Run("fallback to full summary when headers absent", func(t *testing.T) {
		summary := "Summary of current work: fixed ArchiveWriter and session_persister after problem solving."
		got := ExtractKeywords(summary)
		want := []string{"ArchiveWriter", "session_persister"}
		if !slices.Equal(got, want) {
			t.Fatalf("ExtractKeywords fallback = %v, want %v", got, want)
		}
	})

	t.Run("filters Grok and µPi stopwords", func(t *testing.T) {
		summary := "## Progress\nSection Summary Current Work Errors Analysis Goal Constraints Preferences Progress Done Blocked Decisions Steps Critical Context None Files Read Modified."
		got := ExtractKeywords(summary)
		if len(got) != 0 {
			t.Fatalf("expected all stopwords filtered, got %v", got)
		}
	})
}

// Guards StripArchiveHint idempotence, deduplication, and preservation of inline/unclosed prose mentions.
func TestStripArchiveHint(t *testing.T) {
	dir := "/tmp/sessions/compaction/sess-1"
	base := "## Goal\nFix parser.\n\n## Progress\nDone."
	withOne := base + FormatArchiveHint(dir)
	if got := StripArchiveHint(withOne); got != base {
		t.Fatalf("StripArchiveHint(withOne) = %q, want %q", got, base)
	}
	withTwo := withOne + FormatArchiveHint(dir)
	if got := StripArchiveHint(withTwo); got != base {
		t.Fatalf("StripArchiveHint(withTwo) = %q, want %q", got, base)
	}
	if got := StripArchiveHint(base); got != base {
		t.Fatalf("StripArchiveHint(base) = %q, want %q", got, base)
	}

	t.Run("preserves inline prose mention before real footer", func(t *testing.T) {
		prose := "## Goal\nImplement <compaction-archive> hint formatting.\n\n## Progress\nAll tests pass."
		withFooter := prose + FormatArchiveHint(dir)
		if got := StripArchiveHint(withFooter); got != prose {
			t.Fatalf("StripArchiveHint(prose+footer) = %q, want %q", got, prose)
		}
	})

	t.Run("preserves unclosed line-start open tag before real footer", func(t *testing.T) {
		prose := "## Goal\n<compaction-archive>\nDocument tag format.\n\n## Progress\nAll tests pass."
		withFooter := prose + FormatArchiveHint(dir)
		if got := StripArchiveHint(withFooter); got != prose {
			t.Fatalf("StripArchiveHint(unclosed+footer) = %q, want %q", got, prose)
		}
	})

	t.Run("repeated strip and format cycles are idempotent", func(t *testing.T) {
		prose := "## Goal\nImplement <compaction-archive> hint formatting.\n\n## Progress\nAll tests pass."
		cur := prose
		for range 10 {
			cur = StripArchiveHint(cur) + FormatArchiveHint(dir)
			if got := StripArchiveHint(cur); got != prose {
				t.Fatalf("cycle StripArchiveHint = %q, want %q", got, prose)
			}
			if closeCount := strings.Count(cur, archiveHintCloseTag); closeCount != 1 {
				t.Fatalf("cycle close tag count = %d, want 1", closeCount)
			}
		}
	})
}

// Guards RenderSegmentMarkdown: verbatim >2000-char tool output, image placeholder (no base64),
// thinking omission, Bash/Custom rendering, and turn statistics.
func TestRenderSegmentMarkdownContentAndStats(t *testing.T) {
	longMarker := "UNIQUE_ERROR_MARKER_LINE_AT_OFFSET_3500"
	longToolOutput := strings.Repeat("a", 3500) + "\n" + longMarker + "\n" + strings.Repeat("b", 500)
	fakeBase64 := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=", 40)

	messages := []agent.AgentMessage{
		{User: &agent.UserMessage{
			Role: agent.RoleUser,
			Content: ai.UserContentBlocks{
				ai.TextContent{Text: "Please inspect screenshot and fix parser."},
				ai.ImageContent{Data: fakeBase64, MimeType: "image/png"},
			},
		}},
		makeAssistantMsg(
			"Inspecting files.",
			"SECRET_THINKING_MUST_NOT_APPEAR",
			ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": "pkg/parser.go"}},
			ai.ToolCall{ID: "c2", Name: "read", Arguments: map[string]any{"file_path": "pkg/lexer.go"}},
			ai.ToolCall{ID: "c3", Name: "edit", Arguments: map[string]any{"target_file": "pkg/parser.go"}},
		),
		makeToolResultMsg("bash", longToolOutput, true, ai.ImageContent{Data: fakeBase64, MimeType: "image/jpeg"}),
		{Custom: map[string]any{
			"role":     agent.RoleBashExecution,
			"command":  "go test ./pkg",
			"output":   "FAIL pkg/parser_test.go",
			"exitCode": float64(1),
		}},
		{Custom: map[string]any{
			"role":       agent.RoleCustom,
			"customType": "check-report",
			"content":    "background check failed",
		}},
	}

	ts := time.Date(2026, 12, 8, 13, 50, 0, 0, time.UTC)
	md, truncated := RenderSegmentMarkdown(messages, "## Progress\nFixed ParserEngine.", 1, ts)
	if truncated {
		t.Fatal("expected truncated=false for small segment")
	}

	checks := []string{
		"# HISTORICAL -- DO NOT EDIT",
		"- Index: 001",
		"- Message count: 5",
		"- Timestamp: 2026-12-08T13:50:00Z",
		"User=1, Assistant=1, ToolResult=1, Bash=1, Custom=1",
		"- Tools used: read (2), edit (1)",
		"- Unique target files (2): pkg/lexer.go, pkg/parser.go",
		"- Tool errors: 1",
		"[image: image/png]",
		"[image: image/jpeg]",
		longMarker,
		"### Message 3 (ToolResult: bash) [error]",
		"### Message 4 (Bash)",
		"Ran `go test ./pkg`",
		"### Message 5 (Custom: check-report)",
		"background check failed",
	}
	for _, want := range checks {
		if !strings.Contains(md, want) {
			t.Errorf("rendered markdown missing %q", want)
		}
	}
	if strings.Contains(md, fakeBase64) {
		t.Fatal("base64 image payload leaked into rendered markdown")
	}
	if strings.Contains(md, "SECRET_THINKING_MUST_NOT_APPEAR") {
		t.Fatal("thinking block leaked into rendered markdown")
	}
}

// Guards the strict 5 MiB whole-message cap, truncation notice accuracy, and giant-message / giant-summary edge cases.
func TestRenderSegmentMarkdownCapAndEdgeCases(t *testing.T) {
	ts := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)

	t.Run("whole-message cap at 5 MiB", func(t *testing.T) {
		chunk := strings.Repeat("x", 1024*1024) // 1 MiB per message
		var msgs []agent.AgentMessage
		for i := range 8 {
			msgs = append(msgs, makeToolResultMsg("bash", fmt.Sprintf("MSG_%d_", i)+chunk, false))
		}
		md, truncated := RenderSegmentMarkdown(msgs, "## Progress\nLarge test.", 1, ts)
		if !truncated {
			t.Fatal("expected truncated=true for 8 MiB input")
		}
		if len(md) > SegmentMaxBytes {
			t.Fatalf("len(md) = %d exceeds SegmentMaxBytes (%d)", len(md), SegmentMaxBytes)
		}
		if !strings.Contains(md, "[... TRUNCATED at 5242880 bytes, ") || !strings.Contains(md, "messages omitted ...]") {
			t.Fatalf("missing truncation notice in tail: %q", md[max(0, len(md)-120):])
		}
		// Whole-message boundary: MSG_0 is intact, MSG_7 is omitted.
		if !strings.Contains(md, "MSG_0_") {
			t.Fatal("expected first message to be included")
		}
		if strings.Contains(md, "MSG_7_") {
			t.Fatal("expected last message to be omitted")
		}
	})

	t.Run("single giant message exceeds 5 MiB", func(t *testing.T) {
		giant := makeToolResultMsg("bash", strings.Repeat("Z", SegmentMaxBytes+1024), false)
		md, truncated := RenderSegmentMarkdown([]agent.AgentMessage{giant}, "Short summary.", 1, ts)
		if !truncated {
			t.Fatal("expected truncated=true for single >5 MiB message")
		}
		if len(md) > SegmentMaxBytes {
			t.Fatalf("len(md) = %d exceeds SegmentMaxBytes (%d)", len(md), SegmentMaxBytes)
		}
		if !strings.Contains(md, "[... TRUNCATED at 5242880 bytes, 1 messages omitted ...]") {
			t.Fatalf("unexpected truncation notice: %q", md[max(0, len(md)-120):])
		}
	})

	t.Run("giant summary exceeds 5 MiB", func(t *testing.T) {
		giantSummary := strings.Repeat("S", SegmentMaxBytes+4096)
		md, truncated := RenderSegmentMarkdown([]agent.AgentMessage{makeUserMsg("hi")}, giantSummary, 1, ts)
		if !truncated {
			t.Fatal("expected truncated=true for giant summary")
		}
		if len(md) > SegmentMaxBytes {
			t.Fatalf("len(md) = %d exceeds SegmentMaxBytes (%d)", len(md), SegmentMaxBytes)
		}
	})
}

// Guards monotonic segment numbering, single INDEX.md header across multiple compactions, and read-only dir error handling.
func TestWriteArchiveSegmentMultiAndReadOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "compaction", "sess-multi")
	ts1 := time.Date(2026, 12, 8, 14, 1, 0, 0, time.UTC)
	ts2 := time.Date(2026, 12, 8, 14, 2, 0, 0, time.UTC)

	res1, err := WriteArchiveSegment(dir, []agent.AgentMessage{makeUserMsg("first")}, "## Progress\nImplemented FirstSymbol.", ts1)
	if err != nil {
		t.Fatalf("first WriteArchiveSegment: %v", err)
	}
	if res1.Index != 1 || filepath.Base(res1.SegmentPath) != "segment_001.md" {
		t.Fatalf("res1 = %+v", res1)
	}

	res2, err := WriteArchiveSegment(dir, []agent.AgentMessage{makeUserMsg("second"), makeAssistantMsg("ok", "")}, "## Progress\nImplemented SecondSymbol.", ts2)
	if err != nil {
		t.Fatalf("second WriteArchiveSegment: %v", err)
	}
	if res2.Index != 2 || filepath.Base(res2.SegmentPath) != "segment_002.md" {
		t.Fatalf("res2 = %+v", res2)
	}

	idxBytes, err := os.ReadFile(res2.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	idxText := string(idxBytes)
	if count := strings.Count(idxText, "# Compaction Segment Index"); count != 1 {
		t.Fatalf("INDEX.md header count = %d, want 1:\n%s", count, idxText)
	}
	if !strings.Contains(idxText, "| 001 | segment_001.md |") || !strings.Contains(idxText, "| 002 | segment_002.md |") {
		t.Fatalf("INDEX.md missing expected rows:\n%s", idxText)
	}
	if !strings.Contains(idxText, `"FirstSymbol"`) || !strings.Contains(idxText, `"SecondSymbol"`) {
		t.Fatalf("INDEX.md missing keywords:\n%s", idxText)
	}

	// Read-only parent directory must return an error cleanly.
	roParent := filepath.Join(t.TempDir(), "readonly")
	if err := os.MkdirAll(roParent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roParent, 0o700) })
	if os.Geteuid() != 0 {
		if _, err := WriteArchiveSegment(filepath.Join(roParent, "child"), []agent.AgentMessage{makeUserMsg("x")}, "sum", ts1); err == nil {
			t.Fatal("expected error writing into read-only directory")
		}
	}
}

// Guards CompactionAhead.TakeWithMessages returning the exact ahead displaced slice
// and creating zero files on Update/Cancel.
func TestCompactionAheadTakeWithMessages(t *testing.T) {
	sessionDir := t.TempDir()
	sess := codingagent.NewSession("ahead-test", sessionDir)
	var ts int64 = 1_000
	appendTurn := func(userText, asstText string) {
		ts += 10
		if _, err := sess.AppendMessage(agent.AgentMessage{User: &agent.UserMessage{Role: agent.RoleUser, Content: ai.UserText(userText), Timestamp: ts}}); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.AppendMessage(agent.AgentMessage{Assistant: &agent.AssistantMessage{Role: agent.RoleAssistant, Content: []ai.AssistantContentBlock{ai.TextContent{Text: asstText}}, StopReason: ai.StopReasonStop, Timestamp: ts + 1}}); err != nil {
			t.Fatal(err)
		}
	}
	long := strings.Repeat("a", 20_000)
	appendTurn("turn-1-displaced "+long, "reply-1 "+long)
	appendTurn("turn-2-displaced "+long, "reply-2 "+long)
	appendTurn("turn-3-kept "+long, "reply-3 "+long)

	settings := CompactionSettings{Enabled: true, ReserveTokens: 1000, KeepRecentTokens: 10_000}
	var ahead CompactionAhead
	started := ahead.Update(AheadUpdate{
		ContextTokens: 90_000,
		ContextWindow: 100_000,
		Session:       sess,
		Branch:        func() []codingagent.SessionEntry { return sess.GetBranch() },
		Settings:      settings,
		Summarize: func(prep CompactionPreparation) func(context.Context) (CompactionResult, error) {
			return func(context.Context) (CompactionResult, error) {
				return CompactionResult{
					Summary:          "ahead summary",
					FirstKeptEntryID: prep.FirstKeptEntryID,
					TokensBefore:     prep.TokensBefore,
				}, nil
			}
		},
	})
	if !started {
		t.Fatal("expected CompactionAhead.Update to start")
	}
	ahead.Wait(t.Context())

	// No archive files may exist before Take/commit.
	if _, err := os.Stat(ArchiveDir(sessionDir, sess.ID())); !os.IsNotExist(err) {
		t.Fatalf("CompactionAhead.Update must not create archive dir, stat err = %v", err)
	}

	// Append a newer turn after Update started.
	appendTurn("turn-4-after-update", "reply-4-after-update")

	res, displaced := ahead.TakeWithMessages(t.Context(), sess, sess.GetBranch(), settings)
	if res == nil || res.Summary != "ahead summary" {
		t.Fatalf("TakeWithMessages res = %+v", res)
	}
	if len(displaced) == 0 {
		t.Fatal("expected non-empty displaced slice from TakeWithMessages")
	}
	md, _ := RenderSegmentMarkdown(displaced, res.Summary, 1, time.Now().UTC())
	if !strings.Contains(md, "turn-1-displaced") {
		t.Fatal("displaced slice missing turn-1-displaced")
	}
	if strings.Contains(md, "turn-4-after-update") {
		t.Fatal("displaced slice must NOT include turn-4-after-update (added after ahead prep)")
	}
}

func buildSyntheticMessages(targetBytes int) []agent.AgentMessage {
	payload := strings.Repeat("log line: processing module internal/codingagent/compaction/disk_archive.go ok\n", 32) // ~2.5 KiB
	var msgs []agent.AgentMessage
	size := 0
	for i := 0; size < targetBytes; i++ {
		msgs = append(msgs,
			makeUserMsg(fmt.Sprintf("Turn %d: check build output and update parser.", i)),
			makeAssistantMsg(fmt.Sprintf("Running check %d.", i), "", ai.ToolCall{
				ID:        fmt.Sprintf("call_%d", i),
				Name:      "bash",
				Arguments: map[string]any{"command": "go test ./...", "path": fmt.Sprintf("pkg/file_%d.go", i%12)},
			}),
			makeToolResultMsg("bash", fmt.Sprintf("turn=%d\n%s", i, payload), i%7 == 0),
		)
		size += len(payload) + 180
	}
	return msgs
}

// Empirical write latency & allocation benchmark across realistic compaction sizes and the 5 MiB cap.
func BenchmarkWriteArchiveSegment(b *testing.B) {
	cases := []struct {
		name        string
		targetBytes int
	}{
		{"Small_25KiB", 25 * 1024},
		{"Medium_250KiB", 250 * 1024},
		{"Large_2MiB", 2 * 1024 * 1024},
		{"Capped_10MiB_to_5MiB", 10 * 1024 * 1024},
	}
	summary := "## Progress\n### Done\n- Updated CompactionAhead and WriteArchiveSegment.\n\n## Critical Context\n- Verified RenderSegmentMarkdown."
	ts := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)

	for _, tc := range cases {
		msgs := buildSyntheticMessages(tc.targetBytes)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				dir := b.TempDir()
				res, err := WriteArchiveSegment(dir, msgs, summary, ts)
				if err != nil {
					b.Fatal(err)
				}
				if res.Bytes > SegmentMaxBytes {
					b.Fatalf("wrote %d > %d", res.Bytes, SegmentMaxBytes)
				}
			}
		})
	}
}

// µPi: Compaction-amnesia recovery & token-savings evaluation test.
// Constructs a realistic 80-turn coding session with a 150-line compiler/test failure in Turn 15,
// compacts at Turn 65, and measures disk footprint ratio, exact error recovery, and token savings.
func TestCompactionAmnesiaRecoveryEval(t *testing.T) {
	const needle = "pkg/engine/reconciler.go:412:19: cannot use cfg.RetryBackoff (variable of type time.Duration) as int64 value in struct literal"

	// Build a 150-line compiler/test failure output where the exact error line sits past char 2500
	// so SerializeConversation's 2000-char truncation drops it.
	var failOut strings.Builder
	for line := 1; line <= 150; line++ {
		if line == 112 {
			failOut.WriteString(needle + "\n")
			continue
		}
		fmt.Fprintf(&failOut, "=== RUN   TestReconcilerScenario_%03d — checking state transition invariant and backoff window [ok 0.002s]\n", line)
	}
	failureOutput := failOut.String()

	// Construct 80 turns; Turn 15 contains the 150-line failure.
	var allTurns [][]agent.AgentMessage
	for turn := 1; turn <= 80; turn++ {
		if turn == 15 {
			allTurns = append(allTurns, []agent.AgentMessage{
				makeUserMsg("Run the reconciler test suite and inspect any compiler errors."),
				makeAssistantMsg("Running go test ./pkg/engine/...", "", ai.ToolCall{
					ID:        "turn15_bash",
					Name:      "bash",
					Arguments: map[string]any{"command": "go test -v ./pkg/engine/...", "path": "pkg/engine/reconciler.go"},
				}),
				makeToolResultMsg("bash", failureOutput, true),
			})
			continue
		}
		allTurns = append(allTurns, []agent.AgentMessage{
			makeUserMsg(fmt.Sprintf("Turn %d: continue refactoring reconciler pipeline stage %d.", turn, turn)),
			makeAssistantMsg(fmt.Sprintf("Checked stage %d.", turn), "", ai.ToolCall{
				ID:        fmt.Sprintf("turn%d_read", turn),
				Name:      "read",
				Arguments: map[string]any{"path": fmt.Sprintf("pkg/engine/stage_%02d.go", turn%10)},
			}),
			makeToolResultMsg("read", fmt.Sprintf("package engine\n// stage %d implementation\nfunc stage%d() error { return nil }\n", turn, turn), false),
		})
	}

	// Compact at Turn 65: Turns 1..65 are displaced.
	var displaced []agent.AgentMessage
	for i := range 65 {
		displaced = append(displaced, allTurns[i]...)
	}

	// Compute raw JSONL footprint of displaced messages.
	var rawJSONLBytes int
	for _, m := range displaced {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		rawJSONLBytes += len(b) + 1
	}

	// Verify SerializeConversation (used as summarizer input) truncates away the exact error line.
	serialized := SerializeConversation(convertToLlm(displaced))
	if strings.Contains(serialized, needle) {
		t.Fatal("expected SerializeConversation 2000-char truncation to drop the exact Turn 15 error line")
	}

	// Realistic concise summary after Turn 65 compaction (lacks exact Turn 15 compiler line).
	conciseSummary := `## Goal
Refactor pkg/engine reconciler pipeline and fix failing unit tests.

## Progress
### Done
- Updated ReconcilerPipeline stages 1-65.
- Investigated earlier compiler failure in pkg/engine/reconciler.go.

## Critical Context
- ReconcilerPipeline config struct still had a RetryBackoff type mismatch in reconciler_test.
`
	if strings.Contains(conciseSummary, needle) {
		t.Fatal("concise summary should not contain the verbatim Turn 15 compiler error line")
	}

	archiveDir := ArchiveDir(t.TempDir(), "eval-session-80turns")
	res, err := WriteArchiveSegment(archiveDir, displaced, conciseSummary, time.Date(2026, 12, 8, 14, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("WriteArchiveSegment: %v", err)
	}

	segBytes, err := os.ReadFile(res.SegmentPath)
	if err != nil {
		t.Fatal(err)
	}
	idxBytes, err := os.ReadFile(res.IndexPath)
	if err != nil {
		t.Fatal(err)
	}

	// (a) Discoverable via INDEX.md keywords.
	idxText := string(idxBytes)
	if !strings.Contains(idxText, "ReconcilerPipeline") || !strings.Contains(idxText, "segment_001.md") {
		t.Fatalf("INDEX.md not discoverable via keywords:\n%s", idxText)
	}

	// (b) 100% present and greppable in segment_001.md.
	segLines := strings.Split(string(segBytes), "\n")
	matchLine := -1
	for i, l := range segLines {
		if strings.Contains(l, needle) {
			matchLine = i
			break
		}
	}
	if matchLine < 0 {
		t.Fatal("exact Turn 15 error line missing from segment_001.md")
	}

	// (c) Measure recovery tokens (INDEX.md + 30-line context slice around match) vs re-run tokens (full failureOutput).
	startLine := max(0, matchLine-15)
	endLine := min(len(segLines), matchLine+15)
	recoverySlice := strings.Join(segLines[startLine:endLine], "\n")
	recoveryBytes := len(idxBytes) + len(recoverySlice)
	recoveryTokens := (recoveryBytes + 3) / 4
	rerunTokens := (len(failureOutput) + 3) / 4

	// (d) Measure footer hint overhead.
	hint := FormatArchiveHint(archiveDir)
	hintTokens := (len(hint) + 3) / 4
	hintPct128k := float64(hintTokens) / 128000.0 * 100.0

	archiveTotalBytes := len(segBytes) + len(idxBytes)
	footprintRatio := float64(archiveTotalBytes) / float64(rawJSONLBytes)

	t.Logf("Compaction-Amnesia Eval (80-turn session, compact @ Turn 65):")
	t.Logf("  Displaced messages: %d", len(displaced))
	t.Logf("  Raw JSONL bytes:    %d", rawJSONLBytes)
	t.Logf("  Archive bytes:      %d (segment=%d, index=%d, ratio=%.2fx vs JSONL)", archiveTotalBytes, len(segBytes), len(idxBytes), footprintRatio)
	t.Logf("  Turn 15 error line: absent from summary=true, dropped by SerializeConversation=true, found in segment_001.md line=%d", matchLine+1)
	t.Logf("  Recovery tokens:    ~%d tokens (INDEX.md + 30-line slice) vs re-run output ~%d tokens (%.1f%% reduction)",
		recoveryTokens, rerunTokens, (1.0-float64(recoveryTokens)/float64(rerunTokens))*100.0)
	t.Logf("  Footer hint cost:   %d bytes (~%d tokens, %.4f%% of 128k context)", len(hint), hintTokens, hintPct128k)
}
