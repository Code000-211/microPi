package workflows

import (
	"strings"
	"testing"
)

// µPi: guards Option C 3-line walking ASCII piglet frame rendering and MICROPI_PIG=off opt-out.
func TestPigWidgetFramesAndDisableEnv(t *testing.T) {
	right := renderPigWidgetFrame(4, 1, 0)
	if len(right) != 3 {
		t.Fatalf("expected 3 lines, got %d", len(right))
	}
	if !strings.HasPrefix(right[0], "    ") || !strings.Contains(right[1], "@( oo )") {
		t.Fatalf("unexpected right-facing pig frame: %#v", right)
	}

	left := renderPigWidgetFrame(2, -1, 1)
	if !strings.HasPrefix(left[1], "  ") || !strings.Contains(left[1], "( oo )~") {
		t.Fatalf("unexpected left-facing pig frame: %#v", left)
	}

	t.Setenv("MICROPI_PIG", "off")
	if !pigWidgetDisabled() {
		t.Fatal("expected pigWidgetDisabled()=true when MICROPI_PIG=off")
	}
}
