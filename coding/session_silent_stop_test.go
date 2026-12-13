package coding

import (
	"slices"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: guards the silent-stop notice: a response that stops normally with thinking only (Qwen's "silent stop" inside its thinking) must not
// end the run without a word to the model.

// fauxSilentStop is a response of thinking only that ends with a normal stop, well below the output limit.
func fauxSilentStop([]ai.Message) *ai.AssistantMessage {
	return &ai.AssistantMessage{Content: []ai.AssistantContentBlock{ai.ThinkingContent{Thinking: "Now I will write the file."}}, Provider: "faux", Model: "faux-1",
		StopReason: ai.StopReasonStop, Usage: ai.Usage{Input: 10, Output: 8, TotalTokens: 18}, Timestamp: time.Now().UnixMilli()}
}

func silentStopNotices(h *recoveryHarness) int {
	return len(customTypes(h, SilentStopMessageType))
}

func TestSilentStopTellsTheModelAndGoesOn(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{maxTokens: cutOffMaxTokens}, fauxSilentStop, fauxReply("Done.", ai.StopReasonStop, 0))
	promptHarness(t, h, "solve it")
	if got := h.provider.callCount(); got != 2 {
		t.Fatalf("model calls = %d, want 2", got)
	}
	if got := silentStopNotices(h); got != 1 {
		t.Fatalf("notices = %d, want 1", got)
	}
	for _, message := range h.session.Messages() {
		if message.Custom != nil && message.Custom["customType"] == SilentStopMessageType {
			if message.Custom["content"] != silentStopNotice || message.Custom["display"] != true {
				t.Fatalf("notice = %+v", message.Custom)
			}
		}
	}
	if last := lastAssistant(h); last == nil || last.StopReason != ai.StopReasonStop || len(last.Content) == 0 {
		t.Fatalf("last response = %+v, want the text reply", last)
	}
}

func TestSilentStopsEndTheRunAfterThreeInARow(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{maxTokens: cutOffMaxTokens},
		fauxSilentStop, fauxSilentStop, fauxSilentStop, fauxSilentStop, fauxReply("never reached", ai.StopReasonStop, 0))
	promptHarness(t, h, "solve it")
	if got := silentStopNotices(h); got != 3 {
		t.Fatalf("notices = %d, want 3", got)
	}
	if got := h.provider.callCount(); got != 4 {
		t.Fatalf("model calls = %d, want 4", got)
	}
}

// A silent stop keeps the session's thinking level: unlike a cut-off, the budget was not used up.
func TestSilentStopKeepsTheThinkingLevel(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{maxTokens: cutOffMaxTokens, reasoning: true}, fauxSilentStop, fauxReply("Done.", ai.StopReasonStop, 0))
	if err := h.session.SetThinkingLevel(ai.ThinkingMedium); err != nil {
		t.Fatal(err)
	}
	levels := recordThinkingLevels(h)
	promptHarness(t, h, "solve it")
	if got, want := levels(), []string{"medium", "medium"}; !slices.Equal(got, want) {
		t.Fatalf("levels = %v, want %v", got, want)
	}
}

// Cut-offs and silent stops in turn must still end: neither resets the other's count.
func TestAlternatingCutOffsAndSilentStopsEnd(t *testing.T) {
	h := newRecoveryHarness(t, harnessOptions{maxTokens: cutOffMaxTokens},
		fauxCutOff(false), fauxSilentStop, fauxCutOff(false), fauxSilentStop, fauxCutOff(false), fauxSilentStop,
		fauxCutOff(false), fauxSilentStop, fauxReply("never reached", ai.StopReasonStop, 0))
	promptHarness(t, h, "solve it")
	if got := h.provider.callCount(); got != 7 {
		t.Fatalf("model calls = %d, want 7 (three notices of each kind)", got)
	}
}

// A plain text answer, an empty response and a tool call are not silent stops.
func TestThinkingOnly(t *testing.T) {
	thinking := ai.ThinkingContent{Thinking: "Now I will write the file."}
	cases := []struct {
		name    string
		content []ai.AssistantContentBlock
		want    bool
	}{
		{"thinking only", []ai.AssistantContentBlock{thinking}, true},
		{"thinking and blank text", []ai.AssistantContentBlock{thinking, ai.TextContent{Text: " \n"}}, true},
		{"text answer", []ai.AssistantContentBlock{thinking, ai.TextContent{Text: "Done."}}, false},
		{"empty (left to the empty-response retry)", nil, false},
		{"blank thinking (left to the empty-response retry)", []ai.AssistantContentBlock{ai.ThinkingContent{Thinking: " "}}, false},
		{"tool call", []ai.AssistantContentBlock{thinking, ai.ToolCall{ID: "1", Name: "read"}}, false},
	}
	for _, tc := range cases {
		if got := thinkingOnly(&agent.AssistantMessage{Content: tc.content, StopReason: ai.StopReasonStop}); got != tc.want {
			t.Errorf("%s: thinkingOnly = %v, want %v", tc.name, got, tc.want)
		}
	}
}
