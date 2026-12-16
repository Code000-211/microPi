import Lake
open Lake DSL

package «formal» where
  leanOptions := #[⟨`autoImplicit, false⟩]

/-- Library of formal models, invariants, and proofs for the µPi teamwork protocol. -/
@[default_target]
lean_lib «Teamwork» where
  srcDir := "."
  globs := #[.submodules `Teamwork, .submodules `Swarm]

/-- Spec coverage registry consumed by the `spec-manifest` generator. -/
lean_lib «Spec» where
  srcDir := "."
  globs := #[.one `Spec]

/-- Bounded-search exploration entry point: `lake exe explore`. -/
lean_exe «explore» where
  srcDir := "."
  root := `Explore

/-- c-sexp term parser + canonical writer, shared with the Go implementation
(`internal/specsexp`). The format is pinned on the team board (see plan.md,
"c-sexp format"). -/
lean_lib «Sexp» where
  srcDir := "."
  globs := #[.one `Sexp]

/-- c-sexp round-trip + error-corpus tests: `lake exe sexp-test`. -/
@[default_target]
lean_exe «sexp-test» where
  srcDir := "."
  root := `SexpTest

/-- Spec coverage manifest generator: `lake exe spec-manifest` validates the
`Spec.lean` registry against the Lean environment and writes
`spec_manifest.json` (deterministic; drift-checked in CI). -/
lean_exe «spec-manifest» where
  srcDir := "."
  root := `SpecManifest

/-- Behavioral fixture corpus verification (slice S8): elaborating this library
parses every `fixtures/*.csexp` with the Sexp parser, checks the pinned schema,
asserts write->parse->write idempotence, and verifies each fixture's expected
outcome against the Lean model. Run from `formal/`: `lake build Fixtures`. -/
@[default_target]
lean_lib «Fixtures» where
  srcDir := "."
  globs := #[.one `Fixtures]