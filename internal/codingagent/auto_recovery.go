package codingagent

// Ports packages/coding-agent/src/core/agent-session.ts (_isRetryableError and the overflow and length classifiers it applies).

// Auto-recovery classifiers for agent messages. They apply pi-ai's
// isContextOverflow, isRecoverableLength, and isRetryableAssistantError
// (ai/overflow.go, ai/assistant_retry.go), as upstream agent-session.ts does.

import (
	"os"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// IsContextOverflow reports whether an assistant message represents a context
// overflow. It is pi-ai's isContextOverflow (ai.IsContextOverflow).
func IsContextOverflow(msg *agent.AssistantMessage, contextWindow int) bool {
	return msg != nil && ai.IsContextOverflow(msg.LLMMessage(), contextWindow)
}

// IsRecoverableLength reports whether a provider stopped for length before
// reaching the model's original output limit. The limit must be the model
// value before request-time context clamping. It is pi-ai's
// isRecoverableLength (ai.IsRecoverableLength).
func IsRecoverableLength(msg *agent.AssistantMessage, desiredMaxOutput int) bool {
	return msg != nil && ai.IsRecoverableLength(msg.LLMMessage(), desiredMaxOutput)
}

// IsRetryableError reports whether an assistant message is a transient
// provider or transport error worth retrying. A context overflow is not
// retryable: compaction handles it. Mirrors upstream
// AgentSession._isRetryableError, which applies pi-ai's isContextOverflow and
// isRetryableAssistantError.
func IsRetryableError(msg *agent.AssistantMessage, contextWindow int) bool {
	if msg == nil {
		return false
	}
	message := msg.LLMMessage()
	return !ai.IsContextOverflow(message, contextWindow) && ai.IsRetryableAssistantError(message)
}

// µPi: RetryEmptyResponseEnabled reports whether silent empty non-error assistant
// responses (StopReasonStop with no text, thinking, or tool calls) should be retried.
// Disable via MICROPI_RETRY_EMPTY_RESPONSE=0 or PI_RETRY_EMPTY_RESPONSE=0.
func RetryEmptyResponseEnabled() bool {
	return os.Getenv("MICROPI_RETRY_EMPTY_RESPONSE") != "0" && os.Getenv("PI_RETRY_EMPTY_RESPONSE") != "0"
}

// µPi: IsEmptyAssistantResponse reports whether msg is a non-error StopReasonStop
// assistant turn that produced no visible text, no thinking, and no tool calls.
// Inspired by deepseek-harness EMPTY_RESPONSE retry handling.
func IsEmptyAssistantResponse(msg *agent.AssistantMessage) bool {
	if msg == nil || msg.StopReason != ai.StopReasonStop || msg.ErrorMessage != "" {
		return false
	}
	for _, block := range msg.Content {
		switch b := block.(type) {
		case ai.TextContent:
			if strings.TrimSpace(b.Text) != "" {
				return false
			}
		case ai.ThinkingContent:
			if strings.TrimSpace(b.Thinking) != "" {
				return false
			}
		default:
			// Tool calls, images, or any other non-text block count as non-empty.
			return false
		}
	}
	return true
}
