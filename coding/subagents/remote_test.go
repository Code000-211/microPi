package subagents

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
)

func installFakeSSHForSubagentTest(t *testing.T) {
	t.Helper()
	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "fake-ssh")
	body := `#!/bin/sh
is_ctl_exit=0
while [ $# -gt 0 ]; do
  case "$1" in
    -O)
      if [ "$2" = "exit" ]; then is_ctl_exit=1; fi
      shift 2
      ;;
    -o|-S|-p|-i|-l|-F)
      shift 2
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
if [ $# -gt 0 ]; then
  shift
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
}

// µPi: guards that subagents spawned while the root session is in SSH remote mode share
// the root session's remote.Manager, disable local-only tools, skip local worktrees, and
// do not disconnect the root SSH connection when the subagent closes.
func TestSubagentInheritsSharedRemoteManager(t *testing.T) {
	installFakeSSHForSubagentTest(t)

	localDir := t.TempDir()
	remoteDir := t.TempDir()
	agentDir := t.TempDir()

	rootSess, _ := newTestRootSession(t, localDir, agentDir)
	if _, err := rootSess.Remote().Connect("fakehost:" + remoteDir); err != nil {
		t.Fatalf("root remote connect: %v", err)
	}
	rootSess.OnRemoteStateChanged()
	if !rootSess.Remote().Active() {
		t.Fatal("expected root session remote manager to be active")
	}

	mgr := ForSession(rootSess)
	res, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName:  "research",
		Role:      "Remote Scout",
		Prompt:    "check remote host",
		Workspace: "worktree",
	})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}

	inst := mgr.lookup(res.ID)
	if inst == nil || inst.sess == nil {
		t.Fatalf("expected live subagent instance for %s", res.ID)
	}
	if inst.sess.Remote() != rootSess.Remote() {
		t.Fatal("subagent session did not inherit root session's remote.Manager")
	}
	if !inst.sess.Remote().Active() {
		t.Fatal("expected subagent remote.Manager to be active")
	}
	if inst.worktreePath != "" {
		t.Fatalf("expected local worktree to be skipped in remote mode, got %q", inst.worktreePath)
	}
	activeTools := inst.sess.ActiveToolNames()
	for _, localOnly := range []string{"grep", "find", "ls", "project_search"} {
		if slices.Contains(activeTools, localOnly) {
			t.Fatalf("local-only tool %q should be disabled in remote subagent, active=%v", localOnly, activeTools)
		}
	}

	// Killing and disposing the subagent must NOT disconnect the root session's SSH connection.
	if !mgr.Kill(res.ID) {
		t.Fatalf("Kill(%s) returned false", res.ID)
	}
	<-inst.done
	if !rootSess.Remote().Active() {
		t.Fatal("closing subagent disconnected the parent session's shared remote.Manager")
	}
}

// µPi: guards that SharedRemote child sessions follow the shared remote.Manager's live state
// rather than re-reading PI_REMOTE when the shared manager is inactive.
func TestSharedRemoteSkipsEnvAutoConnect(t *testing.T) {
	t.Setenv("PI_REMOTE", "badhost:/nonexistent")

	cwd := t.TempDir()
	agentDir := t.TempDir()
	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	t.Cleanup(svcs.Close)

	inactiveMgr := remote.NewManager(cwd)
	created, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{
		Services:     svcs,
		Remote:       inactiveMgr,
		SharedRemote: true,
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices with SharedRemote failed: %v", err)
	}
	defer func() { _ = created.Session.Close() }()

	if created.Session.Remote() != inactiveMgr {
		t.Fatal("expected child session to retain shared inactive remote.Manager")
	}
	if created.Session.Remote().Active() {
		t.Fatal("expected shared inactive remote.Manager to remain inactive despite PI_REMOTE")
	}
}
