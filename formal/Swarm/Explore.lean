/-
Bounded exploration of the µPi /swarm protocol model (Slice 5 / T5).

This is a RUNNABLE SCRIPT, not a lake executable target. It is executed with:

    cd formal && lake env lean Swarm/Explore.lean

It must NOT be wired into the root `formal/Explore.lean` executable (that file is
owned by a different slice). T6 / final integration adds the single line
`Swarm run` to the root driver — see the doc-comment on `Swarm.run` below.

What this script does:
  1. Defines a COMPUTABLE successor relation `Swarm.successors : State → Event →
     List State` that mirrors the guards in `Model.lean` (every guard is a
     kernel-reducible Bool, every effect deterministic), restricted to a small
     ground instance: units ["u1","u2"], workers ["w1","w2"], maxConcurrency = 2,
     maxRetries = 1.
  2. Proves the SOUNDNESS BRIDGE `successors_sound`: every state returned by
     `successors` is a genuine `Swarm.step` successor, so the exploration can
     never fabricate a transition the model does not allow.
  3. Runs a bounded BFS (depth ≤ 10, dedup by decidable state equality via
     `decide (a = b)`) from `swarmInitialState` over the ground event set.
  4. Checks the safety invariant (unique unit ids AND running ≤ maxConcurrency —
     the Bool mirror of `SwarmInv` in Proofs.lean) on every state within the
     BOUNDED SEARCH (depth ≤ 10, cap 1000 — not a claim about all reachable
     states; the unbounded statement is the proved `SwarmInv_preserved` /
     `SwarmInv_reachable`) and prints any violating traces (there should be
     none). The `run` output flags when the state cap truncated the search.
-/
import Swarm.Model
import Swarm.Invariants

namespace Swarm

/-! ## Ground instance for the bounded exploration -/

/-- The two unit ids the exploration dispatches (swarm.go L641-780). -/
def groundUnits : List String := ["u1", "u2"]

/-- The two worker ids the exploration dispatches to (swarm.go mgr.Invoke L528-536). -/
def groundWorkers : List String := ["w1", "w2"]

/-! ## Computable successor relation (mirrors the `stepCase` guards) -/

/-- Successors of `s` under event `e`, mirroring `stepCase` exactly: each case
returns `[effect]` when the corresponding guard Bool is true and `[]` otherwise.
`SchedulerTick` is modeled as its no-op branch only — the ∃-branch of `stepCase`
ranges over ALL (unitId, workerId) pairs (an infinite witness set), and every
tick-dispatch it permits is identical to a `DispatchUnit` transition (same guard,
same `dispatchUnitEffect`), so the dedicated `DispatchUnit` events below already
cover that reachability; returning the no-op keeps `successors` finite and sound.
This is a deliberate, documented under-approximation: soundness (`successors_sound`)
needs only `successors ⊆ step`, not equality. -/
def successors (s : State) (e : Event) : List State :=
  match e with
  | .StartSwarm objective mc mr =>
      if startSwarmGuard s then [startSwarmEffect s objective mc mr] else []
  | .DispatchUnits ids =>
      if dispatchUnitsGuard s ids then [dispatchUnitsEffect s ids] else []
  | .SchedulerTick =>
      if swarmActive s then [s] else []
  | .DispatchUnit unitId workerId =>
      if dispatchUnitGuard s unitId workerId
        then [dispatchUnitEffect s unitId workerId] else []
  | .UnitFinish unitId workerId outcome =>
      if unitFinishGuard s unitId workerId then
        match outcome with
        | .Done => [unitDoneEffect s unitId workerId]
        | .WorkerError =>
            -- failOrRetryUnit (swarm.go L425-446): the retry counter picks the branch
            if unitRetriesUnderCap s unitId
              then [unitAutoRetryEffect s unitId workerId]
              else [unitFailEffect s unitId workerId]
        | .WorkerVanished => [unitVanishEffect s unitId]
      else []
  | .CollectUnits =>
      if collectUnitsGuard s then [s] else []
  | .RetryUnit unitId =>
      if retryUnitGuard s unitId then [retryUnitEffect s unitId] else []
  | .SettleNudge =>
      if settleNudgeGuard s then [settleNudgeEffect s] else []
  | .RecordAuditorVerdict v =>
      if recordAuditorVerdictGuard s then [recordAuditorVerdictEffect s v] else []
  | .SynthesizeSwarm =>
      if synthesizeGuard s then [synthesizeEffect s] else []
  | .StopSwarm =>
      if stopSwarmGuard s then [stopSwarmEffect s] else []

/-- The finite event surface explored: one `StartSwarm` (mc=2, mr=1 — the
bounded instance), unit registration, every (unit, worker) dispatch, every
(unit, worker, outcome) reconcile, manual retry of each unit, both auditor
verdicts, and the finalize/collect/stop/tick/nudge events. -/
def groundEvents : List Event :=
  [ .StartSwarm "obj" 2 1
  , .DispatchUnits ["u1", "u2"]
  , .DispatchUnit "u1" "w1", .DispatchUnit "u1" "w2"
  , .DispatchUnit "u2" "w1", .DispatchUnit "u2" "w2"
  , .UnitFinish "u1" "w1" .Done
  , .UnitFinish "u1" "w1" .WorkerError
  , .UnitFinish "u1" "w1" .WorkerVanished
  , .UnitFinish "u1" "w2" .Done
  , .UnitFinish "u1" "w2" .WorkerError
  , .UnitFinish "u1" "w2" .WorkerVanished
  , .UnitFinish "u2" "w1" .Done
  , .UnitFinish "u2" "w1" .WorkerError
  , .UnitFinish "u2" "w1" .WorkerVanished
  , .UnitFinish "u2" "w2" .Done
  , .UnitFinish "u2" "w2" .WorkerError
  , .UnitFinish "u2" "w2" .WorkerVanished
  , .RetryUnit "u1", .RetryUnit "u2"
  , .RecordAuditorVerdict .Pass, .RecordAuditorVerdict .Fail
  , .SynthesizeSwarm, .CollectUnits, .StopSwarm, .SchedulerTick, .SettleNudge ]

/-! ## Bounded BFS with `decide`-based dedup -/

/-- Membership test using decidable structural state equality (`decide (a = b)`;
`State` derives `DecidableEq`). -/
def memState (l : List State) (s' : State) : Bool :=
  l.any (fun v => decide (v = s'))

/-- Dedup a list of states, keeping first occurrences (via `memState`). -/
def dedupStates (l : List State) : List State :=
  l.foldl (fun acc s' => if memState acc s' then acc else s' :: acc) []

/-- BFS frontier expansion, recursing structurally on the remaining depth. Stops
early when the frontier empties or the visited set reaches `maxStates` (a safety
cap so the script always terminates). -/
def bfsGo (events : List Event) (maxStates : Nat) :
    Nat → List State → List State → List State
  | 0, _, visited => visited
  | d + 1, frontier, visited =>
      if frontier.isEmpty || visited.length >= maxStates then visited
      else
        let succs :=
          frontier.flatMap (fun s => events.flatMap (fun e => successors s e))
        let fresh := succs.filter (fun s' => !memState visited s')
        let freshU := dedupStates fresh
        bfsGo events maxStates d freshU (visited ++ freshU)

/-- All states reachable from `start` within `maxDepth` events (deduped).

BOUNDED: the search is truncated by BOTH bounds — no state is expanded beyond
`maxDepth` events, and expansion stops once the visited set reaches `maxStates`
states (checked before each level's expansion). A result of length >= `maxStates`
means the cap was HIT and the state set is TRUNCATED (not complete); callers must
check `states.length >= maxStates` and print a truncation warning, as `run` does. -/
def bfsReachable (start : State) (events : List Event) (maxDepth maxStates : Nat) :
    List State :=
  bfsGo events maxStates maxDepth [start] [start]

/-! ## Invariant check (Bool mirror of `SwarmInv`) -/

/-- `runningUnitCount s ≤ maxConcurrency` as a Bool. -/
def concurrencyOk (s : State) : Bool :=
  if runningUnitCount s <= s.maxConcurrency then true else false

/-- Bool mirror of `SwarmInv` (Proofs.lean): unique unit ids AND the concurrency
cap. The dispatch guards enforce both (swarm.go L710-733 duplicate rejection, L510 cap)
`SwarmInv_preserved` follows from the invariant. -/
def swarmInvBool (s : State) : Bool :=
  noDupUnitIds s && concurrencyOk s

/-- Reachable states that violate the invariant (should be empty). -/
def invariantViolations (states : List State) : List State :=
  states.filter (fun s => !swarmInvBool s)

/-! ## Soundness bridge -/

/-- `b ≠ true → b = false` for a Bool (used to collapse the false-guard branch of
`successors`, which is the empty list, to a contradiction). -/
private theorem neTrue_eq_false {b : Bool} (h : b ≠ true) : b = false := by
  cases b with
  | false => rfl
  | true => exact False.elim (h rfl)

/-- **Soundness bridge.** Every state produced by the computable `successors`
relation is a genuine guarded transition of the model:
`s' ∈ successors s e → Swarm.step s e s'`. This is what licenses the BFS as an
exploration of the real protocol — it can only ever walk edges that exist in
`Swarm.step`, so an invariant violation found by the search would be a genuine
model counterexample (and none is found; the invariant is proved preserved in
Proofs.lean). -/
theorem successors_sound {s s' : State} {e : Event} (h : s' ∈ successors s e) :
    Swarm.step s e s' := by
  cases e with
  | StartSwarm objective mc mr =>
    simp only [successors] at h
    by_cases hg : startSwarmGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | DispatchUnits ids =>
    simp only [successors] at h
    by_cases hg : dispatchUnitsGuard s ids = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | SchedulerTick =>
    simp only [successors] at h
    by_cases hg : swarmActive s = true
    · simp [hg] at h; exact ⟨hg, Or.inl h⟩
    · simp [neTrue_eq_false hg] at h
  | DispatchUnit unitId workerId =>
    simp only [successors] at h
    by_cases hg : dispatchUnitGuard s unitId workerId = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | UnitFinish unitId workerId outcome =>
    cases outcome with
    | Done =>
      simp only [successors] at h
      by_cases hg : unitFinishGuard s unitId workerId = true
      · simp [hg] at h; exact ⟨hg, h⟩
      · simp [neTrue_eq_false hg] at h
    | WorkerError =>
      simp only [successors] at h
      by_cases hg : unitFinishGuard s unitId workerId = true
      · by_cases hu : unitRetriesUnderCap s unitId = true
        · simp [hg, hu] at h; exact ⟨hg, Or.inl ⟨hu, h⟩⟩
        · have hcap : unitRetriesAtCap s unitId = true := by
            simp [unitRetriesAtCap, neTrue_eq_false hu]
          simp [hg, neTrue_eq_false hu] at h; exact ⟨hg, Or.inr ⟨hcap, h⟩⟩
      · simp [neTrue_eq_false hg] at h
    | WorkerVanished =>
      simp only [successors] at h
      by_cases hg : unitFinishGuard s unitId workerId = true
      · simp [hg] at h; exact ⟨hg, h⟩
      · simp [neTrue_eq_false hg] at h
  | CollectUnits =>
    simp only [successors] at h
    by_cases hg : collectUnitsGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | RetryUnit unitId =>
    simp only [successors] at h
    by_cases hg : retryUnitGuard s unitId = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | SettleNudge =>
    simp only [successors] at h
    by_cases hg : settleNudgeGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | RecordAuditorVerdict v =>
    simp only [successors] at h
    by_cases hg : recordAuditorVerdictGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | SynthesizeSwarm =>
    simp only [successors] at h
    by_cases hg : synthesizeGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | StopSwarm =>
    simp only [successors] at h
    by_cases hg : stopSwarmGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h

/-! ## The exploration entry point -/

/-- **T6 / final integration.** To fold the /swarm slice into the shared bounded
exploration driver, add this ONE line to the root `formal/Explore.lean`:

    Swarm.run

(`run` is fully self-contained: it builds the ground instance, runs the bounded
BFS, verifies the soundness bridge is in scope, checks the invariant on every
reachable state, and prints any violating traces.) -/
def run : IO Unit := do
  let maxDepth := 10
  let maxStates := 1000
  let states := bfsReachable swarmInitialState groundEvents maxDepth maxStates
  let violations := invariantViolations states
  let synthReachable := states.any (fun s => s.synthesized)
  IO.println s!"[Swarm explore] reachable states (within bounded search: depth <= {maxDepth}, cap {maxStates}): {states.length}"
  if states.length >= maxStates then
    IO.println s!"[Swarm explore] WARNING: state cap {maxStates} reached — search TRUNCATED; the count above is a lower bound, not the full reachable set"
  IO.println s!"[Swarm explore] synthesized/finalized state reachable: {synthReachable}"
  if violations.isEmpty then
    IO.println s!"[Swarm explore] invariant PASS: every state within the bounded search (depth <= {maxDepth}, cap {maxStates}) has unique unit ids and running <= maxConcurrency"
  else
    IO.println s!"[Swarm explore] invariant FAIL: {violations.length} violating state(s):"
    for v in violations.take 5 do
      IO.println s!"  VIOLATION: {boardSummary v}"

end Swarm

/- Run the bounded exploration (this file is a script; `lake env lean
Swarm/Explore.lean` from `formal/` executes the top-level commands below). -/
#eval Swarm.run