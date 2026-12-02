package tools

import (
	"context"
	"errors"
	"os"

	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
)

// resolveRemoteToolPaths normalizes a user-supplied path for an active SSH remote without
// expanding ~ against local $HOME, probing local disk, or joining against local CWD.
// opPath is passed to remoteMgr operations (avoiding double-resolution when localCWD == remoteHome);
// trackPath is canonicalized via resolveRemote for FileStateTracker key consistency.
func resolveRemoteToolPaths(rawPath string, resolveRemote func(string) string) (opPath, trackPath string) {
	opPath = normalizeUnicodeSpaces(normalizeAtPrefix(rawPath))
	if resolveRemote != nil {
		trackPath = resolveRemote(opPath)
	} else {
		trackPath = opPath
	}
	return opPath, trackPath
}

// RemoteReadOperations routes read operations to remoteMgr when active, otherwise to local disk.
func RemoteReadOperations(remoteMgr *remote.Manager, base *ReadOperations) *ReadOperations {
	if remoteMgr == nil {
		return base
	}
	return &ReadOperations{
		remoteActive:  remoteMgr.Active,
		remoteBase:    base,
		resolveRemote: remoteMgr.ResolveRemoteRawPath,
		// µPi: unexported *Ctx hooks are invoked only after activeOperations() confirmed isRemote == true;
		// fail closed on mid-call Disconnect instead of falling back to local disk with a remote opPath.
		readFileCtx: func(ctx context.Context, p string) ([]byte, error) {
			return remoteMgr.ReadFileRaw(ctx, p)
		},
		accessCtx: func(ctx context.Context, p string) error {
			return remoteMgr.AccessRaw(ctx, p)
		},
		ReadFile: func(p string) ([]byte, error) {
			if remoteMgr.Active() {
				return remoteMgr.ReadFile(context.Background(), p)
			}
			if base != nil && base.readFileCtx != nil {
				return base.readFileCtx(context.Background(), p)
			}
			if base != nil && base.ReadFile != nil {
				return base.ReadFile(p)
			}
			return os.ReadFile(p)
		},
		Access: func(p string) error {
			if remoteMgr.Active() {
				return remoteMgr.Access(context.Background(), p)
			}
			if base != nil && base.accessCtx != nil {
				return base.accessCtx(context.Background(), p)
			}
			if base != nil && base.Access != nil {
				return base.Access(p)
			}
			_, err := os.Stat(p)
			return err
		},
		DetectImageMimeType: func(p string) (string, error) {
			if remoteMgr.Active() {
				return "", nil
			}
			if base != nil && base.DetectImageMimeType != nil {
				return base.DetectImageMimeType(p)
			}
			return "", nil
		},
	}
}

// RemoteWriteOperations routes write operations to remoteMgr when active, otherwise to local disk.
func RemoteWriteOperations(remoteMgr *remote.Manager, base *WriteOperations) *WriteOperations {
	if remoteMgr == nil {
		return base
	}
	return &WriteOperations{
		remoteActive:  remoteMgr.Active,
		remoteBase:    base,
		resolveRemote: remoteMgr.ResolveRemoteRawPath,
		// µPi: unexported *Ctx hooks are invoked only after activeOperations() confirmed isRemote == true;
		// fail closed on mid-call Disconnect instead of falling back to local disk with a remote opPath.
		writeFileCtx: func(ctx context.Context, p, content string) error {
			return remoteMgr.WriteFileRaw(ctx, p, []byte(content))
		},
		mkdirCtx: func(_ context.Context, _ string) error {
			if !remoteMgr.Active() {
				return remote.ErrNotActive
			}
			// remoteMgr.WriteFileRaw already runs mkdir -p before writing; skip the extra ssh round-trip.
			return nil
		},
		readExistingCtx: func(ctx context.Context, p string) (string, bool, error) {
			b, err := remoteMgr.ReadFileRaw(ctx, p)
			if err != nil {
				if ctx.Err() != nil {
					return "", false, ctx.Err()
				}
				if errors.Is(err, remote.ErrNotActive) {
					return "", false, err
				}
				return "", false, nil
			}
			return string(b), true, nil
		},
		WriteFile: func(p, content string) error {
			if remoteMgr.Active() {
				return remoteMgr.WriteFile(context.Background(), p, []byte(content))
			}
			if base != nil && base.writeFileCtx != nil {
				return base.writeFileCtx(context.Background(), p, content)
			}
			if base != nil && base.WriteFile != nil {
				return base.WriteFile(p, content)
			}
			return writeFileString(p, content)
		},
		Mkdir: func(dir string) error {
			if remoteMgr.Active() {
				return nil
			}
			if base != nil && base.mkdirCtx != nil {
				return base.mkdirCtx(context.Background(), dir)
			}
			if base != nil && base.Mkdir != nil {
				return base.Mkdir(dir)
			}
			return os.MkdirAll(dir, 0o755)
		},
		ReadExisting: func(p string) (string, bool, error) {
			if remoteMgr.Active() {
				b, err := remoteMgr.ReadFile(context.Background(), p)
				if err != nil {
					return "", false, nil
				}
				return string(b), true, nil
			}
			if base != nil && base.readExistingCtx != nil {
				return base.readExistingCtx(context.Background(), p)
			}
			if base != nil && base.ReadExisting != nil {
				return base.ReadExisting(p)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return "", false, nil
			}
			return string(b), true, nil
		},
	}
}

// RemoteEditOperations routes edit operations to remoteMgr when active, otherwise to local disk.
func RemoteEditOperations(remoteMgr *remote.Manager, base *EditOperations) *EditOperations {
	if remoteMgr == nil {
		return base
	}
	return &EditOperations{
		remoteActive:  remoteMgr.Active,
		remoteBase:    base,
		resolveRemote: remoteMgr.ResolveRemoteRawPath,
		// µPi: unexported *Ctx hooks are invoked only after activeOperations() confirmed isRemote == true;
		// fail closed on mid-call Disconnect instead of falling back to local disk with a remote opPath.
		readFileCtx: func(ctx context.Context, p string) ([]byte, error) {
			return remoteMgr.ReadFileRaw(ctx, p)
		},
		writeFileCtx: func(ctx context.Context, p, content string) error {
			return remoteMgr.WriteFileRaw(ctx, p, []byte(content))
		},
		accessCtx: func(ctx context.Context, p string) error {
			return remoteMgr.AccessRaw(ctx, p)
		},
		ReadFile: func(p string) ([]byte, error) {
			if remoteMgr.Active() {
				return remoteMgr.ReadFile(context.Background(), p)
			}
			if base != nil && base.readFileCtx != nil {
				return base.readFileCtx(context.Background(), p)
			}
			if base != nil && base.ReadFile != nil {
				return base.ReadFile(p)
			}
			return os.ReadFile(p)
		},
		WriteFile: func(p, content string) error {
			if remoteMgr.Active() {
				return remoteMgr.WriteFile(context.Background(), p, []byte(content))
			}
			if base != nil && base.writeFileCtx != nil {
				return base.writeFileCtx(context.Background(), p, content)
			}
			if base != nil && base.WriteFile != nil {
				return base.WriteFile(p, content)
			}
			return writeFileString(p, content)
		},
		Access: func(p string) error {
			if remoteMgr.Active() {
				return remoteMgr.Access(context.Background(), p)
			}
			if base != nil && base.accessCtx != nil {
				return base.accessCtx(context.Background(), p)
			}
			if base != nil && base.Access != nil {
				return base.Access(p)
			}
			_, err := os.Stat(p)
			return err
		},
	}
}

// RemoteBashOperations routes bash execution to remoteMgr when active, otherwise to localOps.
type RemoteBashOperations struct {
	Remote *remote.Manager
	Local  BashOperations
}

// Exec executes command remotely if Remote.Active(), else locally via Local.
func (o *RemoteBashOperations) Exec(ctx context.Context, command, cwd string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	if o.Remote != nil && o.Remote.Active() {
		timeout, hasTimeout, err := resolveTimeoutMs(opts.Timeout)
		if err != nil {
			return BashOperationsResult{}, err
		}
		if ctx.Err() != nil {
			return BashOperationsResult{}, errBashAborted
		}
		// µPi: the ssh process's id is not known here: a command that goes on in the background gets no stop hint.
		if opts.OnSpawn != nil {
			opts.OnSpawn(0)
		}
		execCtx := ctx
		var cancel context.CancelFunc
		if hasTimeout {
			execCtx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		code, err := o.Remote.Exec(execCtx, command, nil, opts.OnData)
		if err != nil {
			if ctx.Err() != nil {
				return BashOperationsResult{}, errBashAborted
			}
			if hasTimeout && errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				return BashOperationsResult{}, &ShellTimeoutError{Timeout: jsNumber(*opts.Timeout)}
			}
			return BashOperationsResult{}, err
		}
		return BashOperationsResult{ExitCode: &code}, nil
	}
	if o.Local == nil {
		return BashOperationsResult{}, remote.ErrNotActive
	}
	return o.Local.Exec(ctx, command, cwd, opts)
}
