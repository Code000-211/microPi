/-
Bounded exploration of the µPi /teamwork protocol model (Slice 4 / T4).

This module is a LIBRARY module (built with the `Teamwork` lib target); its entry
point `Teamwork.Explore.run : IO Unit` is invoked by the root `lake exe explore`
driver (`formal/Explore.lean`), which additionally runs the Swarm exploration.

WHAT THIS DOES
  1. Instantiates the model over a FIXED FINITE universe (documented below) so the
     state space is finite: String ids make the raw model infinite per id, so a
     bounded search is only meaningful over a bounded ground instance.
  2. Defines a COMPUTABLE successor relation `successors : State → Event →
     List State` that mirrors the guards of `Teamwork.Model.stepCase` exactly, and
     proves the SOUNDNESS BRIDGE `successors_sound`:
        s' ∈ successors s e  →  step s e s'
     i.e. the successor enumeration is a provable UNDER-APPROXIMATION of `step`
     (the Swarm `successors_sound` pattern). The BFS therefore only ever walks
     edges that exist in the real transition relation: any violation it reports
     for a HARD invariant is a genuine model counterexample; it can never
     fabricate one.
  3. Runs a bounded BFS (depth ≤ 6, state cap 2000, dedup by decidable state
     equality) from `initialState` and reports truncation visibly if the cap is
     hit (Swarm precedent).
  4. Checks all nine Teamwork invariants (formal/Teamwork/Invariants.lean) on
     every explored state, using the Bool companions. Seven are HARD invariants
     (a violation would be a real finding); two are RELATIVIZED by their
     preservation theorems and their "violations" are expected, Go-faithful
     outcomes that are BugLedger material, not explorer failures:
       - NoOrphans: relativized by `noOrphans_preservation` (step preserves
         NoOrphans OR falls in `orphansIntroducedBetween`).
       - DependencySafeDone: relativized by `dependencySafeDone_preservation`
         (the TaskUpdate-demote and MergeWorktree-Done Go-faithful witnesses).
  5. Catalogs which explored transitions fire `orphansIntroducedBetween` (the
     transition-agnostic orphan witness from Invariants.lean / board N22). Per
     board notes N18/N20 this catalog is EVIDENCE, NEVER a completeness claim:
     the model deliberately does not enumerate orphan sources, and this explorer
     does not either.
  6. Verifies reachability of the three modeled races (SpawnVsTtlRace; the
     WatchdogTick .Restart branches restartSuccess / restartFailure /
     restartDeactivated / cap-exceeded; DrainBoundaryMessage) and re-reaches the
     documented kill-orphan and stop-orphan traces (Transition.lean). The main
     search is cap-truncated, so trace re-reachability is additionally verified
     by a dedicated COMPLETE BFS over the reduced documented-trace event surface
     (`traceEvents`), printed by `run`.

GROUND INSTANCE (finite universe — documented instantiation)
  agent ids that events may name : sentinel, orch, orch2, w1, w2
  spawnable ids                  : w1, w2   (Spawn guard enforces id freshness)
  race child id                  : c1       (SpawnVsTtlRace only)
  watchdog replacement id        : orch2    (WatchdogTick .Restart (some "orch2"))
  message senders                : sentinel, orch, w1
  message recipients             : the agent ids above
  message bodies                 : "work item", "turn report"
  task ids / dependencies        : T1, T2 / deps ⊆ [[], ["T1"], ["T2"], ["T1","T2"]]
  task statuses updated          : none, InProgress, Done (Pending/Blocked omitted:
                                   no guard distinguishes them at update time)
  gate milestone / iteration     : "M1" / 1
  objective requirements         : ["R1"] (sanityObjective) and ["R1", "R2"] (groundObjective);
                                   both Start variants enumerated (A2 still bounds starts to
                                   one session, so at most one fires per branch)
                                   covered accumulates via RequirementCovered
  roles                          : .Worker for spawns and race children
  sentinel tool calls            : one blocked (.Edit) + one allowed (.BashReadOnly)

DELIBERATE UNDER-APPROXIMATIONS (all preserve `successors ⊆ step`; documented so
reachability results are scoped to this instance):
  A1. Duplicate-event suppression: SendMessage / DrainBoundaryMessage / watchdog
      Nudge do not fire when the recipient inbox ALREADY holds the exact message,
      and GateRecord does not fire when the gate ledger ALREADY holds the exact
      (milestone, iteration, role, verdict) entry. Without this, repeated
      identical events grow inbox multiplicity / gate-ledger length without bound
      and the state space becomes infinite (both are part of the state). One
      instance of each message suffices to introduce orphans, and gate
      unanimity depends only on entry EXISTENCE, so no race/orphan/invariant
      witness is lost.
  A2. Single session start: StartTeamwork fires only while no agent with the
      orchestrator id exists. The model's `startSuccess` does not check id
      uniqueness, so an unrestricted Start→Stop→Start cycle would append a
      duplicate "orch" agent forever (unbounded state growth). Restart events
      remain fully enumerated (bounded: restartSuccess only fires under the
      restart cap guard, restartCount ≤ maxTeamworkRestarts = 3).
  A3. No worktree-registration event exists in the model, so `mergeGuard`
      (which requires a worktree record) never fires here; MergeWorktree events
      are included and are simply guard-blocked. The merge path is therefore
      NOT explored — a documented coverage gap, not a soundness issue.
  A4. Event surface is finitely enumerated (bounded ids/bodies/milestones above);
      events outside the surface are not explored.
SOUNDNESS is unaffected by A1-A4: `successors_sound` proves every returned state
is a genuine `step` successor for ANY state and ANY enumerated event.

NO EXHAUSTIVENESS CLAIMS: per board N18/N20 the orphan-source list in the model
docs is explicitly non-exhaustive; the orphan-edge catalog printed by `run` is
observation over the bounded instance only.
-/
import Teamwork.Invariants

namespace Teamwork.Explore

open Teamwork.Model

/-! ## Ground instance -/

/-- Agent ids the ground event surface may name. -/
def agentIds : List String := ["sentinel", "orch", "orch2", "w1", "w2"]

/-- Spawnable agent ids (the Spawn guard enforces id freshness). -/
def spawnIds : List String := ["w1", "w2"]

/-- The child id used by SpawnVsTtlRace events. -/
def raceChildId : String := "c1"

/-- The watchdog replacement orchestrator id. -/
def restartOrchId : String := "orch2"

/-- Message sender ids for SendMessage / DrainBoundaryMessage events. -/
def senderIds : List String := ["sentinel", "orch", "w1"]

/-- Bounded message body set. -/
def msgBodies : List String := ["work item", "turn report"]

/-- Task ids and the bounded dependency-list options. -/
def taskIds : List String := ["T1", "T2"]
def depOptions : List (List String) := [[], ["T1"], ["T2"], ["T1", "T2"]]

/-- The ground objective (covered accumulates via RequirementCovered events). -/
def groundObjective : Objective := { requirements := ["R1", "R2"], covered := [] }

/-! ## Duplicate-suppression helpers (under-approximation A1) -/

/-- Does agent `id`'s inbox already hold message `m`? Used to suppress
duplicate appends that would grow inbox multiplicity without bound. -/
def inboxHasMsg (s : State) (id : String) (m : Message) : Bool :=
  match findAgent s id with
  | none => false
  | some a => a.inbox.contains m

/-- The exact message `nudgeEffect` would append; already pending ⇒ suppress. -/
def nudgePending (s : State) : Bool :=
  match s.orchestrator.agent with
  | none => false
  | some id => inboxHasMsg s id { sender := "sentinel", recipient := id, body := "nudge" }

/-- Does the gate ledger already hold this exact entry? Re-records are
suppressed (under-approximation A1): gate unanimity depends on entry existence,
not multiplicity, and unsuppressed ledger growth would make the state space
unbounded. -/
def gateLedgerHas (s : State) (ms : String) (it : Nat) (role : GateRole) (v : Verdict) : Bool :=
  s.gateLedger.any (fun g =>
    g.milestone == ms && g.iteration == it && g.role == role && g.verdict == v)

/-! ## Computable successor relation (under-approximation of `step`) -/

/-- Successors of `s` under event `e`, mirroring `stepCase` guards exactly.
Each case returns the deterministic effect state(s) when the guard Bool holds
and `[]` otherwise; nondeterministic guards (Kill, Restart) enumerate ALL
effect branches. See the module header for the deliberate under-approximations
A1-A4. -/
def successors (s : State) (e : Event) : List State :=
  match e with
  | .Spawn id role parent =>
      if spawnGuard s id role parent then [spawnAgent s id role parent] else []
  | .TurnFinish id =>
      if turnFinishGuard s id then [setPhase s id .Idle] else []
  | .IdleTtlExpiry id =>
      if idleExpiryGuard s id then [setPhase s id .Terminal] else []
  | .Kill id =>
      -- RACE 2 window: enumerate BOTH nondeterministic outcomes (full reap or
      -- named-agent-only), matching the stepCase disjunction exactly.
      if killGuard s id then [killSubtree s id, killAgent s id] else []
  | .SendMessage m =>
      if sendMessageGuard s m && !inboxHasMsg s m.recipient m
        then [appendMessage s m.recipient m] else []
  | .TaskCreate t =>
      if taskCreateGuard s t then [taskCreate s t] else []
  | .TaskUpdate tid st as =>
      if taskUpdateGuard s tid st then [taskUpdate s tid st as] else []
  | .GateRecord ms it role v =>
      if gateRecordGuard s ms it role v && !gateLedgerHas s ms it role v
        then [gateRecord s ms it role v] else []
  | .MergeWorktree sub ms it tid =>
      -- Guard-blocked in this instance (no worktree record is ever created, A3).
      if mergeGuard s sub ms it then [mergeWorktree s sub tid] else []
  | .VictoryAudit =>
      if victoryGuard s then [victoryConfirm s] else []
  | .WatchdogTick .Nudge _ =>
      if watchdogNudgeGuard s && !nudgePending s then [nudgeEffect s] else []
  | .WatchdogTick .Stop _ =>
      if watchdogStopGuard s then [s] else []
  | .WatchdogTick .Restart newId =>
      if watchdogRestartGuard s then
        if restartUnderCap s then
          match newId with
          | none => [restartFailure s]
          | some id => [restartSuccess s id, restartDeactivated s id]
        else [capExceeded s]
      else []
  | .StartTeamwork obj orchId =>
      -- A2: restricted to a fresh orchestrator id (bounded session starts).
      if startTeamworkGuard s && !s.agents.any (fun a => a.id == orchId)
        then [startSuccess s obj orchId] else []
  | .StopTeamwork =>
      if stopTeamworkGuard s then [stopTeamworkEffect s] else []
  | .ToolCall id tool =>
      -- Allowed tool calls leave protocol state unchanged (stepCase); blocked
      -- ones have no step at all (sentinel_blocked_no_step, Proofs.lean).
      if sentinelBlocked s (.ToolCall id tool) = false then [s] else []
  | .InboxDrain id =>
      if inboxDrainGuard s id then [inboxDrainEffect s id] else []
  | .RequirementCovered r =>
      if requirementCoveredGuard s r then [requirementCovered s r] else []
  | .SpawnVsTtlRace p c role =>
      if spawnVsTtlGuard s p
        then [spawnAgent (setPhase s p .Terminal) c role (some p)] else []
  | .DrainBoundaryMessage id m =>
      if drainBoundaryGuard s id m && !inboxHasMsg s id m
        then [appendMessage (setPhase s id .Terminal) id m] else []

/-! ## The finite ground event surface -/

def sendEvents : List Event :=
  senderIds.flatMap fun snd =>
    ["orch", "w1", "w2"].flatMap fun rcv =>   -- recipient surface shrunk (bounded search)
      msgBodies.map (fun b => Event.SendMessage { sender := snd, recipient := rcv, body := b })

def spawnEvents : List Event :=
  spawnIds.flatMap fun id =>
    [.Spawn id .Worker none, .Spawn id .Worker (some "orch")]

def taskCreateEvents : List Event :=
  taskIds.flatMap fun tid =>
    depOptions.map (fun deps =>
      Event.TaskCreate { id := tid, status := .Pending, dependsOn := deps, assignee := none })

def taskUpdateEvents : List Event :=
  taskIds.flatMap fun tid =>
    [none, some TaskStatus.InProgress, some TaskStatus.Done].map
      (fun st => Event.TaskUpdate tid st none)

def gateRecordEvents : List Event :=
  [GateRole.Reviewer, GateRole.Challenger, GateRole.Auditor].flatMap fun role =>
    [Verdict.Approve, Verdict.Clean, Verdict.Reject, Verdict.Fail].map
      (fun v => Event.GateRecord "M1" 1 role v)

def mergeEvents : List Event :=
  ["w1", "w2"].flatMap fun sub =>
    [none, some "T1"].map (fun tid => Event.MergeWorktree sub "M1" 1 tid)

def watchdogEvents : List Event :=
  [ .WatchdogTick .Nudge none
  , .WatchdogTick .Stop none
  , .WatchdogTick .Restart none
  , .WatchdogTick .Restart (some restartOrchId) ]

def race1Events : List Event :=
  ["orch", "w1", "w2"].map (fun p => Event.SpawnVsTtlRace p raceChildId .Worker)

def race3Events : List Event :=
  ["orch", "w1", "w2"].flatMap fun id =>
    ["orch", "w1"].map (fun snd =>
      Event.DrainBoundaryMessage id { sender := snd, recipient := id, body := "turn report" })

/-- The finite event surface explored (see module header for the universe). -/
def groundEvents : List Event :=
  [ .StartTeamwork sanityObjective "orch"   -- same objective as the documented
  , .StartTeamwork groundObjective "orch"    -- traces in Transition.lean (requirements R1)
  , .StopTeamwork
  , .VictoryAudit
  , .ToolCall "sentinel" .Edit          -- blocked: no successor (demonstrates the guard)
  , .ToolCall "sentinel" .BashReadOnly  -- allowed no-op: successor [s]
  , .RequirementCovered "R1"
  , .RequirementCovered "R2" ]
  ++ spawnEvents ++ agentIds.map Event.TurnFinish ++ agentIds.map Event.IdleTtlExpiry
  ++ agentIds.map Event.Kill ++ agentIds.map Event.InboxDrain
  ++ sendEvents ++ taskCreateEvents ++ taskUpdateEvents ++ gateRecordEvents ++ mergeEvents
  ++ watchdogEvents ++ race1Events ++ race3Events

/-! ## Targeted trace verification -/

/-- The exact event surface of the documented traces in Model/Transition.lean
(sanity, race1/2/3, kill-orphan, stop-orphan), using the SAME ids those traces
use (including the race child "wLate" and replacement "orch3"). A COMPLETE
(no cap in practice) BFS over this reduced surface independently re-reaches
every documented trace state; this complements the main bounded search, which
is truncated by the state cap. Soundness is inherited from `successors_sound`:
every edge here is a `step` edge. -/
def traceEvents : List Event :=
  [ .StartTeamwork sanityObjective "orch"   -- all documented traces start here
  , .Spawn "w1" .Worker (some "orch")
  , .Spawn "w2" .Worker (some "orch")
  , .TurnFinish "orch"
  , .TurnFinish "w1"
  , .TurnFinish "w2"
  , .Kill "w1"
  , .Kill "w2"
  , .Kill "orch"
  , .StopTeamwork
  , .SendMessage killOrphanMsg              -- = stopOrphanMsg (orch->w1 "work item")
  , .SendMessage race3Msg                   -- (w1->orch "turn report")
  , .SpawnVsTtlRace "orch" "wLate" .Worker
  , .SpawnVsTtlRace "w1" "wLate" .Worker
  , .SpawnVsTtlRace "w2" "wLate" .Worker
  , .DrainBoundaryMessage "orch" race3Msg
  , .WatchdogTick .Restart none
  , .WatchdogTick .Restart (some "orch2")
  , .WatchdogTick .Restart (some "orch3")
  , .TaskCreate sanityTask
  , .TaskUpdate "T1" (some TaskStatus.Done) (some "w1")
  , .GateRecord "M1" 1 .Reviewer .Approve
  , .RequirementCovered "R1"
  , .VictoryAudit ]

/-! ## Bounded BFS with `decide`-based dedup (Swarm precedent) -/

def memState (l : List State) (s' : State) : Bool :=
  l.any (fun v => decide (v = s'))

def dedupStates (l : List State) : List State :=
  l.foldl (fun acc s' => if memState acc s' then acc else s' :: acc) []

/-- One BFS level expansion: the fresh states reachable from `frontier` in one
step. The state cap is enforced per expansion step (budget = maxStates -
visited.length), so `visited` never overshoots the cap by more than one state's
successor batch; `run` reports truncation visibly when the cap is reached
(Swarm precedent). -/
def bfsLevel (events : List Event) (maxStates : Nat)
    (visited frontier : List State) : List State :=
  let budget := maxStates - visited.length
  let succOf (s : State) : List State :=
    events.flatMap (fun e => successors s e)
  let rec go (fs : List State) (acc : List State) : List State :=
    match fs with
    | [] => acc
    | s :: rest =>
        if acc.length >= budget then acc
        else
          let fresh := (succOf s).filter
            (fun s' => !memState visited s' && !memState acc s')
          go rest (acc ++ dedupStates fresh)
  go frontier []

/-- BFS by depth levels: level 0 = [start], level d = the fresh states first
reached at depth d. Exploring level by level lets `run` print the per-depth
counts (fail-fast visibility of where the cap bites). -/
def bfsLevelsAux (events : List Event) (maxStates : Nat) :
    Nat → List State → List State → List (List State)
  | 0, _, _ => []
  | d + 1, visited, frontier =>
      if frontier.isEmpty || visited.length >= maxStates then []
      else
        let fresh := bfsLevel events maxStates visited frontier
        fresh :: bfsLevelsAux events maxStates d (visited ++ fresh) fresh

def bfsReachableLevels (start : State) (events : List Event) (maxDepth maxStates : Nat) :
    List (List State) :=
  [start] :: bfsLevelsAux events maxStates maxDepth [start] [start]

def bfsReachable (start : State) (events : List Event) (maxDepth maxStates : Nat) :
    List State :=
  (bfsReachableLevels start events maxDepth maxStates).flatten

/-! ## Orphan witness: Bool companion + equivalence to the T3 helper -/

/-- Bool companion of `orphansIntroducedBetween` (Invariants.lean): the
transition-agnostic per-step orphan witness (board N22). The explorer uses this
computable form; the theorem below ties it to the Prop form T3 proved
preservation for. -/
def orphansIntroducedBetweenB (s s' : State) : Bool :=
  s'.agents.any fun a => a.phase == .Terminal && a.inbox != [] && !agentAlreadyOrphanedIn a s

private theorem any_iff_exists {α : Type} (p : α → Bool) :
    ∀ (l : List α), (l.any p = true) ↔ (∃ a ∈ l, p a = true) := by
  intro l
  induction l with
  | nil =>
    constructor
    · intro h; exact (Bool.false_ne_true h).elim
    · intro h; obtain ⟨a, ha, _⟩ := h; cases ha
  | cons x xs ih =>
    constructor
    · intro h
      cases hpx : p x
      · have hrest : xs.any p = true := by simpa [hpx] using h
        obtain ⟨a, ha, hap⟩ := ih.mp hrest
        exact ⟨a, List.mem_cons.mpr (Or.inr ha), hap⟩
      · exact ⟨x, List.mem_cons.mpr (Or.inl rfl), hpx⟩
    · intro h
      obtain ⟨a, ha, hap⟩ := h
      rcases List.mem_cons.mp ha with heq | hm
      · subst heq
        simp [hap]
      · have hrest : xs.any p = true := ih.mpr ⟨a, hm, hap⟩
        simp [hrest]

/-- The Bool companion decides exactly the T3 Prop witness: the BFS orphan
catalog is a search over `orphansIntroducedBetween` itself, as directed by the
M3 audit / board N22. -/
theorem orphansIntroducedBetweenB_iff {s s' : State} :
    (orphansIntroducedBetweenB s s' = true) ↔ orphansIntroducedBetween s s' := by
  show (s'.agents.any (fun a => a.phase == .Terminal && a.inbox != [] && !agentAlreadyOrphanedIn a s) = true) ↔
    (∃ a ∈ s'.agents, (a.phase == .Terminal && a.inbox != [] && !agentAlreadyOrphanedIn a s) = true)
  exact any_iff_exists _ _

/-! ## Soundness bridge: successors ⊆ step -/

private theorem neTrue_eq_false {b : Bool} (h : b ≠ true) : b = false := by
  cases b with
  | false => rfl
  | true => exact False.elim (h rfl)

/-- **Soundness bridge** (the key guarantee of this explorer): every state
returned by `successors` is a genuine guarded transition of the model, so the
BFS can never fabricate an edge that `step` does not allow. The under-
approximations A1-A4 only REMOVE edges; this theorem is stated for the
enumeration as it stands. -/
theorem successors_sound {s s' : State} {e : Event} (h : s' ∈ successors s e) :
    step s e s' := by
  cases e with
  | Spawn id role parent =>
    simp only [successors] at h
    by_cases hg : spawnGuard s id role parent = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | TurnFinish id =>
    simp only [successors] at h
    by_cases hg : turnFinishGuard s id = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | IdleTtlExpiry id =>
    simp only [successors] at h
    by_cases hg : idleExpiryGuard s id = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | Kill id =>
    simp only [successors] at h
    by_cases hg : killGuard s id = true
    · simp [hg] at h
      rcases h with h | h
      · exact ⟨by simp [sentinelBlocked], hg, Or.inl h⟩
      · exact ⟨by simp [sentinelBlocked], hg, Or.inr h⟩
    · simp [neTrue_eq_false hg] at h
  | SendMessage m =>
    simp only [successors] at h
    by_cases hg : sendMessageGuard s m = true
    · by_cases hd : inboxHasMsg s m.recipient m = true
      · simp [hg, hd] at h
      · simp [hg, neTrue_eq_false hd] at h
        exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | TaskCreate t =>
    simp only [successors] at h
    by_cases hg : taskCreateGuard s t = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | TaskUpdate tid st as =>
    simp only [successors] at h
    by_cases hg : taskUpdateGuard s tid st = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | GateRecord ms it role v =>
    simp only [successors] at h
    by_cases hg : gateRecordGuard s ms it role v = true
    · by_cases hd : gateLedgerHas s ms it role v = true
      · simp [hg, hd] at h
      · simp [hg, neTrue_eq_false hd] at h
        exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | MergeWorktree sub ms it tid =>
    simp only [successors] at h
    by_cases hg : mergeGuard s sub ms it = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | VictoryAudit =>
    simp only [successors] at h
    by_cases hg : victoryGuard s = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | WatchdogTick outcome newId =>
    cases outcome with
    | Nudge =>
      simp only [successors] at h
      by_cases hg : watchdogNudgeGuard s = true
      · by_cases hn : nudgePending s = true
        · simp [hg, hn] at h
        · simp [hg, neTrue_eq_false hn] at h
          exact ⟨by simp [sentinelBlocked], hg, h⟩
      · simp [neTrue_eq_false hg] at h
    | Stop =>
      simp only [successors] at h
      by_cases hg : watchdogStopGuard s = true
      · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
      · simp [neTrue_eq_false hg] at h
    | Restart =>
      simp only [successors] at h
      by_cases hr : watchdogRestartGuard s = true
      · by_cases hu : restartUnderCap s = true
        · cases newId with
          | none =>
            simp [hr, hu] at h
            exact ⟨by simp [sentinelBlocked], hr, Or.inl ⟨hu, Or.inl ⟨rfl, h⟩⟩⟩
          | some id =>
            simp [hr, hu] at h
            rcases h with h | h
            · exact ⟨by simp [sentinelBlocked], hr, Or.inl ⟨hu, Or.inr ⟨id, rfl, Or.inl h⟩⟩⟩
            · exact ⟨by simp [sentinelBlocked], hr, Or.inl ⟨hu, Or.inr ⟨id, rfl, Or.inr h⟩⟩⟩
        · have hcap : restartCapReached s = true := by
            simp [restartCapReached, neTrue_eq_false hu]
          simp [hr, neTrue_eq_false hu] at h
          exact ⟨by simp [sentinelBlocked], hr, Or.inr ⟨hcap, h⟩⟩
      · simp [neTrue_eq_false hr] at h
  | StartTeamwork obj orchId =>
    simp only [successors] at h
    by_cases hg : startTeamworkGuard s = true
    · by_cases hf : s.agents.any (fun a => a.id == orchId) = true
      · simp [hg, hf] at h
      · simp [hg, neTrue_eq_false hf] at h
        exact ⟨by simp [sentinelBlocked], hg, Or.inl h⟩
    · simp [neTrue_eq_false hg] at h
  | StopTeamwork =>
    simp only [successors] at h
    by_cases hg : stopTeamworkGuard s = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | ToolCall id tool =>
    simp only [successors] at h
    by_cases hb : sentinelBlocked s (.ToolCall id tool) = true
    · simp [hb] at h
    · have hnb : sentinelBlocked s (.ToolCall id tool) = false :=
        neTrue_eq_false hb
      simp [hnb] at h
      exact ⟨hnb, h⟩
  | InboxDrain id =>
    simp only [successors] at h
    by_cases hg : inboxDrainGuard s id = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | RequirementCovered r =>
    simp only [successors] at h
    by_cases hg : requirementCoveredGuard s r = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | SpawnVsTtlRace p c role =>
    simp only [successors] at h
    by_cases hg : spawnVsTtlGuard s p = true
    · simp [hg] at h; exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | DrainBoundaryMessage id m =>
    simp only [successors] at h
    by_cases hg : drainBoundaryGuard s id m = true
    · by_cases hd : inboxHasMsg s id m = true
      · simp [hg, hd] at h
      · simp [hg, neTrue_eq_false hd] at h
        exact ⟨by simp [sentinelBlocked], hg, h⟩
    · simp [neTrue_eq_false hg] at h

/-! ## Edge-level analysis: orphan catalog + race witnesses -/

/-- An explored transition edge: (event, source, target). -/
abbrev Edge := Event × State × State

/-- All edges between explored states under the ground event surface. -/
def allEdges (states : List State) : List Edge :=
  states.flatMap fun s =>
    groundEvents.flatMap fun e =>
      (successors s e).map (fun s' => (e, s, s'))

def eventLabel : Event → String
  | .Spawn id _ _ => s!"Spawn {id}"
  | .TurnFinish id => s!"TurnFinish {id}"
  | .IdleTtlExpiry id => s!"IdleTtlExpiry {id}"
  | .Kill id => s!"Kill {id}"
  | .SendMessage m => s!"SendMessage {m.sender}->{m.recipient} \"{m.body}\""
  | .TaskCreate t => s!"TaskCreate {t.id} deps={t.dependsOn}"
  | .TaskUpdate tid st _ => s!"TaskUpdate {tid} {repr st}"
  | .GateRecord ms it role v => s!"GateRecord {ms}/{it} {repr role} {repr v}"
  | .MergeWorktree sub _ _ _ => s!"MergeWorktree {sub}"
  | .VictoryAudit => "VictoryAudit"
  | .WatchdogTick .Nudge _ => "WatchdogTick Nudge"
  | .WatchdogTick .Stop _ => "WatchdogTick Stop"
  | .WatchdogTick .Restart none => "WatchdogTick Restart none (Invoke failed)"
  | .WatchdogTick .Restart (some id) => s!"WatchdogTick Restart {id}"
  | .StartTeamwork _ oid => s!"StartTeamwork {oid}"
  | .StopTeamwork => "StopTeamwork"
  | .ToolCall id t => s!"ToolCall {id} {repr t}"
  | .InboxDrain id => s!"InboxDrain {id}"
  | .RequirementCovered r => s!"RequirementCovered {r}"
  | .SpawnVsTtlRace p c _ => s!"SpawnVsTtlRace {p}->{c}"
  | .DrainBoundaryMessage id _ => s!"DrainBoundaryMessage {id}"

def orphanEdges (edges : List Edge) : List Edge :=
  edges.filter (fun ed => orphansIntroducedBetweenB ed.2.1 ed.2.2)

def edgeIsRace1 : Edge → Bool
  | (.SpawnVsTtlRace .., _, _) => true
  | _ => false

def edgeIsRace2a : Edge → Bool
  | (.WatchdogTick .Restart (some id), s, s') => decide (s' = restartSuccess s id)
  | _ => false

def edgeIsRace2b : Edge → Bool
  | (.WatchdogTick .Restart none, s, s') => decide (s' = restartFailure s)
  | _ => false

def edgeIsRace2c : Edge → Bool
  | (.WatchdogTick .Restart (some id), s, s') => decide (s' = restartDeactivated s id)
  | _ => false

def edgeIsCap : Edge → Bool
  | (.WatchdogTick .Restart _, s, s') => decide (s' = capExceeded s)
  | _ => false

def edgeIsKill : Edge → Bool
  | (.Kill _, _, _) => true
  | _ => false

def edgeIsStop : Edge → Bool
  | (.StopTeamwork, _, _) => true
  | _ => false

def edgeIsDrain : Edge → Bool
  | (.DrainBoundaryMessage .., _, _) => true
  | _ => false

/-- Orphaned messages of a state, rendered for output. -/
def orphanMsgsStr (s : State) : String :=
  (orphanedMessages s).foldr
    (fun m acc => s!"{m.sender}->{m.recipient}: \"{m.body}\"; {acc}")
    ""

/-- State-level race signatures over explored states. -/
def hasZeroLiveOrchWhileActive (s : State) : Bool :=
  !orchestratorAlive s && s.orchestrator.teamworkActive

def hasRunningChildUnderTerminalParent (s : State) : Bool :=
  s.agents.any fun a =>
    a.phase == .Running &&
      match a.parent with
      | some p => isTerminal s p
      | none => false

/-! ## Exploration report -/

/-- Hard invariants: every explored state must satisfy these; a violation is a
real finding (the BFS only walks `step` edges, by `successors_sound`). -/
def hardInvariants : List (String × (State → Bool)) :=
  [ ("UniqueOrchestrator", uniqueOrchestratorB)
  , ("NoEarlyIdle", noEarlyIdleB)
  , ("SentinelIsReadOnly", sentinelIsReadOnlyB)
  , ("ModeExclusivity", modeExclusivityB)
  , ("GateUnanimity", gateUnanimityB)
  , ("RequirementsCovered", requirementsCoveredB)
  , ("WatchdogRestartsBounded", fun s => decide (s.watchdog.restartCount <= maxTeamworkRestarts)) ]

/-- Relativized invariants: their preservation theorems (Proofs.lean) admit
explicit witnesses, so "violations" here are expected Go-faithful outcomes
(BugLedger material), reported with the transition that introduced them. -/
def relativizedInvariants : List (String × (State → Bool)) :=
  [ ("NoOrphans (relativized: noOrphans_preservation)", noOrphansB)
  , ("DependencySafeDone (relativized: dependencySafeDone_preservation)", dependencySafeDoneB) ]

def traceStr (ed : Edge) : String :=
  s!"event={eventLabel ed.1} | from: {stateSummary ed.2.1} | to: {stateSummary ed.2.2}"

/-- **Exploration entry point**, invoked by `lake exe explore`. -/
def run : IO Unit := do
  let maxDepth := 6
  let maxStates := 20000
  IO.println "[Teamwork explore] bounded BFS over Teamwork.Model.step (ground instance: ids sentinel/orch/orch2/w1/w2/c1, spawn w1/w2, restart orch2, bodies \"work item\"/\"turn report\", tasks T1/T2, gate M1/1, objectives R1 and R1/R2)"
  let levels := bfsReachableLevels initialState groundEvents maxDepth maxStates
  let states := levels.flatten
  let mut cum := 0
  let mut i := 0
  for lvl in levels do
    cum := cum + lvl.length
    IO.println s!"[Teamwork explore] depth {i}: +{lvl.length} state(s) (cumulative {cum})"
    i := i + 1
  let edges := allEdges states
  IO.println s!"[Teamwork explore] reachable states (within bounded search: depth <= {maxDepth}, cap {maxStates}): {states.length}"
  IO.println s!"[Teamwork explore] explored edges (state,event,target triples): {edges.length}"
  if states.length >= maxStates then
    IO.println s!"[Teamwork explore] WARNING: state cap {maxStates} reached — search TRUNCATED; the counts above are lower bounds, not the full reachable set"
  IO.println s!"[Teamwork explore] NOTE: depth bound {maxDepth} also truncates; results are scoped to the bounded search, not all reachable states"

  -- Documented traces from Transition.lean (main search, cap-truncated; the
  -- trace-verification pass below re-reaches them COMPLETELY).
  IO.println s!"[Teamwork explore] documented kill-orphan trace state (killOrphanS3) in main search: {memState states killOrphanS3}"
  IO.println s!"[Teamwork explore] documented stop-orphan trace state (stopOrphanS3) in main search: {memState states stopOrphanS3}"

  -- Race witness reachability.
  let r1 := edges.any edgeIsRace1
  let r2a := edges.any edgeIsRace2a
  let r2b := edges.any edgeIsRace2b
  let r2c := edges.any edgeIsRace2c
  let rCap := edges.any edgeIsCap
  let r3 := edges.any edgeIsDrain
  let killOrphanEdge := edges.any (fun ed => edgeIsKill ed && orphanEdges [ed] != [])
  let stopOrphanEdge := edges.any (fun ed => edgeIsStop ed && orphanEdges [ed] != [])
  IO.println s!"[Teamwork explore] race witnesses reachable in the bounded search: race1(SpawnVsTtlRace)={r1} race2a(restartSuccess)={r2a} race2b(restartFailure, zero-orch-while-active)={r2b} race2c(restartDeactivated)={r2c} restart-cap={rCap} race3(DrainBoundaryMessage)={r3}"
  IO.println s!"[Teamwork explore] orphan traces: kill-with-pending-inbox edge fires={killOrphanEdge} stop-with-pending-inbox edge fires={stopOrphanEdge}"
  IO.println s!"[Teamwork explore] state-level signatures: running-child-under-terminal-parent={states.any hasRunningChildUnderTerminalParent} zero-live-orch-while-active={states.any hasZeroLiveOrchWhileActive} restarts>0={states.any (fun s => s.watchdog.restartCount > 0)}"
  if !rCap then
    IO.println "[Teamwork explore] NOTE: the restart-CAP path (restartCount = maxTeamworkRestarts = 3) is not reached within this bounded search (3 successful restart cycles each need an idle-TurnFinish step, so depth is well beyond the bound); it is modeled and #eval-verified in Model/Transition.lean instead"

  -- Orphan-introducing edge catalog (EVIDENCE, not a completeness claim — N18/N20).
  let oEdges := orphanEdges edges
  IO.println s!"[Teamwork explore] orphan-introducing edges (orphansIntroducedBetweenB = true; catalog of EVIDENCE, NOT an exhaustive source list): {oEdges.length} edge(s)"
  let labels := oEdges.map (fun ed => eventLabel ed.1)
  for label in labels.eraseDups do
    let ex := oEdges.find? (fun ed => eventLabel ed.1 == label)
    let cnt := oEdges.filter (fun ed => eventLabel ed.1 == label) |>.length
    match ex with
    | some ed =>
      IO.println s!"  {label}: {cnt} edge(s); e.g. {traceStr ed}; orphaned msgs {orphanMsgsStr ed.2.2}"
    | none => pure ()

  -- Invariant checks.
  for (name, check) in hardInvariants do
    let violators := states.filter (fun s => !check s)
    if violators.isEmpty then
      IO.println s!"[Teamwork explore] invariant PASS: {name} holds in all {states.length} explored states"
    else
      IO.println s!"[Teamwork explore] invariant VIOLATION: {name} fails in {violators.length} explored state(s); first counter-trace:"
      match violators with
      | v :: _ =>
        IO.println s!"  state: {stateSummary v}"
        let incoming := edges.find? (fun ed => decide (ed.2.2 = v))
        match incoming with
        | some ed => IO.println s!"  {traceStr ed}"
        | none => IO.println s!"  (initial state)"
      | [] => pure ()
  for (name, check) in relativizedInvariants do
    let violators := states.filter (fun s => !check s)
    if violators.isEmpty then
      IO.println s!"[Teamwork explore] invariant PASS (no witness fired): {name} holds in all {states.length} explored states"
    else
      IO.println s!"[Teamwork explore] invariant VIOLATION (EXPECTED — relativized preservation theorem; Go-faithful BugLedger material, not an explorer failure): {name} fails in {violators.length} explored state(s); first witness trace:"
      match violators with
      | v :: _ =>
        IO.println s!"  state: {stateSummary v}"
        let incoming := edges.find? (fun ed => decide (ed.2.2 = v))
        match incoming with
        | some ed => IO.println s!"  {traceStr ed}; orphaned msgs {orphanMsgsStr v}"
        | none => IO.println s!"  (initial state)"
      | [] => pure ()

  -- Targeted trace verification: complete BFS over the reduced documented-trace
  -- event surface (the main search above is truncated at depth 6 / 20000 states).
  let traceCap := 50000
  let traceMaxDepth := 8   -- sanityS7 (start->2 spawns->idle->task->update->gate) is depth 7
  let traceStates := bfsReachable initialState traceEvents traceMaxDepth traceCap
  IO.println s!"[Teamwork explore] trace-verification pass: BFS over the documented-trace event surface ({traceEvents.length} events, depth <= {traceMaxDepth}, cap {traceCap}): {traceStates.length} states"
  if traceStates.length >= traceCap then
    IO.println s!"[Teamwork explore] WARNING: trace-verification pass hit its cap — results truncated"
  IO.println s!"[Teamwork explore]   sanity trace state re-reached: sanityS7={memState traceStates sanityS7}"
  IO.println s!"[Teamwork explore]   race1 witness state re-reached: race1S2={memState traceStates race1S2}"
  IO.println s!"[Teamwork explore]   race2 branches re-reached: restartFailure(race2S4)={memState traceStates race2S4} restartSuccess(race2S5)={memState traceStates race2S5} restartDeactivated(race2S6)={memState traceStates race2S6}"
  IO.println s!"[Teamwork explore]   race3 witness state re-reached: race3S2={memState traceStates race3S2}"
  IO.println s!"[Teamwork explore]   kill-orphan trace state re-reached: killOrphanS3={memState traceStates killOrphanS3}"
  IO.println s!"[Teamwork explore]   stop-orphan trace state re-reached: stopOrphanS3={memState traceStates stopOrphanS3}"

end Teamwork.Explore