/-
Nondeterministic transition relation `step : State → Event → State → Prop` for the µPi
background-job hub and its scoped waits ('Hardened wait' S4 / T4).

Every event has a Bool guard plus a deterministic effect, mirroring the conventions of
`Teamwork/Model/Transition.lean`. Guards/effects anchor the as-built Go (main @
34d2649a1, S1+S2+S3 merged):

- SpawnJob        jobs.Manager.Add (jobs.go)
- EndJob          jobs.Manager.endJob + waitersForJobLocked audience wake (jobs.go)
- AgentMessage    jobs/hub.go SendMessage, non-root branch (D6/Bug B): appendMessageLocked
                  + target.PendingAddressed ++ [msg] + wake waiters with owner == to.
                  The addressing paths that name the ROOT session (`to = ""` normalizing
                  to jobs.RootAgentID "root", and the `to = "root"` branch) route to
                  root's report-on-sender-job path and are outside the modeled surface:
                  the modeled event requires a named non-terminal recipient JOB, which
                  excludes both root tokens (root is ownership "", addressed "root";
                  neither names a job row in any state produced by guarded transitions
                  of this model from initialState — and even for a state containing a
                  job literally named "root", the wake/claim audience rules below still
                  hold uniformly for every agent).
- UserInput       the session-scoped wake path: Session.QueueSteer/QueueFollowUp and
                  session_prompt.go call backgroundJobs.WakeAgent(s.hubAgentID), and the
                  interactive TUI path (Bug A fix) calls wakeUserInput → WakeAgent("") —
                  interactive mode hosts ONLY the root session, so the "" wake covers the
                  TUI path (F6, board N10). Modeled as "wake every waiter owned by `to`".
- WaitBegin       WaitTool.Execute → computeWaitScope (P1 gate) → jobs.waitForEnd
                  registration with the scope COPIED at registration (F3).
- WaitTimeout     the wait's deadline elapsed (jobs.waitForEnd timer branch).
- Claim           an audience take: the d=0 fast-claim path of WaitTool.Execute
                  (WaitAndTakeUnreportedScoped(ctx, 0, ...)) and, for claimer "",
                  root's JobReporter.report → takeUnreportedIfNoWaiters →
                  takeUnreportedLocked (F5 guard).

DELIBERATE COLLAPSES (documented, never widening Go's permissions):
1. Wake evidence lingers. Go unregisters a waiter when its wait returns; the model keeps
   the record with `parked := false` (and `woken := true` where a wake fired) so the
   wake evidence stays observable for HU-INTERRUPT-COVERAGE. Consequence: the F5
   reporter block (`reporterBlockedB`) can outlast Go's — conservative for
   HU-NO-SCOPED-STEAL (root's reporter is blocked at least as long).
2. Concurrency. Go resolves concurrent claims/wakes by mutex ordering; the model applies
   effects deterministically in job/waiter list order. Every explored edge remains a
   genuine step edge (Hub/Explore.lean `successors_sound`).
3. The wait ladder. WaitLadder rungs are per WaitTool instance (one per session; the
   `waitIdleState.owner` field records the rung owner for test clarity — M3 finding 7,
   board N13). The model collapses the ladder into the per-call bound `dur` carried by
   WaitBegin: P1 only requires the bound to be finite and bound at registration.
4. Delivery failure. hub.go's spec.Deliver error path (F2 rollback, board N10) is not
   modeled: there is no failure event, so no addressed entry is ever created without
   delivery. T6's scan-and-remove rollback rewrite (N13 MAJOR-2) lives entirely on this
   unmodeled failure path.
-/
import Hub.State

namespace Hub

/-! ## Events -/

/-- Hub events. Note the deliberate absence of a `Watch` event: D3 has no persistent
watch registry — `on` targets are per-call inputs bound into WaitBegin's scope (the
scope set of a registered waiter IS the watch set). -/
inductive Event where
  /-- jobs.Manager.Add: register a new job (fresh id required). -/
  | SpawnJob (job : Job)
  /-- jobs.Manager.endJob: terminalize a non-terminal job; clear its pending report;
  wake the audience (waitersForJobLocked). -/
  | EndJob (jobId : String)
  /-- jobs/hub.go SendMessage, non-root branch (Bug B / D6): mailbox append +
  claimable addressed entry on the recipient's job + wake the recipient's waiters. -/
  | AgentMessage (sender to body : String)
  /-- Session-scoped user-input wake (Bug A): WakeAgent(to). `to = ""` is the root
  session (the interactive TUI path hosts only root — F6). -/
  | UserInput (to : String)
  /-- WaitTool park: register a waiter for owner with the computeWaitScope-computed
  scope (copied at registration, F3) and bound `dur` (P1: non-empty, finite). -/
  | WaitBegin (owner : String) (scope : List String) (dur : Nat)
  /-- The wait's deadline elapsed; the owner's parked waiters return. -/
  | WaitTimeout (owner : String)
  /-- Audience take (claimUnreportedLocked). claimer "" is root's legacy fallback-sink
  claim (JobReporter / root waiter): hub-wide reports, NEVER addressed messages, and
  guard-blocked while ANY waiter is parked (F5). A non-empty claimer claims its own
  audience: reports of owned/watched jobs + messages addressed to it. -/
  | Claim (claimer : String) (scope : List String) (byR : Reporter)
  deriving DecidableEq, Repr

/-! ## Guards -/

def spawnJobGuard (s : State) (j : Job) : Bool :=
  !s.jobs.any fun k => k.id == j.id

def endJobGuard (s : State) (jid : String) : Bool :=
  match findJob s jid with
  | none => false
  | some j => !isTerminal j.status

/-- SendMessage's non-root branch requires a named, non-terminal recipient job (the
recipient tokens that name the root session are outside the modeled surface — see the
header note). -/
def agentMessageGuard (s : State) (to : String) : Bool :=
  match findJob s to with
  | none => false
  | some j => !isTerminal j.status

/-- UserInput always steps (a wake with no parked waiter is a no-op, exactly as Go's
WakeAgent on an empty waiter set). -/
def userInputGuard (_s : State) (_to : String) : Bool := true

/-- WaitBegin guard = computeWaitScope's unknown-ID rejection + the P1 gate:
non-empty scope (no hub-wide legacy parking from the modeled tool path), positive
finite bound, every scope ID names a known job (unknown `on` IDs are a tool error and
never park), and the scope actually holds events a wait can act on (P1: never park on
an empty event set — an empty scope returns immediately via formatScopedNothing). -/
def waitBeginGuard (s : State) (owner : String) (scope : List String) (dur : Nat) : Bool :=
  !scope.isEmpty && !(dur == 0) &&
    (scope.all fun id => (findJob s id).isSome) &&
    scopeHasEventsB s owner scope

def waitTimeoutGuard (s : State) (owner : String) : Bool :=
  s.waiters.any fun w => w.owner == owner && w.parked

/-- Claimable-entry existence for a non-root audience (the Claim guard of the
waitForEnd/wait-tool fast-claim path). -/
def entriesClaimableFor (s : State) (owner : String) (scope : List String) : Bool :=
  !(owner == "") &&
    s.jobs.any fun j =>
      j.addressed.any fun m => m.recipient == owner
      || (reportPendingB j && claimableB j owner scope)

/-- Claim guard. claimer "" models root's JobReporter claim path ONLY
(JobReporter.report → takeUnreportedIfNoWaiters): that path is F5-guarded —
takeUnreportedIfNoWaiters returns "blocked" while ANY waiter is parked —
including scoped subagent waiters whose audience excludes the report (board
N10 F5; the incident test guards this semantics). The F5 block describes only
this path: Go's root wait-tool fast claim (waitForEnd → claimUnreportedLocked)
is not waiter-blocked and is not modeled as a `Claim ""` step here. A
non-empty claimer needs at least one entry its audience can take. -/
def claimGuard (s : State) (claimer : String) (scope : List String) : Bool :=
  if claimer == "" then
    !reporterBlockedB s
  else
    entriesClaimableFor s claimer scope

/-! ## Effects -/

def spawnJob (s : State) (j : Job) : State :=
  { s with jobs := s.jobs ++ [j] }

/-- endJob: terminalize (PendingReport cleared, as Go's endJob does), then wake the
audience per waitersForJobLocked. The job's `addressed` list survives termination
(pruneLocked keeps ended jobs with unclaimed addressed messages; F4: no cap). -/
def endJobEffect (s : State) (jid : String) : State :=
  match findJob s jid with
  | none => s
  | some j =>
      let s1 : State := { s with jobs := s.jobs.map (fun k =>
        if k.id == jid then { k with status := .Terminal, pendingReport := false } else k) }
      { s1 with waiters := s1.waiters.map (fun w =>
        if wakeAudienceB w j then { w with parked := false, woken := true } else w) }

/-- WakeAgent(to): flip `parked`/`woken` on the owner's waiters (waitForEnd's OutcomeWoken
return path; the record lingers as evidence — see collapse note 1). -/
def userInputEffect (s : State) (to : String) : State :=
  { s with waiters := s.waiters.map (fun w =>
    if w.owner == to then { w with parked := false, woken := true } else w) }

/-- SendMessage non-root branch: mailbox append (empty sender normalized to the hub
address "root", as Go does) + addressed entry on the recipient's job + wake the
recipient's waiters (owner == to). -/
def agentMessageEffect (s : State) (sender to body : String) : State :=
  let sender' := if sender == "" then "root" else sender
  let msg : HubMessage := { id := s!"msg{s.messages.length + 1}", sender := sender', recipient := to, body := body }
  let s1 : State := { s with messages := s.messages ++ [msg] }
  let s2 : State := { s1 with jobs := s1.jobs.map (fun j =>
    if j.id == to then { j with addressed := j.addressed ++ [msg] } else j) }
  { s2 with waiters := s2.waiters.map (fun w =>
    if w.owner == to then { w with parked := false, woken := true } else w) }

/-- WaitBegin: register the waiter with the scope AS COMPUTED (the model's list is
already the registration copy — F3: Go copies the caller's map at registration; a List
value cannot be mutated by a later caller, which is the point of the copy). -/
def waitBeginEffect (s : State) (owner : String) (scope : List String) (dur : Nat) : State :=
  { s with waiters := s.waiters ++
      [{ owner := owner, scope := scope, deadline := some dur, parked := true, woken := false }] }

/-- Deadline elapsed: the owner's parked waiters return (unparked). -/
def waitTimeoutEffect (s : State) (owner : String) : State :=
  { s with waiters := s.waiters.map (fun w =>
    if w.owner == owner && w.parked then { w with parked := false } else w) }

/-- Audience take (claimUnreportedLocked). Root ("") claims EVERY reportPending job
hub-wide (legacy fallback sink) and NEVER addressed messages; a non-root audience
claims addressed messages addressed to it and reports of jobs it owns or watches
(claimableLocked), clearing each claimed entry. `byR` tags the claim (display-only). -/
def takeFor (s : State) (owner : String) (scope : List String) (byR : Reporter) : State :=
  { s with jobs := s.jobs.map (fun j =>
      let mine := j.addressed.filter (fun m => m.recipient == owner)
      let rep := reportPendingB j && claimableB j owner scope
      let cleared : Job := { j with addressed := j.addressed.filter (fun m => m.recipient != owner) }
      let tagged : Job := if rep then { cleared with reporter := byR } else cleared
      if !(owner == "") && !mine.isEmpty then
        if rep then { tagged with pendingReport := false } else tagged
      else if rep then
        { j with reporter := byR, pendingReport := false }
      else j) }

/-- Per-job F5 root reporter take (`takeUnreportedIfNoWaiters` in jobs.go): claims only
pending reports that no parked waiter's audience can claim, leaving reports belonging to
parked waiters untouched and never touching addressed messages. -/
def takeForRootReporter (s : State) (byR : Reporter) : State :=
  { s with jobs := s.jobs.map (fun j =>
      if reporterCanClaimJobB s j then
        { j with reporter := byR, pendingReport := false }
      else j) }

def claimEffect (s : State) (claimer : String) (scope : List String) (byR : Reporter) : State :=
  if claimer == "" then takeForRootReporter s byR else takeFor s claimer scope byR

/-! ## The transition relation -/

def stepCase (s : State) (e : Event) (s' : State) : Prop :=
  match e with
  | .SpawnJob j =>
      (spawnJobGuard s j = true) ∧ s' = spawnJob s j
  | .EndJob jid =>
      (endJobGuard s jid = true) ∧ s' = endJobEffect s jid
  | .AgentMessage sender to body =>
      (agentMessageGuard s to = true) ∧ s' = agentMessageEffect s sender to body
  | .UserInput to =>
      (userInputGuard s to = true) ∧ s' = userInputEffect s to
  | .WaitBegin owner scope dur =>
      (waitBeginGuard s owner scope dur = true) ∧
        s' = waitBeginEffect s owner scope dur
  | .WaitTimeout owner =>
      (waitTimeoutGuard s owner = true) ∧ s' = waitTimeoutEffect s owner
  | .Claim claimer scope byR =>
      (claimGuard s claimer scope = true) ∧ s' = claimEffect s claimer scope byR

/-- Guarded nondeterministic transition relation. -/
def step (s : State) (e : Event) (s' : State) : Prop :=
  stepCase s e s'

/-! ## Small bridges used by the proofs (core-only). Note: in Lean 4 `a != b` is BEq
equality (the same as `a == b`); Bool negation is written `!(a == b)`. -/

/-- `!l.isEmpty = true` implies `l ≠ []` (guard facts are Bool, the P1 statement is Prop). -/
theorem ne_nil_of_notIsEmpty {α : Type} {l : List α} (h : !l.isEmpty = true) : l ≠ [] := by
  cases l with
  | nil => cases h
  | cons => intro h'; cases h'

/-- `!(dur == 0) = true` implies `0 < dur`. -/
theorem pos_of_not_eq_zero {dur : Nat} (h : !(dur == 0) = true) : 0 < dur := by
  cases dur with
  | zero => exact absurd h (by decide)
  | succ d => exact Nat.succ_pos d

/-- BEq facts on `String` convert to propositional equality (simp normalizes `==`). -/
theorem eq_of_beq_eq_true {a b : String} (h : (a == b) = true) : a = b := by
  simpa using h

/-- Claim transitions never touch the waiter list (audience takes rewrite jobs only). -/
theorem claim_waiters_unchanged (s : State) (claimer : String) (scope : List String)
    (byR : Reporter) : (claimEffect s claimer scope byR).waiters = s.waiters := by
  by_cases hc : (claimer == "") = true
  · have heff : (claimEffect s claimer scope byR = takeForRootReporter s byR) := by
      simp [claimEffect, hc]
    rw [heff]
    rfl
  · have heff : (claimEffect s claimer scope byR = takeFor s claimer scope byR) := by
      simp [claimEffect, hc]
    rw [heff]
    rfl

/-! ## HU-WAIT-WELL-DEFINED -/

/-- Every guarded WaitBegin binds (events, bound) at registration: non-empty scope,
positive finite deadline, P1 gate passed, and the registered waiter carries exactly
these values (scope copied — F3). -/
theorem waitBeginBinds (s s' : State) (owner : String) (scope : List String) (dur : Nat) :
    step s (.WaitBegin owner scope dur) s' →
    !scope.isEmpty = true ∧ 0 < dur ∧ scopeHasEventsB s owner scope = true ∧
      ∃ w ∈ s'.waiters, w.owner = owner ∧ w.scope = scope ∧ w.deadline = some dur ∧ w.parked = true := by
  intro h
  rcases h with ⟨hg, rfl⟩
  -- waitBeginGuard is left-associated: (((A && B) && C) && D) = true.
  have h1 := Bool.and_eq_true_iff.1 hg
  have h2 := Bool.and_eq_true_iff.1 h1.1
  have h3 := Bool.and_eq_true_iff.1 h2.1
  refine ⟨h3.1, pos_of_not_eq_zero h3.2, h1.2, ?_⟩
  exact ⟨{ owner := owner, scope := scope, deadline := some dur, parked := true, woken := false },
    List.mem_append.mpr (Or.inr (List.Mem.head ..)), rfl, rfl, rfl, rfl⟩

/-- **HU-WAIT-WELL-DEFINED** preservation: if every parked waiter waits on a non-empty
scope with a finite bound, every guarded step preserves that. WaitBegin is the only
waiter-creating transition and its guard binds the conditions; wake/timeout transitions
only UNPARK waiters (the predicate is about parked ones); claim transitions never touch
waiters. -/
theorem waitWellDefined_preservation :
    ∀ (s s' : State) (e : Event), step s e s' → waitWellDefined s → waitWellDefined s' := by
  intro s s' e hstep hwd
  cases e with
  | SpawnJob j =>
      rcases hstep with ⟨hg, heq⟩
      -- Waiters untouched.
      subst heq
      intro w hw
      exact hwd w hw
  | EndJob jid =>
      rcases hstep with ⟨hg, heq⟩
      subst heq
      cases hjo : findJob s jid with
      | none =>
          have hfalse : endJobGuard s jid = false := by simp [endJobGuard, hjo]
          rw [hfalse] at hg
          exact absurd hg (by decide)
      | some j =>
          have hmap : (endJobEffect s jid).waiters = s.waiters.map (fun w =>
              if wakeAudienceB w j then { w with parked := false, woken := true } else w) := by
            simp [endJobEffect, hjo]
          intro w' hw'
          rw [hmap] at hw'
          obtain ⟨w, hw, hwf⟩ := List.mem_map.mp hw'
          by_cases hc : (wakeAudienceB w j) = true
          · have hwp : w'.parked = false := by rw [← hwf]; simp [hc]
            intro hp; rw [hwp] at hp; exact absurd hp (by decide)
          · have hwe : w' = w := by rw [← hwf]; simp [hc]
            rw [hwe]
            exact hwd w hw
  | AgentMessage sender to body =>
      rcases hstep with ⟨hg, heq⟩
      subst heq
      have hmap : (agentMessageEffect s sender to body).waiters = s.waiters.map (fun w =>
          if w.owner == to then { w with parked := false, woken := true } else w) := rfl
      intro w' hw'
      rw [hmap] at hw'
      obtain ⟨w, hw, hwf⟩ := List.mem_map.mp hw'
      by_cases hc : (w.owner == to) = true
      · have hwp : w'.parked = false := by rw [← hwf]; simp [hc]
        intro hp; rw [hwp] at hp; exact absurd hp (by decide)
      · have hwe : w' = w := by rw [← hwf]; simp [hc]
        rw [hwe]
        exact hwd w hw
  | UserInput to =>
      rcases hstep with ⟨hg, heq⟩
      subst heq
      have hmap : (userInputEffect s to).waiters = s.waiters.map (fun w =>
          if w.owner == to then { w with parked := false, woken := true } else w) := rfl
      intro w' hw'
      rw [hmap] at hw'
      obtain ⟨w, hw, hwf⟩ := List.mem_map.mp hw'
      by_cases hc : (w.owner == to) = true
      · have hwp : w'.parked = false := by rw [← hwf]; simp [hc]
        intro hp; rw [hwp] at hp; exact absurd hp (by decide)
      · have hwe : w' = w := by rw [← hwf]; simp [hc]
        rw [hwe]
        exact hwd w hw
  | WaitBegin owner scope dur =>
      rcases hstep with ⟨hg, heq⟩
      subst heq
      -- waitBeginGuard is left-associated: (((A && B) && C) && D) = true.
      have h1 := Bool.and_eq_true_iff.1 hg
      have h2 := Bool.and_eq_true_iff.1 h1.1
      have hA : !scope.isEmpty = true := (Bool.and_eq_true_iff.1 h2.1).1
      have hmap : (waitBeginEffect s owner scope dur).waiters = s.waiters ++
          [{ owner := owner, scope := scope, deadline := some dur, parked := true, woken := false }] := rfl
      intro w' hw'
      rw [hmap] at hw'
      rcases List.mem_append.mp hw' with hw'' | hw''
      · exact hwd w' hw''
      · have hwe : w' = { owner := owner, scope := scope, deadline := some dur, parked := true, woken := false } :=
          List.mem_singleton.mp hw''
        rw [hwe]
        intro _
        refine ⟨ne_nil_of_notIsEmpty hA, ?_⟩
        simp
  | WaitTimeout owner =>
      rcases hstep with ⟨hg, heq⟩
      subst heq
      have hmap : (waitTimeoutEffect s owner).waiters = s.waiters.map (fun w =>
          if w.owner == owner && w.parked then { w with parked := false } else w) := rfl
      intro w' hw'
      rw [hmap] at hw'
      obtain ⟨w, hw, hwf⟩ := List.mem_map.mp hw'
      by_cases hc : (w.owner == owner && w.parked) = true
      · have hwp : w'.parked = false := by rw [← hwf]; simp [hc]
        intro hp; rw [hwp] at hp; exact absurd hp (by decide)
      · have hwe : w' = w := by rw [← hwf]; simp [hc]
        rw [hwe]
        exact hwd w hw
  | Claim claimer scope byR =>
      rcases hstep with ⟨hg, heq⟩
      -- Claims never touch the waiter list.
      subst heq
      intro w hw
      rw [claim_waiters_unchanged s claimer scope byR] at hw
      exact hwd w hw

/-! ## HU-INTERRUPT-COVERAGE -/

/-- **HU-INTERRUPT-COVERAGE**: for each interrupt class targeting agent `a` —
UserInput(to a), AgentMessage(to a), or EndJob(jid) whose job is owned by `a` or
watched by `a` — if `a` has a parked waiter in `s`, then after the guarded step `a` is
covered: some waiter of `a` is woken, or an entry claimable by `a` exists. In the
modeled classes the wake witness always discharges the obligation (Bug A: user input
wakes the target session's waits; Bug B: hub messages addressed to an agent wake it;
completion of an owned/watched job wakes its audience). -/
theorem interruptCoverage_preservation :
    ∀ (s s' : State) (e : Event) (a : String),
      step s e s' →
      ((∃ x, e = .UserInput x ∧ x = a)
        ∨ (∃ sndr body, e = .AgentMessage sndr a body)
        ∨ (∃ jid j, e = .EndJob jid ∧ findJob s jid = some j ∧
            (j.owner = a ∨ watchedByB s a j.id = true))) →
      parkedWaiterOfB s a = true →
      coveredAfter s' a := by
  intro s s' e a hstep hclass hparked
  obtain ⟨w, hw, hwf⟩ := List.any_eq_true.1 hparked
  have hwOwnB : (w.owner == a) = true := (Bool.and_eq_true_iff.1 hwf).1
  have hwOwn : w.owner = a := eq_of_beq_eq_true hwOwnB
  rcases hclass with hx | hf | hj
  · obtain ⟨x, hxe, hxa⟩ := hx
    subst hxe hxa
    rcases hstep with ⟨_, heq⟩
    subst heq
    refine Or.inl ⟨{ w with parked := false, woken := true }, ?_, hwOwn, rfl⟩
    exact List.mem_map.mpr ⟨w, hw, by simp [hwOwn]⟩
  · obtain ⟨sndr, body, hfe⟩ := hf
    subst hfe
    rcases hstep with ⟨_, heq⟩
    subst heq
    refine Or.inl ⟨{ w with parked := false, woken := true }, ?_, hwOwn, rfl⟩
    exact List.mem_map.mpr ⟨w, hw, by simp [hwOwn]⟩
  · obtain ⟨jid, j, hje, hfj, hjaud⟩ := hj
    subst hje
    rcases hstep with ⟨_, heq⟩
    subst heq
    simp only [endJobEffect, hfj]
    rcases hjaud with hOwn | hWatch
    · -- j is owned by a: the parked waiter of a wakes (owner match).
      have heq2 : j.owner = w.owner := hOwn.trans hwOwn.symm
      have hwake : wakeAudienceB w j = true := by
        simp [wakeAudienceB]
        exact Or.inr heq2
      refine Or.inl ⟨{ w with parked := false, woken := true }, ?_, hwOwn, rfl⟩
      exact List.mem_map.mpr ⟨w, hw, by simp [hwake]⟩
    · -- a watches j: a watching waiter of a wakes.
      obtain ⟨w2, hw2, hwf2⟩ := List.any_eq_true.1 hWatch
      have hw2Own : w2.owner = a := eq_of_beq_eq_true ((Bool.and_eq_true_iff.1 hwf2).1)
      have hw2Watch : w2.scope.contains j.id = true := (Bool.and_eq_true_iff.1 hwf2).2
      have hwake : wakeAudienceB w2 j = true := by
        simp [wakeAudienceB]
        exact Or.inl (Or.inr (by simpa using hw2Watch))
      refine Or.inl ⟨{ w2 with parked := false, woken := true }, ?_, hw2Own, rfl⟩
      exact List.mem_map.mpr ⟨w2, hw2, by simp [hwake]⟩

/-! ## HU-NO-SCOPED-STEAL -/

/-- Per-job F5 block lemma: if every pending report in `s` is claimable by some parked
waiter, root's JobReporter claim guard is blocked (`reporterBlockedB s = true`). -/
theorem reporterBlocked_of_allPendingClaimed (s : State) :
    (∀ j ∈ s.jobs, reportPendingB j = true → waiterClaimsJobB s j = true) →
    reporterBlockedB s = true := by
  intro hall
  unfold reporterBlockedB
  have hfalse : (s.jobs.any fun j => reporterCanClaimJobB s j) = false := by
    cases h : (s.jobs.any fun j => reporterCanClaimJobB s j) with
    | false => rfl
    | true =>
      obtain ⟨j, hj, hcan⟩ := List.any_eq_true.1 h
      unfold reporterCanClaimJobB at hcan
      have h1 := Bool.and_eq_true_iff.1 hcan
      have hwc := hall j hj h1.1
      rw [hwc] at h1
      exact absurd h1.2 (by decide)
  simp [hfalse]

/-- **HU-NO-SCOPED-STEAL**: root's reporter claim (`Claim ""` — JobReporter.report →
takeUnreportedIfNoWaiters) never steals any job `j` whose report is in a parked
waiter's audience: `j` survives in `s'.jobs` untouched (keeping its exact `reporter`,
`pendingReport`, and `addressed` fields). Unrelated pending reports (such as a root
background job while a subagent is parked on its own child job) can still be claimed
so the idle root wakes promptly. -/
theorem noScopedSteal_preservation :
    ∀ (s s' : State) (scope : List String) (byR : Reporter) (j : Job),
      step s (.Claim "" scope byR) s' →
      j ∈ s.jobs →
      waiterClaimsJobB s j = true →
      j ∈ s'.jobs := by
  intro s s' scope byR j hstep hj hclaim
  rcases hstep with ⟨_, heq⟩
  subst heq
  have hcant : reporterCanClaimJobB s j = false := by
    simp [reporterCanClaimJobB, hclaim]
  change j ∈ (takeForRootReporter s byR).jobs
  refine List.mem_map.mpr ⟨j, hj, ?_⟩
  simp [hcant]

/-- Corollary: while a parked waiter `w` has a claimable pending job `j`, any step of
root's reporter leaves `j` untouched in `s'.jobs`. -/
theorem noScopedSteal_entry_survives :
    ∀ (s s' : State) (w : Waiter) (scope : List String) (byR : Reporter) (j : Job),
      step s (.Claim "" scope byR) s' →
      w ∈ s.waiters →
      w.parked = true →
      j ∈ s.jobs →
      reportPendingB j = true →
      claimableB j w.owner w.scope = true →
      j ∈ s'.jobs := by
  intro s s' w scope byR j hstep hw hparked hj _ hclaim
  have hwc : waiterClaimsJobB s j = true := by
    show (s.waiters.any fun x => x.parked && claimableB j x.owner x.scope) = true
    rw [List.any_eq_true]
    exact ⟨w, hw, by simp [hparked, hclaim]⟩
  exact noScopedSteal_preservation s s' scope byR j hstep hj hwc

/-! ## Pre-fix counterexample demo (honesty for HU-NO-SCOPED-STEAL)

The pre-fix reporter guard blocked root only on ROOT waiters and claimed hub-wide via
`takeFor s "" [] byR`. In `preFixState` below — sub8 parked scoped on bg2, bg2's report
unclaimed — the pre-fix guard would admit root's Claim "", and hub-wide `takeFor` would
strip bg2. The as-built per-job F5 guard blocks Claim "" when only bg2 is pending, and
even when an unrelated root job `bg1` is also pending, `takeForRootReporter` claims only
`bg1` and leaves `bg2` untouched for `sub8`. -/

/-- Pre-fix (wrong) guard: blocked only by a parked ROOT waiter. -/
def reporterBlockedPreFixB (s : State) : Bool :=
  s.waiters.any fun w => w.owner == "" && w.parked

def preFixState : State :=
  { jobs := [{ id := "bg2", kind := .Bash, owner := "sub7", status := .Terminal
             , reporter := .None, pendingReport := false, addressed := [] }]
  , waiters := [{ owner := "sub8", scope := ["bg2"], deadline := some 120
                , parked := true, woken := false }]
  , messages := [] }

-- Pre-fix: the reporter is NOT blocked (no root waiter) although sub8's scoped waiter
-- is parked and bg2 is claimable by sub8 — a pre-fix hub-wide takeFor would claim bg2.
#eval s!"pre-fix guard blocked = {reporterBlockedPreFixB preFixState} (false = would allow the steal); scoped parked waiter = {parkedWaiterOfScopedB preFixState "sub8"}; entry claimable by sub8 = {entryClaimableByB preFixState "sub8"}"

-- As-built per-job F5: the reporter IS blocked when the only pending report is claimed by sub8's waiter.
#eval s!"as-built guard blocked = {reporterBlockedB preFixState} (true = steal blocked)"

-- The pre-fix hub-wide takeFor WOULD strip the entry:
#eval s!"pre-fix hub-wide take result: entry still claimable by sub8 = {entryClaimableByB (takeFor preFixState "" [] .Message) "sub8"} (false = stripped)"

-- Unrelated root job + parked subagent waiter: root's reporter claims bg1 and leaves bg2 untouched.
def mixedWaitState : State :=
  { jobs := [{ id := "bg1", kind := .Bash, owner := "", status := .Terminal
             , reporter := .None, pendingReport := false, addressed := [] }
           , { id := "bg2", kind := .Bash, owner := "sub7", status := .Terminal
             , reporter := .None, pendingReport := false, addressed := [] }]
  , waiters := [{ owner := "sub8", scope := ["bg2"], deadline := some 120
                , parked := true, woken := false }]
  , messages := [] }

example : step mixedWaitState (.Claim "" [] .Message) (claimEffect mixedWaitState "" [] .Message) :=
  ⟨by decide, rfl⟩
example : entryClaimableByB (claimEffect mixedWaitState "" [] .Message) "sub8" = true := by decide

-- The pre-fix guard is exactly what F5 replaces: with it, noScopedSteal would be
-- FALSE (the Claim "" step above strips sub8's entry). The as-built guard makes the
-- theorem provable; the demo trace above is the falsifying witness for the pre-fix variant.

/-! ## Sanity traces (guards reduce by `decide`) -/

def jobBash (id owner : String) : Job :=
  { id := id, kind := .Bash, owner := owner, status := .Running
  , reporter := .None, pendingReport := false, addressed := [] }

def jobSub (id owner : String) : Job :=
  { id := id, kind := .Subagent, owner := owner, status := .Running
  , reporter := .None, pendingReport := false, addressed := [] }

/-! ### The sub7/bg2/sub8 incident (post-fix): sub7 owns bg2; sub8 waits on bg2;
bg2 ends; sub8's waiter is woken. (The Go incident regression test additionally has
sub8 CLAIM the report via the same waitForEnd take — see wait_scope_micropi_test.go.) -/

def incS0 : State := spawnJob initialState (jobSub "sub7" "")
def incS1 : State := spawnJob incS0 (jobBash "bg2" "sub7")
def incS2 : State := spawnJob incS1 (jobSub "sub8" "sub7")

example : step initialState (.SpawnJob (jobSub "sub7" "")) incS0 := ⟨by decide, rfl⟩
example : step incS0 (.SpawnJob (jobBash "bg2" "sub7")) incS1 := ⟨by decide, rfl⟩
example : step incS1 (.SpawnJob (jobSub "sub8" "sub7")) incS2 := ⟨by decide, rfl⟩

def incS3 : State := waitBeginEffect incS2 "sub8" ["bg2"] 120
example : step incS2 (.WaitBegin "sub8" ["bg2"] 120) incS3 := ⟨by decide, rfl⟩

def incS4 : State := endJobEffect incS3 "bg2"
example : step incS3 (.EndJob "bg2") incS4 := ⟨by decide, rfl⟩

-- Post-fix outcome: sub8's waiter is woken (P2) and the state is well-defined (P1).
#eval s!"incident: sub8 waiter woken = {(incS4.waiters.find? (fun w => w.owner == "sub8")).map Waiter.woken} parked = {(incS4.waiters.find? (fun w => w.owner == "sub8")).map Waiter.parked}"

example : waitWellDefined incS4 := by
  have hc : incS4.waiters =
      [{ owner := "sub8", scope := ["bg2"], deadline := some 120, parked := false, woken := true }] := by
    decide
  intro w hw
  rw [hc] at hw
  simp at hw
  subst hw
  intro hp
  exact absurd hp (by decide)

example : coveredAfter incS4 "sub8" := by
  refine Or.inl ⟨{ owner := "sub8", scope := ["bg2"], deadline := some 120, parked := false, woken := true }, ?_, rfl, rfl⟩
  decide

-- The P1 gate would have REJECTED an empty-scope wait (never park on an empty event set):
#eval s!"P1 gate, scope [] = {waitBeginGuard incS2 "" [] 120} (false = rejected)"
example : ¬ step incS2 (.WaitBegin "sub8" [] 120) incS2 := fun h => absurd h.1 (by decide)
-- ...and an unknown `on` ID is a tool error, never parked:
example : ¬ step incS2 (.WaitBegin "sub8" ["ghost"] 120) incS2 := fun h => absurd h.1 (by decide)
-- ...and a zero bound is rejected (finite bound):
example : ¬ step incS2 (.WaitBegin "sub8" ["bg2"] 0) incS2 := fun h => absurd h.1 (by decide)

/-! ### Bug A: interactive user input wakes a parked root wait (WakeAgent("") path). -/

def bugA0 : State := spawnJob initialState (jobBash "bg1" "")
def bugA1 : State := waitBeginEffect bugA0 "" ["bg1"] 120
def bugA2 : State := userInputEffect bugA1 ""

example : step initialState (.SpawnJob (jobBash "bg1" "")) bugA0 := ⟨by decide, rfl⟩
example : step bugA0 (.WaitBegin "" ["bg1"] 120) bugA1 := ⟨by decide, rfl⟩
example : step bugA1 (.UserInput "") bugA2 := ⟨by decide, rfl⟩
#eval s!"bugA: root waiter woken = {(bugA2.waiters.head?.map Waiter.woken)} (true = woken by user input)"
example : coveredAfter bugA2 "" := by
  refine Or.inl ⟨{ owner := "", scope := ["bg1"], deadline := some 120, parked := false, woken := true }, ?_, rfl, rfl⟩
  decide

/-! ### Bug B: a hub message addressed to subagent sub8 wakes sub8's parked wait and
records a claimable addressed entry on sub8's job (D6). -/

def bugB0 : State := spawnJob initialState (jobSub "sub8" "")
def bugB1 : State := waitBeginEffect bugB0 "sub8" ["sub8"] 120
def bugB2 : State := agentMessageEffect bugB1 "" "sub8" "please report"

example : step initialState (.SpawnJob (jobSub "sub8" "")) bugB0 := ⟨by decide, rfl⟩
example : step bugB0 (.WaitBegin "sub8" ["sub8"] 120) bugB1 := ⟨by decide, rfl⟩
example : step bugB1 (.AgentMessage "" "sub8" "please report") bugB2 := ⟨by decide, rfl⟩
#eval s!"bugB: sub8 waiter woken = {(bugB2.waiters.head?.map Waiter.woken)}; addressed entry on sub8's job = {(bugB2.jobs.head?.map (fun j => j.addressed.length))} (1 = claimable entry)"
example : coveredAfter bugB2 "sub8" := by
  refine Or.inl ⟨{ owner := "sub8", scope := ["sub8"], deadline := some 120, parked := false, woken := true }, ?_, rfl, rfl⟩
  decide
-- Root never claims addressed messages (audience rule), and the woken waiter no longer
-- blocks the reporter (the record lingers with parked = false — collapse note 1):
#eval s!"bugB: reporter blocked after the wake = {reporterBlockedB bugB2} (false: waiter already woken; root still never claims addressed messages)"

/-! ### F5 block demo: root's reporter cannot claim while a scoped waiter is parked. -/

#eval s!"F5: claim guard with scoped parked waiter = {claimGuard preFixState "" []} (false = blocked)"
def f5Free : State := { preFixState with waiters := [] }
#eval s!"F5: claim guard with no waiters = {claimGuard f5Free "" []} (true = allowed)"
example : ¬ step preFixState (.Claim "" [] .Message) (claimEffect preFixState "" [] .Message) :=
  fun h => absurd h.1 (by decide)
example : step f5Free (.Claim "" [] .Message) (claimEffect f5Free "" [] .Message) := ⟨by decide, rfl⟩

-- After root's (now-allowed) claim, the report is claimed hub-wide — which is exactly
-- why the claim is blocked while any waiter is parked.
#eval s!"root claim with no waiters: bg2 reporter = {(claimEffect f5Free "" [] .Message).jobs.head?.map (fun j => j.reporter)} (Message = claimed)"

end Hub