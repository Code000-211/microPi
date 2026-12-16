package workflows

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

// µPi: Option C 3-line walking ASCII piglet widget shown in the TUI while the agent is thinking/working.
// Runs only between OnAgentStart and OnAgentEnd (zero idle timer overhead) and clears cleanly on finish.
// Set MICROPI_PIG=off to disable.

const (
	pigWidgetKey     = "micropi-pig"
	pigTrackMaxPad   = 18
	pigFrameInterval = 180 * time.Millisecond
	pigColorStart    = "\x1b[38;5;211m"
	pigColorReset    = "\x1b[0m"
)

var (
	pigFramesRight = [][3]string{
		{"  ^..^  ", "@( oo ) ", "  /  \\  "},
		{"  ^..^  ", "~( oo ) ", "  |  |  "},
		{"  ^..^  ", "@( oo ) ", "  \\  /  "},
		{"  ^..^  ", "~( oo ) ", "  |  |  "},
	}
	pigFramesLeft = [][3]string{
		{"  ^..^  ", " ( oo )@", "  /  \\  "},
		{"  ^..^  ", " ( oo )~", "  |  |  "},
		{"  ^..^  ", " ( oo )@", "  \\  /  "},
		{"  ^..^  ", " ( oo )~", "  |  |  "},
	}
)

func pigWidgetDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("MICROPI_PIG")))
	return v == "off" || v == "0" || v == "false"
}

func renderPigWidgetFrame(pos, dir, frame int) []string {
	if pos < 0 {
		pos = 0
	}
	if pos > pigTrackMaxPad {
		pos = pigTrackMaxPad
	}
	frames := pigFramesRight
	if dir < 0 {
		frames = pigFramesLeft
	}
	art := frames[frame%len(frames)]
	pad := strings.Repeat(" ", pos)
	return []string{
		pad + pigColorStart + art[0] + pigColorReset,
		pad + pigColorStart + art[1] + pigColorReset,
		pad + pigColorStart + art[2] + pigColorReset,
	}
}

func (c *Controller) startPigWidget(ctx context.Context) {
	if pigWidgetDisabled() || !c.hasUI(ctx) {
		return
	}
	ui := c.uiContext(ctx)
	if !isRealUI(ui) {
		return
	}

	c.stopPigWidget()

	c.mu.Lock()
	if c.disposed {
		c.mu.Unlock()
		return
	}
	pCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.pigStop = cancel
	c.pigDone = done
	c.mu.Unlock()

	opts := &extension.ExtensionWidgetOptions{Placement: extension.WidgetPlacementAboveEditor}
	ui.SetWidget(pigWidgetKey, renderPigWidgetFrame(0, 1, 0), opts)

	go func() {
		defer close(done)
		ticker := time.NewTicker(pigFrameInterval)
		defer ticker.Stop()
		pos, dir, frame := 0, 1, 0
		for {
			select {
			case <-pCtx.Done():
				return
			case <-ticker.C:
				frame = (frame + 1) % len(pigFramesRight)
				pos += dir
				if pos >= pigTrackMaxPad {
					pos = pigTrackMaxPad
					dir = -1
				} else if pos <= 0 {
					pos = 0
					dir = 1
				}
				ui.SetWidget(pigWidgetKey, renderPigWidgetFrame(pos, dir, frame), opts)
			}
		}
	}()
}

func (c *Controller) stopPigWidget() {
	c.mu.Lock()
	stop := c.pigStop
	done := c.pigDone
	ui := c.lastUI
	c.pigStop = nil
	c.pigDone = nil
	c.mu.Unlock()

	if stop != nil {
		stop()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
	if isRealUI(ui) {
		ui.SetWidget(pigWidgetKey, nil, &extension.ExtensionWidgetOptions{Placement: extension.WidgetPlacementAboveEditor})
	}
}
