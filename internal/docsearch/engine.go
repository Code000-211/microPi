package docsearch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
)

const (
	checkEvery         = 1 * time.Second
	quietBeforeRebuild = 30 * time.Second
	foldMinFiles       = 20
	foldAfter          = 600 * time.Second
	overlayMaxFiles    = 200
	cacheMaxEntries    = 256
	cachePruneAge      = 30 * 24 * time.Hour
	defaultResultsK    = 6
)

func cacheIndexDir() string {
	if d := os.Getenv("DOCSEARCH_CACHE_DIR"); d != "" {
		return d
	}
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "docsearch", "index")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "docsearch", "index")
	}
	return filepath.Join(home, ".cache", "docsearch", "index")
}

// indexCachePath is the file for these roots and extensions: the same configuration shares one, whichever process
// asks (engine.rs index_file hashes the roots and the extensions).
func indexCachePath(roots, extensions []string) string {
	sorted := append([]string(nil), roots...)
	sort.Strings(sorted)
	exts := append([]string(nil), extensions...)
	sort.Strings(exts)
	key := strings.Join(sorted, "\n")
	if extensions != nil {
		key += "\x00" + strings.Join(exts, ",")
	}
	h := sha256.Sum256([]byte(key))
	name := hex.EncodeToString(h[:16]) + ".idx"
	return filepath.Join(cacheIndexDir(), name)
}

func pruneCacheDir() {
	dir := cacheIndexDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-cachePruneAge)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

type indexRef struct {
	idx  *Index
	refs atomic.Int64
}

func newIndexRef(idx *Index) *indexRef {
	if idx == nil {
		return nil
	}
	r := &indexRef{idx: idx}
	r.refs.Store(1)
	return r
}

func (r *indexRef) retain() {
	if r != nil {
		r.refs.Add(1)
	}
}

func (r *indexRef) release() error {
	if r == nil {
		return nil
	}
	if r.refs.Add(-1) == 0 && r.idx != nil {
		return r.idx.Close()
	}
	return nil
}

// View is a snapshot of base index + optional overlay.
type View struct {
	Base       *Index
	Overlay    *Overlay
	Generation uint64
	baseRef    *indexRef
}

func (v *View) release() {
	if v != nil && v.baseRef != nil {
		_ = v.baseRef.release()
	}
}

type resultCacheKey struct {
	gen      uint64
	query    string
	k        int
	prefix   string
	abs      string
	maxChars int
}

// Engine manages background index loading, incremental overlay updates, disk persistence, and search caching.
type Engine struct {
	roots   []string
	idxPath string
	// extensions are the indexed extensions, lowercase without the dot; nil indexes every text file.
	extensions []string
	// µPi: maxFiles caps scanned files per build/refresh (0 defaults to DefaultMaxFiles).
	maxFiles int

	mu         sync.RWMutex
	view       *View
	generation uint64
	lastCheck  time.Time
	lastChange time.Time
	// notified is set by NotifyFileChanged: a change check is due whatever the throttle says, and a view stored by a check or rebuild that
	// began before the notice leaves it due.
	notified bool
	// lastDiff is the change set (relative path, mtime, size of every changed or deleted file) the last check found. A check that finds the
	// same set has nothing new: files that are listed but give no section (blank, binary) would otherwise look changed on every check.
	lastDiff string
	// lastScan is how long the last change check's walk took (refreshThrottle).
	lastScan       atomic.Int64
	building       bool
	rebuildPending bool
	rebuildForce   bool
	refreshing     bool

	readyOnce sync.Once
	readyCh   chan struct{}

	cacheMu sync.Mutex
	cache   map[resultCacheKey]Results
	closed  atomic.Bool
	bgWG    sync.WaitGroup
}

// EngineOptions configures a docsearch Engine with optional custom index path and file cap.
type EngineOptions struct {
	Roots      []string
	Extensions []string
	IdxPath    string
	MaxFiles   int
}

// NewEngine creates and starts a background Engine for the given roots, indexing every text file.
func NewEngine(roots []string) *Engine { return NewEngineWithExtensions(roots, nil) }

// NewEngineWithExtensions creates and starts a background Engine indexing the files with these extensions (nil: every
// text file), as the docsearch addon does for the extensions it is given.
func NewEngineWithExtensions(roots, extensions []string) *Engine {
	return NewEngineWithOptions(EngineOptions{Roots: roots, Extensions: extensions})
}

// NewEngineWithOptions creates and starts a background Engine with explicit options.
// µPi: used by builtin:fastxiv to store its index inside FASTXIV_DATA and allow corpora > 50k files.
func NewEngineWithOptions(opts EngineOptions) *Engine {
	normRoots := make([]string, 0, len(opts.Roots))
	seen := make(map[string]struct{}, len(opts.Roots))
	for _, r := range opts.Roots {
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		if _, ok := seen[abs]; !ok {
			seen[abs] = struct{}{}
			normRoots = append(normRoots, abs)
		}
	}
	exts := normalizeExtensions(opts.Extensions)
	idxPath := opts.IdxPath
	if idxPath == "" {
		idxPath = indexCachePath(normRoots, exts)
	}
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	e := &Engine{
		roots:      normRoots,
		extensions: exts,
		idxPath:    idxPath,
		maxFiles:   maxFiles,
		readyCh:    make(chan struct{}),
		cache:      make(map[resultCacheKey]Results, cacheMaxEntries),
	}
	e.bgWG.Add(1)
	go func() {
		defer e.bgWG.Done()
		e.initBuildOrLoad()
	}()
	return e
}

func (e *Engine) markReady() {
	e.readyOnce.Do(func() {
		close(e.readyCh)
	})
}

// WaitReady blocks until the initial index is ready or ctx is canceled.
func (e *Engine) WaitReady(ctx context.Context) bool {
	select {
	case <-e.readyCh:
		return true
	case <-ctx.Done():
		return false
	}
}

// CurrentView returns the current View (nil if still building).
func (e *Engine) CurrentView() *View {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.view
}

func (e *Engine) acquireView() *View {
	e.mu.RLock()
	v := e.view
	if v != nil && v.baseRef != nil {
		v.baseRef.retain()
	}
	e.mu.RUnlock()
	return v
}

// startBg runs fn in a goroutine tracked by bgWG unless the engine is already closed.
// µPi: holding mu across the closed check and bgWG.Add(1) prevents Add from racing with Close's Wait.
func (e *Engine) startBg(fn func()) bool {
	e.mu.Lock()
	if e.closed.Load() {
		e.mu.Unlock()
		return false
	}
	e.bgWG.Add(1)
	e.mu.Unlock()
	go func() {
		defer e.bgWG.Done()
		fn()
	}()
	return true
}

// Close releases mmap resources.
func (e *Engine) Close() error {
	e.mu.Lock()
	e.closed.Store(true)
	e.mu.Unlock()
	e.bgWG.Wait()
	e.mu.Lock()
	v := e.view
	e.view = nil
	e.mu.Unlock()
	if v != nil && v.baseRef != nil {
		return v.baseRef.release()
	}
	return nil
}

func (e *Engine) initBuildOrLoad() {
	defer e.markReady()
	if len(e.roots) == 0 || e.closed.Load() {
		return
	}
	// Close waits for it too, so nothing writes to the cache directory after the engine is closed.
	e.startBg(pruneCacheDir)

	if idx, err := Load(e.idxPath, e.roots); err == nil {
		e.setView(idx, nil)
	} else {
		e.rebuildSync(false)
	}
	// µPi: if NotifyFileChanged arrived during the initial build/load, kick off an eager refresh now that the view is ready.
	e.mu.RLock()
	notified := e.notified && e.view != nil && e.view.Base != nil
	e.mu.RUnlock()
	if notified {
		e.MaybeRefreshAsync()
	}
}

// sameBaseFiles reports whether two base indexes cover the exact same indexed file table
// (paths, mtimes, and sizes). When a rebuild skips unindexable files, the new base has the
// same file table as the old one so lastDiff must be kept to prevent repeated rebuilds;
// when the indexed file table actually changed, lastDiff is stale and must be cleared.
func sameBaseFiles(a, b *Index) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	n := a.Files.Len()
	if n != b.Files.Len() ||
		!slices.Equal(a.FileMtimes, b.FileMtimes) ||
		!slices.Equal(a.FileSizes, b.FileSizes) {
		return false
	}
	if n == 0 {
		return true
	}
	return slices.Equal(a.Files.Offsets, b.Files.Offsets) &&
		bytes.Equal(a.Files.Data, b.Files.Data)
}

// overlayHasContent reports whether ov carries any indexed sections, deletions, or base exclusions.
// An overlay built solely for unindexable (blank/binary) files has none of these, so a same-base
// rebuild can safely keep lastDiff to avoid rebuilding on every check.
func overlayHasContent(ov *Overlay) bool {
	if ov == nil {
		return false
	}
	return (ov.Index != nil && ov.Index.NumSections() > 0) ||
		len(ov.DeletedRels) > 0 ||
		slices.Contains(ov.Excluded, true)
}

func (e *Engine) setView(base *Index, ov *Overlay) {
	e.mu.Lock()
	old := e.view
	e.generation++
	var ref *indexRef
	if old != nil && old.Base == base && old.baseRef != nil {
		ref = old.baseRef
		ref.retain()
	} else {
		ref = newIndexRef(base)
	}
	e.view = &View{
		Base:       base,
		Overlay:    ov,
		Generation: e.generation,
		baseRef:    ref,
	}
	if ov == nil && old != nil && (!sameBaseFiles(old.Base, base) || overlayHasContent(old.Overlay) || strings.Contains(e.lastDiff, "\x00deleted")) {
		// µPi: clear lastDiff when a rebuild installs a base with a different indexed file table,
		// discards a non-empty overlay, or had a pending deletion signature, so a later matching
		// change or deletion cannot be silenced by a stale signature. Skipped blank/binary files
		// produce an empty overlay and identical base file table, preserving lastDiff.
		e.lastDiff = ""
	}
	if !e.notified {
		e.lastCheck = time.Now()
	}
	e.mu.Unlock()

	if old != nil && old.baseRef != nil {
		_ = old.baseRef.release()
	}
	e.cacheMu.Lock()
	clear(e.cache)
	e.cacheMu.Unlock()
}

// setViewOnBase is setView for a view computed on base: it is stored only while base is still the current view's base, so a check that
// read an older base does not put it back over a rebuild that replaced it meanwhile.
// µPi: check closed, e.view.Base == base, and e.building atomically under a single write lock so concurrent Rebuild/Close
// cannot interleave, allocate a duplicate indexRef, overwrite a newer or closed view, or lose an overlay update against
// an in-flight or just-completed rebuild. Returns applied (view updated) and needRebuild (stale base replaced while idle).
func (e *Engine) setViewOnBase(base *Index, ov *Overlay) (applied, needRebuild bool) {
	e.mu.Lock()
	if e.closed.Load() || e.view == nil || e.view.Base == nil {
		e.mu.Unlock()
		return false, false
	}
	if e.view.Base != base {
		e.lastDiff = ""
		if e.building {
			e.rebuildPending = true
		} else {
			needRebuild = true
		}
		e.mu.Unlock()
		return false, needRebuild
	}
	old := e.view
	e.generation++
	ref := old.baseRef
	if ref != nil {
		ref.retain()
	}
	e.view = &View{
		Base:       base,
		Overlay:    ov,
		Generation: e.generation,
		baseRef:    ref,
	}
	if e.building {
		// µPi: an in-flight rebuild will replace this view with setView(newBase, nil) when it completes;
		// queue one final rebuild against the settled disk state so this overlay update is not lost.
		e.rebuildPending = true
	}
	if !e.notified {
		e.lastCheck = time.Now()
	}
	e.mu.Unlock()

	if old.baseRef != nil {
		_ = old.baseRef.release()
	}
	e.cacheMu.Lock()
	clear(e.cache)
	e.cacheMu.Unlock()
	return true, false
}

// goRebuild runs rebuildSync in the background; Close waits for it.
func (e *Engine) goRebuild(forceSave bool) {
	e.startBg(func() {
		e.rebuildSync(forceSave)
	})
}

// Rebuild triggers an asynchronous full rebuild.
func (e *Engine) Rebuild() {
	// µPi: clear lastDiff so an explicit rebuild never leaves a stale diff signature
	// that would silence a later matching change or deletion.
	e.mu.Lock()
	e.lastDiff = ""
	e.mu.Unlock()
	e.goRebuild(true)
}

func (e *Engine) rebuildSync(forceSave bool) {
	e.mu.Lock()
	if e.building {
		// µPi: coalesce concurrent rebuild requests so back-to-back writes during a fast rebuild are not dropped.
		e.rebuildPending = true
		if forceSave {
			e.rebuildForce = true
		}
		e.mu.Unlock()
		return
	}
	e.building = true
	e.mu.Unlock()

	holding := true
	defer func() {
		if holding {
			e.mu.Lock()
			e.building = false
			e.rebuildPending = false
			e.rebuildForce = false
			e.mu.Unlock()
		}
	}()

	for {
		idx, err := Build(Config{Roots: e.roots, Extensions: e.extensions, MaxFiles: e.maxFiles})
		if err == nil && !e.closed.Load() {
			if idx.BuildMs >= 100 || forceSave {
				e.saveWithLock(idx)
			}
			e.setView(idx, nil)
		}
		e.mu.Lock()
		if !e.rebuildPending || e.closed.Load() {
			e.building = false
			e.rebuildPending = false
			e.rebuildForce = false
			holding = false
			e.mu.Unlock()
			return
		}
		forceSave = forceSave || e.rebuildForce
		e.rebuildPending = false
		e.rebuildForce = false
		e.mu.Unlock()
	}
}

func (e *Engine) saveWithLock(idx *Index) {
	if e.idxPath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.idxPath), 0o755)
	fl := flock.New(e.idxPath + ".lock")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	locked, err := fl.TryLockContext(ctx, 20*time.Millisecond)
	if err != nil || !locked {
		return
	}
	defer func() { _ = fl.Unlock() }()
	_ = idx.Save(e.idxPath)
}

// MaybeRefresh checks for file changes (throttled to 1s or 5*buildMs for in-memory indexes)
// and updates the Overlay or triggers a background fold/rebuild.
func (e *Engine) MaybeRefresh() {
	if e.closed.Load() {
		return
	}
	// The view is retained while the check reads its base: a rebuild that replaces it meanwhile must not unmap it underneath.
	v := e.acquireView()
	defer v.release()
	if v == nil || v.Base == nil || !e.checkDue() {
		return
	}
	now := time.Now()
	e.mu.Lock()
	e.lastCheck = now
	e.notified = false
	e.mu.Unlock()

	scanStart := time.Now()
	files, err := ScanExtensions(e.roots, e.extensions, DefaultMaxFileBytes, e.maxFiles)
	e.lastScan.Store(int64(time.Since(scanStart)))
	if err != nil {
		return
	}
	changed, deleted := v.Base.Diff(files)
	if len(changed) == 0 && len(deleted) == 0 {
		e.mu.Lock()
		if e.closed.Load() || e.view == nil || e.view.Base == nil {
			e.mu.Unlock()
			return
		}
		e.lastDiff = ""
		needRebuild := false
		if e.building {
			// µPi: an in-flight rebuild may have already scanned a file that was just deleted or reverted;
			// queue one final rebuild against the settled disk state.
			e.rebuildPending = true
		} else if e.view.Base != v.Base {
			// µPi: a rebuild finished and replaced v.Base while we scanned the settled disk;
			// trigger one rebuild so the newly installed base cannot retain stale files.
			needRebuild = true
		}
		e.mu.Unlock()
		if needRebuild {
			e.goRebuild(false)
			return
		}
		if v.Overlay != nil {
			if _, needRebuild := e.setViewOnBase(v.Base, nil); needRebuild {
				e.goRebuild(false)
			}
		}
		return
	}

	diff := diffSignature(changed, deleted)
	e.mu.Lock()
	if e.closed.Load() || e.view == nil || e.view.Base == nil {
		e.mu.Unlock()
		return
	}
	if e.view.Base != v.Base {
		// µPi: a rebuild replaced v.Base while we scanned disk; do not record a diff computed
		// against the obsolete base. Queue or trigger one rebuild over the settled disk state.
		e.lastDiff = ""
		needRebuild := false
		if e.building {
			e.rebuildPending = true
		} else {
			needRebuild = true
		}
		e.mu.Unlock()
		if needRebuild {
			e.goRebuild(false)
		}
		return
	}
	unchanged := diff == e.lastDiff
	lastChange := e.lastChange
	if unchanged {
		if e.building {
			// µPi: an in-flight rebuild may have scanned an intermediate state before disk settled back
			// to lastDiff; queue one final rebuild against the settled disk state.
			e.rebuildPending = true
		}
	} else {
		e.lastDiff = diff
		e.lastChange = now
		lastChange = now
	}
	e.mu.Unlock()

	if unchanged {
		// Nothing changed since the last check: the view is current. An overlay that has been quiet long enough is folded into a rebuild.
		if ov := v.Overlay; ov != nil && now.Sub(lastChange) >= quietBeforeRebuild &&
			(ov.FileCount >= foldMinFiles || now.Sub(ov.CreatedAt) >= foldAfter) {
			e.goRebuild(true)
		}
		return
	}

	totalDelta := len(changed) + len(deleted)
	_, statErr := os.Stat(e.idxPath)
	idxMissing := statErr != nil

	if v.Base.BuildMs < 100 || idxMissing || totalDelta > overlayMaxFiles {
		e.goRebuild(false)
		return
	}

	ov := BuildOverlay(v.Base, changed, deleted, DefaultMaxFileBytes)
	if v.Overlay != nil {
		// The overlay's age is the age of the oldest change it holds (foldAfter).
		ov.CreatedAt = v.Overlay.CreatedAt
	}
	if _, needRebuild := e.setViewOnBase(v.Base, ov); needRebuild {
		e.goRebuild(false)
	}
}

// diffSignature identifies a change set by every changed file's path, mtime and size and every deleted file's path.
func diffSignature(changed []FileMeta, deleted []string) string {
	parts := make([]string, 0, len(changed)+len(deleted))
	for _, f := range changed {
		parts = append(parts, f.Rel+"\x00"+strconv.FormatInt(f.MtimeNanos, 10)+"\x00"+strconv.FormatInt(f.Size, 10))
	}
	for _, rel := range deleted {
		parts = append(parts, rel+"\x00deleted")
	}
	slices.Sort(parts)
	return strings.Join(parts, "\x01")
}

// checkDue reports whether a change check is due: a file was reported changed (NotifyFileChanged), or the throttle has passed since the
// last check.
func (e *Engine) checkDue() bool {
	e.mu.RLock()
	lastCheck, notified := e.lastCheck, e.notified
	e.mu.RUnlock()
	return notified || time.Since(lastCheck) >= e.refreshThrottle()
}

// refreshThrottle is how long a change check waits after the last one: checkEvery, or five times the last check's walk when that is
// longer, so checking a large tree takes at most about a fifth of a CPU while the agent searches.
func (e *Engine) refreshThrottle() time.Duration {
	return max(checkEvery, 5*time.Duration(e.lastScan.Load()))
}

// MaybeRefreshAsync triggers MaybeRefresh in the background if the throttle window has elapsed or a write was notified.
func (e *Engine) MaybeRefreshAsync() {
	e.mu.Lock()
	if e.closed.Load() || e.view == nil || e.view.Base == nil || e.refreshing {
		e.mu.Unlock()
		return
	}
	if !e.notified && time.Since(e.lastCheck) < e.refreshThrottle() {
		e.mu.Unlock()
		return
	}
	e.refreshing = true
	e.bgWG.Add(1)
	e.mu.Unlock()

	go func() {
		defer e.bgWG.Done()
		holding := true
		defer func() {
			if holding {
				e.mu.Lock()
				e.refreshing = false
				e.mu.Unlock()
			}
		}()
		for {
			e.MaybeRefresh()
			// µPi: if another NotifyFileChanged arrived while this refresh ran, re-run so back-to-back writes stay fresh.
			// Safe against spinning: MaybeRefresh clears e.notified unconditionally whenever !closed && view.Base != nil && checkDue().
			e.mu.Lock()
			if e.closed.Load() || !e.notified || e.view == nil || e.view.Base == nil {
				e.refreshing = false
				holding = false
				e.mu.Unlock()
				return
			}
			e.mu.Unlock()
		}
	}()
}

// Search waits up to waitDur for the initial build (respecting ctx), triggers async refresh if needed, and executes the query.
func (e *Engine) Search(ctx context.Context, query string, opts SearchOpts, waitDur time.Duration) (Results, bool) {
	if waitDur > 0 {
		wCtx, cancel := context.WithTimeout(ctx, waitDur)
		e.WaitReady(wCtx)
		cancel()
	}
	if e.CurrentView() == nil {
		return Results{}, false
	}
	e.MaybeRefreshAsync()
	v := e.acquireView()
	if v == nil || v.Base == nil {
		v.release()
		return Results{}, false
	}
	defer v.release()

	k := opts.K
	if k <= 0 {
		k = defaultResultsK
	}
	key := resultCacheKey{
		gen:      v.Generation,
		query:    query,
		k:        k,
		prefix:   opts.PathPrefix,
		abs:      opts.AbsPathPrefix,
		maxChars: opts.MaxChars,
	}

	e.cacheMu.Lock()
	if cached, ok := e.cache[key]; ok {
		e.cacheMu.Unlock()
		return cached, true
	}
	e.cacheMu.Unlock()

	res := SearchCombined(v.Base, v.Overlay, query, opts)

	e.cacheMu.Lock()
	if len(e.cache) >= cacheMaxEntries {
		clear(e.cache)
	}
	e.cache[key] = res
	e.cacheMu.Unlock()

	return res, true
}

// Stats returns current index statistics.
type Stats struct {
	Ready    bool
	Files    int
	Sections int
	Entities int
	BuildMs  uint64
	Roots    []string
}

// Stats returns a snapshot of engine metrics.
func (e *Engine) Stats() Stats {
	v := e.CurrentView()
	if v == nil || v.Base == nil {
		return Stats{Ready: false, Roots: append([]string(nil), e.roots...)}
	}
	return Stats{
		Ready:    true,
		Files:    v.Base.NumFiles(),
		Sections: v.Base.NumSections(),
		Entities: v.Base.NumEntities(),
		BuildMs:  v.Base.BuildMs,
		Roots:    append([]string(nil), e.roots...),
	}
}
