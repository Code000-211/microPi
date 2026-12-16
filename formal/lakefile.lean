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

/-- Spec coverage manifest generator: `lake exe spec-manifest` validates the
`Spec.lean` registry against the Lean environment and writes
`spec_manifest.json` (deterministic; drift-checked in CI). -/
lean_exe «spec-manifest» where
  srcDir := "."
  root := `SpecManifest