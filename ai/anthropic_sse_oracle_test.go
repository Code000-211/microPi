package ai

import "testing"

// TestAnthropicEventTypeReadsTheExactLastTopLevelMember: `event.type` after JSON.parse (anthropic-messages.ts:551-556) names the last top-level member spelled exactly "type", after unescaping, and is a type only when it is a string.
func TestAnthropicEventTypeReadsTheExactLastTopLevelMember(t *testing.T) {
	for _, test := range []struct{ data, want string }{
		{`{"type":"message_start"}`, "message_start"},
		{` { "type" : "message_stop" } `, "message_stop"},
		{`{"message":{"type":"message"},"type":"message_start"}`, "message_start"},
		{`{"delta":{"type":"text_delta"},"index":0}`, ""},
		{`{"a":["type",{"type":"x"}],"b":"\"type\"","type":"ping"}`, "ping"},
		{`{"type":"message_start","type":"message_stop"}`, "message_stop"},
		{`{"type":"message_start","type":["message_stop"]}`, ""},
		{`{"TYPE":"message_start"}`, ""},
		{`{"type":"a","Type":"message_start"}`, "a"},
		{`{"\u0074ype":"message_start"}`, "message_start"},
		{`{"type":"message\u005fstart"}`, "message_start"},
		{`{"type":7}`, ""}, {`{"type":null}`, ""}, {`{}`, ""}, {`[{"type":"x"}]`, ""}, {`"type"`, ""}, {`7`, ""},
		{`{"a":1.5e3,"b":true,"c":null,"type":"message_delta"}`, "message_delta"},
	} {
		if got := anthropicEventType(test.data); got != test.want {
			t.Errorf("anthropicEventType(%s) = %q, want %q", test.data, got, test.want)
		}
	}
}
