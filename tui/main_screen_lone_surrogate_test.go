package tui

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/internal/jsstring"
)

// pi: packages/tui/src/tui-main-screen.ts doRender, packages/tui/src/tui.ts applyLineResets

// The process terminal encodes the frame like Node's stdout, so the unpaired surrogate reaches the screen as U+FFFD.
func TestMainScreenLoneSurrogateRowIsEncodedByProcessTerminal(t *testing.T) {
	t.Setenv("COLUMNS", "20")
	t.Setenv("LINES", "10")
	var out bytes.Buffer
	lines := []string{"fits", "ok"}
	ui := NewTuiMainScreen(NewProcessTerminalWithOutput(nil, nil, &out), nil, t.TempDir())
	ui.Add(renderFuncComponent(func(int) []string { return lines }))
	ui.Render()
	out.Reset()
	lines = []string{"fits", strings.Repeat("x", 20) + jsstring.FromUTF16([]uint16{0xd83d})}
	if value := renderRecover(ui); value != nil {
		t.Fatalf("render terminated: %v", value)
	}
	if got := out.String(); !strings.Contains(got, strings.Repeat("x", 20)+"\uFFFD") || !utf8.ValidString(got) {
		t.Fatalf("bytes = %q, want the row ending in U+FFFD as valid UTF-8", got)
	}
}
