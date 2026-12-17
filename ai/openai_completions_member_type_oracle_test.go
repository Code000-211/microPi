package ai

import (
	"strings"
	"testing"
)

// The mistyped members whose JS result Go's types cannot hold (a count Pi stores raw or concatenates, a prompt count whose Number() is not an integer, an id
// or name stored as a non-string) still end the turn with the decode error rather than guess; they are the residual differences listed in handoffs/owner-signoff.md.
func TestOpenAICompletionsUnmodeledMistypedMembersStillEndTheTurn(t *testing.T) {
	for name, chunk := range map[string]string{
		"completion count string":   `{"usage":{"prompt_tokens":3,"completion_tokens":"1"},"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"prompt count not a number": `{"usage":{"prompt_tokens":"x","completion_tokens":1},"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"prompt count fraction":     `{"usage":{"prompt_tokens":"2.5","completion_tokens":1},"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"cached count false":        `{"usage":{"prompt_tokens":3,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":false}},"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"reasoning count string":    `{"usage":{"prompt_tokens":3,"completion_tokens":1,"reasoning_tokens":"7"},"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"id number":                 `{"id":5,"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		"tool call name number":     `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":5}}]},"finish_reason":"stop"}]}`,
		"tool call id number":       `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":7}]},"finish_reason":"stop"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			message := runOpenAICompletionsSSE(t, "data: "+chunk+"\n\ndata: [DONE]\n\n")
			if message.StopReason != StopReasonError || !strings.HasPrefix(message.ErrorMessage, "openai-completions: invalid SSE JSON: ") {
				t.Fatalf("stop %q error %q, want the decode error", message.StopReason, message.ErrorMessage)
			}
		})
	}
}
