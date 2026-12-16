// SPDX-License-Identifier: MIT

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Three cite formats are recognized in the spec sources:
//
//  1. L-form:       file.go Lnnn(-Lmmm)? — an optional closing backtick may
//     sit between the file name and Lnnn.
//  2. embedded form: `file.go fnName` Lnnn(-Lmmm)? — a backticked span naming
//     the file and a function together; fnName is an identifier candidate of
//     the cite (the file token itself is not).
//  3. colon-form:   file.go:NNN(-NNN)? — line numbers attached with a colon;
//     "NNN/MMM" continuations extend the range. The span carries no
//     identifier; candidates come from the surrounding cell/line context.
//
// The approximate "~Lnnn" form deliberately does not match: approximate cites
// carry no exact anchor to verify.
var citeRe = regexp.MustCompile(`([\w/]+\.go)` + "`" + `?\s+L(\d+)(?:\s*-\s*L?(\d+))?`)

var embeddedRe = regexp.MustCompile("`?([\\w/]+\\.go)\\s+([A-Za-z_][A-Za-z0-9_]*)`?\\s+L(\\d+)(?:\\s*-\\s*L?(\\d+))?")

var colonRe = regexp.MustCompile(`([\w/]+\.go):(\d+)((?:\s*[-/]\s*L?\d+)*)`)

// backtickRe isolates backticked spans used for identifier context.
var backtickRe = regexp.MustCompile("`([^`]*)`")

// identTokenRe is a Go-identifier-shaped token.
var identTokenRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// goFileSpanRe matches a backticked span that is itself a cited file name
// (`teamwork_gates.go`); such spans carry no identifier context.
var goFileSpanRe = regexp.MustCompile(`^[\w/]+\.go$`)

// embeddedSpanRe matches a backticked `file.go fnName` span whose second word
// is an identifier candidate while the file token is not (the old plain token
// split would leak "teamwork" and "go" as junk candidates).
var embeddedSpanRe = regexp.MustCompile(`^([\w/]+\.go)\s+([A-Za-z_][A-Za-z0-9_]*)$`)

// nonIdentRe splits backticked snippets into identifier-shaped pieces.
var nonIdentRe = regexp.MustCompile(`[^A-Za-z0-9_]+`)

// keywordStoplist excludes Go keywords that leak out of backticked code
// snippets (`if c.disposed || ...`) and would otherwise count as identifier
// candidates that resolve everywhere.
var keywordStoplist = map[string]bool{
	"append": true, "break": true, "case": true, "chan": true, "const": true,
	"continue": true, "default": true, "defer": true, "else": true, "false": true,
	"for": true, "func": true, "go": true, "goto": true, "if": true,
	"import": true, "interface": true, "map": true, "package": true, "range": true,
	"return": true, "select": true, "struct": true, "switch": true, "true": true,
	"type": true, "var": true,
}

// markdownSources are the spec documents scanned outside the Lean tree.
var markdownSources = []string{"formal/Correspondence.md", "formal/BugLedger.md"}

// collect gathers every cite from the markdown spec documents and the Lean
// comment tree, with identifier candidates associated to the cite they
// anchor.
func collect(root string) ([]cite, error) {
	var cites []cite
	for _, rel := range markdownSources {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		cites = append(cites, scanMarkdown(rel, string(data))...)
	}

	var leanFiles []string
	err := filepath.WalkDir(filepath.Join(root, "formal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && filepath.Ext(p) == ".lean" {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return relErr
			}
			leanFiles = append(leanFiles, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(leanFiles)
	for _, rel := range leanFiles {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		cites = append(cites, scanLean(rel, string(data))...)
	}
	return cites, nil
}

// scanMarkdown extracts cites from a spec markdown document. Each table cell
// (or prose line) is one identifier scope: candidates are associated to the
// cites of that scope only. Scoping is per cell rather than per whole row on
// purpose — the matrix's theorem and test columns carry Lean and test
// identifiers that are not Go anchors, and row-scope association would demand
// them to appear inside Go windows, which is impossible by construction.
// Fenced code blocks are skipped.
func scanMarkdown(rel, src string) []cite {
	var cites []cite
	inFence := false
	for i, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		lineNo := i + 1
		if strings.HasPrefix(trimmed, "|") {
			for _, cell := range strings.Split(line, "|") {
				cites = append(cites, extract(rel, lineNo, cell)...)
			}
			continue
		}
		cites = append(cites, extract(rel, lineNo, line)...)
	}
	return cites
}

// scanLean extracts cites from the comments of a Lean file. Code outside
// comments is ignored; `--` line comments and nested `/- -/` block comments
// (including `/--` doc comments) are both captured. Identifier scope is the
// physical line of the comment text.
func scanLean(rel, src string) []cite {
	var cites []cite
	depth := 0
	for i, line := range strings.Split(src, "\n") {
		frag := leanCommentFragment(line, &depth)
		if frag == "" {
			continue
		}
		cites = append(cites, extract(rel, i+1, frag)...)
	}
	return cites
}

// leanCommentFragment returns the comment portion of one Lean source line,
// updating the block-comment nesting depth.
func leanCommentFragment(line string, depth *int) string {
	var buf strings.Builder
	for i := 0; i < len(line); {
		if *depth > 0 {
			switch {
			case strings.HasPrefix(line[i:], "/-"):
				*depth++
				i += 2
			case strings.HasPrefix(line[i:], "-/"):
				*depth--
				i += 2
			default:
				buf.WriteByte(line[i])
				i++
			}
			continue
		}
		switch {
		case strings.HasPrefix(line[i:], "--"):
			buf.WriteString(line[i+2:])
			return buf.String()
		case strings.HasPrefix(line[i:], "/-"):
			*depth++
			i += 2
		default:
			i++
		}
	}
	return buf.String()
}

// extract pulls every cite out of one scope (a markdown cell, a prose line, or
// a Lean comment line) and associates each backticked identifier candidate
// with the cite it anchors. Association is positional: an identifier belongs
// to its nearest cite in the scope (distance measured over the scope text; an
// identifier inside a cite's own span — the embedded form — ties to it at
// distance zero). This replaces the old scheme where every cite in a cell
// shared the cell's whole identifier set and any-match let a cite pass via an
// identifier that belonged to a different cite (the gate iter-1 false
// negative: `config.go L67-68` passing via AuditorEnabled@L78). Because every
// candidate is associated and must resolve inside its own cite's window,
// reverse coverage is inherent: an identifier no cite can resolve fails the
// run, named in the failure message.
//
// Identifiers in a scope that holds no cite are ignored: with no anchor there
// is nothing to verify them against (this is what keeps Lean-theorem names in
// cite-free matrix columns out of the candidate set).
func extract(rel string, lineNo int, scope string) []cite {
	type rawCite struct {
		start, end int // byte span of the cite text within the scope
		text       string
		path       string
		lo, hi     int
		idents     []string
	}
	var raws []rawCite
	accept := func(spans [][]int, build func(m []int) rawCite) {
		for _, m := range spans {
			s, e := m[0], m[1]
			overlap := false
			for _, r := range raws {
				if s < r.end && r.start < e {
					overlap = true
					break
				}
			}
			if overlap {
				continue
			}
			raws = append(raws, build(m))
		}
	}
	str := func(m []int, g int) string {
		if g < 0 || m[2*g] < 0 {
			return ""
		}
		return scope[m[2*g]:m[2*g+1]]
	}
	// Embedded form first: its span overlaps what the L-form regex could
	// match inside it, and the embedded regex is the more specific one.
	accept(embeddedRe.FindAllStringSubmatchIndex(scope, -1), func(m []int) rawCite {
		lo := atoi(str(m, 3))
		hi := lo
		if s := str(m, 4); s != "" {
			hi = atoi(s)
			if hi < lo {
				lo, hi = hi, lo
			}
		}
		return rawCite{start: m[0], end: m[1], text: scope[m[0]:m[1]], path: str(m, 1), lo: lo, hi: hi}
	})
	accept(citeRe.FindAllStringSubmatchIndex(scope, -1), func(m []int) rawCite {
		lo := atoi(str(m, 2))
		hi := lo
		if s := str(m, 3); s != "" {
			hi = atoi(s)
			if hi < lo {
				lo, hi = hi, lo
			}
		}
		return rawCite{start: m[0], end: m[1], text: scope[m[0]:m[1]], path: str(m, 1), lo: lo, hi: hi}
	})
	accept(colonRe.FindAllStringSubmatchIndex(scope, -1), func(m []int) rawCite {
		lo := atoi(str(m, 2))
		hi := lo
		// "NNN/MMM-KKK" chains: the range end is the last number run.
		if chain := str(m, 3); chain != "" {
			digits := nonIdentRe.ReplaceAllString(chain, " ")
			fields := strings.Fields(digits)
			if n := len(fields); n > 0 {
				hi = atoi(fields[n-1])
				if hi < lo {
					lo, hi = hi, lo
				}
			}
		}
		return rawCite{start: m[0], end: m[1], text: scope[m[0]:m[1]], path: str(m, 1), lo: lo, hi: hi}
	})
	if len(raws) == 0 {
		return nil
	}
	for _, id := range identTokensIn(scope) {
		best, bestDist := -1, 0
		for i := range raws {
			d := spanDist(id, raws[i].start, raws[i].end)
			if best < 0 || d < bestDist {
				best, bestDist = i, d
			}
		}
		raws[best].idents = append(raws[best].idents, id.name)
	}
	sort.Slice(raws, func(i, j int) bool { return raws[i].start < raws[j].start })
	cites := make([]cite, 0, len(raws))
	for _, r := range raws {
		cites = append(cites, cite{
			src:    rel,
			line:   lineNo,
			text:   strings.TrimSpace(r.text),
			path:   r.path,
			lo:     r.lo,
			hi:     r.hi,
			idents: r.idents,
		})
	}
	return cites
}

// spanDist is the text distance between an identifier token and a cite span:
// zero when the identifier lies inside the cite (embedded form), else the
// gap between them.
func spanDist(id identTok, citeStart, citeEnd int) int {
	switch {
	case id.start < citeEnd && citeStart < id.end:
		return 0
	case id.end <= citeStart:
		return citeStart - id.end
	default:
		return id.start - citeEnd
	}
}

// identTok is one identifier-shaped candidate token with its byte offsets in
// the enclosing scope text.
type identTok struct {
	name  string
	start int
	end   int
}

// identTokensIn returns the identifier candidates of a scope from its
// backticked spans, in first-seen order. Dotted and spaced snippets (`u.WorkerID
// = res.ID`) contribute their identifier-shaped parts; keywords, tokens shorter
// than three characters, bare file names, `file.go fnName` file tokens, and
// Test-prefixed tokens are dropped. Test names are dropped because they are
// referenced by name (existence is checked by the spec-coverage test), not as
// line anchors: a cite like `TestFoo` (foo_test.go:701) points into the test
// body, hundreds of lines below the func declaration, so demanding the test
// name inside the cited window would fail valid cites.
func identTokensIn(scope string) []identTok {
	var out []identTok
	seen := map[string]bool{}
	add := func(name string, start int) {
		if len(name) < 3 || !identTokenRe.MatchString(name) || keywordStoplist[name] {
			return
		}
		if len(name) > 4 && strings.HasPrefix(name, "Test") && name[4] >= 'A' && name[4] <= 'Z' {
			return
		}
		if seen[name] {
			return
		}
		seen[name] = true
		out = append(out, identTok{name: name, start: start, end: start + len(name)})
	}
	for _, m := range backtickRe.FindAllStringSubmatchIndex(scope, -1) {
		inner := scope[m[2]:m[3]]
		if em := embeddedSpanRe.FindStringSubmatchIndex(inner); em != nil {
			add(inner[em[4]:em[5]], m[2]+em[4])
			continue
		}
		if goFileSpanRe.MatchString(inner) {
			continue
		}
		for _, tok := range tokenRuns(inner, m[2]) {
			add(tok.name, tok.start)
		}
	}
	return out
}

// tokenRuns returns the ASCII identifier-shaped runs of s, with offsets
// relative to base.
func tokenRuns(s string, base int) []identTok {
	var out []identTok
	i := 0
	for i < len(s) {
		if isIdentByte(s[i]) {
			j := i
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			out = append(out, identTok{name: s[i:j], start: base + i, end: base + j})
			i = j
		} else {
			i++
		}
	}
	return out
}

func isIdentByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
