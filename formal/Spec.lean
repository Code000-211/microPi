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
  /-- Stable spec ID, `TW-<NAME>` (teamwork) or `SW-<NAME>` (swarm)
  or `HU-<NAME>` (background-job hub). Go tests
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

/-! ## Registry — seeded 1:1 from Correspondence.md §1 (teamwork) and §2 (swarm)
-- and §11 (hub).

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
  ]