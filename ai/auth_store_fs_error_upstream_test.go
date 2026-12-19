package ai

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/testenv"
)

// fileWhereDirectory replaces dir with a regular file.
func fileWhereDirectory(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// linkedParentReadOnlyStore creates a read-only file named name under a linked parent directory (link -> real) and returns the path through the link and the resolved target.
func linkedParentReadOnlyStore(t *testing.T, name string) (given, target string) {
	t.Helper()
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	linkDir := filepath.Join(root, "link")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	testenv.RequireDirectoryLink(t, realDir, linkDir)
	target = filepath.Join(realDir, name)
	if err := os.WriteFile(target, []byte("{}"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o600) })
	return filepath.Join(linkDir, name), target
}

// symlinkedReadOnlyStore creates a symlink named name pointing to a read-only target file and returns the symlink path and the resolved target.
func symlinkedReadOnlyStore(t *testing.T, name string) (given, target string) {
	t.Helper()
	root := t.TempDir()
	target = filepath.Join(root, "target-"+name)
	if err := os.WriteFile(target, []byte("{}"), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(target, 0o600) })
	link := filepath.Join(root, name)
	testenv.Symlink(t, target, link)
	return link, target
}

// danglingStoreInMissingDir creates a symlink named name pointing into a non-existent directory and returns the symlink path and the missing target.
func danglingStoreInMissingDir(t *testing.T, name string) (given, target string) {
	t.Helper()
	root := t.TempDir()
	target = filepath.Join(root, "missing", name)
	link := filepath.Join(root, name)
	testenv.Symlink(t, target, link)
	return link, target
}

// referenceOpenErrno performs the same open/create on target that the store performs through the link and returns the kernel errno it yields.
func referenceOpenErrno(t *testing.T, target string, flag int) syscall.Errno {
	t.Helper()
	f, err := os.OpenFile(target, flag, 0o600)
	if err == nil {
		_ = f.Close()
		t.Fatalf("reference OpenFile(%q, %d) unexpectedly succeeded", target, flag)
	}
	errno, ok := errors.AsType[syscall.Errno](err)
	if !ok {
		t.Fatalf("reference OpenFile(%q) error %T (%v) has no syscall.Errno", target, err, err)
	}
	return errno
}

// referenceOpenSucceeds reports whether the reference open of target with flag succeeds, so a row that needs a failing open skips where the user can write a read-only file.
func referenceOpenSucceeds(t *testing.T, target string, flag int) bool {
	t.Helper()
	f, err := os.OpenFile(target, flag, 0o600)
	if err == nil {
		_ = f.Close()
		return true
	}
	return false
}

// FileAuthStorageBackend creates the store's directory with mkdirSync(dir, {recursive: true}) and the store with writeFileSync when existsSync finds neither, reads the store with readFileSync, and rethrows their errors (auth-storage.ts:55-68,181). A directory path that is a file therefore fails at the store's open, and a store that is a directory at its read. PiG's auth store returns the same errors, without its "auth: create" and "auth: read" prefixes; its Go error chain additionally promises that the returned error wraps the kernel's errno and matches fs.ErrPermission / fs.ErrNotExist across platforms.
func TestAuthStorageFSErrorsAreNodeErrorsUpstream(t *testing.T) {
	t.Run("directory is a file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "agent")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "auth.json")
		storage, err := NewAuthStorage(path)
		if err != nil {
			t.Fatal(err)
		}
		fileWhereDirectory(t, dir)
		_, err = storage.Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
			return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
		})
		if err == nil {
			t.Fatal("Modify under a file directory: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Modify error %v does not wrap the kernel errno", err)
		}
	})
	t.Run("read a directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "auth.json")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		storage, err := NewAuthStorage(path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = storage.Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
			return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
		})
		if err == nil {
			t.Fatal("Modify reading a directory: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Modify error %v does not wrap the kernel errno", err)
		}
	})
	// Pi passes this.authPath unresolved to writeFileSync (auth-storage.ts:77,108,189), so a failed write or create names the given path even when a parent directory or the store itself is a symbolic link.
	for _, tc := range []struct {
		name     string
		setup    func(*testing.T) (given, target string)
		wantErr  error
		refFlag  int
		mayWrite bool
	}{
		{"write a read-only store under a linked parent directory", func(t *testing.T) (string, string) { return linkedParentReadOnlyStore(t, "auth.json") }, fs.ErrPermission, os.O_WRONLY, true},
		{"write a read-only symlinked store", func(t *testing.T) (string, string) { return symlinkedReadOnlyStore(t, "auth.json") }, fs.ErrPermission, os.O_WRONLY, true},
		{"create a dangling store symlink whose target directory is missing", func(t *testing.T) (string, string) { return danglingStoreInMissingDir(t, "auth.json") }, fs.ErrNotExist, os.O_WRONLY | os.O_CREATE | os.O_EXCL, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, target := tc.setup(t)
			if tc.mayWrite && referenceOpenSucceeds(t, target, tc.refFlag) {
				t.Skip("this user can write a read-only file")
			}
			wantErrno := referenceOpenErrno(t, target, tc.refFlag)
			storage, err := NewAuthStorage(path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = storage.Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
				return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
			})
			if err == nil {
				t.Fatal("Modify: want an error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Modify error %v does not wrap %v", err, tc.wantErr)
			}
			if !errors.Is(err, wantErrno) {
				t.Fatalf("Modify error %v does not wrap kernel errno %d (%v)", err, wantErrno, wantErrno)
			}
			err = storage.Set("openai", Credential{Type: CredentialAPIKey, Key: "new"})
			if err == nil {
				t.Fatal("Set: want an error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Set error %v does not wrap %v", err, tc.wantErr)
			}
			if !errors.Is(err, wantErrno) {
				t.Fatalf("Set error %v does not wrap kernel errno %d (%v)", err, wantErrno, wantErrno)
			}
		})
	}
}

// FileModelsStore goes through the same backend, so its directory, create and read errors are the same too, without PiG's "models store: ensure dir", "models store: create" and "models store: read" prefixes. A recursive mkdir under a file fails with ENOTDIR for the requested path.
func TestFileModelsStoreFSErrorsAreNodeErrorsUpstream(t *testing.T) {
	t.Run("mkdir under a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "agent")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(file, "models", "models-store.json")
		err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
		if err == nil {
			t.Fatal("Write mkdir under a file: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Write error %v does not wrap the kernel errno", err)
		}
	})
	t.Run("directory is a file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "agent")
		if err := os.WriteFile(dir, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "models-store.json")
		err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
		if err == nil {
			t.Fatal("Write under a file directory: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Write error %v does not wrap the kernel errno", err)
		}
	})
	t.Run("read a directory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "models-store.json")
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
		if err == nil {
			t.Fatal("Write reading a directory: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Write error %v does not wrap the kernel errno", err)
		}
	})
	// The store's writeFileSync fails at its open (EPERM on Windows, EACCES elsewhere).
	t.Run("write a read-only store", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "models-store.json")
		if err := os.WriteFile(path, []byte("{}"), 0o400); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if referenceOpenSucceeds(t, path, os.O_WRONLY) {
			t.Skip("this user can write a read-only file")
		}
		err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
		if err == nil {
			t.Fatal("Write of a read-only store: want an error")
		}
		if _, ok := errors.AsType[syscall.Errno](err); !ok {
			t.Fatalf("Write error %v does not wrap the kernel errno", err)
		}
	})
	for _, tc := range []struct {
		name     string
		setup    func(*testing.T) (given, target string)
		wantErr  error
		refFlag  int
		mayWrite bool
	}{
		{"write a read-only store under a linked parent directory", func(t *testing.T) (string, string) { return linkedParentReadOnlyStore(t, "models-store.json") }, fs.ErrPermission, os.O_WRONLY, true},
		{"write a read-only symlinked store", func(t *testing.T) (string, string) { return symlinkedReadOnlyStore(t, "models-store.json") }, fs.ErrPermission, os.O_WRONLY, true},
		{"create a dangling store symlink whose target directory is missing", func(t *testing.T) (string, string) { return danglingStoreInMissingDir(t, "models-store.json") }, fs.ErrNotExist, os.O_WRONLY | os.O_CREATE | os.O_EXCL, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, target := tc.setup(t)
			if tc.mayWrite && referenceOpenSucceeds(t, target, tc.refFlag) {
				t.Skip("this user can write a read-only file")
			}
			wantErrno := referenceOpenErrno(t, target, tc.refFlag)
			err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
			if err == nil {
				t.Fatal("Write: want an error")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Write error %v does not wrap %v", err, tc.wantErr)
			}
			if !errors.Is(err, wantErrno) {
				t.Fatalf("Write error %v does not wrap kernel errno %d (%v)", err, wantErrno, wantErrno)
			}
		})
	}
}
