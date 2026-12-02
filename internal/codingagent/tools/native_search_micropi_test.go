package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// µPi: native grep decodes UTF-16 with either byte order mark, as ripgrep does, also on the second search (the content cache holds the
// decoded text, not the "binary" verdict a NUL byte would give).
func TestNativeGrepDecodesBigEndianUTF16(t *testing.T) {
	ClearNativeSearchCache()
	dir := t.TempDir()
	path := filepath.Join(dir, "be.txt")
	var data []byte
	for _, unit := range utf16.Encode([]rune("\uFEFFfirst\nneedle ä\n")) {
		data = append(data, byte(unit>>8), byte(unit))
	}
	writeTestFile(t, path, data)
	for range 2 {
		if got := grepText(t, dir, map[string]any{"pattern": "needle"}); got != "be.txt:2: needle ä" {
			t.Fatalf("got %q", got)
		}
	}
}

// µPi: an absolute find pattern outside the search path matches the absolute paths; one under it is matched relative to it.
func TestNativeFindAbsolutePatterns(t *testing.T) {
	ClearNativeSearchCache()
	dir := t.TempDir()
	project := filepath.Join(dir, "proj")
	if err := os.MkdirAll(filepath.Join(project, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(project, "lib", "b.ts"), nil)
	for pattern, want := range map[string]string{
		filepath.ToSlash(project) + "/lib/*.ts": "lib/b.ts",
		filepath.ToSlash(dir) + "/*/lib/*.ts":   "lib/b.ts",
		filepath.ToSlash(dir) + "/other/*.ts":   "",
	} {
		res, err := nativeFindDetailed(t.Context(), pattern, project, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if len(res.paths) == 1 {
			got = res.paths[0]
		} else if len(res.paths) > 1 {
			t.Fatalf("%s = %q", pattern, res.paths)
		}
		if got != want {
			t.Errorf("%s = %q, want %q", pattern, got, want)
		}
	}
}

// µPi: guards requiredLiteral and buildLineMatcher prefilter agreement across RE2 quantifiers ({m,n}, ?, *, +),
// literal brace forms, character classes, escapes, alternations, and case-folding, plus end-to-end GrepTool execution.
func TestRequiredLiteralAndPrefilterQuantifiers(t *testing.T) {
	reqCases := []struct {
		expr     string
		wantPre  string
		wantFold bool
	}{
		{"[0-9a-f]{8,16}", "", false},
		{"foo{2,4}bar", "bar", false},
		{"a{0,3}", "", false},
		{"abcd{0,2}", "abc", false},
		{"a{0}", "", false},
		{"abcd{0}", "abc", false},
		{"x{100}", strings.Repeat("x", 16), false},
		{"a{3}", "aaa", false},
		{"a{3,}", "aaa", false},
		{"a{2,4}?", "", false},
		{"a{3,5}?", "aaa", false},
		{"(ab){2,4}", "", false},
		{"(abc){2,4}", "abc", false},
		{`\d{4}`, "", false},
		{".{3,5}needle", "needle", false},
		{"a{,3}", "a{,3}", false},
		{"{foo}", "{foo}", false},
		{"{1,a}", "{1,a}", false},
		{"{123", "{123", false},
		{`\{1,3\}`, "{1,3}", false},
		{"[a{1,3}]", "", false},
		{"a{01}", "a{01}", false},
		{"[Hh]ello", "Hello", true},
		{"(?i)[0-9a-f]{8,16}", "", false},
		{"(?i)prefix-[0-9a-f]{8,16}", "prefix-", true},
		{"ab(?i)cdef", "abcdef", true},
		{`\p{Latin}`, "", false},
		{`\x41foo`, "Afoo", false},
		{"[]abc]", "", false},
		{"[[:alpha:]foo]", "", false},
		{"(foo|bar)baz", "baz", false},
		{"foo|bar", "", false},
		{"ab+c", "", false},
	}
	for _, tc := range reqCases {
		gotPre, gotFold := requiredLiteral(tc.expr)
		preMatch := string(gotPre) == tc.wantPre
		if tc.wantFold {
			preMatch = strings.EqualFold(string(gotPre), tc.wantPre)
		}
		if !preMatch || gotFold != tc.wantFold {
			t.Errorf("requiredLiteral(%q) = (%q, %v), want (%q, %v)", tc.expr, string(gotPre), gotFold, tc.wantPre, tc.wantFold)
		}
	}

	corpus := []string{
		"deadbeef1234",
		"0123456789abcdef",
		"foooobar",
		"foobar",
		"fooobar",
		"abc",
		"abcd",
		"abcdd",
		"aaa",
		"aaaaa",
		"zzzz",
		strings.Repeat("x", 100),
		strings.Repeat("x", 99),
		"abab",
		"abcabc",
		"1234",
		"12345needle",
		"a{,3}",
		"literal {foo} value",
		"brace {1,a} here",
		"unclosed {123 end",
		"escaped {1,3} text",
		"single } char",
		"a{01}",
		"hello world",
		"Hello world",
		"HELLO world",
		"PREFIX-01234567",
		"abCDEF",
		"abcdef",
		"café",
		"Afoo",
		"41foo",
		"]",
		"a",
		"foobaz",
		"barbaz",
		"foo",
		"bar",
		"abbc",
		"abc",
		"ac",
		"\u212aello",
		"\u017ftart",
	}

	type matchCase struct {
		pattern    string
		ignoreCase bool
	}
	var matchCases []matchCase
	for _, tc := range reqCases {
		matchCases = append(matchCases, matchCase{pattern: tc.expr, ignoreCase: false})
		if !strings.HasPrefix(tc.expr, "(?i)") {
			matchCases = append(matchCases, matchCase{pattern: tc.expr, ignoreCase: true})
		}
	}

	for _, mc := range matchCases {
		expr := mc.pattern
		if mc.ignoreCase && !strings.HasPrefix(expr, "(?i)") {
			expr = "(?i)" + expr
		}
		re := regexp.MustCompile(expr)
		m, err := buildLineMatcher(mc.pattern, mc.ignoreCase, false)
		if err != nil {
			t.Fatalf("buildLineMatcher(%q, %v): %v", mc.pattern, mc.ignoreCase, err)
		}
		for _, line := range corpus {
			b := []byte(line)
			want := re.Match(b)
			got := m.prefilter(b) && m.matchLine(b)
			if got != want {
				t.Errorf("pattern=%q ignoreCase=%v line=%q: matcher=%v, regexp=%v", mc.pattern, mc.ignoreCase, line, got, want)
			}
		}
	}

	// End-to-end GrepTool execution confirming zero false negatives on quantifier and literal-brace patterns.
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "sample.txt"), []byte(strings.Join([]string{
		"hash=deadbeef1234",
		"seq=foooobar",
		"opt=abc",
		"empty=zzz",
		"comma=a{,3}",
		"lit={foo}",
		"runs=" + strings.Repeat("x", 120),
		"case=hello",
	}, "\n")+"\n"))

	tool := &GrepTool{CWD: dir}
	for _, tc := range []struct {
		pattern string
		want    string
	}{
		{"[0-9a-f]{8,16}", "sample.txt:1: hash=deadbeef1234"},
		{"foo{2,4}bar", "sample.txt:2: seq=foooobar"},
		{"abcd{0,2}", "sample.txt:3: opt=abc"},
		{"a{0,3}", "sample.txt:1: hash=deadbeef1234"},
		{"a{,3}", "sample.txt:5: comma=a{,3}"},
		{"{foo}", "sample.txt:6: lit={foo}"},
		{"x{100}", "sample.txt:7: runs=" + strings.Repeat("x", 120)},
		{"[Hh]ello", "sample.txt:8: case=hello"},
	} {
		raw, _ := json.Marshal(map[string]any{"pattern": tc.pattern})
		res, err := tool.Execute(context.Background(), "c", raw, nil)
		if err != nil {
			t.Fatalf("pattern %q: %v", tc.pattern, err)
		}
		out := extractText(res.Content)
		if !strings.Contains(out, tc.want) {
			t.Errorf("pattern %q: output %q missing %q", tc.pattern, out, tc.want)
		}
	}
}

// µPi: guards parallel nativeGrep (>= 8 files) trailing context preservation, exact Limit vs Limit+1 reporting,
// probe mode across chunks, demotion of matches inside trailing context, and exact equivalence with sequential nativeGrep.
func TestNativeGrepParallelExactLimitAndTrailingContext(t *testing.T) {
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	t.Run("exact limit across 12 files preserves trailing context without limit notice", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 12 {
			name := fmt.Sprintf("f%02d.txt", i)
			content := "plain1\nplain2\n"
			switch i {
			case 2:
				content = "beforeA\nNEEDLE A\nafterA1\nafterA2\nafterA3\n"
			case 5:
				content = "beforeB\nNEEDLE B\nafterB1\nafterB2\nafterB3\n"
			}
			writeTestFile(t, filepath.Join(dir, name), []byte(content))
		}
		for _, ctxLines := range []float64{0, 2} {
			params := map[string]any{"pattern": "NEEDLE", "limit": 2, "context": ctxLines}
			res := runGrep(t, dir, params)
			out := res.Text()
			if strings.Contains(out, "limit reached") {
				t.Fatalf("context=%v: unexpected limit notice in %q", ctxLines, out)
			}
			if res.Details != nil {
				t.Fatalf("context=%v: expected nil details on exact limit, got %#v", ctxLines, res.Details)
			}
			if ctxLines == 2 {
				want := strings.Join([]string{
					"f02.txt-1- beforeA",
					"f02.txt:2: NEEDLE A",
					"f02.txt-3- afterA1",
					"f02.txt-4- afterA2",
					"f05.txt-1- beforeB",
					"f05.txt:2: NEEDLE B",
					"f05.txt-3- afterB1",
					"f05.txt-4- afterB2",
				}, "\n")
				if out != want {
					t.Fatalf("context=2:\ngot:\n%s\nwant:\n%s", out, want)
				}
			}
		}
	})

	t.Run("exact limit with adjacent overlapping matches preserves trailing context", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 12 {
			content := "plain\n"
			if i == 3 {
				content = "NEEDLE 1\nNEEDLE 2\nafter1\nafter2\nafter3\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}
		res := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		want := strings.Join([]string{
			"f03.txt:1: NEEDLE 1",
			"f03.txt:2: NEEDLE 2",
			"f03.txt-3- after1",
			"f03.txt-4- after2",
		}, "\n")
		if res.Text() != want {
			t.Fatalf("got:\n%s\nwant:\n%s", res.Text(), want)
		}
		if res.Details != nil {
			t.Fatalf("expected nil details on exact limit, got %#v", res.Details)
		}
	})

	t.Run("limit plus one in later file of same chunk drops orphan leading context", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 12 {
			content := "plain\n"
			switch i {
			case 1:
				content = "b1\nNEEDLE 1\na1\na2\na3\n"
			case 3:
				content = "b2\nNEEDLE 2\nc1\nc2\nc3\n"
			case 7:
				content = "orphan1\norphan2\nNEEDLE 3\nd1\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}
		res := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		body, notice, ok := strings.Cut(res.Text(), "\n\n")
		if !ok || !strings.Contains(notice, "2 matches limit reached") {
			t.Fatalf("expected limit notice, got %q", res.Text())
		}
		wantBody := strings.Join([]string{
			"f01.txt-1- b1",
			"f01.txt:2: NEEDLE 1",
			"f01.txt-3- a1",
			"f01.txt-4- a2",
			"f03.txt-1- b2",
			"f03.txt:2: NEEDLE 2",
			"f03.txt-3- c1",
			"f03.txt-4- c2",
		}, "\n")
		if body != wantBody {
			t.Fatalf("body:\ngot:\n%s\nwant:\n%s", body, wantBody)
		}
		if strings.Contains(body, "orphan") || strings.Contains(body, "f07.txt") {
			t.Fatalf("unexpected orphan context from later file:\n%s", body)
		}
		det, ok := res.Details.(*GrepDetails)
		if !ok || det.MatchLimitReached != 2 {
			t.Fatalf("expected MatchLimitReached=2, got %#v", res.Details)
		}
	})

	t.Run("multi-chunk probe mode detects match in later chunk and stays false when absent", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 40 {
			content := "filler\n"
			switch i {
			case 0:
				content = "p0\nNEEDLE 1\nt1\nt2\n"
			case 1:
				content = "p1\nNEEDLE 2\nu1\nu2\nu3\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}
		// No extra match in later chunks -> matchLimitReached must be false.
		resExact := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		if strings.Contains(resExact.Text(), "limit reached") || resExact.Details != nil {
			t.Fatalf("expected exact limit without notice across 40 files, got %q (%#v)", resExact.Text(), resExact.Details)
		}
		if !strings.Contains(resExact.Text(), "f01.txt-4- u2") {
			t.Fatalf("missing trailing context of Limit-th match:\n%s", resExact.Text())
		}

		// Add extra match in chunk >= 1 (f38.txt) -> probe mode must detect it.
		writeTestFile(t, filepath.Join(dir, "f38.txt"), []byte("lead\nNEEDLE 3\ntrail\n"))
		ClearNativeSearchCache()
		resOver := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		body, notice, ok := strings.Cut(resOver.Text(), "\n\n")
		if !ok || !strings.Contains(notice, "2 matches limit reached") {
			t.Fatalf("expected probe mode to report limit reached, got %q", resOver.Text())
		}
		if strings.Contains(body, "f38.txt") || !strings.Contains(body, "f01.txt-4- u2") {
			t.Fatalf("unexpected body:\n%s", body)
		}
		det, ok := resOver.Details.(*GrepDetails)
		if !ok || det.MatchLimitReached != 2 {
			t.Fatalf("expected MatchLimitReached=2, got %#v", resOver.Details)
		}
	})

	t.Run("same-chunk overshoot inside trailing context demotes extra match and stops after window", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 12 {
			content := "plain\n"
			switch i {
			case 0:
				content = "NEEDLE 1\n"
			case 1:
				content = "before\nNEEDLE 2\nNEEDLE 3\nafter2\nbeyond\nNEEDLE 4\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}
		res := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		body, notice, ok := strings.Cut(res.Text(), "\n\n")
		if !ok || !strings.Contains(notice, "2 matches limit reached") {
			t.Fatalf("expected limit notice, got %q", res.Text())
		}
		wantBody := strings.Join([]string{
			"f00.txt:1: NEEDLE 1",
			"f01.txt-1- before",
			"f01.txt:2: NEEDLE 2",
			"f01.txt-3- NEEDLE 3",
			"f01.txt-4- after2",
		}, "\n")
		if body != wantBody {
			t.Fatalf("body:\ngot:\n%s\nwant:\n%s", body, wantBody)
		}
	})

	t.Run("same-chunk overshoot outside trailing context in same file suppresses extra leading context", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 12 {
			content := "plain\n"
			switch i {
			case 0:
				content = "NEEDLE 1\n"
			case 1:
				content = "l1\nNEEDLE 2\nl3\nl4\ngap\nlead1\nlead2\nNEEDLE 3\ntrail\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}
		res := runGrep(t, dir, map[string]any{"pattern": "NEEDLE", "limit": 2, "context": 2})
		body, notice, ok := strings.Cut(res.Text(), "\n\n")
		if !ok || !strings.Contains(notice, "2 matches limit reached") {
			t.Fatalf("expected limit notice, got %q", res.Text())
		}
		wantBody := strings.Join([]string{
			"f00.txt:1: NEEDLE 1",
			"f01.txt-1- l1",
			"f01.txt:2: NEEDLE 2",
			"f01.txt-3- l3",
			"f01.txt-4- l4",
		}, "\n")
		if body != wantBody {
			t.Fatalf("body:\ngot:\n%s\nwant:\n%s", body, wantBody)
		}
	})

	t.Run("parallel matches sequential nativeGrep byte-for-byte across 40 files", func(t *testing.T) {
		ClearNativeSearchCache()
		dir := t.TempDir()
		for i := range 40 {
			var content string
			switch i {
			case 0:
				content = "p\nHIT a\nq\n"
			case 1:
				content = "l1\nHIT b\nHIT c\nl4\nl5\nl6\nHIT d\nl8\n"
			case 2:
				content = "x\nHIT e\nHIT f\n"
			case 10:
				content = "a\nb\nc\nHIT g\nd\ne\nf\ng\nHIT h\nh\n"
			case 35:
				content = "late1\nlate2\nHIT i\nlate4\n"
			default:
				content = "nothing here\njust filler\n"
			}
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
		}

		readFile := func(p string) (string, error) {
			b, err := os.ReadFile(p)
			return string(b), err
		}
		formatEv := func(ev nativeGrepEvent) string {
			return fmt.Sprintf("%s:%d:%v:%q", filepath.Base(ev.absPath), ev.lineNumber, ev.isMatch, ev.lineText)
		}

		for _, limit := range []int{1, 2, 3, 5, 8, 9, 10} {
			for _, ctxLines := range []int{0, 1, 2, 5, 100} {
				var parEvents, seqEvents []string
				parCount, parLimit, err := nativeGrep(context.Background(), nativeGrepOpts{
					Pattern:     "HIT",
					SearchPath:  dir,
					IsDirectory: true,
					Context:     ctxLines,
					Limit:       limit,
				}, func(ev nativeGrepEvent) bool {
					parEvents = append(parEvents, formatEv(ev))
					return false
				})
				if err != nil {
					t.Fatalf("parallel limit=%d ctx=%d: %v", limit, ctxLines, err)
				}

				seqCount, seqLimit, err := nativeGrep(context.Background(), nativeGrepOpts{
					Pattern:     "HIT",
					SearchPath:  dir,
					IsDirectory: true,
					Context:     ctxLines,
					Limit:       limit,
					ReadFile:    readFile,
				}, func(ev nativeGrepEvent) bool {
					seqEvents = append(seqEvents, formatEv(ev))
					return false
				})
				if err != nil {
					t.Fatalf("sequential limit=%d ctx=%d: %v", limit, ctxLines, err)
				}

				if parCount != seqCount || parLimit != seqLimit || strings.Join(parEvents, "\n") != strings.Join(seqEvents, "\n") {
					t.Fatalf("limit=%d ctx=%d mismatch:\nparallel:   count=%d limit=%v\n%s\nsequential: count=%d limit=%v\n%s",
						limit, ctxLines, parCount, parLimit, strings.Join(parEvents, "\n"),
						seqCount, seqLimit, strings.Join(seqEvents, "\n"))
				}
			}
		}
	})
}

// µPi: guards that nativeGrep with Limit <= 0 is genuinely unlimited in both Context=0 and Context>0 paths.
func TestNativeGrepUnlimitedLimitZero(t *testing.T) {
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dir := t.TempDir()
	for i := range 10 {
		writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte("before\nHIT one\nmiddle\nHIT two\nafter\n"))
	}

	for _, limit := range []int{0, -1} {
		for _, ctxLines := range []int{0, 1} {
			var matches int
			count, limitReached, err := nativeGrep(context.Background(), nativeGrepOpts{
				Pattern:     "HIT",
				SearchPath:  dir,
				IsDirectory: true,
				Context:     ctxLines,
				Limit:       limit,
			}, func(ev nativeGrepEvent) bool {
				if ev.isMatch {
					matches++
				}
				return false
			})
			if err != nil {
				t.Fatalf("limit=%d ctx=%d: %v", limit, ctxLines, err)
			}
			if count != 20 || matches != 20 || limitReached {
				t.Fatalf("limit=%d ctx=%d: count=%d matches=%d limitReached=%v, want 20/20/false", limit, ctxLines, count, matches, limitReached)
			}
		}
	}
}

// µPi: guards that context cancellation during parallel nativeGrep (including probe mode) returns context.Canceled and GrepTool reports abort.
func TestNativeGrepParallelContextCancelDuringProbe(t *testing.T) {
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dir := t.TempDir()
	for i := range 40 {
		content := "filler\n"
		switch i {
		case 0:
			content = "HIT first\n"
		case 39:
			content = "HIT last\n"
		}
		writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
	}

	// Cancel right after the Limit-th match is emitted in chunk 0, before chunk 1 probe runs.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, _, err := nativeGrep(ctx, nativeGrepOpts{
		Pattern:     "HIT",
		SearchPath:  dir,
		IsDirectory: true,
		Limit:       1,
	}, func(ev nativeGrepEvent) bool {
		if ev.isMatch {
			cancel()
		}
		return false
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during probe, got %v", err)
	}

	// Pre-canceled context through GrepTool returns "Operation aborted".
	canceledCtx, stop := context.WithCancel(context.Background())
	stop()
	tool := &GrepTool{CWD: dir}
	raw, _ := json.Marshal(map[string]any{"pattern": "HIT", "limit": 1})
	res, err := tool.Execute(canceledCtx, "c", raw, nil)
	if err != nil {
		t.Fatalf("GrepTool.Execute returned err: %v", err)
	}
	if !res.IsError || extractText(res.Content) != "Operation aborted" {
		t.Fatalf("expected abort error result, got IsError=%v text=%q", res.IsError, extractText(res.Content))
	}
}

// µPi: guards streaming emitPieceContext against signed integer overflow (Context=math.MaxInt)
// and unbounded O(Context) slice allocation/OOM (Context=1<<20, 1<<30, GrepTool context=1e30)
// on files larger than wholeFileBytes (2 MB), plus overlapping-match parity with searchBufferLines.
func TestEmitPieceContextHugeContextNoOverflowOrOOM(t *testing.T) {
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dir := t.TempDir()
	largePath := filepath.Join(dir, "huge.txt")
	largeContent := []byte("HIT line one\n" + "ctx " + strings.Repeat("a", wholeFileBytes+4096) + "\n" + "tail line three\n")
	writeTestFile(t, largePath, largeContent)

	matcher, err := buildLineMatcher("HIT", false, true)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("Context=math.MaxInt on >2MB file does not overflow and emits all 3 lines", func(t *testing.T) {
		var lineNos []int
		var matchFlags []bool
		count := 0
		limitReached := false
		stopped, err := searchInPieces(context.Background(), largePath, matcher, nativeGrepOpts{
			Context: math.MaxInt,
			Limit:   1,
		}, &count, &limitReached, func(ev nativeGrepEvent) bool {
			lineNos = append(lineNos, ev.lineNumber)
			matchFlags = append(matchFlags, ev.isMatch)
			return false
		})
		if err != nil {
			t.Fatal(err)
		}
		if count != 1 || limitReached || stopped {
			t.Fatalf("count=%d limitReached=%v stopped=%v, want 1/false/false", count, limitReached, stopped)
		}
		if !slices.Equal(lineNos, []int{1, 2, 3}) || !slices.Equal(matchFlags, []bool{true, false, false}) {
			t.Fatalf("emitted lines=%v flags=%v, want [1 2 3] / [true false false]", lineNos, matchFlags)
		}

		// Also verify end-to-end GrepTool with context=1e30 on the >2MB file.
		tool := &GrepTool{CWD: dir}
		raw, _ := json.Marshal(map[string]any{"pattern": "HIT", "path": "huge.txt", "context": 1e30, "limit": 1})
		res, err := tool.Execute(context.Background(), "c", raw, nil)
		if err != nil || res.IsError {
			t.Fatalf("GrepTool context=1e30: err=%v isError=%v text=%q", err, res.IsError, extractText(res.Content))
		}
		out := extractText(res.Content)
		if !strings.Contains(out, "huge.txt:1: HIT line one") || !strings.Contains(out, "huge.txt-3- tail line three") {
			t.Fatalf("GrepTool context=1e30 missing expected lines:\n%s", out)
		}
	})

	t.Run("Context=1<<20 and 1<<30 stay O(1) in Context without unbounded plan allocation", func(t *testing.T) {
		smallPath := filepath.Join(dir, "small.txt")
		writeTestFile(t, smallPath, []byte("HIT line one\nctx two\ntail three\n"))
		for _, ctxLines := range []int{1 << 20, 1 << 30} {
			f, err := os.Open(smallPath)
			if err != nil {
				t.Fatal(err)
			}
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			count := 0
			limitReached := false
			var lineNos []int
			_, err = emitPieceContext(context.Background(), f, smallPath, []pieceMatch{{lineNumber: 1}}, nativeGrepOpts{
				Context: ctxLines,
				Limit:   1,
			}, &count, &limitReached, func(ev nativeGrepEvent) bool {
				lineNos = append(lineNos, ev.lineNumber)
				return false
			})
			runtime.ReadMemStats(&after)
			_ = f.Close()
			if err != nil {
				t.Fatalf("emitPieceContext ctx=%d: %v", ctxLines, err)
			}
			if count != 1 || limitReached || !slices.Equal(lineNos, []int{1, 2, 3}) {
				t.Fatalf("emitPieceContext ctx=%d: count=%d limit=%v lines=%v", ctxLines, count, limitReached, lineNos)
			}
			if delta := after.TotalAlloc - before.TotalAlloc; delta > 4<<20 {
				t.Fatalf("emitPieceContext ctx=%d allocated %d bytes (want O(1) < 4 MiB)", ctxLines, delta)
			}

			// Full searchInPieces on >2MB 3-line file must not grow with ctxLines (old bug: 101.93 MB at 1<<20, OOM at 1<<30).
			runtime.GC()
			runtime.ReadMemStats(&before)
			count = 0
			limitReached = false
			lineNos = nil
			_, err = searchInPieces(context.Background(), largePath, matcher, nativeGrepOpts{
				Context: ctxLines,
				Limit:   1,
			}, &count, &limitReached, func(ev nativeGrepEvent) bool {
				lineNos = append(lineNos, ev.lineNumber)
				return false
			})
			runtime.ReadMemStats(&after)
			if err != nil {
				t.Fatalf("searchInPieces ctx=%d: %v", ctxLines, err)
			}
			if count != 1 || limitReached || !slices.Equal(lineNos, []int{1, 2, 3}) {
				t.Fatalf("searchInPieces ctx=%d: count=%d limit=%v lines=%v", ctxLines, count, limitReached, lineNos)
			}
			if delta := after.TotalAlloc - before.TotalAlloc; delta > 48<<20 {
				t.Fatalf("searchInPieces ctx=%d on 3-line >2MB file allocated %d bytes (unbounded plan regression)", ctxLines, delta)
			}
		}
	})

	t.Run("overlapping matches on >2MB file match searchBufferLines with Context=math.MaxInt and Context=2", func(t *testing.T) {
		pad := strings.Repeat("b", wholeFileBytes+1024)
		cases := []struct {
			name    string
			content []byte
			stopAt  int // 0 means never stop early
		}{
			{
				name:    "exact limit overlapping (1,2)",
				content: []byte("HIT 1\nHIT 2\n" + pad + "\ntail 4\ntail 5\n"),
			},
			{
				name:    "demoted 3rd match inside window (1,2,3)",
				content: []byte("HIT 1\nHIT 2\nHIT 3\n" + pad + "\ntail 5\n"),
			},
			{
				name:    "early stop on demoted 3rd match (1,2,3)",
				content: []byte("HIT 1\nHIT 2\nHIT 3\n" + pad + "\ntail 5\n"),
				stopAt:  3,
			},
			{
				name:    "3rd match outside Context=2 window (1,2,5)",
				content: []byte("HIT 1\nHIT 2\ntail 3\n" + pad + "\nHIT 5\ntail 6\n"),
			},
			{
				name:    "early stop on final trailing line before outside 3rd match",
				content: []byte("HIT 1\nHIT 2\ntail 3\n" + pad + "\nHIT 5\ntail 6\n"),
				stopAt:  4,
			},
		}
		for _, tc := range cases {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".txt")
			writeTestFile(t, p, tc.content)
			for _, ctxLines := range []int{2, math.MaxInt} {
				opts := nativeGrepOpts{Context: ctxLines, Limit: 2}
				formatEv := func(ev nativeGrepEvent) string {
					return fmt.Sprintf("%d:%v:%v:%d", ev.lineNumber, ev.isMatch, ev.demotedMatch, len(ev.lineText))
				}

				var wholeEvs, pieceEvs []string
				wholeCnt, pieceCnt := 0, 0
				wholeLim, pieceLim := false, false
				wholeStop := searchBufferLines(p, tc.content, matcher, opts, &wholeCnt, &wholeLim, func(ev nativeGrepEvent) bool {
					wholeEvs = append(wholeEvs, formatEv(ev))
					return tc.stopAt > 0 && len(wholeEvs) == tc.stopAt
				})
				pieceStop, err := searchInPieces(context.Background(), p, matcher, opts, &pieceCnt, &pieceLim, func(ev nativeGrepEvent) bool {
					pieceEvs = append(pieceEvs, formatEv(ev))
					return tc.stopAt > 0 && len(pieceEvs) == tc.stopAt
				})
				if err != nil {
					t.Fatalf("%s ctx=%d: %v", tc.name, ctxLines, err)
				}
				if wholeCnt != pieceCnt || wholeLim != pieceLim || wholeStop != pieceStop || !slices.Equal(wholeEvs, pieceEvs) {
					t.Fatalf("%s ctx=%d mismatch:\nwhole: cnt=%d lim=%v stop=%v evs=%v\npiece: cnt=%d lim=%v stop=%v evs=%v",
						tc.name, ctxLines, wholeCnt, wholeLim, wholeStop, wholeEvs, pieceCnt, pieceLim, pieceStop, pieceEvs)
				}
			}
		}
	})
}

// µPi: guards parallel vs sequential nativeGrep parity when a caller's emit callback stops early
// on a worker-demoted match inside the Limit-th match's trailing context.
func TestNativeGrepParallelEarlyStopOnDemotedMatch(t *testing.T) {
	ClearNativeSearchCache()
	defer ClearNativeSearchCache()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	readFile := func(p string) (string, error) {
		b, err := os.ReadFile(p)
		return string(b), err
	}
	formatEv := func(ev nativeGrepEvent) string {
		return fmt.Sprintf("%s:%d:%v:%q", filepath.Base(ev.absPath), ev.lineNumber, ev.isMatch, ev.lineText)
	}

	cases := []struct {
		name      string
		files     map[int]string
		stopAt    int
		wantCount int
		wantLimit bool
	}{
		{
			name: "stop on worker-demoted 3rd match in same file",
			files: map[int]string{
				1: "l1\nHIT 1\nHIT 2\nHIT 3\nl5\n",
			},
			stopAt:    4,
			wantCount: 2,
			wantLimit: true,
		},
		{
			name: "stop on 2nd match before worker-demoted 3rd match",
			files: map[int]string{
				1: "l1\nHIT 1\nHIT 2\nHIT 3\nl5\n",
			},
			stopAt:    3,
			wantCount: 2,
			wantLimit: false,
		},
		{
			name: "stop on merge-demoted 3rd match across two files",
			files: map[int]string{
				0: "HIT 1\n",
				1: "l1\nHIT 2\nHIT 3\nl4\nl5\n",
			},
			stopAt:    4,
			wantCount: 2,
			wantLimit: true,
		},
		{
			name: "stop on trailing context before outside 3rd match",
			files: map[int]string{
				1: "l1\nHIT 1\nHIT 2\nl4\nl5\nl6\nHIT 3\n",
			},
			stopAt:    5,
			wantCount: 2,
			wantLimit: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ClearNativeSearchCache()
			dir := t.TempDir()
			for i := range 12 {
				content := "plain\n"
				if body, ok := tc.files[i]; ok {
					content = body
				}
				writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(content))
			}

			var parEvs, seqEvs []string
			parCnt, parLim, err := nativeGrep(context.Background(), nativeGrepOpts{
				Pattern:     "HIT",
				SearchPath:  dir,
				IsDirectory: true,
				Context:     2,
				Limit:       2,
			}, func(ev nativeGrepEvent) bool {
				parEvs = append(parEvs, formatEv(ev))
				return len(parEvs) == tc.stopAt
			})
			if err != nil {
				t.Fatalf("parallel: %v", err)
			}

			seqCnt, seqLim, err := nativeGrep(context.Background(), nativeGrepOpts{
				Pattern:     "HIT",
				SearchPath:  dir,
				IsDirectory: true,
				Context:     2,
				Limit:       2,
				ReadFile:    readFile,
			}, func(ev nativeGrepEvent) bool {
				seqEvs = append(seqEvs, formatEv(ev))
				return len(seqEvs) == tc.stopAt
			})
			if err != nil {
				t.Fatalf("sequential: %v", err)
			}

			if parCnt != tc.wantCount || parLim != tc.wantLimit {
				t.Fatalf("parallel=(cnt=%d lim=%v), want (%d, %v)", parCnt, parLim, tc.wantCount, tc.wantLimit)
			}
			if parCnt != seqCnt || parLim != seqLim || !slices.Equal(parEvs, seqEvs) {
				t.Fatalf("parallel vs sequential mismatch:\npar: cnt=%d lim=%v evs=%v\nseq: cnt=%d lim=%v evs=%v",
					parCnt, parLim, parEvs, seqCnt, seqLim, seqEvs)
			}
		})
	}
}
