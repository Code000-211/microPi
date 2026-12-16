// SPDX-License-Identifier: MIT

// Command spec-anchors verifies that every Go line cite in the formal spec
// documentation still resolves to the identifier it names.
//
// It scans formal/Correspondence.md, formal/BugLedger.md, and the comments in
// formal/**/*.lean for cites of the shape `file.go Lnnn` or `file.go Lnnn-Lmmm`
// (optionally with a leading backtick on the file name and an approximate
// `~Lnnn` form excluded). For each cite it collects the backticked identifier
// candidates from the same table cell (markdown tables) or the same line, then
// resolves them against the working tree: the identifier must appear as a
// whole word within Lnnn ± 10 lines; for ranges, within the range ± 10.
//
// Cites with no identifier candidate in scope are reported as warnings, not
// failures (v1 policy). Any cite whose identifier cannot be resolved, or whose
// file does not exist, is a failure: the offending cite is printed and the
// exit status is 1. This catches the 0.4.16-style drift where upstream line
// numbers move but the spec text keeps citing the old anchors.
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

// cite is one `file.go Lnnn(-Lmmm)?` occurrence found in a spec source.
type cite struct {
	src      string   // repo-relative path of the citing file
	line     int      // 1-based line number in the citing file
	text     string   // the matched cite text, as written
	path     string   // cited Go path, as written (bare basename or repo-relative)
	lo, hi   int      // inclusive cited line range (hi == lo for single lines)
	idents   []string // backticked identifier candidates in the same cell/line
	checked  bool     // identifier resolution actually ran (false => warning-only)
	resolved bool     // at least one identifier candidate resolved
}

type failure struct {
	cite   cite
	reason string
}

func main() {
	rootFlag := flag.String("root", "", "repository root (default: discovered from the working directory)")
	flag.Parse()

	root, err := findRepoRoot(*rootFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spec-anchors:", err)
		os.Exit(2)
	}

	cites, err := collect(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spec-anchors:", err)
		os.Exit(2)
	}

	index, err := buildGoIndex(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "spec-anchors:", err)
		os.Exit(2)
	}

	lineCache := map[string][]string{}
	var failures []failure
	warnings := 0
	checked := 0
	for i := range cites {
		c := &cites[i]
		candidates, err := resolveCandidates(root, index, c)
		if err != nil {
			failures = append(failures, failure{cite: *c, reason: err.Error()})
			continue
		}
		if len(c.idents) == 0 {
			warnings++
			fmt.Printf("WARN %s:%d: %s — no identifier in scope (warning only)\n", c.src, c.line, c.text)
			continue
		}
		checked++
		c.checked = true
		if findIdent(candidates, lineCache, c, root) {
			c.resolved = true
			continue
		}
		failures = append(failures, failure{
			cite: *c,
			reason: fmt.Sprintf("identifiers %v not found within %s in %d candidate file(s): %s",
				c.idents, formatWindow(c), len(candidates), joinN(candidates, 4)),
		})
	}

	sort.Slice(failures, func(i, j int) bool {
		if failures[i].cite.src != failures[j].cite.src {
			return failures[i].cite.src < failures[j].cite.src
		}
		return failures[i].cite.line < failures[j].cite.line
	})
	for _, f := range failures {
		fmt.Printf("FAIL %s:%d: %s — %s\n", f.cite.src, f.cite.line, f.cite.text, f.reason)
	}

	fmt.Printf("spec-anchors: %d cites checked, %d identifier-resolved, %d warnings, %d failures\n",
		len(cites), checked, warnings, len(failures))
	if len(failures) > 0 {
		os.Exit(1)
	}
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

// findIdent reports whether any identifier candidate appears as a whole word
// within the cite's tolerance window in any candidate file.
func findIdent(candidates []string, lineCache map[string][]string, c *cite, root string) bool {
	lo := c.lo - tolerance
	if lo < 1 {
		lo = 1
	}
	hi := c.hi + tolerance
	for _, ident := range c.idents {
		re := wordRe(ident)
		for _, cand := range candidates {
			lines := lineCache[cand]
			if lines == nil {
				data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(cand)))
				if err != nil {
					continue
				}
				lines = strings.Split(string(data), "\n")
				lineCache[cand] = lines
			}
			end := min(hi, len(lines))
			for n := lo; n <= end; n++ {
				if re.MatchString(lines[n-1]) {
					return true
				}
			}
		}
	}
	return false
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
