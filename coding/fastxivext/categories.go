package fastxivext

import (
	"slices"
	"strings"
)

// DefaultCategories is FastXiV's default AI/ML arXiv category set.
var DefaultCategories = []string{
	"cs.AI",
	"cs.CL",
	"cs.LG",
	"cs.IR",
	"cs.MA",
	"cs.NE",
	"stat.ML",
}

// physicsArchives lists arXiv archives that live under the `physics` OAI-PMH set
// (`physics:<archive>` in arXiv's OAI-PMH endpoint).
var physicsArchives = map[string]bool{
	"astro-ph": true,
	"cond-mat": true,
	"gr-qc":    true,
	"hep-ex":   true,
	"hep-lat":  true,
	"hep-ph":   true,
	"hep-th":   true,
	"math-ph":  true,
	"nlin":     true,
	"nucl-ex":  true,
	"nucl-th":  true,
	"physics":  true,
	"quant-ph": true,
}

// ParseCategoryList splits a comma- or whitespace-separated list of arXiv category tags
// (e.g. "cs.AI, cs.SE, math.*" or "all") into normalized deduplicated entries.
func ParseCategoryList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.EqualFold(p, "all") || p == "*" {
			return []string{"all"}
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

// MatchesCategories reports whether a paper's categories match any configured tag pattern.
// Patterns may be:
//   - "all" or "*" (matches everything)
//   - exact category tag (e.g. "cs.AI", "stat.ML", "quant-ph")
//   - archive prefix wildcard (e.g. "cs.*" or "math.*")
func MatchesCategories(paperCats, wantPatterns []string) bool {
	if len(wantPatterns) == 0 {
		return true
	}
	for _, pat := range wantPatterns {
		if strings.EqualFold(pat, "all") || pat == "*" {
			return true
		}
		if strings.HasSuffix(pat, ".*") {
			prefix := strings.TrimSuffix(pat, "*") // keeps trailing "."
			bare := strings.TrimSuffix(pat, ".*")
			for _, c := range paperCats {
				if strings.HasPrefix(c, prefix) || c == bare {
					return true
				}
			}
			continue
		}
		if slices.Contains(paperCats, pat) {
			return true
		}
	}
	return false
}

// DeriveSets infers the arXiv OAI-PMH set specs needed to harvest the configured categories.
// For example:
//   - "cs.AI", "cs.SE" -> "cs"
//   - "stat.ML" -> "stat"
//   - "math.LO" -> "math"
//   - "quant-ph" -> "physics:quant-ph"
//   - "astro-ph.CO" -> "physics:astro-ph"
//   - "all" -> default broad sets ("cs", "stat") unless explicit sets are provided.
func DeriveSets(categories []string) []string {
	if len(categories) == 0 {
		return []string{"cs", "stat"}
	}
	seen := make(map[string]struct{})
	var sets []string
	add := func(s string) {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			sets = append(sets, s)
		}
	}
	for _, raw := range categories {
		if strings.EqualFold(raw, "all") || raw == "*" {
			return []string{"cs", "stat"}
		}
		archive := raw
		if prefix, _, ok := strings.Cut(raw, "."); ok {
			archive = prefix
		}
		archive = strings.TrimSpace(archive)
		if archive == "" {
			continue
		}
		if archive == "physics" {
			add("physics")
		} else if physicsArchives[archive] {
			add("physics:" + archive)
		} else {
			add(archive)
		}
	}
	if len(sets) == 0 {
		return []string{"cs", "stat"}
	}
	return sets
}
