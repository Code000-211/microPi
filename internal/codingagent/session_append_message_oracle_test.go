package codingagent

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
)

// TestAppendMessageMapFormWrapsThePiMembers: a bashExecution or custom message in agent.AgentMessage's map form (what the agent loop
// delivers) lands on the typed members' path, and an unsupported SessionMessage is rejected rather than stored as an empty entry.
func TestAppendMessageMapFormWrapsThePiMembers(t *testing.T) {
	session := NewSession("append-map", t.TempDir())
	bashID, err := session.AppendMessage(agent.AgentMessage{Custom: map[string]any{"role": "bashExecution", "command": "pwd", "output": "/\n", "cancelled": false, "truncated": false, "timestamp": float64(5)}})
	if err != nil {
		t.Fatal(err)
	}
	typedID, err := session.AppendMessage(BashExecutionMessage{Command: "pwd", Output: "/\n", Timestamp: 5})
	if err != nil {
		t.Fatal(err)
	}
	entries := session.GetEntries()
	if len(entries) != 2 || entries[0].Base().ID != bashID || entries[1].Base().ID != typedID {
		t.Fatalf("entries=%+v", entries)
	}
	var first, second map[string]any
	if err := json.Unmarshal(entries[0].Raw(), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(entries[1].Raw(), &second); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first["message"], second["message"]) || first["type"] != "message" {
		t.Fatalf("map form stored %v, typed form stored %v", first, second)
	}
	if _, err := session.AppendMessage(nil); err == nil {
		t.Fatal("a nil message was stored")
	}
}
