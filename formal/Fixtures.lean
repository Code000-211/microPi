/-
Behavioral fixture corpus verification (slice S8).

Parses every `formal/fixtures/*.csexp` with the pinned Sexp parser, checks
the fixture schema shape pinned in `formal/fixtures/README.md`, asserts
write->parse->write byte idempotence, and runs each fixture's probe/event
through the ACTUAL Lean model functions (`Teamwork.Model`) so the fixtures'
`(expected ...)` outcomes are verified, not just parsed.

The decoders here pin the fixture encoding to the model constructors
(`GateEntry`, `Task`, `Watchdog`, `State` in `Teamwork/Model/State.lean`;
guards/effects in `Teamwork/Model/Transition.lean`; plus the Hub model
(`Job`, `Waiter`, `HubMessage`, `Hub.State` in `Hub/State.lean`; guards/effects
in `Hub/Transition.lean`, 'Hardened wait' S4/T4). Note there is no
`:maxRestarts` field anywhere — `State.lean` reads the constant
`maxTeamworkRestarts` directly.

Run from `formal/`: `lake build Fixtures` (reads `./fixtures` relative to the cwd).
-/
import Sexp
import Teamwork.Model.State
import Hub.State
import Hub.Transition
import Teamwork.Model.Transition

open Teamwork.Model

namespace Fixtures

/-! ## Field helpers -/

/-- Error-message rendering of a term (Sexp has no ToString). -/
private partial def showT (t : Sexp.Sexp) : String :=
  match t with
  | .str s => s!"\"{s}\""
  | .kw n => s!":{n}"
  | .sym n => n
  | .bool b => toString b
  | .int n => toString n
  | .list xs => "(" ++ String.join (xs.map (fun x => showT x ++ " ")).toList ++ ")"

private def field (items : Array Sexp.Sexp) (name : String) : Except String Sexp.Sexp :=
  match items.findIdx? (fun (t : Sexp.Sexp) => match t with | .kw n => n == name | _ => false) with
  | some i =>
      match (items[i+1]? : Option Sexp.Sexp) with
      | some v => .ok v
      | none => .error s!"field :{name} has no value"
  | none => .error s!"missing required field :{name}"

private def fieldStr (items : Array Sexp.Sexp) (name : String) : Except String String := do
  match ← field items name with
  | .str s => .ok s
  | t => .error s!"field :{name}: expected a string, got {showT t}"

private def fieldNat (items : Array Sexp.Sexp) (name : String) : Except String Nat := do
  match ← field items name with
  | .int n =>
      match n.toNat? with
      | some k => .ok k
      | none => .error s!"field :{name}: negative integer {n}"
  | t => .error s!"field :{name}: expected an integer, got {showT t}"

private def fieldBool (items : Array Sexp.Sexp) (name : String) : Except String Bool := do
  match ← field items name with
  | .bool b => .ok b
  | t => .error s!"field :{name}: expected true/false, got {showT t}"

private def fieldSym (items : Array Sexp.Sexp) (name : String) : Except String String := do
  match ← field items name with
  | .sym s => .ok s
  | t => .error s!"field :{name}: expected a symbol, got {showT t}"

/-- Option String encoding (README): `none` symbol or a bare quoted string. -/
private def decodeOptStr (t : Sexp.Sexp) : Except String (Option String) :=
  match t with
  | .sym "none" => .ok none
  | .str s => .ok (some s)
  | _ => .error "expected `none` or a quoted string (pinned Option String encoding)"

private def checkHead (items : Array Sexp.Sexp) (name : String) : Except String Unit :=
  match (items[0]? : Option Sexp.Sexp) with
  | some (.sym n) => if n == name then .ok () else .error s!"expected head {name}, got symbol {n}"
  | some t => .error s!"expected head {name}, got {showT t}"
  | none => .error s!"empty list, expected head {name}"

/-- `ensure cond msg` fails with `msg` when `cond` is false. -/
private def ensure (cond : Bool) (msg : String) : Except String Unit :=
  if cond then .ok () else .error msg

private def decodeStringList (t : Sexp.Sexp) (what : String) : Except String (List String) :=
  match t with
  | .list ds => do
      let ss ← ds.mapM fun (d : Sexp.Sexp) => match d with | .str s => .ok s | _ => .error s!"{what}: expected strings"
      pure ss.toList
  | _ => .error s!"{what}: expected a list"

/-! ## Enum decoders (bare capitalized symbols; Lean constructor names) -/

private def decodeRole (s : String) : Except String Role :=
  match s with
  | "Sentinel" => .ok .Sentinel
  | "Orchestrator" => .ok .Orchestrator
  | "Worker" => .ok .Worker
  | "Researcher" => .ok .Researcher
  | "Architect" => .ok .Architect
  | "Implementer" => .ok .Implementer
  | "Challenger" => .ok .Challenger
  | "Verifier" => .ok .Verifier
  | "Auditor" => .ok .Auditor
  | "Explorer" => .ok .Explorer
  | _ => .error s!"unknown Role symbol {s}"

private def decodePhase (s : String) : Except String Phase :=
  match s with
  | "Running" => .ok .Running
  | "Idle" => .ok .Idle
  | "Terminal" => .ok .Terminal
  | _ => .error s!"unknown Phase symbol {s}"

private def decodeTaskStatus (s : String) : Except String TaskStatus :=
  match s with
  | "Pending" => .ok .Pending
  | "InProgress" => .ok .InProgress
  | "Review" => .ok .Review
  | "Done" => .ok .Done
  | "Blocked" => .ok .Blocked
  | _ => .error s!"unknown TaskStatus symbol {s}"

private def decodeGateRole (s : String) : Except String GateRole :=
  match s with
  | "Reviewer" => .ok .Reviewer
  | "Challenger" => .ok .Challenger
  | "Auditor" => .ok .Auditor
  | _ => .error s!"unknown GateRole symbol {s}"

private def decodeVerdict (s : String) : Except String Verdict :=
  match s with
  | "Approve" => .ok .Approve
  | "Clean" => .ok .Clean
  | "Reject" => .ok .Reject
  | "Fail" => .ok .Fail
  | _ => .error s!"unknown Verdict symbol {s} (fixtures never emit PASS; see ORACLE_DESIGN.md)"

/-! ## Hub model enum decoders ('Hardened wait' S4/T4) -/

def decodeHubJobStatus (s : String) : Except String Hub.JobStatus :=
  match s with
  | "Running" => .ok .Running
  | "Idle" => .ok .Idle
  | "Terminal" => .ok .Terminal
  | _ => .error s!"unknown Hub.JobStatus symbol {s}"

def decodeHubJobKind (s : String) : Except String Hub.JobKind :=
  match s with
  | "Bash" => .ok .Bash
  | "Subagent" => .ok .Subagent
  | _ => .error s!"unknown Hub.JobKind symbol {s}"

def decodeHubReporter (s : String) : Except String Hub.Reporter :=
  match s with
  | "None" => .ok .None
  | "Wait" => .ok .Wait
  | "Bash" => .ok .Bash
  | "Message" => .ok .Message
  | _ => .error s!"unknown Hub.Reporter symbol {s}"

/-- Option Nat encoding: `none` symbol or a bare non-negative integer
(the README's Option String rule extended to Nat; hub waiter `deadline`). -/
private def decodeOptNat (t : Sexp.Sexp) : Except String (Option Nat) :=
  match t with
  | .sym "none" => .ok none
  | .int n =>
      match n.toNat? with
      | some k => .ok (some k)
      | none => .error s!"Option Nat: negative integer {n}"
  | _ => .error "Option Nat: expected `none` or a non-negative integer"

/-! ## Record decoders (keyword fields mirror State.lean declaration order) -/

def decodeGateEntry (t : Sexp.Sexp) : Except String GateEntry :=
  match t with
  | .list items => do
      let _ ← checkHead items "GateEntry"
      let ms ← fieldStr items "milestone"
      let it ← fieldNat items "iteration"
      -- Fixture domain restriction (ORACLE_DESIGN.md §3.1): Go coerces
      -- iteration <= 0 to 1; fixtures stay in the Lean Nat domain.
      let _ ← ensure (it ≥ 1)
        s!"GateEntry :iteration must be >= 1 (ORACLE_DESIGN.md domain restrictions), got {it}"
      let rs ← fieldSym items "role"
      let r ← decodeGateRole rs
      let vs ← fieldSym items "verdict"
      let v ← decodeVerdict vs
      pure { milestone := ms, iteration := it, role := r, verdict := v }
  | _ => .error "GateEntry: expected a list"

def decodeTask (t : Sexp.Sexp) : Except String Task :=
  match t with
  | .list items => do
      let _ ← checkHead items "Task"
      let id ← fieldStr items "id"
      let ss ← fieldSym items "status"
      let st ← decodeTaskStatus ss
      let depsT ← field items "dependsOn"
      let deps ← decodeStringList depsT "dependsOn"
      let as ← field items "assignee"
      let a ← decodeOptStr as
      pure { id := id, status := st, dependsOn := deps, assignee := a }
  | _ => .error "Task: expected a list"

def decodeMessage (t : Sexp.Sexp) : Except String Message :=
  match t with
  | .list items => do
      let _ ← checkHead items "Message"
      let snd ← fieldStr items "sender"
      let rcv ← fieldStr items "recipient"
      let bdy ← fieldStr items "body"
      pure { sender := snd, recipient := rcv, body := bdy }
  | _ => .error "Message: expected a list"

def decodeAgent (t : Sexp.Sexp) : Except String Agent :=
  match t with
  | .list items => do
      let _ ← checkHead items "Agent"
      let id ← fieldStr items "id"
      let rs ← fieldSym items "role"
      let r ← decodeRole rs
      let ps ← fieldSym items "phase"
      let p ← decodePhase ps
      let parT ← field items "parent"
      let par ← decodeOptStr parT
      let inbT ← field items "inbox"
      let inb ← match inbT with
        | .list ms => do pure (← ms.mapM decodeMessage)
        | _ => .error "inbox: expected a list"
      let wtT ← field items "worktree"
      let wt ← decodeOptStr wtT
      pure { id := id, role := r, phase := p, parent := par, inbox := inb.toList, worktree := wt }
  | _ => .error "Agent: expected a list"

def decodeWorktreeRec (t : Sexp.Sexp) : Except String WorktreeRec :=
  match t with
  | .list items => do
      let _ ← checkHead items "WorktreeRec"
      let br ← fieldStr items "branch"
      let sid ← fieldStr items "subagentId"
      let m ← fieldBool items "merged"
      pure { branch := br, subagentId := sid, merged := m }
  | _ => .error "WorktreeRec: expected a list"

def decodeOrchestratorSlot (t : Sexp.Sexp) : Except String OrchestratorSlot :=
  match t with
  | .list items => do
      let _ ← checkHead items "OrchestratorSlot"
      let agT ← field items "agent"
      let ag ← decodeOptStr agT
      let ta ← fieldBool items "teamworkActive"
      let sa ← fieldBool items "swarmActive"
      pure { agent := ag, teamworkActive := ta, swarmActive := sa }
  | _ => .error "OrchestratorSlot: expected a list"

def decodeObjective (t : Sexp.Sexp) : Except String Objective :=
  match t with
  | .list items => do
      let _ ← checkHead items "Objective"
      let reqT ← field items "requirements"
      let reqs ← decodeStringList reqT "requirements"
      let covT ← field items "covered"
      let cov ← decodeStringList covT "covered"
      pure { requirements := reqs, covered := cov }
  | _ => .error "Objective: expected a list"

def decodeWatchdog (t : Sexp.Sexp) : Except String Watchdog :=
  match t with
  | .list items => do
      let _ ← checkHead items "Watchdog"
      let rc ← fieldNat items "restartCount"
      pure { restartCount := rc }
  | _ => .error "Watchdog: expected a list"

def decodeState (t : Sexp.Sexp) : Except String State :=
  match t with
  | .list items => do
      let _ ← checkHead items "State"
      let agT ← field items "agents"
      let ags ← match agT with
        | .list xs => do pure (← xs.mapM decodeAgent)
        | _ => .error "agents: expected a list"
      let orchT ← field items "orchestrator"
      let orch ← decodeOrchestratorSlot orchT
      let tkT ← field items "tasks"
      let tks ← match tkT with
        | .list xs => do pure (← xs.mapM decodeTask)
        | _ => .error "tasks: expected a list"
      let glT ← field items "gateLedger"
      let gl ← match glT with
        | .list xs => do pure (← xs.mapM decodeGateEntry)
        | _ => .error "gateLedger: expected a list"
      let objT ← field items "objective"
      let obj ← decodeObjective objT
      let wdT ← field items "watchdog"
      let wd ← decodeWatchdog wdT
      let wtrT ← field items "worktrees"
      let wtrs ← match wtrT with
        | .list xs => do pure (← xs.mapM decodeWorktreeRec)
        | _ => .error "worktrees: expected a list"
      let vc ← fieldBool items "victoryConfirmed"
      pure { agents := ags.toList, orchestrator := orch, tasks := tks.toList,
             gateLedger := gl.toList, objective := obj, watchdog := wd,
             worktrees := wtrs.toList, victoryConfirmed := vc }
  | _ => .error "State: expected a list"

/-! ## Hub model record decoders ('Hardened wait' S4/T4) -/

/-- Hub mailbox message (Hub.HubMessage): keyword fields mirror the
State.lean declaration order. -/
def decodeHubMessage (t : Sexp.Sexp) : Except String Hub.HubMessage :=
  match t with
  | .list items => do
      let _ ← checkHead items "HubMessage"
      let i ← fieldStr items "id"
      let snd ← fieldStr items "sender"
      let rcv ← fieldStr items "recipient"
      let b ← fieldStr items "body"
      pure { id := i, sender := snd, recipient := rcv, body := b }
  | _ => .error "HubMessage: expected a list"

/-- Hub job row (Hub.Job). -/
def decodeHubJob (t : Sexp.Sexp) : Except String Hub.Job :=
  match t with
  | .list items => do
      let _ ← checkHead items "Job"
      let i ← fieldStr items "id"
      let ks ← fieldSym items "kind"
      let k ← decodeHubJobKind ks
      let own ← fieldStr items "owner"
      let sts ← fieldSym items "status"
      let st ← decodeHubJobStatus sts
      let rs ← fieldSym items "reporter"
      let r ← decodeHubReporter rs
      let pr ← fieldBool items "pendingReport"
      let adT ← field items "addressed"
      let ad ← match adT with
        | .list ms => do pure (← ms.mapM decodeHubMessage)
        | _ => .error "addressed: expected a list"
      pure { id := i, kind := k, owner := own, status := st, reporter := r,
             pendingReport := pr, addressed := ad.toList }
  | _ => .error "Job: expected a list"

/-- Registered wait (Hub.Waiter); `deadline` uses the Option Nat encoding. -/
def decodeHubWaiter (t : Sexp.Sexp) : Except String Hub.Waiter :=
  match t with
  | .list items => do
      let _ ← checkHead items "Waiter"
      let own ← fieldStr items "owner"
      let scT ← field items "scope"
      let sc ← decodeStringList scT "scope"
      let dlT ← field items "deadline"
      let dl ← decodeOptNat dlT
      let pk ← fieldBool items "parked"
      let wk ← fieldBool items "woken"
      pure { owner := own, scope := sc, deadline := dl, parked := pk, woken := wk }
  | _ => .error "Waiter: expected a list"

/-- Full hub state (Hub.State). -/
def decodeHubState (t : Sexp.Sexp) : Except String Hub.State :=
  match t with
  | .list items => do
      let _ ← checkHead items "HubState"
      let jbT ← field items "jobs"
      let jbs ← match jbT with
        | .list xs => do pure (← xs.mapM decodeHubJob)
        | _ => .error "jobs: expected a list"
      let wtT ← field items "waiters"
      let wts ← match wtT with
        | .list xs => do pure (← xs.mapM decodeHubWaiter)
        | _ => .error "waiters: expected a list"
      let msT ← field items "messages"
      let msgs ← match msT with
        | .list xs => do pure (← xs.mapM decodeHubMessage)
        | _ => .error "messages: expected a list"
      pure { jobs := jbs.toList, waiters := wts.toList, messages := msgs.toList }
  | _ => .error "HubState: expected a list"

/-! ## Initial sorts and fixture evaluation -/

/-- The `initial` sort of a fixture: which Lean domain it decodes into. -/
inductive SortVal where
  | ledger (ls : List GateEntry)
  | tasks (ts : List Task)
  | watchdog (wd : Watchdog)
  | state (s : State)
  | hub (s : Hub.State)

def decodeSort (name : String) (t : Sexp.Sexp) : Except String SortVal :=
  match name with
  | "Ledger" => do
      let items ← match t with
        | .list xs => .ok xs
        | _ => .error "Ledger: expected a list of GateEntry"
      let _ ← checkHead items "Ledger"
      let gs ← (items.extract 1 items.size).mapM decodeGateEntry
      pure (SortVal.ledger gs.toList)
  | "Tasks" => do
      let items ← match t with
        | .list xs => .ok xs
        | _ => .error "Tasks: expected a list of Task"
      let _ ← checkHead items "Tasks"
      let tks ← (items.extract 1 items.size).mapM decodeTask
      pure (SortVal.tasks tks.toList)
  | "Watchdog" => SortVal.watchdog <$> decodeWatchdog t
  | "State" => SortVal.state <$> decodeState t
  | "HubState" => SortVal.hub <$> decodeHubState t
  | n => .error s!"unknown initial sort {n} (pinned: Ledger, Tasks, Watchdog, State, HubState)"

private def requireLedger (sv : SortVal) (name : String) : Except String (List GateEntry) :=
  match sv with
  | .ledger ls => .ok ls
  | _ => .error s!"probe {name}: requires a (Ledger ...) initial sort"

private def requireTasks (sv : SortVal) (name : String) : Except String (List Task) :=
  match sv with
  | .tasks ts => .ok ts
  | _ => .error s!"probe {name}: requires a (Tasks ...) initial sort"

private def requireWatchdog (sv : SortVal) (name : String) : Except String Watchdog :=
  match sv with
  | .watchdog wd => .ok wd
  | _ => .error s!"probe {name}: requires a (Watchdog ...) initial sort"

private def checkBoolOutcome (expected : Sexp.Sexp) (r : Bool) : Except String Unit :=
  match expected with
  | .list #[.sym "outcome", .bool b] =>
      if b == r then .ok ()
      else .error s!"model outcome {r} does not match fixture (expected {b})"
  | _ => .error "guard-probe fixtures must expect (outcome true|false)"

/-- The `(expected (outcome <sort-form>))` body of a transition fixture,
decoded in the same sort as `initial` (README rule). -/
private def decodeExpectedSort (sortName : String) (expected : Sexp.Sexp) : Except String SortVal :=
  match expected with
  | .list #[.sym "outcome", body] => decodeSort sortName body
  | _ => .error "transition fixtures must expect (outcome <sort-form>) or (outcome false)"

private def subForm (items : Array Sexp.Sexp) (i : Nat) (name : String) : Except String Sexp.Sexp :=
  match (items[i]? : Option Sexp.Sexp) with
  | some (.list sub) =>
      match (sub[0]? : Option Sexp.Sexp) with
      | some (.sym n) =>
          if n != name then .error s!"expected sub-form ({name} ...)"
          else match (sub[1]? : Option Sexp.Sexp) with
            | some b => .ok b
            | none => .error s!"({name} ...): missing body"
      | _ => .error s!"({name} ...): expected head symbol"
  | _ => .error s!"missing sub-form ({name} ...)"

/-- Evaluate one Hub model event through the actual Hub model functions: a
blocked guard yields `(outcome false)` (README blocked-event convention); a
passing guard yields `(outcome (HubState ...))` compared against the effect
state (canonical-term equality, as in the Teamwork event path). -/
private def evalHubEvent (st : Hub.State) (n : String) (args : Array Sexp.Sexp)
    (expected : Sexp.Sexp) (sortName : String) : Except String Unit := do
  let checkEffect (s' : Hub.State) : Except String Unit := do
    let expSv ← decodeExpectedSort sortName expected
    match expSv with
    | .hub expSt =>
        if s' != expSt then
          .error s!"{n}: model outcome does not match the fixture's expected state"
        else
          .ok ()
    | _ => .error s!"{n}: expected outcome must be a (HubState ...)"
  match n with
  | "SpawnJob" => do
      let jt ← match args[0]? with
        | some jt => .ok jt
        | none => .error "SpawnJob: missing job argument"
      let j ← decodeHubJob jt
      if Hub.spawnJobGuard st j = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.spawnJob st j)
  | "EndJob" => do
      let jid ← fieldStr args "jid"
      if Hub.endJobGuard st jid = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.endJobEffect st jid)
  | "AgentMessage" => do
      let sender ← fieldStr args "sender"
      let to ← fieldStr args "to"
      let body ← fieldStr args "body"
      if Hub.agentMessageGuard st to = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.agentMessageEffect st sender to body)
  | "UserInput" => do
      let to ← fieldStr args "to"
      if Hub.userInputGuard st to = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.userInputEffect st to)
  | "WaitBegin" => do
      let owner ← fieldStr args "owner"
      let scT ← field args "scope"
      let scope ← decodeStringList scT "scope"
      let dur ← fieldNat args "dur"
      if Hub.waitBeginGuard st owner scope dur = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.waitBeginEffect st owner scope dur)
  | "WaitTimeout" => do
      let owner ← fieldStr args "owner"
      if Hub.waitTimeoutGuard st owner = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.waitTimeoutEffect st owner)
  | "Claim" => do
      let claimer ← fieldStr args "claimer"
      let scT ← field args "scope"
      let scope ← decodeStringList scT "scope"
      let byS ← fieldSym args "byR"
      let byR ← decodeHubReporter byS
      if Hub.claimGuard st claimer scope = false then
        checkBoolOutcome expected false
      else
        checkEffect (Hub.claimEffect st claimer scope byR)
  | _ => .error s!"unknown Hub event {n}"

/-- Evaluate one fixture's probe/event through the real model functions and
compare with the fixture's `(expected ...)`. -/
private def evalFixture (sv : SortVal) (sortName evName : String)
    (args : Array Sexp.Sexp) (expected : Sexp.Sexp) : Except String Unit :=
  match evName with
  | "gateIterationPassed" => do
      let ls ← requireLedger sv evName
      let ms ← fieldStr args "milestone"
      let it ← fieldNat args "iteration"
      checkBoolOutcome expected (gateIterationPassed ls ms it)
  | "anyGatePassed" => do
      let ls ← requireLedger sv evName
      let ms ← fieldStr args "milestone"
      checkBoolOutcome expected (anyGatePassed ls ms)
  | "depsSatisfied" => do
      let ts ← requireTasks sv evName
      let tid ← fieldStr args "taskId"
      let t ← match ts.find? (fun x => x.id == tid) with
        | some x => .ok x
        | none => .error s!"depsSatisfied: no task with id {tid}"
      checkBoolOutcome expected (depsSatisfied ts t)
  | "restartCapReached" => do
      let wd ← requireWatchdog sv evName
      checkBoolOutcome expected (restartCapReached { initialState with watchdog := wd })
  | n => do
      -- Hub model event ('Hardened wait' S4/T4): requires a (HubState ...) sort.
      match n with
      | "SpawnJob" | "EndJob" | "AgentMessage" | "UserInput"
      | "WaitBegin" | "WaitTimeout" | "Claim" =>
          let hs ← match sv with
            | .hub s => .ok s
            | _ => .error s!"event {n}: requires a (HubState ...) initial sort"
          evalHubEvent hs n args expected sortName
      | _ => do
          -- Protocol event (Event constructor, capitalized): requires a State sort.
          let st ← match sv with
            | .state s => .ok s
            | _ => .error s!"event {n}: requires a (State ...) initial sort"
          match n with
          | "GateRecord" => do
              let ms ← fieldStr args "milestone"
              let it ← fieldNat args "iteration"
              let rs ← fieldSym args "role"
              let r ← decodeGateRole rs
              let vs ← fieldSym args "verdict"
              let v ← decodeVerdict vs
              let _ ← ensure (gateRecordGuard st ms it r v = true)
                "GateRecord: guard blocked; a blocked-event fixture must expect (outcome false)"
              let expSv ← decodeExpectedSort sortName expected
              match expSv with
              | .state expSt =>
                  if gateRecord st ms it r v != expSt then
                    .error "GateRecord: model outcome does not match the fixture's expected state"
                  else
                    .ok ()
              | _ => .error "GateRecord: expected outcome must be a (State ...)"
          | _ => .error s!"unknown probe or event {n} (pinned set: README.md)"

/-- Run one fixture: decode, evaluate through the real model functions, and
compare with the fixture's `(expected ...)`. Returns the claim id. -/
def runFixture (t : Sexp.Sexp) : Except String String :=
  match t with
  | .list items => do
      let _ ← checkHead items "claim"
      let _ ← ensure (items.size == 5)
        s!"expected 5 elements (claim id initial event expected), got {items.size}"
      let id ← match (items[1]? : Option Sexp.Sexp) with
        | some (.sym n) => if n.isEmpty then .error "empty claim id" else .ok n
        | _ => .error "claim id must be a symbol"
      let initial ← subForm items 2 "initial"
      let event ← subForm items 3 "event"
      let expected ← subForm items 4 "expected"
      -- `initial` is the sort form itself, e.g. `(Ledger (GateEntry ...) ...)`;
      -- the head symbol selects the decoder (flat entry lists or keyword fields).
      let sortName ← match initial with
        | .list xs =>
            if xs.isEmpty then .error "initial: empty sort form"
            else match (xs[0]? : Option Sexp.Sexp) with
              | some (.sym n) => .ok n
              | some _ => .error "initial: expected a sort form (SortName ...)"
              | none => .error "initial: empty sort form"
        | _ => .error "initial: expected a sort form (SortName ...)"
      let sv ← decodeSort sortName initial
      let (evName, args) ← match event with
        | .list xs =>
            if xs.isEmpty then .error "event: empty list"
            else match (xs[0]? : Option Sexp.Sexp) with
              | some (.sym n) => .ok (n, xs.extract 1 xs.size)
              | some _ => .error "event head must be a symbol"
              | none => .error "event: empty list"
        | _ => .error "event: expected a list"
      let _ ← evalFixture sv sortName evName args expected
      pure id
  | _ => .error "fixture must be a top-level list"

/-! ## Driver -/

/-- Fixture ids pinned by this slice; the corpus must contain all of them. -/
def pinnedFixtureIds : Array String :=
  #["gate-unanimous-pass", "gate-reject-blocks", "deps-blocked-pending-dep",
    "deps-ok-after-dep-done", "restart-under-cap", "restart-cap-reached",
    "gate-record-approve",
    "hub-incident-post-fix", "hub-bug-a", "hub-bug-b",
    "hub-f5-reporter-blocked"]

/-- Parse, schema-check, and model-verify every fixture; throw on any failure. -/
def runCorpus : IO Unit := do
  let entries ← (System.FilePath.mk "fixtures").readDir
  let files := ((entries.filter (fun e => e.fileName.endsWith ".csexp")).map IO.FS.DirEntry.path)
      |>.qsort (fun a b => a.toString < b.toString)
  if files.isEmpty then
    throw (IO.userError "fixtures-check: no *.csexp files in fixtures/ (run from formal/)")
  let mut failures : Array String := #[]
  let mut seen : Array String := #[]
  for f in files do
    let content ← IO.FS.readFile f
    match Sexp.parse content with
    | .error e => failures := failures.push s!"{f}: parse error: {e}"
    | .ok t =>
        -- Canonical write -> parse -> write byte idempotence.
        let w1 := Sexp.write t
        match Sexp.parse w1 with
        | .error e => failures := failures.push s!"{f}: canonical form failed to re-parse: {e}"
        | .ok t2 =>
            if Sexp.write t2 != w1 then
              failures := failures.push s!"{f}: write->parse->write not idempotent"
        match runFixture t with
        | .error e => failures := failures.push s!"{f}: {e}"
        | .ok id => seen := seen.push id
  for pid in pinnedFixtureIds do
    if !seen.contains pid then
      failures := failures.push s!"pinned fixture id missing from corpus: {pid}"
  if failures.isEmpty then
    IO.println s!"fixtures-check: PASS ({files.size} fixtures, {seen.size} claims verified against the Lean model)"
  else
    for f in failures do
      IO.println f
    IO.println s!"fixtures-check: FAIL ({failures.size} failures)"
    throw (IO.userError "fixtures-check failed")

end Fixtures

/-! ## Build-time corpus verification

Elaborating this module runs the checks above; any parse, schema, idempotence,
or model-outcome mismatch throws and fails the build (`lake build Fixtures`). -/
#eval Fixtures.runCorpus
