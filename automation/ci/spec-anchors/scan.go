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

// citeRe matches a Go line cite: a file path (or bare basename) ending in
// .go, optionally followed by a closing backtick, then "Lnnn" and an optional
// "-Lmmm"/"-mmm" range end. The approximate "~Lnnn" form deliberately does
// not match: approximate cites carry no exact anchor to verify.
var citeRe = regexp.MustCompile(`([\w/]+\.go)` + "`" + `?\s+L(\d+)(?:\s*-\s*L?(\d+))?`)

// backtickRe isolates backticked spans used for identifier context.
var backtickRe = regexp.MustCompile("`([^`]*)`")

// identTokenRe is a Go-identifier-shaped token.
var identTokenRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// goFileSpanRe matches a backticked span that is itself a cited file name
// (`teamwork_gates.go`); such spans carry no identifier context.
var goFileSpanRe = regexp.MustCompile(`^[\w/]+\.go$`)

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
// comment tree, with identifier candidates scoped to the same table cell or
// line.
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

// scanMarkdown extracts cites from a spec markdown document. Table rows scope
// identifiers to the individual cell that holds the cite; prose lines scope
// identifiers to the whole line. Fenced code blocks are skipped.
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
// a Lean comment line) and pairs each with the backticked identifier tokens
// found in the same scope.
func extract(rel string, lineNo int, scope string) []cite {
	matches := citeRe.FindAllStringSubmatch(scope, -1)
	if len(matches) == 0 {
		return nil
	}
	idents := identifiersIn(scope)
	cites := make([]cite, 0, len(matches))
	for _, m := range matches {
		lo := atoi(m[2])
		hi := lo
		if m[3] != "" {
			hi = atoi(m[3])
			if hi < lo {
				lo, hi = hi, lo
			}
		}
		cites = append(cites, cite{
			src:    rel,
			line:   lineNo,
			text:   strings.TrimSpace(m[0]),
			path:   m[1],
			lo:     lo,
			hi:     hi,
			idents: idents,
		})
	}
	return cites
}

// identifiersIn returns the Go-identifier-shaped tokens from backticked spans
// of a scope, in first-seen order. Dotted and spaced snippets (`u.WorkerID =
// res.ID`) contribute their identifier-shaped parts; keywords and tokens
// shorter than three characters are dropped.
func identifiersIn(scope string) []string {
	var idents []string
	seen := map[string]bool{}
	for _, m := range backtickRe.FindAllStringSubmatch(scope, -1) {
		if goFileSpanRe.MatchString(m[1]) {
			continue
		}
		for _, tok := range nonIdentRe.Split(m[1], -1) {
			if len(tok) < 3 || !identTokenRe.MatchString(tok) || keywordStoplist[tok] {
				continue
			}
			if !seen[tok] {
				seen[tok] = true
				idents = append(idents, tok)
			}
		}
	}
	return idents
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return n
}
