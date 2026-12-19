package workflows

import (
	"context"
	"fmt"
	"strings"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

const grillMePromptInstructions = `[WORKFLOW: /grill-me ACTIVE]
You are running a structured design interview with the user.
Rules:
1. Explore the codebase first (read, grep, find, project_search) whenever a question can be answered directly from existing code instead of asking the user.
2. Ask ONE focused question at a time using the ask_question tool. Walk down each decision branch until every dependency and trade-off is resolved.
3. Put your recommended choice first with recommended: true and concise trade-off descriptions.
4. Keep prose minimal between questions — rely on ask_question for choices.
5. Once all key design decisions are resolved, present a crisp summary of all locked decisions and call ask_question one final time asking how to proceed:
   - Execute now
   - Create formal /plan
   - Run autonomously with /goal
   - Continue refining`

func (c *Controller) startGrill(topic string) {
	c.deactivateOtherModes("grill")
	c.mu.Lock()
	c.activeMode = "grill"
	c.grillTopic = strings.TrimSpace(topic)
	c.mu.Unlock()
	c.syncActiveWorkflowTools()
	c.notify()
}

func (c *Controller) stopGrill() {
	c.mu.Lock()
	if c.activeMode == "grill" {
		c.activeMode = ""
		c.grillTopic = ""
	}
	c.mu.Unlock()
	c.syncActiveWorkflowTools()
	c.notify()
}

// maybeExitGrillOnFinalDecision exits /grill-me mode automatically when the user picks
// one of the final handoff actions in ask_question.
func (c *Controller) maybeExitGrillOnFinalDecision(resp extension.AskQuestionsResponse) {
	c.mu.Lock()
	inGrill := c.activeMode == "grill"
	topic := c.grillTopic
	c.mu.Unlock()
	if !inGrill || resp.Cancelled {
		return
	}
	for _, ans := range resp.Answers {
		for _, sel := range ans.Selected {
			switch strings.ToLower(strings.TrimSpace(sel)) {
			case "execute now":
				c.stopGrill()
				return
			case "create formal /plan":
				c.startPlan(topic)
				return
			case "run autonomously with /goal":
				c.startGoal(topic)
				return
			}
		}
	}
}

func registerGrillCommand(pi extension.API) {
	pi.RegisterCommand("grill-me", extension.CommandOptions{
		Description: "Interactive structured design interview using ask_question",
		Group:       "Workflow",
		Handler: func(ctx context.Context, args string) error {
			ctrl, err := controllerFromCtx(ctx, pi)
			if err != nil {
				return err
			}
			ui := ctrl.uiContext(ctx)
			trimmed := strings.TrimSpace(args)
			switch strings.ToLower(trimmed) {
			case "stop", "exit", "off":
				ctrl.stopGrill()
				if ui != nil {
					ui.Notify("Exited /grill-me interview mode.", "info")
				}
				return nil
			}
			ctrl.startGrill(trimmed)
			if ui != nil {
				ui.Notify("Started /grill-me structured design interview.", "info")
			}
			prompt := "Start a structured /grill-me interview. Inspect relevant project files first if applicable, then ask your first focused decision question via ask_question."
			if trimmed != "" {
				prompt = fmt.Sprintf("Start a structured /grill-me design interview for: %s\n\nInspect relevant codebase files first so you only ask what cannot be answered from code, then ask your first focused question using ask_question.", trimmed)
			}
			pi.SendUserMessage(prompt, &extension.SendUserMessageOptions{DeliverAs: extension.DeliverAsFollowUp})
			return nil
		},
	})
}
