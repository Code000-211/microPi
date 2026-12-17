# Correspondence Matrix — Lean Model ↔ Go Implementation ↔ Tests

Final integration artifact (T6). Every claim below was verified against the
real source at the cited lines during the T6 anchor sweep (§8); fixed anchors
are marked ✎ with the correction recorded there. Go file line numbers refer
to the tree after the 0.4.16 upstream merge (merge c6d08fdb7 on PiG:
teamwork.go shifted +2/+6, state.go +2; all anchors refreshed and re-verified
against the merged tree, §8).

How to reproduce the machine-checked parts:

```sh
cd formal
lake build                       # exit 0, zero warnings, zero sorry
lake env lean Explore.lean       # BOTH explorations (Teamwork + Swarm), exit 0
```

---

## 0. Acceptance checklist (Sentinel's list, item by item)

1. **Every Go function named in a Lean doc comment maps to a Go test or is
   flagged GAP** — §3 table; GAP rows are explicitly flagged.
2. **Every theorem has a Go counterpart** — §1/§2 matrices map every top-level
   theorem to its Go mechanism; where no Go *test* exists the row carries a
   GAP flag (theorem↔Go-mechanism correspondence holds by construction of the
   model headers; theorem↔Go-test coverage is the stricter item-1 question).
3. **Every BugLedger entry has a Lean witness** — §6 cross-reference; entries
   (a)–(d) are process/harness deviations with no Lean witness, marked N/A.
4. **Every claimed correspondence holds at its cited line** — §8 anchor sweep
   log (every `L\d+` anchor in `formal/**/*.lean`, `BugLedger.md`, and this
   file checked; verdict per anchor).
5. **Every requirement has ≥1 invariant, Go function, test, or explicit GAP
   entry** — the 9 teamwork invariants + `sentinel_blocked_no_step` (§1), the
   6 swarm targets + `SwarmInv` (§2), and the T4 bridges (§4) each carry a Go
   mechanism and either a test or a GAP flag.
6. **Every spec hardening is labeled** — §5 (HARDENING register).
7. **Every deviation is labeled** — §6 register (teamwork + swarm 1–8).
8. **All line anchors verified** — §8.
9. **Zero sorry; build + explore exit 0** — §9.

---

## 1. Teamwork: invariants ↔ Lean ↔ Go ↔ tests

Invariants as defined in `formal/Teamwork/Invariants.lean`; preservation
theorems in `formal/Teamwork/Proofs.lean`. "Coverage class" states whether the
property is (T) Lean proof + Go unit test, (P) Lean proof + code reading only
(**GAP**: no Go test — bounded exploration is the only executable evidence
beyond the proof), or (H) spec hardening (see §5).

| Invariant | Lean theorem(s) | Go mechanism (anchor) | Go test | Coverage |
|---|---|---|---|---|
| NoOrphans (relativized) | `noOrphans_preservation`; witness `orphansIntroducedBetween` (Invariants.lean:56) | `manager.go` runLoop TTL guard L1460 (`HasActiveDescendants` L314-343), Kill cascade L1050-1058/L1019, hub message discard | `TestIdleParentWaitsForActiveDescendants` (guard side); `TestAuditTier2_SubagentsErrorPropagationEmptyTierOneShotKillTreeAndDirtyMerge` (kill tree) | T for the guard; **GAP** for the race/kill/stop orphan paths (BugLedger (f)/(h)/(i)/(j)) — Lean proof + `lake env lean Explore.lean` only |
| UniqueOrchestrator | `uniqueOrchestrator_preservation` | `watchdogTick` (teamwork.go L303) and `teamwork.go startTeamwork` L129-205 (slot assignment) | `TestTeamworkSentinelAndOrchestratorBoard` (workflows_test.go:601) | T |
| NoEarlyIdle | `noEarlyIdle_preservation`, `noEarlyIdle_holds` | `manager.go` runLoop L1454-1489 (idle-TTL branch starts L1457; TTL exit gated by descendants) | `TestIdleParentWaitsForActiveDescendants` | T |
| SentinelIsReadOnly | `sentinelIsReadOnly_preservation` | `teamwork.go checkTeamworkSentinelToolCall` L87-108, blocked set L92-105, `IsSafeReadOnlyBash` L99 | `TestCheckTeamworkSentinelToolCallBlocksWriteStdinAndTTY`; `TestAuditTier2_ReadOnlyGuardBypassVectors` | T |
| sentinel_blocked_no_step (T3) | `sentinel_blocked_no_step` (Proofs.lean:734) | same as SentinelIsReadOnly (blocked tool calls produce no `step`) | same as SentinelIsReadOnly | T |
| ModeExclusivity | `modeExclusivity_preservation` | `state.go deactivateOtherModes` L337-356; `teamwork.go startTeamwork` L137 | — | **GAP** (P): Lean proof + code reading; no direct Go test of mode teardown |
| GateUnanimity | `gateUnanimity_preservation` (Proofs.lean:818) | `teamwork_gates.go` L246-250 (CLEAN⇒auditor well-formedness only) | `TestTeamworkGateLedgerUnanimousThreeRoleGate` | **H** (§5) + T for the well-formedness part only |
| RequirementsCovered | `requirementsCovered_preservation` | none at code level (auditor-LLM prompt only) | — | **H** (§5) + **GAP** |
| DependencySafeDone | `dependencySafeDone_preservation` | (teamwork.go L619 `team_task_update` done-path; dependency guard ~L655-670) | `TestTeamworkOpenTasksVictoryGuardAndIdleNudge` §4 (clean_room_teamwork_swarm_test.go:724-735) | T |
| WatchdogRestartsBounded | `watchdogRestartsBounded_preservation` | `teamwork.go watchdogTick` L303, cap `teamwork.go` L419-438 (`restarts >= maxTeamworkRestarts` L420) | — | **GAP** (P): no Go test of the restart-cap path (the nudge and victory-gating paths of `watchdogTick` ARE directly tested — see §3); and BugLedger (e)/(g-2b) documents that the Go cap is bypassable by repeated Invoke failure (the model proves the *modeled* counter is bounded, not Go's attempt loop) |

## 2. Swarm: targets ↔ Lean ↔ Go ↔ tests

Six targets + `SwarmInv` (`formal/Swarm/Invariants.lean`, preservation in
`formal/Swarm/Proofs.lean`; `SwarmInv_preserved`/`SwarmInv_initial`/
`SwarmInv_reachable`).

| Property | Lean theorem(s) | Go mechanism (anchor) | Go test | Coverage |
|---|---|---|---|---|
| SwarmInv (conjunction) | `SwarmInv_preserved`, `SwarmInv_initial`, `SwarmInv_reachable` | `swarm.go` status enum L44, cap L510, dedup L710-733, finalize gates L854-864 | lifecycle tests below | T via conjuncts |
| SwarmBoundedConcurrency | `SwarmBoundedConcurrency` | `runningCount >= maxConcurrent` guard at `swarm.go` L510 dispatch cap, default `config.go` L22 | `TestSwarmLifecycleBoardAndSynthesis` | T |
| SwarmNoOrphanedUnits | `SwarmNoOrphanedUnits` | `swarm.go` vanished-worker path L451-458, at L535 `SilentParent: true`, stop kill L283-315 | — | **GAP** (P) |
| SwarmFailedUnitsBlockCollect | `SwarmFailedUnitsBlockCollect` | `swarm.go` µPi hardening L861-863 | `TestSwarmCollectHardeningFailedUnitsAndAuditorGate` | T |
| SwarmRetryNoDuplicate | `SwarmRetryNoDuplicate` | `swarm.go` in-place requeue L1064-1077 (same unit id, `Retries = 0`, WorkerID/Error cleared L1071-1072), dup-id rejection L710-733 | `TestSwarmErrorRetryBackoffAndSecondWave` | T |
| SwarmAuditorBeforeSynthesis | `SwarmAuditorBeforeSynthesis` | swarm.go L896-931 auditor (`AuditorEnabled` L896, `InvokeAndWait` L915, REJECTED on `!verdictPassed` L926-929), `goal.go verdictPassed` L687-693 | `TestSwarmCollectHardeningFailedUnitsAndAuditorGate`; `TestBuiltinAuditorRolePermissions`; `TestGoalCompleteRejectsOnVerifierFailAndPromptsAdversarially` | T; **H** caveat: `AuditorEnabled` flag not modeled (deviation 7, §6) |
| SwarmModeExclusivity | `SwarmModeExclusivity` | `swarm.go startSwarm` calls `deactivateOtherModes("swarm")` L228 (teardown, not refusal) | — | **H** (deviation 4 hardens to a blocking guard) + **GAP** (P) |

## 3. Go functions named in Lean doc comments → Go tests (checklist item 1)

| Go function (anchor) | Named in | Go test / GAP |
|---|---|---|
| `checkTeamworkSentinelToolCall` (teamwork.go L87-108) | State/Transition/Explore headers | `TestCheckTeamworkSentinelToolCallBlocksWriteStdinAndTTY` |
| `IsSafeReadOnlyBash` (teamwork.go L99) | Invariants.lean | `TestIsSafeReadOnlyBash` |
| `startTeamwork` (teamwork.go L129-205) | Transition.lean | `TestTeamworkSentinelAndOrchestratorBoard` |
| `nudgeTeamworkOrchestrator` (teamwork.go L234-267) | Transition.lean | `TestTeamworkOpenTasksVictoryGuardAndIdleNudge` |
| `stopTeamwork` (teamwork.go L499-524) | Transition.lean | **GAP** — no direct test |
| `watchdogTick` (teamwork.go L303) | State/Transition headers | direct: `TestTeamworkOpenTasksVictoryGuardAndIdleNudge` (clean_room_teamwork_swarm_test.go:701 nudge path, :749 victory gating); **GAP** (scoped): restart-cap/race paths untested (model-only; BugLedger (e)/(g)) |
| `team_task_create` (teamwork.go L553) hardcodes `pending` at L601 | State.lean | seed path exercised via `TestTeamworkSentinelAndOrchestratorBoard` |
| `team_task_update` (teamwork.go L619; dependency guard ~L655-670) / `updateTaskStatus` L846-867 | State/Transition headers | `TestTeamworkOpenTasksVictoryGuardAndIdleNudge` §4 |
| `team_merge_worktree` (teamwork.go L722; guard `SkipVerify` at teamwork.go L762) | Transition.lean | merge mechanics: `TestWorktreeCreateSquashMergeAndConflict`; tool-level `skip_verify` bypass: e2e `audit_tier2_test.go` executes `skip_verify:true` merges (:1298/:1318/:1774/:2111) but never asserts the bypass property — **GAP** (P) for the bypass itself (BugLedger Note-for-T6) |
| `team_victory_audit` (teamwork_gates.go L338+) | Transition.lean | `TestTeamVictoryAuditOneShotAndReport` |
| `parseVictoryAuditVerdict` | Transition.lean | `TestParseVictoryAuditVerdict` |
| `EvaluateMilestoneGate` / gate-ledger guards (teamwork_gates.go L56-111, L246-250) | State/Invariants | `TestTeamworkGateLedgerUnanimousThreeRoleGate` |
| team_auditor role permissions | Invariants.lean | `TestBuiltinAuditorRolePermissions` |
| `HasActiveDescendants` (manager.go L314-343) | State/Transition headers | `TestIdleParentWaitsForActiveDescendants` |
| `HasRunningDescendants` (manager.go L286-312) | Transition.lean | **GAP** — no direct test |
| `Invoke` (manager.go L379) | Transition.lean | `TestSubagentLifecycleMailboxPersistenceAndLimits` |
| `Kill` / `collectDescendants` (manager.go L1050-1058 / L1019) | BugLedger, Transition.lean | `TestAuditTier2_SubagentsErrorPropagationEmptyTierOneShotKillTreeAndDirtyMerge` |
| runLoop idle-TTL region (manager.go L1454-1489; TTL branch L1457-1462) | Transition.lean races | basic TTL: `TestIdleParentWaitsForActiveDescendants`; race windows: **GAP** (BugLedger (f)/(h)) |
| `SendMessage` terminal refusal (hub.go L110; L188-191 `IsTerminal` refusal branch) | Transition.lean Finding 3 | `TestSubagentHubMailboxAndIdleWakeup` (hub_subagents_test.go:125-127): SendMessage to a killed (terminal) subagent must error — the hub.go L188 `IsTerminal` guard's refusal path |
| `GitRepoRoot` (worktree.go L79) / `CreateWorktreeIn` (worktree.go L95) | BugLedger (d) | `TestWorktreeCreateSquashMergeAndConflict`; silent ErrNotGitRepo fallthrough (manager.go:587-590): **GAP** (BugLedger (d)) |
| `deactivateOtherModes` (state.go L337-356) | Swarm/Teamwork headers | no direct teardown assertion — `TestReenterPlanPreservesExternalDiskEdits` calls it incidentally (clean_room_teamwork_swarm_test.go:396, plan-mode setup, no teardown assertion); **GAP** (P) for the mode-teardown property |
| `verdictPassed` (goal.go L687-693) | Swarm headers | `TestGoalCompleteRejectsOnVerifierFailAndPromptsAdversarially` |
| `countSwarmUnits` (swarm.go L160) | Swarm headers | `TestSwarmSnapshotAndUIActions` |
| `onSwarmBeforeSettle` (swarm.go L84-128) | Swarm headers | `TestSwarmBeforeSettleContinuationGuard` |
| `startSwarm` (swarm.go L227-258) | Swarm headers | `TestSwarmLifecycleBoardAndSynthesis` |
| `stopSwarm` (swarm.go L283-315) | Swarm headers | **GAP** — no direct test |
| `ensureSwarmSchedulerRunning` (swarm.go L317-377) | Swarm headers | indirect via `TestSwarmLifecycleBoardAndSynthesis` |
| `swarmTick` (swarm.go L384-612) | Swarm headers | `TestSwarmLifecycleBoardAndSynthesis` |
| `failOrRetryUnit` (swarm.go L425-446) | Swarm headers | `TestSwarmErrorRetryBackoffAndSecondWave` |
| `retrySwarmUnits` (swarm.go L1030-1100) | Swarm headers | `TestSwarmErrorRetryBackoffAndSecondWave` (second wave) |
| `swarmDispatchTool` (swarm.go L641-780) | Swarm headers | `TestSwarmLifecycleBoardAndSynthesis`; intra-batch dup rejection: **GAP** |
| `swarmCollectTool` (swarm.go L810-970) | Swarm headers | `TestSwarmCollectHardeningFailedUnitsAndAuditorGate` |
| `registerSwarmCommand` (swarm.go L973-1026) | Swarm headers | **GAP** — command routing untested |
| `EffectiveMaxRetries` (config.go L67-68) / constants `DefaultSwarmMaxConcurrent` (config.go L22), `DefaultSwarmMaxRetries` (config.go L24), `AuditorEnabled` (config.go L78-84) | Swarm headers | `TestSwarmConfigMaxRetries` |
| swarm board tools | Swarm headers | `TestSharedAgentBoardTeamworkAndSwarm` |

## 4. T4/T5 bridges

| Item | Location | Go counterpart |
|---|---|---|
| `orphansIntroducedBetween` (transition-agnostic orphan witness) | Teamwork/Invariants.lean:56 | Catalogued by `Explore.lean` on every proved edge; EVIDENCE only — never a completeness claim (BugLedger header, N18/N20) |
| `successors_sound` (Teamwork) | Teamwork/Explore.lean:415 | Model-soundness bridge: the BFS walks only edges `decide`-proved to be genuine `step` transitions; no Go runtime counterpart (it constrains the explorer, not Go) |
| `successors_sound` (Swarm) | Swarm/Explore.lean:183 | same pattern as the Teamwork bridge |

## 5. Spec hardening register (NOT Go code-level guarantees — N11)

| Hardening | Where | Reality in Go |
|---|---|---|
| `GateUnanimity` (unanimous 3-role CLEAN gate) | Transition.lean guard; Invariants.lean:162 | Prompt-level rule; code enforces only CLEAN⇒auditor well-formedness (teamwork_gates.go L246-250) and ledger shape |
| `RequirementsCovered` (victory ⇒ all requirements covered) | Transition.lean victoryGuard; Invariants.lean:136 | Auditor-LLM prompt instructions only; no code-level coverage check; `victoryConfirmed` follows the LLM's conclusion |
| `mergeGuard` unanimity conjunct | Transition.lean:230 | `skip_verify: true` (teamwork.go L734-762) bypasses the verifier gate — BugLedger Note-for-T6 paragraph (entry (c) is the separate, anchor-free checkout-placement deviation) |
| Swarm auditor before synthesis | Swarm/Invariants.lean | `AuditorEnabled` config flag (swarm.go L896) not modeled; when disabled Go skips the auditor entirely (deviation 7) |
| `startSwarmGuard` blocking mode check | Swarm/Model.lean | Go *tears down* the other mode (swarm.go L228) instead of refusing (deviation 4) |

## 6. Deviation register

### Teamwork model deviations (per Model headers)

1. The three documented GO races (Spawn-vs-TTL, Kill-then-Invoke,
   message-at-boundary drain) are modeled as explicit interleaving events
   (`SpawnVsTtlRace`, `WatchdogTick .Restart` — `WatchdogOutcome` {Nudge,
   Restart, Stop} at Transition.lean:57-61/108, with the Kill-then-Invoke
   outcome witnesses `restartSuccess`/`restartFailure`/`restartDeactivated` —
   `DrainBoundaryMessage`); each is `decide`-proved a genuine `step` — they
   are not extra behavior.
2. `swarmActive` is an inert field in the teamwork-only model (kept for T5;
   never set true in any teamwork trace — State.lean note).
3. Nonexistent-dependency quirk: `taskUpdateGuard` ignores references to tasks
   that do not exist (mirrors Go's loop over existing tasks).
4. The explorer is an under-approximation A1–A4 (finite ground instance,
   bounded depth/cap, reduced event surface, no worktree registration — A3
   makes `mergeGuard` vacuous); soundness is carried by `successors_sound`.

Post-0.4.16 note (bash_chain, merged upstream after T6): the `bash_chain` tool
joins the sentinel-guarded and child-worker tool surfaces. The sentinel guard
blocks it via `checkBashChainReadOnly` (bash_chain.go), which gates every step
command and `on_fail` command through the same `IsSafeReadOnlyBash` predicate;
`/teamwork` and `/swarm` child workers register it alongside the board tools.
`SentinelIsReadOnly` / `sentinel_blocked_no_step` are unaffected: the model's
`ToolCall` enum is a reduced surface and the `.MutatingBash` variant covers
bash_chain with mutating steps (a blocked bash_chain admits no `step`, as for
every blocked call). The new background Lean checker
(`internal/codingagent/checks/lean_checker.go`) and the TUI pig widget
(`coding/workflows/pig_widget.go`) have no protocol impact.

### Swarm deviations 1–8 (Swarm/Model.lean header, verbatim register)

1. STATUS SET — `Retired` from the task design not modeled (dead constructor).
2. RETRY — in-place requeue of the SAME unit id, Go-faithful (swarm.go L1064-1077).
3. AUDITOR VERDICT is run-level, cleared on every unit mutation (N29).
4. MODE EXCLUSIVITY — model hardens Go's teardown to a blocking guard (**H**).
5. ELIDED temporal/plumbing fields (ticker, backoff map, transcripts, ids
   sanitization, B3 dispatch race).
6. Teamwork delegation — workers live in the inherited `Teamwork.Model.State`.
7. AUDITOR ENABLED flag not modeled (**H** caveat on SwarmAuditorBeforeSynthesis).
8. DISPATCH INVOKE FAILURE — dispatch-time `mgr.Invoke` failure branch omitted
   (under-approximation; the model's relation is strictly smaller than Go's;
   `UnitFinish .WorkerError` models only post-start failures — wording made
   precise in T6 per N41).

## 7. BugLedger cross-reference (checklist item 3)

| Entry | Lean witness |
|---|---|
| (a) harness worktree gap | N/A — process deviation, no model content |
| (b) false completion claim | N/A — process deviation; motivates the victory-audit gate modeled by GateUnanimity |
| (c) checkout-placement deviation | N/A — process deviation |
| (d) CreateWorktreeIn CWD root cause | N/A for Lean (workspace creation not modeled); Go anchors verified in §8 |
| (e) watchdog cap bypass | `race2S4`/`race2S5`/`race2S6` (Transition.lean) + `watchdogRestartsBounded_preservation` (bounded *counter*, Go attempt-loop unbounded) |
| (f) Race 1 Spawn-vs-TTL orphan | `race1S0..race1S2` + `noOrphans_preservation` + `orphansIntroducedBetween` |
| (g) Race 2 kill-then-Invoke (3 outcomes) | `race2S4`/`race2S5`/`race2S6` |
| (h) Race 3 message-at-boundary drain | `race3S0..race3S2` + `orphanedMessages` |
| (i) kill-with-pending-inbox orphan | `killOrphanS0..killOrphanS3` |
| (j) stop-with-pending-inbox orphan | `stopOrphanS0..stopOrphanS3` |

Severity note: (e) medium vs (g-2b) high for the same cap-bypass mechanism is
reconciled inside BugLedger entry (e) (transient window vs unbounded-loop
facet; (g-2b) high governs) per N44.

## 8. Anchor sweep log (checklist items 4/8)

Verdicts: ✔ verified as cited · ✎ fixed (old → new) · ⚑ historical note.
All Go anchors re-verified line-by-line against source in the T6 worktree.
0.4.16 merge refresh (merge c6d08fdb7): teamwork.go shifted +2 (old L47-99) /
+6 (old L≥100), state.go +2; every teamwork.go/state.go anchor in this file
and the Lean doc comments was updated and re-verified against the merged tree
(historical old values recorded below stay as cited).

### coding/workflows/teamwork.go
- L17-23 (sentinel prompt), L25 (maxTeamworkRestarts), L87-108
  (checkTeamworkSentinelToolCall), L92-105 (blocked set), L137-203 (startTeamwork
  success), L303 (watchdogTick), L313-316 (stop branch), L352-361 (victory
  stop), L419-438 (cap), L420, L443 (Kill), L446-453 (Invoke), L456-459
  (stillActive/Restarts++), L459, L466-468 (!stillActive), L499-523/524
  (stopTeamwork), L516 (mgr.Kill(orchID)), L601 (Status: "pending"), L627
  (status enum), L655-670 (dependency guard), L722 (makeTeamMergeWorktreeTool),
  L762 (`if !input.SkipVerify {`) — ✔ (L762 KEPT per N45/N46 — mislabel fix
  per N50: the anchor lives in BugLedger's Note-for-T6 paragraph, not entry (c),
  which is the anchor-free checkout-placement deviation; N40's L728 was the
  JSON-schema line only)
- ✎ State.lean: "L86-90" → L81-85 (isTeamworkActive); "startTeamwork L139" → L137
  (deactivateOtherModes call)
- ✎ State.lean: "team_task_update enum, L560" → L627 (status enum; L560 is the
  create-schema title)
- ✎ State.lean:256 + Transition.lean:205: "L583-597" → ~L655-670 (N30/N33)
- ✎ Transition.lean:220: "L640+" → L722 (N30/N33)
- ✎ Transition.lean:226 + Invariants.lean: "L728" → L762 (effective bypass guard)
- ✎ Transition.lean:237: "L330+" → L338+ (makeTeamVictoryAuditTool)
- ✎ Transition.lean:368: "L704-724" → ~L846-867 (updateTaskStatus; N30/N33)
- ✎ Transition.lean:378: "L420-433" → ~L464-475 (victoryConfirmed at L469)
- ✎ Transition.lean:384: "L263-296" → L234-267 (nudgeTeamworkOrchestrator)
- ✎ Transition.lean:442: "L~470-500" → L499-524 (stopTeamwork)
- ✎ BugLedger (g-2a) + anchor list: "L439-445" → L446-453 (Invoke call; N44 M5)

### coding/workflows/teamwork_gates.go
- L23-33, L23-43 (verdict/evaluation types), L56-111 (EvaluateMilestoneGate;
  ✎ was cited L52-105, N50 — def L56, ends L111 incl. the Passed computation),
  L246-250 (CLEAN⇒auditor), L339 — ✔
- ⚑ L420-433 was cited for "victory confirmed"; actual confirmation block is
  ~L464-475 — fixed in Transition.lean:378 (above)

### coding/subagents/manager.go
- L286 (HasRunningDescendants def; ✎ was cited L285, N50 — L285 is its doc
  comment), L314-343/L316 (HasActiveDescendants), L379
  (Invoke), L585 (CreateWorktreeIn w/ session CWD), L587-590 (silent
  ErrNotGitRepo), L1019/L1054 (collectDescendants), L1050-1058 (Kill),
  L1071-1112 (Preserve/ClearWorktree), L1313 (runLoop), L1354 (instance
  removal), L1457-1462 (idle-TTL branch; ✎ was cited L1455-1462, N50 — L1455
  is `case <-ctx.Done():`), L1460, L1455-1475, L1476-1488 (inbox wake) — ✔
- ✎ Transition.lean (×3) + State.lean: "L1352" → L1354 (removal line)
- ✎ Transition.lean (×6) + BugLedger (h): "L1464-1473" → L1464-1474; BugLedger
  (h) "default: return at L1473" → "`default:` at L1473, `return` at L1474"
  (N44 M5 off-by-one)

### coding/subagents/worktree.go, internal/codingagent/jobs/hub.go
- worktree.go L82, L96-99, L104-120 (BugLedger (d) body anchors) — ✔; defs are
  GitRepoRoot L79 / CreateWorktreeIn L95 (§3 pairing fixed per N50)
- hub.go L176-192 (SendMessage guard region) — ✔
- ✎ Transition.lean:755: "L190-191" → L188-191 (terminal check at L188, refusal
  return at L191)

### coding/workflows/state.go, goal.go, config.go, desktop_facade.go
- state.go L337-356 (deactivateOtherModes) — ✎ (was L335-353; function ends
  L356, N50)
- goal.go L687, L687-693 (verdictPassed) — ✎ (was L687-694; function ends L693,
  N50)
- config.go L22 (DefaultSwarmMaxConcurrent=6), L24 (DefaultSwarmMaxRetries=1),
  L78-84 (AuditorEnabled default true) — ✔
- desktop_facade.go L200-204 (PlanStepSnapshot has no DependsOn field) — ✔

### coding/workflows/swarm.go
- L33 (backoff), L44 (status enum), L50 (Retries), L60-61 (MaxConcurrent/
  MaxRetries), L79 (maxSwarmSettleNudges), L84-128 (onSwarmBeforeSettle), L95,
  L160, L227-258 (startSwarm; L228 deactivate, L232-233 default cap, L239
  activeMode, L239-246 board init), L283-315 (stopSwarm; L293 Active=false,
  L297 activeMode=""), L317-377 (scheduler), L384-612 (swarmTick; L402-405,
  L408, L425-446 failOrRetryUnit; L426/L429/L432/L438, L447-504 reconcile;
  L451-458 vanished; L462-475 error-StateDetail; L481 done; L493 Kill;
  L496-502 failed→failOrRetry; L506-560 dispatch; L510 cap; L514 pending-only;
  L537-540 Invoke-error; L543-548 stillActive; L550-551 status/WorkerID;
  L556 Error clear; L563-597 merge; L591 allDrained), L641-780
  (swarmDispatchTool; L696 active-session, L710-733 dedup, L712-719/L719-727
  validation, L762-764 append), L810-970 (swarmCollectTool; L854-864 gates,
  L856/L859/L861-863, L895-896 auditor, L915, L926-929, L932-951 finalize,
  L944/L948), L1030-1100 (retrySwarmUnits; L1036/L1040 failed-only, L1045-1052
  needDeactivate, L1064-1077 requeue incl. L1071-1072 clears, L1079-1083
  reactivate) — ✔
- ✎ Swarm/Model.lean:263: register-route "L1015" → L1019-1020 (default →
  startSwarm); :293 "L1023-1026" → L1010-1011 (retry-failed); :316 "L1017-1019"
  → L986-987 (stop)
- ✎ Swarm/Model.lean:169-170: WorkerID "L457/L550-551" → L551 (single
  assignment site); manual-retry clear "L1072" → L1071; "RETAINED on
  done/failed" → retained on done only (hard-fail clears at L438)
- ✎ Swarm/Model.lean:93/:461: "SilentParent, L556" → L535
- ✎ Swarm/Explore.lean:40: "mgr.Invoke L550-556" → L528-536
- ✎ Swarm/Model.lean deviation 8: "L536-539" → L537-540 (error branch) and
  precision rewrite (N41)

### formal/*.lean internal anchors
- Teamwork/Explore.lean:747 "depth 4" ✎ → "depth 6 / 20000 states" (main
  search `maxDepth := 6`, `maxStates := 20000`; N44)
- Invariants.lean:150 PASS-then-REJECT BFS check ✎ → honest GAP note (not
  implemented by T4 explorer; vacuous under A3; open follow-up; N44 minor)
- Swarm/Explore.lean:6/:281 run command ✎ → `cd formal && lake env lean
  Swarm/Explore.lean` (N39 — the old command double-prefixed `formal/`)
- Swarm/Explore.lean bfsReachable docstring ✎ → now states both bounds and the
  truncation contract (N41)
- All remaining `L\d+` anchors in formal/**/*.lean, BugLedger.md, and this file:
  swept; none left unverified.

### M6 iter-2 corrections (N50 challenger findings, N53 addendum)
- ✎ §1 GateUnanimity row: the phantom preservation-theorem name it cited (existed
  only in this file, nowhere in formal/) removed; the real theorem
  `gateUnanimity_preservation` (Proofs.lean:818) is cited (N50 M1).
- ✎ §6 teamwork deviation 1: three phantom Kill-then-Invoke event constructor
  names replaced by the real model surface — `WatchdogTick` with
  `WatchdogOutcome` {Nudge, Restart, Stop} (Transition.lean:57-61/108) and the
  restart outcome witnesses (N50 M2).
- ✎ §1 sentinel row: `sentinel_blocked_no_step` anchor Proofs.lean:110 → 734
  (N50 M3).
- ✎ §3 watchdogTick row: false GAP reclassified — direct tests exist at
  clean_room_teamwork_swarm_test.go:701/:749; GAP now scoped to the
  restart-cap/race paths (§1 WatchdogRestartsBounded row scoped likewise)
  (N50 M4).
- ✎ §3 SendMessage row: false GAP reclassified —
  hub_subagents_test.go:125-127 asserts the terminal-refusal error
  (N50 M5).
- ✎ §3/§5/§8/§9: BugLedger (c) mislabel fixed — teamwork.go L762 lives in the Note-for-T6
  paragraph; entry (c) is the anchor-free checkout-placement deviation
  (N50 minor).
- ✎ §3 worktree.go pairing: GitRepoRoot L79 / CreateWorktreeIn L95 (N50 minor).
- ✎ manager.go idle-TTL branch anchors: L1455-1462 → L1457-1462 in §1/§3/§8 and BugLedger
  (f) (N50 minor).
- ✎ teamwork_gates.go EvaluateMilestoneGate: L52-105 → L56-111 (§3/§8, N50 minor).
- ✎ incidental coverage acknowledged: deactivateOtherModes
  (clean_room_teamwork_swarm_test.go:396) and e2e skip_verify:true merges
  (audit_tier2_test.go:1298 et al.) — GAPs kept but scoped to the unasserted
  properties (N50 minor).
- ✎ off-by-one ranges: verdictPassed goal.go L687-693, HasRunningDescendants
  manager.go L286-312, deactivateOtherModes state.go L335-354 → L337-356 (N50 minor; 0.4.16 refresh) — same stale values also fixed in
  the Lean doc comments that cite them (comment-only): Swarm/Model.lean:44/46/
  164/193/735, Swarm/Proofs.lean:24/525, Teamwork/Model/State.lean:235/267.
- ✎ N53: formal/Teamwork/Proofs.lean and Invariants.lean doc comments no longer
  claim "Go can never create an already-Done task" — reworded per N35
  (team_task_create hardcodes pending at teamwork.go L601; only the /teamwork
  seed path L144-155 can carry Done, and seeded tasks are dep-free:
  PlanStepSnapshot has no DependsOn, desktop_facade.go:200-204). Comment-only;
  no theorem statement touched.

## 9. Verification (checklist item 9)

- `grep -rn sorry formal --include=*.lean` → empty.
- `cd formal && rm -rf .lake && lake build` → exit 0, zero warnings.
- `cd formal && timeout 280 lake exe explore` → exit 0 (Teamwork exploration:
  bounded BFS + trace-verification pass; Swarm exploration: `Swarm run` line in
  the root driver; both print PASS and exit 0).
- BugLedger.md: every Go anchor line-by-line verified (§8); the Note-for-T6
  paragraph keeps teamwork.go L762 (N45/N46; N50 mislabel fix — entry (c) is the
  anchor-free checkout-placement deviation). No absolute "Go can never create
  an already-Done task" claim remains anywhere in formal/ (N53: the
  Proofs.lean/Invariants.lean doc comments were reworded per N35 —
  team_task_create hardcodes `pending` at teamwork.go L601; only the /teamwork
  seed path L144-155 can carry Done, and seeded tasks are dep-free since
  PlanStepSnapshot has no DependsOn field, desktop_facade.go:200-204).
- All M6 iter-2 corrected anchors (§8 iter-2 block) re-verified against source
  before commit.

## 11. Hub ('Hardened wait'): wait/scoped-wait/claim ↔ Lean ↔ Go ↔ tests

The background-job hub model: `formal/Hub/State.lean` (jobs, waiters, hub
messages) and `formal/Hub/Transition.lean` (guards/effects, `step`,
preservation theorems); bounded BFS explorer in `formal/Hub/Explore.lean`
(`Hub.Explore.run`, invoked by `lake exe explore`). Model semantics are the
as-built Go on current main; the root ownership token `""` and the hub address
`"root"` are kept distinct (State.lean header). Fixtures:
`fixtures/hub-{incident-post-fix,bug-a,bug-b,f5-reporter-blocked}.csexp`;
the pre-fix counterexample (root reporter steals a scoped waiter's entry when
the guard is keyed only on root waiters) is documented in Transition.lean and
was the motivation for F5 (board N10).

| Property (spec ID) | Lean theorem(s) | Go mechanism (anchor) | Go test | Coverage |
|---|---|---|---|---|
| WaitWellDefined (HU-WAIT-WELL-DEFINED, P1) | `Hub.waitWellDefined_preservation`; binder `Hub.waitBeginBinds` (non-empty scope, positive dur, events bound, scope copied F3) | `wait.go` `WaitTool.Execute` P1 gate + `computeWaitScope` (wait.go:401); `jobs.go` `Manager.WaitAndTakeUnreportedScoped` (jobs.go:626) single-lock claim+register | `TestHubSpecWaitScopedBindingPreserved` (wait_spec_test.go, claim-bearing, scanned pkg); behavioral: `TestWaitScopeIncidentSub8WaitsOnSub7Job`; `TestWaitScopeEmptyReturnsImmediately` (wait_scope_micropi_test.go); `TestWaiterScopeCopiedAtRegistration` (scoped_claim_fixes_test.go) | T |
| InterruptCoverage (HU-INTERRUPT-COVERAGE, P2) | `Hub.interruptCoverage_preservation` (UserInput(to a) / AgentMessage(to a) / EndJob(j) with j owned or watched by a ⇒ parked `a` woken or claimable) | `jobs.go` `Manager.WakeAgent` (jobs.go:750); `hub.go` `Manager.SendMessage` audience wakes (hub.go:104); `interactive_transcript.go` `InteractiveMode.wakeUserInput` (:848) | `TestHubSpecInterruptCoverageWakesAudience` (wait_spec_test.go, claim-bearing, scanned pkg); behavioral: `TestScopedWaiterWokenByAudienceEvents`, `TestScopedWakeTargeting` (scoped_wait_test.go); `TestUserSteerWakesParkedWait` (interactive_user_input_wake_test.go); `TestChildTurnReportWakesSubagentParentScopedWait` (wait_report_path_test.go); `TestSubagentHubMailboxAndIdleWakeup` (hub_subagents_test.go) | T |
| NoScopedSteal (HU-NO-SCOPED-STEAL, P3 + F5) | `Hub.noScopedSteal_preservation`; corollary `Hub.noScopedSteal_entry_survives`; F5 block lemma `Hub.reporterBlocked_of_parkedWaiterOfScoped` | `jobs.go` `Manager.takeUnreportedIfNoWaiters` (jobs.go:563) F5 any-parked-waiter block; `JobReporter.report` (jobs.go:966) | `TestHubSpecNoScopedStealReporterBlocked` (wait_spec_test.go, claim-bearing, scanned pkg); behavioral: `TestScopedTakeAudience` (scoped_wait_test.go); `TestClaimAddressedIndependentOfReportGate`, `TestSendMessageDeliverErrorRollsBackAddressed` (scoped_claim_fixes_test.go); `TestWaitAndTakeUnreportedNoJobReporterTheftRace` (jobs_test.go) | T |
| Explorer soundness (HU-SUCC-SOUND) | `Hub.Explore.successors_sound` (explored edges ⊆ `Hub.step`); incident/BugA/BugB trace re-reachability | bounded hub exploration (`formal/Hub/Explore.lean`, `lake exe explore`) | — | **GAP** (P): model-level witness, mirrors TW-SUCC-SOUND/SW-SUCC-SOUND |

F5 encoding note: the claim guard for the root reporter (`Claim ""`) is
`!reporterBlockedB s`, keyed on ANY parked waiter — including scoped subagent
waiters whose audience excludes the report. Without that conjunct the property
would over-claim (root would claim hub-wide and strip a scoped waiter's
entry); the pre-fix counterexample in Transition.lean shows the guard returning
false (steal allowed) versus the as-built true (blocked). Per-instance ladder
keying (board N13) is collapsed into the per-call `dur` parameter, as
documented in State.lean.

Scope note (challenger finding 6, board N25): two Go wake/retention paths are
OUTSIDE the modeled surface. (1) `notifyParent` (hub.go:65) — a subagent turn
report waking its parent's audience — is not a modeled event; the model's
`EndJob` covers job completion, and the parent-report wake is covered
behaviorally by `TestChildTurnReportWakesSubagentParentScopedWait` (the
addressed-message path of `SendMessage` IS modeled, as Bug B). (2) prune and
retention (F4: maxEndedJobs/maxHubMessages caps, addressed-entry retention in
`pruneLocked`) — the model has no caps; every explored state is finite by the
bounded BFS instance, and cap-driven eviction is not represented.

Fixtures pin the four behavioral claims through the real Lean model functions
(`lake build Fixtures` + `lake exe spec-oracle --check`): the post-fix incident
(sub8 woken, bg2 terminal), Bug A (UserInput wakes a parked root wait), Bug B
(addressed hub message wakes + claimable entry), and the F5 block (root claim
blocked while a scoped waiter is parked).