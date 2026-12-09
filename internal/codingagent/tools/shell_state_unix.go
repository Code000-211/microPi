//go:build !windows

package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/internal/childwait"
	"github.com/MichaelKinsy/PiG/internal/nodespawn"
)

// µPi: Unix fd-3/4 execution for lightweight bash shell-state persistence.
// Uses pure-bash builtins (read -r -d '' <&3 and printf/export/shopt/declare/alias >&4)
// with zero external subshells in the dump path to keep per-call latency well under 15 ms.

const shellStateDumpReadTimeout = 2 * time.Second

// buildBashStateWrapperCapture builds the pure-bash capture wrapper that replays state from fd 3,
// runs the user command on untouched fd 1/2, captures its exit code, writes the sectioned state
// dump delimited by per-invocation random markers to fd 4, and exits with the user's code.
func buildBashStateWrapperCapture(m shellStateMarkers) string {
	return `__upi_user_cmd="$1"
builtin set --
__upi_snap=""
IFS= builtin read -r -d '' __upi_snap <&3 || true
builtin exec 3<&-
if [ -n "$__upi_snap" ]; then
  builtin eval -- "$__upi_snap" 2>/dev/null || true
fi
builtin unset __upi_snap
builtin set +u
builtin shopt -s expand_aliases
builtin eval -- "$__upi_user_cmd"
__upi_ec=$?
builtin unset __upi_user_cmd
builtin set +eu 2>/dev/null || true
{
  builtin printf '` + m.start + `\n%s\n` + m.secExport + `\n' "$PWD"
  builtin export -p
  builtin printf '` + m.secShoptO + `\n'
  builtin shopt -po
  builtin printf '` + m.secShopt + `\n'
  builtin shopt -p
  builtin printf '` + m.secFuncs + `\n'
  builtin declare -f
  builtin printf '` + m.secAlias + `\n'
  builtin alias -p
  builtin printf '` + m.end + `\n'
} >&4 2>/dev/null
builtin exit $__upi_ec`
}

// bashStateWrapperReplayOnly replays state from fd 3 and runs the user command without dumping.
// Used for speculative StartedEarly calls and explicit background:true jobs.
const bashStateWrapperReplayOnly = `__upi_user_cmd="$1"
builtin set --
__upi_snap=""
IFS= builtin read -r -d '' __upi_snap <&3 || true
builtin exec 3<&-
if [ -n "$__upi_snap" ]; then
  builtin eval -- "$__upi_snap" 2>/dev/null || true
fi
builtin unset __upi_snap
builtin set +u
builtin shopt -s expand_aliases
builtin eval -- "$__upi_user_cmd"`

func isBashShellPath(shellPath string) bool {
	return strings.EqualFold(filepath.Base(shellPath), "bash")
}

// execWithState runs command through bash with fd-3 state replay and optional fd-4 state capture.
// Falls back cleanly to stateless o.Exec when the resolved shell is not bash.
func (o *LocalShellOperations) execWithState(
	ctx context.Context,
	command, cwd string,
	opts BashOperationsExecOptions,
	stateCfg shellStateExecConfig,
) (BashOperationsResult, string, error) {
	// Replay-only with no prior snapshot needs no wrapper or extra pipes.
	if !stateCfg.capture && stateCfg.snapshot == "" {
		res, err := o.Exec(ctx, command, cwd, opts)
		return res, "", err
	}
	if o.WrapCommand != nil {
		res, err := o.Exec(ctx, command, cwd, opts)
		return res, "", err
	}
	timeout, hasTimeout, err := resolveTimeoutMs(opts.Timeout)
	if err != nil {
		return BashOperationsResult{}, "", err
	}
	if ctx.Err() != nil {
		return BashOperationsResult{}, "", errBashAborted
	}
	shell, err := o.ResolveShell()
	if err != nil {
		return BashOperationsResult{}, "", err
	}
	if !isBashShellPath(shell.Path) || shell.CommandTransport == "stdin" {
		res, execErr := o.Exec(ctx, command, cwd, opts)
		return res, "", execErr
	}
	if _, err := os.Stat(cwd); err != nil {
		return BashOperationsResult{}, "", fmt.Errorf("Working directory does not exist: %s\nCannot execute %s commands.", cwd, o.ShellName)
	}
	env := opts.Env
	if env == nil {
		env = GetShellEnv(o.BinDir)
	}

	markers := stateCfg.markers
	if markers.start == "" {
		markers = defaultShellStateMarkers()
	}
	wrapper := bashStateWrapperReplayOnly
	if stateCfg.capture {
		wrapper = buildBashStateWrapperCapture(markers)
	}
	// Bypass parseDirectCommand so persisted PATH/venv/aliases/functions are always respected.
	//nolint:gosec // G204: bash tool sink with internal wrapper passing user command as $1 to resolved bash
	cmd := exec.Command(shell.Path, "-c", wrapper, "--", command)
	cmd.Dir = cwd
	nodespawn.SetEnv(cmd, env)

	pr, pw, err := childwait.NewPipe()
	if err != nil {
		return BashOperationsResult{}, "", err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	stateInR, stateInW, err := os.Pipe()
	if err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return BashOperationsResult{}, "", err
	}

	var stateOutR, stateOutW *os.File
	if stateCfg.capture {
		stateOutR, stateOutW, err = os.Pipe()
		if err != nil {
			_ = stateInR.Close()
			_ = stateInW.Close()
			_ = pw.Close()
			_ = pr.Close()
			return BashOperationsResult{}, "", err
		}
		cmd.ExtraFiles = []*os.File{stateInR, stateOutW}
	} else {
		cmd.ExtraFiles = []*os.File{stateInR}
	}

	setProcessGroup(cmd)
	nodespawn.HideWindow(cmd, nodespawn.Ignore, nodespawn.Pipe, nodespawn.Pipe)
	nodespawn.SetProgram(cmd)
	nodespawn.SetCommandLine(cmd)

	if err := startTrackedShell(cmd); err != nil {
		_ = pr.Close()
		_ = stateInR.Close()
		_ = stateInW.Close()
		if stateOutR != nil {
			_ = stateOutR.Close()
		}
		if stateOutW != nil {
			_ = stateOutW.Close()
		}
		return BashOperationsResult{}, "", &shellSpawnError{path: shell.Path, cause: err}
	}
	// Close child ends in parent immediately so EOF propagates properly.
	_ = stateInR.Close()
	if stateOutW != nil {
		_ = stateOutW.Close()
	}

	defer releaseProcessGroup(cmd.Process)
	defer UntrackDetachedChild(cmd.Process)
	if opts.OnSpawn != nil {
		opts.OnSpawn(cmd.Process.Pid)
	}

	// Write snapshot to fd 3 concurrently so snapshots > 64 KiB never deadlock the pipe buffer.
	var stateInWG sync.WaitGroup
	stateInWG.Go(func() {
		if stateCfg.snapshot != "" {
			_, _ = stateInW.WriteString(stateCfg.snapshot)
		}
		_ = stateInW.Close()
	})

	// Read fd 4 concurrently BEFORE cmd.Wait() so large dumps > 64 KiB never deadlock,
	// and stop as soon as EOF or the END marker is seen so detached children inheriting fd 4 never hang.
	var (
		dumpDone   chan string
		dumpClose  sync.Once
		closeDumpR = func() {
			if stateOutR != nil {
				dumpClose.Do(func() { _ = stateOutR.Close() })
			}
		}
	)
	if stateOutR != nil {
		dumpDone = make(chan string, 1)
		endMarker := markers.end
		go func() {
			dumpDone <- readBashStateDumpPipe(stateOutR, endMarker)
			closeDumpR()
		}()
	}

	startedAt := time.Now()
	var (
		killOnce             sync.Once
		timedOut             bool
		timeMu               sync.Mutex
		shellExitedAfter     = time.Duration(-1)
		exitedBeforeDeadline = time.Duration(-1)
	)
	kill := func() { killOnce.Do(func() { _ = killProcessGroup(cmd.Process) }) }
	var timer <-chan time.Time
	if hasTimeout {
		var stopTimer func()
		timer, stopTimer = newTimeoutTimer(timeout)
		defer stopTimer()
	}
	stopWatch := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			kill()
		case <-timer:
			timeMu.Lock()
			timedOut = true
			exitedBeforeDeadline = shellExitedAfter
			timeMu.Unlock()
			kill()
		case <-stopWatch:
		}
	}()

	pipes := childwait.Start([]*os.File{pr}, func(_ int, chunk []byte) {
		if opts.OnData != nil {
			opts.OnData(chunk)
		}
	}, stdioHooksForContext(ctx))

	waitErr := cmd.Wait()
	timeMu.Lock()
	shellExitedAfter = time.Since(startedAt)
	timeMu.Unlock()

	stateInWG.Wait()
	pipes.Wait(func() bool { return processGroupMayHoldOutput(cmd.Process) })

	var rawDump string
	if dumpDone != nil {
		dumpTimer := time.NewTimer(shellStateDumpReadTimeout)
		select {
		case rawDump = <-dumpDone:
			dumpTimer.Stop()
		case <-dumpTimer.C:
			closeDumpR()
			rawDump = <-dumpDone
		}
	}

	close(stopWatch)
	<-watchDone

	if ctx.Err() != nil {
		return BashOperationsResult{}, "", errBashAborted
	}
	timeMu.Lock()
	didTimeOut := timedOut
	exitedBefore := exitedBeforeDeadline
	timeMu.Unlock()
	var exitErr *exec.ExitError
	if !didTimeOut && waitErr != nil && !errors.As(waitErr, &exitErr) {
		return BashOperationsResult{}, "", waitErr
	}
	code := shellExitCode(cmd.ProcessState)
	if didTimeOut {
		timeoutErr := &ShellTimeoutError{Timeout: jsNumber(*opts.Timeout)}
		if exitedBefore >= 0 {
			timeoutErr.ShellExit = &ShellExit{ExitCode: code, AfterSeconds: math.Round(float64(exitedBefore.Milliseconds())/100) / 10}
		}
		return BashOperationsResult{}, "", timeoutErr
	}
	return BashOperationsResult{ExitCode: &code}, rawDump, nil
}

// readBashStateDumpPipe reads fd 4 until EOF, shellStateMaxDumpBytes, or endMarker + "\n".
func readBashStateDumpPipe(r io.Reader, endMarker string) string {
	endSeq := []byte(endMarker + "\n")
	var buf bytes.Buffer
	chunk := make([]byte, 8192)
	for {
		n, err := r.Read(chunk)
		if n > 0 {
			remaining := shellStateMaxDumpBytes - buf.Len()
			if remaining > 0 {
				if n > remaining {
					n = remaining
				}
				buf.Write(chunk[:n])
			}
			// Check tail around newly written bytes for END marker so detached grandchildren
			// inheriting fd 4 never block waiting for EOF.
			data := buf.Bytes()
			searchFrom := max(0, len(data)-n-len(endSeq))
			if bytes.Contains(data[searchFrom:], endSeq) {
				break
			}
			if buf.Len() >= shellStateMaxDumpBytes {
				break
			}
		}
		if err != nil {
			break
		}
	}
	return buf.String()
}
