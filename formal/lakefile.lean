import Lake
open Lake DSL

package «formal» where
  leanOptions := #[⟨`autoImplicit, false⟩]

/-- Library of formal models, invariants, and proofs for the µPi teamwork protocol. -/
@[default_target]
lean_lib «Teamwork» where
  srcDir := "."
  globs := #[.submodules `Teamwork, .submodules `Swarm]

/-- Bounded-search exploration entry point: `lake exe explore`. -/
lean_exe «explore» where
  srcDir := "."
  root := `Explore