/-
Invariants and supporting lemmas for the µPi /swarm model (Slice 5 / T5).

Contents:
- `StepStar`: reflexive-transitive closure of `Swarm.step` (the trace relation
  the reachability theorems in Proofs.lean induct over).
- Counting lemmas for `countStatus` (the fold-based status counter): cons /
  append decomposition, and the two `setUnit` bounds used by the bounded-
  concurrency preservation proof — `+1` under id-uniqueness (dispatch) and
  `≤ 0` growth when the replacement never produces the counted status
  (done/failed/pending outcomes).
- Uniqueness lemmas: a `noDupIds = true ↔ List.Nodup` bridge, append of a
  fresh duplicate-free batch preserves uniqueness, and uniqueness implies at
  most one unit carries a given id (the hypothesis the `+1` dispatch bound
  needs).

All definitions are structural (no `partial`), Lean-core only.
-/
import Swarm.Model

namespace Swarm

/-! ## Trace relation -/

/-- Reflexive-transitive closure of `Swarm.step`: `StepStar s₁ s₃` iff a finite
(possibly empty) trace of guarded swarm transitions leads from `s₁` to `s₃`. -/
inductive StepStar : State → State → Prop
  | refl (s : State) : StepStar s s
  | tail {s₁ s₂ s₃ : State} {e : Event}
      (h₁ : Swarm.step s₁ e s₂) (h₂ : StepStar s₂ s₃) : StepStar s₁ s₃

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

/-! ## countStatus decomposition -/

/-- The accumulator is additive: folding from any accumulator equals the
accumulator plus the count from zero. -/
theorem countStatus_acc_add (st : UnitStatus) (acc : Nat) (L : List SwarmUnit) :
    L.foldl (fun a u => a + ite1 (u.status == st)) acc
      = acc + countStatus st L := by
  induction L generalizing acc with
  | nil => simp [countStatus]
  | cons x xs ih =>
    have hfoldl : (x :: xs).foldl (fun a u => a + ite1 (u.status == st)) acc
        = xs.foldl (fun a u => a + ite1 (u.status == st)) (acc + ite1 (x.status == st)) := by
      rw [List.foldl_cons]
    have hcount : countStatus st (x :: xs) = ite1 (x.status == st) + countStatus st xs := by
      show (x :: xs).foldl (fun a u => a + ite1 (u.status == st)) 0 =
        ite1 (x.status == st) + countStatus st xs
      have h1 : (x :: xs).foldl (fun a u => a + ite1 (u.status == st)) 0
          = xs.foldl (fun a u => a + ite1 (u.status == st)) (ite1 (x.status == st)) := by
        rw [List.foldl_cons]
        congr 1
        show (0 : Nat) + ite1 (x.status == st) = ite1 (x.status == st)
        omega
      rw [h1]
      exact ih (ite1 (x.status == st))
    rw [hfoldl, hcount]
    have := ih (acc + ite1 (x.status == st))
    omega

/-- Cons decomposition of the status count. -/
theorem countStatus_cons (st : UnitStatus) (x : SwarmUnit) (xs : List SwarmUnit) :
    countStatus st (x :: xs) = ite1 (x.status == st) + countStatus st xs := by
  have h1 : countStatus st (x :: xs)
      = xs.foldl (fun a u => a + ite1 (u.status == st)) (ite1 (x.status == st)) := by
    show (x :: xs).foldl (fun a u => a + ite1 (u.status == st)) 0 = _
    rw [List.foldl_cons]
    congr 1
    show (0 : Nat) + ite1 (x.status == st) = ite1 (x.status == st)
    omega
  rw [h1]
  exact countStatus_acc_add st (ite1 (x.status == st)) xs

/-- Append decomposition of the status count. -/
theorem countStatus_append_add (st : UnitStatus) (L P : List SwarmUnit) :
    countStatus st (L ++ P) = countStatus st L + countStatus st P := by
  induction L with
  | nil => simp [countStatus]
  | cons x xs ih =>
    simp only [List.cons_append, countStatus_cons, ih]
    omega

/-- If no element of `P` has status `st`, the `st` count of `P` is zero. -/
theorem countStatus_eq_zero_of_notTarget (st : UnitStatus) (P : List SwarmUnit)
    (h : ∀ p ∈ P, p.status ≠ st) : countStatus st P = 0 := by
  induction P with
  | nil => simp [countStatus]
  | cons p ps ih =>
    have hp := h p (List.mem_cons.mpr (Or.inl rfl))
    have hite : ite1 (p.status == st) = 0 := by
      simp [ite1, beq_false_of_ne hp]
    have hih : countStatus st ps = 0 := ih (fun q hq => h q (List.mem_cons_of_mem p hq))
    rw [countStatus_cons, hite, hih]

/-! ## setUnit bounds -/

/-- The selector map used by `setUnit`: replace an element whose id is `uid` by
`f`, leave the rest. -/
def selMap (uid : String) (f : SwarmUnit → SwarmUnit) : SwarmUnit → SwarmUnit :=
  fun u => if u.id == uid then f u else u

/-- If no element of `ys` matches `uid`, the selector map is the identity. -/
theorem map_selMap_id_of_filter_nil (uid : String) (f : SwarmUnit → SwarmUnit) :
    ∀ (ys : List SwarmUnit), ys.filter (fun u => u.id == uid) = [] →
      ys.map (selMap uid f) = ys := by
  intro ys
  induction ys with
  | nil => intro _; rfl
  | cons z zs ih =>
    intro hz
    have hz' : z.id ≠ uid := by
      intro heq
      have hf : (z :: zs).filter (fun u => u.id == uid)
          = z :: zs.filter (fun u => u.id == uid) := by simp [heq]
      rw [hf] at hz
      exact (List.cons_ne_nil z _) hz
    have hzs : zs.filter (fun u => u.id == uid) = [] := by
      have hf : (z :: zs).filter (fun u => u.id == uid)
          = zs.filter (fun u => u.id == uid) := by simp [hz']
      rw [hf] at hz
      exact hz
    simp [List.map_cons, selMap, hz', ih hzs]

/-- A unit list with no element matching `uid` filters to `[]`. -/
theorem filter_id_nil (ys : List SwarmUnit) (uid : String)
    (h : ∀ z ∈ ys, z.id ≠ uid) : ys.filter (fun u => u.id == uid) = [] := by
  induction ys with
  | nil => rfl
  | cons z zs ih =>
    have hz := h z (List.mem_cons.mpr (Or.inl rfl))
    have hzs : ∀ w ∈ zs, w.id ≠ uid := fun w hw => h w (List.mem_cons_of_mem z hw)
    rw [List.filter_cons, beq_false_of_ne hz]
    simp [ih hzs]

/-- DISPATCH bound: with at most one element matching `uid`, mapping with the
selector raises the `st` count by at most 1. -/
theorem countStatus_map_selMap_le (st : UnitStatus) (uid : String)
    (f : SwarmUnit → SwarmUnit) :
    ∀ (L : List SwarmUnit), (L.filter (fun u => u.id == uid)).length ≤ 1 →
      countStatus st (L.map (selMap uid f)) ≤ countStatus st L + 1 := by
  intro L
  induction L with
  | nil => intro _; simp [countStatus]
  | cons y ys ih =>
    intro h
    by_cases hmatch : y.id == uid
    · -- `y` is the unique match; the tail has no match, so its map is the identity
      have hys : ys.filter (fun u => u.id == uid) = [] := by
        have h1 : (y :: ys).filter (fun u => u.id == uid)
            = y :: ys.filter (fun u => u.id == uid) := by simp [hmatch]
        rw [h1] at h
        have hl : (ys.filter (fun u => u.id == uid)).length = 0 := by
          have hlen : (y :: ys.filter (fun u => u.id == uid)).length
              = (ys.filter (fun u => u.id == uid)).length + 1 := List.length_cons
          omega
        exact List.eq_nil_of_length_eq_zero hl
      have hmap : ys.map (selMap uid f) = ys := map_selMap_id_of_filter_nil uid f ys hys
      have hsel : selMap uid f y = f y := by simp [selMap, hmatch]
      calc
        countStatus st ((y :: ys).map (selMap uid f))
            = countStatus st (selMap uid f y :: ys.map (selMap uid f)) := by
              rw [List.map_cons]
        _ = countStatus st (f y :: ys) := by rw [hsel, hmap]
        _ = ite1 ((f y).status == st) + countStatus st ys := by rw [countStatus_cons]
        _ ≤ 1 + countStatus st ys := by
              have := ite1_le_one ((f y).status == st); omega
        _ ≤ (ite1 (y.status == st) + countStatus st ys) + 1 := by
              have := Nat.zero_le (ite1 (y.status == st)); omega
        _ = countStatus st (y :: ys) + 1 := by rw [countStatus_cons]
    · -- `y` is not the match; recurse on the tail
      have hys : (ys.filter (fun u => u.id == uid)).length ≤ 1 := by
        have h1 : (y :: ys).filter (fun u => u.id == uid)
            = ys.filter (fun u => u.id == uid) := by simp [hmatch]
        rw [← h1]; exact h
      have hsel : selMap uid f y = y := by simp [selMap, hmatch]
      calc
        countStatus st ((y :: ys).map (selMap uid f))
            = countStatus st (selMap uid f y :: ys.map (selMap uid f)) := by
              rw [List.map_cons]
        _ = countStatus st (y :: ys.map (selMap uid f)) := by rw [hsel]
        _ = ite1 (y.status == st) + countStatus st (ys.map (selMap uid f)) := by
              rw [countStatus_cons]
        _ ≤ ite1 (y.status == st) + (countStatus st ys + 1) :=
              Nat.add_le_add_left (ih hys) _
        _ = (ite1 (y.status == st) + countStatus st ys) + 1 := by omega
        _ = countStatus st (y :: ys) + 1 := by rw [countStatus_cons]

/-- OUTCOME bound: if the replacement never produces status `st`, the `st`
count does not grow (done/failed/pending outcomes vs. the Running count). -/
theorem countStatus_map_selMap_le_of_notTarget (st : UnitStatus) (uid : String)
    (f : SwarmUnit → SwarmUnit) :
    ∀ (L : List SwarmUnit), (∀ y ∈ L, y.id == uid → (f y).status ≠ st) →
      countStatus st (L.map (selMap uid f)) ≤ countStatus st L := by
  intro L
  induction L with
  | nil => intro _; simp [countStatus]
  | cons y ys ih =>
    intro h
    by_cases hmatch : y.id == uid
    · have hfy : (f y).status ≠ st := h y (List.mem_cons.mpr (Or.inl rfl)) hmatch
      have hfb : ite1 ((f y).status == st) = 0 := by
        simp [ite1, beq_false_of_ne hfy]
      have hsel : selMap uid f y = f y := by simp [selMap, hmatch]
      have htail := ih (fun z hz => h z (List.mem_cons_of_mem y hz))
      calc
        countStatus st ((y :: ys).map (selMap uid f))
            = countStatus st (selMap uid f y :: ys.map (selMap uid f)) := by
              rw [List.map_cons]
        _ = countStatus st (f y :: ys.map (selMap uid f)) := by rw [hsel]
        _ = ite1 ((f y).status == st) + countStatus st (ys.map (selMap uid f)) := by
              rw [countStatus_cons]
        _ = 0 + countStatus st (ys.map (selMap uid f)) := by rw [hfb]
        _ ≤ countStatus st (ys.map (selMap uid f)) := by omega
        _ ≤ countStatus st ys := htail
        _ ≤ ite1 (y.status == st) + countStatus st ys := by
              have := Nat.zero_le (ite1 (y.status == st)); omega
        _ = countStatus st (y :: ys) := by rw [countStatus_cons]
    · have hsel : selMap uid f y = y := by simp [selMap, hmatch]
      have htail := ih (fun z hz => h z (List.mem_cons_of_mem y hz))
      calc
        countStatus st ((y :: ys).map (selMap uid f))
            = countStatus st (selMap uid f y :: ys.map (selMap uid f)) := by
              rw [List.map_cons]
        _ = countStatus st (y :: ys.map (selMap uid f)) := by rw [hsel]
        _ = ite1 (y.status == st) + countStatus st (ys.map (selMap uid f)) := by
              rw [countStatus_cons]
        _ ≤ ite1 (y.status == st) + countStatus st ys :=
              Nat.add_le_add_left htail _
        _ = countStatus st (y :: ys) := by rw [countStatus_cons]

/-- State-level DISPATCH bound: `setUnit` raises the Running count by ≤ 1 when
at most one unit carries `uid`. -/
theorem countStatus_setUnit_le (st : UnitStatus) (s : State) (uid : String)
    (f : SwarmUnit → SwarmUnit)
    (h : (s.units.filter (fun u => u.id == uid)).length ≤ 1) :
    countStatus st ((setUnit s uid f).units) ≤ countStatus st s.units + 1 := by
  have hsu : (setUnit s uid f).units = s.units.map (selMap uid f) := by
    simp [setUnit, selMap]
  rw [hsu]
  exact countStatus_map_selMap_le st uid f s.units h

/-- State-level OUTCOME bound: `setUnit` never raises the `st` count when the
replacement avoids `st`. -/
theorem countStatus_setUnit_le_of_notTarget (st : UnitStatus) (s : State) (uid : String)
    (f : SwarmUnit → SwarmUnit)
    (h : ∀ y ∈ s.units, y.id == uid → (f y).status ≠ st) :
    countStatus st ((setUnit s uid f).units) ≤ countStatus st s.units := by
  have hsu : (setUnit s uid f).units = s.units.map (selMap uid f) := by
    simp [setUnit, selMap]
  rw [hsu]
  exact countStatus_map_selMap_le_of_notTarget st uid f s.units h

/-! ## Uniqueness (noDupIds ↔ List.Nodup) -/

/-- `noDupIds` (the Bool used by the dispatch guard) agrees with `List.Nodup`
on `String` lists (BEq and `=` coincide for `String`). -/
theorem noDupIds_eq_nodup : ∀ (ids : List String), noDupIds ids = true ↔ ids.Nodup := by
  intro ids
  induction ids with
  | nil => simp [noDupIds]
  | cons x xs ih =>
    have hnotGen : ∀ (b : Bool), (!b = true) ↔ (b = false) := by
      intro b; cases b <;> decide
    have hcontains : (xs.contains x = false) ↔ (x ∉ xs) := by
      rw [List.contains_eq_mem]; exact decide_eq_false_iff_not
    rw [show noDupIds (x :: xs) = (!xs.contains x && noDupIds xs) from rfl,
      Bool.and_eq_true, List.nodup_cons]
    constructor
    · rintro ⟨hnotx, hid⟩
      constructor
      · exact hcontains.mp ((hnotGen _).mp hnotx)
      · exact ih.mp hid
    · rintro ⟨hmem, hid⟩
      constructor
      · exact (hnotGen _).mpr (hcontains.mpr hmem)
      · exact ih.mpr hid

/-- Appending a fresh, duplicate-free batch preserves id-uniqueness. -/
theorem noDupIds_append_disjoint (A B : List String)
    (hA : noDupIds A = true) (hB : noDupIds B = true)
    (hdisj : ∀ b ∈ B, A.contains b = false) :
    noDupIds (A ++ B) = true := by
  have hnA : A.Nodup := (noDupIds_eq_nodup A).mp hA
  have hnB : B.Nodup := (noDupIds_eq_nodup B).mp hB
  have hdisj' : ∀ a ∈ A, ∀ b ∈ B, a ≠ b := by
    intro a ha b hb heq
    have h1 : A.contains a = true := by
      rw [List.contains_eq_mem, decide_eq_true_eq]; exact ha
    have h2 : A.contains b = false := hdisj b hb
    have h3 : A.contains a = A.contains b := congrArg (A.contains) heq
    rw [h1] at h3
    rw [h2] at h3
    exact Bool.noConfusion h3
  exact (noDupIds_eq_nodup (A ++ B)).mpr
    (List.nodup_append.mpr ⟨hnA, hnB, hdisj'⟩)

/-- Uniqueness implies at most one unit carries a given id. -/
theorem filter_length_le_one_of_noDupIds (L : List SwarmUnit) (uid : String)
    (h : noDupIds (L.map SwarmUnit.id) = true) :
    (L.filter (fun u => u.id == uid)).length ≤ 1 := by
  induction L with
  | nil => simp
  | cons y ys ih =>
    -- ih : noDupIds (ys.map id) = true -> (ys.filter ...).length <= 1
    have hn : ((y :: ys).map SwarmUnit.id).Nodup := (noDupIds_eq_nodup _).mp h
    rw [List.map_cons, List.nodup_cons] at hn
    have hnIds : noDupIds (ys.map SwarmUnit.id) = true :=
      (noDupIds_eq_nodup _).mpr hn.2
    by_cases hmatch : y.id == uid
    · -- y carries uid; no other unit may, else the id list would duplicate
      have hnomatch : ∀ z ∈ ys, z.id ≠ uid := by
        intro z hz hzeq
        have hyz : y.id = z.id := (LawfulBEq.eq_of_beq hmatch).trans hzeq.symm
        have hmem : y.id ∈ ys.map SwarmUnit.id :=
          List.mem_map.mpr ⟨z, hz, hyz.symm⟩
        exact hn.1 hmem
      have hnil : ys.filter (fun u => u.id == uid) = [] := filter_id_nil ys uid hnomatch
      have h1 : (y :: ys).filter (fun u => u.id == uid)
          = y :: ys.filter (fun u => u.id == uid) := by simp [hmatch]
      rw [h1, hnil]
      simp
    · -- y does not carry uid; recurse
      have h1 : (y :: ys).filter (fun u => u.id == uid)
          = ys.filter (fun u => u.id == uid) := by simp [hmatch]
      rw [h1]
      exact ih hnIds

/-! ## State-level id-uniqueness -/

/-- No two units share an id (the invariant the dispatch `+1` bound needs). -/
def noDupUnitIds (s : State) : Bool := noDupIds (s.units.map SwarmUnit.id)

/-- `setUnit` with an id-preserving replacement keeps the id list unchanged. -/
theorem map_id_selMap (L : List SwarmUnit) (uid : String) (f : SwarmUnit → SwarmUnit)
    (hf : ∀ u ∈ L, (f u).id = u.id) :
    (L.map (selMap uid f)).map SwarmUnit.id = L.map SwarmUnit.id := by
  induction L with
  | nil => rfl
  | cons y ys ih =>
    simp only [List.map_cons, selMap]
    by_cases hmatch : y.id == uid
    · have hy := hf y (List.mem_cons.mpr (Or.inl rfl))
      simp [hmatch, hy, ih (fun u hu => hf u (List.mem_cons_of_mem y hu))]
    · simp [hmatch, ih (fun u hu => hf u (List.mem_cons_of_mem y hu))]

end Swarm