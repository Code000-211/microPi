package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/codingagent/checks"
	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
)

func setupFakeRemoteSSH(t *testing.T, remoteHome string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script test skipped on Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-ssh.sh")
	body := `#!/bin/sh
if [ -n "${FAKE_SSH_HOME:-}" ]; then
  export HOME="$FAKE_SSH_HOME"
fi
is_ctl_exit=0
while [ $# -gt 0 ]; do
  case "$1" in
    -o|-S) shift 2 ;;
    -O)
      if [ "$2" = "exit" ]; then is_ctl_exit=1; fi
      shift 2
      ;;
    --) shift; break ;;
    -*) shift ;;
    *) break ;;
  esac
done
if [ "$is_ctl_exit" = "1" ]; then exit 0; fi
if [ $# -gt 0 ]; then shift; fi
if [ $# -eq 0 ]; then exit 0; fi
exec /bin/sh -c "$1"
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_SSH_COMMAND", script)
	if remoteHome != "" {
		t.Setenv("FAKE_SSH_HOME", remoteHome)
	}
	return script
}

type spyChecker struct {
	name    string
	matches func(path string) bool
	runFn   func(ctx context.Context, unit *checks.CheckUnit) ([]checks.Diagnostic, error)
	runs    atomic.Int32
}

func (s *spyChecker) Name() string { return s.name }
func (s *spyChecker) Matches(p string) bool {
	if s.matches != nil {
		return s.matches(p)
	}
	return true
}
func (s *spyChecker) Unit(p string) *checks.CheckUnit {
	return &checks.CheckUnit{Key: s.name + ":" + p, Checker: s, CWD: filepath.Dir(p), File: p}
}
func (s *spyChecker) Run(ctx context.Context, unit *checks.CheckUnit) ([]checks.Diagnostic, error) {
	s.runs.Add(1)
	if s.runFn != nil {
		return s.runFn(ctx, unit)
	}
	return nil, nil
}

// µPi: guards that ReadTool, WriteTool, and EditTool propagate ctx cancellation through Remote*Operations
// and return "Operation aborted" without hanging.
func TestRemoteOpsCancelPropagation(t *testing.T) {
	t.Run("ctx_hooks_cross_platform", func(t *testing.T) {
		dir := t.TempDir()

		// ReadTool blocking in accessCtx
		readStarted := make(chan struct{})
		rt := &ReadTool{
			CWD: dir,
			Operations: &ReadOperations{
				remoteActive: func() bool { return true },
				accessCtx: func(ctx context.Context, _ string) error {
					close(readStarted)
					<-ctx.Done()
					return ctx.Err()
				},
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan string, 1)
		go func() {
			args, _ := json.Marshal(map[string]any{"path": "a.txt"})
			res, err := rt.Execute(ctx, "c1", args, nil)
			if err != nil {
				done <- "err:" + err.Error()
				return
			}
			done <- res.Text()
		}()
		<-readStarted
		cancel()
		if got := <-done; got != "Operation aborted" {
			t.Fatalf("ReadTool cancel = %q, want %q", got, "Operation aborted")
		}

		// WriteTool blocking in writeFileCtx
		writeStarted := make(chan struct{})
		wt := &WriteTool{
			CWD: dir,
			Operations: &WriteOperations{
				remoteActive: func() bool { return true },
				mkdirCtx:     func(context.Context, string) error { return nil },
				writeFileCtx: func(ctx context.Context, _, _ string) error {
					close(writeStarted)
					<-ctx.Done()
					return ctx.Err()
				},
			},
		}
		ctx2, cancel2 := context.WithCancel(context.Background())
		done2 := make(chan string, 1)
		go func() {
			args, _ := json.Marshal(map[string]any{"path": "b.txt", "content": "hi"})
			res, err := wt.Execute(ctx2, "c2", args, nil)
			if err != nil {
				done2 <- "err:" + err.Error()
				return
			}
			done2 <- res.Text()
		}()
		<-writeStarted
		cancel2()
		if got := <-done2; got != "Operation aborted" {
			t.Fatalf("WriteTool cancel = %q, want %q", got, "Operation aborted")
		}

		// EditTool blocking in readFileCtx
		editStarted := make(chan struct{})
		et := &EditTool{
			CWD: dir,
			Operations: &EditOperations{
				remoteActive: func() bool { return true },
				accessCtx:    func(context.Context, string) error { return nil },
				readFileCtx: func(ctx context.Context, _ string) ([]byte, error) {
					close(editStarted)
					<-ctx.Done()
					return nil, ctx.Err()
				},
			},
		}
		ctx3, cancel3 := context.WithCancel(context.Background())
		done3 := make(chan string, 1)
		go func() {
			args, _ := json.Marshal(map[string]any{"path": "c.txt", "edits": []map[string]string{{"oldText": "a", "newText": "b"}}})
			res, err := et.Execute(ctx3, "c3", args, nil)
			if err != nil {
				done3 <- "err:" + err.Error()
				return
			}
			done3 <- res.Text()
		}()
		<-editStarted
		cancel3()
		if got := <-done3; got != "Operation aborted" {
			t.Fatalf("EditTool cancel = %q, want %q", got, "Operation aborted")
		}
	})

	t.Run("blocking_fake_ssh", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX fake ssh script test skipped on Windows")
		}
		remoteDir := t.TempDir()
		script := filepath.Join(t.TempDir(), "slow-ssh.sh")
		body := `#!/bin/sh
is_ctl_exit=0
while [ $# -gt 0 ]; do
  case "$1" in
    -o|-S) shift 2 ;;
    -O) if [ "$2" = "exit" ]; then is_ctl_exit=1; fi; shift 2 ;;
    --) shift; break ;;
    -*) shift ;;
    *) break ;;
  esac
done
if [ "$is_ctl_exit" = "1" ]; then exit 0; fi
if [ $# -gt 0 ]; then shift; fi
case "$1" in
  *pwd*) exec /bin/sh -c "$1" ;;
  *) sleep 10 ;;
esac
`
		if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PI_SSH_COMMAND", script)

		mgr := remote.NewManager(t.TempDir())
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer mgr.Disconnect()

		rt := CreateReadTool(t.TempDir(), &ReadToolOptions{Operations: RemoteReadOperations(mgr, nil)})
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		args, _ := json.Marshal(map[string]any{"path": "any.txt"})
		start := time.Now()
		res, err := rt.Execute(ctx, "c-ssh", args, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.IsError || res.Text() != "Operation aborted" {
			t.Fatalf("res = (%v, %q), want (true, Operation aborted)", res.IsError, res.Text())
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("cancel took %v, want < 2s", elapsed)
		}
	})
}

// µPi: guards that remote read/write/edit preserve ~ without expanding local $HOME, share Tracker keys across
// relative and absolute remote paths, skip local FileMutationQueue, and return to local $HOME on Disconnect.
func TestRemoteToolsPreserveTildeWithoutLocalHomeExpansion(t *testing.T) {
	localHome := t.TempDir()
	remoteHome := t.TempDir()
	remoteWork := filepath.Join(remoteHome, "work")
	localWork := t.TempDir()
	if err := os.MkdirAll(filepath.Join(remoteWork, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localHome, "notes.txt"), []byte("LOCAL HOME\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteHome, "notes.txt"), []byte("REMOTE HOME v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteWork, "src/a.go"), []byte("package a\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", localHome)
	setupFakeRemoteSSH(t, remoteHome)

	mgr := remote.NewManager(localWork)
	target, err := mgr.Connect("dev:" + remoteWork)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer mgr.Disconnect()

	tracker := filetracking.NewTracker()
	rt := CreateReadTool(localWork, &ReadToolOptions{Operations: RemoteReadOperations(mgr, nil), Tracker: tracker})
	wt := CreateWriteTool(localWork, &WriteToolOptions{Operations: RemoteWriteOperations(mgr, nil), Tracker: tracker})
	et := CreateEditTool(localWork, &EditToolOptions{Operations: RemoteEditOperations(mgr, nil), Tracker: tracker})

	// 1. Read "~/notes.txt" and "@~/notes.txt" read remote home, never local home.
	readArgs, _ := json.Marshal(map[string]any{"path": "@~/notes.txt"})
	res, err := rt.Execute(context.Background(), "r1", readArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote read ~/ failed: err=%v text=%q", err, res.Text())
	}
	if !strings.Contains(res.Text(), "REMOTE HOME v1") || strings.Contains(res.Text(), "LOCAL HOME") {
		t.Fatalf("remote read ~/ returned %q, want REMOTE HOME v1", res.Text())
	}

	// 2. Edit "~/notes.txt" modifies remote home file and recognizes it as already read.
	editArgs, _ := json.Marshal(map[string]any{
		"path":  "~/notes.txt",
		"edits": []map[string]string{{"oldText": "REMOTE HOME v1", "newText": "REMOTE HOME v2"}},
	})
	res, err = et.Execute(context.Background(), "e1", editArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote edit ~/ failed: err=%v text=%q", err, res.Text())
	}
	if strings.Contains(res.Text(), "had not been read") {
		t.Fatalf("remote edit ~/ lost Tracker key from @~/ read: %q", res.Text())
	}
	gotRemote, _ := os.ReadFile(filepath.Join(remoteHome, "notes.txt"))
	gotLocal, _ := os.ReadFile(filepath.Join(localHome, "notes.txt"))
	if string(gotRemote) != "REMOTE HOME v2\n" {
		t.Fatalf("remote notes.txt = %q, want REMOTE HOME v2", gotRemote)
	}
	if string(gotLocal) != "LOCAL HOME\n" {
		t.Fatalf("local notes.txt mutated to %q", gotLocal)
	}

	// 2b. Edit "<realRemoteHome>/notes.txt" after reading "~/notes.txt" shares the same canonical Tracker key.
	realRemoteHome, err := filepath.EvalSymlinks(remoteHome)
	if err != nil {
		t.Fatal(err)
	}
	editAbsHome, _ := json.Marshal(map[string]any{
		"path":  filepath.ToSlash(filepath.Join(realRemoteHome, "notes.txt")),
		"edits": []map[string]string{{"oldText": "REMOTE HOME v2", "newText": "REMOTE HOME v3"}},
	})
	res, err = et.Execute(context.Background(), "e1b", editAbsHome, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote edit <remoteHome>/notes.txt failed: err=%v text=%q", err, res.Text())
	}
	if strings.Contains(res.Text(), "had not been read") {
		t.Fatalf("Tracker key mismatch between ~/notes.txt read and <remoteHome>/notes.txt edit: %q", res.Text())
	}
	if b, _ := os.ReadFile(filepath.Join(remoteHome, "notes.txt")); string(b) != "REMOTE HOME v3\n" {
		t.Fatalf("remote notes.txt after abs home edit = %q, want REMOTE HOME v3", b)
	}

	// 2c. Even when localCWD == remoteHome, reading "~/notes.txt" does not strip localCWD into target.Dir.
	sameCWD := realRemoteHome
	sameMgr := remote.NewManager(sameCWD)
	if _, err := sameMgr.Connect("dev:" + remoteWork); err != nil {
		t.Fatalf("sameCWD Connect: %v", err)
	}
	defer sameMgr.Disconnect()
	sameRT := CreateReadTool(sameCWD, &ReadToolOptions{Operations: RemoteReadOperations(sameMgr, nil)})
	readSameArgs, _ := json.Marshal(map[string]any{"path": "~/notes.txt"})
	res, err = sameRT.Execute(context.Background(), "r-same", readSameArgs, nil)
	if err != nil || res.IsError || !strings.Contains(res.Text(), "REMOTE HOME v3") {
		t.Fatalf("remote read ~/ with localCWD==remoteHome = (err=%v, isErr=%v, text=%q)", err, res.IsError, res.Text())
	}

	// 3. Write "~/sub/new.txt" creates file under remote home only.
	writeArgs, _ := json.Marshal(map[string]any{"path": "~/sub/new.txt", "content": "fresh remote\n"})
	res, err = wt.Execute(context.Background(), "w1", writeArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote write ~/sub/new.txt failed: err=%v text=%q", err, res.Text())
	}
	if b, err := os.ReadFile(filepath.Join(remoteHome, "sub/new.txt")); err != nil || string(b) != "fresh remote\n" {
		t.Fatalf("remote sub/new.txt = (%q, %v)", b, err)
	}
	if _, err := os.Stat(filepath.Join(localHome, "sub/new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local sub/new.txt should not exist: %v", err)
	}

	// 4. Tracker key consistency: read relative "src/a.go", then write/edit absolute "<target.Dir>/src/a.go"
	// recognizes the file as already read without unread-file refusal.
	readRel, _ := json.Marshal(map[string]any{"path": "src/a.go"})
	if res, err := rt.Execute(context.Background(), "r2", readRel, nil); err != nil || res.IsError {
		t.Fatalf("remote read src/a.go: err=%v text=%q", err, res.Text())
	}
	editAbs, _ := json.Marshal(map[string]any{
		"path":  filepath.ToSlash(filepath.Join(target.Dir, "src/a.go")),
		"edits": []map[string]string{{"oldText": "var x = 1", "newText": "var x = 2"}},
	})
	res, err = et.Execute(context.Background(), "e2", editAbs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote edit absolute src/a.go: err=%v text=%q", err, res.Text())
	}
	if strings.Contains(res.Text(), "had not been read") {
		t.Fatalf("Tracker key mismatch between relative read and absolute edit: %q", res.Text())
	}

	// 5. ReserveMutationOrder returns ok=false when remote is active (never probes local FileMutationQueue).
	if ticket, ok := wt.ReserveMutationOrder(writeArgs); ok || ticket != nil {
		t.Fatalf("WriteTool.ReserveMutationOrder while remote active = (%v, %v), want (nil, false)", ticket, ok)
	}
	if ticket, ok := et.ReserveMutationOrder(editAbs); ok || ticket != nil {
		t.Fatalf("EditTool.ReserveMutationOrder while remote active = (%v, %v), want (nil, false)", ticket, ok)
	}

	// 6. After Disconnect, "~/notes.txt" reads local $HOME again.
	mgr.Disconnect()
	readLocalArgs, _ := json.Marshal(map[string]any{"path": "~/notes.txt"})
	res, err = rt.Execute(context.Background(), "r3", readLocalArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("post-disconnect read ~/ failed: err=%v text=%q", err, res.Text())
	}
	if !strings.Contains(res.Text(), "LOCAL HOME") {
		t.Fatalf("post-disconnect read ~/ = %q, want LOCAL HOME", res.Text())
	}
}

// µPi: guards RemoteBashOperations timeout enforcement, invalid timeout rejection, caller abort precedence,
// and direct BashTool{Remote: mgr} wiring without pre-wrapped Operations.
func TestRemoteBashOperationsHonorsTimeoutAndAbort(t *testing.T) {
	remoteDir := t.TempDir()
	setupFakeRemoteSSH(t, remoteDir)

	mgr := remote.NewManager(t.TempDir())
	if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer mgr.Disconnect()

	ops := &RemoteBashOperations{Remote: mgr, Local: CreateLocalBashOperations(nil)}

	// Invalid timeouts rejected.
	for _, bad := range []float64{0, -1} {
		timeout := bad
		_, err := ops.Exec(context.Background(), "echo hi", remoteDir, BashOperationsExecOptions{Timeout: &timeout})
		if err == nil || !strings.Contains(err.Error(), "Invalid timeout") {
			t.Fatalf("Timeout=%v err=%v, want Invalid timeout", bad, err)
		}
	}

	// Valid short timeout returns *ShellTimeoutError.
	short := 0.2
	_, err := ops.Exec(context.Background(), "sleep 5", remoteDir, BashOperationsExecOptions{Timeout: &short})
	var timeoutErr *ShellTimeoutError
	if !errors.As(err, &timeoutErr) || timeoutErr.Timeout != "0.2" {
		t.Fatalf("Exec timeout err = %v, want *ShellTimeoutError{Timeout: 0.2}", err)
	}

	// Caller abort wins over timeout.
	long := 10.0
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	_, err = ops.Exec(ctx, "sleep 5", remoteDir, BashOperationsExecOptions{Timeout: &long})
	if !errors.Is(err, errBashAborted) {
		t.Fatalf("Exec abort err = %v, want errBashAborted", err)
	}

	// Direct CreateBashTool with Remote set (Operations == nil) routes over SSH and formats timeout message.
	bt := CreateBashTool(t.TempDir(), &BashToolOptions{Remote: mgr})
	args, _ := json.Marshal(map[string]any{"command": "sleep 5", "timeout": 0.2})
	res, err := bt.Execute(context.Background(), "b1", args, nil)
	if err != nil {
		t.Fatalf("BashTool.Execute err: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Text(), "Command timed out after 0.2 seconds") {
		t.Fatalf("BashTool timeout result = (%v, %q)", res.IsError, res.Text())
	}
}

// µPi: guards dynamic local-only gating for Checks, nested AGENTS.md, markCatFilesRead,
// and CreateCodingTools search-touch hook across remote Connect/Disconnect transitions.
func TestRemoteActiveSkipsLocalChecksMarkCatAndSearchTouch(t *testing.T) {
	localDir := t.TempDir()
	remoteDir := t.TempDir()

	// Create matching sub/a.go + local sub/AGENTS.md on local disk and sub/a.go on remote disk.
	if err := os.MkdirAll(filepath.Join(localDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "sub/AGENTS.md"), []byte("LOCAL NESTED RULE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(localDir, "sub/a.go")
	if err := os.WriteFile(localFile, []byte("package sub\nconst v = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	localCatFile := filepath.Join(localDir, "sub/b.go")
	if err := os.WriteFile(localCatFile, []byte("package sub\nconst b = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(remoteDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, "sub/a.go"), []byte("package sub\nconst v = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, "sub/b.go"), []byte("package sub\nconst b = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	setupFakeRemoteSSH(t, remoteDir)
	mgr := remote.NewManager(localDir)
	if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer mgr.Disconnect()

	spy := &spyChecker{name: "spy"}
	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      localDir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	// Leave Tracker == nil so CreateCodingTools builds its default search-touch-hook tracker (tools.go).
	all := CreateCodingTools(localDir, &ToolsOptions{Remote: mgr, Checks: bgChecks})
	var rt *ReadTool
	var bt *BashTool
	var et *EditTool
	var wt *WriteTool
	for _, tool := range all {
		switch v := tool.(type) {
		case *ReadTool:
			rt = v
		case *BashTool:
			bt = v
		case *EditTool:
			et = v
		case *WriteTool:
			wt = v
		}
	}

	// While remote is active:
	// 1. Remote read must NOT trigger local Checks or attach local sub/AGENTS.md.
	readArgs, _ := json.Marshal(map[string]any{"path": "sub/a.go"})
	res, err := rt.Execute(context.Background(), "r1", readArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote read: err=%v text=%q", err, res.Text())
	}
	if strings.Contains(res.Text(), "LOCAL NESTED RULE") {
		t.Fatalf("remote read attached local AGENTS.md reminder: %q", res.Text())
	}

	// 2. Remote edit and write must NOT trigger local Checks.
	editArgs, _ := json.Marshal(map[string]any{
		"path":  "sub/a.go",
		"edits": []map[string]string{{"oldText": "const v = 1", "newText": "const v = 2"}},
	})
	if res, err := et.Execute(context.Background(), "e1", editArgs, nil); err != nil || res.IsError {
		t.Fatalf("remote edit: err=%v text=%q", err, res.Text())
	}
	writeArgs, _ := json.Marshal(map[string]any{"path": "sub/new.go", "content": "package sub\n"})
	if res, err := wt.Execute(context.Background(), "w1", writeArgs, nil); err != nil || res.IsError {
		t.Fatalf("remote write: err=%v text=%q", err, res.Text())
	}

	// 3. Remote bash `cat sub/b.go` must NOT mark localCatFile as read in tracker.
	bashArgs, _ := json.Marshal(map[string]any{"command": "cat sub/b.go"})
	if res, err := bt.Execute(context.Background(), "b1", bashArgs, nil); err != nil || res.IsError {
		t.Fatalf("remote bash cat: err=%v text=%q", err, res.Text())
	}
	if rt.Tracker.StateTracker().HasBeenRead(localCatFile) {
		t.Fatal("remote bash cat marked local file as read")
	}

	// Verify local spy checker was never run and local search contentCacheMap was not polluted while remote was active.
	bgChecks.Settle(context.Background(), nil)
	if got := spy.runs.Load(); got != 0 {
		t.Fatalf("local checker ran %d times while remote active, want 0", got)
	}
	target, _ := mgr.Target()
	remoteAKey := normalizeCacheKey(filepath.Join(target.Dir, "sub/a.go"))
	remoteNewKey := normalizeCacheKey(filepath.Join(target.Dir, "sub/new.go"))
	searchCacheMu.Lock()
	_, pollutedA := contentCacheMap[remoteAKey]
	_, pollutedNew := contentCacheMap[remoteNewKey]
	searchCacheMu.Unlock()
	if pollutedA || pollutedNew {
		t.Fatalf("CreateCodingTools search-touch hook polluted local contentCacheMap while remote active (a=%v new=%v)", pollutedA, pollutedNew)
	}

	// Disconnect and verify local hooks resume dynamically on the SAME tool instances!
	mgr.Disconnect()

	res, err = rt.Execute(context.Background(), "r2", readArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("local read after disconnect: err=%v text=%q", err, res.Text())
	}
	if !strings.Contains(res.Text(), "LOCAL NESTED RULE") {
		t.Fatalf("local read after disconnect missing local AGENTS.md reminder: %q", res.Text())
	}
	bgChecks.AwaitBaseline(context.Background(), localFile)
	if got := spy.runs.Load(); got == 0 {
		t.Fatal("local checker did not resume after Disconnect()")
	}
	localFileKey := normalizeCacheKey(localFile)
	searchCacheMu.Lock()
	_, cachedLocal := contentCacheMap[localFileKey]
	searchCacheMu.Unlock()
	if !cachedLocal {
		t.Fatal("CreateCodingTools search-touch hook did not resume updating local contentCacheMap after Disconnect()")
	}

	if res, err := bt.Execute(context.Background(), "b2", bashArgs, nil); err != nil || res.IsError {
		t.Fatalf("local bash cat after disconnect: err=%v text=%q", err, res.Text())
	}
	if !rt.Tracker.StateTracker().HasBeenRead(localCatFile) {
		t.Fatal("local bash cat after disconnect did not mark local file as read")
	}
}

// µPi: guards PiG parity when callers supply ReadOperations/WriteOperations/EditOperations with only exported fields set.
func TestOperationsExportedFieldsFallbackParity(t *testing.T) {
	dir := t.TempDir()
	stored := map[string]string{
		filepath.Join(dir, "f.txt"): "hello world\n",
	}

	rt := &ReadTool{
		CWD: dir,
		Operations: &ReadOperations{
			Access:   func(p string) error { return nil },
			ReadFile: func(p string) ([]byte, error) { return []byte(stored[p]), nil },
		},
	}
	readArgs, _ := json.Marshal(map[string]any{"path": "f.txt"})
	res, err := rt.Execute(context.Background(), "r1", readArgs, nil)
	if err != nil || res.IsError || !strings.Contains(res.Text(), "hello world") {
		t.Fatalf("exported ReadOperations failed: err=%v res=%+v", err, res)
	}

	et := &EditTool{
		CWD: dir,
		Operations: &EditOperations{
			Access:    func(p string) error { return nil },
			ReadFile:  func(p string) ([]byte, error) { return []byte(stored[p]), nil },
			WriteFile: func(p, c string) error { stored[p] = c; return nil },
		},
	}
	editArgs, _ := json.Marshal(map[string]any{
		"path":  "f.txt",
		"edits": []map[string]string{{"oldText": "world", "newText": "pig"}},
	})
	res, err = et.Execute(context.Background(), "e1", editArgs, nil)
	if err != nil || res.IsError || stored[filepath.Join(dir, "f.txt")] != "hello pig\n" {
		t.Fatalf("exported EditOperations failed: err=%v res=%+v stored=%q", err, res, stored[filepath.Join(dir, "f.txt")])
	}

	wt := &WriteTool{
		CWD: dir,
		Operations: &WriteOperations{
			Mkdir:     func(string) error { return nil },
			WriteFile: func(p, c string) error { stored[p] = c; return nil },
			ReadExisting: func(p string) (string, bool, error) {
				v, ok := stored[p]
				return v, ok, nil
			},
		},
	}
	writeArgs, _ := json.Marshal(map[string]any{"path": "new.txt", "content": "written\n"})
	res, err = wt.Execute(context.Background(), "w1", writeArgs, nil)
	if err != nil || res.IsError || stored[filepath.Join(dir, "new.txt")] != "written\n" {
		t.Fatalf("exported WriteOperations failed: err=%v res=%+v", err, res)
	}
}

// µPi: guards that remote tools never strip localCWD from remote absolute paths (both when localCWD == remoteHome
// and when a remote absolute path happens to coincide with localCWD while remoteDir is elsewhere).
func TestRemoteToolsLocalCWDEqualsRemoteHomeAndCoincidingAbsPath(t *testing.T) {
	remoteHome := t.TempDir()
	realRemoteHome, err := filepath.EvalSymlinks(remoteHome)
	if err != nil {
		t.Fatal(err)
	}
	remoteWork := filepath.Join(realRemoteHome, "work")
	if err := os.MkdirAll(remoteWork, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realRemoteHome, "notes.txt"), []byte("HOME_V1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteWork, "notes.txt"), []byte("WORK_DECOY\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	setupFakeRemoteSSH(t, realRemoteHome)

	// Case 1: localCWD == realRemoteHome, connected to ~/work.
	mgr := remote.NewManager(realRemoteHome)
	if _, err := mgr.Connect("dev:~/work"); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer mgr.Disconnect()

	tracker := filetracking.NewTracker()
	rt := CreateReadTool(realRemoteHome, &ReadToolOptions{Operations: RemoteReadOperations(mgr, nil), Tracker: tracker})
	et := CreateEditTool(realRemoteHome, &EditToolOptions{Operations: RemoteEditOperations(mgr, nil), Tracker: tracker})

	readArgs, _ := json.Marshal(map[string]any{"path": "~/notes.txt"})
	if res, err := rt.Execute(context.Background(), "r1", readArgs, nil); err != nil || res.IsError || !strings.Contains(res.Text(), "HOME_V1") {
		t.Fatalf("remote read ~/notes.txt = (err=%v, isErr=%v, text=%q)", err, res.IsError, res.Text())
	}

	// Edit via explicit absolute path <realRemoteHome>/notes.txt must edit realRemoteHome/notes.txt, NOT work/notes.txt,
	// and must share the Tracker key from the ~/notes.txt read.
	absHomeNote := filepath.ToSlash(filepath.Join(realRemoteHome, "notes.txt"))
	editArgs, _ := json.Marshal(map[string]any{
		"path":  absHomeNote,
		"edits": []map[string]string{{"oldText": "HOME_V1", "newText": "HOME_V2"}},
	})
	res, err := et.Execute(context.Background(), "e1", editArgs, nil)
	if err != nil || res.IsError {
		t.Fatalf("remote edit <remoteHome>/notes.txt = (err=%v, isErr=%v, text=%q)", err, res.IsError, res.Text())
	}
	if strings.Contains(res.Text(), "had not been read") {
		t.Fatalf("Tracker key mismatch when localCWD == remoteHome: %q", res.Text())
	}
	if b, _ := os.ReadFile(filepath.Join(realRemoteHome, "notes.txt")); string(b) != "HOME_V2\n" {
		t.Fatalf("realRemoteHome/notes.txt = %q, want HOME_V2", b)
	}
	if b, _ := os.ReadFile(filepath.Join(remoteWork, "notes.txt")); string(b) != "WORK_DECOY\n" {
		t.Fatalf("decoy work/notes.txt was corrupted to %q", b)
	}

	// Case 2: remote absolute path coincides with localCWD even though remoteDir and remoteHome are elsewhere.
	sharedDir := t.TempDir()
	realSharedDir, err := filepath.EvalSymlinks(sharedDir)
	if err != nil {
		t.Fatal(err)
	}
	sharedFile := filepath.Join(realSharedDir, "cfg.txt")
	if err := os.WriteFile(sharedFile, []byte("SHARED_V1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr2 := remote.NewManager(realSharedDir)
	if _, err := mgr2.Connect("dev:" + remoteWork); err != nil {
		t.Fatalf("Connect mgr2: %v", err)
	}
	defer mgr2.Disconnect()
	rt2 := CreateReadTool(realSharedDir, &ReadToolOptions{Operations: RemoteReadOperations(mgr2, nil)})
	wt2 := CreateWriteTool(realSharedDir, &WriteToolOptions{Operations: RemoteWriteOperations(mgr2, nil)})
	readShared, _ := json.Marshal(map[string]any{"path": filepath.ToSlash(sharedFile)})
	if res, err := rt2.Execute(context.Background(), "r2", readShared, nil); err != nil || res.IsError || !strings.Contains(res.Text(), "SHARED_V1") {
		t.Fatalf("remote read coinciding abs path = (err=%v, isErr=%v, text=%q)", err, res.IsError, res.Text())
	}
	writeShared, _ := json.Marshal(map[string]any{"path": filepath.ToSlash(filepath.Join(realSharedDir, "new.txt")), "content": "SHARED_NEW\n"})
	if res, err := wt2.Execute(context.Background(), "w2", writeShared, nil); err != nil || res.IsError {
		t.Fatalf("remote write coinciding abs path = (err=%v, isErr=%v, text=%q)", err, res.IsError, res.Text())
	}
	if b, err := os.ReadFile(filepath.Join(realSharedDir, "new.txt")); err != nil || string(b) != "SHARED_NEW\n" {
		t.Fatalf("coinciding abs path write landed elsewhere: (%q, %v)", b, err)
	}
	if _, err := os.Stat(filepath.Join(remoteWork, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("coinciding abs path wrongly stripped localCWD into remoteWork/new.txt: %v", err)
	}
}

// µPi: guards that mid-call Disconnect()/Connect() never redirects remote tool calls to local disk/execution
// (or vice versa), and that RemoteBashOperations with nil Local fails closed without panicking.
func TestRemoteToolsMidCallDisconnectFailsClosed(t *testing.T) {
	remoteDir := t.TempDir()
	localToolCWD := t.TempDir()
	if err := os.WriteFile(filepath.Join(remoteDir, "rel.txt"), []byte("REMOTE_LINE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setupFakeRemoteSSH(t, remoteDir)

	// Isolate process CWD into a temp dir so any accidental local fallback write/read is detectable.
	procDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(procDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	// Place a decoy file in procDir that must NEVER be read or overwritten by a remote call.
	if err := os.WriteFile(filepath.Join(procDir, "secret.txt"), []byte("LOCAL_SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("read_mid_call_disconnect", func(t *testing.T) {
		mgr := remote.NewManager(localToolCWD)
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer mgr.Disconnect()
		if err := os.WriteFile(filepath.Join(remoteDir, "secret.txt"), []byte("REMOTE_SECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		baseDetectCalled := false
		ops := RemoteReadOperations(mgr, &ReadOperations{
			DetectImageMimeType: func(string) (string, error) {
				baseDetectCalled = true
				return "", nil
			},
		})
		origAccess := ops.accessCtx
		ops.accessCtx = func(ctx context.Context, p string) error {
			if err := origAccess(ctx, p); err != nil {
				return err
			}
			mgr.Disconnect()
			return nil
		}
		rt := CreateReadTool(localToolCWD, &ReadToolOptions{Operations: ops})
		args, _ := json.Marshal(map[string]any{"path": "secret.txt"})
		res, err := rt.Execute(context.Background(), "r-disc", args, nil)
		if err != nil {
			t.Fatalf("ReadTool err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Text(), "remote session is not active") {
			t.Fatalf("ReadTool mid-call disconnect = (isErr=%v, text=%q), want remote session is not active", res.IsError, res.Text())
		}
		if strings.Contains(res.Text(), "LOCAL_SECRET") {
			t.Fatalf("ReadTool leaked local file after Disconnect: %q", res.Text())
		}
		if baseDetectCalled {
			t.Fatal("ReadTool called local base.DetectImageMimeType during remote call")
		}
	})

	t.Run("write_mid_call_disconnect", func(t *testing.T) {
		mgr := remote.NewManager(localToolCWD)
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer mgr.Disconnect()

		// Disconnect between readExistingCtx and mkdirCtx/writeFileCtx with a ~/ path.
		ops := RemoteWriteOperations(mgr, nil)
		origReadExisting := ops.readExistingCtx
		ops.readExistingCtx = func(ctx context.Context, p string) (string, bool, error) {
			s, ok, err := origReadExisting(ctx, p)
			mgr.Disconnect()
			return s, ok, err
		}
		tracker := filetracking.NewTracker()
		wt := CreateWriteTool(localToolCWD, &WriteToolOptions{Operations: ops, Tracker: tracker})
		args, _ := json.Marshal(map[string]any{"path": "~/sub/new.txt", "content": "SHOULD_NOT_LAND_LOCALLY\n"})
		res, err := wt.Execute(context.Background(), "w-disc", args, nil)
		if err != nil {
			t.Fatalf("WriteTool err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Text(), "remote session is not active") {
			t.Fatalf("WriteTool mid-call disconnect = (isErr=%v, text=%q), want remote session is not active", res.IsError, res.Text())
		}
		if _, err := os.Stat(filepath.Join(procDir, "~")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("WriteTool created local literal ~ directory in procDir: %v", err)
		}
		if _, err := os.Stat(filepath.Join(localToolCWD, "~")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("WriteTool created local literal ~ directory in localToolCWD: %v", err)
		}

		// Also verify Disconnect right before writeFileCtx fails closed.
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Reconnect: %v", err)
		}
		ops2 := RemoteWriteOperations(mgr, nil)
		origMkdir := ops2.mkdirCtx
		ops2.mkdirCtx = func(ctx context.Context, d string) error {
			if err := origMkdir(ctx, d); err != nil {
				return err
			}
			mgr.Disconnect()
			return nil
		}
		wt2 := CreateWriteTool(localToolCWD, &WriteToolOptions{Operations: ops2})
		args2, _ := json.Marshal(map[string]any{"path": "newlocal.txt", "content": "SHOULD_NOT_LAND\n"})
		res2, err := wt2.Execute(context.Background(), "w-disc2", args2, nil)
		if err != nil {
			t.Fatalf("WriteTool2 err: %v", err)
		}
		if !res2.IsError || !strings.Contains(res2.Text(), "remote session is not active") {
			t.Fatalf("WriteTool2 mid-call disconnect = (isErr=%v, text=%q), want remote session is not active", res2.IsError, res2.Text())
		}
		if _, err := os.Stat(filepath.Join(procDir, "newlocal.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("WriteTool2 wrote newlocal.txt into procDir: %v", err)
		}
	})

	t.Run("edit_mid_call_disconnect", func(t *testing.T) {
		mgr := remote.NewManager(localToolCWD)
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer mgr.Disconnect()

		ops := RemoteEditOperations(mgr, nil)
		origRead := ops.readFileCtx
		ops.readFileCtx = func(ctx context.Context, p string) ([]byte, error) {
			b, err := origRead(ctx, p)
			mgr.Disconnect()
			return b, err
		}
		et := CreateEditTool(localToolCWD, &EditToolOptions{Operations: ops})
		args, _ := json.Marshal(map[string]any{
			"path":  "rel.txt",
			"edits": []map[string]string{{"oldText": "REMOTE_LINE", "newText": "SHOULD_NOT_LAND_LOCALLY"}},
		})
		res, err := et.Execute(context.Background(), "e-disc", args, nil)
		if err != nil {
			t.Fatalf("EditTool err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Text(), "remote session is not active") {
			t.Fatalf("EditTool mid-call disconnect = (isErr=%v, text=%q), want remote session is not active", res.IsError, res.Text())
		}
		if _, err := os.Stat(filepath.Join(procDir, "rel.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("EditTool wrote rel.txt to local process CWD after mid-call Disconnect: %v", err)
		}
		if _, err := os.Stat(filepath.Join(localToolCWD, "rel.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("EditTool wrote rel.txt to localToolCWD after mid-call Disconnect: %v", err)
		}
	})

	t.Run("bash_mid_call_disconnect_connect_and_nil_local", func(t *testing.T) {
		mgr := remote.NewManager(localToolCWD)
		// Disconnected RemoteBashOperations with nil Local must return ErrNotActive without panicking.
		nilLocalOps := &RemoteBashOperations{Remote: mgr, Local: nil}
		if _, err := nilLocalOps.Exec(context.Background(), "echo hi", localToolCWD, BashOperationsExecOptions{}); !errors.Is(err, remote.ErrNotActive) {
			t.Fatalf("nil Local Exec err = %v, want remote.ErrNotActive", err)
		}

		// Mid-call Disconnect after BashTool pinned remote mode must fail closed with zero local execution.
		if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
			t.Fatalf("Connect: %v", err)
		}
		defer mgr.Disconnect()
		localMarker := filepath.Join(procDir, "should_not_exec_locally")
		btRemote := CreateBashTool(localToolCWD, &BashToolOptions{
			Operations: &RemoteBashOperations{Remote: mgr, Local: CreateLocalBashOperations(nil)},
			SpawnHook: func(ctx BashSpawnContext) BashSpawnContext {
				mgr.Disconnect()
				return ctx
			},
		})
		args, _ := json.Marshal(map[string]any{"command": "touch " + remote.ShellQuote(localMarker)})
		res, err := btRemote.Execute(context.Background(), "b-disc", args, nil)
		if err != nil {
			t.Fatalf("BashTool err: %v", err)
		}
		if !res.IsError || !strings.Contains(res.Text(), "remote session is not active") {
			t.Fatalf("BashTool mid-call disconnect = (isErr=%v, text=%q), want remote session is not active", res.IsError, res.Text())
		}
		if _, err := os.Stat(localMarker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("BashTool executed locally after mid-call Disconnect (marker exists)")
		}

		// Mid-call Connect after BashTool pinned local mode must still execute locally (not remotely).
		if mgr.Active() {
			mgr.Disconnect()
		}
		btLocal := CreateBashTool(localToolCWD, &BashToolOptions{
			Operations: &RemoteBashOperations{Remote: mgr, Local: CreateLocalBashOperations(nil)},
			SpawnHook: func(ctx BashSpawnContext) BashSpawnContext {
				_, _ = mgr.Connect("dev:" + remoteDir)
				return ctx
			},
		})
		argsPwd, _ := json.Marshal(map[string]any{"command": "pwd -P"})
		resLocal, err := btLocal.Execute(context.Background(), "b-conn", argsPwd, nil)
		if err != nil || resLocal.IsError {
			t.Fatalf("BashTool mid-call connect = (err=%v, isErr=%v, text=%q)", err, resLocal.IsError, resLocal.Text())
		}
		realLocalCWD, _ := filepath.EvalSymlinks(localToolCWD)
		if strings.TrimSpace(resLocal.Text()) != realLocalCWD {
			t.Fatalf("BashTool mid-call connect ran remotely in %q, want local %q", strings.TrimSpace(resLocal.Text()), realLocalCWD)
		}
	})
}
