// µPi: native TUI dialog component for extension.AskQuestionsUIContext (ask_question, /grill-me, /plan, /goal, /teamwork).

package codingagent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

const (
	// askQuestionsWriteInMaxRows caps the free-input viewport. Fixed answer
	// rows wrap without a cap; only the "Other" field scrolls.
	askQuestionsWriteInMaxRows = 6

	// A private-use marker inserted at the caret before wrapping. It is never
	// returned to the caller and is replaced with the visible block cursor
	// after wrapping, so wrap boundaries cannot leave the cursor invisible.
	askQuestionsCaretSentinel = "\uE000"
	askQuestionsCaret         = "█"
)

// AskQuestionsComponent renders one or more structured questions in the TUI editor slot,
// supporting single-select, multi-select, recommended badges, inline write-in ("Other"), and Skip.
type AskQuestionsComponent struct {
	req      extension.AskQuestionsRequest
	step     int
	cursor   int
	selected []map[int]bool
	writeIns []string
	// Carets are byte offsets into writeIns, always on grapheme boundaries.
	writeInCursors []int
	// First visible wrapped row of each question's write-in viewport.
	writeInScrollTops []int
	skipped           []bool
	editingWrite      bool
	countdownSecs     int
	countdown         *tui.CountdownTimer
	done              bool
	cancelled         bool
	focused           bool
}

// NewAskQuestionsComponent creates a new structured-question dialog for req.
func NewAskQuestionsComponent(req extension.AskQuestionsRequest) *AskQuestionsComponent {
	n := len(req.Questions)
	sel := make([]map[int]bool, n)
	for i := range sel {
		sel[i] = make(map[int]bool)
	}
	c := &AskQuestionsComponent{
		req:               req,
		selected:          sel,
		writeIns:          make([]string, n),
		writeInCursors:    make([]int, n),
		writeInScrollTops: make([]int, n),
		skipped:           make([]bool, n),
	}
	if n == 0 {
		c.done = true
	}
	return c
}

// SetFocused implements tui.Focusable.
func (c *AskQuestionsComponent) SetFocused(focused bool) { c.focused = focused }

// Invalidate implements tui.Component.
func (c *AskQuestionsComponent) Invalidate() {}

// Done reports whether the dialog has finished (submitted or cancelled).
func (c *AskQuestionsComponent) Done() bool { return c.done }

// Cancelled reports whether the user cancelled or timed out the dialog.
func (c *AskQuestionsComponent) Cancelled() bool { return c.cancelled }

// Response builds the final AskQuestionsResponse from collected answers.
func (c *AskQuestionsComponent) Response() extension.AskQuestionsResponse {
	if c.cancelled {
		return extension.AskQuestionsResponse{Cancelled: true}
	}
	answers := make([]extension.AskQuestionAnswer, len(c.req.Questions))
	for i, q := range c.req.Questions {
		ans := extension.AskQuestionAnswer{
			ID:       q.ID,
			Question: q.Question,
			Skipped:  c.skipped[i],
			WriteIn:  strings.TrimSpace(strings.ReplaceAll(c.writeIns[i], askQuestionsCaretSentinel, "")),
		}
		if !ans.Skipped {
			for idx, opt := range q.Options {
				if c.selected[i][idx] {
					ans.Selected = append(ans.Selected, opt.Label)
				}
			}
		}
		answers[i] = ans
	}
	return extension.AskQuestionsResponse{Answers: answers}
}

// StartCountdown starts an optional dialog expiration timer matching dialogCountdown.
func (c *AskQuestionsComponent) StartCountdown(timeout time.Duration, dispatch func(func()), onTick, onExpire func()) {
	if timeout <= 0 {
		return
	}
	c.Dispose()
	c.countdown = tui.NewCountdownTimer(timeout, dispatch, func(secs int) {
		c.countdownSecs = secs
		if onTick != nil {
			onTick()
		}
	}, func() {
		if !c.done {
			c.done = true
			c.cancelled = true
		}
		if onExpire != nil {
			onExpire()
		}
	})
}

// Dispose stops any active countdown timer.
func (c *AskQuestionsComponent) Dispose() {
	if c.countdown != nil {
		c.countdown.Dispose()
		c.countdown = nil
	}
}

func (c *AskQuestionsComponent) currentQuestion() (extension.AskQuestionItem, bool) {
	if c.step < 0 || c.step >= len(c.req.Questions) {
		return extension.AskQuestionItem{}, false
	}
	return c.req.Questions[c.step], true
}

// rowCount returns options + optional write-in row + skip row (+ confirm row in multi-select).
func (c *AskQuestionsComponent) rowIndices(q extension.AskQuestionItem) (writeInIdx, skipIdx, confirmIdx, total int) {
	n := len(q.Options)
	writeInIdx = -1
	confirmIdx = -1
	next := n
	if q.AllowWriteIn {
		writeInIdx = next
		next++
	}
	if q.MultiSelect {
		confirmIdx = next
		next++
	}
	skipIdx = next
	next++
	return writeInIdx, skipIdx, confirmIdx, next
}

func (c *AskQuestionsComponent) advanceStep() {
	c.editingWrite = false
	c.resetWriteInState(c.step)
	if c.step+1 >= len(c.req.Questions) {
		c.done = true
		return
	}
	c.step++
	c.cursor = 0
}

func stripBracketedPaste(data string) string {
	data = strings.ReplaceAll(data, "\x1b[200~", "")
	data = strings.ReplaceAll(data, "\x1b[201~", "")
	return data
}

func toggleOption(sel map[int]bool, idx int) {
	if sel[idx] {
		delete(sel, idx)
	} else {
		sel[idx] = true
	}
}

func (c *AskQuestionsComponent) resetWriteInState(index int) {
	if index < 0 || index >= len(c.writeInCursors) {
		return
	}
	c.writeInCursors[index] = 0
	c.writeInScrollTops[index] = 0
}

func (c *AskQuestionsComponent) clearWriteIn(index int) {
	if index < 0 || index >= len(c.writeIns) {
		return
	}
	c.writeIns[index] = ""
	c.resetWriteInState(index)
}

// askQuestionsGraphemeBounds returns byte offsets at grapheme boundaries,
// including 0 and len(s). Carets only occupy these offsets so backspace and
// delete never split a ZWJ emoji or a combining sequence.
func askQuestionsGraphemeBounds(s string) []int {
	bounds := []int{0}
	for rest := s; rest != ""; {
		cluster, next := widthx.FirstGrapheme(rest)
		if cluster == "" {
			break
		}
		bounds = append(bounds, len(s)-len(next))
		rest = next
	}
	return bounds
}

func askQuestionsClampCaret(s string, caret int) int {
	if caret <= 0 {
		return 0
	}
	if caret >= len(s) {
		return len(s)
	}
	best := 0
	for _, bound := range askQuestionsGraphemeBounds(s) {
		if bound > caret {
			break
		}
		best = bound
	}
	return best
}

func askQuestionsMoveCaret(s string, caret, delta int) int {
	caret = askQuestionsClampCaret(s, caret)
	bounds := askQuestionsGraphemeBounds(s)
	at := 0
	for i, bound := range bounds {
		if bound == caret {
			at = i
			break
		}
	}
	at = max(0, min(at+delta, len(bounds)-1))
	return bounds[at]
}

func askQuestionsDeleteBefore(s string, caret int) (string, int) {
	caret = askQuestionsClampCaret(s, caret)
	for i, bound := range askQuestionsGraphemeBounds(s) {
		if bound != caret {
			continue
		}
		if i == 0 {
			return s, caret
		}
		start := askQuestionsGraphemeBounds(s)[i-1]
		return s[:start] + s[caret:], start
	}
	return s, caret
}

func askQuestionsDeleteAt(s string, caret int) (string, int) {
	caret = askQuestionsClampCaret(s, caret)
	if caret >= len(s) {
		return s, caret
	}
	_, rest := widthx.FirstGrapheme(s[caret:])
	return s[:caret] + rest, caret
}

// sanitizeAskQuestionsInput normalizes pasted text before it becomes part of
// the dialog value. Bracketed-paste markers, terminal sequences and control
// characters must never reach the ANSI-aware wrapper.
func sanitizeAskQuestionsInput(data string) string {
	clean := stripBracketedPaste(data)
	clean = widthx.StripTerminalSequences(clean)
	clean = widthx.ReplaceControlCharacters(clean)
	return strings.ReplaceAll(clean, askQuestionsCaretSentinel, "")
}

// appendAskQuestionsWrappedRow wraps body to the remaining width after a
// visible prefix, re-adds the prefix (or an equal-width indent) to every
// visual row, and pads each row to exactly width. Unlike TruncateToWidth it
// never drops text: the caller decides where to cap the viewport.
func appendAskQuestionsWrappedRow(dst []string, prefix, body string, width int) []string {
	if width <= 0 {
		return dst
	}
	prefixWidth := widthx.VisibleWidth(prefix)
	if prefixWidth >= width {
		prefix, prefixWidth = "", 0
	}
	bodyWidth := width - prefixWidth
	wrapped := widthx.WrapTextWithAnsi(body, bodyWidth)
	if len(wrapped) == 0 {
		wrapped = []string{""}
	}
	indent := prefixWidth
	if indent > width-1 {
		indent = 0
	}
	for i, line := range wrapped {
		switch {
		case i == 0:
			line = prefix + line
		case indent > 0:
			line = strings.Repeat(" ", indent) + line
		}
		dst = append(dst, widthx.TruncateToWidth(line, width, "", true))
	}
	return dst
}

func askQuestionsCaretLine(lines []string) int {
	for i, line := range lines {
		if strings.Contains(line, askQuestionsCaretSentinel) {
			return i
		}
	}
	return -1
}

func askQuestionsReplaceCaret(lines []string) int {
	line := askQuestionsCaretLine(lines)
	if line < 0 {
		return -1
	}
	lines[line] = strings.Replace(lines[line], askQuestionsCaretSentinel, askQuestionsCaret, 1)
	return line
}

// askQuestionsScrollMarker replaces the leading gutter column with an arrow.
// The gutter belongs to the row prefix, never to the wrapped input, so this
// cannot overwrite the caret even when the caret is at a row edge.
func askQuestionsScrollMarker(line, marker string, width int) string {
	if width <= 1 {
		return line
	}
	rest := widthx.SliceByColumn(line, 1, width-1, false)
	return widthx.TruncateToWidth(marker+rest, width, "", true)
}

func (c *AskQuestionsComponent) appendWriteInLines(dst []string, prefix, body string, width, index int) []string {
	wrapped := appendAskQuestionsWrappedRow(nil, prefix, body, width)
	if len(wrapped) == 0 {
		return dst
	}
	caretLine := askQuestionsReplaceCaret(wrapped)

	top := max(0, c.writeInScrollTops[index])
	if caretLine >= 0 {
		top = max(top, caretLine-askQuestionsWriteInMaxRows+1)
		top = min(top, caretLine)
	}
	top = max(0, min(top, max(0, len(wrapped)-askQuestionsWriteInMaxRows)))
	c.writeInScrollTops[index] = top

	end := min(len(wrapped), top+askQuestionsWriteInMaxRows)
	visible := wrapped[top:end]
	// Only mark the gutter when the prefix actually has a column to spare.
	// At width 1 the prefix is stripped and the caret may be in column 0.
	if prefixWidth := widthx.VisibleWidth(prefix); len(visible) > 0 && prefixWidth > 0 && prefixWidth < width {
		marker := ""
		switch {
		case top > 0 && end < len(wrapped):
			marker = "↕"
		case top > 0:
			marker = "↑"
		case end < len(wrapped):
			marker = "↓"
		}
		if marker != "" {
			visible[0] = askQuestionsScrollMarker(visible[0], marker, width)
		}
	}
	return append(dst, visible...)
}

// HandleInput processes terminal key input using TUI keybindings.
func (c *AskQuestionsComponent) HandleInput(data string) {
	if c.done {
		return
	}
	q, ok := c.currentQuestion()
	if !ok {
		c.done = true
		return
	}
	kb := tui.GetTUIKeybindings()
	writeInIdx, skipIdx, confirmIdx, total := c.rowIndices(q)

	if c.editingWrite {
		switch {
		case kb.Matches(data, tui.KBSelectCancel):
			c.editingWrite = false
			c.resetWriteInState(c.step)
		case kb.Matches(data, tui.KBSelectConfirm):
			c.editingWrite = false
			c.writeIns[c.step] = strings.TrimSpace(c.writeIns[c.step])
			c.resetWriteInState(c.step)
			if !q.MultiSelect && c.writeIns[c.step] != "" {
				c.selected[c.step] = make(map[int]bool)
				c.skipped[c.step] = false
				c.advanceStep()
			}
		case kb.Matches(data, tui.KBEditorCursorLeft):
			c.writeInCursors[c.step] = askQuestionsMoveCaret(c.writeIns[c.step], c.writeInCursors[c.step], -1)
		case kb.Matches(data, tui.KBEditorCursorRight):
			c.writeInCursors[c.step] = askQuestionsMoveCaret(c.writeIns[c.step], c.writeInCursors[c.step], 1)
		case kb.Matches(data, tui.KBEditorCursorLineStart):
			c.writeInCursors[c.step] = 0
		case kb.Matches(data, tui.KBEditorCursorLineEnd):
			c.writeInCursors[c.step] = len(c.writeIns[c.step])
		case kb.Matches(data, tui.KBEditorDeleteCharBack):
			value, caret := askQuestionsDeleteBefore(c.writeIns[c.step], c.writeInCursors[c.step])
			c.writeIns[c.step], c.writeInCursors[c.step] = value, caret
		case kb.Matches(data, tui.KBEditorDeleteCharForward):
			value, caret := askQuestionsDeleteAt(c.writeIns[c.step], c.writeInCursors[c.step])
			c.writeIns[c.step], c.writeInCursors[c.step] = value, caret
		default:
			clean := sanitizeAskQuestionsInput(data)
			if clean == "" {
				break
			}
			value := c.writeIns[c.step]
			caret := askQuestionsClampCaret(value, c.writeInCursors[c.step])
			c.writeIns[c.step] = value[:caret] + clean + value[caret:]
			c.writeInCursors[c.step] = caret + len(clean)
		}
		return
	}

	switch {
	case kb.Matches(data, tui.KBSelectCancel):
		c.resetWriteInState(c.step)
		c.done = true
		c.cancelled = true
	case c.step > 0 && (tui.MatchesKeyID(data, "shift+tab") || tui.MatchesKeyID(data, "left")):
		c.resetWriteInState(c.step)
		c.step--
		c.cursor = 0
	case kb.Matches(data, tui.KBSelectUp):
		if c.cursor > 0 {
			c.cursor--
		} else {
			c.cursor = total - 1
		}
	case kb.Matches(data, tui.KBSelectDown):
		c.cursor = (c.cursor + 1) % total
	case (data == " " || tui.MatchesKeyID(data, "space")) && q.MultiSelect:
		if c.cursor >= 0 && c.cursor < len(q.Options) {
			toggleOption(c.selected[c.step], c.cursor)
			c.skipped[c.step] = false
		} else if c.cursor == writeInIdx {
			c.editingWrite = true
			c.writeInCursors[c.step] = len(c.writeIns[c.step])
			c.writeInScrollTops[c.step] = 0
		}
	case kb.Matches(data, tui.KBSelectConfirm):
		switch {
		case c.cursor == skipIdx:
			c.selected[c.step] = make(map[int]bool)
			c.clearWriteIn(c.step)
			c.skipped[c.step] = true
			c.advanceStep()
		case c.cursor == writeInIdx:
			c.editingWrite = true
			c.writeInCursors[c.step] = len(c.writeIns[c.step])
			c.writeInScrollTops[c.step] = 0
		case c.cursor == confirmIdx:
			c.skipped[c.step] = false
			c.advanceStep()
		case c.cursor >= 0 && c.cursor < len(q.Options):
			if q.MultiSelect {
				// Toggle if nothing selected yet, otherwise confirm current selections.
				if len(c.selected[c.step]) == 0 && strings.TrimSpace(c.writeIns[c.step]) == "" {
					c.selected[c.step][c.cursor] = true
				}
				c.skipped[c.step] = false
				c.advanceStep()
			} else {
				c.selected[c.step] = map[int]bool{c.cursor: true}
				c.clearWriteIn(c.step)
				c.skipped[c.step] = false
				c.advanceStep()
			}
		}
	default:
		// Digit shortcuts 1-9 jump directly to option 1..9.
		if len(data) == 1 && data[0] >= '1' && data[0] <= '9' {
			idx := int(data[0] - '1')
			if idx < len(q.Options) {
				c.cursor = idx
				if q.MultiSelect {
					toggleOption(c.selected[c.step], idx)
					c.skipped[c.step] = false
				} else {
					c.selected[c.step] = map[int]bool{idx: true}
					c.clearWriteIn(c.step)
					c.skipped[c.step] = false
					c.advanceStep()
				}
			}
		}
	}
}

// Render draws the dialog bounded to width. Fixed rows wrap fully; the
// write-in row is capped and scrolled around the caret.
func (c *AskQuestionsComponent) Render(width int) []string {
	if width <= 0 {
		width = 80
	}
	t := tui.ActiveTheme()
	rule := t.Fg("border", strings.Repeat("─", width))
	q, ok := c.currentQuestion()
	if !ok {
		return []string{rule, rule}
	}

	header := c.req.Title
	if header == "" {
		header = "Question"
	}
	if len(c.req.Questions) > 1 {
		header = fmt.Sprintf("%s (%d/%d)", header, c.step+1, len(c.req.Questions))
	}
	if c.countdownSecs > 0 {
		header = fmt.Sprintf("%s (%ds)", header, c.countdownSecs)
	}

	lines := []string{rule}
	lines = appendAskQuestionsWrappedRow(lines, " ", t.Fg("accent", t.Bold(header)), width)
	lines = appendAskQuestionsWrappedRow(lines, " ", t.Bold(q.Question), width)
	if q.MultiSelect {
		lines = appendAskQuestionsWrappedRow(lines, " ", t.Fg("muted", "Select one or more options (Space to toggle, Enter to confirm)"), width)
	}

	writeInIdx, skipIdx, confirmIdx, _ := c.rowIndices(q)
	for i, opt := range q.Options {
		pointer := " "
		if i == c.cursor && !c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		prefix := fmt.Sprintf(" %s ", pointer)
		indexPrefix := fmt.Sprintf("%d. ", i+1)
		if q.MultiSelect {
			if c.selected[c.step][i] {
				indexPrefix = "[x] "
			} else {
				indexPrefix = "[ ] "
			}
		}
		prefix += t.Fg("muted", indexPrefix)

		var body strings.Builder
		body.WriteString(opt.Label)
		if opt.Recommended {
			body.WriteString(" " + t.Fg("success", "(Recommended)"))
		}
		if opt.Description != "" {
			body.WriteString(" " + t.Fg("muted", "— "+opt.Description))
		}
		lines = appendAskQuestionsWrappedRow(lines, prefix, body.String(), width)
	}

	if writeInIdx >= 0 {
		pointer := " "
		if c.cursor == writeInIdx || c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		prefix := fmt.Sprintf(" %s ", pointer)
		val := c.writeIns[c.step]
		var body string
		switch {
		case c.editingWrite:
			prefix += t.Fg("accent", "Other: ")
			caret := askQuestionsClampCaret(val, c.writeInCursors[c.step])
			body = t.Fg("accent", val[:caret]) + askQuestionsCaretSentinel + t.Fg("accent", val[caret:])
		case val != "":
			prefix += "Other: "
			body = t.Fg("accent", val)
		default:
			body = t.Fg("muted", "Other (type custom answer)")
		}
		if c.editingWrite || val != "" {
			lines = c.appendWriteInLines(lines, prefix, body, width, c.step)
		} else {
			lines = appendAskQuestionsWrappedRow(lines, prefix, body, width)
		}
	}

	if confirmIdx >= 0 {
		pointer := " "
		if c.cursor == confirmIdx && !c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		lines = appendAskQuestionsWrappedRow(lines, fmt.Sprintf(" %s ", pointer), t.Fg("accent", "Submit selection"), width)
	}

	pointer := " "
	if c.cursor == skipIdx && !c.editingWrite {
		pointer = t.Fg("accent", "›")
	}
	lines = appendAskQuestionsWrappedRow(lines, fmt.Sprintf(" %s ", pointer), t.Fg("muted", "Skip"), width)

	var hint string
	if c.editingWrite {
		sep := t.Fg("muted", " · ")
		hint = tui.KeyHint(tui.ActionKeyText(tui.KBSelectConfirm), "apply") + sep +
			tui.KeyHint(tui.ActionKeyText(tui.KBSelectCancel), "back") + sep +
			tui.KeyHint(tui.ActionKeyText(tui.KBEditorCursorLeft), "move") + sep +
			tui.KeyHint(tui.ActionKeyText(tui.KBEditorCursorRight), "move") + sep +
			tui.KeyHint(tui.ActionKeyText(tui.KBEditorDeleteCharBack), "delete")
	} else {
		parts := []string{tui.RawKeyHint("↑↓", "move")}
		if c.step > 0 {
			parts = append(parts, tui.RawKeyHint("←/shift+tab", "prev"))
		}
		if q.MultiSelect {
			parts = append(parts, tui.RawKeyHint("space", "toggle"))
		}
		parts = append(parts,
			tui.KeyHint(tui.ActionKeyText(tui.KBSelectConfirm), "select"),
			tui.KeyHint(tui.ActionKeyText(tui.KBSelectCancel), "cancel"),
		)
		hint = strings.Join(parts, t.Fg("muted", " · "))
	}
	lines = appendAskQuestionsWrappedRow(lines, " ", hint, width)
	return append(lines, rule)
}

// RenderLineCount lets the dialog host recompute its chat cap when wrapping
// changes the number of rows occupied by this dialog.
func (c *AskQuestionsComponent) RenderLineCount(width int) int {
	return len(c.Render(width))
}

var _ extension.AskQuestionsUIContext = (*ExtUIContext)(nil)

// AskQuestions presents a structured multi-choice/multi-select/write-in dialog in the TUI editor slot.
func (u *ExtUIContext) AskQuestions(ctx context.Context, req extension.AskQuestionsRequest) (extension.AskQuestionsResponse, error) {
	if len(req.Questions) == 0 {
		return extension.AskQuestionsResponse{}, nil
	}
	comp := NewAskQuestionsComponent(req)
	opts := extension.ExtensionUIDialogOptions{Timeout: req.TimeoutMs}
	title := req.Title
	if title == "" {
		title = req.Questions[0].Question
	}
	_, err := u.runDialog(
		ctx,
		comp,
		comp.HandleInput,
		func() (string, bool, bool) {
			return "", comp.Done(), comp.Cancelled()
		},
		dialogCountdown{timeout: dialogTimeout(opts), start: comp.StartCountdown, dispose: comp.Dispose},
		BlockedStatus{Kind: tui.ProgramStatusKindQuestion, Message: title},
	)
	if err != nil {
		return extension.AskQuestionsResponse{Cancelled: true}, err
	}
	return comp.Response(), nil
}
