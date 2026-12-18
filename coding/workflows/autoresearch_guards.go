package workflows

// µPi: slice B4 oracle differential mapping (plan T13, formal/ORACLE_DESIGN.md
// §4). Maps the Go autoresearch guards and effects (autoresearch.go, 1:1 with
// formal/Autoresearch/Model.lean) onto the pinned csexp fixture domain
// (formal/fixtures/README.md), so TestSpecOracleDifferential can run the Lean
// model and the Go implementation over the SAME slice-A8 fixtures.
//
// Oracle-mapping only: production command/tool paths call the autoresearch.go
// primitives directly; nothing here runs in production. The encoding reuses
// internal/specsexp — the pinned canonical csexp writer (board note "c-sexp
// format (PINNED)") — rather than a second hand-rolled encoder.
//
// Fixture event -> Go guard/effect map (the 19 A8 fixtures; a blocked guard
// compares as bool false, a guard-satisfied event as the state form):
//
//	StartAutoresearch  -> startAutoresearchGuard / startAutoresearchEffect
//	                      (autoresearch-happy-start)
//	InitExperiment     -> initExperimentGuard / initExperimentEffect
//	                      (autoresearch-happy-init)
//	RunExperiment      -> runExperimentGuard / runExperimentEffect
//	                      (happy-run; double-pending-block, duplicate-run-id-block)
//	RunComplete        -> runCompleteGuard / runCompleteEffect
//	                      (autoresearch-happy-complete)
//	LogExperiment      -> logExperimentGuard / logExperimentEffect
//	                      (happy-keep, cap-mode-off, log-crash-dirty; cap-block,
//	                       keep-gate-dirty/exit/no-metric-block,
//	                       cross-segment-log-block)
//	ContinueLoop       -> continueLoopGuard / continueLoopEffect
//	                      (nudge-cap-block, stale-arm-block)
//	ClearAutoresearch  -> clearAutoresearchGuard / clearAutoresearchEffect
//	                      (cross-branch-clear; clear-no-session-block)
//	BudgetExhausted    -> budgetExhaustedGuard / budgetExhaustedEffect
//	                      (autoresearch-budget-stop)
//	Escalate          -> escalateGuard / escalateEffect (slice G1, L4
//	                      fixtures; :summary + :directions record appended)
//
// UpdateNotes, NewSegment and StopAutoresearch carry no fixtures yet but are
// mapped for totality, so a future fixture on them cannot silently drop out
// of differential coverage.
//
// Domain normalizations (each documented at its site):
//
//   - :baseline (M-B1 challenger finding M3): Go represents the Option String
//     baseline as "" = none (board.json persistence), while Lean distinguishes
//     none from some "". The mapping normalizes both directions ("" <-> none).
//     Lean's some "" is not representable in Go; no fixture pins it (no
//     NewSegment event and no empty-string baseline), so the normalization is
//     total on the fixture domain.
//   - Exit codes are compared exactly as pinned: the encoder writes
//     Run.ExitCode verbatim as a non-negative integer (Option Nat). B2's
//     harness sentinels (timeout 124, signal kill 128+signum —
//     autoresearchSignalExitCode, autoresearch_exit_unix.go) are applied by
//     runAutoresearchHarness BEFORE the code lands in state, so this mapping
//     never re-derives or remaps them and cannot invent divergences; the
//     fixtures pin plain codes (0/1).
//   - Enum casing follows the fixture README: MetricDirection Lower/Higher,
//     RunStage Pending/Completed/Logged, LogStatus the lower-case Lean
//     constructors (keep/discard/crash/checksFailed) — note the Go
//     checks_failed spelling maps to the checksFailed symbol.

import (
	"fmt"

	"github.com/MichaelKinsy/PiG/internal/specsexp"
)

// autoresearchStateToCsexp encodes st into the pinned (AutoresearchState ...)
// sort form: fixtures/README.md field order, LogStatus lower-case symbols,
// Option encoding (none symbol | bare atom), nested Run/Session records.
//
// toState is the inherited Teamwork sub-form, carried through unchanged and
// validated to be a (State ...) form. The Go autoresearch model does not own
// the Teamwork fields (agents/tasks/ledger/...), and no autoresearch event
// writes them: startAutoresearchEffect's orchestrator-flag forcing
// (teamworkActive/swarmActive := false) is a no-op under
// startAutoresearchGuard, which already requires both flags false (Model.lean
// note 11). The differential therefore pins the autoresearch fields and
// verifies the Teamwork sub-form passes through byte-identically.
func autoresearchStateToCsexp(st AutoresearchState, toState specsexp.Term) (specsexp.Term, error) {
	if head, ok := oracleTermHeadSymbol(toState); !ok || head != "State" {
		return nil, fmt.Errorf("autoresearch oracle encoder: :toState must be a (State ...) form, got %v", toState)
	}
	runs := make(specsexp.List, 0, len(st.Runs))
	for _, r := range st.Runs {
		enc, err := autoresearchRunToCsexp(r)
		if err != nil {
			return nil, err
		}
		runs = append(runs, enc)
	}
	sessions := make(specsexp.List, 0, len(st.Sessions))
	for _, sess := range st.Sessions {
		sessions = append(sessions, specsexp.List{
			specsexp.Symbol("Session"),
			specsexp.Keyword("branch"), specsexp.String(sess.Branch),
			specsexp.Keyword("closed"), specsexp.Bool(sess.Closed),
		})
	}
	direction, err := autoresearchDirectionSymbol(st.MetricDirection)
	if err != nil {
		return nil, err
	}
	maxIterations, err := autoresearchOptNatTerm(st.MaxIterations, "maxIterations")
	if err != nil {
		return nil, err
	}
	// M3 normalization (M-B1 challenger): Go "" baseline means none; Lean
	// none encodes back to "". Lean's some "" is unrepresentable in Go and
	// unpinned by any fixture.
	baseline := specsexp.Term(specsexp.Symbol("none"))
	if st.Baseline != "" {
		baseline = specsexp.String(st.Baseline)
	}
	return specsexp.List{
		specsexp.Symbol("AutoresearchState"),
		specsexp.Keyword("toState"), toState,
		specsexp.Keyword("sessionOpened"), specsexp.Bool(st.SessionOpened),
		specsexp.Keyword("goal"), specsexp.String(st.Goal),
		specsexp.Keyword("metricDirection"), direction,
		specsexp.Keyword("maxIterations"), maxIterations,
		specsexp.Keyword("segment"), specsexp.Int(int64(st.Segment)),
		specsexp.Keyword("runs"), runs,
		specsexp.Keyword("baseline"), baseline,
		specsexp.Keyword("notes"), specsexp.String(st.Notes),
		specsexp.Keyword("armedResume"), specsexp.Bool(st.ArmedResume),
		specsexp.Keyword("pendingInput"), specsexp.Bool(st.PendingInput),
		specsexp.Keyword("nudgeCount"), specsexp.Int(int64(st.NudgeCount)),
		specsexp.Keyword("budgetExhausted"), specsexp.Bool(st.BudgetStop),
		specsexp.Keyword("sessions"), sessions,
		specsexp.Keyword("activeBranch"), specsexp.String(st.ActiveBranch),
		// :escalations (slice L4 schema pin, Model.lean note 16) encodes LAST —
		// after activeBranch — byte-matching the Lean encoder's field order
		// (SpecOracle.lean encodeAutoresearchState); empty renders ().
		specsexp.Keyword("escalations"), autoresearchEscalationsToCsexp(st.Escalations),
	}, nil
}

// autoresearchEscalationsToCsexp encodes the escalation records (slice G1,
// Model.lean note 16): (Escalation :summary <string> :directions
// (<bare-string>*)), keyword fields in declaration order, byte-matching the
// Lean encoder (SpecOracle.lean encodeEscalation) per fixtures/README.md.
func autoresearchEscalationsToCsexp(escalations []AutoresearchEscalation) specsexp.Term {
	out := make(specsexp.List, 0, len(escalations))
	for _, e := range escalations {
		dirs := make(specsexp.List, 0, len(e.Directions))
		for _, d := range e.Directions {
			dirs = append(dirs, specsexp.String(d))
		}
		out = append(out, specsexp.List{
			specsexp.Symbol("Escalation"),
			specsexp.Keyword("summary"), specsexp.String(e.Summary),
			specsexp.Keyword("directions"), dirs,
		})
	}
	return out
}

// autoresearchRunToCsexp encodes one Run record (README field order: id,
// segment, stage, exitCode, parsedMetric, logStatus). ParsedMetric is the
// Option Int metric proxy — negative values allowed; ExitCode is Option Nat —
// non-negative only (the B2 sentinels 124/128+signum/255 all fit).
func autoresearchRunToCsexp(r AutoresearchRun) (specsexp.Term, error) {
	stage, err := autoresearchStageSymbol(r.Stage)
	if err != nil {
		return nil, err
	}
	exitCode, err := autoresearchOptNatTerm(r.ExitCode, "exitCode")
	if err != nil {
		return nil, err
	}
	parsedMetric := specsexp.Term(specsexp.Symbol("none"))
	if r.ParsedMetric != nil {
		parsedMetric = specsexp.Int(int64(*r.ParsedMetric))
	}
	logStatus := specsexp.Term(specsexp.Symbol("none"))
	if r.LogStatus != "" {
		sym, err := autoresearchLogStatusSymbol(r.LogStatus)
		if err != nil {
			return nil, err
		}
		logStatus = sym
	}
	return specsexp.List{
		specsexp.Symbol("Run"),
		specsexp.Keyword("id"), specsexp.String(r.ID),
		specsexp.Keyword("segment"), specsexp.Int(int64(r.Segment)),
		specsexp.Keyword("stage"), stage,
		specsexp.Keyword("exitCode"), exitCode,
		specsexp.Keyword("parsedMetric"), parsedMetric,
		specsexp.Keyword("logStatus"), logStatus,
	}, nil
}

// autoresearchOracleStep maps one fixture event (head symbol + keyword
// arguments, README "Protocol event" form) to the Go guard + effect pair that
// production uses (autoresearch.go; Model.lean stepCase), and returns the
// outcome term: specsexp.Bool(false) when the guard blocks — README: a
// blocked event is pinned as (outcome false), never a sort form — otherwise
// the encoded state form of the effect result.
func autoresearchOracleStep(st AutoresearchState, event specsexp.List, toState specsexp.Term) (specsexp.Term, error) {
	if len(event) == 0 {
		return nil, fmt.Errorf("autoresearch oracle: event form is empty")
	}
	head, ok := event[0].(specsexp.Symbol)
	if !ok {
		return nil, fmt.Errorf("autoresearch oracle: event head must be a symbol, got %T", event[0])
	}
	switch string(head) {
	case "StartAutoresearch":
		if err := oracleCheckKnownArgs(event, "goal"); err != nil {
			return nil, err
		}
		goal, err := oracleArgString(event, "goal")
		if err != nil {
			return nil, err
		}
		if !startAutoresearchGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(startAutoresearchEffect(st, goal), toState)
	case "InitExperiment":
		if err := oracleCheckKnownArgs(event, "direction", "cap"); err != nil {
			return nil, err
		}
		dirSym, err := oracleArgSymbol(event, "direction")
		if err != nil {
			return nil, err
		}
		direction, err := autoresearchOracleDirection(dirSym)
		if err != nil {
			return nil, err
		}
		capVal, err := oracleArgOptNat(event, "cap")
		if err != nil {
			return nil, err
		}
		if !initExperimentGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(initExperimentEffect(st, direction, capVal), toState)
	case "NewSegment":
		if err := oracleCheckKnownArgs(event, "baseline"); err != nil {
			return nil, err
		}
		baseline, err := oracleArgString(event, "baseline")
		if err != nil {
			return nil, err
		}
		if !newSegmentGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(newSegmentEffect(st, baseline), toState)
	case "RunExperiment":
		if err := oracleCheckKnownArgs(event, "runId"); err != nil {
			return nil, err
		}
		runID, err := oracleArgString(event, "runId")
		if err != nil {
			return nil, err
		}
		if !runExperimentGuard(st, runID) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(runExperimentEffect(st, runID), toState)
	case "RunComplete":
		if err := oracleCheckKnownArgs(event, "runId", "exitCode", "parsedMetric"); err != nil {
			return nil, err
		}
		runID, err := oracleArgString(event, "runId")
		if err != nil {
			return nil, err
		}
		exitCode, err := oracleArgNat(event, "exitCode")
		if err != nil {
			return nil, err
		}
		parsedMetric, err := oracleArgOptInt(event, "parsedMetric")
		if err != nil {
			return nil, err
		}
		if !runCompleteGuard(st, runID) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(runCompleteEffect(st, runID, exitCode, parsedMetric), toState)
	case "LogExperiment":
		// :justification is optional (missing or `none` = none, Model.lean
		// note 17) and :judgeApproved is optional (missing = true, note 18);
		// both are decoded through the known-args pin: unknown args error,
		// never silently ignored (T2 finding m4). The effect stays
		// justification- and judge-free — both are event-local.
		if err := oracleCheckKnownArgs(event, "runId", "status", "justification", "judgeApproved"); err != nil {
			return nil, err
		}
		runID, err := oracleArgString(event, "runId")
		if err != nil {
			return nil, err
		}
		statusSym, err := oracleArgSymbol(event, "status")
		if err != nil {
			return nil, err
		}
		status, err := autoresearchOracleLogStatus(statusSym)
		if err != nil {
			return nil, err
		}
		justification, err := oracleArgOptString(event, "justification")
		if err != nil {
			return nil, err
		}
		judgeApproved, err := oracleArgOptBool(event, "judgeApproved", true)
		if err != nil {
			return nil, err
		}
		if !logExperimentGuard(st, runID, status, justification, judgeApproved) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(logExperimentEffect(st, runID, status), toState)
	case "UpdateNotes":
		if err := oracleCheckKnownArgs(event, "body"); err != nil {
			return nil, err
		}
		body, err := oracleArgString(event, "body")
		if err != nil {
			return nil, err
		}
		if !updateNotesGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(updateNotesEffect(st, body), toState)
	case "ContinueLoop":
		if err := oracleCheckKnownArgs(event); err != nil {
			return nil, err
		}
		if !continueLoopGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(continueLoopEffect(st), toState)
	case "StopAutoresearch":
		if err := oracleCheckKnownArgs(event); err != nil {
			return nil, err
		}
		if !stopAutoresearchGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(stopAutoresearchEffect(st), toState)
	case "ClearAutoresearch":
		if err := oracleCheckKnownArgs(event, "branch"); err != nil {
			return nil, err
		}
		branch, err := oracleArgString(event, "branch")
		if err != nil {
			return nil, err
		}
		if !clearAutoresearchGuard(st, branch) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(clearAutoresearchEffect(st, branch), toState)
	case "BudgetExhausted":
		if err := oracleCheckKnownArgs(event); err != nil {
			return nil, err
		}
		if !budgetExhaustedGuard(st) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(budgetExhaustedEffect(st), toState)
	case "Escalate":
		if err := oracleCheckKnownArgs(event, "summary", "directions"); err != nil {
			return nil, err
		}
		summary, err := oracleArgString(event, "summary")
		if err != nil {
			return nil, err
		}
		directions, err := oracleArgStringList(event, "directions")
		if err != nil {
			return nil, err
		}
		if !escalateGuard(st, directions) {
			return specsexp.Bool(false), nil
		}
		return autoresearchStateToCsexp(escalateEffect(st, summary, directions), toState)
	default:
		return nil, fmt.Errorf("autoresearch oracle: unknown event %q (pinned set: Model.lean Event constructors)", head)
	}
}

// autoresearchDirectionSymbol maps the Go metric direction to the fixture
// symbol (README: Lean constructor casing).
func autoresearchDirectionSymbol(d AutoresearchDirection) (specsexp.Term, error) {
	switch d {
	case AutoresearchLower:
		return specsexp.Symbol("Lower"), nil
	case AutoresearchHigher:
		return specsexp.Symbol("Higher"), nil
	default:
		return nil, fmt.Errorf("autoresearch oracle encoder: unknown metric direction %q", d)
	}
}

// autoresearchStageSymbol maps the Go run stage to the fixture symbol.
func autoresearchStageSymbol(s AutoresearchRunStage) (specsexp.Term, error) {
	switch s {
	case AutoresearchStagePending:
		return specsexp.Symbol("Pending"), nil
	case AutoresearchStageCompleted:
		return specsexp.Symbol("Completed"), nil
	case AutoresearchStageLogged:
		return specsexp.Symbol("Logged"), nil
	default:
		return nil, fmt.Errorf("autoresearch oracle encoder: unknown run stage %q", s)
	}
}

// autoresearchLogStatusSymbol maps the Go log status to the fixture symbol.
// LogStatus constructors are lower-case in Lean (README casing rule); the Go
// checks_failed spelling maps to the checksFailed symbol.
func autoresearchLogStatusSymbol(s AutoresearchLogStatus) (specsexp.Term, error) {
	switch s {
	case AutoresearchKeep:
		return specsexp.Symbol("keep"), nil
	case AutoresearchDiscard:
		return specsexp.Symbol("discard"), nil
	case AutoresearchCrash:
		return specsexp.Symbol("crash"), nil
	case AutoresearchChecksFailed:
		return specsexp.Symbol("checksFailed"), nil
	default:
		return nil, fmt.Errorf("autoresearch oracle encoder: unknown log status %q", s)
	}
}

// autoresearchOptNatTerm encodes an Option Nat value: the none symbol or a
// non-negative integer.
func autoresearchOptNatTerm(v *int, field string) (specsexp.Term, error) {
	if v == nil {
		return specsexp.Symbol("none"), nil
	}
	if *v < 0 {
		return nil, fmt.Errorf("autoresearch oracle encoder: :%s must be a non-negative integer (Option Nat), got %d", field, *v)
	}
	return specsexp.Int(int64(*v)), nil
}

// autoresearchOracleDirection decodes the event :direction symbol.
func autoresearchOracleDirection(sym string) (AutoresearchDirection, error) {
	switch sym {
	case "Lower":
		return AutoresearchLower, nil
	case "Higher":
		return AutoresearchHigher, nil
	default:
		return "", fmt.Errorf("autoresearch oracle: unknown MetricDirection symbol %q", sym)
	}
}

// autoresearchOracleLogStatus decodes the event :status symbol (the fixture
// casing is the Lean constructor spelling, checksFailed included).
func autoresearchOracleLogStatus(sym string) (AutoresearchLogStatus, error) {
	switch sym {
	case "keep":
		return AutoresearchKeep, nil
	case "discard":
		return AutoresearchDiscard, nil
	case "crash":
		return AutoresearchCrash, nil
	case "checksFailed":
		return AutoresearchChecksFailed, nil
	default:
		return "", fmt.Errorf("autoresearch oracle: unknown LogStatus symbol %q", sym)
	}
}

// oracleTermHeadSymbol returns the head symbol of a list term.
func oracleTermHeadSymbol(term specsexp.Term) (string, bool) {
	l, ok := term.(specsexp.List)
	if !ok || len(l) == 0 {
		return "", false
	}
	s, ok := l[0].(specsexp.Symbol)
	return string(s), ok
}

// oracleArgTerm returns the term following the given keyword in an event list
// (canonical layout: keyword and value are sibling atoms).
func oracleArgTerm(l specsexp.List, key string) (specsexp.Term, bool) {
	for i, el := range l {
		if kw, ok := el.(specsexp.Keyword); ok && string(kw) == key && i+1 < len(l) {
			return l[i+1], true
		}
	}
	return nil, false
}

// oracleCheckKnownArgs mirrors SpecOracle.lean checkKnownArgs (slice L4, T2
// finding m4): every keyword of an autoresearch event argument list must be in
// the pinned argument set (fixtures/README.md event table); an unknown or
// typo'd keyword is a hard ERROR, never silently ignored. Keyword positions
// are the even offsets of the argument list (event[1:]); odd offsets are
// values, type-checked by the field decoders.
func oracleCheckKnownArgs(l specsexp.List, allowed ...string) error {
	head, _ := oracleTermHeadSymbol(l)
	for i := 1; i < len(l); i += 2 {
		kw, ok := l[i].(specsexp.Keyword)
		if !ok {
			return fmt.Errorf("autoresearch oracle: event %s: expected keyword arguments, got %v", head, l[i])
		}
		known := false
		for _, a := range allowed {
			if string(kw) == a {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("autoresearch oracle: event %s: unknown argument :%s (unknown args error, never ignored)", head, kw)
		}
	}
	return nil
}

// oracleArgOptionalTerm returns the term following the given keyword, and ok
// = false when the keyword is ABSENT (an optional event argument, e.g. the
// LogExperiment :justification). A keyword present WITHOUT a value is a hard
// error, mirroring SpecOracle.lean fieldOptStr ("has no value") — never
// silently decoded as absent.
func oracleArgOptionalTerm(l specsexp.List, key string) (specsexp.Term, bool, error) {
	for i, el := range l {
		if kw, ok := el.(specsexp.Keyword); ok && string(kw) == key {
			if i+1 >= len(l) {
				return nil, false, fmt.Errorf("autoresearch oracle: :%s has no value", key)
			}
			return l[i+1], true, nil
		}
	}
	return nil, false, nil
}

// oracleArgOptString decodes an optional Option String event argument:
// ABSENT decodes to nil (Go none), the `none` symbol decodes to nil, and any
// other bare string is some s (Model.lean note 17; mirrors decodeOptStr').
// An empty string is some "" — present, distinct from none, as in Lean.
func oracleArgOptString(l specsexp.List, key string) (*string, error) {
	v, ok, err := oracleArgOptionalTerm(l, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	switch tv := v.(type) {
	case specsexp.Symbol:
		if tv == "none" {
			return nil, nil
		}
	case specsexp.String:
		s := string(tv)
		return &s, nil
	}
	return nil, fmt.Errorf("autoresearch oracle: :%s must be none or a string, got %v", key, v)
}

// oracleArgOptBool decodes an optional Bool event argument with a caller-
// supplied default: ABSENT returns def; a keyword present WITHOUT a value
// hard-errors via oracleArgOptionalTerm; any non-Bool value hard-errors.
func oracleArgOptBool(l specsexp.List, key string, def bool) (bool, error) {
	v, ok, err := oracleArgOptionalTerm(l, key)
	if err != nil {
		return false, err
	}
	if !ok {
		return def, nil
	}
	b, ok := v.(specsexp.Bool)
	if !ok {
		return false, fmt.Errorf("autoresearch oracle: :%s must be a boolean, got %v", key, v)
	}
	return bool(b), nil
}

// oracleArgStringList decodes a bare-string list event argument (Escalate's
// :directions); every element must be a string term.
func oracleArgStringList(l specsexp.List, key string) ([]string, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return nil, fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	list, ok := v.(specsexp.List)
	if !ok {
		return nil, fmt.Errorf("autoresearch oracle: :%s must be a list, got %v", key, v)
	}
	out := make([]string, 0, len(list))
	for _, el := range list {
		s, ok := el.(specsexp.String)
		if !ok {
			return nil, fmt.Errorf("autoresearch oracle: :%s must contain bare strings, got %v", key, el)
		}
		out = append(out, string(s))
	}
	return out, nil
}

func oracleArgString(l specsexp.List, key string) (string, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return "", fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	s, ok := v.(specsexp.String)
	if !ok {
		return "", fmt.Errorf("autoresearch oracle: :%s must be a string, got %v", key, v)
	}
	return string(s), nil
}

func oracleArgSymbol(l specsexp.List, key string) (string, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return "", fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	s, ok := v.(specsexp.Symbol)
	if !ok {
		return "", fmt.Errorf("autoresearch oracle: :%s must be a symbol, got %v", key, v)
	}
	return string(s), nil
}

// oracleArgNat decodes a Nat event argument (non-negative integer; Lean
// fieldNat domain).
func oracleArgNat(l specsexp.List, key string) (int, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return 0, fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	n, ok := v.(specsexp.Int)
	if !ok || n < 0 {
		return 0, fmt.Errorf("autoresearch oracle: :%s must be a non-negative integer (Nat), got %v", key, v)
	}
	return int(n), nil
}

// oracleArgOptNat decodes an Option Nat event argument: none symbol or a
// non-negative integer.
func oracleArgOptNat(l specsexp.List, key string) (*int, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return nil, fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	switch tv := v.(type) {
	case specsexp.Symbol:
		if tv == "none" {
			return nil, nil
		}
	case specsexp.Int:
		if tv < 0 {
			return nil, fmt.Errorf("autoresearch oracle: :%s must be none or a non-negative integer (Option Nat), got %d", key, tv)
		}
		i := int(tv)
		return &i, nil
	}
	return nil, fmt.Errorf("autoresearch oracle: :%s must be none or a non-negative integer, got %v", key, v)
}

// oracleArgOptInt decodes an Option Int event argument: none symbol or an
// integer (the metric proxy allows negatives).
func oracleArgOptInt(l specsexp.List, key string) (*int, error) {
	v, ok := oracleArgTerm(l, key)
	if !ok {
		return nil, fmt.Errorf("autoresearch oracle: event is missing :%s", key)
	}
	switch tv := v.(type) {
	case specsexp.Symbol:
		if tv == "none" {
			return nil, nil
		}
	case specsexp.Int:
		i := int(tv)
		return &i, nil
	}
	return nil, fmt.Errorf("autoresearch oracle: :%s must be none or an integer, got %v", key, v)
}
