// Ports packages/coding-agent/src/core/cut-off-response.ts (µPi).

package coding

import (
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

// µPi: a response cut off at the output limit with no tool call did nothing, and would end the run: the model is told and goes on, up to
// maxCutOffNotices times in a row, each time thinking one level less. In Terminal-Bench 2.1, glm-5.3-flash ended 2 of its first 14 runs this
// way, after 65,536 tokens of thinking, with most of the time left.
//
// µPi: a response that ends with a normal stop inside its thinking (thinking, but no text and no tool call) also did nothing, and ended the
// run silently. Qwen 3.x models do this in a few percent of turns, at 13-23K of a 32K thinking budget. The model is told and goes on, up to
// maxSilentStopNotices times in a row, at the session's thinking level: the budget was not used up. A response with no thinking either is
// left to the empty-response retry (session_recovery.go isRetryableEmptyResponse).

// CutOffMessageType is the customType of the notice after a response cut off at the output limit with nothing done.
const CutOffMessageType = "cut-off-response"

// SilentStopMessageType is the customType of the notice after a response that stopped with thinking only.
const SilentStopMessageType = "silent-stop-response"

// cutOffNotice is the notice's text (cut-off-response.ts).
const cutOffNotice = "Your last response reached the output limit while you were still working it out, so nothing was done. Think in shorter steps: take the next concrete step now (a tool call, or write the result), and decide the rest from what it shows."

// silentStopNotice is the text of the notice after a response that stopped with thinking only.
const silentStopNotice = "Your last response ended inside your thinking, with no visible answer and no tool call, so nothing was done. Continue: take the next concrete step now (a tool call, or write the result)."

// maxCutOffNotices is how many such notices come in a row before the run ends as before.
const maxCutOffNotices = 3

// maxSilentStopNotices is how many silent-stop notices come in a row before the run ends as before.
const maxSilentStopNotices = 3

// cutOffThinkingLevels are the thinking levels a cut-off response steps down through ("off" is never chosen for the model).
var cutOffThinkingLevels = []ai.ModelThinkingLevel{ai.ThinkingMinimal, ai.ThinkingLow, ai.ThinkingMedium, ai.ThinkingHigh, ai.ThinkingXHigh, ai.ThinkingMax}

// cutOffResponses counts the responses in a row that did nothing: cut off at the output limit, or stopped with thinking only
// (cut-off-response.ts CutOffResponses).
type cutOffResponses struct {
	inARow       atomic.Int32
	silentInARow atomic.Int32
}

// reset is a new prompt: a run that ended cut off must not leave it thinking less.
func (c *cutOffResponses) reset() {
	c.inARow.Store(0)
	c.silentInARow.Store(0)
}

// thinkingLevel is level, one level less for each response in a row cut off at the output limit (not below minimal). The session's own
// level stays as it is; only the requests use this one.
func (c *cutOffResponses) thinkingLevel(level ai.ModelThinkingLevel) ai.ModelThinkingLevel {
	at := slices.Index(cutOffThinkingLevels, level)
	inARow := int(c.inARow.Load())
	if inARow == 0 || at <= 0 {
		return level
	}
	return cutOffThinkingLevels[max(0, at-inARow)]
}

// answer returns the notice to put ahead of the next request when message did nothing (cut off at the output limit, maxTokens being the
// model's, or stopped with thinking only), or nil: the run goes on with it.
func (c *cutOffResponses) answer(message *agent.AssistantMessage, maxTokens int) *agent.AgentMessage {
	if message == nil {
		return nil
	}
	switch message.StopReason {
	case ai.StopReasonLength:
		return c.answerCutOff(message, maxTokens)
	case ai.StopReasonStop:
		if message.ErrorMessage == "" && thinkingOnly(message) {
			return c.answerSilentStop()
		}
	}
	// The response did something: the counts start over. Both reset only here, so alternating cut-offs and silent stops still end.
	c.inARow.Store(0)
	c.silentInARow.Store(0)
	return nil
}

// answerCutOff handles a response stopped at the output limit.
func (c *cutOffResponses) answerCutOff(message *agent.AssistantMessage, maxTokens int) *agent.AgentMessage {
	// Only a response that did nothing but think: one cut off in its answer text ends as before (Pi's behaviour).
	for _, block := range message.Content {
		switch block := block.(type) {
		case ai.ToolCall:
			return nil
		case ai.TextContent:
			if strings.TrimSpace(block.Text) != "" {
				return nil
			}
		}
	}
	// Cut off below the output limit: the context ran out, which compact-and-retry handles.
	if maxTokens > 0 && icodingagent.IsRecoverableLength(message, maxTokens) {
		return nil
	}
	if c.inARow.Load() >= maxCutOffNotices {
		return nil
	}
	c.inARow.Add(1)
	return noticeMessage(CutOffMessageType, cutOffNotice)
}

// answerSilentStop handles a normal stop with thinking only.
func (c *cutOffResponses) answerSilentStop() *agent.AgentMessage {
	if c.silentInARow.Load() >= maxSilentStopNotices {
		return nil
	}
	c.silentInARow.Add(1)
	return noticeMessage(SilentStopMessageType, silentStopNotice)
}

// thinkingOnly reports whether message has thinking text but no visible text and no other block. Without thinking text it is an empty
// response, which the empty-response retry handles.
func thinkingOnly(message *agent.AssistantMessage) bool {
	thought := false
	for _, block := range message.Content {
		switch block := block.(type) {
		case ai.TextContent:
			if strings.TrimSpace(block.Text) != "" {
				return false
			}
		case ai.ThinkingContent:
			if strings.TrimSpace(block.Thinking) != "" {
				thought = true
			}
		default:
			return false
		}
	}
	return thought
}

func noticeMessage(customType, content string) *agent.AgentMessage {
	notice := agent.AgentMessage{Custom: map[string]any{
		"role":       agent.RoleCustom,
		"customType": customType,
		"content":    content,
		"display":    true,
		"timestamp":  time.Now().UnixMilli(),
	}}.WithOrderRecord()
	return &notice
}

// requestThinkingLevel is the session's thinking level, one level less for each response in a row cut off at the output limit
// (agent-session.ts _requestThinkingLevel).
func (s *Session) requestThinkingLevel() ai.ModelThinkingLevel {
	return s.cutOffResponses.thinkingLevel(s.agent.ThinkingLevel())
}
