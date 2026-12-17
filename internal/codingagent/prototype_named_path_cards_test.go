package codingagent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// A path whose lowercased extension is constructor or __proto__ is a file with no known language: the write card and the expanded read card are the cards
// themselves, with plain text, as for any other unknown extension. TestCardsOfAPathNamedLikeAnObjectPrototypeMemberAgainstPi compares them with Pi.
func TestReadAndWriteCardsOfAPathNamedLikeAnObjectPrototypeMemberAreTheCardsThemselves(t *testing.T) {
	for _, path := range []string{"out.constructor", "x.__proto__", "a/b/c.constructor", "Constructor.CONSTRUCTOR", ".constructor", "constructor", "out.toString", "out.valueOf", "out.constructor.ts", "out.unknownext", "out.ts"} {
		quoted, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		withContent := func(content string) json.RawMessage {
			return json.RawMessage(`{"path":` + string(quoted) + `,"content":` + content + `}`)
		}
		// The call fallback of tool-execution.ts draws the arguments as key=value pairs.
		argument := "path=" + string(quoted)

		write := toolComponentRaw(t, "write", "w-"+path, withContent(`"const x = 1;\n"`), nil)
		write.card.SetArgsComplete()
		if rows := write.plain(120); strings.Contains(rows, argument) || !strings.Contains(rows, "const x = 1;") {
			t.Errorf("write %q, complete: want the write card with its content\n%s", path, rows)
		}

		empty := toolComponentRaw(t, "write", "e-"+path, withContent(`""`), nil)
		empty.card.SetArgsComplete()
		if rows := empty.plain(120); strings.Contains(rows, argument) {
			t.Errorf("write %q, complete, empty content: drew the call fallback\n%s", path, rows)
		}

		streaming := toolComponentRaw(t, "write", "s-"+path, withContent(`""`), nil)
		if rows := streaming.plain(120); strings.Contains(rows, argument) {
			t.Errorf("write %q, streaming: drew the call fallback\n%s", path, rows)
		}

		// Content that is no string is the invalid-argument text.
		invalid := toolComponentRaw(t, "write", "i-"+path, withContent(`5`), nil)
		invalid.card.SetArgsComplete()
		if rows := invalid.plain(120); strings.Contains(rows, argument) || !strings.Contains(rows, "[invalid content arg - expected string]") {
			t.Errorf("write %q, number content: want the invalid-argument text\n%s", path, rows)
		}

		// The read card has a blank row between its header and the output; the result fallback has none.
		read := toolComponentRaw(t, "read", "r-"+path, json.RawMessage(`{"path":`+string(quoted)+`}`), nil)
		read.update(agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "alpha\n\tbeta\n"}}}, false)
		read.card.SetExpanded(true)
		rows := strings.Split(read.plain(120), "\n")
		header := slices.IndexFunc(rows, func(row string) bool { return strings.Contains(row, "read ") })
		if header < 0 || header+2 >= len(rows) || strings.TrimSpace(rows[header+1]) != "" || strings.TrimSpace(rows[header+2]) != "alpha" {
			t.Errorf("read %q, expanded: want a blank row then the output under the header\n%s", path, strings.Join(rows, "\n"))
		}

		failed := toolComponentRaw(t, "read", "f-"+path, json.RawMessage(`{"path":`+string(quoted)+`}`), nil)
		failed.update(agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ENOENT: no such file"}}, IsError: true}, false)
		failed.card.SetExpanded(true)
		rows = strings.Split(failed.plain(120), "\n")
		header = slices.IndexFunc(rows, func(row string) bool { return strings.Contains(row, "read ") })
		if header < 0 || header+2 >= len(rows) || strings.TrimSpace(rows[header+1]) != "" || !strings.Contains(rows[header+2], "ENOENT") {
			t.Errorf("read %q, error: want a blank row then the error text\n%s", path, strings.Join(rows, "\n"))
		}
	}
}
