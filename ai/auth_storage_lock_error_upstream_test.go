package ai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/internal/nodeerrno"
	"github.com/MichaelKinsy/PiG/internal/pilock"
)

// staleNonEmptyLock leaves a stale lock directory that holds a file, so proper-lockfile's removal of it fails with ENOTEMPTY (lib/lockfile.js:71-79,88-96).
func staleNonEmptyLock(t *testing.T, lock string) {
	t.Helper()
	if err := os.Mkdir(lock, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lock, "entry"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
}

// Pi's FileAuthStorageBackend rethrows proper-lockfile's error unchanged from both lock paths (auth-storage.ts:82,141), and pi-ai's Models.logout wraps it only in "Credential store delete failed for <provider>: <message>" (models.ts:619-628, resolve.ts:36-42). PiG's auth storage returns the same error, not one prefixed with "auth: acquire lock: ".
func TestAuthStorageLockErrorIsProperLockfileError(t *testing.T) {
	const stored = `{"anthropic":{"type":"api_key","key":"stored"}}`
	t.Run("sync-held", func(t *testing.T) {
		storage, path := authPortFile(t, stored)
		if err := os.Mkdir(path+".lock", 0o777); err != nil {
			t.Fatal(err)
		}
		err := storage.Set("openai", Credential{Type: CredentialAPIKey, Key: "new"})
		if !errors.Is(err, pilock.ErrLocked) {
			t.Fatalf("Set = %v, want ErrLocked", err)
		}
		authPortDisk(t, path, stored)
	})
	t.Run("async-stale-nonempty", func(t *testing.T) {
		storage, path := authPortFile(t, stored)
		staleNonEmptyLock(t, path+".lock")
		_, err := storage.Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
			return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
		})
		if err == nil || nodeerrno.ErrorCode(err) != "ENOTEMPTY" {
			t.Fatalf("Modify = %v, want rmdir's ENOTEMPTY", err)
		}
		authPortDisk(t, path, stored)
	})
	t.Run("logout", func(t *testing.T) {
		storage, path := authPortFile(t, stored)
		staleNonEmptyLock(t, path+".lock")
		models := CreateModels(CreateModelsOptions{Credentials: storage})
		t.Cleanup(models.Close)
		err := models.Logout(context.Background(), "openai")
		var modelsErr *ModelsError
		if !errors.As(err, &modelsErr) || modelsErr.Code != ModelsErrorAuth || nodeerrno.ErrorCode(err) != "ENOTEMPTY" {
			t.Fatalf("Logout = %v, want an auth ModelsError caused by rmdir's ENOTEMPTY", err)
		}
		authPortDisk(t, path, stored)
	})
}

// FileModelsStore locks through FileAuthStorageBackend.withLockAsync (models-store.ts:55,128), which rethrows proper-lockfile's error unchanged. PiG's models store returns the same error, not one prefixed with "models store: acquire lock: ".
func TestFileModelsStoreLockErrorIsProperLockfileError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models-store.json")
	staleNonEmptyLock(t, path+".lock")
	err := NewFileModelsStore(path).Write(t.Context(), "probe", ModelsStoreEntry{Models: []AnyModel{}})
	if err == nil || nodeerrno.ErrorCode(err) != "ENOTEMPTY" {
		t.Fatalf("Write = %v, want rmdir's ENOTEMPTY", err)
	}
}

// withLockAsync's throwIfCompromised throws the error its lock's heartbeat reported (auth-storage.ts:168-189), not an abort, and its release, which then fails with ERELEASED, is ignored (auth-storage.ts:191-198). Here the lock directory's mtime changes while the callback runs, so the heartbeat reports "Unable to update lock within the stale threshold" (lib/lockfile.js:129-138). PiG's Modify returns that compromise alone and writes nothing. The heartbeat interval is shortened through the acquire seam.
func TestAuthStorageLockCompromisedDuringModify(t *testing.T) {
	const stored = `{"anthropic":{"type":"api_key","key":"stored"}}`
	storage, path := authPortFile(t, stored)
	var held *pilock.Lock
	stubAuthFileLockAcquire(t, func(ctx context.Context, name string) (*pilock.Lock, error) {
		lock, err := pilock.AcquireWithOptions(ctx, name, pilock.AcquireOptions{Stale: 30 * time.Second, Update: 20 * time.Millisecond, Retry: time.Millisecond})
		held = lock
		return lock, err
	})
	_, err := storage.Modify(t.Context(), "openai", func(*Credential) (*Credential, error) {
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(path+".lock", later, later); err != nil {
			return nil, err
		}
		select {
		case <-held.Context().Done():
		case <-time.After(10 * time.Second):
			t.Error("heartbeat did not report the compromise")
		}
		return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
	})
	var compromise *pilock.CompromisedError
	if !errors.As(err, &compromise) || errors.Is(err, context.Canceled) {
		t.Fatalf("Modify = %v, want the heartbeat's compromise", err)
	}
	authPortDisk(t, path, stored)
}

// After the write, withLockAsync checks only throwIfCompromised, not the signal (auth-storage.ts:184-189), so an abort that arrives while auth.json is being written does not fail the committed modify: it returns the credential, and AuthStorage.modify records the new state (auth-storage.ts:456-470). PiG's Modify and Delete do the same.
func TestAuthStorageLockAbortDuringWriteKeepsTheCommit(t *testing.T) {
	const stored = `{"anthropic":{"type":"api_key","key":"stored"}}`
	written := `{"anthropic":{"type":"api_key","key":"stored"},"openai":{"type":"api_key","key":"new"}}`
	storage, path := authPortFile(t, stored)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	previous := writeAuthFile
	writeAuthFile = func(name string, data []byte, perm os.FileMode) error {
		cancel()
		return previous(name, data, perm)
	}
	t.Cleanup(func() { writeAuthFile = previous })
	result, err := storage.Modify(ctx, "openai", func(*Credential) (*Credential, error) {
		return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
	})
	if err != nil || result == nil || result.Key != "new" {
		t.Fatalf("Modify aborted during its write = %+v, %v; want the credential", result, err)
	}
	authPortDisk(t, path, written)
	storage.read.mu.Lock()
	cached, ok := storage.read.creds.values["openai"]
	storage.read.mu.Unlock()
	if !ok || cached.Key != "new" {
		t.Fatalf("read state after the committed write = %+v, %v; want the new credential", cached, ok)
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	if err := storage.Delete(ctx, "openai"); err != nil {
		t.Fatalf("Delete aborted during its write = %v, want success", err)
	}
	authPortDisk(t, path, stored)
}

// FileModelsStore goes through FileAuthStorageBackend.withLockAsync, which creates the missing store as "{}" before it waits for the lock (auth-storage.ts:158-163). A write aborted while another process holds the lock therefore leaves "{}" behind. PiG's models store creates the file at the same point.
func TestFileModelsStoreLockWaitAbortedAfterCreatingTheStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models-store.json")
	if err := os.Mkdir(path+".lock", 0o777); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := NewFileModelsStore(path).Write(ctx, "probe", ModelsStoreEntry{Models: []AnyModel{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Write with the lock held = %v, want the deadline", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}" {
		t.Fatalf("store after the aborted write = %q, %v; want {}", data, err)
	}
}
