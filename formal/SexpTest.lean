/-
c-sexp round-trip + error-corpus tests: `lake exe sexp-test` (module `SexpTest`).
The corpus is mirrored by the Go parser's tests (board topics 'S1 corpus' /
'S2 corpus'); the canonical writer lives in the `Sexp` module.

Each round-trip case parses `input`, requires the canonical output to equal
`expected`, and re-parses + rewrites the canonical form (idempotence). Each
error case requires `parse` (single-term, like the Go `Parse`) to fail with
exactly `expected`.
-/
import Sexp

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
    expected := "(\n  a\n  b\n)\n" },
  -- int64 boundary accepts (Go parity, board N18)
  { name := "int64-max"
    input := "9223372036854775807"
    expected := "9223372036854775807\n" },
  { name := "int64-min"
    input := "-9223372036854775808"
    expected := "-9223372036854775808\n" }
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
    expected := "parse error at line 2, column 3: unexpected character '%'" },
  -- int64 overflow rejects (Go parity, board N18)
  { name := "int64-overflow-20-digits"
    input := "99999999999999999999"
    expected := "parse error at line 1, column 1: integer out of range for int64" },
  { name := "int64-overflow-max-plus-one"
    input := "9223372036854775808"
    expected := "parse error at line 1, column 1: integer out of range for int64" },
  { name := "int64-overflow-min-minus-one"
    input := "-9223372036854775809"
    expected := "parse error at line 1, column 1: integer out of range for int64" }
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
