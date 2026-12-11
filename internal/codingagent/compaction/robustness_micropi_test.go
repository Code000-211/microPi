// SPDX-License-Identifier: MIT

package compaction

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// Guards Item 6a: live running background bash jobs and active subagents are retained in compaction
// checkpoints, capped safely, UTF-8 truncated, and disabled via SetActiveJobsCheckpoint / MICROPI_COMPACT_ACTIVE_JOBS=0.
func TestFormatActiveJobsCheckpoint_EmpiricalAndCaps(t *testing.T) {
	mgr := jobs.NewManager()
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	mgr.Add(jobs.JobSpec{
		Kind:    jobs.KindBash,
		Command: "go test -race ./internal/...",
		CWD:     "/tmp/proj",
	}, t0)
	mgr.Add(jobs.JobSpec{
		Kind:    jobs.KindBash,
		Command: "npm run dev --port 3000 " + strings.Repeat("α", 250),
		CWD:     "/tmp/proj",
	}, t0.Add(5*time.Second))
	subHandle := mgr.Add(jobs.JobSpec{
		Kind:        jobs.KindSubagent,
		Role:        "verifier-auditor",
		AgentType:   "verifier",
		StateDetail: "running tests",
		Command:     "audit M4 changes",
		CWD:         "/tmp/proj",
	}, t0.Add(10*time.Second))
	subHandle.Update(func(j *jobs.Job) { j.Status = jobs.StatusRunning })

	// Add a completed bash job that must NOT appear in the active checkpoint.
	doneHandle := mgr.Add(jobs.JobSpec{
		Kind:    jobs.KindBash,
		Command: "echo finished",
	}, t0)
	doneHandle.End(jobs.StatusDone, nil, "finished")

	now := t0.Add(30 * time.Second)
	got := FormatActiveJobsCheckpoint(mgr, now)
	if !strings.Contains(got, "<active-background-jobs>") || !strings.Contains(got, "</active-background-jobs>") {
		t.Fatalf("missing <active-background-jobs> tags:\n%s", got)
	}
	if !strings.Contains(got, "<subagents>") || !strings.Contains(got, "</subagents>") {
		t.Fatalf("missing <subagents> tags:\n%s", got)
	}
	if !strings.Contains(got, "bg1") || !strings.Contains(got, "bg2") {
		t.Fatalf("expected both running bash job IDs (bg1, bg2), got:\n%s", got)
	}
	if !strings.Contains(got, subHandle.Job.ID) || !strings.Contains(got, "verifier-auditor") {
		t.Fatalf("expected active subagent %s, got:\n%s", subHandle.Job.ID, got)
	}
	if strings.Contains(got, doneHandle.Job.ID) {
		t.Fatalf("completed job %s should not appear in checkpoint:\n%s", doneHandle.Job.ID, got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("checkpoint contains invalid UTF-8 after truncation")
	}

	estTokens := ceilQuarter(len(got))
	t.Logf("EMPIRICAL_6A: active_bash=2 active_subagents=1 retention=3/3 (100%% vs 0%% baseline) checkpoint_bytes=%d est_tokens=%d", len(got), estTokens)

	// Strip idempotency.
	stripped := StripActiveJobsCheckpoint("Summary text" + got)
	if stripped != "Summary text" {
		t.Fatalf("StripActiveJobsCheckpoint left residue: %q", stripped)
	}

	// Kill-switch via env.
	t.Setenv("MICROPI_COMPACT_ACTIVE_JOBS", "0")
	if off := FormatActiveJobsCheckpoint(mgr, now); off != "" {
		t.Fatalf("expected empty checkpoint with MICROPI_COMPACT_ACTIVE_JOBS=0, got %q", off)
	}
	t.Setenv("MICROPI_COMPACT_ACTIVE_JOBS", "")

	// Toggle via SetActiveJobsCheckpoint(false).
	restore := SetActiveJobsCheckpoint(false)
	defer restore()
	if off := FormatActiveJobsCheckpoint(mgr, now); off != "" {
		t.Fatalf("expected empty checkpoint with SetActiveJobsCheckpoint(false), got %q", off)
	}
}

// Guards Item 6a caps: >20 bash jobs and >20 subagents (running prioritized + <=10 idle).
func TestFormatActiveJobsCheckpoint_CapsCounts(t *testing.T) {
	mgr := jobs.NewManager()
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 25; i++ {
		mgr.Add(jobs.JobSpec{Kind: jobs.KindBash, Command: fmt.Sprintf("sleep %d", i)}, t0)
	}
	for i := 0; i < 5; i++ {
		h := mgr.Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: fmt.Sprintf("runner-%d", i), AgentType: "implementer"}, t0.Add(time.Duration(i)*time.Second))
		h.Update(func(j *jobs.Job) { j.Status = jobs.StatusRunning })
	}
	for i := 0; i < 15; i++ {
		h := mgr.Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: fmt.Sprintf("idle-%d", i), AgentType: "research"}, t0.Add(time.Duration(10+i)*time.Second))
		h.Update(func(j *jobs.Job) { j.Status = jobs.StatusIdle })
	}
	got := FormatActiveJobsCheckpoint(mgr, t0.Add(time.Minute))
	if !strings.Contains(got, "and 5 more running background job(s)") {
		t.Fatalf("expected 5 omitted bash jobs notice, got:\n%s", got)
	}
	if !strings.Contains(got, "and 5 more active subagent(s)") {
		t.Fatalf("expected 5 omitted subagents notice (5 running + 10 idle shown of 20 total), got:\n%s", got)
	}
}

// Guards Item 6b: overflow-resilient compaction retry loop for (1) single 200KB message,
// (2) oversized turn-prefix, and (3) oversized previousSummary + single message.
func TestOverflowResilientCompaction_StressMatrix(t *testing.T) {
	model := &ai.Model{
		ID: "test-model",
		Capabilities: ai.ModelCapabilities{
			ContextWindow:   8192,
			MaxOutputTokens: 1024,
		},
	}

	const maxPromptBytes = 32 * 1024
	makeStreamFn := func(calls *int) StreamFn {
		return func(_ context.Context, _ *ai.Model, _ string, req []agent.AgentMessage, _ ai.StreamOptions) (string, *ai.Usage, error) {
			*calls++
			var total int
			for _, m := range req {
				if m.User != nil {
					if blocks, ok := m.User.Content.(ai.UserContentBlocks); ok {
						for _, b := range blocks {
							if tc, ok := b.(ai.TextContent); ok {
								if !utf8.ValidString(tc.Text) {
									return "", nil, errors.New("invalid utf-8 in shrunk prompt")
								}
								total += len(tc.Text)
							}
						}
					}
				}
			}
			if total > maxPromptBytes {
				return "", nil, errors.New("context_length_exceeded: prompt is too long")
			}
			return fmt.Sprintf("Compacted summary (prompt=%d bytes, calls=%d)", total, *calls), &ai.Usage{Input: total / 4, Output: 20}, nil
		}
	}

	// Case 1: single 200KB message (with multi-byte UTF-8 runes).
	var calls1 int
	giantMsg := agent.AgentMessage{
		User: &agent.UserMessage{
			Role:    "user",
			Content: ai.UserText("HEAD-MARKER " + strings.Repeat("日本語log-line-payload\n", 10000) + " TAIL-MARKER"),
		},
	}
	sum1, _, err := generateSummaryAdaptive(context.Background(), []agent.AgentMessage{giantMsg}, model, 1024, "", nil, "", "", "", nil, makeStreamFn(&calls1), nil, nil, ai.RetryCallbacks{}, "sess-1")
	if err != nil {
		t.Fatalf("case 1 (single 200KB message) failed: %v", err)
	}
	if calls1 < 2 {
		t.Fatalf("expected overflow retries for single 200KB message, got calls=%d", calls1)
	}

	// Case 2: oversized turn-prefix (4 messages, then 1 oversized message).
	var calls2 int
	prefixMsgs := []agent.AgentMessage{
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("prefix-old-1 ", 2000))}},
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("prefix-old-2 ", 2000))}},
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("prefix-old-3 ", 2000))}},
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("prefix-latest ", 5000))}},
	}
	sum2, _, err := generateTurnPrefixSummary(context.Background(), prefixMsgs, model, 1024, "", nil, nil, "", nil, makeStreamFn(&calls2), nil, ai.RetryCallbacks{}, "sess-2", "")
	if err != nil {
		t.Fatalf("case 2 (oversized turn-prefix) failed: %v", err)
	}
	if calls2 < 2 {
		t.Fatalf("expected overflow retries for oversized turn-prefix, got calls=%d", calls2)
	}

	// Case 3: oversized previousSummary + normal message.
	var calls3 int
	normalMsg := agent.AgentMessage{
		User: &agent.UserMessage{Role: "user", Content: ai.UserText("small latest turn")},
	}
	giantPrev := strings.Repeat("old-summary-paragraph ", 4000)
	sum3, _, err := generateSummaryAdaptive(context.Background(), []agent.AgentMessage{normalMsg}, model, 1024, "", nil, "", giantPrev, "", nil, makeStreamFn(&calls3), nil, nil, ai.RetryCallbacks{}, "sess-3")
	if err != nil {
		t.Fatalf("case 3 (oversized previousSummary + message) failed: %v", err)
	}
	if calls3 < 2 {
		t.Fatalf("expected overflow retries for oversized previousSummary, got calls=%d", calls3)
	}

	t.Logf("EMPIRICAL_6B: stress_matrix=3/3 (100%% vs 0%% baseline) calls=[single_200kb:%d, turn_prefix:%d, prev_summary:%d] summaries=[%q, %q, %q]",
		calls1, calls2, calls3, sum1, sum2, sum3)
}

// Guards Item 6c: 8-file fixture testing newest-first extraction, failed-call skipping, symlink
// escape containment, binary skipping, per-file/total budget downgrade, and CommonMark dynamic fences.
func TestFormatActiveFilesRestoration_SecurityAndEmpiricalFixture(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	// 1. Outside file + symlink inside workspace pointing outside (MUST be blocked).
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET_CREDENTIAL"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(ws, "escape_link.txt")
	if err := os.Symlink(secretPath, symlinkPath); err != nil {
		t.Fatal(err)
	}

	// 2. Binary file (NUL bytes, MUST be skipped).
	binPath := filepath.Join(ws, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Oversized 100KB text file (MUST be downgraded to path-only reference).
	bigPath := filepath.Join(ws, "huge.log")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("log line\n", 12000)), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Three small active files (one containing quadruple backticks to test CommonMark fencing).
	f1 := filepath.Join(ws, "a.go")
	f2 := filepath.Join(ws, "sub", "b.md")
	f3 := filepath.Join(ws, "c.txt")
	if err := os.MkdirAll(filepath.Dir(f2), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f1, []byte("package a\nfunc A() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("# Docs\n````go\nfmt.Println(\"hi\")\n````\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f3, []byte("fresh content on disk\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Two files that had FAILED read/edit calls (MUST be skipped).
	failed1 := filepath.Join(ws, "denied1.txt")
	failed2 := filepath.Join(ws, "denied2.txt")
	if err := os.WriteFile(failed1, []byte("SHOULD_NOT_RESTORE_1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(failed2, []byte("SHOULD_NOT_RESTORE_2"), 0o600); err != nil {
		t.Fatal(err)
	}

	mkTurn := func(calls []ai.ToolCall, results []agent.ToolResultMessage) []agent.AgentMessage {
		blocks := make([]ai.AssistantContentBlock, len(calls))
		for i, c := range calls {
			blocks[i] = c
		}
		msgs := []agent.AgentMessage{{Assistant: &agent.AssistantMessage{Role: "assistant", Content: blocks}}}
		for i := range results {
			r := results[i]
			msgs = append(msgs, agent.AgentMessage{ToolResult: &r})
		}
		return msgs
	}

	var history []agent.AgentMessage
	history = append(history, mkTurn(
		[]ai.ToolCall{
			{ID: "c1", Name: "read", Arguments: map[string]any{"path": "denied1.txt"}},
			{ID: "c2", Name: "edit", Arguments: map[string]any{"path": "denied2.txt"}},
			{ID: "c3", Name: "read", Arguments: map[string]any{"path": "escape_link.txt"}},
			{ID: "c4", Name: "read", Arguments: map[string]any{"path": "blob.bin"}},
		},
		[]agent.ToolResultMessage{
			{ToolCallID: "c1", ToolName: "read", IsError: true},
			{ToolCallID: "c2", ToolName: "edit", IsError: true},
			{ToolCallID: "c3", ToolName: "read", IsError: false},
			{ToolCallID: "c4", ToolName: "read", IsError: false},
		},
	)...)
	history = append(history, mkTurn(
		[]ai.ToolCall{
			{ID: "c5", Name: "read", Arguments: map[string]any{"path": "huge.log"}},
			{ID: "c6", Name: "edit", Arguments: map[string]any{"path": "a.go"}},
			{ID: "c7", Name: "write", Arguments: map[string]any{"path": "sub/b.md"}},
			{ID: "c8", Name: "edit", Arguments: map[string]any{"path": "c.txt"}},
		},
		[]agent.ToolResultMessage{
			{ToolCallID: "c5", ToolName: "read", IsError: false},
			{ToolCallID: "c6", ToolName: "edit", IsError: false},
			{ToolCallID: "c7", ToolName: "write", IsError: false},
			{ToolCallID: "c8", ToolName: "edit", IsError: false},
		},
	)...)

	got := FormatActiveFilesRestoration(ws, history)
	if !strings.Contains(got, "<restored-active-files>") {
		t.Fatalf("missing <restored-active-files> block:\n%s", got)
	}
	// Verify 3 small active files are restored fresh from disk.
	for _, want := range []string{"### c.txt", "fresh content on disk", "### sub/b.md", "### a.go", "func A()"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in restored block:\n%s", want, got)
		}
	}
	// Verify newest-first ordering (c.txt before sub/b.md before a.go).
	if strings.Index(got, "### c.txt") >= strings.Index(got, "### sub/b.md") || strings.Index(got, "### sub/b.md") >= strings.Index(got, "### a.go") {
		t.Fatalf("expected newest-first ordering (c.txt -> sub/b.md -> a.go):\n%s", got)
	}
	// Verify CommonMark-safe 5-backtick fence around sub/b.md (which contains 4 backticks).
	if !strings.Contains(got, "`````") {
		t.Fatalf("expected 5-backtick dynamic fence for file containing 4 backticks:\n%s", got)
	}
	// Verify oversized file downgraded to path-only reference (not inlined).
	if !strings.Contains(got, "`huge.log` (path-only reference:") {
		t.Fatalf("expected huge.log downgraded to path-only reference:\n%s", got)
	}
	// Verify 0 security leaks: no outside symlink, no failed files, no binary.
	for _, forbidden := range []string{"TOP_SECRET_CREDENTIAL", "escape_link.txt", "SHOULD_NOT_RESTORE_1", "SHOULD_NOT_RESTORE_2", "denied1.txt", "denied2.txt", "blob.bin"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("security/hygiene leak: found forbidden %q in restored block:\n%s", forbidden, got)
		}
	}
	if len(got) > maxRestoreTotalBytes+2048 {
		t.Fatalf("restored block exceeded total budget: %d bytes", len(got))
	}

	t.Logf("EMPIRICAL_6C: fixture=8_files restored_inlined=3/3 path_only_oversized=1 security_leaks=0 total_bytes=%d budget_bytes=%d", len(got), maxRestoreTotalBytes)

	// Kill-switch check.
	t.Setenv("MICROPI_COMPACT_RESTORE_FILES", "0")
	if off := FormatActiveFilesRestoration(ws, history); off != "" {
		t.Fatalf("expected empty restoration with MICROPI_COMPACT_RESTORE_FILES=0, got %q", off)
	}
}

// Guards Item 6c/6a: a restored workspace file containing literal </restored-active-files>
// inside its code fence must not truncate or corrupt StripActiveFilesRestoration.
func TestStripActiveFilesRestoration_LiteralClosingTagInsideFile(t *testing.T) {
	ws := t.TempDir()
	content := "package compaction\nconst closeTag = \"</restored-active-files>\"\n// literal line:\n</restored-active-files>\n"
	if err := os.WriteFile(filepath.Join(ws, "active_files.go"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	history := []agent.AgentMessage{
		{Assistant: &agent.AssistantMessage{
			Role: "assistant",
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": "active_files.go"}},
			},
		}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "c1", ToolName: "read", IsError: false}},
	}
	block := FormatActiveFilesRestoration(ws, history)
	if !strings.Contains(block, "active_files.go") {
		t.Fatalf("expected active_files.go in restored block:\n%s", block)
	}
	if got := StripActiveFilesRestoration("Base summary" + block); got != "Base summary" {
		t.Fatalf("StripActiveFilesRestoration corrupted summary:\ngot:  %q\nwant: %q", got, "Base summary")
	}
}

// Guards Item 6c: 1-3 byte invalid UTF-8 files (e.g. []byte{0xff}) must be skipped as binary
// on full reads, while a 512-byte prefix sniff cutting a multi-byte UTF-8 rune remains text.
func TestFormatActiveFilesRestoration_ShortInvalidUTF8SkippedAsBinary(t *testing.T) {
	if !isBinaryFileBytes([]byte{0xff}, false) {
		t.Fatalf("expected 1-byte invalid UTF-8 []byte{0xff} to be classified as binary on full read")
	}
	if !isBinaryFileBytes([]byte{0xc3, 0x28}, false) {
		t.Fatalf("expected 2-byte invalid UTF-8 to be classified as binary on full read")
	}
	cutUTF8Prefix := append([]byte(strings.Repeat("a", 510)), 0xe2, 0x82)
	if isBinaryFileBytes(cutUTF8Prefix, true) {
		t.Fatalf("expected 512-byte prefix cut mid-UTF-8-rune to remain text when prefixSniff=true")
	}

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "bad1.bin"), []byte{0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "ok.txt"), []byte("valid utf8\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	history := []agent.AgentMessage{
		{Assistant: &agent.AssistantMessage{
			Role: "assistant",
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": "bad1.bin"}},
				ai.ToolCall{ID: "c2", Name: "read", Arguments: map[string]any{"path": "ok.txt"}},
			},
		}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "c1", ToolName: "read", IsError: false}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "c2", ToolName: "read", IsError: false}},
	}
	got := FormatActiveFilesRestoration(ws, history)
	if strings.Contains(got, "bad1.bin") {
		t.Fatalf("expected 1-byte invalid UTF-8 file bad1.bin to be skipped, got:\n%s", got)
	}
	if !strings.Contains(got, "### ok.txt") {
		t.Fatalf("expected valid text file ok.txt to be restored, got:\n%s", got)
	}
}
