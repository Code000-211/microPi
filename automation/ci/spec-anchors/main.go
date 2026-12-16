// SPDX-License-Identifier: MIT

// Command spec-anchors verifies that every Go line cite in the formal spec
// documentation still resolves to the identifier it names.
//
// It scans formal/Correspondence.md, formal/BugLedger.md, and the comments in
// formal/**/*.lean for four cite formats:
//
//   - L-form:         file.go Lnnn(-Lmmm)?   (approximate ~Lnnn scanned as prose form)
//   - embedded form:  `file.go fnName` Lnnn(-Lmmm)?
//   - colon-form:     file.go:NNN(-NNN)?     (NNN/MMM continuations included)
//   - prose form:     any other Lnnn(-Lmmm)? token in a scope — `file.go` plus
//     intervening prose, and fileless continuations — bound to
//     the last .go file mentioned at or before the token in
//     the scope, else to the file carried into the scope (the
//     earlier cells of a table row, the earlier lines of a
//     prose section since the last heading/blank line, or the
//     earlier lines of a Lean comment block).
//
// Safety net (gate iter-3): every Lnnn token in a scanned scope must be
// consumed by one of the four forms. A token with no anchorable .go file in
// its scope and carry fails the run by name, so an unseen cite shape can
// never pass silently. A cite whose range lies beyond the end of every
// candidate file also fails: that is drift the identifier check cannot see
// (identifier-less cites are otherwise warning-only, v1 policy).
//
// Identifier association (gate iter-1 fix): the identifier candidates of a
// scope — one markdown table cell, one prose line, or one Lean comment line —
// are associated to their nearest cite by text position, and every candidate
// must then appear as a whole word within its own associated cite's window
// (Lnnn ± 10; ranges by the window of the range). This replaces the old
// cell-shared any-match, under which a cite could pass via an identifier that
// belonged to a different cite in the same cell (e.g. `config.go L67-68`
// passing via AuditorEnabled@L78). Because every candidate in a cite-bearing
// scope is associated and checked, reverse coverage is inherent: an
// identifier no cite resolves fails the run, named in the failure message.
// Candidates are scoped to cells that hold cites, not whole table rows, so
// Lean-theorem and test-name columns (which name non-Go symbols) are not
// demanded to appear inside Go windows; Test-prefixed tokens are dropped as
// line-anchor candidates (see identTokensIn).
//
// Bare-basename cites (no directory) must disambiguate: each identifier must
// match within the window of exactly one same-basename file; a match in
// several is a failure listing the candidates, never a union match. Cites
// with no identifier candidate in scope are reported as warnings, not
// failures (v1 policy); an ambiguous basename is noted in the warning text.
//
// Any cite whose identifier cannot be resolved, or whose file does not exist,
// is a failure: the offending cite is printed and the exit status is 1. This
// catches the 0.4.16-style drift where upstream line numbers move but the
// spec text keeps citing the old anchors.
//
// Resolution is against the working tree, not `git show HEAD:<path>`: the
// plan's "open the file at HEAD" wording is a conscious deviation, because
// CI runs the checker on a clean checkout of HEAD, where the two coincide,
// while working-tree resolution also catches uncommitted drift locally.
//
//	Usage: go run ./automation/ci/spec-anchors [-root <repo>]
package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const tolerance = 10

// cite is one Go line cite occurrence found in a spec source, with the
// identifier candidates of its scope associated to it.
type cite struct {
	src    string   // repo-relative path of the citing file
	line   int      // 1-based line number in the citing file
	text   string   // the matched cite text, as written
	path   string   // cited Go path, as written (bare basename or repo-relative)
	lo, hi int      // inclusive cited line range (hi == lo for single lines)
	idents []string // identifier candidates associated to this cite (nearest-match)
}

type failure struct {
	cite   cite
	reason string
}

// runStats are the outcome counts of one checker run.
type runStats struct {
	total    int
	checked  int
	warnings []string
	failures []failure
}

func main() {
	rootFlag := flag.String("root", "", "repository root (default: discovered from the working directory)")
	flag.Parse()

	root, err := findRepoRoot(*rootFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spec-anchors:", err)
		os.Exit(2)
	}

	stats, err := run(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spec-anchors:", err)
		os.Exit(2)
	}
	for _, w := range stats.warnings {
		fmt.Println(w)
	}
	for _, f := range stats.failures {
		fmt.Printf("FAIL %s:%d: %s — %s\n", f.cite.src, f.cite.line, f.cite.text, f.reason)
	}
	fmt.Printf("spec-anchors: %d cites checked, %d identifier-resolved, %d warnings, %d failures\n",
		stats.total, stats.checked, len(stats.warnings), len(stats.failures))
	if len(stats.failures) > 0 {
		os.Exit(1)
	}
}

// run collects and resolves every cite under root. It performs no I/O beyond
// reading the spec tree and the resolved Go files, so tests can drive it on
// throwaway fixtures.
func run(root string) (runStats, error) {
	var stats runStats
	cites, uncovered, err := collect(root)
	if err != nil {
		return stats, err
	}
	stats.total = len(cites)
	for _, u := range uncovered {
		stats.failures = append(stats.failures, failure{
			cite: cite{src: u.src, line: u.line, text: u.text},
			reason: "uncovered Lnnn: not a recognized cite form and no .go file in " +
				"scope or inherited carry to anchor it (unrecognized cite shapes must fail, not pass silently)",
		})
	}

	index, err := buildGoIndex(root)
	if err != nil {
		return stats, err
	}

	lineCache := map[string][]string{}
	for i := range cites {
		c := &cites[i]
		cands, err := resolveCandidates(root, index, c)
		if err != nil {
			stats.failures = append(stats.failures, failure{cite: *c, reason: err.Error()})
			continue
		}
		if len(c.idents) == 0 {
			if err := checkRangeWithinEOF(root, c, cands, lineCache); err != nil {
				stats.failures = append(stats.failures, failure{cite: *c, reason: err.Error()})
				continue
			}
			if len(cands) > 1 {
				stats.warnings = append(stats.warnings, fmt.Sprintf(
					"WARN %s:%d: %s — no identifier in scope; ambiguous basename matches %d files: %s (warning only)",
					c.src, c.line, c.text, len(cands), joinN(cands, 6)))
			} else {
				stats.warnings = append(stats.warnings, fmt.Sprintf(
					"WARN %s:%d: %s — no identifier in scope (warning only)", c.src, c.line, c.text))
			}
			continue
		}
		stats.checked++
		if _, err := resolveIdent(c, cands, root, lineCache); err != nil {
			stats.failures = append(stats.failures, failure{cite: *c, reason: err.Error()})
			continue
		}
	}

	sort.Slice(stats.failures, func(i, j int) bool {
		if stats.failures[i].cite.src != stats.failures[j].cite.src {
			return stats.failures[i].cite.src < stats.failures[j].cite.src
		}
		return stats.failures[i].cite.line < stats.failures[j].cite.line
	})
	return stats, nil
}

// findRepoRoot locates the repository root: the -root flag if given, else the
// first ancestor directory (starting at the working directory) that holds a
// go.mod and the formal spec tree.
func findRepoRoot(flagValue string) (string, error) {
	if flagValue != "" {
		abs, err := filepath.Abs(flagValue)
		if err != nil {
			return "", err
		}
		if !isRepoRoot(abs) {
			return "", fmt.Errorf("%s does not look like the repo root (need go.mod + formal/Correspondence.md)", abs)
		}
		return abs, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if isRepoRoot(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod + formal/Correspondence.md found from %s upward", dir)
		}
		dir = parent
	}
}

func isRepoRoot(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, "formal", "Correspondence.md")); err != nil {
		return false
	}
	return true
}

// buildGoIndex maps every Go file basename in the tree to its repo-relative
// paths, so bare-basename cites (e.g. "swarm.go") can be resolved. Vendored
// and generated trees are excluded: they must never anchor spec cites.
func buildGoIndex(root string) (map[string][]string, error) {
	index := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".lake", "third_party", "vendor", "dist", "build":
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) != ".go" {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		name := filepath.Base(rel)
		index[name] = append(index[name], filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	for k := range index {
		sort.Strings(index[k])
	}
	return index, nil
}

// resolveCandidates returns the working-tree files a cite may resolve against.
func resolveCandidates(root string, index map[string][]string, c *cite) ([]string, error) {
	if strings.Contains(c.path, "/") {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.path))); err != nil {
			return nil, fmt.Errorf("cited file %s does not exist", c.path)
		}
		return []string{c.path}, nil
	}
	cands := index[filepath.Base(c.path)]
	if len(cands) == 0 {
		return nil, fmt.Errorf("no file named %s in the tree", c.path)
	}
	return cands, nil
}

// resolveIdent checks the cite's associated identifiers against its candidate
// files and returns the file the cite resolves to. Every identifier must
// appear as a whole word within the cite's tolerance window; a bare-basename
// cite must disambiguate to exactly one candidate (a match in several is an
// ambiguous-basename failure, never a union match).
func resolveIdent(c *cite, cands []string, root string, lineCache map[string][]string) (string, error) {
	lo := c.lo - tolerance
	if lo < 1 {
		lo = 1
	}
	hi := c.hi + tolerance
	if len(cands) == 1 {
		lines := fileLines(cands[0], root, lineCache)
		var missing []string
		for _, ident := range c.idents {
			if !matchRange(lines, lo, hi, ident) {
				missing = append(missing, ident)
			}
		}
		if len(missing) > 0 {
			return "", fmt.Errorf("identifiers %v not found within %s in %s", missing, formatWindow(c), c.path)
		}
		return cands[0], nil
	}
	file := ""
	for _, ident := range c.idents {
		var hits []string
		for _, cand := range cands {
			if matchRange(fileLines(cand, root, lineCache), lo, hi, ident) {
				hits = append(hits, cand)
			}
		}
		switch len(hits) {
		case 0:
			return "", fmt.Errorf("identifier %s not found within %s in any of %d %s candidate file(s): %s",
				ident, formatWindow(c), len(cands), filepath.Base(c.path), joinN(cands, 4))
		case 1:
			file = hits[0]
		default:
			return "", fmt.Errorf("ambiguous basename %s: identifier %s matches %d candidate files within %s: %s",
				c.path, ident, len(hits), formatWindow(c), joinN(hits, 6))
		}
	}
	return file, nil
}

func fileLines(path, root string, lineCache map[string][]string) []string {
	if lines, ok := lineCache[path]; ok {
		return lines
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		lineCache[path] = nil
		return nil
	}
	lines := strings.Split(string(data), "\n")
	lineCache[path] = lines
	return lines
}

// matchRange reports whether ident appears as a whole word in lines within
// the inclusive [lo, hi] range.
func matchRange(lines []string, lo, hi int, ident string) bool {
	if lines == nil {
		return false
	}
	re := wordRe(ident)
	end := min(hi, len(lines))
	for n := lo; n <= end; n++ {
		if re.MatchString(lines[n-1]) {
			return true
		}
	}
	return false
}

// checkRangeWithinEOF reports whether the cited range fits inside at least
// one candidate file. Identifier-less cites are warning-only (v1 policy),
// but a cite pointing past the end of every candidate file is provably
// stale — drift the identifier check cannot see — so it fails.
func checkRangeWithinEOF(root string, c *cite, cands []string, lineCache map[string][]string) error {
	for _, cand := range cands {
		if lines := fileLines(cand, root, lineCache); lines != nil && c.hi <= len(lines) {
			return nil
		}
	}
	rng := formatRange(c)
	if len(cands) == 1 {
		return fmt.Errorf("cited %s beyond end of %s (%d lines)", rng, c.path, len(fileLines(cands[0], root, lineCache)))
	}
	return fmt.Errorf("cited %s beyond end of all %d %s candidate files", rng, len(cands), filepath.Base(c.path))
}

func formatRange(c *cite) string {
	if c.lo == c.hi {
		return fmt.Sprintf("L%d", c.lo)
	}
	return fmt.Sprintf("L%d-%d", c.lo, c.hi)
}

func formatWindow(c *cite) string {
	if c.lo == c.hi {
		return fmt.Sprintf("L%d±%d", c.lo, tolerance)
	}
	return fmt.Sprintf("L%d-%d±%d", c.lo, c.hi, tolerance)
}

func joinN(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s, … (%d total)", strings.Join(items[:n], ", "), len(items))
}

var wordReCache = map[string]*regexp.Regexp{}

func wordRe(ident string) *regexp.Regexp {
	re, ok := wordReCache[ident]
	if !ok {
		re = regexp.MustCompile(`\b` + regexp.QuoteMeta(ident) + `\b`)
		wordReCache[ident] = re
	}
	return re
}
