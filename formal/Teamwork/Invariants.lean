/-
The nine teamwork protocol invariants (Slice 3 / T3), stated over the T2 state and
transition relation of `Teamwork.Model` (`State.lean`, `Transition.lean`).

SCOPING RULES (binding, from board notes N18/N20 and the Transition.lean header):

1. NO orphan-source exhaustiveness claims. `NoOrphans` is NOT stated as a plain state
   predicate that every trace satisfies — the modeled kill-orphan, stop-orphan and race
   traces (`killOrphanS3`, `stopOrphanS3`, `race1S2`, `race3S2` in Transition.lean) are
   Go-faithful counterexamples to any unconditional version, and earlier fixed source
   enumerations ("exactly two paths") were falsified twice. Instead the invariant is the
   transition-agnostic terminalization characterization, relativized per step:
   `orphansIntroducedBetween s s'` says exactly "this step terminalized an agent with a
   non-empty inbox, or appended to one during terminalization" — expressed over STATE
   PAIRS only, with no reference to (and no enumeration of) events. `Proofs.lean` proves
   `noOrphans_preservation`: every guarded step either preserves `NoOrphans` or falls in
   `orphansIntroducedBetween`. T4's explorer should BFS over `orphansIntroducedBetween`
   to catalog which guarded transitions actually fire it in practice; that catalog is
   evidence, never a completeness claim.

2. Merge-unanimity (`mergeGuard`) and victory-coverage (`victoryGuard`) are SPEC
   HARDENINGS beyond Go's code-level guarantees (board N11; `skip_verify`, teamwork.go
   L728; coverage enforced only in the auditor's prompt — the model-side
   `GateUnanimity` and `RequirementsCovered` below describe the MODEL's guards and ledger
   well-formedness, NOT guarantees of the Go implementation; T6's correspondence matrix marks them.

3. Some naive statements are falsified inside the guarded set (even by non-race events).
   Where that happens the invariant is stated in a relativized/guarded form and the
   falsifying construction is named in the doc comment; `Proofs.lean` proves the
   relativized version, fully proved with no admitted holes.
-/
import Teamwork.Model.Transition

namespace Teamwork.Model

/-! ## 1. NoOrphans (transition-agnostic, per-step relativized) -/

/-- An agent `a` was ALREADY orphaned in state `s`: `s` contains an agent with `a`'s id
that is Terminal with a non-empty inbox. Computable (`findAgent` is kernel-reducible) so
T4's BFS can decide it per state pair. -/
def agentAlreadyOrphanedIn (a : Agent) (s : State) : Bool :=
  match findAgent s a.id with
  | none => false
  | some b => b.phase == .Terminal && b.inbox != []

/-- **Transition-agnostic orphan characterization, per step** (the ONLY sanctioned
formulation — no event enumeration, no exhaustiveness claim): `s'` introduces orphaned
messages iff `s'` has an agent that is Terminal with a non-empty inbox which was NOT
already Terminal-with-non-empty-inbox (by id) in `s`. This is the per-step instantiation
of the characterization in the `orphanedMessages` doc in State.lean:
  orphanedMessages ≠ []  ⟺  some transition terminalized an agent with a non-empty inbox
  (or appended a message during terminalization).
It is deliberately stated over state pairs only: which EVENTS fire it (Kill branches,
StopTeamwork, restart kills, SpawnVsTtlRace, DrainBoundaryMessage, …) is left to T4's
bounded exploration and is explicitly NOT claimed to be a closed list. -/
def orphansIntroducedBetween (s s' : State) : Prop :=
  ∃ a ∈ s'.agents, (a.phase == .Terminal && a.inbox != [] && !agentAlreadyOrphanedIn a s) = true

/-- **NoOrphans**: every Terminal agent has an empty inbox. True of `initialState` and of
every state reachable without a step that introduces orphans; NOT true of every reachable
state, because the kill-orphan / stop-orphan / race traces (Transition.lean) are
Go-faithful: Go discards queued channel messages when an instance is killed, so terminal
agents with pending inboxes are real protocol outcomes, filed to the BugLedger rather
than counted as model violations. Preservation (`Proofs.lean`):
  step s e s' → NoOrphans s → NoOrphans s' ∨ orphansIntroducedBetween s s'. -/
def NoOrphans (s : State) : Prop :=
  ∀ a ∈ s.agents, a.phase = .Terminal → a.inbox = []

/-- Computable companion of `NoOrphans`; exercised by the `#eval` sanity checks in
`Proofs.lean` (no iff-linkage theorem is stated for it). -/
def noOrphansB (s : State) : Bool :=
  s.agents.all fun a => a.phase != .Terminal || a.inbox.isEmpty

/-! ## 2. UniqueOrchestrator -/

/-- **UniqueOrchestrator**: the controller slot is a single `Option String` (structural
one-orchestrator-at-a-time, mirroring `Controller.teamwork` being one instance), and the
slot never dangles: when it names an orchestrator, an agent with that id exists
(`manager.go` instances are keyed by id and the model never removes agents).

FALSENA (why the naive readings are not stated):
- "at most one non-Terminal Orchestrator-role agent": falsified INSIDE the guarded set —
  `spawnGuard` has no role or uniqueness-of-role constraint, so
  `Spawn "orch2" .Orchestrator (some "orch")` while `orch` is live is a guarded step.
- "exactly one live orchestrator while active": falsified by race 2b — `restartFailure`
  (race2S4 in Transition.lean) leaves ZERO live orchestrators while `teamworkActive`
  (BugLedger (e)).
T4 note: uniqueness of agent IDS is also not a state invariant — `restartSuccess` /
`restartDeactivated` spawn the replacement without an id-uniqueness check — so this
invariant is deliberately phrased over the slot, not over role counts. Stated in
∀-form (equivalent to the Option-match reading, and convenient for preservation
proofs that case-split on the step event). -/
def UniqueOrchestrator (s : State) : Prop :=
  ∀ id, s.orchestrator.agent = some id → ∃ a ∈ s.agents, a.id = id

/-- Computable companion of `UniqueOrchestrator`; exercised by the `#eval` sanity checks
in `Proofs.lean` (no iff-linkage theorem is stated for it). -/
def uniqueOrchestratorB (s : State) : Bool :=
  match s.orchestrator.agent with
  | none => true
  | some id => s.agents.any fun a => a.id == id

/-! ## 3. NoEarlyIdle -/

/-- **NoEarlyIdle**: no agent can take the idle-TTL exit while holding a pending inbox
message. Stated at the state level exactly as the guard enforces it: the TTL-exit guard
never sees a non-empty inbox (manager.go runLoop L1464-1473: the one-shot drain RE-ARMS
instead of exiting when a message is pending — µPi's orphan-prevention hardening).
This is guard-enforced, hence true of every state (`noEarlyIdle_holds` in Proofs.lean);
the behavioral content — Idle is entered ONLY via an explicit `TurnFinish`, never
spontaneously — is carried by the transition-level provenance theorem
`noEarlyIdle_step`, which case-analyzes every guarded step. FALSENA: the stronger state
predicate "no Idle agent has a pending inbox" is falsified by a guarded trace
(inboxS1 in Transition.lean: SendMessage to a live orchestrator, then TurnFinish), which
is exactly why the guard — not the state — must carry it. -/
def NoEarlyIdle (s : State) : Prop :=
  ∀ id, idleExpiryGuard s id = true → (findAgent s id).map Agent.inbox = some []

/-- Computable companion of `NoEarlyIdle`. -/
def noEarlyIdleB (s : State) : Bool :=
  s.agents.all fun a =>
    a.phase != .Idle || a.inbox.isEmpty || !(idleExpiryGuard s a.id)

/-! ## 4. RequirementsCovered -/

/-- **RequirementsCovered**: the objective coverage set never claims a requirement that
was not recorded (`covered ⊆ requirements`). `Proofs.lean` proves: every guarded step
preserves it EXCEPT a `StartTeamwork` re-seed, which replaces the whole objective with
whatever the environment supplies (teamwork.go startTeamwork seeds the objective from the
user request; the model leaves that input unconstrained). Coverage also never shrinks
except across a re-seed, and the requirement list itself is step-invariant.

SPEC HARDENING — NOT A GO GUARANTEE (board N11): coverage is enforced only in the
auditor's LLM prompt (teamwork_gates.go Phase A); there is no code-level coverage check
in Go. This invariant describes the MODEL's guards, not the implementation's. -/
def RequirementsCovered (s : State) : Prop :=
  ∀ r ∈ s.objective.covered, r ∈ s.objective.requirements

/-- Computable companion of `RequirementsCovered`. -/
def requirementsCoveredB (s : State) : Bool :=
  s.objective.covered.all fun r => s.objective.requirements.contains r

/-! ## 5. GateUnanimity -/

/-- **GateUnanimity**: the gate ledger stays well-formed — a CLEAN verdict is recorded
only for the Auditor role (teamwork_gates.go L246-250, enforced by gateRecordGuard).
This is ledger WELL-FORMEDNESS, not a claim that every milestone iteration passes:
`gateIterationPassed` can be un-passed by a later REJECT on the same (milestone,
iteration), and a merge performed before such a REJECT stays merged (Go never retroactively
unmerges). T4 note (GAP, honestly recorded in Correspondence.md): the T3 directive to have
BFS check whether any guarded trace reaches a state with a recorded PASS for (ms, iter)
followed by a REJECT for the same pair is NOT implemented by the T4 explorer — only the
CLEAN⇒Auditor well-formedness companion is verified. The check is vacuous for the merge
consequence under explorer under-approximation A3 (no worktree-registration event, so
`mergeGuard` never fires), but the ledger-state check itself is implementable and remains
an open follow-up GAP, not a verified property.

SPEC HARDENING — NOT A GO GUARANTEE (board N11): Go's merge tool enforces NO ledger check
in code; the unanimous 3-role rule is prompt-level only (`skip_verify`, teamwork.go L734-762).
The model's `mergeGuard` promotes the rule to a hard guard; this invariant must not be
transcribed as a property of the Go implementation. -/
def GateUnanimity (s : State) : Prop :=
  ∀ g ∈ s.gateLedger, g.verdict = .Clean → g.role = .Auditor

/-- Computable companion of `GateUnanimity`. -/
def gateUnanimityB (s : State) : Bool :=
  s.gateLedger.all fun g => g.verdict != .Clean || g.role == .Auditor

/-! ## 6. DependencySafeDone -/

/-- **DependencySafeDone**: every task marked Done has all of its EXISTING dependencies
Done (the team_task_update guard, teamwork.go ~L655-670; nonexistent dependency ids are
faithfully ignored — Go's inner loop skips them).

FALSENA / relativization: preservation is stated RELATIVIZED in `Proofs.lean` (invariant
OR an explicit witness event). The Go-reachable Done-marking paths are TWO:
- `TaskUpdate` demoting a Done dependency back to Pending/InProgress: non-Done status
  updates are unguarded (teamwork.go ~L655-670), which un-Dones-safe a Done dependent
  (this also discharges the invariant's premise);
- `MergeWorktree` with a task id: `mergeWorktree` marks the task Done through Go's
  `updateTaskStatus`, which applies NO dependency guard (call site teamwork.go ~L840,
  function ~L846-865) — modeled and documented in Transition.lean.
These two are Go-faithful quirks (BugLedger material). The third witness disjunct,
`TaskCreate` of an already-Done task with unsatisfied dependencies
(`taskCreateGuard` checks only active ∧ fresh id), is a MODEL-ONLY allowance: Go's
`team_task_create` hardcodes Status "pending" (teamwork.go L553, hardcoded at L601), so that tool never
creates an already-Done task; only the /teamwork seed path (L144-155) can carry Done,
and seeded tasks are dep-free (PlanStepSnapshot has no DependsOn —
desktop_facade.go:200-204). The disjunct is kept for event-space completeness (a
permissive superset with no Go guarantee); it is NOT a Go quirk or BugLedger item. -/
def DependencySafeDone (s : State) : Prop :=
  ∀ t ∈ s.tasks, t.status = .Done → depsSatisfied s.tasks t = true

/-- Computable companion of `DependencySafeDone`. -/
def dependencySafeDoneB (s : State) : Bool :=
  s.tasks.all fun t => t.status != .Done || depsSatisfied s.tasks t

/-! ## 7. SentinelIsReadOnly -/

/-- The mutating tool set of the sentinel guard (the six blocked names, teamwork.go
L92-105; bash_chain joins Go's set in 0.4.16, covered by .MutatingBash) as a list. -/
def mutatingActions : List Action :=
  [.Edit, .Write, .PowerShell, .WriteStdin, .BashTty, .MutatingBash]

/-- **SentinelIsReadOnly**: while a teamwork session is active, every Sentinel-role agent
has every mutating tool call BLOCKED — i.e. `sentinelBlocked` (the mirror of Go's
checkTeamworkSentinelToolCall, teamwork.go L87-108, including its isTeamworkActive()
precondition L81-85) evaluates true for every such (agent, tool) pair. This is a pure
state-level property of the guard's inputs; the REACHABILITY content — a blocked call
admits no transition at all — is `sentinel_blocked_no_step` in Proofs.lean, and
preservation follows because no guarded step deactivates the session's role/agent data
without also deactivating the session (which vacuates the property). -/
def SentinelIsReadOnly (s : State) : Prop :=
  s.orchestrator.teamworkActive = false ∨
    ∀ id tool, isMutatingAction tool = true →
      (∃ a ∈ s.agents, a.id = id ∧ a.role = .Sentinel) →
        sentinelBlocked s (.ToolCall id tool) = true

/-- Computable companion of `SentinelIsReadOnly`. -/
def sentinelIsReadOnlyB (s : State) : Bool :=
  !s.orchestrator.teamworkActive ||
    s.agents.all fun a =>
      a.role != .Sentinel ||
        mutatingActions.all fun t =>
          isMutatingAction t = false || sentinelBlocked s (.ToolCall a.id t) = true

/-! ## 8. WatchdogRestartsBounded -/

/-- **WatchdogRestartsBounded**: the restart budget never exceeds the Go cap
(`maxTeamworkRestarts = 3`, teamwork.go L25): restartCount ≤ 3 is preserved by every
guarded step (`restartSuccess` may only fire under `restartUnderCap`, so the increment
lands at ≤ 3; every other step leaves the counter alone or resets it).

SCOPE NOTE (BugLedger (e)): the cap counts only SUCCESSFUL Invokes in Go (Restarts++ at
teamwork.go L459), so a repeated-Invoke-FAILURE loop keeps restartCount = 0 and the cap
never engages — this invariant bounds the COUNTER, which is exactly Go's (buggy) `Restarts`
field; the unbounded-attempt bug is a protocol finding, not an invariant violation. Also
per N15: `restartDeactivated` does not bump the counter (Go updates neither slot nor
Restarts on the !stillActive path) — T4 must not count restarts across a
deactivate/reactivate cycle from that effect. -/
def WatchdogRestartsBounded (s : State) : Prop :=
  s.watchdog.restartCount ≤ maxTeamworkRestarts

/-! ## 9. ModeExclusivity -/

/-- **ModeExclusivity**: the teamwork and swarm modes are never active simultaneously
(Go: `deactivateOtherModes`, teamwork.go startTeamwork L137). In this teamwork-only slice
no transition ever sets `swarmActive := true` (the flag is kept for T5's swarm slice,
see the OrchestratorSlot doc in State.lean), so the invariant holds trivially today; it
is stated and proven now so T5 inherits the preservation theorem when swarm transitions
arrive. `Proofs.lean`: `modeExclusivity_preservation` plus the strengthening
`swarmActive` is bit-stable across every guarded step except a `StartTeamwork`
re-activation, which forces it false. -/
def ModeExclusivity (s : State) : Prop :=
  !(s.orchestrator.teamworkActive = true && s.orchestrator.swarmActive = true)

/-- Computable companion of `ModeExclusivity`. -/
def modeExclusivityB (s : State) : Bool :=
  !(s.orchestrator.teamworkActive && s.orchestrator.swarmActive)

end Teamwork.Model