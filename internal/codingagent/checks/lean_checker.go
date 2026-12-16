package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// µPi: Fast Lean 4 background checker.
// Runs `lean --json <file>` directly per file (using existing .olean builds, never full `lake build`).
// Inside a Lake project (lakefile.toml / lakefile.lean), probes `lake env` once per project root
// and caches LEAN_PATH / LEAN_SRC_PATH / PATH (invalidated on lakefile/manifest/toolchain mtime change)
// so warm edits pay zero `lake` startup overhead.

type lakeEnvCacheEntry struct {
	stamp   string
	leanBin string
	env     map[string]string
}

var (
	lakeEnvMu    sync.Mutex
	lakeEnvCache = make(map[string]lakeEnvCacheEntry)
)

// ResetLeanEnvCacheForTest clears the cached Lake environment (for tests).
func ResetLeanEnvCacheForTest() {
	lakeEnvMu.Lock()
	clear(lakeEnvCache)
	lakeEnvMu.Unlock()
}

var lakeEnvKeys = map[string]bool{
	"LEAN_PATH":         true,
	"LEAN_SRC_PATH":     true,
	"LEAN_SYSROOT":      true,
	"LAKE_HOME":         true,
	"ELAN_TOOLCHAIN":    true,
	"PATH":              true,
	"LD_LIBRARY_PATH":   true,
	"DYLD_LIBRARY_PATH": true,
}

func lakeProjectStamp(root string) string {
	var b strings.Builder
	for _, name := range []string{"lakefile.toml", "lakefile.lean", "lake-manifest.json", "lean-toolchain"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			b.WriteString(name + ":missing;")
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d;", name, info.ModTime().UnixNano(), info.Size())
	}
	return b.String()
}

func findLeanInPath(pathVal string) string {
	exeName := "lean"
	if runtime.GOOS == "windows" {
		exeName = "lean.exe"
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, exeName)
		if fileExists(cand) {
			return cand
		}
	}
	return OnPath("lean")
}

func resolveLakeEnv(ctx context.Context, root string) (leanBin string, env map[string]string, ok bool) {
	stamp := lakeProjectStamp(root)

	lakeEnvMu.Lock()
	if cached, hit := lakeEnvCache[root]; hit && cached.stamp == stamp && cached.leanBin != "" {
		lakeEnvMu.Unlock()
		return cached.leanBin, cached.env, true
	}
	lakeEnvMu.Unlock()

	argv := []string{"lake", "env", "env"}
	if runtime.GOOS == "windows" {
		argv = []string{"lake", "env", "cmd", "/c", "set"}
	}
	ran, err := runCommand(ctx, argv, root, nil, 20*time.Second)
	if err != nil || ran.code != 0 {
		return "", nil, false
	}

	parsed := make(map[string]string, len(lakeEnvKeys))
	for line := range strings.SplitSeq(ran.stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		k, v, hasEq := strings.Cut(line, "=")
		if !hasEq {
			continue
		}
		upper := strings.ToUpper(k)
		if lakeEnvKeys[k] || (runtime.GOOS == "windows" && lakeEnvKeys[upper]) {
			parsed[k] = v
		}
	}
	pathVal := parsed["PATH"]
	if pathVal == "" {
		pathVal = parsed["Path"]
	}
	bin := findLeanInPath(pathVal)
	if bin == "" {
		return "", nil, false
	}

	lakeEnvMu.Lock()
	lakeEnvCache[root] = lakeEnvCacheEntry{
		stamp:   stamp,
		leanBin: bin,
		env:     parsed,
	}
	lakeEnvMu.Unlock()
	return bin, parsed, true
}

type leanJSONMessage struct {
	FileName string `json:"fileName"`
	Pos      *struct {
		Line   int `json:"line"`
		Column int `json:"column"`
	} `json:"pos"`
	Severity string `json:"severity"`
	Data     string `json:"data"`
}

var leanTextDiagRE = regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(error|warning):\s*(.*)$`)

func parseLeanDiagnostics(output, fallbackFile, cwd string) []Diagnostic {
	var out []Diagnostic
	for rawLine := range strings.SplitSeq(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") {
			var msg leanJSONMessage
			if err := json.Unmarshal([]byte(line), &msg); err == nil && msg.Severity != "" {
				var sev DiagnosticSeverity
				switch strings.ToLower(strings.TrimSpace(msg.Severity)) {
				case "error":
					sev = SeverityError
				case "warning":
					sev = SeverityWarning
				default:
					continue // skip "information" (#check/#eval)
				}
				targetFile := fallbackFile
				if f := strings.TrimSpace(msg.FileName); f != "" && f != "<stdin>" {
					targetFile = resolveAbs(cwd, f)
				}
				ln, col := 1, 1
				if msg.Pos != nil {
					if msg.Pos.Line > 0 {
						ln = msg.Pos.Line
					}
					// Lean --json column is 0-based; Diagnostic.Column is 1-based.
					if msg.Pos.Column >= 0 {
						col = msg.Pos.Column + 1
					}
				}
				text := strings.TrimSpace(msg.Data)
				if text != "" {
					out = append(out, diag(targetFile, ln, col, text, "", sev))
				}
				continue
			}
		}
		if m := leanTextDiagRE.FindStringSubmatch(line); m != nil {
			ln, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			sev := SeverityError
			if strings.EqualFold(m[4], "warning") {
				sev = SeverityWarning
			}
			out = append(out, diag(resolveAbs(cwd, m[1]), ln, col, m[5], "", sev))
		}
	}
	return out
}

var leanChecker Checker = &simpleChecker{
	name: "lean",
	matches: func(path string) bool {
		return extLower(path) == "lean"
	},
	unit: func(path string, self Checker) *CheckUnit {
		if OnPath("lean") == "" && OnPath("lake") == "" {
			return nil
		}
		cwd := filepath.Dir(path)
		if root := findUp(cwd, []string{"lakefile.toml", "lakefile.lean"}); root != "" {
			cwd = root
		}
		return &CheckUnit{
			Key:     "lean:" + path,
			Checker: self,
			CWD:     cwd,
			File:    path,
		}
	},
	run: func(ctx context.Context, unit *CheckUnit) ([]Diagnostic, error) {
		isLake := fileExists(filepath.Join(unit.CWD, "lakefile.toml")) || fileExists(filepath.Join(unit.CWD, "lakefile.lean"))
		var argv []string
		var extraEnv map[string]string

		if isLake && OnPath("lake") != "" {
			if leanBin, env, ok := resolveLakeEnv(ctx, unit.CWD); ok {
				argv = []string{leanBin, "--json", unit.File}
				extraEnv = env
			} else {
				argv = []string{"lake", "env", "lean", "--json", unit.File}
			}
		} else if leanBin := OnPath("lean"); leanBin != "" {
			argv = []string{leanBin, "--json", unit.File}
		} else {
			return nil, nil
		}

		ran, err := runCommand(ctx, argv, unit.CWD, extraEnv, 0)
		if err != nil {
			return nil, err
		}
		return parseLeanDiagnostics(ran.stdout+"\n"+ran.stderr, unit.File, unit.CWD), nil
	},
}
