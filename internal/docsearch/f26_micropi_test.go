package docsearch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: guards eager async refresh on NotifyFileChanged across fast-rebuild, overlay, out-of-root isolation,
// overlapping engines, back-to-back writes, and concurrent NotifyFileChanged/Search/Close under -race.
func TestNotifyFileChangedTriggersEagerAsyncRefresh(t *testing.T) {
	t.Run("fast rebuild refreshes before first search", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		if err := os.WriteFile(filepath.Join(dir, "init.go"), []byte("package p\nfunc InitialFunc() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		eng := NewEngine([]string{dir})
		enginesMu.Lock()
		engines["eager-fast"] = eng
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !eng.WaitReady(ctx) {
			t.Fatal("engine did not become ready")
		}
		eng.bgWG.Wait()
		genBefore := eng.CurrentView().Generation

		// Set a long throttle window so only NotifyFileChanged can trigger the refresh.
		eng.lastScan.Store(int64(10 * time.Second))
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.mu.Unlock()

		newFile := filepath.Join(dir, "eager.go")
		if err := os.WriteFile(newFile, []byte("package p\nfunc UniqueEagerToken() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(newFile)
		eng.bgWG.Wait()

		if gotGen := eng.CurrentView().Generation; gotGen <= genBefore {
			t.Fatalf("expected generation to advance after NotifyFileChanged: before=%d after=%d", genBefore, gotGen)
		}
		res, ok := eng.Search(ctx, "UniqueEagerToken", SearchOpts{K: 5}, 0)
		if !ok || len(res.Hits) == 0 || res.Hits[0].Path != "eager.go" {
			t.Fatalf("expected first Search after NotifyFileChanged to find eager.go, got ok=%v hits=%+v", ok, res.Hits)
		}
	})

	t.Run("overlay path refreshes eagerly and exposes overlay entities", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
		t.Cleanup(closeSharedEngines)

		if err := os.WriteFile(filepath.Join(dir, "base.go"), []byte("package p\nfunc BaseFunc() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		idx, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		idx.BuildMs = 150

		eng := &Engine{
			roots:   []string{dir},
			idxPath: filepath.Join(cacheDir, "overlay-eager.idx"),
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		if err := idx.Save(eng.idxPath); err != nil {
			t.Fatal(err)
		}
		eng.setView(idx, nil)
		eng.markReady()

		enginesMu.Lock()
		engines["eager-overlay"] = eng
		enginesMu.Unlock()

		eng.lastScan.Store(int64(10 * time.Second))
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.mu.Unlock()

		ovFile := filepath.Join(dir, "ov_eager.go")
		if err := os.WriteFile(ovFile, []byte("package p\nfunc OverlayEagerSymbol() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(ovFile)
		eng.bgWG.Wait()

		v := eng.CurrentView()
		if v == nil || v.Overlay == nil {
			t.Fatalf("expected overlay to be populated eagerly after NotifyFileChanged, view=%+v", v)
		}
		res, ok := eng.Search(context.Background(), "OverlayEagerSymbol", SearchOpts{K: 5}, 0)
		if !ok || len(res.Hits) == 0 || res.Hits[0].Path != "ov_eager.go" {
			t.Fatalf("expected ov_eager.go hit on first search, got ok=%v hits=%+v", ok, res.Hits)
		}
		if !slices.Contains(res.Entities, "overlayeagersymbol") {
			t.Fatalf("expected overlayeagersymbol in Entities, got %v", res.Entities)
		}
	})

	t.Run("out-of-root notification does not refresh engine", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package p\nfunc StayStill() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		eng := NewEngine([]string{dir})
		enginesMu.Lock()
		engines["eager-outside"] = eng
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !eng.WaitReady(ctx) {
			t.Fatal("engine did not become ready")
		}
		eng.bgWG.Wait()
		genBefore := eng.CurrentView().Generation

		eng.lastScan.Store(int64(10 * time.Second))
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.notified = false
		eng.mu.Unlock()

		outFile := filepath.Join(outside, "other.go")
		if err := os.WriteFile(outFile, []byte("package p\nfunc OutsideToken() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(outFile)
		eng.bgWG.Wait()

		eng.mu.RLock()
		notified := eng.notified
		eng.mu.RUnlock()
		if notified || eng.CurrentView().Generation != genBefore {
			t.Fatalf("outside write affected engine: notified=%v gen=%d want %d", notified, eng.CurrentView().Generation, genBefore)
		}
	})

	t.Run("overlapping engines both refresh on write", func(t *testing.T) {
		parent := t.TempDir()
		child := filepath.Join(parent, "sub")
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		if err := os.WriteFile(filepath.Join(child, "seed.go"), []byte("package p\nfunc SeedFunc() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		engParent := NewEngine([]string{parent})
		engChild := NewEngine([]string{child})
		enginesMu.Lock()
		engines["overlap-parent"] = engParent
		engines["overlap-child"] = engChild
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !engParent.WaitReady(ctx) || !engChild.WaitReady(ctx) {
			t.Fatal("engines did not become ready")
		}
		engParent.bgWG.Wait()
		engChild.bgWG.Wait()

		for _, eng := range []*Engine{engParent, engChild} {
			eng.lastScan.Store(int64(10 * time.Second))
			eng.mu.Lock()
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
		}

		target := filepath.Join(child, "shared.go")
		if err := os.WriteFile(target, []byte("package p\nfunc OverlapRefreshToken() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(target)
		engParent.bgWG.Wait()
		engChild.bgWG.Wait()

		for name, eng := range map[string]*Engine{"parent": engParent, "child": engChild} {
			res, ok := eng.Search(ctx, "OverlapRefreshToken", SearchOpts{K: 5}, 0)
			if !ok || len(res.Hits) == 0 {
				t.Fatalf("%s engine missed OverlapRefreshToken after eager refresh", name)
			}
		}
	})

	t.Run("back-to-back writes do not drop later notifications", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		if err := os.WriteFile(filepath.Join(dir, "seed.go"), []byte("package p\nfunc SeedBurst() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		eng := NewEngine([]string{dir})
		enginesMu.Lock()
		engines["burst"] = eng
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !eng.WaitReady(ctx) {
			t.Fatal("engine did not become ready")
		}
		eng.bgWG.Wait()

		eng.lastScan.Store(int64(10 * time.Second))
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.mu.Unlock()

		const count = 5
		for i := range count {
			p := filepath.Join(dir, fmt.Sprintf("burst_%d.go", i))
			body := fmt.Sprintf("package p\nfunc BurstWriteToken%d() {}\n", i)
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(p)
		}
		eng.bgWG.Wait()

		for i := range count {
			tok := fmt.Sprintf("BurstWriteToken%d", i)
			res, ok := eng.Search(ctx, tok, SearchOpts{K: 5}, 0)
			if !ok || len(res.Hits) == 0 {
				t.Fatalf("missing %s after back-to-back NotifyFileChanged writes", tok)
			}
		}
	})

	t.Run("concurrent NotifyFileChanged Search and Close are race-free", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		target := filepath.Join(dir, "churn.go")
		if err := os.WriteFile(target, []byte("package p\nfunc ChurnToken() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		for iter := range 20 {
			eng := NewEngine([]string{dir})
			key := fmt.Sprintf("stress-%d", iter)
			enginesMu.Lock()
			engines[key] = eng
			enginesMu.Unlock()

			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				for range 5 {
					NotifyFileChanged(target)
				}
			}()
			go func() {
				defer wg.Done()
				for range 5 {
					_, _ = eng.Search(context.Background(), "ChurnToken", SearchOpts{K: 3}, 0)
				}
			}()
			go func() {
				defer wg.Done()
				_ = eng.Close()
			}()
			wg.Wait()
			enginesMu.Lock()
			delete(engines, key)
			enginesMu.Unlock()
		}
	})
}

// µPi: guards dot-qualified symbol lookup in searchSingle, interior-dot looksLikeName,
// and 5-byte UTF-8 merged separator slicing in extractDefSymbol across Go, Python, and Rust.
func TestDotQualifiedDefinitionBoostAndLooksLikeName(t *testing.T) {
	for _, tc := range []struct {
		word string
		want bool
	}{
		{"Type.Method", true},
		{"pkg.Func", true},
		{"foo.bar", true},
		{"a.b.c", true},
		{"Foo::Bar.baz", true},
		{"foo.bar::baz", true},
		{"std::vec.push", true},
		{"pkg.Type::Method", true},
		{"snake_case", true},
		{"camelCase", true},
		{"v2", true},
		{"plain", false},
		{".hidden", false},
		{"end.", false},
		{"...", false},
		{".a.", false},
		{"", false},
	} {
		if got := looksLikeName(tc.word); got != tc.want {
			t.Errorf("looksLikeName(%q) = %v, want %v", tc.word, got, tc.want)
		}
	}

	for _, tc := range []struct {
		heading string
		want    string
	}{
		{"Widget.Render", "render"},
		{"Pool › allocate_slot", "allocate_slot"},
		{"Box › open_box", "open_box"},
		{"Client › connect", "connect"},
		{"std::vec::push_back", "push_back"},
	} {
		if got := extractDefSymbol(tc.heading); got != tc.want {
			t.Errorf("extractDefSymbol(%q) = %q, want %q", tc.heading, got, tc.want)
		}
	}

	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("widget.go", `package p

type Widget struct {
	Name string
}

func (w *Widget) RenderPanel() string {
	return w.Name
}

func HelperFunc() int {
	return 1
}

type Foo struct{}

func (f *Foo) barmethod() int {
	return 2
}
`)
	write("box.py", `class Box:
    def open_box(self):
        return True
`)
	write("pool.rs", `pub struct Pool {
    size: usize,
}

impl Pool {
    pub fn allocate_slot(&self) -> usize {
        self.size
    }
}
`)
	// Heavy prose doc repeating every qualified name so BM25 favors the doc unless +1.0 DefMap boost applies.
	write("docs/guide.md", `# Guide
How does Widget.RenderPanel work? Widget.RenderPanel Widget.RenderPanel Widget.RenderPanel Widget.RenderPanel.
How does pkg.HelperFunc work? pkg.HelperFunc pkg.HelperFunc pkg.HelperFunc pkg.HelperFunc.
How does foo.barmethod work? foo.barmethod foo.barmethod Foo::Bar.barmethod foo.bar::barmethod.
How does Box.open_box work? Box.open_box Box.open_box Box.open_box Box.open_box.
How does Pool.allocate_slot work? Pool.allocate_slot Pool.allocate_slot Pool.allocate_slot Pool.allocate_slot.
How does main.go work. Check 3.14 and .hidden values here.
`)

	idx, err := Build(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		query    string
		wantPath string
	}{
		{"Widget.RenderPanel", "widget.go"},
		{"pkg.HelperFunc", "widget.go"},
		{"foo.barmethod", "widget.go"},
		{"Foo::Bar.barmethod", "widget.go"},
		{"foo.bar::barmethod", "widget.go"},
		{"Box.open_box", "box.py"},
		{"Pool.allocate_slot", "pool.rs"},
		{"how does Widget.RenderPanel work", "widget.go"},
		{"how does pkg.HelperFunc work", "widget.go"},
		{"how does foo.barmethod work", "widget.go"},
		{"how does Box.open_box work", "box.py"},
		{"how does Pool.allocate_slot work", "pool.rs"},
	} {
		res := idx.Search(tc.query, SearchOpts{K: 5})
		if len(res.Hits) == 0 {
			t.Fatalf("query %q returned no hits", tc.query)
		}
		if res.Hits[0].Path != tc.wantPath {
			t.Errorf("query %q: top hit = %s (%s, score=%.3f), want %s; hits=%+v",
				tc.query, res.Hits[0].Path, res.Hits[0].Heading, res.Hits[0].Score, tc.wantPath, res.Hits)
		}
	}

	// Non-definition dot forms (short file extensions, numbers, leading/trailing dots) must not appear in DefMap.
	for _, bogus := range []string{"go", "14", "hidden", "work"} {
		if _, ok := idx.DefMap.Lookup(bogus); ok {
			t.Errorf("unexpected DefMap entry for %q", bogus)
		}
	}
	for _, q := range []string{"how does main.go work.", "check 3.14", "check .hidden"} {
		res := idx.Search(q, SearchOpts{K: 5})
		if len(res.Hits) == 0 || res.Hits[0].Path != "docs/guide.md" {
			t.Errorf("query %q: expected docs/guide.md top hit, got %+v", q, res.Hits)
		}
	}
}

// µPi: guards merging deduplicated overlay entities into Results.Entities and ExecuteTool output.
func TestSearchCombinedIncludesDeduplicatedOverlayEntities(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("base.go", `package p

func BaseOnlySymbol() int { return 1 }
func SharedSymbol() int { return 2 }
`)
	base, err := Build(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}

	// Modify base.go (still referencing SharedSymbol) and add overlay.go with OverlayOnlySymbol.
	later := time.Now().Add(2 * time.Second)
	write("base.go", `package p

func BaseOnlySymbol() int { return 1 }
func SharedSymbol() int { return 200 }
`)
	_ = os.Chtimes(filepath.Join(dir, "base.go"), later, later)
	write("overlay.go", `package p

func OverlayOnlySymbol() int { return 3 }
`)
	scanned, err := Scan([]string{dir}, DefaultMaxFileBytes, DefaultMaxFiles)
	if err != nil {
		t.Fatal(err)
	}
	changed, deleted := base.Diff(scanned)
	ov := BuildOverlay(base, changed, deleted, DefaultMaxFileBytes)

	// 1. Overlay-only entity must appear in Results.Entities.
	resOnly := SearchCombined(base, ov, "OverlayOnlySymbol", SearchOpts{K: 5})
	if !slices.Equal(resOnly.Entities, []string{"overlayonlysymbol"}) {
		t.Fatalf("overlay-only Entities = %v, want [overlayonlysymbol]", resOnly.Entities)
	}

	// 2. Mixed base + overlay query preserves base entity order and deduplicates shared entities.
	resMixed := SearchCombined(base, ov, "BaseOnlySymbol SharedSymbol OverlayOnlySymbol", SearchOpts{K: 5})
	wantEnts := []string{"baseonlysymbol", "sharedsymbol", "overlayonlysymbol"}
	if !slices.Equal(resMixed.Entities, wantEnts) {
		t.Fatalf("mixed Entities = %v, want %v", resMixed.Entities, wantEnts)
	}

	// 3. ExecuteTool integration: header "; names: ..." and Details["entities"] include overlay entities.
	toolDir := t.TempDir()
	cacheDir := t.TempDir()
	t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	t.Setenv("PI_DOCSEARCH", "")
	t.Cleanup(closeSharedEngines)

	if err := os.WriteFile(filepath.Join(toolDir, "base.go"), []byte("package p\nfunc SharedSymbol() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := OpenProject(toolDir)
	if p.Engine == nil {
		t.Fatal("OpenProject returned nil Engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !p.Engine.WaitReady(ctx) {
		t.Fatal("engine did not become ready")
	}
	p.Engine.bgWG.Wait()

	// Persist base with BuildMs >= 100 so MaybeRefresh builds an overlay instead of a full rebuild.
	baseIdx := p.Engine.CurrentView().Base
	baseIdx.BuildMs = 150
	if err := baseIdx.Save(p.Engine.idxPath); err != nil {
		t.Fatal(err)
	}
	ovPath := filepath.Join(toolDir, "overlay.go")
	if err := os.WriteFile(ovPath, []byte("package p\nfunc OverlayOnlySymbol() int { return 3 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	NotifyFileChanged(ovPath)
	p.Engine.bgWG.Wait()

	toolRes, err := ExecuteTool(ctx, toolDir, ToolParams{Query: "SharedSymbol OverlayOnlySymbol"})
	if err != nil {
		t.Fatalf("ExecuteTool: %v", err)
	}
	text := toolRes.Content[0].(ai.TextContent).Text
	if !strings.Contains(text, "; names: sharedsymbol, overlayonlysymbol") {
		t.Fatalf("ExecuteTool output header missing overlay entity:\n%s", text)
	}
	det, ok := toolRes.Details.(map[string]any)
	if !ok {
		t.Fatalf("Details = %T, want map[string]any", toolRes.Details)
	}
	gotDetEnts, ok := det["entities"].([]string)
	if !ok || !slices.Equal(gotDetEnts, []string{"sharedsymbol", "overlayonlysymbol"}) {
		t.Fatalf("Details[entities] = %#v, want [sharedsymbol overlayonlysymbol]", det["entities"])
	}
}

// µPi: guards fast-rebuild create-then-delete race while e.building == true so deleting a newly created
// file mid-rebuild queues one final rebuild against the settled disk state and never leaves ghost hits.
func TestNotifyFileChangedFastRebuildCreateThenDeleteWhileBuilding(t *testing.T) {
	t.Run("live concurrent create-then-delete while fast rebuild is building", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		// Size the fixture so Build takes ~20-45ms (fast-rebuild path, long enough for preemption during e.building).
		for i := range 120 {
			p := filepath.Join(dir, fmt.Sprintf("seed_%03d.go", i))
			var b strings.Builder
			fmt.Fprintf(&b, "package p\n")
			for j := range 6 {
				fmt.Fprintf(&b, "// Seed helper %d part %d handles fixture work.\nfunc SeedFixtureFn%03dPart%d(x int) int { return x + %d }\n", i, j, i, j, i+j)
			}
			if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		eng := NewEngine([]string{dir})
		enginesMu.Lock()
		engines["fast-create-delete"] = eng
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if !eng.WaitReady(ctx) {
			t.Fatal("engine did not become ready")
		}
		eng.bgWG.Wait()
		// Ensure no persisted index file triggers overlay mode even on a slower host.
		_ = os.Remove(eng.idxPath)

		words := []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot", "Golf", "Hotel"}
		caughtBuilding := 0
		for i, w := range words {
			eng.lastScan.Store(int64(10 * time.Second))
			eng.mu.Lock()
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
			genBefore := eng.CurrentView().Generation

			tok := "EphemeralGhost" + w
			ephemeral := filepath.Join(dir, fmt.Sprintf("ephemeral_%d.go", i))
			if err := os.WriteFile(ephemeral, []byte("package p\nfunc "+tok+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(ephemeral)

			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				eng.mu.RLock()
				b := eng.building
				eng.mu.RUnlock()
				if b {
					caughtBuilding++
					break
				}
				if eng.CurrentView().Generation > genBefore {
					break
				}
				time.Sleep(time.Millisecond)
			}

			if err := os.Remove(ephemeral); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(ephemeral)
			eng.bgWG.Wait()

			res, ok := eng.Search(ctx, tok, SearchOpts{K: 5}, 0)
			if !ok {
				t.Fatalf("iter %d: Search returned ok=false", i)
			}
			for _, h := range res.Hits {
				if h.Path == filepath.Base(ephemeral) {
					t.Fatalf("iter %d (caughtBuilding=%d): deleted file %s remained in index: hits=%+v", i, caughtBuilding, h.Path, res.Hits)
				}
			}
		}
		if caughtBuilding == 0 {
			t.Fatalf("test never observed e.building==true across %d iterations", len(words))
		}
		t.Logf("caught e.building==true in %d/%d iterations", caughtBuilding, len(words))
	})

	t.Run("MaybeRefresh empty diff queues rebuildPending while e.building is true", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "base.go"), []byte("package p\nfunc BaseSettled() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		idx, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		eng := &Engine{
			roots:   []string{dir},
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		eng.setView(idx, nil)
		eng.markReady()

		eng.mu.Lock()
		eng.building = true
		eng.notified = true
		eng.lastDiff = "ephemeral.go\x001\x0010"
		eng.mu.Unlock()

		eng.MaybeRefresh()

		eng.mu.RLock()
		pending := eng.rebuildPending
		lastDiff := eng.lastDiff
		eng.mu.RUnlock()
		if !pending || lastDiff != "" {
			t.Fatalf("after empty-diff MaybeRefresh while building: rebuildPending=%v lastDiff=%q, want true / \"\"", pending, lastDiff)
		}
	})
}

// µPi: guards that Rebuild() and base-file-changing rebuilds clear stale e.lastDiff so a subsequent
// matching delete + NotifyFileChanged is never silently dropped (both fast-rebuild and overlay modes).
func TestRebuildClearsStaleLastDiffBeforeSubsequentDelete(t *testing.T) {
	t.Run("fast rebuild cycle delete -> restore + Rebuild -> delete", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", t.TempDir())
		t.Cleanup(closeSharedEngines)

		keepPath := filepath.Join(dir, "keep.go")
		flakyPath := filepath.Join(dir, "flaky.go")
		flakyBody := []byte("package p\nfunc ZflakyGoneTwo() {}\n")
		if err := os.WriteFile(keepPath, []byte("package p\nfunc ZkeepBase() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flakyPath, flakyBody, 0o600); err != nil {
			t.Fatal(err)
		}

		eng := NewEngine([]string{dir})
		enginesMu.Lock()
		engines["stale-lastdiff-fast"] = eng
		enginesMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !eng.WaitReady(ctx) {
			t.Fatal("engine did not become ready")
		}
		eng.bgWG.Wait()

		freezeThrottle := func() {
			eng.lastScan.Store(int64(10 * time.Second))
			eng.mu.Lock()
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
		}

		// Step 1: delete flaky.go + NotifyFileChanged -> gone from index.
		freezeThrottle()
		if err := os.Remove(flakyPath); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(flakyPath)
		eng.bgWG.Wait()
		if res, ok := eng.Search(ctx, "ZflakyGoneTwo", SearchOpts{K: 5}, 0); !ok || len(res.Hits) != 0 {
			t.Fatalf("step 1: expected flaky.go removed, got ok=%v hits=%+v", ok, res.Hits)
		}

		// Step 2: restore flaky.go + explicit Rebuild() -> present again.
		if err := os.WriteFile(flakyPath, flakyBody, 0o600); err != nil {
			t.Fatal(err)
		}
		eng.Rebuild()
		eng.bgWG.Wait()
		if res, ok := eng.Search(ctx, "ZflakyGoneTwo", SearchOpts{K: 5}, 0); !ok || len(res.Hits) == 0 || res.Hits[0].Path != "flaky.go" {
			t.Fatalf("step 2: expected flaky.go restored after Rebuild, got ok=%v hits=%+v", ok, res.Hits)
		}

		// Step 3: delete flaky.go again + NotifyFileChanged -> must NOT be ignored by stale lastDiff.
		freezeThrottle()
		if err := os.Remove(flakyPath); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(flakyPath)
		eng.bgWG.Wait()
		for _, k := range []int{5, 7} {
			res, ok := eng.Search(ctx, "ZflakyGoneTwo", SearchOpts{K: k}, 0)
			if !ok || len(res.Hits) != 0 {
				t.Fatalf("step 3 (K=%d): stale lastDiff left deleted flaky.go in index: ok=%v hits=%+v", k, ok, res.Hits)
			}
		}
	})

	t.Run("overlay mode delete -> restore + Rebuild -> delete", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
		t.Cleanup(closeSharedEngines)

		flakyPath := filepath.Join(dir, "flaky.go")
		flakyBody := []byte("package p\nfunc ZflakyOverlayGone() {}\n")
		if err := os.WriteFile(filepath.Join(dir, "keep.go"), []byte("package p\nfunc ZkeepOv() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flakyPath, flakyBody, 0o600); err != nil {
			t.Fatal(err)
		}
		idx, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		idx.BuildMs = 150
		eng := &Engine{
			roots:   []string{dir},
			idxPath: filepath.Join(cacheDir, "ov-lastdiff.idx"),
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		if err := idx.Save(eng.idxPath); err != nil {
			t.Fatal(err)
		}
		eng.setView(idx, nil)
		eng.markReady()
		enginesMu.Lock()
		engines["stale-lastdiff-overlay"] = eng
		enginesMu.Unlock()

		eng.lastScan.Store(int64(10 * time.Second))
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.mu.Unlock()

		// Step 1: delete in overlay mode (sets e.lastDiff = "flaky.go\x00deleted").
		if err := os.Remove(flakyPath); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(flakyPath)
		eng.bgWG.Wait()
		if res, ok := eng.Search(context.Background(), "ZflakyOverlayGone", SearchOpts{K: 5}, 0); !ok || len(res.Hits) != 0 {
			t.Fatalf("overlay step 1: expected flaky.go excluded, got ok=%v hits=%+v", ok, res.Hits)
		}

		// Step 2: restore with identical mtime/size + Rebuild() -> clears lastDiff.
		if err := os.WriteFile(flakyPath, flakyBody, 0o600); err != nil {
			t.Fatal(err)
		}
		eng.Rebuild()
		eng.bgWG.Wait()
		if res, ok := eng.Search(context.Background(), "ZflakyOverlayGone", SearchOpts{K: 5}, 0); !ok || len(res.Hits) == 0 {
			t.Fatalf("overlay step 2: expected flaky.go restored, got ok=%v hits=%+v", ok, res.Hits)
		}

		// Step 3: delete again + NotifyFileChanged -> must NOT be silenced.
		eng.mu.Lock()
		eng.lastCheck = time.Now()
		eng.mu.Unlock()
		if err := os.Remove(flakyPath); err != nil {
			t.Fatal(err)
		}
		NotifyFileChanged(flakyPath)
		eng.bgWG.Wait()
		if res, ok := eng.Search(context.Background(), "ZflakyOverlayGone", SearchOpts{K: 7}, 0); !ok || len(res.Hits) != 0 {
			t.Fatalf("overlay step 3: stale lastDiff left deleted flaky.go in index: ok=%v hits=%+v", ok, res.Hits)
		}
	})
}

// µPi: guards that setViewOnBase atomically verifies !closed and e.view.Base == base under a single lock,
// reuses old.baseRef without allocating a duplicate indexRef, clears cache, and never overwrites a newer
// Rebuild() view or resurrects a closed engine under concurrent -race execution.
func TestSetViewOnBaseAtomicAgainstRebuildAndClose(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package p\nfunc AlphaSetView() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := Build(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := Build(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	ov := BuildOverlay(base, nil, nil, DefaultMaxFileBytes)

	// 1. Matching base updates overlay, reuses exact baseRef, advances generation, and clears cache.
	e := &Engine{
		roots:   []string{dir},
		readyCh: make(chan struct{}),
		cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
	}
	e.setView(base, nil)
	e.markReady()
	v1 := e.CurrentView()
	e.cacheMu.Lock()
	e.cache[resultCacheKey{gen: v1.Generation, query: "AlphaSetView", k: 5}] = Results{}
	e.cacheMu.Unlock()

	applied, needRebuild := e.setViewOnBase(base, ov)
	if !applied || needRebuild {
		t.Fatalf("matching setViewOnBase = (%v, %v), want (true, false)", applied, needRebuild)
	}
	v2 := e.CurrentView()
	if v2 == nil || v2.Base != base || v2.Overlay != ov || v2.Generation != v1.Generation+1 {
		t.Fatalf("unexpected view after matching setViewOnBase: %+v", v2)
	}
	if v2.baseRef != v1.baseRef {
		t.Fatal("setViewOnBase allocated a duplicate indexRef instead of reusing old.baseRef")
	}
	e.cacheMu.Lock()
	cacheLen := len(e.cache)
	e.cacheMu.Unlock()
	if cacheLen != 0 {
		t.Fatalf("expected cache to be cleared after setViewOnBase, len=%d", cacheLen)
	}

	// 1b. Matching base while e.building == true installs overlay and atomically queues rebuildPending.
	e.mu.Lock()
	e.building = true
	e.rebuildPending = false
	e.mu.Unlock()
	applied, needRebuild = e.setViewOnBase(base, ov)
	if !applied || needRebuild {
		t.Fatalf("matching setViewOnBase while building = (%v, %v), want (true, false)", applied, needRebuild)
	}
	e.mu.RLock()
	pendingOnMatch := e.rebuildPending
	e.mu.RUnlock()
	if !pendingOnMatch {
		t.Fatal("expected setViewOnBase while e.building==true to set rebuildPending=true")
	}

	// 2. After Rebuild replaces Base with fresh, setViewOnBase(base, ...) does not overwrite fresh,
	// clears stale lastDiff, and reports rebuildPending (if building) or needRebuild=true (if idle).
	e.setView(fresh, nil)
	genFresh := e.CurrentView().Generation
	e.mu.Lock()
	e.building = true
	e.rebuildPending = false
	e.lastDiff = "stale.go\x001\x0010"
	e.mu.Unlock()
	applied, needRebuild = e.setViewOnBase(base, ov)
	if applied || needRebuild {
		t.Fatalf("stale-base setViewOnBase while building = (%v, %v), want (false, false)", applied, needRebuild)
	}
	e.mu.RLock()
	pendingOnStale := e.rebuildPending
	lastDiffOnStaleBuilding := e.lastDiff
	e.mu.RUnlock()
	if !pendingOnStale || lastDiffOnStaleBuilding != "" {
		t.Fatalf("stale-base while building: rebuildPending=%v lastDiff=%q, want true / \"\"", pendingOnStale, lastDiffOnStaleBuilding)
	}

	e.mu.Lock()
	e.building = false
	e.rebuildPending = false
	e.lastDiff = "stale.go\x001\x0010"
	e.mu.Unlock()
	applied, needRebuild = e.setViewOnBase(base, ov)
	if applied || !needRebuild {
		t.Fatalf("stale-base setViewOnBase while idle = (%v, %v), want (false, true)", applied, needRebuild)
	}
	e.mu.RLock()
	lastDiffOnStaleIdle := e.lastDiff
	e.mu.RUnlock()
	if lastDiffOnStaleIdle != "" {
		t.Fatalf("stale-base while idle did not clear lastDiff: %q", lastDiffOnStaleIdle)
	}
	v3 := e.CurrentView()
	if v3 == nil || v3.Base != fresh || v3.Overlay != nil || v3.Generation != genFresh {
		t.Fatalf("setViewOnBase overwrote newer Rebuild base: %+v", v3)
	}

	// 3. After Close, setViewOnBase is a no-op and never resurrects e.view.
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	applied, needRebuild = e.setViewOnBase(fresh, ov)
	if applied || needRebuild {
		t.Fatalf("closed setViewOnBase = (%v, %v), want (false, false)", applied, needRebuild)
	}
	if v := e.CurrentView(); v != nil {
		t.Fatalf("setViewOnBase resurrected view on closed engine: %+v", v)
	}

	// 4. Concurrent -race stress with mmap-backed loaded index racing setViewOnBase against setView(fresh) and Close.
	idxPath := filepath.Join(t.TempDir(), "atomic.idx")
	if err := base.Save(idxPath); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		loaded, err := Load(idxPath, []string{dir})
		if err != nil {
			t.Fatal(err)
		}
		repl, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			_ = loaded.Close()
			t.Fatal(err)
		}
		eng := &Engine{
			roots:   []string{dir},
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		eng.setView(loaded, nil)
		eng.markReady()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			v := eng.acquireView()
			if v == nil {
				return
			}
			defer v.release()
			localOv := BuildOverlay(v.Base, nil, nil, DefaultMaxFileBytes)
			eng.setViewOnBase(v.Base, localOv)
		}()
		eng.startBg(func() {
			eng.setView(repl, nil)
		})
		go func() {
			defer wg.Done()
			_ = eng.Close()
		}()
		wg.Wait()
		if v := eng.CurrentView(); v != nil {
			t.Fatalf("closed engine retained non-nil view after race: %+v", v)
		}
	}
}

func writeSeedGoFiles(t *testing.T, dir string, count int) {
	t.Helper()
	for i := range count {
		p := filepath.Join(dir, fmt.Sprintf("seed_%03d.go", i))
		var b strings.Builder
		fmt.Fprintf(&b, "package p\n")
		for j := range 6 {
			fmt.Fprintf(&b, "// Seed helper %d part %d handles fixture work.\nfunc SeedFixtureFn%03dPart%d(x int) int { return x + %d }\n", i, j, i, j, i+j)
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func newOverlayTestEngine(t *testing.T, dir, cacheDir, idxName string) *Engine {
	t.Helper()
	idx, err := Build(Config{Roots: []string{dir}})
	if err != nil {
		t.Fatal(err)
	}
	idx.BuildMs = 150
	eng := &Engine{
		roots:   []string{dir},
		idxPath: filepath.Join(cacheDir, idxName),
		readyCh: make(chan struct{}),
		cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
	}
	if err := idx.Save(eng.idxPath); err != nil {
		t.Fatal(err)
	}
	eng.setView(idx, nil)
	eng.markReady()
	return eng
}

// µPi: guards overlay-mode writes/deletes notified during in-flight Rebuild() or fold rebuild
// (and post-setView races) so updates are never lost and e.lastDiff is never permanently poisoned.
func TestOverlayWriteDuringInFlightRebuildAndFold(t *testing.T) {
	t.Run("live overlay write during Rebuild", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
		t.Cleanup(closeSharedEngines)
		writeSeedGoFiles(t, dir, 120)

		eng := newOverlayTestEngine(t, dir, cacheDir, "overlay-rebuild.idx")
		enginesMu.Lock()
		engines["overlay-during-rebuild"] = eng
		enginesMu.Unlock()

		ctx := context.Background()
		words := []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo"}
		caughtBuilding := 0
		for i, w := range words {
			// Ensure no background refresh from the prior iteration's Search is reading Base.BuildMs.
			eng.bgWG.Wait()
			// Keep every iteration in overlay mode (BuildMs >= 100 + existing idxPath).
			eng.mu.Lock()
			eng.view.Base.BuildMs = 150
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
			eng.lastScan.Store(int64(10 * time.Second))
			genBefore := eng.CurrentView().Generation

			eng.Rebuild()
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				eng.mu.RLock()
				b := eng.building
				eng.mu.RUnlock()
				if b {
					caughtBuilding++
					break
				}
				if eng.CurrentView().Generation > genBefore {
					break
				}
				time.Sleep(time.Millisecond)
			}

			tok := "OverlayRebuild" + w
			rel := fmt.Sprintf("during_rebuild_%d.go", i)
			p := filepath.Join(dir, rel)
			if err := os.WriteFile(p, []byte("package p\nfunc "+tok+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(p)
			eng.bgWG.Wait()

			for _, k := range []int{5, 7} {
				res, ok := eng.Search(ctx, tok, SearchOpts{K: k}, 0)
				if !ok || len(res.Hits) == 0 || res.Hits[0].Path != rel {
					t.Fatalf("iter %d (caught=%d, K=%d): overlay write during Rebuild lost: ok=%v hits=%+v", i, caughtBuilding, k, ok, res.Hits)
				}
			}

			// A second NotifyFileChanged must keep the file visible (no stale lastDiff poisoning).
			NotifyFileChanged(p)
			eng.bgWG.Wait()
			res, ok := eng.Search(ctx, tok, SearchOpts{K: 7}, 0)
			if !ok || len(res.Hits) == 0 || res.Hits[0].Path != rel {
				t.Fatalf("iter %d: file disappeared after second NotifyFileChanged: ok=%v hits=%+v", i, ok, res.Hits)
			}
		}
		if caughtBuilding == 0 {
			t.Fatalf("never observed e.building==true across %d Rebuild iterations", len(words))
		}
		t.Logf("caught e.building==true in %d/%d Rebuild iterations", caughtBuilding, len(words))
	})

	t.Run("live overlay write during fold rebuild", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
		t.Cleanup(closeSharedEngines)
		writeSeedGoFiles(t, dir, 120)

		eng := newOverlayTestEngine(t, dir, cacheDir, "overlay-fold.idx")
		enginesMu.Lock()
		engines["overlay-during-fold"] = eng
		enginesMu.Unlock()

		ctx := context.Background()
		words := []string{"Alpha", "Bravo", "Charlie"}
		caughtBuilding := 0
		for i, w := range words {
			eng.bgWG.Wait()
			eng.mu.Lock()
			eng.view.Base.BuildMs = 150
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
			eng.lastScan.Store(int64(10 * time.Second))

			// Populate a prior overlay before kicking off the quiet fold rebuild (goRebuild(true)).
			priorTok := "PriorFoldAnchor" + w
			priorRel := fmt.Sprintf("prior_fold_%d.go", i)
			priorPath := filepath.Join(dir, priorRel)
			if err := os.WriteFile(priorPath, []byte("package p\nfunc "+priorTok+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(priorPath)
			eng.bgWG.Wait()
			if v := eng.CurrentView(); v == nil || v.Overlay == nil {
				t.Fatalf("iter %d: expected prior overlay before fold rebuild", i)
			}

			genBefore := eng.CurrentView().Generation
			eng.goRebuild(true)
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				eng.mu.RLock()
				b := eng.building
				eng.mu.RUnlock()
				if b {
					caughtBuilding++
					break
				}
				if eng.CurrentView().Generation > genBefore {
					break
				}
				time.Sleep(time.Millisecond)
			}

			foldTok := "DuringFoldWrite" + w
			foldRel := fmt.Sprintf("during_fold_%d.go", i)
			foldPath := filepath.Join(dir, foldRel)
			if err := os.WriteFile(foldPath, []byte("package p\nfunc "+foldTok+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(foldPath)
			eng.bgWG.Wait()

			for _, want := range []struct {
				tok string
				rel string
			}{{priorTok, priorRel}, {foldTok, foldRel}} {
				res, ok := eng.Search(ctx, want.tok, SearchOpts{K: 7}, 0)
				if !ok || len(res.Hits) == 0 || res.Hits[0].Path != want.rel {
					t.Fatalf("iter %d (caught=%d): missing %s after fold rebuild: ok=%v hits=%+v", i, caughtBuilding, want.rel, ok, res.Hits)
				}
			}
		}
		if caughtBuilding == 0 {
			t.Fatalf("never observed e.building==true across %d fold iterations", len(words))
		}
		t.Logf("caught e.building==true in %d/%d fold rebuild iterations", caughtBuilding, len(words))
	})

	t.Run("live overlay delete during Rebuild", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		t.Setenv("DOCSEARCH_CACHE_DIR", cacheDir)
		t.Cleanup(closeSharedEngines)
		writeSeedGoFiles(t, dir, 120)

		words := []string{"Alpha", "Bravo", "Charlie"}
		for i, w := range words {
			p := filepath.Join(dir, fmt.Sprintf("aaa_victim_%d.go", i))
			if err := os.WriteFile(p, []byte("package p\nfunc OverlayVictim"+w+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		eng := newOverlayTestEngine(t, dir, cacheDir, "overlay-delete-rebuild.idx")
		enginesMu.Lock()
		engines["overlay-delete-rebuild"] = eng
		enginesMu.Unlock()

		ctx := context.Background()
		caughtBuilding := 0
		for i, w := range words {
			eng.bgWG.Wait()
			eng.mu.Lock()
			eng.view.Base.BuildMs = 150
			eng.lastCheck = time.Now()
			eng.mu.Unlock()
			eng.lastScan.Store(int64(10 * time.Second))
			genBefore := eng.CurrentView().Generation

			eng.Rebuild()
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				eng.mu.RLock()
				b := eng.building
				eng.mu.RUnlock()
				if b {
					caughtBuilding++
					break
				}
				if eng.CurrentView().Generation > genBefore {
					break
				}
				time.Sleep(time.Millisecond)
			}

			rel := fmt.Sprintf("aaa_victim_%d.go", i)
			p := filepath.Join(dir, rel)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			NotifyFileChanged(p)
			eng.bgWG.Wait()

			tok := "OverlayVictim" + w
			for _, k := range []int{5, 7} {
				res, ok := eng.Search(ctx, tok, SearchOpts{K: k}, 0)
				if !ok {
					t.Fatalf("iter %d: Search returned ok=false", i)
				}
				for _, h := range res.Hits {
					if h.Path == rel {
						t.Fatalf("iter %d (caught=%d, K=%d): deleted file %s remained after Rebuild: hits=%+v", i, caughtBuilding, k, rel, res.Hits)
					}
				}
			}
		}
		if caughtBuilding == 0 {
			t.Fatalf("never observed e.building==true across %d delete iterations", len(words))
		}
	})

	t.Run("deterministic overlay overwritten by sameBaseFiles rebuild clears lastDiff", func(t *testing.T) {
		t.Run("overlay with new indexed section", func(t *testing.T) {
			dir := t.TempDir()
			cacheDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "base.go"), []byte("package p\nfunc BaseSameFile() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng := newOverlayTestEngine(t, dir, cacheDir, "samebase-add.idx")
			defer func() { _ = eng.Close() }()

			// Pre-build V2 with the exact same base file table as V1.
			v2, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				t.Fatal(err)
			}
			v2.BuildMs = 150
			if !sameBaseFiles(eng.CurrentView().Base, v2) {
				t.Fatal("expected sameBaseFiles(V1, V2) == true")
			}

			newPath := filepath.Join(dir, "new_during_r1.go")
			if err := os.WriteFile(newPath, []byte("package p\nfunc OverlaySameBaseAdd() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng.mu.Lock()
			eng.building = true
			eng.rebuildPending = false
			eng.notified = true
			eng.mu.Unlock()

			eng.MaybeRefresh()

			eng.mu.RLock()
			pending := eng.rebuildPending
			ovInstalled := eng.view != nil && eng.view.Overlay != nil
			eng.mu.RUnlock()
			if !pending || !ovInstalled {
				t.Fatalf("after overlay MaybeRefresh while building: rebuildPending=%v ovInstalled=%v, want true / true", pending, ovInstalled)
			}

			// Simulate R1 installing V2 (sameBaseFiles as V1) and finishing without running pending rebuild.
			eng.setView(v2, nil)
			eng.mu.Lock()
			eng.building = false
			eng.rebuildPending = false
			lastDiffAfterSetView := eng.lastDiff
			eng.mu.Unlock()
			if lastDiffAfterSetView != "" {
				t.Fatalf("setView(V2, nil) kept stale lastDiff=%q after discarding non-empty overlay", lastDiffAfterSetView)
			}

			// Subsequent MaybeRefresh must index new_during_r1.go cleanly.
			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()
			res, ok := eng.Search(context.Background(), "OverlaySameBaseAdd", SearchOpts{K: 5}, 0)
			if !ok || len(res.Hits) == 0 || res.Hits[0].Path != "new_during_r1.go" {
				t.Fatalf("new_during_r1.go missing after subsequent MaybeRefresh: ok=%v hits=%+v", ok, res.Hits)
			}
		})

		t.Run("overlay with deleted base file", func(t *testing.T) {
			dir := t.TempDir()
			cacheDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "keep.go"), []byte("package p\nfunc AnchorKeepDel() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "target.go")
			if err := os.WriteFile(target, []byte("package p\nfunc VanishedDeletedSymbol() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng := newOverlayTestEngine(t, dir, cacheDir, "samebase-del.idx")
			defer func() { _ = eng.Close() }()

			v2, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				t.Fatal(err)
			}
			v2.BuildMs = 150

			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			eng.mu.Lock()
			eng.building = true
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()

			eng.setView(v2, nil)
			eng.mu.Lock()
			eng.building = false
			eng.rebuildPending = false
			gotLastDiff := eng.lastDiff
			eng.mu.Unlock()
			if gotLastDiff != "" {
				t.Fatalf("setView(V2, nil) kept stale lastDiff=%q after discarding delete overlay", gotLastDiff)
			}

			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()
			res, ok := eng.Search(context.Background(), "VanishedDeletedSymbol", SearchOpts{K: 5}, 0)
			if !ok || len(res.Hits) != 0 {
				t.Fatalf("deleted base file remained searchable after subsequent MaybeRefresh: ok=%v hits=%+v", ok, res.Hits)
			}
		})

		t.Run("overlay emptying an existing base file", func(t *testing.T) {
			dir := t.TempDir()
			cacheDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "keep.go"), []byte("package p\nfunc AnchorKeepBlank() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "emptied.go")
			if err := os.WriteFile(target, []byte("package p\nfunc VanishedEmptiedSymbol() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng := newOverlayTestEngine(t, dir, cacheDir, "samebase-empty.idx")
			defer func() { _ = eng.Close() }()

			v2, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				t.Fatal(err)
			}
			v2.BuildMs = 150

			// Overwrite tracked base file with blank content: NumSections()==0, DeletedRels==0, Excluded has true.
			if err := os.WriteFile(target, []byte("\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng.mu.Lock()
			eng.building = true
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()

			vOv := eng.CurrentView()
			if vOv == nil || vOv.Overlay == nil || vOv.Overlay.Index.NumSections() != 0 || len(vOv.Overlay.DeletedRels) != 0 {
				t.Fatalf("expected 0-section exclusion-only overlay, got %+v", vOv)
			}

			eng.setView(v2, nil)
			eng.mu.Lock()
			eng.building = false
			eng.rebuildPending = false
			gotLastDiff := eng.lastDiff
			eng.mu.Unlock()
			if gotLastDiff != "" {
				t.Fatalf("setView(V2, nil) kept stale lastDiff=%q after discarding exclusion-only overlay", gotLastDiff)
			}

			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()
			res, ok := eng.Search(context.Background(), "VanishedEmptiedSymbol", SearchOpts{K: 5}, 0)
			if !ok || len(res.Hits) != 0 {
				t.Fatalf("emptied base file remained searchable after subsequent MaybeRefresh: ok=%v hits=%+v", ok, res.Hits)
			}
		})
	})

	t.Run("post-setView race drops overlay without poisoning lastDiff and recovers", func(t *testing.T) {
		dir := t.TempDir()
		cacheDir := t.TempDir()
		writeSeedGoFiles(t, dir, 80)

		words := []string{
			"Alpha", "Bravo", "Charlie", "Delta", "Echo",
			"Foxtrot", "Golf", "Hotel", "India", "Juliet",
			"Kilo", "Lima", "Mike", "November", "Oscar",
		}
		for i, w := range words {
			eng := newOverlayTestEngine(t, dir, cacheDir, fmt.Sprintf("post-setview-%d.idx", i))
			v2, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				_ = eng.Close()
				t.Fatal(err)
			}
			v2.BuildMs = 150

			tok := "PostSetViewOverlay" + w
			rel := fmt.Sprintf("post_setview_%d.go", i)
			p := filepath.Join(dir, rel)
			if err := os.WriteFile(p, []byte("package p\nfunc "+tok+"() {}\n"), 0o600); err != nil {
				_ = eng.Close()
				t.Fatal(err)
			}

			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				eng.MaybeRefresh()
			}()
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(i%4) * time.Millisecond)
				eng.setView(v2, nil)
			}()
			wg.Wait()
			eng.bgWG.Wait()

			// Run one subsequent MaybeRefresh (recovers cleanly if setView won strictly after setViewOnBase while idle).
			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()

			for _, k := range []int{5, 7} {
				res, ok := eng.Search(context.Background(), tok, SearchOpts{K: k}, 0)
				if !ok || len(res.Hits) == 0 || res.Hits[0].Path != rel {
					eng.mu.RLock()
					ld := eng.lastDiff
					eng.mu.RUnlock()
					_ = eng.Close()
					t.Fatalf("iter %d (K=%d): post-setView race poisoned lastDiff=%q: ok=%v hits=%+v", i, k, ld, ok, res.Hits)
				}
			}
			if err := eng.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// µPi: guards Defect #2 — non-empty unchanged diff while e.building==true queues rebuildPending,
// and stale e.view.Base != v.Base on non-empty diff clears lastDiff and triggers recovery without spinning.
func TestUnchangedNonEmptyDiffWhileBuildingAndStaleBase(t *testing.T) {
	t.Run("deterministic non-empty unchanged diff while e.building is true", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "base.go"), []byte("package p\nfunc BaseUnchanged() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v1, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		keepPath := filepath.Join(dir, "keep_new.go")
		if err := os.WriteFile(keepPath, []byte("package p\nfunc UnchangedKeepNew() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		files, err := ScanExtensions([]string{dir}, nil, DefaultMaxFileBytes, DefaultMaxFiles)
		if err != nil {
			t.Fatal(err)
		}
		changed, deleted := v1.Diff(files)
		if len(changed) == 0 {
			t.Fatal("expected non-empty diff for keep_new.go")
		}
		sig := diffSignature(changed, deleted)

		eng := &Engine{
			roots:   []string{dir},
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		eng.setView(v1, nil)
		eng.markReady()
		defer func() { _ = eng.Close() }()

		eng.mu.Lock()
		eng.lastDiff = sig
		eng.building = true
		eng.rebuildPending = false
		eng.notified = true
		eng.mu.Unlock()

		eng.MaybeRefresh()

		eng.mu.RLock()
		pending := eng.rebuildPending
		eng.mu.RUnlock()
		if !pending {
			t.Fatal("non-empty unchanged diff while e.building==true did not set rebuildPending=true")
		}
	})

	t.Run("stale e.view.Base != v.Base with matching lastDiff triggers recovery without spin", func(t *testing.T) {
		dir := t.TempDir()
		writeSeedGoFiles(t, dir, 80)

		words := []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot", "Golf", "Hotel", "India", "Juliet"}
		for i, w := range words {
			v1, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				t.Fatal(err)
			}
			v2, err := Build(Config{Roots: []string{dir}})
			if err != nil {
				t.Fatal(err)
			}

			tok := "StaleBaseUnchanged" + w
			rel := fmt.Sprintf("stale_base_%d.go", i)
			if err := os.WriteFile(filepath.Join(dir, rel), []byte("package p\nfunc "+tok+"() {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			files, err := ScanExtensions([]string{dir}, nil, DefaultMaxFileBytes, DefaultMaxFiles)
			if err != nil {
				t.Fatal(err)
			}
			changed, deleted := v1.Diff(files)
			sig := diffSignature(changed, deleted)

			eng := &Engine{
				roots:   []string{dir},
				readyCh: make(chan struct{}),
				cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
			}
			eng.setView(v1, nil)
			eng.markReady()

			eng.mu.Lock()
			eng.lastDiff = sig
			eng.notified = true
			eng.mu.Unlock()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				eng.MaybeRefresh()
			}()
			go func() {
				defer wg.Done()
				time.Sleep(time.Duration(i%3) * time.Millisecond)
				eng.setView(v2, nil)
			}()
			wg.Wait()
			eng.bgWG.Wait()

			// If V2 swapped in before MaybeRefresh locked e.mu, recovery rebuild must have indexed rel with no spin.
			genSettled := eng.CurrentView().Generation
			if eng.CurrentView().Base != v2 {
				res, ok := eng.Search(context.Background(), tok, SearchOpts{K: 5}, 0)
				if !ok || len(res.Hits) == 0 || res.Hits[0].Path != rel {
					_ = eng.Close()
					t.Fatalf("iter %d: stale-base recovery missed %s: ok=%v hits=%+v", i, rel, ok, res.Hits)
				}
			}
			// Verify zero spin when idle.
			time.Sleep(20 * time.Millisecond)
			eng.bgWG.Wait()
			if gotGen := eng.CurrentView().Generation; gotGen != genSettled {
				_ = eng.Close()
				t.Fatalf("iter %d: unexpected spin after settlement: gen %d -> %d", i, genSettled, gotGen)
			}
			if err := eng.Close(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// µPi: guards that blank and NUL-byte binary skipped files do not spin or repeatedly rebuild
// in either fast-rebuild mode or overlay mode (including across a sameBaseFiles fold rebuild).
func TestSkippedFilesDoNotSpinInFastRebuildAndOverlayModes(t *testing.T) {
	setupSkippedDir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "real.go"), []byte("package p\nfunc RealSkippedSeed() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "blank.go"), []byte("\n\t\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "binary.go"), []byte("package p\n\x00func BinarySkip() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("fast rebuild mode", func(t *testing.T) {
		dir := setupSkippedDir(t)
		idx, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		eng := &Engine{
			roots:   []string{dir},
			readyCh: make(chan struct{}),
			cache:   make(map[resultCacheKey]Results, cacheMaxEntries),
		}
		eng.setView(idx, nil)
		eng.markReady()
		defer func() { _ = eng.Close() }()

		check := func() uint64 {
			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()
			return eng.CurrentView().Generation
		}
		first := check()
		for i := range 3 {
			if got := check(); got != first {
				t.Fatalf("fast-rebuild check %d rebuilt skipped files: gen=%d want %d", i+2, got, first)
			}
		}
		eng.mu.RLock()
		ld := eng.lastDiff
		eng.mu.RUnlock()
		if ld == "" {
			t.Fatal("expected lastDiff to be preserved for skipped files in fast-rebuild mode")
		}
	})

	t.Run("overlay mode including sameBaseFiles fold", func(t *testing.T) {
		dir := setupSkippedDir(t)
		cacheDir := t.TempDir()
		eng := newOverlayTestEngine(t, dir, cacheDir, "skipped-overlay.idx")
		defer func() { _ = eng.Close() }()

		check := func() uint64 {
			eng.mu.Lock()
			eng.notified = true
			eng.mu.Unlock()
			eng.MaybeRefresh()
			eng.bgWG.Wait()
			return eng.CurrentView().Generation
		}
		first := check()
		for i := range 3 {
			if got := check(); got != first {
				t.Fatalf("overlay check %d rebuilt skipped files: gen=%d want %d", i+2, got, first)
			}
		}

		// A sameBaseFiles fold rebuild discarding the empty skipped-file overlay must retain lastDiff.
		v2, err := Build(Config{Roots: []string{dir}})
		if err != nil {
			t.Fatal(err)
		}
		v2.BuildMs = 150
		eng.setView(v2, nil)
		genAfterFold := eng.CurrentView().Generation
		eng.mu.RLock()
		ldAfterFold := eng.lastDiff
		eng.mu.RUnlock()
		if ldAfterFold == "" {
			t.Fatal("sameBaseFiles fold rebuild cleared lastDiff for empty skipped-file overlay")
		}
		for i := range 3 {
			if got := check(); got != genAfterFold {
				t.Fatalf("post-fold overlay check %d rebuilt skipped files: gen=%d want %d", i+1, got, genAfterFold)
			}
		}
	})
}
