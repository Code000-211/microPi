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
