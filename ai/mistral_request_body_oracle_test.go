//go:build !pig_strip_mistral_conversations

package ai

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Pi sends JSON.stringify(toMistralWirePayload(payload)) (mistral-conversations.ts:312): the payload's members in the order buildChatPayload creates them
// (model, stream, messages, tools, temperature, maxTokens, toolChoice, ..., :519-532), messages and chunks in toChatMessages' order (:794-890), and each SDK
// property renamed by remapMistralProperty, which puts a new snake_case member last (:433-437). Pi's stream and PiG's post to the same server; the bodies must
// be identical.
func TestMistralTypedWirePayloadMatchesTheGeneralLowering(t *testing.T) {
	text, temperature, maxTokens, prefix := "t", 0.5, 9, false
	request := mistralRequest{Model: "m", Stream: true, Messages: []mistralMessage{
		{Role: "system", Content: "s"},
		{Role: "user", Content: []mistralContentChunk{{Type: "text", Text: &text}, {Type: "image_url", ImageURL: "data:x"}}},
		{Role: "assistant", Prefix: &prefix, Content: []mistralContentChunk{{Type: "thinking", Thinking: []mistralTextChunk{{Type: "text", Text: "hm"}}}},
			ToolCalls: []mistralToolCallMsg{{ID: "abc123456", Type: "function", Function: mistralToolCallFnMsg{Name: "n", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "abc123456", Name: "n", Content: []mistralContentChunk{{Type: "text", Text: &text}}},
	}, Tools: []mistralTool{{Type: "function", Function: mistralToolFn{Name: "n", Description: "d", Parameters: map[string]any{"type": "object"}}}},
		Temperature: &temperature, MaxTokens: &maxTokens, ToolChoice: "any", PromptMode: "reasoning", ReasoningEffort: "high", PromptCacheKey: "s1"}
	typed, err := toMistralWirePayload(request)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := marshalRequestBody(request)
	if err != nil {
		t.Fatal(err)
	}
	general, err := toMistralWirePayload(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	if string(typed) != string(general) {
		t.Fatalf("typed lowering\n got: %s\nwant: %s", typed, general)
	}
	// A member added to mistralRequest must be set here, so that a wire() that drops it fails the comparison.
	fields := reflect.ValueOf(request)
	for i := range fields.NumField() {
		if fields.Field(i).IsZero() {
			t.Fatalf("mistralRequest.%s is not set", fields.Type().Field(i).Name)
		}
	}
}
