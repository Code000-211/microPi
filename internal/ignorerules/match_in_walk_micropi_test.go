package ignorerules

import (
	"path/filepath"
	"testing"
)

// µPi: guards tri-state MatchInWalk contract for layered ignore stacks (.gitignore + .ignore, parent + child).
func TestMatchInWalkTriState(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	sibling := filepath.Join(base, "repo-other")

	// Empty or nil rules always return MatchNone.
	if got := MatchInWalk(filepath.Join(root, "a.log"), false, root, nil); got != MatchNone {
		t.Fatalf("nil rules = %v, want MatchNone", got)
	}
	if got := MatchInWalk(filepath.Join(root, "a.log"), false, root, []Rule{}); got != MatchNone {
		t.Fatalf("empty rules = %v, want MatchNone", got)
	}

	// Root itself and paths outside root must return MatchNone even under catch-all rules.
	catchAll := AppendPatterns(nil, []string{"*", "!", "*.log", "!*.log"})
	for _, tc := range []struct {
		name      string
		candidate string
		dir       bool
	}{
		{"root itself", root, true},
		{"root with trailing slash", root + string(filepath.Separator), true},
		{"parent dir", base, true},
		{"outside file", filepath.Join(base, "outside.log"), false},
		{"sibling prefix dir", filepath.Join(sibling, "a.log"), false},
	} {
		if got := MatchInWalk(tc.candidate, tc.dir, root, catchAll); got != MatchNone {
			t.Errorf("%s (%q): MatchInWalk = %v, want MatchNone", tc.name, tc.candidate, got)
		}
	}

	// A literal filename starting with ".." inside root is a normal child, not outside root.
	logRules := AppendPatterns(nil, []string{"*.log"})
	if got := MatchInWalk(filepath.Join(root, "..foo.log"), false, root, logRules); got != MatchIgnored {
		t.Fatalf("..foo.log = %v, want MatchIgnored", got)
	}

	cases := []struct {
		name     string
		patterns []string
		rel      string
		dir      bool
		want     MatchResult
	}{
		// Unmatched vs ignore vs standalone negation.
		{"unmatched file", []string{"*.log"}, "main.go", false, MatchNone},
		{"ignored file", []string{"*.log"}, "app.log", false, MatchIgnored},
		{"ignored nested file", []string{"*.log"}, "sub/deep/app.log", false, MatchIgnored},
		{"standalone negation file", []string{"!keep.gen.go"}, "keep.gen.go", false, MatchNegated},
		{"standalone negation nested", []string{"!keep.gen.go"}, "sub/keep.gen.go", false, MatchNegated},
		{"standalone negation unmatched", []string{"!keep.gen.go"}, "drop.gen.go", false, MatchNone},
		{"standalone negation glob", []string{"!*.log"}, "sub/a.log", false, MatchNegated},

		// In-layer precedence: last match wins.
		{"ignore then negate matched", []string{"*.log", "!important.log"}, "important.log", false, MatchNegated},
		{"ignore then negate other", []string{"*.log", "!important.log"}, "other.log", false, MatchIgnored},
		{"ignore then negate unrelated", []string{"*.log", "!important.log"}, "main.go", false, MatchNone},
		{"ignore negate re-ignore", []string{"*.log", "!important.log", "important.log"}, "important.log", false, MatchIgnored},

		// Directory-only rules.
		{"dir-only ignore dir", []string{"dist/"}, "dist", true, MatchIgnored},
		{"dir-only ignore nested dir", []string{"dist/"}, "sub/dist", true, MatchIgnored},
		{"dir-only ignore file", []string{"dist/"}, "dist", false, MatchNone},
		{"dir-only ignore child file", []string{"dist/"}, "dist/app.js", false, MatchNone},
		{"dir-only negate dir", []string{"!dist/"}, "dist", true, MatchNegated},
		{"dir-only negate nested dir", []string{"!dist/"}, "sub/dist", true, MatchNegated},
		{"dir-only negate file", []string{"!dist/"}, "dist", false, MatchNone},

		// Anchored patterns.
		{"anchored /dist root dir", []string{"/dist"}, "dist", true, MatchIgnored},
		{"anchored /dist nested dir", []string{"/dist"}, "sub/dist", true, MatchNone},
		{"anchored !/dist root dir", []string{"!/dist"}, "dist", true, MatchNegated},
		{"anchored !/dist nested dir", []string{"!/dist"}, "sub/dist", true, MatchNone},
		{"anchored /dist/ root dir", []string{"/dist/"}, "dist", true, MatchIgnored},
		{"anchored /dist/ nested dir", []string{"/dist/"}, "sub/dist", true, MatchNone},
		{"anchored !/dist/ root dir", []string{"!/dist/"}, "dist", true, MatchNegated},
		{"anchored /* root file", []string{"/*"}, "root.txt", false, MatchIgnored},
		{"anchored /* root dir", []string{"/*"}, "keep", true, MatchIgnored},
		{"anchored /* nested file", []string{"/*"}, "keep/a.txt", false, MatchNone},
		{"anchored a/b.txt exact", []string{"a/b.txt"}, "a/b.txt", false, MatchIgnored},
		{"anchored a/b.txt nested", []string{"a/b.txt"}, "x/a/b.txt", false, MatchNone},
		{"anchored !a/b.txt exact", []string{"!a/b.txt"}, "a/b.txt", false, MatchNegated},

		// Wildcards and globstars.
		{"dist/* direct child", []string{"dist/*"}, "dist/app.js", false, MatchIgnored},
		{"dist/* nested file", []string{"dist/*"}, "dist/sub/deep.js", false, MatchNone},
		{"dist/** nested file", []string{"dist/**"}, "dist/sub/deep.js", false, MatchIgnored},
		{"!dist/** nested file", []string{"!dist/**"}, "dist/sub/deep.js", false, MatchNegated},
		{"**/gen/*.go match", []string{"**/gen/*.go"}, "a/b/gen/x.go", false, MatchIgnored},
		{"!**/gen/keep.go match", []string{"!**/gen/keep.go"}, "a/b/gen/keep.go", false, MatchNegated},
		{"escaped bang literal", []string{`\!=literal`}, "!=literal", false, MatchIgnored},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rules := AppendPatterns(nil, tc.patterns)
			got := MatchInWalk(filepath.Join(root, filepath.FromSlash(tc.rel)), tc.dir, root, rules)
			if got != tc.want {
				t.Fatalf("patterns=%q rel=%q dir=%v: got %v, want %v", tc.patterns, tc.rel, tc.dir, got, tc.want)
			}
		})
	}
}

// µPi: guards that MatchInWalk(c, dir, root, rules) == MatchIgnored agrees exactly with IgnoredInWalk for every strict descendant of root.
func TestMatchInWalkAgreesWithIgnoredInWalk(t *testing.T) {
	root := t.TempDir()
	ruleSets := [][]string{
		{"*.log"},
		{"*.log", "!important.log"},
		{"*.log", "!important.log", "important.log"},
		{"dist/", "!dist/"},
		{"/dist/", "sub/tmp", "!sub/tmp"},
		{"dist/**", "!dist/app.js"},
		{"/*", "!keep/", "!keep/**"},
		{"**/gen/*.go", "!**/gen/keep.go"},
		{`\!literal`, `\#comment`},
	}
	candidates := []struct {
		rel string
		dir bool
	}{
		{"a.log", false},
		{"important.log", false},
		{"sub/important.log", false},
		{"dist", true},
		{"dist", false},
		{"sub/dist", true},
		{"dist/app.js", false},
		{"dist/sub/deep.js", false},
		{"keep", true},
		{"keep/a.txt", false},
		{"sub/tmp", false},
		{"a/gen/x.go", false},
		{"a/gen/keep.go", false},
		{"!literal", false},
		{"#comment", false},
		{"..dotdot.log", false},
	}
	for _, pats := range ruleSets {
		rules := AppendPatterns(nil, pats)
		for _, c := range candidates {
			abs := filepath.Join(root, filepath.FromSlash(c.rel))
			got := MatchInWalk(abs, c.dir, root, rules) == MatchIgnored
			want := IgnoredInWalk(abs, c.dir, root, rules)
			if got != want {
				t.Errorf("patterns=%q rel=%q dir=%v: (MatchInWalk==MatchIgnored)=%v, IgnoredInWalk=%v", pats, c.rel, c.dir, got, want)
			}
		}
	}
}
