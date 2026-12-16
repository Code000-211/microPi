// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCiteRe(t *testing.T) {
	cases := []struct {
		in   string
		want []string // captured groups of the first match; nil => no match
	}{
		{"(teamwork.go L87-108)", []string{"teamwork.go L87-108", "teamwork.go", "87", "108"}},
		{"(teamwork.go L99)", []string{"teamwork.go L99", "teamwork.go", "99", ""}},
		{"`teamwork_gates.go` L246-250 (CLEAN)", []string{"teamwork_gates.go` L246-250", "teamwork_gates.go", "246", "250"}},
		{"(swarm.go L861-863 µPi)", []string{"swarm.go L861-863", "swarm.go", "861", "863"}},
		{"(config.go L22/24/78-84)", []string{"config.go L22", "config.go", "22", ""}},
		{"(teamwork.go L338+)", []string{"teamwork.go L338", "teamwork.go", "338", ""}},
		{"(coding/workflows/state.go L337-356)", []string{"coding/workflows/state.go L337-356", "coding/workflows/state.go", "337", "356"}},
		{"(teamwork.go L~601)", nil}, // approximate cites are not exact anchors
		// Colon and embedded forms are matched by colonRe/embeddedRe, not
		// citeRe; extract() covers all three formats (TestExtractForms).
		{"(manager.go:585)", nil},
		{"watchdogTick L303", nil}, // no file name
	}
	for _, tc := range cases {
		m := citeRe.FindStringSubmatch(tc.in)
		if tc.want == nil {
			if m != nil {
				t.Errorf("citeRe(%q) = %v, want no match", tc.in, m)
			}
			continue
		}
		if m == nil {
			t.Errorf("citeRe(%q) = no match, want %v", tc.in, tc.want)
			continue
		}
		if strings.Join(m, "|") != strings.Join(tc.want, "|") {
			t.Errorf("citeRe(%q) = %v, want %v", tc.in, m, tc.want)
		}
	}
}

func TestExtractForms(t *testing.T) {
	// One scope exercising all three cite formats plus identifier association.
	scope := "`watchdogTick` (teamwork.go L303) and `teamwork.go startTeamwork` L129-205 plus hub.go:188-191 and plain.go:77"
	cites := extract("formal/X.md", 1, scope)
	if len(cites) != 4 {
		t.Fatalf("extract found %d cites, want 4: %+v", len(cites), cites)
	}
	byPath := map[string]cite{}
	for _, c := range cites {
		byPath[c.path+fmt.Sprint(c.lo)] = c
	}
	wt := byPath["teamwork.go303"]
	if len(wt.idents) != 1 || wt.idents[0] != "watchdogTick" {
		t.Errorf("watchdogTick cite idents = %v, want [watchdogTick]", wt.idents)
	}
	st := byPath["teamwork.go129"]
	if len(st.idents) != 1 || st.idents[0] != "startTeamwork" {
		t.Errorf("embedded cite idents = %v, want [startTeamwork]", st.idents)
	}
	if st.hi != 205 {
		t.Errorf("embedded cite range = L%d-%d, want L129-205", st.lo, st.hi)
	}
	if hub := byPath["hub.go188"]; len(hub.idents) != 0 {
		t.Errorf("colon cite idents = %v, want none (no identifier in scope)", hub.idents)
	}
	if plain := byPath["plain.go77"]; len(plain.idents) != 0 || plain.hi != 77 {
		t.Errorf("colon cite single-line parse wrong: %+v", plain)
	}
}

func TestIdentTokensIn(t *testing.T) {
	cases := []struct {
		scope string
		want  []string
	}{
		{"`checkTeamworkSentinelToolCall` (teamwork.go L87-108)", []string{"checkTeamworkSentinelToolCall"}},
		{"`if c.disposed || activeMode !=`", []string{"disposed", "activeMode"}}, // keywords and 1-2 char tokens dropped
		{"(swarm.go L551 `u.WorkerID = res.ID`)", []string{"WorkerID", "res"}},
		{"`skip_verify: true` (teamwork.go L762)", []string{"skip_verify"}},
		{"`teamwork_gates.go` L246-250 (CLEAN⇒auditor well-formedness only)", nil}, // file-name backticks are not identifier context
		{"`teamwork.go startTeamwork` L129-205", []string{"startTeamwork"}},        // embedded span: fn name only, no "teamwork"/"go" junk
		{"`TestFooBar` (foo_test.go:123)", nil},                                    // Test-prefixed tokens are not line-anchor candidates
		{"no backticks at all", nil},
	}
	for _, tc := range cases {
		var got []string
		for _, tok := range identTokensIn(tc.scope) {
			got = append(got, tok.name)
		}
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("identTokensIn(%q) = %v, want %v", tc.scope, got, tc.want)
		}
	}
}

func TestLeanCommentFragment(t *testing.T) {
	depth := 0
	cases := []struct {
		line string
		want string
	}{
		{"/-- **SwarmNoOrphanedUnits.** doc (swarm.go L859). -/", "- **SwarmNoOrphanedUnits.** doc (swarm.go L859). "},
		{"theorem Foo := by simp", ""},
		{"-- line comment with swarm.go L510", " line comment with swarm.go L510"},
		{"/-! ## header -/", "! ## header "},
	}
	for _, tc := range cases {
		got := leanCommentFragment(tc.line, &depth)
		if got != tc.want {
			t.Errorf("leanCommentFragment(%q) = %q, want %q (depth %d)", tc.line, got, tc.want, depth)
		}
	}
}

func TestScanLeanMultilineDocComment(t *testing.T) {
	src := "theorem bar := by\n  simp\n/-- cites swarm.go L100 and `widget` here. -/\ntheorem baz := by simp\n"
	cites := scanLean("formal/X.lean", src)
	if len(cites) != 1 {
		t.Fatalf("scanLean found %d cites, want 1: %+v", len(cites), cites)
	}
	c := cites[0]
	if c.line != 3 || c.path != "swarm.go" || c.lo != 100 || c.hi != 100 {
		t.Errorf("unexpected cite: %+v", c)
	}
	if len(c.idents) != 1 || c.idents[0] != "widget" {
		t.Errorf("unexpected idents: %v", c.idents)
	}
}

func TestScanMarkdownTableCellScope(t *testing.T) {
	src := "| `fooFunc` (a.go L10) | bar | `bazFunc` (b.go L20) |\n"
	cites := scanMarkdown("formal/Correspondence.md", src)
	if len(cites) != 2 {
		t.Fatalf("scanMarkdown found %d cites, want 2: %+v", len(cites), cites)
	}
	if len(cites[0].idents) != 1 || cites[0].idents[0] != "fooFunc" {
		t.Errorf("cell 1 idents = %v, want [fooFunc]", cites[0].idents)
	}
	if len(cites[1].idents) != 1 || cites[1].idents[0] != "bazFunc" {
		t.Errorf("cell 2 idents = %v, want [bazFunc]", cites[1].idents)
	}
}

// writeRepo builds a minimal repo fixture: go.mod, one spec markdown file,
// one Lean file, and the Go files the cites point at.
func writeRepo(t *testing.T, md, lean string, goFiles map[string]string) string {
	t.Helper()
	root := t.TempDir()
	mustWrite(t, root, "go.mod", "module example.test\n")
	mustWrite(t, root, "formal/Correspondence.md", md)
	mustWrite(t, root, "formal/BugLedger.md", "# ledger\n\nno cites here\n")
	if lean != "" {
		mustWrite(t, root, "formal/Model.lean", lean)
	}
	for rel, content := range goFiles {
		mustWrite(t, root, rel, content)
	}
	return root
}

func mustWrite(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// goFileWith builds file content placing named funcs on the given lines.
func goFileWith(lines map[int]string) string {
	var sb strings.Builder
	max := 0
	for n := range lines {
		if n > max {
			max = n
		}
	}
	for i := 1; i <= max+2; i++ {
		if s, ok := lines[i]; ok {
			sb.WriteString(s + "\n")
		} else {
			sb.WriteString("// fill\n")
		}
	}
	return sb.String()
}

func runFailReasons(t *testing.T, root string) (runStats, string) {
	t.Helper()
	stats, err := run(root)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, f := range stats.failures {
		sb.WriteString(fmt.Sprintf("%s:%d %s %s\n", f.cite.src, f.cite.line, f.cite.text, f.reason))
	}
	return stats, sb.String()
}

// TestRunGoodAndBadCites: a cite whose identifier sits within tolerance
// resolves; a cite 100 lines off fails naming the identifier.
func TestRunGoodAndBadCites(t *testing.T) {
	md := "| `widgetFunc` (widgets.go L20-30) | x |\n| `widgetFunc` (widgets.go L120) | y |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/widgets.go": goFileWith(map[int]string{20: "func widgetFunc() {}"}),
	})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 {
		t.Fatalf("%d failures, want 1: %s", len(stats.failures), reasons)
	}
	if !strings.Contains(reasons, "widgetFunc") || !strings.Contains(reasons, "widgets.go L120") {
		t.Errorf("failure should name the identifier and the bad cite, got: %s", reasons)
	}
	if stats.checked != 2 || stats.warnings != nil {
		t.Errorf("stats = %+v, want 2 checked, 0 warnings", stats)
	}
}

// TestCellAnyMatchRejected is the gate iter-1 regression: two cites in one
// cell each with their own identifier. Under the old cell-shared any-match,
// the L67-68 cite passed via the other cite's identifier. Now every
// associated identifier must resolve inside its own cite's window, and the
// unresolved one fails the run by name.
func TestCellAnyMatchRejected(t *testing.T) {
	// Impostor resolves at L15 (inside the L10-20 cite window); RealThing is
	// far from L67-68, so that cite can no longer piggy-back on Impostor.
	md := "| `RealThing` (a.go L67-68) `Impostor` (a.go L10-20) |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/a.go": goFileWith(map[int]string{
			15:  "func Impostor() {}",
			300: "func RealThing() {}",
		}),
	})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 {
		t.Fatalf("%d failures, want exactly 1: %s", len(stats.failures), reasons)
	}
	if !strings.Contains(reasons, "RealThing") {
		t.Errorf("failure must name the unresolved identifier RealThing, got: %s", reasons)
	}
	if !strings.Contains(reasons, "a.go L67-68") {
		t.Errorf("failure must name the failing cite, got: %s", reasons)
	}
}

// TestCellIdentifierDisambiguation: the two cites of the rejected fixture's
// shape resolve independently when each identifier sits in its own window —
// the L22 and L24 cites of Correspondence.md:118 are distinguishable again.
func TestCellIdentifierDisambiguation(t *testing.T) {
	md := "| `FirstConst` (c.go L22), `SecondConst` (c.go L24) |\n"
	root := writeRepo(t, md, "", map[string]string{
		"pkg/c.go": goFileWith(map[int]string{
			22: "const FirstConst = 1",
			24: "const SecondConst = 2",
		}),
	})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 0 {
		t.Fatalf("unexpected failures: %s", reasons)
	}
	if stats.checked != 2 {
		t.Errorf("stats = %+v, want 2 checked", stats)
	}
}

// TestColonFormScanned is the gate iter-1 regression for unscanned formats:
// `file.go:NNN(-NNN)?` cites must be extracted, resolved, and failed like
// L-form cites (previously never scanned at all).
func TestColonFormScanned(t *testing.T) {
	md := "| `widgetFunc` (widgets.go:20-24) | x |\n| `ghostFunc` (widgets.go:120) | y |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/widgets.go": goFileWith(map[int]string{21: "\twidgetFunc := 1"}),
	})
	cites := scanMarkdown("formal/Correspondence.md", md)
	if len(cites) != 2 {
		t.Fatalf("colon-form cites not scanned: %d cites, want 2: %+v", len(cites), cites)
	}
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 {
		t.Fatalf("%d failures, want 1 (the :120 cite): %s", len(stats.failures), reasons)
	}
	if !strings.Contains(reasons, "ghostFunc") || !strings.Contains(reasons, "widgets.go:120") {
		t.Errorf("failure must name the identifier and colon cite, got: %s", reasons)
	}
}

// TestColonFormSlashContinuation: worktree.go:82/96-99 style continuations
// extend the cite range.
func TestColonFormSlashContinuation(t *testing.T) {
	cites := extract("formal/X.md", 1, "(worktree.go:82/96-99)")
	if len(cites) != 1 {
		t.Fatalf("extract = %+v, want 1 cite", cites)
	}
	if cites[0].lo != 82 || cites[0].hi != 99 {
		t.Errorf("range = L%d-%d, want L82-99", cites[0].lo, cites[0].hi)
	}
}

// TestEmbeddedFormScanned is the gate iter-1 regression for embedded
// `file.go fnName` Lnnn cites: the function name is an identifier candidate
// of the cite, and the file token does not leak as a junk candidate.
func TestEmbeddedFormScanned(t *testing.T) {
	md := "| `teamwork.go startTeamwork` L20-30 (slot assignment) |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/teamwork.go": goFileWith(map[int]string{25: "func (c *Controller) startTeamwork() error { return nil }"}),
	})
	cites := scanMarkdown("formal/Correspondence.md", md)
	if len(cites) != 1 {
		t.Fatalf("embedded cite not scanned: %+v", cites)
	}
	if len(cites[0].idents) != 1 || cites[0].idents[0] != "startTeamwork" {
		t.Errorf("embedded idents = %v, want [startTeamwork]", cites[0].idents)
	}
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 0 {
		t.Fatalf("unexpected failures: %s", reasons)
	}

	// Missing identifier near the window fails.
	md2 := "| `teamwork.go startTeamwork` L120-130 |\n"
	root2 := writeRepo(t, md2, "", map[string]string{
		"coding/teamwork.go": goFileWith(map[int]string{25: "func startTeamwork() {}"}),
	})
	stats2, reasons2 := runFailReasons(t, root2)
	if len(stats2.failures) != 1 || !strings.Contains(reasons2, "startTeamwork") {
		t.Errorf("want failure naming startTeamwork, got %d failures: %s", len(stats2.failures), reasons2)
	}
}

// TestAmbiguousBasename is the gate iter-1 regression: bare-basename cites
// must not union-match across same-basename files. The identifier must
// resolve to exactly one candidate; a match in several is a failure listing
// them, and a cite with no identifier warns about the ambiguity.
func TestAmbiguousBasename(t *testing.T) {
	files := map[string]string{
		"alpha/state.go": goFileWith(map[int]string{20: "func sharedFunc() {}", 60: "func otherFunc() { sharedFunc() }"}),
		"beta/state.go":  goFileWith(map[int]string{61: "func otherFunc() { sharedFunc() }"}),
	}
	// sharedFunc matches both candidates near L60 → ambiguous failure.
	md := "| `sharedFunc` (state.go L60) `otherFunc` (state.go L60) |\n"
	root := writeRepo(t, md, "", files)
	_, reasons := runFailReasons(t, root)
	if !strings.Contains(reasons, "ambiguous basename") {
		t.Errorf("want ambiguous-basename failure, got: %s", reasons)
	}

	// UniqueFunc exists in exactly one candidate → resolves.
	files["alpha/state.go"] = goFileWith(map[int]string{
		20: "func sharedFunc() {}",
		60: "func otherFunc() { sharedFunc() }",
		61: "func UniqueFunc() {}",
	})
	files["beta/state.go"] = goFileWith(map[int]string{61: "func otherFunc() { sharedFunc() }"})
	md2 := "| `UniqueFunc` (state.go L60) |\n"
	root2 := writeRepo(t, md2, "", files)
	stats2, reasons2 := runFailReasons(t, root2)
	if len(stats2.failures) != 0 {
		t.Errorf("unique-basename cite should resolve, got: %s", reasons2)
	}

	// No identifier + ambiguous basename → warning that lists the ambiguity.
	md3 := "| plain (state.go L60) |\n"
	root3 := writeRepo(t, md3, "", files)
	stats3, _ := runFailReasons(t, root3)
	if len(stats3.failures) != 0 || len(stats3.warnings) != 1 {
		t.Fatalf("want warning-only, got stats: %+v", stats3)
	}
	if !strings.Contains(stats3.warnings[0], "ambiguous") {
		t.Errorf("warning must mention basename ambiguity: %s", stats3.warnings[0])
	}
}

// TestReverseCoverageUnresolved: an identifier in a cite-bearing cell that
// no cite resolves fails the run by name even when another cite in the cell
// resolves cleanly.
func TestReverseCoverageUnresolved(t *testing.T) {
	md := "| `RealThing` (a.go L67-68) `Impostor` (a.go L10-20) |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/a.go": goFileWith(map[int]string{
			15: "func Impostor() {}",
			// RealThing deliberately absent from every window.
			400: "func RealThing() {}",
		}),
	})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 || !strings.Contains(reasons, "RealThing") {
		t.Fatalf("want 1 failure naming RealThing, got: %s", reasons)
	}
}

// TestNegativeCorruptedCite drives the full run on a fixture whose single
// cite was corrupted (identifier moved out of the cited window): the run
// must fail and name the cite — the exit-1 path of main().
func TestNegativeCorruptedCite(t *testing.T) {
	md := "| `widgetFunc` (widgets.go L120) | x |\n"
	root := writeRepo(t, md, "", map[string]string{
		"coding/widgets.go": goFileWith(map[int]string{20: "func widgetFunc() {}"}),
	})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 {
		t.Fatalf("corrupted cite must fail the run, got stats: %+v", stats)
	}
	if !strings.Contains(reasons, "formal/Correspondence.md:1") || !strings.Contains(reasons, "widgets.go L120") {
		t.Errorf("failure must name source location and cite, got: %s", reasons)
	}
}

func TestResolveMissingFileFails(t *testing.T) {
	md := "| `gone` (missing.go L10) | x |\n"
	root := writeRepo(t, md, "", map[string]string{"coding/widgets.go": "// widgets\n"})
	stats, reasons := runFailReasons(t, root)
	if len(stats.failures) != 1 || !strings.Contains(reasons, "missing.go") {
		t.Errorf("want missing-file failure, got: %s", reasons)
	}
}

func TestNoIdentifierIsWarningNotFailure(t *testing.T) {
	md := "| plain (widgets.go L1) | x |\n"
	root := writeRepo(t, md, "", map[string]string{"coding/widgets.go": "// widgets\n"})
	cites, err := collect(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(cites) != 1 || len(cites[0].idents) != 0 {
		t.Fatalf("cite/idents = %+v, want one cite with no idents", cites)
	}
	stats, _ := runFailReasons(t, root)
	if len(stats.failures) != 0 || len(stats.warnings) != 1 {
		t.Errorf("want warning-only, got stats: %+v", stats)
	}
}
