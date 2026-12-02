package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeFakeSSH(t *testing.T, extraScript string) (scriptPath, logPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake ssh script test skipped on Windows")
	}
	dir := t.TempDir()
	logPath = filepath.Join(dir, "ssh.log")
	scriptPath = filepath.Join(dir, "fake-ssh.sh")
	body := `#!/bin/sh
if [ -n "${FAKE_SSH_LOG:-}" ]; then
  printf 'CALL:' >> "$FAKE_SSH_LOG"
  for a in "$@"; do
    printf ' [%s]' "$a" >> "$FAKE_SSH_LOG"
  done
  printf '\n' >> "$FAKE_SSH_LOG"
fi
if [ -n "${FAKE_SSH_STDERR:-}" ]; then
  printf '%s\n' "$FAKE_SSH_STDERR" >&2
fi
if [ -n "${FAKE_SSH_HOME:-}" ]; then
  export HOME="$FAKE_SSH_HOME"
  cd "$HOME" || exit 1
fi
` + extraScript + `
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
if [ -n "${FAKE_SSH_EXIT:-}" ]; then
  exit "$FAKE_SSH_EXIT"
fi
# Skip host argument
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
	t.Setenv("FAKE_SSH_LOG", logPath)
	return scriptPath, logPath
}

func readSSHLog(t *testing.T, logPath string) []string {
	t.Helper()
	b, err := os.ReadFile(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

// µPi: guards ParseTarget IPv6 bracket handling and injection-safe validation of host and user components.
func TestParseTarget(t *testing.T) {
	valid := []struct {
		spec string
		want Target
	}{
		{"dev", Target{Host: "dev", Dir: "."}},
		{"dev:", Target{Host: "dev", Dir: "."}},
		{"dev:/opt/app", Target{Host: "dev", Dir: "/opt/app"}},
		{"user@dev", Target{Host: "user@dev", Dir: "."}},
		{"user@dev:/opt/app", Target{Host: "user@dev", Dir: "/opt/app"}},
		{"dev:~/Projects/Radiance", Target{Host: "dev", Dir: "~/Projects/Radiance"}},
		{"dev:~/dir with spaces", Target{Host: "dev", Dir: "~/dir with spaces"}},
		{"dev:/tmp/a@b:c", Target{Host: "dev", Dir: "/tmp/a@b:c"}},
		{"dev:/tmp/[bracket]", Target{Host: "dev", Dir: "/tmp/[bracket]"}},
		{"alice@corp.com@bastion:/app", Target{Host: "alice@corp.com@bastion", Dir: "/app"}},
		{"alice@corp.com@[::1]:/app", Target{Host: "alice@corp.com@::1", Dir: "/app"}},
		{"[::1]", Target{Host: "::1", Dir: "."}},
		{"[::1]:", Target{Host: "::1", Dir: "."}},
		{"[::1]:/dir", Target{Host: "::1", Dir: "/dir"}},
		{"user@[::1]", Target{Host: "user@::1", Dir: "."}},
		{"user@[::1]:/dir", Target{Host: "user@::1", Dir: "/dir"}},
		{"[2001:db8::1]:~/work", Target{Host: "2001:db8::1", Dir: "~/work"}},
		{"[fe80::1%eth0]:/tmp", Target{Host: "fe80::1%eth0", Dir: "/tmp"}},
		{"  user@dev:/opt/app  ", Target{Host: "user@dev", Dir: "/opt/app"}},
	}
	for _, tc := range valid {
		got, err := ParseTarget(tc.spec)
		if err != nil {
			t.Errorf("ParseTarget(%q) unexpected error: %v", tc.spec, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseTarget(%q) = %+v, want %+v", tc.spec, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		":/dir",
		"-oProxyCommand=evil:/dir",
		"-Jjump",
		"user@-bad:/dir",
		"-user@host:/dir",
		"[-oFoo=bar]:/dir",
		"user@[-evil]:/dir",
		"-user@[::1]:/dir",
		"[user@-evil]:/dir",
		"[user@host]:/dir",
		"user@[a@-b]:/dir",
		"bad host:/dir",
		"bad\thost:/dir",
		"bad\nhost:/dir",
		"bad\rhost:/dir",
		"bad\x00host:/dir",
		"bad\x1bhost:/dir",
		"bad\x7fhost:/dir",
		"bad user@host:/dir",
		"dev :/dir",
		"@host:/dir",
		"user@:/dir",
		"[]",
		"[]:/dir",
		"[::1",
		"[::1]extra",
		"[::1]/dir",
		"foo[::1]:/dir",
		"@[::1]:/dir",
		"host]:/dir",
		"::1",
		"dev:/tmp/a\x00b",
	}
	for _, spec := range invalid {
		if got, err := ParseTarget(spec); err == nil {
			t.Errorf("ParseTarget(%q) = %+v, want error", spec, got)
		}
	}
}

// µPi: guards SSH hardening flags (--, ConnectTimeout, ServerAlive*) on both Connect and Disconnect.
func TestSSHArgsAndDisconnectFlags(t *testing.T) {
	_, logPath := writeFakeSSH(t, "")
	remoteDir := t.TempDir()

	mgr := NewManager(t.TempDir())
	if _, err := mgr.Connect("user@[::1]:" + remoteDir); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	mgr.Disconnect()

	lines := readSSHLog(t, logPath)
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 ssh invocations (connect + disconnect), got %d: %v", len(lines), lines)
	}
	connectLine := lines[0]
	for _, want := range []string{
		"[-o] [BatchMode=yes]",
		"[-o] [ControlMaster=auto]",
		"[-o] [ControlPersist=600]",
		"[-o] [ConnectTimeout=10]",
		"[-o] [ServerAliveInterval=30]",
		"[-o] [ServerAliveCountMax=3]",
		"[--] [user@::1]",
	} {
		if !strings.Contains(connectLine, want) {
			t.Errorf("connect args %q missing %q", connectLine, want)
		}
	}

	disconnectLine := lines[len(lines)-1]
	for _, want := range []string{
		"[-o] [BatchMode=yes]",
		"[-o] [ConnectTimeout=10]",
		"[-o] [ServerAliveInterval=30]",
		"[-o] [ServerAliveCountMax=3]",
		"[-O] [exit]",
		"[--] [user@::1]",
	} {
		if !strings.Contains(disconnectLine, want) {
			t.Errorf("disconnect args %q missing %q", disconnectLine, want)
		}
	}
}

// µPi: guards per-user 0700 ControlPath dir, symlink rejection, <104B Unix socket limit, and uniqueness across managers/reconnects.
func TestControlPathDirModeLengthAndUniqueness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket path mode/length tests skipped on Windows")
	}

	// Use a short baseTmp so TMPDIR stays well under the 86-byte threshold (exercising the primary path).
	baseTmp, err := os.MkdirTemp("/tmp", "us-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseTmp) })
	t.Setenv("TMPDIR", baseTmp)

	m1 := NewManager("/tmp")
	sock1, err := m1.newControlSocketPath("dev.example")
	if err != nil {
		t.Fatalf("newControlSocketPath: %v", err)
	}
	wantDir := filepath.Join(baseTmp, fmt.Sprintf("upi-ssh-%d", os.Getuid()))
	if filepath.Dir(sock1) != wantDir {
		t.Fatalf("socket dir = %q, want %q", filepath.Dir(sock1), wantDir)
	}
	if len(sock1) > 86 {
		t.Fatalf("socket path too long (%d bytes): %q", len(sock1), sock1)
	}
	info, err := os.Stat(wantDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("socket dir mode = %o, want 0700", perm)
	}

	// Reconnect on same manager produces a distinct socket path.
	sock1b, err := m1.newControlSocketPath("dev.example")
	if err != nil {
		t.Fatal(err)
	}
	if sock1 == sock1b {
		t.Fatalf("same manager reconnect reused socket path %q", sock1)
	}

	// Separate manager connecting to same host produces a distinct socket path.
	m2 := NewManager("/tmp")
	sock2, err := m2.newControlSocketPath("dev.example")
	if err != nil {
		t.Fatal(err)
	}
	if sock1 == sock2 || sock1b == sock2 {
		t.Fatalf("distinct managers collided on socket path %q", sock2)
	}

	// Symlink at socket dir must be rejected.
	symBase := t.TempDir()
	realTarget := filepath.Join(symBase, "target")
	if err := os.MkdirAll(realTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(symBase, fmt.Sprintf("upi-ssh-%d", os.Getuid()))
	if err := os.Symlink(realTarget, symDir); err != nil {
		t.Fatal(err)
	}
	if err := ensureControlSocketDir(symDir); err == nil {
		t.Fatal("expected ensureControlSocketDir to reject symlink")
	}

	// Simulate macOS 49-byte TMPDIR (/var/folders/xx/<30chars>/T): stays inside TMPDIR and <= 86 bytes (<104B sun_path).
	padLen := max(49-len(baseTmp)-1, 1)
	macTmp := filepath.Join(baseTmp, strings.Repeat("m", padLen))
	if err := os.MkdirAll(macTmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", macTmp)
	sockMac, err := m1.newControlSocketPath("dev.example")
	if err != nil {
		t.Fatalf("macOS-length newControlSocketPath: %v", err)
	}
	if len(sockMac) > 86 {
		t.Fatalf("macOS-length socket path too long (%d bytes): %q", len(sockMac), sockMac)
	}
	if filepath.Dir(sockMac) != filepath.Join(macTmp, fmt.Sprintf("upi-ssh-%d", os.Getuid())) {
		t.Fatalf("macOS-length TMPDIR unexpectedly fell back: %q", sockMac)
	}

	// Oversized TMPDIR (> 80 bytes) falls back cleanly to /tmp/upi-ssh-<uid> staying <= 86 bytes (<104B).
	longTmp := filepath.Join(baseTmp, strings.Repeat("a", 45), strings.Repeat("b", 45))
	if err := os.MkdirAll(longTmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", longTmp)
	sockFallback, err := m1.newControlSocketPath("dev.example")
	if err != nil {
		t.Fatalf("fallback newControlSocketPath: %v", err)
	}
	if len(sockFallback) >= 104 || len(sockFallback) > 86 {
		t.Fatalf("fallback socket path too long (%d bytes): %q", len(sockFallback), sockFallback)
	}
	if filepath.Dir(sockFallback) != filepath.Join("/tmp", fmt.Sprintf("upi-ssh-%d", os.Getuid())) {
		t.Fatalf("oversized TMPDIR did not fall back to /tmp/upi-ssh-<uid>: %q", sockFallback)
	}
}

// µPi: guards atomic reconnect (closing prior master on success, preserving prior connection and closing new socket on failure).
func TestConnectReconnectDisconnectsPriorMaster(t *testing.T) {
	_, logPath := writeFakeSSH(t, "")
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	mgr := NewManager(t.TempDir())
	t1, err := mgr.Connect("hostA:" + dir1)
	if err != nil {
		t.Fatalf("first Connect failed: %v", err)
	}
	mgr.mu.RLock()
	sock1 := mgr.controlPath
	mgr.mu.RUnlock()

	t2, err := mgr.Connect("hostB:" + dir2)
	if err != nil {
		t.Fatalf("second Connect failed: %v", err)
	}
	if t2.Host != "hostB" || t2.Dir == t1.Dir {
		t.Fatalf("unexpected second target: %+v (first: %+v)", t2, t1)
	}

	lines := readSSHLog(t, logPath)
	closedFirst := false
	for _, line := range lines {
		if strings.Contains(line, "[-S] ["+sock1+"] [-O] [exit] [--] [hostA]") {
			closedFirst = true
			break
		}
	}
	if !closedFirst {
		t.Fatalf("reconnect did not close prior ControlMaster %q; log:\n%s", sock1, strings.Join(lines, "\n"))
	}

	// Failed reconnect to missing directory cleans up its new socket and preserves active hostB connection.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	beforeCount := len(readSSHLog(t, logPath))
	if _, err := mgr.Connect("hostC:" + missingDir); err == nil {
		t.Fatal("expected Connect to missing dir to fail")
	}
	if !mgr.Active() {
		t.Fatal("failed reconnect must preserve prior active connection")
	}
	got, ok := mgr.Target()
	if !ok || got != t2 {
		t.Fatalf("Target() after failed reconnect = (%+v, %v), want (%+v, true)", got, ok, t2)
	}
	afterLines := readSSHLog(t, logPath)[beforeCount:]
	cleanedFailed := false
	for _, line := range afterLines {
		if strings.Contains(line, "[-O] [exit] [--] [hostC]") {
			cleanedFailed = true
			break
		}
	}
	if !cleanedFailed {
		t.Fatalf("failed reconnect did not close new ControlMaster for hostC; log:\n%s", strings.Join(afterLines, "\n"))
	}
}

// µPi: guards remote tilde/symlink canonicalization via pwd -P and failure on missing target dir.
func TestConnectCanonicalizesTildeAndFailsOnMissingDir(t *testing.T) {
	writeFakeSSH(t, "")
	remoteHome := t.TempDir()
	realHome, err := filepath.EvalSymlinks(remoteHome)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SSH_HOME", remoteHome)

	subdirs := []string{
		"Projects/Radiance",
		"dir with spaces",
		"quote'dir",
	}
	for _, sub := range subdirs {
		if err := os.MkdirAll(filepath.Join(remoteHome, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	symlinkDir := filepath.Join(remoteHome, "link-proj")
	if err := os.Symlink(filepath.Join(remoteHome, "Projects/Radiance"), symlinkDir); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		spec    string
		wantDir string
	}{
		{"dev", realHome},
		{"dev:~", realHome},
		{"dev:~/Projects/Radiance", filepath.Join(realHome, "Projects/Radiance")},
		{"dev:~/dir with spaces", filepath.Join(realHome, "dir with spaces")},
		{"dev:~/quote'dir", filepath.Join(realHome, "quote'dir")},
		{"dev:" + symlinkDir, filepath.Join(realHome, "Projects/Radiance")},
	}
	for _, tc := range cases {
		mgr := NewManager(t.TempDir())
		got, err := mgr.Connect(tc.spec)
		if err != nil {
			t.Errorf("Connect(%q) error: %v", tc.spec, err)
			continue
		}
		if got.Dir != tc.wantDir {
			t.Errorf("Connect(%q).Dir = %q, want %q", tc.spec, got.Dir, tc.wantDir)
		}
		if resolvedTilde := mgr.ResolveRemotePath("~/Projects/Radiance"); resolvedTilde != filepath.Join(realHome, "Projects/Radiance") {
			t.Errorf("Connect(%q) ResolveRemotePath(~/Projects/Radiance) = %q, want %q", tc.spec, resolvedTilde, filepath.Join(realHome, "Projects/Radiance"))
		}
		mgr.Disconnect()
	}

	// Noisy shell rc stdout (both newline-terminated and non-newline-terminated) before printf markers is safely ignored.
	for _, banner := range []string{
		`printf 'Welcome banner on stdout\n'`,
		`printf 'Welcome banner without trailing newline: '`,
	} {
		writeFakeSSH(t, banner)
		mgrNoisy := NewManager(t.TempDir())
		gotNoisy, err := mgrNoisy.Connect("dev:~/Projects/Radiance")
		if err != nil {
			t.Fatalf("Connect with noisy stdout (%s) failed: %v", banner, err)
		}
		if gotNoisy.Dir != filepath.Join(realHome, "Projects/Radiance") {
			t.Fatalf("noisy stdout (%s) Connect Dir = %q, want %q", banner, gotNoisy.Dir, filepath.Join(realHome, "Projects/Radiance"))
		}
		if gotHome := mgrNoisy.ResolveRemotePath("~/notes.txt"); gotHome != filepath.Join(realHome, "notes.txt") {
			t.Fatalf("noisy stdout (%s) ResolveRemotePath(~/notes.txt) = %q, want %q", banner, gotHome, filepath.Join(realHome, "notes.txt"))
		}
		mgrNoisy.Disconnect()
	}

	// Empty HOME="" and unset HOME must both leave remoteHome == "" (never falsely capturing targetDir).
	targetWork := filepath.Join(realHome, "Projects/Radiance")
	for _, envCase := range []struct {
		name  string
		extra string
	}{
		{"empty_home", `export HOME=""`},
		{"unset_home", `unset HOME`},
	} {
		t.Run(envCase.name, func(t *testing.T) {
			writeFakeSSH(t, envCase.extra)
			t.Setenv("FAKE_SSH_HOME", "")
			mgrNoHome := NewManager(t.TempDir())
			got, err := mgrNoHome.Connect("dev:" + targetWork)
			if err != nil {
				t.Fatalf("Connect (%s) failed: %v", envCase.name, err)
			}
			defer mgrNoHome.Disconnect()
			if got.Dir != targetWork {
				t.Fatalf("Connect (%s).Dir = %q, want %q", envCase.name, got.Dir, targetWork)
			}
			if gotTilde := mgrNoHome.ResolveRemotePath("~/notes.txt"); gotTilde != "~/notes.txt" {
				t.Fatalf("Connect (%s) falsely captured remoteHome: ResolveRemotePath(~/notes.txt) = %q, want ~/notes.txt", envCase.name, gotTilde)
			}
		})
	}
	writeFakeSSH(t, "")
	t.Setenv("FAKE_SSH_HOME", remoteHome)

	// Missing paths fail with error and leave Active() == false.
	for _, bad := range []string{"dev:~/does-not-exist", "dev:/nonexistent-upi-path-12345"} {
		mgr := NewManager(t.TempDir())
		if _, err := mgr.Connect(bad); err == nil {
			t.Errorf("Connect(%q) succeeded, want error", bad)
		}
		if mgr.Active() {
			t.Errorf("Connect(%q) left Active() == true", bad)
		}
	}
}

// µPi: guards strict stdout/stderr separation in ReadFile, Access, WriteFile, and Mkdir even when SSH emits MOTD/warnings on stderr.
func TestReadFileAccessWriteFileStderrIsolation(t *testing.T) {
	writeFakeSSH(t, "")
	remoteHome := t.TempDir()
	remoteDir := filepath.Join(remoteHome, "work")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SSH_HOME", remoteHome)
	t.Setenv("FAKE_SSH_STDERR", "Warning: Permanently added 'dev' (ED25519)\nMOTD line")

	mgr := NewManager(t.TempDir())
	if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer mgr.Disconnect()

	ctx := context.Background()
	rawBytes := []byte{0x00, 'h', 'e', 'l', 'l', 'o', 0xff, 'n', 'o', 'N', 'L'}
	if err := mgr.WriteFile(ctx, "sub dir/quote'file.bin", rawBytes); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := mgr.Access(ctx, "sub dir/quote'file.bin"); err != nil {
		t.Fatalf("Access failed on existing file: %v", err)
	}
	got, err := mgr.ReadFile(ctx, "sub dir/quote'file.bin")
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if !bytes.Equal(got, rawBytes) {
		t.Fatalf("ReadFile bytes corrupted by stderr: got %x, want %x", got, rawBytes)
	}

	// WriteFile & ReadFile via remote ~/ path (both with Connect-captured remoteHome and unquoted ~/'rest' fallback).
	if err := mgr.WriteFile(ctx, "~/home-sub/note.txt", []byte("remote home text")); err != nil {
		t.Fatalf("WriteFile ~/ failed: %v", err)
	}
	homeGot, err := mgr.ReadFile(ctx, "~/home-sub/note.txt")
	if err != nil {
		t.Fatalf("ReadFile ~/ failed: %v", err)
	}
	if string(homeGot) != "remote home text" {
		t.Fatalf("ReadFile ~/ = %q, want %q", homeGot, "remote home text")
	}

	// Exercise fallback unquoted tilde quoting when remoteHome is empty.
	mgr.mu.Lock()
	savedHome := mgr.remoteHome
	mgr.remoteHome = ""
	mgr.mu.Unlock()
	if err := mgr.WriteFile(ctx, "~/fallback-sub/quote'note.txt", []byte("fallback tilde")); err != nil {
		t.Fatalf("WriteFile ~/ fallback failed: %v", err)
	}
	fallbackGot, err := mgr.ReadFile(ctx, "~/fallback-sub/quote'note.txt")
	if err != nil {
		t.Fatalf("ReadFile ~/ fallback failed: %v", err)
	}
	if string(fallbackGot) != "fallback tilde" {
		t.Fatalf("ReadFile ~/ fallback = %q, want %q", fallbackGot, "fallback tilde")
	}
	mgr.mu.Lock()
	mgr.remoteHome = savedHome
	mgr.mu.Unlock()

	// Mkdir succeeds despite stderr warnings.
	if err := mgr.Mkdir(ctx, "created/nested"); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	if info, err := os.Stat(filepath.Join(remoteDir, "created/nested")); err != nil || !info.IsDir() {
		t.Fatalf("Mkdir did not create directory: %v", err)
	}

	// Missing file ReadFile includes stderr detail.
	if _, err := mgr.ReadFile(ctx, "missing.txt"); err == nil || !strings.Contains(err.Error(), "MOTD line") {
		t.Fatalf("ReadFile missing err = %v, want stderr detail", err)
	}

	// Missing file Access (exit 1) wraps os.ErrNotExist even with stderr warnings.
	accessErr := mgr.Access(ctx, "missing.txt")
	if !errors.Is(accessErr, os.ErrNotExist) {
		t.Fatalf("Access missing err = %v, want errors.Is(os.ErrNotExist)", accessErr)
	}

	// SSH transport failure (exit 255) in Access must NOT look like os.ErrNotExist.
	t.Setenv("FAKE_SSH_EXIT", "255")
	transportErr := mgr.Access(ctx, "sub dir/quote'file.bin")
	if transportErr == nil || errors.Is(transportErr, os.ErrNotExist) {
		t.Fatalf("Access exit 255 err = %v, want non-ErrNotExist error", transportErr)
	}
	if !strings.Contains(transportErr.Error(), "MOTD line") {
		t.Fatalf("Access exit 255 err = %v, want stderr detail", transportErr)
	}
}

// µPi: guards cd failure short-circuiting (; and || must not run in remote $HOME) and edge syntax (comments, trailing ;, heredocs, empty).
func TestExecCommandWrappingPrecedenceAndEdgeCases(t *testing.T) {
	writeFakeSSH(t, "")
	targetDir := t.TempDir()
	sentinelDir := t.TempDir()
	sentinel1 := filepath.Join(sentinelDir, "pwned1")
	sentinel2 := filepath.Join(sentinelDir, "pwned2")

	mgr := NewManager(t.TempDir())
	if _, err := mgr.Connect("dev:" + targetDir); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer mgr.Disconnect()

	ctx := context.Background()

	// Valid targetDir edge cases.
	edgeCases := []struct {
		name     string
		cmd      string
		want     string
		wantCode int
	}{
		{"trailing_comment", "echo ok # trailing comment", "ok", 0},
		{"comment_only", "# just a comment", "", 0},
		{"multiline_comment_only", "# line 1\n# line 2", "", 0},
		{"comment_then_false", "# leading comment\nfalse", "", 1},
		{"trailing_semicolon", "echo semi;", "semi", 0},
		{"trailing_newline", "echo nl\n", "nl", 0},
		{"heredoc_no_trailing_nl", "cat <<EOF\nhello_hd\nEOF", "hello_hd", 0},
		{"empty_cmd", "", "", 0},
		{"whitespace_cmd", "   \t  ", "", 0},
	}
	for _, tc := range edgeCases {
		var buf bytes.Buffer
		code, err := mgr.Exec(ctx, tc.cmd, nil, func(b []byte) { buf.Write(b) })
		if err != nil || code != tc.wantCode {
			t.Errorf("%s: Exec(%q) = (%d, %v), output=%q, want (%d, nil)", tc.name, tc.cmd, code, err, buf.String(), tc.wantCode)
			continue
		}
		if got := strings.TrimSpace(buf.String()); got != tc.want {
			t.Errorf("%s: output = %q, want %q", tc.name, got, tc.want)
		}
	}

	// Remove targetDir so cd fails; neither `;` nor `||` fallback may execute.
	if err := os.RemoveAll(targetDir); err != nil {
		t.Fatal(err)
	}
	if code, err := mgr.Exec(ctx, "echo a; touch "+ShellQuote(sentinel1), nil, nil); err != nil || code == 0 {
		t.Fatalf("semicolon cmd after cd fail: code=%d err=%v, want non-zero exit", code, err)
	}
	if _, err := os.Stat(sentinel1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("semicolon command executed despite cd failure (sentinel exists)")
	}
	if code, err := mgr.Exec(ctx, "false || touch "+ShellQuote(sentinel2), nil, nil); err != nil || code == 0 {
		t.Fatalf("or-list cmd after cd fail: code=%d err=%v, want non-zero exit", code, err)
	}
	if _, err := os.Stat(sentinel2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("or-list command executed despite cd failure (sentinel exists)")
	}
}

// µPi: guards ResolveRemotePath against filesystem root localCWD and preserves ~/... without joining target.Dir.
func TestResolveRemotePath(t *testing.T) {
	cases := []struct {
		name       string
		localCWD   string
		remote     string
		remoteHome string
		input      string
		want       string
	}{
		{"root_cwd_preserves_abs", "/", "/srv/app", "", "/etc/hosts", "/etc/hosts"},
		{"root_cwd_joins_rel", "/", "/srv/app", "", "rel/a.go", "/srv/app/rel/a.go"},
		{"root_cwd_preserves_tilde", "/", "/srv/app", "", "~/notes.txt", "~/notes.txt"},
		{"normal_cwd_strips_inside", "/local/proj", "/srv/app", "", "/local/proj/src/a.go", "/srv/app/src/a.go"},
		{"normal_cwd_equal_becomes_dir", "/local/proj", "/srv/app", "", "/local/proj", "/srv/app"},
		{"normal_cwd_preserves_outside", "/local/proj", "/srv/app", "", "/opt/other/x.go", "/opt/other/x.go"},
		{"tilde_bare_fallback", "/local/proj", "/srv/app", "", "~", "~"},
		{"tilde_slash_fallback", "/local/proj", "/srv/app", "", "~/", "~"},
		{"tilde_sub_fallback", "/local/proj", "/srv/app", "", "~/sub/f.txt", "~/sub/f.txt"},
		{"tilde_backslash_sub_fallback", "/local/proj", "/srv/app", "", `~\sub\f.txt`, "~/sub/f.txt"},
		{"tilde_bare_with_home", "/local/proj", "/srv/app", "/home/remote", "~", "/home/remote"},
		{"tilde_slash_with_home", "/local/proj", "/srv/app", "/home/remote", "~/", "/home/remote"},
		{"tilde_sub_with_home", "/local/proj", "/srv/app", "/home/remote", "~/notes.txt", "/home/remote/notes.txt"},
		{"tilde_parent_with_home", "/local/proj", "/srv/app", "/home/remote", "~/../shared/a.txt", "/home/shared/a.txt"},
		{"tilde_same_as_local_cwd", "/home/remote", "/srv/app", "/home/remote", "~/notes.txt", "/home/remote/notes.txt"},
		{"local_cwd_eq_remote_home_abs", "/home/alice", "/srv/app", "/home/alice", "/home/alice/notes.txt", "/home/alice/notes.txt"},
		{"local_cwd_eq_remote_home_exact", "/home/alice", "/srv/app", "/home/alice", "/home/alice", "/home/alice"},
		{"local_cwd_ancestor_of_remote_dir_and_home", "/home/alice", "/home/alice/Projects/Radiance", "/home/alice", "/home/alice/Projects/Radiance/src/a.go", "/home/alice/Projects/Radiance/src/a.go"},
		{"local_cwd_ancestor_of_remote_dir_only", "/srv", "/srv/app", "/home/bob", "/srv/app/src/a.go", "/srv/app/src/a.go"},
		{"tilde_user_sub", "/local/proj", "/srv/app", "/home/remote", "~alice/work/a.go", "~alice/work/a.go"},
		{"rel_parent_joins_remote", "/local/proj", "/srv/app", "", "../sibling.go", "/srv/sibling.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mgr := NewManager(tc.localCWD)
			mgr.mu.Lock()
			mgr.active = true
			mgr.target = Target{Host: "dev", Dir: tc.remote}
			mgr.remoteHome = tc.remoteHome
			mgr.mu.Unlock()
			if got := mgr.ResolveRemotePath(tc.input); got != tc.want {
				t.Errorf("ResolveRemotePath(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}

	// ResolveRemoteRawPath never strips localCWD even when an explicit remote absolute path coincides with localCWD.
	rawMgr := NewManager("/opt/shared")
	rawMgr.mu.Lock()
	rawMgr.active = true
	rawMgr.target = Target{Host: "dev", Dir: "/srv/app"}
	rawMgr.remoteHome = "/home/bob"
	rawMgr.mu.Unlock()
	if got := rawMgr.ResolveRemoteRawPath("/opt/shared/config.yaml"); got != "/opt/shared/config.yaml" {
		t.Errorf("ResolveRemoteRawPath(/opt/shared/config.yaml) = %q, want /opt/shared/config.yaml", got)
	}
	if got := rawMgr.ResolveRemotePath("/opt/shared/config.yaml"); got != "/srv/app/config.yaml" {
		t.Errorf("ResolveRemotePath(/opt/shared/config.yaml) = %q, want /srv/app/config.yaml", got)
	}
	if got := rawMgr.ResolveRemoteRawPath("src/a.go"); got != "/srv/app/src/a.go" {
		t.Errorf("ResolveRemoteRawPath(src/a.go) = %q, want /srv/app/src/a.go", got)
	}
	if got := rawMgr.ResolveRemoteRawPath("~/notes.txt"); got != "/home/bob/notes.txt" {
		t.Errorf("ResolveRemoteRawPath(~/notes.txt) = %q, want /home/bob/notes.txt", got)
	}

	// Ensure wrapRemoteCommand preserves structure when dir is empty or "."
	if got := wrapRemoteCommand(".", "echo hi"); got != "echo hi" {
		t.Errorf("wrapRemoteCommand(., echo hi) = %q", got)
	}
	if !slices.Equal([]string{shellQuoteRemotePath("~"), shellQuoteRemotePath("~/a'b")}, []string{"~", `~/'a'\''b'`}) {
		t.Errorf("unexpected shellQuoteRemotePath outputs")
	}
}
