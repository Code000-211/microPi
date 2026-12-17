//go:build integration

// session_wire_parity_test.go: validates the decoder for the session
// JSONL wire format pig writes to disk.
//
// TestSessionMessageContentShape exercises the sessionEntry/sessionMessage
// decoder directly: Pi's ai/types.ts allows strings for system/user
// content, but assistant and toolResult content must be arrays. The
// decoder must enforce that shape for every row, not only the first.

package integration

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// sessionEntry is the minimal JSONL row shape pig writes.
type sessionEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  *string         `json:"parentId,omitempty"`
	Timestamp string          `json:"timestamp"`
	Version   *int            `json:"version,omitempty"` // session header only
	Message   *sessionMessage `json:"message,omitempty"` // message rows
}

type sessionMessage struct {
	Role     string                     `json:"role"`
	Content  json.RawMessage            `json:"content"`
	Sections map[string]json.RawMessage `json:"sections,omitempty"`
}

func (m *sessionMessage) UnmarshalJSON(data []byte) error {
	type wireMessage sessionMessage
	var decoded wireMessage
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	// System/user text is a union; assistant/toolResult content is always an
	// array (packages/ai/src/types.ts). Validate every row, not only the first.
	switch decoded.Role {
	case "system", "user", "assistant", "toolResult":
		content := strings.TrimSpace(string(decoded.Content))
		if (decoded.Role == "system" || decoded.Role == "user") && strings.HasPrefix(content, `"`) {
			var text string
			if err := json.Unmarshal(decoded.Content, &text); err != nil {
				return fmt.Errorf("%s content: %w", decoded.Role, err)
			}
		} else {
			var blocks []map[string]any
			if err := json.Unmarshal(decoded.Content, &blocks); err != nil {
				return fmt.Errorf("%s content must be an array: %w", decoded.Role, err)
			}
			if blocks == nil {
				return fmt.Errorf("%s content must be an array, not null", decoded.Role)
			}
		}
	}
	*m = sessionMessage(decoded)
	return nil
}

func TestSessionMessageContentShape(t *testing.T) {
	// Pi's ai/types.ts allows strings for system/user content, but assistant
	// and toolResult content must be arrays. Validate the decoder used to read
	// pig session files, including messages beyond the first assistant.
	for _, role := range []string{"system", "user", "assistant", "toolResult"} {
		for _, tc := range []struct {
			name    string
			content string
			array   bool
			text    bool
		}{
			{name: "text", content: `"42"`, text: true},
			{name: "object", content: `{"type":"text","text":"42"}`},
			{name: "null", content: `null`},
			{name: "missing"},
			{name: "empty-array", content: `[]`, array: true},
			{name: "text-array", content: `[{"type":"text","text":"42"}]`, array: true},
		} {
			t.Run(role+"/"+tc.name, func(t *testing.T) {
				message := `{"type":"message","message":{"role":"` + role + `"`
				if tc.content != "" {
					message += `,"content":` + tc.content
				}
				message += `}}`
				var row sessionEntry
				err := json.Unmarshal([]byte(message), &row)
				wantValid := tc.array || tc.text && (role == "system" || role == "user")
				if (err == nil) != wantValid {
					t.Fatalf("decode %s: error = %v, want valid = %v", message, err, wantValid)
				}
			})
		}
	}
}
