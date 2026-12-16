/-
State model of the µPi /teamwork protocol (Slice 2 / T2).

Ground truth (read in full before modeling):
- coding/workflows/teamwork.go        (startTeamwork, watchdogTick, task board tools, sentinel tool guard)
- coding/workflows/teamwork_gates.go  (TeamworkGateLedger.EvaluateMilestoneGate, victory audit)
- coding/subagents/manager.go         (runLoop idle-TTL exit, HasActiveDescendants, Kill/killTree, inbox)

Design constraints:
- Lean 4 core only, NO mathlib, no axioms, no admitted proofs.
- Finite encodings: String ids, List-based assoc maps. Everything below is computable
  (structural recursion only, no `partial`) so later slices can BFS over reachable states
  and prove invariants by `decide`/induction.
-/
namespace Teamwork.Model

/-! ## Roles, phases, messages -/

/-- Agent roles. Go ground truth: sentinelPrompt (teamwork.go L17-23) names Sentinel,
Orchestrator, Workers (research/architect/implementer/challenger/verifier/auditor), plus
explorers. The model keeps the protocol-relevant roles. -/
inductive Role where
  | Sentinel
  | Orchestrator
  | Worker
  | Researcher
  | Architect
  | Implementer
  | Challenger
  | Verifier
  | Auditor
  | Explorer
  deriving DecidableEq, Repr

/-- Agent lifecycle phase. `Running`/`Idle` mirror jobs.StatusRunning/StatusIdle;
`Terminal` collapses StatusDone/StatusKilled/StatusFailed (jobs.Job.Status.IsTerminal()). -/
inductive Phase where
  | Running
  | Idle
  | Terminal
  deriving DecidableEq, Repr

/-- A hub mailbox message (jobs.HubMessage, manager.go hubMessageText). Field names avoid
the reserved Lean keyword `from`: Go's `msg.From`/`msg.To` map to `sender`/`recipient`. -/
structure Message where
  sender : String
  recipient : String
  body : String
  deriving DecidableEq, Repr

/-- One subagent instance (subagents.subagentInstance). `inbox` is the modeled actor inbox;
`worktree` is the branch checked out for an isolated worker (inst.worktreeBranch). -/
structure Agent where
  id : String
  role : Role
  phase : Phase
  parent : Option String
  inbox : List Message
  worktree : Option String
  deriving DecidableEq, Repr

/-! ## Orchestrator slot and mode flags -/

/-- The Controller's teamwork slot (Controller.teamwork / activeMode / isTeamworkActive,
teamwork.go L79-83). `teamworkActive` mirrors `snap.Active && activeMode == "teamwork"`.
`swarmActive` mirrors `activeMode == "swarm"` (mutually exclusive via deactivateOtherModes,
teamwork.go startTeamwork L131). NOTE: `swarmActive` is kept even though no transition in
this teamwork-only model sets it true: the T5 swarm slice needs the flag, and deleting it
here would force a State change in T5. It is inert in every teamwork trace. -/
structure OrchestratorSlot where
  agent : Option String
  teamworkActive : Bool
  swarmActive : Bool
  deriving DecidableEq, Repr

/-! ## Task board -/

/-- Task board statuses (team_task_update status enum, teamwork.go L621). -/
inductive TaskStatus where
  | Pending
  | InProgress
  | Review
  | Done
  | Blocked
  deriving DecidableEq, Repr

/-- One task on the shared board (coding.TeamTaskSnapshot; Title/Role/Notes elided as
protocol-irrelevant for state invariants). -/
structure Task where
  id : String
  status : TaskStatus
  dependsOn : List String
  assignee : Option String
  deriving DecidableEq, Repr

/-! ## Gate ledger -/

/-- Independent verifier roles for the adversarial gate (teamwork_gates.go L23-43). -/
inductive GateRole where
  | Reviewer
  | Challenger
  | Auditor
  deriving DecidableEq, Repr

/-- Recorded verdicts (TeamworkGateVerdict.Verdict; teamwork_gates.go L23-33). -/
inductive Verdict where
  | Approve
  | Clean
  | Reject
  | Fail
  deriving DecidableEq, Repr

/-- One ledger entry (TeamworkGateVerdict). -/
structure GateEntry where
  milestone : String
  iteration : Nat
  role : GateRole
  verdict : Verdict
  deriving DecidableEq, Repr

/-! ## Objective, watchdog, worktrees -/

/-- Immutable objective: the requirement-id list (ORIGINAL_REQUEST.md, immutable per
teamwork_gates.go writeOriginalRequestLocked) plus the coverage set. `covered` is
accumulated by the explicit `RequirementCovered` event in Transition.lean, so
`objectiveCovered` changes over a session instead of being constant. Spec note: Go
enforces coverage only in the auditor's LLM prompt (teamwork_gates.go Phase A), never in
code — see the `victoryGuard` doc comment in Transition.lean. -/
structure Objective where
  requirements : List String
  covered : List String
  deriving DecidableEq, Repr

/-- Watchdog restart budget (snap.Restarts, teamwork.go watchdogTick). Go has a single
compile-time cap `maxTeamworkRestarts = 3` (teamwork.go L25) and NO per-state cap field;
the model unifies the two by dropping the redundant `maxRestarts` field and reading the
constant `maxTeamworkRestarts` directly wherever a cap is needed. -/
structure Watchdog where
  restartCount : Nat
  deriving DecidableEq, Repr

/-- An isolated git worktree owned by a worker (subagentInstance.worktreeBranch;
PreserveWorktree/ClearWorktree, manager.go L1071-1112). -/
structure WorktreeRec where
  branch : String
  subagentId : String
  merged : Bool
  deriving DecidableEq, Repr

/-! ## Full state -/

/-- Full /teamwork protocol state. -/
structure State where
  agents : List Agent
  orchestrator : OrchestratorSlot
  tasks : List Task
  gateLedger : List GateEntry
  objective : Objective
  watchdog : Watchdog
  worktrees : List WorktreeRec
  victoryConfirmed : Bool
  deriving DecidableEq, Repr

/-- teamwork.go L25: `const maxTeamworkRestarts = 3`. -/
def maxTeamworkRestarts : Nat := 3

def defaultWatchdog : Watchdog := { restartCount := 0 }

/-- The Sentinel is the root user-liaison session (Tier 1, sentinelPrompt). It is modeled as
an agent with id `sentinel` so the role-based tool guard can resolve event actors. -/
def sentinelAgent : Agent :=
  { id := "sentinel", role := .Sentinel, phase := .Running, parent := none, inbox := [], worktree := none }

/-- Initial state: no teamwork session, sentinel present, empty board. -/
def initialState : State :=
  { agents := [sentinelAgent]
  , orchestrator := { agent := none, teamworkActive := false, swarmActive := false }
  , tasks := []
  , gateLedger := []
  , objective := { requirements := [], covered := [] }
  , watchdog := defaultWatchdog
  , worktrees := []
  , victoryConfirmed := false }

/-! ## Lookup and descendant helpers (structural, kernel-reducible) -/

def findAgent (s : State) (id : String) : Option Agent := s.agents.find? (fun a => a.id == id)

def findTask (s : State) (id : String) : Option Task := s.tasks.find? (fun t => t.id == id)

def findWorktree (s : State) (subagentId : String) : Option WorktreeRec :=
  s.worktrees.find? (fun w => w.subagentId == subagentId)

def phaseOf (s : State) (id : String) : Option Phase := (findAgent s id).map Agent.phase

def isTerminal (s : State) (id : String) : Bool :=
  match phaseOf s id with
  | some .Terminal => true
  | _ => false

/-- Direct children of `cur` (inst.parentID links, manager.go collectDescendants L1019). -/
def directChildren (agents : List Agent) (cur : String) : List Agent :=
  agents.filter (fun a => a.parent == some cur && a.id != cur)

/-- BFS descendant ids. `fuel` bounds the queue: every agent is enqueued at most once
(visited set), so `agents.length + 1` peels suffice for any finite agent list. Structural
recursion on fuel keeps this kernel-reducible (no `partial`), unlike Go's unbounded walk.
FUEL-EXHAUSTION NOTE: on the `0` branch this returns `[]` silently, but exhaustion is
unreachable on any finite agent list: the initial queue holds 1 entry (the root) and each
peel enqueues only ids not yet visited, so at most `agents.length` further entries are
enqueued — exactly `fuel = agents.length + 1` peels. The `[]` return is purely a
termination guard, never a truncation of real results; T4 may rely on `descendants` being
complete. -/
def descendantsAux (fuel : Nat) (queue visited : List String) (agents : List Agent) : List String :=
  match fuel with
  | 0 => []
  | fuel' + 1 =>
    match queue with
    | [] => []
    | cur :: rest =>
      let kids := directChildren agents cur
      let ids := kids.map Agent.id
      let fresh := ids.filter (fun id => !visited.contains id)
      fresh ++ descendantsAux fuel' (rest ++ fresh) (visited ++ fresh) agents

/-- All descendant agent ids of `root` (manager.go collectDescendants). -/
def descendants (agents : List Agent) (root : String) : List String :=
  descendantsAux (agents.length + 1) [root] [root] agents

/-- µPi hardening predicate (manager.go HasActiveDescendants L314-343): any descendant not
yet Terminal. Modeled as "phase ≠ Terminal" since Terminal collapses all closed statuses. -/
def hasNonTerminalDescendants (s : State) (id : String) : Bool :=
  (descendants s.agents id).any (fun cid => !isTerminal s cid)

/-- Go manager.go HasRunningDescendants (L286-312): any descendant in StatusRunning.
The teamwork watchdog uses this (NOT HasActiveDescendants) as a progress signal:
`orchAlive && (hasBlockedTasks || HasRunningDescendants)` suppresses nudge/restart
(teamwork.go watchdogTick). Used by `orchStalled` in Transition.lean. -/
def hasRunningDescendants (s : State) (id : String) : Bool :=
  (descendants s.agents id).any (fun cid =>
    match phaseOf s cid with
    | some .Running => true
    | _ => false)

/-- Any task in Blocked status (Go `hasBlockedTasks`, teamwork.go watchdogTick; also a
watchdog progress-suppression signal). -/
def hasBlockedTasks (s : State) : Bool := s.tasks.any (fun t => t.status == .Blocked)

def orchestratorAlive (s : State) : Bool :=
  match s.orchestrator.agent with
  | none => false
  | some id => !isTerminal s id

/-! ## Board / gate / objective predicates (mirror Go evaluation logic) -/

/-- Go guard (teamwork.go team_task_update, ~L649-664): marking a task done is rejected while
any *existing* dependency task is not done. Note the faithful quirk: dependencies that name
a nonexistent task id are ignored by Go's inner loop, so the model ignores them too. -/
def depsSatisfied (tasks : List Task) (t : Task) : Bool :=
  t.dependsOn.all fun dep =>
    !tasks.any (fun other => other.id == dep && other.status != .Done)

def allTasksDone (s : State) : Bool := s.tasks.all (fun t => t.status == .Done)

def hasOpenTasks (s : State) : Bool := !allTasksDone s

/-- Mirrors TeamworkGateLedger.EvaluateMilestoneGate (teamwork_gates.go L56-111): unanimous
3-role gate for (milestone, iteration) = reviewer APPROVE + challenger APPROVE + auditor
CLEAN-or-APPROVE, with zero REJECT/FAIL among that milestone's entries. -/
def gateIterationPassed (ledger : List GateEntry) (ms : String) (iter : Nat) : Bool :=
  let entries := ledger.filter (fun g => g.milestone == ms && g.iteration == iter)
  let noBlocking := !entries.any (fun g => g.verdict == .Reject || g.verdict == .Fail)
  let hasReviewer := entries.any (fun g => g.role == .Reviewer && g.verdict == .Approve)
  let hasChallenger := entries.any (fun g => g.role == .Challenger && g.verdict == .Approve)
  let hasAuditor := entries.any (fun g => g.role == .Auditor && (g.verdict == .Clean || g.verdict == .Approve))
  noBlocking && hasReviewer && hasChallenger && hasAuditor

/-- Iterations recorded for a milestone. Plain function (not a `List.` namespace def, which
would resolve to `Teamwork.Model.List` inside this namespace). -/
def gateIterations (ledger : List GateEntry) (ms : String) : List Nat :=
  (ledger.filter (fun g => g.milestone == ms)).map GateEntry.iteration

/-- Any recorded iteration of `ms` passed unanimously (merge precondition at protocol level). -/
def anyGatePassed (ledger : List GateEntry) (ms : String) : Bool :=
  (gateIterations ledger ms).any (fun iter => gateIterationPassed ledger ms iter)

/-- Victory Audit precondition (task spec): every requirement id is covered. -/
def objectiveCovered (o : Objective) : Bool :=
  o.requirements.all (fun r => o.covered.contains r)

/-- Orphaned messages: inbox entries of Terminal agents. Go ground truth: once runLoop
returns, the instance is deleted from mgr.instances (manager.go L1354) and its inbox is
never drained again.

TRANSITION-AGNOSTIC INVARIANT: `orphanedMessages` is nonzero exactly when some transition
terminalized an agent whose inbox was non-empty (or appended a message during
terminalization — `DrainBoundaryMessage`). This model does NOT claim an exhaustive
enumeration of orphan sources: earlier fixed lists ("exactly two paths") were falsified
by further guarded transitions (StopTeamwork's killSubtree; SpawnVsTtlRace against a
pending-inbox parent; a `.Nudge`-filled orchestrator inbox killed by a restart branch).
The complete mechanical sweep of every effect that moves an agent to Terminal:
- `IdleTtlExpiry` (setPhase .Terminal): NO — `idleExpiryGuard` requires an empty inbox.
- `Kill`, killSubtree branch: YES — `killGuard` has no inbox condition; the subtree's
  inboxes are left in place.
- `Kill`, killAgent branch: YES — same (named agent only).
- `StopTeamwork` (killSubtree of the orchestrator tree): YES — guard is teamworkActive
  alone; see the stop-orphan #eval trace in Transition.lean.
- `WatchdogTick .Restart` branches (restartSuccess / restartFailure /
  restartDeactivated, each killAgent-ing the old orchestrator): YES — `orchStalled` does
  not check the inbox, and `WatchdogTick .Nudge` can fill the orchestrator inbox first.
- `SpawnVsTtlRace` (the parent): YES — `spawnVsTtlGuard` is phase-Idle only, no inbox
  condition (SendMessage to an Idle agent is allowed).
- `DrainBoundaryMessage` (agent terminalized + message appended): YES by construction
  (race 3).
Every other effect leaves agent phases alone (or only spawns with an empty inbox /
consumes inboxes of non-Terminal agents). The YES list above is the set of KNOWN sources
— examples found so far, not an exhaustive taxonomy. T3 must state NoOrphans over the
guarded transition set using the terminalization characterization, WITHOUT any
exhaustiveness claim. Go-faithfulness: killing an instance discards its queued channel
messages, so kill-derived orphan traces are legitimate and filed to the BugLedger (the
kill-orphan and stop-orphan #eval traces in Transition.lean), not counted as invariant
violations. -/
def orphanedMessages (s : State) : List Message :=
  (s.agents.filter (fun a => a.phase == .Terminal)).foldl (fun acc a => acc ++ a.inbox) []

end Teamwork.Model