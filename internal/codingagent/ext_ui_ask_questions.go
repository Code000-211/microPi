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

	// Stale marker from older answers; the live caret is a zero-width
	// widthx.CursorMarker plus fake-cursor markers, never a rendered cell.
	askQuestionsCaretSentinel = "\uE000"
)

// AskQuestionsComponentOptions supplies the app actions the dialog runs while
// it owns terminal input. They stay local to AskQuestions so other dialogs keep
// their own key handling.
type AskQuestionsComponentOptions struct {
	OnToggleToolsExpanded func()
	OnToggleThinking      func()
}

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
	// Width of the last Render; HandleInput uses 80 before the first render.
	writeInWidth  int
	skipped       []bool
	editingWrite  bool
	countdownSecs int
	countdown     *tui.CountdownTimer
	done          bool
	cancelled     bool
	focused       bool

	onToggleToolsExpanded func()
	onToggleThinking      func()
}

// NewAskQuestionsComponent creates a new structured-question dialog for req.
// Options are variadic so callers that do not install app actions stay unchanged.
func NewAskQuestionsComponent(req extension.AskQuestionsRequest, opts ...AskQuestionsComponentOptions) *AskQuestionsComponent {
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
	if len(opts) > 0 {
		c.onToggleToolsExpanded = opts[0].OnToggleToolsExpanded
		c.onToggleThinking = opts[0].OnToggleThinking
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

// askQuestionsBodyRows wraps body to the remaining width after a visible
// prefix and decorates every visual row with the prefix (or an equal-width
// indent) padded to exactly width. It returns the undecorated rows as well so
// caret navigation and Render can share one wrap decision.
func askQuestionsBodyRows(prefix, body string, width int) (bodyRows, rows []string, prefixWidth int) {
	if width <= 0 {
		return nil, nil, 0
	}
	prefixWidth = widthx.VisibleWidth(prefix)
	if prefixWidth >= width {
		prefix, prefixWidth = "", 0
	}
	bodyRows = widthx.WrapTextWithAnsi(body, width-prefixWidth)
	if len(bodyRows) == 0 {
		bodyRows = []string{""}
	}
	indent := prefixWidth
	if indent > width-1 {
		indent = 0
	}
	rows = make([]string, 0, len(bodyRows))
	for i, line := range bodyRows {
		switch {
		case i == 0:
			line = prefix + line
		case indent > 0:
			line = strings.Repeat(" ", indent) + line
		}
		rows = append(rows, widthx.TruncateToWidth(line, width, "", true))
	}
	return bodyRows, rows, prefixWidth
}

// appendAskQuestionsWrappedRow wraps body to the remaining width after a
// visible prefix, re-adds the prefix (or an equal-width indent) to every
// visual row, and pads each row to exactly width. Unlike TruncateToWidth it
// never drops text: the caller decides where to cap the viewport.
func appendAskQuestionsWrappedRow(dst []string, prefix, body string, width int) []string {
	_, rows, _ := askQuestionsBodyRows(prefix, body, width)
	return append(dst, rows...)
}

// askQuestionsWriteInPrefix is shared by Render and vertical caret movement so
// the prefix width used for navigation cannot drift from the rendered prefix.
func askQuestionsWriteInPrefix(t *tui.Theme) string {
	return fmt.Sprintf(" %s ", t.Fg("accent", "›")) + t.Fg("accent", "Other: ")
}

// askQuestionsWriteInLayout carries the zero-width caret marker through the
// same wrap as Render. Row starts are byte offsets inside the answer itself,
// which lets Up/Down convert a visual row back into a byte offset without a
// caret cell shifting the text.
type askQuestionsWriteInLayout struct {
	rows        []string
	plainRows   []string
	starts      []int
	prefixWidth int
	caretRow    int
	caretCol    int // body-relative visible column; prefix and gutter excluded
	caretAtEnd  bool
}

func askQuestionsWriteInLayoutFor(t *tui.Theme, value string, caret int, prefix string, width int) askQuestionsWriteInLayout {
	caret = askQuestionsClampCaret(value, caret)
	before := value[:caret]
	first, rest := widthx.FirstGrapheme(value[caret:])
	// µPi: match the prompt editor. The marker positions the hardware cursor
	// without taking a cell; reverse video goes on the grapheme under it. At
	// end of text the padding space is highlighted by appendWriteInLines.
	body := t.Fg("accent", before) + widthx.CursorMarker
	if first != "" {
		body += widthx.RenderFakeCursor(t.Fg("accent", first)) + t.Fg("accent", rest)
	}
	bodyRows, rows, prefixWidth := askQuestionsBodyRows(prefix, body, width)

	layout := askQuestionsWriteInLayout{
		rows:        rows,
		prefixWidth: prefixWidth,
		caretRow:    len(rows) - 1,
		caretAtEnd:  caret >= len(value),
	}
	if layout.caretRow < 0 {
		layout.caretRow = 0
	}
	layout.plainRows = make([]string, len(bodyRows))
	layout.starts = make([]int, len(bodyRows))
	for i, row := range bodyRows {
		layout.plainRows[i] = widthx.StripAnsi(row)
	}
	if len(layout.plainRows) > 0 {
		layout.caretCol = widthx.VisibleWidth(layout.plainRows[layout.caretRow])
	}

	// Wrapping trims trailing spaces at row breaks, so locate each row from
	// where the previous one ended instead of assuming continuous byte ranges.
	searchFrom := 0
	for i, row := range layout.plainRows {
		idx := strings.Index(value[searchFrom:], row)
		if idx < 0 {
			if i > 0 {
				layout.starts[i] = layout.starts[i-1]
			}
			continue
		}
		layout.starts[i] = searchFrom + idx
		searchFrom = layout.starts[i] + len(row)
	}
	// APC markers survive wrapping, so find the caret in the styled rows.
	for i, row := range bodyRows {
		idx := strings.Index(row, widthx.CursorMarker)
		if idx < 0 {
			continue
		}
		layout.caretRow = i
		layout.caretCol = widthx.VisibleWidth(widthx.StripAnsi(row[:idx]))
		break
	}
	return layout
}

// moveWriteInCaretVertically keeps the body-relative display column across
// wrapped rows. At the first and last row it snaps to the answer boundaries.
func (c *AskQuestionsComponent) moveWriteInCaretVertically(delta int) {
	if c.step < 0 || c.step >= len(c.writeIns) {
		return
	}
	value := c.writeIns[c.step]
	caret := askQuestionsClampCaret(value, c.writeInCursors[c.step])
	width := c.writeInWidth
	if width <= 0 {
		width = 80
	}
	t := tui.ActiveTheme()
	layout := askQuestionsWriteInLayoutFor(t, value, caret, askQuestionsWriteInPrefix(t), width)
	if len(layout.rows) == 0 || layout.caretRow < 0 {
		return
	}

	targetRow := layout.caretRow + delta
	if targetRow < 0 {
		c.writeInCursors[c.step] = 0
		return
	}
	if targetRow >= len(layout.rows) {
		c.writeInCursors[c.step] = len(value)
		return
	}

	row := layout.plainRows[targetRow]
	offset := layout.starts[targetRow]
	if layout.caretCol >= widthx.VisibleWidth(row) {
		offset += len(row)
	} else {
		// strict keeps wide graphemes on the boundary at or before the cell.
		offset += len(widthx.SliceByColumn(row, 0, layout.caretCol, true))
	}
	c.writeInCursors[c.step] = min(offset, len(value))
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

// askQuestionsHighlightTrailingSpace puts editor-style reverse video on the
// first padding cell after an end-of-text caret, preserving the row width.
func askQuestionsHighlightTrailingSpace(line string) string {
	markerEnd := strings.Index(line, widthx.CursorMarker)
	if markerEnd < 0 {
		return line
	}
	markerEnd += len(widthx.CursorMarker)
	space := strings.IndexByte(line[markerEnd:], ' ')
	if space < 0 {
		return line // full row: the zero-width hardware marker still shows
	}
	at := markerEnd + space
	return line[:markerEnd] + widthx.FakeCursorStart + " " + widthx.FakeCursorEnd + line[at+1:]
}

func (c *AskQuestionsComponent) appendWriteInLines(dst []string, rows []string, caretLine, prefixWidth, width, index int, caretAtEnd bool) []string {
	if len(rows) == 0 {
		return dst
	}
	visibleRows := append([]string(nil), rows...)
	if caretAtEnd && caretLine >= 0 && caretLine < len(visibleRows) {
		visibleRows[caretLine] = askQuestionsHighlightTrailingSpace(visibleRows[caretLine])
	}

	top := max(0, c.writeInScrollTops[index])
	if caretLine >= 0 {
		top = max(top, caretLine-askQuestionsWriteInMaxRows+1)
		top = min(top, caretLine)
	}
	top = max(0, min(top, max(0, len(visibleRows)-askQuestionsWriteInMaxRows)))
	c.writeInScrollTops[index] = top

	end := min(len(visibleRows), top+askQuestionsWriteInMaxRows)
	visible := visibleRows[top:end]
	// Only mark the gutter when the prefix actually has a column to spare.
	// At width 1 the prefix is stripped and the caret may be in column 0.
	if len(visible) > 0 && prefixWidth > 0 && prefixWidth < width {
		marker := ""
		switch {
		case top > 0 && end < len(visibleRows):
			marker = "↕"
		case top > 0:
			marker = "↑"
		case end < len(visibleRows):
			marker = "↓"
		}
		if marker != "" {
			visible[0] = askQuestionsScrollMarker(visible[0], marker, width)
		}
	}
	return append(dst, visible...)
}

// askQuestionsMatchesNonPrintableBinding reports whether data is bound to
// action by a key that cannot be typed as text. Write-in mode keeps printable
// bindings as answer text, but control and named keys still run app actions.
func askQuestionsMatchesNonPrintableBinding(kb *tui.TUIKeybindingsManager, data, action string) bool {
	for _, key := range kb.GetKeys(action) {
		if isGenericPrintableKeyID(key) {
			continue
		}
		if tui.MatchesKeyID(data, key) {
			return true
		}
	}
	return false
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

	// µPi: the dialog owns input while open, so app actions are matched here
	// rather than in the global router. In write-in mode only non-printable
	// bindings toggle: the sanitizer turns bare control bytes into spaces, and
	// printable remaps belong to the answer. Outside write-in, app actions are
	// consumed before selection and digit handling, as selectors do.
	if c.editingWrite {
		switch {
		case askQuestionsMatchesNonPrintableBinding(kb, data, "app.tools.expand"):
			if c.onToggleToolsExpanded != nil {
				c.onToggleToolsExpanded()
			}
			return
		case askQuestionsMatchesNonPrintableBinding(kb, data, "app.thinking.toggle"):
			if c.onToggleThinking != nil {
				c.onToggleThinking()
			}
			return
		}
	} else {
		switch {
		case kb.Matches(data, "app.tools.expand"):
			if c.onToggleToolsExpanded != nil {
				c.onToggleToolsExpanded()
			}
			return
		case kb.Matches(data, "app.thinking.toggle"):
			if c.onToggleThinking != nil {
				c.onToggleThinking()
			}
			return
		}
	}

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
		case kb.Matches(data, tui.KBEditorCursorUp):
			c.moveWriteInCaretVertically(-1)
		case kb.Matches(data, tui.KBEditorCursorDown):
			c.moveWriteInCaretVertically(1)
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
	c.writeInWidth = width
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
		if c.editingWrite {
			editPrefix := askQuestionsWriteInPrefix(t)
			caret := askQuestionsClampCaret(val, c.writeInCursors[c.step])
			layout := askQuestionsWriteInLayoutFor(t, val, caret, editPrefix, width)
			lines = c.appendWriteInLines(lines, layout.rows, layout.caretRow, layout.prefixWidth, width, c.step, layout.caretAtEnd)
		} else {
			var body string
			if val != "" {
				prefix += "Other: "
				body = t.Fg("accent", val)
			} else {
				body = t.Fg("muted", "Other (type custom answer)")
			}
			if val != "" {
				wrapped := appendAskQuestionsWrappedRow(nil, prefix, body, width)
				lines = c.appendWriteInLines(lines, wrapped, -1, widthx.VisibleWidth(prefix), width, c.step, false)
			} else {
				lines = appendAskQuestionsWrappedRow(lines, prefix, body, width)
			}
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
			tui.KeyHint(tui.ActionKeyText(tui.KBAltScreenPageUp)+"/"+tui.ActionKeyText(tui.KBAltScreenPageDown), "scroll"),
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
	comp := NewAskQuestionsComponent(req, AskQuestionsComponentOptions{
		OnToggleToolsExpanded: u.m.toggleAllTools,
		OnToggleThinking:      u.m.toggleThinkingVisibility,
	})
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
