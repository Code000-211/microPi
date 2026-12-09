//go:build !linux && !darwin

package tools

import (
	"errors"
	"os"
	"os/exec"
)

// µPi: fallback stub for platforms without pure-Go Unix PTY support.
func startPTYCommand(_ *exec.Cmd, _, _ uint16) (*os.File, error) {
	return nil, errors.New("interactive tty mode is not supported on this platform")
}
