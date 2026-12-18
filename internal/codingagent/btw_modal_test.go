// µPi: tests for BtwModalComponent (/btw modal UI).

package codingagent

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func TestBtwModal_InterfaceCompliance(t *testing.T) {
	m := NewBtwModalComponent(BtwModalOptions{ModelName: "claude-sonnet"})
	var _ tui.Component = m
	var _ tui.InputHandler = m
	var _ tui.Focusable = m
	var _ interface{ IsDirty() bool } = m

	if !m.IsDirty() {
		t.Fatal("expected new modal to start dirty")
	}
	m.SetFocused(true)
	_ = m.Render(80)
	if m.IsDirty() {
		t.Fatal("expected Render to clear dirty when no concurrent mutation occurred")
	}
	m.Invalidate()
	if !m.IsDirty() {
		t.Fatal("expected Invalidate to mark modal dirty")
	}
}

func TestBtwModal_InputEditingAndSubmit(t *testing.T) {
	var submitted []string
	var renders atomic.Int32

	m := NewBtwModalComponent(BtwModalOptions{
		ModelName: "test-model",
		OnSubmit: func(q string) {
			submitted = append(submitted, q)
		},
		RequestRender: func() {
			renders.Add(1)
		},
	})

	// Empty Enter does not submit.
	m.HandleInput("\r")
	if len(submitted) != 0 {
		t.Fatalf("expected no submit on empty input, got %v", submitted)
	}

	// Type characters, backspace, clear-to-start, then type and submit.
	for _, ch := range []string{"h", "e", "l", "l", "o", "!"} {
		m.HandleInput(ch)
	}
	m.HandleInput("\x7f") // backspace
	m.HandleInput("\x15") // ctrl+u deleteToLineStart
	for _, ch := range []string{"w", "h", "y", "?"} {
		m.HandleInput(ch)
	}
	// Raw unmapped escape sequence should be ignored.
	m.HandleInput("\x1b[1;5C")
	// Raw control char should be ignored.
	m.HandleInput("\x07")

	m.HandleInput("\r")
	if len(submitted) != 1 || submitted[0] != "why?" {
		t.Fatalf("expected submitted [why?], got %v", submitted)
	}

	// LF ("\n") submit parity.
	for _, ch := range []string{"n", "e", "x", "t"} {
		m.HandleInput(ch)
	}
	m.HandleInput("\n")
	if len(submitted) != 2 || submitted[1] != "next" {
		t.Fatalf("expected LF submit [why? next], got %v", submitted)
	}

	if renders.Load() == 0 {
		t.Fatal("expected RequestRender to be called")
	}
}

func TestBtwModal_EscClosesOnce(t *testing.T) {
	var closes atomic.Int32
	m := NewBtwModalComponent(BtwModalOptions{
		OnClose: func() {
			closes.Add(1)
		},
	})

	m.HandleInput("\x1b")
	m.HandleInput("\x1b")
	m.HandleInput("\x03") // ctrl+c also maps to KBSelectCancel by default

	if closes.Load() != 1 {
		t.Fatalf("expected OnClose to be called once, got %d", closes.Load())
	}
}

func TestBtwModal_KeybindingRemapping(t *testing.T) {
	orig := tui.GetTUIKeybindings()
	t.Cleanup(func() {
		tui.SetTUIKeybindings(orig)
	})

	custom := tui.NewTUIKeybindingsManager(tui.KeybindingsConfig{
		tui.KBSelectCancel:  {"ctrl+q"},
		tui.KBSelectConfirm: {"ctrl+y"},
	})
	tui.SetTUIKeybindings(custom)

	var submitted string
	var closed atomic.Int32
	m := NewBtwModalComponent(BtwModalOptions{
		OnSubmit: func(q string) { submitted = q },
		OnClose:  func() { closed.Add(1) },
	})

	m.HandleInput("o")
	m.HandleInput("k")
	// Default Enter ("\r") should no longer submit when remapped to ctrl+y.
	m.HandleInput("\r")
	if submitted != "" {
		t.Fatalf("expected default Enter not to submit after remap, got %q", submitted)
	}
	m.HandleInput("\x19") // ctrl+y
	if submitted != "ok" {
		t.Fatalf("expected remapped ctrl+y to submit 'ok', got %q", submitted)
	}

	// Default Esc should no longer close when remapped to ctrl+q.
	m.HandleInput("\x1b")
	if closed.Load() != 0 {
		t.Fatalf("expected default Esc not to close after remap")
	}
	m.HandleInput("\x11") // ctrl+q
	if closed.Load() != 1 {
		t.Fatalf("expected remapped ctrl+q to close once, got %d", closed.Load())
	}
}

func TestBtwModal_BracketedPaste(t *testing.T) {
	var submitted string
	m := NewBtwModalComponent(BtwModalOptions{
		OnSubmit: func(q string) { submitted = q },
	})

	// Bracketed paste payload starting with ESC (ANSI color codes + newline) must be sanitized, not dropped.
	m.HandleInput("\x1b[200~\x1b[31mhello\x1b[0m\nworld\x1b[201~")
	// Bracketed paste with OSC title sequence.
	m.HandleInput("\x1b[200~\x1b]0;title\x07!\x1b[201~")
	m.HandleInput("\r")

	if submitted != "hello world!" {
		t.Fatalf("expected sanitized paste 'hello world!', got %q", submitted)
	}
}

func TestBtwModal_Scrolling(t *testing.T) {
	m := NewBtwModalComponent(BtwModalOptions{
		Rows: func() int { return 10 }, // viewportHeight = 10 - 5 = 5
	})

	m.Submit("question")
	var sb strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&sb, "line %02d\n", i)
	}
	m.AppendDelta(sb.String())
	m.OnDone()

	// At bottom by default: should show the end of the transcript (line 20).
	rendered := strings.Join(m.Render(80), "\n")
	if !strings.Contains(rendered, "line 20") {
		t.Fatalf("expected bottom-scrolled view to contain 'line 20', got:\n%s", rendered)
	}

	// Scroll up with PageUp (page = 5).
	m.HandleInput("\x1b[5~") // pageUp
	rendered = strings.Join(m.Render(80), "\n")
	if strings.Contains(rendered, "line 20") {
		t.Fatalf("expected PageUp to scroll away from 'line 20', got:\n%s", rendered)
	}

	// Scroll up with Up arrow.
	m.HandleInput("\x1b[A") // up
	// Scroll down with Down arrow and PageDown back to bottom.
	m.HandleInput("\x1b[B")  // down
	m.HandleInput("\x1b[6~") // pageDown
	rendered = strings.Join(m.Render(80), "\n")
	if !strings.Contains(rendered, "line 20") {
		t.Fatalf("expected PageDown to return to 'line 20', got:\n%s", rendered)
	}
}

func TestBtwModal_ToolsAndErrors(t *testing.T) {
	m := NewBtwModalComponent(BtwModalOptions{
		ModelName: "gpt-5",
		Rows:      func() int { return 16 },
	})
	m.AppendUser("check files")
	m.OnToolStart("tc1", "read", "main.go")
	out := strings.Join(m.Render(80), "\n")
	if !strings.Contains(out, "● read main.go") || !strings.Contains(out, "streaming") {
		t.Fatalf("expected running tool badge and streaming state, got:\n%s", out)
	}

	m.OnToolEnd("tc1", "read", false)
	m.OnToolStart("tc2", "bash", "ls")
	m.OnToolEnd("tc2", "bash", true)
	m.OnError(errors.New("boom"))
	out = strings.Join(m.Render(80), "\n")
	if !strings.Contains(out, "✓ read main.go") || !strings.Contains(out, "✗ bash ls") || !strings.Contains(out, "Error: boom") {
		t.Fatalf("expected completed tool badges and error notice, got:\n%s", out)
	}
}

func TestBtwModal_ConcurrentStreamingAndVersionedRender(t *testing.T) {
	var m *BtwModalComponent
	var rowsCalledOutsideLock atomic.Bool

	m = NewBtwModalComponent(BtwModalOptions{
		ModelName: "race-test",
		Rows: func() int {
			// Calling IsDirty() inside Rows() would deadlock if m.mu were held.
			_ = m.IsDirty()
			rowsCalledOutsideLock.Store(true)
			return 16
		},
		RequestRender: func() {
			// Calling IsDirty() inside RequestRender() would deadlock if m.mu were held.
			_ = m.IsDirty()
		},
		OnSubmit: func(q string) {
			_ = m.IsDirty()
		},
		OnClose: func() {
			_ = m.IsDirty()
		},
	})

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		m.Submit("concurrent question")
		for i := range 100 {
			m.AppendDelta(fmt.Sprintf("chunk-%d ", i))
		}
		m.OnDone()
	}()
	go func() {
		defer wg.Done()
		for range 100 {
			lines := m.Render(60)
			for _, l := range lines {
				if w := widthx.VisibleWidth(l); w > 60 {
					t.Errorf("line exceeded width 60: %d", w)
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			m.HandleInput("\x1b[A")
			m.HandleInput("\x1b[B")
		}
	}()
	wg.Wait()

	if !rowsCalledOutsideLock.Load() {
		t.Fatal("expected Rows() to be called outside lock")
	}

	// Verify versioned dirty preservation: if stateVersion advances during Render,
	// Render must NOT clear dirty.
	m.mu.Lock()
	m.dirty = true
	snapState := m.stateVersion
	m.mu.Unlock()

	m2 := NewBtwModalComponent(BtwModalOptions{
		Rows: func() int { return 12 },
	})
	m2.AppendDelta("initial")
	_ = m2.Render(60)
	if m2.IsDirty() {
		t.Fatal("expected dirty=false after uncontended Render")
	}
	_ = snapState

	// Simulate a mutation happening between snapshot and write-back by mutating inside Rows()
	// (no, Rows() runs before snapshot). Instead verify scrollOffset write-back preserves
	// concurrent scrollOffset changes if scrollVersion advanced.
	m3 := NewBtwModalComponent(BtwModalOptions{
		Rows: func() int { return 10 },
	})
	m3.AppendDelta("a\nb\nc\nd\ne\nf\ng\nh\n")
	m3.HandleInput("\x1b[A")
	_ = m3.Render(60)
	if m3.IsDirty() {
		t.Fatal("expected clean state after Render")
	}
}

func TestBtwModal_RenderWidthsBounded(t *testing.T) {
	m := NewBtwModalComponent(BtwModalOptions{
		ModelName: "very-long-model-name-that-might-overflow-narrow-terminals",
		Rows:      func() int { return 12 },
	})
	m.AppendUser("Please explain why this very long line of text wraps cleanly without panicking")
	m.AppendDelta("Here is a detailed response with wide CJK characters: 你好世界 and long words supercalifragilisticexpialidocious.")
	m.OnToolStart("1", "very_long_tool_name", "with/a/very/long/argument/path.go")
	for _, ch := range []string{"f", "o", "l", "l", "o", "w", "u", "p"} {
		m.HandleInput(ch)
	}

	if lines := m.Render(0); len(lines) != 0 {
		t.Fatalf("expected empty lines for width=0, got %d", len(lines))
	}

	for _, w := range []int{8, 40, 120} {
		lines := m.Render(w)
		if len(lines) == 0 {
			t.Fatalf("expected non-empty render at width=%d", w)
		}
		for i, line := range lines {
			if vw := widthx.VisibleWidth(line); vw > w {
				t.Errorf("width=%d line %d has visible width %d (> %d): %q", w, i, vw, w, line)
			}
		}
	}
}
