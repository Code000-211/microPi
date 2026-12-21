package workflows

import (
	"strings"
	"testing"
	"time"
)

func TestReconcileInterruptedSwarmUnits(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	sb := SwarmBoard{
		Active: true,
		Units: []SwarmUnit{
			{ID: "W1", Title: "Done unit", Status: "done"},
			{ID: "W2", Title: "Running unit", Status: "running"},
			{ID: "W3", Title: "Pending unit", Status: "pending"},
		},
	}

	if changed := reconcileInterruptedSwarmUnits(&sb, now, "interrupted: test"); !changed {
		t.Fatalf("expected changed=true when a unit is running")
	}
	if sb.Units[0].Status != "done" {
		t.Errorf("W1 status changed: %q", sb.Units[0].Status)
	}
	if sb.Units[1].Status != "failed" || !strings.Contains(sb.Units[1].Error, "interrupted: test") || sb.Units[1].CompletedAt == nil {
		t.Errorf("W2 not properly reconciled: %+v", sb.Units[1])
	}
	if sb.Units[2].Status != "pending" {
		t.Errorf("W3 status changed: %q", sb.Units[2].Status)
	}

	if changed := reconcileInterruptedSwarmUnits(&sb, now, "interrupted: again"); changed {
		t.Fatalf("expected changed=false on second pass")
	}
}

func TestControllerDisposeCheckpointsRunningSwarmUnits(t *testing.T) {
	c := &Controller{
		swarm: &swarmState{
			board: SwarmBoard{
				Active: true,
				Units: []SwarmUnit{
					{ID: "W1", Title: "In flight", Status: "running"},
					{ID: "W2", Title: "Queued", Status: "pending"},
				},
			},
			nextRetryAt: make(map[string]time.Time),
		},
	}

	c.Dispose()

	if c.swarm.board.Active {
		t.Errorf("expected Active=false after Dispose")
	}
	if c.swarm.board.Units[0].Status != "failed" || !strings.Contains(c.swarm.board.Units[0].Error, "disposed") {
		t.Errorf("expected W1 to be marked failed/disposed, got %+v", c.swarm.board.Units[0])
	}
	if c.swarm.board.Units[1].Status != "pending" {
		t.Errorf("expected W2 to stay pending, got %+v", c.swarm.board.Units[1])
	}
}
