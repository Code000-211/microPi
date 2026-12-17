package tui

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// login-dialog.ts:21-29: the dialog is Focusable and its focused setter assigns input.focused, so the prompt input emits the
// hardware-cursor marker only while the dialog holds TUI focus.
func TestLoginDialogFocusPropagatesToPromptInput(t *testing.T) {
	render := func(d *LoginDialogComponent) string { return strings.Join(d.Render(60), "\n") }
	d := NewLoginDialogComponent(nil, "Acme", nil, "")
	var _ Focusable = d
	if d.Focused() {
		t.Fatal("a new dialog is focused")
	}
	d.ShowPrompt("Paste the code", "")
	if strings.Contains(render(d), widthx.CursorMarker) {
		t.Fatal("an unfocused dialog rendered the hardware cursor marker")
	}
	d.SetFocused(true)
	if !d.Focused() || !strings.Contains(render(d), widthx.CursorMarker) {
		t.Fatalf("focusing the dialog did not focus its prompt input: focused=%v", d.Focused())
	}
	d.SetFocused(false)
	if strings.Contains(render(d), widthx.CursorMarker) {
		t.Fatal("unfocusing the dialog left the prompt input focused")
	}
	// A prompt shown while the dialog is focused starts focused.
	d.SetFocused(true)
	d.HandleInput("\r")
	d.ShowPrompt("Second prompt", "")
	if !strings.Contains(render(d), widthx.CursorMarker) {
		t.Fatal("a prompt shown in a focused dialog was not focused")
	}
}
