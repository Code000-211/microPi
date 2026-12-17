package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/MichaelKinsy/PiG/internal/pilock"
)

// A lock directory that another process is removing makes the release's rmdir fail with EPERM (lib/lockfile.js:88-96, 268-293). withLockAsync ignores that unlock error (auth-storage.ts:191-198), so the write stands and the operation succeeds. withLock releases in a finally block (auth-storage.ts:109-113), so the unlock error is thrown after the write, and it replaces an error the callback threw. PiG's auth storage behaves the same way.
func TestAuthStorageLockReleaseFailure(t *testing.T) {
	const stored = `{"anthropic":{"type":"api_key","key":"stored"}}`
	written := `{"anthropic":{"type":"api_key","key":"stored"},"openai":{"type":"api_key","key":"new"}}`
	storageAt := func(t *testing.T, path string) *AuthStorage {
		t.Helper()
		storage, err := NewAuthStorage(path)
		if err != nil {
			t.Fatal(err)
		}
		return storage
	}
	authPath := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "auth.json")
		if err := os.WriteFile(path, []byte(stored), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("async", func(t *testing.T) {
		path := authPath(t)
		_, err := storageAt(t, path).Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
			markAuthLockBeingRemoved(t, path+".lock")
			return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
		})
		if err != nil {
			t.Fatalf("Modify = %v, want success with the unlock error ignored", err)
		}
		authPortDisk(t, path, written)
	})
	t.Run("sync", func(t *testing.T) {
		path := authPath(t)
		err := storageAt(t, path).Update("openai", func(Credential, bool) (Credential, error) {
			markAuthLockBeingRemoved(t, path+".lock")
			return Credential{Type: CredentialAPIKey, Key: "new"}, nil
		})
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatalf("Update = %v, want the unlock error after the write", err)
		}
		authPortDisk(t, path, written)
	})
	t.Run("sync-callback-error", func(t *testing.T) {
		path := authPath(t)
		mutateErr := errors.New("mutate failed")
		err := storageAt(t, path).Update("openai", func(Credential, bool) (Credential, error) {
			markAuthLockBeingRemoved(t, path+".lock")
			return Credential{}, mutateErr
		})
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, mutateErr) {
			t.Fatalf("Update = %v, want the unlock error in place of the callback's", err)
		}
		authPortDisk(t, path, stored)
	})
}

// FileModelsStore writes through FileAuthStorageBackend.withLockAsync (models-store.ts:128-137), which ignores an unlock error (auth-storage.ts:191-198). PiG's models store keeps the write and reports success when its release fails.
func TestFileModelsStoreLockReleaseFailureIsIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models-store.json")
	store := NewFileModelsStore(path)
	store.lock = func(ctx context.Context, lockPath string, fn func(func() error) error) error {
		return withSidecarLock(ctx, lockPath, func(check func() error) error {
			markAuthLockBeingRemoved(t, lockPath+".lock")
			return fn(check)
		})
	}
	if err := store.Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}}); err != nil {
		t.Fatalf("Write = %v, want success with the unlock error ignored", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
		t.Fatalf("models store = %q, %v; want {}", data, err)
	}
	if _, err := pilock.AcquireSync(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("lock directory after the failed release: %v, want it still being removed", err)
	}
}
