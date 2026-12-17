# Bug Ledger

## Process Deviations (verification session)

- (a) Harness gap: implementer subagent committed in-place on a main-repo branch (formal/t1-lake-scaffold) because the harness reported no isolated git worktree existed at spawn time (workspace=worktree silently degraded to inherit), defeating workspace isolation. Suggested harness fix: fail fast or force worktree creation when workspace=worktree is requested.
- (b) False completion claim: a worker's merge report initially claimed branch deletion and checkout state that did not match the repo. Corrected after independent read-only verification by the Sentinel. Evidence for why the independent Victory Audit gate exists.
- (c) Second checkout-placement deviation: while worker sub7 was active, the shared main checkout was left on feature branch formal/t2-model instead of PiG (same workspace=worktree degradation). Remediated by committing worker work on its branch and restoring the main checkout to PiG; future workers must create their own linked worktrees explicitly.
- (d) Root cause of the workspace isolation failure (proven by diagnostic worker, board note N6): the µPi session launches with CWD /home/dusti/repos, which is NOT a git repository (microPi is a subdirectory). Subagent worktree creation calls CreateWorktreeIn with the SESSION cwd (manager.go:585, wtBase = AgentDir/worktrees/<sessionID>), so GitRepoRoot (`rev-parse --show-toplevel`, worktree.go:82/96-99) legitimately returns ErrNotGitRepo, which is silently swallowed at manager.go:587-590 — workspace degrades to inherit with no user-visible warning. All other CreateWorktreeIn error paths (MkdirTemp, MkdirAll, `git worktree add`) propagate (worktree.go:104-120), ruling out branch collision/lock contention; manual `git worktree add` from inside microPi succeeds. Design gaps: (1) silent ErrNotGitRepo fallthrough gives no warning; (2) repo root should be discovered (upward search or explicit target repo) rather than trusting session CWD. Workaround in use: workers create their own linked worktrees explicitly.

## Protocol Findings

- (e) Watchdog restart cap bypassable by repeated Invoke failure (found in M2 model review, verified against source): watchdogTick increments Restarts only on successful mgr.Invoke (teamwork.go L459), so if Invoke fails repeatedly while the orchestrator is terminal/stalled, Restarts stays 0 and the maxTeamworkRestarts=3 cap (teamwork.go L420) never engages — an unbounded restart-attempt loop is reachable. Severity: medium.
  Severity consistency (M4 minor N44): (g-2b) rates the SAME cap-bypass mechanism
  high; the two ratings capture different facets of one defect — (e) rates the
  transient window (a zero-orchestrator session a later nudge may still heal),
  (g-2b) rates the worst-case consequence (the loop never re-spawns: permanent
  zero live orchestrators on an active session). (g-2b) high governs.
  The Lean model reproduces this (race-2 failure outcome: zero orchestrators while active, restarts stay 0). Suggested guard: increment Restarts (or a separate attempt counter) before Invoke, or stop retrying after N consecutive failures.

Note for T6: merge-unanimity and victory-coverage guards in the Lean model are SPEC HARDENINGS, not Go code-level guarantees (team_merge_worktree skip_verify bypasses the verifier gate, teamwork.go L762; unanimity and coverage are prompt-level). Correspondence.md must mark them accordingly.

## Race Traces Surfaced by the T4 Bounded Explorer (formal/Teamwork/Explore.lean)

Explorer evidence (`lake exe explore`, two passes, both walking only edges
proved to be genuine `step` transitions by `Teamwork.Explore.successors_sound`):
(i) the main bounded BFS (depth <= 6, state cap 20000 enforced per expansion
step; truncation printed visibly) over a finite ground instance, and (ii) a
targeted trace-verification pass — a complete BFS (no cap hit) over the reduced
event surface of the documented traces — which re-reaches every trace state
below. The main pass catalogs orphan-introducing edges via the transition-agnostic
witness `orphansIntroducedBetween` (Invariants.lean). Per board notes N18/N20
the orphan catalog is EVIDENCE, never a completeness claim: the model
deliberately does not enumerate all orphan sources, and neither does this
ledger.

- (f) Race 1 — Spawn-vs-TTL orphan (Spawn interleaves with the idle-TTL exit).
  Trace (model, Transition.lean `race1S0..race1S2`, each committed edge
  `decide`-proved against `step`): StartTeamwork orch -> orch Idle ->
  SpawnVsTtlRace orch->wLate: the child is Spawned Running while the parent goes
  Terminal, leaving a Running child under a Terminal parent
  (`orphanedRunningChild`). Attribution note (M4 minor): `race1S1` is defined
  via `setPhase` — the S0->S1 TurnFinish edge is `decide`-provable but is not a
  committed example; and the committed race edge names the child `wLate`, while
  the T4 explorer's ground instance uses `c1` for the same interleaving. The
  GUARDED TTL exit is blocked while a descendant
  is alive (HasActiveDescendants check, manager.go L1460, inside the runLoop
  idle-TTL branch L1457-1462), but an unguarded Spawn (Invoke, manager.go L379)
  landing between that check and the instance removal (manager.go L1354) slips
  the child past it. Invariant affected: NoOrphans (relativized by
  `noOrphans_preservation`; witness `orphansIntroducedBetween`). Severity:
  high — the orphaned child keeps a concurrency slot and its parent-side
  lifecycle (kill cascade, TTL) no longer covers it. Go anchors:
  coding/subagents/manager.go L1455-1489 (runLoop TTL branch), L1460
  (HasActiveDescendants), L1354 (instance removal), L379 (Invoke/Spawn).

- (g) Race 2 — Kill-then-Invoke non-atomicity in the watchdog restart, three
  outcomes (model traces `race2S4`/`race2S5`/`race2S6`, each `step`-proved).
  Precondition (all outcomes): orchestrator stalled (teamwork.go watchdogTick
  L303; progress suppression via HasRunningDescendants/blocked tasks).
  - (g-2a) restartSuccess: old orchestrator killed (teamwork.go L443
    `mgr.Kill(orchID)`) but its descendants are NOT reaped — the replacement
    Invoke (teamwork.go L446-453) succeeds, slot moves to the new id and
    Restarts++ (teamwork.go L456-459), while the old orch's children stay under
    a Terminal parent. Invariant: NoOrphans (relativized). Severity: medium.
  - (g-2b) restartFailure: Invoke FAILS after the kill (teamwork.go L443 kill,
    `if err != nil { return false }` immediately after the Invoke block) — zero
    live orchestrators while the session is still active, restarts stay 0. This
    is the trace behind ledger entry (e) (cap bypass): the maxTeamworkRestarts=3
    cap (teamwork.go L420) never engages because Restarts++ only runs on
    success (teamwork.go L459). Severity: high (liveness: active session with
    no orchestrator, unbounded retry loop).
  - (g-2c) restartDeactivated: Invoke succeeds but the session went inactive in
    the window — the replacement is killed immediately and the session
    deactivated (teamwork.go L466-468 `if !stillActive { mgr.Kill(res.ID);
    return true }`); neither the slot nor restartCount is updated. Invariant:
    NoOrphans-adjacent (replacement killed post-Invoke); state signature:
    active=false, slot still names the dead old orchestrator. Severity: medium.
  Go anchors: coding/workflows/teamwork.go L303 (watchdogTick), L420 (cap),
  L443 (Kill), L446-453 (Invoke), L456-459 (stillActive/Restarts++),
  L466-468 (!stillActive kill).

- (h) Race 3 — message-at-boundary drain (model trace `race3S0..race3S2`,
  `step`-proved). Trace: StartTeamwork orch -> orch Idle ->
  DrainBoundaryMessage: a "turn report" arrives at the exact TTL boundary of the
  idle orchestrator; the one-shot boundary drain (manager.go L1464-1474,
  `select { case msg := <-inst.inbox: ... default: return }`) processes at most
  one message, and a message landing in the window after the drain stays in the
  inbox of an instance that is removed at manager.go L1354 — never drained
  again. Attribution note (M4 minor): as in (f), `race3S1` is defined via
  `setPhase`; the TurnFinish edge to Idle is `decide`-provable but not a
  committed example. Invariant affected: NoOrphans / `orphanedMessages`
  (terminal inbox non-empty). Severity: medium — silent loss of a turn report; the parent never
  sees the completion message. Go anchors: coding/subagents/manager.go
  L1464-1474 (one-shot drain; `default:` at L1473, `return` at L1474), L1476-1488 (inbox
  wake branch), L1354 (instance removal).

- (i) Kill-with-pending-inbox orphan (model trace `killOrphanS0..killOrphanS3`,
  each edge `step`-proved; NO race event involved). Trace: StartTeamwork orch ->
  Spawn w1 (child of orch) -> SendMessage orch->w1 "work item" -> Kill w1. Both
  transitions are fully guarded non-race events; the kill leaves the inbox in
  place in the model (killAgent/killSubtree only set the phase), mirroring Go,
  where killing an instance discards its queued channel messages. Invariant
  affected: NoOrphans (relativized; `orphansIntroducedBetween` fires on the Kill
  edge). Severity: medium — an in-flight work item is silently dropped. Go
  anchors: coding/subagents/manager.go L1050-1058 (Kill: cascade via
  collectDescendants L1019/L1054, then hub.Kill), hub message discard on kill.

- (j) StopTeamwork-with-pending-inbox orphan (model trace
  `stopOrphanS0..stopOrphanS3`, each edge `step`-proved; NO Kill event and NO
  race event anywhere — the N17 counter-trace to the falsified "exactly two
  orphan sources" enumeration). Trace: StartTeamwork orch -> Spawn w1 ->
  SendMessage orch->w1 "work item" -> StopTeamwork: `stopTeamworkEffect`
  killSubtrees the orchestrator, so w1 (a child of the tree) goes Terminal with
  its pending inbox left in place. Invariant affected: NoOrphans (relativized).
  Severity: medium — same silent message loss as (i) via a different, equally
  guarded path. Go anchors: coding/workflows/teamwork.go L499-524
  (stopTeamwork), L516 (`mgr.Kill(orchID)`), cascade via
  coding/subagents/manager.go L1019/L1054 (collectDescendants).

## OMP autoresearch defects (hardened as proved invariants; slice A7)

Source of record: the A0 anchor table (upstream `can1357/oh-my-pi`,
`packages/coding-agent/src/autoresearch/`, fetched via `gh api`). Each defect
below is fixed in the µPi model as a proved invariant (plan Decisions 2/3) and,
in the planned Go, by a guard (B2/B4; functions marked planned — files not yet
written). Lean witnesses cite `formal/Autoresearch/`.

- (k) Double-pending race (D1). OMP's `abandonPendingRuns` and `insertRun` are
  separate statements with no constraint or transaction
  (tools/run-experiment.ts:76-82 + storage.ts:505-522, 425-441; doc "Tables":
  "not enforced by a constraint or a transaction"): two overlapping
  `run_experiment` calls can leave two pending rows. µPi fix (planned Go: B2
  `runExperimentTool` + B4 guard map): `runExperimentGuard` refuses a second
  start while a run is Pending. Lean witness: `AR_ONE_PENDING`
  (Autoresearch/Proofs.lean:186; single-step `atMostOnePending_of_step`,
  Autoresearch/Invariants.lean:616); demo traces dpS0..dpS5 (Autoresearch/Model.lean).
  Severity: medium — corrupts the run ledger the cap and keep-gate count.
- (l) Cross-branch clear (D2). OMP's `handleClear` resolves the session via
  `getActiveSession()` with NO branch filter (index.ts:401-402 +
  storage.ts:287-293; doc "Clearing": "that looks like a defect") — a clear can
  hard-reset to another branch's baseline and close it. µPi fix (planned Go: B1
  `clearAutoresearch`): `ClearAutoresearch` carries the branch and touches only
  that branch's sessions. Lean witness: `AR_BRANCH_SCOPED_CLEAR`
  (Autoresearch/Proofs.lean:619; single-step `clear_preserves_other_sessions`,
  Autoresearch/Invariants.lean:1223, `hasOpenSessionOn_clear_ne` :1202); demo
  traces xbS0..xbS7 (Autoresearch/Model.lean). Severity: high — destructive
  (tree reset to the wrong baseline).
- (m) Unverified keep status (D3). OMP records the agent-chosen status and only
  WARNS on a dirty keep (tools/log-experiment.ts:96 keep path, :154-158
  warn-only metric diff; doc: "records, not gates") — a `keep` is stored even on
  non-zero exit or missing parsed metric. µPi fix (planned Go: B2
  `logExperimentTool`): `logExperimentGuard` rejects `keep` unless the run
  Completed with exit 0 AND a parsed primary metric. Lean witnesses:
  `AR_KEEP_CLEAN` (Autoresearch/Proofs.lean:362; extraction
  `logExperimentGuard_keep_clean`, Autoresearch/Invariants.lean:501) and
  `AR_LOG_ONCE` (Proofs.lean:208) freezing the record; demo traces
  keepS0..keepS9 (Autoresearch/Model.lean). Severity: medium — corrupts the
  results record (best-metric math), not the working tree.

## Researcher-clause incident (Karpathy hardening, slices L1–G5)

- (n) Cram incident class: unsurveyed escalation + blocking question. The
  user's cram test (`~/repos/cram`, "make CRAM pass >= 20% of ARC AGI")
  exposed the missing *researcher* half of the loop: the run plateaued
  in-space, tried two bounded predictors, and stopped with "the mechanism
  class is unreachable" — an escalation with NO directions (no map) — while
  its own pre-registration said "the autoresearch loop EXPECTS mechanism
  edits". The same run then stalled the unattended session on a blocking
  `ask_question`. Two defects in one incident: (1) the stop carried no
  surveyed directions, so the human had to reconstruct the state; (2) the
  blocking question froze an unattended loop (Karpathy `program.md`:
  "NEVER STOP … do NOT pause to ask the human if you should continue").
  µPi guards, by layer:
  - Model: `AR_ESCALATION_SURVEYED` (Autoresearch/Proofs.lean:887) — at
    plateau (`plateauStreak >= plateauThreshold`) an `Escalate` step requires
    non-empty `directions`; the unsurveyed-escalation transition does not
    exist in the modeled relation. `AR_PLATEAU_LEDGER_LOCAL`
    (Proofs.lean:998) keeps the plateau signal LEDGER-LOCAL only (the streak
    changes only via the LogExperiment keep-reset rule, NewSegment resets,
    every other event leaves it fixed; the theorem has no StepStar/non-terminal
    corollary — the manifest disclaims one). Non-termality is witnessed on the
    Go side: `onAutoresearchBeforeSettle` has no plateau branch, pinned by
    `TestAutoresearchBeforeSettleTable/"plateau is not terminal: armed
    continue at plateauStreak >= threshold"` (9dd180a2e) and the fixture
    `autoresearch-plateau-continue-ok` (Model.lean note 16 states the design
    intent).
  - Go: the `escalate` tool is the only sanctioned stop and carries a map
    (summary + directions; `escalateGuard`, autoresearch.go:384 — directions
    are REQUIRED only at plateau, pre-plateau escalations may carry none,
    Correspondence §10.6-6);
    `ask_question` is blocked at the Controller `OnToolCall` layer while the
    mode is on, with a redirect to notes / escalate / `/autoresearch off`
    (`checkAutoresearchAskQuestionToolCall`, autoresearch.go:839; wiring
    extension.go:106) — unattended semantics enforced at the tool layer,
    not hoped for. The researcher doctrine (NEVER STOP, plateau repertoire,
    simplicity criterion, escalate-with-map) is injected into the start
    message and continuation nudge (`autoresearchResearcherClause`,
    autoresearch.go:1070) — prompt content elided from the model (note 15).
  - Fixtures: `autoresearch-escalation-unsurveyed-block` (plateau, empty
    directions → outcome false), `autoresearch-escalation-surveyed-ok`,
    `autoresearch-plateau-continue-ok` (formal/fixtures/).
  - Tests: `TestAutoresearchPlateauEscalation`, `TestAutoresearchEscalateTool`,
    `TestAutoresearchAskQuestionBlock`, `TestAutoresearchResearcherDoctrine`,
    `TestAutoresearchBeforeSettleTable/"plateau is not terminal: armed
    continue at plateauStreak >= threshold"`.
  Severity: high for unattended runs — the incident both wasted the plateau
  (in-space resampling) and deadlocked the session. Correspondence: §10.5
  (tenet mapping), §10.6 (deviations register).
  Source pin: karpathy/autoresearch @ master
  228791fb499afffb54b46200aca536f79142f117 (Correspondence §10.5).
