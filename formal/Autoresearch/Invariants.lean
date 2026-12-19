/-
Invariants and supporting lemmas for the µPi /autoresearch model (slice A2).

Mirrors formal/Swarm/Invariants.lean: everything here is a single-step
(statement about `Autoresearch.step`) or a list/structural lemma; the
closure-level `AR-*` theorems of slice A3 (formal/Autoresearch/Proofs.lean)
are proved by induction over `StepStar` using these.

Contents:
- `StepStar`: reflexive-transitive closure of `Autoresearch.step` (the trace
  relation the reachability theorems induct over).
- Counting lemmas for `countStage` (the fold-based stage counter): cons /
  append decomposition, zero-of-non-target, and the two `setRun` bounds
  (DISPATCH `+1` under at-most-one match, OUTCOME non-growth when the
  replacement never produces the counted stage).
- `setRun` bounds: length preservation, the unique-row rewrite facts
  (`findRun_setRun`, `setRun_eq_self_of_find_none`, `mem_setRun_of_id_ne`),
  and the well-formed stage transitions of `runCompleteEffect` /
  `logExperimentEffect` (guard-satisfied logs finalize exactly the named
  run: Pending -> Completed with the harness outcome, Completed -> Logged
  with the status).
- Guard extraction lemmas (`runExperimentGuard_findRun_none`,
  `runCompleteGuard_findRun`, `logExperimentGuard_findRun`,
  `logExperimentGuard_keep_clean`, `logExperimentGuard_cap`, ...): the Prop
  facts each Bool guard entails — A3's preservation proofs start here. The
  log-gate family also extracts the keep conjunct (AR-KEEP-CLEAN) and the
  cap conjunct (AR-CAP-BOUNDED) that the basic extraction discards.
- Nudge budget (AR-NUDGE-BOUNDED single-step form): the resume guard
  entails `nudgeCount < maxAutoresearchNudges` and `armedResume`; the three
  arming tools reset the counter; `step` never exceeds the cap.
- Resume arming (AR-RESUME-ARMED single-step form): the guard needs the
  arm, `ContinueLoop` consumes it, and from an unarmed state only the four
  arming events (init/run/run-complete/log) can arm.
- Baseline single writer (AR-BASELINE-STABLE single-step form): only
  `NewSegment` changes `baseline`.
- Mode exclusivity (AR-MODE-EXCLUSIVITY single-step form): the start guard
  is false whenever another mode flag is active, and no event activates a
  mode flag.
- `segmentLoggedCount` family (AR-CAP-BOUNDED raw material): preserved by
  the 9 non-Log/non-NewSegment events, +1 for a guard-satisfied in-segment
  log, 0 after `NewSegment`, unchanged for an out-of-segment log, and
  unchanged (possibly above a re-supplied smaller cap) by `InitExperiment` —
  see the family doc comment for why AR-CAP-BOUNDED is a LOG-GATE property.
- Run-list invariants: `atMostOnePending` preserved under `step` (the D1
  hardening, AR-ONE-PENDING single-step form) and `noDupRunIds` (run-id
  uniqueness, the iteration-2 guard) preserved under `step`.
- `logged_stage_of_step`: a `Logged` run is terminal — no event moves it out
  of `Logged` (AR-LOG-ONCE single-step form).
- Segment scoping: `runsInCurrentSegment` preserved under `step`;
  `NewSegment` restarts the per-segment logged counter at 0; a guard-
  satisfied `LogExperiment` raises `segmentLoggedCount` by exactly 1 under
  id-uniqueness (the counter arithmetic AR-CAP-BOUNDED needs).
- Session-list lemmas: `InitExperiment` opens at most one branch-tagged
  session (and always leaves an open session on the active branch);
  `ClearAutoresearch` closes only the target branch's sessions, never
  touches other branches, and stops the mode only on the active branch
  (the D2 hardening, AR-BRANCH-SCOPED-CLEAR single-step form).

No admitted goals: every lemma is fully proven. All definitions structural
(no `partial`), Lean-core only.
-/
import Autoresearch.Model

namespace Autoresearch

/-! ## Trace relation -/

/-- Reflexive-transitive closure of `Autoresearch.step`: `StepStar s₁ s₃` iff
a finite (possibly empty) trace of guarded autoresearch transitions leads
from `s₁` to `s₃`. -/
inductive StepStar : State → State → Prop
  | refl (s : State) : StepStar s s
  | tail {s₁ s₂ s₃ : State} {e : Event}
      (h₁ : Autoresearch.step s₁ e s₂) (h₂ : StepStar s₂ s₃) : StepStar s₁ s₃

/-! ## Bool/Nat helper lemmas -/

/-- `ite1 b ≤ 1` for any Bool. -/
theorem ite1_le_one (b : Bool) : ite1 b ≤ 1 := by
  cases b <;> decide

/-- A `==` comparison against a proven-unequal value is `false` (the
`DecidableEq`-derived `BEq` is `a == b = decide (a = b)`). -/
theorem beq_false_of_ne {α : Type} [DecidableEq α] {a b : α} (h : a ≠ b) :
    (a == b) = false := by
  have hbeq : (a == b) = decide (a = b) := rfl
  rw [hbeq]
  exact decide_eq_false h

/-- A `==` comparison between proven-equal values is `true`. -/
theorem beq_eq_true_of_eq {α : Type} [DecidableEq α] {a b : α} (h : a = b) :
    (a == b) = true := by
  have hbeq : (a == b) = decide (a = b) := rfl
  rw [hbeq]
  exact decide_eq_true_eq.mpr h

/-- Reflexivity of `==` (`(a == a) = true` is not `rfl` for a variable `a`,
but the `DecidableEq`-derived `BEq` reduces it to `decide (a = a)`). -/
theorem beq_refl {α : Type} [DecidableEq α] (a : α) : (a == a) = true :=
  beq_eq_true_of_eq rfl

/-- `!b = true` iff `b = false`. -/
theorem not_eq_true_iff_eq_false (b : Bool) : (!b = true) ↔ b = false := by
  cases b <;> decide

/-- A run with no Pending run in flight has pending count 0. -/
theorem pendingRunCount_eq_zero_of_hasPendingRun_false {s : State}
    (h : hasPendingRun s = false) : pendingRunCount s = 0 := by
  have hd : decide (pendingRunCount s > 0) = false := h
  rw [decide_eq_false_iff_not] at hd
  omega

/-! ## countStage decomposition -/

/-- The accumulator is additive: folding from any accumulator equals the
accumulator plus the count from zero. -/
theorem countStage_acc_add (st : RunStage) (acc : Nat) (L : List Run) :
    L.foldl (fun a r => a + ite1 (r.stage == st)) acc
      = acc + countStage st L := by
  induction L generalizing acc with
  | nil => simp [countStage]
  | cons x xs ih =>
    have hfoldl : (x :: xs).foldl (fun a r => a + ite1 (r.stage == st)) acc
        = xs.foldl (fun a r => a + ite1 (r.stage == st)) (acc + ite1 (x.stage == st)) := by
      rw [List.foldl_cons]
    have hcount : countStage st (x :: xs) = ite1 (x.stage == st) + countStage st xs := by
      show (x :: xs).foldl (fun a r => a + ite1 (r.stage == st)) 0 =
        ite1 (x.stage == st) + countStage st xs
      have h1 : (x :: xs).foldl (fun a r => a + ite1 (r.stage == st)) 0
          = xs.foldl (fun a r => a + ite1 (r.stage == st)) (ite1 (x.stage == st)) := by
        rw [List.foldl_cons]
        congr 1
        show (0 : Nat) + ite1 (x.stage == st) = ite1 (x.stage == st)
        omega
      rw [h1]
      exact ih (ite1 (x.stage == st))
    rw [hfoldl, hcount]
    have := ih (acc + ite1 (x.stage == st))
    omega

/-- Cons decomposition of the stage count. -/
theorem countStage_cons (st : RunStage) (x : Run) (xs : List Run) :
    countStage st (x :: xs) = ite1 (x.stage == st) + countStage st xs := by
  have h1 : countStage st (x :: xs)
      = xs.foldl (fun a r => a + ite1 (r.stage == st)) (ite1 (x.stage == st)) := by
    show (x :: xs).foldl (fun a r => a + ite1 (r.stage == st)) 0 = _
    rw [List.foldl_cons]
    congr 1
    show (0 : Nat) + ite1 (x.stage == st) = ite1 (x.stage == st)
    omega
  rw [h1]
  exact countStage_acc_add st (ite1 (x.stage == st)) xs

/-- Append decomposition of the stage count. -/
theorem countStage_append_add (st : RunStage) (L P : List Run) :
    countStage st (L ++ P) = countStage st L + countStage st P := by
  induction L with
  | nil => simp [countStage]
  | cons x xs ih =>
    simp only [List.cons_append, countStage_cons, ih]
    omega

/-- If no element of `P` has stage `st`, the `st` count of `P` is zero. -/
theorem countStage_eq_zero_of_notTarget (st : RunStage) (P : List Run)
    (h : ∀ p ∈ P, p.stage ≠ st) : countStage st P = 0 := by
  induction P with
  | nil => simp [countStage]
  | cons p ps ih =>
    have hp := h p (List.mem_cons.mpr (Or.inl rfl))
    have hite : ite1 (p.stage == st) = 0 := by
      simp [ite1, beq_false_of_ne hp]
    have hih : countStage st ps = 0 := ih (fun q hq => h q (List.mem_cons_of_mem p hq))
    rw [countStage_cons, hite, hih]


/-- A list whose elements all fail the predicate filters to `[]`. -/
theorem filter_eq_nil_of_not (p : Run → Bool) (L : List Run)
    (h : ∀ x ∈ L, p x = false) : L.filter p = [] := by
  induction L with
  | nil => rfl
  | cons y ys ih =>
    rw [List.filter_cons_of_neg (by simp [h y (List.mem_cons.mpr (Or.inl rfl))])]
    exact ih (fun x hx => h x (List.mem_cons_of_mem y hx))

/-! ## selRun / setRun bounds -/

/-- The selector map used by `setRun`: replace an element whose id is `uid` by
`f`, leave the rest. -/
def selRun (uid : String) (f : Run → Run) : Run → Run :=
  fun r => if r.id == uid then f r else r

/-- `setRun` acts on the run list by the selector map. -/
theorem setRun_runs (s : State) (id : String) (f : Run → Run) :
    (setRun s id f).runs = s.runs.map (selRun id f) := rfl

/-- A run list with no element matching `uid` filters to `[]`. -/
theorem filter_id_nil (ys : List Run) (uid : String)
    (h : ∀ z ∈ ys, z.id ≠ uid) : ys.filter (fun r => r.id == uid) = [] := by
  induction ys with
  | nil => rfl
  | cons z zs ih =>
    have hz := h z (List.mem_cons.mpr (Or.inl rfl))
    have hzs : ∀ w ∈ zs, w.id ≠ uid := fun w hw => h w (List.mem_cons_of_mem z hw)
    rw [List.filter_cons, beq_false_of_ne hz]
    simp [ih hzs]

/-- If no element of `ys` matches `uid`, the selector map is the identity. -/
theorem map_selRun_id_of_filter_nil (uid : String) (f : Run → Run) :
    ∀ (ys : List Run), ys.filter (fun r => r.id == uid) = [] →
      ys.map (selRun uid f) = ys := by
  intro ys
  induction ys with
  | nil => intro _; rfl
  | cons z zs ih =>
    intro hz
    have hz' : z.id ≠ uid := by
      intro heq
      have hf : (z :: zs).filter (fun r => r.id == uid)
          = z :: zs.filter (fun r => r.id == uid) := by simp [heq]
      rw [hf] at hz
      exact (List.cons_ne_nil z _) hz
    have hzs : zs.filter (fun r => r.id == uid) = [] := by
      have hf : (z :: zs).filter (fun r => r.id == uid)
          = zs.filter (fun r => r.id == uid) := by simp [hz']
      rw [hf] at hz
      exact hz
    simp [List.map_cons, selRun, hz', ih hzs]

/-- DISPATCH bound: with at most one element matching `uid`, mapping with the
selector raises the `st` count by at most 1. -/
theorem countStage_map_selRun_le (st : RunStage) (uid : String)
    (f : Run → Run) :
    ∀ (L : List Run), (L.filter (fun r => r.id == uid)).length ≤ 1 →
      countStage st (L.map (selRun uid f)) ≤ countStage st L + 1 := by
  intro L
  induction L with
  | nil => intro _; simp [countStage]
  | cons y ys ih =>
    intro h
    by_cases hmatch : y.id == uid
    · -- `y` is the unique match; the tail has no match, so its map is the identity
      have hys : ys.filter (fun r => r.id == uid) = [] := by
        have h1 : (y :: ys).filter (fun r => r.id == uid)
            = y :: ys.filter (fun r => r.id == uid) := by simp [hmatch]
        rw [h1] at h
        have hl : (ys.filter (fun r => r.id == uid)).length = 0 := by
          have hlen : (y :: ys.filter (fun r => r.id == uid)).length
              = (ys.filter (fun r => r.id == uid)).length + 1 := List.length_cons
          omega
        exact List.eq_nil_of_length_eq_zero hl
      have hmap : ys.map (selRun uid f) = ys := map_selRun_id_of_filter_nil uid f ys hys
      have hsel : selRun uid f y = f y := by simp [selRun, hmatch]
      calc
        countStage st ((y :: ys).map (selRun uid f))
            = countStage st (selRun uid f y :: ys.map (selRun uid f)) := by
              rw [List.map_cons]
        _ = countStage st (f y :: ys) := by rw [hsel, hmap]
        _ = ite1 ((f y).stage == st) + countStage st ys := by rw [countStage_cons]
        _ ≤ 1 + countStage st ys := by
              have := ite1_le_one ((f y).stage == st); omega
        _ ≤ (ite1 (y.stage == st) + countStage st ys) + 1 := by
              have := Nat.zero_le (ite1 (y.stage == st)); omega
        _ = countStage st (y :: ys) + 1 := by rw [countStage_cons]
    · -- `y` is not the match; recurse on the tail
      have hys : (ys.filter (fun r => r.id == uid)).length ≤ 1 := by
        have h1 : (y :: ys).filter (fun r => r.id == uid)
            = ys.filter (fun r => r.id == uid) := by simp [hmatch]
        rw [← h1]; exact h
      have hsel : selRun uid f y = y := by simp [selRun, hmatch]
      calc
        countStage st ((y :: ys).map (selRun uid f))
            = countStage st (selRun uid f y :: ys.map (selRun uid f)) := by
              rw [List.map_cons]
        _ = countStage st (y :: ys.map (selRun uid f)) := by rw [hsel]
        _ = ite1 (y.stage == st) + countStage st (ys.map (selRun uid f)) := by
              rw [countStage_cons]
        _ ≤ ite1 (y.stage == st) + (countStage st ys + 1) :=
              Nat.add_le_add_left (ih hys) _
        _ = (ite1 (y.stage == st) + countStage st ys) + 1 := by omega
        _ = countStage st (y :: ys) + 1 := by rw [countStage_cons]

/-- OUTCOME bound: if the replacement never produces stage `st`, the `st`
count does not grow (e.g. a Completed/Logged outcome vs. the Pending count). -/
theorem countStage_map_selRun_le_of_notTarget (st : RunStage) (uid : String)
    (f : Run → Run) :
    ∀ (L : List Run), (∀ y ∈ L, y.id == uid → (f y).stage ≠ st) →
      countStage st (L.map (selRun uid f)) ≤ countStage st L := by
  intro L
  induction L with
  | nil => intro _; simp [countStage]
  | cons y ys ih =>
    intro h
    by_cases hmatch : y.id == uid
    · have hfy : (f y).stage ≠ st := h y (List.mem_cons.mpr (Or.inl rfl)) hmatch
      have hfb : ite1 ((f y).stage == st) = 0 := by
        simp [ite1, beq_false_of_ne hfy]
      have hsel : selRun uid f y = f y := by simp [selRun, hmatch]
      have htail := ih (fun z hz => h z (List.mem_cons_of_mem y hz))
      calc
        countStage st ((y :: ys).map (selRun uid f))
            = countStage st (selRun uid f y :: ys.map (selRun uid f)) := by
              rw [List.map_cons]
        _ = countStage st (f y :: ys.map (selRun uid f)) := by rw [hsel]
        _ = ite1 ((f y).stage == st) + countStage st (ys.map (selRun uid f)) := by
              rw [countStage_cons]
        _ = 0 + countStage st (ys.map (selRun uid f)) := by rw [hfb]
        _ ≤ countStage st (ys.map (selRun uid f)) := by omega
        _ ≤ countStage st ys := htail
        _ ≤ ite1 (y.stage == st) + countStage st ys := by
              have := Nat.zero_le (ite1 (y.stage == st)); omega
        _ = countStage st (y :: ys) := by rw [countStage_cons]
    · have hsel : selRun uid f y = y := by simp [selRun, hmatch]
      have htail := ih (fun z hz => h z (List.mem_cons_of_mem y hz))
      calc
        countStage st ((y :: ys).map (selRun uid f))
            = countStage st (selRun uid f y :: ys.map (selRun uid f)) := by
              rw [List.map_cons]
        _ = countStage st (y :: ys.map (selRun uid f)) := by rw [hsel]
        _ = ite1 (y.stage == st) + countStage st (ys.map (selRun uid f)) := by
              rw [countStage_cons]
        _ ≤ ite1 (y.stage == st) + countStage st ys :=
              Nat.add_le_add_left htail _
        _ = countStage st (y :: ys) := by rw [countStage_cons]

/-- State-level DISPATCH bound: `setRun` raises the `st` count by ≤ 1 when at
most one run carries `id`. -/
theorem countStage_setRun_le (st : RunStage) (s : State) (id : String)
    (f : Run → Run)
    (h : (s.runs.filter (fun r => r.id == id)).length ≤ 1) :
    countStage st ((setRun s id f).runs) ≤ countStage st s.runs + 1 := by
  have hsu : (setRun s id f).runs = s.runs.map (selRun id f) := rfl
  rw [hsu]
  exact countStage_map_selRun_le st id f s.runs h

/-- State-level OUTCOME bound: `setRun` never raises the `st` count when the
replacement avoids `st`. -/
theorem countStage_setRun_le_of_notTarget (st : RunStage) (s : State) (id : String)
    (f : Run → Run)
    (h : ∀ y ∈ s.runs, y.id == id → (f y).stage ≠ st) :
    countStage st ((setRun s id f).runs) ≤ countStage st s.runs := by
  have hsu : (setRun s id f).runs = s.runs.map (selRun id f) := rfl
  rw [hsu]
  exact countStage_map_selRun_le_of_notTarget st id f s.runs h

/-- `setRun` preserves the run-list length. -/
theorem length_setRun_runs (s : State) (id : String) (f : Run → Run) :
    (setRun s id f).runs.length = s.runs.length := by
  rw [setRun_runs]
  exact List.length_map _

/-- With no run carrying `id`, `setRun` is the identity. -/
theorem setRun_eq_self_of_find_none (s : State) (id : String) (f : Run → Run)
    (h : findRun s id = none) : setRun s id f = s := by
  have hne : ∀ x ∈ s.runs, x.id ≠ id := by
    intro x hx hxeq
    have hnone := List.find?_eq_none.mp h x hx
    exact hnone (beq_eq_true_of_eq hxeq)
  have hmap : s.runs.map (selRun id f) = s.runs :=
    map_selRun_id_of_filter_nil id f s.runs (filter_id_nil s.runs id hne)
  show { s with runs := s.runs.map (selRun id f) } = s
  rw [hmap]

/-- A run whose id differs from `id` survives `setRun`. -/
theorem mem_setRun_of_id_ne (s : State) (id : String) (f : Run → Run) (r : Run)
    (hne : r.id ≠ id) (hr : r ∈ s.runs) : r ∈ (setRun s id f).runs := by
  rw [setRun_runs]
  exact List.mem_map.mpr ⟨r, hr, by simp [selRun, beq_false_of_ne hne]⟩

/-- Under an id-preserving replacement, `setRun` moves the named run to its
replacement (well-founded rewrite target). -/
theorem findRun_setRun (s : State) (id : String) (f : Run → Run) {r : Run}
    (hf : ∀ r ∈ s.runs, (f r).id = r.id)
    (h : findRun s id = some r) :
    findRun (setRun s id f) id = some (f r) := by
  obtain ⟨hrp, as, bs, hsplit, hno⟩ := List.find?_eq_some_iff_append.mp h
  show (setRun s id f).runs.find? (fun x => x.id == id) = some (f r)
  rw [setRun_runs, List.find?_eq_some_iff_append]
  refine ⟨?_, as.map (selRun id f), bs.map (selRun id f), ?_, ?_⟩
  · have hfr : (f r).id = r.id :=
      hf r (by rw [hsplit]; exact List.mem_append.mpr (Or.inr List.mem_cons_self))
    rw [hfr]
    exact hrp
  · rw [hsplit, List.map_append]
    have hsel : selRun id f r = f r := by simp [selRun, hrp]
    simp [List.map_cons, hsel]
  · intro a ha
    obtain ⟨x, hx, hax⟩ := List.mem_map.mp ha
    have hxn : !(x.id == id) = true := hno x hx
    by_cases hxid : x.id == id
    · simp [hxid] at hxn
    · have hsel : selRun id f x = x := by simp [selRun, hxid]
      rw [← hax, hsel]
      exact hxn

/-- If the id differs from the rewritten one, `find?` still finds the same run
after the selector map (id-preserving `f`). -/
theorem findRun_map_selRun_of_ne (L : List Run) (uid i : String) (f : Run → Run) {r : Run}
    (hf : ∀ x, (f x).id = x.id) (hne : i ≠ uid)
    (h : L.find? (fun r => r.id == i) = some r) :
    (L.map (selRun uid f)).find? (fun r => r.id == i) = some r := by
  obtain ⟨hrp, as, bs, hsplit, hno⟩ := List.find?_eq_some_iff_append.mp h
  have hne' : r.id ≠ uid := fun heq => hne ((LawfulBEq.eq_of_beq hrp).symm.trans heq)
  have hsel : selRun uid f r = r := by simp [selRun, beq_false_of_ne hne']
  rw [List.find?_eq_some_iff_append]
  refine ⟨hrp, as.map (selRun uid f), bs.map (selRun uid f), ?_, ?_⟩
  · rw [hsplit, List.map_append]
    simp [List.map_cons, hsel]
  · intro a ha
    obtain ⟨x, hx, hax⟩ := List.mem_map.mp ha
    have hxn : !(x.id == i) = true := hno x hx
    by_cases hxid : x.id == uid
    · -- `x` is rewritten, but `f` is id-preserving, so the searched id survives
      have hselx : selRun uid f x = f x := by simp [selRun, hxid]
      rw [← hax, hselx, hf x]
      exact hxn
    · have hselx : selRun uid f x = x := by simp [selRun, hxid]
      rw [← hax, hselx]
      exact hxn

/-- A run that survives a `filter` (its id is the searched one and it passes
the predicate) is still found by `find?` after filtering. -/
theorem findRun_filter_preserved (L : List Run) (q : Run → Bool) (i : String) (r : Run)
    (hr : L.find? (fun x => x.id == i) = some r) (hq : q r = true) :
    (L.filter q).find? (fun x => x.id == i) = some r := by
  obtain ⟨hrp, as, bs, hsplit, hno⟩ := List.find?_eq_some_iff_append.mp hr
  rw [List.find?_eq_some_iff_append]
  refine ⟨hrp, as.filter q, bs.filter q, ?_, ?_⟩
  · rw [hsplit, List.filter_append, List.filter_cons_of_pos hq]
  · intro a ha
    exact hno a ((List.mem_filter.mp ha).1)

/-! ## Guard extraction (Prop facts the Bool guards entail) -/

/-- `runExperimentGuard` entails run-id freshness (the iteration-2
uniqueness guard). -/
theorem runExperimentGuard_findRun_none {s : State} {runId : String}
    (h : runExperimentGuard s runId = true) : findRun s runId = none := by
  simp only [runExperimentGuard] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, hdec⟩ := h
  rw [decide_eq_true_eq] at hdec
  exact hdec

/-- `runExperimentGuard` entails no run in flight (the D1 hardening). -/
theorem runExperimentGuard_noPending {s : State} {runId : String}
    (h : runExperimentGuard s runId = true) : hasPendingRun s = false := by
  simp only [runExperimentGuard] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨hleft, _⟩ := h
  rw [Bool.and_eq_true] at hleft
  obtain ⟨_, hnot⟩ := hleft
  simp at hnot
  exact hnot

/-- A guard-satisfied `runCompleteGuard` names an existing Pending run. -/
theorem runCompleteGuard_findRun {s : State} {runId : String}
    (h : runCompleteGuard s runId = true) :
    ∃ r, findRun s runId = some r ∧ r.stage = .Pending := by
  match hf : findRun s runId with
  | none =>
      have hfalse : runCompleteGuard s runId = false := by
        simp [runCompleteGuard, hf]
      rw [hfalse] at h
      simp at h
  | some r =>
      simp [runCompleteGuard, hf] at h
      exact ⟨r, rfl, h⟩

/-- A guard-satisfied `logExperimentGuard` names an existing Completed run of
the CURRENT segment (the iteration-2 segment-scoping conjunct). -/
theorem logExperimentGuard_findRun {s : State} {runId : String} {status : LogStatus}
    {justification : Option String} {judgeApproved : Bool}
    (h : logExperimentGuard s runId status justification judgeApproved = true) :
    ∃ r, findRun s runId = some r ∧ r.stage = .Completed ∧ r.segment = s.segment := by
  match hf : findRun s runId with
  | none =>
      have hfalse : logExperimentGuard s runId status justification judgeApproved = false := by
        simp [logExperimentGuard, hf]
      rw [hfalse] at h
      simp at h
  | some r =>
      simp only [logExperimentGuard, hf] at h
      -- the guard chain is `sessionOpened && (stage && (segment && (keep && cap)))`
      rw [Bool.and_eq_true] at h
      obtain ⟨_, h1⟩ := h
      rw [Bool.and_eq_true] at h1
      obtain ⟨hstage, _⟩ := h1
      rw [Bool.and_eq_true] at hstage
      obtain ⟨hAB, _⟩ := hstage
      rw [Bool.and_eq_true] at hAB
      obtain ⟨hstage1, hseg⟩ := hAB
      have hbeq1 : (r.stage == .Completed) = decide (r.stage = .Completed) := rfl
      rw [hbeq1, decide_eq_true_eq] at hstage1
      have hbeq2 : (r.segment == s.segment) = decide (r.segment = s.segment) := rfl
      rw [hbeq2, decide_eq_true_eq] at hseg
      exact ⟨r, rfl, hstage1, hseg⟩

/-- Keep-gate extraction (AR-KEEP-CLEAN raw material, note 4 / D3
hardening): a guard-satisfied `keep` log names a Completed run of the current
segment that exited 0 and parsed a primary metric — OMP only WARNS on a dirty
keep (log-experiment.ts:96, :154-158); the model rejects it at the guard. -/
theorem logExperimentGuard_keep_clean {s : State} {runId : String}
    {justification : Option String} {judgeApproved : Bool}
    (h : logExperimentGuard s runId .keep justification judgeApproved = true) :
    ∃ r, findRun s runId = some r ∧ r.stage = .Completed ∧ r.segment = s.segment ∧
      r.exitCode = some 0 ∧ r.parsedMetric ≠ none := by
  obtain ⟨r, hr, hrstage, hrseg⟩ := logExperimentGuard_findRun h
  -- walk the guard chain to the keep conjunct
  simp only [logExperimentGuard, hr] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, h1⟩ := h
  rw [Bool.and_eq_true] at h1
  obtain ⟨h2, _⟩ := h1
  rw [Bool.and_eq_true] at h2
  obtain ⟨_, hkeep⟩ := h2
  -- status = .keep: the `!=` disjunct is false, so the required pair holds
  have hfalse : (LogStatus.keep != LogStatus.keep) = false := by decide
  have hred : (((r.exitCode == some 0 && r.parsedMetric != none) &&
      keepJustificationOK s r justification) && judgeApproved) = true := by
    simp only [hfalse, Bool.false_or] at hkeep
    exact hkeep
  rw [Bool.and_eq_true] at hred
  obtain ⟨hred', _⟩ := hred
  rw [Bool.and_eq_true] at hred'
  obtain ⟨hp, _⟩ := hred'
  -- hp : (r.exitCode == some 0 && r.parsedMetric != none) = true
  simp at hp
  exact ⟨r, hr, hrstage, hrseg, hp.1, hp.2⟩

/-- Keep-judge gate extraction: a guard-satisfied `keep` log requires
`judgeApproved = true` (event-local, not persisted in `State`). -/
theorem logExperimentGuard_keep_judged {s : State} {runId : String}
    {j : Option String} {judgeApproved : Bool}
    (h : logExperimentGuard s runId .keep j judgeApproved = true) :
    judgeApproved = true := by
  obtain ⟨r, hr, _, _⟩ := logExperimentGuard_findRun h
  simp only [logExperimentGuard, hr] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, h1⟩ := h
  rw [Bool.and_eq_true] at h1
  obtain ⟨h2, _⟩ := h1
  rw [Bool.and_eq_true] at h2
  obtain ⟨_, hkeep⟩ := h2
  have hfalse : (LogStatus.keep != LogStatus.keep) = false := by decide
  have hred : (((r.exitCode == some 0 && r.parsedMetric != none) &&
      keepJustificationOK s r j) && judgeApproved) = true := by
    simp only [hfalse, Bool.false_or] at hkeep
    exact hkeep
  rw [Bool.and_eq_true] at hred
  exact hred.2

/-- Cap-conjunct extraction (AR-CAP-BOUNDED raw material, note 5): a
guard-satisfied log with a cap set fires only strictly below the cap —
`segmentLoggedCount < cap` at log time. This is the LOG-GATE form of
AR-CAP-BOUNDED: the model does NOT support an unconditional
`segmentLoggedCount ≤ cap` (see the segmentLoggedCount family doc comment
below). -/
theorem logExperimentGuard_cap {s : State} {runId : String} {status : LogStatus} {cap : Nat}
    {justification : Option String} {judgeApproved : Bool}
    (h : logExperimentGuard s runId status justification judgeApproved = true)
    (hmax : s.maxIterations = some cap) :
    segmentLoggedCount s < cap := by
  obtain ⟨r, hr, _, _⟩ := logExperimentGuard_findRun h
  simp only [logExperimentGuard, hr] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, hcap⟩ := h
  rw [Bool.and_eq_true] at hcap
  obtain ⟨_, hcap⟩ := hcap
  rw [hmax] at hcap
  -- the match reduces on `some cap` to the coerced comparison
  have hred : decide (segmentLoggedCount s < cap) = true := hcap
  rw [decide_eq_true_eq] at hred
  exact hred

/-! ## Well-formed stage transitions via setRun -/

/-- `runCompleteEffect` finalizes exactly the named run: it was Pending (per
the guard) and is now Completed with the harness outcome. -/
theorem runCompleteEffect_findRun (s : State) (runId : String)
    (exitCode : Nat) (parsedMetric : Option Int)
    (h : runCompleteGuard s runId = true) :
    ∃ r, findRun s runId = some r ∧ r.stage = .Pending ∧
      findRun (runCompleteEffect s runId exitCode parsedMetric) runId =
        some { r with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric } := by
  obtain ⟨r, hr, hrstage⟩ := runCompleteGuard_findRun h
  refine ⟨r, hr, hrstage, ?_⟩
  exact findRun_setRun s runId
    (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
    (fun x _ => rfl) hr

/-- `logExperimentEffect` finalizes exactly the named run: it was Completed
of the current segment (per the guard) and is now Logged with the status. -/
theorem logExperimentEffect_findRun (s : State) (runId : String) (status : LogStatus)
    {justification : Option String} {judgeApproved : Bool}
    (h : logExperimentGuard s runId status justification judgeApproved = true) :
    ∃ r, findRun s runId = some r ∧ r.stage = .Completed ∧ r.segment = s.segment ∧
      findRun (logExperimentEffect s runId status) runId =
        some { r with stage := .Logged, logStatus := some status } := by
  obtain ⟨r, hr, hrstage, hrseg⟩ := logExperimentGuard_findRun h
  refine ⟨r, hr, hrstage, hrseg, ?_⟩
  exact findRun_setRun s runId
    (fun x => { x with stage := .Logged, logStatus := some status })
    (fun x _ => rfl) hr

/-! ## At-most-one Pending (AR-ONE-PENDING, single step) -/

/-- At most one run is in flight (the D1 hardening predicate). -/
def atMostOnePending (s : State) : Prop := pendingRunCount s ≤ 1

/-- A guard-satisfied `runExperimentEffect` leaves exactly one Pending run
(the guard's no-Pending conjunct plus the appended run). -/
theorem pendingRunCount_runExperimentEffect_eq_one (s : State) (runId : String)
    (h : runExperimentGuard s runId = true) :
    pendingRunCount (runExperimentEffect s runId) = 1 := by
  have h0 : countStage .Pending s.runs = 0 :=
    pendingRunCount_eq_zero_of_hasPendingRun_false (runExperimentGuard_noPending h)
  have hr : (runExperimentEffect s runId).runs = s.runs ++ [{ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none }] := rfl
  have h1 : countStage .Pending ([{ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none }] : List Run) = 1 := by
    simp [countStage, ite1]
  show countStage .Pending ((runExperimentEffect s runId).runs) = 1
  rw [hr, countStage_append_add, h0, h1]

/-- `runCompleteEffect` never raises the Pending count (Pending -> Completed). -/
theorem pendingRunCount_runCompleteEffect_le (s : State) (runId : String)
    (exitCode : Nat) (parsedMetric : Option Int) :
    pendingRunCount (runCompleteEffect s runId exitCode parsedMetric) ≤ pendingRunCount s :=
  countStage_setRun_le_of_notTarget .Pending s runId
    (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
    (fun y _ _ => by intro h; cases h)

/-- `logExperimentEffect` never raises the Pending count (Completed -> Logged). -/
theorem pendingRunCount_logExperimentEffect_le (s : State) (runId : String)
    (status : LogStatus) :
    pendingRunCount (logExperimentEffect s runId status) ≤ pendingRunCount s :=
  countStage_setRun_le_of_notTarget .Pending s runId
    (fun x => { x with stage := .Logged, logStatus := some status })
    (fun y _ _ => by intro h; cases h)

/-- SINGLE-STEP AR-ONE-PENDING: `step` preserves at-most-one Pending run.
`InitExperiment` can only drop Pending runs (abandon path, note 15);
`RunExperiment` is guard-blocked while one is in flight (D1 hardening);
`RunComplete`/`LogExperiment` move a run out of Pending; every other event
leaves the run list untouched. A3 lifts this over `StepStar`. -/
theorem atMostOnePending_of_step {s : State} {e : Event} {s' : State} (h : step s e s')
    (hinv : atMostOnePending s) : atMostOnePending s' := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hr : (initExperimentEffect s dir cap).runs = s.runs.filter (fun r => r.stage != .Pending) := by
        simp only [initExperimentEffect]
        split <;> rfl
      have h0 : countStage .Pending (s.runs.filter (fun r => r.stage != .Pending)) = 0 :=
        countStage_eq_zero_of_notTarget .Pending _ (fun p hp => by
          have hpf := (List.mem_filter.mp hp).2
          intro heq
          have hfalse : (p.stage != .Pending) = false := by simp [heq]
          rw [hfalse] at hpf
          exact absurd hpf (by decide))
      show countStage .Pending ((initExperimentEffect s dir cap).runs) ≤ 1
      rw [hr, h0]
      omega
  | NewSegment baseline =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | RunExperiment runId =>
      obtain ⟨hg, rfl⟩ := h
      show pendingRunCount (runExperimentEffect s runId) ≤ 1
      have h1 := pendingRunCount_runExperimentEffect_eq_one s runId hg
      omega
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨_, rfl⟩ := h
      show pendingRunCount (runCompleteEffect s runId exitCode parsedMetric) ≤ 1
      exact Nat.le_trans (pendingRunCount_runCompleteEffect_le s runId exitCode parsedMetric) hinv
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨_, rfl⟩ := h
      show pendingRunCount (logExperimentEffect s runId status) ≤ 1
      exact Nat.le_trans (pendingRunCount_logExperimentEffect_le s runId status) hinv
  | UpdateNotes body =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hr : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      show countStage .Pending ((clearAutoresearchEffect s branch).runs) ≤ 1
      rw [hr]
      exact hinv
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      exact hinv
  | BudgetExhausted =>
      obtain ⟨_, rfl⟩ := h
      exact hinv

/-! ## Run-id uniqueness (iteration-2 hardening) -/

/-- No two runs share an id (well-foundedness precondition for `setRun`: the
iteration-2 `runExperimentGuard` rejects duplicate ids). -/
def noDupRunIds (s : State) : Prop := List.Nodup (s.runs.map Run.id)

/-- `findRun` freshness (the guard's `findRun s id = none`) is exactly "id not
among the run ids". -/
theorem findRun_eq_none_iff (s : State) (id : String) :
    findRun s id = none ↔ id ∉ s.runs.map Run.id := by
  constructor
  · intro h
    simp only [findRun, List.find?_eq_none] at h
    intro hm
    obtain ⟨r, hr, hid⟩ := List.mem_map.mp hm
    exact (h r hr) (beq_eq_true_of_eq hid)
  · intro h
    have h2 : ∀ x ∈ s.runs, ¬(x.id == id) = true :=
      fun x hx hpx => h (List.mem_map.mpr ⟨x, hx, LawfulBEq.eq_of_beq hpx⟩)
    have h3 : s.runs.find? (fun r => r.id == id) = none := by
      rw [List.find?_eq_none]
      exact h2
    exact h3

/-- An id-preserving selector map leaves the id list unchanged. -/
theorem map_id_selRun (L : List Run) (uid : String) (f : Run → Run)
    (hf : ∀ u ∈ L, (f u).id = u.id) :
    (L.map (selRun uid f)).map Run.id = L.map Run.id := by
  induction L with
  | nil => rfl
  | cons y ys ih =>
    simp only [List.map_cons, selRun]
    by_cases hmatch : y.id == uid
    · have hy := hf y (List.mem_cons.mpr (Or.inl rfl))
      simp [hmatch, hy, ih (fun u hu => hf u (List.mem_cons_of_mem y hu))]
    · simp [hmatch, ih (fun u hu => hf u (List.mem_cons_of_mem y hu))]

/-- Filtering preserves id-uniqueness (the `InitExperiment` abandon path). -/
theorem nodup_map_filter (p : Run → Bool) : ∀ (L : List Run),
    List.Nodup (L.map Run.id) → List.Nodup ((L.filter p).map Run.id) := by
  intro L
  induction L with
  | nil => intro _; exact List.nodup_nil
  | cons y ys ih =>
    intro hn
    rw [List.map_cons] at hn
    obtain ⟨hyn, hns⟩ := List.nodup_cons.mp hn
    by_cases hpy : p y
    · rw [List.filter_cons_of_pos hpy, List.map_cons]
      refine List.nodup_cons.mpr ⟨?_, ih hns⟩
      intro hmem
      obtain ⟨x, hx, hxy⟩ := List.mem_map.mp hmem
      exact hyn (List.mem_map.mpr ⟨x, (List.mem_filter.mp hx).1, hxy⟩)
    · rw [List.filter_cons_of_neg hpy]
      exact ih hns

/-- SINGLE-STEP id-uniqueness preservation: `step` keeps run ids unique.
Only `RunExperiment` inserts (the guard rejects an id already in the ledger —
iteration-2 hardening), `InitExperiment` filters (sublist), and
`RunComplete`/`LogExperiment` rewrite rows id-preservingly; every other event
leaves the run list untouched. -/
theorem noDupRunIds_of_step {s : State} {e : Event} {s' : State} (h : step s e s')
    (hn : noDupRunIds s) : noDupRunIds s' := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hr : (initExperimentEffect s dir cap).runs = s.runs.filter (fun r => r.stage != .Pending) := by
        simp only [initExperimentEffect]
        split <;> rfl
      show List.Nodup ((initExperimentEffect s dir cap).runs.map Run.id)
      rw [hr]
      exact nodup_map_filter (fun r => r.stage != .Pending) s.runs hn
  | NewSegment baseline =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | RunExperiment runId =>
      obtain ⟨hg, rfl⟩ := h
      have hnone : findRun s runId = none := runExperimentGuard_findRun_none hg
      show List.Nodup ((runExperimentEffect s runId).runs.map Run.id)
      have hr : (runExperimentEffect s runId).runs = s.runs ++ [{ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none }] := rfl
      rw [hr]
      have hmap : (s.runs ++ ([{ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none }] : List Run)).map Run.id = s.runs.map Run.id ++ [runId] := by
        simp [List.map_append]
      rw [hmap]
      rw [findRun_eq_none_iff] at hnone
      refine List.nodup_append.mpr ⟨hn, ?_, ?_⟩
      · exact List.nodup_cons.mpr ⟨List.not_mem_nil, List.nodup_nil⟩
      · intro a ha b hb
        rw [List.mem_singleton] at hb
        subst hb
        intro heq
        exact hnone (by rwa [← heq])
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨_, rfl⟩ := h
      have hm : (runCompleteEffect s runId exitCode parsedMetric).runs.map Run.id = s.runs.map Run.id := by
        have h1 : (runCompleteEffect s runId exitCode parsedMetric).runs = (setRun s runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })).runs := rfl
        rw [h1, setRun_runs]
        exact map_id_selRun s.runs runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }) (fun u _ => rfl)
      show List.Nodup ((runCompleteEffect s runId exitCode parsedMetric).runs.map Run.id)
      rw [hm]
      exact hn
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨_, rfl⟩ := h
      have hm : (logExperimentEffect s runId status).runs.map Run.id = s.runs.map Run.id := by
        have h1 : (logExperimentEffect s runId status).runs = (setRun s runId (fun x => { x with stage := .Logged, logStatus := some status })).runs := rfl
        rw [h1, setRun_runs]
        exact map_id_selRun s.runs runId (fun x => { x with stage := .Logged, logStatus := some status }) (fun u _ => rfl)
      show List.Nodup ((logExperimentEffect s runId status).runs.map Run.id)
      rw [hm]
      exact hn
  | UpdateNotes body =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hr : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      show List.Nodup ((clearAutoresearchEffect s branch).runs.map Run.id)
      rw [hr]
      exact hn
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      exact hn
  | BudgetExhausted =>
      obtain ⟨_, rfl⟩ := h
      exact hn

/-- Uniqueness implies at most one run carries a given id (the hypothesis the
DISPATCH bound needs). -/
theorem filter_length_le_one_of_nodup_map_id (L : List Run) (id : String)
    (hn : List.Nodup (L.map Run.id)) :
    (L.filter (fun r => r.id == id)).length ≤ 1 := by
  induction L with
  | nil => simp
  | cons y ys ih =>
    rw [List.map_cons] at hn
    obtain ⟨hyn, hns⟩ := List.nodup_cons.mp hn
    have ih' := ih hns
    by_cases hmatch : y.id == id
    · have hnil : ys.filter (fun r => r.id == id) = [] := by
        apply filter_id_nil
        intro z hz hzeq
        have hzy : z.id = y.id :=
          hzeq.trans (LawfulBEq.eq_of_beq hmatch).symm
        exact hyn (List.mem_map.mpr ⟨z, hz, hzy⟩)
      have hcons : (y :: ys).filter (fun r => r.id == id) = y :: ys.filter (fun r => r.id == id) := by
        simp [hmatch]
      rw [hcons, hnil]
      simp
    · have hcons : (y :: ys).filter (fun r => r.id == id) = ys.filter (fun r => r.id == id) := by
        simp [hmatch]
      rw [hcons]
      exact ih'

theorem filter_length_le_one_of_noDupRunIds (s : State) (id : String)
    (h : noDupRunIds s) : (s.runs.filter (fun r => r.id == id)).length ≤ 1 :=
  filter_length_le_one_of_nodup_map_id s.runs id h

/-! ## Logged is terminal (AR-LOG-ONCE, single step) -/

/-- SINGLE-STEP AR-LOG-ONCE: a `Logged` run is terminal — no event moves it
out of `Logged` (the same record survives, log status included). Only
`LogExperiment` writes `.Logged`, and its guard requires the target to be
`Completed`; `RunComplete` requires `Pending`; `InitExperiment` only removes
`Pending` runs. A3 lifts this over `StepStar`. -/
theorem logged_stage_of_step {s : State} {e : Event} {s' : State} (h : step s e s') (i : String) (r : Run)
    (hr : findRun s i = some r) (hstage : r.stage = .Logged) :
    findRun s' i = some r := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      show (initExperimentEffect s dir cap).runs.find? (fun x => x.id == i) = some r
      have hrruns : (initExperimentEffect s dir cap).runs = s.runs.filter (fun r => r.stage != .Pending) := by
        simp only [initExperimentEffect]
        split <;> rfl
      rw [hrruns]
      exact findRun_filter_preserved s.runs (fun x => x.stage != .Pending) i r hr (by simp [hstage])
  | NewSegment baseline =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | RunExperiment runId =>
      obtain ⟨_, rfl⟩ := h
      show (runExperimentEffect s runId).runs.find? (fun x => x.id == i) = some r
      have hrruns : (runExperimentEffect s runId).runs = s.runs ++ ([{ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none }] : List Run) := rfl
      have hfind : s.runs.find? (fun x => x.id == i) = some r := hr
      rw [hrruns, List.find?_append, hfind]
      rfl
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨hg, rfl⟩ := h
      obtain ⟨r0, hr0, hr0stage⟩ := runCompleteGuard_findRun hg
      have hne : i ≠ runId := by
        intro heq
        have hr' : findRun s runId = some r := by rw [← heq]; exact hr
        have hrr : r = r0 := Option.some.inj (hr'.symm.trans hr0)
        have hpl : r.stage = .Pending := by rw [hrr]; exact hr0stage
        exact RunStage.noConfusion (hstage.symm.trans hpl)
      exact findRun_map_selRun_of_ne s.runs runId i
        (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
        (fun x => rfl) hne hr
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨hg, rfl⟩ := h
      obtain ⟨r0, hr0, hr0stage, _⟩ := logExperimentGuard_findRun hg
      have hne : i ≠ runId := by
        intro heq
        have hr' : findRun s runId = some r := by rw [← heq]; exact hr
        have hrr : r = r0 := Option.some.inj (hr'.symm.trans hr0)
        have hpc : r.stage = .Completed := by rw [hrr]; exact hr0stage
        exact RunStage.noConfusion (hstage.symm.trans hpc)
      exact findRun_map_selRun_of_ne s.runs runId i
        (fun x => { x with stage := .Logged, logStatus := some status })
        (fun x => rfl) hne hr
  | UpdateNotes body =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      show (clearAutoresearchEffect s branch).runs.find? (fun x => x.id == i) = some r
      have hrruns : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      rw [hrruns]
      exact hr
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      exact hr
  | BudgetExhausted =>
      obtain ⟨_, rfl⟩ := h
      exact hr

/-! ## Segment scoping (iteration-2 hardening support) -/

/-- Every run is tagged with a segment at most the current one (runs are
created tagged with the current segment; only `NewSegment` raises it). -/
def runsInCurrentSegment (s : State) : Prop := ∀ r ∈ s.runs, r.segment ≤ s.segment

theorem runsInCurrentSegment_of_step {s : State} {e : Event} {s' : State} (h : step s e s')
    (hv : runsInCurrentSegment s) : runsInCurrentSegment s' := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact hv
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hrruns : (initExperimentEffect s dir cap).runs = s.runs.filter (fun x => x.stage != .Pending) := by
        simp only [initExperimentEffect]
        split <;> rfl
      have hseg : (initExperimentEffect s dir cap).segment = s.segment := by
        simp only [initExperimentEffect]
        split <;> rfl
      intro r hr
      rw [hrruns] at hr
      rw [hseg]
      exact hv r ((List.mem_filter.mp hr).1)
  | NewSegment baseline =>
      obtain ⟨_, rfl⟩ := h
      intro r hr
      have hle := hv r hr
      show r.segment ≤ s.segment + 1
      omega
  | RunExperiment runId =>
      obtain ⟨_, rfl⟩ := h
      intro r hr
      obtain h' | h' := List.mem_append.mp hr
      · exact hv r h'
      · have hrw : r = { id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none } := List.mem_singleton.mp h'
        rw [hrw]
        have h1 : ({ id := runId, segment := s.segment, stage := .Pending, exitCode := none, parsedMetric := none, logStatus := none } : Run).segment = s.segment := rfl
        have h2 : (runExperimentEffect s runId).segment = s.segment := rfl
        rw [h1, h2]
        exact Nat.le_refl _
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨_, rfl⟩ := h
      intro r hr
      have hrw : r ∈ s.runs.map (selRun runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })) := hr
      obtain ⟨x, hx, hrx⟩ := List.mem_map.mp hrw
      by_cases hmatch : x.id == runId
      · have hsel : selRun runId (fun y => { y with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }) x = { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric } := by simp [selRun, hmatch]
        rw [← hrx, hsel]
        exact hv x hx
      · have hsel : selRun runId (fun y => { y with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric }) x = x := by simp [selRun, hmatch]
        rw [← hrx, hsel]
        exact hv x hx
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨_, rfl⟩ := h
      intro r hr
      have hrw : r ∈ s.runs.map (selRun runId (fun x => { x with stage := .Logged, logStatus := some status })) := hr
      obtain ⟨x, hx, hrx⟩ := List.mem_map.mp hrw
      by_cases hmatch : x.id == runId
      · have hsel : selRun runId (fun y => { y with stage := .Logged, logStatus := some status }) x = { x with stage := .Logged, logStatus := some status } := by simp [selRun, hmatch]
        rw [← hrx, hsel]
        exact hv x hx
      · have hsel : selRun runId (fun y => { y with stage := .Logged, logStatus := some status }) x = x := by simp [selRun, hmatch]
        rw [← hrx, hsel]
        exact hv x hx
  | UpdateNotes body =>
      obtain ⟨_, rfl⟩ := h
      exact hv
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      exact hv
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      exact hv
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hrruns : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      have hseg : (clearAutoresearchEffect s branch).segment = s.segment := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      intro r hr
      rw [hrruns] at hr
      rw [hseg]
      exact hv r hr
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      exact hv
  | BudgetExhausted =>
      obtain ⟨_, rfl⟩ := h
      exact hv

/-- `NewSegment` restarts the per-segment logged counter at 0 (no run is
tagged with the new segment yet). -/
theorem segmentLoggedCount_newSegmentEffect (s : State) (baseline : String)
    (hv : runsInCurrentSegment s) :
    segmentLoggedCount (newSegmentEffect s baseline) = 0 := by
  have hnil : (newSegmentEffect s baseline).runs.filter (fun r => r.segment == (newSegmentEffect s baseline).segment) = [] :=
    filter_eq_nil_of_not _ _ (fun x hx => by
      apply beq_false_of_ne
      show x.segment ≠ s.segment + 1
      have hle := hv x hx
      omega)
  show countStage .Logged ((newSegmentEffect s baseline).runs.filter (fun r => r.segment == (newSegmentEffect s baseline).segment)) = 0
  rw [hnil]
  rfl

/-- Generic counter arithmetic for the selector map: with a unique match `z`
(counted by `st` after replacement, not before, in-segment), the in-segment
`st` count grows by exactly 1. -/
theorem countStage_filter_map_selRun_of_nodup
    (st : RunStage) (L : List Run) (uid : String) (f : Run → Run) (seg : Nat)
    (hn : List.Nodup (L.map Run.id))
    (z : Run) (hz : z ∈ L) (hzid : (z.id == uid) = true) (hzseg : (z.segment == seg) = true)
    (hst : z.stage ≠ st) (hfz : ((f z).stage == st) = true)
    (hfzseg : ((f z).segment == seg) = true) :
    countStage st ((L.map (selRun uid f)).filter (fun r => r.segment == seg))
        = countStage st (L.filter (fun r => r.segment == seg)) + 1 := by
  obtain ⟨pre, post, hsplit, hznp⟩ := List.eq_append_cons_of_mem hz
  -- Uniqueness: no element of `pre` or `post` carries `uid` (else the id list
  -- would repeat `z.id`).
  have hLmap : L.map Run.id = pre.map Run.id ++ (z.id :: post.map Run.id) := by
    rw [hsplit]
    simp [List.map_append]
  have hnd : List.Nodup (pre.map Run.id ++ (z.id :: post.map Run.id)) := by
    rw [← hLmap]
    exact hn
  obtain ⟨_, hcons, hdisj⟩ := List.nodup_append.mp hnd
  have hnotin : z.id ∉ post.map Run.id := (List.nodup_cons.mp hcons).1
  have hpre : ∀ x ∈ pre, x.id ≠ uid := by
    intro x hx hxid
    have hxi : x.id ∈ pre.map Run.id := List.mem_map.mpr ⟨x, hx, rfl⟩
    have hzmid : z.id ∈ (z.id :: post.map Run.id) := List.mem_cons_self
    have hxy : x.id = z.id := hxid.trans (LawfulBEq.eq_of_beq hzid).symm
    exact (hdisj x.id hxi z.id hzmid) hxy
  have hpost : ∀ x ∈ post, x.id ≠ uid := by
    intro x hx hxid
    exact hnotin (List.mem_map.mpr ⟨x, hx, hxid.trans (LawfulBEq.eq_of_beq hzid).symm⟩)
  have hmaps : L.map (selRun uid f) = pre ++ f z :: post := by
    have h1 : pre.map (selRun uid f) = pre :=
      map_selRun_id_of_filter_nil uid f pre (filter_id_nil pre uid hpre)
    have h2 : post.map (selRun uid f) = post :=
      map_selRun_id_of_filter_nil uid f post (filter_id_nil post uid hpost)
    have h3 : selRun uid f z = f z := by simp [selRun, hzid]
    rw [hsplit, List.map_append, List.map_cons, h1, h2, h3]
  have hLfilter : L.filter (fun r => r.segment == seg) = pre.filter (fun r => r.segment == seg) ++ z :: post.filter (fun r => r.segment == seg) := by
    have hcons : (z :: post).filter (fun r => r.segment == seg) = z :: post.filter (fun r => r.segment == seg) := by
      simp [hzseg]
    rw [hsplit, List.filter_append, hcons]
  have hmapfilter : (L.map (selRun uid f)).filter (fun r => r.segment == seg) = pre.filter (fun r => r.segment == seg) ++ f z :: post.filter (fun r => r.segment == seg) := by
    have hcons : (f z :: post).filter (fun r => r.segment == seg) = f z :: post.filter (fun r => r.segment == seg) := by
      simp [hfzseg]
    rw [hmaps, List.filter_append, hcons]
  rw [hLfilter, hmapfilter]
  have hst0 : ite1 (z.stage == st) = 0 := by
    simp [ite1, beq_false_of_ne hst]
  have hfz1 : ite1 ((f z).stage == st) = 1 := by
    simp [ite1, hfz]
  have hc1 : countStage st (pre.filter (fun r => r.segment == seg) ++ z :: post.filter (fun r => r.segment == seg)) = countStage st (pre.filter (fun r => r.segment == seg)) + ite1 (z.stage == st) + countStage st (post.filter (fun r => r.segment == seg)) := by
    rw [countStage_append_add, countStage_cons]
    omega
  have hc2 : countStage st (pre.filter (fun r => r.segment == seg) ++ f z :: post.filter (fun r => r.segment == seg)) = countStage st (pre.filter (fun r => r.segment == seg)) + ite1 ((f z).stage == st) + countStage st (post.filter (fun r => r.segment == seg)) := by
    rw [countStage_append_add, countStage_cons]
    omega
  rw [hc2, hc1, hst0, hfz1]
  omega

/-- A guard-satisfied `LogExperiment` raises the current segment's logged
counter by exactly 1 (under id-uniqueness) — the counter arithmetic
AR-CAP-BOUNDED needs: guard says `segmentLoggedCount < cap`, so after the log
`segmentLoggedCount ≤ cap`, and the cap-induced mode-off keeps it there. -/
theorem segmentLoggedCount_logExperimentEffect (s : State) (runId : String)
    (status : LogStatus) {justification : Option String} {judgeApproved : Bool}
    (hn : noDupRunIds s) (h : logExperimentGuard s runId status justification judgeApproved = true) :
    segmentLoggedCount (logExperimentEffect s runId status) = segmentLoggedCount s + 1 := by
  obtain ⟨r, hr, hrstage, hrseg⟩ := logExperimentGuard_findRun h
  obtain ⟨hrp, _, _, hsplit, _⟩ := List.find?_eq_some_iff_append.mp hr
  have hrin : r ∈ s.runs := by
    rw [hsplit]
    exact List.mem_append.mpr (Or.inr List.mem_cons_self)
  have hruns : (logExperimentEffect s runId status).runs = s.runs.map (selRun runId (fun x => { x with stage := .Logged, logStatus := some status })) := rfl
  have hkey : countStage .Logged ((s.runs.map (selRun runId (fun x => { x with stage := .Logged, logStatus := some status }))).filter (fun x => x.segment == s.segment)) = countStage .Logged (s.runs.filter (fun x => x.segment == s.segment)) + 1 :=
    countStage_filter_map_selRun_of_nodup .Logged s.runs runId
      (fun x => { x with stage := .Logged, logStatus := some status }) s.segment
      hn r hrin hrp
      (beq_eq_true_of_eq hrseg)
      (fun hh => RunStage.noConfusion (hrstage.symm.trans hh))
      (by exact beq_refl RunStage.Logged)
      (beq_eq_true_of_eq hrseg)
  show countStage .Logged ((logExperimentEffect s runId status).runs.filter (fun x => x.segment == (logExperimentEffect s runId status).segment)) = countStage .Logged (s.runs.filter (fun x => x.segment == s.segment)) + 1
  rw [hruns]
  exact hkey

/-! ## Session list (open/close bookkeeping, branch-scoped clear) -/

/-- `InitExperiment` opens at most one session: it appends a branch-tagged
open session record only when the active branch has no open session (one
open per branch, note 6). -/
theorem hasOpenSessionOn_after_init (s : State) (dir : MetricDirection) (cap : Option Nat) :
    hasOpenSessionOn (initExperimentEffect s dir cap) s.activeBranch = true := by
  have key : initExperimentEffect s dir cap = if hasOpenSessionOn s s.activeBranch then ({ s with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s.runs.filter (fun r => r.stage != .Pending) } : State) else ({ s with metricDirection := dir, maxIterations := cap, armedResume := true, nudgeCount := 0, runs := s.runs.filter (fun r => r.stage != .Pending), sessions := s.sessions ++ [{ branch := s.activeBranch, closed := false }] } : State) := rfl
  rw [key]
  split
  · assumption
  · show (s.sessions ++ ([{ branch := s.activeBranch, closed := false }] : List Session)).any (fun x => x.branch == s.activeBranch && !x.closed) = true
    rw [List.any_append]
    have hnew : ([{ branch := s.activeBranch, closed := false }] : List Session).any (fun x => x.branch == s.activeBranch && !x.closed) = true := by
      simp
    rw [hnew]
    simp

/-- Any-list helper: `any` is false when every element fails the predicate. -/
theorem any_eq_false_of_forall {α : Type} (p : α → Bool) : ∀ (L : List α),
    (∀ x ∈ L, p x = false) → L.any p = false := by
  intro L
  induction L with
  | nil => intro _; rfl
  | cons y ys ih =>
    intro h
    have hy := h y (List.mem_cons.mpr (Or.inl rfl))
    have hys : ∀ x ∈ ys, p x = false := fun x hx => h x (List.mem_cons_of_mem y hx)
    rw [List.any_cons, hy]
    exact ih hys

/-- `ClearAutoresearch` rewrites only the sessions tagged with the target
branch (close them; leave everything else alone). -/
theorem clear_sessions_eq (s : State) (branch : String) :
    (clearAutoresearchEffect s branch).sessions =
      s.sessions.map (fun x => if x.branch == branch then { x with closed := true } else x) := by
  simp only [clearAutoresearchEffect]
  split <;> rfl

/-- Each session produced by the clear-map fails the open-session predicate on
the cleared branch: either it was closed, or it is not on the branch. -/
theorem clear_elem_not_open (x : Session) (branch : String) :
    ((if x.branch == branch then { x with closed := true } else x).branch == branch &&
      !((if x.branch == branch then { x with closed := true } else x).closed)) = false := by
  have hbool : ∀ (b : Bool), b = true ∨ b = false := fun b => by cases b <;> simp
  rcases hbool (x.branch == branch) with hxb | hxb
  · have hf : (if x.branch == branch then { x with closed := true } else x) =
        { x with closed := true } := by
      simp [hxb]
    rw [hf]
    have hb : ({ x with closed := true } : Session).branch = x.branch := rfl
    have hc : ({ x with closed := true } : Session).closed = true := rfl
    rw [hb, hc, hxb]
    rfl
  · have hf : (if x.branch == branch then { x with closed := true } else x) = x := by
      simp [hxb]
    rw [hf, hxb]
    rfl

/-- After clearing branch `b`, no session on `b` is open. -/
theorem closed_after_clear (s : State) (branch : String) :
    hasOpenSessionOn (clearAutoresearchEffect s branch) branch = false := by
  simp only [hasOpenSessionOn, clear_sessions_eq, List.any_map]
  apply any_eq_false_of_forall
  intro x _
  exact clear_elem_not_open x branch

/-- Pointwise: for `b ≠ b'`, the clear-map on `b` leaves the `b'` open-session
predicate unchanged for every session. -/
theorem clear_elem_eq_other (x : Session) (b b' : String) (hne : b ≠ b') :
    ((if x.branch == b then { x with closed := true } else x).branch == b' &&
      !((if x.branch == b then { x with closed := true } else x).closed)) =
      ((x.branch == b') && !x.closed) := by
  have hbool : ∀ (b : Bool), b = true ∨ b = false := fun b => by cases b <;> simp
  rcases hbool (x.branch == b) with hxb | hxb
  · have hbb' : (b == b') = false := beq_false_of_ne hne
    have hxb' : x.branch = b := LawfulBEq.eq_of_beq hxb
    have hL : ((if x.branch == b then { x with closed := true } else x).branch == b' &&
        !((if x.branch == b then { x with closed := true } else x).closed)) = false := by
      have hf : (if x.branch == b then { x with closed := true } else x) =
          { x with closed := true } := by
        simp [hxb]
      rw [hf]
      have hb : ({ x with closed := true } : Session).branch = x.branch := rfl
      have hc : ({ x with closed := true } : Session).closed = true := rfl
      rw [hb, hc, hxb', hbb']
      rfl
    have hR : ((x.branch == b') && !x.closed) = false := by
      rw [hxb', hbb']
      rfl
    exact hL.trans hR.symm
  · simp [hxb]

/-- SINGLE-STEP AR-BRANCH-SCOPED-CLEAR (D2 hardening), part 1: clearing
branch `b` never touches the open-session state of another branch `b'`. -/
theorem hasOpenSessionOn_clear_ne (s : State) (b b' : String) (hne : b ≠ b') :
    hasOpenSessionOn (clearAutoresearchEffect s b) b' = hasOpenSessionOn s b' := by
  simp only [hasOpenSessionOn, clear_sessions_eq, List.any_map]
  congr
  ext x
  exact clear_elem_eq_other x b b' hne

/-- SINGLE-STEP AR-BRANCH-SCOPED-CLEAR (D2 hardening), part 2: clearing a
branch that is NOT the active one leaves the mode, the resume arm and the run
ledger untouched (only the target branch's sessions are closed). -/
theorem clear_ne_activeBranch (s : State) (b : String) (hne : b ≠ s.activeBranch) :
    (clearAutoresearchEffect s b).sessionOpened = s.sessionOpened ∧
      (clearAutoresearchEffect s b).armedResume = s.armedResume ∧
      (clearAutoresearchEffect s b).runs = s.runs := by
  have hb : (b == s.activeBranch) = false := beq_false_of_ne hne
  have key : clearAutoresearchEffect s b = { s with sessions := s.sessions.map (fun x => if x.branch == b then { x with closed := true } else x) } := by
    simp [clearAutoresearchEffect, hb]
  rw [key]
  exact ⟨rfl, rfl, rfl⟩

/-- A session on another branch survives the clear unchanged. -/
theorem clear_preserves_other_sessions (s : State) (b : String) (x : Session)
    (hx : x ∈ s.sessions) (hne : x.branch ≠ b) :
    x ∈ (clearAutoresearchEffect s b).sessions := by
  rw [clear_sessions_eq]
  exact List.mem_map.mpr ⟨x, hx, by simp [beq_false_of_ne hne]⟩

/-! ## Nudge budget (AR-NUDGE-BOUNDED, single step) -/

/-- The resume guard entails the nudge budget (note 10): `ContinueLoop` can
fire only while `nudgeCount < maxAutoresearchNudges`. -/
theorem continueLoopGuard_nudge_lt {s : State} (h : continueLoopGuard s = true) :
    s.nudgeCount < maxAutoresearchNudges := by
  simp only [continueLoopGuard] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨_, hN⟩ := h
  rw [decide_eq_true_eq] at hN
  exact hN

/-- `ContinueLoop` raises `nudgeCount` by exactly 1 (Model
`continueLoopEffect`). -/
theorem continueLoopEffect_nudge_count (s : State) :
    (continueLoopEffect s).nudgeCount = s.nudgeCount + 1 := rfl

/-- The three arming effects reset the nudge budget to 0 (Model
`initExperimentEffect` / `runExperimentEffect` / `logExperimentEffect`):
tool activity is progress; the budget measures consecutive nudges. -/
theorem initExperimentEffect_nudge_zero (s : State) (direction : MetricDirection)
    (cap : Option Nat) :
    (initExperimentEffect s direction cap).nudgeCount = 0 := by
  simp only [initExperimentEffect]
  split <;> rfl

theorem runExperimentEffect_nudge_zero (s : State) (runId : String) :
    (runExperimentEffect s runId).nudgeCount = 0 := rfl

theorem logExperimentEffect_nudge_zero (s : State) (runId : String) (status : LogStatus) :
    (logExperimentEffect s runId status).nudgeCount = 0 := rfl

/-- SINGLE-STEP AR-NUDGE-BOUNDED (note 10): `step` never pushes the nudge
counter past the cap. `ContinueLoop` bumps by 1 but its guard requires
`< cap`; the three arming tools (init/run/log — tool activity is progress)
reset to 0; `RunComplete` and every other event leave it untouched. A3 lifts
this over `StepStar`. -/
theorem nudgeCount_le_of_step {s : State} {e : Event} {s' : State}
    (h : step s e s') (hn : s.nudgeCount ≤ maxAutoresearchNudges) :
    s'.nudgeCount ≤ maxAutoresearchNudges := by
  cases e with
  | StartAutoresearch goal => obtain ⟨_, rfl⟩ := h; exact hn
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hn0 : (initExperimentEffect s dir cap).nudgeCount = 0 := by
        simp only [initExperimentEffect]
        split <;> rfl
      rw [hn0]
      exact Nat.zero_le _
  | NewSegment baseline => obtain ⟨_, rfl⟩ := h; exact hn
  | RunExperiment runId =>
      obtain ⟨_, rfl⟩ := h
      have hn0 : (runExperimentEffect s runId).nudgeCount = 0 := rfl
      rw [hn0]
      exact Nat.zero_le _
  | RunComplete runId exitCode parsedMetric => obtain ⟨_, rfl⟩ := h; exact hn
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨_, rfl⟩ := h
      have hn0 : (logExperimentEffect s runId status).nudgeCount = 0 := rfl
      rw [hn0]
      exact Nat.zero_le _
  | UpdateNotes body => obtain ⟨_, rfl⟩ := h; exact hn
  | ContinueLoop =>
      obtain ⟨hg, rfl⟩ := h
      have hlt := continueLoopGuard_nudge_lt hg
      have hn1 : (continueLoopEffect s).nudgeCount = s.nudgeCount + 1 := rfl
      omega
  | StopAutoresearch => obtain ⟨_, rfl⟩ := h; exact hn
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hn0 : (clearAutoresearchEffect s branch).nudgeCount = s.nudgeCount := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      rw [hn0]
      exact hn
  | Escalate summary directions => obtain ⟨_, rfl⟩ := h; exact hn
  | BudgetExhausted => obtain ⟨_, rfl⟩ := h; exact hn

/-! ## Resume arming (AR-RESUME-ARMED, single step) -/

/-- The resume guard entails the arm (note 9): `ContinueLoop` fires only
when `armedResume` is set by an arming event. -/
theorem continueLoopGuard_armed {s : State} (h : continueLoopGuard s = true) :
    s.armedResume = true := by
  simp only [continueLoopGuard] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨h1, _⟩ := h
  rw [Bool.and_eq_true] at h1
  obtain ⟨h2, _⟩ := h1
  rw [Bool.and_eq_true] at h2
  obtain ⟨h3, _⟩ := h2
  rw [Bool.and_eq_true] at h3
  obtain ⟨_, harm⟩ := h3
  exact harm

/-- Without the arm, `ContinueLoop` is blocked outright (note 9): no
fabricated resume. -/
theorem continueLoopGuard_false_of_not_armed (s : State) (h : s.armedResume = false) :
    continueLoopGuard s = false := by
  simp [continueLoopGuard, h]

/-- `ContinueLoop` consumes the arm (note 9: one resume per arming). -/
theorem continueLoopEffect_disarms (s : State) :
    (continueLoopEffect s).armedResume = false := rfl

/-- The four arming events (note 9: init/run/log tools plus the
completed-unlogged hub callback) set `armedResume`. -/
theorem initExperimentEffect_arms (s : State) (dir : MetricDirection) (cap : Option Nat) :
    (initExperimentEffect s dir cap).armedResume = true := by
  simp only [initExperimentEffect]
  split <;> rfl

theorem runExperimentEffect_arms (s : State) (runId : String) :
    (runExperimentEffect s runId).armedResume = true := rfl

theorem runCompleteEffect_arms (s : State) (runId : String)
    (exitCode : Nat) (parsedMetric : Option Int) :
    (runCompleteEffect s runId exitCode parsedMetric).armedResume = true := rfl

theorem logExperimentEffect_arms (s : State) (runId : String) (status : LogStatus) :
    (logExperimentEffect s runId status).armedResume = true := rfl

/-- SINGLE-STEP AR-RESUME-ARMED, no-fabrication half: from an UNARMED state,
a step can only end armed through one of the four arming events. Every other
event either preserves the arm (false stays false) or disarms (`Stop`,
active-branch `Clear`, `ContinueLoop` consumption). Note 13: a `RunComplete`
arriving while the mode is off still arms — "armed after re-entry" is
reachable and A3 must treat it as such. -/
theorem armedResume_of_step {s : State} {e : Event} {s' : State}
    (h : step s e s') (hna : s.armedResume = false) (ha : s'.armedResume = true) :
    (∃ goal, e = .StartAutoresearch goal) ∨
      (∃ dir cap, e = .InitExperiment dir cap) ∨
      (∃ runId, e = .RunExperiment runId) ∨
      (∃ runId ec pm, e = .RunComplete runId ec pm) ∨
      (∃ runId st j ja, e = .LogExperiment runId st j ja) ∨
      (∃ body, e = .UpdateNotes body) := by
  have hnf : ¬s.armedResume = true :=
    fun h => by rw [hna] at h; exact absurd h (by decide)
  cases e with
  | StartAutoresearch goal => obtain ⟨_, rfl⟩ := h; exact Or.inl ⟨goal, rfl⟩
  | InitExperiment dir cap => obtain ⟨_, rfl⟩ := h; exact Or.inr (Or.inl ⟨dir, cap, rfl⟩)
  | NewSegment baseline => obtain ⟨_, rfl⟩ := h; exact absurd ha hnf
  | RunExperiment runId => obtain ⟨_, rfl⟩ := h; exact Or.inr (Or.inr (Or.inl ⟨runId, rfl⟩))
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨_, rfl⟩ := h
      exact Or.inr (Or.inr (Or.inr (Or.inl ⟨runId, exitCode, parsedMetric, rfl⟩)))
  | LogExperiment runId status justification judgeApproved =>
      obtain ⟨_, rfl⟩ := h
      exact Or.inr (Or.inr (Or.inr (Or.inr (Or.inl ⟨runId, status, justification, judgeApproved, rfl⟩))))
  | UpdateNotes body =>
      obtain ⟨_, rfl⟩ := h
      exact Or.inr (Or.inr (Or.inr (Or.inr (Or.inr ⟨body, rfl⟩))))
  | ContinueLoop =>
      obtain ⟨_, rfl⟩ := h
      have hf : (continueLoopEffect s).armedResume = false := rfl
      rw [hf] at ha
      exact absurd ha (by decide)
  | StopAutoresearch =>
      obtain ⟨_, rfl⟩ := h
      have hf : (stopAutoresearchEffect s).armedResume = false := rfl
      rw [hf] at ha
      exact absurd ha (by decide)
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hf : (clearAutoresearchEffect s branch).armedResume = false ∨
          (clearAutoresearchEffect s branch).armedResume = s.armedResume := by
        simp only [clearAutoresearchEffect]
        split
        · exact Or.inl rfl
        · exact Or.inr rfl
      rcases hf with hf | hf
      · rw [hf] at ha
        exact absurd ha (by decide)
      · rw [hf] at ha
        exact absurd ha hnf
  | Escalate summary directions =>
      obtain ⟨_, rfl⟩ := h
      have hf : (escalateEffect s summary directions).armedResume = false := rfl
      rw [hf] at ha
      exact absurd ha (by decide)
  | BudgetExhausted => obtain ⟨_, rfl⟩ := h; exact absurd ha hnf

/-! ## Baseline single writer (AR-BASELINE-STABLE, single step) -/

/-- `NewSegment` is the baseline writer (note 8). -/
theorem baseline_newSegmentEffect (s : State) (base : String) :
    (newSegmentEffect s base).baseline = some base := rfl

/-- SINGLE-STEP AR-BASELINE-STABLE (note 8): only `NewSegment` changes the
baseline; every other event preserves it, so the recorded baseline commit can
never drift outside a deliberate segment bump. -/
theorem baseline_of_step {s : State} {e : Event} {s' : State} (h : step s e s')
    (hch : s'.baseline ≠ s.baseline) : ∃ base, e = .NewSegment base := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact absurd rfl hch
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have hb : (initExperimentEffect s dir cap).baseline = s.baseline := by
        simp only [initExperimentEffect]
        split <;> rfl
      exact absurd hb hch
  | NewSegment base =>
      obtain ⟨_, rfl⟩ := h
      exact ⟨base, rfl⟩
  | RunExperiment runId => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | RunComplete runId exitCode parsedMetric => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | LogExperiment runId status justification judgeApproved => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | UpdateNotes body => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | ContinueLoop => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | StopAutoresearch => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hb : (clearAutoresearchEffect s branch).baseline = s.baseline := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      exact absurd hb hch
  | Escalate summary directions => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch
  | BudgetExhausted => obtain ⟨_, rfl⟩ := h; exact absurd rfl hch

/-! ## Mode exclusivity (AR-MODE-EXCLUSIVITY, single step) -/

/-- The start guard entails full exclusivity (note 11, Swarm deviation-4
class): starting requires no autoresearch session AND no other workflow mode
active. -/
theorem startAutoresearchGuard_facts {s : State} (h : startAutoresearchGuard s = true) :
    s.sessionOpened = false ∧ s.orchestrator.teamworkActive = false ∧
      s.orchestrator.swarmActive = false := by
  simp only [startAutoresearchGuard] at h
  rw [Bool.and_eq_true] at h
  obtain ⟨h1, hsw⟩ := h
  rw [Bool.and_eq_true] at h1
  obtain ⟨hon, htw⟩ := h1
  exact ⟨(not_eq_true_iff_eq_false _).mp hon, (not_eq_true_iff_eq_false _).mp htw,
    (not_eq_true_iff_eq_false _).mp hsw⟩

/-- With teamwork active, `StartAutoresearch` is blocked regardless of the
autoresearch session flag. -/
theorem startAutoresearchGuard_false_of_teamwork (s : State)
    (h : s.orchestrator.teamworkActive = true) : startAutoresearchGuard s = false := by
  simp [startAutoresearchGuard, h]

/-- With swarm active, `StartAutoresearch` is blocked (same guard conjunct). -/
theorem startAutoresearchGuard_false_of_swarm (s : State)
    (h : s.orchestrator.swarmActive = true) : startAutoresearchGuard s = false := by
  simp [startAutoresearchGuard, h]

/-- SINGLE-STEP AR-MODE-EXCLUSIVITY, preservation half: from a state with no
other workflow mode active, no event activates one (`StartAutoresearch`
forces both flags off, mirroring deactivateOtherModes; every other event
touches neither flag). Note 14: the reverse direction (Swarm/Teamwork start
guards seeing autoresearch) is NOT modeled — exclusivity holds in the
autoresearch-start direction only. -/
theorem noOtherMode_of_step {s : State} {e : Event} {s' : State} (h : step s e s')
    (htw : s.orchestrator.teamworkActive = false)
    (hsw : s.orchestrator.swarmActive = false) :
    s'.orchestrator.teamworkActive = false ∧ s'.orchestrator.swarmActive = false := by
  cases e with
  | StartAutoresearch goal =>
      obtain ⟨_, rfl⟩ := h
      exact ⟨rfl, rfl⟩
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      have h1 : (initExperimentEffect s dir cap).orchestrator.teamworkActive =
          s.orchestrator.teamworkActive := by
        simp only [initExperimentEffect]
        split <;> rfl
      have h2 : (initExperimentEffect s dir cap).orchestrator.swarmActive =
          s.orchestrator.swarmActive := by
        simp only [initExperimentEffect]
        split <;> rfl
      rw [h1, h2]
      exact ⟨htw, hsw⟩
  | NewSegment baseline => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | RunExperiment runId => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | RunComplete runId exitCode parsedMetric => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | LogExperiment runId status justification judgeApproved => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | UpdateNotes body => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | ContinueLoop => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | StopAutoresearch => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have h1 : (clearAutoresearchEffect s branch).orchestrator.teamworkActive =
          s.orchestrator.teamworkActive := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      have h2 : (clearAutoresearchEffect s branch).orchestrator.swarmActive =
          s.orchestrator.swarmActive := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      rw [h1, h2]
      exact ⟨htw, hsw⟩
  | Escalate summary directions => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩
  | BudgetExhausted => obtain ⟨_, rfl⟩ := h; exact ⟨htw, hsw⟩

/-! ## segmentLoggedCount family (AR-CAP-BOUNDED raw material)

AR-CAP-BOUNDED RESTATEMENT (LOG-GATE property — flagged for A7's deviations
register; Model.lean note 5 must be read accordingly): the model does NOT
support "logged runs per segment ≤ maxIterations UNCONDITIONALLY". The cap is
re-supplied by every `InitExperiment` (note 5), and a re-init with a smaller
cap leaves the existing count in place — it can EXCEED the new cap
(demonstrated below with `capS7`: count 2, re-init with cap 1). The provable
statement is the LOG-GATE property: a guard-satisfied `LogExperiment` fires
only while `segmentLoggedCount < cap` (`logExperimentGuard_cap`), each fired
log raises the counter by exactly 1
(`segmentLoggedCount_logExperimentEffect`), and every non-Log event preserves
the counter (`segmentLoggedCount_of_step_ne_log`) or resets it to 0
(`NewSegment`, `segmentLoggedCount_newSegmentEffect`). Hence at the log time
of every logged run, that segment's count was below the then-current cap.
-/

/-- Filtering by `p` does not change the `st` count when everything `p`
removes is uncounted (`p x = false` elements have `stage ≠ st`). Supports the
`InitExperiment` abandon path. -/
theorem countStage_filter_filter_eq_of_notTarget (st : RunStage) (p q : Run → Bool) :
    ∀ (L : List Run), (∀ x ∈ L, p x = false → x.stage ≠ st) →
      countStage st ((L.filter p).filter q) = countStage st (L.filter q) := by
  intro L
  induction L with
  | nil => intro _; rfl
  | cons x xs ih =>
    intro h
    have hxs : ∀ y ∈ xs, p y = false → y.stage ≠ st :=
      fun y hy => h y (List.mem_cons_of_mem x hy)
    have hbool : ∀ (b : Bool), b = true ∨ b = false := fun b => by cases b <;> simp
    rcases hbool (p x) with hpx | hpx
    · rw [List.filter_cons_of_pos hpx]
      rcases hbool (q x) with hqx | hqx
      · rw [List.filter_cons_of_pos hqx, List.filter_cons_of_pos hqx,
          countStage_cons, countStage_cons, ih hxs]
      · have hqn : ¬q x := fun h => by rw [hqx] at h; exact absurd h (by decide)
        rw [List.filter_cons_of_neg hqn, List.filter_cons_of_neg hqn, ih hxs]
    · have hne : x.stage ≠ st := h x (List.mem_cons.mpr (Or.inl rfl)) hpx
      have hpn : ¬p x := fun h => by rw [hpx] at h; exact absurd h (by decide)
      have hite : ite1 (x.stage == st) = 0 := by simp [ite1, beq_false_of_ne hne]
      rw [List.filter_cons_of_neg hpn]
      rcases hbool (q x) with hqx | hqx
      · rw [List.filter_cons_of_pos hqx, countStage_cons, ih hxs, hite]
        omega
      · have hqn : ¬q x := fun h => by rw [hqx] at h; exact absurd h (by decide)
        rw [List.filter_cons_of_neg hqn, ih hxs]

/-- Selector-map counting, equality form: with a unique id match `z` whose
stage is never `st` before or after the replacement, the `st` count is
unchanged (the id-uniqueness precondition comes from `noDupRunIds`). -/
theorem countStage_map_selRun_eq_of_unique_notCounted
    (st : RunStage) (L : List Run) (uid : String) (f : Run → Run)
    (hn : List.Nodup (L.map Run.id))
    (z : Run) (hz : z ∈ L) (hzid : (z.id == uid) = true)
    (hznot : z.stage ≠ st) (hfnot : (f z).stage ≠ st) :
    countStage st (L.map (selRun uid f)) = countStage st L := by
  obtain ⟨pre, post, hsplit, _⟩ := List.eq_append_cons_of_mem hz
  have hLmap : L.map Run.id = pre.map Run.id ++ (z.id :: post.map Run.id) := by
    rw [hsplit]
    simp [List.map_append]
  have hnd : List.Nodup (pre.map Run.id ++ (z.id :: post.map Run.id)) := by
    rw [← hLmap]
    exact hn
  obtain ⟨_, hcons, hdisj⟩ := List.nodup_append.mp hnd
  have hnotin : z.id ∉ post.map Run.id := (List.nodup_cons.mp hcons).1
  have hpre : ∀ x ∈ pre, x.id ≠ uid := by
    intro x hx hxid
    have hxi : x.id ∈ pre.map Run.id := List.mem_map.mpr ⟨x, hx, rfl⟩
    have hzmid : z.id ∈ (z.id :: post.map Run.id) := List.mem_cons_self
    have hxy : x.id = z.id := hxid.trans (LawfulBEq.eq_of_beq hzid).symm
    exact (hdisj x.id hxi z.id hzmid) hxy
  have hpost : ∀ x ∈ post, x.id ≠ uid := by
    intro x hx hxid
    exact hnotin (List.mem_map.mpr ⟨x, hx, hxid.trans (LawfulBEq.eq_of_beq hzid).symm⟩)
  have hmaps : L.map (selRun uid f) = pre ++ f z :: post := by
    have h1 : pre.map (selRun uid f) = pre :=
      map_selRun_id_of_filter_nil uid f pre (filter_id_nil pre uid hpre)
    have h2 : post.map (selRun uid f) = post :=
      map_selRun_id_of_filter_nil uid f post (filter_id_nil post uid hpost)
    have h3 : selRun uid f z = f z := by simp [selRun, hzid]
    rw [hsplit, List.map_append, List.map_cons, h1, h2, h3]
  have hz0 : ite1 (z.stage == st) = 0 := by simp [ite1, beq_false_of_ne hznot]
  have hf0 : ite1 ((f z).stage == st) = 0 := by simp [ite1, beq_false_of_ne hfnot]
  have hassocL : pre ++ f z :: post = (pre ++ [f z]) ++ post := by
    simp [List.append_assoc]
  have hassocR : pre ++ z :: post = (pre ++ [z]) ++ post := by
    simp [List.append_assoc]
  have hnil : countStage st [] = 0 := rfl
  have eL : countStage st (pre ++ f z :: post) =
      countStage st pre + countStage st post := by
    rw [hassocL, countStage_append_add, countStage_append_add, countStage_cons,
      hf0, hnil]
    omega
  have eR : countStage st (pre ++ z :: post) =
      countStage st pre + countStage st post := by
    rw [hassocR, countStage_append_add, countStage_append_add, countStage_cons,
      hz0, hnil]
    omega
  rw [hmaps, hsplit, eL, eR]

/-- Selector-map counting, out-of-segment form: a unique id match that is not
tagged with `seg` (before or after the id-preserving replacement) is dropped
by the segment filter on both sides, so the count is unchanged — no stage
hypothesis needed. Supports the out-of-segment `LogExperiment` case. -/
theorem countStage_map_selRun_eq_of_out_of_segment
    (st : RunStage) (L : List Run) (uid : String) (f : Run → Run) (seg : Nat)
    (hn : List.Nodup (L.map Run.id))
    (z : Run) (hz : z ∈ L) (hzid : (z.id == uid) = true)
    (hzseg : (z.segment == seg) = false) (hfseg : ((f z).segment == seg) = false) :
    countStage st ((L.map (selRun uid f)).filter (fun r => r.segment == seg))
        = countStage st (L.filter (fun r => r.segment == seg)) := by
  obtain ⟨pre, post, hsplit, _⟩ := List.eq_append_cons_of_mem hz
  have hLmap : L.map Run.id = pre.map Run.id ++ (z.id :: post.map Run.id) := by
    rw [hsplit]
    simp [List.map_append]
  have hnd : List.Nodup (pre.map Run.id ++ (z.id :: post.map Run.id)) := by
    rw [← hLmap]
    exact hn
  obtain ⟨_, hcons, hdisj⟩ := List.nodup_append.mp hnd
  have hnotin : z.id ∉ post.map Run.id := (List.nodup_cons.mp hcons).1
  have hpre : ∀ x ∈ pre, x.id ≠ uid := by
    intro x hx hxid
    have hxi : x.id ∈ pre.map Run.id := List.mem_map.mpr ⟨x, hx, rfl⟩
    have hzmid : z.id ∈ (z.id :: post.map Run.id) := List.mem_cons_self
    have hxy : x.id = z.id := hxid.trans (LawfulBEq.eq_of_beq hzid).symm
    exact (hdisj x.id hxi z.id hzmid) hxy
  have hpost : ∀ x ∈ post, x.id ≠ uid := by
    intro x hx hxid
    exact hnotin (List.mem_map.mpr ⟨x, hx, hxid.trans (LawfulBEq.eq_of_beq hzid).symm⟩)
  have hmaps : L.map (selRun uid f) = pre ++ f z :: post := by
    have h1 : pre.map (selRun uid f) = pre :=
      map_selRun_id_of_filter_nil uid f pre (filter_id_nil pre uid hpre)
    have h2 : post.map (selRun uid f) = post :=
      map_selRun_id_of_filter_nil uid f post (filter_id_nil post uid hpost)
    have h3 : selRun uid f z = f z := by simp [selRun, hzid]
    rw [hsplit, List.map_append, List.map_cons, h1, h2, h3]
  have hfn : ¬((f z).segment == seg) :=
    fun h => by rw [hfseg] at h; exact absurd h (by decide)
  have hzn : ¬(z.segment == seg) :=
    fun h => by rw [hzseg] at h; exact absurd h (by decide)
  have e2 : (pre ++ f z :: post).filter (fun r => r.segment == seg) =
      pre.filter (fun r => r.segment == seg) ++ post.filter (fun r => r.segment == seg) := by
    simp only [List.filter_append]
    rw [List.filter_cons_of_neg (p := fun (r : Run) => r.segment == seg) hfn]
  have e1 : (pre ++ z :: post).filter (fun r => r.segment == seg) =
      pre.filter (fun r => r.segment == seg) ++ post.filter (fun r => r.segment == seg) := by
    simp only [List.filter_append]
    rw [List.filter_cons_of_neg (p := fun (r : Run) => r.segment == seg) hzn]
  rw [hmaps, hsplit, e2, e1]

/-- Filtered selector-map counting, in-or-out form: a unique id match whose
replacement stays in (resp. out of) the `seg`-segment exactly when the matched
run does, and neither `z` nor `f z` is stage-`st` (`z.stage ≠ st`,
`(f z).stage ≠ st`), leaves the count of stage-`st` runs in the segment
unchanged. Supports the `RunComplete` case (its replacement preserves the
segment tag, so `hzseg` is `rfl`). -/
theorem countStage_map_selRun_filter_eq_of_unique_notCounted
    (st : RunStage) (L : List Run) (uid : String) (f : Run → Run) (seg : Nat)
    (hn : List.Nodup (L.map Run.id))
    (z : Run) (hz : z ∈ L) (hzid : (z.id == uid) = true)
    (hznot : z.stage ≠ st) (hfnot : (f z).stage ≠ st)
    (hzseg : ((f z).segment == seg) = (z.segment == seg)) :
    countStage st ((L.map (selRun uid f)).filter (fun r => r.segment == seg))
        = countStage st (L.filter (fun r => r.segment == seg)) := by
  obtain ⟨pre, post, hsplit, _⟩ := List.eq_append_cons_of_mem hz
  have hLmap : L.map Run.id = pre.map Run.id ++ (z.id :: post.map Run.id) := by
    rw [hsplit]
    simp [List.map_append]
  have hnd : List.Nodup (pre.map Run.id ++ (z.id :: post.map Run.id)) := by
    rw [← hLmap]
    exact hn
  obtain ⟨_, hcons, hdisj⟩ := List.nodup_append.mp hnd
  have hnotin : z.id ∉ post.map Run.id := (List.nodup_cons.mp hcons).1
  have hpre : ∀ x ∈ pre, x.id ≠ uid := by
    intro x hx hxid
    have hxi : x.id ∈ pre.map Run.id := List.mem_map.mpr ⟨x, hx, rfl⟩
    have hzmid : z.id ∈ (z.id :: post.map Run.id) := List.mem_cons_self
    have hxy : x.id = z.id := hxid.trans (LawfulBEq.eq_of_beq hzid).symm
    exact (hdisj x.id hxi z.id hzmid) hxy
  have hpost : ∀ x ∈ post, x.id ≠ uid := by
    intro x hx hxid
    exact hnotin (List.mem_map.mpr ⟨x, hx, hxid.trans (LawfulBEq.eq_of_beq hzid).symm⟩)
  have hmaps : L.map (selRun uid f) = pre ++ f z :: post := by
    have h1 : pre.map (selRun uid f) = pre :=
      map_selRun_id_of_filter_nil uid f pre (filter_id_nil pre uid hpre)
    have h2 : post.map (selRun uid f) = post :=
      map_selRun_id_of_filter_nil uid f post (filter_id_nil post uid hpost)
    have h3 : selRun uid f z = f z := by simp [selRun, hzid]
    rw [hsplit, List.map_append, List.map_cons, h1, h2, h3]
  have hz0 : ite1 (z.stage == st) = 0 := by simp [ite1, beq_false_of_ne hznot]
  have hf0 : ite1 ((f z).stage == st) = 0 := by simp [ite1, beq_false_of_ne hfnot]
  have hbool : ∀ (b : Bool), b = true ∨ b = false := fun b => by cases b <;> simp
  rcases hbool (z.segment == seg) with hzseg' | hzseg'
  · -- matched run in the segment: so is its replacement; both ite1 terms are 0
    have hfseg' : ((f z).segment == seg) = true := hzseg.trans hzseg'
    have hL : L.filter (fun r => r.segment == seg) =
        pre.filter (fun r => r.segment == seg) ++ z :: post.filter (fun r => r.segment == seg) := by
      rw [hsplit, List.filter_append,
        List.filter_cons_of_pos (p := fun (r : Run) => r.segment == seg) hzseg']
    have hLm : (L.map (selRun uid f)).filter (fun r => r.segment == seg) =
        pre.filter (fun r => r.segment == seg) ++ f z :: post.filter (fun r => r.segment == seg) := by
      rw [hmaps, List.filter_append,
        List.filter_cons_of_pos (p := fun (r : Run) => r.segment == seg) hfseg']
    rw [hLm, hL, countStage_append_add, countStage_append_add, countStage_cons,
      countStage_cons, hf0, hz0]
  · -- matched run out of the segment: both sides drop it
    have hfseg' : ((f z).segment == seg) = false := hzseg.trans hzseg'
    have hzn : ¬(z.segment == seg) :=
      fun h => by rw [hzseg'] at h; exact absurd h (by decide)
    have hfn : ¬((f z).segment == seg) :=
      fun h => by rw [hfseg'] at h; exact absurd h (by decide)
    have hL : L.filter (fun r => r.segment == seg) =
        pre.filter (fun r => r.segment == seg) ++ post.filter (fun r => r.segment == seg) := by
      rw [hsplit, List.filter_append,
        List.filter_cons_of_neg (p := fun (r : Run) => r.segment == seg) hzn]
    have hLm : (L.map (selRun uid f)).filter (fun r => r.segment == seg) =
        pre.filter (fun r => r.segment == seg) ++ post.filter (fun r => r.segment == seg) := by
      rw [hmaps, List.filter_append,
        List.filter_cons_of_neg (p := fun (r : Run) => r.segment == seg) hfn]
    rw [hLm, hL]

/-- `InitExperiment` preserves the segment logged count: the abandon filter
removes only Pending runs (never Logged), and the segment is untouched. This
is also the re-supply lemma: re-initializing with a SMALLER cap leaves the
count unchanged, so it can exceed the new cap (see the family doc comment —
AR-CAP-BOUNDED must be the LOG-GATE property). -/
theorem segmentLoggedCount_initExperimentEffect (s : State)
    (dir : MetricDirection) (cap : Option Nat) :
    segmentLoggedCount (initExperimentEffect s dir cap) = segmentLoggedCount s := by
  have hrruns : (initExperimentEffect s dir cap).runs =
      s.runs.filter (fun r => r.stage != .Pending) := by
    simp only [initExperimentEffect]
    split <;> rfl
  have hseg : (initExperimentEffect s dir cap).segment = s.segment := by
    simp only [initExperimentEffect]
    split <;> rfl
  show countStage .Logged ((initExperimentEffect s dir cap).runs.filter
      (fun r => r.segment == (initExperimentEffect s dir cap).segment))
      = countStage .Logged (s.runs.filter (fun r => r.segment == s.segment))
  rw [hrruns, hseg]
  exact countStage_filter_filter_eq_of_notTarget .Logged
    (fun r => r.stage != .Pending) (fun r => r.segment == s.segment) s.runs
    (fun x _ hx hlog => by
      have htrue : (x.stage != .Pending) = true := by rw [hlog]; decide
      rw [htrue] at hx
      exact absurd hx (by decide))

/-- Appending an uncounted (stage ≠ Logged), in-segment run does not change
the Logged count. Supports `RunExperiment`. -/
theorem countStage_append_notCounted_inSegment (s : State) (r : Run)
    (hstage : r.stage ≠ .Logged) (hseg : (r.segment == s.segment) = true) :
    countStage .Logged ((s.runs ++ [r]).filter (fun x => x.segment == s.segment))
      = countStage .Logged (s.runs.filter (fun x => x.segment == s.segment)) := by
  rw [List.filter_append,
    List.filter_cons_of_pos (p := fun (x : Run) => x.segment == s.segment) hseg,
    List.filter_nil, countStage_append_add]
  have h0 : countStage .Logged [r] = 0 := by
    rw [countStage_cons, beq_false_of_ne hstage]
    show ite1 false + countStage .Logged [] = 0
    rfl
  omega

/-- `RunExperiment` preserves the segment logged count: the appended run is
Pending (never counted) and tagged with the current segment. -/
theorem segmentLoggedCount_runExperimentEffect (s : State) (runId : String) :
    segmentLoggedCount (runExperimentEffect s runId) = segmentLoggedCount s := by
  have hseg : (runExperimentEffect s runId).segment = s.segment := rfl
  show countStage .Logged ((runExperimentEffect s runId).runs.filter
      (fun r => r.segment == (runExperimentEffect s runId).segment))
      = countStage .Logged (s.runs.filter (fun r => r.segment == s.segment))
  rw [hseg]
  have hrruns : (runExperimentEffect s runId).runs =
      s.runs ++
        [{ id := runId, segment := s.segment, stage := .Pending,
           exitCode := none, parsedMetric := none, logStatus := none }] := rfl
  rw [hrruns]
  exact countStage_append_notCounted_inSegment s
    { id := runId, segment := s.segment, stage := .Pending,
      exitCode := none, parsedMetric := none, logStatus := none }
    (fun hh => RunStage.noConfusion hh) (beq_refl s.segment)

/-- `RunComplete` preserves the segment logged count: the rewritten run was
Pending (guard) and becomes Completed — never Logged — under id-uniqueness. -/
theorem segmentLoggedCount_runCompleteEffect (s : State) (runId : String)
    (exitCode : Nat) (parsedMetric : Option Int)
    (hn : noDupRunIds s) (h : runCompleteGuard s runId = true) :
    segmentLoggedCount (runCompleteEffect s runId exitCode parsedMetric) = segmentLoggedCount s := by
  obtain ⟨r, hr, hrstage⟩ := runCompleteGuard_findRun h
  obtain ⟨hrp, _, _, hsplit, _⟩ := List.find?_eq_some_iff_append.mp hr
  have hrin : r ∈ s.runs := by
    rw [hsplit]
    exact List.mem_append.mpr (Or.inr List.mem_cons_self)
  have hruns : (runCompleteEffect s runId exitCode parsedMetric).runs =
      s.runs.map (selRun runId (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })) := rfl
  have hseg : (runCompleteEffect s runId exitCode parsedMetric).segment = s.segment := rfl
  show countStage .Logged ((runCompleteEffect s runId exitCode parsedMetric).runs.filter
      (fun x => x.segment == (runCompleteEffect s runId exitCode parsedMetric).segment))
      = countStage .Logged (s.runs.filter (fun x => x.segment == s.segment))
  rw [hruns, hseg]
  exact countStage_map_selRun_filter_eq_of_unique_notCounted .Logged s.runs runId
    (fun x => { x with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
    s.segment hn r hrin hrp
    (fun hh => RunStage.noConfusion (hrstage.symm.trans hh))
    (fun hh => RunStage.noConfusion hh) rfl

/-- `LogExperiment` on an OUT-OF-SEGMENT run preserves the count: the
rewritten run is dropped by the segment filter before and after (the
replacement preserves the segment tag), whatever its stage. Guard-satisfied
logs always target the current segment (`logExperimentGuard_findRun`); this
lemma covers the unguarded effect on old-segment runs (the `dupS4` trace). -/
theorem segmentLoggedCount_logExperimentEffect_of_ne_segment (s : State)
    (runId : String) (status : LogStatus) (hn : noDupRunIds s)
    (h : findRun s runId = none ∨
      ∃ r, findRun s runId = some r ∧ r.segment ≠ s.segment) :
    segmentLoggedCount (logExperimentEffect s runId status) = segmentLoggedCount s := by
  have hseg : (logExperimentEffect s runId status).segment = s.segment := rfl
  show countStage .Logged ((logExperimentEffect s runId status).runs.filter
      (fun x => x.segment == (logExperimentEffect s runId status).segment))
      = countStage .Logged (s.runs.filter (fun x => x.segment == s.segment))
  rcases h with hnone | ⟨r, hr, hrseg⟩
  · have hset : setRun s runId
      (fun x => { x with stage := .Logged, logStatus := some status }) = s :=
      setRun_eq_self_of_find_none s runId
        (fun x => { x with stage := .Logged, logStatus := some status }) hnone
    have hrun : (logExperimentEffect s runId status).runs = s.runs := by
      show (setRun s runId
        (fun x => { x with stage := .Logged, logStatus := some status })).runs = s.runs
      rw [hset]
    rw [hrun, hseg]
  · obtain ⟨hrp, _, _, hsplit, _⟩ := List.find?_eq_some_iff_append.mp hr
    have hrin : r ∈ s.runs := by
      rw [hsplit]
      exact List.mem_append.mpr (Or.inr List.mem_cons_self)
    have hruns : (logExperimentEffect s runId status).runs =
        s.runs.map (selRun runId (fun x =>
          { x with stage := .Logged, logStatus := some status })) := rfl
    rw [hruns, hseg]
    exact countStage_map_selRun_eq_of_out_of_segment .Logged s.runs runId
      (fun x => { x with stage := .Logged, logStatus := some status }) s.segment hn r hrin hrp
      (beq_false_of_ne hrseg) (beq_false_of_ne hrseg)

/-- SINGLE-STEP segmentLoggedCount preservation for the 9 events that are
neither `LogExperiment` nor `NewSegment`: Start, Init, RunExperiment,
RunComplete, UpdateNotes, ContinueLoop, Stop, Clear and BudgetExhausted all
leave the current segment's logged count unchanged (the two excluded events
are covered by `segmentLoggedCount_logExperimentEffect` /
`segmentLoggedCount_newSegmentEffect`). A3 assembles AR-CAP-BOUNDED's LOG-GATE
form from this family. -/
theorem segmentLoggedCount_of_step_ne_log {s : State} {e : Event} {s' : State}
    (h : step s e s') (hn : noDupRunIds s)
    (hnl : ∀ runId status j ja, e ≠ .LogExperiment runId status j ja)
    (hns : ∀ base, e ≠ .NewSegment base) :
    segmentLoggedCount s' = segmentLoggedCount s := by
  cases e with
  | StartAutoresearch goal => obtain ⟨_, rfl⟩ := h; rfl
  | InitExperiment dir cap =>
      obtain ⟨_, rfl⟩ := h
      exact segmentLoggedCount_initExperimentEffect s dir cap
  | NewSegment base => exact absurd rfl (hns base)
  | RunExperiment runId =>
      obtain ⟨_, rfl⟩ := h
      exact segmentLoggedCount_runExperimentEffect s runId
  | RunComplete runId exitCode parsedMetric =>
      obtain ⟨hg, rfl⟩ := h
      exact segmentLoggedCount_runCompleteEffect s runId exitCode parsedMetric hn hg
  | LogExperiment runId status justification judgeApproved => exact absurd rfl (hnl runId status justification judgeApproved)
  | UpdateNotes body => obtain ⟨_, rfl⟩ := h; rfl
  | ContinueLoop => obtain ⟨_, rfl⟩ := h; rfl
  | StopAutoresearch => obtain ⟨_, rfl⟩ := h; rfl
  | ClearAutoresearch branch =>
      obtain ⟨_, rfl⟩ := h
      have hrruns : (clearAutoresearchEffect s branch).runs = s.runs := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      have hseg : (clearAutoresearchEffect s branch).segment = s.segment := by
        simp only [clearAutoresearchEffect]
        split <;> rfl
      show countStage .Logged ((clearAutoresearchEffect s branch).runs.filter
          (fun r => r.segment == (clearAutoresearchEffect s branch).segment))
          = countStage .Logged (s.runs.filter (fun r => r.segment == s.segment))
      rw [hrruns, hseg]
  | Escalate summary directions => obtain ⟨_, rfl⟩ := h; rfl
  | BudgetExhausted => obtain ⟨_, rfl⟩ := h; rfl

/-! ## Sanity demos (one per lemma family; all compile-checked) -/

/-- StepStar: a two-step trace (complete then log) inside the happy path. -/
example : StepStar happyS3 happyS5 :=
  StepStar.tail (e := .RunComplete "r1" 0 (some 120)) ⟨by decide, rfl⟩
    (StepStar.tail (e := .LogExperiment "r1" .keep) ⟨by decide, rfl⟩
      (StepStar.refl happyS5))

#eval s!"counting: happyS10 pending={pendingRunCount happyS10} completed={completedRunCount happyS10} logged={loggedRunCount happyS10} segmentLogged={segmentLoggedCount happyS10}"
example : pendingRunCount happyS3 = 1 := by decide
example : countStage .Logged happyS10.runs = 2 := by decide

example : atMostOnePending happyS3 := by
  show pendingRunCount happyS3 ≤ 1
  decide
/-- The single-step lemma fires on a real trace step. -/
example : atMostOnePending happyS4 :=
  atMostOnePending_of_step (s := happyS3) (e := .RunComplete "r1" 0 (some 120))
    (s' := happyS4) ⟨by decide, rfl⟩ (by show pendingRunCount happyS3 ≤ 1; decide)

example : noDupRunIds happyS10 := by
  show List.Nodup (happyS10.runs.map Run.id)
  have hids : happyS10.runs.map Run.id = ["r1", "r2"] := rfl
  rw [hids]
  exact List.nodup_cons.mpr ⟨by decide, List.nodup_cons.mpr ⟨by decide, List.nodup_nil⟩⟩
example : noDupRunIds happyS11 := by
  have hn : noDupRunIds happyS10 := by
    show List.Nodup (happyS10.runs.map Run.id)
    have hids : happyS10.runs.map Run.id = ["r1", "r2"] := rfl
    rw [hids]
    exact List.nodup_cons.mpr ⟨by decide, List.nodup_cons.mpr ⟨by decide, List.nodup_nil⟩⟩
  exact noDupRunIds_of_step (s := happyS10) (e := .StopAutoresearch) (s' := happyS11)
    ⟨by decide, rfl⟩ hn

/-- Logged terminal: r1 stays Logged (same record) across the resume step. -/
example : findRun happyS6 "r1" = some ({ id := "r1", segment := 0, stage := .Logged, exitCode := some 0, parsedMetric := some 120, logStatus := some .keep } : Run) :=
  logged_stage_of_step (s := happyS5) (e := .ContinueLoop) (s' := happyS6)
    ⟨by decide, rfl⟩ "r1"
    { id := "r1", segment := 0, stage := .Logged, exitCode := some 0, parsedMetric := some 120, logStatus := some .keep }
    rfl rfl

/-- setRun bounds: length preserved; the named run moves to its replacement. -/
example : (setRun happyS3 "r1" (fun r => { r with stage := .Completed })).runs.length = 1 := by
  decide
example : findRun (setRun happyS3 "r1" (fun r => { r with stage := .Completed, exitCode := some 0, parsedMetric := some 120 })) "r1" = some ({ id := "r1", segment := 0, stage := .Completed, exitCode := some 0, parsedMetric := some 120, logStatus := none } : Run) :=
  findRun_setRun happyS3 "r1" (fun r => { r with stage := .Completed, exitCode := some 0, parsedMetric := some 120 }) (fun _ _ => rfl) rfl

/-- Guard-satisfied stage transitions are well-formed. -/
example : ∃ r, findRun happyS3 "r1" = some r ∧ r.stage = .Pending ∧
    findRun (runCompleteEffect happyS3 "r1" 0 (some 120)) "r1" =
      some { r with stage := .Completed, exitCode := some 0, parsedMetric := some 120 } :=
  runCompleteEffect_findRun happyS3 "r1" 0 (some 120) (by decide)
example : findRun (runCompleteEffect happyS3 "r1" 0 (some 120)) "r1" = some ({ id := "r1", segment := 0, stage := .Completed, exitCode := some 0, parsedMetric := some 120, logStatus := none } : Run) := by
  decide

/-- Segment scoping: NewSegment restarts the per-segment counter; a
guard-satisfied log raises it by exactly 1. -/
example : runsInCurrentSegment happyS10 := by
  have hruns : happyS10.runs = [{ id := "r1", segment := 0, stage := .Logged, exitCode := some 0, parsedMetric := some 120, logStatus := some .keep }, { id := "r2", segment := 0, stage := .Logged, exitCode := some 0, parsedMetric := some 110, logStatus := some .keep }] := rfl
  intro r hr
  rw [hruns] at hr
  simp at hr
  rcases hr with ⟨rfl⟩ | ⟨rfl⟩
  · decide
  · decide
example : segmentLoggedCount segS2 = 0 := by decide
example : segmentLoggedCount capS7 = segmentLoggedCount capS6 + 1 := by
  have hn : noDupRunIds capS6 := by
    show List.Nodup (capS6.runs.map Run.id)
    have hids : capS6.runs.map Run.id = ["r1", "r2"] := rfl
    rw [hids]
    exact List.nodup_cons.mpr ⟨by decide, List.nodup_cons.mpr ⟨by decide, List.nodup_nil⟩⟩
  exact segmentLoggedCount_logExperimentEffect capS6 "r2" .discard
    (justification := none) (judgeApproved := true) hn (by decide)

/-- Session bookkeeping: init always leaves an open session on the active
branch; clearing another branch closes only that branch. -/
example : hasOpenSessionOn (initExperimentEffect happyS1 .Lower (some 5)) happyS1.activeBranch = true :=
  hasOpenSessionOn_after_init happyS1 .Lower (some 5)
example : hasOpenSessionOn xbS6 "autoresearch/other" = false :=
  closed_after_clear xbS5 "autoresearch/other"
example : hasOpenSessionOn xbS6 "autoresearch/cur" = hasOpenSessionOn xbS5 "autoresearch/cur" :=
  hasOpenSessionOn_clear_ne xbS5 "autoresearch/other" "autoresearch/cur"
    (by decide)
example : xbS6.sessionOpened = xbS5.sessionOpened :=
  (clear_ne_activeBranch xbS5 "autoresearch/other" (by decide)).1


/-- Nudge budget (AR-NUDGE-BOUNDED): ContinueLoop bumps by 1 under the < cap
guard; the arming tools reset; a step never exceeds the cap. -/
example : happyS6.nudgeCount = happyS5.nudgeCount + 1 := continueLoopEffect_nudge_count happyS5
example : (runExperimentEffect happyS7 "r3").nudgeCount = 0 :=
  runExperimentEffect_nudge_zero happyS7 "r3"
example : happyS6.nudgeCount ≤ maxAutoresearchNudges :=
  nudgeCount_le_of_step (s := happyS5) (e := .ContinueLoop) (s' := happyS6)
    ⟨by decide, rfl⟩ (by decide)

/-- Resume arming (AR-RESUME-ARMED): the guard needs the arm, ContinueLoop
consumes it, an unarmed state blocks the guard, and a step from unarmed arms
only through an arming event. -/
example : happyS5.armedResume = true := continueLoopGuard_armed (s := happyS5) (by decide)
example : saS2.armedResume = false := continueLoopEffect_disarms saS1
example : continueLoopGuard saS2 = false :=
  continueLoopGuard_false_of_not_armed saS2 (by decide)
example : (∃ goal, (.StartAutoresearch "minimize val_bpb" : Event) = .StartAutoresearch goal) ∨
    (∃ dir cap, (.StartAutoresearch "minimize val_bpb" : Event) = .InitExperiment dir cap) ∨
    (∃ runId, (.StartAutoresearch "minimize val_bpb" : Event) = .RunExperiment runId) ∨
    (∃ runId ec pm, (.StartAutoresearch "minimize val_bpb" : Event) = .RunComplete runId ec pm) ∨
    (∃ runId st j ja, (.StartAutoresearch "minimize val_bpb" : Event) = .LogExperiment runId st j ja) ∨
    (∃ body, (.StartAutoresearch "minimize val_bpb" : Event) = .UpdateNotes body) :=
  armedResume_of_step (s := happyS0) (e := .StartAutoresearch "minimize val_bpb") (s' := happyS1)
    ⟨by decide, rfl⟩ (by decide) (by decide)

/-- Baseline single writer (AR-BASELINE-STABLE): NewSegment writes it; every
other effect preserves it. -/
example : segS1.baseline = some "base123" := baseline_newSegmentEffect happyS10 "base123"
example : ¬ ((updateNotesEffect happyS6 "x").baseline ≠ happyS6.baseline) :=
  fun h => absurd rfl h

/-- Mode exclusivity (AR-MODE-EXCLUSIVITY): the guard is false while any other
mode flag is active, and no step activates a mode flag. -/
def swarmOnlySt : State :=
  { twActive with orchestrator :=
      { twActive.orchestrator with teamworkActive := false, swarmActive := true } }
example : startAutoresearchGuard swarmOnlySt = false :=
  startAutoresearchGuard_false_of_swarm swarmOnlySt (by decide)
example : ¬ step swarmOnlySt (.StartAutoresearch "g") (startAutoresearchEffect swarmOnlySt "g") := by
  intro h
  have hf := startAutoresearchGuard_false_of_swarm swarmOnlySt (by decide)
  have ht : startAutoresearchGuard swarmOnlySt = true := h.1
  rw [hf] at ht
  exact absurd ht (by decide)
example : happyS1.orchestrator.teamworkActive = false ∧ happyS1.orchestrator.swarmActive = false :=
  noOtherMode_of_step (s := happyS0) (e := .StartAutoresearch "minimize val_bpb") (s' := happyS1)
    ⟨by decide, rfl⟩ (by decide) (by decide)

/-- Log-gate extraction (AR-KEEP-CLEAN / AR-CAP-BOUNDED raw material). -/
example : ∃ r, findRun keepS8 "r3" = some r ∧ r.stage = .Completed ∧
    r.segment = keepS8.segment ∧ r.exitCode = some 0 ∧ r.parsedMetric ≠ none :=
  logExperimentGuard_keep_clean (s := keepS8) (runId := "r3") (justification := none)
    (judgeApproved := true) (by decide)
example : segmentLoggedCount capS6 < 2 :=
  logExperimentGuard_cap (s := capS6) (runId := "r2") (status := .discard)
    (justification := none) (judgeApproved := true) (by decide) (by decide)

/-- segmentLoggedCount family: preserved by the 9 non-Log/non-NewSegment
events, unchanged for an out-of-segment log, and unchanged (above the
re-supplied smaller cap) by a cap-rewriting InitExperiment — the reason
AR-CAP-BOUNDED is stated as a LOG-GATE property. -/
example : segmentLoggedCount happyS3 = segmentLoggedCount happyS2 :=
  (segmentLoggedCount_runExperimentEffect happyS2 "r1").symm
example : segmentLoggedCount happyS4 = segmentLoggedCount happyS3 :=
  segmentLoggedCount_runCompleteEffect happyS3 "r1" 0 (some 120)
    (by
      show List.Nodup (happyS3.runs.map Run.id)
      have hids : happyS3.runs.map Run.id = ["r1"] := rfl
      rw [hids]
      exact List.nodup_cons.mpr ⟨List.not_mem_nil, List.nodup_nil⟩)
    (by decide)
example : segmentLoggedCount happyS7 = segmentLoggedCount happyS6 :=
  segmentLoggedCount_of_step_ne_log (s := happyS6) (e := .UpdateNotes "try weight decay 0.1")
    (s' := happyS7) ⟨by decide, rfl⟩
    (by
      show List.Nodup (happyS6.runs.map Run.id)
      have hids : happyS6.runs.map Run.id = ["r1"] := rfl
      rw [hids]
      exact List.nodup_cons.mpr ⟨List.not_mem_nil, List.nodup_nil⟩)
    (fun _ _ _ _ hne => by cases hne) (fun _ hne => by cases hne)
example : segmentLoggedCount (logExperimentEffect dupS4 "r1" .discard) = segmentLoggedCount dupS4 :=
  segmentLoggedCount_logExperimentEffect_of_ne_segment dupS4 "r1" .discard
    (by
      show List.Nodup (dupS4.runs.map Run.id)
      have hids : dupS4.runs.map Run.id = ["r1"] := rfl
      rw [hids]
      exact List.nodup_cons.mpr ⟨List.not_mem_nil, List.nodup_nil⟩)
    (Or.inr ⟨_, rfl, by decide⟩)
/-- Re-supply: re-init with a SMALLER cap leaves the count unchanged — here 2
runs are already logged in the segment while the new cap is 1 (count > cap),
which is why AR-CAP-BOUNDED is a LOG-GATE property, not a count bound. -/
example : segmentLoggedCount (initExperimentEffect capS7 .Lower (some 1)) = segmentLoggedCount capS7 :=
  segmentLoggedCount_initExperimentEffect capS7 .Lower (some 1)
example : segmentLoggedCount capS7 = 2 := by decide

/-- A3 instantiation of baseline_of_step: the NewSegment step of the baseline demo
writes the baseline; every other step preserves it. -/
example : ∃ base, (.NewSegment "base123" : Event) = .NewSegment base :=
  baseline_of_step (s := happyS10) (e := .NewSegment "base123") (s' := segS1)
    ⟨by decide, rfl⟩ (by decide)

end Autoresearch
