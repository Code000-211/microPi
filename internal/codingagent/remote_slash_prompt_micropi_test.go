package codingagent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
	"github.com/MichaelKinsy/PiG/internal/docsearch"
)

func writeFakeSSHSlash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script test skipped on Windows")
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-ssh-slash.sh")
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

// µPi: guards F12-session — full remoteHandler branch matrix and OnRemoteChanged ordering relative to output.
func TestRemoteHandlerCallbackMatrix(t *testing.T) {
	writeFakeSSHSlash(t)

	reg := NewSlashRegistry()
	dirA := t.TempDir()
	dirB := t.TempDir()

	t.Run("Remote nil never fires callback", func(t *testing.T) {
		var out []string
		callbacks := 0
		sc := &SlashContext{
			AppendText:      func(s string) { out = append(out, s) },
			OnRemoteChanged: func() { callbacks++ },
		}
		if err := reg.Dispatch(sc, "/remote status", nil); err != nil {
			t.Fatal(err)
		}
		if callbacks != 0 {
			t.Fatalf("callbacks = %d, want 0", callbacks)
		}
		if len(out) != 1 || !strings.Contains(out[0], "not available") {
			t.Fatalf("unexpected output: %v", out)
		}
	})

	mgr := remote.NewManager(t.TempDir())
	t.Cleanup(mgr.Disconnect)

	dispatch := func(line string, withCallback bool) (events []string, outputs []string, calls int) {
		t.Helper()
		sc := &SlashContext{
			Remote: mgr,
			AppendText: func(msg string) {
				outputs = append(outputs, msg)
				events = append(events, "output:"+msg)
			},
		}
		if withCallback {
			sc.OnRemoteChanged = func() {
				calls++
				events = append(events, "on_remote_changed")
			}
		}
		if err := reg.Dispatch(sc, line, nil); err != nil {
			t.Fatalf("Dispatch(%q): %v", line, err)
		}
		return events, outputs, calls
	}

	// /remote and /remote status when inactive -> 0 callbacks.
	for _, cmd := range []string{"/remote", "/remote status"} {
		_, out, calls := dispatch(cmd, true)
		if calls != 0 {
			t.Fatalf("%q when inactive fired callback %d times, want 0", cmd, calls)
		}
		if len(out) != 1 || !strings.Contains(out[0], "Remote is off") {
			t.Fatalf("%q output = %v", cmd, out)
		}
	}

	// /remote off while already inactive -> 0 callbacks.
	_, out, calls := dispatch("/remote off", true)
	if calls != 0 {
		t.Fatalf("/remote off when inactive fired callback %d times, want 0", calls)
	}
	if len(out) != 1 || !strings.Contains(out[0], "Remote disconnected") {
		t.Fatalf("/remote off output = %v", out)
	}

	// Failed connect while inactive -> 0 callbacks.
	_, out, calls = dispatch("/remote badhost:"+dirA, true)
	if calls != 0 {
		t.Fatalf("failed connect while inactive fired callback %d times, want 0", calls)
	}
	if len(out) != 1 || !strings.Contains(out[0], "Remote connect failed:") {
		t.Fatalf("failed connect output = %v", out)
	}

	// Connect off -> on: callback fires once strictly BEFORE output appended.
	events, out, calls := dispatch("/remote hostA:"+dirA, true)
	if calls != 1 {
		t.Fatalf("connect off->on callbacks = %d, want 1", calls)
	}
	if len(out) != 1 || !strings.Contains(out[0], "Remote connected: hostA:") {
		t.Fatalf("connect output = %v", out)
	}
	if len(events) != 2 || events[0] != "on_remote_changed" || !strings.HasPrefix(events[1], "output:Remote connected:") {
		t.Fatalf("expected callback before output, got events=%v", events)
	}

	// /remote and /remote status when active -> 0 callbacks.
	for _, cmd := range []string{"/remote", "/remote status"} {
		_, out, calls = dispatch(cmd, true)
		if calls != 0 {
			t.Fatalf("%q when active fired callback %d times, want 0", cmd, calls)
		}
		if len(out) != 1 || !strings.Contains(out[0], "Remote active: hostA:") {
			t.Fatalf("%q active output = %v", cmd, out)
		}
	}

	// Switch A -> B: callback fires once before output, target updated.
	events, _, calls = dispatch("/remote hostB:"+dirB, true)
	if calls != 1 {
		t.Fatalf("switch A->B callbacks = %d, want 1", calls)
	}
	if target, ok := mgr.Target(); !ok || target.Host != "hostB" {
		t.Fatalf("expected target hostB, got (%+v, %v)", target, ok)
	}
	if len(events) != 2 || events[0] != "on_remote_changed" || !strings.HasPrefix(events[1], "output:Remote connected: hostB:") {
		t.Fatalf("switch ordering = %v", events)
	}

	// Reconnect same target hostB: callback fires once (idempotent resync).
	_, _, calls = dispatch("/remote hostB:"+dirB, true)
	if calls != 1 {
		t.Fatalf("reconnect same target callbacks = %d, want 1", calls)
	}

	// Failed connect while hostB active: M3a preserves hostB, so 0 callbacks.
	_, out, calls = dispatch("/remote badhost:"+dirA, true)
	if calls != 0 {
		t.Fatalf("failed connect preserving active target fired callback %d times, want 0", calls)
	}
	if target, ok := mgr.Target(); !ok || target.Host != "hostB" {
		t.Fatalf("expected hostB preserved after failed switch, got (%+v, %v)", target, ok)
	}
	if len(out) != 1 || !strings.Contains(out[0], "Remote connect failed:") {
		t.Fatalf("failed switch output = %v", out)
	}

	// /remote off while active: callback fires once strictly BEFORE output.
	events, _, calls = dispatch("/remote off", true)
	if calls != 1 || mgr.Active() {
		t.Fatalf("/remote off calls=%d active=%v, want 1/false", calls, mgr.Active())
	}
	if len(events) != 2 || events[0] != "on_remote_changed" || !strings.HasPrefix(events[1], "output:Remote disconnected") {
		t.Fatalf("disconnect ordering = %v", events)
	}

	// /remote disconnect alias while active.
	_, _, _ = dispatch("/remote hostA:"+dirA, false) // also covers nil OnRemoteChanged on connect
	events, _, calls = dispatch("/remote disconnect", true)
	if calls != 1 || mgr.Active() {
		t.Fatalf("/remote disconnect calls=%d active=%v, want 1/false", calls, mgr.Active())
	}
	if len(events) != 2 || events[0] != "on_remote_changed" {
		t.Fatalf("/remote disconnect ordering = %v", events)
	}

	// Nil OnRemoteChanged on disconnect must not panic.
	_, _, _ = dispatch("/remote hostA:"+dirA, false)
	_, out, _ = dispatch("/remote off", false)
	if mgr.Active() || len(out) != 1 {
		t.Fatalf("nil callback disconnect failed: active=%v out=%v", mgr.Active(), out)
	}
}

type recallCaptureHandle struct {
	InteractiveSessionHandle
	queued []extension.CustomMessageRef
}

func (h *recallCaptureHandle) QueueAgentStartMessages(msgs []extension.CustomMessageRef) {
	h.queued = append(h.queued, msgs...)
}

type recallCaptureRemoteHandle struct {
	recallCaptureHandle
	mgr *remote.Manager
}

func (h *recallCaptureRemoteHandle) Remote() *remote.Manager {
	return h.mgr
}

// µPi: guards F12-session — InteractiveMode.prepareRunPrompt skips DocsearchRecallMessages when
// remote is active via either m.opts.Remote or SessionHandle.Remote() (post-replacement), and resumes on disconnect.
func TestInteractivePrepareRunPromptDocsearchRemoteGating(t *testing.T) {
	writeFakeSSHSlash(t)

	agentDir := t.TempDir()
	t.Setenv("MICROPI_CODING_AGENT_DIR", agentDir)
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
	t.Setenv("PI_DOCSEARCH", "")

	cwd := t.TempDir()
	remoteDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "guide.md"), []byte("# Deploy guide\n\nDeploy the staging cluster with blue green rollout and canary analysis.\n"), 0o644); err != nil {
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

	trigger := extension.UserPromptTrigger("deploy the staging cluster with blue green rollout and canary analysis", nil)
	hasRecall := func(msgs []extension.CustomMessageRef) bool {
		return slices.ContainsFunc(msgs, func(m extension.CustomMessageRef) bool {
			return m.CustomType == docsearch.RecallCustomType
		})
	}

	// 1. Local mode -> recall queued.
	optsRemote := remote.NewManager(cwd)
	t.Cleanup(optsRemote.Disconnect)
	hLocal := &recallCaptureHandle{}
	mode := &InteractiveMode{
		agent: mustNewAgent(agent.AgentOptions{}),
		opts: InteractiveModeOptions{
			CWD:           cwd,
			SystemPrompt:  "base",
			SessionHandle: hLocal,
			Remote:        optsRemote,
		},
	}
	if err := mode.prepareRunPrompt(t.Context(), nil, 1, trigger); err != nil {
		t.Fatalf("prepareRunPrompt local: %v", err)
	}
	if !hasRecall(hLocal.queued) {
		t.Fatalf("expected docsearch-recall in local mode, got %+v", hLocal.queued)
	}

	// 2. Remote active via m.opts.Remote (SessionHandle does not implement Remote()) -> recall skipped.
	if _, err := optsRemote.Connect("hostA:" + remoteDir); err != nil {
		t.Fatalf("Connect optsRemote: %v", err)
	}
	hLocal.queued = nil
	if err := mode.prepareRunPrompt(t.Context(), nil, 2, trigger); err != nil {
		t.Fatalf("prepareRunPrompt remote via opts.Remote: %v", err)
	}
	if hasRecall(hLocal.queued) {
		t.Fatalf("expected no docsearch-recall when opts.Remote is active, got %+v", hLocal.queued)
	}

	// 3. Disconnect opts.Remote -> recall resumes.
	optsRemote.Disconnect()
	hLocal.queued = nil
	if err := mode.prepareRunPrompt(t.Context(), nil, 3, trigger); err != nil {
		t.Fatalf("prepareRunPrompt resumed: %v", err)
	}
	if !hasRecall(hLocal.queued) {
		t.Fatalf("expected docsearch-recall resumed after Disconnect, got %+v", hLocal.queued)
	}

	// 4. Remote active via SessionHandle.Remote() (simulating post-/new replacement where m.opts.Remote is inactive/nil).
	replacedRemote := remote.NewManager(cwd)
	t.Cleanup(replacedRemote.Disconnect)
	if _, err := replacedRemote.Connect("hostB:" + remoteDir); err != nil {
		t.Fatalf("Connect replacedRemote: %v", err)
	}
	hReplaced := &recallCaptureRemoteHandle{mgr: replacedRemote}
	mode.opts.SessionHandle = hReplaced
	mode.opts.Remote = nil // stale/nil opts.Remote
	if err := mode.prepareRunPrompt(t.Context(), nil, 4, trigger); err != nil {
		t.Fatalf("prepareRunPrompt remote via SessionHandle: %v", err)
	}
	if hasRecall(hReplaced.queued) {
		t.Fatalf("expected no docsearch-recall when SessionHandle.Remote() is active, got %+v", hReplaced.queued)
	}

	// 5. Disconnect SessionHandle.Remote() -> recall resumes.
	replacedRemote.Disconnect()
	hReplaced.queued = nil
	if err := mode.prepareRunPrompt(t.Context(), nil, 5, trigger); err != nil {
		t.Fatalf("prepareRunPrompt replaced resumed: %v", err)
	}
	if !hasRecall(hReplaced.queued) {
		t.Fatalf("expected docsearch-recall resumed after SessionHandle.Remote().Disconnect(), got %+v", hReplaced.queued)
	}
}
