/-
Lean oracle exe (slice S10): `lake exe spec-oracle`.

Evaluates every behavioral fixture in `fixtures/*.csexp` through the ACTUAL
Lean model functions — the same ones `Fixtures.lean` uses at build time
(`gateIterationPassed`, `anyGatePassed`, `depsSatisfied`, `restartCapReached`,
`gateRecordGuard`/`gateRecord` from `Teamwork.Model`) — and writes canonical
c-sexp outcome files to `fixtures/outcomes/<id>.csexp` using the Sexp
canonical writer. Imports `Fixtures`, so building this exe first re-runs the
S8 build-time corpus check.

CLI convention (must run with `formal/` as the working directory; fixtures
and outcomes are resolved relative to it, same as `Fixtures.lean`):

  lake exe spec-oracle          regenerate: evaluate every fixture, verify its
                                `(expected ...)` against the model, and write
                                `fixtures/outcomes/<id>.csexp` (canonical form)
  lake exe spec-oracle --check  verify: same evaluation, but compare the
                                canonical outcome bytes against the committed
                                outcome files; fail (non-zero exit) on a
                                mismatch, a missing file, or an orphan outcome
                                file. Writes nothing. This is the CI staleness
                                gate (ORACLE_DESIGN.md §4: regenerate-and-diff).

Outcome file shape (board note N10, pinned):

  (result (claim <id>) (outcome <x>))

where `<x>` is `true`/`false` for guard-probe fixtures (and for an event whose
guard blocks), or the canonical sort form (`(State ...)`, `(Tasks ...)`, ...)
for a deterministic transition's effect result, encoded per the fixture schema
in `fixtures/README.md`. One outcome file per fixture id; files are committed.
-/
import Fixtures
import Teamwork.Model.State
import Teamwork.Model.Transition
import Hub.State
import Hub.Transition

open Teamwork.Model

namespace SpecOracle

/-! ## Field helpers (same shapes as `Fixtures.lean`, which keeps them private) -/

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

private def fieldSym (items : Array Sexp.Sexp) (name : String) : Except String String := do
  match ← field items name with
  | .sym s => .ok s
  | t => .error s!"field :{name}: expected a symbol, got {showT t}"

private def ensure (cond : Bool) (msg : String) : Except String Unit :=
  if cond then .ok () else .error msg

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

-- `Fixtures.decodeGateRole`/`decodeVerdict` are private; the enum decoders for
-- event arguments are pinned here identically to `fixtures/README.md`.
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

/-! ## Encoders: model values → c-sexp terms (README field order and casing) -/

private def roleName (r : Role) : String := match r with
  | .Sentinel => "Sentinel" | .Orchestrator => "Orchestrator" | .Worker => "Worker"
  | .Researcher => "Researcher" | .Architect => "Architect" | .Implementer => "Implementer"
  | .Challenger => "Challenger" | .Verifier => "Verifier" | .Auditor => "Auditor"
  | .Explorer => "Explorer"

private def phaseName (p : Phase) : String := match p with
  | .Running => "Running" | .Idle => "Idle" | .Terminal => "Terminal"

private def taskStatusName (s : TaskStatus) : String := match s with
  | .Pending => "Pending" | .InProgress => "InProgress" | .Review => "Review"
  | .Done => "Done" | .Blocked => "Blocked"

private def gateRoleName (r : GateRole) : String := match r with
  | .Reviewer => "Reviewer" | .Challenger => "Challenger" | .Auditor => "Auditor"

private def verdictName (v : Verdict) : String := match v with
  | .Approve => "Approve" | .Clean => "Clean" | .Reject => "Reject" | .Fail => "Fail"

/-- Option String encoding (README): `none` symbol or a bare quoted string. -/
private def encodeOptStr (o : Option String) : Sexp.Sexp :=
  match o with
  | none => .sym "none"
  | some s => .str s

/-- Option Nat / Option Int encodings (slice A8): `none` symbol or an
integer (hub waiter `deadline`; `maxIterations`, `exitCode`, `parsedMetric`). -/
private def encodeOptNat (o : Option Nat) : Sexp.Sexp :=
  match o with
  | none => .sym "none"
  | some n => .int (Int.ofNat n)

private def encodeOptInt (o : Option Int) : Sexp.Sexp :=
  match o with
  | none => .sym "none"
  | some n => .int n

private def encodeStringList (xs : List String) : Sexp.Sexp :=
  .list ((xs.map (fun s => Sexp.Sexp.str s)).toArray)

private def encodeGateEntry (g : GateEntry) : Sexp.Sexp :=
  .list #[.sym "GateEntry", .kw "milestone", .str g.milestone,
    .kw "iteration", .int (Int.ofNat g.iteration),
    .kw "role", .sym (gateRoleName g.role), .kw "verdict", .sym (verdictName g.verdict)]

private def encodeTask (t : Task) : Sexp.Sexp :=
  .list #[.sym "Task", .kw "id", .str t.id, .kw "status", .sym (taskStatusName t.status),
    .kw "dependsOn", encodeStringList t.dependsOn, .kw "assignee", encodeOptStr t.assignee]

private def encodeMessage (m : Message) : Sexp.Sexp :=
  .list #[.sym "Message", .kw "sender", .str m.sender,
    .kw "recipient", .str m.recipient, .kw "body", .str m.body]

private def encodeAgent (a : Agent) : Sexp.Sexp :=
  .list #[.sym "Agent", .kw "id", .str a.id, .kw "role", .sym (roleName a.role),
    .kw "phase", .sym (phaseName a.phase), .kw "parent", encodeOptStr a.parent,
    .kw "inbox", .list ((a.inbox.map encodeMessage).toArray),
    .kw "worktree", encodeOptStr a.worktree]

private def encodeOrchestratorSlot (o : OrchestratorSlot) : Sexp.Sexp :=
  .list #[.sym "OrchestratorSlot", .kw "agent", encodeOptStr o.agent,
    .kw "teamworkActive", .bool o.teamworkActive, .kw "swarmActive", .bool o.swarmActive]

private def encodeObjective (o : Objective) : Sexp.Sexp :=
  .list #[.sym "Objective", .kw "requirements", encodeStringList o.requirements,
    .kw "covered", encodeStringList o.covered]

private def encodeWatchdog (w : Watchdog) : Sexp.Sexp :=
  .list #[.sym "Watchdog", .kw "restartCount", .int (Int.ofNat w.restartCount)]

private def encodeWorktreeRec (w : WorktreeRec) : Sexp.Sexp :=
  .list #[.sym "WorktreeRec", .kw "branch", .str w.branch,
    .kw "subagentId", .str w.subagentId, .kw "merged", .bool w.merged]

private def encodeState (s : State) : Sexp.Sexp :=
  .list #[.sym "State", .kw "agents", .list ((s.agents.map encodeAgent).toArray),
    .kw "orchestrator", encodeOrchestratorSlot s.orchestrator,
    .kw "tasks", .list ((s.tasks.map encodeTask).toArray),
    .kw "gateLedger", .list ((s.gateLedger.map encodeGateEntry).toArray),
    .kw "objective", encodeObjective s.objective,
    .kw "watchdog", encodeWatchdog s.watchdog,
    .kw "worktrees", .list ((s.worktrees.map encodeWorktreeRec).toArray),
    .kw "victoryConfirmed", .bool s.victoryConfirmed]

/-! ## Hub model encoders ('Hardened wait' S4/T4) -/

private def hubJobStatusName (s : Hub.JobStatus) : String := match s with
  | .Running => "Running" | .Idle => "Idle" | .Terminal => "Terminal"

private def hubJobKindName (k : Hub.JobKind) : String := match k with
  | .Bash => "Bash" | .Subagent => "Subagent"

private def hubReporterName (r : Hub.Reporter) : String := match r with
  | .None => "None" | .Wait => "Wait" | .Bash => "Bash" | .Message => "Message"

private def encodeHubMessage (m : Hub.HubMessage) : Sexp.Sexp :=
  .list #[.sym "HubMessage", .kw "id", .str m.id,
    .kw "sender", .str m.sender, .kw "recipient", .str m.recipient,
    .kw "body", .str m.body]

private def encodeHubJob (j : Hub.Job) : Sexp.Sexp :=
  .list #[.sym "Job", .kw "id", .str j.id,
    .kw "kind", .sym (hubJobKindName j.kind), .kw "owner", .str j.owner,
    .kw "status", .sym (hubJobStatusName j.status),
    .kw "reporter", .sym (hubReporterName j.reporter),
    .kw "pendingReport", .bool j.pendingReport,
    .kw "addressed", .list ((j.addressed.map encodeHubMessage).toArray)]

private def encodeHubWaiter (w : Hub.Waiter) : Sexp.Sexp :=
  .list #[.sym "Waiter", .kw "owner", .str w.owner,
    .kw "scope", encodeStringList w.scope, .kw "deadline", encodeOptNat w.deadline,
    .kw "parked", .bool w.parked, .kw "woken", .bool w.woken]

private def encodeHubState (s : Hub.State) : Sexp.Sexp :=
  .list #[.sym "HubState", .kw "jobs", .list ((s.jobs.map encodeHubJob).toArray),
    .kw "waiters", .list ((s.waiters.map encodeHubWaiter).toArray),
    .kw "messages", .list ((s.messages.map encodeHubMessage).toArray)]

/-! ## Autoresearch encoders (slice A8; `Autoresearch/Model.lean` constructors,
README field order and constructor casing — LogStatus constructors are
lower-case, so the status symbols are `keep|discard|crash|checksFailed`) -/

private def encodeMetricDirection (d : Autoresearch.MetricDirection) : Sexp.Sexp :=
  .sym <| match d with | .Lower => "Lower" | .Higher => "Higher"

private def encodeRunStage (s : Autoresearch.RunStage) : Sexp.Sexp :=
  .sym <| match s with
    | .Pending => "Pending" | .Completed => "Completed" | .Logged => "Logged"

private def encodeLogStatus (s : Autoresearch.LogStatus) : Sexp.Sexp :=
  .sym <| match s with
    | Autoresearch.LogStatus.keep => "keep"
    | Autoresearch.LogStatus.discard => "discard"
    | Autoresearch.LogStatus.crash => "crash"
    | Autoresearch.LogStatus.checksFailed => "checksFailed"

private def encodeRun (r : Autoresearch.Run) : Sexp.Sexp :=
  .list #[.sym "Run", .kw "id", .str r.id, .kw "segment", .int (Int.ofNat r.segment),
    .kw "stage", encodeRunStage r.stage, .kw "exitCode", encodeOptNat r.exitCode,
    .kw "parsedMetric", encodeOptInt r.parsedMetric,
    .kw "logStatus", match r.logStatus with
      | none => .sym "none" | some s => encodeLogStatus s]

private def encodeSession (x : Autoresearch.Session) : Sexp.Sexp :=
  .list #[.sym "Session", .kw "branch", .str x.branch, .kw "closed", .bool x.closed]

/-- Surveyed escalation record (slice L4, note 16): keyword fields in
`Escalation` declaration order, per `fixtures/README.md`. -/
private def encodeEscalation (e : Autoresearch.Escalation) : Sexp.Sexp :=
  .list #[.sym "Escalation", .kw "summary", .str e.summary,
    .kw "directions", encodeStringList e.directions]

/-- `(AutoresearchState :toState <State form> ...)` — mirrors the fixture
encoder in `Fixtures.decodeAutoresearchState`. -/
private def encodeAutoresearchState (s : Autoresearch.State) : Sexp.Sexp :=
  .list #[.sym "AutoresearchState", .kw "toState", encodeState s.toState,
    .kw "sessionOpened", .bool s.sessionOpened, .kw "goal", .str s.goal,
    .kw "metricDirection", encodeMetricDirection s.metricDirection,
    .kw "maxIterations", encodeOptNat s.maxIterations,
    .kw "segment", .int (Int.ofNat s.segment),
    .kw "runs", .list ((s.runs.map encodeRun).toArray),
    .kw "baseline", encodeOptStr s.baseline,
    .kw "notes", .str s.notes, .kw "armedResume", .bool s.armedResume,
    .kw "pendingInput", .bool s.pendingInput,
    .kw "nudgeCount", .int (Int.ofNat s.nudgeCount),
    .kw "budgetExhausted", .bool s.budgetExhausted,
    .kw "sessions", .list ((s.sessions.map encodeSession).toArray),
    .kw "activeBranch", .str s.activeBranch,
    .kw "escalations", .list ((s.escalations.map encodeEscalation).toArray)]

/-- Encode an initial/expected sort value back into its c-sexp sort form.
Public so the fixture-builder traces reuse the exact oracle encoding
(byte-identical expected states, no second encoder to drift). -/
def encodeSort (sv : Fixtures.SortVal) : Sexp.Sexp := match sv with
  | .ledger ls => .list (#[Sexp.Sexp.sym "Ledger"] ++ (ls.map encodeGateEntry).toArray)
  | .tasks ts => .list (#[Sexp.Sexp.sym "Tasks"] ++ (ts.map encodeTask).toArray)
  | .watchdog wd => encodeWatchdog wd
  | .state s => encodeState s
  | .hub s => encodeHubState s
  | .autoresearchState s => encodeAutoresearchState s

/-! ## Evaluation: the real model functions -/

private def requireLedger (sv : Fixtures.SortVal) (name : String) :
    Except String (List GateEntry) :=
  match sv with
  | .ledger ls => .ok ls
  | _ => .error s!"probe {name}: requires a (Ledger ...) initial sort"

private def requireTasks (sv : Fixtures.SortVal) (name : String) :
    Except String (List Task) :=
  match sv with
  | .tasks ts => .ok ts
  | _ => .error s!"probe {name}: requires a (Tasks ...) initial sort"

private def requireWatchdog (sv : Fixtures.SortVal) (name : String) :
    Except String Watchdog :=
  match sv with
  | .watchdog wd => .ok wd
  | _ => .error s!"probe {name}: requires a (Watchdog ...) initial sort"

private def requireState (sv : Fixtures.SortVal) (name : String) :
    Except String State :=
  match sv with
  | .state s => .ok s
  | _ => .error s!"event {name}: requires a (State ...) initial sort"

/-- Option String decode (mirrors `Fixtures.decodeOptStr`). -/
private def decodeOptStr' (t : Sexp.Sexp) : Except String (Option String) :=
  match t with
  | .sym "none" => .ok none
  | .str s => .ok (some s)
  | _ => .error "expected `none` or a quoted string (pinned Option String encoding)"

/-- Optional keyword field: `none` when the keyword is absent (slice L4:
`LogExperiment :justification`), otherwise the Option String decoding of its
value (mirrors `Fixtures.fieldOptStr`). -/
private def fieldOptStr (items : Array Sexp.Sexp) (name : String) :
    Except String (Option String) :=
  match items.findIdx? (fun (t : Sexp.Sexp) => match t with | .kw n => n == name | _ => false) with
  | none => .ok none
  | some i =>
      match (items[i+1]? : Option Sexp.Sexp) with
      | some v => decodeOptStr' v
      | none => .error s!":field {name} has no value"

/-- Optional boolean keyword field: `default` when the keyword is absent
(e.g. `LogExperiment :judgeApproved`), otherwise the Bool decoding of its value
(mirrors `Fixtures.fieldOptBool`). -/
private def fieldOptBool (items : Array Sexp.Sexp) (name : String) (default : Bool) :
    Except String Bool :=
  match items.findIdx? (fun (t : Sexp.Sexp) => match t with | .kw n => n == name | _ => false) with
  | none => .ok default
  | some i =>
      match (items[i+1]? : Option Sexp.Sexp) with
      | some (.bool b) => .ok b
      | some t => .error s!"field :{name}: expected true/false, got {showT t}"
      | none => .error s!":field {name} has no value"

/-- Unknown-argument rejection (slice L4, T2 finding m4), mirrors
`Fixtures.checkKnownArgs`: unknown autoresearch event args error, never
silently ignored. -/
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

private def requireHubState (sv : Fixtures.SortVal) (name : String) :
    Except String Hub.State :=
  match sv with
  | .hub s => .ok s
  | _ => .error s!"event {name}: requires a (HubState ...) initial sort"

/-- String-list field decoding (README pinning), same shape as Fixtures'. -/
private def decodeStringList (t : Sexp.Sexp) (what : String) : Except String (List String) :=
  match t with
  | .list ds => do
      let ss ← ds.mapM fun (d : Sexp.Sexp) =>
        match d with | .str s => .ok s | _ => .error s!"{what}: expected strings"
      pure ss.toList
  | _ => .error s!"{what}: expected a list"

/-- Hub event outcome: `.bool false` when the guard blocks (README blocked-event
convention), otherwise the canonical `(HubState ...)` effect form. -/
private def hubEvalOutcome (st : Hub.State) (n : String)
    (args : Array Sexp.Sexp) : Except String Sexp.Sexp := do
  match n with
  | "SpawnJob" => do
      let jt ← match args[0]? with
        | some jt => .ok jt
        | none => .error "SpawnJob: missing job argument"
      let j ← Fixtures.decodeHubJob jt
      if Hub.spawnJobGuard st j = false then pure (.bool false)
      else pure (encodeHubState (Hub.spawnJob st j))
  | "EndJob" => do
      let jid ← fieldStr args "jid"
      if Hub.endJobGuard st jid = false then pure (.bool false)
      else pure (encodeHubState (Hub.endJobEffect st jid))
  | "AgentMessage" => do
      let sender ← fieldStr args "sender"
      let to ← fieldStr args "to"
      let body ← fieldStr args "body"
      if Hub.agentMessageGuard st to = false then pure (.bool false)
      else pure (encodeHubState (Hub.agentMessageEffect st sender to body))
  | "UserInput" => do
      let to ← fieldStr args "to"
      if Hub.userInputGuard st to = false then pure (.bool false)
      else pure (encodeHubState (Hub.userInputEffect st to))
  | "WaitBegin" => do
      let owner ← fieldStr args "owner"
      let scT ← field args "scope"
      let scope ← decodeStringList scT "scope"
      let dur ← fieldNat args "dur"
      if Hub.waitBeginGuard st owner scope dur = false then pure (.bool false)
      else pure (encodeHubState (Hub.waitBeginEffect st owner scope dur))
  | "WaitTimeout" => do
      let owner ← fieldStr args "owner"
      if Hub.waitTimeoutGuard st owner = false then pure (.bool false)
      else pure (encodeHubState (Hub.waitTimeoutEffect st owner))
  | "Claim" => do
      let claimer ← fieldStr args "claimer"
      let scT ← field args "scope"
      let scope ← decodeStringList scT "scope"
      let byS ← fieldSym args "byR"
      let byR ← Fixtures.decodeHubReporter byS
      if Hub.claimGuard st claimer scope = false then pure (.bool false)
      else pure (encodeHubState (Hub.claimEffect st claimer scope byR))
  | _ => .error s!"unknown Hub event {n}"

private def requireAutoresearchState (sv : Fixtures.SortVal) (name : String) :
    Except String Autoresearch.State :=
  match sv with
  | .autoresearchState s => .ok s
  | _ => .error s!"event {name}: requires an (AutoresearchState ...) initial sort"

/-- Evaluate one autoresearch event: a blocked guard yields `.bool false`
(README: never a sort form), otherwise the canonical effect state. -/
private def arOutcome (sv : Fixtures.SortVal) (name : String)
    (guard : Autoresearch.State → Bool)
    (effect : Autoresearch.State → Autoresearch.State) : Except String Sexp.Sexp := do
  let st ← requireAutoresearchState sv name
  if guard st = false then
    pure (.bool false)
  else
    pure (encodeAutoresearchState (effect st))

-- Event-argument decoders for the autoresearch events (constructor fields;
-- mirrors `Fixtures.lean`, whose equivalents are private).
private def decodeMetricDirection (s : String) : Except String Autoresearch.MetricDirection :=
  match s with
  | "Lower" => .ok .Lower
  | "Higher" => .ok .Higher
  | _ => .error s!"unknown MetricDirection symbol {s}"

private def decodeLogStatus (s : String) : Except String Autoresearch.LogStatus :=
  match s with
  | "keep" => .ok .keep
  | "discard" => .ok .discard
  | "crash" => .ok .crash
  | "checksFailed" => .ok .checksFailed
  | _ => .error s!"unknown LogStatus symbol {s}"

private def decodeOptNat (t : Sexp.Sexp) : Except String (Option Nat) :=
  match t with
  | .sym "none" => .ok none
  | .int n =>
      match n.toNat? with
      | some k => .ok (some k)
      | none => .error s!"Option Nat: negative integer {n}"
  | _ => .error "Option Nat: expected `none` or a non-negative integer"

private def decodeOptInt (t : Sexp.Sexp) : Except String (Option Int) :=
  match t with
  | .sym "none" => .ok none
  | .int n => .ok (some n)
  | _ => .error "Option Int: expected `none` or an integer"

/-- Evaluate one fixture's probe/event through the real Lean model functions and
return the outcome as a c-sexp term: `.bool` for guard probes and blocked
events, the canonical sort form for a deterministic transition's effect
(README "Expected"; N10 outcome shape). -/
private def evalOutcome (sv : Fixtures.SortVal) (evName : String)
    (args : Array Sexp.Sexp) : Except String Sexp.Sexp :=
  match evName with
  | "gateIterationPassed" => do
      let ls ← requireLedger sv evName
      let ms ← fieldStr args "milestone"
      let it ← fieldNat args "iteration"
      pure (.bool (gateIterationPassed ls ms it))
  | "anyGatePassed" => do
      let ls ← requireLedger sv evName
      let ms ← fieldStr args "milestone"
      pure (.bool (anyGatePassed ls ms))
  | "depsSatisfied" => do
      let ts ← requireTasks sv evName
      let tid ← fieldStr args "taskId"
      let t ← match ts.find? (fun x => x.id == tid) with
        | some x => .ok x
        | none => .error s!"depsSatisfied: no task with id {tid}"
      pure (.bool (depsSatisfied ts t))
  | "restartCapReached" => do
      let wd ← requireWatchdog sv evName
      pure (.bool (restartCapReached { initialState with watchdog := wd }))
  | "StartAutoresearch" => do
      let _ ← checkKnownArgs evName #["goal"] args
      let g ← fieldStr args "goal"
      arOutcome sv evName Autoresearch.startAutoresearchGuard
        (Autoresearch.startAutoresearchEffect · g)
  | "InitExperiment" => do
      let _ ← checkKnownArgs evName #["direction", "cap"] args
      let ds ← fieldSym args "direction"
      let d ← decodeMetricDirection ds
      let capT ← field args "cap"
      let cap ← decodeOptNat capT
      arOutcome sv evName Autoresearch.initExperimentGuard
        (Autoresearch.initExperimentEffect · d cap)
  | "RunExperiment" => do
      let _ ← checkKnownArgs evName #["runId"] args
      let rid ← fieldStr args "runId"
      arOutcome sv evName (Autoresearch.runExperimentGuard · rid)
        (Autoresearch.runExperimentEffect · rid)
  | "RunComplete" => do
      let _ ← checkKnownArgs evName #["runId", "exitCode", "parsedMetric"] args
      let rid ← fieldStr args "runId"
      let ec ← fieldNat args "exitCode"
      let pmT ← field args "parsedMetric"
      let pm ← decodeOptInt pmT
      arOutcome sv evName (Autoresearch.runCompleteGuard · rid)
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
      arOutcome sv evName (Autoresearch.logExperimentGuard · rid st j ja)
        (Autoresearch.logExperimentEffect · rid st)
  | "ContinueLoop" => do
      let _ ← checkKnownArgs evName #[] args
      arOutcome sv evName Autoresearch.continueLoopGuard Autoresearch.continueLoopEffect
  | "BudgetExhausted" => do
      let _ ← checkKnownArgs evName #[] args
      arOutcome sv evName Autoresearch.budgetExhaustedGuard Autoresearch.budgetExhaustedEffect
  | "ClearAutoresearch" => do
      let _ ← checkKnownArgs evName #["branch"] args
      let br ← fieldStr args "branch"
      arOutcome sv evName (Autoresearch.clearAutoresearchGuard · br)
        (Autoresearch.clearAutoresearchEffect · br)
  | "Escalate" => do
      let _ ← checkKnownArgs evName #["summary", "directions"] args
      let sm ← fieldStr args "summary"
      let dsT ← field args "directions"
      let ds ← decodeStringList dsT "directions"
      arOutcome sv evName (Autoresearch.escalateGuard · ds)
        (Autoresearch.escalateEffect · sm ds)
  | n => do
      -- Hub model event ('Hardened wait' S4/T4): deterministic Hub.stepCase path.
      match n with
      | "SpawnJob" | "EndJob" | "AgentMessage" | "UserInput"
      | "WaitBegin" | "WaitTimeout" | "Claim" =>
          let st ← requireHubState sv n
          hubEvalOutcome st n args
      | _ => do
          -- Protocol event (Event constructor, capitalized): deterministic only.
          let st ← requireState sv n
          match n with
          | "GateRecord" => do
              let ms ← fieldStr args "milestone"
              let it ← fieldNat args "iteration"
              let rs ← fieldSym args "role"
              let r ← decodeGateRole rs
              let vs ← fieldSym args "verdict"
              let v ← decodeVerdict vs
              if gateRecordGuard st ms it r v = false then
                -- README: an event whose guard blocks has no transition; the
                -- outcome is `false`, never a sort form.
                pure (.bool false)
              else
                pure (encodeState (gateRecord st ms it r v))
          | _ => .error s!"unknown probe or event {n} (pinned set: README.md)"

/-! ## Fixture driver -/

/-- `(result (claim <id>) (outcome <x>))` — the pinned N10 outcome shape. -/
def resultTerm (id : String) (outcome : Sexp.Sexp) : Sexp.Sexp :=
  .list #[.sym "result",
    .list #[.sym "claim", .sym id],
    .list #[.sym "outcome", outcome]]

/-- Run one fixture: parse the claim shape, decode `initial` with the shared
`Fixtures` decoders, evaluate through the real model functions, and check the
result against the fixture's own `(expected ...)` (canonical-term equality).
Returns `(id, outcome term)` for the outcome file. -/
def runFixtureOracle (t : Sexp.Sexp) : Except String (String × Sexp.Sexp) := do
  let items ← match t with
    | .list xs => .ok xs
    | _ => .error "fixture must be a top-level list"
  let _ ← match (items[0]? : Option Sexp.Sexp) with
    | some (.sym "claim") => .ok ()
    | some other => .error s!"expected head claim, got {showT other}"
    | none => .error "empty list, expected head claim"
  let _ ← ensure (items.size == 5)
    s!"expected 5 elements (claim id initial event expected), got {items.size}"
  let id ← match (items[1]? : Option Sexp.Sexp) with
    | some (.sym n) => if n.isEmpty then .error "empty claim id" else .ok n
    | _ => .error "claim id must be a symbol"
  let initial ← subForm items 2 "initial"
  let event ← subForm items 3 "event"
  let expected ← subForm items 4 "expected"
  let sortName ← match initial with
    | .list xs =>
        if xs.isEmpty then .error "initial: empty sort form"
        else match (xs[0]? : Option Sexp.Sexp) with
          | some (.sym n) => .ok n
          | some _ => .error "initial: expected a sort form (SortName ...)"
          | none => .error "initial: empty sort form"
    | _ => .error "initial: expected a sort form (SortName ...)"
  let sv ← Fixtures.decodeSort sortName initial
  let (evName, args) ← match event with
    | .list xs =>
        if xs.isEmpty then .error "event: empty list"
        else match (xs[0]? : Option Sexp.Sexp) with
          | some (.sym n) => .ok (n, xs.extract 1 xs.size)
          | some _ => .error "event head must be a symbol"
          | none => .error "event: empty list"
    | _ => .error "event: expected a list"
  let outcome ← evalOutcome sv evName args
  -- The fixture's own (expected ...) must agree with the model outcome; a
  -- tampered or stale expected fails here (canonical-term equality).
  let expectedBody ← match expected with
    | .list #[.sym "outcome", body] => .ok body
    | _ => .error "expected must be (outcome <x>)"
  if Sexp.write outcome != Sexp.write expectedBody then
    .error s!"model outcome does not match fixture expected: model {showT outcome}, expected {showT expectedBody}"
  pure (id, outcome)

/-- Evaluate every `fixtures/*.csexp` (sorted by path). Returns one entry per
fixture: `(path, claim id, canonical outcome text)`. -/
private def runCorpusOutcomes : IO (Array (System.FilePath × String × String)) := do
  let entries ← (System.FilePath.mk "fixtures").readDir
  let files := ((entries.filter (fun e => e.fileName.endsWith ".csexp")).map IO.FS.DirEntry.path)
      |>.qsort (fun a b => a.toString < b.toString)
  if files.isEmpty then
    throw (IO.userError "spec-oracle: no *.csexp files in fixtures/ (run from formal/)")
  let mut out : Array (System.FilePath × String × String) := #[]
  for f in files do
    let content ← IO.FS.readFile f
    let t ← match Sexp.parse content with
      | .error e => throw (IO.userError s!"{f}: parse error: {e}")
      | .ok t => pure t
    let (id, outcome) ← match runFixtureOracle t with
      | .error e => throw (IO.userError s!"{f}: {e}")
      | .ok r => pure r
    out := out.push (f, id, Sexp.write (resultTerm id outcome))
  pure out

/-- Regenerate `fixtures/outcomes/<id>.csexp` for every fixture. -/
def generateOutcomes : IO Unit := do
  let results ← runCorpusOutcomes
  IO.FS.createDirAll (System.FilePath.mk "fixtures" |>.join "outcomes")
  for (_, id, text) in results do
    let path := (System.FilePath.mk "fixtures" |>.join "outcomes") |>.join s!"{id}.csexp"
    IO.FS.writeFile path text
  IO.println s!"spec-oracle: wrote {results.size} outcome files to fixtures/outcomes/"

/-- Verify the committed outcome files against regenerated outcomes; write
nothing. Fails on a mismatch, a missing outcome file, or an orphan outcome
file whose claim id is not in the fixture corpus. -/
def checkOutcomes : IO Unit := do
  let results ← runCorpusOutcomes
  let outcomesDir := (System.FilePath.mk "fixtures" |>.join "outcomes")
  let mut failures : Array String := #[]
  let mut seen : Array String := #[]
  for (f, id, text) in results do
    seen := seen.push id
    let path := outcomesDir |>.join s!"{id}.csexp"
    if ← path.pathExists then
      let committed ← IO.FS.readFile path
      if committed != text then
        failures := failures.push
          s!"{path}: outcome is stale (Lean model outcome changed without a re-bless)"
    else
      failures := failures.push s!"{path}: missing outcome file for fixture {f}"
  -- Orphan outcome files: no fixture claims them.
  if ← outcomesDir.pathExists then
    let dirEntries ← outcomesDir.readDir
    for e in dirEntries do
      if e.fileName.endsWith ".csexp" then
        let id := String.Slice.toString (e.fileName.dropSuffix ".csexp")
        if !(seen.contains id) then
          failures := failures.push s!"{outcomesDir |>.join e.fileName}: orphan outcome (no fixture with claim id {id})"
  if failures.isEmpty then
    IO.println s!"spec-oracle: PASS ({results.size} outcomes match the Lean model)"
  else
    for msg in failures do
      IO.println msg
    IO.println s!"spec-oracle: FAIL ({failures.size} failures)"
    throw (IO.userError "spec-oracle --check failed")

end SpecOracle

/-- CLI entry point (root `main` for `lake exe spec-oracle`). Run from
`formal/`: no args regenerates `fixtures/outcomes/`, `--check` verifies the
committed outcome files against the model (CI staleness gate). -/
def main (args : List String) : IO Unit := do
  match args with
  | [] => SpecOracle.generateOutcomes
  | ["--check"] => SpecOracle.checkOutcomes
  | _ => throw (IO.userError
      "usage: lake exe spec-oracle [--check]  (run from formal/; see the module docstring)")