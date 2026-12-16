# formal — Lean 4 verification of the µPi teamwork & swarm protocols

This directory is a Lean 4 project for the formal verification of µPi's
`/teamwork` and `/swarm` protocols. It models the protocols' state machines
(task board, subagent lifecycle, scheduler ticks, dispatch/collect/retry,
auditor gate) in Lean, states their safety and liveness invariants (for
example NoOrphans, UniqueOrchestrator, GateUnanimity), proves the invariants
are preserved by every transition with zero `sorry`, and runs bounded
breadth-first exploration over reachable states to surface protocol bugs.
Scoping: NoOrphans (and the other no-orphan invariants) are stated for the
**guarded transition set**. The model makes NO exhaustive enumeration claim about
orphan sources: the transition-agnostic invariant is that `orphanedMessages` is
nonzero exactly when some transition terminalizes an agent with a non-empty inbox
(Go discards queued channel messages on kill, so such orphans are legitimate and
Go-faithful). Known sources so far — examples, not the full set — are `Kill`
(killAgent/killSubtree), `StopTeamwork` (killSubtree of the orchestrator tree),
watchdog restart branches (kill of the old orchestrator), `SpawnVsTtlRace`, and
`DrainBoundaryMessage`; the race events and race-outcome branches create orphans
*by design* (they witness real manager.go interleavings). All such traces are filed
in the bug ledger rather than counted as invariant violations; T3 states the
NoOrphans theorem over the guarded set WITHOUT an exhaustiveness claim.
Similarly, the merge-unanimity and victory-coverage guards are spec hardenings
beyond Go's code-level guarantees (see the doc comments in `Teamwork/Model/Transition.lean`).
Findings are transcribed back to the µPi codebase as a bug ledger anchored to
Go file:line locations, alongside a correspondence matrix mapping each
theorem to the Go functions and tests it covers.

## Toolchain

Pinned in `lean-toolchain` to `leanprover/lean4:v4.37.0`. The build uses
elan's toolchain switching; make sure `elan`, `lake`, and `lean` from
`~/.elan/bin` are on your `PATH` (they are not on the default `PATH` on this
machine — prepend `export PATH="$HOME/.elan/bin:$PATH"`).

This project is Lean-core only: it has **no mathlib dependency**, so no
network access or `lake update` is required.

## Build & run

```sh
cd formal
lake build        # compiles the Teamwork lib and the explore exe
lake exe explore  # runs the bounded-search explorer (placeholder until T4)
```

## Layout

- `lakefile.lean` — package `formal`; lib `Teamwork` (globs `Teamwork/**`,
  `Swarm/**`); exe `explore` (root module `Explore`); lib `Spec` and exe
  `spec-manifest` (spec coverage registry + manifest generator).
- `Explore.lean` — root of the `explore` executable.
- `Spec.lean` — spec coverage registry: one `SpecItem` per spec-level
  declaration (see "Spec coverage" below).
- `SpecManifest.lean` — root of the `spec-manifest` executable: validates
  the registry against the Lean environment and writes
  `spec_manifest.json`.
- `spec_manifest.json` — committed, generated spec inventory. Never edit by
  hand; regenerate (below) and commit the result.
- `Teamwork/` — teamwork protocol models, invariants, proofs. Current
  modules: `Teamwork/Model/State.lean` (state, guards, predicates) and
  `Teamwork/Model/Transition.lean` (nondeterministic `step` relation with
  `#eval`/`example` race traces).
- `Swarm/` — swarm protocol models, invariants, proofs (to be added).

## Spec coverage

Every spec-level declaration (a preservation theorem, a sentinel property, a
key witness) is registered in `Spec.lean` and cross-checked against the Go
test suite, so spec coverage cannot rot silently. The registry is the single
source of truth; `spec_manifest.json` is generated from it and CI enforces
the whole chain.

### Adding a spec item

1. **Register it.** Add an entry to `specItems` in `formal/Spec.lean`:
   - `id` — stable spec ID, `TW-<NAME>` (teamwork) or `SW-<NAME>` (swarm),
     unique;
   - `leanName` — fully-qualified name of an existing theorem (it must
     resolve to a `theorem` in the Lean environment);
   - `go` — the Go mechanism implementing the property, in
     `function (file)` form;
   - `tests` — Go test functions exercising the property (functions in
     `coding/workflows`, `coding/subagents` or the `coding` root only);
   - `status` — `covered` (proof + Go test), `gap` (proof only, no Go test)
     or `hardeningOnly` (spec hardening beyond Go's guarantee). `gap` and
     `hardeningOnly` require a non-empty `reason` saying why.
   Do not edit the theorem files themselves: the internal `file.lean:LINE`
   anchors cited in `Correspondence.md` must stay stable.
2. **Tag the covering tests.** Add `// spec: <ID>` as the last line of each
   covering test function's doc comment (`coding/workflows/*_test.go`,
   `coding/subagents/*_test.go`, hub/goal tests in the `coding` root).
3. **Regenerate the manifest.** `cd formal && lake exe spec-manifest`
   (elan on `PATH`, toolchain pinned in `lean-toolchain`). It validates the
   registry — every `leanName` resolves to a theorem, IDs unique, gap and
   hardening-only reasons present — and rewrites `spec_manifest.json`
   deterministically. Commit the regenerated file.
4. **Run the checks.**

   ```sh
   cd formal && lake exe spec-manifest   # registry validation
   git diff --exit-code formal/spec_manifest.json   # manifest not stale
   go test -count=1 -run TestSpecCoverage ./coding/workflows/   # markers <-> manifest
   go run ./automation/ci/spec-anchors   # file.go Lnnn cites still resolve
   ```

   CI runs the same checks in the `spec-gate` job of
   `.github/workflows/ci.yml`.

### What fails, and why

- A new `Teamwork`/`Swarm` `*_preservation` theorem that is not registered,
  or a registry entry pointing at a name that is not a theorem, fails
  `lake exe spec-manifest`.
- A `spec_manifest.json` that differs from a fresh regeneration fails the
  CI drift check: the committed manifest must match the registry.
- A `// spec:` marker naming an unknown ID, a `covered` item with no test,
  a manifest `tests` entry naming a test function that does not exist, or an
  empty gap/hardening-only reason fails `TestSpecCoverage`.
- A `file.go Lnnn` cite in `formal/*.md` or a Lean comment that no longer
  resolves to the cited identifier fails `go run ./automation/ci/spec-anchors`.

A property with no Go test stays a `gap` row with its reason (and a BugLedger
entry where the gap is a known bug); filling a gap means adding the test and
moving the row to `covered` in the same change.
