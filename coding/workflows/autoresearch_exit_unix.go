//go:build unix

package workflows

import (
	"os/exec"
	"syscall"
)

// autoresearchSignalExitCode maps a signal-killed harness exit into the
// model's non-negative exitCode : Option Nat domain (Model.lean Run, note 1:
// os/exec's -1 for a signal death is outside it) using the shell convention
// 128+signum, which stays injective per signal.
func autoresearchSignalExitCode(ee *exec.ExitError) int {
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return autoresearchSignalExitUnknown
}
