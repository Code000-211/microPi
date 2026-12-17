# Behavioral fixture schema (slice S8 — PINNED)

Fixtures are c-sexp files pinning one behavioral claim each: given an
`initial` data form and an `event` (a guard probe or a protocol event), the
`expected` outcome. They are the input domain for the S10 Lean oracle exe
(`formal/SpecOracle.lean`, planned) and the S11 Go differential harness
(planned); the guard→Go mapping is in `formal/ORACLE_DESIGN.md`.

The underlying atom grammar and canonical writer layout are the pinned
c-sexp format (plan.md, "c-sexp format"; board notes N1/N4/N8). Files are
committed in **canonical form** (one term per line, 2-space indent), so any
reformat shows up as a diff.

## Top-level shape

```
(claim <id>
  (initial <sort-form>)
  (event   <probe-form | event-form>)
  (expected <outcome-form>))
```

- `<id>`: a symbol, hyphen-lowercase (e.g. `gate-unanimous-pass`), unique
  across all files in this directory. Outcome files (S10) are named
  `<id>.csexp` under `outcomes/`.
- Exactly four elements after `claim`: the `initial`, `event`, `expected`
  sub-forms, each a list headed by its keyword-name symbol.
- Optional `;` line comments may appear in hand-edited files; the writer
  omits them, so committed files never contain any.

## Initial sorts

`initial` is `(SortName body)`. The sort name selects the Lean domain the
fixture decodes into (S10's decoder). Sorts mirror the **actual** model
constructors in `formal/Teamwork/Model/State.lean` and
`formal/Autoresearch/Model.lean` — field labels are Lean field names as
keywords (`:restartCount`), and enumeration values are bare symbols in the
**exact Lean constructor casing**: usually capitalized (`Pending`, `Approve`,
`Lower`), except `Autoresearch.LogStatus`, whose constructors are lower-case
in Lean, so the fixture symbols are `keep | discard | crash | checksFailed`.

| Sort | Lean domain | Body |
|---|---|---|
| `(Ledger ...)` | `List GateEntry` | zero or more `(GateEntry ...)` |
| `(Tasks ...)` | `List Task` | zero or more `(Task ...)` |
| `(Watchdog ...)` | `Watchdog` | one `(Watchdog :restartCount <int>)` |
| `(State ...)` | `State` | full state encoding, below |
| `(HubState ...)` | `Hub.State` | full hub state encoding, below |
| `(AutoresearchState ...)` | `Autoresearch.State` | nested `(State ...)` plus the autoresearch fields, below |

There is deliberately **no `:maxRestarts` field anywhere**: `State.lean`
dropped it and reads the constant `maxTeamworkRestarts := 3` directly. A
fixture cannot set the cap; only `:restartCount` varies.

Record encodings (keyword fields, all fields required, in declaration order):

- `GateEntry` = `(GateEntry :milestone <string> :iteration <int> :role <sym> :verdict <sym>)`
  with `role` ∈ `Reviewer | Challenger | Auditor`,
  `verdict` ∈ `Approve | Clean | Reject | Fail` (never `PASS` — see
  ORACLE_DESIGN.md §3.1 domain restrictions; `iteration` ≥ 1).
- `Task` = `(Task :id <string> :status <sym> :assignee <opt-str>)` plus
  `:dependsOn (<string>*)`; `status` ∈ `Pending | InProgress | Review | Done | Blocked`.
- `State` = `(State :agents (<Agent>*) :orchestrator <OrchestratorSlot>
  :tasks (<Task>*) :gateLedger (<GateEntry>*) :objective <Objective>
  :watchdog <Watchdog> :worktrees (<WorktreeRec>*) :victoryConfirmed <bool>)`.
- `Agent` = `(Agent :id <string> :role <sym> :phase <sym> :parent <opt-str>
  :inbox (<Message>*) :worktree <opt-str>)`, `role` ∈ Lean `Role`
  constructors, `phase` ∈ `Running | Idle | Terminal`.
- `Message` = `(Message :sender <string> :recipient <string> :body <string>)`.
- `OrchestratorSlot` = `(OrchestratorSlot :agent <opt-str> :teamworkActive <bool> :swarmActive <bool>)`.
- `Objective` = `(Objective :requirements (<string>*) :covered (<string>*))`.
- `WorktreeRec` = `(WorktreeRec :branch <string> :subagentId <string> :merged <bool>)`.

**Autoresearch State encoding** (slice A8; `:escalations` added in slice L4): `(AutoresearchState :toState
<State form> :sessionOpened <bool> :goal <string> :metricDirection <sym>
:maxIterations <opt-nat> :segment <int> :runs (<Run>*) :baseline <opt-str>
:notes <string> :armedResume <bool> :pendingInput <bool> :nudgeCount <int>
:budgetExhausted <bool> :sessions (<Session>*) :activeBranch <string>
:escalations (<Escalation>*))`.
The inherited Teamwork state is nested under `:toState` and encoded with the
**same `(State ...)` encoding as above** (re-use, not a copy); the remaining
fields follow `Autoresearch.State`'s declaration order.

- `Run` = `(Run :id <string> :segment <int> :stage <sym> :exitCode <opt-nat>
  :parsedMetric <opt-int> :logStatus <none | sym>)`, `stage` ∈ `Pending |
  Completed | Logged`, `logStatus` ∈ `none` or a `LogStatus` symbol.
- `Session` = `(Session :branch <string> :closed <bool>)`.
- `Escalation` = `(Escalation :summary <string> :directions (<string>*))`
  (slice L4; a surveyed escalation record appended by the `Escalate` event,
  declaration order `summary` then `directions`).

Hub model records (`Hub/State.lean`, 'Hardened wait' S4/T4), same keyword
convention, declaration-order fields:

- `HubMessage` = `(HubMessage :id <string> :sender <string> :recipient <string> :body <string>)`.
- `Job` = `(Job :id <string> :kind <sym> :owner <string> :status <sym>
  :reporter <sym> :pendingReport <bool> :addressed (<HubMessage>*))`,
  `kind` ∈ `Bash | Subagent`, `status` ∈ `Running | Idle | Terminal`,
  `reporter` ∈ `None | Wait | Bash | Message`.
- `Waiter` = `(Waiter :owner <string> :scope (<string>*) :deadline <opt-nat>
  :parked <bool> :woken <bool>)`.
- `HubState` = `(HubState :jobs (<Job>*) :waiters (<Waiter>*) :messages (<HubMessage>*))`.

**Option Nat encoding** (`:deadline`): `none` (the symbol) for `none`, or a
non-negative integer for `some n`. Same `none`-symbol convention as Option
String.

**Root token vs hub address**: the ownership token `""` (root session) is a
bare empty string; the hub address `"root"` appears only inside `HubMessage`
fields. The two are never conflated (plan: root ownership token `""` vs hub
addressing `"root"`).

**Option String encoding**: `none` (the symbol) for `none`, or a bare quoted
string for `some "x"`. This applies uniformly (`:assignee`, `:parent`,
`:agent`, `:baseline`, event arguments).

**Option Nat / Option Int encoding** (slice A8, extending the Option String
rule): `none` for `none`, or a bare integer for `some n` (`:maxIterations`,
`:exitCode` are `Option Nat` — non-negative only; `:parsedMetric` is an
`Option Int` — negative values allowed, since real metrics are floats and the
model stores the Int proxy).

**Milestone/role/verdict strings use one consistent case** (fixtures use the
Lean constructor casing plus `"M1"`-style milestone ids): Go matching is
case-tolerant (`EqualFold`/`ToUpper`), Lean is exact, so identical-case
inputs make both sides agree by construction.

## Event field: guard probes vs protocol events

The `event` slot holds one of two forms, distinguished by the head symbol's
case (Lean function names are lower-case; `Event` constructors are
upper-case):

1. **Guard probe** — head symbol is a pinned lower-case predicate name; the
   probe is evaluated against the `initial` sort and yields a bool:

   | Probe | Initial sort | Arguments | Lean / Go counterpart |
   |---|---|---|---|
   | `gateIterationPassed` | `Ledger` | `:milestone <string> :iteration <int>` | `State.lean` / `EvaluateMilestoneGate` |
   | `anyGatePassed` | `Ledger` | `:milestone <string>` | `State.lean` / `HasPassedGate` |
   | `depsSatisfied` | `Tasks` | `:taskId <string>` | `State.lean` / team_task_update Done-guard (S11 extraction) |
   | `restartCapReached` | `Watchdog` | none | `Transition.lean` / `restarts >= maxTeamworkRestarts` (S11 extraction) |

2. **Protocol event** — head symbol is an `Event` constructor
   (`GateRecord`, `TaskUpdate`, `StartAutoresearch`, ...) with keyword
   arguments mirroring the constructor fields in declaration order. A Teamwork
   event requires a `(State ...)` initial sort; an autoresearch event
   requires an `(AutoresearchState ...)` initial sort. Fixtures use only the
   **deterministic** events of `stepCase` (`GateRecord` among them);
   `Kill`, `WatchdogTick .Restart`, and `StartTeamwork` are nondeterministic
   and out of scope (plan §Out of scope; ORACLE_DESIGN.md §5).

   Autoresearch events (slice A8) used in fixtures, with their arguments:

   | Event | Arguments | Guard / effect |
   |---|---|---|
   | `StartAutoresearch` | `:goal <string>` | mode off ⇒ mode on, goal recorded |
   | `InitExperiment` | `:direction <sym>` (`Lower`/`Higher`), `:cap <opt-nat>` | mode on; sets direction + cap, arms resume |
   | `RunExperiment` | `:runId <string>` | mode on, no run in flight, id unused; appends a `Pending` run |
   | `RunComplete` | `:runId <string>`, `:exitCode <int>` (Lean field is `Nat`, so non-negative; signal deaths map to `128 + signum`), `:parsedMetric <opt-int>` | named run `Pending`; marks it `Completed` |
   | `LogExperiment` | `:runId <string>`, `:status <sym>`, `:justification <opt-str>` (slice L4; **optional** — missing = `none`, the existing fixtures decode unchanged) | mode on, run `Completed` in the current segment, `keep` requires exit 0 + metric **and** — when a prior kept run has a parsed metric — a strict direction-aware improvement of the best OR a justification (a tie at the best is NOT an improvement; `autoresearch-keep-unjustified-block` pins the tie-block); the cap conjunct gates ANY status, not just `keep` (the corpus pins this via `autoresearch-cap-block.csexp`: a `discard` log blocks at the cap); marks it `Logged`. The justification is event-local: the effect does not persist it |
   | `Escalate` | `:summary <string>`, `:directions (<string>*)` (slice L4) | mode on, and — at plateau (`plateauStreak >= 3`) — the directions must be non-empty (a surveyed map, not a bare question); effect: mode off, resume disarmed, the `Escalation` record appended to `:escalations` (the run ledger and session records stay for re-entry) |
   | `ContinueLoop` | none | mode on, armed, no pending input, budget not stopped, nudges < 3 |
   | `ClearAutoresearch` | `:branch <string>` | open session on that branch; closes it, stops the mode only if it is the active branch |
   | `BudgetExhausted` | none | mode on; sets `budgetExhausted`, stops the mode |

   A blocked autoresearch guard is pinned as `(outcome false)` — never a sort
   form (the "Expected" rule applies to autoresearch events too).

   **Unknown-argument rejection (slice L4, T2 finding m4)**: every keyword of
   an autoresearch event argument list must be in the pinned argument set
   above; an unknown (or typo'd) keyword is a decode ERROR, never silently
   ignored. This is what makes the optional `:justification` safe: a missing
   `:justification` decodes to `none`, but a misspelled one cannot quietly
   change keep-gate semantics.

3. **Hub protocol event** ('Hardened wait' S4/T4) — head symbol is a
   `Hub.Event` constructor requiring a `(HubState ...)` initial sort, with
   keyword arguments mirroring the constructor fields:

   | Event | Arguments | Lean guard / effect |
   |---|---|---|
   | `SpawnJob` | positional `(Job ...)` | `spawnJobGuard` / `spawnJob` |
   | `EndJob` | `:jid <string>` | `endJobGuard` / `endJobEffect` |
   | `AgentMessage` | `:sender <string> :to <string> :body <string>` | `agentMessageGuard` / `agentMessageEffect` |
   | `UserInput` | `:to <string>` | `userInputGuard` / `userInputEffect` |
   | `WaitBegin` | `:owner <string> :scope (<string>*) :dur <int>` | `waitBeginGuard` / `waitBeginEffect` |
   | `WaitTimeout` | `:owner <string>` | `waitTimeoutGuard` / `waitTimeoutEffect` |
   | `Claim` | `:claimer <string> :scope (<string>*) :byR <sym>` | `claimGuard` / `claimEffect` |

   All hub events are deterministic (each event has one effect), like the
   Teamwork events used here. A blocked hub guard yields `(outcome false)`
   (the README blocked-event convention above), e.g. `Claim ""` while any
   waiter is parked (F5, `hub-f5-reporter-blocked`).

## Expected

`(expected (outcome <x>))` where `<x>` is:

- `true` / `false` — the probe result, or `false` when an event's guard
  blocks (no transition allowed);
- a sort form (`(Tasks ...)`, `(State ...)`, ...) — the deterministic effect
  result of applying the event, encoded in the same sort as the relevant
  initial data. A blocked-event fixture never carries a sort form.

## Fixture inventory

| File | Kind | Claim |
|---|---|---|
| `gate-unanimous-pass.csexp` | probe, guard-true | reviewer+challenger APPROVE + auditor CLEAN ⇒ `gateIterationPassed` true |
| `gate-reject-blocks.csexp` | probe, guard-false | a REJECT blocks the gate despite the other approvals |
| `deps-blocked-pending-dep.csexp` | probe, guard-false | `depsSatisfied` false while dependency T1 is pending |
| `deps-ok-after-dep-done.csexp` | probe, guard-true | `depsSatisfied` true once T1 is Done |
| `restart-under-cap.csexp` | probe, guard-false | `restartCount 2 < 3` ⇒ cap not reached |
| `restart-cap-reached.csexp` | probe, guard-true | `restartCount 3 ≥ maxTeamworkRestarts` ⇒ cap reached |
| `gate-record-approve.csexp` | deterministic transition | `GateRecord` on an active session appends one ledger entry; expected is the full resulting `(State ...)` |
| `hub-incident-post-fix.csexp` | deterministic transition | the sub7/bg2/sub8 incident: `EndJob bg2` wakes sub8's parked scoped waiter (`parked false`, `woken true`); pre-fix counterexample documented in `Hub/Transition.lean` |
| `hub-bug-a.csexp` | deterministic transition | Bug A: `UserInput ""` wakes root's parked waiter |
| `hub-bug-b.csexp` | deterministic transition | Bug B: addressed `AgentMessage` to sub8 wakes its parked waiter and records a claimable addressed entry (`msg1`) |
| `hub-f5-reporter-blocked.csexp` | blocked transition | F5: root's `Claim ""` is guard-blocked while a scoped (sub8) waiter is parked, even though the parked waiter's scope excludes the report |
| `autoresearch-happy-start.csexp` | deterministic transition | `StartAutoresearch` with mode off turns it on and records the goal |
| `autoresearch-happy-init.csexp` | deterministic transition | `InitExperiment` sets direction `Lower`, cap 5, and arms resume |
| `autoresearch-happy-run.csexp` | deterministic transition | `RunExperiment` on an idle session appends a `Pending` run |
| `autoresearch-happy-complete.csexp` | deterministic transition | `RunComplete` moves the pending run to `Completed` with exit 0 and metric 120 |
| `autoresearch-happy-keep.csexp` | deterministic transition | `LogExperiment` `keep` on a clean run logs it (count 1 < cap 5, mode stays on) |
| `autoresearch-cap-mode-off.csexp` | deterministic transition | logging the segment's last allowed run (count reaches cap 2) flips the mode off |
| `autoresearch-log-crash-dirty.csexp` | deterministic transition | a `crash` log on a dirty run (exit 1, no metric) is allowed — the keep-gate only gates `keep` |
| `autoresearch-cross-branch-clear.csexp` | deterministic transition | `ClearAutoresearch` on a non-active branch closes only that session; the mode stays on |
| `autoresearch-budget-stop.csexp` | deterministic transition | `BudgetExhausted` sets the flag and stops the mode |
| `autoresearch-cap-block.csexp` | event, guard-blocked | logging at or above the cap blocks (`outcome false`) |
| `autoresearch-keep-gate-dirty-block.csexp` | event, guard-blocked | `keep` on a run with exit 1 and no metric blocks (both conjuncts fail) |
| `autoresearch-keep-gate-exit-block.csexp` | event, guard-blocked | `keep` blocks SOLELY on the `exitCode` conjunct: run `Completed`, metric present, exit 1 |
| `autoresearch-keep-gate-no-metric-block.csexp` | event, guard-blocked | `keep` on a run with exit 0 but no parsed metric blocks |
| `autoresearch-double-pending-block.csexp` | event, guard-blocked | `RunExperiment` while another run is in flight blocks |
| `autoresearch-duplicate-run-id-block.csexp` | event, guard-blocked | `RunExperiment` with an already-used id blocks |
| `autoresearch-cross-segment-log-block.csexp` | event, guard-blocked | logging a run from an earlier segment blocks |
| `autoresearch-clear-no-session-block.csexp` | event, guard-blocked | `ClearAutoresearch` on a branch with no open session blocks |
| `autoresearch-nudge-cap-block.csexp` | event, guard-blocked | `ContinueLoop` at the nudge cap (3) blocks |
| `autoresearch-stale-arm-block.csexp` | event, guard-blocked | `ContinueLoop` with resume not armed blocks |
| `autoresearch-escalation-unsurveyed-block.csexp` | event, guard-blocked | `Escalate` at plateau (streak 3) with empty directions blocks — an escalation must carry a map (slice L4) |
| `autoresearch-escalation-surveyed-ok.csexp` | deterministic transition | `Escalate` at plateau with non-empty directions: mode off, resume disarmed, the `Escalation` record appended to `:escalations` |
| `autoresearch-plateau-continue-ok.csexp` | deterministic transition | `ContinueLoop` at plateau (streak 3) is allowed — plateau is a stimulus, not a terminal (slice L4, tenet 3) |
| `autoresearch-keep-unjustified-block.csexp` | event, guard-blocked | `keep` tied at the direction-aware best (120 = 120) with NO justification blocks — a tie is not an improvement (slice L4, T2 finding M1) |
| `autoresearch-keep-justified-ok.csexp` | deterministic transition | the same tie WITH `:justification` is allowed (the justification is event-local; the effect does not persist it) |

### Substitution note for the plan's `restart-under-cap` example

The plan's pinned example fixture encodes
`(State :phase Active :restartCount 2 :maxRestarts 3)` with a
`WatchdogTick :stalled true` event. Neither part is representable in the
actual model: `State.lean` has no `maxRestarts` field (the cap is the
constant `maxTeamworkRestarts`), and `WatchdogTick .Restart` is
nondeterministic (four outcome branches) with the stall precondition being
time-based — both explicitly out of scope. The faithful analogue kept here:
the claim id `restart-under-cap` is preserved, the initial sort is
`(Watchdog :restartCount 2)` (the only state the cap predicate reads), and
the event is the pure cap predicate `restartCapReached` itself. The
companion `restart-cap-reached` fixture pins the boundary at the constant's
value (3), so the cap is fully exercised from the fixture side.

## Verification

The corpus pins **35 fixtures** (30 pre-slice-L4 + 5 slice-L4): `Fixtures.lean`'s
`pinnedFixtureIds` lists every id and the build-time self-check fails if any
pinned id is missing from `fixtures/`.

- Lean: `cd formal && lake build Fixtures` — elaborating `formal/Fixtures.lean`
  parses every `*.csexp` here with `Sexp.parse`, checks the schema shape above,
  asserts write→parse→write byte idempotence, and runs each fixture's
  probe/event through the real Lean model functions
  (`gateIterationPassed`, `anyGatePassed`, `depsSatisfied`, `restartCapReached`,
  `gateRecordGuard`/`gateRecord` from `Teamwork.Model`; and for hub fixtures the
  `Hub` guards/effects `spawnJobGuard`/`spawnJob`, `endJobGuard`/`endJobEffect`,
  `agentMessageGuard`/`agentMessageEffect`, `userInputGuard`/`userInputEffect`,
  `waitBeginGuard`/`waitBeginEffect`, `waitTimeoutGuard`/`waitTimeoutEffect`,
  `claimGuard`/`claimEffect`, and the autoresearch guards/effects
  `startAutoresearchGuard`/`Effect`, `initExperimentGuard`/`Effect`,
  `runExperimentGuard`/`Effect`, `runCompleteGuard`/`Effect`,
  `logExperimentGuard`/`Effect`, `continueLoopGuard`/`Effect`,
  `escalateGuard`/`Effect`, `clearAutoresearchGuard`/`Effect`,
  `budgetExhaustedGuard`/`Effect` from `Autoresearch.Model`), failing the build on any mismatch. It must
  run with `formal/` as the working directory (it reads `./fixtures`). Note
  lake does not track the fixture files as build inputs, so after editing a
  fixture force a re-check with `rm -f .lake/build/lib/lean/Fixtures.olean`.
- Oracle: `cd formal && lake exe spec-oracle` regenerates
  `fixtures/outcomes/<id>.csexp` (canonical `(result (claim <id>) (outcome
  <x>))`, one file per fixture); `lake exe spec-oracle --check` verifies the
  committed outcome bytes against the model and fails on a stale, missing, or
  orphan outcome file — the CI staleness gate. After editing a fixture, run
  `lake exe spec-oracle` and commit the regenerated outcomes.
- Go: `go test ./internal/specsexp/` parses every fixture with
  `specsexp.Parse` and asserts error-free canonical round-trip
  (`internal/specsexp/fixtures_parity_test.go`).