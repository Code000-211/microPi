package tools

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// µPi: Lightweight shell-state persistence (inspired by Grok Build shell_state.rs).
// Captures and replays bash working directory, filtered exported environment variables,
// shopt/set options, functions, and aliases across foreground bash tool calls via fd 3/4.

const (
	shellStateStartMarker  = "__UPI_BASH_STATE_START__"
	shellStateEndMarker    = "__UPI_BASH_STATE_END__"
	shellStateSecExport    = "__UPI_BASH_STATE_SEC_EXPORT__"
	shellStateSecShoptO    = "__UPI_BASH_STATE_SEC_SHOPTO__"
	shellStateSecShopt     = "__UPI_BASH_STATE_SEC_SHOPT__"
	shellStateSecFuncs     = "__UPI_BASH_STATE_SEC_FUNCS__"
	shellStateSecAlias     = "__UPI_BASH_STATE_SEC_ALIAS__"
	shellStateMaxDumpBytes = 4 * 1024 * 1024 // 4 MiB safety cap for fd-4 state dump
)

// shellStateMarkers holds the fd-4 section delimiters for a single bash invocation.
// µPi: per-invocation random nonces prevent static marker spoofing on fd 4 and accidental
// collisions with literal marker strings inside functions, aliases, or exported variables.
type shellStateMarkers struct {
	start     string
	end       string
	secExport string
	secShoptO string
	secShopt  string
	secFuncs  string
	secAlias  string
}

func defaultShellStateMarkers() shellStateMarkers {
	return shellStateMarkers{
		start:     shellStateStartMarker,
		end:       shellStateEndMarker,
		secExport: shellStateSecExport,
		secShoptO: shellStateSecShoptO,
		secShopt:  shellStateSecShopt,
		secFuncs:  shellStateSecFuncs,
		secAlias:  shellStateSecAlias,
	}
}

func newShellStateMarkers() shellStateMarkers {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return defaultShellStateMarkers()
	}
	nonce := hex.EncodeToString(b[:])
	return shellStateMarkers{
		start:     "__UPI_BASH_STATE_START_" + nonce + "__",
		end:       "__UPI_BASH_STATE_END_" + nonce + "__",
		secExport: "__UPI_BASH_STATE_SEC_EXPORT_" + nonce + "__",
		secShoptO: "__UPI_BASH_STATE_SEC_SHOPTO_" + nonce + "__",
		secShopt:  "__UPI_BASH_STATE_SEC_SHOPT_" + nonce + "__",
		secFuncs:  "__UPI_BASH_STATE_SEC_FUNCS_" + nonce + "__",
		secAlias:  "__UPI_BASH_STATE_SEC_ALIAS_" + nonce + "__",
	}
}

// shellStateExecConfig is passed internally to LocalShellOperations.execWithState
// so coding/extension.BashOperations stays 100% upstream-compatible.
type shellStateExecConfig struct {
	snapshot string
	capture  bool // false for StartedEarly and explicit background:true
	markers  shellStateMarkers
}

// ShellState holds emulated persistent bash state (cwd, exported env, shopt, functions, aliases)
// across foreground bash tool invocations in a session.
// µPi: nil by default on bare BashTool / CreateBashTool(dir, nil) to preserve PiG parity tests.
type ShellState struct {
	mu          sync.RWMutex
	initialCWD  string
	cwd         string
	snapshot    string
	initialized bool
}

// PersistentShellEnabled reports whether session-scoped shell-state persistence is enabled.
// Returns false when PI_PERSISTENT_SHELL=0 or MICROPI_PERSISTENT_SHELL=0 (µPi: kill-switch).
func PersistentShellEnabled() bool {
	return os.Getenv("PI_PERSISTENT_SHELL") != "0" && os.Getenv("MICROPI_PERSISTENT_SHELL") != "0"
}

// NewShellState creates a new ShellState rooted at initialCWD.
func NewShellState(initialCWD string) *ShellState {
	if initialCWD != "" {
		initialCWD = filepath.Clean(initialCWD)
	}
	return &ShellState{
		initialCWD: initialCWD,
		cwd:        initialCWD,
	}
}

// InitialCWD returns the initial working directory the shell state was created with.
func (s *ShellState) InitialCWD() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.initialCWD
}

// EffectiveCWD returns the persisted working directory when active, unless requestCWD
// explicitly overrides the initial working directory (e.g., via tool CWD context override).
func (s *ShellState) EffectiveCWD(requestCWD string) string {
	tracked, active := s.persistedCWD(requestCWD)
	if !active {
		return requestCWD
	}
	return tracked
}

// EffectiveCWDWithFallback is EffectiveCWD for the shell tool. µPi: when the persisted working
// directory was removed, it falls back to requestCWD, resets the persisted cwd to it, and
// returns a one-line note for the tool result.
func (s *ShellState) EffectiveCWDWithFallback(requestCWD string) (cwd, note string) {
	tracked, active := s.persistedCWD(requestCWD)
	if !active {
		return requestCWD, ""
	}
	if existingDir(tracked) {
		return tracked, ""
	}
	fallback := requestCWD
	if fallback == "" {
		fallback = s.InitialCWD()
	}
	if fallback == "" || !existingDir(fallback) {
		// The session cwd itself is missing: keep the old error path.
		return tracked, ""
	}
	fallback = filepath.Clean(fallback)
	s.mu.Lock()
	if s.cwd == tracked {
		s.cwd = fallback
	}
	s.mu.Unlock()
	return fallback, "[previous working directory " + tracked + " was removed; now in " + fallback + "]"
}

// persistedCWD reports the persisted working directory that applies to requestCWD.
func (s *ShellState) persistedCWD(requestCWD string) (tracked string, active bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.initialized || s.cwd == "" {
		return "", false
	}
	if requestCWD != "" && s.initialCWD != "" && filepath.Clean(requestCWD) != filepath.Clean(s.initialCWD) {
		return "", false
	}
	return s.cwd, true
}

// existingDir reports whether path names an existing directory.
func existingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Snapshot returns the current persisted working directory and replayable bash state script.
func (s *ShellState) Snapshot() (cwd, snapshot string) {
	if s == nil {
		return "", ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cwd, s.snapshot
}

// HasFunctionsOrAliases reports whether the persisted snapshot defines any shell functions or aliases
// that could shadow standard commands during speculative early execution.
func (s *ShellState) HasFunctionsOrAliases() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	snap := s.snapshot
	s.mu.RUnlock()
	for line := range strings.SplitSeq(snap, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "alias ") || strings.HasSuffix(trimmed, " ()") || strings.Contains(trimmed, " () ") {
			return true
		}
	}
	return false
}

// UpdateFromDump parses a raw fd-4 bash state dump using the default markers and updates ShellState if valid.
// Returns the new working directory and whether cwd changed relative to the prior cwd.
func (s *ShellState) UpdateFromDump(raw string) (newCWD string, changed bool) {
	if s == nil {
		return "", false
	}
	cwd, snapshot, ok := parseBashStateDumpWithEnvAndMarkers(raw, nil, defaultShellStateMarkers())
	if !ok {
		return "", false
	}
	return s.applyParsedDump(cwd, snapshot)
}

func (s *ShellState) updateFromDumpWithEnvAndMarkers(raw string, baseEnv []string, m shellStateMarkers) (newCWD string, changed bool) {
	if s == nil {
		return "", false
	}
	cwd, snapshot, ok := parseBashStateDumpWithEnvAndMarkers(raw, baseEnv, m)
	if !ok {
		return "", false
	}
	return s.applyParsedDump(cwd, snapshot)
}

func (s *ShellState) applyParsedDump(cwd, snapshot string) (newCWD string, changed bool) {
	if cwd == "" {
		return "", false
	}
	cwd = filepath.Clean(cwd)
	// µPi: validate cwd is an existing directory before accepting a dump so a malformed
	// or spoofed dump can never brick subsequent bash tool calls in the session.
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prevCWD := s.cwd
	s.cwd = cwd
	s.snapshot = snapshot
	s.initialized = true
	changed = prevCWD != "" && filepath.Clean(prevCWD) != cwd
	return cwd, changed
}

// Reset clears persisted state and resets the working directory to cwd.
func (s *ShellState) Reset(cwd string) {
	if s == nil {
		return
	}
	if cwd != "" {
		cwd = filepath.Clean(cwd)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initialCWD = cwd
	s.cwd = cwd
	s.snapshot = ""
	s.initialized = false
}

// parseBashStateDumpWithEnvAndMarkers validates a raw fd-4 dump delimited by m.start and m.end,
// returning the captured $PWD and a filtered replayable bash script.
// µPi: matches the last start..end block with per-invocation markers and delimits $PWD by m.secExport
// so newlines in directory names are preserved intact.
func parseBashStateDumpWithEnvAndMarkers(raw string, baseEnv []string, m shellStateMarkers) (cwd, snapshot string, ok bool) {
	if m.start == "" {
		m = defaultShellStateMarkers()
	}
	endMarker := "\n" + m.end + "\n"
	endIdx := strings.LastIndex(raw, endMarker)
	if endIdx < 0 {
		// Also accept END marker at very end without trailing newline.
		suffixEnd := "\n" + m.end
		if strings.HasSuffix(raw, suffixEnd) {
			endIdx = len(raw) - len(suffixEnd)
		} else {
			return "", "", false
		}
	}
	startPrefix := m.start + "\n"
	startIdx := strings.LastIndex(raw[:endIdx], startPrefix)
	if startIdx < 0 {
		return "", "", false
	}
	payload := raw[startIdx+len(startPrefix) : endIdx]

	// Structured single-pass dump from our pure-bash wrapper: delimit $PWD up to m.secExport
	// so directory paths containing literal newlines are preserved intact.
	secExportDelim := "\n" + m.secExport + "\n"
	if secIdx := strings.Index(payload, secExportDelim); secIdx >= 0 {
		cwd = strings.TrimRight(payload[:secIdx], "\r")
		if cwd == "" {
			return "", "", false
		}
		body := payload[secIdx+1:]
		return cwd, buildReplaySnapshot(body, baseEnv, m), true
	}
	secExportSuffix := "\n" + m.secExport
	if strings.HasSuffix(payload, secExportSuffix) {
		cwd = strings.TrimRight(payload[:len(payload)-len(secExportSuffix)], "\r")
		if cwd == "" {
			return "", "", false
		}
		return cwd, buildReplaySnapshot(m.secExport, baseEnv, m), true
	}

	// Fallback: direct replayable script body (used by unit tests and custom dumps).
	nl := strings.IndexByte(payload, '\n')
	var body string
	if nl < 0 {
		cwd = strings.TrimRight(payload, "\r")
	} else {
		cwd = strings.TrimRight(payload[:nl], "\r")
		body = payload[nl+1:]
	}
	if cwd == "" {
		return "", "", false
	}
	return cwd, body, true
}

// buildReplaySnapshot filters the raw sectioned bash state dump into a clean replay script.
func buildReplaySnapshot(body string, baseEnv []string, m shellStateMarkers) string {
	exportSec := extractDumpSection(body, m.secExport, m.secShoptO)
	shoptOSec := extractDumpSection(body, m.secShoptO, m.secShopt)
	shoptSec := extractDumpSection(body, m.secShopt, m.secFuncs)
	funcsSec := extractDumpSection(body, m.secFuncs, m.secAlias)
	aliasSec := extractDumpSection(body, m.secAlias, "")

	filteredExports, exportedNames := filterExportP(exportSec)
	filteredShoptO := filterShoptPO(shoptOSec)

	var b strings.Builder
	b.Grow(len(body))

	// Unset any inherited baseEnv variables that the user explicitly unset during the command.
	if len(baseEnv) > 0 {
		for _, kv := range baseEnv {
			name, _, hasEq := strings.Cut(kv, "=")
			if !hasEq || !isValidBashIdent(name) || isExcludedShellEnvVar(name) {
				continue
			}
			if _, stillExported := exportedNames[name]; !stillExported {
				b.WriteString("builtin unset -v ")
				b.WriteString(name)
				b.WriteString(" 2>/dev/null || true\n")
			}
		}
	}

	if filteredExports != "" {
		b.WriteString(filteredExports)
		if !strings.HasSuffix(filteredExports, "\n") {
			b.WriteByte('\n')
		}
	}
	if filteredShoptO != "" {
		b.WriteString(filteredShoptO)
		if !strings.HasSuffix(filteredShoptO, "\n") {
			b.WriteByte('\n')
		}
	}
	if trimmed := strings.TrimSpace(shoptSec); trimmed != "" {
		b.WriteString(trimmed)
		b.WriteByte('\n')
	}
	if trimmed := strings.TrimSpace(funcsSec); trimmed != "" {
		b.WriteString(trimmed)
		b.WriteByte('\n')
	}
	// Aliases come after functions so alias expansion cannot affect function definitions.
	if trimmed := strings.TrimSpace(aliasSec); trimmed != "" {
		b.WriteString(trimmed)
		b.WriteByte('\n')
	}
	return b.String()
}

func extractDumpSection(body, startMarker, nextMarker string) string {
	var rest string
	switch {
	case strings.HasPrefix(body, startMarker+"\n"):
		rest = body[len(startMarker)+1:]
	case body == startMarker:
		return ""
	default:
		idx := strings.Index(body, "\n"+startMarker+"\n")
		if idx < 0 {
			return ""
		}
		rest = body[idx+len(startMarker)+2:]
	}
	if nextMarker == "" {
		return rest
	}
	if strings.HasPrefix(rest, nextMarker+"\n") || rest == nextMarker {
		return ""
	}
	if idx := strings.Index(rest, "\n"+nextMarker+"\n"); idx >= 0 {
		return rest[:idx]
	}
	if idx := strings.Index(rest, "\n"+nextMarker); idx >= 0 && idx+1+len(nextMarker) == len(rest) {
		return rest[:idx]
	}
	return rest
}

// filterExportP splits `export -p` output into quote-aware entries (supporting multiline values),
// strips readonly and excluded session/auth/proxy variables, and returns the filtered script plus
// the set of all exported variable names seen.
func filterExportP(raw string) (string, map[string]struct{}) {
	exported := make(map[string]struct{})
	if raw == "" {
		return "", exported
	}
	var out strings.Builder
	out.Grow(len(raw))

	inDoubleQuote := false
	escaped := false
	entryStart := 0

	emit := func(entry string) {
		entry = strings.TrimRight(entry, "\r")
		if entry == "" {
			return
		}
		const prefix = "declare -"
		if !strings.HasPrefix(entry, prefix) {
			return
		}
		afterPrefix := entry[len(prefix):]
		spaceIdx := strings.IndexByte(afterPrefix, ' ')
		if spaceIdx < 0 {
			return
		}
		flags := afterPrefix[:spaceIdx]
		rest := afterPrefix[spaceIdx+1:]
		name := rest
		if eqIdx := strings.IndexByte(rest, '='); eqIdx >= 0 {
			name = rest[:eqIdx]
		}
		if !isValidBashIdent(name) {
			return
		}
		exported[name] = struct{}{}
		// Skip readonly exports so replay never emits "readonly variable" errors.
		if strings.ContainsRune(flags, 'r') {
			return
		}
		if isExcludedShellEnvVar(name) {
			return
		}
		out.WriteString(entry)
		out.WriteByte('\n')
	}

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			escaped = false
			continue
		}
		if inDoubleQuote {
			switch c {
			case '\\':
				escaped = true
			case '"':
				inDoubleQuote = false
			}
			continue
		}
		if c == '"' {
			inDoubleQuote = true
			continue
		}
		if c == '\n' {
			emit(raw[entryStart:i])
			entryStart = i + 1
		}
	}
	if entryStart < len(raw) {
		emit(raw[entryStart:])
	}
	return out.String(), exported
}

// filterShoptPO drops nounset, errexit, and pipefail from `shopt -po` so strict-mode flags
// never poison subsequent commands or the wrapper script.
func filterShoptPO(raw string) string {
	if raw == "" {
		return ""
	}
	var out strings.Builder
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		switch line {
		case "set -o nounset", "set +o nounset",
			"set -o errexit", "set +o errexit",
			"set -o pipefail", "set +o pipefail":
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

var excludedShellEnvVars = map[string]struct{}{
	"GIT_OPTIONAL_LOCKS":       {},
	"SUDO_ASKPASS":             {},
	"SSH_AUTH_SOCK":            {},
	"DBUS_SESSION_BUS_ADDRESS": {},
	"XDG_RUNTIME_DIR":          {},
	"WAYLAND_DISPLAY":          {},
	"GPG_TTY":                  {},
	// Shell-managed / readonly / process-local variables.
	"PWD":             {},
	"OLDPWD":          {},
	"SHLVL":           {},
	"_":               {},
	"BASHOPTS":        {},
	"SHELLOPTS":       {},
	"EUID":            {},
	"UID":             {},
	"PPID":            {},
	"BASHPID":         {},
	"BASH_VERSINFO":   {},
	"GROUPS":          {},
	"RANDOM":          {},
	"SECONDS":         {},
	"LINENO":          {},
	"FUNCNAME":        {},
	"BASH_SOURCE":     {},
	"BASH_LINENO":     {},
	"PIPESTATUS":      {},
	"COMP_WORDBREAKS": {},
}

func isExcludedShellEnvVar(name string) bool {
	if strings.HasPrefix(name, "PI_") {
		return true
	}
	if strings.Contains(strings.ToLower(name), "_proxy") {
		return true
	}
	_, excluded := excludedShellEnvVars[name]
	return excluded
}

func isValidBashIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' {
				return false
			}
			continue
		}
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}
