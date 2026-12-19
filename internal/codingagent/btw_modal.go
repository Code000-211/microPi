// µPi: /btw modal UI component for side-channel questions without interrupting the main session.

package codingagent

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// BtwModalOptions configures a BtwModalComponent.
type BtwModalOptions struct {
	ModelName     string
	Rows          func() int
	OnSubmit      func(question string)
	OnClose       func()
	RequestRender func()
}

type btwEntryKind int

const (
	btwEntryUser btwEntryKind = iota
	btwEntryAssistant
	btwEntryTool
	btwEntryError
)

type btwEntry struct {
	kind        btwEntryKind
	text        string
	toolCallID  string
	toolName    string
	argsSummary string
	running     bool
	isError     bool
}

// BtwModalComponent renders the interactive /btw side-question modal and handles
// keyboard input, scrolling, and concurrent streaming updates.
type BtwModalComponent struct {
	opts      BtwModalOptions
	closeOnce sync.Once

	mu            sync.Mutex
	focused       bool
	input         string
	entries       []btwEntry
	turns         int
	streaming     bool
	scrollOffset  int
	dirty         bool
	stateVersion  uint64
	scrollVersion uint64
}

var (
	_ tui.Component    = (*BtwModalComponent)(nil)
	_ tui.InputHandler = (*BtwModalComponent)(nil)
	_ tui.Focusable    = (*BtwModalComponent)(nil)
)

// NewBtwModalComponent creates a BtwModalComponent with the provided options.
func NewBtwModalComponent(opts BtwModalOptions) *BtwModalComponent {
	return &BtwModalComponent{
		opts:  opts,
		dirty: true,
	}
}

func (m *BtwModalComponent) rows() int {
	if m.opts.Rows == nil {
		return 24
	}
	if r := m.opts.Rows(); r > 0 {
		return r
	}
	return 24
}

// btwModalChromeLayout computes the inner row budget for Render and HandleInput.
func btwModalChromeLayout(maxRows int) (totalRows, viewportHeight int, showHeader, showRules, showFooter bool) {
	if maxRows <= 0 {
		maxRows = 24
	}
	switch {
	case maxRows >= 6:
		return maxRows, maxRows - 5, true, true, true
	case maxRows == 4 || maxRows == 5:
		return maxRows, maxRows - 3, true, false, true
	case maxRows == 3:
		return 3, 0, true, false, true
	case maxRows == 2:
		return 2, 0, false, false, true
	default:
		return 1, 0, false, false, false
	}
}

// SetFocused implements tui.Focusable.
func (m *BtwModalComponent) SetFocused(focused bool) {
	m.mu.Lock()
	if m.focused != focused {
		m.focused = focused
		m.dirty = true
		m.stateVersion++
	}
	m.mu.Unlock()
}

// Invalidate implements tui.Component.
func (m *BtwModalComponent) Invalidate() {
	m.mu.Lock()
	m.dirty = true
	m.stateVersion++
	m.mu.Unlock()
}

// IsDirty reports whether the component needs a redraw.
func (m *BtwModalComponent) IsDirty() bool {
	m.mu.Lock()
	d := m.dirty
	m.mu.Unlock()
	return d
}

// Submit trims question, appends a user turn, marks streaming active, resets scroll
// to the bottom, requests a render, and invokes OnSubmit outside the lock.
func (m *BtwModalComponent) Submit(question string) {
	q := strings.TrimSpace(question)
	if q == "" {
		return
	}
	m.mu.Lock()
	if m.streaming {
		m.mu.Unlock()
		return
	}
	m.entries = append(m.entries, btwEntry{kind: btwEntryUser, text: q})
	m.turns++
	m.streaming = true
	m.scrollOffset = 0
	m.scrollVersion++
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	onSubmit := m.opts.OnSubmit
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
	if onSubmit != nil {
		onSubmit(q)
	}
}

// AppendUser appends a user turn, marks streaming active, resets scroll to the
// bottom, and requests a render.
func (m *BtwModalComponent) AppendUser(question string) {
	q := strings.TrimSpace(question)
	if q == "" {
		return
	}
	m.mu.Lock()
	m.entries = append(m.entries, btwEntry{kind: btwEntryUser, text: q})
	m.turns++
	m.streaming = true
	m.scrollOffset = 0
	m.scrollVersion++
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// AppendDelta appends streamed assistant text and requests a render.
func (m *BtwModalComponent) AppendDelta(delta string) {
	if delta == "" {
		return
	}
	m.mu.Lock()
	if n := len(m.entries); n > 0 && m.entries[n-1].kind == btwEntryAssistant {
		m.entries[n-1].text += delta
	} else {
		m.entries = append(m.entries, btwEntry{kind: btwEntryAssistant, text: delta})
	}
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// OnToolStart records a running tool badge in the transcript and requests a render.
func (m *BtwModalComponent) OnToolStart(toolCallID, toolName, argsSummary string) {
	m.mu.Lock()
	m.entries = append(m.entries, btwEntry{
		kind:        btwEntryTool,
		toolCallID:  toolCallID,
		toolName:    toolName,
		argsSummary: argsSummary,
		running:     true,
	})
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// OnToolEnd updates the matching tool badge with its completion status and requests a render.
func (m *BtwModalComponent) OnToolEnd(toolCallID, toolName string, isError bool) {
	m.mu.Lock()
	found := false
	for i := len(m.entries) - 1; i >= 0; i-- {
		e := &m.entries[i]
		if e.kind != btwEntryTool {
			continue
		}
		if (toolCallID != "" && e.toolCallID == toolCallID) || (toolCallID == "" && e.toolName == toolName && e.running) {
			e.running = false
			e.isError = isError
			found = true
			break
		}
	}
	if !found {
		m.entries = append(m.entries, btwEntry{
			kind:       btwEntryTool,
			toolCallID: toolCallID,
			toolName:   toolName,
			running:    false,
			isError:    isError,
		})
	}
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// OnDone marks streaming complete and requests a render.
func (m *BtwModalComponent) OnDone() {
	m.mu.Lock()
	m.streaming = false
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// OnError marks streaming complete, records an error notice, and requests a render.
func (m *BtwModalComponent) OnError(err error) {
	msg := "unknown error"
	if err != nil {
		msg = err.Error()
	}
	m.mu.Lock()
	m.streaming = false
	m.entries = append(m.entries, btwEntry{kind: btwEntryError, text: msg})
	m.dirty = true
	m.stateVersion++
	requestRender := m.opts.RequestRender
	m.mu.Unlock()

	if requestRender != nil {
		requestRender()
	}
}

// HandleInput implements tui.InputHandler.
func (m *BtwModalComponent) HandleInput(data string) {
	// Evaluate Rows() outside the mutex to preserve lock discipline.
	maxRows := m.rows()
	_, viewportHeight, _, _, _ := btwModalChromeLayout(maxRows)
	page := max(1, viewportHeight)
	kb := tui.GetTUIKeybindings()

	if kb.Matches(data, tui.KBSelectCancel) {
		m.mu.Lock()
		onClose := m.opts.OnClose
		m.mu.Unlock()
		m.closeOnce.Do(func() {
			if onClose != nil {
				onClose()
			}
		})
		return
	}

	m.mu.Lock()
	var (
		requestRender func()
		onSubmit      func(string)
		submitQ       string
		changed       bool
	)

	switch {
	case kb.Matches(data, tui.KBSelectConfirm) || data == "\n":
		// µPi: ignore Enter while streaming so queued draft text is preserved until the turn completes.
		if m.streaming {
			break
		}
		q := strings.TrimSpace(m.input)
		if q != "" {
			m.input = ""
			m.entries = append(m.entries, btwEntry{kind: btwEntryUser, text: q})
			m.turns++
			m.streaming = true
			m.scrollOffset = 0
			m.scrollVersion++
			m.dirty = true
			m.stateVersion++
			submitQ = q
			onSubmit = m.opts.OnSubmit
			requestRender = m.opts.RequestRender
			changed = true
		}
	case kb.Matches(data, tui.KBSelectUp):
		m.scrollOffset++
		m.scrollVersion++
		m.dirty = true
		m.stateVersion++
		requestRender = m.opts.RequestRender
		changed = true
	case kb.Matches(data, tui.KBSelectDown):
		if m.scrollOffset > 0 {
			m.scrollOffset--
			m.scrollVersion++
			m.dirty = true
			m.stateVersion++
			requestRender = m.opts.RequestRender
			changed = true
		}
	case kb.Matches(data, tui.KBSelectPageUp):
		m.scrollOffset += page
		m.scrollVersion++
		m.dirty = true
		m.stateVersion++
		requestRender = m.opts.RequestRender
		changed = true
	case kb.Matches(data, tui.KBSelectPageDown):
		if m.scrollOffset > 0 {
			m.scrollOffset = max(0, m.scrollOffset-page)
			m.scrollVersion++
			m.dirty = true
			m.stateVersion++
			requestRender = m.opts.RequestRender
			changed = true
		}
	case kb.Matches(data, tui.KBEditorDeleteToLineStart):
		if m.input != "" {
			m.input = ""
			m.dirty = true
			m.stateVersion++
			requestRender = m.opts.RequestRender
			changed = true
		}
	case kb.Matches(data, tui.KBEditorDeleteCharBack):
		if len(m.input) > 0 {
			_, size := utf8.DecodeLastRuneInString(m.input)
			m.input = m.input[:len(m.input)-size]
			m.dirty = true
			m.stateVersion++
			requestRender = m.opts.RequestRender
			changed = true
		}
	default:
		if cleaned, ok := cleanBtwInput(data); ok {
			m.input += cleaned
			m.dirty = true
			m.stateVersion++
			requestRender = m.opts.RequestRender
			changed = true
		}
	}
	m.mu.Unlock()

	if changed && requestRender != nil {
		requestRender()
	}
	if submitQ != "" && onSubmit != nil {
		onSubmit(submitQ)
	}
}

// cleanBtwInput rejects raw non-paste escape/control sequences while sanitizing
// bracketed paste payloads (including those starting with ESC).
func cleanBtwInput(data string) (string, bool) {
	isPaste := strings.Contains(data, "\x1b[200~")
	if !isPaste && strings.HasPrefix(data, "\x1b") {
		return "", false
	}
	cleaned := stripBracketedPaste(data)
	cleaned = widthx.StripTerminalSequences(cleaned)
	if isPaste {
		cleaned = widthx.ReplaceControlCharacters(cleaned)
	} else {
		for _, r := range cleaned {
			if r < 0x20 || r == 0x7f {
				return "", false
			}
		}
	}
	if cleaned == "" {
		return "", false
	}
	return cleaned, true
}

// Render implements tui.Component.
func (m *BtwModalComponent) Render(width int) []string {
	if width <= 0 {
		return []string{}
	}
	// Evaluate Rows() outside the mutex to preserve lock discipline.
	maxRows := m.rows()

	m.mu.Lock()
	modelName := m.opts.ModelName
	streaming := m.streaming
	turns := m.turns
	input := m.input
	scrollOffset := m.scrollOffset
	entries := slices.Clone(m.entries)
	snapStateVer := m.stateVersion
	snapScrollVer := m.scrollVersion
	m.mu.Unlock()

	t := tui.ActiveTheme()
	// µPi: adapt inner chrome to small terminals so input and footer remain visible without clipping.
	totalRows, viewportHeight, showHeader, showRules, showFooter := btwModalChromeLayout(maxRows)

	var headerLine string
	if showHeader {
		if modelName == "" {
			modelName = "default"
		}
		stateBadge := t.Fg("muted", "○ ready")
		if streaming {
			stateBadge = t.Fg("accent", "● streaming")
		}
		turnWord := "turns"
		if turns == 1 {
			turnWord = "turn"
		}
		headerText := fmt.Sprintf("%s  %s  %s", t.Bold(modelName), stateBadge, t.Fg("muted", fmt.Sprintf("%d %s", turns, turnWord)))
		headerLine = btwTruncate(headerText, width)
	}

	var rule string
	if showRules {
		rule = t.Fg("border", strings.Repeat("─", width))
	}

	var (
		visible       []string
		clampedScroll int
	)
	if viewportHeight > 0 {
		transcriptLines := formatBtwTranscript(t, entries, streaming, width)
		totalLines := len(transcriptLines)
		maxScroll := max(0, totalLines-viewportHeight)
		clampedScroll = min(max(0, scrollOffset), maxScroll)

		end := totalLines - clampedScroll
		start := max(0, end-viewportHeight)
		visible = make([]string, 0, viewportHeight)
		for i := start; i < end; i++ {
			visible = append(visible, transcriptLines[i])
		}
		for len(visible) < viewportHeight {
			visible = append(visible, "")
		}
	}

	inputLine := formatBtwInputLine(input, width)
	var footerLine string
	if showFooter {
		footerLine = btwTruncate(t.Fg("muted", "Enter send · ↑↓/PgUp/PgDn scroll · Esc close"), width)
	}

	lines := make([]string, 0, totalRows)
	if showHeader {
		lines = append(lines, headerLine)
	}
	if showRules {
		lines = append(lines, rule)
	}
	if viewportHeight > 0 {
		lines = append(lines, visible...)
	}
	if showRules {
		lines = append(lines, rule)
	}
	lines = append(lines, inputLine)
	if showFooter {
		lines = append(lines, footerLine)
	}

	m.mu.Lock()
	if m.stateVersion == snapStateVer {
		m.dirty = false
	}
	if viewportHeight > 0 && m.scrollVersion == snapScrollVer {
		m.scrollOffset = clampedScroll
	}
	m.mu.Unlock()

	return lines
}

func btwTruncate(text string, width int) string {
	if width <= 0 {
		return ""
	}
	ellipsis := "..."
	if width <= 3 {
		ellipsis = ""
	}
	out := widthx.TruncateToWidth(text, width, ellipsis, false)
	if widthx.VisibleWidth(out) > width {
		out = widthx.TruncateToWidth(out, width, "", false)
	}
	return out
}

func btwWrap(text string, width int) []string {
	if width <= 0 {
		return nil
	}
	wrapped := widthx.WrapTextWithAnsi(text, width)
	for i, line := range wrapped {
		if widthx.VisibleWidth(line) > width {
			wrapped[i] = widthx.TruncateToWidth(line, width, "", false)
		}
	}
	return wrapped
}

func formatBtwTranscript(t *tui.Theme, entries []btwEntry, streaming bool, width int) []string {
	if len(entries) == 0 {
		return btwWrap(t.Fg("muted", "Ask a quick side question without interrupting the main session."), width)
	}
	var lines []string
	for i, e := range entries {
		switch e.kind {
		case btwEntryUser:
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, btwWrap(t.Fg("accent", t.Bold("> ")+e.text), width)...)
		case btwEntryAssistant:
			if e.text == "" {
				if streaming {
					lines = append(lines, btwTruncate(t.Fg("muted", "..."), width))
				}
			} else {
				lines = append(lines, btwWrap(e.text, width)...)
			}
		case btwEntryTool:
			var badge string
			label := e.toolName
			if e.argsSummary != "" {
				label += " " + e.argsSummary
			}
			switch {
			case e.running:
				badge = t.Fg("accent", "● "+label)
			case e.isError:
				badge = t.Fg("error", "✗ "+label)
			default:
				badge = t.Fg("success", "✓ "+label)
			}
			lines = append(lines, btwTruncate(badge, width))
		case btwEntryError:
			lines = append(lines, btwWrap(t.Fg("error", "Error: "+e.text), width)...)
		}
	}
	return lines
}

func formatBtwInputLine(input string, width int) string {
	if width <= 0 {
		return ""
	}
	full := "> " + input + "█"
	if widthx.VisibleWidth(full) <= width {
		return full
	}
	if width <= 4 {
		return btwTruncate(full, width)
	}
	// Keep the trailing cursor visible by trimming from the front of input.
	prefix := "> …"
	suffix := "█"
	budget := width - widthx.VisibleWidth(prefix) - widthx.VisibleWidth(suffix)
	if budget <= 0 {
		return btwTruncate(full, width)
	}
	runes := []rune(input)
	start := len(runes)
	used := 0
	for start > 0 {
		w := widthx.VisibleWidth(string(runes[start-1]))
		if used+w > budget {
			break
		}
		used += w
		start--
	}
	return btwTruncate(prefix+string(runes[start:])+suffix, width)
}
