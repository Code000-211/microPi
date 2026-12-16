package specsexp

// Fixture-corpus parity (slice S8, plan.md "S8 fixture corpus"): every
// behavioral fixture under formal/fixtures must parse with this package's
// parser (the same grammar the Lean Sexp side implements and the Lean
// Fixtures.lean corpus check consumes) and round-trip through the canonical
// writer byte-identically. This is the Go half of the two-sided pin; the Lean
// half (formal/Fixtures.lean) additionally verifies each fixture's expected
// outcome against the Lean model.

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFixturesParseAndCanonicalRoundTrip(t *testing.T) {
	dir := filepath.Join("..", "..", "formal", "fixtures")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".csexp") {
			continue
		}
		count++
		t.Run(e.Name(), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			term, err := Parse(data)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			canon := Write(term)
			term2, err := Parse(canon)
			if err != nil {
				t.Fatalf("re-parse of canonical form: %v", err)
			}
			if !reflect.DeepEqual(term, term2) {
				t.Fatalf("canonical round-trip changed the term")
			}
			if canon2 := Write(term2); !bytes.Equal(canon, canon2) {
				t.Fatalf("canonical form not idempotent")
			}
			if !bytes.Equal(data, canon) {
				t.Errorf("fixture file is not committed in canonical form; got:\n%s\nwant:\n%s",
					data, canon)
			}
		})
	}
	if count == 0 {
		t.Fatalf("no *.csexp fixtures found in %s", dir)
	}
	t.Logf("%d fixtures parsed and round-tripped", count)
}
