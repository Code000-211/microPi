// SPDX-License-Identifier: MIT

package coding

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/compaction"
	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

type staticSummaryProvider struct{}

func (p *staticSummaryProvider) ID() string   { return "faux-compact-robust" }
func (p *staticSummaryProvider) Close() error { return nil }

func (p *staticSummaryProvider) Stream(_ context.Context, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	reply := "## Summary\nCompacted earlier work cleanly."
	msg := &ai.AssistantMessage{
		Provider:   p.ID(),
		Model:      "faux-compact-1",
		StopReason: ai.StopReasonStop,
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: reply}},
	}
	stream := ai.NewAssistantMessageEventStream()
	_ = stream.Push(ai.StartEvent{Partial: msg})
	_ = stream.Push(ai.TextStartEvent{ContentIndex: 0})
	_ = stream.Push(ai.TextDeltaEvent{ContentIndex: 0, Delta: reply})
	_ = stream.Push(ai.TextEndEvent{ContentIndex: 0, Content: reply})
	_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
	return stream, nil
}

func newCompactionTestModel() *ai.Model {
	prov := &staticSummaryProvider{}
	return &ai.Model{
		ID:          "faux-compact-1",
		DisplayName: "Faux Compact 1",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow:   64000,
			MaxOutputTokens: 2048,
		},
	}
}

// Guards Items 6a, 6c, and M3↔M4 wiring in Session.Compact:
// - Appends <active-background-jobs>, <subagents>, and <restored-active-files> when !fromExtension.
// - Skips all µPi checkpoints when fromExtension == true (preserving 100% Pi parity).
// - Calls fileTracker.InvalidateHistoryResidency() (keeping HasBeenRead) and ResetNestedInstructions().
func TestSessionCompaction_ActiveJobsActiveFilesAndFileTrackerWiring(t *testing.T) {
	t.Cleanup(compaction.SetAhead(false))
	t.Cleanup(compaction.SetCachedPrefix(false))

	cwd := t.TempDir()
	activeFile := filepath.Join(cwd, "sub", "hello.go")
	if err := os.MkdirAll(filepath.Dir(activeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(activeFile, []byte("package sub\nfunc Hello() string { return \"fresh\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	nestedAgents := filepath.Join(cwd, "sub", "AGENTS.md")
	if err := os.WriteFile(nestedAgents, []byte("Nested rule: always check sub."), 0o600); err != nil {
		t.Fatal(err)
	}

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: t.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	sess := res.Session
	defer func() { _ = sess.Close() }()

	// Register 1 running bash job + 1 active subagent on the session hub.
	sess.BackgroundJobs().Add(jobs.JobSpec{Kind: jobs.KindBash, Command: "go test ./...", CWD: cwd}, time.Now())
	subH := sess.BackgroundJobs().Add(jobs.JobSpec{Kind: jobs.KindSubagent, Role: "auditor", AgentType: "verifier", Command: "check M4", CWD: cwd}, time.Now())
	subH.Update(func(j *jobs.Job) { j.Status = jobs.StatusRunning })

	// Prime fileTracker with a read + nested instruction discovery before compaction.
	st, err := os.Stat(activeFile)
	if err != nil {
		t.Fatal(err)
	}
	contentBytes, err := os.ReadFile(activeFile)
	if err != nil {
		t.Fatal(err)
	}
	rem1 := sess.fileTracker.OnFileRead(activeFile, string(contentBytes), float64(st.ModTime().UnixMilli()), cwd, contentBytes, true)
	if !strings.Contains(rem1, "Nested rule") {
		t.Fatalf("expected nested AGENTS.md reminder on first read, got %q", rem1)
	}
	sess.fileTracker.RecordReadDedup(activeFile, filetracking.ReadDedupMeta{
		Dev: 1, Ino: 42, MtimeMs: float64(st.ModTime().UnixMilli()), SizeBytes: st.Size(), WasFull: true,
	})
	if _, hit := sess.fileTracker.CheckReadDedup(activeFile, 1, 42, float64(st.ModTime().UnixMilli()), st.Size(), true, 0, 0); !hit {
		t.Fatalf("expected read-dedup hit before compaction")
	}

	// Populate enough session entries so PrepareCompaction finds messages to compact (including a read of sub/hello.go).
	in := sess.inner.Load()
	_, _ = in.AppendMessage(agent.AgentMessage{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("earlier context ", 400))}})
	_, _ = in.AppendMessage(agent.AgentMessage{Assistant: &agent.AssistantMessage{
		Role:       "assistant",
		StopReason: ai.StopReasonToolUse,
		Content: []ai.AssistantContentBlock{
			ai.ToolCall{ID: "call-read-1", Name: "read", Arguments: map[string]any{"path": "sub/hello.go"}},
		},
	}})
	_, _ = in.AppendMessage(agent.AgentMessage{ToolResult: &agent.ToolResultMessage{
		ToolCallID: "call-read-1",
		ToolName:   "read",
		Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: strings.Repeat("file output ", 500)}},
	}})
	_, _ = in.AppendMessage(agent.AgentMessage{Assistant: &agent.AssistantMessage{
		Role:       "assistant",
		StopReason: ai.StopReasonStop,
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: strings.Repeat("analysis ", 400)}},
	}})
	_, _ = in.AppendMessage(agent.AgentMessage{User: &agent.UserMessage{Role: "user", Content: ai.UserText("latest turn kept")}})
	_, _ = in.AppendMessage(agent.AgentMessage{Assistant: &agent.AssistantMessage{
		Role:       "assistant",
		StopReason: ai.StopReasonStop,
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "latest reply kept"}},
	}})
	sess.refreshContext()

	// Configure small keepRecentTokens so earlier turns are compacted.
	svcs.SettingsManager().ApplyOverrides(icodingagent.Settings{
		Compaction: &icodingagent.CompactionSettingsJSON{
			Enabled:          new(true),
			ReserveTokens:    new(1024.0),
			KeepRecentTokens: new(50.0),
		},
	})

	cr, err := sess.Compact(context.Background(), "")
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if !strings.Contains(cr.Summary, "<active-background-jobs>") || !strings.Contains(cr.Summary, "bg1") {
		t.Fatalf("expected <active-background-jobs> with bg1 in compaction summary:\n%s", cr.Summary)
	}
	if !strings.Contains(cr.Summary, "<subagents>") || !strings.Contains(cr.Summary, subH.Job.ID) {
		t.Fatalf("expected <subagents> with %s in compaction summary:\n%s", subH.Job.ID, cr.Summary)
	}
	if !strings.Contains(cr.Summary, "<restored-active-files>") || !strings.Contains(cr.Summary, "sub/hello.go") || !strings.Contains(cr.Summary, `return "fresh"`) {
		t.Fatalf("expected <restored-active-files> with sub/hello.go fresh content:\n%s", cr.Summary)
	}

	// Verify M3↔M4 compaction hooks: residency invalidated, HasBeenRead preserved, nested instructions reset.
	if _, hit := sess.fileTracker.CheckReadDedup(activeFile, 1, 42, float64(st.ModTime().UnixMilli()), st.Size(), true, 0, 0); hit {
		t.Fatalf("expected compaction to invalidate read-dedup history residency")
	}
	if !sess.fileTracker.StateTracker().HasBeenRead(activeFile) {
		t.Fatalf("expected HasBeenRead to remain true after compaction residency invalidation")
	}
	rem2 := sess.fileTracker.OnFileRead(activeFile, string(contentBytes), float64(st.ModTime().UnixMilli()), cwd, contentBytes, true)
	if !strings.Contains(rem2, "Nested rule") {
		t.Fatalf("expected post-compaction read to re-discover nested AGENTS.md after ResetNestedInstructions, got %q", rem2)
	}
}

// Guards Pi parity: extension compactions (fromExtension == true) MUST NOT get µPi active-jobs or active-files blocks.
func TestSessionCompaction_FromExtensionSkipsMicroPiCheckpoints(t *testing.T) {
	cwd := t.TempDir()
	ext := extension.NamedInlineExtension{
		Name: "custom-compact",
		Factory: func(pi extension.API) error {
			pi.OnSessionBeforeCompact(func(_ context.Context, evt extension.SessionBeforeCompactEvent) (extension.SessionBeforeCompactResult, error) {
				return extension.SessionBeforeCompactResult{
					Compaction: &extension.CompactionResult{
						Summary:          "EXTENSION_ONLY_SUMMARY",
						FirstKeptEntryID: evt.Preparation.FirstKeptEntryID,
						TokensBefore:     evt.Preparation.TokensBefore,
					},
				}, nil
			})
			return nil
		},
	}

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: t.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions:       true,
			NoThemes:           true,
			ExtensionFactories: []extension.InlineExtension{ext},
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	sess := res.Session
	defer func() { _ = sess.Close() }()
	if err := sess.BindExtensions(context.Background(), ExtensionBindings{Mode: extension.ModePrint}); err != nil {
		t.Fatalf("BindExtensions: %v", err)
	}

	sess.BackgroundJobs().Add(jobs.JobSpec{Kind: jobs.KindBash, Command: "sleep 60", CWD: cwd}, time.Now())

	in := sess.inner.Load()
	_, _ = in.AppendMessage(agent.AgentMessage{User: &agent.UserMessage{Role: "user", Content: ai.UserText(strings.Repeat("old ", 400))}})
	_, _ = in.AppendMessage(agent.AgentMessage{Assistant: &agent.AssistantMessage{Role: "assistant", StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: strings.Repeat("reply ", 400)}}}})
	_, _ = in.AppendMessage(agent.AgentMessage{User: &agent.UserMessage{Role: "user", Content: ai.UserText("keep me")}})
	sess.refreshContext()

	svcs.SettingsManager().ApplyOverrides(icodingagent.Settings{
		Compaction: &icodingagent.CompactionSettingsJSON{
			Enabled:          new(true),
			ReserveTokens:    new(1024.0),
			KeepRecentTokens: new(30.0),
		},
	})

	cr, err := sess.Compact(context.Background(), "")
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if cr.Summary != "EXTENSION_ONLY_SUMMARY" {
		t.Fatalf("extension compaction summary was modified: got %q, want %q", cr.Summary, "EXTENSION_ONLY_SUMMARY")
	}
}

// Guards M2↔M4 wiring: write_stdin is registered when PTYEnabled() && BackgroundJobs != nil,
// absent when MICROPI_PTY=0, and Session.Close() closes active PTYs cleanly.
func TestSessionPTYWiring_WriteStdinAndCloseCleanup(t *testing.T) {
	cwd := t.TempDir()
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: t.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	sess := res.Session
	if sess.ptyManager == nil {
		t.Fatalf("expected sess.ptyManager to be non-nil when PTY enabled")
	}
	if !slices.Contains(sess.ActiveToolNames(), "write_stdin") {
		t.Fatalf("expected write_stdin in ActiveToolNames when PTY enabled, got %v", sess.ActiveToolNames())
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Session.Close: %v", err)
	}

	// Kill-switch MICROPI_PTY=0 disables PTYManager and write_stdin.
	t.Setenv("MICROPI_PTY", "0")
	resOff, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices (PTY=0): %v", err)
	}
	defer func() { _ = resOff.Session.Close() }()
	if resOff.Session.ptyManager != nil {
		t.Fatalf("expected nil ptyManager when MICROPI_PTY=0")
	}
	if slices.Contains(resOff.Session.ActiveToolNames(), "write_stdin") {
		t.Fatalf("expected write_stdin absent when MICROPI_PTY=0, got %v", resOff.Session.ActiveToolNames())
	}

	// Explicit -write_stdin modifier excludes write_stdin even when PTY is enabled.
	t.Setenv("MICROPI_PTY", "1")
	resMinus, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
		Tools:    []string{"-write_stdin"},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices (-write_stdin): %v", err)
	}
	defer func() { _ = resMinus.Session.Close() }()
	if slices.Contains(resMinus.Session.ActiveToolNames(), "write_stdin") {
		t.Fatalf("expected -write_stdin modifier to exclude write_stdin, got %v", resMinus.Session.ActiveToolNames())
	}
}

// Guards M3↔M4 wiring: NoContextFiles disables nested instructions on fileTracker, and
// PruneToolResults invalidates read-dedup history residency when tool results are pruned
// while a no-op transformLLMMessages preserves residency.
func TestSessionFileTrackerWiring_NoContextFilesAndPruningInvalidation(t *testing.T) {
	cwd := t.TempDir()
	subDir := filepath.Join(cwd, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("SECRET_NESTED_RULE"), 0o600); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(subDir, "main.go")
	if err := os.WriteFile(targetFile, []byte("package pkg\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "settings.json"), []byte(`{"toolResultPruning":{"enabled":true,"triggerTokens":100,"keepRecent":1,"minChars":100}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions:   true,
			NoThemes:       true,
			NoContextFiles: true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    newCompactionTestModel(),
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	sess := res.Session
	defer func() { _ = sess.Close() }()

	// 1. NoContextFiles=true -> nested instructions must be disabled (0 bytes injected).
	if rem := sess.fileTracker.OnFileRead(targetFile, "package pkg\n", 1000, cwd, []byte("package pkg\n"), true); rem != "" {
		t.Fatalf("expected 0 nested instructions with NoContextFiles=true, got %q", rem)
	}

	// 2. No-op transformLLMMessages (below triggerTokens -> no pruning) must preserve residency.
	sess.fileTracker.RecordReadDedup(targetFile, filetracking.ReadDedupMeta{
		Dev: 1, Ino: 99, MtimeMs: 1000, SizeBytes: 12, WasFull: true,
	})
	if _, hit := sess.fileTracker.CheckReadDedup(targetFile, 1, 99, 1000, 12, true, 0, 0); !hit {
		t.Fatalf("expected read-dedup hit before transform")
	}
	hook := sess.Agent().TransformLLMMessagesHook()
	smallMsgs := []ai.Message{
		ai.UserMessage{Content: ai.UserText("hi")},
		ai.ToolResultMessage{ToolCallID: "t0", ToolName: "read", Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "short"}}},
		ai.AssistantMessage{StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}},
	}
	noOp := hook(smallMsgs)
	if len(noOp) == 0 || &noOp[0] != &smallMsgs[0] {
		t.Fatalf("expected small message list not to trigger pruning")
	}
	if _, hit := sess.fileTracker.CheckReadDedup(targetFile, 1, 99, 1000, 12, true, 0, 0); !hit {
		t.Fatalf("expected no-op transformLLMMessages to preserve read-dedup history residency")
	}

	// 3. Pruning invalidation: trigger PruneToolResults via transformLLMMessages.
	msgs := []ai.Message{
		ai.UserMessage{Content: ai.UserText("start")},
		ai.ToolResultMessage{ToolCallID: "t1", ToolName: "read", Content: []ai.ToolResultMessageContent{ai.TextContent{Text: strings.Repeat("x", 1000)}}},
		ai.ToolResultMessage{ToolCallID: "t2", ToolName: "read", Content: []ai.ToolResultMessageContent{ai.TextContent{Text: strings.Repeat("y", 1000)}}},
		ai.AssistantMessage{StopReason: ai.StopReasonStop, Content: []ai.AssistantContentBlock{ai.TextContent{Text: "seen"}}},
	}
	pruned := hook(msgs)
	if len(pruned) == 0 || &pruned[0] == &msgs[0] {
		t.Fatalf("expected PruneToolResults to prune old tool result")
	}
	if _, hit := sess.fileTracker.CheckReadDedup(targetFile, 1, 99, 1000, 12, true, 0, 0); hit {
		t.Fatalf("expected PruneToolResults to invalidate read-dedup history residency")
	}
	if !sess.fileTracker.StateTracker().HasBeenRead(targetFile) {
		t.Fatalf("expected HasBeenRead to remain true after pruning residency invalidation")
	}
}
