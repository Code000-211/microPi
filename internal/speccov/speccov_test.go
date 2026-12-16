package speccov

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateRef pins the N20 claim-ref shape accepted by SatisfiesLeanClaim:
// <id>:<exactly 12 lowercase hex chars>.
func TestValidateRef(t *testing.T) {
	valid := []string{
		"TW-NO-ORPHANS:dc031adc0b17",
		"SW-SWARM-INV:11aac844d9a5",
		"A:000000000000",
	}
	for _, ref := range valid {
		if err := ValidateRef(ref); err != nil {
			t.Errorf("ValidateRef(%q) = %v, want nil", ref, err)
		}
	}
	invalid := []string{
		"",                            // empty
		"TW-NO-ORPHANS",               // no hash
		"TW-NO-ORPHANS:",              // empty hash
		"TW-NO-ORPHANS:dc031adc0b1",   // 11 hex chars
		"TW-NO-ORPHANS:dc031adc0b177", // 13 hex chars
		"TW-NO-ORPHANS:DC031ADC0B17",  // uppercase hex
		"TW-NO-ORPHANS:dc031adc0b1g",  // non-hex char
		"a:b:dc031adc0b17",            // extra colon
	}
	for _, ref := range invalid {
		if err := ValidateRef(ref); err == nil {
			t.Errorf("ValidateRef(%q) = nil, want shape error", ref)
		}
	}
}

// TestSatisfiesLeanClaimCatalog pins the runtime catalog contract T7
// reconciles against: one JSON-lines record per call with id, ref, test, pkg,
// written to SPEC_COV_CATALOG.
func TestSatisfiesLeanClaimCatalog(t *testing.T) {
	catalog := filepath.Join(t.TempDir(), "catalog.jsonl")
	t.Setenv("SPEC_COV_CATALOG", catalog)

	SatisfiesLeanClaim(t, "TW-UNIQUE-ORCH:792830461207")
	SatisfiesLeanClaim(t, "TW-GATE-UNANIMITY:463e0775edf9")

	entries, err := ReadCatalog(catalog)
	if err != nil {
		t.Fatalf("ReadCatalog(%s): %v", catalog, err)
	}
	if len(entries) != 2 {
		t.Fatalf("catalog has %d entries, want 2: %+v", len(entries), entries)
	}
	for i, want := range []Entry{
		{ID: "TW-UNIQUE-ORCH", Ref: "TW-UNIQUE-ORCH:792830461207"},
		{ID: "TW-GATE-UNANIMITY", Ref: "TW-GATE-UNANIMITY:463e0775edf9"},
	} {
		got := entries[i]
		if got.ID != want.ID || got.Ref != want.Ref {
			t.Errorf("catalog entry %d = %+v, want id %q ref %q", i, got, want.ID, want.Ref)
		}
		if !strings.Contains(got.Test, "TestSatisfiesLeanClaimCatalog") {
			t.Errorf("catalog entry %d test = %q, want the calling test name", i, got.Test)
		}
		// pkg must be the CALLING package: this call site is in this
		// package's own test file, so the correct stamp is internal/speccov.
		// (The N31 bug stamped "internal/speccov" for every caller via a wrong
		// runtime.Caller depth, so this value alone cannot distinguish fixed
		// from buggy; the distinguishing check is reconcileSpecCatalog in
		// coding/workflows, which now requires records from external packages
		// to carry that package's real dir.)
		if got.Pkg != "internal/speccov" {
			t.Errorf("catalog entry %d pkg = %q, want internal/speccov (this test's package)", i, got.Pkg)
		}
	}

	// Appends across separate calls accumulate, never rewrite.
	data, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2 {
		t.Fatalf("catalog has %d lines, want 2", len(lines))
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.Split(strings.TrimSpace(string(data)), "\n")[0]), &rec); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"id", "ref", "test", "pkg"} {
		if _, ok := rec[field]; !ok {
			t.Errorf("catalog record missing field %q: %v", field, rec)
		}
	}
}

// TestReadCatalogRejectsGarbage pins that the T7 reader hook fails loudly on
// a malformed catalog instead of silently dropping records.
func TestReadCatalogRejectsGarbage(t *testing.T) {
	catalog := filepath.Join(t.TempDir(), "catalog.jsonl")
	if err := os.WriteFile(catalog, []byte("{not json}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalog(catalog); err == nil {
		t.Fatal("ReadCatalog accepted a malformed line, want error")
	}
	// Well-formed JSON but a malformed ref is also rejected.
	if err := os.WriteFile(catalog, []byte(`{"id":"X","ref":"bad","test":"T","pkg":"p"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCatalog(catalog); err == nil {
		t.Fatal("ReadCatalog accepted a bad ref, want error")
	}
}
