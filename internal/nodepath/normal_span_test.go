package nodepath

import (
	"math/rand"
	"strings"
	"testing"
)

// The substring that normalizeString returns for a path that is already normal is what Node's algorithm builds, for both
// flavors and both settings of allowAboveRoot.
func TestNormalPathSpanIsTheBuiltResult(t *testing.T) {
	paths := []string{
		"", "/", "//", "a", "/a", "a/", "/a/b/c", "/a/b/c/", "//a//b", "a/./b", "a/../b", "../a", "/..", ".", "./a", "a/.", "...",
		"/a/.../b", ".a/b.", "a\\b", "\\a\\b", "C:\\a\\b", "C:/a/b", "a\\/b", "\\\\server\\share\\x",
	}
	for _, row := range randomPathRows(400) {
		paths = append(paths, row.A, row.B, row.C)
	}
	for _, path := range paths {
		for _, flavor := range []struct {
			separator byte
			isSep     func(int) bool
		}{{slash, isPosixSeparator}, {backslash, isSeparator}} {
			for _, above := range []bool{false, true} {
				if got, want := normalizeString(path, above, flavor.separator, flavor.isSep), buildNormal(path, above, flavor.separator, flavor.isSep); got != want {
					t.Errorf("normalizeString(%q, %v, %q) = %q, want %q", path, above, flavor.separator, got, want)
				}
			}
		}
	}
}

// A working directory and its ancestors are absolute and normal: resolving one allocates nothing.
func TestResolveOfANormalAbsolutePathAllocatesNothing(t *testing.T) {
	path := "/tmp/pig/" + strings.Repeat("level/", 16) + "w"
	if got, err := PosixResolve(Env{}, path); err != nil || got != path {
		t.Fatalf("PosixResolve(%q) = %q, %v", path, got, err)
	}
	if allocs := testing.AllocsPerRun(100, func() { _, _ = PosixResolve(Env{}, path) }); allocs != 0 {
		t.Errorf("PosixResolve of a normal absolute path allocates %v times, want 0", allocs)
	}
}

// pathRow is three strings built from separators, drive letters, UNC and device roots, Windows reserved device names ("CON:", "COM1:",
// "COM\u00b9:", a name with a trailing letter, which Node's colon-less slice(0, -1) also counts) and one inserted character.
type pathRow struct{ A, B, C string }

func randomPathRows(count int) []pathRow {
	random := rand.New(rand.NewSource(9))
	pieces := []string{
		"", ".", "..", "/", "\\", "//", "\\\\", "a", "b", "a/b", "a\\b", "C:", "C:\\", "C:/", "C:a", "c:\\x", "D:..", "//server/share", "\\\\server\\share",
		"\\\\?\\C:\\x", "\\\\.\\pipe\\x", "\\\\?\\UNC\\s\\h", "a:b", ":", "...", "é", " ", "a.txt", ".bashrc", "a.", "..a", "x.tar.gz", "\\\\?\\", "\\\\.\\", "//?/c:/",
		"C:\\a\\..", "\x00", "CON\u00e9", "CON\U0001F600", "CON:", "com1:", "NUL:x", "LPT\u00b9:", "\u00b2", "\\\\?\\COM1:", "\\\\.\\con:", "CON", "CONx", "COM\u00b9:a",
		"prn", "AUX:", "\\\\?\\a\\b", "\\\\.\\NUL:x",
	}
	build := func() string {
		var b strings.Builder
		for range random.Intn(4) + 1 {
			b.WriteString(pieces[random.Intn(len(pieces))])
		}
		text := []rune(b.String())
		if random.Intn(4) == 0 && len(text) > 0 {
			at := random.Intn(len(text))
			return string(text[:at]) + string("/\\:. aZ"[random.Intn(7)]) + string(text[at:])
		}
		return string(text)
	}
	rows := make([]pathRow, count)
	for i := range rows {
		rows[i] = pathRow{build(), build(), build()}
	}
	return rows
}
