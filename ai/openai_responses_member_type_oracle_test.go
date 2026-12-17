package ai

import (
	"strings"
	"testing"
)

// An output item whose mistyped member Pi stores raw (a reasoning id, a function_call name, a custom tool call's members) cannot be reproduced in PiG's typed
// item, so it ends the turn with the decode error. It used to be skipped, and the stream then finished as a success without the item's block.
func TestOpenAIResponsesItemPiStoresRawEndsTheTurnWithTheDecodeError(t *testing.T) {
	event := func(data string) string { return "data: " + data + "\n\n" }
	completed := event(`{"type":"response.completed","response":{"id":"r","status":"completed","usage":{"input_tokens":3,"output_tokens":1,"total_tokens":4}}}`)
	for name, item := range map[string]string{
		"reasoning id number":           `{"type":"reasoning","id":5,"summary":[]}`,
		"function_call name number":     `{"type":"function_call","id":"fc","call_id":"c","name":5,"arguments":""}`,
		"custom_tool_call input number": `{"type":"custom_tool_call","id":"ct","call_id":"c","name":"x","input":5}`,
	} {
		t.Run(name, func(t *testing.T) {
			body := event(`{"type":"response.output_item.added","output_index":0,"item":`+item+`}`) + completed
			message, _ := runOpenAIResponsesEvents(t, body)
			if message.StopReason != StopReasonError || !strings.Contains(message.ErrorMessage, "openai-responses: invalid SSE JSON") {
				t.Fatalf("stop %q error %q; want the decode error", message.StopReason, message.ErrorMessage)
			}
		})
	}
}
