package codingagent

import (
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
)

// µPi: optional collapsible Working/Worked block grouping consecutive tool calls
// (and optionally thinking-only assistant blocks) in a turn (issue #83).

func (m *InteractiveMode) collapseToolCallsEnabled() bool {
	if m.opts.SettingsManager != nil {
		return m.opts.SettingsManager.GetCollapseToolCalls()
	}
	return m.opts.Settings.GetCollapseToolCalls()
}

func (m *InteractiveMode) collapseThinkingEnabled() bool {
	if m.opts.SettingsManager != nil {
		return m.opts.SettingsManager.GetCollapseThinking()
	}
	return m.opts.Settings.GetCollapseThinking()
}

func (m *InteractiveMode) ensureWorkingGroup() *tui.WorkingGroupComponent {
	if m.workingGroup == nil {
		m.workingGroup = tui.NewWorkingGroupComponent(m.toolsExpanded)
		m.appendToChat(m.workingGroup)
	}
	return m.workingGroup
}

func (m *InteractiveMode) appendToolCard(toolName string, comp tui.Component) {
	if !m.collapseToolCallsEnabled() {
		m.appendToChat(comp)
		return
	}
	m.ensureWorkingGroup().AddTool(toolName, comp)
}

func (m *InteractiveMode) handleWorkingGroupMessageEnd(block *tui.AssistantMessageComponent, msg *agent.AssistantMessage) {
	if !m.collapseToolCallsEnabled() || block == nil || msg == nil {
		return
	}
	hasThinking := false
	hasText := false
	hasToolCall := false
	var scratch [8]ai.AssistantContentProjection
	blocks, _, _ := msg.ObserveProjection(scratch[:0])
	for _, c := range blocks {
		switch c.Kind {
		case "thinking":
			if strings.TrimSpace(c.Thinking) != "" {
				hasThinking = true
			}
		case "text":
			if strings.TrimSpace(c.Text) != "" {
				hasText = true
			}
		case "toolCall":
			hasToolCall = true
		}
	}
	// When collapseThinking is enabled and the message has thinking without a final standalone reply,
	// move it from the top-level chat into the active Working/Worked group.
	if m.collapseThinkingEnabled() && hasThinking && (!hasText || hasToolCall) {
		m.chatContainer.Remove(block)
		m.ensureWorkingGroup().AddThinking(block)
		return
	}
	// A final text reply without tool calls seals the current Working/Worked block.
	if hasText && !hasToolCall {
		m.finishWorkingGroup()
	}
}

func (m *InteractiveMode) finishWorkingGroup() {
	if m.workingGroup != nil {
		m.workingGroup.Finish(time.Now())
		m.workingGroup = nil
	}
}
