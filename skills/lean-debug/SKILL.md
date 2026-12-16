---
name: lean-debug
description: Phase-gated debugging loop for hard bugs, race conditions, and regressions (reproduce -> minimize -> hypothesize -> instrument -> formal counterexample when stateful -> fix -> regression test).
---

# Lean Debug

Disciplined, phase-gated loop for diagnosing hard bugs, concurrency races, and regressions. Do not jump straight to patching code before proving the root cause.

## Phases (do not skip ahead)

### Phase 1: Reproduce (Red)
- Build a fast, deterministic command or failing test that reliably reproduces the bug.
- If the bug is flaky/concurrent, tighten timing or run with `-race` / `-count=20` until it reproduces reliably.

### Phase 2: Minimize
- Strip away unrelated setup, data, and steps to find the smallest failing input or shortest action trace.

### Phase 3: Hypothesize
- Form 1–3 falsifiable hypotheses for the root cause based on the code and `GLOSSARY.md` / `formal/Correspondence.md` (if present).
- For each hypothesis, state what observation would confirm or refute it.

### Phase 4: Instrument & Verify
- Inspect logs, add temporary targeted probes/assertions, or trace lock/state transitions to confirm *one* root cause.
- Remove temporary instrumentation once confirmed.

### Phase 5: Formal Counterexample (for stateful / concurrency / invariant bugs)
- If the bug affects an area covered by `formal/<feature>.lean` (or reveals a subtle state-machine/concurrency bug worth formalizing):
  1. Check why the bug slipped past the Lean model: was it a **missing edge case in Lean**, or a **Correspondence Gap** (e.g., non-atomic code modeled as one atomic Lean step)?
  2. Reproduce the buggy interleaving in Lean (or add the missing invariant/edge-case theorem), update the model so `lake env lean` passes with 0 `sorry`s, and record the constraint in `formal/Correspondence.md`.

### Phase 6: Fix & Regression Test
- Write or keep the minimal failing seam test from Phase 1/2 (citing the Lean theorem or issue number in a comment).
- Apply the minimal fix at the root cause.
- Re-run the regression test (with `-race` if concurrent) and confirm it passes consistently.
- Run `lean-review` if the fix touched a `formal: lean` module.
