package coding

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/checks"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// TestDesktopFacade guards the public µPi facade used by external Go hosts (upi-daemon):
// PackageManager list/persist, Session job snapshot/subscription/kill, ProjectConfigDir,
// SearchProject, and session listing/loading helpers.
func TestDesktopFacade(t *testing.T) {
	t.Run("package manager lists configured sources", func(t *testing.T) {
		cwd := t.TempDir()
		agentDir := t.TempDir()
		sm := NewInMemorySettingsManager(Settings{})
		pm := NewPackageManager(cwd, agentDir, sm, PackageCommandOutputCapture)
		if got := pm.ListConfiguredPackages(); len(got) != 0 {
			t.Fatalf("expected 0 packages, got %d", len(got))
		}
		if got := pm.CheckForAvailableUpdates(); len(got) != 0 {
			t.Fatalf("expected 0 updates, got %d", len(got))
		}
	})

	t.Run("session jobs snapshot subscribe and kill", func(t *testing.T) {
		mgr := jobs.NewManager()
		sess := &Session{backgroundJobs: mgr}

		var (
			mu     sync.Mutex
			events []string
		)
		unsub := sess.SubscribeJobs(func(eventType string, job JobSnapshot) {
			mu.Lock()
			events = append(events, eventType+":"+job.ID)
			mu.Unlock()
		})
		defer unsub()

		killed := make(chan struct{})
		handle := mgr.Add(jobs.JobSpec{
			Command: "sleep 60",
			CWD:     t.TempDir(),
			Output:  func() string { return "live line\n" },
			Kill:    func() { close(killed) },
		}, time.Now())

		snaps := sess.JobsSnapshot()
		if len(snaps) != 1 || snaps[0].ID != handle.Job.ID || snaps[0].Tail != "live line\n" {
			t.Fatalf("unexpected jobs snapshot: %+v", snaps)
		}
		if !sess.KillJob(handle.Job.ID) {
			t.Fatalf("expected KillJob to succeed")
		}
		<-killed
		code := 143
		handle.End(jobs.StatusKilled, &code, "done tail")

		mu.Lock()
		gotEvents := append([]string(nil), events...)
		mu.Unlock()
		if len(gotEvents) != 2 || gotEvents[0] != "start:bg1" || gotEvents[1] != "end:bg1" {
			t.Fatalf("unexpected job events: %v", gotEvents)
		}
	})

	t.Run("project config dir and docsearch", func(t *testing.T) {
		dir := t.TempDir()
		if got := ProjectConfigDir(dir); filepath.Dir(got) != dir {
			t.Fatalf("ProjectConfigDir(%q) = %q", dir, got)
		}
		src := filepath.Join(dir, "hello.go")
		if err := os.WriteFile(src, []byte("package demo\n\n// BarrierSchedulerMarker finds mixed batches.\nfunc BarrierSchedulerMarker() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, ready := SearchProject(context.Background(), dir, "BarrierSchedulerMarker", 5, 5*time.Second)
		if !ready {
			t.Fatalf("expected docsearch index to become ready")
		}
		if len(hits) == 0 || hits[0].Path != "hello.go" {
			t.Fatalf("expected hello.go hit, got %+v", hits)
		}
	})

	t.Run("list and load persisted sessions across workspaces", func(t *testing.T) {
		agentDir := t.TempDir()
		cwdA := t.TempDir()
		cwdB := t.TempDir()

		empty, err := ListAllSessions(agentDir)
		if err != nil || len(empty) != 0 {
			t.Fatalf("ListAllSessions(empty) = (%d, %v)", len(empty), err)
		}
		if _, err := LoadSessionFile(filepath.Join(agentDir, "does-not-exist.jsonl")); err == nil {
			t.Fatalf("expected LoadSessionFile to fail on missing file")
		}

		makePersisted := func(cwd, name, text string) string {
			t.Helper()
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
				CWD:      cwd,
				AgentDir: agentDir,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()
			sm, err := SessionManagerFor(svcs, SessionStartOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sm.AppendSessionInfo(name); err != nil {
				t.Fatal(err)
			}
			if _, err := sm.AppendMessage(agent.AgentMessage{
				User: &agent.UserMessage{
					Role:      agent.RoleUser,
					Content:   ai.UserText(text),
					Timestamp: time.Now().UnixMilli(),
				},
			}); err != nil {
				t.Fatal(err)
			}
			return sm.Path()
		}

		pathA := makePersisted(cwdA, "Session A", "hello from A")
		time.Sleep(5 * time.Millisecond)
		pathB := makePersisted(cwdB, "Session B", "hello from B")

		all, err := ListAllSessions(agentDir)
		if err != nil {
			t.Fatalf("ListAllSessions: %v", err)
		}
		if len(all) != 2 || all[0].Path != pathB || all[1].Path != pathA {
			t.Fatalf("unexpected ListAllSessions ordering/count: %+v", all)
		}

		onlyA, err := ListSessionsForCWD(cwdA, agentDir)
		if err != nil {
			t.Fatalf("ListSessionsForCWD: %v", err)
		}
		if len(onlyA) != 1 || onlyA[0].Path != pathA || onlyA[0].Name != "Session A" {
			t.Fatalf("unexpected ListSessionsForCWD: %+v", onlyA)
		}

		loaded, err := LoadSessionFile(pathA)
		if err != nil {
			t.Fatalf("LoadSessionFile: %v", err)
		}
		if loaded.GetSessionName() != "Session A" || len(loaded.BuildSessionContext().Messages) != 1 {
			t.Fatalf("unexpected loaded session: name=%q msgs=%d", loaded.GetSessionName(), len(loaded.BuildSessionContext().Messages))
		}
	})
}

type facadeStubChecker struct {
	name  string
	diags []checks.Diagnostic
}

func (c *facadeStubChecker) Name() string             { return c.name }
func (c *facadeStubChecker) Matches(path string) bool { return strings.HasSuffix(path, ".go") }
func (c *facadeStubChecker) Unit(path string) *checks.CheckUnit {
	return &checks.CheckUnit{Key: c.name + ":" + filepath.Dir(path), Checker: c, CWD: filepath.Dir(path), File: path}
}
func (c *facadeStubChecker) Run(_ context.Context, _ *checks.CheckUnit) ([]checks.Diagnostic, error) {
	return append([]checks.Diagnostic(nil), c.diags...), nil
}

// TestChecksSnapshot guards Session.ChecksSnapshot and Session.SubscribeChecks.
func TestChecksSnapshot(t *testing.T) {
	t.Run("nil background checks encodes empty diagnostics slice", func(t *testing.T) {
		var nilSess *Session
		snap := nilSess.ChecksSnapshot()
		if snap.Enabled || snap.Busy || snap.Diagnostics == nil || len(snap.Diagnostics) != 0 {
			t.Fatalf("unexpected nil session snapshot: %+v", snap)
		}
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"diagnostics":[]`) {
			t.Fatalf("expected non-null diagnostics array, got %s", string(raw))
		}
	})

	t.Run("live snapshot and subscribe", func(t *testing.T) {
		dir := t.TempDir()
		fileA := filepath.Join(dir, "main.go")
		checker := &facadeStubChecker{
			name: "go",
			diags: []checks.Diagnostic{
				{File: fileA, Line: 7, Column: 4, Severity: checks.SeverityError, Code: "E01", Message: "syntax error"},
			},
		}
		bc := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
			CWD:      dir,
			Checkers: []checks.Checker{checker},
		})
		defer bc.Dispose()

		sess := &Session{backgroundChecks: bc}
		ch := make(chan ChecksSnapshot, 8)
		unsub := sess.SubscribeChecks(func(snap ChecksSnapshot) {
			ch <- snap
		})

		bc.OnRead(fileA)
		var got ChecksSnapshot
		deadline := time.After(3 * time.Second)
		for {
			select {
			case snap := <-ch:
				if !snap.Busy && len(snap.Diagnostics) == 1 {
					got = snap
					goto verified
				}
			case <-deadline:
				t.Fatalf("timed out waiting for check snapshot; current=%+v", sess.ChecksSnapshot())
			}
		}
	verified:
		if !got.Enabled || got.UpdatedAt == "" {
			t.Fatalf("expected enabled snapshot with updatedAt, got %+v", got)
		}
		if _, err := time.Parse(time.RFC3339Nano, got.UpdatedAt); err != nil {
			t.Fatalf("expected RFC3339Nano updatedAt, got %q: %v", got.UpdatedAt, err)
		}
		d := got.Diagnostics[0]
		if d.Checker != "go" || d.File != "main.go" || d.Line != 7 || d.Column != 4 || d.Severity != "error" || d.Code != "E01" || d.Message != "syntax error" {
			t.Fatalf("unexpected diagnostic: %+v", d)
		}

		unsub()
		for len(ch) > 0 {
			<-ch
		}
		bc.OnEdited(fileA)
		bc.WaitForIdle(context.Background(), 2*time.Second)
		select {
		case extra := <-ch:
			t.Fatalf("received snapshot after unsubscribe: %+v", extra)
		default:
		}
	})

	t.Run("SetChecksEnabled toggles runtime state", func(t *testing.T) {
		var nilSess *Session
		if snap := nilSess.SetChecksEnabled(true); snap.Enabled || len(snap.Diagnostics) != 0 {
			t.Fatalf("nil session SetChecksEnabled = %+v, want disabled empty", snap)
		}

		dir := t.TempDir()
		checker := &facadeStubChecker{name: "go"}
		bc := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
			CWD:      dir,
			Checkers: []checks.Checker{checker},
		})
		defer bc.Dispose()

		sess := &Session{backgroundChecks: bc}
		if !sess.ChecksEnabled() {
			t.Fatal("expected checks initially enabled")
		}
		off := sess.SetChecksEnabled(false)
		if off.Enabled || sess.ChecksEnabled() {
			t.Fatalf("expected checks disabled after SetChecksEnabled(false), snap=%+v enabled=%v", off, sess.ChecksEnabled())
		}
		on := sess.SetChecksEnabled(true)
		if !on.Enabled || !sess.ChecksEnabled() {
			t.Fatalf("expected checks enabled after SetChecksEnabled(true), snap=%+v enabled=%v", on, sess.ChecksEnabled())
		}
	})
}

// TestRetryLast guards Session.RetryLast across validation, error/aborted replay,
// paired tool-result omission, streaming rejection, and unconfigured auth.
func TestRetryLast(t *testing.T) {
	t.Run("rejects empty session and successful last turn", func(t *testing.T) {
		h := newRecoveryHarness(t, harnessOptions{}, fauxReply("all good", ai.StopReasonStop, 0))
		if err := h.session.RetryLast(context.Background()); err == nil {
			t.Fatalf("expected error on empty session")
		}
		if err := h.session.Prompt(context.Background(), "hello"); err != nil {
			t.Fatalf("Prompt failed: %v", err)
		}
		if err := h.session.RetryLast(context.Background()); err == nil || !strings.Contains(err.Error(), "did not fail") {
			t.Fatalf("expected 'did not fail' error, got %v", err)
		}
	})

	t.Run("omits failed assistant turn and replays to success", func(t *testing.T) {
		h := newRecoveryHarness(t, harnessOptions{settings: `{"retry":{"enabled":false}}`},
			fauxError("provider error: request failed"),
			fauxReply("recovered answer", ai.StopReasonStop, time.Second),
		)
		var settled atomicInt
		unsub := h.session.Subscribe(func(ev agent.AgentEvent) {
			if _, ok := ev.(agent.AgentSettledEvent); ok {
				settled.add(1)
			}
		})
		defer unsub()

		_ = h.session.Prompt(context.Background(), "please help")
		settledBefore := settled.load()

		if err := h.session.RetryLast(context.Background()); err != nil {
			t.Fatalf("RetryLast failed: %v", err)
		}
		if settled.load() <= settledBefore {
			t.Fatalf("expected AgentSettledEvent after RetryLast")
		}
		msgs := h.session.Messages()
		if len(msgs) == 0 {
			t.Fatalf("expected messages after retry")
		}
		last := msgs[len(msgs)-1]
		if last.Assistant == nil || last.Assistant.StopReason != ai.StopReasonStop {
			t.Fatalf("expected final assistant StopReasonStop, got %+v", last.Assistant)
		}
		for _, m := range msgs {
			if m.Assistant != nil && m.Assistant.StopReason == ai.StopReasonError {
				t.Fatalf("failed assistant turn should be omitted from active context")
			}
		}
	})

	t.Run("omits aborted assistant turn and replays to success", func(t *testing.T) {
		h := newRecoveryHarness(t, harnessOptions{},
			fauxReply("after abort", ai.StopReasonStop, time.Second),
		)
		if _, err := h.session.SessionManager().AppendMessage(agent.AgentMessage{
			User: &agent.UserMessage{Role: agent.RoleUser, Content: ai.UserText("run task"), Timestamp: time.Now().UnixMilli()},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.session.SessionManager().AppendMessage(agent.AgentMessage{
			Assistant: &agent.AssistantMessage{
				Role:         agent.RoleAssistant,
				Provider:     "faux",
				ModelID:      "faux-1",
				StopReason:   ai.StopReasonAborted,
				ErrorMessage: "aborted by user",
				Timestamp:    time.Now().UnixMilli(),
			},
		}); err != nil {
			t.Fatal(err)
		}
		h.session.mu.Lock()
		h.session.refreshContext()
		h.session.mu.Unlock()

		if err := h.session.RetryLast(context.Background()); err != nil {
			t.Fatalf("RetryLast on aborted turn failed: %v", err)
		}
		msgs := h.session.Messages()
		last := msgs[len(msgs)-1]
		if last.Assistant == nil || last.Assistant.StopReason != ai.StopReasonStop {
			t.Fatalf("expected recovered StopReasonStop, got %+v", last.Assistant)
		}
	})

	t.Run("omits failed assistant turn with trailing paired tool result", func(t *testing.T) {
		h := newRecoveryHarness(t, harnessOptions{},
			fauxReply("clean retry", ai.StopReasonStop, time.Second),
		)
		userMsg := agent.AgentMessage{
			User: &agent.UserMessage{Role: agent.RoleUser, Content: ai.UserText("do work"), Timestamp: time.Now().UnixMilli()},
		}
		failedAssistant := agent.AgentMessage{
			Assistant: &agent.AssistantMessage{
				Role:         agent.RoleAssistant,
				Provider:     "faux",
				ModelID:      "faux-1",
				StopReason:   ai.StopReasonError,
				ErrorMessage: "stream cut off",
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "call-1", Name: "read", Arguments: ai.JsonObject{}},
				},
				Timestamp: time.Now().UnixMilli(),
			},
		}
		toolRes := agent.AgentMessage{
			ToolResult: &agent.ToolResultMessage{
				Role:       agent.RoleToolResult,
				ToolCallID: "call-1",
				ToolName:   "read",
				Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: "partial"}},
				IsError:    true,
				Timestamp:  time.Now().UnixMilli(),
			},
		}
		for _, m := range []agent.AgentMessage{userMsg, failedAssistant, toolRes} {
			if _, err := h.session.SessionManager().AppendMessage(m); err != nil {
				t.Fatal(err)
			}
		}
		h.session.mu.Lock()
		h.session.refreshContext()
		h.session.mu.Unlock()

		if err := h.session.RetryLast(context.Background()); err != nil {
			t.Fatalf("RetryLast with trailing tool result failed: %v", err)
		}
		msgs := h.session.Messages()
		for _, m := range msgs {
			if m.ToolResult != nil {
				t.Fatalf("expected orphaned ToolResult to be omitted before replay")
			}
		}
		if msgs[len(msgs)-1].Assistant == nil || msgs[len(msgs)-1].Assistant.StopReason != ai.StopReasonStop {
			t.Fatalf("expected final successful assistant message, got %+v", msgs[len(msgs)-1])
		}
	})

	t.Run("rejects while streaming and rejects unconfigured auth", func(t *testing.T) {
		noAuth := false
		hNoAuth := newRecoveryHarness(t, harnessOptions{withConfiguredAuth: &noAuth}, fauxError("fail"))
		if _, err := hNoAuth.session.SessionManager().AppendMessage(agent.AgentMessage{
			User: &agent.UserMessage{Role: agent.RoleUser, Content: ai.UserText("hi"), Timestamp: time.Now().UnixMilli()},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := hNoAuth.session.SessionManager().AppendMessage(agent.AgentMessage{
			Assistant: &agent.AssistantMessage{Role: agent.RoleAssistant, Provider: "faux", ModelID: "faux-1", StopReason: ai.StopReasonError, ErrorMessage: "boom", Timestamp: time.Now().UnixMilli()},
		}); err != nil {
			t.Fatal(err)
		}
		hNoAuth.session.mu.Lock()
		hNoAuth.session.refreshContext()
		hNoAuth.session.mu.Unlock()
		beforeCount := len(hNoAuth.session.Messages())
		if err := hNoAuth.session.RetryLast(context.Background()); err == nil {
			t.Fatalf("expected auth error on unconfigured provider")
		}
		if len(hNoAuth.session.Messages()) != beforeCount {
			t.Fatalf("auth failure must not mutate session history")
		}

		hBusy := newRecoveryHarness(t, harnessOptions{}, fauxReply("ok", ai.StopReasonStop, 0))
		start, err := hBusy.session.BeginRunStart()
		if err != nil {
			t.Fatal(err)
		}
		defer start.Abandon()
		if err := hBusy.session.RetryLast(context.Background()); !errors.Is(err, errAgentAlreadyProcessing) {
			t.Fatalf("expected errAgentAlreadyProcessing while streaming, got %v", err)
		}
	})
}

type atomicInt struct {
	mu sync.Mutex
	v  int
}

func (a *atomicInt) add(n int) {
	a.mu.Lock()
	a.v += n
	a.mu.Unlock()
}

func (a *atomicInt) load() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.v
}
