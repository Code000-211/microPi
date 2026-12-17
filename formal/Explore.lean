/-
Root driver of the `explore` executable (`lake exe explore`), Slice 4 / T4.

Runs ALL bounded explorations:
  1. the µPi /teamwork BFS over `Teamwork.Model.step`
     (formal/Teamwork/Explore.lean, `Teamwork.Explore.run` — soundness bridge
     `successors_sound`: explored edges ⊆ step);
  2. the µPi /swarm bounded exploration (formal/Swarm/Explore.lean,
     `Swarm.run` — the one-line integration documented on `Swarm.run`;
     soundness bridge `Swarm.successors_sound`);
  3. the µPi background-job hub exploration (formal/Hub/Explore.lean,
     `Hub.Explore.run` — soundness bridge `Hub.Explore.successors_sound`).

Each run prints its own summary (reachable-state count, truncation flags,
invariant PASS/VIOLATION lines). All three must run when this executable is invoked.
-/
import Teamwork.Explore
import Swarm.Explore
import Hub.Explore

def main : IO Unit := do
  IO.println "=== µPi protocol bounded exploration (lake exe explore) ==="
  Teamwork.Explore.run
  IO.println ""
  Swarm.run
  IO.println ""
  Hub.Explore.run