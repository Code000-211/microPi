---
name: lean-tdd
description: Complete Red-Green-Refactor TDD discipline for both formal:lean tickets (bridging Lean 4 specifications and Correspondence.md to production seam tests) and formal:tdd-only tickets.
---

# Lean-Driven TDD

This skill governs the Red -> Green implementation loop for every ticket — both **`formal: lean`** tickets (backed by `formal/<feature>.lean`) and **`formal: tdd-only`** tickets (UI, wiring, plumbing).

Consult `GLOSSARY.md` (if present) and ADRs in the affected area before writing tests so test names and public interfaces match the project's domain vocabulary.

## Core TDD discipline (applies to ALL tickets)

### 1. Test at confirmed public seams
A **seam** is the public boundary where you observe behavior without reaching into internals. Tests live at seams, never against private helpers or internal state.
- Before writing tests, state the proposed seams (one line each: what it catches, what it misses) and confirm them (or use the seams pre-agreed in the ticket's Formal Contract).

### 2. Avoid test anti-patterns
- **Implementation-coupled**: mocking internal collaborators, testing private functions, or asserting internal storage instead of public behavior. A good test survives refactors when behavior is unchanged.
- **Tautological**: recomputing the expected value with the same logic as the code under test. Expected values must come from an **independent source of truth**: the Lean 4 model, a worked example, or the spec.
- **Mock drift**: boundary mocks returning shapes or errors the real dependency never produces. Derive mock behavior from real types, docs, or contract tests.
- **Horizontal slicing**: writing all tests up front before any implementation. Always work in **vertical slices**: one test -> one minimal implementation -> repeat.

### 3. Red before Green, one slice at a time
1. **Red**: Write one failing test at the seam. Run it and confirm it fails for the expected reason.
2. **Green**: Write only enough production code to pass that test.
3. **No speculative refactoring inside the loop**: save structural cleanup for the review stage (`lean-review`).

---

## Additional rules for `formal: lean` tickets

Lean proves properties about the **Lean model**, not directly about your Go/TypeScript/Python/Rust code. Bridge that **Correspondence Gap** explicitly:

1. **Read the Formal Contract first**: open `formal/<feature>.lean`, `formal/Correspondence.md`, and the ticket's theorem list before coding.
2. **1:1 Theorem-to-Seam-Test mapping**:
   - Every Lean theorem (`init_invariant`, `step_preserves_invariant`, and every edge-case theorem) must have at least one explicit seam test in the target language.
   - Cite the Lean theorem in the test comment (e.g., `// Guards Lean theorem: restart_cap_enforced_on_invoke_failure`).
   - For non-trivial state machines, add a **differential / model-based test** where feasible: run action sequences through production code and assert the Lean invariants (or compare against `#eval` traces from Lean).
3. **Respect atomicity and fail-closed constraints**:
   - Every atomicity assumption in `formal/Correspondence.md` (lock order, counter increment before fallible call, fail-closed error return) must be implemented faithfully — never silently downgraded.
4. **Update `formal/Correspondence.md`** with exact file paths and symbol/line links as each slice turns green.
5. **Never silently diverge from Lean**:
   - If coding exposes a missing edge case or unrealistic atomicity assumption in the Lean model, **stop** editing production code, update and re-prove `formal/<feature>.lean` (`lake env lean`, 0 `sorry`) first, update `formal/Correspondence.md`, and then resume Red -> Green.
6. **Close out with `lean-review`** before committing or marking the ticket done.
