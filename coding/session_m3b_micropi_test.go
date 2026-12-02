package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/host/inproc"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/checks"
	"github.com/MichaelKinsy/PiG/internal/codingagent/compaction"
	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
	"github.com/MichaelKinsy/PiG/internal/codingagent/prompts"
	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
	"github.com/MichaelKinsy/PiG/internal/codingagent/tools"
	"github.com/MichaelKinsy/PiG/internal/docsearch"
)

func writeFakeSSHM3b(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script test skipped on Windows")
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-ssh-m3b.sh")
	body := `#!/bin/sh
is_ctl_exit=0
while [ $# -gt 0 ]; do
  case "$1" in
    -o|-S)
      shift 2
      ;;
    -O)
      if [ "$2" = "exit" ]; then
        is_ctl_exit=1
      fi
      shift 2
      ;;
    --)
      shift
      break
      ;;
    -*)
      shift
      ;;
    *)
      break
      ;;
  esac
done
if [ "$is_ctl_exit" = "1" ]; then
  exit 0
fi
host="$1"
if [ $# -gt 0 ]; then
  shift
fi
if [ "$host" = "badhost" ]; then
  echo "ssh: connection refused" >&2
  exit 255
fi
if [ $# -eq 0 ]; then
  exit 0
fi
exec /bin/sh -c "$1"
`
	if err := os.WriteFile(scriptPath, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_SSH_COMMAND", scriptPath)
	return scriptPath
}

func populateLargeProject(t *testing.T, dir string) {
	t.Helper()
	for i := range docsearch.SmallProjectFiles + 5 {
		p := filepath.Join(dir, fmt.Sprintf("file_%03d.txt", i))
		if err := os.WriteFile(p, []byte("placeholder\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func isolateDocsearchEnv(t *testing.T) string {
	t.Helper()
	agentDir := t.TempDir()
	cacheDir := t.TempDir()
	t.Setenv("MICROPI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
	t.Setenv("PI_DOCSEARCH", "")
	return cacheDir
}

type mockWorkflowControllerM3b struct {
	mu           sync.Mutex
	disposeCalls int
	onDispose    func()
}

func (m *mockWorkflowControllerM3b) Snapshot() WorkflowSnapshot {
	return WorkflowSnapshot{ActiveMode: "teamwork"}
}

func (m *mockWorkflowControllerM3b) Subscribe(func(WorkflowSnapshot)) func() {
	return func() {}
}

func (m *mockWorkflowControllerM3b) Action(context.Context, string, map[string]any) (WorkflowSnapshot, error) {
	return m.Snapshot(), nil
}

func (m *mockWorkflowControllerM3b) Dispose() {
	m.mu.Lock()
	m.disposeCalls++
	fn := m.onDispose
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// µPi: guards F08 — Session.Close() disposes WorkflowController at most once, without holding
// workflowCtrlMu, strictly before BackgroundJobs().KillAll(), and without emitting session_shutdown.
func TestWorkflowControllerDisposeInSessionClose(t *testing.T) {
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()

	var shutdownCalls atomic.Int32
	runner := inproc.NewRunner([]extension.Extension{{
		Handlers: map[string][]extension.HandlerFn{
			"session_shutdown": {func(...any) (any, error) {
				shutdownCalls.Add(1)
				return nil, nil
			}},
		},
	}}, cwd)

	sess, err := NewSession(svcs, SessionOptions{
		NoSession:         true,
		ResourceLoader:    NoResources,
		Runner:            runner,
		SkipDocsearchWarm: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var order []string
	record := func(ev string) {
		mu.Lock()
		order = append(order, ev)
		mu.Unlock()
	}

	// Register a background job whose Kill callback records ordering against WorkflowController.Dispose.
	var jobHandle *jobs.JobHandle
	jobHandle = sess.BackgroundJobs().Add(jobs.JobSpec{
		Command: "fake-orchestrator",
		CWD:     cwd,
		Kind:    jobs.KindSubagent,
		Kill: func() {
			record("kill_job")
			jobHandle.End(jobs.StatusKilled, nil, "")
		},
	}, time.Now())

	ctrl := &mockWorkflowControllerM3b{}
	ctrl.onDispose = func() {
		// Calling WorkflowController() from inside Dispose() would deadlock if workflowCtrlMu were held.
		if got := sess.WorkflowController(); got != nil {
			t.Errorf("expected WorkflowController() to be cleared before Dispose() runs, got %v", got)
		}
		record("dispose_workflow")
	}
	sess.SetWorkflowController(ctrl)

	if err := sess.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	ctrl.mu.Lock()
	calls := ctrl.disposeCalls
	ctrl.mu.Unlock()
	if calls != 1 {
		t.Fatalf("WorkflowController.Dispose calls = %d, want 1", calls)
	}
	if sess.WorkflowController() != nil {
		t.Fatal("expected WorkflowController() == nil after Close()")
	}
	mu.Lock()
	gotOrder := slices.Clone(order)
	mu.Unlock()
	if !slices.Equal(gotOrder, []string{"dispose_workflow", "kill_job"}) {
		t.Fatalf("teardown order = %v, want [dispose_workflow kill_job]", gotOrder)
	}
	if got := shutdownCalls.Load(); got != 0 {
		t.Fatalf("Session.Close() emitted session_shutdown %d times, want 0 (PiG parity)", got)
	}
}

// µPi: guards F11 & F34 — GoalSnapshot persisted guardrail fields and WorkflowSnapshot.GrillTopic JSON contract.
func TestGoalSnapshotAndGrillTopicJSONRoundTrip(t *testing.T) {
	started := time.Date(2026, 12, 2, 10, 15, 30, 123456000, time.UTC)
	snap := WorkflowSnapshot{
		ActiveMode:    "grill",
		DeepReasoning: true,
		DeepPhase:     "critic",
		GrillTopic:    "cache invalidation strategy",
		Goal: &GoalSnapshot{
			Active:         true,
			Objective:      "ship M3b",
			Round:          2,
			MaxRounds:      10,
			ElapsedSec:     45,
			StartedAt:      &started,
			InitialCostUSD: 0.42,
		},
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal WorkflowSnapshot: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		`"grillTopic":"cache invalidation strategy"`,
		`"startedAt":"2026-12-02T10:15:30.123456Z"`,
		`"initialCostUSD":0.42`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("marshaled JSON %s missing %s", text, want)
		}
	}

	var decoded WorkflowSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal WorkflowSnapshot: %v", err)
	}
	if decoded.GrillTopic != snap.GrillTopic {
		t.Fatalf("decoded GrillTopic = %q, want %q", decoded.GrillTopic, snap.GrillTopic)
	}
	if decoded.Goal == nil || decoded.Goal.StartedAt == nil || !decoded.Goal.StartedAt.Equal(started) {
		t.Fatalf("decoded Goal.StartedAt = %v, want %v", decoded.Goal, started)
	}
	if decoded.Goal.InitialCostUSD != 0.42 {
		t.Fatalf("decoded Goal.InitialCostUSD = %v, want 0.42", decoded.Goal.InitialCostUSD)
	}

	// Verify omitempty when zero/nil.
	emptyRaw, err := json.Marshal(WorkflowSnapshot{Goal: &GoalSnapshot{Active: false}})
	if err != nil {
		t.Fatalf("marshal empty WorkflowSnapshot: %v", err)
	}
	emptyText := string(emptyRaw)
	for _, forbidden := range []string{`"grillTopic"`, `"startedAt"`, `"initialCostUSD"`} {
		if strings.Contains(emptyText, forbidden) {
			t.Fatalf("empty snapshot unexpectedly serialized %s in %s", forbidden, emptyText)
		}
	}
}

type blockingAheadCompleter struct {
	started  chan struct{}
	canceled chan struct{}
	calls    atomic.Int32
}

func (c *blockingAheadCompleter) CompleteSimple(ctx context.Context, _ *ai.Model, _ string, _ []agent.AgentMessage, _ ai.StreamOptions) (string, *ai.Usage, error) {
	c.calls.Add(1)
	select {
	case <-c.started:
	default:
		close(c.started)
	}
	<-ctx.Done()
	select {
	case <-c.canceled:
	default:
		close(c.canceled)
	}
	return "", nil, ctx.Err()
}

// µPi: guards F14 — compactAhead honors thresholdCompactionFailed in checkCompactionDecision,
// and OnCompactionSettingsChanged cancels active compactionAhead and clears the failure latch.
func TestOnCompactionSettingsChangedAndCompactAheadLatch(t *testing.T) {
	t.Run("compactAhead blocked when thresholdCompactionFailed latched", func(t *testing.T) {
		t.Cleanup(compaction.SetAhead(true))
		withoutCachedPrefix(t)
		h := newRecoveryHarness(t, harnessOptions{
			settings:      `{"compaction":{"enabled":true,"reserveTokens":1000,"keepRecentTokens":1}}`,
			contextWindow: 100_000,
		},
			fauxReply("first", ai.StopReasonStop, 0),
		)
		bc := &blockingAheadCompleter{
			started:  make(chan struct{}),
			canceled: make(chan struct{}),
		}
		h.session.completer = bc

		if _, err := h.session.Send(t.Context(), "seed history"); err != nil {
			t.Fatal(err)
		}
		h.settle(t)

		h.session.thresholdCompactionFailed.Store(true)
		// 90_000 tokens is in the compaction-ahead band for 100k window / 99k threshold (ahead starts ~84,150).
		msg := &agent.AssistantMessage{
			Provider:   "faux",
			ModelID:    "faux-1",
			StopReason: ai.StopReasonStop,
			Timestamp:  time.Now().Add(time.Second).UnixMilli(),
			Usage:      &ai.Usage{Input: 90_000, TotalTokens: 90_000},
		}
		h.session.mu.Lock()
		_, err := h.session.checkCompactionDecision(t.Context(), msg, false, func(context.Context, string, bool) (bool, error) {
			t.Error("unexpected fallback compaction while latched")
			return false, nil
		})
		h.session.mu.Unlock()
		if err != nil {
			t.Fatalf("checkCompactionDecision error: %v", err)
		}
		h.session.compactionAhead.Wait(t.Context())
		if got := bc.calls.Load(); got != 0 {
			t.Fatalf("compactAhead invoked completer %d times while thresholdCompactionFailed was latched, want 0", got)
		}
		if h.session.compactionAhead.Pending() {
			t.Fatal("expected compactionAhead.Pending() == false while latched")
		}
	})

	t.Run("OnCompactionSettingsChanged cancels active ahead summary and resets latch", func(t *testing.T) {
		var nilSess *Session
		nilSess.OnCompactionSettingsChanged() // nil-safe

		t.Cleanup(compaction.SetAhead(true))
		withoutCachedPrefix(t)
		h := newRecoveryHarness(t, harnessOptions{
			settings:      `{"compaction":{"enabled":true,"reserveTokens":1000,"keepRecentTokens":1}}`,
			contextWindow: 100_000,
		},
			fauxReply("reply 1", ai.StopReasonStop, 0),
			fauxReply("reply 2", ai.StopReasonStop, 0),
		)
		bc := &blockingAheadCompleter{
			started:  make(chan struct{}),
			canceled: make(chan struct{}),
		}
		h.session.completer = bc

		if _, err := h.session.Send(t.Context(), "turn one"); err != nil {
			t.Fatal(err)
		}
		if _, err := h.session.Send(t.Context(), "turn two"); err != nil {
			t.Fatal(err)
		}
		h.settle(t)

		settings, err := h.session.compactionSettings()
		if err != nil {
			t.Fatal(err)
		}
		if started := h.session.compactAhead(90_000, 100_000, settings); !started {
			t.Fatal("expected compactAhead to start background summary")
		}
		select {
		case <-bc.started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for compaction-ahead completer to start")
		}

		h.session.thresholdCompactionFailed.Store(true)
		h.session.OnCompactionSettingsChanged()

		select {
		case <-bc.canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for OnCompactionSettingsChanged to cancel active compactionAhead")
		}
		h.session.compactionAhead.Wait(t.Context())
		if h.session.thresholdCompactionFailed.Load() {
			t.Fatal("expected thresholdCompactionFailed == false after OnCompactionSettingsChanged")
		}
		if got := h.session.compactionAhead.Take(t.Context(), h.session.inner.Load(), h.session.currentBranch(), settings); got != nil {
			t.Fatalf("expected Take() == nil after OnCompactionSettingsChanged, got %+v", got)
		}
	})
}

// µPi: guards F25 — SkipDocsearchWarm skips eager background docsearch.OpenProject via both
// SessionOptions and CreateAgentSessionFromServicesOptions.
func TestSkipDocsearchWarm(t *testing.T) {
	t.Setenv("PI_CHECKS", "off")

	t.Run("SessionOptions.SkipDocsearchWarm skips eager warm", func(t *testing.T) {
		cacheDir := isolateDocsearchEnv(t)
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "main.go"), []byte("package main\nfunc SkipWarmTestOne() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := sess.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected zero docsearch cache entries with SkipDocsearchWarm=true, got %d", len(entries))
		}
	})

	t.Run("CreateAgentSessionFromServicesOptions.SkipDocsearchWarm skips eager warm", func(t *testing.T) {
		cacheDir := isolateDocsearchEnv(t)
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "main.go"), []byte("package main\nfunc SkipWarmTestTwo() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
			Services:          svcs,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Session.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected zero docsearch cache entries via CreateAgentSessionFromServices with SkipDocsearchWarm=true, got %d", len(entries))
		}
	})
}

// µPi: guards F33 — PI_CHECKS=off/0/false initializes non-nil lazy BackgroundChecks and BackgroundChecks() getter.
func TestLazyChecksWhenPIChecksOff(t *testing.T) {
	t.Setenv("PI_DOCSEARCH", "off")
	var nilSess *Session
	if nilSess.BackgroundChecks() != nil {
		t.Fatal("expected (*Session)(nil).BackgroundChecks() == nil")
	}

	for _, envVal := range []string{"off", "0", "false", " off "} {
		t.Run("PI_CHECKS="+strings.TrimSpace(envVal), func(t *testing.T) {
			t.Setenv("PI_CHECKS", envVal)
			cwd := t.TempDir()
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()

			sess, err := NewSession(svcs, SessionOptions{
				NoSession:         true,
				ResourceLoader:    NoResources,
				SkipDocsearchWarm: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sess.Close() }()

			if sess.BackgroundChecks() == nil {
				t.Fatalf("PI_CHECKS=%q: expected non-nil BackgroundChecks()", envVal)
			}
			if sess.ChecksEnabled() {
				t.Fatalf("PI_CHECKS=%q: expected ChecksEnabled() == false initially", envVal)
			}
			if sess.ChecksBusy() {
				t.Fatalf("PI_CHECKS=%q: expected ChecksBusy() == false initially", envVal)
			}
			snap := sess.ChecksSnapshot()
			if snap.Enabled || snap.Busy || len(snap.Diagnostics) != 0 {
				t.Fatalf("initial ChecksSnapshot = %+v, want disabled empty", snap)
			}
			raw, err := json.Marshal(snap)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"diagnostics":[]`) {
				t.Fatalf("expected non-null diagnostics array, got %s", string(raw))
			}

			subCh := make(chan ChecksSnapshot, 4)
			unsub := sess.SubscribeChecks(func(s ChecksSnapshot) {
				subCh <- s
			})
			defer unsub()

			updated := sess.SetChecksEnabled(true)
			if !updated.Enabled || !sess.ChecksEnabled() {
				t.Fatalf("SetChecksEnabled(true) failed to lazily enable checks: snap=%+v enabled=%v", updated, sess.ChecksEnabled())
			}
			if !sess.BackgroundChecks().Runs("json") {
				t.Fatal("expected lazy AllSessionCheckers init to register json checker")
			}
			select {
			case got := <-subCh:
				if !got.Enabled {
					t.Fatalf("subscriber received Enabled=false after SetChecksEnabled(true): %+v", got)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for SubscribeChecks notification after lazy enable")
			}
		})
	}
}

// µPi: guards F12-session — full dynamic /remote state sync across tools, checks, prompt, tracker, docsearch, and DispatchSlash.
func TestOnRemoteStateChangedFullMatrix(t *testing.T) {
	writeFakeSSHM3b(t)

	t.Run("local to remote to local tools exclusion workflow tool and refreshTools guard", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "json")
		isolateDocsearchEnv(t)

		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		wfTool := &fakeTool{name: "plan_update"}
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			ExcludedTools:     map[string]struct{}{"find": {}},
			Tools:             []agent.AgentTool{wfTool},
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		// Start local with project_search + grep active, ls inactive, find excluded, plan_update initially deactivated.
		sess.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "grep", "project_search"})
		if !slices.Contains(sess.ActiveToolNames(), "grep") || !slices.Contains(sess.ActiveToolNames(), "project_search") {
			t.Fatalf("expected grep and project_search active locally, got %v", sess.ActiveToolNames())
		}
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected local system prompt to include <project>")
		}

		// Connect remote -> local-only tools suppressed, <project> omitted, bash rule present.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatalf("Connect hostA: %v", err)
		}
		sess.OnRemoteStateChanged()

		activeRemote := sess.ActiveToolNames()
		for _, forbidden := range []string{"grep", "find", "ls", "project_search"} {
			if slices.Contains(activeRemote, forbidden) {
				t.Fatalf("tool %q must be inactive while remote, got %v", forbidden, activeRemote)
			}
		}
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected <project> omitted while remote, prompt=%q", sess.SystemPrompt())
		}
		if !strings.Contains(sess.SystemPrompt(), "Use bash for file operations like ls, rg, find") {
			t.Fatalf("expected bash fallback rule while remote, prompt=%q", sess.SystemPrompt())
		}

		// Activate workflow tool while remote and trigger RefreshTools with a staged local tool.
		sess.SetActiveToolsByName(append(sess.ActiveToolNames(), "plan_update"))
		sess.toolRegistryMu.Lock()
		sess.toolRegistry.addedDefaultTools = []string{"ls"}
		sess.toolRegistryMu.Unlock()
		if err := sess.RefreshTools(); err != nil {
			t.Fatalf("RefreshTools while remote: %v", err)
		}
		if slices.Contains(sess.ActiveToolNames(), "ls") {
			t.Fatalf("RefreshTools re-introduced local tool ls while remote: %v", sess.ActiveToolNames())
		}
		if !slices.Contains(sess.ActiveToolNames(), "plan_update") {
			t.Fatalf("expected plan_update preserved across RefreshTools, got %v", sess.ActiveToolNames())
		}

		// Disconnect -> previously active grep + project_search (+ ls staged during refresh) restored,
		// find stays excluded, plan_update stays active, <project> restored.
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()

		restored := sess.ActiveToolNames()
		for _, want := range []string{"read", "bash", "edit", "write", "grep", "project_search", "plan_update"} {
			if !slices.Contains(restored, want) {
				t.Fatalf("expected %q active after disconnect, got %v", want, restored)
			}
		}
		if slices.Contains(restored, "find") {
			t.Fatalf("excluded tool find must remain inactive after disconnect, got %v", restored)
		}
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected <project> restored after disconnect")
		}

		// Re-connect then disable docsearch before disconnect -> project_search skipped on restore.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		t.Setenv("PI_DOCSEARCH", "off")
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if slices.Contains(sess.ActiveToolNames(), "project_search") {
			t.Fatalf("expected project_search skipped when PI_DOCSEARCH=off on disconnect, got %v", sess.ActiveToolNames())
		}
		if !slices.Contains(sess.ActiveToolNames(), "grep") {
			t.Fatalf("expected grep restored even when PI_DOCSEARCH=off, got %v", sess.ActiveToolNames())
		}
	})

	t.Run("startup with PI_REMOTE then disconnect restores tools snapshot and lazy checks", func(t *testing.T) {
		isolateDocsearchEnv(t)
		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()

		t.Setenv("PI_REMOTE", "hostA:"+remoteDir)
		t.Setenv("PI_CHECKS", "json")

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatalf("NewSession with PI_REMOTE: %v", err)
		}
		defer func() { _ = sess.Close() }()

		if !sess.Remote().Active() {
			t.Fatal("expected Remote().Active() == true at startup")
		}
		if slices.Contains(sess.ActiveToolNames(), "project_search") {
			t.Fatalf("expected project_search suppressed at remote startup, got %v", sess.ActiveToolNames())
		}
		if sess.ChecksEnabled() {
			t.Fatal("expected ChecksEnabled() == false at remote startup")
		}
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> omitted at remote startup")
		}

		// Disconnect while PI_REMOTE stays set in env (guards session_project_snapshot.go).
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()

		if !slices.Contains(sess.ActiveToolNames(), "project_search") {
			t.Fatalf("expected project_search restored after /remote off, got %v", sess.ActiveToolNames())
		}
		if !sess.ChecksEnabled() || !sess.BackgroundChecks().Runs("json") {
			t.Fatalf("expected json checker lazily enabled after /remote off; enabled=%v", sess.ChecksEnabled())
		}
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected <project> restored after /remote off even with PI_REMOTE env set")
		}
		// Subsequent SetActiveToolsByName must keep <project> intact (session_project_snapshot.go).
		sess.SetActiveToolsByName(sess.ActiveToolNames())
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("SetActiveToolsByName dropped <project> because PI_REMOTE env was still set")
		}

		// Startup with PI_REMOTE AND PI_CHECKS=off keeps checks OFF on disconnect.
		t.Setenv("PI_CHECKS", "off")
		sessOff, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sessOff.Close() }()

		sessOff.Remote().Disconnect()
		sessOff.OnRemoteStateChanged()
		if sessOff.ChecksEnabled() {
			t.Fatal("expected ChecksEnabled() to stay false after disconnect when PI_CHECKS=off")
		}
	})

	t.Run("reconnect hostA to hostB and idempotent calls preserve saved tools and checks", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "json")
		cwd := t.TempDir()
		remoteA := t.TempDir()
		remoteB := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		sess.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "grep"})
		if !sess.ChecksEnabled() {
			t.Fatal("expected ChecksEnabled() == true initially")
		}

		if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		sess.OnRemoteStateChanged() // idempotent

		if _, err := sess.Remote().Connect("hostB:" + remoteB); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		sess.OnRemoteStateChanged() // idempotent

		if slices.Contains(sess.ActiveToolNames(), "grep") {
			t.Fatalf("expected grep still suppressed after reconnect, got %v", sess.ActiveToolNames())
		}
		if sess.ChecksEnabled() {
			t.Fatal("expected checks still paused after reconnect")
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		sess.OnRemoteStateChanged() // idempotent

		if !slices.Contains(sess.ActiveToolNames(), "grep") {
			t.Fatalf("expected grep restored after reconnect+disconnect, got %v", sess.ActiveToolNames())
		}
		if !sess.ChecksEnabled() {
			t.Fatal("expected checks restored after reconnect+disconnect")
		}
	})

	t.Run("SetChecksEnabled while remote defers preference until disconnect", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		remoteDir := t.TempDir()

		// Case 1: local ON -> remote -> SetChecksEnabled(false) -> disconnect stays OFF.
		t.Setenv("PI_CHECKS", "json")
		svcs1, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs1.Close()

		s1, err := NewSession(svcs1, SessionOptions{NoSession: true, ResourceLoader: NoResources, SkipDocsearchWarm: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s1.Close() }()

		if _, err := s1.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		s1.OnRemoteStateChanged()
		snapOff := s1.SetChecksEnabled(false)
		if snapOff.Enabled || s1.ChecksEnabled() {
			t.Fatalf("expected checks disabled while remote, snap=%+v", snapOff)
		}
		s1.Remote().Disconnect()
		s1.OnRemoteStateChanged()
		if s1.ChecksEnabled() {
			t.Fatal("expected checks to remain OFF after disconnect when disabled during remote")
		}

		// Case 2: local OFF (PI_CHECKS=off) -> remote -> SetChecksEnabled(true) -> stays paused while remote -> turns ON on disconnect.
		t.Setenv("PI_CHECKS", "off")
		svcs2, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs2.Close()

		s2, err := NewSession(svcs2, SessionOptions{NoSession: true, ResourceLoader: NoResources, SkipDocsearchWarm: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s2.Close() }()

		if _, err := s2.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		s2.OnRemoteStateChanged()
		snapOnWhileRemote := s2.SetChecksEnabled(true)
		if snapOnWhileRemote.Enabled || s2.ChecksEnabled() || s2.ChecksSnapshot().Enabled {
			t.Fatalf("checks must stay paused while remote is active, snap=%+v", snapOnWhileRemote)
		}
		s2.Remote().Disconnect()
		s2.OnRemoteStateChanged()
		if !s2.ChecksEnabled() || !s2.ChecksSnapshot().Enabled {
			t.Fatalf("expected checks lazily enabled after disconnect, snap=%+v", s2.ChecksSnapshot())
		}
	})

	t.Run("CLI-style SystemPromptSections and SystemPromptResources toggles project section", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "off")

		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# demo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		initialProject := prompts.SessionProjectSnapshot(cwd, false)
		if initialProject == "" {
			t.Fatal("expected non-empty local project snapshot")
		}
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
			Project:   initialProject,
		})
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:             true,
			ResourceLoader:        NoResources,
			SystemPromptSections:  sections,
			SystemPromptResources: &SystemPromptResources{},
			SkipDocsearchWarm:     true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if sess.defaultSystemPrompt || !sess.structuredSystemPrompt || !sess.buildsRunPromptWhole() {
			t.Fatalf("unexpected CLI-style prompt flags: default=%v structured=%v whole=%v",
				sess.defaultSystemPrompt, sess.structuredSystemPrompt, sess.buildsRunPromptWhole())
		}
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected CLI-style prompt to contain <project> initially")
		}

		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected <project> removed from CLI-style prompt while remote")
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) != 0 {
			t.Fatalf("expected non-nil empty project sections while remote, got %+v", opts.Sections)
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> restored in CLI-style prompt after disconnect")
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 || (*opts.Sections)[0].Name != "project" {
			t.Fatalf("expected restored project section in GetSystemPromptOptions, got %+v", opts.Sections)
		}
	})

	t.Run("tracker searchTouchHook skips local search cache and docsearch while remote", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "off")
		isolateDocsearchEnv(t)

		cwd := t.TempDir()
		remoteDir := t.TempDir()
		grepTarget := filepath.Join(cwd, "cache.txt")
		oldGrep := "ALPHA_CACHE_VAL\n"
		newGrep := "OMEGA_CACHE_VAL\n"
		if err := os.WriteFile(grepTarget, []byte(oldGrep), 0o644); err != nil {
			t.Fatal(err)
		}
		fixedMtime := time.Now().Add(-2 * time.Second).Truncate(time.Millisecond)
		if err := os.Chtimes(grepTarget, fixedMtime, fixedMtime); err != nil {
			t.Fatal(err)
		}

		docTarget := filepath.Join(cwd, "notes.md")
		oldDoc := "# AlphaSection\n\naardvark_quokka_plume\n"
		newDoc := "# OmegaSection\n\nzephyr_kaleidoscope_quartz\n"
		if err := os.WriteFile(docTarget, []byte(oldDoc), 0o644); err != nil {
			t.Fatal(err)
		}

		proj := docsearch.OpenProject(cwd)
		if proj.Engine == nil {
			t.Fatal("expected non-nil docsearch engine")
		}
		t.Cleanup(func() { _ = proj.Engine.Close() })
		readyCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if !proj.Engine.WaitReady(readyCtx) {
			t.Fatal("docsearch engine did not become ready")
		}
		// Stamp lastCheck inside the refresh throttle window so only an explicit NotifyFileChanged refreshes promptly.
		proj.Engine.MaybeRefresh()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		var tracker *filetracking.Tracker
		for _, tool := range sess.tools {
			if rt, ok := tool.(*tools.ReadTool); ok {
				tracker = rt.Tracker
				break
			}
		}
		if tracker == nil {
			t.Fatal("expected ReadTool.Tracker to be wired")
		}

		// Populate native grep content cache with oldGrep at fixedMtime.
		grepTool := tools.CreateGrepTool(cwd, nil)
		runGrep := func(pattern string) string {
			t.Helper()
			args, _ := json.Marshal(map[string]any{"pattern": pattern, "path": cwd})
			res, err := grepTool.Execute(t.Context(), "g1", args, nil)
			if err != nil {
				t.Fatalf("grep %q: %v", pattern, err)
			}
			var sb strings.Builder
			for _, b := range res.Content {
				if tc, ok := b.(ai.TextContent); ok {
					sb.WriteString(tc.Text)
				}
			}
			return sb.String()
		}
		if out := runGrep("ALPHA_CACHE_VAL"); !strings.Contains(out, "ALPHA_CACHE_VAL") {
			t.Fatalf("expected initial grep hit, got %q", out)
		}

		// Overwrite grepTarget keeping identical byte length and mtime so grep cache stays stale unless notified.
		if err := os.WriteFile(grepTarget, []byte(newGrep), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(grepTarget, fixedMtime, fixedMtime); err != nil {
			t.Fatal(err)
		}
		// Overwrite docTarget with disjoint tokens and different length so docsearch detects change once notified.
		if err := os.WriteFile(docTarget, []byte(newDoc), 0o644); err != nil {
			t.Fatal(err)
		}

		// While remote is active, tracker hook must NOT update search cache or docsearch.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		tracker.OnFileModified(filetracking.FileModifiedParams{
			AbsolutePath: grepTarget,
			NewContent:   newGrep,
			NewMtimeMs:   float64(fixedMtime.UnixMilli()),
		})
		tracker.OnFileModified(filetracking.FileModifiedParams{
			AbsolutePath: docTarget,
			NewContent:   newDoc,
			NewMtimeMs:   float64(time.Now().UnixMilli()),
		})
		if out := runGrep("OMEGA_CACHE_VAL"); strings.Contains(out, "OMEGA_CACHE_VAL") {
			t.Fatalf("searchTouchHook updated native search cache while remote was active: %q", out)
		}
		if hits, ok := SearchProject(t.Context(), cwd, "zephyr_kaleidoscope_quartz", 5, time.Second); ok && len(hits) > 0 {
			t.Fatalf("searchTouchHook refreshed docsearch while remote was active: %+v", hits)
		}

		// After disconnect, tracker hook updates both native search cache and docsearch.
		sess.Remote().Disconnect()
		tracker.OnFileModified(filetracking.FileModifiedParams{
			AbsolutePath: grepTarget,
			NewContent:   newGrep,
			NewMtimeMs:   float64(fixedMtime.UnixMilli()),
		})
		tracker.OnFileModified(filetracking.FileModifiedParams{
			AbsolutePath: docTarget,
			NewContent:   newDoc,
			NewMtimeMs:   float64(time.Now().UnixMilli()),
		})
		if out := runGrep("OMEGA_CACHE_VAL"); !strings.Contains(out, "OMEGA_CACHE_VAL") {
			t.Fatalf("expected native search cache update after disconnect, got %q", out)
		}
		deadline := time.Now().Add(5 * time.Second)
		foundDoc := false
		for time.Now().Before(deadline) {
			if hits, ok := SearchProject(t.Context(), cwd, "zephyr_kaleidoscope_quartz", 5, time.Second); ok && len(hits) > 0 && hits[0].Heading == "OmegaSection" {
				foundDoc = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !foundDoc {
			t.Fatal("expected docsearch NotifyFileChanged refresh after disconnect")
		}
	})

	t.Run("docsearch recall and definition hint skipped while remote and resumed on disconnect", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "off")
		isolateDocsearchEnv(t)

		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()

		if err := os.WriteFile(filepath.Join(cwd, "guide.md"), []byte("# Deploy guide\n\nDeploy the staging cluster with blue green rollout and canary analysis.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, "matrix.go"), []byte("package demo\n\n// ComputeWidgetMatrix multiplies two widget matrices.\nfunc ComputeWidgetMatrix() int {\n\treturn 42\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Populate smallProjects cache as non-small and warm docsearch index.
		if docsearch.IsSmallProject(cwd) {
			t.Fatal("expected large project (>150 files)")
		}
		proj := docsearch.OpenProject(cwd)
		if proj.Engine == nil {
			t.Fatal("expected non-nil docsearch engine")
		}
		t.Cleanup(func() { _ = proj.Engine.Close() })
		readyCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if !proj.Engine.WaitReady(readyCtx) {
			t.Fatal("docsearch engine did not become ready")
		}

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		hasRecall := func(p *PreparedPrompt) bool {
			for _, m := range p.messages {
				if m.CustomType == docsearch.RecallCustomType {
					return true
				}
			}
			return false
		}
		hasDefHint := func(ov agent.AfterToolCallResult) bool {
			for _, b := range ov.Content {
				if tc, ok := b.(ai.TextContent); ok && strings.Contains(tc.Text, "[project_search] Where ComputeWidgetMatrix is defined:") {
					return true
				}
			}
			return false
		}

		promptContent := BuildUserContent("deploy the staging cluster with blue green rollout and canary analysis", nil)
		bashArgs := json.RawMessage(`{"command":"rg ComputeWidgetMatrix"}`)
		bashRes := agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "caller.go:10: ComputeWidgetMatrix()"}}}

		// Local: both recall and definition hint fire.
		prepLocal, err := sess.PreparePrompt(t.Context(), promptContent)
		if err != nil {
			t.Fatalf("PreparePrompt local: %v", err)
		}
		if !hasRecall(prepLocal) {
			t.Fatalf("expected docsearch-recall in local mode, got %+v", prepLocal.messages)
		}
		ovLocal := sess.extensionToolResultHook(t.Context(), "c1", "bash", bashArgs, bashRes)
		if !hasDefHint(ovLocal) {
			t.Fatalf("expected DocsearchDefinitionHint in local mode, got %+v", ovLocal.Content)
		}

		// Remote: both recall and definition hint skipped.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		prepRemote, err := sess.PreparePrompt(t.Context(), promptContent)
		if err != nil {
			t.Fatalf("PreparePrompt remote: %v", err)
		}
		if hasRecall(prepRemote) {
			t.Fatalf("expected no docsearch-recall while remote, got %+v", prepRemote.messages)
		}
		ovRemote := sess.extensionToolResultHook(t.Context(), "c2", "bash", bashArgs, bashRes)
		if hasDefHint(ovRemote) {
			t.Fatalf("expected no DocsearchDefinitionHint while remote, got %+v", ovRemote.Content)
		}

		// Disconnect: both recall and definition hint resume.
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()

		prepResumed, err := sess.PreparePrompt(t.Context(), promptContent)
		if err != nil {
			t.Fatalf("PreparePrompt resumed: %v", err)
		}
		if !hasRecall(prepResumed) {
			t.Fatalf("expected docsearch-recall resumed after disconnect, got %+v", prepResumed.messages)
		}
		ovResumed := sess.extensionToolResultHook(t.Context(), "c3", "bash", bashArgs, bashRes)
		if !hasDefHint(ovResumed) {
			t.Fatalf("expected DocsearchDefinitionHint resumed after disconnect, got %+v", ovResumed.Content)
		}
	})

	t.Run("DispatchSlash /remote and /remote off sync session end-to-end", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "json")

		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "app.go"), []byte("package app\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		sess.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "grep"})
		if !sess.ChecksEnabled() || !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatalf("expected initial local checks enabled and <project> present")
		}

		out, err := sess.DispatchSlash("/remote hostA:" + remoteDir)
		if err != nil {
			t.Fatalf("DispatchSlash /remote connect: %v", err)
		}
		if len(out) == 0 || !strings.Contains(out[0], "Remote connected:") {
			t.Fatalf("unexpected connect output: %v", out)
		}
		if slices.Contains(sess.ActiveToolNames(), "grep") {
			t.Fatalf("expected grep removed by DispatchSlash /remote, got %v", sess.ActiveToolNames())
		}
		if sess.ChecksEnabled() {
			t.Fatal("expected ChecksEnabled() == false after DispatchSlash /remote")
		}
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> removed after DispatchSlash /remote")
		}

		out, err = sess.DispatchSlash("/remote off")
		if err != nil {
			t.Fatalf("DispatchSlash /remote off: %v", err)
		}
		if len(out) == 0 || !strings.Contains(out[0], "Remote disconnected") {
			t.Fatalf("unexpected disconnect output: %v", out)
		}
		if !slices.Contains(sess.ActiveToolNames(), "grep") {
			t.Fatalf("expected grep restored by DispatchSlash /remote off, got %v", sess.ActiveToolNames())
		}
		if !sess.ChecksEnabled() {
			t.Fatal("expected ChecksEnabled() == true after DispatchSlash /remote off")
		}
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> restored after DispatchSlash /remote off")
		}
	})

	t.Run("NewSession connect failure disposes ownedBackgroundChecks cleanly", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "json")

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		_, err = NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			RemoteTarget:      "badhost:/nonexistent",
			SkipDocsearchWarm: true,
		})
		if err == nil || errors.Is(err, ErrNoServices) {
			t.Fatalf("expected remote connect error, got %v", err)
		}
	})
}

type stubCheckerM3b struct {
	name string
}

func (c stubCheckerM3b) Name() string                  { return c.name }
func (c stubCheckerM3b) Matches(string) bool           { return false }
func (c stubCheckerM3b) Unit(string) *checks.CheckUnit { return nil }
func (c stubCheckerM3b) Run(context.Context, *checks.CheckUnit) ([]checks.Diagnostic, error) {
	return nil, nil
}

// µPi: guards Defects A & E — GetSystemPromptOptions().Sections stays non-nil (&ai.OrderedSections{})
// while remote across all 4 prompt shapes, and structured SystemPromptSections without
// SystemPromptResources losslessly saves and restores its <project> section across remote toggle.
func TestM3bPromptShapesAndNonNilSections(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# prompt shapes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDir := t.TempDir()

	assertNonNilEmptySections := func(t *testing.T, sess *Session) {
		t.Helper()
		opts := sess.GetSystemPromptOptions()
		if opts.Sections == nil {
			t.Fatal("GetSystemPromptOptions().Sections is nil while remote; violates NormalizeBuildSystemPromptOptions")
		}
		if len(*opts.Sections) != 0 {
			t.Fatalf("expected empty Sections while remote, got %+v", *opts.Sections)
		}
		// Dereferencing *opts.Sections must match extension mutation convention without panicking.
		copied := append(ai.OrderedSections(nil), *opts.Sections...)
		if len(copied) != 0 {
			t.Fatalf("unexpected copied sections: %+v", copied)
		}
	}

	t.Run("default SDK prompt", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> initially in default SDK prompt")
		}
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> removed while remote")
		}
		assertNonNilEmptySections(t, sess)

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> restored on disconnect")
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 || (*opts.Sections)[0].Name != "project" {
			t.Fatalf("expected non-nil restored project section, got %+v", opts.Sections)
		}
	})

	t.Run("CLI-style SystemPromptSections with SystemPromptResources", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
			Project:   prompts.SessionProjectSnapshot(cwd, false),
		})
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:             true,
			ResourceLoader:        NoResources,
			SystemPromptSections:  sections,
			SystemPromptResources: &SystemPromptResources{},
			SkipDocsearchWarm:     true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		if strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> removed while remote")
		}
		assertNonNilEmptySections(t, sess)

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !strings.Contains(sess.SystemPrompt(), "<project>") {
			t.Fatal("expected <project> restored on disconnect")
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 || (*opts.Sections)[0].Name != "project" {
			t.Fatalf("expected restored project section in options, got %+v", opts.Sections)
		}
	})

	t.Run("structured SystemPromptSections without SystemPromptResources restores project losslessly", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		customProject := "<project>\nCUSTOM_LOCAL_SNAPSHOT_MARKER\n</project>"
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
		})
		sections = append(sections, ai.PromptSection{Name: "project", Value: &customProject})
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: sections,
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if sess.buildsRunPromptWhole() || !sess.structuredSystemPrompt {
			t.Fatalf("expected structured non-whole prompt, got structured=%v whole=%v", sess.structuredSystemPrompt, sess.buildsRunPromptWhole())
		}
		if !strings.Contains(sess.SystemPrompt(), "CUSTOM_LOCAL_SNAPSHOT_MARKER") {
			t.Fatal("expected initial custom <project> section present")
		}

		// Connect and reconnect while remote; saved project section must survive repeated remote calls.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		sess.OnRemoteStateChanged()
		if strings.Contains(sess.SystemPrompt(), "<project>") || strings.Contains(sess.SystemPrompt(), "CUSTOM_LOCAL_SNAPSHOT_MARKER") {
			t.Fatalf("expected <project> removed while remote, got %q", sess.SystemPrompt())
		}
		assertNonNilEmptySections(t, sess)

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !strings.Contains(sess.SystemPrompt(), "CUSTOM_LOCAL_SNAPSHOT_MARKER") {
			t.Fatalf("expected original custom <project> section restored losslessly on disconnect, got %q", sess.SystemPrompt())
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 {
			t.Fatalf("expected non-nil local sections in options after disconnect, got %+v", opts.Sections)
		}
	})

	t.Run("custom opaque SystemPrompt stays unchanged and Sections non-nil", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		const opaquePrompt = "OPAQUE_CUSTOM_PROMPT_BASELINE"
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SystemPrompt:      opaquePrompt,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if sess.SystemPrompt() != opaquePrompt {
			t.Fatalf("initial opaque prompt = %q, want %q", sess.SystemPrompt(), opaquePrompt)
		}
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		if sess.SystemPrompt() != opaquePrompt {
			t.Fatalf("opaque prompt mutated while remote: %q", sess.SystemPrompt())
		}
		assertNonNilEmptySections(t, sess)

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if sess.SystemPrompt() != opaquePrompt {
			t.Fatalf("opaque prompt mutated on disconnect: %q", sess.SystemPrompt())
		}
		if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 {
			t.Fatalf("expected non-nil local sections after disconnect, got %+v", opts.Sections)
		}
	})
}

// µPi: guards Defect B — re-entrant SubscribeChecks connect+disable never clobbers SetChecksEnabled(false),
// slow lazy InitCheckers racing with remote connect/disconnect preserves enable, and direct
// BackgroundChecks().SetEnabled(false) while local stays disabled across remote round-trip.
func TestM3bRemoteChecksReentrantAndLazyInit(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")

	t.Run("reentrant SubscribeChecks connect and SetChecksEnabled(false) inside SetChecksEnabled(true)", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "off")
		cwd := t.TempDir()
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		var triggered atomic.Bool
		unsub := sess.SubscribeChecks(func(ChecksSnapshot) {
			if !triggered.CompareAndSwap(false, true) {
				return
			}
			if _, connErr := sess.Remote().Connect("hostA:" + remoteDir); connErr != nil {
				t.Errorf("reentrant Connect: %v", connErr)
				return
			}
			sess.OnRemoteStateChanged()
			snap := sess.SetChecksEnabled(false)
			if snap.Enabled {
				t.Errorf("expected checks disabled while remote, got %+v", snap)
			}
		})
		defer unsub()

		snap := sess.SetChecksEnabled(true)
		if !triggered.Load() {
			t.Fatal("expected SubscribeChecks callback to fire during SetChecksEnabled(true)")
		}
		if snap.Enabled || sess.ChecksEnabled() {
			t.Fatalf("expected checks disabled while remote after reentrant connect+disable, snap=%+v enabled=%v", snap, sess.ChecksEnabled())
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
			t.Fatalf("explicit SetChecksEnabled(false) while remote was clobbered after disconnect (ChecksEnabled=%v, bg=%v)",
				sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
		}
	})

	t.Run("reentrant SubscribeChecks connect and SetChecksEnabled(false) inside disconnect OnRemoteStateChanged", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "json")
		cwd := t.TempDir()
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		var triggered atomic.Bool
		unsub := sess.SubscribeChecks(func(ChecksSnapshot) {
			if !triggered.CompareAndSwap(false, true) {
				return
			}
			if _, connErr := sess.Remote().Connect("hostB:" + remoteDir); connErr != nil {
				t.Errorf("reentrant reconnect: %v", connErr)
				return
			}
			sess.OnRemoteStateChanged()
			sess.SetChecksEnabled(false)
		})
		defer unsub()

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !triggered.Load() {
			t.Fatal("expected SubscribeChecks callback to fire during disconnect restore")
		}
		if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
			t.Fatalf("expected checks paused while reconnected remote, enabled=%v bg=%v",
				sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
			t.Fatalf("explicit SetChecksEnabled(false) inside disconnect callback was clobbered after second disconnect (ChecksEnabled=%v, bg=%v)",
				sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
		}
	})

	t.Run("slow lazy InitCheckers during SetChecksEnabled(true) racing with remote connect and disconnect converges to enabled", func(t *testing.T) {
		cwd := t.TempDir()
		remoteDir := t.TempDir()

		initStarted := make(chan struct{})
		releaseInit := make(chan struct{})
		var initCalls atomic.Int32
		bc := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
			CWD:      cwd,
			Disabled: true,
			InitCheckers: func() []checks.Checker {
				initCalls.Add(1)
				close(initStarted)
				<-releaseInit
				return []checks.Checker{stubCheckerM3b{name: "stub"}}
			},
		})

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			bc.Dispose()
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			BackgroundChecks:  bc,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			bc.Dispose()
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		var g1Snap ChecksSnapshot
		g1Done := make(chan struct{})
		go func() {
			defer close(g1Done)
			g1Snap = sess.SetChecksEnabled(true)
		}()

		select {
		case <-initStarted:
		case <-time.After(3 * time.Second):
			close(releaseInit)
			t.Fatal("timed out waiting for slow InitCheckers to start")
		}

		// Connect remote and pause checks while G1 is blocked inside InitCheckers.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			close(releaseInit)
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		// Disconnect remote concurrently with releasing InitCheckers.
		sess.Remote().Disconnect()
		disconnectDone := make(chan struct{})
		go func() {
			defer close(disconnectDone)
			sess.OnRemoteStateChanged()
		}()
		time.Sleep(15 * time.Millisecond)
		close(releaseInit)

		<-g1Done
		<-disconnectDone

		if !g1Snap.Enabled || !sess.ChecksEnabled() || !sess.BackgroundChecks().Enabled() {
			t.Fatalf("lost enable across slow lazy InitCheckers + connect/disconnect: g1Snap=%+v ChecksEnabled=%v bg=%v",
				g1Snap, sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
		}
		if got := initCalls.Load(); got != 1 {
			t.Fatalf("InitCheckers calls = %d, want 1", got)
		}
	})

	t.Run("direct BackgroundChecks.SetEnabled(false) while local stays disabled after remote round-trip", func(t *testing.T) {
		t.Setenv("PI_CHECKS", "json")
		cwd := t.TempDir()
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if !sess.ChecksEnabled() {
			t.Fatal("expected initial checks enabled")
		}
		sess.BackgroundChecks().SetEnabled(false)
		if sess.ChecksEnabled() {
			t.Fatal("expected checks disabled after direct BackgroundChecks().SetEnabled(false)")
		}

		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
			t.Fatalf("expected direct local disable preserved after remote round-trip, enabled=%v bg=%v",
				sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
		}
	})
}

// µPi: guards Defect B under concurrent -race stress — racing SetChecksEnabled(true/false)
// against Connect/Disconnect + OnRemoteStateChanged converges cleanly with zero races or leaks.
func TestM3bRemoteChecksConcurrentStorm(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "json")

	cwd := t.TempDir()
	remoteDir := t.TempDir()
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()

	sess, err := NewSession(svcs, SessionOptions{
		NoSession:         true,
		ResourceLoader:    NoResources,
		SkipDocsearchWarm: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	unsub := sess.SubscribeChecks(func(ChecksSnapshot) {
		_ = sess.ChecksEnabled()
		_ = sess.ChecksBusy()
	})
	defer unsub()

	// Phase 1: monotonic enabled storm (nobody ever calls SetChecksEnabled(false)) -> quiesced local MUST be ON.
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range 25 {
			if i%2 == 0 {
				_, _ = sess.Remote().Connect("hostA:" + remoteDir)
			} else {
				sess.Remote().Disconnect()
			}
			sess.OnRemoteStateChanged()
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			sess.OnRemoteStateChanged()
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			_ = sess.SetChecksEnabled(true)
		}
	}()
	wg.Wait()

	sess.Remote().Disconnect()
	sess.OnRemoteStateChanged()
	if !sess.ChecksEnabled() || !sess.BackgroundChecks().Enabled() {
		t.Fatalf("monotonic enabled storm left local checks OFF: ChecksEnabled=%v bg=%v",
			sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
	}

	// Phase 2: mixed SetChecksEnabled(true/false) storm -> quiesce remote (OFF), then local with final intent.
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := range 20 {
			if i%2 == 0 {
				_, _ = sess.Remote().Connect("hostA:" + remoteDir)
			} else {
				sess.Remote().Disconnect()
			}
			sess.OnRemoteStateChanged()
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 40 {
			_ = sess.SetChecksEnabled(i%2 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			_ = sess.ChecksSnapshot()
			_ = sess.ChecksEnabled()
		}
	}()
	go func() {
		defer wg.Done()
		for range 30 {
			sess.OnRemoteStateChanged()
		}
	}()
	wg.Wait()

	if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
		t.Fatal(err)
	}
	sess.OnRemoteStateChanged()
	if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
		t.Fatalf("quiesced remote must keep checks OFF: ChecksEnabled=%v bg=%v",
			sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
	}

	sess.SetChecksEnabled(false)
	sess.Remote().Disconnect()
	sess.OnRemoteStateChanged()
	if sess.ChecksEnabled() || sess.BackgroundChecks().Enabled() {
		t.Fatalf("quiesced local after SetChecksEnabled(false) must stay OFF: ChecksEnabled=%v bg=%v",
			sess.ChecksEnabled(), sess.BackgroundChecks().Enabled())
	}

	snap := sess.SetChecksEnabled(true)
	if !snap.Enabled || !sess.ChecksEnabled() {
		t.Fatalf("quiesced local after SetChecksEnabled(true) must be ON: snap=%+v enabled=%v", snap, sess.ChecksEnabled())
	}
}

// µPi: guards Defect C — concurrent multi-goroutine Session.Close() runs WorkflowController.Dispose()
// exactly once without deadlock and completes strictly before backgroundJobs.KillAll() (which runs once).
func TestM3bConcurrentCloseWorkflowDisposeOrder(t *testing.T) {
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()

	var shutdownCalls atomic.Int32
	runner := inproc.NewRunner([]extension.Extension{{
		Handlers: map[string][]extension.HandlerFn{
			"session_shutdown": {func(...any) (any, error) {
				shutdownCalls.Add(1)
				return nil, nil
			}},
		},
	}}, cwd)

	sess, err := NewSession(svcs, SessionOptions{
		NoSession:         true,
		ResourceLoader:    NoResources,
		Runner:            runner,
		SkipDocsearchWarm: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var order []string
	record := func(ev string) {
		mu.Lock()
		order = append(order, ev)
		mu.Unlock()
	}

	var jobHandle *jobs.JobHandle
	jobHandle = sess.BackgroundJobs().Add(jobs.JobSpec{
		Command: "concurrent-close-orchestrator",
		CWD:     cwd,
		Kind:    jobs.KindSubagent,
		Kill: func() {
			record("kill_job")
			jobHandle.End(jobs.StatusKilled, nil, "")
		},
	}, time.Now())

	disposeEntered := make(chan struct{})
	releaseDispose := make(chan struct{})
	ctrl := &mockWorkflowControllerM3b{}
	ctrl.onDispose = func() {
		record("dispose_start")
		// Must not deadlock on workflowCtrlMu.
		if got := sess.WorkflowController(); got != nil {
			t.Errorf("expected WorkflowController() == nil during Dispose, got %v", got)
		}
		close(disposeEntered)
		<-releaseDispose
		record("dispose_end")
	}
	sess.SetWorkflowController(ctrl)

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			if closeErr := sess.Close(); closeErr != nil {
				t.Errorf("concurrent Close failed: %v", closeErr)
			}
		}()
	}
	close(start)

	select {
	case <-disposeEntered:
	case <-time.After(3 * time.Second):
		close(releaseDispose)
		t.Fatal("timed out waiting for Dispose to enter")
	}
	// Give the other 7 Close() goroutines time to contend before Dispose completes.
	time.Sleep(30 * time.Millisecond)
	close(releaseDispose)
	wg.Wait()

	ctrl.mu.Lock()
	calls := ctrl.disposeCalls
	ctrl.mu.Unlock()
	if calls != 1 {
		t.Fatalf("WorkflowController.Dispose calls = %d, want 1", calls)
	}
	mu.Lock()
	gotOrder := slices.Clone(order)
	mu.Unlock()
	wantOrder := []string{"dispose_start", "dispose_end", "kill_job"}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("concurrent Close teardown order = %v, want %v", gotOrder, wantOrder)
	}
	if got := shutdownCalls.Load(); got != 0 {
		t.Fatalf("Session.Close() emitted session_shutdown %d times, want 0", got)
	}
}

// µPi: guards Defect D and F-05 — nil, zero-value, and partial *Session receivers never panic.
func TestM3bNilZeroAndPartialReceiverSafety(t *testing.T) {
	writeFakeSSHM3b(t)

	checkReceiver := func(t *testing.T, name string, s *Session) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			s.OnRemoteStateChanged()
			s.OnCompactionSettingsChanged()
			_ = s.BackgroundChecks()
			_ = s.ChecksEnabled()
			_ = s.ChecksBusy()
			snap := s.ChecksSnapshot()
			if snap.Diagnostics == nil {
				t.Fatal("expected non-nil Diagnostics slice from ChecksSnapshot")
			}
			setSnap := s.SetChecksEnabled(true)
			if setSnap.Diagnostics == nil {
				t.Fatal("expected non-nil Diagnostics slice from SetChecksEnabled(true)")
			}
			setSnapOff := s.SetChecksEnabled(false)
			if setSnapOff.Diagnostics == nil {
				t.Fatal("expected non-nil Diagnostics slice from SetChecksEnabled(false)")
			}
			unsub := s.SubscribeChecks(func(ChecksSnapshot) {})
			unsub()
		})
	}

	var nilSess *Session
	checkReceiver(t, "nil_session", nilSess)
	checkReceiver(t, "zero_value_session", &Session{})

	activeMgr := remote.NewManager(t.TempDir())
	if _, err := activeMgr.Connect("hostA:" + t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer activeMgr.Disconnect()

	bareAgent, err := agent.NewAgent(agent.AgentOptions{
		StreamFn: func(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	bareAgent.SetTools([]agent.AgentTool{&fakeTool{name: "grep"}})
	checkReceiver(t, "partial_agent_and_active_remoteMgr", &Session{
		agent:     bareAgent,
		remoteMgr: activeMgr,
	})
	checkReceiver(t, "partial_active_remoteMgr_only", &Session{
		remoteMgr: activeMgr,
	})

	bc := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      t.TempDir(),
		Checkers: []checks.Checker{stubCheckerM3b{name: "stub"}},
	})
	defer bc.Dispose()
	checkReceiver(t, "partial_backgroundChecks_and_active_remoteMgr", &Session{
		backgroundChecks: bc,
		remoteMgr:        activeMgr,
	})
}

// µPi: guards Defect F — Session.NavigateTree while remote is active suppresses local-only tools
// restored from the navigated branch immediately and restores the navigated branch's local tools on /remote off.
func TestM3bNavigateTreeWhileRemote(t *testing.T) {
	writeFakeSSHM3b(t)
	isolateDocsearchEnv(t)
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	populateLargeProject(t, cwd)
	remoteDir := t.TempDir()

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svcs.Close()

	sess, err := NewSession(svcs, SessionOptions{
		Model:             fakeModel(),
		NoSession:         true,
		ResourceLoader:    NoResources,
		SkipDocsearchWarm: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	// Turn 1: branch with grep + project_search active.
	sess.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "grep", "project_search"})
	if _, err := sess.Send(t.Context(), "turn with grep and project_search"); err != nil {
		t.Fatal(err)
	}
	var turn1AssistantID string
	var firstEntryBeforeSystem string
	for _, entry := range sess.Entries() {
		if firstEntryBeforeSystem == "" && entry.Base().Type != "message" {
			firstEntryBeforeSystem = entry.Base().ID
		}
		if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
			turn1AssistantID = entry.Base().ID
			break
		}
	}
	if turn1AssistantID == "" {
		t.Fatal("expected assistant entry for turn 1")
	}

	// Turn 2: branch with only read + bash (no local-only tools).
	sess.SetActiveToolsByName([]string{"read", "bash"})
	if _, err := sess.Send(t.Context(), "turn with read and bash only"); err != nil {
		t.Fatal(err)
	}
	var turn2AssistantID string
	for _, entry := range sess.Entries() {
		if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
			turn2AssistantID = entry.Base().ID
		}
	}
	if turn2AssistantID == "" || turn2AssistantID == turn1AssistantID {
		t.Fatalf("expected distinct assistant entry for turn 2, got %q", turn2AssistantID)
	}

	// Turn 3: branch with find active (different local-only tool than turn 1).
	sess.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "find"})
	if _, err := sess.Send(t.Context(), "turn with find"); err != nil {
		t.Fatal(err)
	}

	// Connect remote -> suppresses find (saving [find]).
	if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
		t.Fatal(err)
	}
	sess.OnRemoteStateChanged()
	if slices.Contains(sess.ActiveToolNames(), "find") {
		t.Fatalf("expected find suppressed while remote, got %v", sess.ActiveToolNames())
	}

	// Navigate while remote to turn 1 (which declared grep + project_search):
	// both must stay suppressed while remote, and replace saved local tools with [grep, project_search].
	if _, err := sess.NavigateTree(t.Context(), turn1AssistantID, NavigateTreeOptions{}); err != nil {
		t.Fatalf("NavigateTree to turn 1 while remote: %v", err)
	}
	for _, forbidden := range []string{"grep", "find", "ls", "project_search"} {
		if slices.Contains(sess.ActiveToolNames(), forbidden) {
			t.Fatalf("NavigateTree while remote leaked local tool %q: active=%v", forbidden, sess.ActiveToolNames())
		}
	}
	if strings.Contains(sess.SystemPrompt(), "<project>") {
		t.Fatal("expected <project> still omitted after NavigateTree while remote")
	}

	// Navigate while remote to pre-system entry (no system messages on branch): keeps saved [grep, project_search].
	if firstEntryBeforeSystem != "" {
		if _, err := sess.NavigateTree(t.Context(), firstEntryBeforeSystem, NavigateTreeOptions{}); err != nil {
			t.Fatalf("NavigateTree to pre-system entry while remote: %v", err)
		}
		for _, forbidden := range []string{"grep", "find", "ls", "project_search"} {
			if slices.Contains(sess.ActiveToolNames(), forbidden) {
				t.Fatalf("NavigateTree to pre-system entry leaked local tool %q: active=%v", forbidden, sess.ActiveToolNames())
			}
		}
	}

	// Disconnect -> restores turn 1's local tools (grep + project_search), NOT stale turn 3's find.
	sess.Remote().Disconnect()
	sess.OnRemoteStateChanged()
	restored1 := sess.ActiveToolNames()
	if !slices.Contains(restored1, "grep") || !slices.Contains(restored1, "project_search") {
		t.Fatalf("expected grep and project_search restored after disconnect, got %v", restored1)
	}
	if slices.Contains(restored1, "find") {
		t.Fatalf("expected stale pre-navigation tool find NOT restored, got %v", restored1)
	}

	// Re-connect remote, navigate to turn 2 (read+bash only, no local tools), then disconnect:
	// must NOT resurrect grep or project_search from the previous branch.
	if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
		t.Fatal(err)
	}
	sess.OnRemoteStateChanged()
	if _, err := sess.NavigateTree(t.Context(), turn2AssistantID, NavigateTreeOptions{}); err != nil {
		t.Fatalf("NavigateTree to turn 2 while remote: %v", err)
	}
	for _, forbidden := range []string{"grep", "find", "ls", "project_search"} {
		if slices.Contains(sess.ActiveToolNames(), forbidden) {
			t.Fatalf("NavigateTree to turn 2 while remote leaked local tool %q: active=%v", forbidden, sess.ActiveToolNames())
		}
	}
	sess.Remote().Disconnect()
	sess.OnRemoteStateChanged()
	restored2 := sess.ActiveToolNames()
	for _, unexpected := range []string{"grep", "find", "ls", "project_search"} {
		if slices.Contains(restored2, unexpected) {
			t.Fatalf("disconnect after navigating to read+bash branch resurrected %q: active=%v", unexpected, restored2)
		}
	}
}

// µPi: guards F-05 startup --remote matrix — resumed transcripts with and without local tools,
// small projects (no spurious project_search on disconnect), and caller-supplied opts.BackgroundChecks.
func TestM3bStartupRemoteResumedSmallAndCustomChecks(t *testing.T) {
	writeFakeSSHM3b(t)

	t.Run("resumed transcript with local tools restores only transcript local tools on disconnect", func(t *testing.T) {
		isolateDocsearchEnv(t)
		t.Setenv("PI_CHECKS", "off")
		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()
		sessionDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		// Seed a persisted session whose transcript declares grep (and NOT project_search).
		seed, err := NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			SessionDir:        sessionDir,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		seed.SetActiveToolsByName([]string{"read", "bash", "edit", "write", "grep"})
		if _, err := seed.Send(t.Context(), "seed with grep only"); err != nil {
			_ = seed.Close()
			t.Fatal(err)
		}
		resumePath := seed.Path()
		if err := seed.Close(); err != nil {
			t.Fatal(err)
		}

		resumed, err := NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			ResumePath:        resumePath,
			SessionDir:        sessionDir,
			ResourceLoader:    NoResources,
			RemoteTarget:      "hostA:" + remoteDir,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatalf("NewSession ResumePath + RemoteTarget: %v", err)
		}
		defer func() { _ = resumed.Close() }()

		if slices.Contains(resumed.ActiveToolNames(), "grep") || slices.Contains(resumed.ActiveToolNames(), "project_search") {
			t.Fatalf("expected local tools suppressed at remote resume startup, got %v", resumed.ActiveToolNames())
		}

		resumed.Remote().Disconnect()
		resumed.OnRemoteStateChanged()
		after := resumed.ActiveToolNames()
		if !slices.Contains(after, "grep") {
			t.Fatalf("expected resumed transcript tool grep restored on disconnect, got %v", after)
		}
		if slices.Contains(after, "project_search") {
			t.Fatalf("expected project_search NOT resurrected when resumed transcript excluded it, got %v", after)
		}
	})

	t.Run("resumed transcript without local tools does not resurrect local tools on disconnect", func(t *testing.T) {
		isolateDocsearchEnv(t)
		t.Setenv("PI_CHECKS", "off")
		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()
		sessionDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		seed, err := NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			SessionDir:        sessionDir,
			ResourceLoader:    NoResources,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		seed.SetActiveToolsByName([]string{"read", "bash"})
		if _, err := seed.Send(t.Context(), "seed with read and bash only"); err != nil {
			_ = seed.Close()
			t.Fatal(err)
		}
		resumePath := seed.Path()
		if err := seed.Close(); err != nil {
			t.Fatal(err)
		}

		resumed, err := NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			ResumePath:        resumePath,
			SessionDir:        sessionDir,
			ResourceLoader:    NoResources,
			RemoteTarget:      "hostA:" + remoteDir,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatalf("NewSession ResumePath + RemoteTarget (no local tools): %v", err)
		}
		defer func() { _ = resumed.Close() }()

		resumed.Remote().Disconnect()
		resumed.OnRemoteStateChanged()
		after := resumed.ActiveToolNames()
		for _, unexpected := range []string{"grep", "find", "ls", "project_search"} {
			if slices.Contains(after, unexpected) {
				t.Fatalf("unexpected local tool %q resurrected on disconnect: %v", unexpected, after)
			}
		}
	})

	t.Run("small project startup remote does not activate project_search on disconnect", func(t *testing.T) {
		isolateDocsearchEnv(t)
		t.Setenv("PI_CHECKS", "off")
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !docsearch.IsSmallProject(cwd) {
			t.Fatal("expected test cwd to be classified as a small project")
		}
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			RemoteTarget:      "hostA:" + remoteDir,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if slices.Contains(sess.ActiveToolNames(), "project_search") {
			t.Fatalf("small project must not activate project_search after /remote off, got %v", sess.ActiveToolNames())
		}
	})

	t.Run("caller-supplied opts.BackgroundChecks paused at remote startup and restored on disconnect", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		cwd := t.TempDir()
		remoteDir := t.TempDir()

		customBC := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
			CWD:      cwd,
			Checkers: []checks.Checker{stubCheckerM3b{name: "custom-stub"}},
		})
		if !customBC.Enabled() {
			customBC.Dispose()
			t.Fatal("expected custom BackgroundChecks enabled before NewSession")
		}

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			customBC.Dispose()
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:         true,
			ResourceLoader:    NoResources,
			BackgroundChecks:  customBC,
			RemoteTarget:      "hostA:" + remoteDir,
			SkipDocsearchWarm: true,
		})
		if err != nil {
			customBC.Dispose()
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if sess.ChecksEnabled() || customBC.Enabled() {
			t.Fatalf("expected caller-supplied BackgroundChecks paused while remote, ChecksEnabled=%v bc=%v",
				sess.ChecksEnabled(), customBC.Enabled())
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		if !sess.ChecksEnabled() || !customBC.Enabled() || !customBC.Runs("custom-stub") {
			t.Fatalf("expected caller-supplied BackgroundChecks restored after disconnect, ChecksEnabled=%v bc=%v",
				sess.ChecksEnabled(), customBC.Enabled())
		}
	})
}

// µPi: guards Iteration 3 Defect Family 1 — SetSystemPromptSections while remote clears/re-syncs
// remoteSavedProjectSection (Cases 3b, 3c, 3d), never leaks <project> to concurrent readers while remote,
// and startup --remote with caller-supplied SystemPromptSections suppresses and restores <project> cleanly.
func TestM3bSetSystemPromptSectionsWhileRemoteAndStartup(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# iter3 prompt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteA := t.TempDir()
	remoteB := t.TempDir()

	buildStructuredSections := func(projectMarker, noteMarker string) ai.OrderedSections {
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
		})
		if projectMarker != "" {
			proj := "<project>\n" + projectMarker + "\n</project>"
			sections = append(sections, ai.PromptSection{Name: "project", Value: &proj})
		}
		if noteMarker != "" {
			note := "<custom_note>\n" + noteMarker + "\n</custom_note>"
			sections = append(sections, ai.PromptSection{Name: "custom_note", Value: &note})
		}
		return sections
	}

	assertRemoteNoProject := func(t *testing.T, sess *Session, forbidden ...string) {
		t.Helper()
		prompt := sess.SystemPrompt()
		if strings.Contains(prompt, "<project>") {
			t.Fatalf("expected <project> suppressed while remote, got %q", prompt)
		}
		for _, bad := range forbidden {
			if strings.Contains(prompt, bad) {
				t.Fatalf("expected %q suppressed while remote, got %q", bad, prompt)
			}
		}
		opts := sess.GetSystemPromptOptions()
		if opts.Sections == nil || len(*opts.Sections) != 0 {
			t.Fatalf("expected non-nil empty GetSystemPromptOptions().Sections while remote, got %+v", opts.Sections)
		}
		if strings.Contains(opts.CustomPrompt, "<project>") {
			t.Fatalf("expected GetSystemPromptOptions().CustomPrompt not to leak <project> while remote, got %q", opts.CustomPrompt)
		}
	}

	t.Run("Case3b_SetSystemPromptSections_without_project_while_remote_does_not_resurrect_old_project", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: buildStructuredSections("OLD_DISCARDED_PROJECT", "V1"),
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		assertRemoteNoProject(t, sess, "OLD_DISCARDED_PROJECT")

		// Replace prompt while remote with sections intentionally omitting <project>.
		sess.SetSystemPromptSections(buildStructuredSections("", "V2_NO_PROJECT"))
		assertRemoteNoProject(t, sess, "OLD_DISCARDED_PROJECT")
		if !strings.Contains(sess.SystemPrompt(), "V2_NO_PROJECT") {
			t.Fatalf("expected replacement note V2_NO_PROJECT while remote, got %q", sess.SystemPrompt())
		}

		// Disconnect must NOT resurrect OLD_DISCARDED_PROJECT.
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		after := sess.SystemPrompt()
		if strings.Contains(after, "OLD_DISCARDED_PROJECT") || strings.Contains(after, "<project>") {
			t.Fatalf("Case 3b: /remote off resurrected stale project section: %q", after)
		}
		if !strings.Contains(after, "V2_NO_PROJECT") {
			t.Fatalf("Case 3b: lost replacement note V2_NO_PROJECT on /remote off: %q", after)
		}
	})

	t.Run("Case3c_SetSystemPromptSections_with_new_project_while_remote_and_direct_disconnect", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: buildStructuredSections("OLD_PROJECT_V1", "V1"),
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		assertRemoteNoProject(t, sess, "OLD_PROJECT_V1")

		// Concurrently poll SystemPrompt() while replacing sections with NEW_PROJECT_V2 while remote
		// to verify zero transient leak window.
		stopReader := make(chan struct{})
		var leaked atomic.Bool
		var readerWG sync.WaitGroup
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stopReader:
					return
				default:
				}
				p := sess.SystemPrompt()
				if strings.Contains(p, "<project>") || strings.Contains(p, "NEW_PROJECT_V2") || strings.Contains(p, "OLD_PROJECT_V1") {
					leaked.Store(true)
				}
			}
		}()

		var lastSections ai.OrderedSections
		for range 30 {
			lastSections = buildStructuredSections("NEW_PROJECT_V2", "V2")
			sess.SetSystemPromptSections(lastSections)
			// Mutate caller's section value pointer after the call to verify deep-copy isolation.
			for i := range lastSections {
				if lastSections[i].Name == "project" && lastSections[i].Value != nil {
					*lastSections[i].Value = "<project>\nCALLER_MUTATED_AFTER_SET\n</project>"
				}
			}
		}
		close(stopReader)
		readerWG.Wait()

		if leaked.Load() {
			t.Fatal("Case 3c: concurrent SystemPrompt() reader observed <project> leak during SetSystemPromptSections while remote")
		}
		assertRemoteNoProject(t, sess, "NEW_PROJECT_V2", "OLD_PROJECT_V1", "CALLER_MUTATED_AFTER_SET")
		if !strings.Contains(sess.SystemPrompt(), "V2") {
			t.Fatalf("expected V2 note while remote, got %q", sess.SystemPrompt())
		}

		// Direct /remote off must restore NEW_PROJECT_V2 (never OLD_PROJECT_V1 or mutated caller memory).
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		after := sess.SystemPrompt()
		if !strings.Contains(after, "NEW_PROJECT_V2") {
			t.Fatalf("Case 3c: expected NEW_PROJECT_V2 restored on /remote off, got %q", after)
		}
		if strings.Contains(after, "OLD_PROJECT_V1") || strings.Contains(after, "CALLER_MUTATED_AFTER_SET") {
			t.Fatalf("Case 3c: stale or aliased project clobbered NEW_PROJECT_V2 on /remote off: %q", after)
		}
	})

	t.Run("Case3d_SetSystemPromptSections_with_new_project_while_remote_survives_reconnect_then_off", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: buildStructuredSections("OLD_PROJECT_V1", "V1"),
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		sess.SetSystemPromptSections(buildStructuredSections("NEW_PROJECT_V2", "V2"))
		assertRemoteNoProject(t, sess, "NEW_PROJECT_V2", "OLD_PROJECT_V1")

		// Reconnect to hostB while remote; NEW_PROJECT_V2 must stay saved (not overwritten by OLD_PROJECT_V1).
		if _, err := sess.Remote().Connect("hostB:" + remoteB); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()
		assertRemoteNoProject(t, sess, "NEW_PROJECT_V2", "OLD_PROJECT_V1")

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		after := sess.SystemPrompt()
		if !strings.Contains(after, "NEW_PROJECT_V2") {
			t.Fatalf("Case 3d: expected NEW_PROJECT_V2 restored after reconnect+off, got %q", after)
		}
		if strings.Contains(after, "OLD_PROJECT_V1") {
			t.Fatalf("Case 3d: stale OLD_PROJECT_V1 clobbered NEW_PROJECT_V2 after reconnect+off: %q", after)
		}
	})

	t.Run("bare_Connect_then_SetSystemPromptSections_then_Disconnect_and_OnRemoteStateChanged_restores_project", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: buildStructuredSections("INITIAL_V1", "V1"),
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		// Bare Connect (without OnRemoteStateChanged) -> SetSystemPromptSections strips and saves BARE_V2.
		if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
			t.Fatal(err)
		}
		sess.SetSystemPromptSections(buildStructuredSections("BARE_V2", "V2"))
		assertRemoteNoProject(t, sess, "BARE_V2", "INITIAL_V1")

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		after := sess.SystemPrompt()
		if !strings.Contains(after, "BARE_V2") {
			t.Fatalf("expected BARE_V2 restored on disconnect after bare Connect + SetSystemPromptSections, got %q", after)
		}
	})

	t.Run("startup_remote_with_caller_SystemPromptSections_suppresses_and_restores_project", func(t *testing.T) {
		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		// Non-whole structured caller prompt with embedded <project>.
		sess, err := NewSession(svcs, SessionOptions{
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: buildStructuredSections("STARTUP_CALLER_PROJECT", "STARTUP_NOTE"),
			RemoteTarget:         "hostA:" + remoteA,
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		if sess.buildsRunPromptWhole() || !sess.structuredSystemPrompt {
			t.Fatalf("expected structured non-whole prompt, got structured=%v whole=%v", sess.structuredSystemPrompt, sess.buildsRunPromptWhole())
		}
		assertRemoteNoProject(t, sess, "STARTUP_CALLER_PROJECT")
		if !strings.Contains(sess.SystemPrompt(), "STARTUP_NOTE") {
			t.Fatalf("expected STARTUP_NOTE retained at remote startup, got %q", sess.SystemPrompt())
		}

		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		after := sess.SystemPrompt()
		if !strings.Contains(after, "STARTUP_CALLER_PROJECT") {
			t.Fatalf("expected STARTUP_CALLER_PROJECT restored on /remote off, got %q", after)
		}
		if !strings.Contains(after, "STARTUP_NOTE") {
			t.Fatalf("expected STARTUP_NOTE retained on /remote off, got %q", after)
		}

		// CLI-style caller SystemPromptSections + SystemPromptResources with embedded <project>.
		cliSess, err := NewSession(svcs, SessionOptions{
			NoSession:             true,
			ResourceLoader:        NoResources,
			SystemPromptSections:  buildStructuredSections("CLI_STARTUP_EMBEDDED", ""),
			SystemPromptResources: &SystemPromptResources{},
			RemoteTarget:          "hostA:" + remoteA,
			SkipDocsearchWarm:     true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cliSess.Close() }()

		assertRemoteNoProject(t, cliSess, "CLI_STARTUP_EMBEDDED")
		cliSess.Remote().Disconnect()
		cliSess.OnRemoteStateChanged()
		if !strings.Contains(cliSess.SystemPrompt(), "<project>") {
			t.Fatalf("expected local <project> restored for CLI-style startup remote session on /remote off, got %q", cliSess.SystemPrompt())
		}
	})
}

// µPi: guards Iteration 3 Defect Family 2 — applyTranscriptTools performs remote suppression and
// stale-state reconciliation atomically under loadout.applyMu -> toolRegistryMu so neither
// PrepareLoadout hooks (Window 1) nor concurrent ActiveToolNames() readers (Window 2) observe
// unsuppressed local tools while remote, and Disconnect() before or during NavigateTree (Cases 3e/3c)
// never resurrects stale pre-navigation branch tools.
func TestM3bNavigateTreeAtomicRemoteSuppressionAndStaleBranch(t *testing.T) {
	writeFakeSSHM3b(t)

	findAssistantEntryID := func(t *testing.T, sess *Session, skipIDs ...string) string {
		t.Helper()
		var id string
		for _, entry := range sess.Entries() {
			if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
				eid := entry.Base().ID
				if !slices.Contains(skipIDs, eid) {
					id = eid
				}
			}
		}
		if id == "" {
			t.Fatal("expected distinct assistant entry ID")
		}
		return id
	}

	t.Run("Window1_PrepareLoadout_and_Window2_ActiveToolNames_never_observe_local_tools_while_remote", func(t *testing.T) {
		isolateDocsearchEnv(t)
		t.Setenv("PI_CHECKS", "off")

		cwd := t.TempDir()
		populateLargeProject(t, cwd)
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		var sess *Session
		var hookCallsWhileRemote atomic.Int32
		var hookLeakMu sync.Mutex
		var hookLeakFirst []string
		var hookLeakCount int

		probeTool := extension.ToolDefinition{
			Name:        "probe_loadout",
			Label:       "probe_loadout",
			Description: "observes PrepareLoadout declared/callable tools",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
				return extension.AgentToolResult{}, nil
			},
			PrepareLoadout: func(loadout extension.ToolLoadout) *extension.ToolLoadoutChanges {
				if sess == nil || !sess.Remote().Active() {
					return nil
				}
				hookCallsWhileRemote.Add(1)
				var leaked []string
				for _, dt := range loadout.Declared {
					if isRemoteDisabledLocalTool(dt.Name) {
						leaked = append(leaked, "declared:"+dt.Name)
					}
				}
				for _, ct := range loadout.Callable {
					if isRemoteDisabledLocalTool(ct.Name) {
						leaked = append(leaked, "callable:"+ct.Name)
					}
				}
				if len(leaked) > 0 {
					hookLeakMu.Lock()
					hookLeakCount++
					if hookLeakFirst == nil {
						hookLeakFirst = leaked
					}
					hookLeakMu.Unlock()
				}
				return nil
			},
		}

		sess, err = NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			NoSession:         true,
			ResourceLoader:    NoResources,
			CustomTools:       []extension.ToolDefinition{probeTool},
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		// Seed Branch A with grep + project_search + probe_loadout.
		sess.SetActiveToolsByName([]string{"read", "bash", "grep", "project_search", "probe_loadout"})
		if _, err := sess.Send(t.Context(), "branch A"); err != nil {
			t.Fatal(err)
		}
		branchAID := findAssistantEntryID(t, sess)

		// Seed Branch B with find + probe_loadout.
		sess.SetActiveToolsByName([]string{"read", "bash", "find", "probe_loadout"})
		if _, err := sess.Send(t.Context(), "branch B"); err != nil {
			t.Fatal(err)
		}
		branchBID := findAssistantEntryID(t, sess, branchAID)

		// Connect remote on Branch B.
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		// Start concurrent ActiveToolNames() reader (Window 2) and concurrent OnRemoteStateChanged() caller.
		stop := make(chan struct{})
		var activeLeakMu sync.Mutex
		var activeLeakFirst []string
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				active := sess.ActiveToolNames()
				for _, name := range active {
					if isRemoteDisabledLocalTool(name) {
						activeLeakMu.Lock()
						if activeLeakFirst == nil {
							activeLeakFirst = slices.Clone(active)
						}
						activeLeakMu.Unlock()
						return
					}
				}
			}
		}()
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				sess.OnRemoteStateChanged()
			}
		}()

		const rounds = 20
		for i := range rounds {
			target := branchAID
			if i%2 == 1 {
				target = branchBID
			}
			if _, err := sess.NavigateTree(t.Context(), target, NavigateTreeOptions{}); err != nil {
				close(stop)
				wg.Wait()
				t.Fatalf("NavigateTree round %d failed: %v", i, err)
			}
		}
		// End on Branch A.
		if _, err := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{}); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("final NavigateTree to Branch A failed: %v", err)
		}
		close(stop)
		wg.Wait()

		if got := hookCallsWhileRemote.Load(); got == 0 {
			t.Fatal("expected PrepareLoadout hook to execute during NavigateTree while remote")
		}
		hookLeakMu.Lock()
		gotHookCount, gotHookFirst := hookLeakCount, slices.Clone(hookLeakFirst)
		hookLeakMu.Unlock()
		if gotHookCount > 0 {
			t.Fatalf("Window 1: PrepareLoadout observed unsuppressed local tools while remote (count=%d first=%v)", gotHookCount, gotHookFirst)
		}
		activeLeakMu.Lock()
		gotActiveFirst := slices.Clone(activeLeakFirst)
		activeLeakMu.Unlock()
		if len(gotActiveFirst) > 0 {
			t.Fatalf("Window 2: concurrent ActiveToolNames() observed unsuppressed local tools while remote: %v", gotActiveFirst)
		}

		// Disconnect must restore Branch A's grep + project_search, NOT Branch B's find.
		sess.Remote().Disconnect()
		sess.OnRemoteStateChanged()
		restored := sess.ActiveToolNames()
		if !slices.Contains(restored, "grep") || !slices.Contains(restored, "project_search") {
			t.Fatalf("expected Branch A local tools [grep project_search] restored, got %v", restored)
		}
		if slices.Contains(restored, "find") {
			t.Fatalf("stale Branch B tool find leaked onto Branch A: %v", restored)
		}
	})

	t.Run("Case3e_sequential_Disconnect_before_NavigateTree_then_OnRemoteStateChanged_clears_stale_branch_tools_and_restores_prompt", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "off")

		cwd := t.TempDir()
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		customProj := "<project>\nCASE3E_CUSTOM_PROJECT\n</project>"
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
		})
		sections = append(sections, ai.PromptSection{Name: "project", Value: &customProj})

		sess, err := NewSession(svcs, SessionOptions{
			Model:                fakeModel(),
			NoSession:            true,
			ResourceLoader:       NoResources,
			SystemPromptSections: sections,
			SkipDocsearchWarm:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		// Branch A declares [read, bash, grep].
		sess.SetActiveToolsByName([]string{"read", "bash", "grep"})
		if _, err := sess.Send(t.Context(), "branch A with grep"); err != nil {
			t.Fatal(err)
		}
		branchAID := findAssistantEntryID(t, sess)

		// Branch B declares [read, bash, find].
		sess.SetActiveToolsByName([]string{"read", "bash", "find"})
		if _, err := sess.Send(t.Context(), "branch B with find"); err != nil {
			t.Fatal(err)
		}

		// Connect remote on Branch B (saves remoteSavedLocalTools=[find] and remoteSavedProjectSection).
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		// Disconnect BEFORE OnRemoteStateChanged, then NavigateTree to Branch A, then OnRemoteStateChanged.
		sess.Remote().Disconnect()
		if _, err := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{}); err != nil {
			t.Fatalf("NavigateTree(BranchA) after Disconnect: %v", err)
		}
		sess.OnRemoteStateChanged()

		active := sess.ActiveToolNames()
		if !slices.Contains(active, "grep") {
			t.Fatalf("Case 3e: expected Branch A tool grep active, got %v", active)
		}
		if slices.Contains(active, "find") {
			t.Fatalf("Case 3e: stale Branch B tool find resurrected onto Branch A: %v", active)
		}
		if !strings.Contains(sess.SystemPrompt(), "CASE3E_CUSTOM_PROJECT") {
			t.Fatalf("Case 3e: expected custom <project> restored after Disconnect + NavigateTree + OnRemoteStateChanged, got %q", sess.SystemPrompt())
		}
	})

	t.Run("Case3c_concurrent_Disconnect_inside_NavigateTree_PrepareLoadout_never_resurrects_stale_branch_tool", func(t *testing.T) {
		t.Setenv("PI_DOCSEARCH", "off")
		t.Setenv("PI_CHECKS", "off")

		cwd := t.TempDir()
		remoteDir := t.TempDir()

		svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer svcs.Close()

		var sess *Session
		var armDisconnect atomic.Bool
		syncDone := make(chan struct{})
		var syncStarted atomic.Bool

		probeTool := extension.ToolDefinition{
			Name:        "probe_loadout2",
			Label:       "probe_loadout2",
			Description: "disconnects remote during NavigateTree PrepareLoadout",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
			Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
				return extension.AgentToolResult{}, nil
			},
			PrepareLoadout: func(extension.ToolLoadout) *extension.ToolLoadoutChanges {
				if sess != nil && armDisconnect.CompareAndSwap(true, false) {
					sess.Remote().Disconnect()
					syncStarted.Store(true)
					go func() {
						defer close(syncDone)
						sess.OnRemoteStateChanged()
					}()
					// Brief yield so the concurrent OnRemoteStateChanged contends on loadout.applyMu.
					time.Sleep(10 * time.Millisecond)
				}
				return nil
			},
		}

		sess, err = NewSession(svcs, SessionOptions{
			Model:             fakeModel(),
			NoSession:         true,
			ResourceLoader:    NoResources,
			CustomTools:       []extension.ToolDefinition{probeTool},
			SkipDocsearchWarm: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sess.Close() }()

		// Branch A: [read, bash, grep, probe_loadout2].
		sess.SetActiveToolsByName([]string{"read", "bash", "grep", "probe_loadout2"})
		if _, err := sess.Send(t.Context(), "branch A"); err != nil {
			t.Fatal(err)
		}
		branchAID := findAssistantEntryID(t, sess)

		// Branch B: [read, bash, find, probe_loadout2].
		sess.SetActiveToolsByName([]string{"read", "bash", "find", "probe_loadout2"})
		if _, err := sess.Send(t.Context(), "branch B"); err != nil {
			t.Fatal(err)
		}

		// Connect remote on Branch B (saves [find]).
		if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
			t.Fatal(err)
		}
		sess.OnRemoteStateChanged()

		armDisconnect.Store(true)
		if _, err := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{}); err != nil {
			t.Fatalf("NavigateTree(BranchA) with concurrent Disconnect: %v", err)
		}
		if !syncStarted.Load() {
			t.Fatal("expected PrepareLoadout hook to trigger Disconnect during NavigateTree")
		}
		select {
		case <-syncDone:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for concurrent OnRemoteStateChanged")
		}
		sess.OnRemoteStateChanged()

		active := sess.ActiveToolNames()
		if !slices.Contains(active, "grep") {
			t.Fatalf("Case 3c: expected Branch A tool grep restored, got %v", active)
		}
		if slices.Contains(active, "find") {
			t.Fatalf("Case 3c: stale Branch B tool find resurrected onto Branch A: %v", active)
		}
	})
}

// µPi: guards Iteration 4 Bug 1 (zero-hook torn prompt publication) — tight concurrent
// SystemPrompt() and GetSystemPromptOptions() pollers across connect/disconnect cycles with
// zero extensions/hooks never observe remote bash fallback rules alongside <project> or
// self-contradictory options (Sections=[] with CustomPrompt containing <project>).
func TestM3bZeroHookTornRemotePromptPublication(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# zero-hook torn prompt test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDir := t.TempDir()
	const remoteBashRule = "Use bash for file operations like ls, rg, find"

	cases := []struct {
		name      string
		cliStyle  bool
		markerStr string
	}{
		{name: "non_whole_structured_no_hooks", cliStyle: false, markerStr: "ZERO_HOOK_NON_WHOLE_PROJECT"},
		{name: "CLI_style_with_resources_no_hooks", cliStyle: true, markerStr: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()

			promptOpts := prompts.Options{
				Cwd:       cwd,
				Tools:     []string{"read", "bash", "grep"},
				ToolHints: prompts.DefaultToolSnippets(),
			}
			if tc.cliStyle {
				promptOpts.Project = prompts.SessionProjectSnapshot(cwd, false)
				if promptOpts.Project == "" {
					t.Fatal("expected non-empty local project snapshot")
				}
			}
			sections := prompts.BuildSystemPromptSections(promptOpts)
			if !tc.cliStyle {
				proj := "<project>\n" + tc.markerStr + "\n</project>"
				sections = append(sections, ai.PromptSection{Name: "project", Value: &proj})
			}

			sessOpts := SessionOptions{
				NoSession:            true,
				ResourceLoader:       NoResources,
				SystemPromptSections: sections,
				SkipDocsearchWarm:    true,
			}
			if tc.cliStyle {
				sessOpts.SystemPromptResources = &SystemPromptResources{}
			}
			sess, err := NewSession(svcs, sessOpts)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sess.Close() }()

			sess.SetActiveToolsByName([]string{"read", "bash", "grep"})
			initPrompt := sess.SystemPrompt()
			if !strings.Contains(initPrompt, "<project>") || strings.Contains(initPrompt, remoteBashRule) {
				t.Fatalf("unexpected initial local prompt: hasProject=%v hasRemoteRule=%v",
					strings.Contains(initPrompt, "<project>"), strings.Contains(initPrompt, remoteBashRule))
			}

			stop := make(chan struct{})
			var tornPromptCount atomic.Int64
			var tornOptsCount atomic.Int64
			var nilSectionsCount atomic.Int64
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					p := sess.SystemPrompt()
					if strings.Contains(p, remoteBashRule) && strings.Contains(p, "<project>") {
						tornPromptCount.Add(1)
					}
				}
			}()
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					opts := sess.GetSystemPromptOptions()
					if opts.Sections == nil {
						nilSectionsCount.Add(1)
						continue
					}
					if len(*opts.Sections) == 0 && strings.Contains(opts.CustomPrompt, "<project>") {
						tornOptsCount.Add(1)
					}
				}
			}()

			const cycles = 40
			for i := range cycles {
				if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
					close(stop)
					wg.Wait()
					t.Fatalf("cycle %d Connect: %v", i, err)
				}
				sess.OnRemoteStateChanged()
				if p := sess.SystemPrompt(); strings.Contains(p, "<project>") || !strings.Contains(p, remoteBashRule) {
					close(stop)
					wg.Wait()
					t.Fatalf("cycle %d remote prompt mismatch: hasProject=%v hasRemoteRule=%v",
						i, strings.Contains(p, "<project>"), strings.Contains(p, remoteBashRule))
				}

				sess.Remote().Disconnect()
				sess.OnRemoteStateChanged()
				if p := sess.SystemPrompt(); !strings.Contains(p, "<project>") || strings.Contains(p, remoteBashRule) {
					close(stop)
					wg.Wait()
					t.Fatalf("cycle %d local prompt mismatch: hasProject=%v hasRemoteRule=%v",
						i, strings.Contains(p, "<project>"), strings.Contains(p, remoteBashRule))
				}
			}

			close(stop)
			wg.Wait()

			if got := nilSectionsCount.Load(); got != 0 {
				t.Fatalf("%s: observed nil GetSystemPromptOptions().Sections %d times, want 0", tc.name, got)
			}
			if got := tornPromptCount.Load(); got != 0 {
				t.Fatalf("%s: observed torn SystemPrompt() (remote bash rule + <project>) %d times, want 0", tc.name, got)
			}
			if got := tornOptsCount.Load(); got != 0 {
				t.Fatalf("%s: observed torn GetSystemPromptOptions() (Sections=[] + CustomPrompt <project>) %d times, want 0", tc.name, got)
			}
		})
	}
}

// µPi: guards Iteration 4 Bug 1 (PrepareLoadout connect <project> leak) — during both
// OnRemoteStateChanged() connect and bare Connect() + NavigateTree, <project> is already
// stripped from SystemPrompt() and GetSystemPromptOptions().CustomPrompt before PrepareLoadout runs.
func TestM3bPrepareLoadoutRemoteConnectPromptAlreadyStripped(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# prepare loadout connect test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDir := t.TempDir()

	findLastAssistantID := func(t *testing.T, sess *Session, skip ...string) string {
		t.Helper()
		var id string
		for _, entry := range sess.Entries() {
			if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
				eid := entry.Base().ID
				if !slices.Contains(skip, eid) {
					id = eid
				}
			}
		}
		if id == "" {
			t.Fatal("expected assistant entry ID")
		}
		return id
	}

	buildInitialSections := func(cliStyle bool, marker string) ai.OrderedSections {
		promptOpts := prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "grep"},
			ToolHints: prompts.DefaultToolSnippets(),
		}
		if cliStyle {
			promptOpts.Project = prompts.SessionProjectSnapshot(cwd, false)
		}
		sections := prompts.BuildSystemPromptSections(promptOpts)
		if !cliStyle {
			proj := "<project>\n" + marker + "\n</project>"
			sections = append(sections, ai.PromptSection{Name: "project", Value: &proj})
		}
		return sections
	}

	for _, path := range []string{"OnRemoteStateChanged_connect", "bare_Connect_and_NavigateTree"} {
		for _, cliStyle := range []bool{false, true} {
			shape := "non_whole_structured"
			if cliStyle {
				shape = "CLI_style_with_resources"
			}
			t.Run(path+"/"+shape, func(t *testing.T) {
				svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}
				defer svcs.Close()

				var sess *Session
				var armed atomic.Bool
				var hookCalls atomic.Int32
				var observedPromptLeak atomic.Bool
				var observedCustomPromptLeak atomic.Bool
				var observedBadSections atomic.Bool
				var observedLocalToolLeak atomic.Bool

				probeTool := extension.ToolDefinition{
					Name:        "probe_connect_prompt",
					Label:       "probe_connect_prompt",
					Description: "checks SystemPrompt and GetSystemPromptOptions during connect PrepareLoadout",
					Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
					Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
						return extension.AgentToolResult{}, nil
					},
					PrepareLoadout: func(loadout extension.ToolLoadout) *extension.ToolLoadoutChanges {
						if sess == nil || !armed.Load() {
							return nil
						}
						hookCalls.Add(1)
						for _, dt := range loadout.Declared {
							if isRemoteDisabledLocalTool(dt.Name) {
								observedLocalToolLeak.Store(true)
							}
						}
						for _, ct := range loadout.Callable {
							if isRemoteDisabledLocalTool(ct.Name) {
								observedLocalToolLeak.Store(true)
							}
						}
						if strings.Contains(sess.SystemPrompt(), "<project>") {
							observedPromptLeak.Store(true)
						}
						opts := sess.GetSystemPromptOptions()
						if opts.Sections == nil || len(*opts.Sections) != 0 {
							observedBadSections.Store(true)
						}
						if strings.Contains(opts.CustomPrompt, "<project>") {
							observedCustomPromptLeak.Store(true)
						}
						return nil
					},
				}

				const marker = "PREPARE_LOADOUT_CONNECT_PROJECT"
				sessOpts := SessionOptions{
					Model:                fakeModel(),
					NoSession:            true,
					ResourceLoader:       NoResources,
					CustomTools:          []extension.ToolDefinition{probeTool},
					SystemPromptSections: buildInitialSections(cliStyle, marker),
					SkipDocsearchWarm:    true,
				}
				if cliStyle {
					sessOpts.SystemPromptResources = &SystemPromptResources{}
				}
				sess, err = NewSession(svcs, sessOpts)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = sess.Close() }()

				var branchAID string
				if path == "OnRemoteStateChanged_connect" {
					sess.SetActiveToolsByName([]string{"read", "bash", "grep", "probe_connect_prompt"})
				} else {
					sess.SetActiveToolsByName([]string{"read", "bash", "grep", "probe_connect_prompt"})
					if _, err := sess.Send(t.Context(), "branch A"); err != nil {
						t.Fatal(err)
					}
					branchAID = findLastAssistantID(t, sess)

					sess.SetActiveToolsByName([]string{"read", "bash", "find", "probe_connect_prompt"})
					if _, err := sess.Send(t.Context(), "branch B"); err != nil {
						t.Fatal(err)
					}
				}
				if !strings.Contains(sess.SystemPrompt(), "<project>") {
					t.Fatal("expected <project> present before remote connect")
				}

				if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
					t.Fatal(err)
				}
				armed.Store(true)
				if path == "OnRemoteStateChanged_connect" {
					sess.OnRemoteStateChanged()
				} else {
					if _, err := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{}); err != nil {
						t.Fatalf("bare Connect + NavigateTree: %v", err)
					}
				}
				armed.Store(false)

				if got := hookCalls.Load(); got == 0 {
					t.Fatal("expected PrepareLoadout hook to run during connect path")
				}
				if observedLocalToolLeak.Load() {
					t.Fatal("PrepareLoadout observed unsuppressed local tool while remote")
				}
				if observedPromptLeak.Load() {
					t.Fatal("PrepareLoadout observed stale <project> in SystemPrompt() during remote connect")
				}
				if observedCustomPromptLeak.Load() {
					t.Fatal("PrepareLoadout observed stale <project> in GetSystemPromptOptions().CustomPrompt during remote connect")
				}
				if observedBadSections.Load() {
					t.Fatal("PrepareLoadout observed nil or non-empty GetSystemPromptOptions().Sections during remote connect")
				}

				// Verify disconnect restores <project> and expected local tools cleanly.
				sess.Remote().Disconnect()
				sess.OnRemoteStateChanged()
				if !strings.Contains(sess.SystemPrompt(), "<project>") {
					t.Fatalf("expected <project> restored after disconnect, got %q", sess.SystemPrompt())
				}
				if !cliStyle && !strings.Contains(sess.SystemPrompt(), marker) {
					t.Fatalf("expected non-whole marker %q restored after disconnect, got %q", marker, sess.SystemPrompt())
				}
				active := sess.ActiveToolNames()
				if !slices.Contains(active, "grep") {
					t.Fatalf("expected grep restored after disconnect, got %v", active)
				}
				if path == "bare_Connect_and_NavigateTree" && slices.Contains(active, "find") {
					t.Fatalf("stale Branch B tool find leaked onto Branch A: %v", active)
				}
			})
		}
	}
}

// µPi: guards Iteration 4 Bug 2 (stale syncRemoteSystemPromptLocked(false) across applyToolLoadout
// lock-drop gap) — when a 100% read-only PrepareLoadout hook pauses during disconnect
// OnRemoteStateChanged() or post-disconnect NavigateTree while a concurrent goroutine connects
// hostB and calls SetSystemPromptSections(HOSTB_SECRET_PROJECT), the returning path never steals
// hostB's remoteSavedProjectSection or leaks <project> while hostB is active, and hostB's
// subsequent disconnect restores HOSTB_SECRET_PROJECT cleanly.
func TestM3bDisconnectPrepareLoadoutConcurrentHostBNoStaleSyncLeak(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# bug2 stale sync test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteA := t.TempDir()
	remoteB := t.TempDir()

	buildSections := func(projectMarker, noteMarker string) ai.OrderedSections {
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
		})
		if projectMarker != "" {
			proj := "<project>\n" + projectMarker + "\n</project>"
			sections = append(sections, ai.PromptSection{Name: "project", Value: &proj})
		}
		if noteMarker != "" {
			note := "<custom_note>\n" + noteMarker + "\n</custom_note>"
			sections = append(sections, ai.PromptSection{Name: "custom_note", Value: &note})
		}
		return sections
	}

	cases := []struct {
		name           string
		viaNavigate    bool
		syncHostBBefDC bool
	}{
		{name: "disconnect_OnRemoteStateChanged_read_only_hook", viaNavigate: false, syncHostBBefDC: true},
		{name: "disconnect_OnRemoteStateChanged_direct_hostB_disconnect_restores_project", viaNavigate: false, syncHostBBefDC: false},
		{name: "post_disconnect_NavigateTree_read_only_hook", viaNavigate: true, syncHostBBefDC: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()

			var armed atomic.Bool
			hookEntered := make(chan struct{})
			releaseHook := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseHook) }) }

			// 100% read-only PrepareLoadout hook: performs zero Session mutations.
			probeTool := extension.ToolDefinition{
				Name:        "probe_readonly_bug2",
				Label:       "probe_readonly_bug2",
				Description: "read-only hook pausing to open applyToolLoadout lock-drop window",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
				Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
					return extension.AgentToolResult{}, nil
				},
				PrepareLoadout: func(extension.ToolLoadout) *extension.ToolLoadoutChanges {
					if armed.CompareAndSwap(true, false) {
						close(hookEntered)
						<-releaseHook
					}
					return nil
				},
			}

			sess, err := NewSession(svcs, SessionOptions{
				Model:                fakeModel(),
				NoSession:            true,
				ResourceLoader:       NoResources,
				CustomTools:          []extension.ToolDefinition{probeTool},
				SystemPromptSections: buildSections("OLD_HOSTA_PROJECT", "HOSTA_NOTE"),
				SkipDocsearchWarm:    true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				release()
				_ = sess.Close()
			}()

			// Seed Branch A ([read, bash, grep, probe]) and Branch B ([read, bash, find, probe]).
			sess.SetActiveToolsByName([]string{"read", "bash", "grep", "probe_readonly_bug2"})
			if _, err := sess.Send(t.Context(), "branch A"); err != nil {
				t.Fatal(err)
			}
			var branchAID string
			for _, entry := range sess.Entries() {
				if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
					branchAID = entry.Base().ID
					break
				}
			}
			if branchAID == "" {
				t.Fatal("expected Branch A assistant entry ID")
			}

			sess.SetActiveToolsByName([]string{"read", "bash", "find", "probe_readonly_bug2"})
			if _, err := sess.Send(t.Context(), "branch B"); err != nil {
				t.Fatal(err)
			}

			// Connect hostA and sync (saves OLD_HOSTA_PROJECT and [find]).
			if _, err := sess.Remote().Connect("hostA:" + remoteA); err != nil {
				t.Fatal(err)
			}
			sess.OnRemoteStateChanged()

			// Disconnect hostA, arm the read-only PrepareLoadout hook, and launch G1.
			sess.Remote().Disconnect()
			armed.Store(true)

			g1Done := make(chan error, 1)
			go func() {
				if tc.viaNavigate {
					_, navErr := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{})
					g1Done <- navErr
					return
				}
				sess.OnRemoteStateChanged()
				g1Done <- nil
			}()

			select {
			case <-hookEntered:
			case <-time.After(3 * time.Second):
				release()
				<-g1Done
				t.Fatal("timed out waiting for read-only PrepareLoadout hook to enter")
			}

			// While toolRegistryMu is unlocked inside G1's read-only PrepareLoadout,
			// connect hostB and install HOSTB_SECRET_PROJECT via SetSystemPromptSections.
			if _, err := sess.Remote().Connect("hostB:" + remoteB); err != nil {
				release()
				<-g1Done
				t.Fatalf("concurrent Connect hostB: %v", err)
			}
			sess.SetSystemPromptSections(buildSections("HOSTB_SECRET_PROJECT", "HOSTB_NOTE"))
			if p := sess.SystemPrompt(); strings.Contains(p, "<project>") || strings.Contains(p, "HOSTB_SECRET_PROJECT") {
				release()
				<-g1Done
				t.Fatalf("SetSystemPromptSections leaked <project> while hostB active: %q", p)
			}

			release()
			if g1Err := <-g1Done; g1Err != nil {
				t.Fatalf("G1 failed: %v", g1Err)
			}

			// Immediately after G1 returns while hostB is active:
			// HOSTB_SECRET_PROJECT must NOT be leaked into SystemPrompt() or GetSystemPromptOptions().
			if !sess.Remote().Active() {
				t.Fatal("expected hostB to remain active")
			}
			pAfterG1 := sess.SystemPrompt()
			if strings.Contains(pAfterG1, "<project>") || strings.Contains(pAfterG1, "HOSTB_SECRET_PROJECT") || strings.Contains(pAfterG1, "OLD_HOSTA_PROJECT") {
				t.Fatalf("stale disconnect sync leaked <project> while hostB is active: %q", pAfterG1)
			}
			if !strings.Contains(pAfterG1, "HOSTB_NOTE") {
				t.Fatalf("expected HOSTB_NOTE preserved while hostB is active, got %q", pAfterG1)
			}
			optsAfterG1 := sess.GetSystemPromptOptions()
			if optsAfterG1.Sections == nil || len(*optsAfterG1.Sections) != 0 {
				t.Fatalf("expected non-nil empty GetSystemPromptOptions().Sections while hostB is active, got %+v", optsAfterG1.Sections)
			}
			if strings.Contains(optsAfterG1.CustomPrompt, "<project>") || strings.Contains(optsAfterG1.CustomPrompt, "HOSTB_SECRET_PROJECT") {
				t.Fatalf("GetSystemPromptOptions().CustomPrompt leaked <project> while hostB is active: %q", optsAfterG1.CustomPrompt)
			}

			if tc.syncHostBBefDC {
				sess.OnRemoteStateChanged()
				if p := sess.SystemPrompt(); strings.Contains(p, "<project>") || strings.Contains(p, "HOSTB_SECRET_PROJECT") {
					t.Fatalf("hostB OnRemoteStateChanged leaked <project>: %q", p)
				}
				for _, forbidden := range []string{"grep", "find", "ls", "project_search"} {
					if slices.Contains(sess.ActiveToolNames(), forbidden) {
						t.Fatalf("local tool %q still active after hostB OnRemoteStateChanged: %v", forbidden, sess.ActiveToolNames())
					}
				}
			}

			// When hostB later disconnects, HOSTB_SECRET_PROJECT must be preserved and restored.
			sess.Remote().Disconnect()
			sess.OnRemoteStateChanged()
			pRestored := sess.SystemPrompt()
			if !strings.Contains(pRestored, "HOSTB_SECRET_PROJECT") || !strings.Contains(pRestored, "HOSTB_NOTE") {
				t.Fatalf("expected HOSTB_SECRET_PROJECT and HOSTB_NOTE restored when hostB disconnects, got %q", pRestored)
			}
			if strings.Contains(pRestored, "OLD_HOSTA_PROJECT") {
				t.Fatalf("stale OLD_HOSTA_PROJECT leaked on hostB disconnect: %q", pRestored)
			}
			if opts := sess.GetSystemPromptOptions(); opts.Sections == nil || len(*opts.Sections) == 0 {
				t.Fatalf("expected non-nil local Sections after hostB disconnect, got %+v", opts.Sections)
			}
		})
	}
}

// µPi: guards symmetric Iteration 4 Bug 1/2 — when Disconnect() + SetSystemPromptSections(POST_DISCONNECT_V2)
// runs concurrently while a connect OnRemoteStateChanged() or bare Connect() + NavigateTree is paused
// inside PrepareLoadout, the trailing live remoteActive() check does not strip or overwrite POST_DISCONNECT_V2.
func TestM3bConnectPrepareLoadoutConcurrentDisconnectPreservesNewSections(t *testing.T) {
	writeFakeSSHM3b(t)
	t.Setenv("PI_DOCSEARCH", "off")
	t.Setenv("PI_CHECKS", "off")

	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# symmetric connect disconnect race\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDir := t.TempDir()

	buildSections := func(projectMarker, noteMarker string) ai.OrderedSections {
		sections := prompts.BuildSystemPromptSections(prompts.Options{
			Cwd:       cwd,
			Tools:     []string{"read", "bash", "edit", "write"},
			ToolHints: prompts.DefaultToolSnippets(),
		})
		proj := "<project>\n" + projectMarker + "\n</project>"
		note := "<custom_note>\n" + noteMarker + "\n</custom_note>"
		return append(sections,
			ai.PromptSection{Name: "project", Value: &proj},
			ai.PromptSection{Name: "custom_note", Value: &note},
		)
	}

	for _, viaNavigate := range []bool{false, true} {
		name := "connect_OnRemoteStateChanged_concurrent_Disconnect_and_SetSystemPromptSections"
		if viaNavigate {
			name = "bare_Connect_NavigateTree_concurrent_Disconnect_and_SetSystemPromptSections"
		}
		t.Run(name, func(t *testing.T) {
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: cwd, AgentDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()

			var sess *Session
			var armed atomic.Bool
			var sawProjectInHook atomic.Bool
			hookEntered := make(chan struct{})
			releaseHook := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseHook) }) }

			probeTool := extension.ToolDefinition{
				Name:        "probe_connect_disconnect_race",
				Label:       "probe_connect_disconnect_race",
				Description: "read-only hook pausing during connect PrepareLoadout",
				Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
				Execute: func(context.Context, string, json.RawMessage, extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
					return extension.AgentToolResult{}, nil
				},
				PrepareLoadout: func(extension.ToolLoadout) *extension.ToolLoadoutChanges {
					if sess != nil && armed.CompareAndSwap(true, false) {
						if strings.Contains(sess.SystemPrompt(), "<project>") {
							sawProjectInHook.Store(true)
						}
						close(hookEntered)
						<-releaseHook
					}
					return nil
				},
			}

			sess, err = NewSession(svcs, SessionOptions{
				Model:                fakeModel(),
				NoSession:            true,
				ResourceLoader:       NoResources,
				CustomTools:          []extension.ToolDefinition{probeTool},
				SystemPromptSections: buildSections("PRE_CONNECT_V1", "V1_NOTE"),
				SkipDocsearchWarm:    true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				release()
				_ = sess.Close()
			}()

			sess.SetActiveToolsByName([]string{"read", "bash", "grep", "probe_connect_disconnect_race"})
			if _, err := sess.Send(t.Context(), "branch A"); err != nil {
				t.Fatal(err)
			}
			var branchAID string
			for _, entry := range sess.Entries() {
				if me, ok := entry.(icodingagent.MessageEntry); ok && me.Message.Assistant != nil {
					branchAID = entry.Base().ID
					break
				}
			}
			if branchAID == "" {
				t.Fatal("expected Branch A assistant entry ID")
			}

			sess.SetActiveToolsByName([]string{"read", "bash", "find", "probe_connect_disconnect_race"})
			if _, err := sess.Send(t.Context(), "branch B"); err != nil {
				t.Fatal(err)
			}

			if _, err := sess.Remote().Connect("hostA:" + remoteDir); err != nil {
				t.Fatal(err)
			}
			armed.Store(true)

			g1Done := make(chan error, 1)
			go func() {
				if viaNavigate {
					_, navErr := sess.NavigateTree(t.Context(), branchAID, NavigateTreeOptions{})
					g1Done <- navErr
					return
				}
				sess.OnRemoteStateChanged()
				g1Done <- nil
			}()

			select {
			case <-hookEntered:
			case <-time.After(3 * time.Second):
				release()
				<-g1Done
				t.Fatal("timed out waiting for connect PrepareLoadout hook to enter")
			}

			// While G1 is paused in connect PrepareLoadout, disconnect and install POST_DISCONNECT_V2.
			sess.Remote().Disconnect()
			sess.SetSystemPromptSections(buildSections("POST_DISCONNECT_V2", "V2_NOTE"))

			release()
			if g1Err := <-g1Done; g1Err != nil {
				t.Fatalf("G1 failed: %v", g1Err)
			}

			if sawProjectInHook.Load() {
				t.Fatal("connect PrepareLoadout observed stale <project> before disconnect ran")
			}
			if sess.Remote().Active() {
				t.Fatal("expected remote to remain disconnected")
			}

			// Immediately after G1 returns (before any follow-up OnRemoteStateChanged),
			// POST_DISCONNECT_V2 must remain intact and NOT be stripped by a stale true sync.
			pAfterG1 := sess.SystemPrompt()
			if !strings.Contains(pAfterG1, "POST_DISCONNECT_V2") || !strings.Contains(pAfterG1, "V2_NOTE") {
				t.Fatalf("trailing sync stripped or clobbered POST_DISCONNECT_V2 after concurrent Disconnect: %q", pAfterG1)
			}
			if strings.Contains(pAfterG1, "PRE_CONNECT_V1") {
				t.Fatalf("stale PRE_CONNECT_V1 leaked after concurrent Disconnect + SetSystemPromptSections: %q", pAfterG1)
			}
			optsAfterG1 := sess.GetSystemPromptOptions()
			if optsAfterG1.Sections == nil || len(*optsAfterG1.Sections) == 0 {
				t.Fatalf("expected non-nil local Sections after concurrent Disconnect, got %+v", optsAfterG1.Sections)
			}
			if !strings.Contains(optsAfterG1.CustomPrompt, "POST_DISCONNECT_V2") {
				t.Fatalf("expected POST_DISCONNECT_V2 in GetSystemPromptOptions().CustomPrompt, got %q", optsAfterG1.CustomPrompt)
			}

			// Follow-up OnRemoteStateChanged restores local tools while keeping POST_DISCONNECT_V2 intact.
			sess.OnRemoteStateChanged()
			pFinal := sess.SystemPrompt()
			if !strings.Contains(pFinal, "POST_DISCONNECT_V2") || !strings.Contains(pFinal, "V2_NOTE") || strings.Contains(pFinal, "PRE_CONNECT_V1") {
				t.Fatalf("follow-up OnRemoteStateChanged corrupted POST_DISCONNECT_V2: %q", pFinal)
			}
			active := sess.ActiveToolNames()
			if viaNavigate {
				if !slices.Contains(active, "grep") || slices.Contains(active, "find") {
					t.Fatalf("expected Branch A tool grep (without find) restored, got %v", active)
				}
			} else if !slices.Contains(active, "find") {
				t.Fatalf("expected find restored after follow-up OnRemoteStateChanged, got %v", active)
			}
		})
	}
}
