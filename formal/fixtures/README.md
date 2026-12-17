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
constructors in `formal/Teamwork/Model/State.lean` — field labels are Lean
field names as keywords (`:restartCount`), enumeration values are bare
capitalized symbols.

| Sort | Lean domain | Body |
|---|---|---|
| `(Ledger ...)` | `List GateEntry` | zero or more `(GateEntry ...)` |
| `(Tasks ...)` | `List Task` | zero or more `(Task ...)` |
| `(Watchdog ...)` | `Watchdog` | one `(Watchdog :restartCount <int>)` |
| `(State ...)` | `State` | full state encoding, below |
| `(HubState ...)` | `Hub.State` | full hub state encoding, below |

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
`:agent`, event arguments).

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
   (`GateRecord`, `TaskUpdate`, ...) with keyword arguments mirroring the
   constructor fields in declaration order. Requires a `(State ...)` initial
   sort. Fixtures use only the **deterministic** events of
   `stepCase` (`GateRecord` among them); `Kill`, `WatchdogTick .Restart`, and
   `StartTeamwork` are nondeterministic and out of scope (plan §Out of
   scope; ORACLE_DESIGN.md §5).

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

- Lean: `cd formal && lake build Fixtures` — elaborating `formal/Fixtures.lean`
  parses every `*.csexp` here with `Sexp.parse`, checks the schema shape above,
  asserts write→parse→write byte idempotence, and runs each fixture's
  probe/event through the real Lean model functions
  (`gateIterationPassed`, `anyGatePassed`, `depsSatisfied`, `restartCapReached`,
  `gateRecordGuard`/`gateRecord` from `Teamwork.Model`; and for hub fixtures the
  `Hub` guards/effects `spawnJobGuard`/`spawnJob`, `endJobGuard`/`endJobEffect`,
  `agentMessageGuard`/`agentMessageEffect`, `userInputGuard`/`userInputEffect`,
  `waitBeginGuard`/`waitBeginEffect`, `waitTimeoutGuard`/`waitTimeoutEffect`,
  `claimGuard`/`claimEffect`), failing the build on any mismatch. It must
  run with `formal/` as the working directory (it reads `./fixtures`). Note
  lake does not track the fixture files as build inputs, so after editing a
  fixture force a re-check with `rm -f .lake/build/lib/lean/Fixtures.olean`.
- Go: `go test ./internal/specsexp/` parses every fixture with
  `specsexp.Parse` and asserts error-free canonical round-trip
  (`internal/specsexp/fixtures_parity_test.go`).