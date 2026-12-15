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

// AskQuestionsComponent renders one or more structured questions in the TUI editor slot,
// supporting single-select, multi-select, recommended badges, inline write-in ("Other"), and Skip.
type AskQuestionsComponent struct {
	req           extension.AskQuestionsRequest
	step          int
	cursor        int
	selected      []map[int]bool
	writeIns      []string
	skipped       []bool
	editingWrite  bool
	countdownSecs int
	countdown     *tui.CountdownTimer
	done          bool
	cancelled     bool
	focused       bool
}

// NewAskQuestionsComponent creates a new structured-question dialog for req.
func NewAskQuestionsComponent(req extension.AskQuestionsRequest) *AskQuestionsComponent {
	n := len(req.Questions)
	sel := make([]map[int]bool, n)
	for i := range sel {
		sel[i] = make(map[int]bool)
	}
	c := &AskQuestionsComponent{
		req:      req,
		selected: sel,
		writeIns: make([]string, n),
		skipped:  make([]bool, n),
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
			WriteIn:  strings.TrimSpace(c.writeIns[i]),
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
		case kb.Matches(data, tui.KBSelectConfirm):
			c.editingWrite = false
			if !q.MultiSelect && strings.TrimSpace(c.writeIns[c.step]) != "" {
				c.selected[c.step] = make(map[int]bool)
				c.skipped[c.step] = false
				c.advanceStep()
			}
		case kb.Matches(data, tui.KBEditorDeleteCharBack) || tui.MatchesKeyID(data, "backspace"):
			r := []rune(c.writeIns[c.step])
			if len(r) > 0 {
				c.writeIns[c.step] = string(r[:len(r)-1])
			}
		default:
			cleaned := stripBracketedPaste(data)
			cleaned = strings.ReplaceAll(cleaned, "\r\n", " ")
			cleaned = strings.ReplaceAll(cleaned, "\n", " ")
			cleaned = strings.ReplaceAll(cleaned, "\r", " ")
			if len(cleaned) > 0 && cleaned[0] >= 0x20 && cleaned[0] != 0x7f {
				c.writeIns[c.step] += cleaned
			}
		}
		return
	}

	switch {
	case kb.Matches(data, tui.KBSelectCancel):
		c.done = true
		c.cancelled = true
	case c.step > 0 && (tui.MatchesKeyID(data, "shift+tab") || tui.MatchesKeyID(data, "left")):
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
		}
	case kb.Matches(data, tui.KBSelectConfirm):
		switch {
		case c.cursor == skipIdx:
			c.selected[c.step] = make(map[int]bool)
			c.writeIns[c.step] = ""
			c.skipped[c.step] = true
			c.advanceStep()
		case c.cursor == writeInIdx:
			c.editingWrite = true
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
				c.writeIns[c.step] = ""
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
					c.writeIns[c.step] = ""
					c.skipped[c.step] = false
					c.advanceStep()
				}
			}
		}
	}
}

// Render draws the dialog bounded to width.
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

	lines := []string{
		rule,
		widthx.TruncateToWidth(" "+t.Fg("accent", t.Bold(header)), width, "...", true),
		widthx.TruncateToWidth(" "+t.Bold(q.Question), width, "...", true),
	}
	if q.MultiSelect {
		lines = append(lines, widthx.TruncateToWidth(" "+t.Fg("muted", "Select one or more options (Space to toggle, Enter to confirm)"), width, "...", true))
	}

	writeInIdx, skipIdx, confirmIdx, _ := c.rowIndices(q)
	for i, opt := range q.Options {
		pointer := " "
		if i == c.cursor && !c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		prefix := fmt.Sprintf("%d. ", i+1)
		if q.MultiSelect {
			if c.selected[c.step][i] {
				prefix = "[x] "
			} else {
				prefix = "[ ] "
			}
		}
		label := opt.Label
		if opt.Recommended {
			label += " " + t.Fg("success", "(Recommended)")
		}
		if opt.Description != "" {
			label += " " + t.Fg("muted", "— "+opt.Description)
		}
		row := fmt.Sprintf(" %s %s%s", pointer, t.Fg("muted", prefix), label)
		lines = append(lines, widthx.TruncateToWidth(row, width, "...", true))
	}

	if writeInIdx >= 0 {
		pointer := " "
		if c.cursor == writeInIdx || c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		val := c.writeIns[c.step]
		var body string
		switch {
		case c.editingWrite:
			body = t.Fg("accent", "Other: ") + val + "█"
		case val != "":
			body = "Other: " + t.Fg("accent", val)
		default:
			body = t.Fg("muted", "Other (type custom answer)")
		}
		lines = append(lines, widthx.TruncateToWidth(fmt.Sprintf(" %s %s", pointer, body), width, "...", true))
	}

	if confirmIdx >= 0 {
		pointer := " "
		if c.cursor == confirmIdx && !c.editingWrite {
			pointer = t.Fg("accent", "›")
		}
		lines = append(lines, widthx.TruncateToWidth(fmt.Sprintf(" %s %s", pointer, t.Fg("accent", "Submit selection")), width, "...", true))
	}

	pointer := " "
	if c.cursor == skipIdx && !c.editingWrite {
		pointer = t.Fg("accent", "›")
	}
	lines = append(lines, widthx.TruncateToWidth(fmt.Sprintf(" %s %s", pointer, t.Fg("muted", "Skip")), width, "...", true))

	var hint string
	if c.editingWrite {
		hint = tui.KeyHint(tui.ActionKeyText(tui.KBSelectConfirm), "apply") + t.Fg("muted", " · ") + tui.KeyHint(tui.ActionKeyText(tui.KBSelectCancel), "back")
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
	lines = append(lines, widthx.TruncateToWidth(" "+hint, width, "...", true), rule)
	return lines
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
