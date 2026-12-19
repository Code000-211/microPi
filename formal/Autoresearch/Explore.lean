/-
Bounded exploration of the µPi /autoresearch protocol model (slice A4).

This is a RUNNABLE SCRIPT, not a lake executable target. It is executed with:

    cd formal && lake env lean Autoresearch/Explore.lean

It must NOT be wired into the root `formal/Explore.lean` executable (that file
is owned by a different slice). Final integration adds the single line
`Autoresearch.run` to the root driver — see the doc-comment on `Autoresearch.run`
below (the same one-line integration Swarm documents).

What this script does:
  1. Defines a COMPUTABLE successor relation `Autoresearch.successors :
     State → Event → List State` that mirrors the guards in `Model.lean`
     (every guard is a kernel-reducible Bool, every effect deterministic),
     restricted to a small ground instance: run ids ["r1","r2"], branches
     ["autoresearch/ground", "autoresearch/other"], cap in {none, 2}, both
     metric directions, exit codes {0, 1}, parsed metrics {some 120, none},
     and all four log statuses.
  2. Proves the SOUNDNESS BRIDGE `successors_sound`: every state returned by
     `successors` is a genuine `Autoresearch.step` successor, so the
     exploration can never fabricate a transition the model does not allow.
  3. Runs a bounded BFS (depth-limited, dedup by decidable state equality via
     `decide (a = b)`) from a ground start state over the ground event set.
  4. Checks the three A2 safety invariants — `atMostOnePending` (the D1
     hardening, AR-ONE-PENDING), `noDupRunIds` (run-id uniqueness, the
     iteration-2 guard), and the AR-NUDGE-BOUNDED nudge cap — on every state
     within the BOUNDED SEARCH (not a claim about all reachable states; the
     unbounded statements are the proved single-step lemmas in Invariants.lean
     and the AR-* theorems in Proofs.lean) and prints any violating traces
     (there should be none). The `run` output flags when the state cap
     truncated the search.
-/
import Autoresearch.Model
import Autoresearch.Invariants

namespace Autoresearch

/-! ## Ground instance for the bounded exploration -/

/-- The active branch the ground start state carries (branch switches are
environment actions, Model note 7; the ground instance fixes one). -/
def groundBranch : String := "autoresearch/ground"

/-- A second branch tag with no session: `ClearAutoresearch` on it is blocked
until a session exists there (the D2 scoping guard), and clearing it can never
touch the active branch's session (AR-BRANCH-SCOPED-CLEAR). -/
def groundOtherBranch : String := "autoresearch/other"

/-- The ground start state: the initial autoresearch state with the active
branch fixed (run ids, branches, caps and metrics are pinned by
`groundEvents`/`groundBranch` above). -/
def groundStart : State := { autoresearchInitialState with activeBranch := groundBranch }

/-! ## Computable successor relation (mirrors the `stepCase` guards) -/

/-- Successors of `s` under event `e`, mirroring `stepCase` exactly: each case
returns `[effect]` when the corresponding guard Bool is true and `[]`
otherwise. Unlike Swarm's relation every Autoresearch event is fully
deterministic under its guard (no ∃-branch: no tick/no-op event, no retry
split), so `successors` is a direct mirror with no under-approximation. -/
def successors (s : State) (e : Event) : List State :=
  match e with
  | .StartAutoresearch goal =>
      if startAutoresearchGuard s then [startAutoresearchEffect s goal] else []
  | .InitExperiment direction cap =>
      if initExperimentGuard s then [initExperimentEffect s direction cap] else []
  | .NewSegment baseline =>
      if newSegmentGuard s then [newSegmentEffect s baseline] else []
  | .RunExperiment runId =>
      if runExperimentGuard s runId then [runExperimentEffect s runId] else []
  | .RunComplete runId exitCode parsedMetric =>
      if runCompleteGuard s runId then [runCompleteEffect s runId exitCode parsedMetric] else []
  | .LogExperiment runId status justification judgeApproved =>
      if logExperimentGuard s runId status justification judgeApproved then [logExperimentEffect s runId status] else []
  | .UpdateNotes body =>
      if updateNotesGuard s then [updateNotesEffect s body] else []
  | .ContinueLoop =>
      if continueLoopGuard s then [continueLoopEffect s] else []
  | .StopAutoresearch =>
      if stopAutoresearchGuard s then [stopAutoresearchEffect s] else []
  | .ClearAutoresearch branch =>
      if clearAutoresearchGuard s branch then [clearAutoresearchEffect s branch] else []
  | .Escalate summary directions =>
      if escalateGuard s directions then [escalateEffect s summary directions] else []
  | .BudgetExhausted =>
      if budgetExhaustedGuard s then [budgetExhaustedEffect s] else []

/-- The finite event surface explored: one `StartAutoresearch`; `InitExperiment`
over both directions with cap none / 2 (the cap-reached mode-off path and the
uncapped path); `NewSegment`; every (run id) dispatch; every (run id, exit
code, parsed-metric) completion covering the keep-gate conjuncts (exit 0 +
parsed / exit 0 + unparsed / dirty); every (run id, status) log including the
keep-gate rejection cases; notes; resume; stop; clear on the ground branch and
on a branch with no session; and the opaque budget stop. -/
def groundEvents : List Event :=
  [ .StartAutoresearch "minimize val_bpb"
  , .InitExperiment .Lower none, .InitExperiment .Lower (some 2), .InitExperiment .Higher none
  , .NewSegment "base42"
  , .RunExperiment "r1", .RunExperiment "r2"
  , .RunComplete "r1" 0 (some 120), .RunComplete "r1" 0 none, .RunComplete "r1" 1 none
  , .RunComplete "r2" 0 (some 110), .RunComplete "r2" 0 none, .RunComplete "r2" 1 none
  , .LogExperiment "r1" .keep, .LogExperiment "r1" .discard
  , .LogExperiment "r1" .crash, .LogExperiment "r1" .checksFailed
  , .LogExperiment "r2" .keep, .LogExperiment "r2" .discard
  , .LogExperiment "r2" .crash, .LogExperiment "r2" .checksFailed
  , .UpdateNotes "try weight decay 0.1"
  , .ContinueLoop
  , .StopAutoresearch
  , .ClearAutoresearch groundBranch, .ClearAutoresearch groundOtherBranch
  , .BudgetExhausted ]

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

/-- Number of explorer edges out of the visited state set: for each visited
state, the number of (event, successor) pairs `successors` produces (an edge
exists iff its guard passed). Reported by `run` alongside the state count. -/
def edgeCount (events : List Event) (states : List State) : Nat :=
  states.foldl (fun acc s =>
    acc + events.foldl (fun a e => a + (successors s e).length) 0) 0

/-! ## Invariant check (Bool mirrors of the A2 predicates) -/

/-- Bool mirror of `noDupRunIds` (Invariants.lean): every run id occurs exactly
once in the ledger. `List.Nodup` is a Prop; this is the computable check the
BFS runs (small lists — run count is bounded by the search depth). -/
def noDupRunIdsBool (s : State) : Bool :=
  let ids := s.runs.map Run.id
  ids.all (fun x => (ids.filter (fun y => y == x)).length == 1)

/-- Bool mirror of the three A2 safety predicates checked on every explored
state: at-most-one Pending run (D1 hardening), unique run ids (iteration-2
guard), and the nudge budget `nudgeCount <= maxAutoresearchNudges`
(AR-NUDGE-BOUNDED). -/
def arInvBool (s : State) : Bool :=
  (pendingRunCount s <= 1) && noDupRunIdsBool s && (s.nudgeCount <= maxAutoresearchNudges)

/-- Reachable states that violate an invariant (should be empty). -/
def invariantViolations (states : List State) : List State :=
  states.filter (fun s => !arInvBool s)

/-! ## Soundness bridge -/

/-- `b ≠ true → b = false` for a Bool (used to collapse the false-guard branch of
`successors`, which is the empty list, to a contradiction). -/
private theorem neTrue_eq_false {b : Bool} (h : b ≠ true) : b = false := by
  cases b with
  | false => rfl
  | true => exact False.elim (h rfl)

/-- **Soundness bridge.** Every state produced by the computable `successors`
relation is a genuine guarded transition of the model:
`s' ∈ successors s e → Autoresearch.step s e s'`. This is what licenses the BFS
as an exploration of the real protocol — it can only ever walk edges that exist
in `Autoresearch.step`, so an invariant violation found by the search would be
a genuine model counterexample (and none is found; the single-step preservation
lemmas in Invariants.lean back the AR-* theorems of Proofs.lean). -/
theorem successors_sound {s s' : State} {e : Event} (h : s' ∈ successors s e) :
    Autoresearch.step s e s' := by
  cases e with
  | StartAutoresearch goal =>
    simp only [successors] at h
    by_cases hg : startAutoresearchGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | InitExperiment direction cap =>
    simp only [successors] at h
    by_cases hg : initExperimentGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | NewSegment baseline =>
    simp only [successors] at h
    by_cases hg : newSegmentGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | RunExperiment runId =>
    simp only [successors] at h
    by_cases hg : runExperimentGuard s runId = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | RunComplete runId exitCode parsedMetric =>
    simp only [successors] at h
    by_cases hg : runCompleteGuard s runId = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | LogExperiment runId status justification judgeApproved =>
    simp only [successors] at h
    by_cases hg : logExperimentGuard s runId status justification judgeApproved = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | UpdateNotes body =>
    simp only [successors] at h
    by_cases hg : updateNotesGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | ContinueLoop =>
    simp only [successors] at h
    by_cases hg : continueLoopGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | StopAutoresearch =>
    simp only [successors] at h
    by_cases hg : stopAutoresearchGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | ClearAutoresearch branch =>
    simp only [successors] at h
    by_cases hg : clearAutoresearchGuard s branch = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | Escalate summary directions =>
    simp only [successors] at h
    by_cases hg : escalateGuard s directions = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | BudgetExhausted =>
    simp only [successors] at h
    by_cases hg : budgetExhaustedGuard s = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h

/-! ## The exploration entry point -/

/-- **Final integration.** To fold the /autoresearch slice into the shared
bounded exploration driver, add this ONE line to the root `formal/Explore.lean`:

    Autoresearch.run

(`run` is fully self-contained: it builds the ground instance, runs the bounded
BFS, checks the three A2 invariants on every reachable state, and prints any
violating traces.) -/
def run : IO Unit := do
  let maxDepth := 8
  let maxStates := 1000
  let states := bfsReachable groundStart groundEvents maxDepth maxStates
  let edges := edgeCount groundEvents states
  let violations := invariantViolations states
  let keptReachable := states.any (fun s => s.runs.any (fun r => r.logStatus == some .keep))
  let capOffReachable := states.any (fun s =>
    !s.sessionOpened && s.runs.any (fun r => r.stage == .Logged) && !s.budgetExhausted)
  let budgetStopReachable := states.any (fun s => s.budgetExhausted)
  IO.println s!"[Autoresearch explore] reachable states (within bounded search: depth <= {maxDepth}, cap {maxStates}): {states.length}"
  IO.println s!"[Autoresearch explore] explorer edges over the visited states: {edges}"
  if states.length >= maxStates then
    IO.println s!"[Autoresearch explore] WARNING: state cap {maxStates} reached — search TRUNCATED; the count above is a lower bound, not the full reachable set"
  IO.println s!"[Autoresearch explore] a kept run reachable: {keptReachable}; cap-induced mode-off reachable: {capOffReachable}; budget stop reachable: {budgetStopReachable}"
  if violations.isEmpty then
    IO.println s!"[Autoresearch explore] invariant PASS: every state within the bounded search (depth <= {maxDepth}, cap {maxStates}) has at most one Pending run, unique run ids, and nudgeCount <= {maxAutoresearchNudges}"
  else
    IO.println s!"[Autoresearch explore] invariant FAIL: {violations.length} violating state(s):"
    for v in violations.take 5 do
      IO.println s!"  VIOLATION: {arSummary v} ledger: {runLedger v}"

end Autoresearch

/- Run the bounded exploration (this file is a script; `lake env lean
Autoresearch/Explore.lean` from `formal/` executes the top-level commands below). -/
#eval Autoresearch.run