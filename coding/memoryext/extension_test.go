package memoryext

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/memory"
)

type captureUI struct {
	extension.UIContext
	notices  []string
	statuses map[string]string
	t        *testing.T
}

func (c *captureUI) Notify(msg, _ string) { c.notices = append(c.notices, msg) }
func (c *captureUI) SetStatus(k, v string) {
	if c.statuses == nil {
		c.statuses = map[string]string{}
	}
	c.statuses[k] = v
}
func (c *captureUI) Confirm(_ context.Context, title, _ string, _ extension.ExtensionUIDialogOptions) (bool, error) {
	c.t.Fatalf("memory extension must never open a blocking Confirm dialog (got %q)", title)
	return false, nil
}
func (c *captureUI) AskQuestions(_ context.Context, _ extension.AskQuestionsRequest) (extension.AskQuestionsResponse, error) {
	c.t.Fatalf("memory extension must never open a blocking AskQuestions dialog")
	return extension.AskQuestionsResponse{Cancelled: true}, nil
}

// µPi: guards opt-in default, non-blocking async proposal queue, absence of agent approve/delete verbs, and the propose -> /memory approve -> recall -> /memory retract lifecycle.
func TestMemoryExtensionOptInAndReviewLifecycle(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("MICROPI_MEMORY", "")
	t.Setenv("MICROPI_CODING_AGENT_DIR", agentDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(agentDir, "xdg"))

	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(`{"openai":{"type":"api_key","key":"k"}}`), 0o600); err != nil {
		t.Fatalf("write auth.json: %v", err)
	}

	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions:             true,
			NoSkills:                 true,
			NoPromptTemplates:        true,
			NoThemes:                 true,
			ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
			AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	t.Cleanup(svcs.Close)

	sm, err := coding.SessionManagerFor(svcs, coding.SessionStartOptions{})
	if err != nil {
		t.Fatalf("SessionManagerFor: %v", err)
	}
	res, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{
		Services:       svcs,
		SessionManager: sm,
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	sess := res.Session
	t.Cleanup(func() { _ = sess.Close() })

	ui := &captureUI{UIContext: extension.NoopUIContext, t: t}
	if err := sess.BindExtensions(context.Background(), coding.ExtensionBindings{
		UIContext: ui,
		Mode:      extension.ModeRPC,
	}); err != nil {
		t.Fatalf("BindExtensions: %v", err)
	}

	// 1. Strictly opt-in: memory tools and their system-prompt guidelines must NOT be active by default.
	for _, name := range memoryToolNames {
		if slices.Contains(sess.ActiveToolNames(), name) {
			t.Fatalf("expected %q inactive by default (opt-in), active=%v", name, sess.ActiveToolNames())
		}
	}
	if strings.Contains(sess.SystemPrompt(), "<recalled_memory>") || strings.Contains(sess.SystemPrompt(), "memory_propose") {
		t.Fatalf("system prompt must not include memory guidelines while opt-in is disabled")
	}

	// 2. Agent surface must never register approve/reject/retract/delete verbs.
	for _, tool := range sess.GetAllTools() {
		lower := strings.ToLower(tool.Name)
		if strings.Contains(lower, "memory_approve") || strings.Contains(lower, "memory_reject") ||
			strings.Contains(lower, "memory_retract") || strings.Contains(lower, "memory_delete") ||
			strings.Contains(lower, "memory_forget") {
			t.Fatalf("agent tool surface must not expose review/deletion verb %q", tool.Name)
		}
	}

	ctx := context.Background()

	// 3. Opt-in via /memory enable activates the three agent tools and their static system-prompt guidelines.
	if err := sess.Prompt(ctx, "/memory enable"); err != nil {
		t.Fatalf("/memory enable: %v", err)
	}
	if !memory.IsEnabled() {
		t.Fatalf("expected memory.IsEnabled() == true after /memory enable")
	}
	for _, name := range memoryToolNames {
		if !slices.Contains(sess.ActiveToolNames(), name) {
			t.Fatalf("expected %q active after /memory enable, active=%v", name, sess.ActiveToolNames())
		}
	}
	sysPrompt := sess.SystemPrompt()
	if !strings.Contains(sysPrompt, "<recalled_memory>") || !strings.Contains(sysPrompt, "memory_propose") {
		t.Fatalf("expected memory guidelines in system prompt once enabled, got len=%d", len(sysPrompt))
	}

	// 4. Explicit Write Destination: memory_propose without target must be rejected.
	proposeTool := findActiveTool(t, sess, "memory_propose")
	recallTool := findActiveTool(t, sess, "memory_recall")

	missingTargetArgs, _ := json.Marshal(map[string]any{
		"kind":          "decision",
		"subject":       "build",
		"predicate":     "cgo",
		"value":         "CGO_ENABLED=0 static binary",
		"evidence_body": "AGENTS.md requires CGO_ENABLED=0 go build -o upi ./cmd/upi",
	})
	missingRes, err := proposeTool.Execute(ctx, "call-0", missingTargetArgs, nil)
	if err != nil {
		t.Fatalf("missing target err: %v", err)
	}
	if !missingRes.IsError || !strings.Contains(extractText(missingRes), "Explicit write destination required") {
		t.Fatalf("expected explicit target refusal, got %+v", missingRes)
	}

	// Agent proposes a persistent project fact -> lands as candidate non-blockingly, updates status bar, NOT recalled yet.
	propArgs, _ := json.Marshal(map[string]any{
		"target":        "project",
		"kind":          "decision",
		"subject":       "build",
		"predicate":     "cgo",
		"value":         "CGO_ENABLED=0 static binary",
		"evidence_body": "AGENTS.md requires CGO_ENABLED=0 go build -o upi ./cmd/upi",
		"source_kind":   "file_quote",
	})
	propRes, err := proposeTool.Execute(ctx, "call-1", propArgs, nil)
	if err != nil || propRes.IsError {
		t.Fatalf("memory_propose failed: err=%v res=%+v", err, propRes)
	}
	propText := extractText(propRes)
	memID := extractMemID(t, propText)
	if !strings.Contains(ui.statuses["memory"], "1 pending") {
		t.Fatalf("expected non-blocking pending status badge, got %q", ui.statuses["memory"])
	}

	recArgs, _ := json.Marshal(map[string]any{"query": "build static binary"})
	recBefore, err := recallTool.Execute(ctx, "call-2", recArgs, nil)
	if err != nil {
		t.Fatalf("memory_recall before approve: %v", err)
	}
	if strings.Contains(extractText(recBefore), "CGO_ENABLED=0") {
		t.Fatalf("unapproved candidate must not be recalled: %q", extractText(recBefore))
	}

	// 5. Human approves via /memory approve -> clears status badge and is now recalled inside data fence.
	if err := sess.Prompt(ctx, "/memory approve "+memID); err != nil {
		t.Fatalf("/memory approve: %v", err)
	}
	if ui.statuses["memory"] != "" {
		t.Fatalf("expected empty status badge after approving last candidate, got %q", ui.statuses["memory"])
	}
	recAfter, err := recallTool.Execute(ctx, "call-3", recArgs, nil)
	if err != nil {
		t.Fatalf("memory_recall after approve: %v", err)
	}
	got := extractText(recAfter)
	if !strings.Contains(got, "<recalled_memory") || !strings.Contains(got, "CGO_ENABLED=0 static binary") {
		t.Fatalf("expected fenced verified recall, got %q", got)
	}

	// 6. Human retracts -> removed from recall and tombstoned against re-proposal.
	if err := sess.Prompt(ctx, "/memory retract "+memID+" no longer accurate"); err != nil {
		t.Fatalf("/memory retract: %v", err)
	}
	recAfterRetract, err := recallTool.Execute(ctx, "call-4", recArgs, nil)
	if err != nil {
		t.Fatalf("memory_recall after retract: %v", err)
	}
	if strings.Contains(extractText(recAfterRetract), "CGO_ENABLED=0") {
		t.Fatalf("retracted memory still appeared in recall: %q", extractText(recAfterRetract))
	}
	reProp, err := proposeTool.Execute(ctx, "call-5", propArgs, nil)
	if err != nil {
		t.Fatalf("re-propose err: %v", err)
	}
	if !reProp.IsError || !strings.Contains(extractText(reProp), "previously rejected or retracted") {
		t.Fatalf("expected tombstone refusal on re-proposal, got %+v", reProp)
	}
}

func findActiveTool(t *testing.T, sess *coding.Session, name string) agent.AgentTool {
	t.Helper()
	for _, tool := range sess.Tools() {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("active tool %q not found in session", name)
	return nil
}

func extractText(res agent.AgentToolResult) string {
	var parts []string
	for _, b := range res.Content {
		if tc, ok := b.(ai.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func extractMemID(t *testing.T, text string) string {
	t.Helper()
	for _, field := range strings.Fields(text) {
		field = strings.Trim(field, "().,")
		if strings.HasPrefix(field, "mem_") {
			return field
		}
	}
	t.Fatalf("could not find mem_ ID in %q", text)
	return ""
}

// µPi: guards standalone `upi memory <subcommand>` CLI (enable, status, list, blocked, unblock).
func TestRunCLIEnableStatusAndUnblock(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("MICROPI_MEMORY", "")
	t.Setenv("MICROPI_CODING_AGENT_DIR", agentDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(agentDir, "xdg"))

	var out, errBuf strings.Builder
	if code := RunCLI(context.Background(), cwd, []string{"status"}, &out, &errBuf); code != 0 {
		t.Fatalf("status exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "disabled") {
		t.Fatalf("expected disabled status, got %q", out.String())
	}

	out.Reset()
	if code := RunCLI(context.Background(), cwd, []string{"enable"}, &out, &errBuf); code != 0 {
		t.Fatalf("enable exit=%d stderr=%s", code, errBuf.String())
	}

	memID, err := HostAddHuman(context.Background(), cwd, HostAddInput{
		Target: "project", Kind: "fact", Subject: "cli", Predicate: "test", Value: "value-to-block", EvidenceBody: "ev",
	})
	if err != nil {
		t.Fatalf("HostAddHuman: %v", err)
	}
	if code := RunCLI(context.Background(), cwd, []string{"retract", memID, "no longer needed"}, &out, &errBuf); code != 0 {
		t.Fatalf("retract exit=%d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	if code := RunCLI(context.Background(), cwd, []string{"blocked"}, &out, &errBuf); code != 0 {
		t.Fatalf("blocked exit=%d stderr=%s", code, errBuf.String())
	}
	var tombID string
	for _, field := range strings.Fields(out.String()) {
		if strings.HasPrefix(field, "tomb_") {
			tombID = field
			break
		}
	}
	if tombID == "" {
		t.Fatalf("expected tomb_ ID in blocked output, got %q", out.String())
	}

	out.Reset()
	if code := RunCLI(context.Background(), cwd, []string{"unblock", tombID, "re-enabled"}, &out, &errBuf); code != 0 {
		t.Fatalf("unblock exit=%d stderr=%s", code, errBuf.String())
	}
	snap, err := LoadHostSnapshot(context.Background(), cwd)
	if err != nil || len(snap.Tombstones) != 0 {
		t.Fatalf("expected 0 tombstones after unblock, got %d (err=%v)", len(snap.Tombstones), err)
	}
}
