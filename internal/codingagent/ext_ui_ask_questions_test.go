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

// µPi: guards that long question/option text wraps cleanly instead of truncating with "..." and
// that an option already carrying "(recommended)" does not get a duplicate "(Recommended)" tag.
func TestAskQuestionsComponentWrapsLongQuestionAndDedupesRecommended(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	longQ := "The controller's /model-registry.json bind points at a deleted inode, so /load says not found — how should we proceed?"
	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Title: "Controller sees stale registry",
		Questions: []extension.AskQuestionItem{{
			ID:       "q1",
			Question: longQ,
			Options: []extension.AskQuestionOption{
				{Label: "Live-fix the mount (recommended)", Recommended: true},
				{Label: "Recreate the controller container with a fresh bind mount and reload models"},
			},
		}},
	})
	rendered := strings.Join(comp.Render(50), "\n")
	plain := widthx.StripAnsi(rendered)
	collapsed := strings.Join(strings.Fields(plain), " ")
	if !strings.Contains(collapsed, "how should we proceed?") {
		t.Fatalf("expected wrapped question to retain full tail, got:\n%s", plain)
	}
	if strings.Count(strings.ToLower(plain), "(recommended)") != 1 {
		t.Fatalf("expected single (recommended) tag, got:\n%s", plain)
	}
	if !strings.Contains(collapsed, "reload models") {
		t.Fatalf("expected wrapped option label to retain full tail, got:\n%s", plain)
	}
}

// µPi: guards optional context rendering above the question and full tui.Editor cursor movement +
// multi-line word-wrap in the "Other" write-in field.
func TestAskQuestionsComponentContextAndFullEditorWriteIn(t *testing.T) {
	restoreStartupTheme(t)
	restoreTUIKeybindings(t)

	comp := NewAskQuestionsComponent(extension.AskQuestionsRequest{
		Title:   "Registry",
		Context: "Host file has quokka-40b while container bind points to deleted inode.",
		Questions: []extension.AskQuestionItem{{
			ID:           "q1",
			Question:     "How should we fix it?",
			Context:      "Workers are currently serving traffic.",
			AllowWriteIn: true,
			Options:      []extension.AskQuestionOption{{Label: "Live-fix"}},
		}},
	})
	comp.SetFocused(true)

	// Move to Other row and enter full editor mode.
	comp.HandleInput("\x1b[B") // down to Other
	comp.HandleInput("\r")     // enter edit mode

	// Type a long string that exceeds width=44, then move cursor left 4 chars and insert "very ".
	comp.HandleInput("please copy the updated registry file in place cleanly now")
	for range 3 {
		comp.HandleInput("\x1b[D") // left arrow (before "now")
	}
	comp.HandleInput("right ")

	rendered := strings.Join(comp.Render(44), "\n")
	plain := widthx.StripAnsi(rendered)
	collapsed := strings.Join(strings.Fields(plain), " ")
	if !strings.Contains(collapsed, "deleted inode.") || !strings.Contains(collapsed, "serving traffic.") {
		t.Fatalf("expected wrapped context lines, got:\n%s", plain)
	}
	if !strings.Contains(collapsed, "cleanly right now") {
		t.Fatalf("expected full editor cursor insert + wrapped render without truncation, got:\n%s", plain)
	}

	// Submit via Enter.
	comp.HandleInput("\r")
	if !comp.Done() || comp.Cancelled() {
		t.Fatalf("expected submitted dialog, done=%v cancelled=%v", comp.Done(), comp.Cancelled())
	}
	if got := comp.Response().Answers[0].WriteIn; got != "please copy the updated registry file in place cleanly right now" {
		t.Fatalf("writeIn = %q", got)
	}
}
