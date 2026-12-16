# formal — Lean 4 verification of the µPi teamwork & swarm protocols

This directory is a Lean 4 project for the formal verification of µPi's
`/teamwork` and `/swarm` protocols. It models the protocols' state machines
(task board, subagent lifecycle, scheduler ticks, dispatch/collect/retry,
auditor gate) in Lean, states their safety and liveness invariants (for
example NoOrphans, UniqueOrchestrator, GateUnanimity), proves the invariants
are preserved by every transition with zero `sorry`, and runs bounded
breadth-first exploration over reachable states to surface protocol bugs.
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
- `Teamwork/` — teamwork protocol models, invariants, proofs (placeholder
  module `Teamwork/Placeholder.lean` for now).
- `Swarm/` — swarm protocol models, invariants, proofs (to be added).