/-
Bounded exploration of the µPi background-job hub model ('Hardened wait' S4 / T4).

This module is a LIBRARY module (built with the `Teamwork` lib target via the Hub
glob); its entry point `Hub.Explore.run : IO Unit` is invoked by the root
`lake exe explore` driver (`formal/Explore.lean`).

WHAT THIS DOES
  1. Instantiates the hub model over a FIXED FINITE universe (documented below) so
     the state space is finite: String ids make the raw model infinite per id, so a
     bounded search is only meaningful over a bounded ground instance.
  2. Defines a COMPUTABLE successor relation `successors : State → Event →
     List State` that mirrors the guards of `Hub.stepCase` exactly, and proves the
     SOUNDNESS BRIDGE `successors_sound`:
        s' ∈ successors s e  →  step s e s'
     i.e. the successor enumeration is a provable UNDER-APPROXIMATION of `step`.
     The BFS therefore only ever walks edges that exist in the real transition
     relation: any invariant violation it reports is a genuine model
     counterexample; it can never fabricate one.
  3. Runs a bounded BFS (depth ≤ 4, state cap 5000, dedup by decidable state
     equality) from `initialState` and reports truncation visibly if the cap is hit.
  4. Checks two state predicates on every explored state: `waitWellDefinedB`
     (P1) and `noScopedStealWitnessFreeB` (P3/F5, relativized to the bounded
     owner set). P1 is HARD: its preservation theorem proves it from
     `initialState`. The P3 state predicate is a TAUTOLOGICAL PROBE, not a
     falsification of HU-NO-SCOPED-STEAL: the theorem is edge-wise (no `Claim
     ""` step exists from a scoped-parked state), while the predicate only
     describes states; a PASS here cannot falsify the theorem — the edge-wise
     check of item 6 carries the property.
  5. Checks HU-INTERRUPT-COVERAGE (P2) edge-wise: every explored interrupt edge
     (UserInput(to a) / AgentMessage(to a) / EndJob(j) with j owned or watched by
     a) from a state where `a` has a parked waiter lands in `coveredAfterB s' a`.
  6. Checks HU-NO-SCOPED-STEAL edge-wise: NO explored `Claim ""` (root's
     JobReporter/takeUnreportedIfNoWaiters path) steps from a state with a scoped
     parked waiter — the F5 any-parked-waiter block made computationally visible.
     Blocked-attempt counts are printed as evidence the guard is live.
  7. Verifies reachability of the three documented traces (the sub7/bg2/sub8
     incident, Bug A, Bug B) by a dedicated COMPLETE BFS per trace over the
     reduced documented-trace event surfaces (`incidentTraceEvents`,
     `bugATraceEvents`, `bugBTraceEvents`), since the main search is
     cap/depth-truncated.

GROUND INSTANCE (finite universe — documented instantiation)
  job ids        : bg1, bg2 (root-owned Bash), sub7, sub8 (root-owned Subagent),
                   subA (Subagent owned by sub7)
  owner ids      : "" (root), sub7, sub8, subA
  scopes         : [], [bg1], [bg2], [sub8], [sub7,bg2], [sub8,bg2], [bg1,subA]
                   (the empty scope is enumerated to exercise the P1 guard)
  wait bounds    : 120 (the documented traces' bound; P1 finiteness is proved
                   symbolically for ALL positive bounds in Hub/Transition.lean)
  message bodies : "hi", "report"; senders "", sub7, sub8
  claim scopes   : [], [bg2], [sub8]; reporter tags .Wait / .Message
  (The root ownership token "" and the hub address "root" are kept apart as in Go:
   "root" only appears as a hub ADDRESS inside AgentMessage effects/effects; the
   event surface names owners by their ownership tokens.)

DELIBERATE UNDER-APPROXIMATIONS (all preserve `successors ⊆ step`; documented so
reachability results are scoped to this instance):
  A1. Spawn surface: only the five canonical ground job rows are spawnable (Go's
      Add takes arbitrary Job rows; the model's SpawnJob event carries any Job,
      but the explored surface fixes five). Job-id freshness is still enforced by
      the guard, so duplicate spawns are guard-blocked, never appended twice.
  A2. Wait/claim scope surface: only the seven listed scope sets (Go's
      computeWaitScope produces arbitrary subsets of live job ids; the explored
      surface is a bounded sample). The P1/P3 theorems are stated for ALL scopes.
  A3. Message surface: senders "", sub7, sub8 and bodies "hi"/"report" only;
      the recipient must name a non-terminal job (agentMessageGuard), which keeps
      the root-token addressing paths out of the surface (see Transition.lean
      header — they are outside the modeled surface by design).
  A4. Event surface is finitely enumerated (bounded ids/scopes/bodies above);
      events outside the surface are not explored.
SOUNDNESS is unaffected by A1-A4: `successors_sound` proves every returned state
is a genuine `step` successor for ANY state and ANY enumerated event.

NO COMPLETENESS CLAIMS: the main search is depth/cap-truncated; trace
reachability is verified by the complete reduced-surface BFS (7).
-/
import Hub.Transition

namespace Hub.Explore

open Hub

/-! ## Ground instance -/

/-- Job ids the ground event surface may name. -/
def jobIds : List String := ["bg1", "bg2", "sub7", "sub8", "subA"]

/-- Ownership tokens the ground event surface may name ("" = root session). -/
def ownerIds : List String := ["", "sub7", "sub8", "subA"]

/-- The five canonical spawnable job rows (A1). -/
def groundJobs : List Job :=
  [ jobBash "bg1" ""
  , jobBash "bg2" ""
  , jobSub "sub7" ""
  , jobSub "sub8" ""
  , jobSub "subA" "sub7" ]

/-- Scope sets for WaitBegin/Claim events (A2; [] exercises the P1 guard). -/
def scopeOptions : List (List String) :=
  [ [], ["bg1"], ["bg2"], ["sub8"], ["sub7", "bg2"], ["sub8", "bg2"], ["bg1", "subA"] ]

/-- Bounded message body set (A3). -/
def msgBodies : List String := ["hi", "report"]

/-- The documented wait bound. -/
def waitDur : Nat := 120

/-- Message senders for AgentMessage events (A3). -/
def senderIds : List String := ["", "sub7", "sub8"]

/-- Claimer scopes for Claim events (A2 sample). -/
def claimScopes : List (List String) := [[], ["bg2"], ["sub8"]]

/-- Reporter tags explored on Claim events (display-only; the theorems only
distinguish unclaimed vs claimed). -/
def claimTags : List Reporter := [.Wait, .Message]

/-! ## The finite ground event surface -/

def spawnEvents : List Event := groundJobs.map Event.SpawnJob

def waitBeginEvents : List Event :=
  ownerIds.flatMap fun owner =>
    scopeOptions.map (fun scope => Event.WaitBegin owner scope waitDur)

def endJobEvents : List Event := jobIds.map Event.EndJob

def agentMessageEvents : List Event :=
  senderIds.flatMap fun sender =>
    jobIds.flatMap fun to =>
      msgBodies.map (fun body => Event.AgentMessage sender to body)

def userInputEvents : List Event := ownerIds.map Event.UserInput

def waitTimeoutEvents : List Event := ownerIds.map Event.WaitTimeout

def claimEvents : List Event :=
  ownerIds.flatMap fun claimer =>
    claimScopes.flatMap fun scope =>
      claimTags.map (fun byR => Event.Claim claimer scope byR)

/-- The finite event surface explored (see module header for the universe). -/
def groundEvents : List Event :=
  spawnEvents ++ waitBeginEvents ++ endJobEvents ++ agentMessageEvents
    ++ userInputEvents ++ waitTimeoutEvents ++ claimEvents

/-! ## Computable successor relation (under-approximation of `step`) -/

/-- Successors of `s` under event `e`, mirroring `stepCase` guards exactly. Every
hub effect is deterministic given its event, so each case returns the effect state
when the guard Bool holds and `[]` otherwise. -/
def successors (s : State) (e : Event) : List State :=
  match e with
  | .SpawnJob j =>
      if spawnJobGuard s j then [spawnJob s j] else []
  | .EndJob jid =>
      if endJobGuard s jid then [endJobEffect s jid] else []
  | .AgentMessage sender to body =>
      if agentMessageGuard s to then [agentMessageEffect s sender to body] else []
  | .UserInput to =>
      if userInputGuard s to then [userInputEffect s to] else []
  | .WaitBegin owner scope dur =>
      if waitBeginGuard s owner scope dur then [waitBeginEffect s owner scope dur] else []
  | .WaitTimeout owner =>
      if waitTimeoutGuard s owner then [waitTimeoutEffect s owner] else []
  | .Claim claimer scope byR =>
      if claimGuard s claimer scope then [claimEffect s claimer scope byR] else []

/-! ## Bounded BFS with `decide`-based dedup (Teamwork/Swarm precedent) -/

def memState (l : List State) (s' : State) : Bool :=
  l.any (fun v => decide (v = s'))

def dedupStates (l : List State) : List State :=
  l.foldl (fun acc s' => if memState acc s' then acc else s' :: acc) []

/-- One BFS level expansion: the fresh states reachable from `frontier` in one
step. The state cap is enforced per expansion step, so `visited` never overshoots
the cap by more than one state's successor batch; `run` reports truncation
visibly when the cap is reached. -/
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
reached at depth d. -/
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

/-! ## Edge-level analysis -/

/-- An explored transition edge: (event, source, target). -/
abbrev Edge := Event × State × State

/-- All edges between explored states under the ground event surface. -/
def allEdges (states : List State) : List Edge :=
  states.flatMap fun s =>
    groundEvents.flatMap fun e =>
      (successors s e).map (fun s' => (e, s, s'))

def eventLabel : Event → String
  | .SpawnJob j => s!"SpawnJob {j.id}"
  | .EndJob jid => s!"EndJob {jid}"
  | .AgentMessage sender to body => s!"AgentMessage {sender}->{to} \"{body}\""
  | .UserInput to => s!"UserInput {to}"
  | .WaitBegin owner scope dur => s!"WaitBegin {owner} scope={scope} dur={dur}"
  | .WaitTimeout owner => s!"WaitTimeout {owner}"
  | .Claim claimer scope byR => s!"Claim {claimer} scope={scope} by={byR}"

/-- Does event `e` interrupt agent `a` in state `s`? The three classes of
HU-INTERRUPT-COVERAGE: UserInput(to a), AgentMessage(to a), EndJob(j) with j owned
or watched by a. -/
def interruptsB (s : State) (e : Event) (a : String) : Bool :=
  match e with
  | .UserInput x => x == a
  | .AgentMessage _ to _ => to == a
  | .EndJob jid =>
      match findJob s jid with
      | none => false
      | some j => j.owner == a || watchedByB s a j.id
  | _ => false

/-- Is this edge root's reporter/legacy claim (Claim "")? -/
def edgeIsRootClaim : Edge → Bool
  | (.Claim "" _ _, _, _) => true
  | _ => false

/-- Does state `s` have a scoped parked waiter among the ground owners? -/
def anyScopedParked (s : State) : Bool :=
  ownerIds.any fun a => parkedWaiterOfScopedB s a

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
  | SpawnJob j =>
    simp only [successors] at h
    by_cases hg : spawnJobGuard s j = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | EndJob jid =>
    simp only [successors] at h
    by_cases hg : endJobGuard s jid = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | AgentMessage sender to body =>
    simp only [successors] at h
    by_cases hg : agentMessageGuard s to = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | UserInput to =>
    simp only [successors] at h
    have hg : userInputGuard s to = true := by simp [userInputGuard]
    simp [hg] at h; exact ⟨hg, h⟩
  | WaitBegin owner scope dur =>
    simp only [successors] at h
    by_cases hg : waitBeginGuard s owner scope dur = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | WaitTimeout owner =>
    simp only [successors] at h
    by_cases hg : waitTimeoutGuard s owner = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h
  | Claim claimer scope byR =>
    simp only [successors] at h
    by_cases hg : claimGuard s claimer scope = true
    · simp [hg] at h; exact ⟨hg, h⟩
    · simp [neTrue_eq_false hg] at h

/-! ## Targeted trace verification -/

/-- The exact event surface of the sub7/bg2/sub8 incident trace (same job rows
Transition.lean uses). A COMPLETE BFS over this reduced surface independently
re-reaches incS4; soundness is inherited from `successors_sound`. -/
def incidentTraceEvents : List Event :=
  [ .SpawnJob (jobSub "sub7" "")
  , .SpawnJob (jobBash "bg2" "sub7")
  , .SpawnJob (jobSub "sub8" "sub7")
  , .WaitBegin "sub8" ["bg2"] waitDur
  , .EndJob "bg2" ]

/-- The exact event surface of the Bug A trace (UserInput wakes a parked wait). -/
def bugATraceEvents : List Event :=
  [ .SpawnJob (jobBash "bg1" "")
  , .WaitBegin "" ["bg1"] waitDur
  , .UserInput "" ]

/-- The exact event surface of the Bug B trace (addressed hub message wakes a
parked subagent wait). -/
def bugBTraceEvents : List Event :=
  [ .SpawnJob (jobSub "sub8" "")
  , .WaitBegin "sub8" ["sub8"] waitDur
  , .AgentMessage "" "sub8" "please report" ]

/-! ## Exploration report -/

def stateSummary (s : State) : String :=
  s!"jobs={s.jobs.map (fun j => j.id)} waiters={s.waiters.map (fun w => w.owner)} msgs={s.messages.length}"

/-- **Exploration entry point**, invoked by `lake exe explore`. -/
def run : IO Unit := do
  let maxDepth := 4
  let maxStates := 5000
  IO.println "[Hub explore] bounded BFS over Hub.step (ground instance: jobs bg1/bg2/sub7/sub8/subA, owners \"\"/sub7/sub8/subA, scopes 7 options, dur 120, bodies \"hi\"/\"report\")"
  let levels := bfsReachableLevels initialState groundEvents maxDepth maxStates
  let states := levels.flatten
  let mut cum := 0
  let mut i := 0
  for lvl in levels do
    cum := cum + lvl.length
    IO.println s!"[Hub explore] depth {i}: +{lvl.length} state(s) (cumulative {cum})"
    i := i + 1
  let edges := allEdges states
  IO.println s!"[Hub explore] reachable states (within bounded search: depth <= {maxDepth}, cap {maxStates}): {states.length}"
  IO.println s!"[Hub explore] explored edges (state,event,target triples): {edges.length}"
  if states.length >= maxStates then
    IO.println s!"[Hub explore] WARNING: state cap {maxStates} reached — search TRUNCATED; the counts above are lower bounds, not the full reachable set"
  IO.println s!"[Hub explore] NOTE: depth bound {maxDepth} also truncates; results are scoped to the bounded search, not all reachable states"

  -- P1 / P3 state predicates (P1 HARD: the preservation theorem proves it from
  -- initialState; the P3 state predicate is a tautological probe — the F5
  -- theorem is edge-wise and the item-6 edge check below carries it; the BFS
  -- only walks step edges, so a P1 violation is a real finding).
  let p1Violators := states.filter (fun s => !waitWellDefinedB s)
  if p1Violators.isEmpty then
    IO.println s!"[Hub explore] invariant PASS: waitWellDefinedB (HU-WAIT-WELL-DEFINED) holds in all {states.length} explored states"
  else
    match p1Violators with
    | v :: _ => IO.println s!"[Hub explore] invariant VIOLATION: waitWellDefinedB fails in {p1Violators.length} explored state(s); first: {stateSummary v}"
    | [] => pure ()
  let p3Violators := states.filter (fun s => !noScopedStealWitnessFreeB s ownerIds)
  if p3Violators.isEmpty then
    IO.println s!"[Hub explore] probe PASS: noScopedStealWitnessFreeB (tautological state probe for HU-NO-SCOPED-STEAL; the edge-wise F5 check below carries the property) holds in all {states.length} explored states"
  else
    match p3Violators with
    | v :: _ => IO.println s!"[Hub explore] invariant VIOLATION: noScopedStealWitnessFreeB fails in {p3Violators.length} explored state(s); first: {stateSummary v}"
    | [] => pure ()

  -- P2 edge-wise: interrupt edges from parked states land covered.
  let p2Bad := edges.filter fun ed =>
    ownerIds.any fun a =>
      interruptsB ed.2.1 ed.1 a && parkedWaiterOfB ed.2.1 a && !coveredAfterB ed.2.2 a
  if p2Bad.isEmpty then
    IO.println s!"[Hub explore] HU-INTERRUPT-COVERAGE PASS: all interrupt edges from parked-waiter states land covered (edges checked: {edges.length})"
  else
    match p2Bad with
    | ed :: _ => IO.println s!"[Hub explore] HU-INTERRUPT-COVERAGE VIOLATION: {p2Bad.length} edge(s); first: {eventLabel ed.1}"
    | [] => pure ()

  -- P3 edge-wise: no root claim steals any job claimable by a parked waiter (per-job F5).
  let rootClaims := edges.filter edgeIsRootClaim
  let stealEdges := rootClaims.filter (fun ed =>
    ed.2.1.jobs.any fun j => waiterClaimsJobB ed.2.1 j && !ed.2.2.jobs.contains j)
  if stealEdges.isEmpty then
    IO.println s!"[Hub explore] HU-NO-SCOPED-STEAL PASS: no Claim \"\" edge steals a job claimable by a parked waiter (root claims explored: {rootClaims.length})"
  else
    match stealEdges with
    | ed :: _ => IO.println s!"[Hub explore] HU-NO-SCOPED-STEAL VIOLATION: {stealEdges.length} root-claim edge(s) stole a waiter's job; first: from {stateSummary ed.2.1}"
    | [] => pure ()
  -- F5 guard activity evidence: root-claim attempts blocked by parked waiters.
  let blockedAttempts := states.foldl (fun acc s =>
    acc + claimScopes.length * claimTags.length * (if claimGuard s "" [] then 0 else 1)) 0
  IO.println s!"[Hub explore] F5 evidence: root-claim attempts guard-blocked across explored states: {blockedAttempts}"

  -- Targeted trace verification: a COMPLETE BFS per documented trace over its
  -- reduced event surface (the main search above is truncated).
  let traceCap := 20000
  let traceMaxDepth := 12
  let incStates := bfsReachable initialState incidentTraceEvents traceMaxDepth traceCap
  let bugAStates := bfsReachable initialState bugATraceEvents traceMaxDepth traceCap
  let bugBStates := bfsReachable initialState bugBTraceEvents traceMaxDepth traceCap
  IO.println s!"[Hub explore] trace-verification pass: complete BFS per documented-trace event surface (cap {traceCap}, depth <= {traceMaxDepth}): incident {incStates.length} states, Bug A {bugAStates.length}, Bug B {bugBStates.length}"
  if incStates.length >= traceCap || bugAStates.length >= traceCap || bugBStates.length >= traceCap then
    IO.println s!"[Hub explore] WARNING: a trace-verification pass hit its cap — results truncated"
  IO.println s!"[Hub explore]   incident trace state re-reached: incS4={memState incStates incS4}"
  IO.println s!"[Hub explore]   Bug A trace state re-reached: bugA2={memState bugAStates bugA2}"
  IO.println s!"[Hub explore]   Bug B trace state re-reached: bugB2={memState bugBStates bugB2}"

end Hub.Explore