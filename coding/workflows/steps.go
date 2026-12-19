package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const maxLiveSteps = 12

type updateStepsParams struct {
	Steps []coding.StepSnapshot `json:"steps"`
}

func isValidStepStatus(status string) bool {
	switch status {
	case "pending", "in_progress", "done", "skipped", "failed":
		return true
	default:
		return false
	}
}

func updateStepsTool(pi extension.API) extension.ToolDefinition {
	return extension.ToolDefinition{
		Name:  "update_steps",
		Label: "Update Steps",
		Description: "Publish or replace the live step checklist (1-12 items) shown in the TUI status bar and Desktop UI for multi-step tasks. " +
			"Always pass the full ordered list; mark active items in_progress and completed ones done.",
		PromptSnippet: "Publish live ordered step progress for multi-step tasks.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "required": ["steps"],
  "properties": {
    "steps": {
      "type": "array",
      "minItems": 1,
      "maxItems": 12,
      "items": {
        "type": "object",
        "required": ["title", "status"],
        "properties": {
          "title": {"type": "string", "description": "Short imperative step title"},
          "status": {"type": "string", "enum": ["pending", "in_progress", "done", "skipped", "failed"]}
        }
      }
    }
  }
}`),
		ExecutionMode: "sequential",
		DefaultActive: new(true),
		Execute: func(ctx context.Context, _ string, params json.RawMessage, _ extension.AgentToolUpdateCallback) (extension.AgentToolResult, error) {
			var p updateStepsParams
			if err := json.Unmarshal(params, &p); err != nil {
				return extension.AgentToolResult{}, fmt.Errorf("invalid params: %w", err)
			}
			if len(p.Steps) == 0 || len(p.Steps) > maxLiveSteps {
				return extension.AgentToolResult{}, fmt.Errorf("steps must contain between 1 and %d items", maxLiveSteps)
			}
			cleaned := make([]coding.StepSnapshot, len(p.Steps))
			done := 0
			for i, st := range p.Steps {
				title := strings.TrimSpace(st.Title)
				status := strings.TrimSpace(st.Status)
				if title == "" {
					return extension.AgentToolResult{}, fmt.Errorf("steps[%d].title must not be empty", i)
				}
				if !isValidStepStatus(status) {
					return extension.AgentToolResult{}, fmt.Errorf("steps[%d].status %q must be one of: pending, in_progress, done, skipped, failed", i, status)
				}
				if status == "done" || status == "skipped" {
					done++
				}
				cleaned[i] = coding.StepSnapshot{Title: title, Status: status}
			}
			ctrl, err := controllerFromCtx(ctx, pi)
			if err != nil {
				return extension.AgentToolResult{}, err
			}
			ctrl.mu.Lock()
			if ctrl.disposed {
				ctrl.mu.Unlock()
				return extension.AgentToolResult{}, errors.New("workflow controller disposed")
			}
			ctrl.steps = cleaned
			ctrl.mu.Unlock()
			ctrl.notify()

			return extension.AgentToolResult{
				Content: []ai.ToolResultMessageContent{
					ai.TextContent{Text: fmt.Sprintf("Updated steps (%d/%d complete).", done, len(cleaned))},
				},
			}, nil
		},
	}
}
