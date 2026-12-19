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
import Autoresearch.Model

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

/-- Optional keyword field: `none` when the keyword is absent (slice L4:
`LogExperiment :justification`), otherwise the Option String decoding of its
value. -/
private def fieldOptStr (items : Array Sexp.Sexp) (name : String) :
    Except String (Option String) :=
  match items.findIdx? (fun (t : Sexp.Sexp) => match t with | .kw n => n == name | _ => false) with
  | none => .ok none
  | some i =>
      match (items[i+1]? : Option Sexp.Sexp) with
      | some v => decodeOptStr v
      | none => .error s!":field {name} has no value"

/-- Optional boolean keyword field: `default` when the keyword is absent
(e.g. `LogExperiment :judgeApproved`), otherwise the Bool decoding of its value. -/
private def fieldOptBool (items : Array Sexp.Sexp) (name : String) (default : Bool) :
    Except String Bool :=
  match items.findIdx? (fun (t : Sexp.Sexp) => match t with | .kw n => n == name | _ => false) with
  | none => .ok default
  | some i =>
      match (items[i+1]? : Option Sexp.Sexp) with
      | some (.bool b) => .ok b
      | some t => .error s!"field :{name}: expected true/false, got {showT t}"
      | none => .error s!":field {name} has no value"

/-- Unknown-argument rejection (slice L4, T2 finding m4): every keyword of an
autoresearch event argument list must be in the pinned set (README event
table). A typo'd or stale argument errors instead of being silently ignored —
`:justification` in particular must never decode as missing by accident. -/
private def checkKnownArgs (evName : String) (allowed : Array String)
    (args : Array Sexp.Sexp) : Except String Unit := do
  -- keyword positions are the even indices; values (odd) are type-checked
  -- by the field decoders below.
  let mut i := 0
  while i < args.size do
    match args[i]? with
    | some (.kw n) =>
        if !allowed.contains n then
          .error s!"event {evName}: unknown argument :{n} (T2 m4: unknown args error, never ignored; pinned set: README event table)"
    | some t => .error s!"event {evName}: expected keyword arguments, got {showT t}"
    | none => pure ()
    i := i + 2
  pure ()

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

/-! ## Autoresearch decoders (slice A8; `Autoresearch/Model.lean` constructors) -/

/-- Option Nat encoding: `none` symbol or a bare non-negative integer
(the README's Option String rule extended to Nat; hub waiter `deadline`,
`maxIterations`, `exitCode`). -/
private def decodeOptNat (t : Sexp.Sexp) : Except String (Option Nat) :=
  match t with
  | .sym "none" => .ok none
  | .int n =>
      match n.toNat? with
      | some k => .ok (some k)
      | none => .error s!"Option Nat: negative integer {n}"
  | _ => .error "Option Nat: expected `none` or a non-negative integer"

/-- Option Int encoding: `none` symbol or a bare integer (`parsedMetric`; real
metrics are floats, the model stores the Int proxy — negative values allowed). -/
private def decodeOptInt (t : Sexp.Sexp) : Except String (Option Int) :=
  match t with
  | .sym "none" => .ok none
  | .int n => .ok (some n)
  | _ => .error "Option Int: expected `none` or an integer"

private def decodeMetricDirection (s : String) : Except String Autoresearch.MetricDirection :=
  match s with
  | "Lower" => .ok .Lower
  | "Higher" => .ok .Higher
  | _ => .error s!"unknown MetricDirection symbol {s}"

private def decodeRunStage (s : String) : Except String Autoresearch.RunStage :=
  match s with
  | "Pending" => .ok .Pending
  | "Completed" => .ok .Completed
  | "Logged" => .ok .Logged
  | _ => .error s!"unknown RunStage symbol {s}"

-- LogStatus constructors are lower-case in Lean; fixtures use the exact
-- constructor casing (README rule), so the symbols are `keep|discard|crash|checksFailed`.
private def decodeLogStatus (s : String) : Except String Autoresearch.LogStatus :=
  match s with
  | "keep" => .ok .keep
  | "discard" => .ok .discard
  | "crash" => .ok .crash
  | "checksFailed" => .ok .checksFailed
  | _ => .error s!"unknown LogStatus symbol {s}"

def decodeRun (t : Sexp.Sexp) : Except String Autoresearch.Run :=
  match t with
  | .list items => do
      let _ ← checkHead items "Run"
      let id ← fieldStr items "id"
      let sg ← fieldNat items "segment"
      let stg ← fieldSym items "stage"
      let st ← decodeRunStage stg
      let ecT ← field items "exitCode"
      let ec ← decodeOptNat ecT
      let pmT ← field items "parsedMetric"
      let pm ← decodeOptInt pmT
      let lsT ← field items "logStatus"
      let ls ← match lsT with
        | .sym "none" => pure (none : Option Autoresearch.LogStatus)
        | _ => do
            let lsSym ← fieldSymOf lsT "logStatus"
            pure (some (← decodeLogStatus lsSym))
      pure { id := id, segment := sg, stage := st, exitCode := ec,
             parsedMetric := pm, logStatus := ls }
  | _ => .error "Run: expected a list"
where
  /-- `fieldSym` on a term we already have (not an items array). -/
  fieldSymOf (t : Sexp.Sexp) (name : String) : Except String String :=
    match t with
    | .sym s => .ok s
    | _ => .error s!"field :{name}: expected a symbol"

def decodeSession (t : Sexp.Sexp) : Except String Autoresearch.Session :=
  match t with
  | .list items => do
      let _ ← checkHead items "Session"
      let br ← fieldStr items "branch"
      let c ← fieldBool items "closed"
      pure { branch := br, closed := c }
  | _ => .error "Session: expected a list"

/-- Surveyed escalation record (slice L4, note 16): keyword fields mirror the
`Escalation` declaration order. -/
def decodeEscalation (t : Sexp.Sexp) : Except String Autoresearch.Escalation :=
  match t with
  | .list items => do
      let _ ← checkHead items "Escalation"
      let sm ← fieldStr items "summary"
      let dsT ← field items "directions"
      let ds ← decodeStringList dsT "directions"
      pure { summary := sm, directions := ds }
  | _ => .error "Escalation: expected a list"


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

/-- `(AutoresearchState :toState <State form> ...)` — the inherited Teamwork
state is nested under `:toState` and decoded with the existing `decodeState`;
the autoresearch fields follow in `Autoresearch.State` declaration order. -/
def decodeAutoresearchState (t : Sexp.Sexp) : Except String Autoresearch.State :=
  match t with
  | .list items => do
      let _ ← checkHead items "AutoresearchState"
      let tsT ← field items "toState"
      let tw ← decodeState tsT
      let so ← fieldBool items "sessionOpened"
      let g ← fieldStr items "goal"
      let ds ← fieldSym items "metricDirection"
      let d ← decodeMetricDirection ds
      let capT ← field items "maxIterations"
      let cap ← decodeOptNat capT
      let sg ← fieldNat items "segment"
      let runsT ← field items "runs"
      let rs ← match runsT with
        | .list xs => do pure (← xs.mapM decodeRun)
        | _ => .error "runs: expected a list"
      let blT ← field items "baseline"
      let bl ← decodeOptStr blT
      let nt ← fieldStr items "notes"
      let ar ← fieldBool items "armedResume"
      let pi ← fieldBool items "pendingInput"
      let nc ← fieldNat items "nudgeCount"
      let be ← fieldBool items "budgetExhausted"
      let sessT ← field items "sessions"
      let ss ← match sessT with
        | .list xs => do pure (← xs.mapM decodeSession)
        | _ => .error "sessions: expected a list"
      let ab ← fieldStr items "activeBranch"
      let escT ← field items "escalations"
      let escs ← match escT with
        | .list xs => do pure (← xs.mapM decodeEscalation)
        | _ => .error "escalations: expected a list"
      pure { toState := tw, sessionOpened := so, goal := g, metricDirection := d,
             maxIterations := cap, segment := sg, runs := rs.toList, baseline := bl,
             notes := nt, armedResume := ar, pendingInput := pi, nudgeCount := nc,
             budgetExhausted := be, sessions := ss.toList, activeBranch := ab,
             escalations := escs.toList }
  | _ => .error "AutoresearchState: expected a list"

/-! ## Initial sorts and fixture evaluation -/

/-- The `initial` sort of a fixture: which Lean domain it decodes into. -/
inductive SortVal where
  | ledger (ls : List GateEntry)
  | tasks (ts : List Task)
  | watchdog (wd : Watchdog)
  | state (s : State)
  | hub (s : Hub.State)
  | autoresearchState (s : Autoresearch.State)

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
  | "AutoresearchState" => SortVal.autoresearchState <$> decodeAutoresearchState t
  | n => .error s!"unknown initial sort {n} (pinned: Ledger, Tasks, Watchdog, State, HubState, AutoresearchState)"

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

private def requireAutoresearchState (sv : SortVal) (name : String) :
    Except String Autoresearch.State :=
  match sv with
  | .autoresearchState s => .ok s
  | _ => .error s!"event {name}: requires an (AutoresearchState ...) initial sort"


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

/-- Verify one autoresearch fixture: `(outcome false)` pins a blocked guard
(README: no transition allowed); otherwise the guard must hold and the
expected `(AutoresearchState ...)` must equal the model's effect result. -/
private def arApply (sv : SortVal) (evName sortName : String) (expected : Sexp.Sexp)
    (guard : Autoresearch.State → Bool)
    (effect : Autoresearch.State → Autoresearch.State) : Except String Unit := do
  let st ← requireAutoresearchState sv evName
  match expected with
  | .list #[.sym "outcome", .bool false] =>
      if guard st = false then .ok ()
      else .error s!"{evName}: guard holds; a transition fixture must expect the resulting (AutoresearchState ...)"
  | _ => do
      let _ ← ensure (guard st = true)
        s!"{evName}: guard blocked; a blocked-event fixture must expect (outcome false)"
      let expSv ← decodeExpectedSort sortName expected
      match expSv with
      | .autoresearchState expSt =>
          if effect st != expSt then
            .error s!"{evName}: model outcome does not match the fixture's expected state"
          else
            .ok ()
      | _ => .error s!"{evName}: expected outcome must be an (AutoresearchState ...)"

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
  | "StartAutoresearch" => do
      let _ ← checkKnownArgs evName #["goal"] args
      let g ← fieldStr args "goal"
      arApply sv evName sortName expected Autoresearch.startAutoresearchGuard
        (Autoresearch.startAutoresearchEffect · g)
  | "InitExperiment" => do
      let _ ← checkKnownArgs evName #["direction", "cap"] args
      let ds ← fieldSym args "direction"
      let d ← decodeMetricDirection ds
      let capT ← field args "cap"
      let cap ← decodeOptNat capT
      arApply sv evName sortName expected Autoresearch.initExperimentGuard
        (Autoresearch.initExperimentEffect · d cap)
  | "RunExperiment" => do
      let _ ← checkKnownArgs evName #["runId"] args
      let rid ← fieldStr args "runId"
      arApply sv evName sortName expected (Autoresearch.runExperimentGuard · rid)
        (Autoresearch.runExperimentEffect · rid)
  | "RunComplete" => do
      let _ ← checkKnownArgs evName #["runId", "exitCode", "parsedMetric"] args
      let rid ← fieldStr args "runId"
      let ec ← fieldNat args "exitCode"
      let pmT ← field args "parsedMetric"
      let pm ← decodeOptInt pmT
      arApply sv evName sortName expected (Autoresearch.runCompleteGuard · rid)
        (Autoresearch.runCompleteEffect · rid ec pm)
  | "LogExperiment" => do
      -- `:justification` (missing = none, note 17) and `:judgeApproved`
      -- (missing = true) are optional and decoded, never silently ignored
      -- (T2 m4); the effect stays 3-arg (event-local).
      let _ ← checkKnownArgs evName #["runId", "status", "justification", "judgeApproved"] args
      let rid ← fieldStr args "runId"
      let ss ← fieldSym args "status"
      let st ← decodeLogStatus ss
      let j ← fieldOptStr args "justification"
      let ja ← fieldOptBool args "judgeApproved" true
      arApply sv evName sortName expected (Autoresearch.logExperimentGuard · rid st j ja)
        (Autoresearch.logExperimentEffect · rid st)
  | "ContinueLoop" => do
      let _ ← checkKnownArgs evName #[] args
      arApply sv evName sortName expected Autoresearch.continueLoopGuard
        Autoresearch.continueLoopEffect
  | "BudgetExhausted" => do
      let _ ← checkKnownArgs evName #[] args
      arApply sv evName sortName expected Autoresearch.budgetExhaustedGuard
        Autoresearch.budgetExhaustedEffect
  | "ClearAutoresearch" => do
      let _ ← checkKnownArgs evName #["branch"] args
      let br ← fieldStr args "branch"
      arApply sv evName sortName expected (Autoresearch.clearAutoresearchGuard · br)
        (Autoresearch.clearAutoresearchEffect · br)
  | "Escalate" => do
      let _ ← checkKnownArgs evName #["summary", "directions"] args
      let sm ← fieldStr args "summary"
      let dsT ← field args "directions"
      let ds ← decodeStringList dsT "directions"
      arApply sv evName sortName expected (Autoresearch.escalateGuard · ds)
        (Autoresearch.escalateEffect · sm ds)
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
    "hub-f5-reporter-blocked",
    "autoresearch-happy-start", "autoresearch-happy-init", "autoresearch-happy-run",
    "autoresearch-happy-complete", "autoresearch-happy-keep", "autoresearch-cap-mode-off",
    "autoresearch-cap-block", "autoresearch-keep-gate-dirty-block",
    "autoresearch-keep-gate-exit-block",
    "autoresearch-keep-gate-no-metric-block", "autoresearch-log-crash-dirty",
    "autoresearch-double-pending-block", "autoresearch-duplicate-run-id-block",
    "autoresearch-cross-segment-log-block", "autoresearch-cross-branch-clear",
    "autoresearch-clear-no-session-block", "autoresearch-nudge-cap-block",
    "autoresearch-budget-stop", "autoresearch-stale-arm-block",
    "autoresearch-escalation-unsurveyed-block", "autoresearch-escalation-surveyed-ok",
    "autoresearch-plateau-continue-ok", "autoresearch-keep-unjustified-block",
    "autoresearch-keep-justified-ok"]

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
