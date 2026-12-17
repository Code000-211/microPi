package extension

import (
	"encoding/json"
	"strings"
	"testing"
)

// runner.ts:1443-1452 builds `{...trigger, type, get systemPrompt() {...}, systemPromptOptions}`; V8 defines the accessor of a literal that spreads after its data properties, so
// Object.keys and JSON.stringify of the event under real Pi (Node 24, 2026-10-15) read messageType, prompt, images, type, systemPromptOptions, systemPrompt.
// Pi PR #10739: a user run's event carries messageType "user", prompt and images; a custom run's event carries messageType "custom" and the message and no prompt.
func TestBeforeAgentStartEventWireShape(t *testing.T) {
	user, err := json.Marshal(BeforeAgentStartEvent{Type: "before_agent_start", Prompt: "hi", SystemPrompt: NewSystemPrompt(func() (string, error) { return "sp", nil })})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(user), `{"messageType":"user","prompt":"hi","type":"before_agent_start","systemPromptOptions":`; !strings.HasPrefix(got, want) {
		t.Errorf("user event = %s", got)
	}
	custom, err := json.Marshal(BeforeAgentStartEvent{Type: "before_agent_start", MessageType: BeforeAgentStartCustom, Message: &CustomMessage{CustomType: "wake", Content: "x", Display: true, Timestamp: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(custom), `{"messageType":"custom","message":{"role":"custom","customType":"wake","content":"x","display":true,"timestamp":5},"type":"before_agent_start","systemPromptOptions":`; !strings.HasPrefix(got, want) {
		t.Errorf("custom event = %s", got)
	}
	// agent-session.ts:2133 starts the run with images: currentImages, so a prompt sent with images: [] shows them as [].
	empty, err := json.Marshal(BeforeAgentStartEvent{Type: "before_agent_start", Prompt: "hi", Images: []ImageContent{}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(empty), `{"messageType":"user","prompt":"hi","images":[],"type":"before_agent_start",`; !strings.HasPrefix(got, want) {
		t.Errorf("user event with no images = %s", got)
	}
}
