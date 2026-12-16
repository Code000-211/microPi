# µPi Lean-Driven Development Skills

Self-contained, composable engineering skills in the standard `SKILL.md` format (compatible with µPi, Claude Code, and Codex) for **Lean-Driven Development**: combining relentless grilling, domain modeling (`GLOSSARY.md` + ADRs), Lean 4 formal specifications, vertical-slice tickets, Red-Green-Refactor TDD, phase-gated debugging, architecture deepening, and correspondence audits.

## Skills

| Skill | Invocation | Role |
|---|---|---|
| [`lean-grill`](lean-grill/SKILL.md) | User (`/lean-grill`) | Relentless interview + inline domain modeling (`GLOSSARY.md` & ADRs) that produces a compiled Lean 4 spec (`formal/<feature>.lean`, 0 `sorry`) + `formal/Correspondence.md`. |
| [`lean-tickets`](lean-tickets/SKILL.md) | User (`/lean-tickets`) | Slices spec + Lean model into vertical tracer-bullet tickets with blocking edges, tagged `formal: lean` (with theorem contracts) or `formal: tdd-only`. |
| [`lean-implement`](lean-implement/SKILL.md) | User (`/lean-implement`) | Executes a ticket or dependency graph (sequentially or across parallel subagents on the ready frontier), driving `lean-tdd` and closing with `lean-review`. |
| [`lean-tdd`](lean-tdd/SKILL.md) | Model (auto during implementation) | Full Red-Green-Refactor seam-testing discipline for both `formal: lean` (Lean as source of truth + Correspondence updates) and `formal: tdd-only` tickets. |
| [`lean-review`](lean-review/SKILL.md) | Model / User (`/lean-review`) | Two-axis audit checking Lean model integrity (0 `sorry`) and Correspondence Gaps (atomicity, fail-closed, bypasses, counter order, missing seam tests). |
| [`lean-debug`](lean-debug/SKILL.md) | Model / User (`/lean-debug`) | Phase-gated debugging loop (`Repro -> Minimize -> Hypothesize -> Instrument -> Lean counterexample -> Fix -> Regression test`). |
| [`lean-arch`](lean-arch/SKILL.md) | User (`/lean-arch`) | Surveys the codebase for shallow modules / scattered invariants and proposes deep-module refactors with clean testable seams. |

## Workflow

```text
/lean-grill (with GLOSSARY.md + ADRs + formal/*.lean)
    -> /lean-tickets (formal:lean vs formal:tdd-only)
    -> /lean-implement (drives lean-tdd)
    -> lean-review (0 sorry + Correspondence Gap audit)
```

For hard bugs: `lean-debug`. For fighting codebase entropy: `/lean-arch`.

## Local Installation

µPi automatically discovers skills in `~/.agents/skills/` (no project trust prompt required):

```bash
mkdir -p ~/.agents/skills
for s in lean-grill lean-tickets lean-implement lean-tdd lean-review lean-debug lean-arch; do
  ln -sfn "$(pwd)/skills/$s" "$HOME/.agents/skills/$s"
done
```
