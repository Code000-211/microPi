---
name: lean-tickets
description: Break a plan, spec, and Lean 4 model into vertical-slice tracer-bullet tickets with blocking edges, tagging each ticket as formal:lean (with exact Lean theorems and correspondence checks) or formal:tdd-only.
disable-model-invocation: true
---

# Lean Tickets

Break a spec and its Lean 4 specification (`formal/<feature>.lean` + `formal/Correspondence.md`) into vertical-slice **tracer-bullet tickets** with explicit blocking edges.

This follows the same vertical-slicing discipline as `to-tickets`, adding formal verification contracts to every ticket that carries non-trivial state or invariants.

## Process

### 1. Gather context

- Read the spec, `formal/<feature>.lean`, and `formal/Correspondence.md` (if the user passed paths or issue references, fetch them first).
- Read `GLOSSARY.md` (if present) so ticket vocabulary matches the domain model.
- Verify that the referenced `.lean` file currently compiles with 0 `sorry`s. If no Lean model exists yet for a stateful feature, suggest running `/lean-grill` first.

### 2. Draft vertical slices and classify formality

Follow vertical-slice rules:
- Each ticket cuts a narrow, complete path through all layers and is verifiable on its own.
- Each ticket fits in one fresh context window and declares its **Blocked by** edges.
- Wide mechanical refactors use expand-contract sequencing rather than forced vertical slices.

Classify every ticket explicitly:
- **`formal: lean`** — touches state transitions, invariants, concurrency, retries, permissions, calculations, or protocols covered by the Lean model.
- **`formal: tdd-only`** — pure UI/styling, copy, or mechanical wiring with no non-trivial invariants. State in one line why Lean is not needed.

### 3. Attach formal contracts to `formal: lean` tickets

Every `formal: lean` ticket MUST include a short **Formal Contract** block:

```markdown
### Formal Contract (`formal: lean`)
- **Model**: `formal/<feature>.lean`
- **Theorems / Invariants covered**:
  - `step_preserves_invariant` (specifically `Action.restart`)
  - `restart_cap_enforced_on_invoke_failure`
- **Public Seam**: `<interface / function where TDD tests run>`
- **Atomicity / Fail-Closed Constraints**:
  - Must hold lock `X` across check and removal
  - Must return error (not fallback) on missing precondition
- **Correspondence**: Update `formal/Correspondence.md` rows for this slice before closing.
```

Ensure **100% theorem coverage**: every theorem and edge case in `formal/<feature>.lean` must be assigned to at least one ticket. Call out any unassigned theorem immediately.

### 4. Quiz the user before creating tickets

Present the numbered ticket breakdown showing for each ticket:
- **Title**
- **Formality**: `formal: lean` (with theorem names) or `formal: tdd-only`
- **Blocked by**: blocking ticket numbers/IDs
- **What it delivers**: end-to-end behavior

Ask the user:
1. Is the granularity right?
2. Are the blocking edges accurate?
3. Is the `formal: lean` vs `formal: tdd-only` split right?

Only write/publish the tickets (local files or configured issue tracker) after the user confirms.
