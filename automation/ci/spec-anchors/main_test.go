// SPDX-License-Identifier: MIT

package main

import (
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
		{"(teamwork.go L~601)", nil},                   // approximate cites are not exact anchors
		{"(manager.go:585)", nil},                      // colon form is out of scope
		{"watchdogTick L303", nil},                     // no file name
		{"(teamwork.go startTeamwork` L129-205)", nil}, // identifier between file and L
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

func TestIdentifiersIn(t *testing.T) {
	cases := []struct {
		scope string
		want  []string
	}{
		{"`checkTeamworkSentinelToolCall` (teamwork.go L87-108)", []string{"checkTeamworkSentinelToolCall"}},
		{"`if c.disposed || activeMode !=`", []string{"disposed", "activeMode"}}, // keywords and 1-2 char tokens dropped
		{"(swarm.go L551 `u.WorkerID = res.ID`)", []string{"WorkerID", "res"}},
		{"`skip_verify: true` (teamwork.go L762)", []string{"skip_verify"}},
		{"`!anyFailed` conjunct of `auditorGateReached`", []string{"anyFailed", "auditorGateReached"}},
		{"`teamwork_gates.go` L246-250 (CLEAN⇒auditor well-formedness only)", nil}, // file-name backticks are not identifier context
		{"no backticks at all", nil},
	}
	for _, tc := range cases {
		got := identifiersIn(tc.scope)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("identifiersIn(%q) = %v, want %v", tc.scope, got, tc.want)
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

func TestResolveGoodAndBadCites(t *testing.T) {
	// widgetFunc sits at line 20; the good cite names it within tolerance,
	// the bad cite is 100 lines off.
	var sb strings.Builder
	for i := 1; i <= 150; i++ {
		if i == 20 {
			sb.WriteString("func widgetFunc() {}\n")
		} else {
			sb.WriteString("// fill\n")
		}
	}
	md := "| `widgetFunc` (widgets.go L20-30) | x |\n| `widgetFunc` (widgets.go L120) | y |\n"
	root := writeRepo(t, md, "", map[string]string{"coding/widgets.go": sb.String()})

	cites, err := collect(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(cites) != 2 {
		t.Fatalf("collect found %d cites, want 2", len(cites))
	}
	index, err := buildGoIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	lineCache := map[string][]string{}
	var fails int
	for i := range cites {
		c := &cites[i]
		cands, err := resolveCandidates(root, index, c)
		if err != nil {
			fails++
			continue
		}
		if !findIdent(cands, lineCache, c, root) {
			fails++
		}
	}
	if fails != 1 {
		t.Errorf("%d cites failed resolution, want exactly 1 (the L120 cite)", fails)
	}
	if cites[1].lo != 120 {
		t.Errorf("expected second cite at L120, got %+v", cites[1])
	}
}

func TestResolveMissingFileFails(t *testing.T) {
	md := "| `gone` (missing.go L10) | x |\n"
	root := writeRepo(t, md, "", map[string]string{"coding/widgets.go": "// widgets\n"})
	cites, err := collect(root)
	if err != nil {
		t.Fatal(err)
	}
	index, err := buildGoIndex(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveCandidates(root, index, &cites[0]); err == nil {
		t.Error("resolveCandidates(missing.go) = nil error, want failure")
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
}
