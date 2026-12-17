package extension

import "context"

// µPi: structured interactive question dialog contract used by the ask_question tool,
// /grill-me, /plan, /goal, and /teamwork escalations in both upi TUI and microPi-Desktop.

// AskQuestionOption is one selectable choice in an AskQuestionItem.
type AskQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// AskQuestionItem describes a single structured question presented to the user.
type AskQuestionItem struct {
	ID           string              `json:"id,omitempty"`
	Question     string              `json:"question"`
	Context      string              `json:"context,omitempty"`
	Options      []AskQuestionOption `json:"options"`
	MultiSelect  bool                `json:"multiSelect,omitempty"`
	AllowWriteIn bool                `json:"allowWriteIn,omitempty"`
}

// AskQuestionsRequest is a batch of one or more structured questions.
type AskQuestionsRequest struct {
	Title     string            `json:"title,omitempty"`
	Context   string            `json:"context,omitempty"`
	Questions []AskQuestionItem `json:"questions"`
	TimeoutMs *float64          `json:"timeoutMs,omitempty"`
}

// AskQuestionAnswer records the user's answer to one AskQuestionItem.
type AskQuestionAnswer struct {
	ID       string   `json:"id,omitempty"`
	Question string   `json:"question,omitempty"`
	Selected []string `json:"selected,omitempty"`
	WriteIn  string   `json:"writeIn,omitempty"`
	Skipped  bool     `json:"skipped,omitempty"`
}

// AskQuestionsResponse is the structured reply returned by AskQuestionsUIContext.
type AskQuestionsResponse struct {
	Cancelled bool                `json:"cancelled,omitempty"`
	Answers   []AskQuestionAnswer `json:"answers,omitempty"`
}

// AskQuestionsUIContext is an optional UIContext extension implemented by hosts that
// render native multi-option / multi-select / write-in question dialogs (TUI and Desktop).
type AskQuestionsUIContext interface {
	AskQuestions(ctx context.Context, req AskQuestionsRequest) (AskQuestionsResponse, error)
}
