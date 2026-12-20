package workflows

import (
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: guards 4-line animated Nyan Cat frame rendering, tok/s speed scaling, delta byte counting, and MICROPI_PIG=off opt-out.
func TestNyanWidgetFramesSpeedAndDisableEnv(t *testing.T) {
	idle := renderNyanWidgetFrame(0, 0)
	if len(idle) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(idle))
	}
	if !strings.Contains(idle[1], "thinking...") {
		t.Fatalf("expected thinking... label when idle, got %q", idle[1])
	}

	fast := renderNyanWidgetFrame(1, 150)
	if len(fast) != 4 {
		t.Fatalf("expected 4 lines, got %d", len(fast))
	}
	if !strings.Contains(fast[1], "150 tok/s") {
		t.Fatalf("expected 150 tok/s label, got %q", fast[1])
	}
	if !strings.Contains(fast[2], "*") {
		t.Fatalf("expected turbo spark at 150 tok/s, got %q", fast[2])
	}

	slowDelay := nyanIntervalForTPS(0)
	midDelay := nyanIntervalForTPS(50)
	fastDelay := nyanIntervalForTPS(180)
	if !(slowDelay > midDelay && midDelay > fastDelay) {
		t.Fatalf("expected monotonic speedup, got slow=%v mid=%v fast=%v", slowDelay, midDelay, fastDelay)
	}
	if nyanTrailLenForTPS(0) >= nyanTrailLenForTPS(180) {
		t.Fatalf("expected rainbow trail to grow with tok/s")
	}

	t0 := time.Now()
	m := newTokMeter(t0)
	m.addBytes(40) // ~10 tokens
	if got := m.sample(t0.Add(200 * time.Millisecond)); got <= 0 {
		t.Fatalf("expected positive EMA tok/s after delta, got %v", got)
	}

	if got := assistantDeltaBytes(ai.TextDeltaEvent{Delta: "hello"}); got != 5 {
		t.Fatalf("expected 5 bytes from TextDeltaEvent, got %d", got)
	}
	if got := assistantDeltaBytes(&ai.ThinkingDeltaEvent{Delta: "plan"}); got != 4 {
		t.Fatalf("expected 4 bytes from *ThinkingDeltaEvent, got %d", got)
	}
	if got := assistantDeltaBytes(ai.ToolCallDeltaEvent{Delta: "{}"}); got != 2 {
		t.Fatalf("expected 2 bytes from ToolCallDeltaEvent, got %d", got)
	}

	t.Setenv("MICROPI_PIG", "off")
	if !pigWidgetDisabled() {
		t.Fatal("expected pigWidgetDisabled()=true when MICROPI_PIG=off")
	}
}

// µPi: guards showNyanCat setting opt-out: defaults to true, and setting showNyanCat=false disables the Nyan Cat widget.
func TestNyanWidgetSettingOptOut(t *testing.T) {
	sess, _ := newWorkflowTestSession(t, func(_ ai.TranscriptContext, _ int) []ai.AssistantContentBlock {
		return []ai.AssistantContentBlock{ai.TextContent{Text: "ok"}}
	}, newFakeAskUI(), nil)
	ctrl := forSession(sess, nil)

	sm := sess.Services().SettingsManager()
	if !sm.GetShowNyanCat() || !ctrl.showNyanCatEnabled() {
		t.Fatal("expected showNyanCat to default to true")
	}
	if err := sm.SetShowNyanCat(false); err != nil {
		t.Fatalf("SetShowNyanCat(false): %v", err)
	}
	if sm.GetShowNyanCat() || ctrl.showNyanCatEnabled() {
		t.Fatal("expected showNyanCat=false to disable Nyan Cat widget")
	}
	if err := sm.SetShowNyanCat(true); err != nil {
		t.Fatalf("SetShowNyanCat(true): %v", err)
	}
	if !sm.GetShowNyanCat() || !ctrl.showNyanCatEnabled() {
		t.Fatal("expected showNyanCat=true to re-enable Nyan Cat widget")
	}
}
