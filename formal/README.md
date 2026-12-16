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
  `Swarm/**`); exe `explore` (root module `Explore`).
- `Explore.lean` — root of the `explore` executable.
- `Teamwork/` — teamwork protocol models, invariants, proofs. Current
  modules: `Teamwork/Model/State.lean` (state, guards, predicates) and
  `Teamwork/Model/Transition.lean` (nondeterministic `step` relation with
  `#eval`/`example` race traces).
- `Swarm/` — swarm protocol models, invariants, proofs (to be added).