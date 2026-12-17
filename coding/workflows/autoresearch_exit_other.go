//go:build !unix

package workflows

import "os/exec"

// autoresearchSignalExitCode: non-Unix platforms have no POSIX signal
// semantics in an os/exec ExitError (ExitCode() stays >= 0 there), so the
// signal-killed branch is unreachable; the documented sentinel keeps the
// mapping total and inside the model's exitCode : Option Nat domain.
func autoresearchSignalExitCode(*exec.ExitError) int { return autoresearchSignalExitUnknown }
