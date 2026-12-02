package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/configroot"
	"github.com/MichaelKinsy/PiG/internal/pigdocs"
)

type printEarlyProbeTool struct {
	mu           sync.Mutex
	startedEarly []bool
	docsPresent  []bool
	startedCh    chan struct{}
	docsDir      string
}

func (p *printEarlyProbeTool) Name() string        { return "probe_ls" }
func (p *printEarlyProbeTool) Label() string       { return "ProbeLS" }
func (p *printEarlyProbeTool) Description() string { return "early-start print probe" }
func (p *printEarlyProbeTool) ExecutionMode() agent.ToolExecutionMode {
	return agent.ToolModeParallel
}
func (p *printEarlyProbeTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{
		Name:       "probe_ls",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}
}
func (p *printEarlyProbeTool) StartsEarly(json.RawMessage) bool { return true }
func (p *printEarlyProbeTool) Execute(ctx context.Context, _ string, _ json.RawMessage, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	early := agent.StartedEarly(ctx)
	var hasDocs bool
	if p.docsDir != "" {
		_, err := os.Stat(filepath.Join(p.docsDir, "README.md"))
		hasDocs = err == nil
	}
	p.mu.Lock()
	p.startedEarly = append(p.startedEarly, early)
	p.docsPresent = append(p.docsPresent, hasDocs)
	p.mu.Unlock()
	if early && p.startedCh != nil {
		select {
		case p.startedCh <- struct{}{}:
		default:
		}
	}
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "listed"}}}, nil
}

func (p *printEarlyProbeTool) snapshot() (early []bool, docs []bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.startedEarly), slices.Clone(p.docsPresent)
}

type printEarlyStreamProvider struct {
	mu       sync.Mutex
	calls    int
	onStream func(call int) *ai.AssistantMessageEventStream
}

func (p *printEarlyStreamProvider) ID() string   { return "faux-print-early" }
func (p *printEarlyStreamProvider) Close() error { return nil }
func (p *printEarlyStreamProvider) Stream(_ context.Context, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	return p.onStream(call), nil
}

func pushPrintEarlyToolTurn(tool *printEarlyProbeTool, callID string, waitForEarly bool) *ai.AssistantMessageEventStream {
	stream := ai.NewAssistantMessageEventStream()
	go func() {
		tc := ai.ToolCall{ID: callID, Name: "probe_ls", Arguments: map[string]any{"path": "."}}
		partial := &ai.AssistantMessage{
			Content: []ai.AssistantContentBlock{tc}, Provider: "faux-print-early", Model: "faux-1",
			Timestamp: time.Now().UnixMilli(),
		}
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
		if waitForEarly {
			select {
			case <-tool.startedCh:
			case <-time.After(2 * time.Second):
			}
		} else {
			time.Sleep(50 * time.Millisecond)
		}
		final := &ai.AssistantMessage{
			Content: []ai.AssistantContentBlock{tc}, Provider: "faux-print-early", Model: "faux-1",
			StopReason: ai.StopReasonToolUse, Timestamp: time.Now().UnixMilli(),
		}
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()
	return stream
}

func pushPrintDoneTurn(text string) *ai.AssistantMessageEventStream {
	stream := ai.NewAssistantMessageEventStream()
	msg := &ai.AssistantMessage{
		Content: []ai.AssistantContentBlock{ai.TextContent{Text: text}}, Provider: "faux-print-early", Model: "faux-1",
		StopReason: ai.StopReasonStop, Timestamp: time.Now().UnixMilli(),
	}
	_ = stream.Push(ai.StartEvent{Partial: msg})
	_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
	stream.End(msg)
	return stream
}

// µPi: guards that print mode (both text and json) activates early tool start when
// the docs bundle is already synced on disk, executes once, and emits tool_execution_end
// in json mode without hanging.
func TestPrintModeEarlyToolStartActiveWhenDocsAlreadySynced(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PIG_HOME", home)
	t.Cleanup(func() {
		configroot.SetDocsWriter(nil)
		configroot.SetDocsPresent(true)
		writeDocsBundle()
		releaseDocsLeases()
	})
	if err := pigdocs.EnsureSynced(codingagent.ConfigRoot()); err != nil {
		t.Fatal(err)
	}
	prepareDocsBundle()
	if docsBundlePending() {
		t.Fatal("docsBundlePending() = true after EnsureSynced")
	}

	for _, mode := range []string{"text", "json"} {
		t.Run(mode, func(t *testing.T) {
			tool := &printEarlyProbeTool{startedCh: make(chan struct{}, 2)}
			provider := &printEarlyStreamProvider{
				onStream: func(call int) *ai.AssistantMessageEventStream {
					if call == 1 {
						return pushPrintEarlyToolTurn(tool, "tc1", true)
					}
					return pushPrintDoneTurn("all done")
				},
			}
			host := printModeTestHost(t, provider, tool)
			res := runPrintModeForTest(t, host, printModeOptions{Mode: mode, InitialMessage: "go"})
			if res.err != nil || res.stderr != "" {
				t.Fatalf("print mode failed: err=%v stderr=%q", res.err, res.stderr)
			}
			early, _ := tool.snapshot()
			if !slices.Equal(early, []bool{true}) {
				t.Fatalf("startedEarly = %v, want [true]", early)
			}
			if mode == "text" {
				if res.stdout != "all done\n" {
					t.Fatalf("stdout = %q, want %q", res.stdout, "all done\n")
				}
			} else {
				var sawEnd bool
				scanner := bufio.NewScanner(strings.NewReader(res.stdout))
				for scanner.Scan() {
					var ev struct {
						Type       string `json:"type"`
						ToolCallID string `json:"toolCallId"`
					}
					if json.Unmarshal(scanner.Bytes(), &ev) == nil && ev.Type == "tool_execution_end" && ev.ToolCallID == "tc1" {
						sawEnd = true
					}
				}
				if !sawEnd {
					t.Fatalf("json output missing tool_execution_end for tc1:\n%s", res.stdout)
				}
			}
		})
	}
}

// µPi: guards that when prepareDocsBundle defers writing docs on a fresh home, Turn 1
// runs writeDocsBundleBeforeToolCall before the tool executes (so the tool sees docs/)
// and clears docsBundlePending(), enabling early tool start automatically on Turn 2.
func TestPrintModeDocsPendingDefersEarlyStartOnTurn1AndEnablesOnTurn2(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PIG_HOME", home)
	t.Cleanup(func() {
		configroot.SetDocsWriter(nil)
		configroot.SetDocsPresent(true)
		writeDocsBundle()
		releaseDocsLeases()
	})
	prepareDocsBundle()
	if !docsBundlePending() {
		t.Fatal("expected docsBundlePending() = true on fresh PIG_HOME")
	}

	tool := &printEarlyProbeTool{
		startedCh: make(chan struct{}, 2),
		docsDir:   pigdocs.DocsDir(codingagent.ConfigRoot()),
	}
	provider := &printEarlyStreamProvider{
		onStream: func(call int) *ai.AssistantMessageEventStream {
			switch call {
			case 1:
				return pushPrintEarlyToolTurn(tool, "tc1", false)
			case 2:
				return pushPrintEarlyToolTurn(tool, "tc2", true)
			default:
				return pushPrintDoneTurn("finished")
			}
		},
	}
	host := printModeTestHost(t, provider, tool)
	res := runPrintModeForTest(t, host, printModeOptions{Mode: "text", InitialMessage: "go"})
	if res.err != nil || res.stderr != "" || res.stdout != "finished\n" {
		t.Fatalf("print mode result = (%q, %q, %v)", res.stdout, res.stderr, res.err)
	}
	if docsBundlePending() {
		t.Fatal("docsBundlePending() remained true after Turn 1 tool call")
	}
	early, docs := tool.snapshot()
	if !slices.Equal(early, []bool{false, true}) {
		t.Fatalf("startedEarly = %v, want [false true] (Turn 1 materializes docs, Turn 2 runs early)", early)
	}
	if !slices.Equal(docs, []bool{true, true}) {
		t.Fatalf("docsPresent = %v, want [true true] (both turns see materialized docs bundle)", docs)
	}
}
