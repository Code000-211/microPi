// Package specsexp implements the pinned c-sexp interchange format used by
// the spec manifest and fixture pipeline (plan S1; board note "c-sexp format
// (PINNED)").
//
// Grammar:
//
//	term   := list | atom
//	list   := "(" term* ")"
//	atom   := string | keyword | bool | integer | symbol
//	string := "\"" (byte | "\\" | "\\\"")* "\""     // only escapes are \\ and \"
//	keyword := ":" ident
//	symbol  := ident                                 // "true"/"false" are bools
//	integer := "-"? ( "0" | [1-9][0-9]* )            // no leading zeros, no "+"
//	ident   := (letter | "_" | "-") (letter | digit | "_" | "-")*
//	          // ASCII letter/digit only. '-' is allowed inside an ident
//	          // (the pinned example fixture uses "restart-under-cap") but a
//	          // leading '-' still classifies the atom as an integer.
//
// Whitespace between tokens is insignificant. ";" line comments are tolerated
// on input and omitted by the writer. "letter" and "digit" mean ASCII
// [A-Za-z] and [0-9]; any other byte where a term starts is a parse error.
//
// Parse accepts exactly one top-level term (trailing whitespace/comments are
// allowed; trailing tokens are an error).
//
// The canonical writer emits one term per line with 2-space indentation,
// strings always quoted (escaping only \\ and \"), integers normalized, and
// symbols/keywords unquoted, making serialization deterministic and hashable.
package specsexp

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Term is a c-sexp term. The concrete Go types forming the sum are:
//
//	List    []Term — "(" term* ")"
//	Symbol  string — identifier (excluding true/false)
//	Keyword string — ":name" field label, stored WITHOUT the leading ':'
//	Bool    bool   — the symbols true and false
//	Int     int64  — integer literal (normalized on write; -0 becomes 0)
//	String  string — quoted string, escapes \\ and \" resolved
type Term interface {
	term()
}

// List is a parenthesized sequence of terms. The empty list is an empty List.
type List []Term

// Symbol is an identifier that is not a bool.
type Symbol string

// Keyword is a field label; stored without the leading ':', written with it.
type Keyword string

// Bool is the parsed form of the symbols true and false.
type Bool bool

// Int is an integer literal; -0 is parsed and normalized to 0.
type Int int64

// String is a quoted string literal; escapes \\ and \" are resolved.
type String string

func (List) term()    {}
func (Symbol) term()  {}
func (Keyword) term() {}
func (Bool) term()    {}
func (Int) term()     {}
func (String) term()  {}

// ParseError describes a deterministic parse failure, citing the offset and
// line of the offending byte.
type ParseError struct {
	Offset int    // byte offset of the offending byte
	Line   int    // 1-based line number
	Column int    // 1-based column (bytes from line start)
	Msg    string // reason, e.g. `unexpected ')'`
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("specsexp: line %d, column %d (offset %d): %s", e.Line, e.Column, e.Offset, e.Msg)
}

// Parse parses exactly one c-sexp term from data, tolerating surrounding
// whitespace and ";" line comments. It returns a *ParseError citing the
// byte offset, line and 1-based column of the offending byte on failure.
func Parse(data []byte) (Term, error) {
	p := &parser{src: data}
	p.skipSpace()
	if p.eof() {
		return nil, p.errorAt(p.pos, "unexpected EOF: expected a term")
	}
	t, err := p.parseTerm()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if !p.eof() {
		return nil, p.errorAt(p.pos, "unexpected trailing data after top-level term")
	}
	return t, nil
}

// Write renders t in canonical form: one term per line, 2-space indentation,
// strings always quoted (escaping only \\ and \"), integers normalized, and
// symbols/keywords unquoted. The result ends with a newline. Parse(Write(t))
// always round-trips to a term DeepEqual to t.
func Write(t Term) []byte {
	var b bytes.Buffer
	writeTerm(&b, t, 0)
	return b.Bytes()
}

// writeTerm renders exactly one term (possibly multi-line for lists); every
// rendered line is indented by the given indent and terminated by \n.
func writeTerm(b *bytes.Buffer, t Term, indent int) {
	pad := strings.Repeat(" ", indent)
	switch v := t.(type) {
	case List:
		if len(v) == 0 {
			b.WriteString(pad + "()\n")
			return
		}
		b.WriteString(pad + "(\n")
		for _, el := range v {
			writeTerm(b, el, indent+2)
		}
		b.WriteString(pad + ")\n")
	case Symbol:
		b.WriteString(pad + string(v) + "\n")
	case Keyword:
		b.WriteString(pad + ":" + string(v) + "\n")
	case Bool:
		if v {
			b.WriteString(pad + "true\n")
		} else {
			b.WriteString(pad + "false\n")
		}
	case Int:
		b.WriteString(pad + strconv.FormatInt(int64(v), 10) + "\n")
	case String:
		b.WriteString(pad)
		b.WriteByte('"')
		for i := 0; i < len(v); i++ {
			if c := v[i]; c == '\\' || c == '"' {
				b.WriteByte('\\')
				b.WriteByte(c)
			} else {
				b.WriteByte(c)
			}
		}
		b.WriteString("\"\n")
	default:
		// Unreachable for terms produced by Parse; emit nothing rather than panic.
	}
}

// parser is a single-pass recursive-descent parser over the input bytes.
type parser struct {
	src []byte
	pos int
}

func (p *parser) eof() bool { return p.pos >= len(p.src) }

func (p *parser) peek() byte { return p.src[p.pos] }

func (p *parser) errorAt(offset int, msg string) *ParseError {
	// Clamp defensive offsets into range so column math is always valid.
	if offset > len(p.src) {
		offset = len(p.src)
	}
	lineStart := 0
	line := 1
	for i := 0; i < offset; i++ {
		if p.src[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	return &ParseError{Offset: offset, Line: line, Column: offset - lineStart + 1, Msg: msg}
}

// skipSpace advances past whitespace and ";" line comments.
func (p *parser) skipSpace() {
	for !p.eof() {
		switch c := p.peek(); {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v':
			p.pos++
		case c == ';':
			for !p.eof() && p.peek() != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

func (p *parser) parseTerm() (Term, error) {
	c := p.peek()
	switch {
	case c == '(':
		return p.parseList()
	case c == ')':
		return nil, p.errorAt(p.pos, "unexpected ')'")
	case c == '"':
		return p.parseString()
	case c == ':':
		return p.parseKeyword()
	case isLetter(c) || c == '_':
		return p.parseSymbol()
	case c == '-' || isDigit(c):
		return p.parseInt()
	default:
		r, _ := utf8.DecodeRune(p.src[p.pos:])
		return nil, p.errorAt(p.pos, fmt.Sprintf("unexpected character %q", r))
	}
}

func (p *parser) parseList() (Term, error) {
	p.pos++ // consume '('
	els := List{}
	for {
		p.skipSpace()
		if p.eof() {
			return nil, p.errorAt(p.pos, "unexpected EOF: unterminated list")
		}
		if p.peek() == ')' {
			p.pos++
			return els, nil
		}
		t, err := p.parseTerm()
		if err != nil {
			return nil, err
		}
		els = append(els, t)
	}
}

func (p *parser) parseString() (Term, error) {
	start := p.pos
	p.pos++ // consume '"'
	var out bytes.Buffer
	for {
		if p.eof() {
			return nil, p.errorAt(start, "unterminated string")
		}
		c := p.peek()
		switch c {
		case '"':
			p.pos++
			return String(out.String()), nil
		case '\\':
			if p.pos+1 >= len(p.src) {
				return nil, p.errorAt(p.pos, "unterminated string")
			}
			n := p.src[p.pos+1]
			if n != '\\' && n != '"' {
				return nil, p.errorAt(p.pos+1, fmt.Sprintf("invalid escape sequence %q (only \\\\ and \\\" are allowed)", string(rune(n))))
			}
			out.WriteByte(n)
			p.pos += 2
		default:
			out.WriteByte(c)
			p.pos++
		}
	}
}

func (p *parser) parseKeyword() (Term, error) {
	p.pos++ // consume ':'
	name := p.scanIdent()
	if len(name) == 0 {
		return nil, p.errorAt(p.pos, "expected identifier after ':'")
	}
	return Keyword(string(name)), nil
}

func (p *parser) parseSymbol() (Term, error) {
	name := string(p.scanIdent())
	switch name {
	case "true":
		return Bool(true), nil
	case "false":
		return Bool(false), nil
	default:
		return Symbol(name), nil
	}
}

func (p *parser) parseInt() (Term, error) {
	start := p.pos
	if p.peek() == '-' {
		p.pos++
	}
	digitsStart := p.pos
	for !p.eof() && isDigit(p.peek()) {
		p.pos++
	}
	if p.pos == digitsStart {
		return nil, p.errorAt(p.pos, "expected digits in integer")
	}
	digits := string(p.src[digitsStart:p.pos])
	if digits[0] == '0' && len(digits) > 1 {
		return nil, p.errorAt(start, "leading zero in integer")
	}
	if !p.eof() {
		if c := p.peek(); isLetter(c) || isDigit(c) || c == '_' || c == '-' {
			return nil, p.errorAt(p.pos, "invalid character after integer")
		}
	}
	v, err := strconv.ParseInt(string(p.src[start:p.pos]), 10, 64)
	if err != nil {
		return nil, p.errorAt(start, "integer out of range for int64")
	}
	return Int(v), nil
}

// scanIdent consumes an ident: (letter | "_" | "-") (letter | digit | "_" | "-")*
// and returns the consumed bytes.
func (p *parser) scanIdent() []byte {
	start := p.pos
	for !p.eof() {
		c := p.peek()
		if isLetter(c) || isDigit(c) || c == '_' || c == '-' {
			p.pos++
			continue
		}
		break
	}
	return p.src[start:p.pos]
}

func isLetter(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
