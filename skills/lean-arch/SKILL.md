---
name: lean-arch
description: Survey a codebase for shallow-module / ball-of-mud erosion, propose deep-module refactor candidates with clean testable seams and formalizable invariants, and grill through whichever candidate the user picks.
disable-model-invocation: true
---

# Lean Architecture Survey

Prevent codebase entropy ("ball of mud") by periodically surveying the codebase for **deepening opportunities**: replacing tangled, shallow wrappers and scattered state with **deep modules** (rich behavior behind a small, clean, testable public interface/seam).

## Core vocabulary

- **Deep module**: hides substantial complexity behind a simple interface; callers know *what* it guarantees, not *how* it works.
- **Shallow module**: interface is nearly as complex as its implementation (pass-through wrappers, leaky abstractions, temporal coupling across files).
- **Clean seam**: a narrow public boundary where behavior can be tested cleanly without mocking internals — and where a Lean 4 state-machine spec maps 1:1 to production code.
- **Locality**: related state, locks, and invariants live together in one module so invalid states are unrepresentable from outside.

## Process

### 1. Survey the codebase

Inspect the target directories (or recently active areas) looking for:
- **Scattered invariants**: state mutated across multiple files/callers where a single module should own the lock and invariant.
- **Leaky seams**: code that can only be tested by mocking 5 internal collaborators or reaching into private fields.
- **Temporal / ordering traps**: callers must remember to call `A()` before `B()` or increment a counter before `C()` (prime candidates for a deep module + `formal: lean` contract).
- **Shallow pass-through layers**: wrappers that add indirection without hiding complexity.

### 2. Present ranked candidates

List the top 3–5 concrete candidates (most leverage first). For each candidate, state:
1. **Where**: exact files and symbols.
2. **Problem**: what complexity is leaking or which invariant is fragile today (with a short concrete trace).
3. **Proposed deep module & seam**: the smaller interface that absorbs the complexity.
4. **Formality fit**: `formal: lean` (if it owns tricky state/concurrency/invariants) or `formal: tdd-only`.
5. **Blast radius**: narrow vertical slice vs wide expand-contract refactor.

### 3. Pick and grill

Ask the user which candidate (if any) they want to tackle. Once they pick one, immediately transition into **`/lean-grill`** for that module (updating `GLOSSARY.md`, ADRs, and `formal/<module>.lean` if `formal: lean`), followed by `/lean-tickets` -> `/lean-implement`.
