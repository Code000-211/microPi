/-
Swarm-composition theorems for /autoresearch (slice A5): dispatching an
autoresearch lineage as a swarm unit (spec id AR-SWARM-COMPOSE, plan theorem
table row "composition (slice A5)").

Statement of the row (plan.md): "dispatching a lineage as a swarm unit
preserves all Swarm invariants (payload-opaque), and a `Done` unit's metric
equals its lineage's best kept metric, with the per-lineage cap intact".

This slice proves the row at the MODEL level. The Go wiring of swarm-composed
lineages is DEFERRED (plan.md "Deferred" section): experiment unit type,
metric payload on units, collect-ranking, and running the lineage inside the
worker (jobs-hub) are phase-2 work. The theorems here exist so that wiring is
an additive change: they pin exactly what the swarm layer may assume about a
hosted lineage.

ENCODING (how a lineage rides inside a swarm unit, payload-opaque):
Swarm's unit state carries ONLY `id`/`status`/`workerId`/`retries`
(Swarm/Model.lean header note 5: the payload-carrying Go fields Title/Prompt/
TypeName/Workspace/Model/ResultPath/Summary/Error/timestamps are elided as
"no protocol-invariant content"). A lineage is encoded the same way its Go
payload fields are treated: behind an OPAQUE string handle.

- `lineageUnitId tag = "ar-lin-" ++ tag` is the unit id: the opaque payload
  handle. The swarm layer reads it as an id and nothing else (duplicate-id
  rejection, swarm.go L710-733; merge-by-unit-id, swarm.go L563-597).
- The lineage's inner state (an `Autoresearch.State` run by its own loop) and
  its metric payload ride behind that handle — in the Go wiring they live in
  the artifact dir keyed by unit id. No Swarm guard, effect, or invariant ever
  inspects the handle's content: that is what makes the composition
  payload-opaque, and it is structural here (the composed state below keeps
  the lineage list separate from the board, and the board transitions are
  literally Swarm's).
- Positional linkage: the k-th dispatched lineage unit corresponds to the
  k-th entry of `Composed.lineages`. The linkage is coordinator bookkeeping
  (deferred Go wiring); no Swarm theorem depends on it.

COMPOSED PROTOCOL (`Composed`, `CEvent`, `cStep`, `CStepStar`): a board
(Swarm.State) plus a list of inner lineage states. Events: a Swarm event
(board steps, lineages untouched), a `dispatchLineage` (the coordinator
registers a Pending lineage unit AND attaches a fresh inner state — the
board part is exactly `Swarm.dispatchUnitsEffect`), or an `inner` event (one
`Autoresearch.step` on the lineage at index `idx`; the board is untouched).

WHAT IS PRESERVED (payload-opaque, proved here — theorem ids below):
- SwarmInv (unique unit ids + running <= maxConcurrency) along any composed
  trace (cSwarmInv_preserved/cSwarmInv_reachable; corollaries
  AR_SWARM_COMPOSE_UNIQUE_IDS, AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY).
- Mode exclusivity: composed events never activate Teamwork
  (AR_SWARM_COMPOSE_MODE_EXCLUSIVITY).
- The six Swarm protocol theorems (SwarmBoundedConcurrency,
  SwarmNoOrphanedUnits, SwarmFailedUnitsBlockCollect, SwarmRetryNoDuplicate,
  SwarmAuditorBeforeSynthesis, SwarmModeExclusivity) are statements about
  Swarm.State only, and the lineage content is not part of it: five are
  instantiated verbatim on a concrete composed board below (the
  "PayloadOpacity" example family); SwarmBoundedConcurrency is LIFTED via
  AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY, because a composed trace is not a
  Swarm StepStar (same proposition, wider trace class).
- Inner/outer isolation: inner events never touch the board
  (cStep_inner_board_eq / CInnerStar_board_eq) and swarm events never touch the
  lineages (cStep_swarm_lineages_eq); so a Done unit's metric payload is a
  function of the lineage's own trace alone (AR_SWARM_COMPOSE_DONE_METRIC,
  AR_SWARM_COMPOSE_PAYLOAD_STRING) and the per-lineage AR_CAP_BOUNDED log-gate
  is intact under unit-hood (AR_SWARM_COMPOSE_CAP_INTACT).

WHAT IS DEFERRED (needs Go-side wiring; NOT provable at this level):
- The lineage actually executing inside the dispatched worker (jobs-hub
  plumbing; the inner state here is attached by the coordinator, mirroring how
  Swarm treats unit payloads as opaque coordinator-side data).
- The metric payload as a real unit field on the Go side (collect-ranking,
  swarmCollectTool synthesis reading per-unit metrics; swarm.go L810-970).
- Budget interaction (an AR `BudgetExhausted` lineage vs. unit failure/retry):
  ordering-only at best; out of scope per the plan's temporal elision.
- The dispatch-time Invoke-failure branch (Swarm/Model.lean deviation 8): the
  composed relation inherits the Swarm model's success-branch-only dispatch.

OMP anchors (A0 anchor table): swarm composition has NO OMP counterpart — it
is a µPi addition, so the anchors are the µPi composition surface
(`coding/workflows/swarm.go`: dispatch L641-780, collect L810-970) and the
OMP result-aggregation the metric payload is derived from (`state.ts:56-70`
findBestKeptMetric, `results-data.ts:15,:30` — the AR-BEST-METRIC anchors).
The per-lineage cap anchor is `log-experiment.ts:213-224` (via A3's
log-gate form; the unconditional bound is unprovable due to cap re-supply —
N30/N16).

Toolchain (Lean 4.37.0) hazards observed while writing this file: single-line
record literals only; `StepStar.tail` takes a single step (compose via
`Autoresearch.StepStar_trans` from Proofs.lean when a leg needs stitching);
`subst h : x = y` may eliminate either local (use rw + ▸).
-/
import Swarm.Proofs
import Autoresearch.Proofs

namespace Autoresearch

/-! ## Opaque lineage encoding -/

/-- The opaque unit-id handle hosting a lineage (ENCODING note above):
`"ar-lin-" ++ tag`. The swarm layer treats this string as an id only —
duplicate-id rejection (swarm.go L710-733) and merge-by-unit-id
(swarm.go L563-597) are the only places a unit id is read. -/
def lineageUnitId (tag : String) : String := "ar-lin-" ++ tag

/-! ## The composed state and protocol -/

/-- A swarm board composed with hosted autoresearch lineages: `board` is the
Swarm protocol state; `lineages` are the inner loop states, one per dispatched
lineage unit, in dispatch order (positional linkage — coordinator
bookkeeping, no Swarm theorem depends on it). The lineage content rides
opaquely behind the unit id and never enters a Swarm guard, effect, or
invariant. -/
structure Composed where
  board : Swarm.State
  lineages : List State

/-- The composed initial state: a fresh (unstarted) Swarm board and no
lineages. -/
def composedInitialState : Composed := ⟨Swarm.swarmInitialState, []⟩

/-! ## List helpers (opaque-handle indexing; Lean core only) -/

def getNth {α : Type} : List α → Nat → Option α
  | [], _ => none
  | a :: _, 0 => some a
  | _ :: as, n + 1 => getNth as n

def updNth {α : Type} : List α → Nat → α → List α
  | [], _, _ => []
  | _ :: as, 0, b => b :: as
  | a :: as, n + 1, b => a :: updNth as n b

/-- Updating the `n`-th slot (when one exists) makes `y` what `getNth` finds
there. The pre-image witness `x` is irrelevant to the conclusion — the payload
at a slot is whatever the inner event wrote, never what the board sees. -/
theorem getNth_updNth {α : Type} {l : List α} {x y : α} :
    ∀ (n : Nat), getNth l n = some x → getNth (updNth l n y) n = some y := by
  induction l with
  | nil =>
      intro n h
      have hnone : getNth ([] : List α) n = none := rfl
      rw [hnone] at h
      cases h
  | cons z zs ih =>
      intro n h
      cases n with
      | zero => rfl
      | succ k => exact ih k h

/-- Composed events: a Swarm protocol event (board steps, lineages untouched),
a lineage dispatch (the coordinator registers a Pending lineage unit via
`Swarm.dispatchUnitsEffect` and attaches the inner state), or one inner
`Autoresearch.step` on the lineage at index `idx` (board untouched). -/
inductive CEvent where
  | swarm (e : Swarm.Event)
  | dispatchLineage (tag : String) (lin : State)
  | inner (idx : Nat) (e : Event)

/-- The composed transition relation. Each case keeps the two protocols
independent: the board part of a `dispatchLineage` is literally the Swarm
`DispatchUnits` effect, and an `inner` event never touches the board. -/
def cStep (c : Composed) (e : CEvent) (c' : Composed) : Prop :=
  match e with
  | .swarm se =>
      Swarm.step c.board se c'.board ∧ c'.lineages = c.lineages
  | .dispatchLineage tag lin =>
      Swarm.dispatchUnitsGuard c.board [lineageUnitId tag] = true ∧
        c'.board = Swarm.dispatchUnitsEffect c.board [lineageUnitId tag] ∧
        c'.lineages = c.lineages ++ [lin]
  | .inner idx ie =>
      c'.board = c.board ∧
        ∃ lin lin', Autoresearch.step lin ie lin' ∧
          getNth c.lineages idx = some lin ∧
          c'.lineages = updNth c.lineages idx lin'

/-- Reflexive-transitive closure of `cStep` (the composed trace relation). -/

inductive CStepStar : Composed → Composed → Prop
  | refl (c : Composed) : CStepStar c c
  | tail {c₁ c₂ c₃ : Composed} {e : CEvent}
      (h₁ : cStep c₁ e c₂) (h₂ : CStepStar c₂ c₃) : CStepStar c₁ c₃

/-- Inner-only trace relation at lineage index `idx`: a composed trace whose
every event is an `inner` step on `idx`. The board never changes along it. -/
inductive CInnerStar (idx : Nat) : Composed → Composed → Prop
  | refl (c : Composed) : CInnerStar idx c c
  | tail {c₁ c₂ c₃ : Composed} {e : Event}
      (h₁ : cStep c₁ (.inner idx e) c₂) (h₂ : CInnerStar idx c₂ c₃) :
      CInnerStar idx c₁ c₃

/-! ## (a) Payload-opacity: Swarm invariant preservation -/

/-- **AR-SWARM-COMPOSE (a), core lemma.** Every composed event preserves the
Swarm safety invariant of the board component. The `inner` case is the board
equality from `cStep`; the `dispatchLineage` case is the Swarm
`DispatchUnits` step (the guard and effect are literally the Swarm ones, so
`Swarm.SwarmInv_preserved` applies); the `swarm` case is
`Swarm.SwarmInv_preserved` itself. The lineage list plays no role — that is
payload-opacity. -/
theorem cSwarmInv_preserved {c c' : Composed} {e : CEvent}
    (h : cStep c e c') (hinv : Swarm.SwarmInv c.board) : Swarm.SwarmInv c'.board := by
  cases e with
  | swarm se =>
      obtain ⟨hstep, _⟩ := h
      exact Swarm.SwarmInv_preserved _ _ _ hstep hinv
  | dispatchLineage tag lin =>
      obtain ⟨hg, hb, _⟩ := h
      have hstep : Swarm.step c.board (.DispatchUnits [lineageUnitId tag])
          (Swarm.dispatchUnitsEffect c.board [lineageUnitId tag]) := ⟨hg, rfl⟩
      have h2 := Swarm.SwarmInv_preserved c.board _ _ hstep hinv
      rw [hb]
      exact h2
  | inner idx ie =>
      obtain ⟨hb, _⟩ := h
      rw [hb]
      exact hinv

/-- **AR-SWARM-COMPOSE (a), invariant preservation.** The Swarm safety
invariant (unique unit ids + `runningUnitCount ≤ maxConcurrency`) holds at
every state reachable by a composed trace, from any start state satisfying
it. Swarm anchors: duplicate rejection swarm.go L710-733, concurrency cap
swarm.go L510. -/
theorem cSwarmInv_reachable {c₀ cₙ : Composed} (h : CStepStar c₀ cₙ) :
    Swarm.SwarmInv c₀.board → Swarm.SwarmInv cₙ.board := by
  induction h with
  | refl _ => intro hinv; exact hinv
  | @tail c₁ c₂ c₃ e h₁ h₂ ih =>
      intro hinv
      exact ih (cSwarmInv_preserved h₁ hinv)

/-- **AR-SWARM-COMPOSE (a).** Unique unit ids: along any composed trace from
the composed initial state, the board's unit ids stay pairwise distinct —
in particular the opaque lineage handles never collide. -/
theorem AR_SWARM_COMPOSE_UNIQUE_IDS {c : Composed} (h : CStepStar composedInitialState c) :
    Swarm.noDupUnitIds c.board = true :=
  (cSwarmInv_reachable h
    (show Swarm.SwarmInv composedInitialState.board from Swarm.SwarmInv_initial)).1

/-- **AR-SWARM-COMPOSE (a).** Bounded concurrency: along any composed trace
from the composed initial state, running units never exceed `maxConcurrency`
(swarm.go L510 cap), whatever the hosted lineages do. -/
theorem AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY {c : Composed}
    (h : CStepStar composedInitialState c) :
    Swarm.runningUnitCount c.board ≤ c.board.maxConcurrency :=
  (cSwarmInv_reachable h
    (show Swarm.SwarmInv composedInitialState.board from Swarm.SwarmInv_initial)).2

/-- **AR-SWARM-COMPOSE (a), mode exclusivity.** No composed event activates
Teamwork: if the board starts with `teamworkActive = false`, it stays false
along the whole trace. (`inner` events do not touch the board; `swarm` and
`dispatchLineage` steps are Swarm steps, covered by `Swarm.SwarmModeExclusivity`.) -/
theorem AR_SWARM_COMPOSE_MODE_EXCLUSIVITY {c₀ cₙ : Composed} (h : CStepStar c₀ cₙ)
    (htw : c₀.board.orchestrator.teamworkActive = false) :
    cₙ.board.orchestrator.teamworkActive = false := by
  revert htw
  induction h with
  | refl _ => intro htw; exact htw
  | @tail c₁ c₂ c₃ e h₁ h₂ ih =>
      intro htw
      cases e with
      | swarm se =>
          obtain ⟨hstep, _⟩ := h₁
          exact ih (Swarm.SwarmModeExclusivity c₁.board c₂.board se hstep htw)
      | dispatchLineage tag lin =>
          obtain ⟨hg, hb, _⟩ := h₁
          have hstep : Swarm.step c₁.board (.DispatchUnits [lineageUnitId tag])
              (Swarm.dispatchUnitsEffect c₁.board [lineageUnitId tag]) := ⟨hg, rfl⟩
          have h2 : c₂.board.orchestrator.teamworkActive = false := by
            rw [hb]
            exact Swarm.SwarmModeExclusivity c₁.board _ _ hstep htw
          exact ih h2
      | inner idx ie =>
          obtain ⟨hb, _⟩ := h₁
          have h2 : c₂.board.orchestrator.teamworkActive = false := by
            rw [hb]
            exact htw
          exact ih h2

/-- A Swarm event never touches the lineage list (payload-opacity, stated
directly from `cStep`). -/
theorem cStep_swarm_lineages_eq {c c' : Composed} {se : Swarm.Event}
    (h : cStep c (.swarm se) c') : c'.lineages = c.lineages := h.2

/-- An inner event never touches the board (inner/outer isolation). -/
theorem cStep_inner_board_eq {c c' : Composed} {idx : Nat} {ie : Event}
    (h : cStep c (.inner idx ie) c') : c'.board = c.board := h.1

/-! ## (b) Done-metric equality -/

/-- The metric payload a lineage reports when its unit goes Done: the derived
best metric of the lineage's final state (OMP anchor: `state.ts:56-70`
`findBestKeptMetric` — the collect layer reads exactly this per unit). -/
def doneMetricPayload (s : State) : Option Int := bestMetric s

/-- The opaque payload STRING a Done lineage unit carries (ENCODING note: the
Go wiring would store this behind the unit id; the swarm layer never parses
it). -/
def lineagePayloadString (s : State) : String :=
  match bestMetric s with
  | none => "none"
  | some m => toString m

/-- **AR-SWARM-COMPOSE (b), done-metric equality.** When a lineage's
step-trace ends with a Done/unit-complete state, the metric payload the Done
unit reports equals the direction-aware fold over the lineage's kept runs'
parsed metrics — the AR-BEST-METRIC fold.

OMP anchor: `state.ts:56-70` (findBestKeptMetric), `results-data.ts:15,:30`.

Strategy: the payload is `bestMetric` by definition; the fold form is exactly
A3's `AR_BEST_METRIC` at the reachable endpoint. -/
theorem AR_SWARM_COMPOSE_DONE_METRIC {b : State} (h : StepStar autoresearchInitialState b) :
    doneMetricPayload b = bestMetric b ∧
    doneMetricPayload b =
      bestMetricOf b.metricDirection
        ((keptRuns b).map (fun r =>
          match r.parsedMetric with
          | some m => m
          | none => 0)) :=
  ⟨rfl, AR_BEST_METRIC h⟩

/-- **AR-SWARM-COMPOSE (b), payload-string pin.** The opaque payload string a
Done unit carries is determined by the AR-BEST-METRIC fold: encoding the
consumer fold and encoding `bestMetric` give the same string. -/
theorem AR_SWARM_COMPOSE_PAYLOAD_STRING {b : State}
    (h : StepStar autoresearchInitialState b) :
    lineagePayloadString b =
      match bestMetricOf b.metricDirection
          ((keptRuns b).map (fun r =>
            match r.parsedMetric with
            | some m => m
            | none => 0)) with
      | none => "none"
      | some m => toString m := by
  show (match bestMetric b with
        | none => "none"
        | some m => toString m) = _
  rw [AR_BEST_METRIC h]
  rfl

/-! ## (c) Per-lineage cap intact -/

/-- Inner events never change the board: the lineage's trace is independent
of the swarm board it is hosted on. -/
theorem CInnerStar_board_eq {idx : Nat} {c₁ c₃ : Composed}
    (h : CInnerStar idx c₁ c₃) : c₁.board = c₃.board := by
  induction h with
  | refl _ => rfl
  | @tail c₁ c₂ c₃ e h₁ h₂ ih =>
      obtain ⟨hbd, _⟩ := h₁
      exact hbd.symm.trans ih

/-- The lineage at index `idx` traces by its own `Autoresearch.StepStar`
along any inner-only trace: being a unit imposes no constraint on the inner
protocol — the inner `StepStar` is independent. -/
theorem CInnerStar_lineage_step {idx : Nat} {c₁ c₃ : Composed}
    (h : CInnerStar idx c₁ c₃) :
    ∀ {a b : State}, getNth c₁.lineages idx = some a →
      getNth c₃.lineages idx = some b → StepStar a b := by
  induction h with
  | refl _ =>
      intro a b ha hb
      rw [ha] at hb
      have hab : a = b := Option.some.inj hb
      rw [hab]
      exact StepStar.refl b
  | @tail c₁ c₂ c₃ e h₁ h₂ ih =>
      intro a b ha hb
      obtain ⟨_, lin, lin', hstep, hget, hupd⟩ := h₁
      have hlin : lin = a := Option.some.inj (hget.symm.trans ha)
      have ha2 : getNth c₂.lineages idx = some lin' := by
        rw [hupd]
        exact getNth_updNth idx hget
      have hrest : StepStar lin' b := ih ha2 hb
      rw [← hlin]
      exact StepStar.tail hstep hrest

/-- **AR-SWARM-COMPOSE (c), per-lineage cap intact.** The lineage's internal
AR-CAP-BOUNDED log-gate property is unaffected by being a swarm unit: along
any inner-only trace of the lineage at index `idx`, the log-gate property
(`logGateHolds`, A3's AR-CAP-BOUNDED form) that holds of the start state holds
of the end state.

OMP anchor: `log-experiment.ts:213-224` (cap check at log time); the log-gate
restatement is forced by cap re-supply (A2/A3 board notes N16/N30 — the
unconditional per-segment bound is unprovable).

Strategy: `CInnerStar_lineage_step` projects the inner trace to an
`Autoresearch.StepStar` on the lineage's own states; A3's `AR_CAP_BOUNDED`
applies verbatim. The board component never enters the statement — the cap is
a property of the lineage alone, and swarm events cannot step it
(`cStep_swarm_lineages_eq`). -/
theorem AR_SWARM_COMPOSE_CAP_INTACT {idx : Nat} {c₁ c₃ : Composed}
    (h : CInnerStar idx c₁ c₃) {a b : State}
    (ha : getNth c₁.lineages idx = some a) (hb : getNth c₃.lineages idx = some b) :
    logGateHolds a → logGateHolds b :=
  fun hg => AR_CAP_BOUNDED (CInnerStar_lineage_step h ha hb) hg

/-! ## Sanity demos -/

/- A tiny composed trace: start the board, dispatch two lineage units (each
with a fresh inner lineage), advance lineage 0 one inner step, dispatch
lineage unit "a" to a worker, and complete it Done. The board follows the
Swarm happy-path shape; the lineages move only via `inner` events. -/

def cc1 : Composed := ⟨Swarm.startSwarmEffect Swarm.swarmInitialState "compose demo" 2 2, []⟩
example : cStep composedInitialState (CEvent.swarm (.StartSwarm "compose demo" 2 2)) cc1 :=
  ⟨⟨by decide, rfl⟩, rfl⟩

def cc2 : Composed := ⟨Swarm.dispatchUnitsEffect cc1.board [lineageUnitId "a"], [happyS0]⟩
example : cStep cc1 (CEvent.dispatchLineage "a" happyS0) cc2 := ⟨by decide, rfl, rfl⟩

def cc3 : Composed :=
  ⟨Swarm.dispatchUnitsEffect cc2.board [lineageUnitId "b"], [happyS0, happyS0]⟩
example : cStep cc2 (CEvent.dispatchLineage "b" happyS0) cc3 := ⟨by decide, rfl, rfl⟩

/-- Inner step: lineage 0 goes happyS0 -> happyS1 (StartAutoresearch); the
board is untouched. -/
def cc4 : Composed := ⟨cc3.board, [happyS1, happyS0]⟩
example : cStep cc3 (CEvent.inner 0 (.StartAutoresearch "minimize val_bpb")) cc4 :=
  ⟨rfl, happyS0, happyS1, ⟨by decide, rfl⟩, by rfl, rfl⟩

def cc5 : Composed := ⟨Swarm.dispatchUnitEffect cc4.board (lineageUnitId "a") "w-a",
    [happyS1, happyS0]⟩
example : cStep cc4 (CEvent.swarm (.DispatchUnit (lineageUnitId "a") "w-a")) cc5 :=
  ⟨⟨by decide, rfl⟩, rfl⟩

def cc6 : Composed := ⟨Swarm.unitDoneEffect cc5.board (lineageUnitId "a") "w-a",
    [happyS1, happyS0]⟩
example : cStep cc5 (CEvent.swarm (.UnitFinish (lineageUnitId "a") "w-a" .Done)) cc6 :=
  ⟨⟨by decide, rfl⟩, rfl⟩

/-- The full demo trace as a `CStepStar`. Each leg is a `have` with a concrete
ascribed type: nested anonymous-constructor proofs elaborate against
metavariable-typed goals otherwise (decide/rfl then see the wrong state). -/
theorem traceCompose : CStepStar composedInitialState cc6 := by
  have h1 : cStep composedInitialState (CEvent.swarm (.StartSwarm "compose demo" 2 2)) cc1 :=
    ⟨⟨by decide, rfl⟩, rfl⟩
  have h2 : cStep cc1 (CEvent.dispatchLineage "a" happyS0) cc2 := ⟨by decide, rfl, rfl⟩
  have h3 : cStep cc2 (CEvent.dispatchLineage "b" happyS0) cc3 := ⟨by decide, rfl, rfl⟩
  have h4 : cStep cc3 (CEvent.inner 0 (.StartAutoresearch "minimize val_bpb")) cc4 :=
    ⟨rfl, happyS0, happyS1, ⟨by decide, rfl⟩, by rfl, rfl⟩
  have h5 : cStep cc4 (CEvent.swarm (.DispatchUnit (lineageUnitId "a") "w-a")) cc5 :=
    ⟨⟨by decide, rfl⟩, rfl⟩
  have h6 : cStep cc5 (CEvent.swarm (.UnitFinish (lineageUnitId "a") "w-a" .Done)) cc6 :=
    ⟨⟨by decide, rfl⟩, rfl⟩
  exact CStepStar.tail h1 (CStepStar.tail h2
    (CStepStar.tail h3 (CStepStar.tail h4
      (CStepStar.tail h5 (CStepStar.tail h6 (CStepStar.refl cc6))))))

-- (a) instantiations on the demo trace.
example : Swarm.noDupUnitIds cc6.board = true := AR_SWARM_COMPOSE_UNIQUE_IDS traceCompose
example : Swarm.runningUnitCount cc6.board ≤ cc6.board.maxConcurrency :=
  AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY traceCompose
example : cc6.board.orchestrator.teamworkActive = false :=
  AR_SWARM_COMPOSE_MODE_EXCLUSIVITY traceCompose (by decide)

/-- An inner-only trace at index 0: cc3 -> cc4 (one StartAutoresearch inner
step). -/
theorem traceInner : CInnerStar 0 cc3 cc4 := by
  have h4 : cStep cc3 (CEvent.inner 0 (.StartAutoresearch "minimize val_bpb")) cc4 :=
    ⟨rfl, happyS0, happyS1, ⟨by decide, rfl⟩, by rfl, rfl⟩
  exact CInnerStar.tail (e := .StartAutoresearch "minimize val_bpb") h4 (CInnerStar.refl cc4)

-- (c) instantiations: the board is unchanged and the inner trace projects to
-- a real Autoresearch StepStar; the cap log-gate survives unit-hood.
example : cc3.board = cc4.board := CInnerStar_board_eq traceInner
example : StepStar happyS0 happyS1 := CInnerStar_lineage_step traceInner (by rfl) (by rfl)
example : logGateHolds happyS0 → logGateHolds happyS1 :=
  AR_SWARM_COMPOSE_CAP_INTACT traceInner (by rfl) (by rfl)

/-- (b) instantiations: the happy path of Model.lean is a reachable lineage;
its Done payload is the best kept metric (110, direction Lower). -/
example : doneMetricPayload happyS11 = some 110 := by
  show bestMetric happyS11 = some 110
  rw [AR_BEST_METRIC traceHappy]
  decide
example : lineagePayloadString happyS11 = "110" := by decide
example : doneMetricPayload happyS5 = some 120 ∧
    doneMetricPayload happyS5 =
      bestMetricOf happyS5.metricDirection
        ((keptRuns happyS5).map (fun r =>
          match r.parsedMetric with
          | some m => m
          | none => 0)) :=
  AR_SWARM_COMPOSE_DONE_METRIC
    (StepStar_trans traceHappyInit traceHappyMid)

#eval s!"composed board after dispatch+done: {Swarm.boardSummary cc6.board}"
#eval s!"lineage 0 inner state: {arSummary happyS1}"
#eval s!"done payload of happyS5 (one kept run, metric 120): {doneMetricPayload happyS5}"
#eval s!"done payload string of happyS11: {lineagePayloadString happyS11}"

/-! ### PayloadOpacity: the six Swarm protocol theorems apply VERBATIM to the
board component of composed states (they are statements about Swarm.State
only; the lineage content is not part of it). Each is instantiated on a
concrete composed board built from the demo trace above. -/

/-- Finish the demo board: complete the second lineage unit, then record the
auditor verdict Pass (synthesis-ready). -/
def compFin1 : Swarm.State := Swarm.dispatchUnitEffect cc6.board (lineageUnitId "b") "w-b"
def compFin2 : Swarm.State := Swarm.unitDoneEffect compFin1 (lineageUnitId "b") "w-b"
def compFin3 : Swarm.State :=
  Swarm.recordAuditorVerdictEffect compFin2 Swarm.AuditorVerdict.Pass

/-- SwarmNoOrphanedUnits on a composed board: synthesis accepted only when
every lineage unit is terminal. -/
example : Swarm.pendingUnitCount compFin3 = 0 ∧ Swarm.runningUnitCount compFin3 = 0 :=
  Swarm.SwarmNoOrphanedUnits compFin3 (Swarm.synthesizeEffect compFin3) ⟨by decide, rfl⟩

/-- SwarmAuditorBeforeSynthesis on a composed board: the Done lineage units'
opaque payloads do not affect the auditor gate. -/
example : compFin3.auditorPassed = some Swarm.AuditorVerdict.Pass :=
  Swarm.SwarmAuditorBeforeSynthesis compFin3 (Swarm.synthesizeEffect compFin3) ⟨by decide, rfl⟩

/-- SwarmFailedUnitsBlockCollect on a composed board: a failed lineage unit
blocks finalization regardless of the other unit's payload. -/
def compFail1 : Swarm.State := Swarm.dispatchUnitEffect cc6.board (lineageUnitId "b") "w-b"
def compFail2 : Swarm.State := Swarm.unitFailEffect compFail1 (lineageUnitId "b") "w-b"
example : ∀ s', ¬ Swarm.step compFail2 .SynthesizeSwarm s' :=
  fun s' => Swarm.SwarmFailedUnitsBlockCollect compFail2 s' (by decide)

/-- SwarmRetryNoDuplicate on a composed board: retry requeues the SAME opaque
lineage handle in place. -/
example : (Swarm.retryUnitEffect compFail2 (lineageUnitId "b")).units.map Swarm.SwarmUnit.id =
      compFail2.units.map Swarm.SwarmUnit.id ∧
    (Swarm.findUnit compFail2 (lineageUnitId "b")).map Swarm.SwarmUnit.status =
      some Swarm.UnitStatus.Failed :=
  Swarm.SwarmRetryNoDuplicate compFail2
    (Swarm.retryUnitEffect compFail2 (lineageUnitId "b")) (lineageUnitId "b")
    ⟨by decide, rfl⟩

/-- SwarmModeExclusivity on a composed board step. -/
example : cc5.board.orchestrator.teamworkActive = false :=
  Swarm.SwarmModeExclusivity cc4.board cc5.board
    (.DispatchUnit (lineageUnitId "a") "w-a") (⟨by decide, rfl⟩) (by decide)

-- SwarmBoundedConcurrency's content on a composed board is
-- AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY (the composed trace is not a Swarm
-- StepStar from `swarmInitialState`, so the Swarm-level theorem is lifted
-- instead of applied directly — the invariant it proves is the same).
#eval s!"composed board summary: {Swarm.boardSummary compFin3}"
#eval s!"lineage unit statuses: {match Swarm.unitStatusOf compFin3 (lineageUnitId "a") with | some s => toString s | none => "-"}, {match Swarm.unitStatusOf compFin3 (lineageUnitId "b") with | some s => toString s | none => "-"}"

end Autoresearch