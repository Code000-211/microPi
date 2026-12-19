package tui

import (
	"fmt"
	"strings"
	"time"
)

// WorkingGroupComponent groups consecutive tool calls (and optionally thinking blocks)
// from a single agent turn into one collapsible summary row (issue #83).
// It implements SetExpanded so the existing global tool expansion toggle (app.tools.expand)
// expands and collapses it with zero extra keybindings or LLM calls.
type WorkingGroupComponent struct {
	items         []Component
	toolCounts    map[string]int
	toolOrder     []string
	toolTotal     int
	thinkingCount int
	startedAt     time.Time
	finishedAt    time.Time
	expanded      bool
}

// NewWorkingGroupComponent creates a WorkingGroupComponent starting in the given expanded state.
func NewWorkingGroupComponent(expanded bool) *WorkingGroupComponent {
	return &WorkingGroupComponent{
		toolCounts: make(map[string]int),
		startedAt:  time.Now(),
		expanded:   expanded,
	}
}

// AddTool appends a tool card to the group and updates its summary counts.
func (w *WorkingGroupComponent) AddTool(name string, comp Component) {
	if comp == nil {
		return
	}
	if name == "" {
		name = "tool"
	}
	if _, seen := w.toolCounts[name]; !seen {
		w.toolOrder = append(w.toolOrder, name)
	}
	w.toolCounts[name]++
	w.toolTotal++
	w.items = append(w.items, comp)
}

// AddThinking appends a thinking-only assistant block to the group and updates the thinking counter.
func (w *WorkingGroupComponent) AddThinking(comp Component) {
	if comp == nil {
		return
	}
	w.thinkingCount++
	w.items = append(w.items, comp)
}

// Finish marks the group complete so its elapsed duration stops advancing.
func (w *WorkingGroupComponent) Finish(at time.Time) {
	if w.finishedAt.IsZero() {
		w.finishedAt = at
	}
}

// SetExpanded switches between the single-line summary and the full chronological step list.
func (w *WorkingGroupComponent) SetExpanded(expanded bool) {
	w.expanded = expanded
}

// Expanded reports whether the group currently shows its child components.
func (w *WorkingGroupComponent) Expanded() bool {
	return w.expanded
}

// Count reports the total number of grouped components.
func (w *WorkingGroupComponent) Count() int {
	return len(w.items)
}

// Invalidate forwards invalidation to all contained components.
func (w *WorkingGroupComponent) Invalidate() {
	for _, item := range w.items {
		item.Invalidate()
	}
}

func (w *WorkingGroupComponent) summaryLine() string {
	chevron := "▸"
	label := "Working"
	if !w.finishedAt.IsZero() {
		label = "Worked"
	}
	if w.expanded {
		chevron = "▾"
	}

	var parts []string
	if w.toolTotal > 0 {
		noun := "tools"
		if w.toolTotal == 1 {
			noun = "tool"
		}
		var names []string
		for _, name := range w.toolOrder {
			c := w.toolCounts[name]
			if c > 1 {
				names = append(names, fmt.Sprintf("%s ×%d", name, c))
			} else {
				names = append(names, name)
			}
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s)", w.toolTotal, noun, strings.Join(names, ", ")))
	}
	if w.thinkingCount > 0 {
		parts = append(parts, fmt.Sprintf("%d thinking", w.thinkingCount))
	}

	end := w.finishedAt
	if end.IsZero() {
		end = time.Now()
	}
	if dur := end.Sub(w.startedAt); dur >= 100*time.Millisecond {
		parts = append(parts, fmt.Sprintf("%.1fs", dur.Seconds()))
	}

	body := strings.Join(parts, " · ")
	if body != "" {
		body = " · " + body
	}
	hint := ""
	if !w.expanded {
		hint = "  (ctrl+o to expand)"
	}

	if theme := ActiveTheme(); theme != nil {
		return theme.Fg("accent", chevron) + " " + theme.Fg("muted", label) + theme.Fg("dim", body+hint)
	}
	return chevron + " " + label + body + hint
}

// Render returns either the compact single-line summary or the header followed by every grouped component.
func (w *WorkingGroupComponent) Render(width int) []string {
	if len(w.items) == 0 {
		return nil
	}
	lines := []string{w.summaryLine()}
	if !w.expanded {
		return lines
	}
	for _, item := range w.items {
		lines = append(lines, item.Render(width)...)
	}
	return lines
}
