package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func setupIgnoreTestRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	ClearNativeSearchCache()
	t.Cleanup(ClearNativeSearchCache)

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func nativeFindFiles(t *testing.T, dir, pattern string) []string {
	t.Helper()
	tool := &FindTool{CWD: dir}
	raw, _ := json.Marshal(map[string]any{"pattern": pattern})
	res, err := tool.Execute(context.Background(), "f", raw, nil)
	if err != nil || res.IsError {
		t.Fatalf("FindTool(%q): err=%v isError=%v text=%q", pattern, err, res.IsError, extractText(res.Content))
	}
	text := strings.TrimSpace(extractText(res.Content))
	if text == "" || strings.HasPrefix(text, "No files") {
		return nil
	}
	lines := strings.Split(text, "\n")
	slices.Sort(lines)
	return lines
}

func nativeGrepMatchedPaths(t *testing.T, dir, pattern string) []string {
	t.Helper()
	tool := &GrepTool{CWD: dir}
	raw, _ := json.Marshal(map[string]any{"pattern": pattern, "literal": true})
	res, err := tool.Execute(context.Background(), "g", raw, nil)
	if err != nil || res.IsError {
		t.Fatalf("GrepTool(%q): err=%v isError=%v text=%q", pattern, err, res.IsError, extractText(res.Content))
	}
	text := strings.TrimSpace(extractText(res.Content))
	if text == "" || text == "No matches found" {
		return nil
	}
	seen := make(map[string]struct{})
	var paths []string
	for _, line := range strings.Split(text, "\n") {
		if path, _, ok := strings.Cut(line, ":"); ok {
			if _, dup := seen[path]; !dup {
				seen[path] = struct{}{}
				paths = append(paths, path)
			}
		}
	}
	slices.Sort(paths)
	return paths
}

// µPi: guards cross-layer .gitignore + .ignore directory negation for both FindTool and GrepTool,
// including dist/+!dist/, dist+!dist/, dist/**+!dist/**, dist/*+!dist/app.js, dist/+!dist/app.js pruning, and /*+!keep/.
func TestNativeSearchCrossLayerIgnoreNegationDir(t *testing.T) {
	cases := []struct {
		name      string
		gitignore string
		ignore    string
		files     map[string]string
		wantFind  []string // checked via "*.js" or "*.txt"
		findPat   string
		wantGrep  []string
	}{
		{
			name:      "dist/ negated by !dist/",
			gitignore: "dist/\n",
			ignore:    "!dist/\n",
			files: map[string]string{
				"dist/app.js":      "NEEDLE\n",
				"dist/sub/deep.js": "NEEDLE\n",
				"src/main.go":      "NEEDLE\n",
			},
			findPat:  "*.js",
			wantFind: []string{"dist/app.js", "dist/sub/deep.js"},
			wantGrep: []string{"dist/app.js", "dist/sub/deep.js", "src/main.go"},
		},
		{
			name:      "dist negated by !dist/",
			gitignore: "dist\n",
			ignore:    "!dist/\n",
			files: map[string]string{
				"dist/app.js":      "NEEDLE\n",
				"dist/sub/deep.js": "NEEDLE\n",
				"src/main.go":      "NEEDLE\n",
			},
			findPat:  "*.js",
			wantFind: []string{"dist/app.js", "dist/sub/deep.js"},
			wantGrep: []string{"dist/app.js", "dist/sub/deep.js", "src/main.go"},
		},
		{
			name:      "dist/** negated by !dist/**",
			gitignore: "dist/**\n",
			ignore:    "!dist/**\n",
			files: map[string]string{
				"dist/app.js":      "NEEDLE\n",
				"dist/sub/deep.js": "NEEDLE\n",
				"src/main.go":      "NEEDLE\n",
			},
			findPat:  "*.js",
			wantFind: []string{"dist/app.js", "dist/sub/deep.js"},
			wantGrep: []string{"dist/app.js", "dist/sub/deep.js", "src/main.go"},
		},
		{
			name:      "dist/* negated by !dist/app.js includes only app.js",
			gitignore: "dist/*\n",
			ignore:    "!dist/app.js\n",
			files: map[string]string{
				"dist/app.js":      "NEEDLE\n",
				"dist/other.js":    "NEEDLE\n",
				"dist/sub/deep.js": "NEEDLE\n",
				"src/main.go":      "NEEDLE\n",
			},
			findPat:  "*.js",
			wantFind: []string{"dist/app.js"},
			wantGrep: []string{"dist/app.js", "src/main.go"},
		},
		{
			name:      "dist/ with only !dist/app.js stays pruned",
			gitignore: "dist/\n",
			ignore:    "!dist/app.js\n",
			files: map[string]string{
				"dist/app.js": "NEEDLE\n",
				"src/main.go": "NEEDLE\n",
			},
			findPat:  "*.js",
			wantFind: nil,
			wantGrep: []string{"src/main.go"},
		},
		{
			name:      "anchored /* negated by !keep/ descends into keep/ only",
			gitignore: "/*\n",
			ignore:    "!keep/\n",
			files: map[string]string{
				"root.txt":       "NEEDLE\n",
				"drop/a.txt":     "NEEDLE\n",
				"keep/a.txt":     "NEEDLE\n",
				"keep/sub/b.txt": "NEEDLE\n",
			},
			findPat:  "*.txt",
			wantFind: []string{"keep/a.txt", "keep/sub/b.txt"},
			wantGrep: []string{"keep/a.txt", "keep/sub/b.txt"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				".gitignore": tc.gitignore,
				".ignore":    tc.ignore,
			}
			for k, v := range tc.files {
				files[k] = v
			}
			dir := setupIgnoreTestRepo(t, files)

			gotFind := nativeFindFiles(t, dir, tc.findPat)
			if !slices.Equal(gotFind, tc.wantFind) {
				t.Errorf("FindTool(%q) = %q, want %q", tc.findPat, gotFind, tc.wantFind)
			}
			gotGrep := nativeGrepMatchedPaths(t, dir, "NEEDLE")
			if !slices.Equal(gotGrep, tc.wantGrep) {
				t.Errorf("GrepTool = %q, want %q", gotGrep, tc.wantGrep)
			}
		})
	}
}

// µPi: guards multi-layer ignore -> negate -> re-ignore -> re-negate across root and nested subdirectories.
func TestNativeSearchCrossLayerIgnoreNegationFilesAndReIgnore(t *testing.T) {
	for _, subLayerFile := range []string{"sub/.gitignore", "sub/.ignore"} {
		t.Run("re-ignore via "+subLayerFile, func(t *testing.T) {
			dir := setupIgnoreTestRepo(t, map[string]string{
				".gitignore":            "*.gen.go\n",
				".ignore":               "!keep.gen.go\n",
				subLayerFile:            "keep.gen.go\n",
				"sub/deep/.ignore":      "!keep.gen.go\n",
				"drop.gen.go":           "NEEDLE\n",
				"keep.gen.go":           "NEEDLE\n",
				"sub/keep.gen.go":       "NEEDLE\n",
				"sub/other/keep.gen.go": "NEEDLE\n",
				"sub/deep/keep.gen.go":  "NEEDLE\n",
			})
			want := []string{"keep.gen.go", "sub/deep/keep.gen.go"}
			if got := nativeFindFiles(t, dir, "*.gen.go"); !slices.Equal(got, want) {
				t.Errorf("FindTool = %q, want %q", got, want)
			}
			if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, want) {
				t.Errorf("GrepTool = %q, want %q", got, want)
			}
		})
	}
}

// µPi: guards cross-directory .gitignore negation including nested grandchildren (verifies layer.root = dir).
func TestNativeSearchCrossDirectoryGitignoreNegation(t *testing.T) {
	dir := setupIgnoreTestRepo(t, map[string]string{
		".gitignore":             "*.log\n",
		"sub/.gitignore":         "!important.log\n",
		"root.log":               "NEEDLE\n",
		"sub/other.log":          "NEEDLE\n",
		"sub/important.log":      "NEEDLE\n",
		"sub/deep/important.log": "NEEDLE\n",
		"sub/deep/other.log":     "NEEDLE\n",
	})
	want := []string{"sub/deep/important.log", "sub/important.log"}
	if got := nativeFindFiles(t, dir, "*.log"); !slices.Equal(got, want) {
		t.Errorf("FindTool = %q, want %q", got, want)
	}
	if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, want) {
		t.Errorf("GrepTool = %q, want %q", got, want)
	}
}

// µPi: guards that an unrelated .ignore rule (MatchNone) preserves earlier .gitignore ignores, while !*.log negates them.
func TestNativeSearchUnrelatedIgnorePreservesGitignore(t *testing.T) {
	t.Run("unrelated .ignore keeps .gitignore active", func(t *testing.T) {
		dir := setupIgnoreTestRepo(t, map[string]string{
			".gitignore": "*.log\n",
			".ignore":    "tmp/\n",
			"app.log":    "NEEDLE\n",
			"tmp/x.txt":  "NEEDLE\n",
			"main.go":    "NEEDLE\n",
		})
		if got := nativeFindFiles(t, dir, "*.log"); len(got) != 0 {
			t.Errorf("FindTool(*.log) = %q, want empty", got)
		}
		if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, []string{"main.go"}) {
			t.Errorf("GrepTool = %q, want [main.go]", got)
		}
	})

	t.Run("negating !*.log in .ignore un-ignores all logs", func(t *testing.T) {
		dir := setupIgnoreTestRepo(t, map[string]string{
			".gitignore": "*.log\n",
			".ignore":    "!*.log\n",
			"app.log":    "NEEDLE\n",
			"sub/b.log":  "NEEDLE\n",
		})
		want := []string{"app.log", "sub/b.log"}
		if got := nativeFindFiles(t, dir, "*.log"); !slices.Equal(got, want) {
			t.Errorf("FindTool(*.log) = %q, want %q", got, want)
		}
		if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, want) {
			t.Errorf("GrepTool = %q, want %q", got, want)
		}
	})
}

// µPi: guards anchored /dist/, escaped \!bang literals, nested .git boundaries, and .git/info/exclude negated by .ignore.
func TestNativeSearchAnchoredPatternsAndNestedGitBoundary(t *testing.T) {
	dir := setupIgnoreTestRepo(t, map[string]string{
		".git/info/exclude": "*.excl\n",
		".gitignore":        "/dist/\n*.log\n\\!bang.txt\n",
		".ignore":           "*.tmp\n!keep.excl\n",
		"dist/a.js":         "NEEDLE\n",
		"sub/dist/b.js":     "NEEDLE\n",
		"root.log":          "NEEDLE\n",
		"!bang.txt":         "NEEDLE\n",
		"drop.excl":         "NEEDLE\n",
		"keep.excl":         "NEEDLE\n",
		"nested/.ignore":    "!keep.tmp\n",
		"nested/sub.log":    "NEEDLE\n",
		"nested/drop.tmp":   "NEEDLE\n",
		"nested/keep.tmp":   "NEEDLE\n",
	})
	if err := os.MkdirAll(filepath.Join(dir, "nested", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	wantGrep := []string{"keep.excl", "nested/keep.tmp", "nested/sub.log", "sub/dist/b.js"}
	if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, wantGrep) {
		t.Errorf("GrepTool = %q, want %q", got, wantGrep)
	}
	if got := nativeFindFiles(t, dir, "*.js"); !slices.Equal(got, []string{"sub/dist/b.js"}) {
		t.Errorf("FindTool(*.js) = %q, want [sub/dist/b.js]", got)
	}
	if got := nativeFindFiles(t, dir, "*.excl"); !slices.Equal(got, []string{"keep.excl"}) {
		t.Errorf("FindTool(*.excl) = %q, want [keep.excl]", got)
	}
	if got := nativeFindFiles(t, dir, "*.tmp"); !slices.Equal(got, []string{"nested/keep.tmp"}) {
		t.Errorf("FindTool(*.tmp) = %q, want [nested/keep.tmp]", got)
	}
}

// µPi: guards that creating or editing .ignore to un-ignore a directory revalidates the cached tree cleanly.
func TestNativeSearchIgnoreEditRevalidatesUnignoredDir(t *testing.T) {
	dir := setupIgnoreTestRepo(t, map[string]string{
		".gitignore":  "dist/\n",
		"dist/app.js": "NEEDLE\n",
		"src/main.go": "NEEDLE\n",
	})
	if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, []string{"src/main.go"}) {
		t.Fatalf("before .ignore: GrepTool = %q, want [src/main.go]", got)
	}

	ignorePath := filepath.Join(dir, ".ignore")
	if err := os.WriteFile(ignorePath, []byte("!dist/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(dir, later, later)
	_ = os.Chtimes(ignorePath, later, later)
	InvalidateSearchCache(dir)

	want := []string{"dist/app.js", "src/main.go"}
	if got := nativeGrepMatchedPaths(t, dir, "NEEDLE"); !slices.Equal(got, want) {
		t.Fatalf("after adding .ignore !dist/: GrepTool = %q, want %q", got, want)
	}
	if got := nativeFindFiles(t, dir, "*.js"); !slices.Equal(got, []string{"dist/app.js"}) {
		t.Fatalf("after adding .ignore !dist/: FindTool = %q, want [dist/app.js]", got)
	}

	// µPi: guards that editing an existing .ignore or .gitignore in place via NotifySearchFileTouched
	// invalidates treeCache immediately without waiting for treeCacheVerifyWindow or InvalidateSearchCache.
	t.Run("NotifySearchFileTouched on existing .ignore invalidates treeCache immediately", func(t *testing.T) {
		touchDir := setupIgnoreTestRepo(t, map[string]string{
			".gitignore":  "dist/\n",
			".ignore":     "*.tmp\n",
			"dist/app.js": "NEEDLE\n",
			"src/main.go": "NEEDLE\n",
		})
		if got := nativeGrepMatchedPaths(t, touchDir, "NEEDLE"); !slices.Equal(got, []string{"src/main.go"}) {
			t.Fatalf("initial GrepTool = %q, want [src/main.go]", got)
		}
		if got := nativeFindFiles(t, touchDir, "*.js"); len(got) != 0 {
			t.Fatalf("initial FindTool(*.js) = %q, want empty", got)
		}

		// Edit existing .ignore in place and notify via NotifySearchFileTouched (as WriteTool/EditTool do).
		igPath := filepath.Join(touchDir, ".ignore")
		newIg := []byte("!dist/\n")
		if err := os.WriteFile(igPath, newIg, 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(igPath, newIg, time.Now())

		wantAll := []string{"dist/app.js", "src/main.go"}
		if got := nativeGrepMatchedPaths(t, touchDir, "NEEDLE"); !slices.Equal(got, wantAll) {
			t.Fatalf("after in-place .ignore NotifySearchFileTouched: GrepTool = %q, want %q", got, wantAll)
		}
		if got := nativeFindFiles(t, touchDir, "*.js"); !slices.Equal(got, []string{"dist/app.js"}) {
			t.Fatalf("after in-place .ignore NotifySearchFileTouched: FindTool = %q, want [dist/app.js]", got)
		}

		// Edit existing .gitignore in place via NotifySearchFileTouched -> immediate effect too.
		gitIgPath := filepath.Join(touchDir, ".gitignore")
		newGitIg := []byte("dist/\nsrc/\n")
		if err := os.WriteFile(gitIgPath, newGitIg, 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(gitIgPath, newGitIg, time.Now())

		if got := nativeGrepMatchedPaths(t, touchDir, "NEEDLE"); !slices.Equal(got, []string{"dist/app.js"}) {
			t.Fatalf("after in-place .gitignore NotifySearchFileTouched: GrepTool = %q, want [dist/app.js]", got)
		}

		// Editing a normal tracked source file still keeps the cached tree intact.
		cacheKey := normalizeCacheKey(touchDir) + "|1"
		searchCacheMu.Lock()
		beforeTree := treeCache[cacheKey]
		searchCacheMu.Unlock()
		if beforeTree == nil {
			t.Fatal("expected cached tree before touching normal source file")
		}
		distFile := filepath.Join(touchDir, "dist", "app.js")
		updated := []byte("NEEDLE updated\n")
		if err := os.WriteFile(distFile, updated, 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(distFile, updated, time.Now())
		searchCacheMu.Lock()
		afterTree := treeCache[cacheKey]
		searchCacheMu.Unlock()
		if afterTree != beforeTree {
			t.Fatal("touching a known non-ignore file unexpectedly dropped treeCache")
		}
	})
}

func backdateTreeCache(dir string, age time.Duration) {
	base := normalizeCacheKey(dir)
	searchCacheMu.Lock()
	for _, suffix := range []string{"|0", "|1"} {
		if entry := treeCache[base+suffix]; entry != nil {
			entry.timestamp = time.Now().Add(-age)
		}
	}
	searchCacheMu.Unlock()
}

// µPi: guards that creating a NEW ancestor .ignore in the repo root or an intermediate ancestor while a
// subdirectory is cached invalidates treeCache via NotifySearchFileTouched, InvalidateSearchCache, and expired TTL.
func TestNativeSearchNewAncestorIgnoreInvalidatesSubdirCache(t *testing.T) {
	locations := []struct {
		name       string
		subRel     string
		ignoreRel  string
		wantFind   []string
		wantGrep   []string
		beforeGrep []string
	}{
		{
			name:       "repo root",
			subRel:     "sub",
			ignoreRel:  ".ignore",
			beforeGrep: []string{"main.go"},
			wantFind:   []string{"dist/app.js"},
			wantGrep:   []string{"dist/app.js", "main.go"},
		},
		{
			name:       "intermediate ancestor",
			subRel:     "a/b/sub",
			ignoreRel:  "a/.ignore",
			beforeGrep: []string{"main.go"},
			wantFind:   []string{"dist/app.js"},
			wantGrep:   []string{"dist/app.js", "main.go"},
		},
	}

	modes := []string{"NotifySearchFileTouched", "InvalidateSearchCache", "expired_TTL"}

	for _, loc := range locations {
		for _, mode := range modes {
			t.Run(loc.name+"/"+mode, func(t *testing.T) {
				repo := setupIgnoreTestRepo(t, map[string]string{
					".gitignore":                "dist/\n",
					loc.subRel + "/dist/app.js": "NEEDLE\n",
					loc.subRel + "/main.go":     "NEEDLE\n",
				})
				subDir := filepath.Join(repo, filepath.FromSlash(loc.subRel))

				if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, loc.beforeGrep) {
					t.Fatalf("initial GrepTool = %q, want %q", got, loc.beforeGrep)
				}
				if got := nativeFindFiles(t, subDir, "*.js"); len(got) != 0 {
					t.Fatalf("initial FindTool(*.js) = %q, want empty", got)
				}

				igPath := filepath.Join(repo, filepath.FromSlash(loc.ignoreRel))
				igBody := []byte("!dist/\n")
				if err := os.WriteFile(igPath, igBody, 0o600); err != nil {
					t.Fatal(err)
				}
				later := time.Now().Add(2 * time.Second)
				_ = os.Chtimes(filepath.Dir(igPath), later, later)
				_ = os.Chtimes(igPath, later, later)

				switch mode {
				case "NotifySearchFileTouched":
					NotifySearchFileTouched(igPath, igBody, later)
				case "InvalidateSearchCache":
					InvalidateSearchCache(repo)
				case "expired_TTL":
					backdateTreeCache(subDir, treeCacheVerifyWindow+5*time.Second)
				}

				if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, loc.wantGrep) {
					t.Fatalf("after new ancestor .ignore (%s): GrepTool = %q, want %q", mode, got, loc.wantGrep)
				}
				if got := nativeFindFiles(t, subDir, "*.js"); !slices.Equal(got, loc.wantFind) {
					t.Fatalf("after new ancestor .ignore (%s): FindTool(*.js) = %q, want %q", mode, got, loc.wantFind)
				}
			})
		}
	}
}

// µPi: guards that creating a NEW ancestor .gitignore while a subdirectory is cached invalidates
// treeCache via NotifySearchFileTouched, InvalidateSearchCache, and expired TTL.
func TestNativeSearchNewAncestorGitignoreInvalidatesSubdirCache(t *testing.T) {
	modes := []string{"NotifySearchFileTouched", "InvalidateSearchCache", "expired_TTL"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			repo := setupIgnoreTestRepo(t, map[string]string{
				"a/sub/drop.log": "NEEDLE\n",
				"a/sub/main.go":  "NEEDLE\n",
			})
			subDir := filepath.Join(repo, "a", "sub")

			wantBefore := []string{"drop.log", "main.go"}
			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, wantBefore) {
				t.Fatalf("initial GrepTool = %q, want %q", got, wantBefore)
			}
			if got := nativeFindFiles(t, subDir, "*.log"); !slices.Equal(got, []string{"drop.log"}) {
				t.Fatalf("initial FindTool(*.log) = %q, want [drop.log]", got)
			}

			gitIgPath := filepath.Join(repo, "a", ".gitignore")
			body := []byte("*.log\n")
			if err := os.WriteFile(gitIgPath, body, 0o600); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(2 * time.Second)
			_ = os.Chtimes(filepath.Dir(gitIgPath), later, later)
			_ = os.Chtimes(gitIgPath, later, later)

			switch mode {
			case "NotifySearchFileTouched":
				NotifySearchFileTouched(gitIgPath, body, later)
			case "InvalidateSearchCache":
				InvalidateSearchCache(repo)
			case "expired_TTL":
				backdateTreeCache(subDir, treeCacheVerifyWindow+5*time.Second)
			}

			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, []string{"main.go"}) {
				t.Fatalf("after new ancestor .gitignore (%s): GrepTool = %q, want [main.go]", mode, got)
			}
			if got := nativeFindFiles(t, subDir, "*.log"); len(got) != 0 {
				t.Fatalf("after new ancestor .gitignore (%s): FindTool(*.log) = %q, want empty", mode, got)
			}
		})
	}
}

// µPi: guards that deleting an ancestor .ignore while a subdirectory is cached invalidates
// treeCache both immediately via NotifySearchFileTouched and externally via expired TTL.
func TestNativeSearchDeleteAncestorIgnoreInvalidatesSubdirCache(t *testing.T) {
	modes := []string{"NotifySearchFileTouched", "expired_TTL"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			repo := setupIgnoreTestRepo(t, map[string]string{
				".gitignore":      "dist/\n",
				".ignore":         "!dist/\n",
				"sub/dist/app.js": "NEEDLE\n",
				"sub/main.go":     "NEEDLE\n",
			})
			subDir := filepath.Join(repo, "sub")

			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, []string{"dist/app.js", "main.go"}) {
				t.Fatalf("initial GrepTool = %q, want [dist/app.js main.go]", got)
			}
			if got := nativeFindFiles(t, subDir, "*.js"); !slices.Equal(got, []string{"dist/app.js"}) {
				t.Fatalf("initial FindTool(*.js) = %q, want [dist/app.js]", got)
			}

			igPath := filepath.Join(repo, ".ignore")
			if err := os.Remove(igPath); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(2 * time.Second)
			_ = os.Chtimes(repo, later, later)

			switch mode {
			case "NotifySearchFileTouched":
				NotifySearchFileTouched(igPath, nil, later)
			case "expired_TTL":
				backdateTreeCache(subDir, treeCacheVerifyWindow+5*time.Second)
			}

			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, []string{"main.go"}) {
				t.Fatalf("after deleting ancestor .ignore (%s): GrepTool = %q, want [main.go]", mode, got)
			}
			if got := nativeFindFiles(t, subDir, "*.js"); len(got) != 0 {
				t.Fatalf("after deleting ancestor .ignore (%s): FindTool(*.js) = %q, want empty", mode, got)
			}
		})
	}
}

// µPi: guards that creating a new .git/info/exclude invalidates a cached subdirectory tree via both
// NotifySearchFileTouched (using normalized ignoreKeys) and InvalidateSearchCache/TTL revalidation.
func TestNativeSearchNewGitInfoExcludeInvalidatesSubdirCache(t *testing.T) {
	modes := []string{"NotifySearchFileTouched", "InvalidateSearchCache", "expired_TTL"}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			repo := setupIgnoreTestRepo(t, map[string]string{
				"sub/secret.tmp": "NEEDLE\n",
				"sub/main.go":    "NEEDLE\n",
			})
			subDir := filepath.Join(repo, "sub")

			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, []string{"main.go", "secret.tmp"}) {
				t.Fatalf("initial GrepTool = %q, want [main.go secret.tmp]", got)
			}
			if got := nativeFindFiles(t, subDir, "*.tmp"); !slices.Equal(got, []string{"secret.tmp"}) {
				t.Fatalf("initial FindTool(*.tmp) = %q, want [secret.tmp]", got)
			}

			exclPath := filepath.Join(repo, ".git", "info", "exclude")
			body := []byte("*.tmp\n")
			if err := os.WriteFile(exclPath, body, 0o600); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(2 * time.Second)
			_ = os.Chtimes(filepath.Dir(exclPath), later, later)
			_ = os.Chtimes(exclPath, later, later)

			switch mode {
			case "NotifySearchFileTouched":
				// Pass an uncleaned path to exercise normalizeCacheKey matching against tree.ignoreKeys.
				unclean := filepath.Join(repo, "sub", "..", ".git", "info", "exclude")
				NotifySearchFileTouched(unclean, body, later)
			case "InvalidateSearchCache":
				InvalidateSearchCache(repo)
			case "expired_TTL":
				backdateTreeCache(subDir, treeCacheVerifyWindow+5*time.Second)
			}

			if got := nativeGrepMatchedPaths(t, subDir, "NEEDLE"); !slices.Equal(got, []string{"main.go"}) {
				t.Fatalf("after new .git/info/exclude (%s): GrepTool = %q, want [main.go]", mode, got)
			}
			if got := nativeFindFiles(t, subDir, "*.tmp"); len(got) != 0 {
				t.Fatalf("after new .git/info/exclude (%s): FindTool(*.tmp) = %q, want empty", mode, got)
			}
		})
	}
}

// µPi: guards isPathWithin boundary cases (root dir, sibling prefix, equal path, empty strings),
// normalized ignoreKeys population, and sibling/non-ignore cache isolation in NotifySearchFileTouched.
func TestNativeSearchPathWithinAndCacheIsolation(t *testing.T) {
	sep := string(filepath.Separator)
	rootDir := sep
	cases := []struct {
		name string
		path string
		dir  string
		want bool
	}{
		{name: "equal path", path: sep + "repo", dir: sep + "repo", want: true},
		{name: "direct child", path: sep + "repo" + sep + "sub", dir: sep + "repo", want: true},
		{name: "deep child", path: sep + "repo" + sep + "a" + sep + "b", dir: sep + "repo", want: true},
		{name: "sibling prefix must not match", path: sep + "repo2" + sep + "sub", dir: sep + "repo", want: false},
		{name: "sibling equal prefix must not match", path: sep + "repo2", dir: sep + "repo", want: false},
		{name: "parent is not within child", path: sep + "repo", dir: sep + "repo" + sep + "sub", want: false},
		{name: "path within filesystem root", path: sep + "repo" + sep + "sub", dir: rootDir, want: true},
		{name: "root within root", path: rootDir, dir: rootDir, want: true},
		{name: "empty path", path: "", dir: sep + "repo", want: false},
		{name: "empty dir", path: sep + "repo", dir: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isPathWithin(tc.path, tc.dir); got != tc.want {
				t.Errorf("isPathWithin(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
			}
		})
	}

	t.Run("sibling prefix and non-ignore edits preserve unrelated caches", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		ClearNativeSearchCache()
		t.Cleanup(ClearNativeSearchCache)

		parent := t.TempDir()
		repo := filepath.Join(parent, "repo")
		repo2 := filepath.Join(parent, "repo2")
		for _, r := range []string{repo, repo2} {
			for rel, body := range map[string]string{
				".gitignore":       "dist/\n",
				"sub/dist/app.js":  "NEEDLE\n",
				"sub/main.go":      "NEEDLE\n",
				"other/readme.txt": "hello\n",
			} {
				p := filepath.Join(r, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(r, ".git", "info"), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		sub1 := filepath.Join(repo, "sub")
		sub2 := filepath.Join(repo2, "sub")
		_ = nativeGrepMatchedPaths(t, sub1, "NEEDLE")
		_ = nativeFindFiles(t, sub1, "*.js")
		_ = nativeGrepMatchedPaths(t, sub2, "NEEDLE")
		_ = nativeFindFiles(t, sub2, "*.js")

		k1Grep := normalizeCacheKey(sub1) + "|1"
		k1Find := normalizeCacheKey(sub1) + "|0"
		k2Grep := normalizeCacheKey(sub2) + "|1"
		k2Find := normalizeCacheKey(sub2) + "|0"

		searchCacheMu.Lock()
		tree1Grep := treeCache[k1Grep]
		tree1Find := treeCache[k1Find]
		tree2Grep := treeCache[k2Grep]
		tree2Find := treeCache[k2Find]
		searchCacheMu.Unlock()
		if tree1Grep == nil || tree1Find == nil || tree2Grep == nil || tree2Find == nil {
			t.Fatal("expected cached trees for both repo/sub and repo2/sub")
		}
		for p := range tree1Grep.ignoreMtimes {
			if _, ok := tree1Grep.ignoreKeys[normalizeCacheKey(p)]; !ok {
				t.Fatalf("ignoreKeys missing normalized entry for ignoreMtimes path %q", p)
			}
		}

		// 1. Touching a normal file in repo root (/repo/foo.go) must NOT invalidate /repo/sub.
		ancestorGo := filepath.Join(repo, "foo.go")
		if err := os.WriteFile(ancestorGo, []byte("package foo\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(ancestorGo, []byte("package foo\n"), time.Now())

		// 2. Touching a tracked normal file inside /repo/sub (/repo/sub/main.go) must NOT invalidate /repo/sub.
		trackedMain := filepath.Join(sub1, "main.go")
		if err := os.WriteFile(trackedMain, []byte("NEEDLE edited\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(trackedMain, []byte("NEEDLE edited\n"), time.Now())

		// 3. Creating /repo/other/.ignore (sibling subdir) must NOT invalidate /repo/sub.
		otherIg := filepath.Join(repo, "other", ".ignore")
		if err := os.WriteFile(otherIg, []byte("*.txt\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(otherIg, []byte("*.txt\n"), time.Now())

		searchCacheMu.Lock()
		if treeCache[k1Grep] != tree1Grep || treeCache[k1Find] != tree1Find {
			searchCacheMu.Unlock()
			t.Fatal("unrelated non-ignore or sibling-subdir edits unexpectedly invalidated repo/sub cache")
		}
		searchCacheMu.Unlock()

		// 4. Creating /repo/.ignore MUST invalidate /repo/sub (|0 and |1) without invalidating /repo2/sub.
		repoIg := filepath.Join(repo, ".ignore")
		if err := os.WriteFile(repoIg, []byte("!dist/\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(repoIg, []byte("!dist/\n"), time.Now())

		searchCacheMu.Lock()
		got1Grep, got1Find := treeCache[k1Grep], treeCache[k1Find]
		got2Grep, got2Find := treeCache[k2Grep], treeCache[k2Find]
		searchCacheMu.Unlock()
		if got1Grep != nil || got1Find != nil {
			t.Fatalf("creating /repo/.ignore did not invalidate /repo/sub cache: grep=%v find=%v", got1Grep != nil, got1Find != nil)
		}
		if got2Grep != tree2Grep || got2Find != tree2Find {
			t.Fatal("creating /repo/.ignore unexpectedly invalidated sibling /repo2/sub cache")
		}

		// 5. Re-cache /repo/sub and verify an uncleaned path to /repo/.ignore invalidates via normalized ignoreKeys.
		if got := nativeGrepMatchedPaths(t, sub1, "NEEDLE"); !slices.Equal(got, []string{"dist/app.js", "main.go"}) {
			t.Fatalf("re-cached GrepTool = %q, want [dist/app.js main.go]", got)
		}
		uncleanIg := filepath.Join(repo, "sub", "..", ".ignore")
		if err := os.WriteFile(repoIg, []byte("# empty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		NotifySearchFileTouched(uncleanIg, []byte("# empty\n"), time.Now())
		if got := nativeGrepMatchedPaths(t, sub1, "NEEDLE"); !slices.Equal(got, []string{"main.go"}) {
			t.Fatalf("after unclean path NotifySearchFileTouched(.ignore): GrepTool = %q, want [main.go]", got)
		}
	})
}
