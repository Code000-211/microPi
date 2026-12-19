package ai

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// markAuthLockBeingRemoved leaves dir delete-pending, as another process's RemoveDirectoryW does between marking it and closing its handle. The returned func, which also runs when the test ends, closes the handle and so completes the removal.
func markAuthLockBeingRemoved(t *testing.T, dir string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.DELETE|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	finish := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(handle)
		}
	}
	t.Cleanup(finish)
	var flags [4]byte // FILE_DISPOSITION_INFO_EX.Flags
	binary.LittleEndian.PutUint32(flags[:], windows.FILE_DISPOSITION_DELETE|windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	if err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfoEx, &flags[0], uint32(len(flags))); err != nil {
		t.Fatal(err)
	}
	return finish
}

// Pi's FileAuthStorageBackend rethrows the lock's fs error unchanged (auth-storage.ts:134-147), so a user sees Node's message for an auth lock directory that another process is removing: "EPERM: operation not permitted, mkdir '<auth.json.lock>'", once acquireLockAsync has spent its MAX_EPERM_RETRIES Windows EPERM retries on a removal that does not finish. PiG's auth storage error carries the same message.
func TestAuthStorageLockErrorCarriesNodeMessage(t *testing.T) {
	storage, path := authPortFile(t, `{"anthropic":{"type":"api_key","key":"stored"}}`)
	if err := os.Mkdir(path+".lock", 0o777); err != nil {
		t.Fatal(err)
	}
	markAuthLockBeingRemoved(t, path+".lock")
	message := "EPERM: operation not permitted, mkdir '" + path + ".lock'"

	_, err := storage.Modify(context.Background(), "openai", func(*Credential) (*Credential, error) {
		return &Credential{Type: CredentialAPIKey, Key: "new"}, nil
	})
	if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("modify error = %v, want the lock's ERROR_ACCESS_DENIED", err)
	}
	if !strings.HasSuffix(err.Error(), message) {
		t.Fatalf("modify error = %q, want it to end with %q", err.Error(), message)
	}
	authPortDisk(t, path, `{"anthropic":{"type":"api_key","key":"stored"}}`)
}
