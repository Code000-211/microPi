package codingagent

import (
	"context"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func testExplorerItems() []CommandExplorerItem {
	return []CommandExplorerItem{
		{Name: "new", Group: "Session", Description: "Start a new session"},
		{Name: "model", Group: "Model", Description: "Select model", ArgumentHint: "<provider/model>", TakesArguments: true},
		{Name: "settings", Group: "Config", Description: "Open settings menu"},
		{Name: "hotkeys", Group: "Info", Description: "Show all keyboard shortcuts"},
		{Name: "deploy", Group: "Uncategorized", Description: "Deploy current build", TakesArguments: true},
		{Name: "review", Group: "Workflow", Description: "Run code review"},
		{Name: "skill:tdd", Group: "Skills", Description: "Test-driven development", TakesArguments: true},
	}
}

func TestCommandExplorerTabsAndGrouping(t *testing.T) {
	c := NewCommandExplorerComponent(testExplorerItems(), CommandExplorerOptions{})
	wantTabs := []string{"All", "Session", "Model", "Workflow", "Config", "Info", "Skills", "Uncategorized"}
	if len(c.tabs) != len(wantTabs) {
		t.Fatalf("tabs = %v, want %v", c.tabs, wantTabs)
	}
	for i := range wantTabs {
		if c.tabs[i] != wantTabs[i] {
			t.Fatalf("tabs[%d] = %q, want %q (all=%v)", i, c.tabs[i], wantTabs[i], c.tabs)
		}
	}

	// Tab switches to Session (1 item).
	c.HandleInput("\t")
	if c.activeGroup() != "Session" {
		t.Fatalf("after Tab activeGroup = %q, want Session", c.activeGroup())
	}
	if len(c.filtered) != 1 || c.items[c.filtered[0]].Name != "new" {
		t.Fatalf("Session filtered = %v, want [new]", c.filtered)
	}

	// Shift+Tab wraps back to All.
	c.HandleInput("\x1b[Z")
	if c.activeGroup() != "" {
		t.Fatalf("after Shift+Tab activeGroup = %q, want All", c.activeGroup())
	}
	if len(c.filtered) != len(testExplorerItems()) {
		t.Fatalf("All filtered len = %d, want %d", len(c.filtered), len(testExplorerItems()))
	}
}

func TestCommandExplorerFuzzyFilterAndSelection(t *testing.T) {
	var selected *CommandExplorerItem
	closed := false
	c := NewCommandExplorerComponent(testExplorerItems(), CommandExplorerOptions{
		OnSelect: func(item CommandExplorerItem) {
			cp := item
			selected = &cp
		},
		OnClose: func() { closed = true },
	})

	// Type "mdl" -> fuzzy matches "model".
	c.HandleInput("m")
	c.HandleInput("d")
	c.HandleInput("l")
	if len(c.filtered) == 0 || c.items[c.filtered[0]].Name != "model" {
		t.Fatalf("expected 'model' first for query 'mdl', got filtered=%v", c.filtered)
	}

	// Press Enter -> selects "model".
	c.HandleInput("\r")
	if selected == nil || selected.Name != "model" {
		t.Fatalf("selected = %+v, want model", selected)
	}
	if closed {
		t.Fatal("OnClose should not be called when OnSelect handles selection")
	}

	// Backspace and Ctrl+U clear filter, Esc closes.
	c.HandleInput("\x7f")
	if c.query != "md" {
		t.Fatalf("after backspace query = %q, want %q", c.query, "md")
	}
	c.HandleInput("\x15") // Ctrl+U
	if c.query != "" {
		t.Fatalf("after Ctrl+U query = %q, want empty", c.query)
	}
	c.HandleInput("\x1b")
	if !closed {
		t.Fatal("Esc should call OnClose")
	}
}

func TestCommandExplorerRenderWidthAndHeight(t *testing.T) {
	c := NewCommandExplorerComponent(testExplorerItems(), CommandExplorerOptions{
		Rows: func() int { return 14 },
	})
	lines := c.Render(72)
	if len(lines) != 14 {
		t.Fatalf("rendered %d lines, want 14", len(lines))
	}
	for i, line := range lines {
		if w := widthx.VisibleWidth(line); w != 72 {
			t.Fatalf("line %d visible width = %d, want 72: %q", i, w, line)
		}
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "/new") || !strings.Contains(joined, "/model") {
		t.Fatalf("rendered output missing commands:\n%s", joined)
	}

	// Regression: narrow width with a long custom group name must not panic on strings.Repeat.
	longGroupItems := []CommandExplorerItem{
		{Name: "custom", Group: strings.Repeat("g", 30), Description: "Long group"},
	}
	longC := NewCommandExplorerComponent(longGroupItems, CommandExplorerOptions{
		Rows: func() int { return 10 },
	})
	for _, w := range []int{44, 45, 48, 52} {
		out := longC.Render(w)
		if len(out) != 10 {
			t.Fatalf("width %d rendered %d lines, want 10", w, len(out))
		}
		for i, line := range out {
			if vw := widthx.VisibleWidth(line); vw != w {
				t.Fatalf("width %d line %d visible width = %d, want %d", w, i, vw, w)
			}
		}
	}
}

func TestBuiltinSlashCommandsHaveGroups(t *testing.T) {
	for _, cmd := range BuiltinSlashCommands() {
		if cmd.Hidden || strings.HasPrefix(cmd.Name, "probe-") {
			continue
		}
		if strings.TrimSpace(cmd.Group) == "" {
			t.Errorf("builtin slash command %q has empty Group", cmd.Name)
		}
	}
}

func TestDoubleSlashOpensCommandExplorerAndPrefillsEditor(t *testing.T) {
	m, _ := newExtensionDialogProbe(t)

	// Typing `/` then `/` in an empty editor opens the command explorer and clears `//`.
	if err := m.handleEditorAction(context.Background(), actionInsert, "/"); err != nil {
		t.Fatalf("first slash: %v", err)
	}
	if err := m.handleEditorAction(context.Background(), actionInsert, "/"); err != nil {
		t.Fatalf("second slash: %v", err)
	}
	if m.commandExplorer == nil {
		t.Fatal("expected commandExplorer to be open after typing //")
	}
	if m.tuiInst.ActiveOverlay() == nil {
		t.Fatal("expected ActiveOverlay to be non-nil")
	}
	if got := m.editor.Text(); got != "" {
		t.Fatalf("editor text = %q, want empty while explorer is open", got)
	}

	// Filter to "model" (TakesArguments: true) and confirm with Enter.
	m.commandExplorer.HandleInput("m")
	m.commandExplorer.HandleInput("o")
	m.commandExplorer.HandleInput("d")
	m.commandExplorer.HandleInput("e")
	m.commandExplorer.HandleInput("l")
	m.commandExplorer.HandleInput("\r")

	if m.commandExplorer != nil {
		t.Fatal("expected commandExplorer to close after Enter")
	}
	if m.tuiInst.ActiveOverlay() != nil {
		t.Fatal("expected ActiveOverlay to be nil after selection")
	}
	if got := m.editor.Text(); got != "/model " {
		t.Fatalf("editor text = %q, want %q", got, "/model ")
	}

	// Typing `//` after existing text should NOT open the command explorer.
	m.editor.SetText("http:")
	if err := m.handleEditorAction(context.Background(), actionInsert, "/"); err != nil {
		t.Fatalf("http:/: %v", err)
	}
	if err := m.handleEditorAction(context.Background(), actionInsert, "/"); err != nil {
		t.Fatalf("http://: %v", err)
	}
	if m.commandExplorer != nil {
		t.Fatal("typing // mid-text should not open commandExplorer")
	}
	if got := m.editor.Text(); got != "http://" {
		t.Fatalf("editor text = %q, want %q", got, "http://")
	}
}
