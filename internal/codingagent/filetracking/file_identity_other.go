//go:build !unix

package filetracking

import "os"

// FileIdentity fails closed on non-Unix platforms where reliable inode numbers are unavailable.
//
// µPi: fail-closed inode/dev identity helper for read deduplication.
func FileIdentity(_ os.FileInfo) (dev uint64, ino uint64, ok bool) {
	return 0, 0, false
}
