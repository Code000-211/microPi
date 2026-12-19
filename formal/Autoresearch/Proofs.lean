import Autoresearch.Model
import Autoresearch.Invariants

/-!
# AR-* preservation theorems over multi-step traces

This slice lifts the single-step (`step`) invariants of `Autoresearch/Invariants.lean`
(A2) over the multi-step relation `StepStar` (tail-first induction), closing milestone
A3 of the /autoresearch formalization. The theorem names are the AR-* ids from the plan's
theorem table, upper-cased; each doc comment cites the id, the OMP anchor (A0 anchor
table), and the proof strategy.

Theorem map (id : statement : key lemma chain):

- AR-ONE-PENDING : at most one Pending run in any reachable state
  : `atMostOnePending_of_step` (A2), tail-first induction.
  OMP: `coding/orchestrator/run-experiment.ts:76-82` (refuse while one pending),
  `storage.ts:505-522` (countPending).
- AR-LOG-ONCE : a Logged run's record is terminal — every step preserves `findRun`
  : `logged_stage_of_step` (A2).
  OMP: `coding/orchestrator/log-experiment.ts:160-183` (markRunLogged writes the
  Logged record once; later steps only rewrite other runs or leave runs alone).
- AR-KEEP-CLEAN : every keep-logged run has `exitCode = some 0` and a parsed metric
  : `logExperimentGuard_keep_clean` (A2) + AR-LOG-ONCE-style findRun stability,
  via a bundled induction carrying `noDupRunIds ∧ keepRunsClean`.
  OMP: `log-experiment.ts:96,:154-158` — the guard "records, not gates": a keep log
  is only accepted for a clean Completed run, and that record is terminal.
- AR-CAP-BOUNDED (LOG-GATE FORM) : the guard-satisfied-log-implies-under-cap property
  holds at every reachable state, scoped to the logged run's own segment
  : `logExperimentGuard_cap` + `logExperimentGuard_findRun` (A2), lifted over
  `StepStar`.
  OMP: `log-experiment.ts:213-224` (cap check), `init-experiment.ts:52-56,:105-112`
  (re-supplying a smaller cap keeps the recorded count).
  NOTE: the unconditional bound `segmentLoggedCount s < cap` is known-unprovable:
  capS7 in `Model.lean` re-inits with a smaller cap and preserves count 2 > cap 1.
  The provable form is the log-gate: every guard-satisfied LogExperiment happens
  while the count of the run's own segment is strictly below the cap.
- AR-RESUME-ARMED : ContinueLoop steps occur only when `armedResume` is true, and an
  unarmed state can only become armed via an arming event
  : `continueLoopGuard_armed`, `armedResume_of_step` (A2).
  OMP: `coding/orchestrator/index.ts:254-266` (resume gate); arming lines in
  init-experiment/run-experiment/log-experiment.
- AR-NUDGE-BOUNDED : `nudgeCount` never exceeds `maxAutoresearchNudges`
  : `nudgeCount_le_of_step` (A2).
  OMP: µPi addition (bounded-nudge analog of `coding/subagents/swarm.go:79`).
- AR-BASELINE-STABLE : the baseline changes only via a NewSegment step
  : `baseline_of_step` (A2), tail-first induction with a disjunction that makes the
  statement fully inductive.
  OMP: `coding/orchestrator/storage.ts:414-419` (bumpSegment), note 8 single writer.
- AR-MODE-EXCLUSIVITY / AR-MODE-EXCLUSIVITY-START : a StartAutoresearch step never
  lands while another mode flag is active, and the flags stay off along any trace
  : `startAutoresearchGuard_facts`, `noOtherMode_of_step` (A2).
  OMP: doc "Activation" (restrictToolNames), `coding/subagents/state.go:337-356`
  (deactivateOtherModes).
- AR-BRANCH-SCOPED-CLEAR : along a trace whose ClearAutoresearch events all target
  `branch`, sessions of other branches are never closed or reset
  : `clear_preserves_other_sessions`, `hasOpenSessionOn_clear_ne` (A2), over a
  branch-scoped trace relation `ClearScopedTo`.
  OMP: `index.ts:401-402` + `storage.ts:287-293` (D2 branch scoping).
- AR-BEST-METRIC : the derived best metric equals the direction-aware fold over kept
  runs' parsed metrics at any reachable state
  : `AR-KEEP-CLEAN` (every kept run parsed a metric) + the list identity
  `keptMetrics_eq_map`.
  OMP: `coding/orchestrator/state.ts:56-70` (findBestKeptMetric),
  `results-data.ts:15,:30`.
- AR-ESCALATION-SURVEYED : an `Escalate` step taken from a state at plateau carries at
  least one candidate direction — the escalation is a surveyed map of next directions,
  not a bare question
  : `escalateGuard` facts (`Model.lean`), guard-local over a single step.
  OMP: µPi addition (plan note 16, tenet 4); `escalateGuard` (`Model.lean`).
- AR-PLATEAU-LEDGER_LOCAL : `plateauStreak` is a ledger-derived signal: every event leaves
  it unchanged except `NewSegment` (the segment bump empties the per-segment `Logged`
  filter, resetting the streak to 0) and `LogExperiment` (the keep-reset insertion fold
  over the reversed ledger)
  : `plateauStreak_congr_of_filter`, `logExperimentGuard_findRun`,
  `runCompleteGuard_findRun`, `filter_length_le_one_of_noDupRunIds`; hypotheses
  `runsInCurrentSegment` and `noDupRunIds` are the model's standing ledger invariants.
  OMP: plan note 16 (M3 edge kept explicit: `logStatus = none` is not a keep).
- AR-KEEP-JUSTIFIED : a `keep` passing the extended log gate is justified — no prior kept
  run with a parsed metric, or the logged run strictly improves the direction-aware best,
  or the event carries a justification
  : `logExperimentGuard` facts + `keepJustificationOK`, guard-local (the justification is
  event-local; the effect does not persist it).
  OMP: plan note 17 (L2 keep-gate justification fragment); `keepJustificationOK` (`Model.lean`).

Strategy notes. The multi-step theorems are proved by tail-first induction on `StepStar`
(`induction h` with `| refl` and `| tail h₁ h₂ ih`), exactly the pattern of
`Swarm/Proofs.lean`. Where the induction needs the middle state of a `tail` step
(named explicitly via `| @tail s₁ s₂ s₃ e h₁ h₂ ih =>`), that is noted per theorem.
Hypotheses about the trace endpoints that the induction must generalize are reverted
first. The demo traces (`traceHappy` and friends below) are proved once from
`Model.lean`'s guard-satisfied `step` examples and reused by every sanity check.
No admitted proofs and no new axioms are used anywhere in this file.
-/

namespace Autoresearch

/-! ## Helpers -/

/-- Two runs of a `noDupRunIds` list with equal ids are equal. Needed in the
LogExperiment case of `keepRunsClean_of_step`, where the guarded run `r0` (found by
`findRun`) and the run `x` the effect matched must be identified. -/
theorem eq_of_nodup_id {L : List Run} (hn : List.Nodup (L.map Run.id)) {x y : Run}
    (hx : x ∈ L) (hy : y ∈ L) (hxy : x.id = y.id) : x = y := by
  -- The membership arguments vary with the induction, so the list is introduced
  -- first and the statement quantified over `x y` explicitly (`generalizing` on
  -- implicit theorem binders does not fire in this toolchain).
  have hmain : ∀ (L : List Run), List.Nodup (L.map Run.id) →
      ∀ {x y : Run}, x ∈ L → y ∈ L → x.id = y.id → x = y := by
    intro L
    induction L with
    | nil => intro _ x y hx _ _; exact absurd hx (List.not_mem_nil (a := x))
    | cons z zs ih =>
        intro hn x y hx hy hxy
        have hmap : (z :: zs).map Run.id = z.id :: zs.map Run.id := by simp
        have hnod : List.Nodup (z.id :: zs.map Run.id) := by rw [← hmap]; exact hn
        obtain ⟨hznot, _⟩ := List.nodup_cons.mp hnod
        rcases List.mem_cons.mp hx with hxz | hxzs
        · rcases List.mem_cons.mp hy with hyz | hyzs
          · rw [hxz, hyz]
          · exfalso
            exact hznot (List.mem_map.mpr ⟨y, hyzs, (hxz ▸ hxy).symm⟩)
        · rcases List.mem_cons.mp hy with hyz | hyzs
          · exfalso
            exact hznot (List.mem_map.mpr ⟨x, hxzs, hyz ▸ hxy⟩)
          · exact ih ((List.nodup_cons.mp hnod).2) hxzs hyzs hxy
  exact hmain L hn hx hy hxy

/-- Bool case split used where a guard hypothesis forces a Bool field to `true`. -/
theorem bool_cases (b : Bool) : b = true ∨ b = false := by cases b <;> simp

/-- Trace concatenation for `StepStar`: tail-first `StepStar` composes by induction
on the first trace (the second trace is reverted so the induction motive is the full
implication). Used to assemble the demo traces from their legs. -/
theorem StepStar_trans {a b c : State} (h₁ : StepStar a b) (h₂ : StepStar b c) :
    StepStar a c := by
  revert h₂
  induction h₁ with
  | refl _ => intro h₂; exact h₂
  | @tail s₁ s₂ s₃ e hstep hrest ih => intro h₂; exact StepStar.tail hstep (ih h₂)

/-! ## Reachability traces (proved once from Model's guard-satisfied steps, reused
by every sanity check below) -/

/-- The first two steps of the happy path (StartAutoresearch, InitExperiment). -/
theorem traceHappyInit : StepStar happyS0 happyS2 :=
  StepStar.tail (e := .StartAutoresearch "minimize val_bpb") ⟨by decide, rfl⟩
    (StepStar.tail (e := .InitExperiment .Lower (some 5)) ⟨by decide, rfl⟩
      (StepStar.refl happyS2))

/-- The first experiment leg of the happy path (RunExperiment r1, RunComplete r1,
LogExperiment r1 keep). -/
theorem traceHappyMid : StepStar happyS2 happyS5 :=
  StepStar.tail (e := .RunExperiment "r1") ⟨by decide, rfl⟩
    (StepStar.tail (e := .RunComplete "r1" 0 (some 120)) ⟨by decide, rfl⟩
      (StepStar.tail (e := .LogExperiment "r1" .keep) ⟨by decide, rfl⟩
        (StepStar.refl happyS5)))

/-- The second leg of the happy path: nudge, notes, second experiment, stop. -/
theorem traceHappyTail : StepStar happyS5 happyS11 :=
  StepStar.tail (e := .ContinueLoop) ⟨by decide, rfl⟩
    (StepStar.tail (e := .UpdateNotes "try weight decay 0.1") ⟨by decide, rfl⟩
      (StepStar.tail (e := .RunExperiment "r2") ⟨by decide, rfl⟩
        (StepStar.tail (e := .RunComplete "r2" 0 (some 110)) ⟨by decide, rfl⟩
          (StepStar.tail (e := .LogExperiment "r2" .keep) ⟨by decide, rfl⟩
            (StepStar.tail (e := .StopAutoresearch) ⟨by decide, rfl⟩
              (StepStar.refl happyS11))))))

/-- The full happy-path trace of `Model.lean` (11 steps), assembled from the legs. -/
theorem traceHappy : StepStar happyS0 happyS11 :=
  StepStar_trans traceHappyInit (StepStar_trans traceHappyMid traceHappyTail)

/-- The NewSegment step of the baseline demo. -/
theorem traceSeg : StepStar happyS10 segS1 :=
  StepStar.tail (e := .NewSegment "base123") ⟨by decide, rfl⟩
    (StepStar.refl segS1)

/-- The cap-demo trace: two runs logged in segment 0 under cap 2 (matches
`Model.lean`'s capS2..capS7 exactly, including the discard statuses). -/
theorem traceCap : StepStar capS1 capS7 :=
  StepStar.tail (e := .RunExperiment "r1") ⟨by decide, rfl⟩
    (StepStar.tail (e := .RunComplete "r1" 0 (some 10)) ⟨by decide, rfl⟩
      (StepStar.tail (e := .LogExperiment "r1" .discard) ⟨by decide, rfl⟩
        (StepStar.tail (e := .RunExperiment "r2") ⟨by decide, rfl⟩
          (StepStar.tail (e := .RunComplete "r2" 0 (some 9)) ⟨by decide, rfl⟩
            (StepStar.tail (e := .LogExperiment "r2" .discard) ⟨by decide, rfl⟩
              (StepStar.refl capS7))))))

/-! ## AR-ONE-PENDING -/

/-- **AR-ONE-PENDING.** At most one Pending run in any state reachable from the
initial state (in fact from any start state).

OMP anchor: `coding/orchestrator/run-experiment.ts:76-82` refuses a new experiment
while a Pending run exists; `storage.ts:505-522` counts pending runs.

Strategy: lift A2's `atMostOnePending_of_step` by tail-first induction on `StepStar`.
The initial state has no runs, so `pendingRunCount = 0 ≤ 1` by `decide`. -/
theorem onePending_reachable {a b : State} (h : StepStar a b)
    (hinv : atMostOnePending a) : atMostOnePending b := by
  induction h with
  | refl _ => exact hinv
  | tail h₁ h₂ ih => exact ih (atMostOnePending_of_step h₁ hinv)

theorem AR_ONE_PENDING {b : State} (h : StepStar autoresearchInitialState b) :
    atMostOnePending b :=
  onePending_reachable h (by
    show pendingRunCount autoresearchInitialState ≤ 1
    decide)

-- Sanity: the happy path never holds two Pending runs; the demo trace ends with
-- two Completed (not Pending) runs, so the count is 0.
example : atMostOnePending happyS11 := AR_ONE_PENDING traceHappy
#eval pendingRunCount happyS11

/-! ## AR-LOG-ONCE -/

/-- **AR-LOG-ONCE.** A Logged run's record is terminal: if `findRun a id = some r`
with `r.stage = .Logged` at the start of a trace, the same record is found at the
end.

OMP anchor: `coding/orchestrator/log-experiment.ts:160-183` (`markRunLogged`) writes
the Logged record once; no later step rewrites a Logged run.

Strategy: tail-first induction on `StepStar`, stepping with A2's
`logged_stage_of_step`, which shows a single step preserves the Logged record. -/
theorem AR_LOG_ONCE {a b : State} (h : StepStar a b) {id : String} {r : Run}
    (hr : findRun a id = some r) (hstage : r.stage = .Logged) :
    findRun b id = some r := by
  induction h with
  | refl _ => exact hr
  | tail h₁ h₂ ih => exact ih (logged_stage_of_step h₁ id r hr hstage)

-- Sanity: r1 is Logged from happyS5 on; the remaining trace (ContinueLoop ... Stop)
-- preserves the exact record, including the keep status written by the log step.
example : findRun happyS11 "r1" =
    some ({ id := "r1", segment := 0, stage := .Logged, exitCode := some 0,
            parsedMetric := some 120, logStatus := some .keep } : Run) :=
  AR_LOG_ONCE traceHappyTail (id := "r1") rfl rfl
#eval findRun happyS11 "r1"

/-! ## AR-KEEP-CLEAN -/

/-- A state is *keep-clean* when every keep-logged run in its `runs` list has a
successful exit code and a parsed metric. This is the reachability closure of the
LogExperiment guard's "records, not gates" contract. -/
def keepRunsClean (s : State) : Prop :=
  ∀ r ∈ s.runs, r.stage = .Logged → r.logStatus = some .keep →
    r.exitCode = some 0 ∧ r.parsedMetric ≠ none

theorem noDupRunIds_initial : noDupRunIds autoresearchInitialState := by
  show List.Nodup (autoresearchInitialState.runs.map Run.id)
  have hr : autoresearchInitialState.runs = [] := rfl
  rw [hr]
  exact List.nodup_nil

theorem keepRunsClean_initial : keepRunsClean autoresearchInitialState :=
  fun r hr => absurd hr (List.not_mem_nil (a := r))

/-- One step from a keep-clean, dup-free state stays keep-clean. Case analysis on
the 11 events: runs-unchanged events are definitional; Init keeps a sub-list of the
old runs; RunExperiment only appends a Pending run (never Logged); RunComplete and
LogExperiment rewrite exactly one run, which is either Completed (contradicting the
Logged premise) or carries the guard's clean-record evidence. -/
theorem keepRunsClean_of_step {s s' : State} {e : Event} (h : step s e s')
    (hn : noDupRunIds s) (hk : keepRunsClean s) : keepRunsClean s' := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hr : (initExperimentEffect s dir cap).runs =
          s.runs.filter (fun r => r.stage != .Pending) := by
        simp only [initExperimentEffect]
        split <;> rfl
      intro r hrM hst hkeep
      rw [hr] at hrM
      exact hk r ((List.mem_filter.mp hrM).1) hst hkeep
  | NewSegment base =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | RunExperiment runId =>
      obtain ⟨_, rfl⟩ := h
      intro r hrM hst hkeep
      rcases List.mem_append.mp hrM with hL | hR
      · exact hk r hL hst hkeep
      · have hrw : r = ({ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none } : Run) :=
          List.mem_singleton.mp hR
        rw [hrw] at hst
        exact RunStage.noConfusion hst
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨_, rfl⟩ := h
      intro r hrM hst hkeep
      have hmap : (runCompleteEffect s runId exitCode parsedMetric).runs =
          s.runs.map (selRun runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })) :=
        setRun_runs s runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
      rw [hmap] at hrM
      obtain ⟨x, hx, hrx⟩ := List.mem_map.mp hrM
      by_cases hmatch : x.id == runId
      · have hsel : selRun runId (fun y => { y with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }) x = { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric } := by
          simp only [selRun]
          exact ite_eq_left hmatch
        rw [← hrx, hsel] at hst
        exact RunStage.noConfusion hst
      · have hsel : selRun runId (fun y => { y with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }) x = x := by
          simp only [selRun]
          exact ite_eq_right hmatch
        rw [← hrx, hsel] at hst hkeep
        rw [← hrx, hsel]
        exact hk x hx hst hkeep
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨hg, rfl⟩ := h
      obtain ⟨r0, hr0, _⟩ := logExperimentGuard_findRun hg
      intro r hrM hst hkeep
      have hmap : (logExperimentEffect s runId status).runs =
          s.runs.map (selRun runId (fun x => { x with stage := .Logged, logStatus := some status })) :=
        setRun_runs s runId (fun x => { x with stage := .Logged, logStatus := some status })
      rw [hmap] at hrM
      obtain ⟨x, hx, hrx⟩ := List.mem_map.mp hrM
      by_cases hmatch : x.id == runId
      · -- The effect matched run `x`; the guard matched run `r0`. Both carry id
        -- `runId`, so `noDupRunIds` identifies them.
        have hxid : x.id = runId := LawfulBEq.eq_of_beq hmatch
        obtain ⟨hrp, _, _, hsplit, _⟩ := List.find?_eq_some_iff_append.mp hr0
        have hr0id : r0.id = runId := LawfulBEq.eq_of_beq hrp
        have hr0mem : r0 ∈ s.runs := by
          rw [hsplit]
          exact List.mem_append.mpr (Or.inr List.mem_cons_self)
        have hxr0 : x = r0 := eq_of_nodup_id hn hx hr0mem (hxid.trans hr0id.symm)
        rw [hxr0] at hmatch hrx
        have hsel : selRun runId (fun y => { y with stage := .Logged, logStatus := some status }) r0 = { r0 with stage := .Logged, logStatus := some status } := by
          simp only [selRun]
          exact ite_eq_left hmatch
        rw [← hrx, hsel] at hkeep
        rw [← hrx, hsel]
        have hstatus : status = .keep := by simpa using hkeep
        have hguard : logExperimentGuard s runId .keep justification judgeApproved = true := by
          rw [← hstatus]; exact hg
        obtain ⟨r1, hr1, _, _, hexit, hmet⟩ := logExperimentGuard_keep_clean hguard
        -- The guard's run `r1` and the effect's run `r0` are the same record.
        have hr10 : r1 = r0 := Option.some.inj (hr1.symm.trans hr0)
        exact hr10 ▸ ⟨hexit, hmet⟩
      · have hsel : selRun runId (fun y => { y with stage := .Logged, logStatus := some status }) x = x := by
          simp only [selRun]
          exact ite_eq_right hmatch
        rw [← hrx, hsel] at hst hkeep
        rw [← hrx, hsel]
        exact hk x hx hst hkeep
  | UpdateNotes text =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hr : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      intro r hrM hst hkeep
      rw [hr] at hrM
      exact hk r hrM hst hkeep
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      exact hk
  | BudgetExhausted =>
      obtain ⟨_, rfl⟩ := h
      exact hk

/-- **AR-KEEP-CLEAN.** In every state reachable from the initial state, every
keep-logged run has `exitCode = some 0` and a parsed metric.

OMP anchor: `coding/orchestrator/log-experiment.ts:96,:154-158` — the keep log is
accepted only for a clean Completed run ("records, not gates"), and AR-LOG-ONCE makes
that record terminal, so the evidence survives to every later state.

Strategy: bundle `noDupRunIds` with `keepRunsClean` and induct over `StepStar`
(`keepRunsClean_of_step` needs dup-freeness to identify the guarded run in the
LogExperiment case). Both predicates hold initially (no runs). -/
theorem AR_KEEP_CLEAN {b : State} (h : StepStar autoresearchInitialState b) :
    keepRunsClean b := by
  have hmain : ∀ {a c : State}, StepStar a c → noDupRunIds a → keepRunsClean a →
      keepRunsClean c := by
    intro a c hac
    induction hac with
    | refl _ => intro _ hk; exact hk
    | tail h₁ h₂ ih =>
        intro hn hk
        exact ih (noDupRunIds_of_step h₁ hn) (keepRunsClean_of_step h₁ hn hk)
  exact hmain h noDupRunIds_initial keepRunsClean_initial

-- Sanity: both kept runs of the happy path are clean at the end state.
example : ∀ r ∈ happyS11.runs, r.stage = .Logged → r.logStatus = some .keep →
    r.exitCode = some 0 ∧ r.parsedMetric ≠ none := AR_KEEP_CLEAN traceHappy
#eval happyS11.runs.map (fun r => (r.id, r.exitCode, r.parsedMetric))

/-! ## AR-CAP-BOUNDED (log-gate form) -/

/-- The log-gate property of a state, in two conjuncts:

1. every guard-satisfied LogExperiment happens while the segment's logged count is
   strictly below the cap, when a cap is set;
2. every guard-satisfied LogExperiment targets a Completed run of the state's own
   current segment (so the bounded count is the logged run's own segment count).

This is the provable form of AR-CAP-BOUNDED. The unconditional count bound
`segmentLoggedCount s < cap` is impossible: `Model.lean`'s `capS7` re-inits with a
smaller cap (`init-experiment.ts:105-112` re-supply path) and preserves count 2
under cap 1. -/
def logGateHolds (s : State) : Prop :=
  (∀ (runId : String) (status : LogStatus) (j : Option String) (ja : Bool) (cap : Nat),
      logExperimentGuard s runId status j ja = true → s.maxIterations = some cap →
        segmentLoggedCount s < cap) ∧
  (∀ (runId : String) (status : LogStatus) (j : Option String) (ja : Bool),
      logExperimentGuard s runId status j ja = true →
        ∃ r, findRun s runId = some r ∧ r.stage = .Completed ∧ r.segment = s.segment)

theorem logGateHolds_of_state (s : State) : logGateHolds s :=
  ⟨fun _ _ _ _ _cap hg hmax => logExperimentGuard_cap hg hmax,
   fun _ _ _ _ hg => logExperimentGuard_findRun hg⟩

/-- **AR-CAP-BOUNDED (log-gate form).** The log-gate property holds at every state
reachable along any trace.

OMP anchor: `coding/orchestrator/log-experiment.ts:213-224` (cap check at log time),
`init-experiment.ts:52-56,:105-112` (a re-supplied cap does not reset the count, so
only the gate form is provable).

Strategy: the gate is guard-local (both conjuncts are consequences of the guard
hypothesis alone, A2's `logExperimentGuard_cap` and `logExperimentGuard_findRun`),
so the lift over `StepStar` is a tail-first induction that re-establishes the gate at
each step via `logGateHolds_of_state`. Together with AR-KEEP-CLEAN this says: every
keep log that a trace records was guarded by cap, clean-record, and same-segment
checks at its own step. -/
theorem AR_CAP_BOUNDED {a b : State} (h : StepStar a b) :
    logGateHolds a → logGateHolds b := by
  induction h with
  | refl _ => intro hgate; exact hgate
  | @tail s₁ s₂ s₃ e h₁ h₂ ih => exact fun _ => ih (logGateHolds_of_state s₂)

theorem AR_CAP_BOUNDED_INITIAL {b : State} (h : StepStar autoresearchInitialState b) :
    logGateHolds b :=
  AR_CAP_BOUNDED h (logGateHolds_of_state autoresearchInitialState)

-- Sanity: along the cap demo trace (cap 2, two logged runs in segment 0) the gate
-- holds at the end state, with the count exactly at the cap.
example : logGateHolds capS7 :=
  AR_CAP_BOUNDED traceCap (logGateHolds_of_state capS1)
#eval segmentLoggedCount capS7

/-! ## AR-RESUME-ARMED -/

/-- **AR-RESUME-ARMED.** Two facts about `armedResume`:

1. (no fabricated work) a ContinueLoop step's guard requires `armedResume = true`:
   `continueLoopGuard_armed` (A2).
2. an unarmed state can only reach an armed state along the trace by passing
   through an arming event (InitExperiment, RunExperiment, RunComplete, LogExperiment).

OMP anchor: `coding/orchestrator/index.ts:254-266` (the resume gate only consumes an
armed resume); arming lines in init-experiment/run-experiment/log-experiment.

Strategy: conjunct 1 is the A2 guard extraction per state. Conjunct 2 is tail-first
induction on the trace `h`; the endpoint hypotheses are introduced per branch (the
induction generalizes the endpoints). The `tail` case names its middle state
explicitly (`| @tail s₁ s₂ s₃ e h₁ h₂ ih =>`) to case-split on `s₂.armedResume`: if
the step armed it, `armedResume_of_step` (A2) yields the arming-event disjunction;
if not, the induction hypothesis applies and the witness is prepended with the first
step. -/
theorem AR_RESUME_ARMED {a b : State} (h : StepStar a b) :
    (∀ (s : State), continueLoopGuard s = true → s.armedResume = true) ∧
    (a.armedResume = false → b.armedResume = true →
      ∃ (t₁ t₂ : State) (e : Event),
        StepStar a t₁ ∧ step t₁ e t₂ ∧ StepStar t₂ b ∧
        ((∃ goal, e = .StartAutoresearch goal) ∨
         (∃ dir cap, e = .InitExperiment dir cap) ∨
         (∃ runId, e = .RunExperiment runId) ∨
         (∃ runId ec pm, e = .RunComplete runId ec pm) ∨
         (∃ runId st j ja, e = .LogExperiment runId st j ja) ∨
         (∃ body, e = .UpdateNotes body))) := by
  constructor
  · intro s hs
    exact continueLoopGuard_armed hs
  · induction h with
    | refl s =>
        intro hna hbt
        rw [hbt] at hna
        exact absurd hna (by decide)
    | @tail s₁ s₂ s₃ e h₁ h₂ ih =>
        intro hna' hbt'
        rcases bool_cases s₂.armedResume with hs2 | hs2
        · obtain hor := armedResume_of_step h₁ hna' hs2
          exact ⟨s₁, s₂, e, StepStar.refl s₁, h₁, h₂, hor⟩
        · obtain ⟨t₁, t₂, e', hst1, hstep, hst2, harm⟩ := ih hs2 hbt'
          exact ⟨t₁, t₂, e', StepStar.tail h₁ hst1, hstep, hst2, harm⟩

-- Sanity: the resume guard is false on the unarmed stale state saS2 (so no
-- ContinueLoop step can be taken there), and conjunct 1 is the general guard fact.
example : continueLoopGuard saS2 = false := by decide
example : ∀ (s : State), continueLoopGuard s = true → s.armedResume = true :=
  (AR_RESUME_ARMED (StepStar.refl saS1)).1

-- Sanity: the happy path arms at its StartAutoresearch step; conjunct 2 exhibits
-- the arming event along the trace.
example : ∃ (t₁ t₂ : State) (e : Event),
    StepStar happyS0 t₁ ∧ step t₁ e t₂ ∧ StepStar t₂ happyS2 ∧
    ((∃ goal, e = .StartAutoresearch goal) ∨
     (∃ dir cap, e = .InitExperiment dir cap) ∨
     (∃ runId, e = .RunExperiment runId) ∨
     (∃ runId ec pm, e = .RunComplete runId ec pm) ∨
     (∃ runId st j ja, e = .LogExperiment runId st j ja) ∨
     (∃ body, e = .UpdateNotes body)) :=
  (AR_RESUME_ARMED traceHappyInit).2 (by decide) (by decide)
#eval happyS2.armedResume

/-! ## AR-NUDGE-BOUNDED -/

/-- **AR-NUDGE-BOUNDED.** The nudge count never exceeds `maxAutoresearchNudges`
along any trace.

OMP anchor: µPi addition — the bounded-nudge analog of `coding/subagents/swarm.go:79`
(bounded watchdog nudges).

Strategy: tail-first induction on `StepStar`, stepping with A2's
`nudgeCount_le_of_step`; the endpoint hypothesis is reverted so the induction motive
is the full implication. -/
theorem AR_NUDGE_BOUNDED {a b : State} (h : StepStar a b)
    (hn : a.nudgeCount ≤ maxAutoresearchNudges) :
    b.nudgeCount ≤ maxAutoresearchNudges := by
  revert hn
  induction h with
  | refl _ => intro hn; exact hn
  | tail h₁ h₂ ih => intro hn; exact ih (nudgeCount_le_of_step h₁ hn)

-- Sanity: the happy path (which nudges once, within the cap) stays within the cap.
example : happyS11.nudgeCount ≤ maxAutoresearchNudges :=
  AR_NUDGE_BOUNDED traceHappy (by decide)
#eval happyS11.nudgeCount

/-! ## AR-BASELINE-STABLE -/

/-- **AR-BASELINE-STABLE.** The baseline is stable along any trace except at NewSegment
steps: either it is unchanged end-to-end, or the trace passes through exactly one
step `step t₁ (.NewSegment base) t₂` that writes `t₂.baseline = some base` (with
`t₁.baseline ≠ t₂.baseline`).

OMP anchor: `coding/orchestrator/storage.ts:414-419` (`bumpSegment` is the only
writer of the baseline), note 8 (single writer).

Strategy: tail-first induction on `StepStar`. The conclusion is stated as a
disjunction so it is fully inductive. In the `tail` case the middle state is named
via `| @tail s₁ s₂ s₃ e h₁ h₂ ih =>`; if the first step left the baseline alone,
prepend the induction hypothesis's witness; if it changed it, A2's `baseline_of_step`
forces `e = .NewSegment base` and the step itself is the witness. -/
theorem AR_BASELINE_STABLE {a b : State} (h : StepStar a b) :
    a.baseline = b.baseline ∨
    ∃ (t₁ t₂ : State) (base : String),
      StepStar a t₁ ∧ step t₁ (.NewSegment base) t₂ ∧ StepStar t₂ b ∧
        t₂.baseline = some base ∧ t₁.baseline ≠ t₂.baseline := by
  induction h with
  | refl _ => exact Or.inl rfl
  | @tail s₁ s₂ s₃ e h₁ h₂ ih =>
      by_cases hne : s₁.baseline = s₂.baseline
      · rcases ih with hne' | ⟨t₁, t₂, base, hst1, hstep, hst2, hbase, hne''⟩
        · exact Or.inl (hne.trans hne')
        · exact Or.inr ⟨t₁, t₂, base, StepStar.tail h₁ hst1, hstep, hst2,
            hbase, hne''⟩
      · obtain ⟨base, hbase⟩ := baseline_of_step h₁ (fun hh => hne hh.symm)
        subst hbase
        obtain ⟨hguard, rfl⟩ := h₁
        exact Or.inr ⟨s₁, _, base, StepStar.refl s₁, ⟨hguard, rfl⟩, h₂, rfl, hne⟩

-- Sanity: the NewSegment step of the baseline demo writes the baseline; every other
-- step of the trace leaves it untouched.
example : ∃ (t₁ t₂ : State) (base : String),
    StepStar happyS10 t₁ ∧ step t₁ (.NewSegment base) t₂ ∧ StepStar t₂ segS1 ∧
      t₂.baseline = some base ∧ t₁.baseline ≠ t₂.baseline :=
  (AR_BASELINE_STABLE traceSeg).resolve_left (by decide)
#eval segS1.baseline

/-! ## AR-MODE-EXCLUSIVITY -/

/-- **AR-MODE-EXCLUSIVITY-START.** A StartAutoresearch step never lands while
another mode (Teamwork or Swarm) is active: the step's guard requires both flags
off.

OMP anchor: doc "Activation" (`restrictToolNames`), `coding/subagents/state.go:337-356`
(`deactivateOtherModes`).

Strategy: the first conjunct of the step is the guard; A2's
`startAutoresearchGuard_facts` extracts the flag requirements from it (it also
reports `sessionOpened = false`, which is dropped here). -/
theorem AR_MODE_EXCLUSIVITY_START {s s' : State} {goal : String}
    (h : step s (.StartAutoresearch goal) s') :
    s.orchestrator.teamworkActive = false ∧ s.orchestrator.swarmActive = false :=
  ⟨(startAutoresearchGuard_facts h.1).2.1, (startAutoresearchGuard_facts h.1).2.2⟩

/-- **AR-MODE-EXCLUSIVITY.** If a trace starts with both mode flags off, they stay
off: no step of an autoresearch run activates Teamwork or Swarm.

Strategy: tail-first induction on `StepStar` with A2's `noOtherMode_of_step`
carrying both flags across each step. -/
theorem AR_MODE_EXCLUSIVITY {a b : State} (h : StepStar a b)
    (htw : a.orchestrator.teamworkActive = false)
    (hsw : a.orchestrator.swarmActive = false) :
    b.orchestrator.teamworkActive = false ∧ b.orchestrator.swarmActive = false := by
  revert htw hsw
  induction h with
  | refl _ => intro htw hsw; exact ⟨htw, hsw⟩
  | tail h₁ h₂ ih =>
      intro htw hsw
      obtain ⟨htw', hsw'⟩ := noOtherMode_of_step h₁ htw hsw
      exact ih htw' hsw'

-- Sanity: StartAutoresearch is refused on the Teamwork-active state (the guard's
-- conjunct fails), and the happy path keeps both flags off.
example : ¬ step twActive (.StartAutoresearch "g") (startAutoresearchEffect twActive "g") := by
  intro h
  have hf := (AR_MODE_EXCLUSIVITY_START h).1
  have ht : twActive.orchestrator.teamworkActive = true := by decide
  rw [ht] at hf
  exact absurd hf (by decide)

example : happyS11.orchestrator.teamworkActive = false ∧
    happyS11.orchestrator.swarmActive = false :=
  AR_MODE_EXCLUSIVITY traceHappy (by decide) (by decide)

/-! ## AR-BRANCH-SCOPED-CLEAR -/

/-- A trace relation recording that every ClearAutoresearch event along the trace
targets the given `branch`. Used to scope AR-BRANCH-SCOPED-CLEAR: clears on other
branches never happen in such a trace. -/
inductive ClearScopedTo (branch : String) : State → State → Prop
  | refl (s : State) : ClearScopedTo branch s s
  | tail {s₁ s₂ s₃ : State} {e : Event}
      (h₁ : Autoresearch.step s₁ e s₂)
      (h₂ : ClearScopedTo branch s₂ s₃)
      (hscoped : ∀ b', e ≠ .ClearAutoresearch b' ∨ b' = branch) :
      ClearScopedTo branch s₁ s₃

theorem AR_BRANCH_SCOPED_CLEAR {a b : State} {target other : String}
    (h : ClearScopedTo target a b) (hne : other ≠ target) :
    (∀ x : Session, x ∈ a.sessions → x.branch ≠ target → x ∈ b.sessions) ∧
    (hasOpenSessionOn a other = true → hasOpenSessionOn b other = true) := by
  induction h with
  | refl s => exact ⟨fun x hx _ => hx, fun ho => ho⟩
  | @tail s₁ s₂ s₃ e h₁ h₂ hscoped ih =>
      constructor
      · intro x hx hxb
        -- The first step preserves membership of `x` (Init only adds sessions,
        -- Clear only closes sessions on the target branch); then `ih` carries
        -- `x` to the end of the scoped trace.
        have hx2 : x ∈ s₂.sessions := by
          cases e with
          | StartAutoresearch goal =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | InitExperiment dir cap =>
              obtain ⟨_, rfl⟩ := h₁
              have key : initExperimentEffect s₁ dir cap = if hasOpenSessionOn s₁ s₁.activeBranch then ({ s₁ with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s₁.runs.filter (fun r => r.stage != .Pending) } : State) else ({ s₁ with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s₁.runs.filter (fun r => r.stage != .Pending), sessions := s₁.sessions ++ [{ branch := s₁.activeBranch, closed := false }] } : State) := rfl
              rw [key]
              split
              · exact hx
              · exact List.mem_append.mpr (Or.inl hx)
          | NewSegment base =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | RunExperiment runId =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | RunComplete runId ec pm =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | LogExperiment runId status justification judgeApproved =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | UpdateNotes text =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | ClearAutoresearch br =>
              obtain ⟨_, rfl⟩ := h₁
              -- The scoped trace forces the clear's branch to be the target.
              have hbr : br = target := (hscoped br).resolve_left (fun hnc => hnc rfl)
              have hxb' : x.branch ≠ br := fun h => hxb (hbr ▸ h)
              exact clear_preserves_other_sessions s₁ br x hx hxb'
          | ContinueLoop =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | StopAutoresearch =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | Escalate summary directions =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
          | BudgetExhausted =>
              obtain ⟨_, rfl⟩ := h₁
              exact hx
        exact ih.1 x hx2 hxb
      · intro ho
        -- Same per-step analysis for the open-session predicate on `other`;
        -- the Clear step uses A2's `hasOpenSessionOn_clear_ne` with `other ≠ br`.
        have ho2 : hasOpenSessionOn s₂ other = true := by
          cases e with
          | StartAutoresearch goal =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | InitExperiment dir cap =>
              obtain ⟨_, rfl⟩ := h₁
              have key : initExperimentEffect s₁ dir cap = if hasOpenSessionOn s₁ s₁.activeBranch then ({ s₁ with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s₁.runs.filter (fun r => r.stage != .Pending) } : State) else ({ s₁ with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s₁.runs.filter (fun r => r.stage != .Pending), sessions := s₁.sessions ++ [{ branch := s₁.activeBranch, closed := false }] } : State) := rfl
              rw [key]
              split
              · exact ho
              · have ho' : (s₁.sessions.any (fun x => x.branch == other && !x.closed)) = true := ho
                show ((s₁.sessions ++ ([{ branch := s₁.activeBranch, closed := false }] : List Session)).any (fun x => x.branch == other && !x.closed)) = true
                rw [List.any_append, ho']
                simp
          | NewSegment base =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | RunExperiment runId =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | RunComplete runId ec pm =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | LogExperiment runId status justification judgeApproved =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | UpdateNotes text =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | ClearAutoresearch br =>
              obtain ⟨_, rfl⟩ := h₁
              have hbr : br = target := (hscoped br).resolve_left (fun hnc => hnc rfl)
              have hne' : br ≠ other := fun h => hne ((hbr ▸ h).symm)
              rw [hasOpenSessionOn_clear_ne s₁ br other hne']
              exact ho
          | ContinueLoop =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | StopAutoresearch =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | Escalate summary directions =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
          | BudgetExhausted =>
              obtain ⟨_, rfl⟩ := h₁
              exact ho
        exact ih.2 ho2

-- Sanity: the cross-branch demo clears "autoresearch/other" (the scoped target), so
-- the open session on "autoresearch/cur" survives untouched.
example : (∀ x : Session, x ∈ xbS5.sessions → x.branch ≠ "autoresearch/other" →
      x ∈ xbS6.sessions) ∧
    (hasOpenSessionOn xbS5 "autoresearch/cur" = true →
      hasOpenSessionOn xbS6 "autoresearch/cur" = true) :=
  AR_BRANCH_SCOPED_CLEAR
    (ClearScopedTo.tail (e := .ClearAutoresearch "autoresearch/other") ⟨by decide, rfl⟩
      (ClearScopedTo.refl xbS6)
      (fun b' => by
        by_cases h : b' = "autoresearch/other"
        · exact Or.inr h
        · exact Or.inl (fun he =>
            h (congrArg (fun (e : Event) =>
              match e with
              | .ClearAutoresearch br => br
              | _ => "") he.symm))))
    (by decide)
#eval xbS6.sessions.map (fun x => (x.branch, x.closed))

/-! ## AR-BEST-METRIC

The derived best-metric fold (`keptRuns`, `metricExtreme`, `bestMetricOf`,
`keptMetricsAux`, `keptMetrics`, `bestMetric`) is defined in `Model.lean`:
the extended keep gate (Model note 17) reads it at guard time, and Model
cannot import this file. The theorems over it stay here. -/

theorem keptMetric_some {s : State} (hk : keepRunsClean s) {r : Run}
    (hr : r ∈ keptRuns s) : r.parsedMetric ≠ none := by
  have hp := (List.mem_filter.mp hr).2
  rw [Bool.and_eq_true] at hp
  obtain ⟨h1, h2⟩ := hp
  have hstage : r.stage = .Logged := LawfulBEq.eq_of_beq h1
  have hkeep : r.logStatus = some .keep := LawfulBEq.eq_of_beq h2
  have hrM : r ∈ s.runs := (List.mem_filter.mp hr).1
  exact (hk r hrM hstage hkeep).2

/-- For kept runs the metric-collection recursion and the `map`-with-default form
agree, because AR-KEEP-CLEAN guarantees every kept run parsed a metric. -/
theorem keptMetrics_eq_map {s : State} (hk : keepRunsClean s) :
    keptMetrics s = (keptRuns s).map (fun r =>
      match r.parsedMetric with
      | some m => m
      | none => 0) := by
  have hstep : ∀ (L : List Run), (∀ r ∈ L, r.parsedMetric ≠ none) →
      keptMetricsAux L = L.map (fun r =>
        match r.parsedMetric with
        | some m => m
        | none => 0) := by
    intro L
    induction L with
    | nil => intro _; rfl
    | cons y ys ih =>
        intro h
        have hy : y.parsedMetric ≠ none := h y (List.mem_cons.mpr (Or.inl rfl))
        cases hpm : y.parsedMetric with
        | none => exact False.elim (hy hpm)
        | some m =>
            have hL : keptMetricsAux (y :: ys) = m :: keptMetricsAux ys := by
              show (match y.parsedMetric with
                    | some m => m :: keptMetricsAux ys
                    | none => keptMetricsAux ys) = _
              rw [hpm]
            have hmap : (y :: ys).map (fun r =>
                match r.parsedMetric with
                | some m => m
                | none => 0) =
                m :: ys.map (fun r =>
                  match r.parsedMetric with
                  | some m => m
                  | none => 0) := by
              rw [List.map_cons, hpm]
            rw [hL, hmap]
            rw [ih (fun z hz => h z (List.mem_cons_of_mem y hz))]
  show keptMetricsAux (keptRuns s) = _
  exact hstep (keptRuns s) (fun r hr => keptMetric_some hk hr)

/-- **AR-BEST-METRIC.** At any reachable state, the derived best metric equals the
direction-aware fold over the kept runs' parsed metrics; equivalently, the naive
`map`-with-default fold that a consumer (e.g. `autoresearch_metrics.go`) would write
matches the Option-skipping fold, because every keep-logged run parsed a metric.

OMP anchor: `coding/orchestrator/state.ts:56-70` (`findBestKeptMetric`: fold over
kept runs' parsed metrics, direction-aware), `results-data.ts:15,:30`.

Strategy: unfold `bestMetric` to the fold over `keptMetrics`, then rewrite
`keptMetrics` into the `map` form using `keptMetrics_eq_map`, whose side condition
is exactly AR-KEEP-CLEAN at the reachable state. -/
theorem AR_BEST_METRIC {b : State} (h : StepStar autoresearchInitialState b) :
    bestMetric b =
      bestMetricOf b.metricDirection
        ((keptRuns b).map (fun r =>
          match r.parsedMetric with
          | some m => m
          | none => 0)) := by
  have hk := AR_KEEP_CLEAN h
  show bestMetricOf b.metricDirection (keptMetrics b) = _
  rw [keptMetrics_eq_map hk]

-- Sanity: the happy path keeps metrics 120 (r1) and 110 (r2) with direction Lower,
-- so the derived best metric is 110.
example : bestMetric happyS11 = some 110 := by
  rw [AR_BEST_METRIC traceHappy]
  decide
#eval bestMetric happyS11
#eval keptMetrics happyS11

/-! ## L2: escalation survey, plateau ledger locality, keep justification

The plan's L2 slice. `AR_ESCALATION_SURVEYED` and `AR_KEEP_JUSTIFIED` are
guard-local: they read the guard hypothesis of a single step. `AR_PLATEAU_LEDGER_LOCAL`
establishes `plateauStreak` as a ledger-derived signal: every event leaves it
unchanged except `NewSegment` (the segment bump empties the per-segment filter,
resetting the streak to 0) and `LogExperiment` (the keep-reset insertion rule).
-/ 

/-- An `Option` that is not `none` is `some` of a value (reads the parsed metric off a
clean keep record). -/ 
theorem exists_eq_some_of_ne_none {α : Type} {o : Option α} (h : o ≠ none) :
    ∃ a, o = some a := by
  cases o with
  | none => exact absurd rfl h
  | some a => exact ⟨a, rfl⟩

/-- **AR-ESCALATION-SURVEYED.** An `Escalate` step taken from a state at plateau
must carry at least one candidate direction: the escalation is a surveyed artifact
(a map of next directions), not a bare question. Guard-local.

OMP anchor: µPi addition (plan note 16, tenet 4); `escalateGuard` (`Model.lean`):
`sessionOpened && (plateauStreak < plateauThreshold || directions != [])`.

Strategy: the step reduces to `escalateGuard s ds = true`. At plateau
(`plateauThreshold <= plateauStreak s`) the `<` disjunct is `decide`-false, so
`directions != []` must hold; were `ds = []`, the guard would reduce to `false`.
-/ 
theorem AR_ESCALATION_SURVEYED {s s' : State} {summary : String} {ds : List String}
    (h : step s (.Escalate summary ds) s')
    (hplateau : plateauThreshold <= plateauStreak s) :
    ds ≠ [] := by
  obtain ⟨hg, _⟩ := h
  have hnot : ¬(plateauStreak s < plateauThreshold) := by omega
  have hdec : decide (plateauStreak s < plateauThreshold) = false :=
    decide_eq_false hnot
  intro hnil
  rw [hnil] at hg
  have hguard : escalateGuard s [] = false := by
    have hbne : (([] : List String) != []) = false := by decide
    simp only [escalateGuard, hdec, hbne, Bool.false_or, Bool.and_false]
  rw [hguard] at hg
  exact absurd hg (by decide)

/-- **AR-KEEP-JUSTIFIED.** A `keep` that passes the extended log gate is justified:
either there is no prior kept run with a parsed metric (the first keep — nothing to
improve on), the logged run STRICTLY improves the direction-aware best, or the event
carries a justification. Guard-local: the justification is event-local (the effect
does not persist it), so this is the reachable form of the keep-gate contract.

OMP anchor: plan note 17 (L2 keep-gate justification fragment); `keepJustificationOK`
(`Model.lean`).

Strategy: unfold the guard chain to the keep conjunct, reduce `.keep != .keep` to
`false`, read `keepJustificationOK s r j = true`, and case-split on `bestMetric s`
and `r.parsedMetric` (the latter is `some` by the clean-record conjunct). -/ 
theorem AR_KEEP_JUSTIFIED {s : State} {runId : String} {j : Option String} {ja : Bool}
    (h : logExperimentGuard s runId .keep j ja = true) :
    ∃ r m, findRun s runId = some r ∧ r.parsedMetric = some m ∧
      (bestMetric s = none ∨
       (∃ b, bestMetric s = some b ∧ metricImproves s.metricDirection b m = true) ∨
       j ≠ none) := by
  obtain ⟨r, hr, _, _⟩ := logExperimentGuard_findRun h
  -- walk the guard chain to the keep conjunct
  simp only [logExperimentGuard, hr] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, h1⟩ := h
  rw [Bool.and_eq_true] at h1
  obtain ⟨h2, _⟩ := h1
  rw [Bool.and_eq_true] at h2
  obtain ⟨_, hkeep⟩ := h2
  -- hkeep : (.keep != .keep || (((r.exitCode == some 0 && r.parsedMetric != none) &&
  --          keepJustificationOK s r j) && ja)) = true
  have hfalse : (LogStatus.keep != LogStatus.keep) = false := by decide
  have hred : (((r.exitCode == some 0 && r.parsedMetric != none) &&
      keepJustificationOK s r j) && ja) = true := by
    simp only [hfalse, Bool.false_or] at hkeep
    exact hkeep
  rw [Bool.and_eq_true] at hred
  obtain ⟨hred', _⟩ := hred
  rw [Bool.and_eq_true] at hred'
  obtain ⟨hclean, hjust⟩ := hred'
  -- hclean : (r.exitCode == some 0 && r.parsedMetric != none) = true
  -- hjust  : keepJustificationOK s r j = true
  have hmet : r.parsedMetric ≠ none := by
    simp at hclean
    exact hclean.2
  obtain ⟨m, hm⟩ : ∃ m, r.parsedMetric = some m :=
    exists_eq_some_of_ne_none hmet
  have hbc : bestMetric s = none ∨ ∃ b, bestMetric s = some b := by
    cases bestMetric s with
    | none => exact Or.inl rfl
    | some b => exact Or.inr ⟨b, rfl⟩
  rcases hbc with hbest | ⟨b, hbest⟩
  · exact ⟨r, m, hr, hm, Or.inl hbest⟩
  · have hjm : keepJustificationOK s r j =
        (metricImproves s.metricDirection b m || (j != none)) := by
      simp only [keepJustificationOK, hbest, hm]
    rw [hjm] at hjust
    have hor : metricImproves s.metricDirection b m = true ∨ (j != none) = true :=
      Bool.or_eq_true_iff.mp hjust
    rcases hor with himp | hjne
    · exact ⟨r, m, hr, hm, Or.inr (Or.inl ⟨b, hbest, himp⟩)⟩
    · have hjn : j ≠ none := by
        intro hjnil
        have hjn2 : (j != none) = false := by rw [hjnil]; decide
        rw [hjn2] at hjne
        exact absurd hjne (by decide)
      exact ⟨r, m, hr, hm, Or.inr (Or.inr hjn)⟩

/-! ### L2: plateau ledger locality (AR-PLATEAU-LEDGER_LOCAL)

`plateauStreak` is a keep-reset fold (`plateauStreakAux`) over the *reverse* of
the current segment's `Logged` runs. This section records, event by event, how
the streak ledger moves.

Two modelling facts drive the statement:

* `NewSegment` is the one non-`LogExperiment` event that does change the streak:
  bumping `segment` empties the per-segment `Logged` filter (`runsInCurrentSegment`
  says every run is at or below the old segment), so the streak resets to `0`.
  The plan's literal "`e ≠ LogExperiment` ⇒ unchanged" therefore has a documented
  exception.
* `LogExperiment` inserts the now-`Logged` run into the ledger; the streak becomes
  the keep-reset fold over the updated reversed ledger. The M3 edge stays
  explicit: `logStatus = none` is *not* a keep, and the fold treats it as such
  (only `logStatus = some .keep` resets), so no `Logged` run is assumed to carry a
  `logStatus`.

The `LogExperiment` insertion law and the `RunComplete` filter preservation use
run-id uniqueness (`noDupRunIds`), the model's standing ledger invariant.
-/

/-- `plateauStreak` reads only the current segment's `Logged` runs (reversed).
An effect that leaves that filtered list untouched leaves the streak fixed. -/
theorem plateauStreak_congr_of_filter {s s' : State}
    (hfilter : s'.runs.filter (fun r => r.segment == s'.segment && r.stage == .Logged) =
      s.runs.filter (fun r => r.segment == s.segment && r.stage == .Logged)) :
    plateauStreak s' = plateauStreak s := by
  simp only [plateauStreak, hfilter]

theorem AR_PLATEAU_LEDGER_LOCAL {s s' : State} {e : Event} (h : step s e s')
    (hv : runsInCurrentSegment s) (hd : noDupRunIds s) :
    match e with
    | .NewSegment _ => plateauStreak s' = 0
    | .LogExperiment runId status _ _ =>
      ∃ r0 as bs, s.runs = as ++ r0 :: bs ∧ findRun s runId = some r0 ∧
        r0.stage = .Completed ∧ r0.segment = s.segment ∧
        plateauStreak s' =
          plateauStreakAux
            (((bs.filter (fun r => r.segment == s.segment && r.stage == .Logged)).reverse)
              ++ [{ r0 with stage := .Logged, logStatus := some status }]
              ++ ((as.filter (fun r => r.segment == s.segment && r.stage == .Logged)).reverse))
            0
    | _ => plateauStreak s' = plateauStreak s := by
  cases e with
  | StartAutoresearch goal =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (startAutoresearchEffect s goal) = plateauStreak s
    rfl
  | InitExperiment dir cap =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (initExperimentEffect s dir cap) = plateauStreak s
    apply plateauStreak_congr_of_filter
    have hr : (initExperimentEffect s dir cap).runs = s.runs.filter (fun r => r.stage != .Pending) := by
      simp only [initExperimentEffect]; split <;> rfl
    have hsg : (initExperimentEffect s dir cap).segment = s.segment := by
      simp only [initExperimentEffect]; split <;> rfl
    rw [hr, hsg, List.filter_filter]
    apply List.filter_congr
    intro x _
    cases x.stage <;> simp
  | NewSegment baseline =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (newSegmentEffect s baseline) = 0
    have hsg : (newSegmentEffect s baseline).segment = s.segment + 1 := rfl
    have hr : (newSegmentEffect s baseline).runs = s.runs := rfl
    simp only [plateauStreak, hsg, hr]
    have hnil : s.runs.filter (fun r => r.segment == s.segment + 1 && r.stage == .Logged) = [] :=
      filter_eq_nil_of_not _ _ (fun x hx => by
        have hle := hv x hx
        have hb : (x.segment == s.segment + 1) = false := beq_false_of_ne (by omega)
        simp [hb])
    rw [hnil]
    rfl
  | RunExperiment runId =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (runExperimentEffect s runId) = plateauStreak s
    simp [runExperimentEffect, plateauStreak, List.filter_append]
  | RunComplete runId exitCode parsedMetric =>
    obtain ⟨hg, rfl⟩ := h
    show plateauStreak (runCompleteEffect s runId exitCode parsedMetric) = plateauStreak s
    apply plateauStreak_congr_of_filter
    -- the matched run is `Pending` (guard); id-uniqueness makes it the only match
    obtain ⟨r0, hr0, hr0stage⟩ := runCompleteGuard_findRun hg
    obtain ⟨hrp, as, bs, hsplit, hno⟩ := List.find?_eq_some_iff_append.mp hr0
    let f : Run → Run := fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }
    have has_nil : as.filter (fun r => r.id == runId) = [] :=
      filter_eq_nil_of_not _ _ (fun x hx => by simpa using hno x hx)
    have hbs_nil : bs.filter (fun r => r.id == runId) = [] := by
      have hlen := filter_length_le_one_of_noDupRunIds s runId hd
      have hcons : (r0 :: bs).filter (fun r => r.id == runId)
          = r0 :: bs.filter (fun r => r.id == runId) := by
        rw [List.filter_cons]; simp [hrp]
      have hid : s.runs.filter (fun r => r.id == runId)
          = r0 :: bs.filter (fun r => r.id == runId) := by
        rw [hsplit, List.filter_append, has_nil, hcons]; simp
      have hlen2 : (r0 :: bs.filter (fun r => r.id == runId)).length ≤ 1 := by
        rw [← hid]; exact hlen
      have hblen : (bs.filter (fun r => r.id == runId)).length = 0 := by
        have h' : (bs.filter (fun r => r.id == runId)).length + 1 ≤ 1 := by
          simpa [List.length_cons] using hlen2
        omega
      exact List.length_eq_zero_iff.mp hblen
    have hruns : (runCompleteEffect s runId exitCode parsedMetric).runs =
        s.runs.map (selRun runId f) := rfl
    have hsg : (runCompleteEffect s runId exitCode parsedMetric).segment = s.segment := rfl
    have has_map : as.map (selRun runId f) = as :=
      map_selRun_id_of_filter_nil runId f as has_nil
    have hbs_map : bs.map (selRun runId f) = bs :=
      map_selRun_id_of_filter_nil runId f bs hbs_nil
    have hr0 : selRun runId f r0 = f r0 := by simp [selRun, hrp]
    have hcomp : ((f r0).stage == .Logged) = false := by simp [f]
    have hcomp0 : ((r0 : Run).stage == .Logged) = false := by simp [hr0stage]
    have hQ : (runCompleteEffect s runId exitCode parsedMetric).runs.filter
        (fun r => r.segment == (runCompleteEffect s runId exitCode parsedMetric).segment && r.stage == .Logged)
        = s.runs.filter (fun r => r.segment == s.segment && r.stage == .Logged) := by
      rw [hruns, hsg, hsplit, List.map_append, List.map_cons, has_map, hr0, hbs_map]
      simp [List.filter_append, hcomp, hcomp0]
    exact hQ
  | LogExperiment runId status justification judgeApproved =>
    obtain ⟨hg, rfl⟩ := h
    obtain ⟨r0, hr, hrstage, hrseg⟩ := logExperimentGuard_findRun hg
    obtain ⟨hrp, as, bs, hsplit, hno⟩ := List.find?_eq_some_iff_append.mp hr
    refine ⟨r0, as, bs, hsplit, hr, hrstage, hrseg, ?_⟩
    let f : Run → Run := fun x => { x with stage := .Logged, logStatus := some status }
    have has_nil : as.filter (fun r => r.id == runId) = [] :=
      filter_eq_nil_of_not _ _ (fun x hx => by simpa using hno x hx)
    have hbs_nil : bs.filter (fun r => r.id == runId) = [] := by
      have hlen := filter_length_le_one_of_noDupRunIds s runId hd
      have hcons : (r0 :: bs).filter (fun r => r.id == runId)
          = r0 :: bs.filter (fun r => r.id == runId) := by
        rw [List.filter_cons]; simp [hrp]
      have hid : s.runs.filter (fun r => r.id == runId)
          = r0 :: bs.filter (fun r => r.id == runId) := by
        rw [hsplit, List.filter_append, has_nil, hcons]; simp
      have hlen2 : (r0 :: bs.filter (fun r => r.id == runId)).length ≤ 1 := by
        rw [← hid]; exact hlen
      have hblen : (bs.filter (fun r => r.id == runId)).length = 0 := by
        have h' : (bs.filter (fun r => r.id == runId)).length + 1 ≤ 1 := by
          simpa [List.length_cons] using hlen2
        omega
      exact List.length_eq_zero_iff.mp hblen
    have hruns : (logExperimentEffect s runId status).runs =
        s.runs.map (selRun runId f) := rfl
    have hsg : (logExperimentEffect s runId status).segment = s.segment := rfl
    have has_map : as.map (selRun runId f) = as :=
      map_selRun_id_of_filter_nil runId f as has_nil
    have hbs_map : bs.map (selRun runId f) = bs :=
      map_selRun_id_of_filter_nil runId f bs hbs_nil
    have hr0 : selRun runId f r0 = f r0 := by simp [selRun, hrp]
    -- the logged run joins the per-segment Logged filter; as/bs are untouched
    have hQ : (logExperimentEffect s runId status).runs.filter
        (fun r => r.segment == (logExperimentEffect s runId status).segment && r.stage == .Logged)
        = (as.filter (fun r => r.segment == s.segment && r.stage == .Logged))
          ++ [f r0]
          ++ (bs.filter (fun r => r.segment == s.segment && r.stage == .Logged)) := by
      rw [hruns, hsg, hsplit, List.map_append, List.map_cons, has_map, hr0, hbs_map]
      have hpos : ((f r0).segment == s.segment && (f r0).stage == .Logged) = true := by
        simp [f, hrseg]
      simp [List.filter_append, hpos]
    rw [show plateauStreak (logExperimentEffect s runId status) =
        plateauStreakAux ((logExperimentEffect s runId status).runs.filter
          (fun r => r.segment == (logExperimentEffect s runId status).segment && r.stage == .Logged)).reverse 0 from rfl]
    rw [hQ]
    -- reverse of (A ++ [f r0] ++ B) = B.reverse ++ [f r0] ++ A.reverse
    have hrev : ((as.filter (fun r => r.segment == s.segment && r.stage == .Logged)) ++ [f r0]
        ++ (bs.filter (fun r => r.segment == s.segment && r.stage == .Logged))).reverse =
        ((bs.filter (fun r => r.segment == s.segment && r.stage == .Logged)).reverse)
          ++ [f r0]
          ++ ((as.filter (fun r => r.segment == s.segment && r.stage == .Logged)).reverse) := by
      simp [List.reverse_append]
    rw [hrev]
  | UpdateNotes body =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (updateNotesEffect s body) = plateauStreak s
    rfl
  | ContinueLoop =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (continueLoopEffect s) = plateauStreak s
    rfl
  | StopAutoresearch =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (stopAutoresearchEffect s) = plateauStreak s
    rfl
  | ClearAutoresearch branch =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (clearAutoresearchEffect s branch) = plateauStreak s
    simp [clearAutoresearchEffect, plateauStreak]; split <;> rfl
  | Escalate summary directions =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (escalateEffect s summary directions) = plateauStreak s
    rfl
  | BudgetExhausted =>
    obtain ⟨_, rfl⟩ := h
    show plateauStreak (budgetExhaustedEffect s) = plateauStreak s
    rfl

end Autoresearch