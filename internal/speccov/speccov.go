// Package speccov is the runtime half of the Lean-spec coverage mechanism
// (plan slice S5): tests carry claims by calling SatisfiesLeanClaim with the
// claim ref <id>:<12-hex-hash-prefix> from formal/spec_manifest.csexp. Each
// call validates the ref shape and appends one JSON-lines record to a runtime
// catalog so a later reconciliation step (S6/T7) can compare what actually
// ran against the manifest.
//
// The static counterpart lives in coding/workflows/spec_coverage_test.go,
// which go/ast-scans the test packages for satisfies_lean_claim call sites
// and checks them against the manifest in both directions.
//
// Catalog file:
//   - Path: env SPEC_COV_CATALOG, else filepath.Join(os.TempDir(),
//     "pig-spec-coverage-catalog.jsonl").
//   - Format: one JSON object per line, fields id, ref, test, pkg (see
//     Entry). Appends are O_APPEND single writes; records are never
//     rewritten, so concurrent test binaries can append safely. The catalog
//     grows across runs; reconciliation (T7) dedupes by (ref, test).
package speccov

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// refRE pins the N20 claim-ref shape: <id>:<first 12 hex chars of the
// claim's scoped content hash>. The id is any non-empty run without a colon
// (manifest ids look like TW-NO-ORPHANS).
var refRE = regexp.MustCompile(`^[^:]+:[0-9a-f]{12}$`)

// ValidateRef reports whether ref has the claim-ref shape <id>:<12-hex>.
// The hash-prefix-to-manifest match is NOT checked here (that needs the
// manifest, which only the coverage scan reads); this validates shape only.
func ValidateRef(ref string) error {
	if !refRE.MatchString(ref) {
		return fmt.Errorf("claim ref %q must be <id>:<12 lowercase hex chars>, e.g. TW-NO-ORPHANS:dc031adc0b17", ref)
	}
	return nil
}

// Entry is one JSON-lines catalog record appended per SatisfiesLeanClaim call.
type Entry struct {
	ID   string `json:"id"`   // claim id (part before the colon in Ref)
	Ref  string `json:"ref"`  // full claim ref <id>:<12-hex>
	Test string `json:"test"` // testing.TB name at the call site
	Pkg  string `json:"pkg"`  // module-relative package dir of the call site
}

// CatalogPath returns the runtime catalog file path: the SPEC_COV_CATALOG
// env value, else os.TempDir()/pig-spec-coverage-catalog.jsonl.
func CatalogPath() string {
	if p := os.Getenv("SPEC_COV_CATALOG"); p != "" {
		return p
	}
	return filepath.Join(os.TempDir(), "pig-spec-coverage-catalog.jsonl")
}

// SatisfiesLeanClaim records that the running test satisfies the Lean claim
// identified by ref (<id>:<12-hex> from formal/spec_manifest.csexp). It fails
// the test on a malformed ref or an unwritable catalog: the call IS the
// coverage mechanism (it replaced `// spec:` markers), so a call that cannot
// validate or catalog must not pass silently.
func SatisfiesLeanClaim(t testing.TB, ref string) {
	t.Helper()
	if err := ValidateRef(ref); err != nil {
		t.Fatalf("speccov: %s", err)
	}
	id, _, _ := strings.Cut(ref, ":")
	entry := Entry{ID: id, Ref: ref, Test: t.Name(), Pkg: callerPkg(t)}
	line, err := json.Marshal(entry)
	if err != nil {
		t.Fatalf("speccov: encoding catalog record: %v", err)
	}
	path := CatalogPath()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("speccov: opening catalog %s: %v", path, err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatalf("speccov: appending to catalog %s: %v", path, err)
	}
}

// callerPkg returns the module-relative package directory of the package
// that called SatisfiesLeanClaim (e.g. "coding/workflows"), found by walking
// up from the caller's directory to the nearest go.mod. If no go.mod is
// reachable it falls back to the caller's directory base name.
//
// The call-site frame is found by walking the stack and skipping frames from
// non-test sources inside the internal/speccov package itself
// (SatisfiesLeanClaim, this helper, any future wrapper). A fixed
// runtime.Caller depth is wrong here: Caller(1) resolved to
// SatisfiesLeanClaim's own frame, stamping EVERY record "internal/speccov"
// regardless of the real caller (board N31). _test.go frames are kept even
// when they sit in this package's directory: an in-package test call site is
// a real call site, honestly stamped "internal/speccov". If no frame survives
// the skip, the stamp falls back to this package's own directory.
func callerPkg(t testing.TB) string {
	t.Helper()
	_, selfFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("speccov: cannot resolve caller file for the coverage catalog")
	}
	selfDir := filepath.Dir(selfFile)
	pkgDir := selfDir
	for skip := 1; ; skip++ {
		_, file, _, ok := runtime.Caller(skip)
		if !ok {
			break
		}
		if dir := filepath.Dir(file); dir != selfDir || strings.HasSuffix(file, "_test.go") {
			pkgDir = dir
			break
		}
	}
	root := pkgDir
	for {
		modPath := filepath.Join(root, "go.mod")
		if _, err := os.ReadFile(modPath); err == nil {
			if rel, err := filepath.Rel(root, pkgDir); err == nil {
				return filepath.ToSlash(rel)
			}
			return filepath.Base(pkgDir)
		}
		parent := filepath.Dir(root)
		if parent == root {
			return filepath.Base(pkgDir)
		}
		root = parent
	}
}

// ReadCatalog parses the catalog file at path (pass CatalogPath() for the
// default location), returning one Entry per JSON line. Malformed lines are
// errors, not skips: the catalog is only written by this package. This is
// the documented reader hook for the S6/T7 reconciliation step, which is not
// yet in tree.
func ReadCatalog(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var entries []Entry
	sc := bufio.NewScanner(f)
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			return nil, fmt.Errorf("catalog %s line %d: %w", path, lineNo, err)
		}
		if err := ValidateRef(e.Ref); err != nil {
			return nil, fmt.Errorf("catalog %s line %d: %w", path, lineNo, err)
		}
		entries = append(entries, e)
	}
	return entries, sc.Err()
}
