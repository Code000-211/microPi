//go:build windows

package tools

import "context"

// µPi: Windows fallback for lightweight shell-state persistence.
// Go's ExtraFiles does not map to POSIX fd 3/4 numbers under Git Bash/MSYS2, so
// Windows cleanly delegates to stateless LocalShellOperations.Exec.
func (o *LocalShellOperations) execWithState(
	ctx context.Context,
	command, cwd string,
	opts BashOperationsExecOptions,
	_ shellStateExecConfig,
) (BashOperationsResult, string, error) {
	res, err := o.Exec(ctx, command, cwd, opts)
	return res, "", err
}
