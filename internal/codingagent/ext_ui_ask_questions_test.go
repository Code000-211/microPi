package codingagent

import (
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// µPi: guards AskQuestionsComponent single-select, multi-select, write-in, skip, and cancel behavior.
func TestAskQuestionsComponentFlows(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	req := extension.AskQuestionsRequest{
		Title: "Design Check",
		Questions: []extension.AskQuestionItem{
			{
				ID:           "q1",
				Question:     "Choose storage",
				AllowWriteIn: true,
				Options: []extension.AskQuestionOption{
					{Label: "SQLite", Description: "local file", Recommended: true},
					{Label: "Postgres"},
				},
			},
			{
				ID:           "q2",
				Question:     "Enable features",
				MultiSelect:  true,
				AllowWriteIn: true,
				Options: []extension.AskQuestionOption{
					{Label: "Cache"},
					{Label: "Metrics"},
				},
			},
			{
				ID:           "q3",
				Question:     "Custom note",
				AllowWriteIn: true,
				Options: []extension.AskQuestionOption{
					{Label: "None"},
				},
			},
		},
	}

	comp := NewAskQuestionsComponent(req)
	lines := comp.Render(90)
	text := widthx.StripAnsi(strings.Join(lines, "\n"))
	if !strings.Contains(text, "Design Check (1/3)") || !strings.Contains(text, "(Recommended)") {
		t.Fatalf("unexpected step 1 render:\n%s", text)
	}

	// Q1: press '1' to pick SQLite and advance to Q2.
	comp.HandleInput("1")
	if comp.Done() {
		t.Fatal("dialog finished after Q1, want Q2")
	}

	// Q2 (multi-select): toggle both options with space + down + space, then Enter to confirm.
	comp.HandleInput(" ")
	comp.HandleInput("\x1b[B")
	comp.HandleInput(" ")
	comp.HandleInput("\r")
	if comp.Done() {
		t.Fatal("dialog finished after Q2, want Q3")
	}

	// Q3: move down to Other row, enter write-in mode, type custom note, confirm.
	comp.HandleInput("\x1b[B")
	comp.HandleInput("\r")
	comp.HandleInput("use WAL mode")
	comp.HandleInput("\r")
	if !comp.Done() || comp.Cancelled() {
		t.Fatalf("expected done=true cancelled=false, got done=%v cancelled=%v", comp.Done(), comp.Cancelled())
	}

	resp := comp.Response()
	if len(resp.Answers) != 3 {
		t.Fatalf("got %d answers, want 3", len(resp.Answers))
	}
	if len(resp.Answers[0].Selected) != 1 || resp.Answers[0].Selected[0] != "SQLite" {
		t.Fatalf("Q1 answer = %+v", resp.Answers[0])
	}
	if len(resp.Answers[1].Selected) != 2 || resp.Answers[1].Selected[0] != "Cache" || resp.Answers[1].Selected[1] != "Metrics" {
		t.Fatalf("Q2 answer = %+v", resp.Answers[1])
	}
	if resp.Answers[2].WriteIn != "use WAL mode" {
		t.Fatalf("Q3 writeIn = %q, want %q", resp.Answers[2].WriteIn, "use WAL mode")
	}
}

func TestAskQuestionsComponentSkipAndCancel(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	// Skip single question.
	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Questions: []extension.AskQuestionItem{{
			ID:       "q1",
			Question: "Pick",
			Options:  []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	comp.HandleInput("\x1b[B") // move to Skip (no write-in row)
	comp.HandleInput("\r")
	if !comp.Done() || comp.Cancelled() || !comp.Response().Answers[0].Skipped {
		t.Fatalf("expected skipped answer, got done=%v cancelled=%v resp=%+v", comp.Done(), comp.Cancelled(), comp.Response())
	}

	// Cancel via Escape.
	comp2 := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Questions: []extension.AskQuestionItem{{
			ID:       "q1",
			Question: "Pick",
			Options:  []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	comp2.HandleInput("\x1b")
	if !comp2.Done() || !comp2.Cancelled() || !comp2.Response().Cancelled {
		t.Fatalf("expected cancelled response, got done=%v cancelled=%v", comp2.Done(), comp2.Cancelled())
	}
}

func askQuestionsAssertRenderWidths(t *testing.T, lines []string, width int) {
	t.Helper()
	for i, line := range lines {
		plain := widthx.StripAnsi(line)
		if got := widthx.VisibleWidth(plain); got > width {
			t.Fatalf("line %d has visible width %d > %d: %q", i, got, width, plain)
		}
	}
}

func askQuestionsCompact(text string) string {
	return strings.NewReplacer(" ", "", "\n", "").Replace(widthx.StripAnsi(text))
}

// askQuestionsRenderHasCaret reports a rendered row with the zero-width
// hardware-cursor marker; StripAnsi removes it, so check the raw line.
func askQuestionsRenderHasCaret(line string) bool {
	return strings.Contains(line, widthx.CursorMarker)
}

// TestAskQuestionsWrapsInsteadOfTruncating guards the removal of ellipsis clipping:
// every dialog row must stay within the terminal width without losing text.
func TestAskQuestionsWrapsInsteadOfTruncating(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	req := extension.AskQuestionsRequest{
		Title: "A very long questionnaire title that used to be clipped",
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "A very long question that must wrap onto several rows",
			AllowWriteIn: true,
			Options: []extension.AskQuestionOption{{
				Label:       "aVeryLongOptionLabelWithNoSpacesThatMustWrap",
				Description: "a long description with several words that also wraps",
				Recommended: true,
			}},
		}},
	}
	comp := NewAskQuestionsComponent(req)

	for _, width := range []int{1, 2, 3, 10, 20, 40, 80, 90} {
		lines := comp.Render(width)
		askQuestionsAssertRenderWidths(t, lines, width)
		text := widthx.StripAnsi(strings.Join(lines, "\n"))
		if strings.Contains(text, "...") {
			t.Fatalf("width %d still truncates with ellipsis:\n%s", width, text)
		}
		compact := askQuestionsCompact(strings.Join(lines, "\n"))
		for _, fragment := range []string{
			"A very long questionnaire title that used to be clipped",
			"A very long question that must wrap onto several rows",
			"aVeryLongOptionLabelWithNoSpacesThatMustWrap",
			"a long description with several words that also wraps",
			"(Recommended)",
			"Other (type custom answer)",
			"Skip",
		} {
			want := strings.ReplaceAll(fragment, " ", "")
			if !strings.Contains(compact, want) {
				t.Fatalf("width %d lost %q; rendered compact text:\n%s", width, want, compact)
			}
		}
	}
}

func askQuestionsEnterWriteIn(comp *AskQuestionsComponent) {
	comp.HandleInput("\x1b[B") // move to the write-in row
	comp.HandleInput("\r")     // enter edit mode
}

func newAskQuestionsWriteInComponent() *AskQuestionsComponent {
	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Title: "Q",
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "Pick",
			AllowWriteIn: true,
			Options:      []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	askQuestionsEnterWriteIn(comp)
	return comp
}

func askQuestionsAssertWriteInCaret(t *testing.T, comp *AskQuestionsComponent, want int) {
	t.Helper()
	if got := comp.writeInCursors[0]; got != want {
		t.Fatalf("caret = %d, want %d", got, want)
	}
}

// TestAskQuestionsWriteInViewportKeepsCaretVisible guards the capped,
// caret-following viewport: scroll markers must never hide the caret.
func TestAskQuestionsWriteInViewportKeepsCaretVisible(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Title: "Q",
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "Pick",
			AllowWriteIn: true,
			Options:      []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	const width = 30
	askQuestionsEnterWriteIn(comp)
	comp.HandleInput(strings.Repeat("abcdefghij ", 12))

	lines := comp.Render(width)
	askQuestionsAssertRenderWidths(t, lines, width)
	// The write-in row starts after rule/header/question/option and occupies
	// exactly askQuestionsWriteInMaxRows visual rows; Skip follows it.
	for i := 4; i < 4+askQuestionsWriteInMaxRows; i++ {
		if !strings.Contains(widthx.StripAnsi(lines[i]), "abcdefghij") {
			t.Fatalf("write-in viewport row %d does not contain input: %q", i, widthx.StripAnsi(lines[i]))
		}
	}
	if !strings.Contains(widthx.StripAnsi(lines[4+askQuestionsWriteInMaxRows]), "Skip") {
		t.Fatalf("expected Skip after capped write-in viewport, got %q", widthx.StripAnsi(lines[4+askQuestionsWriteInMaxRows]))
	}
	markerLine := -1
	for i, line := range lines {
		if strings.Count(line, widthx.CursorMarker) > 0 {
			if markerLine >= 0 {
				t.Fatalf("more than one marker row: %d and %d", markerLine, i)
			}
			markerLine = i
		}
	}
	if markerLine < 4 || markerLine >= 4+askQuestionsWriteInMaxRows {
		t.Fatalf("marker on line %d, outside write-in viewport 4..%d", markerLine, 3+askQuestionsWriteInMaxRows)
	}
	if !strings.Contains(widthx.StripAnsi(strings.Join(lines, "\n")), "↑") {
		t.Fatalf("caret at end should show hidden rows above:\n%s", widthx.StripAnsi(strings.Join(lines, "\n")))
	}

	comp.HandleInput("\x1b[H") // Home: caret to start of the whole value
	lines = comp.Render(width)
	markerLine = -1
	for i, line := range lines {
		if askQuestionsRenderHasCaret(line) {
			markerLine = i
		}
	}
	if markerLine != 4 || comp.writeInScrollTops[0] != 0 {
		t.Fatalf("Home did not scroll to first write-in row: marker=%d top=%d", markerLine, comp.writeInScrollTops[0])
	}
	if !askQuestionsRenderHasCaret(lines[markerLine]) {
		t.Fatalf("scroll marker overwrote the caret: %q", widthx.StripAnsi(lines[markerLine]))
	}
	if !strings.Contains(widthx.StripAnsi(strings.Join(lines, "\n")), "↓") {
		t.Fatalf("caret at start should show hidden rows below:\n%s", widthx.StripAnsi(strings.Join(lines, "\n")))
	}

	for i := 0; i < 80; i++ {
		comp.HandleInput("\x1b[C")
	}
	lines = comp.Render(width)
	askQuestionsAssertRenderWidths(t, lines, width)
	if comp.writeInScrollTops[0] == 0 {
		t.Fatal("moving the caret right did not scroll the write-in viewport")
	}
	if !askQuestionsRenderHasCaret(strings.Join(lines, "\n")) {
		t.Fatal("caret disappeared from the viewport after moving right")
	}

	for i := 0; i < 80; i++ {
		comp.HandleInput("\x1b[D")
	}
	comp.Render(width)
	if comp.writeInCursors[0] != 0 || comp.writeInScrollTops[0] != 0 {
		t.Fatalf("moving back left did not restore caret/top: caret=%d top=%d", comp.writeInCursors[0], comp.writeInScrollTops[0])
	}

	comp.HandleInput("\x1b") // Escape leaves edit mode and resets view state
	if comp.editingWrite || comp.writeInCursors[0] != 0 || comp.writeInScrollTops[0] != 0 {
		t.Fatalf("Escape did not reset write-in state: editing=%v caret=%d top=%d", comp.editingWrite, comp.writeInCursors[0], comp.writeInScrollTops[0])
	}
}

// TestAskQuestionsCaretEditingAndPaste guards grapheme-safe editing at the
// caret, including ZWJ emoji and sanitized paste/OSC input.
func TestAskQuestionsCaretEditingAndPaste(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	newComp := func() *AskQuestionsComponent {
		comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
			Questions: []extension.AskQuestionItem{{
				ID:           "q1",
				Question:     "Pick",
				AllowWriteIn: true,
				Options:      []extension.AskQuestionOption{{Label: "A"}},
			}},
		})
		askQuestionsEnterWriteIn(comp)
		return comp
	}

	comp := newComp()
	comp.HandleInput("abcd")
	comp.HandleInput("\x1b[H")
	comp.HandleInput("\x1b[C")
	comp.HandleInput("\x1b[C")
	comp.HandleInput("XY")      // abXYcd
	comp.HandleInput("\x7f")    // backspace -> abXcd
	comp.HandleInput("\x1b[3~") // delete forward -> abXd
	comp.HandleInput("\r")
	if got := comp.Response().Answers[0].WriteIn; got != "abXd" {
		t.Fatalf("mid-string edit = %q, want %q", got, "abXd")
	}

	unicodeComp := newComp()
	unicodeComp.HandleInput("a👩‍💻b")
	unicodeComp.HandleInput("\x1b[H")
	unicodeComp.HandleInput("\x1b[C")
	unicodeComp.HandleInput("\x7f")    // delete 'a'
	unicodeComp.HandleInput("\x1b[3~") // delete the whole ZWJ emoji
	unicodeComp.HandleInput("\r")
	if got := unicodeComp.Response().Answers[0].WriteIn; got != "b" {
		t.Fatalf("grapheme delete = %q, want %q", got, "b")
	}

	pasteComp := newComp()
	pasteComp.HandleInput("\x1b[200~x\ny\x1b[201~")
	pasteComp.HandleInput("\r")
	if got := pasteComp.Response().Answers[0].WriteIn; got != "x y" {
		t.Fatalf("bracketed paste = %q, want %q", got, "x y")
	}

	escComp := newComp()
	escComp.HandleInput("\x1b]8;;https://example.com\x07link\x1b]8;;\x07")
	escComp.HandleInput("\r")
	if got := escComp.Response().Answers[0].WriteIn; got != "link" {
		t.Fatalf("OSC paste = %q, want %q", got, "link")
	}
}

// TestAskQuestionsCaretUsesRemappedKeybindings guards that caret keys come
// from the keybinding table rather than hardcoded key sequences.
func TestAskQuestionsCaretUsesRemappedKeybindings(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	km := tui.NewTUIKeybindingsManager(nil)
	km.SetUserBindings(map[string][]KeyID{
		tui.KBEditorCursorLeft:  {"ctrl+g"},
		tui.KBEditorCursorRight: {"ctrl+l"},
	})
	tui.SetTUIKeybindings(km)

	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "Pick",
			AllowWriteIn: true,
			Options:      []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	askQuestionsEnterWriteIn(comp)
	comp.HandleInput("abcd")
	comp.HandleInput("\a") // ctrl+g, remapped left
	if got := comp.writeInCursors[0]; got != 3 {
		t.Fatalf("remapped left caret = %d, want 3", got)
	}
	comp.HandleInput("\x0c") // ctrl+l, remapped right
	if got := comp.writeInCursors[0]; got != 4 {
		t.Fatalf("remapped right caret = %d, want 4", got)
	}
}

// TestAskQuestionsLayoutRefreshOnRowCountChange guards the chat-container cap
// after wrapping changes the dialog height or the terminal width changes.
func TestAskQuestionsLayoutRefreshOnRowCountChange(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	m, _ := newExtensionDialogProbeSized(t, 60, 20)
	for i := 0; i < 30; i++ {
		m.chatContainer.Add(tui.NewText("transcript line"))
	}
	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Title: "Q",
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "Pick",
			AllowWriteIn: true,
			Options:      []extension.AskQuestionOption{{Label: "A"}},
		}},
	})
	m.pushExtensionDialog(&extensionDialog{component: comp, handle: func(string) {}})
	m.showTopExtensionDialog()
	before := len(m.chatContainer.Render(60))
	previous := comp.RenderLineCount(60)

	askQuestionsEnterWriteIn(comp)
	comp.HandleInput(strings.Repeat("word ", 40))
	if !m.syncExtensionDialogLayout(comp, &previous) {
		t.Fatal("row-count change did not trigger a layout refresh")
	}
	after := len(m.chatContainer.Render(60))
	if after >= before {
		t.Fatalf("chat cap not recomputed for taller dialog: before=%d after=%d", before, after)
	}
	if m.syncExtensionDialogLayout(comp, &previous) {
		t.Fatal("unchanged row count triggered another layout refresh")
	}

	if sized, ok := m.tuiInst.(interface{ SetFixedSize(int, int) }); ok {
		sized.SetFixedSize(40, 20)
	}
	m.onTerminalWidthChange(m.tuiInst.Width())
	askQuestionsAssertRenderWidths(t, comp.Render(m.tuiInst.Width()), m.tuiInst.Width())
}

// TestAskQuestionsWriteInVerticalWrappedRows guards that Up/Down move one
// whole wrapped row, preserve the display column, and snap at both boundaries.
func TestAskQuestionsWriteInVerticalWrappedRows(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(20) // 'Other:' prefix leaves 11 body columns.
	comp.HandleInput("abcdefghijklmnopqrstuvwxyz")
	askQuestionsAssertWriteInCaret(t, comp, 26)

	comp.HandleInput("\x1b[A") // row 2 col 6 -> row 1 col 6
	askQuestionsAssertWriteInCaret(t, comp, 16)
	comp.HandleInput("\x1b[A") // row 1 col 6 -> row 0 col 6
	askQuestionsAssertWriteInCaret(t, comp, 6)
	comp.HandleInput("\x1b[A") // first row -> byte 0
	askQuestionsAssertWriteInCaret(t, comp, 0)

	comp.HandleInput("\x1b[B") // row 0 col 0 -> row 1 col 0
	askQuestionsAssertWriteInCaret(t, comp, 10)
	comp.HandleInput("\x1b[B") // row 1 col 0 -> row 2 col 0
	askQuestionsAssertWriteInCaret(t, comp, 20)
	comp.HandleInput("\x1b[B") // last row -> end of answer
	askQuestionsAssertWriteInCaret(t, comp, 26)

	comp.HandleInput("\x1b[D")
	comp.HandleInput("\x1b[D")
	askQuestionsAssertWriteInCaret(t, comp, 24)
	comp.HandleInput("\x1b[B") // last row from col 2 still snaps to end
	askQuestionsAssertWriteInCaret(t, comp, 26)

	lines := comp.Render(20)
	if !askQuestionsRenderHasCaret(strings.Join(lines, "\n")) {
		t.Fatalf("caret disappeared after vertical moves:\n%s", widthx.StripAnsi(strings.Join(lines, "\n")))
	}
}

// TestAskQuestionsWriteInVerticalClampRecalculatesColumn guards that a short
// target row clamps to its end and the next key uses that new column.
func TestAskQuestionsWriteInVerticalClampRecalculatesColumn(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(20)
	comp.HandleInput("abcdefghijklmnopqrstuvwxyz")
	comp.HandleInput("\x1b[H")
	for i := 0; i < 10; i++ {
		comp.HandleInput("\x1b[C")
	}
	askQuestionsAssertWriteInCaret(t, comp, 10)

	comp.HandleInput("\x1b[B") // row 0 col 10 -> row 1 col 10
	askQuestionsAssertWriteInCaret(t, comp, 20)
	comp.HandleInput("\x1b[B") // row 2 has 6 columns; clamp to its end
	askQuestionsAssertWriteInCaret(t, comp, 26)
	comp.HandleInput("\x1b[A") // use clamped col 6, not sticky col 10
	askQuestionsAssertWriteInCaret(t, comp, 16)
}

// TestAskQuestionsWriteInVerticalWideGrapheme guards that display columns
// cross a wide grapheme without splitting it.
func TestAskQuestionsWriteInVerticalWideGrapheme(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(15) // 5 body columns; row 0 with the caret is "abc界".
	comp.HandleInput("abc界defghijklmnopqrst")
	comp.HandleInput("\x1b[H")
	for i := 0; i < 8; i++ { // a, b, c, 界, d, e, f, g, h
		comp.HandleInput("\x1b[C")
	}
	askQuestionsAssertWriteInCaret(t, comp, 10)

	comp.HandleInput("\x1b[A")
	askQuestionsAssertWriteInCaret(t, comp, 3) // col 4 lands inside 界; snap before it
}

// TestAskQuestionsWriteInVerticalUsesEditorKeybindings guards that only
// editor cursor keys move the write-in caret in edit mode.
func TestAskQuestionsWriteInVerticalUsesEditorKeybindings(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	km := tui.NewTUIKeybindingsManager(nil)
	km.SetUserBindings(map[string][]KeyID{
		tui.KBEditorCursorUp:   {"ctrl+p"},
		tui.KBEditorCursorDown: {"ctrl+n"},
	})
	comp := newAskQuestionsWriteInComponent()
	tui.SetTUIKeybindings(km)
	comp.Render(20)
	comp.HandleInput("abcdefghijklmnopqrstuvwxyz")
	comp.HandleInput("\x1b[H")
	for i := 0; i < 4; i++ {
		comp.HandleInput("\x1b[C")
	}
	askQuestionsAssertWriteInCaret(t, comp, 4)

	comp.HandleInput("\x10") // ctrl+p, remapped editor up
	askQuestionsAssertWriteInCaret(t, comp, 0)
	comp.HandleInput("\x0e") // ctrl+n, remapped editor down
	askQuestionsAssertWriteInCaret(t, comp, 10)
}

// TestAskQuestionsWriteInVerticalIgnoresSelectKeys guards that raw select
// up/down insert plain input when editor keys are remapped, rather than
// moving the write-in caret vertically.
func TestAskQuestionsWriteInVerticalIgnoresSelectKeys(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	km := tui.NewTUIKeybindingsManager(nil)
	km.SetUserBindings(map[string][]KeyID{
		tui.KBEditorCursorUp:   {"ctrl+p"},
		tui.KBEditorCursorDown: {"ctrl+n"},
	})
	tui.SetTUIKeybindings(km)

	comp.Render(20)
	comp.HandleInput("abcdefghijklmnopqrstuvwxyz")
	comp.HandleInput("\x1b[H")
	for i := 0; i < 4; i++ {
		comp.HandleInput("\x1b[C")
	}
	askQuestionsAssertWriteInCaret(t, comp, 4)

	comp.HandleInput("\x1b[A") // select up, not an editor key
	askQuestionsAssertWriteInCaret(t, comp, 7)
	if !strings.Contains(comp.writeIns[0], " [A") {
		t.Fatalf("raw up did not become plain input: %q", comp.writeIns[0])
	}
	comp.HandleInput("\x1b[B") // select down, not an editor key
	askQuestionsAssertWriteInCaret(t, comp, 10)
	if !strings.Contains(comp.writeIns[0], " [B") {
		t.Fatalf("raw down did not become plain input: %q", comp.writeIns[0])
	}
}

// TestAskQuestionsWriteInVerticalConfirmCancelPriority guards that cancel
// wins when it shares a key with editor up.
func TestAskQuestionsWriteInVerticalConfirmCancelPriority(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	km := tui.NewTUIKeybindingsManager(nil)
	km.SetUserBindings(map[string][]KeyID{
		tui.KBEditorCursorUp: {"escape"},
	})
	tui.SetTUIKeybindings(km)

	comp := newAskQuestionsWriteInComponent()
	comp.Render(20)
	comp.HandleInput("abcd")
	comp.HandleInput("\x1b")
	if comp.editingWrite {
		t.Fatal("Escape moved the caret instead of leaving write-in mode")
	}
}

// TestAskQuestionsWriteInVerticalDefaultWidth guards vertical navigation
// before the first Render, which uses the 80-column fallback.
func TestAskQuestionsWriteInVerticalDefaultWidth(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.HandleInput(strings.Repeat("a", 150))
	comp.HandleInput("\x1b[A") // 80 - 10 prefix = 70 body columns per row
	askQuestionsAssertWriteInCaret(t, comp, 80)
}

// TestAskQuestionsWriteInVerticalNarrowWidth guards prefix stripping: the
// preserved column is body-relative when the prefix does not fit.
func TestAskQuestionsWriteInVerticalNarrowWidth(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(6)
	comp.HandleInput("abcdefghijkl")
	comp.HandleInput("\x1b[H")
	comp.HandleInput("\x1b[C")
	comp.HandleInput("\x1b[C")
	askQuestionsAssertWriteInCaret(t, comp, 2)

	comp.HandleInput("\x1b[A") // first row -> byte 0
	askQuestionsAssertWriteInCaret(t, comp, 0)
	comp.HandleInput("\x1b[B") // boundary reset to col 0 -> byte 6
	askQuestionsAssertWriteInCaret(t, comp, 6)
}

// TestAskQuestionsAppTogglesUsesConfiguredKeys guards that AskQuestions runs
// app actions from the keybinding table while it owns input, and that an app
// action wins a collision with selection navigation outside write-in.
func TestAskQuestionsAppTogglesUsesConfiguredKeys(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	NewKeybindingsManager("") // installs app.* definitions in the TUI manager

	inc := func(p *int) func() {
		return func() { (*p)++ }
	}
	newComp := func(onTools, onThinking func()) *AskQuestionsComponent {
		return NewAskQuestionsComponent(extension.AskQuestionsRequest{
			Questions: []extension.AskQuestionItem{{
				ID:           "q1",
				Question:     "Pick",
				AllowWriteIn: true,
				Options:      []extension.AskQuestionOption{{Label: "A"}, {Label: "B"}},
			}},
		}, AskQuestionsComponentOptions{
			OnToggleToolsExpanded: onTools,
			OnToggleThinking:      onThinking,
		})
	}

	tools, thinking := 0, 0
	comp := newComp(inc(&tools), inc(&thinking))
	comp.HandleInput("\x0f") // ctrl+o
	comp.HandleInput("\x14") // ctrl+t
	if tools != 1 || thinking != 1 {
		t.Fatalf("default toggles = tools %d, thinking %d; want 1, 1", tools, thinking)
	}
	if comp.Done() || comp.Cancelled() || comp.step != 0 || comp.cursor != 0 ||
		len(comp.selected[0]) != 0 || comp.writeIns[0] != "" || comp.skipped[0] {
		t.Fatalf("toggles changed dialog state: step=%d cursor=%d selected=%v writeIn=%q skipped=%v done=%v cancelled=%v",
			comp.step, comp.cursor, comp.selected[0], comp.writeIns[0], comp.skipped[0], comp.Done(), comp.Cancelled())
	}

	NewKeybindingsManagerFromBindings(map[string][]KeyID{
		"app.tools.expand":    {"ctrl+e"},
		"app.thinking.toggle": {"ctrl+r"},
	}, "")
	tools, thinking = 0, 0
	comp = newComp(inc(&tools), inc(&thinking))
	comp.HandleInput("\x05") // ctrl+e
	comp.HandleInput("\x12") // ctrl+r
	comp.HandleInput("\x0f") // old ctrl+o is no longer bound
	comp.HandleInput("\x14") // old ctrl+t is no longer bound
	if tools != 1 || thinking != 1 {
		t.Fatalf("remapped toggles = tools %d, thinking %d; want 1, 1", tools, thinking)
	}

	NewKeybindingsManagerFromBindings(map[string][]KeyID{"app.tools.expand": {"down"}}, "")
	tools, thinking = 0, 0
	comp = newComp(inc(&tools), inc(&thinking))
	comp.HandleInput("\x1b[B") // also tui.select.down
	if tools != 1 || thinking != 0 {
		t.Fatalf("collision toggles = tools %d, thinking %d; want 1, 0", tools, thinking)
	}
	if comp.cursor != 0 {
		t.Fatalf("app action moved the selection cursor to %d", comp.cursor)
	}
}

// TestAskQuestionsAppTogglesInWriteIn guards that non-printable toggles fire
// without inserting spaces, while printable remaps remain answer text.
func TestAskQuestionsAppTogglesInWriteIn(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	NewKeybindingsManager("") // installs app.* definitions in the TUI manager

	inc := func(p *int) func() {
		return func() { (*p)++ }
	}
	newComp := func(onTools, onThinking func()) *AskQuestionsComponent {
		return NewAskQuestionsComponent(extension.AskQuestionsRequest{
			Questions: []extension.AskQuestionItem{{
				ID:           "q1",
				Question:     "Pick",
				AllowWriteIn: true,
				Options:      []extension.AskQuestionOption{{Label: "A"}},
			}},
		}, AskQuestionsComponentOptions{
			OnToggleToolsExpanded: onTools,
			OnToggleThinking:      onThinking,
		})
	}

	tools, thinking := 0, 0
	comp := newComp(inc(&tools), inc(&thinking))
	askQuestionsEnterWriteIn(comp)
	comp.HandleInput("\x0f")
	comp.HandleInput("\x14")
	if tools != 1 || thinking != 1 {
		t.Fatalf("write-in toggles = tools %d, thinking %d; want 1, 1", tools, thinking)
	}
	if comp.writeIns[0] != "" || comp.writeInCursors[0] != 0 {
		t.Fatalf("toggles inserted text: %q, caret %d", comp.writeIns[0], comp.writeInCursors[0])
	}

	NewKeybindingsManagerFromBindings(map[string][]KeyID{
		"app.tools.expand":    {"x"},
		"app.thinking.toggle": {"ctrl+r"},
	}, "")
	tools, thinking = 0, 0
	comp = newComp(inc(&tools), inc(&thinking))
	askQuestionsEnterWriteIn(comp)
	comp.HandleInput("x")
	comp.HandleInput("\x12") // non-printable remap still toggles
	if tools != 0 || thinking != 1 {
		t.Fatalf("write-in remaps = tools %d, thinking %d; want 0, 1", tools, thinking)
	}
	if comp.writeIns[0] != "x" {
		t.Fatalf("printable remap did not stay text: %q", comp.writeIns[0])
	}
	comp.HandleInput("\x1b") // leave write-in mode
	if comp.editingWrite {
		t.Fatal("Escape did not leave write-in mode")
	}
	comp.HandleInput("x")
	if tools != 1 {
		t.Fatalf("printable remap outside write-in toggled %d times, want 1", tools)
	}
}

// TestAskQuestionsWriteInCaretOverlaysGrapheme guards that the write-in caret
// uses the editor's zero-width marker and reverse video on the character under
// it, instead of a full-width block that shifts the answer.
func TestAskQuestionsWriteInCaretOverlaysGrapheme(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(20)
	comp.HandleInput("abc")
	comp.HandleInput("\x1b[H") // caret before 'a'
	lines := comp.Render(20)
	var caretLine string
	for _, line := range lines {
		if askQuestionsRenderHasCaret(line) {
			caretLine = line
			break
		}
	}
	if caretLine == "" {
		t.Fatal("no zero-width caret marker in rendered write-in row")
	}
	if !strings.Contains(caretLine, widthx.CursorMarker+widthx.FakeCursorStart) {
		t.Fatalf("caret is not followed by reverse video: %q", caretLine)
	}
	start := strings.Index(caretLine, widthx.FakeCursorStart)
	end := strings.Index(caretLine, widthx.FakeCursorEnd)
	if start < 0 || end <= start || !strings.Contains(widthx.StripAnsi(caretLine[start:end]), "a") {
		t.Fatalf("reverse video does not cover 'a': %q", caretLine)
	}
	askQuestionsAssertRenderWidths(t, lines, 20)
}

// TestAskQuestionsWriteInCaretAtEndHighlightsSpace guards end-of-text parity
// with the prompt editor: the padding cell is highlighted without widening
// the row or adding a wrapped row.
func TestAskQuestionsWriteInCaretAtEndHighlightsSpace(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)
	tui.SetThemeByName("dark")

	comp := newAskQuestionsWriteInComponent()
	comp.Render(20)
	comp.HandleInput("abc")
	lines := comp.Render(20)
	var caretLine string
	for _, line := range lines {
		if askQuestionsRenderHasCaret(line) {
			caretLine = line
			break
		}
	}
	if caretLine == "" {
		t.Fatal("no zero-width caret marker at end of text")
	}
	if !strings.Contains(caretLine, widthx.FakeCursorStart+" "+widthx.FakeCursorEnd) {
		t.Fatalf("end-of-text caret did not highlight a space: %q", caretLine)
	}
	askQuestionsAssertRenderWidths(t, lines, 20)

	theme := tui.ActiveTheme()
	layout := askQuestionsWriteInLayoutFor(theme, strings.Repeat("a", 26), 26, askQuestionsWriteInPrefix(theme), 20)
	if len(layout.rows) != 3 || layout.caretRow != 2 || layout.caretCol != 6 {
		t.Fatalf("zero-width wrap = %d rows, caret row %d col %d; want 3, 2, 6",
			len(layout.rows), layout.caretRow, layout.caretCol)
	}
}
