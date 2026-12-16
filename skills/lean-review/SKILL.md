---
name: lean-review
description: Two-axis formal and correspondence audit of a diff or ticket against its Lean 4 specification (formal/*.lean and formal/Correspondence.md). Use before committing or closing any formal:lean ticket.
---

# Lean Review

Audit a completed `formal: lean` ticket or diff across two independent axes: **Formal Model Integrity** and **Correspondence Gap**.

The goal is to catch the exact class of bugs where the Lean model is green, unit tests pass, yet the production code subtly breaks an assumption the Lean proof relied on.

## Axis 1: Formal Model Integrity

1. Run `lake env lean` (or `lean`) on every `.lean` file referenced by the ticket or touched in the diff. It must exit 0.
2. Verify **zero `sorry`**, **zero unproven `axiom`**, and **zero `native_decide`** shortcuts.
3. Verify **non-vacuity**: at least one concrete reachable trace demonstrates the preconditions are satisfiable.
4. Verify **ticket coverage**: every edge case and invariant in the ticket is actually stated and proved in Lean, not left as a comment.

## Axis 2: Correspondence Gap Audit

Read the full diff alongside `formal/<feature>.lean` and `formal/Correspondence.md`. For every mapped state field, action, and invariant, actively hunt for these recurring correspondence bugs:

1. **Atomicity mismatch**: Lean models an operation as one atomic step, but production code splits it across lock releases, async boundaries, or separate `Kill` -> `Invoke` calls without guarding the window in between.
2. **Counter / state update ordering**: Production code updates a cap, retry counter, or status *after* a fallible call instead of *before*, allowing failure loops to bypass the proven bound.
3. **Silent fallback / error swallowing**: Lean assumes fail-closed (`Except.error`), but production code swallows an error and degrades silently (e.g., falling back from isolated worktree to shared checkout).
4. **Unmodeled bypass flags**: Production code has a flag (`skip_verify`, `force`, `allow_*`) that skips a check assumed by a Lean invariant.
5. **Boundary & shutdown loss**: Queued messages, events, or in-flight work items are dropped at a timeout/close boundary that Lean did not drain or record.
6. **Missing seam tests**: A Lean theorem has no corresponding test at the public seam in the target language, or the test only tests an internal helper / tautology.

## Output Format

Report findings concisely, most severe first:

- **Formal Model**: `PASS` or `FAIL` (command output + any `sorry`/vacuity findings)
- **Correspondence Gaps**:
  - `[HIGH|MEDIUM|LOW] <short title>` — `file:line` vs `formal/<feature>.lean:<symbol>`: concrete trace showing how production code diverges from the Lean model, plus suggested fix.
- **Test Coverage**: list any Lean theorem lacking a seam test.
- **Verdict**: `PASS` (zero HIGH/MEDIUM gaps, all theorems tested, Lean compiles with 0 `sorry`) or `FAIL`.
