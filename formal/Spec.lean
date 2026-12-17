/-
Spec coverage registry (spec-coverage enforcement, slice S1).

`specItems` is the authoritative inventory of spec-level declarations: each
item names an EXISTING theorem (by fully-qualified Lean name), the Go
mechanism that implements the property, the Go tests that exercise it, and
the coverage status. It is seeded 1:1 from the §1/§2 rows of
`formal/Correspondence.md` so matrix and manifest agree at birth. IDs are
reconciled with the S2 marker list (board note N2).

Theorem files are deliberately NOT edited here: every `formal/**/*.lean`
line number (and the ~25 internal Lean-line anchors cited in
Correspondence.md) stays stable. All additions live in this file and
`SpecManifest.lean`.

Invariants enforced by `lake exe spec-manifest` (SpecManifest.lean):
- every `leanName` resolves in the Lean environment to a theorem;
- the registry covers the hard-coded spec-surface list exactly (both
  directions), and any new `*_preservation` theorem under `Teamwork`/`Swarm`
  that is not registered fails the build;
- `gap` / `hardeningOnly` items carry a non-empty `reason`;
- IDs are unique.

Note: `tests` entries name test funcs only in `coding/workflows`,
`coding/subagents`, or `coding` root (the packages S2's coverage test
scans); tests/e2e funcs are deliberately not referenced.
-/

/-- Coverage status of a spec-level item.

- `covered`: Lean proof + Go unit test (`T` rows in Correspondence.md).
- `gap`: Lean proof only, no Go test (`P` rows); a non-empty `reason` is
  mandatory (e.g. the BugLedger race paths).
- `hardeningOnly`: spec hardening (`H` rows) or a model-level witness with
  no direct Go guarantee by design; a non-empty `reason` is mandatory. -/
inductive SpecStatus
  | covered
  | gap
  | hardeningOnly
  deriving BEq, Repr

structure SpecItem where
  /-- Stable spec ID, `TW-<NAME>` (teamwork), `SW-<NAME>` (swarm),
  `HU-<NAME>` (background-job hub) or `AR-<NAME>` (autoresearch). Go tests
  reference it via `// spec: <ID>` doc-comment markers. -/
  id : String
  /-- Fully-qualified name of the existing Lean theorem. -/
  leanName : Lean.Name
  /-- Go mechanism implementing the property (`function (file)` form). -/
  go : String
  /-- Go test functions exercising the property (empty for gap/witness rows). -/
  tests : List String
  status : SpecStatus
  /-- Mandatory for `gap` and `hardeningOnly`; optional context otherwise. -/
  reason : Option String := none

/-! ## Registry — seeded 1:1 from Correspondence.md §1 (teamwork), §2 (swarm),
-- §10 (autoresearch; Phase 2 pending, all AR rows are gaps) and §11 (hub).

Formatting note: each instance's opening brace stays on the same line as the
list delimiter — Lean 4.37's parser mishandles a multi-line `{ ... }`
instance that starts on a fresh line inside a list/array literal. -/

def specItems : List SpecItem :=
  -- §1 teamwork invariants: the 9 preservation theorems + sentinel_blocked_no_step
  [ { id := "TW-NO-ORPHANS"
      leanName := `Teamwork.Model.noOrphans_preservation
      go := "HasActiveDescendants TTL guard + Kill cascade (coding/subagents/manager.go)"
      tests := ["TestIdleParentWaitsForActiveDescendants"]
      status := .gap
      reason := "race/kill/stop orphan paths GAP - BugLedger (f)/(h)/(i)/(j), model-only evidence; the TTL-guard path is Go-tested" }
  , { id := "TW-UNIQUE-ORCH"
      leanName := `Teamwork.Model.uniqueOrchestrator_preservation
      go := "startTeamwork slot assignment + watchdogTick (coding/workflows/teamwork.go)"
      tests := ["TestTeamworkSentinelAndOrchestratorBoard"]
      status := .covered }
  , { id := "TW-NO-EARLY-IDLE"
      leanName := `Teamwork.Model.noEarlyIdle_preservation
      go := "runLoop idle-TTL branch gated by descendants (coding/subagents/manager.go)"
      tests := ["TestIdleParentWaitsForActiveDescendants"]
      status := .covered }
  , { id := "TW-SENTINEL-READ-ONLY"
      leanName := `Teamwork.Model.sentinelIsReadOnly_preservation
      go := "checkTeamworkSentinelToolCall + IsSafeReadOnlyBash (coding/workflows/teamwork.go)"
      tests := ["TestCheckTeamworkSentinelToolCallBlocksWriteStdinAndTTY"]
      status := .covered }
  , { id := "TW-SENTINEL-BLOCKED-NO-STEP"
      leanName := `Teamwork.Model.sentinel_blocked_no_step
      go := "blocked tool calls produce no step (coding/workflows/teamwork.go)"
      tests := ["TestCheckTeamworkSentinelToolCallBlocksWriteStdinAndTTY"]
      status := .covered }
  , { id := "TW-MODE-EXCLUSIVITY"
      leanName := `Teamwork.Model.modeExclusivity_preservation
      go := "deactivateOtherModes (coding/workflows/state.go)"
      tests := []
      status := .gap
      reason := "no direct Go test of mode teardown; Lean proof + code reading only (P)" }
  , { id := "TW-GATE-UNANIMITY"
      leanName := `Teamwork.Model.gateUnanimity_preservation
      go := "CLEAN verdict asserts auditor well-formedness only (coding/workflows/teamwork_gates.go)"
      tests := ["TestTeamworkGateLedgerUnanimousThreeRoleGate"]
      status := .hardeningOnly
      reason := "merge-unanimity is not enforced in Go; CLEAN only asserts auditor well-formedness (Correspondence.md section 5, H)" }
  , { id := "TW-REQUIREMENTS-COVERED"
      leanName := `Teamwork.Model.requirementsCovered_preservation
      go := "auditor-LLM prompt only; no code-level mechanism"
      tests := []
      status := .gap
      reason := "no Go mechanism or test; requirements coverage is auditor-prompt level (section 5 H + GAP)" }
  , { id := "TW-DEPENDENCY-SAFE-DONE"
      leanName := `Teamwork.Model.dependencySafeDone_preservation
      go := "team_task_update dependency guard (coding/workflows/teamwork.go)"
      tests := ["TestTeamworkOpenTasksVictoryGuardAndIdleNudge"]
      status := .covered }
  , { id := "TW-WATCHDOG-RESTARTS-BOUNDED"
      leanName := `Teamwork.Model.watchdogRestartsBounded_preservation
      go := "watchdogTick restart cap (coding/workflows/teamwork.go)"
      tests := []
      status := .gap
      reason := "no Go test of the restart-cap path; BugLedger (e)/(g-2b): the Go cap is bypassable by repeated Invoke failure" }
  -- key witnesses (bounded-explorer soundness bridges + decision bridge)
  , { id := "TW-SUCC-SOUND"
      leanName := `Teamwork.Explore.successors_sound
      go := "bounded explorer soundness bridge (formal/Teamwork/Explore.lean, lake exe explore)"
      tests := []
      status := .gap
      reason := "model-level witness: explored edges are step edges; no Go counterpart by design" }
  , { id := "TW-ORPHANS-B-IFF"
      leanName := `Teamwork.Explore.orphansIntroducedBetweenB_iff
      go := "decidable bridge for NoOrphans race-path evidence (formal/Teamwork/Explore.lean)"
      tests := []
      status := .gap
      reason := "witness bridging the Bool check to the Prop for model-only race-path evidence; no Go counterpart" }
  , { id := "SW-SUCC-SOUND"
      leanName := `Swarm.successors_sound
      go := "bounded explorer soundness bridge (formal/Swarm/Explore.lean, lake exe explore)"
      tests := []
      status := .gap
      reason := "model-level witness: explored edges are step edges; no Go counterpart by design" }
  -- §2 swarm: SwarmInv-level claims + the 6 targets
  , { id := "SW-SWARM-INV"
      leanName := `Swarm.SwarmInv_preserved
      go := "status enum, dispatch cap, dedup, finalize gates (coding/workflows/swarm.go)"
      tests := ["TestSwarmLifecycleBoardAndSynthesis", "TestSwarmErrorRetryBackoffAndSecondWave",
        "TestSwarmCollectHardeningFailedUnitsAndAuditorGate"]
      status := .covered
      reason := "T via conjuncts: each SwarmInv conjunct carries its own Go tests; SwarmInv_initial/reachable stay untagged model-only claims" }
  , { id := "SW-BOUNDED-CONCURRENCY"
      leanName := `Swarm.SwarmBoundedConcurrency
      go := "dispatch cap runningCount >= maxConcurrent (coding/workflows/swarm.go)"
      tests := ["TestSwarmLifecycleBoardAndSynthesis"]
      status := .covered }
  , { id := "SW-NO-ORPHANED-UNITS"
      leanName := `Swarm.SwarmNoOrphanedUnits
      go := "vanished-worker path + stop kill (coding/workflows/swarm.go)"
      tests := []
      status := .gap
      reason := "no Go test of the vanished-worker / stop-kill paths (P)" }
  , { id := "SW-FAILED-UNITS-BLOCK-COLLECT"
      leanName := `Swarm.SwarmFailedUnitsBlockCollect
      go := "failed-units collect hardening (coding/workflows/swarm.go)"
      tests := ["TestSwarmCollectHardeningFailedUnitsAndAuditorGate"]
      status := .covered }
  , { id := "SW-RETRY-NO-DUPLICATE"
      leanName := `Swarm.SwarmRetryNoDuplicate
      go := "in-place requeue + dup-id rejection (coding/workflows/swarm.go)"
      tests := ["TestSwarmErrorRetryBackoffAndSecondWave"]
      status := .covered }
  , { id := "SW-AUDITOR-BEFORE-SYNTH"
      leanName := `Swarm.SwarmAuditorBeforeSynthesis
      go := "auditor gate before SynthesizeSwarm (coding/workflows/swarm.go)"
      tests := ["TestSwarmCollectHardeningFailedUnitsAndAuditorGate",
        "TestBuiltinAuditorRolePermissions",
        "TestGoalCompleteRejectsOnVerifierFailAndPromptsAdversarially"]
      status := .covered
      reason := "H caveat: the AuditorEnabled flag is not modeled (Correspondence.md section 6, deviation 7)" }
  , { id := "SW-MODE-EXCLUSIVITY"
      leanName := `Swarm.SwarmModeExclusivity
      go := "startSwarm deactivateOtherModes teardown (coding/workflows/swarm.go)"
      tests := []
      status := .gap
      reason := "teardown not refusal (deviation 4, section 5 H); no Go test of mode exclusivity (P)" }
  -- §11 background-job hub ('Hardened wait' S4/T4): wait/scoped-wait/claim proofs
  , { id := "HU-WAIT-WELL-DEFINED"
      leanName := `Hub.waitWellDefined_preservation
      go := "WaitTool.Execute P1 gate + computeWaitScope + Manager.WaitAndTakeUnreportedScoped registration (codingagent/tools/wait.go, codingagent/jobs/jobs.go)"
      tests := ["TestHubSpecWaitScopedBindingPreserved"]
      status := .covered }
  , { id := "HU-INTERRUPT-COVERAGE"
      leanName := `Hub.interruptCoverage_preservation
      go := "Manager.WakeAgent + Manager.SendMessage audience wakes + InteractiveMode.wakeUserInput (codingagent/jobs/jobs.go, codingagent/jobs/hub.go, codingagent/interactive_transcript.go)"
      tests := ["TestHubSpecInterruptCoverageWakesAudience"]
      status := .covered }
  , { id := "HU-NO-SCOPED-STEAL"
      leanName := `Hub.noScopedSteal_preservation
      go := "Manager.takeUnreportedIfNoWaiters per-job F5 waiterClaimsLocked deferral + JobReporter.report (codingagent/jobs/jobs.go)"
      tests := ["TestHubSpecNoScopedStealReporterBlocked"]
      status := .covered }
  , { id := "HU-SUCC-SOUND"
      leanName := `Hub.Explore.successors_sound
      go := "bounded hub explorer soundness bridge (formal/Hub/Explore.lean, lake exe explore)"
      tests := []
      status := .gap
      reason := "model-level witness: explored edges are Hub.step edges; no Go counterpart by design, mirroring TW-SUCC-SOUND/SW-SUCC-SOUND" }
  -- §10 autoresearch (slice A6; Phase 2 B1-B5 landed): the 12 AR_*
  -- preservation theorems (incl. AR-CAP-BOUNDED-INITIAL) + the explorer
  -- witness + the swarm-composition family. The guard/effect/loop rows are
  -- covered: the B1-B3 Go witnesses carry satisfies_lean_claim call sites in
  -- coding/workflows. AR-SUCC-SOUND is the model-level explorer witness (no
  -- Go counterpart by design), and the compose family stays deferred
  -- (plan.md "Deferred"). The researcher-clause rows (L3 slice:
  -- AR-ESCALATION-SURVEYED, AR-PLATEAU-LEDGER_LOCAL, AR-KEEP-JUSTIFIED) and
  -- the AR-BEST-METRIC flip-prep are covered as of slice G5: their Go
  -- mechanisms landed in G1 and the flips carry satisfies_lean_claim
  -- witnesses in coding/workflows.
  , { id := "AR-ONE-PENDING"
      leanName := `Autoresearch.AR_ONE_PENDING
      go := "runExperimentGuard no-Pending-in-flight conjunct (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchRunExperimentTool"]
      status := .covered
      reason := "hardens the OMP double-pending race (BugLedger (k)); witnesses: the dpS* guard fixture and the tool-path double-pending block" }
  , { id := "AR-LOG-ONCE"
      leanName := `Autoresearch.AR_LOG_ONCE
      go := "logExperimentGuard stage conjunct: only a Completed run logs (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchLogExperimentTool"]
      status := .covered
      reason := "witness: the logged-run cannot-be-re-logged tool block (any status)" }
  , { id := "AR-KEEP-CLEAN"
      leanName := `Autoresearch.AR_KEEP_CLEAN
      go := "logExperimentGuard keep conjunct: Completed + exit 0 + parsed primary metric (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchLogExperimentTool"]
      status := .covered
      reason := "hardens the OMP unverified keep (BugLedger (m)); witnesses: the keepS* guard fixture and the tool-path keep-gate blocks (dirty, exit, no-metric)" }
  , { id := "AR-CAP-BOUNDED"
      leanName := `Autoresearch.AR_CAP_BOUNDED
      go := "logExperimentGuard segment-cap conjunct + the M8 settle-path cap backstop (coding/workflows/autoresearch.go, autoresearch_loop.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchLogExperimentTool", "TestAutoresearchBeforeSettleTable"]
      status := .covered
      reason := "log-gate form only; per-segment bound unprovable via cap re-supply; predicate guard-local. Witnesses: the capS* guard fixture, the tool-path cap blocks, the settle-path cap backstop" }
  , { id := "AR-CAP-BOUNDED-INITIAL"
      leanName := `Autoresearch.AR_CAP_BOUNDED_INITIAL
      go := "logExperimentGuard segment-cap conjunct at the initial state (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchLogExperimentTool"]
      status := .covered
      reason := "initial-state corollary of AR-CAP-BOUNDED; log-gate form only; per-segment bound unprovable via cap re-supply; predicate guard-local. Witness: the first log under a cap passes (cap auto-off case)" }
  , { id := "AR-RESUME-ARMED"
      leanName := `Autoresearch.AR_RESUME_ARMED
      go := "continueLoopGuard ArmedResume conjunct + the settle hook's armed check (coding/workflows/autoresearch.go, autoresearch_loop.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchBeforeSettleTable"]
      status := .covered
      reason := "conjunct 2 restated: an unarmed-to-armed transition passes through an arming event (InitExperiment, RunExperiment, RunComplete or LogExperiment); witnesses: the saS* guard fixture (stale arm blocks) and the settle table's unarmed-quiet Stop 4" }
  , { id := "AR-NUDGE-BOUNDED"
      leanName := `Autoresearch.AR_NUDGE_BOUNDED
      go := "continueLoopGuard nudge-cap conjunct in onAutoresearchBeforeSettle (coding/workflows/autoresearch.go, autoresearch_loop.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchBeforeSettleTable"]
      status := .covered
      reason := "µPi addition (OMP has no nudge budget); witnesses: the exhausted-budget guard block and the settle table's nudge-cap and below-cap cases" }
  , { id := "AR-BASELINE-STABLE"
      leanName := `Autoresearch.AR_BASELINE_STABLE
      go := "newSegmentEffect is the only baseline writer (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchEffectTraces"]
      status := .covered
      reason := "witness: the new-segment-is-the-only-baseline-writer trace test" }
  , { id := "AR-MODE-EXCLUSIVITY-START"
      leanName := `Autoresearch.AR_MODE_EXCLUSIVITY_START
      go := "startAutoresearchGuard mode-flag conjuncts (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchGuardFixtures", "TestAutoresearchControllerLifecycle"]
      status := .covered
      reason := "hardening (Swarm deviation-4 class): the model REFUSES the start where Go would tear the other modes down; one-way (autoresearch-start direction)" }
  , { id := "AR-MODE-EXCLUSIVITY"
      leanName := `Autoresearch.AR_MODE_EXCLUSIVITY
      go := "no autoresearch effect writes the TeamworkActive/SwarmActive mirrors (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchEffectTraces"]
      status := .covered
      reason := "one-way only (the Swarm/Teamwork start guards cannot see autoresearch in their own models); witness: the happy-path trace asserts the flags stay off across start..stop" }
  , { id := "AR-BRANCH-SCOPED-CLEAR"
      leanName := `Autoresearch.AR_BRANCH_SCOPED_CLEAR
      go := "clearAutoresearchGuard/effect resolve sessions by branch (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchGuardFixtures"]
      status := .covered
      reason := "scoped by ClearScopedTo: the theorem quantifies over traces whose ClearAutoresearch events all target the stated branch (other-branch clears never occur in such a trace), not arbitrary clears; hardens the OMP cross-branch clear defect (BugLedger (l)); witness: the xbS* guard fixture" }
  , { id := "AR-BEST-METRIC"
      leanName := `Autoresearch.AR_BEST_METRIC
      go := "autoresearchBestMetric/autoresearchMetricImproves direction-aware fold over kept runs' parsed metrics (coding/workflows/autoresearch.go)"
      tests := ["TestAutoresearchPlateauEscalation", "TestAutoresearchKeepJustificationTool"]
      status := .covered
      reason := "witness: the direction-aware fold subtest (bestMetric folds kept runs' parsed metrics in both directions; a discard-only ledger has no best) and the tie-pair keep-gate cases in both directions (a tie at the best is not an improvement); the differential runs the 120=120 Lower tie fixtures autoresearch-keep-unjustified-block/-justified-ok through the same fold" }
  , { id := "AR-ESCALATION-SURVEYED"
      leanName := `Autoresearch.AR_ESCALATION_SURVEYED
      go := "escalateGuard/escalateEffect + plateauStreak (coding/workflows/autoresearch.go); escalate tool (coding/workflows/autoresearch_tools.go)"
      tests := ["TestAutoresearchEscalateTool", "TestAutoresearchPlateauEscalation"]
      status := .covered
      reason := "witness: the escalate tool's plateau block (unsurveyed escalation blocked at plateau, the surveyed one records the map, stops the mode and disarms the resume) and the plateauStreak/escalateGuard/escalateEffect subtests; the differential runs autoresearch-escalation-unsurveyed-block/-surveyed-ok through the Go guard/effect pair" }
  , { id := "AR-PLATEAU-LEDGER_LOCAL"
      leanName := `Autoresearch.AR_PLATEAU_LEDGER_LOCAL
      go := "plateauStreak derived from the run ledger (coding/workflows/autoresearch.go); non-terminal half: no settle-hook branch reads the streak - onAutoresearchBeforeSettle decides via continueLoopGuard only (coding/workflows/autoresearch_loop.go)"
      tests := ["TestAutoresearchPlateauEscalation", "TestAutoresearchBeforeSettleTable", "TestSpecOracleDifferential"]
      status := .covered
      reason := "both halves witnessed: (a) the Go streak mechanism - plateauStreak folds from the LEDGER TAIL of the current segment (the tail-fold subtest); the Lean lemma stays per-step with its standing ledger hypotheses runsInCurrentSegment/noDupRunIds and NO StepStar corollary is claimed (T2 finding m3); (b) the non-terminal half - the settle hook has no branch that reads the streak (plateau is a stimulus, not a terminal), witnessed by the plateau-continue-ok fixture (ContinueLoop at plateau streak >= 3 continues, nudge 0->1) in TestSpecOracleDifferential and by the settle decision table case \"plateau is not terminal: armed continue at plateauStreak >= threshold\" in TestAutoresearchBeforeSettleTable: the hook CONTINUES at streak == threshold with the cap not reached (a plateau-terminal regression in onAutoresearchBeforeSettle fails that case)" }
  , { id := "AR-KEEP-JUSTIFIED"
      leanName := `Autoresearch.AR_KEEP_JUSTIFIED
      go := "logExperimentGuard keep conjunct + autoresearchKeepJustificationOK (coding/workflows/autoresearch.go); log_experiment :justification parameter (coding/workflows/autoresearch_tools.go)"
      tests := ["TestAutoresearchKeepJustificationTool", "TestAutoresearchPlateauEscalation", "TestSpecOracleDifferential"]
      status := .covered
      reason := "witness: the tool-path tie-keep block/admit test (justification event-local, not persisted) and the guard-level justification subtest (first keep needs none, tie blocked, some \"\" present, strict improvement passes, Higher direction folds the other way); the differential runs the 120=120 Lower tie pair autoresearch-keep-unjustified-block/-justified-ok through the same guard" }
  , { id := "AR-SUCC-SOUND"
      leanName := `Autoresearch.successors_sound
      go := "bounded explorer soundness bridge (Lean witness: successors_sound at formal/Autoresearch/Explore.lean); run the witness with lake env lean Autoresearch/Explore.lean -- it is a runnable script, NOT a lake exe: lake exe explore runs only the Teamwork/Swarm root driver and never executes this witness"
      tests := []
      status := .gap
      reason := "model-level witness: explored edges are step edges; no Go counterpart by design" }
  -- swarm-composition family (slice A5, formal/Autoresearch/Compose.lean).
  -- Go wiring of swarm-composed lineages is DEFERRED (plan.md "Deferred"): no
  -- Go mechanism exists yet for any row below.
  , { id := "AR-SWARM-COMPOSE-SWARM-INV"
      leanName := `Autoresearch.cSwarmInv_preserved
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "payload-opacity preservation lemma for the composed protocol; Go wiring deferred (plan.md 'Deferred'); no Go tests yet" }
  , { id := "AR-SWARM-COMPOSE-SWARM-INV-REACHABLE"
      leanName := `Autoresearch.cSwarmInv_reachable
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "trace-level lift of AR-SWARM-COMPOSE-SWARM-INV; Go wiring deferred (plan.md 'Deferred'); no Go tests yet" }
  , { id := "AR-SWARM-COMPOSE-UNIQUE-IDS"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_UNIQUE_IDS
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "opaque lineage handles never collide on the board; Go wiring deferred (plan.md 'Deferred'); no Go tests yet" }
  , { id := "AR-SWARM-COMPOSE-BOUNDED-CONCURRENCY"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_BOUNDED_CONCURRENCY
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "SwarmBoundedConcurrency LIFTED, not instantiated verbatim: a composed trace is not a Swarm StepStar; same proposition over the wider composed trace class; Go wiring deferred" }
  , { id := "AR-SWARM-COMPOSE-MODE-EXCLUSIVITY"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_MODE_EXCLUSIVITY
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "no composed event activates Teamwork; Go wiring deferred (plan.md 'Deferred'); no Go tests yet" }
  , { id := "AR-SWARM-COMPOSE-DONE-METRIC"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_DONE_METRIC
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "payload pinned to the AR_BEST_METRIC fold at reachable endpoints; Done-unit extraction deferred to Go wiring" }
  , { id := "AR-SWARM-COMPOSE-PAYLOAD-STRING"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_PAYLOAD_STRING
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "opaque payload string determined by the AR_BEST_METRIC fold; Go wiring deferred (plan.md 'Deferred'); no Go tests yet" }
  , { id := "AR-SWARM-COMPOSE-CAP-INTACT"
      leanName := `Autoresearch.AR_SWARM_COMPOSE_CAP_INTACT
      go := "no Go mechanism yet; swarm-composed lineage wiring deferred (plan.md 'Deferred')"
      tests := []
      status := .gap
      reason := "log-gate form only; per-segment bound unprovable via cap re-supply; predicate guard-local. Go wiring deferred (plan.md 'Deferred')" }
  ]