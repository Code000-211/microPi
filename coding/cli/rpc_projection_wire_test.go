package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestRPCMessageUpdateTerminalProjectionKeepsExistingBytes(t *testing.T) {
	message := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, Usage: ai.Usage{Reasoning: new(3)}}
	for _, event := range []ai.AssistantMessageEvent{ai.DoneEvent{Reason: ai.StopReasonStop, Message: message}, ai.ErrorEvent{Reason: ai.StopReasonError, Error: message}} {
		before, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		after, err := json.Marshal(rpcAssistantEventFields(event))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("terminal projection changed existing bytes: %s -> %s, %v", before, after, err)
		}
	}
}

func TestRPCMessageUpdateRetainedTerminalEncodingErrors(t *testing.T) {
	message := agent.AgentMessage{Assistant: &agent.AssistantMessage{Role: agent.RoleAssistant}}
	for _, event := range []ai.AssistantMessageEvent{
		ai.ToolCallEndEvent{ToolCall: ai.ToolCall{Arguments: ai.JsonObject{"bad": make(chan int)}}},
		ai.DoneEvent{Reason: ai.StopReasonStop, Message: &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ToolCall{Arguments: ai.JsonObject{"bad": make(chan int)}}}}},
	} {
		if _, err := rpcMessageUpdate(agent.MessageUpdateEvent{Message: message, AssistantMessageEvent: event}); err == nil || !strings.Contains(err.Error(), "marshal message_update assistant event") {
			t.Fatalf("retained non-JSON data lost its encoding error: %v", err)
		}
	}
	var absent *ai.TextDeltaEvent
	if _, err := rpcMessageUpdate(agent.MessageUpdateEvent{Message: message, AssistantMessageEvent: absent}); err == nil {
		t.Fatal("typed nil event became a valid wire record")
	}
}
