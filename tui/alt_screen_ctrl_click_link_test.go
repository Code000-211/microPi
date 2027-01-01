package tui

import (
	"bytes"
	"testing"
)

type linkCardComponent struct {
	lines  []string
	clicks int
}

func (c *linkCardComponent) Render(int) []string { return c.lines }
func (c *linkCardComponent) Invalidate()         {}
func (c *linkCardComponent) HandleMouse(ev TuiMouseEvent) *TuiMouseDispatchResult {
	if ev.Type == MousePress {
		c.clicks++
		return &TuiMouseDispatchResult{TuiMouseEventResult: TuiMouseEventResult{Handled: true}}
	}
	return nil
}

// µPi: guards Ctrl+Click opening plain URLs and OSC 8 links even inside clickable MouseHandler
// widgets under fullscreen terminal mouse capture.
func TestAltScreenCtrlClickOpensPlainAndWidgetLinks(t *testing.T) {
	var opened []string
	var buf bytes.Buffer
	alt := NewTuiAltScreenWithOutput(&buf, 80, 10, TuiAltScreenOptions{
		OpenURL: func(u string) { opened = append(opened, u) },
	})
	alt.SetRenderDispatcher(func(f func()) { f() })
	card := &linkCardComponent{
		lines: []string{
			"listening on http://localhost:8080/status ok",
			"open \x1b]8;;https://example.com/a\x1b\\link\x1b]8;;\x1b\\ here",
		},
	}
	alt.Add(card)
	alt.Start()
	t.Cleanup(func() { alt.StopWithOptions(StopOptions{}) })

	// 1. Plain left-click on plain URL inside clickable widget goes to the widget, not OpenURL.
	alt.handleMouseEvent(sgrMouseEvent{button: 0, x: 16, y: 0, release: false})
	alt.handleMouseEvent(sgrMouseEvent{button: 0, x: 16, y: 0, release: true})
	if len(opened) != 0 {
		t.Fatalf("plain click on plain URL should not open browser, got %v", opened)
	}
	if card.clicks != 1 {
		t.Fatalf("expected widget to receive plain click, got %d", card.clicks)
	}

	// 2. Ctrl+Click (SGR button=16) on plain URL inside clickable widget opens the URL and does not trigger widget click.
	alt.handleMouseEvent(sgrMouseEvent{button: 16, x: 16, y: 0, release: false})
	// Simulate releasing Ctrl before releasing mouse button (release with button=0).
	alt.handleMouseEvent(sgrMouseEvent{button: 0, x: 16, y: 0, release: true})
	if len(opened) != 1 || opened[0] != "http://localhost:8080/status" {
		t.Fatalf("Ctrl+Click on plain URL opened = %v, want [http://localhost:8080/status]", opened)
	}
	if card.clicks != 1 {
		t.Fatalf("widget should not swallow Ctrl+Click on URL, clicks=%d", card.clicks)
	}

	// 3. Ctrl+Click on OSC 8 link inside clickable widget opens the OSC 8 target.
	alt.handleMouseEvent(sgrMouseEvent{button: 16, x: 6, y: 1, release: false})
	alt.handleMouseEvent(sgrMouseEvent{button: 16, x: 6, y: 1, release: true})
	if len(opened) != 2 || opened[1] != "https://example.com/a" {
		t.Fatalf("Ctrl+Click on OSC 8 link opened = %v, want second https://example.com/a", opened)
	}
	if card.clicks != 1 {
		t.Fatalf("widget should not swallow Ctrl+Click on OSC 8 link, clicks=%d", card.clicks)
	}
}
