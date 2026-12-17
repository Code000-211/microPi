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
      go := "Manager.takeUnreportedIfNoWaiters F5 any-parked-waiter block + JobReporter.report (codingagent/jobs/jobs.go)"
      tests := ["TestHubSpecNoScopedStealReporterBlocked"]
      status := .covered }
  , { id := "HU-SUCC-SOUND"
      leanName := `Hub.Explore.successors_sound
      go := "bounded hub explorer soundness bridge (formal/Hub/Explore.lean, lake exe explore)"
      tests := []
      status := .gap
      reason := "model-level witness: explored edges are Hub.step edges; no Go counterpart by design, mirroring TW-SUCC-SOUND/SW-SUCC-SOUND" }
  -- §10 autoresearch (slice A6): the 12 AR_* preservation theorems (incl.
  -- AR-CAP-BOUNDED-INITIAL) + the explorer witness + the swarm-composition
  -- family. Go mechanisms are the planned B1-B4 functions (files not yet
  -- written), so every row is a gap until Phase 2 lands (plan slices B1-B5).
  , { id := "AR-ONE-PENDING"
      leanName := `Autoresearch.AR_ONE_PENDING
      go := "planned B2: runExperimentTool refuses a second start while a run is Pending (coding/workflows/autoresearch_tools.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B2/B4) not implemented; hardens the OMP double-pending race (BugLedger (k)); no Go tests yet" }
  , { id := "AR-LOG-ONCE"
      leanName := `Autoresearch.AR_LOG_ONCE
      go := "planned B2: logExperimentTool finalizes a Logged run exactly once (coding/workflows/autoresearch_tools.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B2) not implemented; no Go tests yet" }
  , { id := "AR-KEEP-CLEAN"
      leanName := `Autoresearch.AR_KEEP_CLEAN
      go := "planned B2: keep-gate in logExperimentTool requires a Completed run with exit 0 and a parsed primary metric (coding/workflows/autoresearch_tools.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B2) not implemented; hardens the OMP unverified keep (BugLedger (m)); no Go tests yet" }
  , { id := "AR-CAP-BOUNDED"
      leanName := `Autoresearch.AR_CAP_BOUNDED
      go := "planned B3: cap check in onAutoresearchBeforeSettle fed by the logExperimentTool counter (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "log-gate form only; per-segment bound unprovable via cap re-supply; predicate guard-local. Phase 2 pending: no Go tests yet" }
  , { id := "AR-CAP-BOUNDED-INITIAL"
      leanName := `Autoresearch.AR_CAP_BOUNDED_INITIAL
      go := "planned B3: cap check in onAutoresearchBeforeSettle fed by the logExperimentTool counter (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "initial-state corollary of AR-CAP-BOUNDED; log-gate form only; per-segment bound unprovable via cap re-supply; predicate guard-local. Phase 2 pending" }
  , { id := "AR-RESUME-ARMED"
      leanName := `Autoresearch.AR_RESUME_ARMED
      go := "planned B3: continuation arming flags in onAutoresearchBeforeSettle (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B3) not implemented; conjunct 2 restated: an unarmed-to-armed transition passes through an arming event (InitExperiment, RunExperiment, RunComplete or LogExperiment); no Go tests yet" }
  , { id := "AR-NUDGE-BOUNDED"
      leanName := `Autoresearch.AR_NUDGE_BOUNDED
      go := "planned B3: nudge counter capped at maxAutoresearchNudges in onAutoresearchBeforeSettle (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: µPi addition (OMP has no nudge budget); planned Go mechanism (B3) not implemented; no Go tests yet" }
  , { id := "AR-BASELINE-STABLE"
      leanName := `Autoresearch.AR_BASELINE_STABLE
      go := "planned B2: baseline written only by the segment bump in initExperimentTool (coding/workflows/autoresearch_tools.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B2) not implemented; no Go tests yet" }
  , { id := "AR-MODE-EXCLUSIVITY-START"
      leanName := `Autoresearch.AR_MODE_EXCLUSIVITY_START
      go := "planned B1: start guard refuses while teamwork/swarm active (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending; hardening (Swarm deviation-4 class): the model REFUSES the start where Go would tear the other modes down; one-way (autoresearch-start direction); no Go tests yet" }
  , { id := "AR-MODE-EXCLUSIVITY"
      leanName := `Autoresearch.AR_MODE_EXCLUSIVITY
      go := "planned B1: start guard refuses while teamwork/swarm active (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending; one-way only (the Swarm/Teamwork start guards cannot see autoresearch in their own models); no Go tests yet" }
  , { id := "AR-BRANCH-SCOPED-CLEAR"
      leanName := `Autoresearch.AR_BRANCH_SCOPED_CLEAR
      go := "planned B1: clearAutoresearch resolves sessions by the current branch (coding/workflows/autoresearch.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B1) not implemented; scoped by ClearScopedTo: the theorem quantifies over traces whose ClearAutoresearch events all target the stated branch (other-branch clears never occur in such a trace), not arbitrary clears; hardens the OMP cross-branch clear defect (BugLedger (l)); no Go tests yet" }
  , { id := "AR-BEST-METRIC"
      leanName := `Autoresearch.AR_BEST_METRIC
      go := "planned B2: direction-aware best-metric fold over kept runs (coding/workflows/autoresearch_metrics.go)"
      tests := []
      status := .gap
      reason := "Phase 2 pending: planned Go mechanism (B2) not implemented; no Go tests yet" }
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