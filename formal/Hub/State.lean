/-
State model of the µPi background-job hub and its scoped waits
('Hardened wait' slice S4 / T4).

Ground truth (read in full before modeling; semantics AS BUILT on main at
commit 34d2649a1 — S1+S2+S3 merged):
- internal/codingagent/tools/wait.go      (WaitTool.Execute, computeWaitScope, waitJobLive,
                                           waitScopeHasEvents, waitAudienceRunning/Pending)
- internal/codingagent/jobs/jobs.go       (Manager.claimUnreportedLocked, claimableLocked,
                                           takeAddressedLocked, waitersForJobLocked,
                                           waitForEnd, WakeAgent, takeUnreportedIfNoWaiters,
                                           JobReporter.report)
- internal/codingagent/jobs/hub.go        (SendMessage audience wake + PendingAddressed,
                                           notifyParent, RootAgentID)

Design constraints (plan 'Formal proof (formal/ closed loop)'):
- Lean 4 core only, NO mathlib, no axioms, no admitted proofs (ZERO `sorry`).
- Finite encodings: String ids, List-based state. Everything is computable
  (structural recursion only) so the bounded explorer can BFS over reachable
  states and the preservation theorems can be proved by guard/effect reasoning.

MODEL-SCOPE NOTES (deliberate abstractions, each documented where it bites):
1. Identity. A hub "agent" IS a job row: a subagent is a hub job with
   EffectiveKind() == KindSubagent (jobs.Job.EffectiveKind, hub.Subagents). There is
   no separate agent registry in Go, so the model has none. The two identity
   tokens are kept apart exactly as Go does (board N4/N6):
   - ownership token: Job.ParentID; the ROOT session owns with "" (WaitTool.AgentID
     "" = root); a subagent owns with its instance ID (= its hub job ID);
   - hub ADDRESS: "root" (jobs.RootAgentID) is the mailbox address of the root
     session; ownership root is "" — never conflate the two.
2. Watches. D3 has NO persistent watch registry: `on` targets are per-call and are
   bound into the waiter's scope at WaitBegin registration (jobs.waitForEnd copies
   the caller's scope at registration — F3, board N12). The model therefore has no
   separate Watch event/state: watching is the scope set of a registered waiter.
3. Deadline. Go deadlines are wall-clock instants (time.Time). The model encodes a
   wait bound as a positive Nat tick count (Option Nat: `none` = unbounded, which no
   guarded transition produces), so "finite deadline" is a decidable proposition.
4. Reporter tag. jobs.ReportedBy ("wait"/"bash"/"message") is display-only; the
   model keeps the four values but the theorems only distinguish unclaimed vs
   claimed. The CLAIMING AUDIENCE (who may claim) is the modeled part.
5. PendingAddressed is uncapped in Go (F4, board N8/N13: pruneLocked never prunes
   ended jobs with unclaimed addressed messages); the model likewise imposes no cap.
6. Settle windows, concurrent waiters racing the same report, and context
   cancellation are collapsed: the model resolves concurrency deterministically
   (job order / waiter order) — a faithful abstraction for the audience/claim
   invariants, never a widening of what Go permits (see Hub/Explore.lean
   successors_sound: explored edges are genuine step edges).
-/
namespace Hub

/-! ## Enumerations (jobs.go) -/

/-- Job lifecycle. `Terminal` collapses jobs.StatusDone/Failed/Killed/TimedOut
(JobStatus.IsTerminal); `Running`/`Idle` are the non-terminal states that matter for
waits (StatusWaitingInput/StatusWaitingMessage behave as non-terminal). -/
inductive JobStatus where
  | Running
  | Idle
  | Terminal
  deriving DecidableEq, Repr

/-- Job kind (jobs.JobKind). -/
inductive JobKind where
  | Bash
  | Subagent
  deriving DecidableEq, Repr

/-- How an ended job's report was claimed (jobs.ReportedBy). `None` is the Go
unreported sentinel "" (the only value the claim invariants care about). -/
inductive Reporter where
  | None
  | Wait
  | Bash
  | Message
  deriving DecidableEq, Repr

instance : ToString Reporter where
  toString
    | .None => "None"
    | .Wait => "Wait"
    | .Bash => "Bash"
    | .Message => "Message"

/-! ## Records -/

/-- A hub mailbox message (jobs.HubMessage). `sender`/`recipient` are hub ADDRESSES:
the root session is addressed as "root" (jobs.RootAgentID), a subagent as its job ID.
Go's SendMessage normalizes an empty sender to RootAgentID before routing; the model
applies the same normalization in the AgentMessage effect (see Transition.lean). -/
structure HubMessage where
  id : String
  sender : String
  recipient : String
  body : String
  deriving DecidableEq, Repr

/-- A background job (jobs.Job, protocol-relevant fields only). `owner` is the
ownership token Job.ParentID: "" = root session, otherwise the spawning agent's hub
job ID (D1/D2). `pendingReport` mirrors PendingReport != "" (a subagent turn report
or a message-to-root report recorded by notifyParent / SendMessage). `addressed`
mirrors PendingAddressed: hub messages addressed to THIS agent's job that no scoped
take has claimed yet (D6/Bug B). -/
structure Job where
  id : String
  kind : JobKind
  owner : String
  status : JobStatus
  reporter : Reporter
  pendingReport : Bool
  addressed : List HubMessage
  deriving DecidableEq, Repr

/-- A registered wait (jobs.waiterEntry). `owner` is the hub agent ID of the session
the wait belongs to ("" = root). `scope` is the per-call event set computed by
computeWaitScope and COPIED at registration (jobs.waitForEnd, F3) — no caller
mutation can affect a parked waiter's wakes. `deadline` is `some dur` with dur > 0
for every guarded WaitBegin (P1 finite bound). `parked` is true while the waiter is
blocked in the wait; wake/timeout transitions flip it false and record `woken` as
evidence (Go unregisters the waiter when the wait returns; the model keeps the
record so wake evidence stays observable — a documented conservative abstraction:
it only ever makes the F5 reporter block at least as broad as Go's). -/
structure Waiter where
  owner : String
  scope : List String
  deadline : Option Nat
  parked : Bool
  woken : Bool
  deriving DecidableEq, Repr

/-! ## Full state -/

/-- Full hub state: jobs, registered waiters, and the mailbox log
(jobs.Manager.jobs / waiters / messages). -/
structure State where
  jobs : List Job
  waiters : List Waiter
  messages : List HubMessage
  deriving DecidableEq, Repr

/-- Initial state: empty hub. -/
def initialState : State := { jobs := [], waiters := [], messages := [] }

/-! ## Lookup and liveness helpers (jobs.go) -/

def findJob (s : State) (id : String) : Option Job :=
  s.jobs.find? (fun j => j.id == id)

def isTerminal (st : JobStatus) : Bool := st == .Terminal

/-- jobs.waitJobLive (wait.go): a job still represents an event a scoped wait can act
on — a pending report, a non-terminal job, or an ended job whose report is unclaimed
(ReportedBy == ""). -/
def jobLiveB (j : Job) : Bool :=
  j.pendingReport || !isTerminal j.status || j.reporter == .None

/-- The report gate of claimUnreportedLocked's `reportPending`:
`(Status.IsTerminal() && ReportedBy == "") || PendingReport != ""`. -/
def reportPendingB (j : Job) : Bool :=
  (isTerminal j.status && j.reporter == .None) || j.pendingReport

/-- P1 gate (wait.go waitScopeHasEvents): the computed scope holds any event a wait
can act on — a live scoped job, or (for a non-root owner) a hub message addressed to
it. Root never claims addressed messages, so they do not make root's scope live. -/
def scopeHasEventsB (s : State) (owner : String) (scope : List String) : Bool :=
  s.jobs.any fun j => scope.contains j.id && jobLiveB j
  || (!(owner == "") && s.jobs.any fun j => j.addressed.any fun m => m.recipient == owner)

/-- jobs.claimableLocked (D5 audience rule): root ("") claims any report (legacy
fallback sink); other agents claim only jobs they own (ParentID == owner) or watch
(scope). A job with ParentID "" belongs to root, so a subagent never claims it as
its own. -/
def claimableB (j : Job) (owner : String) (scope : List String) : Bool :=
  owner == "" || j.owner == owner || scope.contains j.id

/-- jobs.waitersForJobLocked (D4 audience wake): waiters whose audience includes job
j — hub-wide legacy waiters (empty scope), waiters watching j, and waiters whose
session owns j. -/
def wakeAudienceB (w : Waiter) (j : Job) : Bool :=
  w.scope.isEmpty || w.scope.contains j.id || j.owner == w.owner

/-- Any waiter of owner `a` whose scope watches job `jid` (the `on`-target path of
computeWaitScope: watching a job/subagent covers it and its descendants). -/
def watchedByB (s : State) (a : String) (jid : String) : Bool :=
  s.waiters.any fun w => w.owner == a && w.scope.contains jid

/-- `a` has a parked waiter with a NON-EMPTY scope (a scoped parked waiter). -/
def parkedWaiterOfScopedB (s : State) (a : String) : Bool :=
  s.waiters.any fun w => w.owner == a && w.parked && !w.scope.isEmpty

/-- `a` has any parked waiter. -/
def parkedWaiterOfB (s : State) (a : String) : Bool :=
  s.waiters.any fun w => w.owner == a && w.parked

/-- Per-job F5 (`waiterClaimsLocked` in jobs.go): some parked waiter's audience includes `j`. -/
def waiterClaimsJobB (s : State) (j : Job) : Bool :=
  s.waiters.any fun w => w.parked && claimableB j w.owner w.scope

/-- Per-job F5 (`takeUnreportedIfNoWaiters` in jobs.go): root's JobReporter may claim `j`
only when `j` has a pending report AND no parked waiter's audience includes `j`. -/
def reporterCanClaimJobB (s : State) (j : Job) : Bool :=
  reportPendingB j && !waiterClaimsJobB s j

/-- Per-job F5: root's JobReporter is blocked when no job in `s` is claimable by it
(either nothing is pending, or every pending report is held back for a parked waiter
whose audience includes it). -/
def reporterBlockedB (s : State) : Bool :=
  !(s.jobs.any fun j => reporterCanClaimJobB s j)

/-- An entry claimable by agent `a` exists: a report of a job `a` owns or watches, or
(a != "") a hub message addressed to `a`. Root ("") never claims addressed messages,
so the addressed disjunct is gated on a != "". -/
def entryClaimableByB (s : State) (a : String) : Bool :=
  s.jobs.any fun j =>
    (reportPendingB j && (a == "" || j.owner == a || watchedByB s a j.id))
    || (!(a == "") && j.addressed.any fun m => m.recipient == a)

/-! ## Invariant predicates (P1/P2/P3 of the plan) -/

/-- **HU-WAIT-WELL-DEFINED** (P1), state form: every parked waiter waits on a
NON-EMPTY event set with a FINITE bound. WaitBegin is the only transition that
registers waiters, and its guard binds (events, bound) at registration — see
`Hub.waitBeginBinds` in Transition.lean; preservation over `step` is
`Hub.waitWellDefined_preservation`. -/
def waitWellDefined (s : State) : Prop :=
  ∀ w ∈ s.waiters, w.parked = true → w.scope ≠ [] ∧ w.deadline ≠ none

/-- Computable companion of `waitWellDefined` (explorer + fixtures). -/
def waitWellDefinedB (s : State) : Bool :=
  s.waiters.all fun w => !w.parked || (!w.scope.isEmpty && w.deadline.isSome)

/-- **HU-INTERRUPT-COVERAGE** (P2), post-state form: after an interrupt event
targeting agent `a`, `a` is COVERED — some waiter of `a` received a wake signal, or
an entry claimable by `a` exists (report of a job `a` owns/watches, or an addressed
message to `a`). The coverage obligation is discharged per event class by
`Hub.interruptCoverage_preservation`. -/
def coveredAfter (s : State) (a : String) : Prop :=
  (∃ w ∈ s.waiters, w.owner = a ∧ w.woken = true)
  ∨ (∃ j ∈ s.jobs, reportPendingB j = true ∧ (j.owner = a ∨ watchedByB s a j.id = true))
  ∨ (!(a == "") ∧ ∃ j ∈ s.jobs, ∃ m ∈ j.addressed, m.recipient = a)

/-- Computable companion of `coveredAfter`. -/
def coveredAfterB (s : State) (a : String) : Bool :=
  s.waiters.any fun w => w.owner == a && w.woken
  || s.jobs.any fun j => reportPendingB j && (j.owner == a || watchedByB s a j.id)
  || (!(a == "") && s.jobs.any fun j => j.addressed.any fun m => m.recipient == a)

/-- **HU-NO-SCOPED-STEAL** (P3, per-job F5), state form: no job claimable by a parked
waiter is claimable by root's JobReporter. The step-level theorem is
`Hub.noScopedSteal_preservation`: root's reporter claim (`Claim ""`) leaves every job
in a parked waiter's audience untouched, while still allowing unrelated root reports
to be claimed without waiting for an unrelated subagent waiter. -/
def noScopedStealWitnessFree (s : State) : Prop :=
  ∀ j ∈ s.jobs, waiterClaimsJobB s j = true → reporterCanClaimJobB s j = false

/-- Computable companion of `noScopedStealWitnessFree`. -/
def noScopedStealWitnessFreeB (s : State) (_owners : List String) : Bool :=
  s.jobs.all fun j => !waiterClaimsJobB s j || !reporterCanClaimJobB s j

end Hub