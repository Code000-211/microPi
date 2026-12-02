package checks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeStubScript(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// µPi: guards pythonChecker running ruff in both the python3 fallback path and when neither ty nor python3 is installed.
func TestPythonCheckerRunsRuffWithoutTy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stub scripts")
	}

	ruffStub := `last=""
for arg in "$@"; do
  last="$arg"
done
printf '%s:2:8: F401 [*] ` + "`os`" + ` imported but unused\n' "$last"
exit 1
`
	py3CleanStub := `exit 0
`
	py3SyntaxErrStub := `printf '3\t7\tSyntaxError: invalid syntax\n'
exit 1
`
	tyErrStub := `last=""
for arg in "$@"; do
  last="$arg"
done
printf '%s:4:1: error[unresolved-reference]: Name ` + "`missing`" + ` is not defined\n' "$last"
exit 1
`

	setupPath := func(t *testing.T, binDir string) {
		t.Helper()
		// Register cache reset BEFORE t.Setenv so LIFO cleanup restores PATH first, then clears pathCache.
		t.Cleanup(ResetPathCacheForTest)
		t.Setenv("PATH", binDir)
		ResetPathCacheForTest()
	}

	t.Run("python3 clean with ruff.toml", func(t *testing.T) {
		binDir := t.TempDir()
		writeStubScript(t, binDir, "python3", py3CleanStub)
		writeStubScript(t, binDir, "ruff", ruffStub)
		setupPath(t, binDir)

		proj := t.TempDir()
		if err := os.WriteFile(filepath.Join(proj, "ruff.toml"), []byte("line-length = 100\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyFile := filepath.Join(proj, "app.py")
		if err := os.WriteFile(pyFile, []byte("import os\nx = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		diags, err := pythonChecker.Run(t.Context(), pythonChecker.Unit(pyFile))
		if err != nil {
			t.Fatalf("pythonChecker.Run error: %v", err)
		}
		if len(diags) != 1 || diags[0].Severity != SeverityWarning || diags[0].Code != "F401" || diags[0].Line != 2 {
			t.Fatalf("diagnostics = %+v, want 1 ruff F401 warning on line 2", diags)
		}
	})

	t.Run("python3 syntax error plus ruff via pyproject.toml", func(t *testing.T) {
		binDir := t.TempDir()
		writeStubScript(t, binDir, "python3", py3SyntaxErrStub)
		writeStubScript(t, binDir, "ruff", ruffStub)
		setupPath(t, binDir)

		proj := t.TempDir()
		if err := os.WriteFile(filepath.Join(proj, "pyproject.toml"), []byte("[tool.ruff]\nline-length = 88\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyFile := filepath.Join(proj, "broken.py")
		if err := os.WriteFile(pyFile, []byte("import os\na = 1\ndef f(:\n    pass\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		diags, err := pythonChecker.Run(t.Context(), pythonChecker.Unit(pyFile))
		if err != nil {
			t.Fatalf("pythonChecker.Run error: %v", err)
		}
		var sawSyntax, sawRuff bool
		for _, d := range diags {
			if d.Severity == SeverityError && d.Line == 3 && strings.Contains(d.Message, "SyntaxError") {
				sawSyntax = true
			}
			if d.Severity == SeverityWarning && d.Code == "F401" {
				sawRuff = true
			}
		}
		if !sawSyntax || !sawRuff || len(diags) != 2 {
			t.Fatalf("diagnostics = %+v, want both python3 SyntaxError (line 3) and ruff F401 warning", diags)
		}
	})

	t.Run("no ty and no python3 with .ruff.toml", func(t *testing.T) {
		binDir := t.TempDir()
		writeStubScript(t, binDir, "ruff", ruffStub)
		setupPath(t, binDir)

		proj := t.TempDir()
		if err := os.WriteFile(filepath.Join(proj, ".ruff.toml"), []byte("line-length = 100\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyFile := filepath.Join(proj, "only_ruff.py")
		if err := os.WriteFile(pyFile, []byte("import os\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		diags, err := pythonChecker.Run(t.Context(), pythonChecker.Unit(pyFile))
		if err != nil {
			t.Fatalf("pythonChecker.Run error: %v", err)
		}
		if len(diags) != 1 || diags[0].Severity != SeverityWarning || diags[0].Code != "F401" {
			t.Fatalf("diagnostics = %+v, want 1 ruff F401 warning", diags)
		}
	})

	t.Run("ruff on PATH without ruff config is skipped", func(t *testing.T) {
		binDir := t.TempDir()
		writeStubScript(t, binDir, "python3", py3CleanStub)
		writeStubScript(t, binDir, "ruff", ruffStub)
		setupPath(t, binDir)

		proj := t.TempDir()
		pyFile := filepath.Join(proj, "plain.py")
		if err := os.WriteFile(pyFile, []byte("import os\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		diags, err := pythonChecker.Run(t.Context(), pythonChecker.Unit(pyFile))
		if err != nil {
			t.Fatalf("pythonChecker.Run error: %v", err)
		}
		if len(diags) != 0 {
			t.Fatalf("diagnostics = %+v, want 0 without ruff config", diags)
		}
	})

	t.Run("ty present with ruff configured", func(t *testing.T) {
		binDir := t.TempDir()
		writeStubScript(t, binDir, "ty", tyErrStub)
		writeStubScript(t, binDir, "ruff", ruffStub)
		setupPath(t, binDir)

		proj := t.TempDir()
		if err := os.WriteFile(filepath.Join(proj, "ruff.toml"), []byte("line-length = 100\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pyFile := filepath.Join(proj, "typed.py")
		if err := os.WriteFile(pyFile, []byte("import os\nmissing\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		diags, err := pythonChecker.Run(t.Context(), pythonChecker.Unit(pyFile))
		if err != nil {
			t.Fatalf("pythonChecker.Run error: %v", err)
		}
		var sawTy, sawRuff bool
		for _, d := range diags {
			if d.Severity == SeverityError && d.Code == "unresolved-reference" && d.Line == 4 {
				sawTy = true
			}
			if d.Severity == SeverityWarning && d.Code == "F401" {
				sawRuff = true
			}
		}
		if !sawTy || !sawRuff || len(diags) != 2 {
			t.Fatalf("diagnostics = %+v, want both ty error and ruff warning", diags)
		}
	})
}

type probeChecker struct {
	name      string
	matchesFn func(path string) bool
	unitFn    func(path string, self Checker) *CheckUnit
	runFn     func(ctx context.Context, unit *CheckUnit) ([]Diagnostic, error)
}

func (c *probeChecker) Name() string             { return c.name }
func (c *probeChecker) Matches(path string) bool { return c.matchesFn(path) }
func (c *probeChecker) Unit(path string) *CheckUnit {
	return c.unitFn(path, c)
}
func (c *probeChecker) Run(ctx context.Context, unit *CheckUnit) ([]Diagnostic, error) {
	return c.runFn(ctx, unit)
}

// µPi: guards BackgroundChecks running checker.Matches and checker.Unit outside b.mu so slow discovery cannot deadlock or block callers.
func TestBackgroundChecksDiscoveryRunsOutsideMutex(t *testing.T) {
	t.Run("discovery can query BackgroundChecks without deadlocking", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "a.go")

		var bc *BackgroundChecks
		var matchesCalls, unitCalls atomic.Int32
		checker := &probeChecker{
			name: "probe",
			matchesFn: func(p string) bool {
				matchesCalls.Add(1)
				_ = bc.Snapshot()
				_ = bc.Busy()
				_ = bc.Enabled()
				_ = bc.Runs("probe")
				return strings.HasSuffix(p, ".go")
			},
			unitFn: func(p string, self Checker) *CheckUnit {
				unitCalls.Add(1)
				_ = bc.Snapshot()
				_ = bc.Busy()
				_ = bc.Enabled()
				return &CheckUnit{Key: "probe:" + p, Checker: self, CWD: dir, File: p}
			},
			runFn: func(context.Context, *CheckUnit) ([]Diagnostic, error) {
				return nil, nil
			},
		}

		bc = NewBackgroundChecks(BackgroundChecksOptions{CWD: dir, Checkers: []Checker{checker}})
		defer bc.Dispose()

		bc.OnRead(file)
		bc.AwaitBaseline(t.Context(), file)
		bc.OnEdited(file)
		bc.Settle(t.Context(), nil)

		if matchesCalls.Load() < 3 || unitCalls.Load() < 3 {
			t.Fatalf("expected discovery across OnRead/AwaitBaseline/OnEdited, got matches=%d unit=%d", matchesCalls.Load(), unitCalls.Load())
		}
	})

	for _, action := range []string{"disable", "dispose"} {
		t.Run(action+" does not block on slow discovery and discards stale units", func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "slow.go")

			entered := make(chan struct{}, 2)
			release := make(chan struct{})
			var runCalls atomic.Int32

			checker := &probeChecker{
				name:      "slow",
				matchesFn: func(p string) bool { return strings.HasSuffix(p, ".go") },
				unitFn: func(p string, self Checker) *CheckUnit {
					entered <- struct{}{}
					<-release
					return &CheckUnit{Key: "slow:" + p, Checker: self, CWD: dir, File: p}
				},
				runFn: func(context.Context, *CheckUnit) ([]Diagnostic, error) {
					runCalls.Add(1)
					return nil, nil
				},
			}

			bc := NewBackgroundChecks(BackgroundChecksOptions{CWD: dir, Checkers: []Checker{checker}})
			defer bc.Dispose()

			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				bc.OnEdited(file)
			}()
			go func() {
				defer wg.Done()
				bc.OnRead(file)
			}()

			for range 2 {
				select {
				case <-entered:
				case <-time.After(2 * time.Second):
					close(release)
					t.Fatal("timed out waiting for Unit discovery to start")
				}
			}

			done := make(chan struct{})
			go func() {
				if action == "disable" {
					bc.SetEnabled(false)
				} else {
					bc.Dispose()
				}
				close(done)
			}()

			select {
			case <-done:
			case <-time.After(1 * time.Second):
				close(release)
				t.Fatalf("%s blocked while Unit discovery was in flight", action)
			}

			close(release)
			wg.Wait()
			time.Sleep(SettleDelay + 50*time.Millisecond)

			if runCalls.Load() != 0 {
				t.Fatalf("expected 0 checker runs after %s during discovery, got %d", action, runCalls.Load())
			}
			if bc.Busy() {
				t.Fatal("expected Busy() == false after discarding stale discovered units")
			}
		})
	}
}

// µPi: guards offloadArchsForDb mtime/size caching, deep-copy isolation, corruption/removal eviction, and concurrent access.
func TestOffloadArchsForDbCacheAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "kernel.hip")
	db := filepath.Join(dir, "compile_commands.json")

	writeDB := func(arch string) {
		t.Helper()
		payload, err := json.Marshal([]map[string]any{
			{
				"directory": dir,
				"file":      src,
				"command":   "hipcc --offload-arch=" + arch + " -c " + src,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(db, payload, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeDB("gfx1201")
	origInfo, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	origMod := origInfo.ModTime()

	got := offloadArchsForDb(db)
	if !slices.Equal(got[src], []string{"gfx1201"}) {
		t.Fatalf("initial offloadArchsForDb = %+v, want [gfx1201]", got)
	}

	// Mutating caller's returned map and slice must not corrupt cached data.
	got[src][0] = "corrupted"
	got["extra"] = []string{"gfx999"}
	got2 := offloadArchsForDb(db)
	if !slices.Equal(got2[src], []string{"gfx1201"}) {
		t.Fatalf("cache was mutated via returned slice: %+v", got2)
	}
	if _, ok := got2["extra"]; ok {
		t.Fatalf("cache was mutated via returned map: %+v", got2)
	}

	// Overwrite with identical length ("gfx1100" == 7 bytes like "gfx1201") and restore mtime: must serve cached value.
	writeDB("gfx1100")
	if err := os.Chtimes(db, origMod, origMod); err != nil {
		t.Fatal(err)
	}
	gotCached := offloadArchsForDb(db)
	if !slices.Equal(gotCached[src], []string{"gfx1201"}) {
		t.Fatalf("expected cache hit with same mtime and size, got %+v", gotCached)
	}

	// Advancing mtime must invalidate cache and read the updated arch.
	t1 := origMod.Add(2 * time.Second)
	if err := os.Chtimes(db, t1, t1); err != nil {
		t.Fatal(err)
	}
	gotUpdated := offloadArchsForDb(db)
	if !slices.Equal(gotUpdated[src], []string{"gfx1100"}) {
		t.Fatalf("expected cache reload after mtime change, got %+v", gotUpdated)
	}

	// Corrupt JSON with new mtime must return nil and evict stale entry.
	if err := os.WriteFile(db, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	t2 := origMod.Add(4 * time.Second)
	if err := os.Chtimes(db, t2, t2); err != nil {
		t.Fatal(err)
	}
	if bad := offloadArchsForDb(db); bad != nil {
		t.Fatalf("expected nil on invalid JSON, got %+v", bad)
	}

	// Restore valid JSON, then verify concurrent reads under -race and eviction on removal.
	writeDB("gfx1200")
	t3 := origMod.Add(6 * time.Second)
	if err := os.Chtimes(db, t3, t3); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				m := offloadArchsForDb(db)
				if !slices.Equal(m[src], []string{"gfx1200"}) {
					t.Errorf("concurrent offloadArchsForDb = %+v, want [gfx1200]", m)
					return
				}
				m[src][0] = "mutated"
			}
		})
	}
	wg.Wait()

	if err := os.Remove(db); err != nil {
		t.Fatal(err)
	}
	if afterRemove := offloadArchsForDb(db); afterRemove != nil {
		t.Fatalf("expected nil after removal, got %+v", afterRemove)
	}
	dbKey, _ := filepath.Abs(db)
	offloadArchsCacheMu.Lock()
	_, stillCached := offloadArchsCache[dbKey]
	offloadArchsCacheMu.Unlock()
	if stillCached {
		t.Fatal("expected removed compile_commands.json to be evicted from offloadArchsCache")
	}
}

// µPi: guards offloadArchsForDb against relative-path cache poisoning (omitted or relative directory entries) and backwards-mtime cache pinning.
func TestOffloadArchsForDbRelativePathAndBackwardsMtime(t *testing.T) {
	t.Run("relative db path with omitted directory produces canonical keys and does not poison buildsForGfx12", func(t *testing.T) {
		t.Setenv("HIP_OFFLOAD_ARCH", "")
		t.Setenv("HCC_AMDGPU_TARGET", "")
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}

		dbRel := filepath.FromSlash("./sub/../compile_commands.json")
		dbAbs := filepath.Join(cwd, "compile_commands.json")
		src11 := filepath.Join(cwd, "kernel11.hip")
		src12 := filepath.Join(cwd, "kernel12.hip")

		payload, err := json.Marshal([]map[string]any{
			{
				"file":    "kernel11.hip",
				"command": "hipcc --offload-arch=gfx1100 -c kernel11.hip",
			},
			{
				"directory": "",
				"file":      "kernel12.hip",
				"command":   "hipcc --offload-arch=gfx1201 -c kernel12.hip",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbAbs, payload, 0o644); err != nil {
			t.Fatal(err)
		}

		gotRel := offloadArchsForDb(dbRel)
		if !slices.Equal(gotRel[src11], []string{"gfx1100"}) || !slices.Equal(gotRel[src12], []string{"gfx1201"}) {
			t.Fatalf("offloadArchsForDb(%q) = %+v, want canonical keys %q->[gfx1100] and %q->[gfx1201]", dbRel, gotRel, src11, src12)
		}
		if _, hasRelative := gotRel["kernel11.hip"]; hasRelative {
			t.Fatalf("offloadArchsForDb(%q) produced non-canonical relative key: %+v", dbRel, gotRel)
		}

		gotAbs := offloadArchsForDb(dbAbs)
		if !slices.Equal(gotAbs[src11], []string{"gfx1100"}) || !slices.Equal(gotAbs[src12], []string{"gfx1201"}) {
			t.Fatalf("offloadArchsForDb(%q) after relative call = %+v, want canonical keys", dbAbs, gotAbs)
		}
		if buildsForGfx12(src11, dbAbs) {
			t.Fatalf("buildsForGfx12(%q, %q) = true, want false for gfx1100 file", src11, dbAbs)
		}
		if !buildsForGfx12(src12, dbAbs) {
			t.Fatalf("buildsForGfx12(%q, %q) = false, want true for gfx1201 file", src12, dbAbs)
		}
	})

	t.Run("relative db path with relative directory field resolves relative to db directory", func(t *testing.T) {
		t.Setenv("HIP_OFFLOAD_ARCH", "")
		t.Setenv("HCC_AMDGPU_TARGET", "")
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}

		dbRel := filepath.FromSlash("./sub/../compile_commands.json")
		dbAbs := filepath.Join(cwd, "compile_commands.json")
		subSrc11 := filepath.Join(cwd, "sub", "kernel11.hip")
		subSrc12 := filepath.Join(cwd, "sub", "kernel12.hip")

		payload, err := json.Marshal([]map[string]any{
			{
				"directory": "sub",
				"file":      "kernel11.hip",
				"command":   "hipcc --offload-arch=gfx1100 -c kernel11.hip",
			},
			{
				"directory": "./sub",
				"file":      "kernel12.hip",
				"command":   "hipcc --offload-arch=gfx1201 -c kernel12.hip",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbAbs, payload, 0o644); err != nil {
			t.Fatal(err)
		}

		gotRel := offloadArchsForDb(dbRel)
		if !slices.Equal(gotRel[subSrc11], []string{"gfx1100"}) || !slices.Equal(gotRel[subSrc12], []string{"gfx1201"}) {
			t.Fatalf("offloadArchsForDb(%q) = %+v, want canonical keys %q and %q", dbRel, gotRel, subSrc11, subSrc12)
		}

		gotAbs := offloadArchsForDb(dbAbs)
		if !slices.Equal(gotAbs[subSrc11], []string{"gfx1100"}) || !slices.Equal(gotAbs[subSrc12], []string{"gfx1201"}) {
			t.Fatalf("offloadArchsForDb(%q) after relative call = %+v", dbAbs, gotAbs)
		}
		if buildsForGfx12(subSrc11, dbAbs) {
			t.Fatalf("buildsForGfx12(%q, %q) = true, want false for gfx1100 file", subSrc11, dbAbs)
		}
		if !buildsForGfx12(subSrc12, dbAbs) {
			t.Fatalf("buildsForGfx12(%q, %q) = false, want true for gfx1201 file", subSrc12, dbAbs)
		}
	})

	t.Run("backwards mtime updates cache entry instead of pinning older higher mtime", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "kernel.hip")
		db := filepath.Join(dir, "compile_commands.json")

		writeDB := func(arch string, mod time.Time) {
			t.Helper()
			payload, err := json.Marshal([]map[string]any{
				{
					"directory": dir,
					"file":      src,
					"command":   "hipcc --offload-arch=" + arch + " -c " + src,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(db, payload, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(db, mod, mod); err != nil {
				t.Fatal(err)
			}
		}

		newer := time.Now().Truncate(time.Second)
		older := newer.Add(-10 * time.Second)

		writeDB("gfx1201", newer)
		if got := offloadArchsForDb(db); !slices.Equal(got[src], []string{"gfx1201"}) {
			t.Fatalf("initial offloadArchsForDb = %+v, want [gfx1201]", got)
		}

		// Simulate git checkout replacing the file with an older mtime.
		writeDB("gfx1100", older)
		if got := offloadArchsForDb(db); !slices.Equal(got[src], []string{"gfx1100"}) {
			t.Fatalf("backwards-mtime offloadArchsForDb = %+v, want [gfx1100]", got)
		}

		// Overwrite with identical size and the same older mtime: cache must hit and serve gfx1100.
		writeDB("gfx1200", older)
		if got := offloadArchsForDb(db); !slices.Equal(got[src], []string{"gfx1100"}) {
			t.Fatalf("expected cache hit after backwards-mtime refresh, got %+v", got)
		}
	})
}

// µPi: guards SanitizeCompileFlags against panicking or emitting empty --offload-arch= on blank/delimiter-only HIP env vars.
func TestSanitizeCompileFlagsHipOffloadArchEnv(t *testing.T) {
	cases := []struct {
		name string
		hcc  string
		hip  string
		want string
	}{
		{name: "both empty", hcc: "", hip: "", want: "gfx1100"},
		{name: "hcc comma only", hcc: ",", hip: "", want: "gfx1100"},
		{name: "hcc semicolon only", hcc: ";", hip: "", want: "gfx1100"},
		{name: "hcc spaces only", hcc: "  ", hip: "", want: "gfx1100"},
		{name: "hcc delimiters and spaces", hcc: ", ; ", hip: "", want: "gfx1100"},
		{name: "hcc padded token", hcc: " , gfx1101 , ", hip: "", want: "gfx1101"},
		{name: "hcc blank falls back to hip", hcc: " , ", hip: "gfx1201", want: "gfx1201"},
		{name: "hip multiple tokens", hcc: "", hip: " ; gfx1200 , gfx1201", want: "gfx1200"},
		{name: "hip delimiters only", hcc: "", hip: ",;", want: "gfx1100"},
		{name: "hcc semicolon separated", hcc: "gfx942;gfx1100", hip: "", want: "gfx942"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HCC_AMDGPU_TARGET", tc.hcc)
			t.Setenv("HIP_OFFLOAD_ARCH", tc.hip)

			flags := SanitizeCompileFlags(nil, "/proj/kernel.hip", "/proj", "")
			wantFlag := "--offload-arch=" + tc.want
			if !slices.Contains(flags, wantFlag) {
				t.Fatalf("flags = %v, want %q", flags, wantFlag)
			}
			if slices.Contains(flags, "--offload-arch=") {
				t.Fatalf("flags contain empty --offload-arch=: %v", flags)
			}
		})
	}
}

// µPi: guards jsonChecker excluding tsconfig*.json and jsconfig*.json case-insensitively on basename while checking ordinary JSON files.
func TestJSONCheckerExcludesTsAndJsConfigs(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/proj/tsconfig.json", false},
		{"/proj/tsconfig.app.json", false},
		{"/proj/tsconfig.node.json", false},
		{"/proj/tsconfig.base.json", false},
		{"/proj/tsconfig-build.json", false},
		{"/proj/TSCONFIG.JSON", false},
		{"/proj/TsConfig.Base.Json", false},
		{"/proj/jsconfig.json", false},
		{"/proj/jsconfig.node.json", false},
		{"/proj/JSCONFIG.APP.JSON", false},
		{"/proj/tsconfig.jsonc", false},
		{"/proj/package.json", true},
		{"/proj/my-tsconfig.json", true},
		{"/proj/my-jsconfig.json", true},
		{"/proj/tsconfig/settings.json", true},
		{"/proj/jsconfig/data.json", true},
		{"/proj/DATA.JSON", true},
	}

	for _, tc := range cases {
		if got := jsonChecker.Matches(tc.path); got != tc.want {
			t.Errorf("jsonChecker.Matches(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// µPi: guards AllSessionCheckers returning all checkers regardless of PI_CHECKS=off while SessionCheckers still honors PI_CHECKS=off.
func TestAllSessionCheckersIgnoresPiChecksOff(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CHECKS", "off")

	if got := SessionCheckers(nil, dir); len(got) != 0 {
		t.Fatalf("SessionCheckers with PI_CHECKS=off returned %d checkers, want 0", len(got))
	}

	all := AllSessionCheckers(nil, dir)
	wantLen := len(DefaultCheckers())
	hasClang := clangBinary() != ""
	if hasClang {
		wantLen++
	}
	if len(all) != wantLen {
		t.Fatalf("AllSessionCheckers returned %d checkers, want %d", len(all), wantLen)
	}
	if hasClang && all[len(all)-1].Name() != "cpp" {
		t.Fatalf("last checker = %q, want cpp", all[len(all)-1].Name())
	}
}

// µPi: guards BackgroundChecks lazy initialization (Disabled + InitCheckers) including idempotence, empty init, and concurrent toggle/dispose races.
func TestBackgroundChecksLazyInit(t *testing.T) {
	t.Run("starts disabled and initializes once on SetEnabled(true)", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "main.go")

		var initCalls atomic.Int32
		var runCalls atomic.Int32
		stub := &stubChecker{
			name:    "stub",
			matches: func(p string) bool { return strings.HasSuffix(p, ".go") },
			runFn: func(context.Context, *CheckUnit) ([]Diagnostic, error) {
				runCalls.Add(1)
				return []Diagnostic{{File: file, Line: 1, Column: 1, Severity: SeverityWarning, Code: "W1", Message: "lint"}}, nil
			},
		}

		bc := NewBackgroundChecks(BackgroundChecksOptions{
			CWD:      dir,
			Disabled: true,
			InitCheckers: func() []Checker {
				initCalls.Add(1)
				return []Checker{stub}
			},
		})
		defer bc.Dispose()

		if bc.Enabled() || bc.Runs("stub") || initCalls.Load() != 0 {
			t.Fatalf("initial state: Enabled=%v Runs=%v initCalls=%d", bc.Enabled(), bc.Runs("stub"), initCalls.Load())
		}
		snap := bc.Snapshot()
		if snap.Enabled || snap.Busy || snap.Diagnostics == nil || len(snap.Diagnostics) != 0 {
			t.Fatalf("unexpected initial snapshot: %+v", snap)
		}

		bc.OnRead(file)
		bc.AwaitBaseline(t.Context(), file)
		bc.OnEdited(file)
		if initCalls.Load() != 0 || runCalls.Load() != 0 {
			t.Fatalf("disabled operations triggered init=%d run=%d", initCalls.Load(), runCalls.Load())
		}

		snapCh := make(chan CheckSnapshot, 16)
		unsub := bc.Subscribe(func() {
			snapCh <- bc.Snapshot()
		})
		defer unsub()

		if !bc.SetEnabled(true) {
			t.Fatal("SetEnabled(true) = false, want true")
		}
		if initCalls.Load() != 1 || !bc.Enabled() || !bc.Runs("stub") {
			t.Fatalf("after enable: initCalls=%d Enabled=%v Runs=%v", initCalls.Load(), bc.Enabled(), bc.Runs("stub"))
		}
		select {
		case s := <-snapCh:
			if !s.Enabled {
				t.Fatalf("subscriber snapshot Enabled=false, want true")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for enable subscriber notification")
		}

		bc.OnEdited(file)
		bc.WaitForIdle(t.Context(), 2*time.Second)
		if got := bc.Snapshot(); len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != "W1" {
			t.Fatalf("expected diagnostics after lazy enable + edit, got %+v", got)
		}

		// Repeated enable/disable/enable must not re-invoke InitCheckers.
		if !bc.SetEnabled(true) {
			t.Fatal("second SetEnabled(true) = false, want true")
		}
		if bc.SetEnabled(false) {
			t.Fatal("SetEnabled(false) = true, want false")
		}
		if !bc.SetEnabled(true) {
			t.Fatal("re-enable SetEnabled(true) = false, want true")
		}
		if initCalls.Load() != 1 {
			t.Fatalf("initCalls = %d, want 1", initCalls.Load())
		}
	})

	for _, emptyKind := range []string{"nil", "empty slice"} {
		t.Run("empty InitCheckers ("+emptyKind+") returns false and stays disabled", func(t *testing.T) {
			var initCalls atomic.Int32
			bc := NewBackgroundChecks(BackgroundChecksOptions{
				CWD:      t.TempDir(),
				Disabled: true,
				InitCheckers: func() []Checker {
					initCalls.Add(1)
					if emptyKind == "nil" {
						return nil
					}
					return []Checker{}
				},
			})
			defer bc.Dispose()

			var notifications atomic.Int32
			unsub := bc.Subscribe(func() { notifications.Add(1) })
			defer unsub()

			if bc.SetEnabled(true) {
				t.Fatal("SetEnabled(true) = true with empty InitCheckers, want false")
			}
			if bc.Enabled() || initCalls.Load() != 1 || notifications.Load() != 0 {
				t.Fatalf("after empty init: Enabled=%v initCalls=%d notifications=%d", bc.Enabled(), initCalls.Load(), notifications.Load())
			}
			if bc.SetEnabled(true) {
				t.Fatal("second SetEnabled(true) = true, want false")
			}
			if initCalls.Load() != 1 || notifications.Load() != 0 {
				t.Fatalf("after second empty enable: initCalls=%d notifications=%d", initCalls.Load(), notifications.Load())
			}
		})
	}

	t.Run("Disabled true with pre-supplied Checkers and nil InitCheckers", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "a.go")
		var runCalls atomic.Int32
		stub := &stubChecker{
			name:    "stub",
			matches: func(p string) bool { return strings.HasSuffix(p, ".go") },
			runFn: func(context.Context, *CheckUnit) ([]Diagnostic, error) {
				runCalls.Add(1)
				return nil, nil
			},
		}

		bc := NewBackgroundChecks(BackgroundChecksOptions{
			CWD:      dir,
			Checkers: []Checker{stub},
			Disabled: true,
		})
		defer bc.Dispose()

		if bc.Enabled() {
			t.Fatal("expected disabled initially")
		}
		if !bc.SetEnabled(true) {
			t.Fatal("SetEnabled(true) = false, want true")
		}
		bc.OnEdited(file)
		bc.WaitForIdle(t.Context(), 2*time.Second)
		if runCalls.Load() == 0 {
			t.Fatal("expected pre-supplied checker to run after SetEnabled(true)")
		}
	})

	t.Run("concurrent SetEnabled OnRead AwaitBaseline OnEdited Snapshot Runs", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "race.go")

		var bc *BackgroundChecks
		var initCalls atomic.Int32
		stub := &stubChecker{
			name:    "race",
			matches: func(p string) bool { return strings.HasSuffix(p, ".go") },
			runFn: func(context.Context, *CheckUnit) ([]Diagnostic, error) {
				return nil, nil
			},
		}

		bc = NewBackgroundChecks(BackgroundChecksOptions{
			CWD:      dir,
			Disabled: true,
			InitCheckers: func() []Checker {
				initCalls.Add(1)
				// Calling Snapshot inside InitCheckers verifies b.mu is not held.
				_ = bc.Snapshot()
				time.Sleep(15 * time.Millisecond)
				return []Checker{stub}
			},
		})
		defer bc.Dispose()

		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				switch id % 4 {
				case 0:
					if !bc.SetEnabled(true) {
						t.Errorf("goroutine %d: SetEnabled(true) = false, want true", id)
					}
				case 1:
					bc.OnRead(file)
					bc.AwaitBaseline(t.Context(), file)
				case 2:
					bc.OnEdited(file)
					_ = bc.Runs("race")
				case 3:
					_ = bc.Snapshot()
					_ = bc.Busy()
					_ = bc.Runs("race")
				}
			}(i)
		}
		wg.Wait()
		bc.WaitForIdle(t.Context(), 2*time.Second)

		if initCalls.Load() != 1 {
			t.Fatalf("initCalls = %d, want 1", initCalls.Load())
		}
		if !bc.Enabled() || !bc.Runs("race") {
			t.Fatalf("expected enabled after concurrent init: Enabled=%v Runs=%v", bc.Enabled(), bc.Runs("race"))
		}
	})

	for _, action := range []string{"disable", "dispose"} {
		t.Run(action+" during slow InitCheckers", func(t *testing.T) {
			dir := t.TempDir()
			entered := make(chan struct{})
			release := make(chan struct{})
			stub := &stubChecker{
				name:    "slow",
				matches: func(string) bool { return true },
				runFn:   func(context.Context, *CheckUnit) ([]Diagnostic, error) { return nil, nil },
			}

			bc := NewBackgroundChecks(BackgroundChecksOptions{
				CWD:      dir,
				Disabled: true,
				InitCheckers: func() []Checker {
					close(entered)
					<-release
					return []Checker{stub}
				},
			})
			defer bc.Dispose()

			enableResult := make(chan bool, 1)
			go func() {
				enableResult <- bc.SetEnabled(true)
			}()

			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("timed out waiting for InitCheckers to start")
			}

			actionDone := make(chan struct{})
			go func() {
				if action == "disable" {
					bc.SetEnabled(false)
				} else {
					bc.Dispose()
				}
				close(actionDone)
			}()

			select {
			case <-actionDone:
			case <-time.After(1 * time.Second):
				close(release)
				t.Fatalf("%s blocked while InitCheckers was in flight", action)
			}

			close(release)
			if got := <-enableResult; got {
				t.Fatalf("SetEnabled(true) returned true despite concurrent %s", action)
			}
			if bc.Enabled() {
				t.Fatalf("Enabled() = true despite concurrent %s", action)
			}
		})
	}
}
