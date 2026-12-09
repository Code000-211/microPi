// SPDX-License-Identifier: MIT

package tools

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/internal/nodespawn"
)

// sessionVariables are the variables upstream's bash tool controls.
var sessionVariables = []string{"PI_SESSION_ID", "PI_SESSION_FILE", "PI_PROVIDER", "PI_MODEL", "PI_REASONING_LEVEL"}

// µPi: non-interactive / noise-free shell env defaults applied when unset (kill-switch: MICROPI_SHELL_ENV_DEFAULTS=0).
var shellEnvDefaults = [][2]string{
	{"PAGER", "cat"},
	{"MANPAGER", "cat"},
	{"LESS", "-R"},
	{"PIP_PROGRESS_BAR", "off"},
	{"TQDM_DISABLE", "1"},
}

// sessionGuideline is upstream's bash prompt guideline for the variables.
const sessionGuideline = "You can inspect PI_* environment variables for current model and session details."

// GetShellEnv mirrors upstream getShellEnv: {...process.env}
// (nodespawn.ProcessEnv) with binDir (upstream getBinDir, <agentDir>/bin,
// where managed rg and fd live) prepended to PATH unless PATH already lists
// it. The PATH key is matched case-insensitively, as on Windows. An empty
// binDir leaves PATH unchanged.
// Ports packages/coding-agent/src/utils/shell.ts
func GetShellEnv(binDir string) []string {
	env := nodespawn.ProcessEnv()
	if binDir == "" {
		return env
	}
	pathIndex := -1
	for i, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); strings.EqualFold(name, "path") {
			pathIndex = i
			break
		}
	}
	if pathIndex < 0 {
		return append(env, "PATH="+binDir)
	}
	name, current, _ := strings.Cut(env[pathIndex], "=")
	if slices.Contains(strings.Split(current, string(os.PathListSeparator)), binDir) {
		return env
	}
	updated := binDir
	if current != "" {
		updated += string(os.PathListSeparator) + current
	}
	env[pathIndex] = name + "=" + updated
	return env
}

// sessionEnvironment mirrors upstream resolveSpawnContext: it always removes
// inherited session variables, so a nested pig never sees its parent's values,
// then adds the current session's values when expose is set.
func sessionEnvironment(ctx context.Context, expose bool, binDir string) []string {
	base := GetShellEnv(binDir)
	applyDefaults := os.Getenv("MICROPI_SHELL_ENV_DEFAULTS") != "0"
	fold := runtime.GOOS == "windows"
	env := make([]string, 0, len(base)+len(sessionVariables)+len(shellEnvDefaults)+1)
	hasNoColor := false
	hasForceColor := false
	var hasDefault [5]bool
	for _, kv := range base {
		// µPi: PI_REMOTE is the session's remote machine (--remote): a Pi a command starts works here unless told otherwise.
		if name, val, _ := strings.Cut(kv, "="); !slices.Contains(sessionVariables, name) && name != "PI_REMOTE" {
			if name == "NO_COLOR" || (fold && strings.EqualFold(name, "NO_COLOR")) {
				hasNoColor = true
			} else if (name == "FORCE_COLOR" || (fold && strings.EqualFold(name, "FORCE_COLOR"))) && val != "" && val != "0" {
				hasForceColor = true
			}
			if applyDefaults {
				for i, d := range shellEnvDefaults {
					if name == d[0] || (fold && strings.EqualFold(name, d[0])) {
						hasDefault[i] = true
						break
					}
				}
			}
			env = append(env, kv)
		}
	}
	if !hasNoColor && !hasForceColor {
		env = append(env, "NO_COLOR=1")
	}
	if applyDefaults {
		// µPi: prevent pagers and progress bars from hanging or flooding tool output.
		for i, d := range shellEnvDefaults {
			if !hasDefault[i] {
				env = append(env, d[0]+"="+d[1])
			}
		}
	}
	session, ok := agent.ToolEnvironmentFrom(ctx)
	if !expose || !ok {
		return env
	}
	for _, v := range [][2]string{
		{"PI_SESSION_ID", session.SessionID},
		{"PI_SESSION_FILE", session.SessionFile},
		{"PI_PROVIDER", session.Provider},
		{"PI_MODEL", session.Model},
		{"PI_REASONING_LEVEL", session.ThinkingLevel},
	} {
		if v[1] != "" {
			env = append(env, v[0]+"="+v[1])
		}
	}
	return env
}
