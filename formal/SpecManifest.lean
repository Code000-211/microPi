/-
Spec manifest generator (spec-coverage enforcement, slice S1).

`lake exe spec-manifest` walks the Lean environment, validates the registry
in `Spec.lean` against it, and writes `spec_manifest.json` (output path
overridable as the first argument). The run is deterministic: items are
sorted by ID and no timestamps are embedded, so regenerating on an unchanged
tree is byte-identical.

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
  , `Swarm.successors_sound ]

/-- Modules whose environments are loaded for validation. -/
def specImportModules : Array Import :=
  #[{ module := `Teamwork.Proofs }
  , { module := `Teamwork.Invariants }
  , { module := `Teamwork.Explore }
  , { module := `Swarm.Proofs }
  , { module := `Swarm.Invariants }
  , { module := `Swarm.Explore }]

def statusString : SpecStatus → String
  | .covered => "covered"
  | .gap => "gap"
  | .hardeningOnly => "hardening-only"

def hexDigit (n : Nat) : Char :=
  if n < 10 then Char.ofNat (Char.toNat '0' + n) else Char.ofNat (Char.toNat 'a' + n - 10)

def hex4 (n : Nat) : String :=
  String.ofList
    [hexDigit (n / 4096), hexDigit ((n / 256) % 16), hexDigit ((n / 16) % 16), hexDigit (n % 16)]

def jsonEscape (s : String) : String :=
  List.foldl (fun out c =>
    if c = '"' then (out.push '\\').push '"'
    else if c = '\\' then out.push '\\'
    else if c = '\n' then (out.push '\\').push 'n'
    else if c = '\r' then (out.push '\\').push 'r'
    else if c = '\t' then (out.push '\\').push 't'
    else if c.toNat < 32 then out ++ "\\u" ++ hex4 c.toNat
    else out.push c) ("" : String) s.toList

def jsonString (s : String) : String := "\"" ++ jsonEscape s ++ "\""

def jsonItem (it : SpecItem) : String :=
  let tests := String.intercalate ", " (it.tests.map jsonString)
  let reasonField :=
    match it.reason with
    | some r => ",\n      \"reason\": " ++ jsonString r
    | none => ""
  "    {\n      \"id\": " ++ jsonString it.id
    ++ ",\n      \"lean\": " ++ jsonString it.leanName.toString
    ++ ",\n      \"go\": " ++ jsonString it.go
    ++ ",\n      \"tests\": [" ++ tests ++ "]"
    ++ ",\n      \"status\": " ++ jsonString (statusString it.status)
    ++ reasonField
    ++ "\n    }"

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
  let outPath := match args with
    | [p] => p
    | _ => "spec_manifest.json"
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
  let json :=
    "{\n  \"schema\": 1,\n  \"toolchain\": " ++ jsonString toolchain
      ++ ",\n  \"items\": [\n" ++ String.intercalate ",\n" (items.map jsonItem)
      ++ "\n  ]\n}\n"
  IO.FS.writeFile outPath json
  IO.println s!"spec manifest: {items.length} items -> {outPath} (all checks passed)"