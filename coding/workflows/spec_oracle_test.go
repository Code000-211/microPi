package workflows

// TestSpecOracleDifferential is the Go side of the closed-loop spec harness
// (plan S11, formal/ORACLE_DESIGN.md §4). Per fixture in formal/fixtures, it
// decodes the (initial ...) sort with internal/specsexp, calls the mapped Go
// predicate, and requires the Go result to equal the committed Lean oracle
// outcome in formal/fixtures/outcomes/<id>.csexp. It also asserts each
// fixture's own (expected ...) agrees with the committed outcome, so a stale
// outcome file fails here even where no Go predicate runs.
//
// Hermetic by design: no shell-out to lake/Lean (ORACLE_DESIGN.md §4); the
// CI staleness gate (plan S12, `lake exe spec-oracle --check`) regenerates
// the outcome files.
//
// Fixture dir: repo-relative ../../formal/fixtures, or SPEC_FIXTURES_PATH.
//
// Mapped probes (event head -> Go predicate):
//   - gateIterationPassed -> TeamworkGateLedger.EvaluateMilestoneGate(...).Passed
//   - depsSatisfied       -> depsSatisfied (teamwork_guards.go)
//   - restartCapReached   -> restartCapReached (teamwork_guards.go)
//
// Fixtures with no pure Go counterpart are skipped with a reason recorded in
// specOracleSkippedClaims; any other unmapped event head fails the test so a
// new fixture cannot silently drop out of differential coverage.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/internal/specsexp"
)

// specOracleMappedClaims lists the fixture claim ids this harness must consume
// and compare against the committed oracle outcomes. A mapped fixture that is
// missing, renamed, or skipped fails the test.
var specOracleMappedClaims = []string{
	"gate-unanimous-pass",
	"gate-reject-blocks",
	"deps-blocked-pending-dep",
	"deps-ok-after-dep-done",
	"restart-cap-reached",
	"restart-under-cap",
}

// specOracleSkippedClaims lists fixtures with no pure Go counterpart; each
// entry must carry a reason (ORACLE_DESIGN.md §2 mapping).
var specOracleSkippedClaims = map[string]string{
	"gate-record-approve": "GateRecord is a deterministic transition implemented only inside the live team_gate_record tool runtime (actor state, persistence, GATE_STATUS.md rendering); it has no pure Go predicate over the fixture domain",
	// Autoresearch fixtures (slice A8): committed outcomes are Autoresearch.State
	// state forms, but this harness's Go comparison path handles bool probe
	// outcomes only; mapping to the pure 1:1 Go model (coding/workflows/
	// autoresearch.go) needs state-form outcome comparison (follow-up filed).
	// Fidelity is checked Lean-side by lake exe spec-oracle --check; Go behavior
	// coverage lives in autoresearch_test.go.
	"autoresearch-budget-stop":               "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-cap-block":                 "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-cap-mode-off":              "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-clear-no-session-block":    "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-cross-branch-clear":        "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-cross-segment-log-block":   "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-double-pending-block":      "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-duplicate-run-id-block":    "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-happy-complete":            "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-happy-init":                "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-happy-keep":                "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-happy-run":                 "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-happy-start":               "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-keep-gate-dirty-block":     "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-keep-gate-exit-block":      "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-keep-gate-no-metric-block": "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-log-crash-dirty":           "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-nudge-cap-block":           "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	"autoresearch-stale-arm-block":           "Autoresearch.State step semantics are verified Lean-side only (formal/Autoresearch/Model.lean; lake exe spec-oracle --check regenerates and compares the committed outcomes); this harness compares bool probe outcomes only and these fixtures' outcomes are state forms, so the pure Go counterpart (coding/workflows/autoresearch.go) is unmapped pending state-form outcome comparison (follow-up filed); Go behavior coverage lives in autoresearch_test.go",
	// Hub fixtures ('Hardened wait' S4): the HubState step semantics are verified
	// Lean-side only (lake exe spec-oracle --check regenerates and compares the
	// committed outcomes); a pure Go probe would re-implement the model, which is
	// exactly what the harness avoids. Behavior-level Go coverage lives in
	// internal/codingagent/jobs and the S5 covering tests in coding/subagents.
	"hub-incident-post-fix":   "HubState step model (formal/Hub/Transition.lean) has no pure Go predicate; fidelity is checked Lean-side by lake exe spec-oracle --check, behaviorally by the internal/codingagent/jobs scoped-wait suite",
	"hub-bug-a":               "HubState step model (formal/Hub/Transition.lean) has no pure Go predicate; fidelity is checked Lean-side by lake exe spec-oracle --check, behaviorally by the internal/codingagent/jobs scoped-wait suite",
	"hub-bug-b":               "HubState step model (formal/Hub/Transition.lean) has no pure Go predicate; fidelity is checked Lean-side by lake exe spec-oracle --check, behaviorally by the internal/codingagent/jobs scoped-wait suite",
	"hub-f5-reporter-blocked": "HubState step model (formal/Hub/Transition.lean) has no pure Go predicate; fidelity is checked Lean-side by lake exe spec-oracle --check, behaviorally by the internal/codingagent/jobs scoped-wait suite",
}

func TestSpecOracleDifferential(t *testing.T) {
	dir := os.Getenv("SPEC_FIXTURES_PATH")
	if dir == "" {
		dir = filepath.Join("..", "..", "formal", "fixtures")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("spec fixtures dir %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".csexp") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("no fixture files found in %s", dir)
	}

	covered := map[string]bool{}
	var skipped []string
	for _, name := range names {
		fixturePath := filepath.Join(dir, name)
		id, initial, event, expected := decodeOracleFixture(t, fixturePath)

		// The committed oracle outcome for this fixture (schema per board note N22:
		// (result (claim <id>) (outcome <x>))).
		outcomePath := filepath.Join(dir, "outcomes", name)
		outcome := decodeOracleOutcome(t, outcomePath, id)

		// Staleness guard: the fixture's own (expected ...) must agree with the
		// committed outcome, byte-for-byte after canonical re-serialization.
		wantCanonical := string(specsexp.Write(specsexp.List{specsexp.Symbol("outcome"), outcome}))
		if got := string(specsexp.Write(expected)); got != wantCanonical {
			t.Errorf("fixture %s: expected and committed outcome disagree (stale outcome file?)\nfixture expected: %s\noutcome file: %s", id, got, wantCanonical)
		}

		head, _ := event[0].(specsexp.Symbol)
		var goResult bool
		switch string(head) {
		case "gateIterationPassed":
			ledger := decodeOracleLedger(t, id, initial)
			milestone := oracleFieldString(t, id, event, "milestone")
			iteration := int(oracleFieldInt(t, id, event, "iteration"))
			eval := (&TeamworkGateLedger{Verdicts: ledger}).EvaluateMilestoneGate(milestone, iteration)
			goResult = eval.Passed
		case "depsSatisfied":
			tasks := decodeOracleTasks(t, id, initial)
			taskID := oracleFieldString(t, id, event, "taskId")
			var found *coding.TeamTaskSnapshot
			for i := range tasks {
				if tasks[i].ID == taskID {
					found = &tasks[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("fixture %s: event targets taskId %q, not present in initial Tasks", id, taskID)
			}
			goResult = depsSatisfied(tasks, *found)
		case "restartCapReached":
			goResult = restartCapReached(decodeOracleWatchdogRestarts(t, id, initial))
		default:
			if reason, ok := specOracleSkippedClaims[id]; ok {
				skipped = append(skipped, fmt.Sprintf("%s: %s", id, reason))
				continue
			}
			t.Fatalf("fixture %s: event head %q has no Go mapping; add a decoder or record the fixture in specOracleSkippedClaims with a reason", id, head)
		}

		outcomeBool, ok := outcome.(specsexp.Bool)
		if !ok {
			t.Fatalf("fixture %s: probe outcome must be true/false, got %T", id, outcome)
		}
		if goResult != bool(outcomeBool) {
			t.Errorf("fixture %s: Go result %v, oracle outcome %v", id, goResult, bool(outcomeBool))
		}
		covered[id] = true
	}

	for _, id := range specOracleMappedClaims {
		if !covered[id] {
			t.Errorf("mapped fixture claim %s was not consumed by the harness", id)
		}
	}
	for _, s := range skipped {
		t.Logf("skipped (no Go counterpart): %s", s)
	}
}

// decodeOracleFixture parses a fixture file of the pinned shape
// (claim <id> (initial <sort>) (event <probe-or-event>) (expected <outcome>))
// and returns the claim id plus the initial/event/expected term lists.
func decodeOracleFixture(t *testing.T, path string) (id string, initial, event, expected specsexp.List) {
	t.Helper()
	top := parseOracleList(t, path)
	claim, ok := top[0].(specsexp.Symbol)
	if !ok || claim != "claim" {
		t.Fatalf("%s: top-level list must start with the symbol claim, got %T", path, top[0])
	}
	idSym, ok := top[1].(specsexp.Symbol)
	if !ok {
		t.Fatalf("%s: claim id must be a symbol, got %T", path, top[1])
	}
	id = string(idSym)
	getSection := func(name string) specsexp.List {
		v, ok := oracleSection(top, name)
		if !ok {
			t.Fatalf("%s: fixture is missing the (%s …) section", path, name)
		}
		l, ok := v.(specsexp.List)
		if !ok {
			t.Fatalf("%s: (%s …) section must hold one list term, got %T", path, name, v)
		}
		return l
	}
	initial = getSection("initial")
	event = getSection("event")
	expected = getSection("expected")
	return id, initial, event, expected
}

// oracleSection returns the payload of the (name <payload>) section list whose
// head symbol matches.
func oracleSection(l specsexp.List, name string) (specsexp.Term, bool) {
	for _, el := range l {
		section, ok := el.(specsexp.List)
		if !ok || len(section) != 2 {
			continue
		}
		if sym, ok := section[0].(specsexp.Symbol); ok && string(sym) == name {
			return section[1], true
		}
	}
	return nil, false
}

// decodeOracleOutcome parses a committed outcome file (result (claim <id>)
// (outcome <x>)) and returns the outcome term, verifying the claim id.
func decodeOracleOutcome(t *testing.T, path, wantID string) specsexp.Term {
	t.Helper()
	top := parseOracleList(t, path)
	head, ok := top[0].(specsexp.Symbol)
	if !ok || head != "result" {
		t.Fatalf("%s: outcome file must start with the symbol result, got %T", path, top[0])
	}
	claimTerm, ok := oracleSection(top, "claim")
	if !ok {
		t.Fatalf("%s: outcome file is missing (claim …)", path)
	}
	claimID, ok := claimTerm.(specsexp.Symbol)
	if !ok || string(claimID) != wantID {
		t.Fatalf("%s: outcome claim id %v does not match fixture id %q", path, claimTerm, wantID)
	}
	outcome, ok := oracleSection(top, "outcome")
	if !ok {
		t.Fatalf("%s: outcome file is missing (outcome …)", path)
	}
	return outcome
}

// decodeOracleLedger decodes an initial (Ledger (GateEntry …)*) into the Go
// gate-ledger domain. Role/verdict casing is normalized to the production
// domain (lowercase role, uppercase verdict) the way team_gate_record stores
// them; EvaluateMilestoneGate normalizes again, so this is belt-and-braces.
func decodeOracleLedger(t *testing.T, fixtureID string, initial specsexp.List) []TeamworkGateVerdict {
	t.Helper()
	head, ok := firstSymbol(initial)
	if !ok || head != "Ledger" {
		t.Fatalf("fixture %s: gate probe initial must be a Ledger sort, got %v", fixtureID, initial)
	}
	var verdicts []TeamworkGateVerdict
	for _, el := range initial[1:] {
		entry, ok := el.(specsexp.List)
		if !ok || len(entry) == 0 {
			t.Fatalf("fixture %s: Ledger entry must be a list, got %v", fixtureID, el)
		}
		if h, _ := entry[0].(specsexp.Symbol); h != "GateEntry" {
			t.Fatalf("fixture %s: Ledger entry must be headed by GateEntry, got %v", fixtureID, entry[0])
		}
		verdicts = append(verdicts, TeamworkGateVerdict{
			Milestone: oracleFieldString(t, fixtureID, entry, "milestone"),
			Iteration: int(oracleFieldInt(t, fixtureID, entry, "iteration")),
			Role:      strings.ToLower(oracleFieldSymbol(t, fixtureID, entry, "role")),
			Verdict:   strings.ToUpper(oracleFieldSymbol(t, fixtureID, entry, "verdict")),
		})
	}
	return verdicts
}

// decodeOracleTasks decodes an initial (Tasks (Task …)*) into the Go board
// domain. Status is lowercased: fixtures carry the Lean TaskStatus casing
// (Pending/Done/…), production stores lowercase status strings
// (coding.TeamTaskSnapshot.Status), and the deps guard compares against
// "done" verbatim — the casing translation is part of the fixture→Go domain
// mapping, not of the predicate under test.
func decodeOracleTasks(t *testing.T, fixtureID string, initial specsexp.List) []coding.TeamTaskSnapshot {
	t.Helper()
	head, ok := firstSymbol(initial)
	if !ok || head != "Tasks" {
		t.Fatalf("fixture %s: deps probe initial must be a Tasks sort, got %v", fixtureID, initial)
	}
	var tasks []coding.TeamTaskSnapshot
	for _, el := range initial[1:] {
		entry, ok := el.(specsexp.List)
		if !ok || len(entry) == 0 {
			t.Fatalf("fixture %s: Tasks entry must be a list, got %v", fixtureID, el)
		}
		if h, _ := entry[0].(specsexp.Symbol); h != "Task" {
			t.Fatalf("fixture %s: Tasks entry must be headed by Task, got %v", fixtureID, entry[0])
		}
		task := coding.TeamTaskSnapshot{
			ID:     oracleFieldString(t, fixtureID, entry, "id"),
			Status: strings.ToLower(oracleFieldSymbol(t, fixtureID, entry, "status")),
			Assignee: func() string {
				v, ok := oracleField(entry, "assignee")
				if !ok {
					return ""
				}
				if sym, ok := v.(specsexp.Symbol); ok && sym == "none" {
					return ""
				}
				s, ok := v.(specsexp.String)
				if !ok {
					t.Fatalf("fixture %s: :assignee must be none or a string, got %v", fixtureID, v)
				}
				return string(s)
			}(),
		}
		depsTerm, ok := oracleField(entry, "dependsOn")
		if !ok {
			t.Fatalf("fixture %s: Task is missing :dependsOn", fixtureID)
		}
		deps, ok := depsTerm.(specsexp.List)
		if !ok {
			t.Fatalf("fixture %s: :dependsOn must be a list, got %v", fixtureID, depsTerm)
		}
		for _, d := range deps {
			s, ok := d.(specsexp.String)
			if !ok {
				t.Fatalf("fixture %s: :dependsOn entries must be strings, got %v", fixtureID, d)
			}
			task.DependsOn = append(task.DependsOn, string(s))
		}
		tasks = append(tasks, task)
	}
	return tasks
}

// decodeOracleWatchdogRestarts decodes an initial (Watchdog :restartCount <int>).
func decodeOracleWatchdogRestarts(t *testing.T, fixtureID string, initial specsexp.List) int {
	t.Helper()
	head, ok := firstSymbol(initial)
	if !ok || head != "Watchdog" {
		t.Fatalf("fixture %s: restart probe initial must be a Watchdog sort, got %v", fixtureID, initial)
	}
	return int(oracleFieldInt(t, fixtureID, initial, "restartCount"))
}

// firstSymbol returns the head symbol of a non-empty list term.
func firstSymbol(l specsexp.List) (string, bool) {
	if len(l) == 0 {
		return "", false
	}
	s, ok := l[0].(specsexp.Symbol)
	return string(s), ok
}

// parseOracleList reads a c-sexp file and requires a non-empty top-level list.
func parseOracleList(t *testing.T, path string) specsexp.List {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	term, err := specsexp.Parse(data)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	l, ok := term.(specsexp.List)
	if !ok || len(l) == 0 {
		t.Fatalf("%s: top level must be a non-empty list, got %T", path, term)
	}
	return l
}

// oracleField returns the term following the given keyword in a list
// (canonical layout: keyword and value are sibling atoms).
func oracleField(l specsexp.List, key string) (specsexp.Term, bool) {
	for i, el := range l {
		if kw, ok := el.(specsexp.Keyword); ok && string(kw) == key && i+1 < len(l) {
			return l[i+1], true
		}
	}
	return nil, false
}

func oracleFieldString(t *testing.T, fixtureID string, l specsexp.List, key string) string {
	t.Helper()
	v, ok := oracleField(l, key)
	if !ok {
		t.Fatalf("fixture %s: missing :%s", fixtureID, key)
	}
	s, ok := v.(specsexp.String)
	if !ok {
		t.Fatalf("fixture %s: :%s must be a string, got %v", fixtureID, key, v)
	}
	return string(s)
}

func oracleFieldSymbol(t *testing.T, fixtureID string, l specsexp.List, key string) string {
	t.Helper()
	v, ok := oracleField(l, key)
	if !ok {
		t.Fatalf("fixture %s: missing :%s", fixtureID, key)
	}
	s, ok := v.(specsexp.Symbol)
	if !ok {
		t.Fatalf("fixture %s: :%s must be a symbol, got %v", fixtureID, key, v)
	}
	return string(s)
}

func oracleFieldInt(t *testing.T, fixtureID string, l specsexp.List, key string) int64 {
	t.Helper()
	v, ok := oracleField(l, key)
	if !ok {
		t.Fatalf("fixture %s: missing :%s", fixtureID, key)
	}
	n, ok := v.(specsexp.Int)
	if !ok {
		t.Fatalf("fixture %s: :%s must be an integer, got %v", fixtureID, key, v)
	}
	return int64(n)
}
