package workflows

import (
	"strings"

	"github.com/MichaelKinsy/PiG/coding"
)

// µPi: pure guard predicates extracted from inline tool/watchdog closures so
// the differential harness (spec_oracle_test.go, plan S11) and production
// share one predicate per Lean model guard (formal/ORACLE_DESIGN.md §3.3).

// depsSatisfied reports whether every *existing* dependency of task is done.
// Nonexistent dependency ids are ignored (faithful to the Lean model and to
// the original inline loop). Extracted verbatim from the team_task_update
// Done-guard so fixture tests and production share one predicate; the
// EqualFold id comparison is kept from the inline loop (fixtures use
// exact-case ids, so EqualFold ≡ exact match there).
func depsSatisfied(tasks []coding.TeamTaskSnapshot, task coding.TeamTaskSnapshot) bool {
	if len(task.DependsOn) == 0 {
		return true
	}
	for _, depID := range task.DependsOn {
		for _, other := range tasks {
			if strings.EqualFold(other.ID, strings.TrimSpace(depID)) && other.Status != "done" {
				return false
			}
		}
	}
	return true
}

// restartCapReached reports whether the watchdog restart budget is exhausted
// (teamwork.go watchdogTick cap path, BugLedger e/g-2b). Pure mirror of the
// Lean `restartCapReached` over the maxTeamworkRestarts constant.
func restartCapReached(restarts int) bool { return restarts >= maxTeamworkRestarts }
