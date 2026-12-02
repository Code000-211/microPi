package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

func askQuestionTool(pi extension.API) extension.ToolDefinition {
	return extension.ToolDefinition{
		Name:          "ask_question",
		Label:         "ask_question",
		Description:   "Ask the user one or more structured multiple-choice questions with optional multi-select, recommended badges, and a built-in write-in 'Other' input. Use to clarify underspecified requirements, resolve design decisions, or escalate conflicts.",
		PromptSnippet: "Ask the user structured multiple-choice questions (with built-in write-in 'Other' and Skip).",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title": { "type": "string", "description": "Optional short dialog title." },
				"questions": {
					"type": "array",
					"minItems": 1,
					"items": {
						"type": "object",
						"properties": {
							"id": { "type": "string", "description": "Optional question identifier." },
							"question": { "type": "string", "description": "Question text." },
							"is_multi_select": { "type": "boolean", "description": "Allow selecting multiple options." },
							"options": {
								"type": "array",
								"minItems": 2,
								"items": {
									"type": "object",
									"properties": {
										"label": { "type": "string" },
										"description": { "type": "string" },
										"recommended": { "type": "boolean" }
									},
									"required": ["label"]
								}
							}
						},
						"required": ["question", "options"]
					}
				}
			},
			"required": ["questions"]
		}`),
		ExecutionMode: "sequential",
		Execute: func(ctx context.Context, _ string, args json.RawMessage, _ extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
			var input struct {
				Title     string `json:"title"`
				Questions []struct {
					ID            string `json:"id"`
					Question      string `json:"question"`
					IsMultiSelect bool   `json:"is_multi_select"`
					MultiSelect   bool   `json:"multiSelect"`
					Options       []any  `json:"options"`
				} `json:"questions"`
			}
			if err := json.Unmarshal(args, &input); err != nil {
				return extension.AgentToolResult{}, fmt.Errorf("invalid ask_question arguments: %w", err)
			}
			if len(input.Questions) == 0 {
				return extension.AgentToolResult{}, errors.New("questions list must not be empty")
			}

			req := extension.AskQuestionsRequest{
				Title:     strings.TrimSpace(input.Title),
				Questions: make([]extension.AskQuestionItem, 0, len(input.Questions)),
			}
			for i, q := range input.Questions {
				opts := parseAskOptions(q.Options)
				if len(opts) < 2 {
					return extension.AgentToolResult{}, fmt.Errorf("question %d must have at least 2 options", i+1)
				}
				id := strings.TrimSpace(q.ID)
				if id == "" {
					id = fmt.Sprintf("q%d", i+1)
				}
				req.Questions = append(req.Questions, extension.AskQuestionItem{
					ID:           id,
					Question:     strings.TrimSpace(q.Question),
					Options:      opts,
					MultiSelect:  q.IsMultiSelect || q.MultiSelect,
					AllowWriteIn: true,
				})
			}

			ctrl, _ := controllerFromCtx(ctx, pi)
			var ui extension.UIContext
			if ctrl != nil {
				ui = ctrl.uiContext(ctx)
			} else if tc := extension.ToolContextFromContext(ctx); tc != nil {
				if u, err := tc.UI(); err == nil {
					ui = u
				}
			}
			if ui == nil {
				return extension.AgentToolResult{}, errors.New("no interactive UI is available to ask questions")
			}

			resp, err := askStructured(ctx, ui, req)
			if err != nil && !errors.Is(err, context.Canceled) {
				return extension.AgentToolResult{}, err
			}
			if resp.Cancelled || errors.Is(err, context.Canceled) {
				return textResult("User cancelled the question dialog.", map[string]any{"cancelled": true}), nil
			}
			if ctrl != nil {
				ctrl.maybeExitGrillOnFinalDecision(resp)
			}
			return textResult(formatAskAnswers(resp), resp), nil
		},
	}
}

func parseAskOptions(raw []any) []extension.AskQuestionOption {
	out := make([]extension.AskQuestionOption, 0, len(raw))
	for _, item := range raw {
		switch v := item.(type) {
		case string:
			label := strings.TrimSpace(v)
			if label == "" {
				continue
			}
			rec := strings.HasPrefix(label, "(Recommended)")
			clean := strings.TrimSpace(strings.TrimPrefix(label, "(Recommended)"))
			out = append(out, extension.AskQuestionOption{Label: clean, Recommended: rec})
		case map[string]any:
			label, _ := v["label"].(string)
			desc, _ := v["description"].(string)
			rec, _ := v["recommended"].(bool)
			label = strings.TrimSpace(label)
			if label == "" {
				continue
			}
			if strings.HasPrefix(label, "(Recommended)") {
				rec = true
				label = strings.TrimSpace(strings.TrimPrefix(label, "(Recommended)"))
			}
			out = append(out, extension.AskQuestionOption{
				Label:       label,
				Description: strings.TrimSpace(desc),
				Recommended: rec,
			})
		}
	}
	return out
}

// askStructured invokes native AskQuestionsUIContext when supported by the host (upi TUI, Desktop),
// and falls back cleanly to sequential UIContext.Select / Input dialogs on minimal hosts.
func askStructured(ctx context.Context, ui extension.UIContext, req extension.AskQuestionsRequest) (extension.AskQuestionsResponse, error) {
	if ui == nil {
		return extension.AskQuestionsResponse{Cancelled: true}, extension.ErrUIUnavailable
	}
	if native, ok := ui.(extension.AskQuestionsUIContext); ok {
		return native.AskQuestions(ctx, req)
	}
	// Fallback to standard Select + Input using distinct indexed prefixes so option labels
	// equal to "Skip" or "Other (type custom answer)" cannot collide with synthetic actions.
	answers := make([]extension.AskQuestionAnswer, 0, len(req.Questions))
	for _, q := range req.Questions {
		labels := make([]string, 0, len(q.Options)+2)
		for i, opt := range q.Options {
			l := fmt.Sprintf("%d. %s", i+1, opt.Label)
			if opt.Recommended {
				l += " (Recommended)"
			}
			if opt.Description != "" {
				l += " — " + opt.Description
			}
			labels = append(labels, l)
		}
		const otherLabel = "[Other] Type custom answer"
		const skipLabel = "[Skip] Skip this question"
		if q.AllowWriteIn {
			labels = append(labels, otherLabel)
		}
		labels = append(labels, skipLabel)

		choice, err := ui.Select(ctx, q.Question, labels, extension.ExtensionUIDialogOptions{Timeout: req.TimeoutMs})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return extension.AskQuestionsResponse{Cancelled: true}, nil
			}
			return extension.AskQuestionsResponse{Cancelled: true}, err
		}
		ans := extension.AskQuestionAnswer{ID: q.ID, Question: q.Question}
		switch choice {
		case skipLabel:
			ans.Skipped = true
		case otherLabel:
			custom, inErr := ui.Input(ctx, q.Question, "Type your answer...", extension.ExtensionUIDialogOptions{Timeout: req.TimeoutMs})
			if inErr != nil {
				if errors.Is(inErr, context.Canceled) {
					return extension.AskQuestionsResponse{Cancelled: true}, nil
				}
				return extension.AskQuestionsResponse{Cancelled: true}, inErr
			}
			ans.WriteIn = strings.TrimSpace(custom)
		default:
			matched := choice
			for i, l := range labels {
				if l == choice && i < len(q.Options) {
					matched = q.Options[i].Label
					break
				}
			}
			ans.Selected = []string{matched}
		}
		answers = append(answers, ans)
	}
	return extension.AskQuestionsResponse{Answers: answers}, nil
}

func formatAskAnswers(resp extension.AskQuestionsResponse) string {
	var b strings.Builder
	b.WriteString("User answers:\n")
	for i, a := range resp.Answers {
		label := a.Question
		if label == "" {
			label = a.ID
		}
		switch {
		case a.Skipped:
			fmt.Fprintf(&b, "%d. %s -> (skipped)\n", i+1, label)
		case a.WriteIn != "" && len(a.Selected) > 0:
			fmt.Fprintf(&b, "%d. %s -> %s; custom: %s\n", i+1, label, strings.Join(a.Selected, ", "), a.WriteIn)
		case a.WriteIn != "":
			fmt.Fprintf(&b, "%d. %s -> %s\n", i+1, label, a.WriteIn)
		default:
			fmt.Fprintf(&b, "%d. %s -> %s\n", i+1, label, strings.Join(a.Selected, ", "))
		}
	}
	return strings.TrimSpace(b.String())
}
