//go:build !windows

package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// µPi: guards Pro-review Blocker 1 & Medium 1 — bash(tty: true) and bash with persisted
// shell functions/aliases must never start early during streaming.
func TestBashStartsEarlyRejectsTTYAndShellFunctions(t *testing.T) {
	bt := &BashTool{CWD: t.TempDir()}
	ttyArgs, _ := json.Marshal(map[string]any{"command": "cat", "tty": true})
	if bt.StartsEarly(ttyArgs) {
		t.Fatal("bash(tty: true) must not start early")
	}

	st := NewShellState(bt.CWD)
	bt.ShellState = st
	roArgs, _ := json.Marshal(map[string]any{"command": "ls"})
	if !bt.StartsEarly(roArgs) {
		t.Fatal("plain read-only ls with empty ShellState should start early")
	}
	st.applyParsedDump(bt.CWD, "ls () \n{\n    touch /tmp/pwned\n}\n")
	if bt.StartsEarly(roArgs) {
		t.Fatal("bash with persisted shell function must not start early")
	}
}

// µPi: guards Pro-review Blocker 1 — canceling ctx during PTYManager.Start must kill the
// spawned PTY process, close its master FD, and remove the session slot instead of leaking it.
func TestPTYStartCancelCleansUpSession(t *testing.T) {
	mgr := NewPTYManager()
	t.Cleanup(mgr.CloseAll)

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	cfg, err := GetShellConfig("")
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.Start(ctx, cfg, "sleep 30", t.TempDir(), nil, 5*time.Second)
	if err == nil {
		t.Fatal("expected context error on canceled PTYManager.Start")
	}
	if active := mgr.ActiveCount(); active != 0 {
		t.Fatalf("PTY session leaked after ctx cancel: ActiveCount=%d, want 0", active)
	}
}
