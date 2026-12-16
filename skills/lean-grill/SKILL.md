---
name: lean-grill
description: Relentless grilling interview with inline domain modeling (GLOSSARY.md + ADRs) that resolves all design branches and edge cases into a compiled Lean 4 specification (0 sorry) and Correspondence.md before implementation begins.
disable-model-invocation: true
---

# Lean Grill (with Docs & Domain Modeling)

Interview the user relentlessly about a feature, protocol, or refactor until every branch of the design tree is resolved. As you grill, actively build the project's shared domain language (`GLOSSARY.md`), capture non-trivial trade-offs as ADRs, and compile the agreed behavior into a **Lean 4 specification** (`formal/<feature>.lean`) plus a **correspondence map** (`formal/Correspondence.md`).

## When to use Lean vs skip it

- **Use Lean (`formal: lean`)**: state machines, concurrency/lifecycle, locking/retries, permissions/auth, billing/pricing math, parsers/protocols, queues/scheduling, safety gates.
- **Skip Lean (`formal: tdd-only`)**: pure UI layout/CSS, copy changes, mechanical CRUD wiring. If the whole request is `tdd-only`, still run the grilling + `GLOSSARY.md`/ADR pass, and skip creating `.lean` files.

## Process

### 1. Load project context

- Read `GLOSSARY.md` (if present) and existing ADRs (`docs/adr/` or the repo's ADR directory) so every term in your questions, Lean types, and tickets matches the project's ubiquitous language.
- Inspect existing code in the affected area whenever you can answer a factual question from the codebase instead of asking the user.
- Check if a `formal/` directory or `lakefile.lean` / `lakefile.toml` already exists; reuse the existing Lean setup if present.

### 2. Grill relentlessly + sharpen the domain model (one question at a time)

Walk down each branch of the design tree, resolving dependencies between decisions before moving on. Provide your recommended answer when one is clear.

**Domain modeling inline (like `grill-with-docs`):**
- Challenge vague or overloaded terms immediately ("Does 'closed' mean idle-timeout, killed, or user-stopped?"). Name distinct concepts cleanly so the codebase and Lean model share one concise vocabulary.
- Whenever a new domain term is agreed upon, update `GLOSSARY.md` inline (create it at repo root if the user wants one and it does not exist yet).
- Whenever a hard-to-reverse architectural trade-off is decided (e.g., fail-closed vs fallback, lock ordering, persistence format), record a short ADR (Context, Decision, Consequences) in `docs/adr/NNNN-<slug>.md` (or the repo's existing ADR path).

**Formal verification focus:**
1. **State & Invariants**: What must *never* happen, regardless of call order or failure?
2. **Transitions & Preconditions**: Which actions are allowed in which states? What should happen on invalid transitions (reject / fail-closed vs ignore)?
3. **Atomicity & Interleavings**: Which multi-step operations can race with timeouts, cancellations, retries, or concurrent calls?
4. **Failure & Recovery**: What happens on partial failure, duplicate delivery, or restart? Are counters/caps incremented on attempt or on success?
5. **Bypass & Escape Hatches**: Are there override flags (`skip_*`, `force`, fallbacks)? What invariant must still hold when they are used?

### 3. Write the Lean 4 specification (`formal/<feature>.lean`)

Keep the model small, pure, and fast to compile (use Lean 4 `Init` only unless the repo already depends on Mathlib):

- Use the exact vocabulary from `GLOSSARY.md` for `structure State`, `inductive Action`, and `def step : State -> Action -> State` (or `Except Err State` / `Option State`).
- Define `def init : State` and `def invariant : State -> Prop`.
- Prove:
  - `theorem init_invariant : invariant init`
  - `theorem step_preserves_invariant : ∀ s a, invariant s -> invariant (step s a)` (or the relational equivalent for non-deterministic interleavings)
  - Dedicated **edge-case theorems** for every critical branch uncovered during grilling (e.g., retry cap cannot be bypassed on repeated failure, no orphan under terminal parent, fail-closed on missing repo).
- **Non-vacuity witness**: Include at least one concrete reachable trace (`example` proved with `decide` or `rfl`) showing the happy path and key edge cases are actually reachable — never let an invariant pass vacuously because preconditions are impossible.

**Hard rules for the `.lean` file:**
- **Zero `sorry`**, **zero unproven `axiom`**, **zero `native_decide`** workarounds.
- Model real failure/interleaving steps explicitly (e.g., split `Kill` and `Respawn` into separate actions if the implementation is not atomic!).
- Compile and verify with `lake env lean formal/<feature>.lean` (or `lean formal/<feature>.lean` if standalone) until it exits 0 with no warnings.

### 4. Write the Correspondence map (`formal/Correspondence.md`)

Create or update `formal/Correspondence.md` with a concise table linking the Lean model to the planned production code:

| Lean Symbol | Target File & Symbol (planned or existing) | Seam / Atomicity Assumption |
|---|---|---|
| `State.restarts` | `teamwork.go: Snapshot.Restarts` | Incremented before fallible `Invoke` |

Explicitly list **Atomicity Assumptions** (e.g., "Lean models `tryCloseOnIdle` as one step; production code must hold `m.mu` -> `inst.mu` across the check and removal").

### 5. Handoff

Summarize:
- Updated `GLOSSARY.md` terms and any new ADRs
- Proven Lean invariants and any `tdd-only` areas excluded from Lean
- Next step: run `/lean-tickets` to slice the work into vertical tickets.
