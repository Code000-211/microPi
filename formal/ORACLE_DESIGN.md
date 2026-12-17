# S9 Oracle Design Note — Lean guard → Go counterpart mapping

Slice S9 (task T10) of the closed-loop spec-coverage plan. Deliverable: a design note,
no code changes. Inputs read in full: `formal/Teamwork/Model/State.lean`,
`formal/Teamwork/Model/Transition.lean`, `coding/workflows/teamwork.go`,
`coding/workflows/teamwork_gates.go`, `coding/subagents/manager.go`,
`internal/codingagent/jobs/hub.go`, `coding/desktop_facade.go`, `internal/specsexp/specsexp.go`.

## 1. Inventory: pure guards, predicates, and deterministic transitions

All of the following are kernel-reducible `Bool` functions or `State → ... → State`
functions in the Lean model (`step : State → Event → State → Prop` is built from them).

### 1.1 Guard predicates (Transition.lean)

| # | Guard | Signature | Purpose |
|---|---|---|---|
| G1 | `isMutatingAction` | `Action → Bool` | blocked tool set of the sentinel guard |
| G2 | `sentinelBlocked` | `State → Event → Bool` | `checkTeamworkSentinelToolCall` mirror |
| G3 | `spawnGuard` | `State → String → Role → Option String → Bool` | id fresh ∧ parent exists |
| G4 | `turnFinishGuard` | `State → String → Bool` | agent exists ∧ non-Terminal |
| G5 | `idleExpiryGuard` | `State → String → Bool` | Idle ∧ empty inbox ∧ no live descendants |
| G6 | `killGuard` | `State → String → Bool` | agent exists ∧ non-Terminal |
| G7 | `sendMessageGuard` | `State → Message → Bool` | recipient exists ∧ non-Terminal |
| G8 | `inboxDrainGuard` | `State → String → Bool` | exists ∧ non-Terminal ∧ inbox non-empty |
| G9 | `taskCreateGuard` | `State → Task → Bool` | session active ∧ id not taken |
| G10 | `taskUpdateGuard` | `State → String → Option TaskStatus → Bool` | active ∧ (Done ⇒ `depsSatisfied`) |
| G11 | `gateRecordGuard` | `State → String → Nat → GateRole → Verdict → Bool` | active ∧ (CLEAN ⇒ auditor) |
| G12 | `mergeGuard` | `State → String → String → Nat → Bool` | active ∧ unmerged worktree ∧ `gateIterationPassed` |
| G13 | `victoryGuard` | `State → Bool` | active ∧ no open tasks ∧ `objectiveCovered` |
| G14 | `requirementCoveredGuard` | `State → String → Bool` | active ∧ req known ∧ not yet covered |
| G15 | `watchdogNudgeGuard` | `State → Bool` | active ∧ live orchestrator ∧ Idle |
| G16 | `orchStalled` | `State → Bool` | orch dead/absent, or Idle w/o blocking + progress signals |
| G17 | `watchdogRestartGuard` | `State → Bool` | active ∧ `orchStalled` |
| G18 | `restartUnderCap` / `restartCapReached` | `State → Bool` | `restartCount < / ≥ maxTeamworkRestarts` |
| G19 | `watchdogStopGuard` | `State → Bool` | active ∨ victoryConfirmed |
| G20 | `drainBoundaryGuard` | `State → String → Message → Bool` | race-3 guard (Idle ∧ msg targets it) |
| G21 | `spawnVsTtlGuard` | `State → String → Bool` | race-1 guard (parent Idle) |
| G22 | `startTeamworkGuard` | `State → Bool` | ¬active |
| G23 | `stopTeamworkGuard` | `State → Bool` | active |

### 1.2 State predicates (State.lean)

`findAgent`, `findTask`, `findWorktree`, `phaseOf`, `isTerminal`, `directChildren`,
`descendants`, `hasNonTerminalDescendants`, `hasRunningDescendants`, `hasBlockedTasks`,
`orchestratorAlive`, `depsSatisfied`, `allTasksDone`, `hasOpenTasks`,
`gateIterationPassed`, `gateIterations`, `anyGatePassed`, `objectiveCovered`,
`orphanedMessages`. All pure `Bool`/list functions over finite model state.

### 1.3 Deterministic effects (Transition.lean)

`replaceAgent`, `spawnAgent`, `setPhase`, `killAgent`, `killSubtree`, `appendMessage`,
`inboxDrainEffect`, `taskCreate`, `taskUpdate`, `gateRecord`, `mergeWorktree`,
`victoryConfirm`, `nudgeEffect`, `restartSuccess`, `restartFailure`,
`restartDeactivated`, `capExceeded`, `startSuccess`, `stopTeamworkEffect`,
`requirementCovered`.

`stepCase` yields a **single** deterministic outcome for: Spawn, TurnFinish,
IdleTtlExpiry, SendMessage, TaskCreate, TaskUpdate, GateRecord, MergeWorktree,
VictoryAudit, WatchdogTick .Nudge, WatchdogTick .Stop, StopTeamwork, ToolCall (state
unchanged; the guard decision lives in `sentinelBlocked`), InboxDrain,
RequirementCovered. It yields **multiple** outcomes for: Kill, WatchdogTick .Restart,
StartTeamwork (see §5).

## 2. Mapping table: Lean → Go

Status vocabulary:
- **mapped** — directly callable pure Go function/symbol on the same input domain.
- **mapped-extract** — Go counterpart exists but is inline/entangled; needs a *tiny pure
  predicate extraction* (specified in §3.3, not implemented here).
- **no-counterpart** — Go has no code-level check (spec hardening only), or the guard's
  domain has no Go analogue.
- **out-of-scope-runtime** — Go counterpart exists only inside the live actor/session
  runtime; not callable on a fixture input domain (excluded from the oracle slice, but
  not nondeterministic per se).
- **out-of-scope-race / out-of-scope-nondet** — per plan §Out of scope (see §5).

Fixture shape follows the plan's pinned c-sexp example
(`(claim id (initial ...) (event ...) (expected ...))`); see §3.4 for one domain note.

| Lean name | Signature | Go counterpart (file:symbol) | Fixture sketch | Status |
|---|---|---|---|---|
| `gateIterationPassed` | `List GateEntry → String → Nat → Bool` | `coding/workflows/teamwork_gates.go:56 TeamworkGateLedger.EvaluateMilestoneGate` → `.Passed` | `(claim gate-pass-full (initial (Ledger (GateEntry "M1" 1 reviewer approve) (GateEntry "M1" 1 challenger approve) (GateEntry "M1" 1 auditor clean))) (query (gate "M1" 1)) (expected true))` | **mapped** |
| `anyGatePassed` | `List GateEntry → String → Bool` | `coding/workflows/teamwork_gates.go:116 TeamworkGateLedger.HasPassedGate` | `(claim gate-any-pass ... (query (anyGate "M1")) (expected true))` | **mapped** (note: Go uppercases the milestone key; fixtures use one consistent case so both agree) |
| `depsSatisfied` | `List Task → Task → Bool` | inline in `coding/workflows/teamwork.go` ~L668 (`team_task_update` Done-guard loop) | `(claim deps-blocked (initial (Tasks (Task "T1" pending []) (Task "T2" pending ["T1"]))) (query (depsSatisfied "T2")) (expected false))` | **mapped-extract** (§3.3-a) |
| `taskUpdateGuard` (Done branch) | `State → String → Option TaskStatus → Bool` | same inline loop, `coding/workflows/teamwork.go` ~L668 | `(claim task-update-done-blocked ... (event (TaskUpdate "T2" done)) (expected blocked))` | **mapped-extract** (via same predicate; the `teamworkActive` conjunct maps to the tool's `c.teamwork == nil` check) |
| `restartUnderCap` / `restartCapReached` | `State → Bool` | `coding/workflows/teamwork.go:25 maxTeamworkRestarts` + inline `restarts >= maxTeamworkRestarts` at L420 | `(claim restart-under-cap (initial (State (Watchdog 2))) (query (restartCapReached)) (expected false))` | **mapped-extract** (§3.3-b) |
| `gateRecordGuard` (CLEAN⇒auditor) | `State → ... → Bool` | inline in `coding/workflows/teamwork_gates.go` ~L276 (`makeTeamGateRecordTool` Execute: CLEAN-for-non-auditor rejection) | `(claim gate-record-clean-reviewer (event (GateRecord "M1" 1 reviewer clean)) (expected blocked))` | **mapped-extract** (lower priority; extraction = pure `(role, verdict) → bool`) |
| `taskCreateGuard` | `State → Task → Bool` | inline in `coding/workflows/teamwork.go` `makeTeamTaskCreateTool` (id-dup check) | — | **mapped-extract** (optional; only if S11 wants board-event fixtures beyond the two above) |
| `sentinelBlocked` / `isMutatingAction` | `State → Event → Bool` | `coding/workflows/teamwork.go:87 Controller.checkTeamworkSentinelToolCall` | — | **out-of-scope-runtime**: Go decides from `(toolName, input map)` + live `Controller.isTeamworkActive()`; the `Action` classification (tty bash, `IsSafeReadOnlyBash`, `bash_chain`) happens in Go at call time, not on a fixture domain |
| `sendMessageGuard` | `State → Message → Bool` | `internal/codingagent/jobs/hub.go:181 Hub.SendMessage` (unknown/terminal-recipient rejection) | — | **out-of-scope-runtime** (guard needs a live Hub; pure kernel is 3 lines but the fixture domain would be a hub, not `State`) |
| `idleExpiryGuard` | `State → String → Bool` | `coding/subagents/manager.go` runLoop ~L1455-1475 (inline in actor loop) | — | **out-of-scope-runtime** |
| `inboxDrainGuard` | `State → String → Bool` | `coding/subagents/manager.go` runLoop ~L1476-1488 (inline) | — | **out-of-scope-runtime** |
| `hasRunningDescendants` | `State → String → Bool` | `coding/subagents/manager.go:286 Manager.HasRunningDescendants` | — | **out-of-scope-runtime** (method on live actor tree) |
| `hasNonTerminalDescendants` | `State → String → Bool` | `coding/subagents/manager.go:316 Manager.HasActiveDescendants` | — | **out-of-scope-runtime** (same) |
| `spawnGuard` | `State → String → Role → Option String → Bool` | `coding/subagents/manager.go:379 Invoke` (assigns fresh ids; no dup-check analogue) | — | **no-counterpart** (dup check is spec-side; Go mints ids) |
| `turnFinishGuard` | `State → String → Bool` | runLoop turn lifecycle (inline, timer/channel-driven) | — | **out-of-scope-runtime** |
| `killGuard` | `State → String → Bool` | `coding/subagents/manager.go:1098 Manager.Kill` (live) | — | **out-of-scope-nondet** (event itself nondeterministic; §5) |
| `watchdogNudgeGuard` | `State → Bool` | `coding/workflows/teamwork.go` `nudgeTeamworkOrchestrator` (inline; time-window latch elided) | — | **out-of-scope-runtime** |
| `orchStalled` | `State → Bool` | `coding/workflows/teamwork.go` watchdogTick ~L337-369 (inline; `StallSec` temporal window, `hasBlockedTasks` inline at L337) | — | **out-of-scope-runtime** (time-based; model already approximates it) |
| `watchdogRestartGuard` | `State → Bool` | same watchdogTick region | — | **out-of-scope-nondet** (restart outcome nondeterministic; §5) — the cap sub-guard is covered by `restartUnderCap` above |
| `watchdogStopGuard` | `State → Bool` | watchdogTick L313-316 / L352-361 (inline; documented asymmetry) | — | **out-of-scope-runtime** |
| `victoryGuard` | `State → Bool` | none in code — auditor LLM prompt only (`teamwork_gates.go` Phase A) | — | **no-counterpart** (explicit SPEC HARDENING in the Lean doc comment; T6 must not transcribe it as a Go guarantee) |
| `mergeGuard` | `State → String → String → Nat → Bool` | none as a code guard — `team_merge_worktree` (`teamwork.go` ~L736) checks gate only for `skip_verify` authorization via `HasPassedGate`, not as a merge precondition | — | **no-counterpart** (unanimity sub-guard is covered by `gateIterationPassed` above, which IS mapped; the worktree-merged conjunct has no pure Go predicate) |
| `requirementCoveredGuard` | `State → String → Bool` | none (`RequirementCovered` is a model-only spec hardening) | — | **no-counterpart** |
| `startTeamworkGuard` / `stopTeamworkGuard` | `State → Bool` | `coding/workflows/teamwork.go` `startTeamwork` / `stopTeamwork` (session lifecycle) | — | **out-of-scope-nondet** (§5) |
| `spawnVsTtlGuard` (race 1) | `State → String → Bool` | runLoop interleaving window (manager.go ~L1455-1489) | — | **out-of-scope-race** (§5) |
| `drainBoundaryGuard` (race 3) | `State → String → Message → Bool` | runLoop interleaving window (manager.go L1464-1474) | — | **out-of-scope-race** (§5) |

Summary counts: 2 directly **mapped**, 3–4 **mapped-extract** (2 mandatory: deps +
restart cap; 2 optional), 3 **no-counterpart**, the rest **out-of-scope** for the first
oracle slice (runtime-entangled, race, or nondeterministic).

## 3. The clean end-to-end counterpart (requirement 3)

### 3.1 `gateIterationPassed` ↔ `EvaluateMilestoneGate` — confirmed clean

- **Lean side:** `gateIterationPassed : List GateEntry → String → Nat → Bool`
  (State.lean). Pure `Bool`, `decide`-reducible, already exercised by `#eval` traces in
  Transition.lean (`merge guard without gate = false`, `merge guard with unanimous gate = true`).
  The S10 oracle exe reduces it to `true`/`false` on any fixture ledger.
- **Go side:** `(*TeamworkGateLedger).EvaluateMilestoneGate(milestone string, iteration int)
  TeamworkGateEvaluation` (coding/workflows/teamwork_gates.go:56). A pure method: it reads
  only `l.Verdicts`, takes no locks, touches no runtime state, and is directly callable from a
  test on a fixture-built ledger. `TeamworkGateVerdict{Milestone, Iteration, Role, Verdict}`
  is the same domain as Lean's `GateEntry` (Go carries extra optional fields — Summary,
  HandoffPath, RecordedBy, RecordedAt — that `EvaluateMilestoneGate` ignores).
- **Semantic agreement** (verified line-by-line): blocking = any REJECT/FAIL for the
  (milestone, iteration); pass = reviewer APPROVE ∧ challenger APPROVE ∧ auditor
  (CLEAN ∨ APPROVE). Identical to the Lean conjunction.

**Domain restrictions fixtures must respect** (Go is a slight superset; keep fixtures in
the Lean domain so both sides must agree):
1. Verdicts restricted to `APPROVE | CLEAN | REJECT | FAIL`. Go also accepts `"PASS"` as
   an approve; Lean's `Verdict` has no such constructor. Fixtures never emit `PASS`.
2. Iterations `≥ 1` (Go silently coerces `iteration <= 0` to 1; Lean uses `Nat` — same
   result for `≥ 1`, avoid the coercion path).
3. Milestone/role/verdict strings in one consistent case. Go is
   `EqualFold`/`ToUpper`/`ToLower` + `TrimSpace` tolerant; Lean is exact. Identical-case
   inputs make both sides agree; case-mixed fixtures would test Go's normalization, not
   the model.

### 3.2 `anyGatePassed` ↔ `HasPassedGate` — secondary, clean

Also directly callable and pure. One caveat: `HasPassedGate` uppercases the milestone key
for dedup and `EqualFold`-matches the target; fixtures with a single consistent milestone
case keep this equivalent to Lean's exact-match `anyGatePassed`.

### 3.3 Tiny pure-predicate extractions (specified, NOT implemented here)

For the two guards whose Go counterparts are inline in tool/watchdog closures, S11 should
extract (new file `coding/workflows/teamwork_guards.go`, package `workflows`, unexported,
called from the existing sites so production behavior is unchanged):

**(a) `depsSatisfied`**
```go
// coding/workflows/teamwork_guards.go
// depsSatisfied reports whether every *existing* dependency of task is done.
// Nonexistent dependency ids are ignored (faithful to the Lean model and to
// the original inline loop). Extracted verbatim from the team_task_update
// Done-guard so fixture tests and production share one predicate.
func depsSatisfied(tasks []coding.TeamTaskSnapshot, task coding.TeamTaskSnapshot) bool
```
Body = the loop currently at `coding/workflows/teamwork.go` ~L668-680, unchanged,
including its `strings.EqualFold` id comparison (fixtures use exact-case ids, so
EqualFold ≡ exact match there). `team_task_update` replaces the inline loop with a call.

**(b) `restartCapReached`**
```go
// coding/workflows/teamwork_guards.go
// restartCapReached reports whether the watchdog restart budget is exhausted
// (teamwork.go watchdogTick cap path, BugLedger e/g-2b). Pure mirror of the
// Lean `restartCapReached` over the maxTeamworkRestarts constant.
func restartCapReached(restarts int) bool { return restarts >= maxTeamworkRestarts }
```
`watchdogTick` L420 (`if restarts >= maxTeamworkRestarts`) becomes
`if restartCapReached(restarts)`.

Optional, only if S11 wants more fixture coverage than these two:
`gateVerdictAllowed(role, verdict string) bool` extracted from the CLEAN-for-auditor
check in `makeTeamGateRecordTool` (teamwork_gates.go ~L276), and
`taskCreateAllowed(active bool, tasks []coding.TeamTaskSnapshot, id string) bool` from
`makeTeamTaskCreateTool`. Both are the same one-expression shape as (b).

### 3.4 Fixture domain note for S8

The plan's pinned example uses `(State :phase Active :restartCount 2 :maxRestarts 3)`,
but `State.lean` deliberately **dropped** the `maxRestarts` field (Watchdog reads the
constant `maxTeamworkRestarts := 3` directly). S8 must pin a fixture `State` encoding
consistent with the actual model — e.g. `(State (Watchdog 2))` or keyword fields
`:phase`/`:restartCount` without `:maxRestarts` — and the Lean fixture decoder must match
it. Likewise, gate fixtures encode a ledger (`(GateEntry ms iter role verdict)` records),
not a full `State`, since `gateIterationPassed` takes `List GateEntry` directly; propose
`(initial (Ledger (GateEntry ...) ...))` as a second initial-state sort. These are S8
decisions; this note flags them so the S9 mapping and the S8 schema don't drift.

## 4. Go fixture consumption — decision

**Decision: pre-generated oracle-outcome files; the Go differential test does NOT shell
out to Lean.**

Mechanics:
1. S10's `lake exe spec-oracle` consumes `formal/fixtures/*.csexp` and emits, per fixture,
   a canonical c-sexp outcome file: `(result (claim <id>) (outcome <atom-or-term>))` where
   `outcome` is `true`/`false` for guard fixtures and the canonical `(State ...)` term for
   transition fixtures (per the plan's `(expected ...)` shape). Outcome files are written
   next to fixtures (e.g. `formal/fixtures/outcomes/<id>.csexp`) and committed.
2. S11's Go differential harness (a test in `coding/workflows`, so the extracted
   predicates and `TeamworkGateLedger` are in-package):
   - parses each fixture and outcome file with `internal/specsexp.Parse`;
   - decodes `initial`/`event`/`query` into the mapped Go domain (ledger →
     `[]TeamworkGateVerdict`, tasks → `[]coding.TeamTaskSnapshot`);
   - calls the mapped Go predicate;
   - compares against the committed outcome parsed from the outcome file;
   - separately asserts the fixture's own `(expected ...)` matches the outcome file (so a
     stale outcome file fails even without running Go).
3. Drift control lives in CI (S12): `lake exe spec-oracle` regenerates outcomes into a
   temp dir; `diff` against the committed outcome files fails the build if a fixture's
   Lean-side outcome changed without a re-bless. This recovers the "Lean is the oracle"
   signal without making `go test` depend on the toolchain.

**Justification.** Shelling out to `lake exe spec-oracle` from a Go test would make every
`go test ./coding/workflows/` run require elan + the pinned Lean 4.37.0 toolchain and a
cold `lake build` — coupling the fast Go loop to the slowest toolchain in the repo, and
failing confusingly wherever Lean is absent (most contributor Go workflows). Committed
outcome files keep the differential test hermetic and hermetic-by-default; the CI
regenerate-and-diff step is exactly where toolchain cost belongs (the plan's S12 chain
already runs `lake`). Cost of the decision: outcome files are generated artifacts that
must be committed — acceptable, since the manifest (`spec_manifest.csexp`) already
established the generated-and-committed pattern, and the CI diff makes staleness a build
failure, not a silent drift.

Rejected alternative: on-the-fly shell-out with skip-if-lean-missing — the skip would
silently disable the differential check in exactly the environments where the fixture
corpus matters least but also where regressions are caught last; a skipped oracle test is
a coverage illusion the plan's filter-robustness principle rules out.

## 5. Explicitly out of scope (per plan)

**Nondeterministic transitions** (multi-outcome in `stepCase`; a fixture cannot pin one
outcome without the oracle enumerating branches — deferred, plan "Nondeterministic-
transition membership checking"):
- `Event.Kill` — `killSubtree` ∨ `killAgent` (race-2 reap-window choice).
- `Event.WatchdogTick .Restart` — `restartFailure` ∨ `restartSuccess` ∨
  `restartDeactivated` ∨ `capExceeded`.
- `Event.StartTeamwork` — `startSuccess` ∨ unchanged (Invoke may fail).

**Race events** (single outcome, but they collapse an interleaving that cannot be driven
from any Go entry point; the guard is deterministic yet the event is not fixture-drivable):
- `Event.SpawnVsTtlRace` (race 1), `Event.DrainBoundaryMessage` (race 3).

**Full actor-driving**: fixtures target pure guards/predicates only; no Go test spawns
managers, hubs, or watchdog goroutines.

**Spec-hardened guards with no Go code counterpart** (oracle can still check the Lean
side, but there is nothing to differential-test against Go): `victoryGuard`'s coverage
conjunct, `mergeGuard`'s unanimity precondition as a *merge* guard (the sub-predicate
`gateIterationPassed` is mapped), `requirementCoveredGuard`.

## 6. Handoff to S10/S11

- S10 (oracle exe): first fixture targets = `gateIterationPassed`, `anyGatePassed`,
  `depsSatisfied`, `restartCapReached`/`restartUnderCap`. Outcome shape: `(result (claim id)
  (outcome true|false))`. Guard fixtures suffice for the first slice; transition fixtures
  (deterministic effects only) can follow.
- S11 (Go harness): needs the two extractions in §3.3 in place; test lives in
  `coding/workflows` (in-package, unexported access). Compare Go predicate result to the
  committed oracle outcome; fail on mismatch.
- S8 (fixture schema): resolve §3.4 (no `:maxRestarts` field; `Ledger` initial sort).