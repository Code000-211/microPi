package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// recallFenceRe matches opening or closing recalled_memory fence tags case-insensitively,
// including optional whitespace or attributes that HTML/XML parsers accept.
var recallFenceRe = regexp.MustCompile(`(?i)<\s*/?\s*recalled_memory\b[^>]*>?`)

const maxHashFileBytes = 16 * 1024 * 1024

// confusableMap folds common Cyrillic, Greek, and typographic homoglyphs to their ASCII skeletons
// so unicode look-alike keys or values cannot bypass rejected-value tombstone checks.
var confusableMap = map[rune]rune{
	// Cyrillic lowercase lookalikes
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x', 'і': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'ԛ': 'q', 'ԝ': 'w',
	// Cyrillic uppercase lookalikes (folded after case-folding, included for completeness)
	'А': 'a', 'В': 'b', 'Е': 'e', 'К': 'k', 'М': 'm', 'Н': 'h', 'О': 'o', 'Р': 'p', 'С': 'c', 'Т': 't', 'Х': 'x', 'І': 'i', 'Ј': 'j', 'Ѕ': 's',
	// Greek lookalikes
	'α': 'a', 'ο': 'o', 'ρ': 'p', 'ν': 'v', 'τ': 't', 'κ': 'k', 'χ': 'x', 'ι': 'i', 'ε': 'e',
	'Α': 'a', 'Β': 'b', 'Ε': 'e', 'Ζ': 'z', 'Η': 'h', 'Ι': 'i', 'Κ': 'k', 'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Υ': 'y', 'Χ': 'x',
	// Common dash/quote variants
	'\u2010': '-', '\u2011': '-', '\u2012': '-', '\u2013': '-', '\u2014': '-', '\u2212': '-',
	'\u2018': '\'', '\u2019': '\'', '\u201c': '"', '\u201d': '"',
}

// NormalizeText applies NFKC normalization, strips invisible format/zero-width characters,
// folds common homoglyphs, lowercases, and collapses whitespace.
func NormalizeText(s string) string {
	nfkc := norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(nfkc))
	for _, r := range nfkc {
		// Drop format/zero-width characters (e.g. ZWSP, ZWNJ, ZWJ, BOM, soft hyphen).
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		r = unicode.ToLower(r)
		if mapped, ok := confusableMap[r]; ok {
			r = mapped
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// CanonicalKey builds a normalized identity key from a memory's subject and predicate.
func CanonicalKey(subject, predicate string) string {
	return NormalizeText(subject) + "::" + NormalizeText(predicate)
}

// ScopeForCWD derives a deterministic project scope key from the repository root (or canonical
// working directory when not inside a git checkout). Callers cannot forge arbitrary scope strings.
func ScopeForCWD(cwd string) string {
	root := resolveProjectRoot(cwd)
	sum := sha256.Sum256([]byte(root))
	return "project:" + hex.EncodeToString(sum[:8])
}

func resolveProjectRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = filepath.Clean(cwd)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	dir := abs
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		dir = parent
	}
}

// ContainsSelfScaffolding reports whether text includes memory recall fences or scaffolding
// that must never be captured back into the store as evidence.
func ContainsSelfScaffolding(text string) bool {
	return recallFenceRe.MatchString(text)
}

// HashFile computes the SHA-256 hex digest of a regular file (capped at maxHashFileBytes)
// for non-destructive staleness checks.
func HashFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("memory: refusing to hash non-regular file")
	}
	if info.Size() > maxHashFileBytes {
		return "", fmt.Errorf("memory: file exceeds %d byte hash limit", maxHashFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, maxHashFileBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
