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
lake exe explore  # bounded-search explorer over reachable states
```

The spec-coverage and oracle machinery (below) adds more executables:
`lake exe spec-manifest` (regenerate the manifest), `lake exe spec-oracle`
(regenerate fixture outcomes; `--check` for the staleness gate), and
`lake exe sexp-test` (the c-sexp parser corpus). Run them from `formal/`.

## Layout

- `lakefile.lean` — package `formal`; lib `Teamwork` (globs `Teamwork/**`,
  `Swarm/**`); exes `explore`, `sexp-test`, `spec-manifest`, `spec-oracle`;
  libs `Spec` (registry), `Sexp` (c-sexp parser/writer), `Fixtures`
  (build-time fixture corpus check).
- `Explore.lean` — root of the `explore` executable.
- `Sexp.lean` — c-sexp term parser + canonical writer, mirroring Go's
  `internal/specsexp` exactly (same accept/reject classes, same canonical
  layout); `SexpTest.lean` is its round-trip/error corpus (`lake exe sexp-test`).
- `Spec.lean` — spec coverage registry: one `SpecItem` per spec-level
  declaration (see "Spec coverage" below).
- `SpecManifest.lean` — root of the `spec-manifest` executable: validates
  the registry against the Lean environment and writes
  `spec_manifest.csexp` with scoped content hashes.
- `spec_manifest.csexp` — committed, generated spec inventory in canonical
  c-sexp. Never edit by hand; regenerate (`make spec-manifest` from the repo
  root, or `lake exe spec-manifest` here) and commit the result.
- `Fixtures.lean` — build-time fixture corpus check: elaborating this lib
  parses every `fixtures/*.csexp`, checks the pinned schema, and verifies
  each fixture's expected outcome against the Lean model.
- `SpecOracle.lean` — root of the `spec-oracle` executable: evaluates the
  fixture corpus through the real model functions and writes/diffs
  `fixtures/outcomes/<id>.csexp` (see "Fixtures and the Lean oracle").
- `ORACLE_DESIGN.md` — the guard → Go-counterpart mapping and fixture
  consumption decisions behind the oracle.
- `Teamwork/` — teamwork protocol models, invariants, proofs. Current
  modules: `Teamwork/Model/State.lean` (state, guards, predicates) and
  `Teamwork/Model/Transition.lean` (nondeterministic `step` relation with
  `#eval`/`example` race traces).
- `Swarm/` — swarm protocol models, invariants, proofs (to be added).

## Spec coverage

Every spec-level declaration (a preservation theorem, a sentinel property, a
key witness) is registered in `Spec.lean` and cross-checked against the Go
test suite, so spec coverage cannot rot silently. The registry is the single
source of truth; `spec_manifest.csexp` is generated from it and CI enforces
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
2. **Tag the covering tests.** Call
   `speccov.SatisfiesLeanClaim(t, "<ID>:<12-hex-ref>")` inside each covering
   test function (`coding/workflows/*_test.go`,
   `coding/subagents/*_test.go`, hub/goal tests in the `coding` root), with
   the exact `:ref` the manifest gives for that item. The ref carries a
   scoped content hash of the theorem statement, so editing the statement
   changes the ref and every stale call fails until it is re-blessed.
3. **Regenerate the manifest.** `cd formal && lake exe spec-manifest`
   (elan on `PATH`, toolchain pinned in `lean-toolchain`). It validates the
   registry — every `leanName` resolves to a theorem, IDs unique, gap and
   hardening-only reasons present — and rewrites `spec_manifest.csexp`
   deterministically. Commit the regenerated file and the updated refs.
4. **Run the checks.**

   ```sh
   cd formal && lake exe spec-manifest            # registry validation
   git diff --exit-code formal/spec_manifest.csexp  # manifest not stale
   go test -count=1 -run TestSpecCoverage ./coding/workflows/  # call sites <-> manifest
   cd formal && lake exe spec-oracle --check      # committed outcomes not stale
   ```

   CI runs the same checks in the `spec-gate` job of
   `.github/workflows/ci.yml`.

### What fails, and why

- A new `Teamwork`/`Swarm` `*_preservation` theorem that is not registered,
  or a registry entry pointing at a name that is not a theorem, fails
  `lake exe spec-manifest`.
- A `spec_manifest.csexp` that differs from a fresh regeneration fails the
  CI drift check: the committed manifest must match the registry.
- A `satisfies_lean_claim` call naming an unknown ID, carrying a stale hash
  ref (the theorem statement changed without a re-bless), a `covered` item
  with no test, a manifest `tests` entry naming a test function that does not
  exist, or an empty gap/hardening-only reason fails `TestSpecCoverage`.
- A committed file in `fixtures/outcomes/` that no longer matches what the
  Lean model computes for its fixture fails `lake exe spec-oracle --check`.

A property with no Go test stays a `gap` row with its reason (and a BugLedger
entry where the gap is a known bug); filling a gap means adding the test and
moving the row to `covered` in the same change.

## The manifest and scoped claim hashes

`spec_manifest.csexp` is canonical c-sexp (parser and format: `Sexp.lean`,
mirrored by Go's `internal/specsexp`): a top-level `manifest` list with
`:schema`, `:toolchain`, and `:items` (one item per registry entry, sorted by
ID). Each item carries `:id`, `:lean` (theorem name), `:hash` (full 16-hex
scoped content hash), `:ref` (`<id>:<first 12 hex chars>` — what Go tests
pass to `satisfies_lean_claim`), `:go`, `:tests`, `:status`, `:reason`.

The hash is FNV-1a-64 over a canonical, alpha-stable serialization of the
theorem statement: binder names and binder info are omitted (bodies use de
Bruijn indices), so renaming a bound variable does not change the hash, but
any change to the statement body does. Note the deliberate false positives:
universe-parameter renames and definitionally-equivalent rewrites of the
statement are semantically invisible but do change the hash and require a
re-bless. `lake exe spec-manifest --self-test` pins these properties.

## Coverage catalog and reconciliation

`SatisfiesLeanClaim` validates the ref shape and appends one JSON-lines record
(`id`, `ref`, `test`, `pkg`) to a runtime coverage catalog proving the test
actually ran. The path is `$SPEC_COV_CATALOG`, else
`/tmp/pig-spec-coverage-catalog.jsonl`. `TestSpecCoverage` reconciles the
catalog against the manifest and the static call-site scan: dangling records
(any run) must match a real call site; full reconciliation (every covered
item proven by a run) needs records from all claim-carrying packages, forced
with `SPEC_COV_FULL_SUITE=1`. Hygiene: the catalog is append-only and shared
per `$TMPDIR`, so run the reconciliation against a FRESH catalog path (CI
does); stale records from older code fail dangling validation until the file
is rotated. When running the claim-carrying packages to populate the
catalog, run them as separate serialized `go test` invocations — one
invocation with several packages lets the test binaries race and the
reconciliation can read a mid-flight catalog.

## Fixtures and the Lean oracle

`fixtures/*.csexp` are behavioral fixtures: each pins an initial state sort,
an event or guard probe, and the expected outcome, evaluated against the real
Lean model (schema and inventory: `fixtures/README.md`). `lake exe spec-oracle`
evaluates every fixture through the model functions and writes
`fixtures/outcomes/<id>.csexp` (committed, canonical);
`lake exe spec-oracle --check` re-evaluates and diffs against the committed
outcomes, failing on stale, missing, or orphan files — the CI staleness gate.
The exe always re-evaluates at runtime; the build-time `Fixtures` check runs
only when its olean is (re)built and lake does not track fixture files, so
after editing a fixture locally force a re-check with
`rm -f .lake/build/lib/lean/Fixtures.olean` (or just run
`lake exe spec-oracle --check`, which is authoritative either way).

On the Go side, `TestSpecOracleDifferential` (`coding/workflows`) parses the
fixtures and committed outcomes with `internal/specsexp` (no Lean toolchain
needed) and compares the mapped Go guard predicates
(`coding/workflows/teamwork_guards.go`) against the Lean-computed outcomes;
every fixture's expected is also staleness-guarded against its outcome file.
The guard → Go mapping and consumption decisions are in `ORACLE_DESIGN.md`.