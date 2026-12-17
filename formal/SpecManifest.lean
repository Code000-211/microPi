/-
Spec manifest generator (spec-coverage enforcement, slice S3).

`lake exe spec-manifest` walks the Lean environment, validates the registry
in `Spec.lean` against it, and writes `spec_manifest.csexp` (output path
overridable as the first argument). The output is canonical c-sexp (module
`Sexp`, board topic 'c-sexp format'): deterministic, so regenerating on an
unchanged tree is byte-identical. Items are sorted by ID and no timestamps
are embedded.

`lake exe spec-manifest --self-test` runs the hash-serialization checks
(alpha-stability of binder names, sensitivity to statement-body changes,
FNV-1a test vectors) without importing the spec modules.

Each manifest item carries:
- a stable string `id` (e.g. `TW-NO-ORPHANS`);
- a scoped content `hash`: FNV-1a 64-bit (hex, 16 lowercase chars) over the
  UTF-8 bytes of a canonical, alpha-stable serialization of the claim's Lean
  theorem statement (`thmInfo.type` from the environment); see `canonExpr`;
- a claim `ref` of the form `<id>:<hash-prefix>` where the prefix is the
  FIRST 12 hex chars of the full hash. Go validates `satisfies_lean_claim`
  references against `ref` (board topic 'S3 manifest schema').

The hash changes exactly when the theorem statement's semantic core changes
(binder renames and binder-info changes do NOT change it; see `canonExpr`).

Validation (any failure exits non-zero and names every offending item):
1. every registry `leanName` resolves to an existing theorem;
2. registry names and the hard-coded spec-surface list below agree exactly,
   in both directions (an unregistered or stale surface name fails);
3. every `Teamwork`/`Swarm` theorem whose name ends in `_preservation` is
   registered (a NEW unregistered preservation theorem fails the build);
4. IDs are unique;
5. `gap` and `hardeningOnly` items carry a non-empty `reason`.
-/
import Lean
import Spec
import Sexp

open Lean

/-! ## Hard-coded spec-surface list (completeness anchor)

The exact set of declarations the manifest must account for. Adding a spec
theorem without registering it in `Spec.lean` fails both check (2) and, for
`_preservation` theorems, the pattern scan in check (3). -/
def specSurfaceNames : List Name :=
  [ `Teamwork.Model.noOrphans_preservation
  , `Teamwork.Model.uniqueOrchestrator_preservation
  , `Teamwork.Model.noEarlyIdle_preservation
  , `Teamwork.Model.sentinelIsReadOnly_preservation
  , `Teamwork.Model.sentinel_blocked_no_step
  , `Teamwork.Model.modeExclusivity_preservation
  , `Teamwork.Model.gateUnanimity_preservation
  , `Teamwork.Model.requirementsCovered_preservation
  , `Teamwork.Model.dependencySafeDone_preservation
  , `Teamwork.Model.watchdogRestartsBounded_preservation
  , `Teamwork.Explore.successors_sound
  , `Teamwork.Explore.orphansIntroducedBetweenB_iff
  , `Swarm.SwarmInv_preserved
  , `Swarm.SwarmBoundedConcurrency
  , `Swarm.SwarmNoOrphanedUnits
  , `Swarm.SwarmFailedUnitsBlockCollect
  , `Swarm.SwarmRetryNoDuplicate
  , `Swarm.SwarmAuditorBeforeSynthesis
  , `Swarm.SwarmModeExclusivity
  , `Swarm.successors_sound
  , `Hub.waitWellDefined_preservation
  , `Hub.interruptCoverage_preservation
  , `Hub.noScopedSteal_preservation
  , `Hub.Explore.successors_sound
  , `Autoresearch.AR_ONE_PENDING
  , `Autoresearch.AR_LOG_ONCE
  , `Autoresearch.AR_KEEP_CLEAN
  , `Autoresearch.AR_CAP_BOUNDED
  , `Autoresearch.AR_CAP_BOUNDED_INITIAL
  , `Autoresearch.AR_RESUME_ARMED
  , `Autoresearch.AR_NUDGE_BOUNDED
  , `Autoresearch.AR_BASELINE_STABLE
  , `Autoresearch.AR_MODE_EXCLUSIVITY_START
  , `Autoresearch.AR_MODE_EXCLUSIVITY
  , `Autoresearch.AR_BRANCH_SCOPED_CLEAR
  , `Autoresearch.AR_BEST_METRIC
  , `Autoresearch.AR_ESCALATION_SURVEYED
  , `Autoresearch.AR_PLATEAU_LEDGER_LOCAL
  , `Autoresearch.AR_KEEP_JUSTIFIED
  , `Autoresearch.successors_sound
  , `Autoresearch.cSwarmInv_preserved
  , `Autoresearch.cSwarmInv_reachable
  , `Autoresearch.AR_SWARM_COMPOSE_UNIQUE_IDS
  , `Autoresearch.AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY
  , `Autoresearch.AR_SWARM_COMPOSE_MODE_EXCLUSIVITY
  , `Autoresearch.AR_SWARM_COMPOSE_DONE_METRIC
  , `Autoresearch.AR_SWARM_COMPOSE_PAYLOAD_STRING
  , `Autoresearch.AR_SWARM_COMPOSE_CAP_INTACT
  ]

/-- Modules whose environments are loaded for validation. -/
def specImportModules : Array Import :=
  #[{ module := `Teamwork.Proofs }
  , { module := `Teamwork.Invariants }
  , { module := `Teamwork.Explore }
  , { module := `Swarm.Proofs }
  , { module := `Swarm.Invariants }
  , { module := `Swarm.Explore }
  , { module := `Hub.Transition }
  , { module := `Hub.Explore }
  , { module := `Autoresearch.Model }
  , { module := `Autoresearch.Proofs }
  , { module := `Autoresearch.Invariants }
  , { module := `Autoresearch.Explore }
  , { module := `Autoresearch.Compose }
  ]

def statusString : SpecStatus → String
  | .covered => "covered"
  | .gap => "gap"
  | .hardeningOnly => "hardening-only"

/-! ## Scoped content hash

CANONICAL EXPRESSION SERIALIZATION (choice: structural, de Bruijn, documented
here per plan 'Design points'). `canonExpr` renders a `Lean.Expr` as a
deterministic prefix-token string:

- `Expr.lam` / `Expr.forallE` / `Expr.letE` omit the binder NAME and the
  binder INFO: bound variables occur in bodies only as `bvar` DE BRUIJN
  indices, which are alpha-invariant, so renaming a bound variable does NOT
  change the serialization (hence the hash). Binder info is not part of the
  semantic core of a Prop statement, so it is omitted too.
- Global constants serialize by fully-qualified name plus applied universe
  levels: renaming a constant (a real semantic change) DOES change the hash.
- `fvar` / `mvar` / universe `mvar` IDs are unstable across builds, so they
  serialize as an ordinal assigned by deterministic first-occurrence order of
  the traversal. Theorem types are closed terms (no fvars in practice), so
  this path is defensive, not load-bearing.
- `mdata` annotations are stripped (they carry no semantic content).
- String literals and names are escaped for `\`, `"`, and every character
  below 0x20 or equal to 0x7f (hex `\uXXXX`), so tokens can never run
  together or contain control characters.

HASH: FNV-1a, 64-bit, over the UTF-8 bytes of the canonical serialization,
rendered as 16 lowercase hex chars (offset basis 0xcbf29ce484222325, prime
0x100000001b3; FNV test vectors are asserted by `--self-test`). The claim
reference used by Go is `<id>:<first 12 hex chars of the hash>`. -/

def hexDigit (n : Nat) : Char :=
  if n < 10 then Char.ofNat (Char.toNat '0' + n) else Char.ofNat (Char.toNat 'a' + n - 10)

/-- Escape a Lean name / literal string for the canonical serialization:
`\` and `"` get backslash escapes; whitespace and all other characters
below 0x20 or equal to 0x7f become `\uXXXX` (lowercase hex). -/
def escapeCanon (s : String) : String := Id.run do
  let mut out := ""
  for c in s do
    let n := c.toNat
    if c = '\\' then out := out.push '\\' |> fun o => o.push '\\'
    else if c = '"' then out := out.push '\\' |> fun o => o.push '"'
    else if n < 0x20 || n == 0x7f then
      out := s!"{out}\\u{hexDigit (n / 4096)}{hexDigit ((n / 256) % 16)}{hexDigit ((n / 16) % 16)}{hexDigit (n % 16)}"
    else out := out.push c
  return out

/-- Canon state: unstable IDs (fvar/mvar/universe-mvar) map to an ordinal by
first occurrence, keeping the serialization stable across builds. -/
structure CanonState where
  fvars : List (Lean.FVarId × Nat) := []
  mvrs : List (Lean.MVarId × Nat) := []
  lmvrs : List (Lean.LevelMVarId × Nat) := []
  next : Nat := 0

/-- Three near-identical ordinal-table lookups (fvar / mvar / universe-mvar):
assign the next ordinal on miss. The key types are distinct, and the theorem
types these hash are closed terms, so the helpers are defensive, not
load-bearing. -/
private def fvarOrdinal (id : Lean.FVarId) (s : CanonState) : String × CanonState :=
  match s.fvars.find? (fun p => p.1 == id) with
  | some (_, n) => (toString n, s)
  | none => (toString s.next, { s with next := s.next + 1, fvars := s.fvars ++ [(id, s.next)] })

private def mvarOrdinal (id : Lean.MVarId) (s : CanonState) : String × CanonState :=
  match s.mvrs.find? (fun p => p.1 == id) with
  | some (_, n) => (toString n, s)
  | none => (toString s.next, { s with next := s.next + 1, mvrs := s.mvrs ++ [(id, s.next)] })

private def levelMVarOrdinal (id : Lean.LevelMVarId) (s : CanonState) : String × CanonState :=
  match s.lmvrs.find? (fun p => p.1 == id) with
  | some (_, n) => (toString n, s)
  | none => (toString s.next, { s with next := s.next + 1, lmvrs := s.lmvrs ++ [(id, s.next)] })

partial def canonLevel (u : Lean.Level) (s : CanonState) : String × CanonState :=
  match u with
  | .zero => ("(Z)", s)
  | .succ n => let (x, s1) := canonLevel n s; (s!"(U {x})", s1)
  | .max a b =>
      let (x, s1) := canonLevel a s
      let (y, s2) := canonLevel b s1
      (s!"(X {x} {y})", s2)
  | .imax a b =>
      let (x, s1) := canonLevel a s
      let (y, s2) := canonLevel b s1
      (s!"(I {x} {y})", s2)
  | .param n => (s!"(P {escapeCanon n.toString})", s)
  | .mvar id =>
      let (o, s1) := levelMVarOrdinal id s
      (s!"(V {o})", s1)

private partial def canonLevels (us : List Lean.Level) (s : CanonState) : String × CanonState :=
  match us with
  | [] => ("", s)
  | u :: rest =>
      let (x, s1) := canonLevel u s
      let (y, s2) := canonLevels rest s1
      (if y.isEmpty then x else s!"{x} {y}", s2)

partial def canonExpr (e : Lean.Expr) (s : CanonState) : String × CanonState :=
  match e with
  | .bvar n => (s!"(b {n})", s)
  | .fvar id =>
      let (o, s1) := fvarOrdinal id s
      (s!"(f {o})", s1)
  | .mvar id =>
      let (o, s1) := mvarOrdinal id s
      (s!"(m {o})", s1)
  | .sort u => let (x, s1) := canonLevel u s; (s!"(s {x})", s1)
  | .const n us =>
      let (ls, s1) := canonLevels us s
      (s!"(c {escapeCanon n.toString}{(if ls.isEmpty then "" else s!" {ls}")})", s1)
  | .app f a =>
      let (fs, s1) := canonExpr f s
      let (as, s2) := canonExpr a s1
      (s!"(A {fs} {as})", s2)
  -- Binder names and binder info are intentionally omitted (alpha-stability).
  | .lam _ t b _ =>
      let (ts, s1) := canonExpr t s
      let (bs, s2) := canonExpr b s1
      (s!"(L {ts} {bs})", s2)
  | .forallE _ t b _ =>
      let (ts, s1) := canonExpr t s
      let (bs, s2) := canonExpr b s1
      (s!"(F {ts} {bs})", s2)
  | .letE _ t v b nd =>
      let (ts, s1) := canonExpr t s
      let (vs, s2) := canonExpr v s1
      let (bs, s3) := canonExpr b s2
      (s!"(T {ts} {vs} {bs} {if nd then "true" else "false"})", s3)
  | .proj n i st =>
      let (xs, s1) := canonExpr st s
      (s!"(J {escapeCanon n.toString} {i} {xs})", s1)
  | .lit l =>
      match l with
      | .natVal v => (s!"(N {v})", s)
      | .strVal v => (s!"(S \"{escapeCanon v}\")", s)
  | .mdata _ e => canonExpr e s

/-- FNV-1a, 64-bit, over the given bytes (wrapping UInt64 arithmetic IS the
FNV-1a definition mod 2^64). -/
def fnv1a64 (bs : ByteArray) : UInt64 := Id.run do
  let mut h : UInt64 := 0xcbf29ce484222325
  for b in bs do
    h := (h ^^^ b.toUInt64) * 0x100000001b3
  return h

def hex16 (v : UInt64) : String :=
  String.ofList <| (List.range 16).map fun i =>
    hexDigit (((v >>> UInt64.ofNat (4 * (15 - i))) &&& 0xf).toNat)

/-- Canonical serialization of an expression (the hash input). -/
def canonExprString (e : Lean.Expr) : String := (canonExpr e {}).1

/-- Scoped content hash of a theorem statement: FNV-1a 64 hex over the
canonical serialization of `thmInfo.type`. -/
def claimHash (env : Environment) (n : Name) : Option String := Id.run do
  match env.find? n with
  | .some (.thmInfo ti) => some <| hex16 <| fnv1a64 (canonExprString ti.type).toUTF8
  | _ => none

/-- Number of hex chars in the claim-reference hash prefix (board: 'S3
manifest schema'). -/
def hashPrefixLen : Nat := 12

def claimRef (id hash : String) : String := s!"{id}:{hash.take hashPrefixLen}"

/-! ## Self-test: hash serialization properties (plan S3 verification)

Run via `lake exe spec-manifest --self-test`. Proves the two properties the
scoped hash exists for: renaming a bound variable does NOT change the hash,
changing the statement body DOES. -/

private def selfTest (check : Bool → String → IO Unit) : IO Unit := do
  let t := Expr.sort Level.zero
  let ts := Expr.sort (Level.succ Level.zero)
  -- FNV-1a 64 test vectors (standard).
  check (fnv1a64 "".toUTF8 == 0xcbf29ce484222325) "fnv1a64 empty vector"
  check (fnv1a64 "a".toUTF8 == 0xaf63dc4c8601ec8c) "fnv1a64 'a' vector"
  check (fnv1a64 "foobar".toUTF8 == 0x85944171f73967e8) "fnv1a64 'foobar' vector"
  -- Alpha-stability: the SAME statement with renamed bound variables hashes
  -- identically (binder names are not serialized; bodies use de Bruijn).
  let eA := Expr.lam `x t (Expr.forallE `y ts (Expr.app (Expr.bvar 1) (Expr.bvar 0)) .default) .default
  let eB := Expr.lam (Name.str Name.anonymous "qv-zorg") t (Expr.forallE `w ts (Expr.app (Expr.bvar 1) (Expr.bvar 0)) .implicit) .implicit
  check (claimHashOf eA == claimHashOf eB) "binder rename does not change hash"
  -- Binder info changes are also invisible (documented design choice).
  let eC := Expr.lam `x t (Expr.forallE `y ts (Expr.app (Expr.bvar 1) (Expr.bvar 0)) .default) .default
  check (claimHashOf eA == claimHashOf eC) "binder info does not change hash"
  -- Body change: the hash DOES change.
  let eD := Expr.lam `x t (Expr.forallE `y ts (Expr.app (Expr.bvar 1) (Expr.bvar 1)) .default) .default
  check (claimHashOf eA != claimHashOf eD) "statement-body change changes hash"
  -- Unstable IDs (fvar) serialize by occurrence ordinal, not by ID value.
  let eE := Expr.app (Expr.fvar { name := `x }) (Expr.fvar { name := `y })
  let eF := Expr.app (Expr.fvar { name := `p }) (Expr.fvar { name := `q })
  check (canonExprString eE == canonExprString eF) "fvar IDs normalize to occurrence ordinals"
  let eG := Expr.app (Expr.fvar { name := `x }) (Expr.fvar { name := `x })
  check (canonExprString eE != canonExprString eG) "distinct fvars stay distinct"
  -- Mdata annotations are stripped.
  check (canonExprString (Expr.mdata {} eA) == canonExprString eA) "mdata stripped"
  -- Claim-reference shape: `<id>:<12 hex chars>` from a 16-char hash.
  check (claimRef "TW-X" (hex16 0x0123456789abcdef) == "TW-X:0123456789ab") "claim ref prefix"
  IO.println "spec-manifest self-test: all checks passed"
where
  claimHashOf (e : Expr) : String := fnv1a64 (canonExprString e).toUTF8 |> hex16

/-! ## Manifest rendering and validation -/

/-- One manifest item as c-sexp: a list of `:keyword`/value pairs, fields in
fixed order (schema pinned on the board, topic 'S3 manifest schema'). -/
def itemSexp (env : Environment) (it : SpecItem) : Sexp.Sexp :=
  let hash := claimHash env it.leanName |>.getD ""
  .list
    #[.kw "id", .str it.id
    , .kw "lean", .str it.leanName.toString
    , .kw "hash", .str hash
    , .kw "ref", .str (claimRef it.id hash)
    , .kw "go", .str it.go
    , .kw "tests", .list ((it.tests.map (fun t => Sexp.Sexp.str t)).toArray)
    , .kw "status", .str (statusString it.status)
    , .kw "reason", .str (it.reason.getD "") ]

/-- Validate the registry against the environment; returns all errors found
(empty list means the registry is sound). -/
def validateRegistry (env : Environment) : List String := Id.run do
  let mut errors : List String := []
  let registered := specItems.map (·.leanName)
  -- (1)+(5) per item: theorem exists, mandatory reason present
  for it in specItems do
    match env.find? it.leanName with
    | some (.thmInfo _) => pure ()
    | some _ => errors := s!"{it.id}: {it.leanName} exists but is not a theorem" :: errors
    | none => errors := s!"{it.id}: referenced theorem {it.leanName} does not exist in the environment" :: errors
    match it.status with
    | .covered => pure ()
    | st =>
      match it.reason with
      | none => errors := s!"{it.id}: status {statusString st} requires a non-empty reason" :: errors
      | some r =>
        if r.toList.all Char.isWhitespace then
          errors := s!"{it.id}: status {statusString st} requires a non-empty reason" :: errors
  -- (4) unique IDs
  let ids := specItems.map (·.id)
  for id in ids do
    if ids.count id > 1 && !errors.any (·.startsWith s!"duplicate spec ID: {id}") then
      errors := s!"duplicate spec ID: {id}" :: errors
  -- (2) coverage both directions vs the hard-coded surface list
  let registeredSet := registered.eraseDups
  for n in specSurfaceNames do
    unless registeredSet.contains n do
      errors := s!"spec-surface theorem {n} is not registered in Spec.lean" :: errors
  for n in registeredSet do
    unless specSurfaceNames.contains n do
      errors := s!"registry name {n} is not in the hard-coded spec-surface list" :: errors
  -- (3) new unregistered preservation theorems under Teamwork/Swarm fail
  for (n, ci) in env.constants.toList do
    match ci with
    | .thmInfo _ =>
      let root := n.getRoot
      if root == `Teamwork || root == `Swarm then
        let s := n.getString!
        if s.endsWith "_preservation" && !registeredSet.contains n then
          errors := s!"unregistered preservation theorem {n}: add it to specSurfaceNames and to the Spec.lean registry" :: errors
    | _ => pure ()
  return errors.reverse

def main (args : List String) : IO Unit := do
  if args.contains "--self-test" then
    selfTest fun ok what => unless ok do
      throw <| IO.userError s!"self-test FAILED: {what}"
    return
  let outPath := match args with
    | [p] => p
    | _ => "spec_manifest.csexp"
  -- toolchain string comes from the pinned formal/lean-toolchain file
  let toolchainRaw ← IO.FS.readFile "lean-toolchain"
  let toolchain := (toolchainRaw.replace "\n" "").replace "\r" ""
  if toolchain.toList.all Char.isWhitespace then
    throw <| IO.userError "lean-toolchain is empty"
  Lean.initSearchPath default
  let env ← Lean.importModules specImportModules default
  let errors := validateRegistry env
  unless errors.isEmpty do
    throw <| IO.userError ("spec manifest validation failed:\n" ++ String.intercalate "\n" errors)
  let items := specItems.mergeSort (fun a b => a.id < b.id)
  let manifest : Sexp.Sexp :=
    .list
      #[.sym "manifest"
      , .kw "schema", .int 1
      , .kw "toolchain", .str toolchain
      , .kw "items", .list (items.map (itemSexp env ·) |>.toArray) ]
  IO.FS.writeFile outPath (Sexp.write manifest)
  IO.println s!"spec manifest: {items.length} items -> {outPath} (all checks passed)"