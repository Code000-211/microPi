package checks

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// µPi: guards Lean 4 NDJSON + plain-text diagnostic parsing (0-based -> 1-based column, error/warning/info).
func TestParseLeanDiagnostics(t *testing.T) {
	cwd := "/tmp/leanproj"
	fallback := "/tmp/leanproj/Main.lean"
	raw := strings.Join([]string{
		`{"fileName":"Main.lean","pos":{"line":10,"column":4},"severity":"error","data":"unknown identifier 'foo'"}`,
		`{"fileName":"Main.lean","pos":{"line":14,"column":0},"severity":"warning","data":"declaration uses 'sorry'"}`,
		`{"fileName":"Main.lean","pos":{"line":20,"column":2},"severity":"information","data":"Nat : Type"}`,
		`Other.lean:3:7: error: type mismatch`,
	}, "\n")

	diags := parseLeanDiagnostics(raw, fallback, cwd)
	if len(diags) != 3 {
		t.Fatalf("got %d diagnostics, want 3: %+v", len(diags), diags)
	}
	if diags[0].File != filepath.Join(cwd, "Main.lean") || diags[0].Line != 10 || diags[0].Column != 5 || diags[0].Severity != SeverityError || diags[0].Message != "unknown identifier 'foo'" {
		t.Fatalf("diags[0] = %+v", diags[0])
	}
	if diags[1].Line != 14 || diags[1].Column != 1 || diags[1].Severity != SeverityWarning || !strings.Contains(diags[1].Message, "sorry") {
		t.Fatalf("diags[1] = %+v", diags[1])
	}
	if diags[2].File != filepath.Join(cwd, "Other.lean") || diags[2].Line != 3 || diags[2].Column != 7 || diags[2].Severity != SeverityError {
		t.Fatalf("diags[2] = %+v", diags[2])
	}
}

// µPi: guards that Lean 4 checker caches `lake env` per Lake project root so warm edits call `lean --json`
// directly with zero `lake` startup overhead, and invalidates the cache when lakefile.toml changes.
func TestLeanCheckerCachesLakeEnvAndRunsDirectly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub test requires POSIX sh")
	}

	binDir := t.TempDir()
	projDir := t.TempDir()
	lakeCountFile := filepath.Join(t.TempDir(), "lake.count")
	leanPathSeenFile := filepath.Join(t.TempDir(), "lean_path.seen")

	lakeStub := filepath.Join(binDir, "lake")
	lakeScript := "#!/bin/sh\n" +
		"echo x >> \"" + lakeCountFile + "\"\n" +
		"echo \"LEAN_PATH=/fake/olean/lib\"\n" +
		"echo \"PATH=" + binDir + ":/usr/bin:/bin\"\n"
	if err := os.WriteFile(lakeStub, []byte(lakeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	leanStub := filepath.Join(binDir, "lean")
	leanScript := "#!/bin/sh\n" +
		"echo \"$LEAN_PATH\" > \"" + leanPathSeenFile + "\"\n" +
		"echo '{\"fileName\":\"Main.lean\",\"pos\":{\"line\":2,\"column\":3},\"severity\":\"error\",\"data\":\"unknown tactic\"}'\n" +
		"exit 1\n"
	if err := os.WriteFile(leanStub, []byte(leanScript), 0o755); err != nil {
		t.Fatal(err)
	}

	lakefile := filepath.Join(projDir, "lakefile.toml")
	if err := os.WriteFile(lakefile, []byte("name = \"demo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	leanFile := filepath.Join(projDir, "Main.lean")
	if err := os.WriteFile(leanFile, []byte("theorem t : True := by foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ResetPathCacheForTest()
	ResetLeanEnvCacheForTest()
	t.Cleanup(func() {
		ResetPathCacheForTest()
		ResetLeanEnvCacheForTest()
	})

	if !leanChecker.Matches(leanFile) {
		t.Fatal("leanChecker should match .lean files")
	}
	unit := leanChecker.Unit(leanFile)
	if unit == nil || unit.CWD != projDir {
		t.Fatalf("unexpected unit: %+v (want CWD=%s)", unit, projDir)
	}

	// Check 1 (cold): probes `lake env` once, then invokes `lean --json` with cached LEAN_PATH.
	diags1, err := leanChecker.Run(context.Background(), unit)
	if err != nil {
		t.Fatalf("first Run failed: %v", err)
	}
	if len(diags1) != 1 || diags1[0].Message != "unknown tactic" || diags1[0].Column != 4 {
		t.Fatalf("unexpected diags1: %+v", diags1)
	}
	if seen, _ := os.ReadFile(leanPathSeenFile); strings.TrimSpace(string(seen)) != "/fake/olean/lib" {
		t.Fatalf("lean did not receive cached LEAN_PATH, got %q", string(seen))
	}

	// Check 2 (warm): MUST NOT call `lake` again.
	diags2, err := leanChecker.Run(context.Background(), unit)
	if err != nil {
		t.Fatalf("second Run failed: %v", err)
	}
	if len(diags2) != 1 {
		t.Fatalf("unexpected diags2: %+v", diags2)
	}
	countRaw, _ := os.ReadFile(lakeCountFile)
	if got := len(strings.Fields(string(countRaw))); got != 1 {
		t.Fatalf("expected lake to be called 1 time across 2 checks (warm cache), got %d", got)
	}

	// Modifying lakefile.toml invalidates the cache and triggers a fresh lake env probe.
	future := time.Now().Add(2 * time.Second)
	if err := os.WriteFile(lakefile, []byte("name = \"demo\"\nversion = \"0.2\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(lakefile, future, future)

	if _, err := leanChecker.Run(context.Background(), unit); err != nil {
		t.Fatalf("third Run after lakefile change failed: %v", err)
	}
	countRaw, _ = os.ReadFile(lakeCountFile)
	if got := len(strings.Fields(string(countRaw))); got != 2 {
		t.Fatalf("expected lake cache invalidation after lakefile edit (2 calls), got %d", got)
	}
}
