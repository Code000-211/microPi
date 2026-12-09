//go:build unix

package filetracking

import (
	"os"
	"syscall"
)

// FileIdentity extracts the filesystem device and inode numbers from info.
// It fails closed (ok=false) when Stat_t is unavailable or ino == 0.
//
// µPi: inode/dev identity for read deduplication (avoids false hits across atomic renames/replacements).
func FileIdentity(info os.FileInfo) (dev uint64, ino uint64, ok bool) {
	if info == nil {
		return 0, 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil || st.Ino == 0 {
		return 0, 0, false
	}
	// Cast to uint64 for portability across Unix platforms (e.g., int32 Dev on darwin).
	return uint64(st.Dev), uint64(st.Ino), true
}
