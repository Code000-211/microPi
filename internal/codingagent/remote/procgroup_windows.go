//go:build windows

package remote

import "os/exec"

// ownProcessGroup: on Windows cancelling an ssh process kills its process (exec.CommandContext's default).
func ownProcessGroup(*exec.Cmd) {}
