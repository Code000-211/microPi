package codingagent

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/tui"
)

// Pi's updateNodeLabel stamps a saved label with new Date().toISOString() and clears the stamp when the label is removed (tree-selector.ts:639-647).
// Pi renders the stamp only while the timestamp toggle is on, so the clock is the independent denominator here.
func TestTreeSavedLabelCarriesTheSaveTimeAndRemovalClearsIt(t *testing.T) {
	restoreStartupTheme(t)
	previousKeys, previousCaps, previousTheme := tui.GetTUIKeybindings(), tui.GetCapabilities(), tui.ActiveTheme()
	t.Cleanup(func() {
		tui.SetTUIKeybindings(previousKeys)
		tui.SetCapabilities(previousCaps)
		tui.SetTheme(previousTheme.Name)
	})
	tui.SetCapabilities(tui.TerminalCapabilities{TrueColor: true})
	tui.SetTheme("dark")
	DefaultKeybindingsManager().syncToTUI()
	build := func() *tui.TreeSelectorComponent {
		roots := []*SessionTreeNode{{Entry: mustEntry(t, map[string]any{"type": "message", "id": "e1", "parentId": nil, "timestamp": "2018-02-01T10:00:00.000Z", "message": map[string]any{"role": "user", "content": "entry text", "timestamp": 1517479200000}})}}
		leaf := "e1"
		return NewTreeSelectorComponent(roots, &leaf, 40, nil, nil, func(string, *string) {}, nil, "")
	}
	clockTimes := func(from time.Time) []string {
		return []string{from.Format("15:04"), from.Add(time.Minute).Format("15:04"), from.Add(-time.Minute).Format("15:04")}
	}
	selector := build()
	selector.HandleInput("T")
	for _, key := range []string{"L", "n", "o", "t", "e", "\r"} {
		selector.HandleInput(key)
	}
	saved := treeSelectedRow(selector.Render(100))
	matched := false
	for _, hhmm := range clockTimes(time.Now()) {
		if strings.Contains(saved, "[note] "+hhmm+" ") {
			matched = true
		}
	}
	if !matched {
		t.Errorf("saved label row %q lacks the save time next to [note]", saved)
	}
	// Removing the label clears its stamp: no label, no time.
	for _, key := range []string{"L", "\x05", tkBackspace, tkBackspace, tkBackspace, tkBackspace, "\r"} {
		selector.HandleInput(key)
	}
	removed := treeSelectedRow(selector.Render(100))
	if strings.Contains(removed, "[") || regexp.MustCompile(`\d\d:\d\d`).MatchString(removed) {
		t.Errorf("row after removing the label = %q, want no label and no time", removed)
	}
	// A label the toggle shows later carries the same stamp.
	later := build()
	for _, key := range []string{"L", "n", "\r", "T"} {
		later.HandleInput(key)
	}
	matched = false
	for _, hhmm := range clockTimes(time.Now()) {
		if strings.Contains(treeSelectedRow(later.Render(100)), "[n] "+hhmm+" ") {
			matched = true
		}
	}
	if !matched {
		t.Errorf("toggling the time on after saving shows %q", treeSelectedRow(later.Render(100)))
	}
}

// Pi's SearchLine.handleInput is empty and no container routes input to it, so the search line takes no part in input.
func TestTreeSearchLineTakesNoInput(t *testing.T) {
	selector := NewTreeSelectorComponent(nil, nil, 40, nil, nil, nil, nil, "")
	handlers := 0
	for _, child := range selector.Children() {
		if _, ok := child.(interface{ HandleInput(string) }); ok {
			handlers++
		}
	}
	if handlers != 0 {
		t.Errorf("%d children of the tree selector take input; Pi's children (spacer, border, text, help, search line, containers) take none", handlers)
	}
}

// TreeSelectorComponent.capturesViewportInput is true exactly while no label input is open (tree-selector.ts:1414-1416).
func TestTreeSelectorCapturesViewportInputExceptWhileLabelling(t *testing.T) {
	previousKeys := tui.GetTUIKeybindings()
	t.Cleanup(func() { tui.SetTUIKeybindings(previousKeys) })
	DefaultKeybindingsManager().syncToTUI()
	leaf := "e1"
	roots := []*SessionTreeNode{{Entry: mustEntry(t, map[string]any{"type": "message", "id": "e1", "parentId": nil, "timestamp": "2018-02-01T10:00:00.000Z", "message": map[string]any{"role": "user", "content": "entry text", "timestamp": 1517479200000}})}}
	selector := NewTreeSelectorComponent(roots, &leaf, 40, nil, nil, nil, nil, "")
	steps := []struct {
		key  string
		want bool
	}{{"", true}, {"L", false}, {"x", false}, {tkEscape, true}, {"L", false}, {"\r", true}}
	for _, step := range steps {
		if step.key != "" {
			selector.HandleInput(step.key)
		}
		if got := selector.CapturesViewportInput(); got != step.want {
			t.Fatalf("after %q CapturesViewportInput = %v, want %v", step.key, got, step.want)
		}
	}
}
