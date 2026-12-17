package specsexp

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Corpus pinned for cross-implementation matching (board topic 'S1 corpus').
// The Lean parser (formal/Sexp.lean) must parse these to the same terms and
// emit the same canonical bytes.
const (
	corpusFixture = "(claim restart-under-cap\n  (initial  (State :phase Active :restartCount 2 :maxRestarts 3))\n  (event    (WatchdogTick :stalled true))\n  (expected (State :phase Active :restartCount 3 :maxRestarts 3)))"

	corpusFixtureCanonical = `(
  claim
  restart-under-cap
  (
    initial
    (
      State
      :phase
      Active
      :restartCount
      2
      :maxRestarts
      3
    )
  )
  (
    event
    (
      WatchdogTick
      :stalled
      true
    )
  )
  (
    expected
    (
      State
      :phase
      Active
      :restartCount
      3
      :maxRestarts
      3
    )
  )
)
`

	corpusAtoms = `(s :k true false -42 0 7 "hi" "a\"b\\c" () _x f1)`

	corpusAtomsCanonical = `(
  s
  :k
  true
  false
  -42
  0
  7
  "hi"
  "a\"b\\c"
  ()
  _x
  f1
)
`

	corpusComments = `; leading comment
( a ; trailing comment
  ; full-line comment
  b ; another
) ; after list`
)

func TestParseClassifiesAtoms(t *testing.T) {
	cases := []struct {
		in   string
		want Term
	}{
		{`sym`, Symbol("sym")},
		{`_x`, Symbol("_x")},
		{`f1`, Symbol("f1")},
		{`TRUE`, Symbol("TRUE")},
		{`true`, Bool(true)},
		{`false`, Bool(false)},
		{`:phase`, Keyword("phase")},
		{`:a_b1`, Keyword("a_b1")},
		{`0`, Int(0)},
		{`7`, Int(7)},
		{`-42`, Int(-42)},
		{`-0`, Int(0)}, // normalized on write
		{`restart-under-cap`, Symbol("restart-under-cap")}, // '-' allowed inside ident
		{`"hi"`, String("hi")},
		{`""`, String("")},
		{`"a\"b\\c"`, String(`a"b\c`)},
		{`"héllo"`, String("héllo")},
		{`()`, List{}},
		{`(a)`, List{Symbol("a")}},
	}
	for _, c := range cases {
		got, err := Parse([]byte(c.in))
		if err != nil {
			t.Errorf("Parse(%q) unexpected error: %v", c.in, err)
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(%q) = %#v, want %#v", c.in, got, c.want)
		}
	}
}

func TestParseNestedAndWhitespace(t *testing.T) {
	want := List{
		Symbol("outer"),
		List{
			List{Symbol("deep")},
			Keyword("k"),
			Int(-1),
		},
	}
	got, err := Parse([]byte("( outer ( ( deep ) :k -1 ) )"))
	if err != nil {
		t.Fatalf("Parse nested: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse nested = %#v, want %#v", got, want)
	}
}

func TestParseCommentsTolerated(t *testing.T) {
	got, err := Parse([]byte(corpusComments))
	if err != nil {
		t.Fatalf("Parse with comments: %v", err)
	}
	want := List{Symbol("a"), Symbol("b")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse with comments = %#v, want %#v", got, want)
	}
}

func TestRoundTrip(t *testing.T) {
	inputs := []string{
		corpusFixture,
		corpusAtoms,
		corpusComments,
		`()`,
		`"just a string"`,
		`(a (b (c (d e))))`,
	}
	for _, in := range inputs {
		first, err := Parse([]byte(in))
		if err != nil {
			t.Errorf("Parse(%q): %v", in, err)
			continue
		}
		canonical := Write(first)
		second, err := Parse(canonical)
		if err != nil {
			t.Errorf("Parse(Write(%q)) failed: %v\ncanonical:\n%s", in, err, canonical)
			continue
		}
		if !reflect.DeepEqual(first, second) {
			t.Errorf("round-trip mismatch for %q:\nfirst:  %#v\nsecond: %#v", in, first, second)
		}
		// Byte-stable canonical form: rewriting the reparsed term is identical.
		if again := Write(second); !bytes.Equal(canonical, again) {
			t.Errorf("canonical form not byte-stable for %q:\nfirst:\n%s\nagain:\n%s", in, canonical, again)
		}
	}
}

func TestCanonicalGolden(t *testing.T) {
	t.Run("fixture", func(t *testing.T) {
		got, err := Parse([]byte(corpusFixture))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if want := corpusFixtureCanonical; string(Write(got)) != want {
			t.Errorf("canonical =\n%s\nwant:\n%s", Write(got), want)
		}
	})
	t.Run("atoms", func(t *testing.T) {
		got, err := Parse([]byte(corpusAtoms))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if want := corpusAtomsCanonical; string(Write(got)) != want {
			t.Errorf("canonical =\n%s\nwant:\n%s", Write(got), want)
		}
	})
	t.Run("integer normalization", func(t *testing.T) {
		got, err := Parse([]byte(`-0`))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if want := "0\n"; string(Write(got)) != want {
			t.Errorf("Write(-0) = %q, want %q", Write(got), want)
		}
	})
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		msg    string // substring of the error message
		line   int    // expected line (0 = don't check)
		offset int    // expected offset (0 = don't check)
	}{
		{name: "bad first char", in: `+5`, msg: `unexpected character '+'`, offset: 0},
		{name: "bad first char slash", in: `(a /b)`, msg: `unexpected character '/'`, offset: 3},
		{name: "stray close paren top", in: `)`, msg: `unexpected ')'`, offset: 0},
		{name: "close paren after complete term", in: `(a b))`, msg: `unexpected trailing data after top-level term`, offset: 5},
		{name: "leading zeros", in: `007`, msg: `leading zero in integer`, offset: 0},
		{name: "leading zeros negative", in: `-007`, msg: `leading zero in integer`, offset: 0},
		{name: "plus sign", in: `+`, msg: `unexpected character '+'`},
		{name: "lone minus", in: `(- )`, msg: `expected digits in integer`, offset: 2},
		{name: "digits then letters", in: `12ab`, msg: `invalid character after integer`, offset: 2},
		// Digits-then-hyphen must be an error, not two adjacent integers:
		// keeps parity with the Lean parser (formal/Sexp.lean), which rejects it.
		{name: "digits then hyphen in list", in: `(1-2)`, msg: `invalid character after integer`, offset: 2},
		{name: "digits then hyphen in list 5-3", in: `(5-3)`, msg: `invalid character after integer`, offset: 2},
		{name: "digits then hyphen top level", in: `2-3`, msg: `invalid character after integer`, offset: 1},
		{name: "digits then hyphen from zero", in: `0-1`, msg: `invalid character after integer`, offset: 1},
		{name: "unterminated string", in: `"abc`, msg: `unterminated string`, offset: 0, line: 1},
		{name: "unterminated string on line 2", in: "(a\n\"abc)\n", msg: `unterminated string`, line: 2},
		{name: "unterminated list", in: `(a b`, msg: `unexpected EOF: unterminated list`, offset: 4},
		{name: "empty input", in: ``, msg: `unexpected EOF: expected a term`},
		{name: "bare colon", in: `:`, msg: `expected identifier after ':'`},
		{name: "invalid escape", in: `"a\nb"`, msg: `invalid escape sequence`, offset: 3},
		{name: "trailing garbage", in: `a b`, msg: `unexpected trailing data after top-level term`, offset: 2},
		{name: "int64 overflow", in: `99999999999999999999`, msg: `integer out of range for int64`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.in))
			if err == nil {
				t.Fatalf("Parse(%q) succeeded, want error %q", c.in, c.msg)
			}
			if !strings.Contains(err.Error(), c.msg) {
				t.Errorf("Parse(%q) error = %q, want it to contain %q", c.in, err.Error(), c.msg)
			}
			var perr *ParseError
			if !errors.As(err, &perr) {
				t.Fatalf("error %v is not *ParseError", err)
			}
			if c.offset != 0 && perr.Offset != c.offset {
				t.Errorf("offset = %d, want %d", perr.Offset, c.offset)
			}
			if c.line != 0 && perr.Line != c.line {
				t.Errorf("line = %d, want %d", perr.Line, c.line)
			}
		})
	}
}

func TestParseErrorMessageCitesLineAndColumn(t *testing.T) {
	// A stray ')' at top level on line 3.
	_, err := Parse([]byte("\n\n)\n"))
	var perr *ParseError
	if !errors.As(err, &perr) {
		t.Fatalf("error %v is not *ParseError", err)
	}
	if perr.Line != 3 || perr.Column != 1 || perr.Offset != 2 {
		t.Errorf("got line=%d col=%d offset=%d, want 3/1/2", perr.Line, perr.Column, perr.Offset)
	}
	want := `specsexp: line 3, column 1 (offset 2): unexpected ')'`
	if err.Error() != want {
		t.Errorf("error message = %q, want %q", err.Error(), want)
	}
}
