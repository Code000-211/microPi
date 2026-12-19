/-
Model of the µPi /autoresearch workflow (slice A1): Karpathy-style autonomous
optimize loop — harness -> run -> measure -> keep/discard -> repeat — built ON
TOP of the verified Teamwork model (formal/Teamwork/Model/{State,Transition}.lean)
following the formal/Swarm/Model.lean pattern: Autoresearch extends
Teamwork.Model.State for the mode flags (deactivateOtherModes class) but
models no agent list — the core loop is single-agent.

Source of record — A0 anchor table (header):
  Source of record: can1357/oh-my-pi packages/coding-agent/src/autoresearch/
  fetched via gh api and saved under /tmp/omp-ar-src/ (index.ts, git.ts,
  helpers.ts, state.ts, storage.ts, tool-details.ts, results-data.ts,
  types.ts, dashboard.tsx, tools/{init,run,log}-experiment.ts,
  tools/update-notes.ts). Doc cross-check: /tmp/omp-autoresearch.md
  (docs/autoresearch.md). Karpathy ground truth: /tmp/autoresearch/
  (program.md: autoresearch/<tag> branch, keep/discard/crash, fixed 5-min
  wall clock, val_bpb lower-is-better).
  µPi Go column = planned functions per plan slices B1–B4 (files not yet
  written): B1 coding/workflows/autoresearch.go, B2 autoresearch_tools.go +
  autoresearch_metrics.go, B3 onAutoresearchBeforeSettle (autoresearch.go),
  B4 autoresearch_guards.go. Lean column = the events below + the AR-*
  theorems of slice A3.

Concept -> Lean mapping (every event constructor cites its OMP anchor; the
full table lives in the A0 artifact):
  /autoresearch <goal>|off|clear        index.ts:130-220,150-164
      -> StartAutoresearch / StopAutoresearch / ClearAutoresearch
  mode-exclusivity gate                 doc "Activation" (restrictToolNames)
      -> startAutoresearchGuard (AR-MODE-EXCLUSIVITY)
  branch gate autoresearch/<slug>-date  git.ts:37-95,187-207
      -> environment precondition (jj/dirty refusal lives in B1; elided)
  init_experiment                       tools/init-experiment.ts:16-146
      -> InitExperiment / NewSegment
  run_experiment                        tools/run-experiment.ts:35-276
      -> RunExperiment / RunComplete
  log_experiment                        tools/log-experiment.ts:19-333
      -> LogExperiment (status enum tool-details.ts:7)
  update_notes                          tools/update-notes.ts:10-90
      -> UpdateNotes
  METRIC k=v protocol                   helpers.ts:10-11,30-86
      -> Run.parsedMetric (Int proxy, note 1)
  agent_end resume hook / stop conds    index.ts:254-266; doc "Stop conditions"
      -> ContinueLoop / armedResume / pendingInput (notes 9)
  per-segment iteration cap             tools/log-experiment.ts:213-224
      -> maxIterations + segmentLoggedCount (AR-CAP-BOUNDED, note 5)
  plateau doctrine ("think harder …")   program.md "If you run out of ideas"
      -> plateauStreak + plateauThreshold (derived, note 16)
  escalate-with-map stop                µPi addition (tenet 4; no OMP anchor)
      -> Escalate / escalateGuard / escalations (note 16)
  wall-clock/cost budget (µPi opaque)   plan Decision 4
      -> BudgetExhausted (opaque stop, ordering only)
  hardened OMP defects D1/D2/D3         notes 3, 6, 4 below
-/
import Teamwork.Model.State
import Teamwork.Model.Transition

namespace Autoresearch

/- Design notes / deliberate deviations (all flagged here AND on the board so
the gate can audit them):
1. METRIC VALUES ARE INT PROXIES: real harness metrics are floats printed as
   `METRIC name=value` (helpers.ts:30-86). The model stores `parsedMetric` as
   Option Int: parsing elides to parsed-or-not, and Int carries a decidable
   linear order for the keep/best-metric theorems (AR-KEEP-CLEAN,
   AR-BEST-METRIC). Float precision, repeated-name last-wins and the name
   grammar are elided (plan: "METRIC parse details beyond parsed or not").
2. RUN LIFECYCLE: the plan's three-stage lifecycle Pending -> Completed ->
   Logged (Logged terminal) refines OMP's row model, where a row stays
   "pending" until logged (log-experiment.ts:49-53) and completion is a
   separate mark (run-experiment.ts:161-169). Consequence: RunExperiment is
   blocked only by an in-flight (Pending) run; a completed-but-unlogged run
   stays resumable (index.ts:260-266). OMP instead abandons every not-yet-
   logged row when a new run starts — the model keeps completed runs
   (deviation; the abandon path that remains is InitExperiment, note 15).
3. D1 HARDENING (double-pending race): OMP's abandonPendingRuns and
   insertRun are separate statements (run-experiment.ts:76-82 +
   storage.ts:425-441,505-522; doc "Tables": "not enforced by a constraint or
   a transaction"); two overlapping run_experiment calls can leave two pending
   rows. The model HARDENS: runExperimentGuard requires no Pending run.
   AR-ONE-PENDING.
4. D3 HARDENING (unverified keep): OMP records the agent-chosen status and
   only WARNS on a dirty keep (log-experiment.ts:96, :154-158; doc: "records,
   not gates"). The model HARDENS: logExperimentGuard rejects `keep` unless
   the run Completed with exit 0 AND a parsed primary metric. AR-KEEP-CLEAN.
5. CAP HARDENING, LOG-GATE FORM ONLY: OMP logs first, then flips the mode off when the segment's
   logged count reaches max_iterations (log-experiment.ts:215-224), and re-entry "buys one run at a
   time" past the cap (doc "iteration cap"). The model HARDENS: logExperimentGuard blocks any log at
   or above cap; the provable form is the log GATE (AR-CAP-BOUNDED / logGateHolds — a guard-local
   predicate, true at every state): every guard-satisfied log fires strictly below the cap. An
   unconditional "logged runs per segment <= maxIterations" is UNPROVABLE: the re-supply rule
   re-caps via InitExperiment while the count survives (capS7: count 2 at cap 2; the re-cap-at-1 counter-step is demonstrated at Invariants.lean:2069-2074).
   Cap-induced mode-off stays inside logExperimentEffect (session + ledger survive, as in OMP); the
   past-cap re-entry quirk is NOT modeled. Re-supply kept: InitExperiment rewrites maxIterations on
   every call, init-experiment.ts:52-56,105-112 — an omitted cap clears it (§10.2 register).
6. D2 HARDENING (cross-branch clear): OMP's handleClear resolves the session
   without a branch filter (index.ts:401-402 + storage.ts:287-293; doc
   "Clearing": "that looks like a defect"). The model HARDENS:
   ClearAutoresearch carries the branch, touches only sessions with that
   branch tag, and stops the mode only when the cleared branch is the active
   one. AR-BRANCH-SCOPED-CLEAR.
7. ACTIVE BRANCH AND PENDING INPUT ARE ENVIRONMENT-SET: no modeled event
   writes `activeBranch` or `pendingInput` (branch switches and user typing
   happen outside the tool/hook surface). This makes AR-BRANCH-SCOPED-CLEAR's
   "other branches untouched" conjunct structural on every edge; multi-branch
   demo states are built by direct construction.
8. BASELINE HAS A SINGLE WRITER: only NewSegment writes `baseline` (stronger
   than OMP, which also sets it at open, init-experiment.ts:101-138), making
   AR-BASELINE-STABLE unconditional. OMP's init(new_segment:true) is modeled
   as the InitExperiment + NewSegment composition (storage.ts:414-419
   bumpSegment).
9. RESUME ARMING IS ONE CONSUMED FLAG: OMP arms from init/run/log
   (init-experiment.ts:145-146, run-experiment.ts:205-206,
   log-experiment.ts:194-195) and resumes once per completed-unlogged run
   (index.ts:260-266, notePendingRun index.ts:455-464). The model folds both
   into `armedResume`, set by InitExperiment/RunExperiment/RunComplete/
   LogExperiment and consumed (cleared) by ContinueLoop; the per-run
   lastAutoResumePendingRunNumber dedup is elided plumbing — "once per arm"
   is what AR-RESUME-ARMED proves. Stop 1 (pending user input) blocks resume
   without leaving the mode (index.ts:254-257).
10. NUDGE CAP IS A µPi ADDITION (plan Decision 4; OMP's loop is hook-driven,
    uncapped): ContinueLoop bumps nudgeCount, capped at
    maxAutoresearchNudges = 3 (mirroring swarm.go L79 maxSwarmSettleNudges).
    The counter resets on the three arming TOOLS (init/run/log — tool activity
    is progress; the analog of Swarm resetting settleNudges on dispatch);
    RunComplete arms without refreshing the budget. Consequence (documented
    for A2/A3): in a strictly tool-driven cycle the counter cannot exceed 1,
    so cap-block states are demonstrated by direct construction; the guard
    blocks them regardless. AR-NUDGE-BOUNDED.
11. MODE EXCLUSIVITY HARDENING (Swarm deviation-4 class): Go would call
    deactivateOtherModes and tear the previous mode down (state.go L337-356);
    startAutoresearchGuard instead BLOCKS while teamwork/swarm is active.
    AR-MODE-EXCLUSIVITY. StartAutoresearch also never resets runs/segment/
    sessions: cap-induced re-entry must preserve the run count (anchor table
    §5 "re-entry behavior (no change to run count)").
12. BUDGET EXHAUSTION IS ONE-WAY: BudgetExhausted sets `budgetExhausted`
    permanently; no modeled event clears it (opaque stop — the wall-clock/cost
    re-arm decision lives in µPi B4, outside the model). Consequence pinned
    for A3: after re-entry via StartAutoresearch the tools work again (the
    guard is `sessionOpened`), but ContinueLoop can never fire and the
    session record keeps `budgetExhausted = true`. The model records the
    intent (budget stop ends the LOOP, not the session data), not a reset
    path.
13. MODE-OFF RUN COMPLETE LEAVES A RESUME ARM: RunComplete is not
    mode-gated (a run started before `off` still completes) and its effect
    arms `armedResume`. If the mode is off at that moment, the arm persists
    and a later StartAutoresearch (note 11: Start does not reset loop state)
    would see an armed flag for an old session. Kept faithful: OMP also
    records completion unconditionally (hub callback) and re-entry preserves
    the ledger. A3's AR-RESUME-ARMED must treat "armed after re-entry" as
    reachable.
14. MODE EXCLUSIVITY IS ONE-WAY: startAutoresearchGuard blocks on teamwork/
    swarm, but Swarm/Teamwork's own start guards cannot see autoresearch —
    starting Swarm from an autoresearch-active state is not modeled as
    blocked (Swarm's model is closed over its own state, this file cannot
    extend it). Deviation register for A3: exclusivity holds only in the
    autoresearch-start direction.
15. ELIDED (no state-invariant content): ASI metadata lines
    (helpers.ts:88-107), flagged runs + confidence (log-experiment.ts:59-65,
    state.ts:85-110), baseline-metric search (results-data.ts:15,30), harness
    auto-commit and tree-reset mechanics, prompt content (index.ts:282-397),
    the dashboard widget, the append_idea variant (tools/update-notes.ts), per-run timeout (bounds one run, not the loop),
    wall-clock/cost arithmetic (opaque BudgetExhausted, ordering only), the
    branch-name allocator (git.ts:187-207; B1 environment), and the
    InitExperiment reconfigure path abandoning Pending runs is kept faithful
    (init-experiment.ts:118) — abandonment only ever REMOVES a Pending run,
    so AR-ONE-PENDING is preserved by it too.
16. PLATEAU IS A DERIVED, LEDGER-LOCAL STIMULUS AND ESCALATE IS AN
    AGENT-INITIATED TERMINAL (µPi additions; Karpathy's program.md defines
    neither): `plateauStreak` is computed from the run ledger (the trailing
    logged runs of the current segment whose status is not `keep`) — there is
    NO state field for it, and only `LogExperiment` can change it (a keep log
    resets the trailing run, a non-keep log extends it). `plateauThreshold = 3`
    is a documented deviation (Karpathy defines no threshold). `Escalate` is
    DISTINCT from the human `StopAutoresearch`: at plateau (streak >= threshold)
    its guard requires non-empty directions — tenet 4: escalation is a
    surveyed artifact, not a question — and its effect appends an `Escalation`
    record to the `escalations` field while the run ledger and session records
    stay for re-entry. A plateau never blocks `ContinueLoop` (tenet 3: plateau
    is a stimulus, not a terminal); it only conditions escalation. The prompt
    content of the researcher clause stays elided (note 15): doctrine lives
    Go/doc-side.
17. KEEP JUSTIFICATION GATE (L2 hardening of note 4): a `keep` that does not
    STRICTLY improve the direction-aware best of the kept runs (the fold OMP's
    `findBestKeptMetric` recomputes per read, state.ts:56-70) must carry a
    justification string: `logExperimentGuard` takes an optional
    `justification` argument (missing/`none` = no justification) and accepts a
    `keep` only when the run is clean (note 4) AND either there is no prior
    kept run with a parsed metric (the first keep), or the run's metric
    strictly improves the best in its direction, or a justification is
    present. "Strictly" pins the equal-metric case: a keep AT the current best
    requires a justification. The justification is EVENT-LOCAL: the effect
    does not persist it (mirroring OMP, where the agent's explanation lives in
    the tool call, not in the run row), so AR-KEEP-JUSTIFIED is guard-local
    and the persisted-state theorems (AR-KEEP-CLEAN) are unaffected. OMP
    itself only warns on a dirty keep (note 4); this gate is µPi hardening.

Correspondence (slice G6): the Karpathy ground-truth mapping (six tenets <->
Lean artifact <-> Go mechanism <-> tests), the researcher-clause deviations
register, and the source pin (karpathy/autoresearch @ master
228791fb499afffb54b46200aca536f79142f117) live in
formal/Correspondence.md §10.5-§10.6; the cram incident class this hardening
guards is BugLedger.md entry (n). This header is a comment only — no
definition, lemma or statement is affected.
-/
/-! ## Metric direction, log statuses, run lifecycle -/

/-- Direction of the primary metric. Karpathy ground truth: val_bpb is
lower-is-better (/tmp/autoresearch/program.md); OMP takes the direction from
init_experiment (tools/init-experiment.ts:16-28). -/
inductive MetricDirection where
  | Lower
  | Higher
  deriving DecidableEq, Repr

/-- Display helper for `#eval` summaries (not part of the model). -/
instance : ToString MetricDirection where
  toString
    | .Lower => "lower"
    | .Higher => "higher"

/-- Log statuses. Go ground truth: tool-details.ts L7 —
`keep|discard|crash|checks_failed`. -/
inductive LogStatus where
  | keep
  | discard
  | crash
  | checksFailed
  deriving DecidableEq, Repr

instance : ToString LogStatus where
  toString
    | .keep => "keep"
    | .discard => "discard"
    | .crash => "crash"
    | .checksFailed => "checks_failed"

/-- Run lifecycle stage: Pending -> Completed -> Logged; `Logged` is terminal
(no event transitions out of it — AR-LOG-ONCE). `Completed` carries the
harness outcome (exit code + parsed primary metric, note 1); `Logged` carries
the agent-chosen status, which the keep-gate (note 4) polices. -/
inductive RunStage where
  | Pending
  | Completed
  | Logged
  deriving DecidableEq, Repr

instance : ToString RunStage where
  toString
    | .Pending => "pending"
    | .Completed => "completed"
    | .Logged => "logged"

/-- One experiment run (OMP runs row; elisions per note 15: timestamps,
output capture, commit hashes, ASI metadata). `segment` records the segment
the run belongs to — the per-segment cap counts logged runs by it
(log-experiment.ts:213-216). `parsedMetric` is the Int proxy for the parsed
primary metric (note 1); `exitCode` is the harness exit code (0 = passing,
run-experiment.ts:170). -/
structure Run where
  id : String
  segment : Nat
  stage : RunStage
  exitCode : Option Nat
  parsedMetric : Option Int
  logStatus : Option LogStatus
  deriving DecidableEq, Repr

/-- A per-branch session record. µPi keeps one open session per branch tag
(anchor table §6 quirk class; D2 fix): `closed` marks a session ended by
ClearAutoresearch. The loop state (runs/baseline/segment/notes) lives at the
top level for `activeBranch`; this list exists so clear can be scoped by
branch (note 6). -/
structure Session where
  branch : String
  closed : Bool
  deriving DecidableEq, Repr

/-- A surveyed escalation record (µPi addition, note 16; Karpathy defines
none): the agent's terminal report when it runs out of ideas — a map, not a
question (tenet 4). `summary` describes the stuck mechanism; `directions`
lists the candidate next moves. The escalate guard requires `directions` to
be non-empty at plateau, so a recorded escalation at plateau is always
surveyed. -/
structure Escalation where
  summary : String
  directions : List String
  deriving DecidableEq, Repr

/-! ## Autoresearch state -/

/-- Full /autoresearch state: extends the verified Teamwork state so the mode
flags (`orchestrator.teamworkActive` / `orchestrator.swarmActive`, mutually
exclusive via deactivateOtherModes, state.go L337-356) are inherited
unchanged. There is no autoresearch flag in OrchestratorSlot, so
`sessionOpened` plays the role Swarm's inherited `swarmActive` plays: it
mirrors `activeMode == "autoresearch"` with a session on the current branch.
`activeBranch` and `pendingInput` are environment-set (note 7). -/
structure State extends Teamwork.Model.State where
  sessionOpened : Bool
  goal : String
  metricDirection : MetricDirection
  maxIterations : Option Nat
  segment : Nat
  runs : List Run
  baseline : Option String
  notes : String
  armedResume : Bool
  pendingInput : Bool
  nudgeCount : Nat
  budgetExhausted : Bool
  sessions : List Session
  activeBranch : String
  /-- Surveyed escalation records appended by Escalate (note 16). Declared
  last so existing field order (fixture decode/encode order) is untouched;
  the default keeps the 19 pre-existing fixture states decodable unchanged
  until the schema pin lands in slice L4. -/
  escalations : List Escalation := []
  deriving DecidableEq, Repr

/-- swarm.go L79 analog (µPi addition, note 10): settle-nudge cap. -/
def maxAutoresearchNudges : Nat := 8

/-- Plateau threshold (µPi addition, documented deviation — Karpathy defines
none; note 16): a state with `plateauStreak` at or above this value is "at
plateau" for the escalate guard. -/
def plateauThreshold : Nat := 3

/-- Lift a bare Teamwork state into a default autoresearch state (no session,
no runs). Used by `autoresearchInitialState` and by the mode-exclusivity demo,
which needs a teamwork-active state. -/
def ofTeamworkState (tw : Teamwork.Model.State) : State :=
  { toState := tw
  , sessionOpened := false
  , goal := ""
  , metricDirection := .Lower
  , maxIterations := none
  , segment := 0
  , runs := []
  , baseline := none
  , notes := ""
  , armedResume := false
  , pendingInput := false
  , nudgeCount := 0
  , budgetExhausted := false
  , sessions := []
  , activeBranch := ""
  , escalations := [] }

/-- Initial state: no autoresearch session, sentinel-only agent list
(inherited), default direction, no cap. -/
def autoresearchInitialState : State := ofTeamworkState Teamwork.Model.initialState

/-! ## Helpers (structural, kernel-reducible) -/

/-- `if b then 1 else 0` shorthand for per-run contributions. -/
def ite1 (b : Bool) : Nat := if b then 1 else 0

/-- Number of runs in a given stage. Fold-based (not `List.filter`) so the
counting lemmas A2 needs go through by plain list induction (Swarm
`countStatus` pattern). -/
def countStage (st : RunStage) (runs : List Run) : Nat :=
  runs.foldl (fun acc r => acc + ite1 (r.stage == st)) 0

def pendingRunCount (s : State) : Nat := countStage .Pending s.runs
def completedRunCount (s : State) : Nat := countStage .Completed s.runs
def loggedRunCount (s : State) : Nat := countStage .Logged s.runs

/-- Number of LOGGED runs in the CURRENT segment — the counter the per-segment
iteration cap reads (log-experiment.ts:213-216). Runs from older segments stay
in the ledger as history but do not count. -/
def segmentLoggedCount (s : State) : Nat :=
  countStage .Logged (s.runs.filter (fun r => r.segment == s.segment))

/-- DERIVED plateau signal (note 16; no state field): the number of TRAILING
logged runs of the CURRENT segment whose status is not `keep`. Ledger-local:
only `LogExperiment` can change it (a keep log resets the trailing run, a
non-keep log extends it). Reads the ledger by segment tag and `logStatus`
exactly as `segmentLoggedCount` does. A `logStatus = none` on a Logged run
(constructible only by direct construction — every effect-written Logged run
carries a status) counts as `≠ keep`.
Implementation: fold from the LEDGER TAIL (reverse + `plateauStreakAux`),
STOPPING at the first keep — a trailing streak must not count runs on the far
side of a keep (`List.foldr` with a keep-reset counts everything left of the
rightmost keep instead, which is wrong here). -/
def plateauStreakAux : List Run → Nat → Nat
  | [], acc => acc
  | r :: rs, acc => if r.logStatus == some .keep then acc else plateauStreakAux rs (acc + 1)

def plateauStreak (s : State) : Nat :=
  plateauStreakAux (s.runs.filter (fun r => r.segment == s.segment && r.stage == .Logged)).reverse 0

def findRun (s : State) (id : String) : Option Run :=
  s.runs.find? (fun r => r.id == id)

def runStageOf (s : State) (id : String) : Option RunStage :=
  (findRun s id).map Run.stage

/-- Any run in flight (stage Pending) — the D1 race predicate (note 3). -/
def hasPendingRun (s : State) : Bool := pendingRunCount s > 0

/-- Any OPEN (uncleared) session on the given branch (D2 scoping predicate,
note 6). -/
def hasOpenSessionOn (s : State) (branch : String) : Bool :=
  s.sessions.any (fun x => x.branch == branch && !x.closed)

/-- Replace ALL runs with the given id via `f` (List.map + if, matching Go's
in-place mutation of the matched row; run ids are unique because
runExperimentGuard rejects duplicate ids — so all = the one). -/
def setRun (s : State) (id : String) (f : Run → Run) : State :=
  { s with runs := s.runs.map (fun r => if r.id == id then f r else r) }

/-! ## Best-metric derivation

The direction-aware best metric of the ledger — the fold OMP's
`findBestKeptMetric` (coding/orchestrator/state.ts:56-70) recomputes on every
read. Defined here (not only in `Proofs.lean`) because the extended keep gate
(note 17) reads it: `logExperimentGuard` must decide whether the logged run
improves the best kept run BEFORE the ledger is updated. The AR-BEST-METRIC
theorems over these definitions live in `Proofs.lean`.
-/

/-- The runs whose log status is `keep` and whose stage is `Logged`. The best metric
is derived from exactly these runs (OMP: `findBestKeptMetric`). -/
def keptRuns (s : State) : List Run :=
  s.runs.filter (fun r => r.stage == .Logged && r.logStatus == some .keep)

/-- Direction-aware extreme: `Lower` folds with `min` (Karpathy `val_bpb`), `Higher`
with `max`. -/
def metricExtreme (dir : MetricDirection) (acc m : Int) : Int :=
  match dir with
  | .Lower => min acc m
  | .Higher => max acc m

/-- The recorded best metric as a fold over the kept runs' parsed metrics. This is
DERIVED, not stored: `State` carries no best-metric field; consumers recompute it
from `runs` exactly as OMP's `findBestKeptMetric` does. Returns `none` when no kept
run has a metric. -/
def bestMetricOf (dir : MetricDirection) (metrics : List Int) : Option Int :=
  match metrics with
  | [] => none
  | m :: ms => some (ms.foldl (metricExtreme dir) m)

/-- The parsed metrics of the kept runs, in list order (runs without a metric are
skipped; AR-KEEP-CLEAN in `Proofs.lean` makes that case unreachable for
keep-logged runs). Written as explicit recursion because this environment is
Lean-core only (`List.bind` is not available). -/
def keptMetricsAux (rs : List Run) : List Int :=
  match rs with
  | [] => []
  | r :: rs' =>
      match r.parsedMetric with
      | some m => m :: keptMetricsAux rs'
      | none => keptMetricsAux rs'

def keptMetrics (s : State) : List Int :=
  keptMetricsAux (keptRuns s)

/-- The derived best metric of a state: the direction-aware fold over kept runs'
parsed metrics. -/
def bestMetric (s : State) : Option Int :=
  bestMetricOf s.metricDirection (keptMetrics s)

/-- Direction-aware STRICT improvement test: `Lower` needs `m < best`, `Higher`
needs `best < m`. An equal metric is NOT an improvement — a keep at the current
best must carry a justification (note 17). -/
def metricImproves (dir : MetricDirection) (best m : Int) : Bool :=
  match dir with
  | .Lower => m < best
  | .Higher => best < m

/-- Justification conjunct of the extended keep gate (note 17): a `keep` needs
no justification when there is no prior kept run with a parsed metric (the
first keep — nothing to improve on); otherwise it must either STRICTLY improve
the direction-aware best or carry a justification string. "Prior" = every kept
run of the ledger: the run being logged is Completed (guard), so it is not
among `keptRuns` yet. The justification itself is event-local: the effect does
not persist it. -/
def keepJustificationOK (s : State) (r : Run) (j : Option String) : Bool :=
  match bestMetric s with
  | none => true
  | some b =>
      match r.parsedMetric with
      | none => j != none
      | some m => metricImproves s.metricDirection b m || j != none

/-! ## Events -/

/-- Protocol events. Each constructor cites its OMP anchor (A0 anchor table);
µPi Go anchors (planned B1–B4 functions) are named in the plan. -/
inductive Event where
  /-- `/autoresearch <goal>`: enter the mode and record the goal
  (index.ts:130-220, goal path :211-219). HARDENING: the guard requires no
  mode active — Go would tear the previous mode down via
  deactivateOtherModes (state.go L337-356), Swarm deviation-4 class (note 11).
  Does NOT reset runs/segment/sessions: cap-induced re-entry must preserve
  the run count (anchor table §5). The empty-arg resume-or-fresh route
  (index.ts:150-153) is the same event; the branch gate (git.ts:37-95) is an
  environment precondition. -/
  | StartAutoresearch (goal : String)
  /-- `init_experiment`: open or reconfigure the session on the current
  branch (tools/init-experiment.ts:16-28 schema, :101-138 open vs update).
  Payload: metric direction + the cap; the cap is REWRITTEN on every call —
  an omitted cap clears it (:52-56, :105-112; note 5 re-supply rule). Effect
  abandons Pending runs (:118, note 15) and arms resume (:145-146). Opening
  the session appends a branch-tagged Session record (one open per branch,
  note 6). -/
  | InitExperiment (direction : MetricDirection) (cap : Option Nat)
  /-- New baseline epoch: segment bump + baseline rewrite (OMP reaches it via
  init `new_segment:true`, storage.ts:414-419 bumpSegment; the plan splits it
  into its own event). The ONLY writer of `baseline` (note 8,
  AR-BASELINE-STABLE). -/
  | NewSegment (baseline : String)
  /-- `run_experiment`: insert a Pending run and arm resume
  (tools/run-experiment.ts:35-37 schema, :205-206 arm). HARDENING: rejected
  while a run is already Pending — fixes the D1 double-pending race
  (:76-82 abandon+insert are separate statements; note 3). The fixed harness
  command and the per-run timeout (:117-121) are elided (bounded run, not a
  stop event). -/
  | RunExperiment (runId : String)
  /-- The harness finished: Pending -> Completed with the exit code
  (run-experiment.ts:161-169 markRunCompleted, :170 exit 0 = passing) and the
  parsed primary metric or its absence (note 1). Not a tool: a hub callback,
  so NOT mode-gated — a run started before `off` still completes. Arming for
  the completed-but-unlogged resume path (index.ts:260-266, note 9); the
  per-run dedup bookkeeping is elided. -/
  | RunComplete (runId : String) (exitCode : Nat) (parsedMetric : Option Int)
  /-- `log_experiment`: finalize a Completed run (tools/log-experiment.ts:
  :19-33 schema, :49-53 requires the run, :160-183 markRunLogged, :194-195
  arm). HARDENING (note 4): `keep` requires exit 0 + parsed metric — OMP
  only warns (:96 keep path, :154-158 metric diff). HARDENING (note 17, L2):
  a `keep` that does not strictly improve the direction-aware best of the
  kept runs must carry a justification (`justification`, optional; missing or
  `none` = none — existing callers and fixtures keep decoding unchanged).
  The justification is event-local: the effect does not persist it. HARDENING
  (note 5): a log at cap is blocked outright. Effect flips the mode off when
  the log reaches cap (:215-224; µPi B3 reads the same counter in the settle
  hook). -/
  | LogExperiment (runId : String) (status : LogStatus)
      (justification : Option String := none)
      (judgeApproved : Bool := true)
  /-- `update_notes`: replace the notes body (tools/update-notes.ts:10-90;
  the append_idea-under-## Ideas variant is plumbing, note 15). Notes are
  replayed every iteration (prompt content elided). -/
  | UpdateNotes (body : String)
  /-- Resume nudge (the OMP agent_end hook's hidden resume message,
  index.ts:254-266; µPi B3 onAutoresearchBeforeSettle). Fires only when
  armed (note 9), no pending user input (Stop 1, :254-257 — pauses without
  disarming the mode), no budget stop, and the nudge budget remains
  (note 10). Consumes the arm; the quiet no-arm case (Stop 4, :264-266) is
  simply the absence of this event. -/
  | ContinueLoop
  /-- `/autoresearch off` (index.ts:150-153; setMode index.ts:113-121): leave
  the mode and disarm; the session record and run ledger stay for re-entry
  (Stop 3, terminal until re-enabled). -/
  | StopAutoresearch
  /-- `/autoresearch clear [--keep-tree|--reset-tree]` (index.ts:156-164,
  handleClear :399-441). HARDENING (note 6, D2): scoped to the carried
  branch — closes only that branch's sessions and stops the mode only when
  it is the active branch. OMP resolved the session without a branch filter
  (:401-402 + storage.ts:287-293). Tree-reset/commit mechanics elided; the
  run ledger survives as the results record. -/
  | ClearAutoresearch (branch : String)
  /-- `escalate` (µPi addition, note 16; tenet 4 — escalation is a surveyed
  artifact, not a question): the AGENT-INITIATED terminal, distinct from the
  human `StopAutoresearch`. Carries the map: a summary plus candidate next
  directions. HARDENING: the guard requires the directions to be non-empty
  whenever the state is at plateau (`plateauStreak >= plateauThreshold`); below
  the threshold any escalation passes. Effect: mode off, the record appended
  to `escalations`; the run ledger and session records stay for re-entry.
  Prompt content of the doctrine stays elided (note 15). -/
  | Escalate (summary : String) (directions : List String)
  /-- Opaque external budget stop (µPi addition, plan Decision 4; OMP has
  none). Wall-clock/cost arithmetic is outside the model (note 15); this is
  ordering-only: it ends the mode like Stop 3 and records the flag so no
  later resume can fire. -/
  | BudgetExhausted
  deriving DecidableEq, Repr

/-! ## Guard predicates (Bool, kernel-reducible) -/

/-- Start: no autoresearch mode yet and no other workflow mode active
(HARDENING, note 11; AR-MODE-EXCLUSIVITY). -/
def startAutoresearchGuard (s : State) : Bool :=
  !s.sessionOpened && !s.orchestrator.teamworkActive && !s.orchestrator.swarmActive

/-- All tools except RunComplete require the mode on (OMP refuses without an
active session: storage.ts:575-587 NO_ACTIVE_SESSION_ERROR). -/
def initExperimentGuard (s : State) : Bool := s.sessionOpened

def newSegmentGuard (s : State) : Bool := s.sessionOpened

/-- D1 hardening (note 3): no run may be in flight. Run-id uniqueness
    HARDENING (iteration 2): the id must be new — `setRun` rewrites ALL rows
    matching an id, so a duplicate id would let one LogExperiment finalize
    several runs at once, falsifying the cap and keep-gate theorems
    (AR-CAP-BOUNDED, AR-KEEP-CLEAN) and leaving same-id [Logged, Pending]
    pairs un-loggable. -/
def runExperimentGuard (s : State) (runId : String) : Bool :=
  s.sessionOpened && !hasPendingRun s && findRun s runId = none

/-- The named run must exist and be in flight. Not mode-gated (note on
RunComplete). -/
def runCompleteGuard (s : State) (runId : String) : Bool :=
  match findRun s runId with
  | none => false
  | some r => r.stage == .Pending

/-- Log gate, in guard order: mode on; the named run exists and is Completed
(only a finished run can be finalized — OMP's pending-row requirement
(log-experiment.ts:49-53) maps to the plan lifecycle's Completed stage);
keep-gate (note 4, D3): `keep` requires exit 0 + parsed primary metric;
keep-justification gate (note 17, L2): a `keep` must additionally have no
prior kept run to improve on, STRICTLY improve the direction-aware best, or
carry a justification (`keepJustificationOK`); cap (note 5, AR-CAP-BOUNDED):
a cap is set, the segment's logged count is below it. The run must belong to
the CURRENT segment (iteration 2): the cap counts the current segment's logged
runs, so logging an old-segment run would bypass that segment's cap. -/
def logExperimentGuard (s : State) (runId : String) (status : LogStatus)
    (justification : Option String := none) (judgeApproved : Bool := true) : Bool :=
  s.sessionOpened &&
    (match findRun s runId with
     | none => false
     | some r =>
         r.stage == .Completed &&
         r.segment == s.segment &&
         (status != .keep ||
           (((r.exitCode == some 0 && r.parsedMetric != none) &&
             keepJustificationOK s r justification) &&
            judgeApproved)) &&
         (match s.maxIterations with
          | none => true
          | some cap => segmentLoggedCount s < cap))

def updateNotesGuard (s : State) : Bool := s.sessionOpened

/-- Resume gate (note 9): mode on, armed, no pending user input (Stop 1), no
budget stop, nudge budget remaining (note 10). -/
def continueLoopGuard (s : State) : Bool :=
  s.sessionOpened && s.armedResume && !s.pendingInput && !s.budgetExhausted &&
    s.nudgeCount < maxAutoresearchNudges

def stopAutoresearchGuard (s : State) : Bool := s.sessionOpened

/-- Clear needs an open session on the target branch (D2 scoping, note 6);
the mode need not be on — `off` then `clear` is a legal route. -/
def clearAutoresearchGuard (s : State) (branch : String) : Bool :=
  hasOpenSessionOn s branch

/-- Escalate gate (note 16): mode on, and — at plateau — the escalation must
carry directions (a map, not a bare question); below the threshold any
escalation passes. The directions are event payload, so the guard takes them
(as `runExperimentGuard` takes the run id). -/
def escalateGuard (s : State) (directions : List String) : Bool :=
  s.sessionOpened && (plateauStreak s < plateauThreshold || directions != [])

def budgetExhaustedGuard (s : State) : Bool := s.sessionOpened

/-! ## Effect functions (deterministic state updates) -/

/-- `/autoresearch <goal>`: mode on, goal recorded; orchestrator flags forced
off mirror deactivateOtherModes("autoresearch") (the guard already requires
both false — written explicitly to mirror Swarm's startSwarmEffect). Loop
state (runs/segment/sessions/notes) is deliberately NOT reset (note 11). -/
def startAutoresearchEffect (s : State) (goal : String) : State :=
  { s with
    sessionOpened := true
    goal := goal
    armedResume := true
    orchestrator := { s.orchestrator with teamworkActive := false, swarmActive := false } }

/-- init_experiment (note 5, 9, 15): direction + cap rewritten (cap re-supply
rule), resume armed, nudge budget refreshed, Pending runs abandoned
(init-experiment.ts:118), and a Session record appended when the current
branch has no open session (one open per branch, note 6). -/
def initExperimentEffect (s : State) (direction : MetricDirection) (cap : Option Nat) : State :=
  let s1 := { s with
    metricDirection := direction
    maxIterations := cap
    armedResume := true
    nudgeCount := 0
    runs := s.runs.filter (fun r => r.stage != .Pending) }
  if hasOpenSessionOn s1 s1.activeBranch then s1
  else { s1 with sessions := s1.sessions ++ [{ branch := s1.activeBranch, closed := false }] }

/-- NewSegment: the only baseline writer (note 8); the per-segment counters
are segment-tagged on the runs, so no counter needs a reset. -/
def newSegmentEffect (s : State) (baseline : String) : State :=
  { s with segment := s.segment + 1, baseline := some baseline }

/-- run_experiment success path (note 3): append the Pending run (tagged with
the current segment), arm resume, refresh the nudge budget. -/
def runExperimentEffect (s : State) (runId : String) : State :=
  { s with
    runs := s.runs ++
      [{ id := runId, segment := s.segment, stage := .Pending,
         exitCode := none, parsedMetric := none, logStatus := none }]
    armedResume := true
    nudgeCount := 0 }

/-- markRunCompleted (see the RunComplete event note): Pending -> Completed with the
harness outcome; arms the completed-but-unlogged resume (index.ts:260-266).
The nudge budget is NOT refreshed (note 10). -/
def runCompleteEffect (s : State) (runId : String) (exitCode : Nat) (parsedMetric : Option Int) : State :=
  { setRun s runId (fun r =>
      { r with stage := .Completed, exitCode := some exitCode, parsedMetric := parsedMetric })
    with armedResume := true }

/-- log_experiment: Completed -> Logged(status) (terminal), arm resume,
refresh the nudge budget, and — faithful to log-experiment.ts:215-224 — flip
the mode off when this log reaches the segment cap (the session record and
run ledger survive; note 5). -/
def logExperimentEffect (s : State) (runId : String) (status : LogStatus) : State :=
  let logged := setRun s runId (fun r => { r with stage := .Logged, logStatus := some status })
  let capReached := match logged.maxIterations with
                    | none => false
                    | some cap => cap <= segmentLoggedCount logged
  { logged with
    armedResume := true
    nudgeCount := 0
    sessionOpened := if capReached then false else logged.sessionOpened }

def updateNotesEffect (s : State) (body : String) : State :=
  { s with notes := body, armedResume := true }

/-- ContinueLoop consumes the arm (note 9: one resume per arming) and bumps
the nudge counter (note 10). -/
def continueLoopEffect (s : State) : State :=
  { s with armedResume := false, nudgeCount := s.nudgeCount + 1 }

/-- `off`: leave the mode, disarm. Session records and the run ledger stay
(re-entry preserves the run count, anchor table §5). -/
def stopAutoresearchEffect (s : State) : State :=
  { s with sessionOpened := false, armedResume := false }

/-- Branch-scoped clear (note 6): close every session tagged with the target
branch; stop the mode and disarm only when that branch is the active one.
Runs/baseline/segment survive as the results record (tree-reset mechanics
elided). Sessions on other branches are untouched — structurally, the effect
only rewrites matching entries. -/
def clearAutoresearchEffect (s : State) (branch : String) : State :=
  let s1 := { s with sessions := s.sessions.map (fun x =>
      if x.branch == branch then { x with closed := true } else x) }
  if branch == s.activeBranch then
    { s1 with sessionOpened := false, armedResume := false }
  else s1

/-- escalate (note 16): terminal like `off` — mode off and resume disarmed (an
escalation ends the session, it is not a pause; mirrors `stopAutoresearchEffect`
's disarm) — and appends the surveyed record to `escalations`. The session
records and the run ledger stay for re-entry: the ledger is the raw evidence
the escalation's directions map over. -/
def escalateEffect (s : State) (summary : String) (directions : List String) : State :=
  { s with
    sessionOpened := false
    armedResume := false
    escalations := s.escalations ++ [{ summary := summary, directions := directions }] }

/-- Opaque budget stop: ends the mode like `off` and records the flag (no
later resume can fire, note 12; ordering-only, note 15). -/
def budgetExhaustedEffect (s : State) : State :=
  { s with budgetExhausted := true, sessionOpened := false }

/-! ## The transition relation -/

/-- Per-event guards and effects. Shape mirrors Swarm's `stepCase`: each case
is `(guardBool = true) ∧ s' = effect`. -/
def stepCase (s : State) (e : Event) (s' : State) : Prop :=
  match e with
  | .StartAutoresearch goal =>
      (startAutoresearchGuard s = true) ∧ s' = startAutoresearchEffect s goal
  | .InitExperiment direction cap =>
      (initExperimentGuard s = true) ∧ s' = initExperimentEffect s direction cap
  | .NewSegment baseline =>
      (newSegmentGuard s = true) ∧ s' = newSegmentEffect s baseline
  | .RunExperiment runId =>
      (runExperimentGuard s runId = true) ∧ s' = runExperimentEffect s runId
  | .RunComplete runId exitCode parsedMetric =>
      (runCompleteGuard s runId = true) ∧
        s' = runCompleteEffect s runId exitCode parsedMetric
  | .LogExperiment runId status justification judgeApproved =>
      (logExperimentGuard s runId status justification judgeApproved = true) ∧
        s' = logExperimentEffect s runId status
  | .UpdateNotes body =>
      (updateNotesGuard s = true) ∧ s' = updateNotesEffect s body
  | .ContinueLoop =>
      (continueLoopGuard s = true) ∧ s' = continueLoopEffect s
  | .StopAutoresearch =>
      (stopAutoresearchGuard s = true) ∧ s' = stopAutoresearchEffect s
  | .ClearAutoresearch branch =>
      (clearAutoresearchGuard s branch = true) ∧ s' = clearAutoresearchEffect s branch
  | .Escalate summary directions =>
      (escalateGuard s directions = true) ∧
        s' = escalateEffect s summary directions
  | .BudgetExhausted =>
      (budgetExhaustedGuard s = true) ∧ s' = budgetExhaustedEffect s

/-- Guarded transition relation for /autoresearch. (No global conjunct: as in
Swarm, the Teamwork sentinel tool guard does not apply — the autoresearch
tools are session tools of the coordinator session; the guards above are the
whole protocol surface.) -/
def step (s : State) (e : Event) (s' : State) : Prop := stepCase s e s'

/-! ## Demo traces and guard demos (#eval / example; all compile-checked) -/

/-- One-line state summary for `#eval` (not part of the model). -/
def arSummary (s : State) : String :=
  s!"modeOn={s.sessionOpened} goal=\"{s.goal}\" dir={s.metricDirection} " ++
  s!"cap={match s.maxIterations with | none => "-" | some n => toString n} " ++
  s!"segment={s.segment} baseline={match s.baseline with | none => "-" | some b => b} " ++
  s!"runs={s.runs.length} pending={pendingRunCount s} logged={segmentLoggedCount s} " ++
  s!"nudges={s.nudgeCount} armed={s.armedResume} input={s.pendingInput} " ++
  s!"budget={s.budgetExhausted} branch={s.activeBranch} sessions={s.sessions.length} " ++
  s!"streak={plateauStreak s} escalations={s.escalations.length}"

/-- One ledger line per run for `#eval` (not part of the model). -/
def runLine (r : Run) : String :=
  s!"{r.id}(seg{r.segment}:{r.stage} exit={match r.exitCode with | none => "-" | some e => toString e} " ++
  s!"metric={match r.parsedMetric with | none => "-" | some m => toString m} " ++
  s!"log={match r.logStatus with | none => "-" | some l => toString l})"

def runLedger (s : State) : String := String.intercalate ", " (s.runs.map runLine)

#eval s!"autoresearch initial: {arSummary autoresearchInitialState}"

/-! ### Happy path: start -> init -> (run, complete, log)* -> resume -> stop.
Every step is guard-satisfied; the cap (5) is not reached in this trace (two
logged runs); the nudge budget refreshes on each log (note 10). -/

def happyS0 : State := autoresearchInitialState
def happyS1 : State := startAutoresearchEffect happyS0 "minimize val_bpb"
example : step happyS0 (.StartAutoresearch "minimize val_bpb") happyS1 :=
  ⟨by decide, rfl⟩
def happyS2 : State := initExperimentEffect happyS1 .Lower (some 5)
example : step happyS1 (.InitExperiment .Lower (some 5)) happyS2 :=
  ⟨by decide, rfl⟩
def happyS3 : State := runExperimentEffect happyS2 "r1"
example : step happyS2 (.RunExperiment "r1") happyS3 := ⟨by decide, rfl⟩
def happyS4 : State := runCompleteEffect happyS3 "r1" 0 (some 120)
example : step happyS3 (.RunComplete "r1" 0 (some 120)) happyS4 := ⟨by decide, rfl⟩
def happyS5 : State := logExperimentEffect happyS4 "r1" .keep
example : step happyS4 (.LogExperiment "r1" .keep) happyS5 := ⟨by decide, rfl⟩
def happyS6 : State := continueLoopEffect happyS5
example : step happyS5 .ContinueLoop happyS6 := ⟨by decide, rfl⟩
def happyS7 : State := updateNotesEffect happyS6 "try weight decay 0.1"
example : step happyS6 (.UpdateNotes "try weight decay 0.1") happyS7 := ⟨by decide, rfl⟩
def happyS8 : State := runExperimentEffect happyS7 "r2"
example : step happyS7 (.RunExperiment "r2") happyS8 := ⟨by decide, rfl⟩
def happyS9 : State := runCompleteEffect happyS8 "r2" 0 (some 110)
example : step happyS8 (.RunComplete "r2" 0 (some 110)) happyS9 := ⟨by decide, rfl⟩
def happyS10 : State := logExperimentEffect happyS9 "r2" .keep
example : step happyS9 (.LogExperiment "r2" .keep) happyS10 := ⟨by decide, rfl⟩
def happyS11 : State := stopAutoresearchEffect happyS10
example : step happyS10 .StopAutoresearch happyS11 := ⟨by decide, rfl⟩
#eval s!"happy path after two kept iterations: {arSummary happyS10}"
#eval s!"ledger: {runLedger happyS10}"
#eval s!"after stop: {arSummary happyS11} (session records kept for re-entry)"

/- NewSegment is the only baseline writer (note 8) and restarts the per-segment
counters by segment tag; a re-init re-supplies the cap (note 5). -/
def segS1 : State := newSegmentEffect happyS10 "base123"
example : step happyS10 (.NewSegment "base123") segS1 := ⟨by decide, rfl⟩
def segS2 : State := initExperimentEffect segS1 .Higher none
example : step segS1 (.InitExperiment .Higher none) segS2 := ⟨by decide, rfl⟩
#eval s!"after NewSegment + cap-clearing re-init: {arSummary segS2} (segment logged counter restarts: segment={segS2.segment})"

/-! ### Cap block (AR-CAP-BOUNDED, note 5): with cap = 2, the second logged
run reaches the cap and flips the mode off; a third log is blocked even with
the mode forced back on — the cap GATE blocks logs at segmentLoggedCount >= cap; an unconditional count bound is unprovable (note 5, §10.2-1). -/

def capS0 : State := startAutoresearchEffect happyS0 "goal"
def capS1 : State := initExperimentEffect capS0 .Lower (some 2)
def capS2 : State := runExperimentEffect capS1 "r1"
def capS3 : State := runCompleteEffect capS2 "r1" 0 (some 10)
def capS4 : State := logExperimentEffect capS3 "r1" .discard
example : step capS3 (.LogExperiment "r1" .discard) capS4 := ⟨by decide, rfl⟩
def capS5 : State := runExperimentEffect capS4 "r2"
def capS6 : State := runCompleteEffect capS5 "r2" 0 (some 9)
def capS7 : State := logExperimentEffect capS6 "r2" .discard
example : step capS6 (.LogExperiment "r2" .discard) capS7 := ⟨by decide, rfl⟩
#eval s!"cap reached: logged={segmentLoggedCount capS7} of cap 2; mode auto-off={capS7.sessionOpened == false} (log-experiment.ts:215-224; session kept)"
/-- The cap-induced off blocks new runs (mode off). -/
example : ¬ step capS7 (.RunExperiment "r3") (runExperimentEffect capS7 "r3") :=
  fun h => absurd h.1 (by decide)
/-- Isolate the cap conjunct: force the mode back on, start and complete r3,
the third log is still blocked by the cap guard — AR-CAP-BOUNDED holds even
against re-entry (the OMP past-cap re-entry quirk is not modeled, note 5). -/
def capS8 : State := { capS7 with sessionOpened := true }
def capS9 : State := runExperimentEffect capS8 "r3"
def capS10 : State := runCompleteEffect capS9 "r3" 0 (some 8)
#eval s!"cap guard with mode forced on, r3 completed, segment logged = {segmentLoggedCount capS10} >= cap 2: {logExperimentGuard capS10 "r3" .discard} (false = over-cap log blocked)"
example : ¬ step capS10 (.LogExperiment "r3" .discard) (logExperimentEffect capS10 "r3" .discard) :=
  fun h => absurd h.1 (by decide)
#eval s!"cap re-supply: re-init without cap clears it: guard={logExperimentGuard (initExperimentEffect capS10 .Lower none) "r3" .discard} (true = cap lifted by re-init, note 5)"

/-! ### Keep-gate block (AR-KEEP-CLEAN, note 4, D3 hardening): `keep` on a
dirty run is rejected at the guard; `crash` on the same run is accepted; a
clean run passes the gate. -/

def keepS0 : State := startAutoresearchEffect happyS0 "goal"
def keepS1 : State := initExperimentEffect keepS0 .Lower none
def keepS2 : State := runExperimentEffect keepS1 "r1"
def keepS3 : State := runCompleteEffect keepS2 "r1" 1 none
#eval s!"keep-gate on dirty run (exit 1, no metric): keep={logExperimentGuard keepS3 "r1" .keep} crash={logExperimentGuard keepS3 "r1" .crash} (false/true)"
example : ¬ step keepS3 (.LogExperiment "r1" .keep) (logExperimentEffect keepS3 "r1" .keep) :=
  fun h => absurd h.1 (by decide)
def keepS4 : State := logExperimentEffect keepS3 "r1" .crash
example : step keepS3 (.LogExperiment "r1" .crash) keepS4 := ⟨by decide, rfl⟩
/-- Exit 0 but no parsed primary metric: keep still blocked (the gate needs
both conjuncts). -/
def keepS5 : State := runExperimentEffect keepS4 "r2"
def keepS6 : State := runCompleteEffect keepS5 "r2" 0 none
#eval s!"keep-gate on exit-0 run without parsed metric: keep={logExperimentGuard keepS6 "r2" .keep} (false = D3 hardening)"
/-- Clean run: gate passes, keep recorded. -/
def keepS7 : State := runExperimentEffect keepS6 "r3"
def keepS8 : State := runCompleteEffect keepS7 "r3" 0 (some 5)
def keepS9 : State := logExperimentEffect keepS8 "r3" .keep
example : step keepS8 (.LogExperiment "r3" .keep) keepS9 := ⟨by decide, rfl⟩
#eval s!"clean run keep accepted: {runLine (match keepS9.runs.find? (fun r => r.id == "r3") with | some r => r | none => ⟨"", 0, .Pending, none, none, none⟩)}"

/-! ### Keep-justification gate (note 17, L2 hardening of note 4): the FIRST
keep passes without a justification (no prior kept run); a `keep` that does
not strictly improve the direction-aware best is blocked without one and
passes with one; an improving keep passes without one; a keep AT the current
best (a tie) is NOT an improvement and is blocked without one. The
justification is event-local: `logExperimentEffect` ignores the justification
(the state it writes is identical to the plain keep).
-/

def justS0 : State := startAutoresearchEffect happyS0 "goal"
def justS1 : State := initExperimentEffect justS0 .Lower (some 10)
def justS2 : State := runExperimentEffect justS1 "r1"
def justS3 : State := runCompleteEffect justS2 "r1" 0 (some 120)
/-- The first keep: no prior kept run, so the justification conjunct is
vacuously satisfied. -/
def justS4 : State := logExperimentEffect justS3 "r1" .keep
example : step justS3 (.LogExperiment "r1" .keep) justS4 := ⟨by decide, rfl⟩
#eval s!"first keep, no justification: guard={logExperimentGuard justS3 "r1" .keep} (true: bestMetric={bestMetric justS3} — nothing to improve on)"
def justS5 : State := runExperimentEffect justS4 "r2"
def justS6 : State := runCompleteEffect justS5 "r2" 0 (some 130)
/- Non-improving keep (Lower: 130 > best 120) WITHOUT a justification: blocked. -/
#eval s!"non-improving keep without justification: guard={logExperimentGuard justS6 "r2" .keep} (false = note 17 gate)"
example : ¬ step justS6 (.LogExperiment "r2" .keep none)
    (logExperimentEffect justS6 "r2" .keep) :=
  fun h => absurd h.1 (by decide)
/-- With a justification the same non-improving keep passes (the justification
is event-local — the effect writes the same record). -/
def justS7 : State := logExperimentEffect justS6 "r2" .keep
example : step justS6 (.LogExperiment "r2" .keep (some "near-miss class exhausted")) justS7 :=
  ⟨by decide, rfl⟩
def justS8 : State := runExperimentEffect justS7 "r3"
def justS9 : State := runCompleteEffect justS8 "r3" 0 (some 110)
/-- Improving keep (Lower: 110 < best 120) WITHOUT a justification: passes. -/
def justS10 : State := logExperimentEffect justS9 "r3" .keep
example : step justS9 (.LogExperiment "r3" .keep) justS10 := ⟨by decide, rfl⟩
def justS11 : State := runExperimentEffect justS10 "r4"
def justS12 : State := runCompleteEffect justS11 "r4" 0 (some 110)
/- A tie is NOT a strict improvement: a keep at the current best (110) is
blocked without a justification — pins the strictness of `metricImproves`. -/
#eval s!"tie keep (110 = best {match bestMetric justS12 with | none => "-" | some b => toString b}) without justification: guard={logExperimentGuard justS12 "r4" .keep} (false = strict improvement)"
example : ¬ step justS12 (.LogExperiment "r4" .keep none)
    (logExperimentEffect justS12 "r4" .keep) :=
  fun h => absurd h.1 (by decide)

/-! ### Keep-judge gate (event-local `judgeApproved`): `keep` with
`judgeApproved = false` is blocked even when clean and otherwise justified,
while `discard` with `judgeApproved = false` passes. -/

example : ¬ step justS3 (.LogExperiment "r1" .keep none false)
    (logExperimentEffect justS3 "r1" .keep) :=
  fun h => absurd h.1 (by decide)
example : step justS3 (.LogExperiment "r1" .discard none false)
    (logExperimentEffect justS3 "r1" .discard) :=
  ⟨by decide, rfl⟩

/-! ### Double-pending block (AR-ONE-PENDING, note 3, D1 hardening): a second
run while one is Pending is rejected; once the first completes, a new run may
start (completed-but-unlogged stays resumable, note 2); InitExperiment
reconfigure abandons the pending run (the remaining abandon path). -/

def dpS0 : State := startAutoresearchEffect happyS0 "goal"
def dpS1 : State := initExperimentEffect dpS0 .Lower none
def dpS2 : State := runExperimentEffect dpS1 "r1"
example : step dpS1 (.RunExperiment "r1") dpS2 := ⟨by decide, rfl⟩
#eval s!"double-pending guard with r1 pending: {runExperimentGuard dpS2 "r2"} (false = D1 race hardened)"
example : ¬ step dpS2 (.RunExperiment "r2") (runExperimentEffect dpS2 "r2") :=
  fun h => absurd h.1 (by decide)
def dpS3 : State := runCompleteEffect dpS2 "r1" 0 (some 7)
#eval s!"after r1 completed (unlogged): guard for a new run = {runExperimentGuard dpS3 "r2"} (true: only in-flight Pending blocks, note 2)"
def dpS4 : State := runExperimentEffect dpS3 "r2"
example : step dpS3 (.RunExperiment "r2") dpS4 := ⟨by decide, rfl⟩
def dpS5 : State := initExperimentEffect dpS4 .Higher none
example : step dpS4 (.InitExperiment .Higher none) dpS5 := ⟨by decide, rfl⟩
#eval s!"after re-init reconfigure: pending={pendingRunCount dpS5} (r2 abandoned, init-experiment.ts:118) r1 kept at {match runStageOf dpS5 "r1" with | none => "-" | some st => toString st}"

/-! ### Cross-branch clear block (AR-BRANCH-SCOPED-CLEAR, note 6, D2
hardening): clearing another branch's session closes only that session; the
active branch's session, mode and runs are untouched. Clearing a branch with
no session is blocked; clearing the active branch stops the mode. Branch
switches are environment actions (note 7), so the multi-branch state is built
by direct construction. -/

def xbS0 : State := { happyS0 with activeBranch := "autoresearch/cur" }
def xbS1 : State := startAutoresearchEffect xbS0 "cur goal"
def xbS2 : State := initExperimentEffect xbS1 .Lower none
/-- A prior open session on another branch (environment history). -/
def xbS3 : State :=
  { xbS2 with sessions := { branch := "autoresearch/other", closed := false } :: xbS2.sessions }
def xbS4 : State := runExperimentEffect xbS3 "r1"
def xbS5 : State := runCompleteEffect xbS4 "r1" 0 (some 3)
def xbS6 : State := clearAutoresearchEffect xbS5 "autoresearch/other"
example : step xbS5 (.ClearAutoresearch "autoresearch/other") xbS6 := ⟨by decide, rfl⟩
#eval s!"clear other branch: other-open={hasOpenSessionOn xbS6 "autoresearch/other"} cur-open={hasOpenSessionOn xbS6 "autoresearch/cur"} modeOn={xbS6.sessionOpened} runs={xbS6.runs.length} (other closed; cur/mode/runs untouched)"
example : ¬ step xbS6 (.ClearAutoresearch "autoresearch/nope") (clearAutoresearchEffect xbS6 "autoresearch/nope") :=
  fun h => absurd h.1 (by decide)
def xbS7 : State := clearAutoresearchEffect xbS6 "autoresearch/cur"
example : step xbS6 (.ClearAutoresearch "autoresearch/cur") xbS7 := ⟨by decide, rfl⟩
#eval s!"clear active branch: modeOn={xbS7.sessionOpened} cur-open={hasOpenSessionOn xbS7 "autoresearch/cur"} armed={xbS7.armedResume} (mode stopped, session closed, ledger kept)"

/-! ### Stale-armed block (AR-RESUME-ARMED, note 9): ContinueLoop consumes
the arm, so a second resume without a new arming event is blocked; pending
user input pauses resume even while armed (Stop 1) without leaving the mode;
the nudge cap blocks an exhausted budget; the opaque budget stop ends the
mode. -/

def saS0 : State := startAutoresearchEffect happyS0 "goal"
def saS1 : State := initExperimentEffect saS0 .Lower none
def saS2 : State := continueLoopEffect saS1
example : step saS1 .ContinueLoop saS2 := ⟨by decide, rfl⟩
#eval s!"stale arm: after the resume fired, guard={continueLoopGuard saS2} armed={saS2.armedResume} (false = one resume per arming)"
example : ¬ step saS2 .ContinueLoop (continueLoopEffect saS2) :=
  fun h => absurd h.1 (by decide)
/-- Stop 1 precedence: pending user input blocks resume while armed; the mode
stays on (non-terminal pause). -/
def saS3 : State := { saS1 with pendingInput := true }
#eval s!"pending input while armed: guard={continueLoopGuard saS3} modeOn={saS3.sessionOpened} (false = paused, mode stays)"
example : ¬ step saS3 .ContinueLoop (continueLoopEffect saS3) :=
  fun h => absurd h.1 (by decide)
/-- Nudge cap (note 10): with the budget exhausted, even a fresh arm cannot
resume. Tool-driven cycles never reach the cap (documented consequence). -/
def saS4 : State := { saS1 with nudgeCount := maxAutoresearchNudges }
#eval s!"nudge cap: nudges={saS4.nudgeCount} of {maxAutoresearchNudges}, guard={continueLoopGuard saS4} (false = AR-NUDGE-BOUNDED blocks)"
example : ¬ step saS4 .ContinueLoop (continueLoopEffect saS4) :=
  fun h => absurd h.1 (by decide)
/-- Opaque budget stop (plan Decision 4): ends the mode; no resume can fire
afterwards. -/
def saS5 : State := budgetExhaustedEffect saS1
example : step saS1 .BudgetExhausted saS5 := ⟨by decide, rfl⟩
#eval s!"budget stop: modeOn={saS5.sessionOpened} budget={saS5.budgetExhausted} guard={continueLoopGuard saS5} (mode ended, resume blocked)"
example : ¬ step saS5 .ContinueLoop (continueLoopEffect saS5) :=
  fun h => absurd h.1 (by decide)
example : ¬ step saS5 (.LogExperiment "r-any" .keep) (logExperimentEffect saS5 "r-any" .keep) :=
  fun h => absurd h.1 (by decide)

/-! ### Duplicate run-id block + cross-segment cap block (iteration 2):
runExperimentGuard rejects an id that already exists in the ledger (setRun
rewrites all matching rows — a duplicate would falsify AR-CAP-BOUNDED /
AR-KEEP-CLEAN); logExperimentGuard requires the run's segment to be the
current one, so an old-segment run cannot be logged past the current
segment's cap after NewSegment. -/

def dupS0 : State := startAutoresearchEffect happyS0 "goal"
def dupS1 : State := initExperimentEffect dupS0 .Lower none
def dupS2 : State := runExperimentEffect dupS1 "r1"
example : step dupS1 (.RunExperiment "r1") dupS2 := ⟨by decide, rfl⟩
def dupS3 : State := runCompleteEffect dupS2 "r1" 0 (some 5)
example : step dupS2 (.RunComplete "r1" 0 (some 5)) dupS3 := ⟨by decide, rfl⟩
#eval s!"duplicate run-id: re-run r1 after completion: guard={runExperimentGuard dupS3 "r1"} (false = id already in ledger)"
example : ¬ step dupS3 (.RunExperiment "r1") (runExperimentEffect dupS3 "r1") :=
  fun h => absurd h.1 (by decide)
def dupS4 : State := newSegmentEffect dupS3 "base42"
example : step dupS3 (.NewSegment "base42") dupS4 := ⟨by decide, rfl⟩
#eval s!"cross-segment log: r1 (segment {match findRun dupS3 "r1" with | some r => toString r.segment | none => "-"}), completed, segment now {dupS4.segment}: log guard={logExperimentGuard dupS4 "r1" .discard} (false = old-segment run cannot pass the new segment's cap)"
example : ¬ step dupS4 (.LogExperiment "r1" .discard) (logExperimentEffect dupS4 "r1" .discard) :=
  fun h => absurd h.1 (by decide)
/-- Same-segment log after NewSegment of a DIFFERENT run passes (the segment
conjunct blocks old runs, not logging in general). -/
def dupS5 : State := runExperimentEffect dupS4 "r2"
def dupS6 : State := runCompleteEffect dupS5 "r2" 0 (some 4)
#eval s!"same-segment log after NewSegment (r2 in segment {dupS6.segment}): guard={logExperimentGuard dupS6 "r2" .discard} (true = current-segment run logs fine)"
example : step dupS6 (.LogExperiment "r2" .discard) (logExperimentEffect dupS6 "r2" .discard) := ⟨by decide, rfl⟩

/-! ### Mode exclusivity (AR-MODE-EXCLUSIVITY, note 11): with a teamwork
session active, StartAutoresearch is blocked (HARDENING — Go would tear
teamwork down via deactivateOtherModes instead). -/

def twActive : State :=
  let tw := Teamwork.Model.startSuccess Teamwork.Model.initialState
    { requirements := ["R1"], covered := [] } "orch"
  ofTeamworkState tw
#eval s!"start autoresearch while teamwork active: guard={startAutoresearchGuard twActive} (false = blocked)"
example : ¬ step twActive (.StartAutoresearch "g") (startAutoresearchEffect twActive "g") :=
  fun h => absurd h.1 (by decide)
/- Restart while the mode is already on is blocked (note 11: restart is part
of the hardening; OMP's empty-arg resume-or-fresh route re-enters a mode it
left, which the model expresses as Stop then Start). -/
#eval s!"restart while on: guard={startAutoresearchGuard happyS1} (false)"
example : ¬ step happyS1 (.StartAutoresearch "other goal") (startAutoresearchEffect happyS1 "other goal") :=
  fun h => absurd h.1 (by decide)

/-! ### Plateau escalation (note 16): the plateau is a DERIVED, ledger-local
stimulus — `plateauStreak` counts the trailing non-keep logged runs of the
current segment. At plateau an Escalate must carry directions (a map); below
the threshold any escalation passes; ContinueLoop is never blocked by a
plateau (tenet 3). The plateau state is built by direct construction (three
logged non-keep runs in segment 0). -/

def plateauRun (id : String) (st : LogStatus) : Run :=
  { id := id, segment := 0, stage := .Logged, exitCode := some 1,
    parsedMetric := none, logStatus := some st }

def plS1 : State :=
  { happyS1 with runs := [plateauRun "d1" .discard, plateauRun "d2" .crash,
                          plateauRun "d3" .checksFailed] }
#eval s!"plateau state: streak={plateauStreak plS1} of threshold {plateauThreshold}; modeOn={plS1.sessionOpened}"

/-- At plateau with an EMPTY directions list: blocked — escalation must be
surveyed (carry a map), not a bare question. -/
example : ¬ step plS1 (.Escalate "stuck" []) (escalateEffect plS1 "stuck" []) :=
  fun h => absurd h.1 (by decide)

/-- At plateau WITH directions: the escalation fires — the record is appended
to `escalations` and the mode stops; the ledger stays for re-entry. -/
def plS2 : State :=
  escalateEffect plS1 "the mechanism class is unreachable"
    ["re-read the in-scope files for new angles", "combine logged near-misses"]
example : step plS1 (.Escalate "the mechanism class is unreachable"
    ["re-read the in-scope files for new angles", "combine logged near-misses"]) plS2 :=
  ⟨by decide, rfl⟩
#eval s!"after escalation: modeOn={plS2.sessionOpened} escalations={plS2.escalations.length} runs kept={plS2.runs.length}"

/-- A trailing keep resets the streak below the threshold, so an escalation
with empty directions passes (the guard's other disjunct). -/
def plS3 : State :=
  { plS1 with runs := plS1.runs ++ [plateauRun "d4" .keep] }
#eval s!"trailing keep resets: streak={plateauStreak plS3} (threshold={plateauThreshold})"
example : step plS3 (.Escalate "wrap up" []) (escalateEffect plS3 "wrap up" []) :=
  ⟨by decide, rfl⟩

/-- Tenet 3: plateau never terminates the loop — ContinueLoop at the plateau
fires as usual (given the arm). -/
def plS4 : State := { plS1 with armedResume := true }
def plS5 : State := continueLoopEffect plS4
example : step plS4 .ContinueLoop plS5 := ⟨by decide, rfl⟩
#eval s!"continue at plateau: streak={plateauStreak plS5} modeOn={plS5.sessionOpened} (loop continues)"

/-! ### Tools require the mode (storage.ts:575-587 class): every tool-guarded
event is blocked with the mode off. -/
example : ¬ step happyS11 (.RunExperiment "r9") (runExperimentEffect happyS11 "r9") :=
  fun h => absurd h.1 (by decide)
example : ¬ step happyS11 .ContinueLoop (continueLoopEffect happyS11) :=
  fun h => absurd h.1 (by decide)
example : ¬ step happyS11 (.LogExperiment "r1" .keep) (logExperimentEffect happyS11 "r1" .keep) :=
  fun h => absurd h.1 (by decide)

end Autoresearch