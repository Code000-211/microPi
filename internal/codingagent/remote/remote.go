// Package remote implements SSH ControlMaster routing for /remote and --remote.
package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Target identifies a remote host and working directory.
type Target struct {
	Host string
	Dir  string
}

var managerSeq atomic.Uint64

// ErrNotActive is returned when a remote operation is invoked while no SSH remote session is active.
var ErrNotActive = errors.New("remote session is not active")

func validateSSHComponent(s, kind string) error {
	if s == "" {
		return fmt.Errorf("missing %s", kind)
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("%s cannot start with '-'", kind)
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '[' || r == ']' || (kind == "host" && r == '@') {
			return fmt.Errorf("%s contains invalid character %q", kind, r)
		}
	}
	return nil
}

// ParseTarget parses "host:dir", "host", "[ipv6]:dir", or "user@[ipv6]:dir" into a Target.
// Bracketed IPv6 hosts have their brackets stripped so Target.Host can be passed directly to ssh -- <host>.
func ParseTarget(spec string) (Target, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return Target{}, errors.New("remote target cannot be empty")
	}
	if strings.ContainsRune(spec, 0) {
		return Target{}, errors.New("invalid remote target: contains NUL byte")
	}

	var user, rawHost, dir string
	var hasColon bool

	bracketStart := strings.IndexByte(spec, '[')
	firstColon := strings.IndexByte(spec, ':')
	if bracketStart >= 0 && (firstColon < 0 || bracketStart < firstColon) {
		prefix := spec[:bracketStart]
		if prefix != "" {
			var ok bool
			user, ok = strings.CutSuffix(prefix, "@")
			if !ok || user == "" {
				return Target{}, fmt.Errorf("invalid remote target %q: invalid user prefix before '['", spec)
			}
		}
		relEnd := strings.IndexByte(spec[bracketStart:], ']')
		if relEnd < 0 {
			return Target{}, fmt.Errorf("invalid remote target %q: unclosed '['", spec)
		}
		bracketEnd := bracketStart + relEnd
		rawHost = spec[bracketStart+1 : bracketEnd]
		if rawHost == "" {
			return Target{}, fmt.Errorf("invalid remote target %q: missing host", spec)
		}
		after := spec[bracketEnd+1:]
		switch {
		case after == "":
			hasColon = false
			dir = ""
		case strings.HasPrefix(after, ":"):
			hasColon = true
			dir = after[1:]
		default:
			return Target{}, fmt.Errorf("invalid remote target %q: unexpected text after ']'", spec)
		}
	} else {
		var hostPart string
		hostPart, dir, hasColon = strings.Cut(spec, ":")
		if strings.ContainsAny(hostPart, "[]") {
			return Target{}, fmt.Errorf("invalid remote target %q: unmatched bracket in host", spec)
		}
		if atIdx := strings.LastIndexByte(hostPart, '@'); atIdx >= 0 {
			user = hostPart[:atIdx]
			rawHost = hostPart[atIdx+1:]
			if user == "" {
				return Target{}, fmt.Errorf("invalid remote target %q: empty user before '@'", spec)
			}
			if rawHost == "" {
				return Target{}, fmt.Errorf("invalid remote target %q: missing host", spec)
			}
		} else {
			rawHost = hostPart
		}
	}

	if user != "" {
		if err := validateSSHComponent(user, "user"); err != nil {
			return Target{}, fmt.Errorf("invalid remote target %q: %w", spec, err)
		}
	}
	if err := validateSSHComponent(rawHost, "host"); err != nil {
		return Target{}, fmt.Errorf("invalid remote target %q: %w", spec, err)
	}

	host := rawHost
	if user != "" {
		host = user + "@" + rawHost
	}
	dir = strings.TrimSpace(dir)
	if !hasColon || dir == "" {
		dir = "."
	}
	return Target{Host: host, Dir: dir}, nil
}

// Manager manages the active SSH remote connection for a session.
type Manager struct {
	connMu      sync.Mutex
	mu          sync.RWMutex
	active      bool
	target      Target
	remoteHome  string
	controlPath string
	localCWD    string
	id          string
	connSeq     atomic.Uint64
}

func newManagerID() string {
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		now := uint64(time.Now().UnixNano())
		rnd[0] = byte(now)
		rnd[1] = byte(now >> 8)
		rnd[2] = byte(now >> 16)
		rnd[3] = byte(now >> 24)
	}
	return fmt.Sprintf("%04x-%x-%s", os.Getpid()&0xffff, managerSeq.Add(1), hex.EncodeToString(rnd[:]))
}

// NewManager creates a Manager anchored at localCWD.
func NewManager(localCWD string) *Manager {
	return &Manager{localCWD: localCWD, id: newManagerID()}
}

// Active reports whether remote routing is currently enabled.
func (m *Manager) Active() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.active
}

// Target returns the active remote target and whether remote routing is active.
func (m *Manager) Target() (Target, bool) {
	if m == nil {
		return Target{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.target, m.active
}

// SSHBin returns the ssh executable path (honoring PI_SSH_COMMAND).
func SSHBin() string {
	if v := strings.TrimSpace(os.Getenv("PI_SSH_COMMAND")); v != "" {
		return v
	}
	return "ssh"
}

// Connect parses spec, establishes or verifies the SSH ControlMaster connection, canonicalizes
// the remote target directory, and activates remote routing.
func (m *Manager) Connect(spec string) (Target, error) {
	return m.ConnectContext(context.Background(), spec)
}

// ConnectContext is the context-aware implementation of Connect.
func (m *Manager) ConnectContext(ctx context.Context, spec string) (Target, error) {
	if m == nil {
		return Target{}, errors.New("remote manager is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	t, err := ParseTarget(spec)
	if err != nil {
		return Target{}, err
	}

	m.connMu.Lock()
	defer m.connMu.Unlock()

	sock, err := m.newControlSocketPath(t.Host)
	if err != nil {
		return Target{}, fmt.Errorf("ssh control socket path: %w", err)
	}

	// Capture both the canonical target directory and physical remote home in one SSH round-trip
	// so ResolveRemotePath can canonicalize ~/... to match absolute remote paths in file tracking.
	// Prefix with \n so rc output without a trailing newline cannot corrupt the __UPI_DIR__= marker,
	// and guard HOME against empty/unset values so `cd ""` cannot falsely report targetDir as home.
	resolveCmd := `printf '\n__UPI_DIR__=%s\n__UPI_HOME__=%s\n' "$(pwd -P)" "$([ -n "${HOME:-}" ] && cd -- "$HOME" 2>/dev/null && pwd -P)"`
	if t.Dir != "" && t.Dir != "." {
		resolveCmd = "cd -- " + shellQuoteRemotePath(t.Dir) + " && " + resolveCmd
	}

	// Verify connection, warm ControlMaster, and canonicalize the remote working directory.
	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	code, err := m.runSSH(connectCtx, t.Host, sock, resolveCmd, nil, &stdout, &stderr)
	if err != nil || code != 0 {
		if !errors.Is(err, exec.ErrNotFound) {
			closeControlMaster(t.Host, sock)
		}
		msg := strings.TrimSpace(stderr.String())
		if err != nil {
			if msg != "" {
				return Target{}, fmt.Errorf("ssh connect %s: %w (%s)", t.Host, err, msg)
			}
			return Target{}, fmt.Errorf("ssh connect %s: %w", t.Host, err)
		}
		if msg != "" {
			return Target{}, fmt.Errorf("ssh connect %s (%s): exit code %d (%s)", t.Host, t.Dir, code, msg)
		}
		return Target{}, fmt.Errorf("ssh connect %s (%s): exit code %d", t.Host, t.Dir, code)
	}

	var resolved, remoteHome string
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimRight(line, "\r")
		if v, ok := strings.CutPrefix(line, "__UPI_DIR__="); ok {
			resolved = v
		} else if v, ok := strings.CutPrefix(line, "__UPI_HOME__="); ok {
			remoteHome = v
		}
	}
	if resolved == "" {
		closeControlMaster(t.Host, sock)
		return Target{}, fmt.Errorf("ssh connect %s: remote directory resolution returned empty path", t.Host)
	}
	t.Dir = resolved

	m.mu.Lock()
	prevActive := m.active
	prevHost := m.target.Host
	prevSock := m.controlPath
	m.active = true
	m.target = t
	m.remoteHome = remoteHome
	m.controlPath = sock
	m.mu.Unlock()

	if prevActive && prevSock != "" {
		closeControlMaster(prevHost, prevSock)
	}
	return t, nil
}

// Disconnect closes any active ControlMaster and restores local routing.
func (m *Manager) Disconnect() {
	if m == nil {
		return
	}
	m.connMu.Lock()
	defer m.connMu.Unlock()

	m.mu.Lock()
	active := m.active
	t := m.target
	sock := m.controlPath
	m.active = false
	m.target = Target{}
	m.remoteHome = ""
	m.controlPath = ""
	m.mu.Unlock()

	if active && sock != "" {
		closeControlMaster(t.Host, sock)
	}
}

func closeControlMaster(host, sock string) {
	if host == "" || sock == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-S", sock,
		"-O", "exit",
		"--",
		host,
	}
	//nolint:gosec // G204: ssh executable and validated host are user-configured via /remote or --remote
	cmd := exec.CommandContext(ctx, SSHBin(), args...)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	_ = cmd.Run()
	_ = os.Remove(sock)
}

func controlSocketDir(baseTmp string) string {
	if uid := os.Getuid(); uid >= 0 {
		return filepath.Join(baseTmp, fmt.Sprintf("upi-ssh-%d", uid))
	}
	return filepath.Join(baseTmp, "upi-ssh")
}

func ensureControlSocketDir(dir string) error {
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("control socket dir %q is not a regular directory", dir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("control socket dir %q is not a regular directory", dir)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// newControlSocketPath creates a per-user 0700 directory and returns a short, unique ControlPath
// staying under the 104-byte Unix domain socket path limit (leaving room for OpenSSH's temp bind suffix).
func (m *Manager) newControlSocketPath(host string) (string, error) {
	if m.id == "" {
		m.id = newManagerID()
	}
	seq := m.connSeq.Add(1)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", host, m.id, seq)))
	file := hex.EncodeToString(sum[:6]) + ".s"

	dir := controlSocketDir(os.TempDir())
	sock := filepath.Join(dir, file)
	if runtime.GOOS != "windows" && len(sock) > 86 {
		if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
			dir = controlSocketDir("/tmp")
			sock = filepath.Join(dir, file)
		}
	}
	if err := ensureControlSocketDir(dir); err != nil {
		return "", err
	}
	return sock, nil
}

func (m *Manager) sshArgs(host, sock string) []string {
	return []string{
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + sock,
		"-o", "ControlPersist=600",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"--",
		host,
	}
}

func isSafeTildeUser(user string) bool {
	if user == "" || user[0] == '-' {
		return false
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// shellQuoteRemotePath quotes a remote path while keeping a leading tilde prefix (~, ~/, ~user/)
// unquoted so the remote POSIX shell expands it against the remote home directory.
func shellQuoteRemotePath(rp string) string {
	if rp == "~" || rp == "~/" {
		return "~"
	}
	if rest, ok := strings.CutPrefix(rp, "~/"); ok {
		return "~/" + ShellQuote(rest)
	}
	if strings.HasPrefix(rp, "~") {
		userPart, rest, hasSlash := strings.Cut(rp[1:], "/")
		if isSafeTildeUser(userPart) {
			if !hasSlash || rest == "" {
				return "~" + userPart
			}
			return "~" + userPart + "/" + ShellQuote(rest)
		}
	}
	return ShellQuote(rp)
}

func isUnderPosixDir(cleanP, dir string) bool {
	if dir == "" || dir == "." {
		return false
	}
	cleanDir := path.Clean(filepath.ToSlash(dir))
	if !strings.HasPrefix(cleanDir, "/") || cleanDir == "/" {
		return false
	}
	return cleanP == cleanDir || strings.HasPrefix(cleanP, cleanDir+"/")
}

func resolveRemotePathWithState(p string, stripLocalCWD bool, t Target, localCWD, remoteHome string) string {
	if p == "~" || p == "~/" || p == `~\` {
		if remoteHome != "" {
			return remoteHome
		}
		return "~"
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		sub := path.Clean(strings.ReplaceAll(p[2:], `\`, "/"))
		if remoteHome != "" {
			if sub == "." || sub == "" {
				return remoteHome
			}
			return path.Join(remoteHome, sub)
		}
		if sub == "." || sub == "" {
			return "~"
		}
		return "~/" + sub
	}
	if strings.HasPrefix(p, "~") {
		slash := strings.IndexAny(p[1:], `/\`)
		if slash < 0 && isSafeTildeUser(p[1:]) {
			return p
		}
		if slash > 0 && isSafeTildeUser(p[1:1+slash]) {
			sub := path.Clean(strings.ReplaceAll(p[1+slash+1:], `\`, "/"))
			if sub == "." || sub == "" {
				return p[:1+slash]
			}
			return p[:1+slash] + "/" + sub
		}
	}

	if stripLocalCWD && localCWD != "" && filepath.IsAbs(p) {
		cleanP := path.Clean(filepath.ToSlash(p))
		// Do not strip localCWD if p is already inside the remote target dir or remote home
		// (e.g. when localCWD == remoteHome or localCWD is an ancestor of target.Dir).
		if !isUnderPosixDir(cleanP, t.Dir) && !isUnderPosixDir(cleanP, remoteHome) {
			cleanLocal := filepath.Clean(localCWD)
			// Never strip against a filesystem root (Unix "/" or Windows "C:\"): every absolute path would become relative.
			if filepath.IsAbs(cleanLocal) && cleanLocal != "/" && filepath.Dir(cleanLocal) != cleanLocal {
				if rel, err := filepath.Rel(cleanLocal, p); err == nil && rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					p = filepath.ToSlash(rel)
				}
			}
		}
	}
	p = filepath.ToSlash(p)
	if strings.HasPrefix(p, "/") {
		return path.Clean(p)
	}
	if t.Dir == "" || t.Dir == "." {
		return path.Clean(p)
	}
	return path.Join(t.Dir, p)
}

// ResolveRemotePath resolves a tool path (which may have been joined to localCWD by toolCWD)
// into a path relative to or inside the remote working directory, preserving ~ and ~/... prefixes.
func (m *Manager) ResolveRemotePath(p string) string {
	if m == nil {
		return path.Clean(filepath.ToSlash(p))
	}
	m.mu.RLock()
	t := m.target
	localCWD := m.localCWD
	remoteHome := m.remoteHome
	m.mu.RUnlock()
	return resolveRemotePathWithState(p, true, t, localCWD, remoteHome)
}

// ResolveRemoteRawPath resolves a raw user-supplied remote path (never pre-joined with localCWD)
// into a canonical remote path: expanding ~ via remoteHome when known, keeping absolute paths intact,
// and joining relative paths onto the active remote target directory.
func (m *Manager) ResolveRemoteRawPath(p string) string {
	if m == nil {
		return path.Clean(filepath.ToSlash(p))
	}
	m.mu.RLock()
	t := m.target
	localCWD := m.localCWD
	remoteHome := m.remoteHome
	m.mu.RUnlock()
	return resolveRemotePathWithState(p, false, t, localCWD, remoteHome)
}

// ShellQuote quotes a string for POSIX sh/bash.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// wrapRemoteCommand ensures shellCmd runs inside dir and exits immediately if cd fails,
// isolating operator precedence (;, ||, &&), comments, trailing semicolons, and heredocs in a brace group.
func wrapRemoteCommand(dir, shellCmd string) string {
	if strings.TrimSpace(shellCmd) == "" {
		shellCmd = ":"
	}
	if dir == "" || dir == "." {
		return shellCmd
	}
	// Prefix with a no-op ":" statement so comment-only commands satisfy POSIX brace-group grammar and exit 0.
	return "cd -- " + shellQuoteRemotePath(dir) + " || exit $?; {\n:\n" + shellCmd + "\n}"
}

type syncCallbackWriter struct {
	mu sync.Mutex
	fn func([]byte)
}

func (w *syncCallbackWriter) Write(p []byte) (int, error) {
	if w.fn != nil && len(p) > 0 {
		w.mu.Lock()
		w.fn(p)
		w.mu.Unlock()
	}
	return len(p), nil
}

func (m *Manager) runSSH(ctx context.Context, host, sock, remoteScript string, stdinData []byte, stdout, stderr io.Writer) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	args := append(m.sshArgs(host, sock), remoteScript)
	//nolint:gosec // G204: ssh executable and validated host/target are user-configured via /remote or --remote
	cmd := exec.CommandContext(ctx, SSHBin(), args...)
	ownProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	if stdinData != nil {
		cmd.Stdin = bytes.NewReader(stdinData)
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	waitErr := cmd.Run()
	if ctx.Err() != nil {
		return 1, ctx.Err()
	}
	if waitErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, waitErr
}

func (m *Manager) execForPath(ctx context.Context, targetPath string, stripLocalCWD bool, buildScript func(rp string) string, stdinData []byte, stdout, stderr io.Writer) (string, int, error) {
	if m == nil {
		return "", 1, ErrNotActive
	}
	m.mu.RLock()
	active := m.active
	t := m.target
	localCWD := m.localCWD
	remoteHome := m.remoteHome
	sock := m.controlPath
	m.mu.RUnlock()
	if !active {
		return "", 1, ErrNotActive
	}
	rp := resolveRemotePathWithState(targetPath, stripLocalCWD, t, localCWD, remoteHome)
	code, err := m.runSSH(ctx, t.Host, sock, buildScript(rp), stdinData, stdout, stderr)
	return rp, code, err
}

// Exec runs shellCmd inside the remote target directory, streaming stdout+stderr to onData.
func (m *Manager) Exec(ctx context.Context, shellCmd string, stdinData []byte, onData func([]byte)) (int, error) {
	if m == nil {
		return 1, ErrNotActive
	}
	m.mu.RLock()
	active := m.active
	t := m.target
	sock := m.controlPath
	m.mu.RUnlock()
	if !active {
		return 1, ErrNotActive
	}

	remoteScript := wrapRemoteCommand(t.Dir, shellCmd)
	out := io.Discard
	if onData != nil {
		out = &syncCallbackWriter{fn: onData}
	}
	return m.runSSH(ctx, t.Host, sock, remoteScript, stdinData, out, out)
}

func (m *Manager) readFile(ctx context.Context, targetPath string, stripLocalCWD bool) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	rp, code, err := m.execForPath(ctx, targetPath, stripLocalCWD, func(rp string) string {
		return "cat -- " + shellQuoteRemotePath(rp)
	}, nil, &stdout, &stderr)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = fmt.Sprintf("remote read %s failed with exit code %d", rp, code)
		}
		return nil, &os.PathError{Op: "open", Path: rp, Err: errors.New(msg)}
	}
	return stdout.Bytes(), nil
}

// ReadFile reads a file on the remote host without mixing SSH stderr into the returned bytes.
func (m *Manager) ReadFile(ctx context.Context, targetPath string) ([]byte, error) {
	return m.readFile(ctx, targetPath, true)
}

// ReadFileRaw reads a raw user-supplied remote path (never stripping localCWD) without mixing SSH stderr into the returned bytes.
func (m *Manager) ReadFileRaw(ctx context.Context, rawPath string) ([]byte, error) {
	return m.readFile(ctx, rawPath, false)
}

func (m *Manager) access(ctx context.Context, targetPath string, stripLocalCWD bool) error {
	var stderr bytes.Buffer
	rp, code, err := m.execForPath(ctx, targetPath, stripLocalCWD, func(rp string) string {
		return "test -r " + shellQuoteRemotePath(rp)
	}, nil, io.Discard, &stderr)
	if err != nil {
		return err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if code == 1 {
			if msg == "" {
				return &os.PathError{Op: "stat", Path: rp, Err: os.ErrNotExist}
			}
			return &os.PathError{Op: "stat", Path: rp, Err: fmt.Errorf("%w (%s)", os.ErrNotExist, msg)}
		}
		if msg == "" {
			msg = fmt.Sprintf("remote access %s failed with exit code %d", rp, code)
		}
		return &os.PathError{Op: "stat", Path: rp, Err: errors.New(msg)}
	}
	return nil
}

// Access checks whether targetPath exists and is readable on the remote host.
func (m *Manager) Access(ctx context.Context, targetPath string) error {
	return m.access(ctx, targetPath, true)
}

// AccessRaw checks whether a raw user-supplied remote path (never stripping localCWD) exists and is readable on the remote host.
func (m *Manager) AccessRaw(ctx context.Context, rawPath string) error {
	return m.access(ctx, rawPath, false)
}

func (m *Manager) writeFile(ctx context.Context, targetPath string, data []byte, stripLocalCWD bool) error {
	var stdout, stderr bytes.Buffer
	rp, code, err := m.execForPath(ctx, targetPath, stripLocalCWD, func(rp string) string {
		dir := path.Dir(rp)
		return "mkdir -p -- " + shellQuoteRemotePath(dir) + " && cat > " + shellQuoteRemotePath(rp)
	}, data, &stdout, &stderr)
	if err != nil {
		return err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = fmt.Sprintf("remote write %s failed with exit code %d", rp, code)
		}
		return &os.PathError{Op: "write", Path: rp, Err: errors.New(msg)}
	}
	return nil
}

// WriteFile writes data to targetPath on the remote host (creating parent dirs).
func (m *Manager) WriteFile(ctx context.Context, targetPath string, data []byte) error {
	return m.writeFile(ctx, targetPath, data, true)
}

// WriteFileRaw writes data to a raw user-supplied remote path (never stripping localCWD), creating parent dirs.
func (m *Manager) WriteFileRaw(ctx context.Context, rawPath string, data []byte) error {
	return m.writeFile(ctx, rawPath, data, false)
}

func (m *Manager) mkdir(ctx context.Context, dir string, stripLocalCWD bool) error {
	var stdout, stderr bytes.Buffer
	rp, code, err := m.execForPath(ctx, dir, stripLocalCWD, func(rp string) string {
		return "mkdir -p -- " + shellQuoteRemotePath(rp)
	}, nil, &stdout, &stderr)
	if err != nil {
		return err
	}
	if code != 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			return fmt.Errorf("remote mkdir %s failed with exit code %d", rp, code)
		}
		return fmt.Errorf("remote mkdir %s failed with exit code %d (%s)", rp, code, msg)
	}
	return nil
}

// Mkdir creates a directory on the remote host.
func (m *Manager) Mkdir(ctx context.Context, dir string) error {
	return m.mkdir(ctx, dir, true)
}

// MkdirRaw creates a directory for a raw user-supplied remote path (never stripping localCWD) on the remote host.
func (m *Manager) MkdirRaw(ctx context.Context, rawDir string) error {
	return m.mkdir(ctx, rawDir, false)
}
