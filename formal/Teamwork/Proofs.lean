/-
Preservation proofs for the nine teamwork invariants (Slice 3 / T3).

Every preservation theorem has the required shape  `∀ s, Inv s → ∀ e s', step s e s' → Inv s'`
(or, where a naive statement is falsified inside the guarded set, the same shape with the
named falsifying events as explicit disjuncts — see the FALSENA notes in Invariants.lean).
Every theorem is proved in full: no admitted holes, no `native_decide`, no axioms beyond Lean core.

Proof strategy: `step` is a conjunction of `sentinelBlocked s e = false` and a per-event
`stepCase` equation/disjunction. Each theorem refines `e` and `step` with a `match`,
reducing `stepCase` in the arm, then discharges the arm with one of the state lemma
families below (agent-origin lemmas `agentsFrom` / `memIdSurvives` / `idlePreserved`,
plus per-field stability arguments). The case analysis is exhaustive by construction:
it is a `match` on every `Event` constructor.
-/
import Teamwork.Invariants

namespace Teamwork.Model

/-! ## General lemmas (core-only helpers) -/

/-- Bool conjunction extraction. -/
theorem bool_and_true {a b : Bool} (h : a && b = true) : a = true ∧ b = true := by
  cases a <;> cases b <;> simp_all

/-- Bool disjunction extraction. -/
theorem bool_or_true {a b : Bool} (h : a || b = true) : a = true ∨ b = true := by
  cases a <;> cases b <;> simp_all

/-- `List.find?` returns an element of the list satisfying the predicate. -/
theorem find?_elem {α : Type} (p : α → Bool) :
    ∀ (l : List α) (y : α), l.find? p = some y → y ∈ l ∧ p y = true := by
  intro l
  induction l with
  | nil => intro y h; cases h
  | cons x xs ih =>
    intro y h
    rw [List.find?_cons] at h
    cases hpx : p x
    · simp only [hpx] at h
      obtain ⟨hmem, hp⟩ := ih y h
      exact ⟨List.Mem.tail _ hmem, hp⟩
    · simp only [hpx] at h
      injection h with hxy
      subst hxy
      exact ⟨List.Mem.head _, hpx⟩

/-- `List.contains` reflects list membership for `String` (used to connect the
computable `requirementsCoveredB` companion to the `RequirementsCovered` predicate). -/
theorem string_contains_iff_mem (l : List String) (x : String) :
    l.contains x = true ↔ x ∈ l :=
  List.contains_iff_mem

/-! ## Agent-list origin lemmas

Each guarded effect transforms `s.agents` through one of a few shapes: identity,
`replaceAgent` (id-preserving update of all agents with a given id), `killSubtree`'s
conditional map, or an append of a freshly spawned agent (empty inbox, `Running` phase).
The two families below extract, for any agent of the post-state: the SURVIVAL of ids
present in the pre-state (`memIdSurvives`), or the SURVIVAL of Idle phases
(`idlePreserved`). -/



/-- Id-survival: every id present in `l` is still present in `l'`. -/
def memIdSurvives (l l' : List Agent) : Prop :=
  ∀ x, (∃ b ∈ l, b.id = x) → ∃ a ∈ l', a.id = x

theorem memIdSurvives_refl (l : List Agent) : memIdSurvives l l := fun _ h => h

theorem memIdSurvives_trans {l m n : List Agent}
    (h1 : memIdSurvives l m) (h2 : memIdSurvives m n) : memIdSurvives l n :=
  fun x h => h2 x (h1 x h)

theorem memIdSurvives_append_right (l l' : List Agent) : memIdSurvives l (l ++ l') :=
  fun _x ⟨b, hb, hbid⟩ => ⟨b, List.mem_append.mpr (Or.inl hb), hbid⟩

theorem memIdSurvives_replace {l : List Agent} {id : String} {g : Agent → Agent}
    (hid : ∀ b, (g b).id = b.id) : memIdSurvives l (replaceAgent l id g) := by
  intro x ⟨b, hb, hbid⟩
  refine ⟨if b.id == id then g b else b, List.mem_map.mpr ⟨b, hb, rfl⟩, ?_⟩
  by_cases hbid' : b.id = id
  · simp [hbid']; exact (hid b).trans hbid
  · simp [hbid']; exact hbid

theorem memIdSurvives_setPhase (s : State) (id : String) (p : Phase) :
    memIdSurvives s.agents (setPhase s id p).agents :=
  memIdSurvives_replace (g := fun a => { a with phase := p }) (fun _ => rfl)

theorem memIdSurvives_killAgent (s : State) (id : String) :
    memIdSurvives s.agents (killAgent s id).agents :=
  memIdSurvives_setPhase s id .Terminal

theorem memIdSurvives_appendMessage (s : State) (to : String) (m : Message) :
    memIdSurvives s.agents (appendMessage s to m).agents :=
  memIdSurvives_replace (g := fun a => { a with inbox := a.inbox ++ [m] }) (fun _ => rfl)

theorem memIdSurvives_inboxDrain (s : State) (id : String) :
    memIdSurvives s.agents (inboxDrainEffect s id).agents :=
  memIdSurvives_replace (g := fun a => { a with inbox := a.inbox.drop 1, phase := .Running })
    (fun _ => rfl)

theorem memIdSurvives_killSubtree (s : State) (id : String) :
    memIdSurvives s.agents (killSubtree s id).agents := by
  intro x ⟨b, hb, hbid⟩
  refine ⟨if (id :: descendants s.agents id).contains b.id
      then { b with phase := .Terminal } else b, ?_, ?_⟩
  · dsimp only [killSubtree]
    rw [List.mem_map]
    exact ⟨b, hb, rfl⟩
  · split
    · exact hbid
    · exact hbid

theorem memIdSurvives_spawn (s : State) (id : String) (role : Role) (parent : Option String) :
    memIdSurvives s.agents (spawnAgent s id role parent).agents :=
  memIdSurvives_trans (memIdSurvives_refl s.agents) (memIdSurvives_append_right _ _)

theorem memIdSurvives_restartFailure (s : State) :
    memIdSurvives s.agents (restartFailure s).agents := by
  show memIdSurvives s.agents (match s.orchestrator.agent with
      | none => s
      | some old => killAgent s old).agents
  match s.orchestrator.agent with
  | none => exact memIdSurvives_refl _
  | some old => exact memIdSurvives_killAgent s old

theorem memIdSurvives_restartSuccess (s : State) (newId : String) :
    memIdSurvives s.agents (restartSuccess s newId).agents := by
  cases hslot : s.orchestrator.agent with
  | none =>
    simp only [restartSuccess, hslot]
    exact memIdSurvives_trans (memIdSurvives_refl _) (memIdSurvives_append_right _ _)
  | some old =>
    simp only [restartSuccess, hslot]
    exact memIdSurvives_trans (memIdSurvives_killAgent s old)
      (memIdSurvives_append_right _ _)

theorem memIdSurvives_restartDeactivated (s : State) (newId : String) :
    memIdSurvives s.agents (restartDeactivated s newId).agents := by
  cases hslot : s.orchestrator.agent with
  | none =>
    simp only [restartDeactivated, restartFailure, hslot]
    exact memIdSurvives_trans (memIdSurvives_spawn s newId .Orchestrator none)
      (memIdSurvives_replace (g := fun a => { a with phase := .Terminal }) (fun _ => rfl))
  | some old =>
    simp only [restartDeactivated, restartFailure, hslot]
    exact memIdSurvives_trans
      (memIdSurvives_trans (memIdSurvives_killAgent s old)
        (memIdSurvives_spawn (killAgent s old) newId .Orchestrator none))
      (memIdSurvives_replace (g := fun a => { a with phase := .Terminal }) (fun _ => rfl))

/-- Idle-phase survival: every Idle agent of `l'` with the same id was already Idle in
`l`. Used for the `noEarlyIdle_step` provenance theorem (Idle is entered only via an
explicit `TurnFinish`). -/
def idlePreserved (l l' : List Agent) : Prop :=
  ∀ a ∈ l', a.phase = .Idle → ∃ b ∈ l, b.id = a.id ∧ b.phase = .Idle

theorem idlePreserved_refl (l : List Agent) : idlePreserved l l :=
  fun a ha h => ⟨a, ha, rfl, h⟩

theorem idlePreserved_trans {l m n : List Agent} (h1 : idlePreserved l m)
    (h2 : idlePreserved m n) : idlePreserved l n := by
  intro a ha h
  obtain ⟨b, hb, hbid, hbphase⟩ := h2 a ha h
  obtain ⟨c, hc, chid, cphase⟩ := h1 b hb hbphase
  exact ⟨c, hc, by rw [chid, hbid], cphase⟩

theorem idlePreserved_spawn (s : State) (id : String) (role : Role) (parent : Option String) :
    idlePreserved s.agents (spawnAgent s id role parent).agents := by
  intro a ha h
  simp only [spawnAgent, List.mem_append, List.mem_singleton] at ha
  rcases ha with hb | rfl
  · exact ⟨a, hb, rfl, h⟩
  · exact nomatch h

theorem idlePreserved_replace {l : List Agent} {id : String} {g : Agent → Agent}
    (hid : ∀ b, (g b).id = b.id)
    (hphase : ∀ b ∈ l, (g b).phase = b.phase ∨ (g b).phase ≠ .Idle) :
    idlePreserved l (replaceAgent l id g) := by
  intro a ha h
  simp only [replaceAgent, List.mem_map] at ha
  obtain ⟨b, hb, hbg⟩ := ha
  by_cases hbid : b.id = id
  · have himg : (if b.id == id then g b else b) = g b := by simp [hbid]
    rw [himg] at hbg
    rcases hphase b hb with hpe | hpn
    · exact ⟨b, hb, by rw [← hbg]; exact (hid b).symm,
        by rw [← hpe]; rw [hbg]; exact h⟩
    · exact absurd h (by rw [← hbg]; exact hpn)
  · have himg : (if b.id == id then g b else b) = b := by simp [hbid]
    rw [himg] at hbg
    exact ⟨b, hb, by rw [hbg], by rw [hbg]; exact h⟩

theorem idlePreserved_map {l : List Agent} {f : Agent → Agent}
    (hid : ∀ b, (f b).id = b.id)
    (hphase : ∀ b ∈ l, (f b).phase = b.phase ∨ (f b).phase ≠ .Idle) :
    idlePreserved l (l.map f) := by
  intro a ha h
  rw [List.mem_map] at ha
  obtain ⟨b, hb, hbg⟩ := ha
  rcases hphase b hb with hpe | hpn
  · exact ⟨b, hb, by rw [← hbg]; exact (hid b).symm, by rw [← hpe]; rw [hbg]; exact h⟩
  · exact absurd h (by rw [← hbg]; exact hpn)

theorem idlePreserved_killSubtree (s : State) (id : String) :
    idlePreserved s.agents (killSubtree s id).agents := by
  intro a ha h
  simp only [killSubtree] at ha
  rw [List.mem_map] at ha
  obtain ⟨b, hb, hbg⟩ := ha
  split at hbg
  · have hterm : a.phase = .Terminal := by rw [← hbg]
    exact absurd (h.symm.trans hterm) (by decide)
  · exact ⟨b, hb, by rw [hbg], by rw [hbg]; exact h⟩

/-- A record whose phase was set to `.Terminal` is never `.Idle`. Stated with an explicit
`show` so the `.phase` projection reduces before `decide` (avoids the free-variable error
`decide` hits on an unreduced structure literal). -/
theorem term_ne_idle (b : Agent) : ({ b with phase := Phase.Terminal }).phase ≠ Phase.Idle := by
  show Phase.Terminal ≠ Phase.Idle
  decide

/-- The `InboxDrain` effect sets phase to `.Running`; such a record is never `.Idle`. -/
theorem drainPhase_ne_idle (b : Agent) :
    ({ b with inbox := b.inbox.drop 1, phase := Phase.Running }).phase ≠ Phase.Idle := by
  show Phase.Running ≠ Phase.Idle
  decide

/-! ## 1. NoOrphans — preservation

Relativized per the binding scoping rules (board N18/N20, Invariants.lean header): the
conclusion is the DISJUNCTION `NoOrphans s' ∨ orphansIntroducedBetween s s'`, where the
second disjunct is the transition-agnostic "this step terminalized an agent with a
non-empty inbox (or appended during terminalization)" characterization over state pairs.
NO event-source enumeration is made anywhere. The kill-orphan, stop-orphan and race
traces in Transition.lean show the left disjunct can fail after some guarded steps —
those are BugLedger material (Go discards queued channel messages on kill), not proof
obligations; T4's explorer BFSes `orphansIntroducedBetween` to catalog which guarded
transitions actually fire it. -/

/-- Bool-to-Prop bridges for the derived `BEq` on `Phase` and inbox lists. -/
theorem phase_beq_terminal {p : Phase} : (p == .Terminal) = true ↔ p = .Terminal := by
  cases p <;> simp

theorem list_ne_nil_iff {l : List Message} : (l != []) = true ↔ l ≠ [] := by
  cases l <;> simp

theorem string_beq_iff {x y : String} : (x == y) = true ↔ x = y := by simp

/-- If `agentAlreadyOrphanedIn a s = true`, there is a witness agent in `s` with `a`'s id
that is Terminal with a non-empty inbox. -/
theorem alreadyOrphaned_exists {a : Agent} {s : State}
    (h : agentAlreadyOrphanedIn a s = true) :
    ∃ b ∈ s.agents, b.id = a.id ∧ b.phase = .Terminal ∧ b.inbox ≠ [] := by
  simp only [agentAlreadyOrphanedIn] at h
  cases hfind : findAgent s a.id with
  | none =>
    simp only [hfind] at h
    exact absurd h (by decide)
  | some b =>
    simp only [hfind] at h
    simp only [findAgent] at hfind
    obtain ⟨hbp, hbi⟩ := bool_and_true h
    obtain ⟨hbmem, hbid⟩ := find?_elem (fun x => x.id == a.id) s.agents b hfind
    exact ⟨b, hbmem, string_beq_iff.mp hbid, phase_beq_terminal.mp hbp,
      list_ne_nil_iff.mp hbi⟩
/-- **NoOrphans preservation** (relativized, transition-agnostic): every guarded step
either preserves `NoOrphans` or falls in `orphansIntroducedBetween s s'`. Which events
fire the second disjunct is deliberately NOT analyzed here (board N18/N20): the disjunct
is the sanctioned state-pair characterization of orphan introduction. -/
theorem noOrphans_preservation :
    ∀ s e s', step s e s' → NoOrphans s → NoOrphans s' ∨ orphansIntroducedBetween s s' := by
  intro s e s' _ hInv
  by_cases hex : ∃ a ∈ s'.agents, a.phase = .Terminal ∧ a.inbox ≠ []
  · right
    obtain ⟨a, ha, hterm, hne⟩ := hex
    refine ⟨a, ha, ?_⟩
    have hphase : (a.phase == .Terminal) = true := phase_beq_terminal.mpr hterm
    have hne' : (a.inbox != []) = true := list_ne_nil_iff.mpr hne
    have halready : agentAlreadyOrphanedIn a s = false := by
      cases hc : agentAlreadyOrphanedIn a s
      · rfl
      · exfalso
        obtain ⟨b, hbmem, hbid, hbterm, hbne⟩ := alreadyOrphaned_exists hc
        exact absurd (hInv b hbmem hbterm) hbne
    simp [hphase, hne', halready]
  · left
    intro a ha hterm
    exact Classical.byContradiction (fun hne => hex ⟨a, ha, hterm, hne⟩)


/-! ## 2. UniqueOrchestrator — preservation

The controller slot is a single `Option String`; preservation is per-event: every guarded
effect either leaves `orchestrator.agent` alone (direct structure update, or a slot case
split where the effect matches on it) or points the slot at a freshly spawned
orchestrator agent that is present in `s'.agents` (`startSuccess`, `restartSuccess`).
`restartDeactivated` keeps the OLD slot value (Go updates neither slot nor Restarts on
the !stillActive path — N15); the old orchestrator's id survives `killAgent` + `spawn` +
`killAgent` via the `memIdSurvives` chain, so the slot never dangles. Agent-list-mutating
effects transport the existential through the `memIdSurvives` family. -/

theorem uniqueOrchestrator_preservation :
    ∀ s, UniqueOrchestrator s → ∀ e s', step s e s' → UniqueOrchestrator s' := by
  intro s hInv e s' h
  match e, h with
  | .Spawn id role parent, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_spawn s id role parent oid (hInv oid hslot)
  | .TurnFinish x0, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_setPhase s x0 .Idle oid (hInv oid hslot)
  | .IdleTtlExpiry x0, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_setPhase s x0 .Terminal oid (hInv oid hslot)
  | .Kill id, ⟨_, hcase⟩ =>
      rcases hcase.2 with hk | hk
      · rw [hk]
        intro oid hslot
        exact memIdSurvives_killSubtree s id oid (hInv oid hslot)
      · rw [hk]
        intro oid hslot
        exact memIdSurvives_killAgent s id oid (hInv oid hslot)
  | .SendMessage m, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_appendMessage s m.recipient m oid (hInv oid hslot)
  | .TaskCreate task, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases taskId <;> exact hInv
  | .VictoryAudit, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      cases hx : s.orchestrator.agent with
      | none =>
        simp only [nudgeEffect, hx] at hslot
        cases hslot
      | some old =>
        simp only [nudgeEffect, hx] at hslot ⊢
        exact memIdSurvives_appendMessage s old _ oid (hInv oid hslot)
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          intro oid hslot
          cases hx : s.orchestrator.agent with
          | none =>
            simp only [restartFailure, hx] at hslot
            cases hslot
          | some old =>
            simp only [restartFailure, hx] at hslot ⊢
            exact memIdSurvives_killAgent s old oid (hInv oid hslot)
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            intro oid hslot
            simp only [restartSuccess] at hslot
            have hoid : nid = oid := by simpa using hslot
            subst hoid
            refine ⟨(⟨nid, .Orchestrator, .Running, none, [], none⟩ : Agent), ?_, rfl⟩
            exact List.mem_append.mpr (Or.inr (List.mem_singleton.mpr rfl))
          | inr h2 =>
            rw [h2]
            intro oid hslot
            cases hx : s.orchestrator.agent with
            | none =>
              have hnil : (restartDeactivated s nid).orchestrator.agent = none := by
                simp only [restartDeactivated, restartFailure, spawnAgent, killAgent, setPhase,
                  hx]
              rw [hnil] at hslot
              cases hslot
            | some old =>
              have hslot' : (restartDeactivated s nid).orchestrator.agent = some old := by
                simp only [restartDeactivated, restartFailure, spawnAgent, killAgent, setPhase,
                  hx]
              rw [hslot'] at hslot
              have hoid : old = oid := by simpa using hslot
              obtain ⟨a, ha, haid⟩ := hInv old hx
              obtain ⟨b, hb, hbid⟩ :=
                memIdSurvives_killAgent s old a.id ⟨a, ha, rfl⟩
              obtain ⟨c, hc, hcid⟩ :=
                memIdSurvives_spawn (killAgent s old) nid .Orchestrator none b.id ⟨b, hb, rfl⟩
              obtain ⟨d, hd, hdid⟩ :=
                memIdSurvives_replace
                  (g := fun x => { x with phase := .Terminal }) (fun _ => rfl)
                  c.id ⟨c, hc, rfl⟩
              have hgoal : (restartDeactivated s nid).agents
                  = replaceAgent ((spawnAgent (killAgent s old) nid .Orchestrator none).agents)
                    nid (fun x => { x with phase := .Terminal }) := by
                simp only [restartDeactivated, restartFailure, hx, killAgent, setPhase,
                  spawnAgent]
              rw [hgoal]
              exact ⟨d, hd, hdid.trans (hcid.trans (hbid.trans (haid.trans hoid)))⟩
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; exact hInv
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1]
        intro oid hslot
        simp only [startSuccess] at hslot
        have hoid : orchId = oid := by simpa using hslot
        subst hoid
        refine ⟨(⟨orchId, .Orchestrator, .Running, none, [], none⟩ : Agent), ?_, rfl⟩
        exact List.mem_append.mpr (Or.inr (List.mem_singleton.mpr rfl))
      · rw [h2]; exact hInv
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      cases hx : s.orchestrator.agent with
      | none =>
        simp only [stopTeamworkEffect, hx] at hslot
        cases hslot
      | some old =>
        simp only [stopTeamworkEffect, hx] at hslot ⊢
        exact memIdSurvives_killSubtree s old oid (hInv oid hslot)
  | .ToolCall id tool, ⟨_, hcase⟩ =>
      rw [hcase]; exact hInv
  | .InboxDrain id, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_inboxDrain s id oid (hInv oid hslot)
  | .RequirementCovered req, ⟨_, hcase⟩ =>
      rw [hcase.2]; exact hInv
  | .SpawnVsTtlRace parentId childId childRole, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_trans
        (memIdSurvives_setPhase s parentId .Terminal)
        (memIdSurvives_append_right _ _) oid (hInv oid hslot)
  | .DrainBoundaryMessage agentId m, ⟨_, hcase⟩ =>
      rw [hcase.2]
      intro oid hslot
      exact memIdSurvives_trans
        (memIdSurvives_setPhase s agentId .Terminal)
        (memIdSurvives_appendMessage (setPhase s agentId .Terminal) agentId m)
        oid (hInv oid hslot)

/-! ## 3. NoEarlyIdle — preservation

`idleExpiryGuard` only returns `true` when the agent's inbox is EMPTY, so `NoEarlyIdle`
holds in EVERY state (guard-constructional truth). Preservation is therefore trivial; the
behavioral content — "Idle is entered only via explicit TurnFinish, never spontaneously" —
is carried by the transition-level provenance theorem `noEarlyIdle_step`, which case
analyzes every guarded step through the `idlePreserved` family. -/

theorem noEarlyIdle_holds (s : State) : NoEarlyIdle s := by
  intro id hguard
  simp only [idleExpiryGuard] at hguard
  cases hfind : findAgent s id with
  | none =>
    simp [hfind] at hguard
  | some a =>
    simp only [hfind] at hguard
    have h1 := bool_and_true hguard
    have hne := (bool_and_true h1.1).2
    have hnil : a.inbox = [] := by
      cases hx2 : a.inbox with
      | nil => rfl
      | cons x xs =>
        simp [hx2] at hne
    simp [hnil]

theorem noEarlyIdle_preservation :
    ∀ s, NoEarlyIdle s → ∀ e s', step s e s' → NoEarlyIdle s' :=
  fun _ _ _ _ _ => noEarlyIdle_holds _

/-- Transition-level provenance for `NoEarlyIdle` (see `Invariants.lean` doc): an Idle
agent of `s'` either was already Idle in `s` (id preserved) or is the explicit target of
a `TurnFinish` event. No guarded effect other than `TurnFinish` can spontaneously set
`phase = .Idle`. -/
theorem noEarlyIdle_step :
    ∀ s e s', step s e s' →
      ∀ a ∈ s'.agents, a.phase = .Idle →
        (∃ b ∈ s.agents, b.id = a.id ∧ b.phase = .Idle) ∨
        (∃ x0, e = .TurnFinish x0 ∧ a.id = x0) := by
  intro s e s' h a ha hidle
  match e, h with
  | .TurnFinish x0, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      simp only [setPhase, replaceAgent, List.mem_map] at ha
      obtain ⟨b, hb, hbg⟩ := ha
      by_cases hbx : b.id == x0
      · right
        have himg : (if b.id == x0 then { b with phase := .Idle } else b)
            = { b with phase := .Idle } := by simp [hbx]
        rw [himg] at hbg
        have hbx' : b.id = x0 := string_beq_iff.mp hbx
        refine ⟨x0, rfl, ?_⟩
        have hab : a.id = b.id := by rw [← hbg]
        exact hab.trans hbx'
      · left
        have himg : (if b.id == x0 then { b with phase := .Idle } else b) = b := by
          simp [hbx]
        rw [himg] at hbg
        exact ⟨b, hb, congrArg Agent.id hbg, by rw [hbg]; exact hidle⟩
  | .Spawn id role parent, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_spawn s id role parent a ha hidle)
  | .IdleTtlExpiry x0, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
        (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)) a ha hidle)
  | .Kill id, ⟨_, hcase⟩ =>
      rcases hcase.2 with hk | hk
      · rw [hk] at ha
        exact Or.inl (idlePreserved_killSubtree s id a ha hidle)
      · rw [hk] at ha
        exact Or.inl (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
          (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)) a ha hidle)
  | .SendMessage m, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_replace (g := fun a => { a with inbox := a.inbox ++ [m] })
        (fun _ => rfl) (fun b _ => Or.inl rfl) a ha hidle)
  | .TaskCreate task, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      cases taskId
      · exact Or.inl (idlePreserved_refl _ a ha hidle)
      · exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .VictoryAudit, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      cases hx : s.orchestrator.agent with
      | none =>
        have hgoal : (nudgeEffect s).agents = s.agents := by simp [nudgeEffect, hx]
        rw [hgoal] at ha
        exact Or.inl (idlePreserved_refl _ a ha hidle)
      | some old =>
        have hgoal : (nudgeEffect s).agents =
            (appendMessage s old { sender := "sentinel", recipient := old, body := "nudge" }).agents := by
          simp [nudgeEffect, hx]
        rw [hgoal] at ha
        exact Or.inl (idlePreserved_replace
          (g := fun a => { a with inbox := a.inbox ++ [{ sender := "sentinel", recipient := old, body := "nudge" }] })
          (fun _ => rfl) (fun b _ => Or.inl rfl) a ha hidle)
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ =>
      -- WatchdogTick .Stop is the identity on state (`s' = s`); the orchestrator-tree
      -- teardown belongs to the separate `StopTeamwork` event.
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail] at ha
          cases hx : s.orchestrator.agent with
          | none =>
            have hgoal : (restartFailure s).agents = s.agents := by simp [restartFailure, hx]
            rw [hgoal] at ha
            exact Or.inl (idlePreserved_refl _ a ha hidle)
          | some old =>
            have hgoal : (restartFailure s).agents = (killAgent s old).agents := by
              simp [restartFailure, hx]
            rw [hgoal] at ha
            exact Or.inl (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
              (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)) a ha hidle)
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1] at ha
            cases hx : s.orchestrator.agent with
            | none =>
              have hgoal : (restartSuccess s nid).agents =
                  (spawnAgent s nid .Orchestrator none).agents := by
                simp [restartSuccess, hx, spawnAgent]
              rw [hgoal] at ha
              exact Or.inl (idlePreserved_spawn s nid .Orchestrator none a ha hidle)
            | some old =>
              have hgoal : (restartSuccess s nid).agents =
                  (spawnAgent (killAgent s old) nid .Orchestrator none).agents := by
                simp [restartSuccess, hx, spawnAgent]
              rw [hgoal] at ha
              exact Or.inl ((idlePreserved_trans
                (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
                  (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))
                (idlePreserved_spawn (killAgent s old) nid .Orchestrator none)) a ha hidle)
          | inr h2 =>
            rw [h2] at ha
            cases hx : s.orchestrator.agent with
            | none =>
              have hgoal : (restartDeactivated s nid).agents =
                  replaceAgent ((spawnAgent s nid .Orchestrator none).agents) nid
                      (fun a => { a with phase := .Terminal }) := by
                simp [restartDeactivated, restartFailure, hx, killAgent, setPhase, spawnAgent]
              rw [hgoal] at ha
              exact Or.inl ((idlePreserved_trans
                (idlePreserved_spawn s nid .Orchestrator none)
                (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
                  (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))) a ha hidle)
            | some old =>
              have hgoal : (restartDeactivated s nid).agents =
                  replaceAgent ((spawnAgent (killAgent s old) nid .Orchestrator none).agents)
                      nid (fun a => { a with phase := .Terminal }) := by
                simp [restartDeactivated, restartFailure, hx, killAgent, setPhase, spawnAgent]
              rw [hgoal] at ha
              exact Or.inl ((idlePreserved_trans
                (idlePreserved_trans
                  (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
                    (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))
                  (idlePreserved_spawn (killAgent s old) nid .Orchestrator none))
                (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
                  (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))) a ha hidle)
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2] at ha
        exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1] at ha
        exact Or.inl (idlePreserved_spawn s orchId .Orchestrator none a ha hidle)
      · rw [h2] at ha
        exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      cases hx : s.orchestrator.agent with
      | none =>
        have hgoal : (stopTeamworkEffect s).agents = s.agents := by simp [stopTeamworkEffect, hx]
        rw [hgoal] at ha
        exact Or.inl (idlePreserved_refl _ a ha hidle)
      | some old =>
        have hgoal : (stopTeamworkEffect s).agents = (killSubtree s old).agents := by
          simp [stopTeamworkEffect, hx]
        rw [hgoal] at ha
        exact Or.inl (idlePreserved_killSubtree s old a ha hidle)
  | .ToolCall id tool, ⟨_, hcase⟩ =>
      rw [hcase] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .InboxDrain id, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_replace
        (g := fun a => { a with inbox := a.inbox.drop 1, phase := .Running })
        (fun _ => rfl) (fun b _ => Or.inr (drainPhase_ne_idle b)) a ha hidle)
  | .RequirementCovered req, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl (idlePreserved_refl _ a ha hidle)
  | .SpawnVsTtlRace parentId childId childRole, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl ((idlePreserved_trans
        (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
          (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))
        (idlePreserved_spawn (setPhase s parentId .Terminal) childId childRole (some parentId)))
        a ha hidle)
  | .DrainBoundaryMessage agentId m, ⟨_, hcase⟩ =>
      rw [hcase.2] at ha
      exact Or.inl ((idlePreserved_trans
        (idlePreserved_replace (g := fun a => { a with phase := .Terminal })
          (fun _ => rfl) (fun b _ => Or.inr (term_ne_idle b)))
        (idlePreserved_replace (g := fun a => { a with inbox := a.inbox ++ [m] })
          (fun _ => rfl) (fun b _ => Or.inl rfl))) a ha hidle)

/-! ## 4. SentinelIsReadOnly — preservation

`sentinelBlocked` returns `true` exactly when the session is active, the caller id is a
`.Sentinel` agent, and the tool is mutating. Hence the second disjunct of
`SentinelIsReadOnly` holds whenever `teamworkActive = true`, and the first disjunct holds
otherwise: the invariant is **true in every state** (guard-constructional). Preservation is
therefore trivial; the reachability content is `sentinel_blocked_no_step`: a blocked call
admits no transition at all, because `step` requires `sentinelBlocked s e = false`. -/

/-- `List.any` from an existential witness (core-only, induction on the list). -/
theorem list_any_of_exists {α : Type} (l : List α) (p : α → Bool) :
    (∃ x ∈ l, p x = true) → l.any p = true := by
  induction l with
  | nil => intro h; obtain ⟨x, hx, _⟩ := h; cases hx
  | cons x xs ih =>
    intro h
    rw [List.any_cons]
    by_cases hpx : p x = true
    · simp [hpx]
    · have hpx' : p x = false := Bool.eq_false_iff.mpr hpx
      rw [hpx']
      apply ih
      obtain ⟨a, ha, hpa⟩ := h
      simp at ha
      rcases ha with rfl | hxs
      · rw [hpx'] at hpa; cases hpa
      · exact ⟨a, hxs, hpa⟩

theorem sentinelIsReadOnly_holds (s : State) : SentinelIsReadOnly s := by
  by_cases hact : s.orchestrator.teamworkActive = true
  · right
    intro id tool hmut hsent
    have hany : s.agents.any (fun a => a.id == id && a.role == .Sentinel) = true :=
      list_any_of_exists s.agents (fun a => a.id == id && a.role == .Sentinel)
        (by
          obtain ⟨a, ha, hid, hrole⟩ := hsent
          have h1 : (a.id == id) = true := string_beq_iff.mpr hid
          have h2 : (a.role == Role.Sentinel) = true := by simp [hrole]
          exact ⟨a, ha, by simp [h1, h2]⟩)
    simp [sentinelBlocked, hact, hmut, hany]
  · left
    exact Bool.eq_false_iff.mpr hact

theorem sentinelIsReadOnly_preservation :
    ∀ s, SentinelIsReadOnly s → ∀ e s', step s e s' → SentinelIsReadOnly s' :=
  fun _ _ _ _ _ => sentinelIsReadOnly_holds _

/-- Reachability content: a call blocked by the sentinel guard admits no transition. -/
theorem sentinel_blocked_no_step (s : State) (e : Event)
    (hblk : sentinelBlocked s e = true) : ¬ ∃ s', step s e s' := by
  intro ⟨s', hstep⟩
  have hfalse : sentinelBlocked s e = false := hstep.1
  rw [hblk] at hfalse
  cases hfalse

/-! ## 5. ModeExclusivity — preservation

No guarded transition ever sets `swarmActive := true`: the only writer, `startSuccess`, forces
it `false`. `teamworkActive := true` is likewise written only by `startSuccess` (which
simultaneously forces `swarmActive := false`); every other orchestrator-mutating effect
(`stopTeamworkEffect`, `victoryConfirm`, `restartDeactivated`, `capExceeded`) only drives
`teamworkActive` to `false`. The two modes can never be active simultaneously. -/

theorem modeExclusivity_preservation :
    ∀ s, ModeExclusivity s → ∀ e s', step s e s' → ModeExclusivity s' := by
  intro s hmode e s' h
  match e, h with
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1]; simp [ModeExclusivity, startSuccess]
      · rw [h2]; exact hmode
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]; simp [ModeExclusivity, stopTeamworkEffect]
  | .VictoryAudit, ⟨_, hcase⟩ =>
      rw [hcase.2]; simp [ModeExclusivity, victoryConfirm]
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          cases hx : s.orchestrator.agent with
          | none => simp only [restartFailure, hx]; exact hmode
          | some old => simp only [restartFailure, hx]; exact hmode
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            cases hx : s.orchestrator.agent with
            | none => simp only [restartSuccess, hx]; exact hmode
            | some old => simp only [restartSuccess, hx]; exact hmode
          | inr h2 =>
            rw [h2]; simp [ModeExclusivity, restartDeactivated, killAgent, setPhase, spawnAgent]
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; simp [ModeExclusivity, capExceeded]
  | .Spawn id role parent, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .TurnFinish id, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .IdleTtlExpiry id, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .Kill id, ⟨_, hcase⟩ => rcases hcase.2 with hk | hk <;> rw [hk] <;> exact hmode
  | .SendMessage m, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .TaskCreate task, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases taskId with
      | none => exact hmode
      | some tid => exact hmode
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp only [nudgeEffect, hx]; exact hmode
      | some id => simp only [nudgeEffect, hx]; exact hmode
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .ToolCall id tool, ⟨_, hcase⟩ => rw [hcase]; exact hmode
  | .InboxDrain id, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .RequirementCovered req, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .SpawnVsTtlRace p c r, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode
  | .DrainBoundaryMessage id m, ⟨_, hcase⟩ => rw [hcase.2]; exact hmode


/-! ## 6. GateUnanimity — preservation

`gateLedger` is written only by `gateRecord`, whose guard
`gateRecordGuard = teamworkActive ∧ (verdict ≠ .Clean ∨ role = .Auditor)` forces the appended
entry to be well-formed: a CLEAN verdict may be recorded only for the Auditor role. Every
other event leaves `gateLedger` untouched, so the well-formedness hypothesis carries over. -/

theorem gateUnanimity_preservation :
    ∀ s, GateUnanimity s → ∀ e s', step s e s' → GateUnanimity s' := by
  intro s h e s' hstep
  match e, hstep with
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ =>
      rw [hcase.2]
      simp only [gateRecord]
      intro g hgmem hclean
      simp at hgmem
      rcases hgmem with hmem | rfl
      · exact h g hmem hclean
      · have hguard := hcase.1
        simp only [gateRecordGuard] at hguard
        have hor := bool_or_true (bool_and_true hguard).2
        simp at hclean
        cases hor with
        | inr hrole =>
          cases role with
          | Reviewer => exact absurd hrole (by decide)
          | Challenger => exact absurd hrole (by decide)
          | Auditor => rfl
        | inl hne =>
          rw [hclean] at hne
          simp at hne
  | .Spawn id role parent, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TurnFinish id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .IdleTtlExpiry id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .Kill id, ⟨_, hcase⟩ => rcases hcase.2 with hk | hk <;> rw [hk] <;> exact h
  | .SendMessage m, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskCreate task, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases taskId with
      | none => exact h
      | some tid => exact h
  | .VictoryAudit, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp [nudgeEffect, hx]; exact h
      | some id => simp [nudgeEffect, hx]; exact h
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          cases hx : s.orchestrator.agent with
          | none => simp [restartFailure, hx]; exact h
          | some old => simp [restartFailure, hx, killAgent]; exact h
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            cases hx : s.orchestrator.agent with
            | none => simp [restartSuccess, hx]; exact h
            | some old => simp [restartSuccess, hx, killAgent]; exact h
          | inr h2 =>
            rw [h2]
            cases hx : s.orchestrator.agent with
            | none => simp [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
            | some old => simp [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; exact h
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1]; exact h
      · rw [h2]; exact h
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp [stopTeamworkEffect, hx]; exact h
      | some id => simp [stopTeamworkEffect, hx]; exact h
  | .ToolCall id tool, ⟨_, hcase⟩ => rw [hcase]; exact h
  | .InboxDrain id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .RequirementCovered req, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .SpawnVsTtlRace p c r, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .DrainBoundaryMessage id m, ⟨_, hcase⟩ => rw [hcase.2]; exact h

/-! ## 4. RequirementsCovered — preservation (relativized: no StartTeamwork re-seed)

`objective.covered ⊆ objective.requirements` is preserved by every guarded step EXCEPT a
`StartTeamwork`, which REPLACES the whole objective with the environment-supplied one
(teamwork.go startTeamwork seeds the objective from the user request; the model leaves that
input unconstrained, so coverage of a re-seeded objective is not guaranteed). The
`RequirementCovered` event is SAFE: its guard
`requirementCoveredGuard = active ∧ requirements.contains req ∧ ¬covered.contains req`
ensures the appended `req` is already a recorded requirement. All other events leave
`objective` untouched. -/

theorem requirementsCovered_preservation :
    ∀ s, RequirementsCovered s → ∀ e s', step s e s' →
      (∀ obj orchId, e ≠ .StartTeamwork obj orchId) → RequirementsCovered s' := by
  intro s h e s' hstep hne
  match e, hstep with
  | .StartTeamwork obj orchId, _ => exact (hne obj orchId rfl).elim
  | .RequirementCovered req, ⟨_, hcase⟩ =>
      rw [hcase.2]
      have hguard := hcase.1
      simp only [requirementCoveredGuard] at hguard
      obtain ⟨h1, _⟩ := bool_and_true hguard
      obtain ⟨_, hreq⟩ := bool_and_true h1
      have hmem : req ∈ s.objective.requirements :=
        (string_contains_iff_mem s.objective.requirements req).mp hreq
      intro r hrmem
      simp [requirementCovered] at hrmem
      rcases hrmem with hrcov | rfl
      · exact h r hrcov
      · exact hmem
  | .Spawn id role parent, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TurnFinish id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .IdleTtlExpiry id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .Kill id, ⟨_, hcase⟩ => rcases hcase.2 with hk | hk <;> rw [hk] <;> exact h
  | .SendMessage m, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskCreate task, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases taskId with
      | none => exact h
      | some tid => exact h
  | .VictoryAudit, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp [nudgeEffect, hx]; exact h
      | some id => simp [nudgeEffect, hx]; exact h
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          cases hx : s.orchestrator.agent with
          | none => simp [restartFailure, hx]; exact h
          | some old => simp [restartFailure, hx, killAgent]; exact h
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            cases hx : s.orchestrator.agent with
            | none => simp [restartSuccess, hx]; exact h
            | some old => simp [restartSuccess, hx, killAgent]; exact h
          | inr h2 =>
            rw [h2]
            cases hx : s.orchestrator.agent with
            | none => simp [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
            | some old => simp [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; exact h
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp [stopTeamworkEffect, hx]; exact h
      | some id => simp [stopTeamworkEffect, hx]; exact h
  | .ToolCall id tool, ⟨_, hcase⟩ => rw [hcase]; exact h
  | .InboxDrain id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .SpawnVsTtlRace p c r, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .DrainBoundaryMessage id m, ⟨_, hcase⟩ => rw [hcase.2]; exact h

/-! ## 5. DependencySafeDone — preservation (relativized)

Every task marked Done has its EXISTING dependencies Done. Unconditional preservation is
not provable inside the guarded set; the theorem is RELATIVIZED: it returns the invariant
OR an explicit witness event. The two Go-reachable Done-marking paths (BugLedger material,
documented on the `DependencySafeDone` definition in Invariants.lean):
- `TaskUpdate` demoting a Done dependency (non-Done status updates are unguarded), which
  un-Dones-safe a Done dependent;
- `MergeWorktree` with a task id, marking it Done through Go's unguarded `updateTaskStatus`.
The `TaskCreate` disjunct is a model-only allowance: Go's `team_task_create` hardcodes
Status "pending" (teamwork.go ~L595), so that tool never creates an already-Done task;
the only other creation path (the /teamwork seed steps, teamwork.go L138-149) can carry
Done, but seeded tasks are dep-free (PlanStepSnapshot has no DependsOn —
desktop_facade.go:200-204 — so `depsSatisfied` holds vacuously). The event is kept for
event-space completeness (permissive superset, no Go guarantee).

Note the witness disjuncts are guard-agnostic: ANY `TaskCreate` / `TaskUpdate` /
`MergeWorktree` step yields a witness regardless of guards or task state — the proof does
not inspect the guard outcome in those cases. Every other event leaves `tasks` untouched. -/

theorem dependencySafeDone_preservation :
    ∀ s, DependencySafeDone s → ∀ e s', step s e s' →
      DependencySafeDone s' ∨
        (∃ task, e = .TaskCreate task) ∨
        (∃ taskId status assignee, e = .TaskUpdate taskId status assignee) ∨
        (∃ subId ms iter taskId, e = .MergeWorktree subId ms iter taskId) := by
  intro s h e s' hstep
  match e, hstep with
  | .TaskCreate task, _ => exact Or.inr (Or.inl ⟨task, rfl⟩)
  | .TaskUpdate taskId status assignee, _ =>
      exact Or.inr (Or.inr (Or.inl ⟨taskId, status, assignee, rfl⟩))
  | .MergeWorktree subId ms iter taskId, _ =>
      exact Or.inr (Or.inr (Or.inr ⟨subId, ms, iter, taskId, rfl⟩))
  | .Spawn id role parent, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .TurnFinish id, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .IdleTtlExpiry id, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .Kill id, ⟨_, hcase⟩ => rcases hcase.2 with hk | hk <;> rw [hk] <;> exact Or.inl h
  | .SendMessage m, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .VictoryAudit, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      apply Or.inl
      cases hx : s.orchestrator.agent with
      | none => simp only [nudgeEffect, hx]; exact h
      | some id => simp only [nudgeEffect, hx]; exact h
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      apply Or.inl
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨_, hA⟩ := hunder
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          cases hx : s.orchestrator.agent with
          | none => simp only [restartFailure, hx]; exact h
          | some old => simp only [restartFailure, hx, killAgent]; exact h
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            cases hx : s.orchestrator.agent with
            | none => simp only [restartSuccess, hx]; exact h
            | some old => simp only [restartSuccess, hx, killAgent]; exact h
          | inr h2 =>
            rw [h2]
            cases hx : s.orchestrator.agent with
            | none => simp only [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
            | some old => simp only [restartDeactivated, restartFailure, hx, killAgent, spawnAgent]; exact h
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; exact h
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1]; exact Or.inl h
      · rw [h2]; exact Or.inl h
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]
      apply Or.inl
      cases hx : s.orchestrator.agent with
      | none => simp only [stopTeamworkEffect, hx]; exact h
      | some id => simp only [stopTeamworkEffect, hx]; exact h
  | .ToolCall id tool, ⟨_, hcase⟩ => rw [hcase]; exact Or.inl h
  | .InboxDrain id, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .RequirementCovered req, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .SpawnVsTtlRace p c r, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h
  | .DrainBoundaryMessage id m, ⟨_, hcase⟩ => rw [hcase.2]; exact Or.inl h

/-! ## 8. WatchdogRestartsBounded — preservation (full)

`restartCount ≤ maxTeamworkRestarts` is preserved by EVERY guarded step. Only two effects
touch the counter:
- `restartSuccess` (inside a guarded `WatchdogTick .Restart`) increments it by one, but only
  under `restartUnderCap` (`restartCount < maxTeamworkRestarts`), so the result lands at
  `≤ maxTeamworkRestarts`; `restartFailure`/`restartDeactivated`/`capExceeded` leave it alone;
- `startSuccess` (inside `StartTeamwork`) resets it to `0`.

The Bool `restartUnderCap` is `decide (restartCount < maxTeamworkRestarts)`; the hypothesis
`restartUnderCap s = true` is converted to the Nat inequality with `of_decide_eq_true`. -/

theorem watchdogRestartsBounded_preservation :
    ∀ s, WatchdogRestartsBounded s → ∀ e s', step s e s' → WatchdogRestartsBounded s' := by
  intro s h e s' hstep
  match e, hstep with
  | .Spawn id role parent, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TurnFinish id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .IdleTtlExpiry id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .Kill id, ⟨_, hcase⟩ => rcases hcase.2 with hk | hk <;> rw [hk] <;> exact h
  | .SendMessage m, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskCreate task, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .TaskUpdate taskId status assignee, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .GateRecord ms iter role verdict, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .MergeWorktree subId ms iter taskId, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases taskId with
      | none => exact h
      | some tid => exact h
  | .VictoryAudit, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Nudge _, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp only [nudgeEffect, hx]; exact h
      | some id => simp only [nudgeEffect, hx]; exact h
  | .WatchdogTick .Stop _, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .WatchdogTick .Restart newId, ⟨_, hcase⟩ =>
      cases hcase.2 with
      | inl hunder =>
        obtain ⟨hunder1, hA⟩ := hunder
        have hlt : s.watchdog.restartCount < maxTeamworkRestarts :=
          of_decide_eq_true (by simpa [restartUnderCap] using hunder1)
        cases hA with
        | inl hnil =>
          obtain ⟨hn, hfail⟩ := hnil
          rw [hfail]
          cases hx : s.orchestrator.agent with
          | none => simp only [restartFailure, hx]; exact h
          | some old => simp only [restartFailure, hx]; exact h
        | inr hex =>
          obtain ⟨nid, hnideq, hsucc⟩ := hex
          cases hsucc with
          | inl h1 =>
            rw [h1]
            show (restartSuccess s nid).watchdog.restartCount ≤ maxTeamworkRestarts
            have hrc : (restartSuccess s nid).watchdog.restartCount =
                s.watchdog.restartCount + 1 := by
              cases hx : s.orchestrator.agent with
              | none => simp [restartSuccess, hx]
              | some old => simp [restartSuccess, hx, killAgent, setPhase]
            rw [hrc]
            exact Nat.succ_le_of_lt hlt
          | inr h2 =>
            rw [h2]
            cases hx : s.orchestrator.agent with
            | none => simp only [restartDeactivated, restartFailure, hx]; exact h
            | some old => simp only [restartDeactivated, restartFailure, hx]; exact h
      | inr hcap0 =>
        obtain ⟨_, hcap2⟩ := hcap0
        rw [hcap2]; exact h
  | .StartTeamwork obj orchId, ⟨_, hcase⟩ =>
      rcases hcase.2 with h1 | h2
      · rw [h1]; exact Nat.zero_le _
      · rw [h2]; exact h
  | .StopTeamwork, ⟨_, hcase⟩ =>
      rw [hcase.2]
      cases hx : s.orchestrator.agent with
      | none => simp only [stopTeamworkEffect, hx]; exact h
      | some id => simp only [stopTeamworkEffect, hx]; exact h
  | .ToolCall id tool, ⟨_, hcase⟩ => rw [hcase]; exact h
  | .InboxDrain id, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .RequirementCovered req, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .SpawnVsTtlRace p c r, ⟨_, hcase⟩ => rw [hcase.2]; exact h
  | .DrainBoundaryMessage id m, ⟨_, hcase⟩ => rw [hcase.2]; exact h

end Teamwork.Model

open Teamwork.Model

/-! ## Sanity checks and axiom audit

`initialState` satisfies all nine invariants: the eight computable Bool companions all
evaluate to `true`, and the restart counter is `0 ≤ maxTeamworkRestarts`. The axiom audit
confirms every preservation theorem rests only on core propositional/choice/quotient axioms
(`propext`, `Classical.choice`, `Quot.sound`) — no proof-admission or `native_decide`
axioms, nothing beyond Lean core. -/

#eval (noOrphansB initialState, uniqueOrchestratorB initialState, noEarlyIdleB initialState,
       requirementsCoveredB initialState, gateUnanimityB initialState,
       dependencySafeDoneB initialState, sentinelIsReadOnlyB initialState,
       modeExclusivityB initialState,
       decide (initialState.watchdog.restartCount ≤ maxTeamworkRestarts))

#print axioms Teamwork.Model.noOrphans_preservation
#print axioms Teamwork.Model.uniqueOrchestrator_preservation
#print axioms Teamwork.Model.noEarlyIdle_preservation
#print axioms Teamwork.Model.sentinelIsReadOnly_preservation
#print axioms Teamwork.Model.modeExclusivity_preservation
#print axioms Teamwork.Model.gateUnanimity_preservation
#print axioms Teamwork.Model.requirementsCovered_preservation
#print axioms Teamwork.Model.dependencySafeDone_preservation
#print axioms Teamwork.Model.watchdogRestartsBounded_preservation
