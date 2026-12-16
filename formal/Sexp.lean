/-
c-sexp: the canonical s-expression format shared by the Lean model and the
Go implementation (`internal/specsexp`). The format is PINNED on the team
board (see plan.md, "c-sexp format"); this module is the Lean side.

Grammar (whitespace between tokens is insignificant):

  term    := list | atom
  list    := "(" term* ")"
  atom    := string | keyword | symbol | bool | integer
  string  := '"' char* '"'            escapes: only `\\` and `\"`; raw UTF-8 inside
  keyword := ":" ident
  symbol  := ident                    (`true`/`false` parse as bools instead)
  bool    := "true" | "false"
  integer := "-"? [0-9]+              no leading zeros, no `+`; `-0` is `0`
  ident   := (a-zA-Z | "_" | "-") (a-zA-Z | 0-9 | "_" | "-")*   (ASCII only)

(`-` inside idents is the board-N4 resolution of the pinned example's
hyphenated claim names; a LEADING `-` still classifies the atom as integer,
so `-42` is an integer and `-abc` is an error.)

`(` and `)` are always token boundaries. After an integer token, an ident
character may not directly follow (`12ab` is a `digits-then-letters` error);
otherwise atoms end at the first character that cannot continue them
(maximal munch, so whitespace is never required).
`;` starts a line comment (input only; the writer never emits comments).

Parse errors are deterministic:
`parse error at line L, column C: <msg>` (L, C 1-based; C counts characters).

Canonical writer layout (one term per line, 2-space indent per nesting level,
trailing newline; every child of a list is on its own line):

```
(
  claim
  id
  (
    initial
    :phase
    Active
  )
  ()
)
```

i.e. a list at depth n renders as: `indent(n) ++ "("`, then each child
recursively at depth n+1, then `indent(n) ++ ")"`.

The empty list is the single line `()`. Atoms render per the table:
strings always quoted (escaping only `\` and `"`), keywords/symbols unquoted,
integers in canonical decimal form (so `-0` round-trips to `0`).

`lake exe sexp-test` runs the round-trip/error corpus at the bottom of this
file; the corpus is mirrored by the Go parser's tests (board topics
'S1 corpus' / 'S2 corpus').
-/

namespace Sexp

/-- A parsed c-sexp term. Atoms are classified by first character per the
pinned format table. -/
inductive Sexp where
  /-- String literal; the `\\` and `\"` escapes are resolved at parse time. -/
  | str (s : String)
  /-- Keyword (`:` + ident), e.g. `:phase`. -/
  | kw (name : String)
  /-- Symbol (ident); never `true`/`false` (those parse as `.bool`). -/
  | sym (name : String)
  /-- Boolean: `true` / `false`. -/
  | bool (b : Bool)
  /-- Integer: `-?[0-9]+` without leading zeros; `-0` normalizes to `0`. -/
  | int (n : Int)
  /-- List of terms. -/
  | list (items : Array Sexp)
  deriving Repr

private structure Pos where
  line : Nat
  col : Nat

private def errAt (p : Pos) (msg : String) : String :=
  s!"parse error at line {p.line}, column {p.col}: {msg}"

private def isAsciiLetter (c : Char) : Bool :=
  (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')

private def isIdentStart (c : Char) : Bool := isAsciiLetter c || c == '_'

private def isIdentChar (c : Char) : Bool :=
  isIdentStart c || c == '-' || (c >= '0' && c <= '9')

private def isDigit (c : Char) : Bool := c >= '0' && c <= '9'

/-- ASCII whitespace only, matching the Go parser's skipSpace (board N12
minor 2): `Char.isWhitespace` is Unicode-aware and would accept exotic
unicode spaces the Go parser rejects. -/
private def isAsciiSpace (c : Char) : Bool :=
  c == ' ' || (c >= '\t' && c <= '\r')

private def bumpPos (p : Pos) (c : Char) : Pos :=
  if c = '\n' then { line := p.line + 1, col := 1 } else { p with col := p.col + 1 }

/-- Skip whitespace and `;` line comments (a comment ends at, but does not
consume, the following newline). -/
private partial def skipSpace (cs : List Char) (p : Pos) : List Char × Pos :=
  go cs p
where
  go (rest : List Char) (q : Pos) : List Char × Pos :=
    match rest with
    | [] => ([], q)
    | ';' :: tail => go (List.dropWhile (· != '\n') tail) q
    | c :: tail => if isAsciiSpace c then go tail (bumpPos q c) else (rest, q)

/-- Parse a string literal's content (the opening quote is already consumed).
`openPos` is the opening quote's position (used for error reporting);
`startQ` is the position just after the opening quote. -/
private def parseString (cs : List Char) (openPos startQ : Pos) :
    Except String (Sexp × List Char × Pos) :=
  go cs openPos startQ []
where
  go (rest : List Char) (openPos q : Pos) (acc : List Char) :
      Except String (Sexp × List Char × Pos) :=
    match rest with
    | [] => .error (errAt openPos "unterminated string")
    | '"' :: tail => .ok (.str (String.ofList acc.reverse), tail, bumpPos q '"')
    | '\\' :: esc :: tail =>
        match esc with
        | '\\' => go tail openPos (bumpPos (bumpPos q '\\') '\\') ('\\' :: acc)
        | '"' => go tail openPos (bumpPos (bumpPos q '\\') '"') ('"' :: acc)
        | e => .error (errAt q (s!"invalid escape sequence '\\{e}'"))
    | ['\\'] => .error (errAt openPos "unterminated string")
    | c :: tail => go tail openPos (bumpPos q c) (c :: acc)

/-- Parse an integer token: `-?[0-9]+`, no leading zeros. -/
private def parseInteger (cs : List Char) (p : Pos) :
    Except String (Sexp × List Char × Pos) :=
  let neg := cs.head! == '-'
  let body := if neg then cs.tail! else cs
  let digits := body.takeWhile isDigit
  if digits.isEmpty then
    .error (errAt p "invalid integer literal")
  else if digits.length > 1 && digits.head! == '0' then
    .error (errAt p "leading zero in integer")
  else
    let consumed := digits.length + (if neg then 1 else 0)
    let after := cs.drop consumed
    -- `12ab`: an ident character directly after the digits is an error, not a
    -- second token (board N4).
    match after.head? with
    | some c =>
        if isIdentChar c then
          .error (errAt { p with col := p.col + consumed } "digits-then-letters")
        else .ok (.int (intVal neg digits), after, { p with col := p.col + consumed })
    | none => .ok (.int (intVal neg digits), after, { p with col := p.col + consumed })
where
  intVal (neg : Bool) (digits : List Char) : Int :=
    let mag := digits.foldl (fun acc d => acc * 10 + (d.toNat - '0'.toNat)) 0
    if neg then -Int.ofNat mag else Int.ofNat mag

/-- Parse an atom. The caller guarantees `cs` is non-empty and starts with a
valid atom-start character (`"`, `:`, letter, `_`, `-`, or digit). -/
private def parseAtom (cs : List Char) (p : Pos) :
    Except String (Sexp × List Char × Pos) :=
  match cs with
  | '"' :: rest => parseString rest p (bumpPos p '"')
  | ':' :: rest =>
      let name := rest.takeWhile isIdentChar
      if name.isEmpty then
        .error (errAt p "expected identifier after ':'")
      else
        .ok (.kw (String.ofList name), rest.drop name.length,
          { p with col := p.col + name.length + 1 })
  | c :: _ =>
      if isDigit c || c == '-' then
        parseInteger cs p
      else
        -- caller guarantees `c` is an ident start
        let name := cs.takeWhile isIdentChar
        let term :=
          if name == ['t', 'r', 'u', 'e'] then .bool true
          else if name == ['f', 'a', 'l', 's', 'e'] then .bool false
          else .sym (String.ofList name)
        .ok (term, cs.drop name.length, { p with col := p.col + name.length })
  | [] => .error (errAt p "unexpected end of input")

mutual

private partial def parseListGo (rest : List Char) (q openPos : Pos) (acc : Array Sexp) :
    Except String (Sexp × List Char × Pos) := do
  let (rest1, q1) := skipSpace rest q
  match rest1 with
  | [] => .error (errAt openPos "unterminated list")
  | ')' :: tail => .ok (.list acc, tail, bumpPos q1 ')')
  | _ => do
      let (t, rest2, q2) ← parseTerm rest1 q1
      parseListGo rest2 q2 openPos (acc.push t)

/-- Parse a list; `cs` starts after the opening `(`, `curPos` is the position
just after `(`, `openPos` is the `(` position (for error reporting). -/
private partial def parseList (cs : List Char) (curPos openPos : Pos) :
    Except String (Sexp × List Char × Pos) :=
  parseListGo cs curPos openPos #[]

private partial def parseTerm (cs : List Char) (p : Pos) :
    Except String (Sexp × List Char × Pos) :=
  match cs with
  | [] => .error (errAt p "unexpected end of input")
  | '(' :: rest => parseList rest (bumpPos p '(') p
  | c :: _ =>
      if c == ')' then .error (errAt p "unexpected ')'")
      else if isIdentStart c || isDigit c || c == '-' || c == ':' || c == '"' then
        parseAtom cs p
      else .error (errAt p (s!"unexpected character '{c}'"))

end

private partial def parseAllGo (rest : List Char) (q : Pos) (acc : Array Sexp) :
    Except String (Array Sexp) := do
  let (rest1, q1) := skipSpace rest q
  match rest1 with
  | [] => .ok acc
  | _ => do
      let (t, rest2, q2) ← parseTerm rest1 q1
      parseAllGo rest2 q2 (acc.push t)

/-- Parse zero or more top-level c-sexp terms (whitespace and `;` comments
allowed anywhere). This is the manifest-level entry point. -/
def parseAll (input : String) : Except String (Array Sexp) :=
  parseAllGo input.toList { line := 1, col := 1 } #[]

/-- Parse exactly one top-level c-sexp term; trailing non-comment input is an
error. -/
def parse (input : String) : Except String Sexp := do
  let ts ← parseAll input
  match ts with
  | #[t] => .ok t
  | _ => .error s!"parse error: expected exactly one top-level term, got {ts.size}"

private def indent (n : Nat) : String := String.ofList (List.replicate (2 * n) ' ')

/-- Escape a string's characters for canonical output: only `\` and `"`.
Structural recursion (no reverse-builder, so escape pairs keep their order). -/
private def escapeChars (cs : List Char) : List Char :=
  match cs with
  | [] => []
  | '\\' :: tail => '\\' :: '\\' :: escapeChars tail
  | '"' :: tail => '\\' :: '"' :: escapeChars tail
  | c :: tail => c :: escapeChars tail

/-- Quote a string for canonical output: escape only `\` and `"`. -/
private def quoteString (s : String) : String :=
  "\"" ++ String.ofList (escapeChars s.toList) ++ "\""

private def renderAtom (t : Sexp) : String :=
  match t with
  | .str s => quoteString s
  | .kw name => ":" ++ name
  | .sym name => name
  | .bool b => if b then "true" else "false"
  | .int n => toString n
  | .list _ => ""

/-- Canonical lines for one term at nesting depth `n` (no trailing newline). -/
private def writeTermLines (t : Sexp) (n : Nat) : Array String :=
  match t with
  | .list items =>
      if items.isEmpty then #[indent n ++ "()"]
      else
        #[indent n ++ "("] ++ items.flatMap (writeTermLines · (n + 1)) ++
          #[indent n ++ ")"]
  | _ => #[indent n ++ renderAtom t]

/-- Canonical serialization of several top-level terms: one term per line,
2-space indent per nesting level, trailing newline. Deterministic; suitable
for hashing. -/
def writeAll (ts : Array Sexp) : String :=
  let lines := ts.flatMap (fun t => writeTermLines t 0)
  if lines.isEmpty then "" else String.intercalate "\n" lines.toList ++ "\n"

/-- Canonical serialization of a single term (see `writeAll`). -/
def write (t : Sexp) : String := writeAll #[t]

end Sexp

/-! ### Test corpus (`lake exe sexp-test`)

Each round-trip case parses `input`, requires the canonical output to equal
`expected`, and re-parses + rewrites the canonical form (idempotence). Each
error case requires `parse` (single-term, like the Go `Parse`) to fail with
exactly `expected`. -/

structure Case where
  name : String
  input : String
  expected : String

def roundtripCases : Array Case := #[
  { name := "string-escapes"
    input := "\"hello \\\"world\\\"\\\\done\""
    expected := "\"hello \\\"world\\\"\\\\done\"\n" },
  { name := "keyword"
    input := ":phase"
    expected := ":phase\n" },
  { name := "symbol"
    input := "Active"
    expected := "Active\n" },
  { name := "underscore-symbol"
    input := "_foo_bar9"
    expected := "_foo_bar9\n" },
  { name := "bool-true"
    input := "true"
    expected := "true\n" },
  { name := "bool-false"
    input := "false"
    expected := "false\n" },
  { name := "negative-int"
    input := "-42"
    expected := "-42\n" },
  { name := "zero-normalized"
    input := "-0"
    expected := "0\n" },
  { name := "empty-list"
    input := "()"
    expected := "()\n" },
  { name := "nested-list"
    input := "(claim id (initial (State :phase Active :restartCount 2)) :ok true)"
    expected := "(\n  claim\n  id\n  (\n    initial\n    (\n      State\n      :phase\n      Active\n      :restartCount\n      2\n    )\n  )\n  :ok\n  true\n)\n" },
  { name := "comments"
    input := "; leading\n(a ; inline\nb) ; trail"
    expected := "(\n  a\n  b\n)\n" },
  { name := "whitespace"
    input := "  ( a\t:b\nc )  "
    expected := "(\n  a\n  :b\n  c\n)\n" },
  { name := "multi-top-level"
    input := ":a 1 \"two\""
    expected := ":a\n1\n\"two\"\n" },
  { name := "empty-string"
    input := "\"\""
    expected := "\"\"\n" },
  { name := "string-special-chars"
    input := "\":not-a-keyword (x)\""
    expected := "\":not-a-keyword (x)\"\n" },
  { name := "plan-fixture"
    input := "(claim restart-under-cap\n  (initial  (State :phase Active :restartCount 2 :maxRestarts 3))\n  (event    (WatchdogTick :stalled true))\n  (expected (State :phase Active :restartCount 3 :maxRestarts 3)))"
    expected := "(\n  claim\n  restart-under-cap\n  (\n    initial\n    (\n      State\n      :phase\n      Active\n      :restartCount\n      2\n      :maxRestarts\n      3\n    )\n  )\n  (\n    event\n    (\n      WatchdogTick\n      :stalled\n      true\n    )\n  )\n  (\n    expected\n    (\n      State\n      :phase\n      Active\n      :restartCount\n      3\n      :maxRestarts\n      3\n    )\n  )\n)\n" },
  { name := "atoms-list"
    input := "(s :k true false -42 0 7 \"hi\" \"a\\\"b\\\\c\" () _x f1)"
    expected := "(\n  s\n  :k\n  true\n  false\n  -42\n  0\n  7\n  \"hi\"\n  \"a\\\"b\\\\c\"\n  ()\n  _x\n  f1\n)\n" },
  { name := "comments-full"
    input := "; leading comment\n( a ; trailing comment\n  ; full-line comment\n  b ; another\n) ; after list"
    expected := "(\n  a\n  b\n)\n" }
]

def errorCases : Array Case := #[
  { name := "bad-first-char"
    input := "+5"
    expected := "parse error at line 1, column 1: unexpected character '+'" },
  { name := "plus-sign-nested"
    input := "(a +1)"
    expected := "parse error at line 1, column 4: unexpected character '+'" },
  { name := "leading-zero"
    input := "007"
    expected := "parse error at line 1, column 1: leading zero in integer" },
  { name := "leading-zero-negative"
    input := "-01"
    expected := "parse error at line 1, column 1: leading zero in integer" },
  { name := "minus-no-digit"
    input := "-x"
    expected := "parse error at line 1, column 1: invalid integer literal" },
  { name := "minus-alone"
    input := "-"
    expected := "parse error at line 1, column 1: invalid integer literal" },
  { name := "digits-then-letters"
    input := "12ab"
    expected := "parse error at line 1, column 3: digits-then-letters" },
  { name := "digits-then-hyphen"
    input := "(1-2)"
    expected := "parse error at line 1, column 3: digits-then-letters" },
  { name := "digits-then-hyphen2"
    input := "(5-3)"
    expected := "parse error at line 1, column 3: digits-then-letters" },
  { name := "trailing-garbage"
    input := "a b"
    expected := "parse error: expected exactly one top-level term, got 2" },
  { name := "empty-input"
    input := ""
    expected := "parse error: expected exactly one top-level term, got 0" },
  { name := "unterminated-string"
    input := "\"abc"
    expected := "parse error at line 1, column 1: unterminated string" },
  { name := "dangling-backslash"
    input := "\"abc\\"
    expected := "parse error at line 1, column 1: unterminated string" },
  { name := "bad-escape"
    input := "\"a\\nb\""
    expected := "parse error at line 1, column 3: invalid escape sequence '\\n'" },
  { name := "unterminated-list"
    input := "(a b"
    expected := "parse error at line 1, column 1: unterminated list" },
  { name := "stray-close"
    input := "a)"
    expected := "parse error at line 1, column 2: unexpected ')'" },
  { name := "empty-keyword"
    input := "(: )"
    expected := "parse error at line 1, column 2: expected identifier after ':'" },
  { name := "bad-char-line2"
    input := "(a\n  %x)"
    expected := "parse error at line 2, column 3: unexpected character '%'" }
]

private def showLines (s : String) : String := s.replace "\n" "\\n"

private def checkRoundtrip (c : Case) : Array String :=
  match Sexp.parseAll c.input with
  | .error e => #[s!"{c.name}: parseAll failed: {e}"]
  | .ok ts =>
      let out := Sexp.writeAll ts
      if out != c.expected then
        #[s!"{c.name}: canonical output mismatch\n  got:      {showLines out}\n  expected: {showLines c.expected}"]
      else
        match Sexp.parseAll out with
        | .error e => #[s!"{c.name}: reparse of canonical form failed: {e}"]
        | .ok ts2 =>
            if Sexp.writeAll ts2 != out then #["{c.name}: canonical form not idempotent"]
            else #[]

private def checkError (c : Case) : Array String :=
  match Sexp.parse c.input with
  | .ok _ => #[s!"{c.name}: expected a parse error, but parsing succeeded"]
  | .error e =>
      if e == c.expected then #[]
      else #[s!"{c.name}: error mismatch\n  got:      {e}\n  expected: {c.expected}"]

def main : IO Unit := do
  let failures :=
    (roundtripCases.foldl (fun acc c => acc ++ checkRoundtrip c) #[]) ++
      (errorCases.foldl (fun acc c => acc ++ checkError c) #[])
  let total := roundtripCases.size + errorCases.size
  if failures.isEmpty then
    IO.println s!"sexp-test: PASS ({total} cases)"
  else
    for f in failures do
      IO.println f
    IO.println s!"sexp-test: FAIL ({failures.size}/{total} cases failed)"
    throw (IO.userError "sexp-test failed")
