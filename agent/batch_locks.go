// SPDX-License-Identifier: MIT

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// FileLockAccess describes a filesystem path that a parallel tool call reads or writes.
//
// µPi: enables per-canonical-path reader/writer/directory serialization inside parallel batches
// so disjoint-file edits and reads execute concurrently while conflicting accesses run in strict
// source order.
type FileLockAccess struct {
	Path  string // path to lock (canonicalized by the batch lock scheduler)
	Write bool   // true for mutating calls (edit/write); false for readers (read/grep/find/ls)
	IsDir bool   // true for directory-tree accesses (grep/find/ls targeting a directory)
}

// FileLockParticipant is an optional interface for parallel tools that access filesystem paths.
// Returning ok == false indicates the target path could not be resolved safely (for example,
// unparseable or empty path); the batch lock scheduler falls back to treating that call as a
// full batch barrier so correctness is never compromised.
//
// µPi: implemented by built-in file tools and forwarded by sessionBoundTool.
type FileLockParticipant interface {
	FileLockAccess(ctx context.Context, args json.RawMessage) (FileLockAccess, bool)
}

// batchLockTicket represents one prepared call's source-order position in a parallel batch's
// per-path conflict graph. Wait blocks until every earlier conflicting call has released its
// ticket (or ctx is canceled); Release must run once when the call finishes executing.
type batchLockTicket struct {
	deps        []<-chan struct{}
	done        chan struct{}
	releaseOnce sync.Once
}

// Wait blocks until all earlier conflicting calls in the batch have completed, or returns
// ctx.Err() promptly if ctx is canceled while waiting.
func (t *batchLockTicket) Wait(ctx context.Context) error {
	if t == nil || len(t.deps) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, dep := range t.deps {
		select {
		case <-dep:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Release signals completion to any later conflicting calls waiting on this ticket.
// It is idempotent and safe to call on a nil ticket.
func (t *batchLockTicket) Release() {
	if t == nil {
		return
	}
	t.releaseOnce.Do(func() {
		close(t.done)
	})
}

type batchLockTicketKey struct{}

func withBatchLockTicket(ctx context.Context, ticket *batchLockTicket) context.Context {
	if ticket == nil {
		return ctx
	}
	return context.WithValue(ctx, batchLockTicketKey{}, ticket)
}

func batchLockTicketFromContext(ctx context.Context) (*batchLockTicket, bool) {
	ticket, ok := ctx.Value(batchLockTicketKey{}).(*batchLockTicket)
	return ticket, ok && ticket != nil
}

type batchLockEntry struct {
	prepared bool
	active   bool
	barrier  bool
	path     string
	write    bool
	isDir    bool
}

// batchLockScheduler pre-registers every prepared call's FileLockAccess in source order before
// goroutines are launched, then builds a cycle-free source-order FIFO dependency graph.
type batchLockScheduler struct {
	entries           []batchLockEntry
	hasWriteOrBarrier bool
}

// register records one prepared call's file lock access in source order.
func (s *batchLockScheduler) register(ctx context.Context, tool AgentTool, args json.RawMessage) {
	participant, ok := tool.(FileLockParticipant)
	if !ok {
		s.entries = append(s.entries, batchLockEntry{prepared: true})
		return
	}
	access, ok := participant.FileLockAccess(ctx, args)
	if !ok || strings.TrimSpace(access.Path) == "" {
		s.entries = append(s.entries, batchLockEntry{prepared: true, active: true, barrier: true})
		s.hasWriteOrBarrier = true
		return
	}
	canon := canonicalizeLockPath(access.Path)
	if canon == "" {
		s.entries = append(s.entries, batchLockEntry{prepared: true, active: true, barrier: true})
		s.hasWriteOrBarrier = true
		return
	}
	s.entries = append(s.entries, batchLockEntry{
		prepared: true,
		active:   true,
		path:     canon,
		write:    access.Write,
		isDir:    access.IsDir,
	})
	if access.Write {
		s.hasWriteOrBarrier = true
	}
}

// skip records a call that failed preparation and will not execute.
func (s *batchLockScheduler) skip() {
	s.entries = append(s.entries, batchLockEntry{})
}

// build constructs per-call tickets indexed identically to the registered calls.
// Returns nil when no locks are needed (no writes/barriers or fewer than 2 calls).
func (s *batchLockScheduler) build() []*batchLockTicket {
	if !s.hasWriteOrBarrier || len(s.entries) < 2 {
		return nil
	}
	var tickets []*batchLockTicket
	ensureTicket := func(idx int) *batchLockTicket {
		if tickets == nil {
			tickets = make([]*batchLockTicket, len(s.entries))
		}
		if tickets[idx] == nil {
			tickets[idx] = &batchLockTicket{done: make(chan struct{})}
		}
		return tickets[idx]
	}
	for i := 1; i < len(s.entries); i++ {
		if !s.entries[i].prepared {
			continue
		}
		for j := 0; j < i; j++ {
			if !s.entries[j].prepared {
				continue
			}
			if batchLockConflicts(s.entries[j], s.entries[i]) {
				prev := ensureTicket(j)
				curr := ensureTicket(i)
				curr.deps = append(curr.deps, prev.done)
			}
		}
	}
	return tickets
}

func batchLockConflicts(a, b batchLockEntry) bool {
	if a.barrier || b.barrier {
		return true
	}
	if !a.active || !b.active {
		return false
	}
	if !a.write && !b.write {
		return false
	}
	if a.path == b.path {
		return true
	}
	if a.isDir && pathWithinDir(b.path, a.path) {
		return true
	}
	if b.isDir && pathWithinDir(a.path, b.path) {
		return true
	}
	return false
}

// pathWithinDir reports whether cleaned path target is equal to or nested inside cleaned dir.
func pathWithinDir(target, dir string) bool {
	if target == dir {
		return true
	}
	if strings.HasSuffix(dir, string(filepath.Separator)) {
		return strings.HasPrefix(target, dir)
	}
	return len(target) > len(dir) && strings.HasPrefix(target, dir) && target[len(dir)] == filepath.Separator
}

const maxLockPathSymlinkHops = 40

// canonicalizeLockPath returns a cleaned, absolute, symlink-resolved path when possible.
// If the target path does not yet exist on disk, it follows dangling symlinks (bounded to
// maxLockPathSymlinkHops) and walks up parent directories to resolve the deepest existing
// ancestor so both dangling symlinks and parent-directory symlinks alias properly.
func canonicalizeLockPath(raw string) string {
	if raw == "" {
		return ""
	}
	// Preserve non-local namespaces (such as remote SSH paths prefixed with NUL) without local disk probes.
	if strings.HasPrefix(raw, "\x00") {
		return raw
	}
	cleaned := filepath.Clean(raw)
	// µPi: normalize relative paths to absolute before symlink resolution so relative and
	// absolute references to the same file share one canonical lock key.
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	return canonicalizeLockPathWithHops(cleaned, 0)
}

func canonicalizeLockPathWithHops(cleaned string, hops int) string {
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	cur := cleaned
	var tail []string
	for {
		// µPi: follow dangling symlinks via Lstat+Readlink (bounded by maxLockPathSymlinkHops)
		// so writes through link.txt -> target.txt serialize with writes to target.txt before it exists.
		if hops < maxLockPathSymlinkHops {
			if info, err := os.Lstat(cur); err == nil && info.Mode()&os.ModeSymlink != 0 {
				if linkTarget, err := os.Readlink(cur); err == nil {
					if !filepath.IsAbs(linkTarget) {
						linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
					}
					parts := make([]string, 0, len(tail)+1)
					parts = append(parts, linkTarget)
					for i := len(tail) - 1; i >= 0; i-- {
						parts = append(parts, tail[i])
					}
					next := filepath.Clean(filepath.Join(parts...))
					return canonicalizeLockPathWithHops(next, hops+1)
				}
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}
