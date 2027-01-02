package codingagent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

// TestHandleExtensionDialogChatScrollWheel guards scrolling the capped chat
// transcript with wheel events before the renderer handles viewport input.
func TestHandleExtensionDialogChatScrollWheel(t *testing.T) {
	chat := tui.NewContainer()
	chat.SetMaxLines(10)
	m := &InteractiveMode{chatContainer: chat}

	if !m.handleExtensionDialogChatScroll("\x1b[<64;1;1M") {
		t.Fatal("wheel up was not handled")
	}
	if got := chat.ScrollOffset(); got != 1 {
		t.Fatalf("scroll offset = %d, want 1", got)
	}
	if !m.handleExtensionDialogChatScroll("\x1b[<65;1;1M") {
		t.Fatal("wheel down was not handled")
	}
	if got := chat.ScrollOffset(); got != 0 {
		t.Fatalf("scroll offset = %d, want 0", got)
	}
	if m.handleExtensionDialogChatScroll("x") {
		t.Fatal("non-scroll input was handled")
	}
}
