package tui

import (
	"strings"
	"testing"
	"time"
)

// µPi: guards WorkingGroupComponent collapsed single-line summary, expanded chronological output, and SetExpanded toggle (issue #83).
func TestWorkingGroupComponentCollapseAndExpand(t *testing.T) {
	wg := NewWorkingGroupComponent(false)
	wg.startedAt = time.Now().Add(-1500 * time.Millisecond)

	wg.AddThinking(NewText("plan step"))
	wg.AddTool("read", NewText("read a.go"))
	wg.AddTool("read", NewText("read b.go"))
	wg.AddTool("bash", NewText("go test"))
	wg.Finish(time.Now())

	collapsed := wg.Render(80)
	if len(collapsed) != 1 {
		t.Fatalf("expected 1 line when collapsed, got %d: %#v", len(collapsed), collapsed)
	}
	header := collapsed[0]
	for _, want := range []string{"Worked", "3 tools", "read ×2", "bash", "1 thinking", "ctrl+o to expand"} {
		if !strings.Contains(header, want) {
			t.Fatalf("expected %q in header %q", want, header)
		}
	}

	wg.SetExpanded(true)
	expanded := wg.Render(80)
	if len(expanded) != 5 {
		t.Fatalf("expected header + 4 items when expanded, got %d: %#v", len(expanded), expanded)
	}
	if !strings.Contains(expanded[0], "▾") {
		t.Fatalf("expected expanded chevron, got %q", expanded[0])
	}
}
