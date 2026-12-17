package compaction

import (
	"fmt"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
)

// compaction.ts findTurnStartIndex(entries, entryIndex, startIndex) walks back from entryIndex to startIndex for the closest context-visible user-role entry, and returns -1 when none lies in that span.
func TestFindTurnStartIndexWalksBackToTheClosestUserEntry(t *testing.T) {
	b := upstreamCompactionBuilder{t: t}
	b.user("turn 1")                          // 0
	b.assistant("a1", piUsage(0, 10, 100, 0)) // 1
	b.user("turn 2")                          // 2
	b.assistant("a2", piUsage(0, 10, 200, 0)) // 3
	b.assistant("a3", piUsage(0, 10, 300, 0)) // 4
	for _, tc := range []struct {
		name                   string
		entryIndex, startIndex int
		want                   int
	}{
		{"inside the second turn", 4, 0, 2},
		{"on the user entry itself", 2, 0, 2},
		{"first turn", 1, 0, 0},
		{"start index excludes the turn start", 4, 3, -1},
		{"start index includes the turn start", 4, 2, 2},
		{"empty span", 0, 1, -1},
	} {
		if got := FindTurnStartIndex(b.entries, tc.entryIndex, tc.startIndex); got != tc.want {
			t.Errorf("%s: FindTurnStartIndex(%d, %d) = %d, want %d", tc.name, tc.entryIndex, tc.startIndex, got, tc.want)
		}
	}
}

type upstreamCompactionBuilder struct {
	t       *testing.T
	entries []codingagent.SessionEntry
}

func (b *upstreamCompactionBuilder) add(kind string, fields map[string]any) codingagent.SessionEntry {
	b.t.Helper()
	id := fmt.Sprintf("test-id-%d", len(b.entries))
	var parent *string
	if len(b.entries) > 0 {
		parent = new(b.entries[len(b.entries)-1].Base().ID)
	}
	fields["type"] = kind
	fields["id"] = id
	fields["parentId"] = parent
	fields["timestamp"] = time.Now().UTC().Format(time.RFC3339Nano)
	entry := mustSessionEntry(b.t, fields)
	b.entries = append(b.entries, entry)
	return entry
}
func piUsage(input, output, read, write int) *ai.Usage {
	return &ai.Usage{Input: input, Output: output, CacheRead: read, CacheWrite: write, TotalTokens: input + output + read + write}
}
func piUser(text string) agent.AgentMessage {
	return agent.AgentMessage{User: &agent.UserMessage{Role: "user", Content: ai.UserContentBlocks{ai.TextContent{Text: text}}, Timestamp: time.Now().UnixMilli()}}
}
func piAssistant(text string, usage *ai.Usage) agent.AgentMessage {
	if usage == nil {
		usage = piUsage(100, 50, 0, 0)
	}
	return agent.AgentMessage{Assistant: &agent.AssistantMessage{Role: "assistant", Content: []ai.AssistantContentBlock{ai.TextContent{Text: text}}, API: "anthropic-messages", Provider: "anthropic", ModelID: "claude-sonnet-4-5", Usage: usage, StopReason: ai.StopReasonStop, Timestamp: time.Now().UnixMilli()}}
}
func (b *upstreamCompactionBuilder) message(m agent.AgentMessage) codingagent.SessionEntry {
	return b.add("message", map[string]any{"message": m})
}
func (b *upstreamCompactionBuilder) user(text string) codingagent.SessionEntry {
	return b.message(piUser(text))
}
func (b *upstreamCompactionBuilder) assistant(text string, usage *ai.Usage) codingagent.SessionEntry {
	return b.message(piAssistant(text, usage))
}
func (b *upstreamCompactionBuilder) compact(summary, kept string) codingagent.SessionEntry {
	return b.add("compaction", map[string]any{"summary": summary, "firstKeptEntryId": kept, "tokensBefore": 10000})
}
