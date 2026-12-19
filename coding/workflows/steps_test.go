package workflows

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension/extensiontest"
)

func TestUpdateStepsToolAndStatusPill(t *testing.T) {
	_, ctx, ctrl := autoresearchToolSetup(t, "")
	pi := extensiontest.NewFake()
	tool := updateStepsTool(pi)

	// Rejects empty list and invalid status.
	if _, err := tool.Execute(ctx, "c1", json.RawMessage(`{"steps":[]}`), nil); err == nil {
		t.Fatal("expected error for empty steps")
	}
	if _, err := tool.Execute(ctx, "c2", json.RawMessage(`{"steps":[{"title":"Step 1","status":"bogus"}]}`), nil); err == nil {
		t.Fatal("expected error for invalid step status")
	}

	// Valid replacement populates Snapshot().Steps and formatStatusPill.
	if _, err := tool.Execute(ctx, "c3", json.RawMessage(`{"steps":[{"title":"Read code","status":"done"},{"title":"Implement fix","status":"in_progress"},{"title":"Run tests","status":"pending"}]}`), nil); err != nil {
		t.Fatalf("update_steps failed: %v", err)
	}
	snap := ctrl.Snapshot()
	if len(snap.Steps) != 3 {
		t.Fatalf("snap.Steps len = %d, want 3", len(snap.Steps))
	}
	if snap.Steps[0].Title != "Read code" || snap.Steps[0].Status != "done" || snap.Steps[1].Status != "in_progress" {
		t.Fatalf("unexpected snap.Steps: %+v", snap.Steps)
	}
	if pill := formatStatusPill(snap); !strings.Contains(pill, "steps 1/3") {
		t.Fatalf("formatStatusPill = %q, want substring %q", pill, "steps 1/3")
	}

	// Mutating returned snapshot slice does not alias Controller.steps.
	snap.Steps[0].Status = "failed"
	if got := ctrl.Snapshot().Steps[0].Status; got != "done" {
		t.Fatalf("Snapshot().Steps aliased internal state: got %q, want %q", got, "done")
	}
}
