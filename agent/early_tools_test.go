package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/jsloop"
)

type earlyMockReadTool struct {
	execCount atomic.Int32
	started   chan struct{}
}

func (t *earlyMockReadTool) Name() string        { return "read" }
func (t *earlyMockReadTool) Label() string       { return "Read" }
func (t *earlyMockReadTool) Description() string { return "mock read" }
func (t *earlyMockReadTool) ExecutionMode() ToolExecutionMode {
	return ToolModeParallel
}
func (t *earlyMockReadTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{
		Name:       "read",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}
}
func (t *earlyMockReadTool) StartsEarly(json.RawMessage) bool { return true }
func (t *earlyMockReadTool) Execute(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
	t.execCount.Add(1)
	if t.started != nil {
		select {
		case <-t.started:
		default:
			close(t.started)
		}
	}
	return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
}

func TestEarlyToolExecutionStartsDuringStreamAndReusesResult(t *testing.T) {
	tool := &earlyMockReadTool{started: make(chan struct{})}
	stream := ai.NewAssistantMessageEventStream()

	var calls int
	a := mustNewAgent(AgentOptions{
		Model: &ai.Model{ID: "m"},
		Tools: []AgentTool{tool},
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			calls++
			if calls == 1 {
				return stream, nil
			}
			doneStream := ai.NewAssistantMessageEventStream()
			msg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)
			_ = doneStream.Push(ai.StartEvent{Partial: msg})
			_ = doneStream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
			doneStream.End(msg)
			return doneStream, nil
		},
	})

	go func() {
		tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})

		// Wait until speculative read starts BEFORE DoneEvent is sent.
		select {
		case <-tool.started:
		case <-time.After(2 * time.Second):
			t.Error("expected speculative read to start before DoneEvent")
		}

		final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()

	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if got := tool.execCount.Load(); got != 1 {
		t.Fatalf("expected tool.Execute to run exactly once (reused from speculative run), got %d", got)
	}
}

// earlyMockWriteTool is a sequential tool with side effects: it never starts early.
type earlyMockWriteTool struct {
	execCount atomic.Int32
	// readCountAtStart is how often the read tool had run when this tool started.
	readCountAtStart atomic.Int32
	read             *earlyMockReadTool
}

func (t *earlyMockWriteTool) Name() string                     { return "write" }
func (t *earlyMockWriteTool) Label() string                    { return "Write" }
func (t *earlyMockWriteTool) Description() string              { return "mock write" }
func (t *earlyMockWriteTool) ExecutionMode() ToolExecutionMode { return ToolModeSequential }
func (t *earlyMockWriteTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{Name: "write", Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}}}
}
func (t *earlyMockWriteTool) Execute(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
	t.execCount.Add(1)
	t.readCountAtStart.Store(t.read.execCount.Load())
	return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "written"}}}, nil
}

// runEarlyMessage streams one assistant message with calls, waits wait before ending it, and answers the follow-up request with text.
func runEarlyMessage(t *testing.T, tools []AgentTool, calls []ai.ToolCall, wait time.Duration) {
	t.Helper()
	stream := ai.NewAssistantMessageEventStream()
	var requests int
	a := mustNewAgent(AgentOptions{
		Model: &ai.Model{ID: "m"},
		Tools: tools,
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			requests++
			if requests == 1 {
				return stream, nil
			}
			doneStream := ai.NewAssistantMessageEventStream()
			msg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)
			_ = doneStream.Push(ai.StartEvent{Partial: msg})
			_ = doneStream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
			doneStream.End(msg)
			return doneStream, nil
		},
	})
	go func() {
		blocks := make([]ai.AssistantContentBlock, 0, len(calls))
		for _, c := range calls {
			blocks = append(blocks, c)
		}
		partial := agentTestAssistant(blocks, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		for i, c := range calls {
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: i, ToolCall: c, Partial: partial})
		}
		time.Sleep(wait)
		final := agentTestAssistant(blocks, ai.StopReasonToolUse)
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()
	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
}

// A read after a write in the same message must not run early: it would read what the write has not written yet.
func TestEarlyToolExecutionDoesNotRunAheadOfACallWithSideEffects(t *testing.T) {
	read := &earlyMockReadTool{}
	write := &earlyMockWriteTool{read: read}
	runEarlyMessage(t, []AgentTool{read, write}, []ai.ToolCall{
		{ID: "w1", Name: "write", Arguments: map[string]any{"path": "a.txt"}},
		{ID: "r1", Name: "read", Arguments: map[string]any{"path": "a.txt"}},
	}, 100*time.Millisecond)
	if got := write.readCountAtStart.Load(); got != 0 {
		t.Fatalf("read ran %d time(s) before the write that precedes it", got)
	}
	if read.execCount.Load() != 1 || write.execCount.Load() != 1 {
		t.Fatalf("read ran %d, write %d times, want 1 each", read.execCount.Load(), write.execCount.Load())
	}
}

// A read that leads a sequential batch starts early and its run is used: it runs once, before the write.
func TestEarlyToolExecutionLeadingReadOfASequentialBatchIsReused(t *testing.T) {
	read := &earlyMockReadTool{started: make(chan struct{})}
	write := &earlyMockWriteTool{read: read}
	runEarlyMessage(t, []AgentTool{read, write}, []ai.ToolCall{
		{ID: "r1", Name: "read", Arguments: map[string]any{"path": "a.txt"}},
		{ID: "w1", Name: "write", Arguments: map[string]any{"path": "a.txt"}},
	}, 100*time.Millisecond)
	select {
	case <-read.started:
	default:
		t.Fatal("the leading read did not run")
	}
	if got := read.execCount.Load(); got != 1 {
		t.Fatalf("read ran %d times, want 1 (the early run reused)", got)
	}
	if got := write.readCountAtStart.Load(); got != 1 {
		t.Fatalf("write started after %d reads, want 1", got)
	}
}

// earlyArgsReadTool records the arguments of each run.
type earlyArgsReadTool struct {
	earlyMockReadTool
	mu   sync.Mutex
	runs []string
}

func (t *earlyArgsReadTool) Execute(ctx context.Context, id string, args json.RawMessage, update ToolUpdateCallback) (AgentToolResult, error) {
	t.mu.Lock()
	t.runs = append(t.runs, string(args))
	t.mu.Unlock()
	res, err := t.earlyMockReadTool.Execute(ctx, id, args, update)
	res.Content = []ai.ToolResultMessageContent{ai.TextContent{Text: "read " + string(args)}}
	return res, err
}

// streamDeltaMessage streams one tool call whose arguments arrive as deltas; the provider ends the call only with the message (as
// openai-completions does), with finalArgs. It waits for started (or a timeout) before ending the message.
func streamDeltaMessage(t *testing.T, tool AgentTool, deltas []string, finalArgs map[string]any, started chan struct{}) *Agent {
	t.Helper()
	stream := ai.NewAssistantMessageEventStream()
	var requests int
	a := mustNewAgent(AgentOptions{
		Model: &ai.Model{ID: "m"},
		Tools: []AgentTool{tool},
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			requests++
			if requests == 1 {
				return stream, nil
			}
			doneStream := ai.NewAssistantMessageEventStream()
			msg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)
			_ = doneStream.Push(ai.StartEvent{Partial: msg})
			_ = doneStream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
			doneStream.End(msg)
			return doneStream, nil
		},
	})
	go func() {
		streaming := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{streaming}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallStartEvent{ContentIndex: 0, Partial: partial})
		for _, d := range deltas {
			_ = stream.Push(ai.ToolCallDeltaEvent{ContentIndex: 0, Delta: d, Partial: partial})
		}
		if started != nil {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Error("the call did not start from its streamed arguments before the message ended")
			}
		}
		final := ai.ToolCall{ID: "tc1", Name: "read", Arguments: finalArgs}
		finalMsg := agentTestAssistant([]ai.AssistantContentBlock{final}, ai.StopReasonToolUse)
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: final, Partial: finalMsg})
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: finalMsg})
		stream.End(finalMsg)
	}()
	return a
}

// µPi: a call starts once its streamed arguments form a complete object, before the provider ends it, and that run is used.
func TestEarlyToolExecutionStartsFromCompleteStreamedArguments(t *testing.T) {
	tool := &earlyArgsReadTool{earlyMockReadTool: earlyMockReadTool{started: make(chan struct{})}}
	a := streamDeltaMessage(t, tool, []string{`{"path"`, `: "a.txt"`, `}`}, map[string]any{"path": "a.txt"}, tool.started)
	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if len(tool.runs) != 1 {
		t.Fatalf("runs = %v, want one run reused", tool.runs)
	}
}

// When the final arguments differ from the streamed ones, the early run is dropped and the call runs with the final arguments.
func TestEarlyToolExecutionRunsAgainWhenTheFinalArgumentsDiffer(t *testing.T) {
	tool := &earlyArgsReadTool{earlyMockReadTool: earlyMockReadTool{started: make(chan struct{})}}
	a := streamDeltaMessage(t, tool, []string{`{"path":"a.txt"}`}, map[string]any{"path": "b.txt"}, tool.started)
	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	tr := findToolResult(t, a.Messages(), "tc1")
	var result string
	for _, c := range tr.Content {
		if text, ok := c.(ai.TextContent); ok {
			result += text.Text
		}
	}
	if !strings.Contains(result, "b.txt") {
		t.Fatalf("tool result %q, want the run with the final arguments; runs %v", result, tool.runs)
	}
}

func TestCanonicalArgsIgnoresKeyOrderAndSpacing(t *testing.T) {
	a, okA := canonicalArgs([]byte(`{"b": 1, "a": "x"}`))
	b, okB := canonicalArgs([]byte(`{"a":"x","b":1}`))
	if !okA || !okB || a != b {
		t.Fatalf("%q %v / %q %v", a, okA, b, okB)
	}
	if _, ok := canonicalArgs([]byte(`[1]`)); ok {
		t.Fatal("an array is not an argument object")
	}
}

type earlyScriptTool struct {
	name    string
	mode    ToolExecutionMode
	early   bool
	execute func(ctx context.Context, id string, args json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error)
}

func (t *earlyScriptTool) Name() string                     { return t.name }
func (t *earlyScriptTool) Label() string                    { return t.name }
func (t *earlyScriptTool) Description() string              { return t.name }
func (t *earlyScriptTool) ExecutionMode() ToolExecutionMode { return t.mode }
func (t *earlyScriptTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{
		Name:       t.name,
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}
}
func (t *earlyScriptTool) StartsEarly(json.RawMessage) bool { return t.early }
func (t *earlyScriptTool) Execute(ctx context.Context, id string, args json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error) {
	return t.execute(ctx, id, args, onUpdate)
}

func stopTextStream(text string) *ai.AssistantMessageEventStream {
	s := ai.NewAssistantMessageEventStream()
	msg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: text}}, ai.StopReasonStop)
	_ = s.Push(ai.StartEvent{Partial: msg})
	_ = s.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
	s.End(msg)
	return s
}

// µPi: guards that reusing an early-started result in executeToolCallsParallel emits
// ToolExecutionEndEvent, clears PendingToolCalls, runs AfterToolCallHooks, and
// propagates sink errors as a run failure.
func TestEarlyToolExecutionParallelEmitsEndEventAndClearsPending(t *testing.T) {
	t.Run("events_pending_and_after_hook", func(t *testing.T) {
		tool := &earlyMockReadTool{started: make(chan struct{})}
		stream := ai.NewAssistantMessageEventStream()
		rec := newEventRecorder(nil)
		var afterHookRan atomic.Int32
		var calls int
		a := mustNewAgent(AgentOptions{
			Model:   &ai.Model{ID: "m"},
			Tools:   []AgentTool{tool},
			EventCh: rec.ch,
			AfterToolCallHooks: []AfterToolCallHook{func(_ context.Context, id, name string, _ json.RawMessage, result AgentToolResult) AfterToolCallResult {
				afterHookRan.Add(1)
				return AfterToolCallResult{
					Content: []ai.ToolResultMessageContent{ai.TextContent{Text: result.Text() + ":after"}},
				}
			}},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})

		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-tool.started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()

		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		events := rec.stop()
		if got := tool.execCount.Load(); got != 1 {
			t.Fatalf("execCount = %d, want 1", got)
		}
		if got := afterHookRan.Load(); got != 1 {
			t.Fatalf("afterHookRan = %d, want 1", got)
		}
		if pending := a.PendingToolCalls(); len(pending) != 0 {
			t.Fatalf("PendingToolCalls = %v, want empty", pending)
		}
		var ends []ToolExecutionEndEvent
		var startIDs []string
		for _, ev := range events {
			switch ev := ev.(type) {
			case ToolExecutionStartEvent:
				startIDs = append(startIDs, ev.ToolCallID)
			case ToolExecutionEndEvent:
				ends = append(ends, ev)
			}
		}
		if !slices.Equal(startIDs, []string{"tc1"}) {
			t.Fatalf("ToolExecutionStartEvent IDs = %v, want [tc1]", startIDs)
		}
		if len(ends) != 1 || ends[0].ToolCallID != "tc1" || ends[0].ToolName != "read" || ends[0].DurationMs == nil || ends[0].Result.Text() != "ok:after" {
			t.Fatalf("ToolExecutionEndEvents = %+v, want one end event with DurationMs and after-hook text", ends)
		}
	})

	t.Run("sink_error_propagates", func(t *testing.T) {
		tool := &earlyMockReadTool{started: make(chan struct{})}
		stream := ai.NewAssistantMessageEventStream()
		sinkErr := errors.New("tool_execution_end sink failed")
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-tool.started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, err := RunAgentLoop(
			context.Background(),
			[]AgentMessage{userMessage("go")},
			AgentContext{Tools: []AgentTool{tool}},
			AgentLoopConfig{Model: &ai.Model{ID: "m"}, ToolExecution: ToolModeParallel},
			func(ev AgentEvent) error {
				if _, ok := ev.(ToolExecutionEndEvent); ok {
					return sinkErr
				}
				return nil
			},
			func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		)
		if !errors.Is(err, sinkErr) {
			t.Fatalf("RunAgentLoop err = %v, want %v", err, sinkErr)
		}
	})
}

// µPi: guards that early-started calls in a parallel batch route through finalizeCalledTool
// (providing ToolHookStartedFromContext) and emit ToolExecutionEndEvent through SettleGate
// while preserving source-order ToolResultMessages.
func TestEarlyToolExecutionParallelRespectsSettleGateOrdering(t *testing.T) {
	earlyDone := make(chan struct{})
	earlyTool := &earlyScriptTool{
		name: "read", mode: ToolModeParallel, early: true,
		execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
			if !StartedEarly(ctx) {
				t.Error("expected read to start early")
			}
			close(earlyDone)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "early-res"}}}, nil
		},
	}
	normalTool := &scriptTool{
		name: "other", mode: ToolModeParallel, params: map[string]any{"type": "object"},
		execute: func(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "normal-res"}}}, nil
		},
	}
	stream := ai.NewAssistantMessageEventStream()
	rec := newEventRecorder(nil)
	secondHookStarted := make(chan struct{})
	var sawHookStartForEarly atomic.Bool
	var calls int
	a := mustNewAgent(AgentOptions{
		Model:   &ai.Model{ID: "m"},
		Tools:   []AgentTool{earlyTool, normalTool},
		EventCh: rec.ch,
		AfterToolCallHooks: []AfterToolCallHook{func(ctx context.Context, id, _ string, _ json.RawMessage, _ AgentToolResult) AfterToolCallResult {
			switch id {
			case "e1":
				started := ToolHookStartedFromContext(ctx)
				if started != nil {
					sawHookStartForEarly.Store(true)
					started()
					// Verify reporting hook start lets the parallel peer's hook start concurrently.
					select {
					case <-secondHookStarted:
					case <-time.After(2 * time.Second):
						t.Error("peer call hook did not start after early call reported hook start")
					}
				}
			case "n2":
				close(secondHookStarted)
			}
			return AfterToolCallResult{}
		}},
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			calls++
			if calls == 1 {
				return stream, nil
			}
			return stopTextStream("done"), nil
		},
	})

	go func() {
		tc1 := ai.ToolCall{ID: "e1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
		tc2 := ai.ToolCall{ID: "n2", Name: "other", Arguments: map[string]any{}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc1, Partial: partial})
		<-earlyDone
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: tc2, Partial: partial})
		final := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, ai.StopReasonToolUse)
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()

	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	events := rec.stop()
	if !sawHookStartForEarly.Load() {
		t.Fatal("early-started call did not receive ToolHookStartedFromContext via finalizeCalledTool")
	}
	var endIDs, resultIDs []string
	for _, ev := range events {
		switch ev := ev.(type) {
		case ToolExecutionEndEvent:
			endIDs = append(endIDs, ev.ToolCallID)
		case MessageEndEvent:
			if ev.Message.ToolResult != nil {
				resultIDs = append(resultIDs, ev.Message.ToolResult.ToolCallID)
			}
		}
	}
	if len(endIDs) != 2 || !slices.Contains(endIDs, "e1") || !slices.Contains(endIDs, "n2") {
		t.Fatalf("ToolExecutionEndEvent IDs = %v, want e1 and n2", endIDs)
	}
	if !slices.Equal(resultIDs, []string{"e1", "n2"}) {
		t.Fatalf("ToolResultMessage order = %v, want source order [e1 n2]", resultIDs)
	}
}

// µPi: guards DeferEarlyCommit lifecycle across accepted parallel/sequential runs,
// non-early no-ops, stream errors, StopReasonLength, arg drift, blocked hooks,
// mutated-args immediate cancellation, tool errors/panics, and context aborts.
func TestEarlyToolExecutionDeferEarlyCommitLifecycle(t *testing.T) {
	// Non-early / nil guards must be no-ops.
	var nonEarlyCalled atomic.Int32
	var nilCtx context.Context
	DeferEarlyCommit(nilCtx, func(*AgentToolResult) { nonEarlyCalled.Add(1) })
	DeferEarlyCommit(context.Background(), nil)
	DeferEarlyCommit(context.Background(), func(*AgentToolResult) { nonEarlyCalled.Add(1) })
	if nonEarlyCalled.Load() != 0 {
		t.Fatal("DeferEarlyCommit ran callback on non-early context")
	}

	t.Run("accepted_parallel_mutates_result_in_fifo_order", func(t *testing.T) {
		started := make(chan struct{})
		var mu sync.Mutex
		var order []string
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				close(started)
				DeferEarlyCommit(ctx, func(res *AgentToolResult) {
					mu.Lock()
					order = append(order, "cb1")
					mu.Unlock()
					res.Content = append(res.Content, ai.TextContent{Text: "cb1"})
				})
				DeferEarlyCommit(ctx, func(res *AgentToolResult) {
					mu.Lock()
					order = append(order, "cb2")
					mu.Unlock()
					res.Content = append(res.Content, ai.TextContent{Text: "cb2"})
					res.StructuredContent = json.RawMessage(`{"committed":true}`)
				})
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "base"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		rec := newEventRecorder(nil)
		var afterSeenText string
		var afterSeenStructured string
		var calls int
		a := mustNewAgent(AgentOptions{
			Model:   &ai.Model{ID: "m"},
			Tools:   []AgentTool{tool},
			EventCh: rec.ch,
			AfterToolCallHooks: []AfterToolCallHook{func(_ context.Context, _, _ string, _ json.RawMessage, result AgentToolResult) AfterToolCallResult {
				afterSeenText = result.Text()
				afterSeenStructured = string(result.StructuredContent)
				return AfterToolCallResult{}
			}},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		events := rec.stop()
		if !slices.Equal(order, []string{"cb1", "cb2"}) {
			t.Fatalf("commit order = %v, want [cb1 cb2]", order)
		}
		if afterSeenText != "base\ncb1\ncb2" || afterSeenStructured != `{"committed":true}` {
			t.Fatalf("after hook saw text=%q structured=%q", afterSeenText, afterSeenStructured)
		}
		var endText string
		for _, ev := range events {
			if end, ok := ev.(ToolExecutionEndEvent); ok {
				endText = end.Result.Text()
			}
		}
		if endText != "base\ncb1\ncb2" {
			t.Fatalf("ToolExecutionEndEvent text = %q, want base\\ncb1\\ncb2", endText)
		}
		if got := findToolResult(t, a.Messages(), "tc1").Text(); got != "basecb1cb2" {
			t.Fatalf("ToolResultMessage text = %q, want basecb1cb2", got)
		}
	})

	t.Run("accepted_sequential_commits_before_following_tool", func(t *testing.T) {
		readStarted := make(chan struct{})
		var readExecCount atomic.Int32
		var readRanEarly atomic.Bool
		var committed atomic.Bool
		var writeSawCommitted atomic.Bool
		read := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				readExecCount.Add(1)
				if StartedEarly(ctx) {
					readRanEarly.Store(true)
					DeferEarlyCommit(ctx, func(*AgentToolResult) { committed.Store(true) })
					select {
					case <-readStarted:
					default:
						close(readStarted)
					}
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		write := &earlyScriptTool{
			name: "write", mode: ToolModeSequential, early: false,
			execute: func(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				writeSawCommitted.Store(committed.Load())
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "written"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var requests int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{read, write},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				requests++
				if requests == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			r1 := ai.ToolCall{ID: "r1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			w1 := ai.ToolCall{ID: "w1", Name: "write", Arguments: map[string]any{"path": "a.txt"}}
			blocks := []ai.AssistantContentBlock{r1, w1}
			partial := agentTestAssistant(blocks, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: r1, Partial: partial})
			select {
			case <-readStarted:
			case <-time.After(2 * time.Second):
				t.Error("leading read did not start early before DoneEvent")
			}
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: w1, Partial: partial})
			final := agentTestAssistant(blocks, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		<-producerDone
		if !readRanEarly.Load() || readExecCount.Load() != 1 {
			t.Fatalf("readRanEarly=%v readExecCount=%d, want true, 1", readRanEarly.Load(), readExecCount.Load())
		}
		if !writeSawCommitted.Load() {
			t.Fatal("sequential write ran before leading early read committed")
		}
	})

	t.Run("commit_setting_is_error_syncs_finalized_flag", func(t *testing.T) {
		started := make(chan struct{})
		var execCount atomic.Int32
		var afterSawIsError atomic.Bool
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				execCount.Add(1)
				DeferEarlyCommit(ctx, func(res *AgentToolResult) {
					res.Content = []ai.ToolResultMessageContent{ai.TextContent{Text: "commit-marked-error"}}
					res.IsError = true
				})
				close(started)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		rec := newEventRecorder(nil)
		var calls int
		a := mustNewAgent(AgentOptions{
			Model:   &ai.Model{ID: "m"},
			Tools:   []AgentTool{tool},
			EventCh: rec.ch,
			AfterToolCallHooks: []AfterToolCallHook{func(_ context.Context, _, _ string, _ json.RawMessage, result AgentToolResult) AfterToolCallResult {
				afterSawIsError.Store(result.IsError)
				return AfterToolCallResult{}
			}},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		<-producerDone
		events := rec.stop()
		if execCount.Load() != 1 {
			t.Fatalf("execCount = %d, want 1", execCount.Load())
		}
		if !afterSawIsError.Load() {
			t.Fatal("AfterToolCallHook did not see IsError=true set by DeferEarlyCommit")
		}
		var sawEnd bool
		for _, ev := range events {
			if end, ok := ev.(ToolExecutionEndEvent); ok && end.ToolCallID == "tc1" {
				sawEnd = true
				if !end.IsError || end.Result.Text() != "commit-marked-error" {
					t.Fatalf("ToolExecutionEndEvent = (isError=%v, text=%q), want (true, commit-marked-error)", end.IsError, end.Result.Text())
				}
			}
		}
		if !sawEnd {
			t.Fatal("missing ToolExecutionEndEvent for tc1")
		}
		if got := findToolResult(t, a.Messages(), "tc1"); !got.IsError || got.Text() != "commit-marked-error" {
			t.Fatalf("ToolResultMessage = (isError=%v, text=%q), want (true, commit-marked-error)", got.IsError, got.Text())
		}
	})

	t.Run("commit_panic_recovers_and_does_not_hang_settle_gate", func(t *testing.T) {
		started := make(chan struct{})
		var cb2Calls atomic.Int32
		var afterMu sync.Mutex
		afterSeen := map[string]AgentToolResult{}
		earlyTool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				DeferEarlyCommit(ctx, func(*AgentToolResult) {
					panic("commit boom")
				})
				DeferEarlyCommit(ctx, func(*AgentToolResult) {
					cb2Calls.Add(1)
				})
				close(started)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		peerTool := &scriptTool{
			name: "other", mode: ToolModeParallel, params: map[string]any{"type": "object"},
			execute: func(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "peer-ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		rec := newEventRecorder(nil)
		var calls int
		a := mustNewAgent(AgentOptions{
			Model:   &ai.Model{ID: "m"},
			Tools:   []AgentTool{earlyTool, peerTool},
			EventCh: rec.ch,
			AfterToolCallHooks: []AfterToolCallHook{func(_ context.Context, id, _ string, _ json.RawMessage, result AgentToolResult) AfterToolCallResult {
				afterMu.Lock()
				afterSeen[id] = result
				afterMu.Unlock()
				return AfterToolCallResult{}
			}},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc1 := ai.ToolCall{ID: "e1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			tc2 := ai.ToolCall{ID: "n2", Name: "other", Arguments: map[string]any{}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc1, Partial: partial})
			<-started
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: tc2, Partial: partial})
			final := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		<-producerDone
		events := rec.stop()
		if cb2Calls.Load() != 0 {
			t.Fatalf("cb2Calls = %d, want 0 (commit after panic must not run)", cb2Calls.Load())
		}
		if pending := a.PendingToolCalls(); len(pending) != 0 {
			t.Fatalf("PendingToolCalls = %v, want empty", pending)
		}
		if res, ok := afterSeen["e1"]; !ok || !res.IsError || !strings.Contains(res.Text(), "commit boom") {
			t.Fatalf("AfterToolCall(e1) = (%+v, ok=%v), want IsError=true containing commit boom", res, ok)
		}
		endByID := map[string]ToolExecutionEndEvent{}
		for _, ev := range events {
			if end, ok := ev.(ToolExecutionEndEvent); ok {
				endByID[end.ToolCallID] = end
			}
		}
		if end, ok := endByID["e1"]; !ok || !end.IsError || !strings.Contains(end.Result.Text(), "commit boom") {
			t.Fatalf("ToolExecutionEndEvent(e1) = (%+v, ok=%v), want IsError=true containing commit boom", end, ok)
		}
		if end, ok := endByID["n2"]; !ok || end.IsError || end.Result.Text() != "peer-ok" {
			t.Fatalf("ToolExecutionEndEvent(n2) = (%+v, ok=%v), want peer-ok", end, ok)
		}
		if got := findToolResult(t, a.Messages(), "e1"); !got.IsError || !strings.Contains(got.Text(), "commit boom") {
			t.Fatalf("ToolResultMessage(e1) = (isError=%v, text=%q), want error containing commit boom", got.IsError, got.Text())
		}
		if got := findToolResult(t, a.Messages(), "n2"); got.IsError || got.Text() != "peer-ok" {
			t.Fatalf("ToolResultMessage(n2) = (isError=%v, text=%q), want (false, peer-ok)", got.IsError, got.Text())
		}
	})

	t.Run("discarded_on_stream_error", func(t *testing.T) {
		started := make(chan struct{})
		var commits atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				DeferEarlyCommit(ctx, func(*AgentToolResult) { commits.Add(1) })
				close(started)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-started
			errMsg := agentTestAssistant(nil, ai.StopReasonError)
			errMsg.ErrorMessage = "upstream broke"
			_ = stream.Push(ai.ErrorEvent{Reason: ai.StopReasonError, Error: errMsg})
			stream.End(errMsg)
		}()
		_, _ = a.Send(context.Background(), "go")
		if commits.Load() != 0 {
			t.Fatalf("commits = %d, want 0 after stream error", commits.Load())
		}
	})

	t.Run("discarded_on_length_stop", func(t *testing.T) {
		started := make(chan struct{})
		var commits atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				DeferEarlyCommit(ctx, func(*AgentToolResult) { commits.Add(1) })
				close(started)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonLength)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonLength, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if commits.Load() != 0 {
			t.Fatalf("commits = %d, want 0 after StopReasonLength", commits.Load())
		}
	})

	t.Run("discarded_on_arg_change", func(t *testing.T) {
		started := make(chan struct{})
		var mu sync.Mutex
		var committedPaths []string
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				var p struct{ Path string }
				_ = json.Unmarshal(args, &p)
				if p.Path == "a.txt" {
					select {
					case <-started:
					default:
						close(started)
					}
				}
				if StartedEarly(ctx) {
					DeferEarlyCommit(ctx, func(*AgentToolResult) {
						mu.Lock()
						committedPaths = append(committedPaths, p.Path)
						mu.Unlock()
					})
				} else {
					mu.Lock()
					committedPaths = append(committedPaths, p.Path)
					mu.Unlock()
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: p.Path}}}, nil
			},
		}
		a := streamDeltaMessage(t, tool, []string{`{"path":"a.txt"}`}, map[string]any{"path": "b.txt"}, started)
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(committedPaths, []string{"b.txt"}) {
			t.Fatalf("committedPaths = %v, want [b.txt] only", committedPaths)
		}
	})

	t.Run("discarded_when_blocked_by_transparent_hook", func(t *testing.T) {
		started := make(chan struct{})
		var commits atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				DeferEarlyCommit(ctx, func(*AgentToolResult) { commits.Add(1) })
				close(started)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		rec := newEventRecorder(nil)
		var calls int
		a := mustNewAgent(AgentOptions{
			Model:   &ai.Model{ID: "m"},
			Tools:   []AgentTool{tool},
			EventCh: rec.ch,
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		a.AddReadOnlyTransparentBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
			return ToolCallHookResult{Block: true, Reason: "blocked by hook"}
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-started
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		events := rec.stop()
		if commits.Load() != 0 {
			t.Fatalf("commits = %d, want 0 when blocked", commits.Load())
		}
		var sawBlockedEnd bool
		for _, ev := range events {
			if end, ok := ev.(ToolExecutionEndEvent); ok && end.IsError && end.Result.Text() == "blocked by hook" {
				sawBlockedEnd = true
			}
		}
		if !sawBlockedEnd {
			t.Fatal("expected ToolExecutionEndEvent with blocked error")
		}
	})

	t.Run("discarded_immediately_when_mutated_by_transparent_hook", func(t *testing.T) {
		earlyStarted := make(chan struct{})
		earlyCanceled := make(chan struct{})
		var earlyCommits atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				if StartedEarly(ctx) {
					DeferEarlyCommit(ctx, func(*AgentToolResult) { earlyCommits.Add(1) })
					close(earlyStarted)
					// Never returns on its own; proves mutated args cancel immediately without waiting.
					<-ctx.Done()
					close(earlyCanceled)
					return AgentToolResult{}, ctx.Err()
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "real:" + string(args)}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		a.AddReadOnlyTransparentBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
			return ToolCallHookResult{Args: json.RawMessage(`{"path":"mutated.txt"}`)}
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "orig.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-earlyStarted
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-earlyCanceled:
		case <-time.After(2 * time.Second):
			t.Fatal("speculative run was not canceled")
		}
		if earlyCommits.Load() != 0 {
			t.Fatalf("earlyCommits = %d, want 0", earlyCommits.Load())
		}
		if got := findToolResult(t, a.Messages(), "tc1").Text(); !strings.Contains(got, "mutated.txt") {
			t.Fatalf("tool result = %q, want mutated.txt", got)
		}
	})

	for _, mode := range []string{"go_error", "is_error", "panic"} {
		t.Run("rejected_on_early_"+mode, func(t *testing.T) {
			earlyStarted := make(chan struct{})
			var earlyCommits, execCount atomic.Int32
			tool := &earlyScriptTool{
				name: "read", mode: ToolModeParallel, early: true,
				execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
					execCount.Add(1)
					if StartedEarly(ctx) {
						DeferEarlyCommit(ctx, func(*AgentToolResult) { earlyCommits.Add(1) })
						close(earlyStarted)
						switch mode {
						case "go_error":
							return AgentToolResult{}, errors.New("early boom")
						case "is_error":
							return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "early err"}}, IsError: true}, nil
						case "panic":
							panic("early panic")
						}
					}
					return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "real ok"}}}, nil
				},
			}
			stream := ai.NewAssistantMessageEventStream()
			var calls int
			a := mustNewAgent(AgentOptions{
				Model: &ai.Model{ID: "m"},
				Tools: []AgentTool{tool},
				StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
					calls++
					if calls == 1 {
						return stream, nil
					}
					return stopTextStream("done"), nil
				},
			})
			go func() {
				tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
				partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
				_ = stream.Push(ai.StartEvent{Partial: partial})
				_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
				<-earlyStarted
				final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
				stream.End(final)
			}()
			if _, err := a.Send(context.Background(), "go"); err != nil {
				t.Fatal(err)
			}
			if earlyCommits.Load() != 0 {
				t.Fatalf("earlyCommits = %d, want 0 on failed early run (%s)", earlyCommits.Load(), mode)
			}
			if execCount.Load() != 2 {
				t.Fatalf("execCount = %d, want 2 (rejected early run + clean real run)", execCount.Load())
			}
			if got := findToolResult(t, a.Messages(), "tc1"); got.IsError || got.Text() != "real ok" {
				t.Fatalf("tool result = (%q, isError=%v), want (real ok, false)", got.Text(), got.IsError)
			}
		})
	}

	t.Run("discarded_on_abort", func(t *testing.T) {
		earlyStarted := make(chan struct{})
		var earlyCommits, nonEarlyRuns, afterHooks atomic.Int32
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				if StartedEarly(ctx) {
					DeferEarlyCommit(ctx, func(*AgentToolResult) { earlyCommits.Add(1) })
					close(earlyStarted)
					<-ctx.Done()
					return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "late"}}}, nil
				}
				nonEarlyRuns.Add(1)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "unexpected"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			AfterToolCallHooks: []AfterToolCallHook{func(context.Context, string, string, json.RawMessage, AgentToolResult) AfterToolCallResult {
				afterHooks.Add(1)
				return AfterToolCallResult{}
			}},
			StreamFn: func(reqCtx context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				if err := reqCtx.Err(); err != nil {
					return nil, err
				}
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		// Cancel shortly after prepareToolCall succeeds so takeResult is actively awaiting <-spec.done.
		a.AddReadOnlyTransparentBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
			time.AfterFunc(15*time.Millisecond, cancel)
			return ToolCallHookResult{}
		})
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-earlyStarted
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, _ = a.Send(ctx, "go")
		if earlyCommits.Load() != 0 {
			t.Fatalf("earlyCommits = %d, want 0 on abort", earlyCommits.Load())
		}
		if nonEarlyRuns.Load() != 0 {
			t.Fatalf("nonEarlyRuns = %d, want 0 on abort", nonEarlyRuns.Load())
		}
		if afterHooks.Load() != 0 {
			t.Fatalf("afterHooks = %d, want 0 on abort", afterHooks.Load())
		}
		if got := findToolResult(t, a.Messages(), "tc1"); !got.IsError || got.Text() != "Operation aborted" {
			t.Fatalf("tool result = (%q, isError=%v), want (Operation aborted, true)", got.Text(), got.IsError)
		}
	})
}

// µPi: guards AddReadOnlyTransparentBeforeToolCallHook semantics: opaque hooks still
// disable early start, static and dynamic transparent hooks allow early start while
// invoking the hook once in prepareToolCall (never during streaming), combining opaque
// and transparent disables early start, and concurrent registration is race-free.
func TestEarlyToolExecutionWithReadOnlyTransparentBeforeHooks(t *testing.T) {
	runProbe := func(t *testing.T, expectEarly bool, configure func(a *Agent, opts *AgentOptions)) (startedEarly bool, execCount int32) {
		t.Helper()
		var earlyFlag atomic.Bool
		var count atomic.Int32
		started := make(chan struct{})
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				count.Add(1)
				if StartedEarly(ctx) {
					earlyFlag.Store(true)
					select {
					case <-started:
					default:
						close(started)
					}
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var calls int
		opts := AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		}
		var a *Agent
		configure(nil, &opts)
		a = mustNewAgent(opts)
		configure(a, nil)

		waitTimeout := 60 * time.Millisecond
		if expectEarly {
			waitTimeout = 2 * time.Second
		}
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-started:
			case <-time.After(waitTimeout):
			}
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		<-producerDone
		return earlyFlag.Load(), count.Load()
	}

	t.Run("opaque_AddBeforeToolCallHook_disables", func(t *testing.T) {
		early, count := runProbe(t, false, func(a *Agent, _ *AgentOptions) {
			if a != nil {
				a.AddBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
					return ToolCallHookResult{}
				})
			}
		})
		if early || count != 1 {
			t.Fatalf("early=%v count=%d, want false, 1", early, count)
		}
	})

	t.Run("opaque_AgentOptions_BeforeToolCallHooks_disables", func(t *testing.T) {
		early, count := runProbe(t, false, func(_ *Agent, opts *AgentOptions) {
			if opts != nil {
				opts.BeforeToolCallHooks = []BeforeToolCallHook{
					func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
						return ToolCallHookResult{}
					},
				}
			}
		})
		if early || count != 1 {
			t.Fatalf("early=%v count=%d, want false, 1", early, count)
		}
	})

	t.Run("opaque_Agent_BeforeToolCall_disables", func(t *testing.T) {
		early, count := runProbe(t, false, func(a *Agent, _ *AgentOptions) {
			if a != nil {
				a.BeforeToolCall = func(context.Context, BeforeToolCallContext) *BeforeToolCallResult { return nil }
			}
		})
		if early || count != 1 {
			t.Fatalf("early=%v count=%d, want false, 1", early, count)
		}
	})

	t.Run("static_transparent_hook_keeps_early_start_and_runs_once", func(t *testing.T) {
		var hookCalls atomic.Int32
		var sawHookCtx atomic.Bool
		early, count := runProbe(t, true, func(a *Agent, _ *AgentOptions) {
			if a != nil {
				a.AddReadOnlyTransparentBeforeToolCallHook(func(ctx context.Context, _, _ string, _ json.RawMessage) ToolCallHookResult {
					hookCalls.Add(1)
					if hc, ok := ToolCallHookContextFrom(ctx); ok && hc.AssistantMessage != nil {
						sawHookCtx.Store(true)
					}
					return ToolCallHookResult{}
				})
			}
		})
		if !early || count != 1 {
			t.Fatalf("early=%v count=%d, want true, 1", early, count)
		}
		if hookCalls.Load() != 1 {
			t.Fatalf("hookCalls = %d, want 1 (must not run during streaming)", hookCalls.Load())
		}
		if !sawHookCtx.Load() {
			t.Fatal("before hook did not receive ToolCallHookContext")
		}
	})

	t.Run("dynamic_predicate_toggles_per_turn", func(t *testing.T) {
		var allow atomic.Bool
		var turnEarly []bool
		var mu sync.Mutex
		started := make(chan struct{}, 2)
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				mu.Lock()
				turnEarly = append(turnEarly, StartedEarly(ctx))
				mu.Unlock()
				if StartedEarly(ctx) {
					started <- struct{}{}
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				switch calls {
				case 1:
					// Turn 1: predicate is false -> early start disabled; flip predicate true in hook for Turn 2.
					s := ai.NewAssistantMessageEventStream()
					go func() {
						tc := ai.ToolCall{ID: "t1", Name: "read", Arguments: map[string]any{"path": "1.txt"}}
						partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
						_ = s.Push(ai.StartEvent{Partial: partial})
						_ = s.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
						time.Sleep(50 * time.Millisecond)
						final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
						_ = s.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
						s.End(final)
					}()
					return s, nil
				case 2:
					// Turn 2: predicate is now true -> early start active.
					s := ai.NewAssistantMessageEventStream()
					go func() {
						tc := ai.ToolCall{ID: "t2", Name: "read", Arguments: map[string]any{"path": "2.txt"}}
						partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
						_ = s.Push(ai.StartEvent{Partial: partial})
						_ = s.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
						select {
						case <-started:
						case <-time.After(2 * time.Second):
							t.Error("turn 2 did not start early after predicate flipped true")
						}
						final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
						_ = s.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
						s.End(final)
					}()
					return s, nil
				default:
					return stopTextStream("done"), nil
				}
			},
		})
		a.AddReadOnlyTransparentBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
			allow.Store(true)
			return ToolCallHookResult{}
		}, allow.Load)

		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(turnEarly, []bool{false, true}) {
			t.Fatalf("turnEarly = %v, want [false true]", turnEarly)
		}
	})

	t.Run("combined_opaque_and_transparent_disables", func(t *testing.T) {
		early, count := runProbe(t, false, func(a *Agent, _ *AgentOptions) {
			if a != nil {
				a.AddReadOnlyTransparentBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
					return ToolCallHookResult{}
				})
				a.AddBeforeToolCallHook(func(context.Context, string, string, json.RawMessage) ToolCallHookResult {
					return ToolCallHookResult{}
				})
			}
		})
		if early || count != 1 {
			t.Fatalf("early=%v count=%d, want false, 1", early, count)
		}
	})

	t.Run("concurrent_registration_race_free", func(t *testing.T) {
		a := mustNewAgent(AgentOptions{Model: &ai.Model{ID: "m"}})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 200 {
				a.AddReadOnlyTransparentBeforeToolCallHook(
					func(context.Context, string, string, json.RawMessage) ToolCallHookResult { return ToolCallHookResult{} },
					func() bool { return true },
				)
				a.AddReadOnlyTransparentBeforeToolCallHook(nil, nil)
			}
		}()
		for range 200 {
			cfg := a.createLoopConfig(false)
			if cfg.allowEarlyStartWithBeforeHooks != nil {
				_ = cfg.allowEarlyStartWithBeforeHooks()
			}
		}
		<-done
	})
}

// µPi: guards that startLocked passes a non-nil onUpdate callback so an EarlyStarter
// calling onUpdate without checking ToolUpdatesObserved does not panic.
func TestEarlyToolExecutionAllowsOnUpdateWithoutPanic(t *testing.T) {
	started := make(chan struct{})
	var execCount atomic.Int32
	tool := &earlyScriptTool{
		name: "read", mode: ToolModeParallel, early: true,
		execute: func(ctx context.Context, _ string, _ json.RawMessage, onUpdate ToolUpdateCallback) (AgentToolResult, error) {
			execCount.Add(1)
			onUpdate(AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "progress"}}})
			if StartedEarly(ctx) {
				close(started)
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	stream := ai.NewAssistantMessageEventStream()
	var calls int
	a := mustNewAgent(AgentOptions{
		Model: &ai.Model{ID: "m"},
		Tools: []AgentTool{tool},
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			calls++
			if calls == 1 {
				return stream, nil
			}
			return stopTextStream("done"), nil
		},
	})
	go func() {
		tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
		<-started
		final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()
	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if execCount.Load() != 1 {
		t.Fatalf("execCount = %d, want 1 (early run reused without panic)", execCount.Load())
	}
	if got := findToolResult(t, a.Messages(), "tc1"); got.IsError || got.Text() != "ok" {
		t.Fatalf("tool result = (%q, isError=%v), want (ok, false)", got.Text(), got.IsError)
	}
}

// µPi: guards that observeDelta and earlierCallsStartedLocked read live provider views
// (ai.NewObservedProviderBuilder with SetManaged(true) + ResponseTurn, whose exported
// ev.Partial.Content stays frozen empty until RefreshEvent) via ObserveToolCallIdentity:
// delta-based early start fires before EndToolCall (including after leading TextContent),
// and a read at index 1 never starts early ahead of an open write at index 0.
func TestEarlyToolExecutionWithObservedProviderBuilderLiveView(t *testing.T) {
	t.Run("delta_early_start_with_live_provider_view", func(t *testing.T) {
		started := make(chan struct{})
		var execCount atomic.Int32
		var sawEarly atomic.Bool
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				execCount.Add(1)
				if StartedEarly(ctx) {
					sawEarly.Store(true)
					select {
					case <-started:
					default:
						close(started)
					}
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "read:" + string(args)}}}, nil
			},
		}
		producerDone := make(chan struct{})
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(reqCtx context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls > 1 {
					return stopTextStream("done"), nil
				}
				builder := ai.NewObservedProviderBuilder(reqCtx, ai.APIOpenAICompletions, "openai", "m")
				builder.SetManaged(true)
				go func() {
					defer close(producerDone)
					// Leading TextContent at index 0 followed by open ToolCall at index 1 with complete streamed JSON args.
					_ = builder.ResponseTurn(func() error {
						textIdx := builder.TextBlockStart()
						builder.TextBlockDelta(textIdx, "reading file")
						builder.TextBlockEnd(textIdx, "reading file", "")
						builder.ToolCallStart(ai.NewStreamToolCallDelta(0, "tc1", "read", ""))
						builder.ToolCallDelta(ai.NewStreamToolCallDelta(0, "", "", `{"path":`))
						builder.ToolCallDelta(ai.NewStreamToolCallDelta(0, "", "", `"a.txt"}`))
						return nil
					})
					// Must fire strictly before EndToolCall / Done.
					select {
					case <-started:
					case <-time.After(2 * time.Second):
						t.Error("delta early start did not fire before EndToolCall on ObservedProviderBuilder live view")
					}
					_ = builder.ResponseTurn(func() error {
						builder.Done(ai.StopReasonToolUse, nil, "")
						return nil
					})
				}()
				return builder.Stream(), nil
			},
		})
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		<-producerDone
		if !sawEarly.Load() {
			t.Fatal("expected read at index 1 to start early from streamed delta on live view")
		}
		if got := execCount.Load(); got != 1 {
			t.Fatalf("execCount = %d, want 1 (delta early run reused)", got)
		}
	})

	t.Run("write_then_read_out_of_order_end_with_live_provider_view", func(t *testing.T) {
		var readExecCount, writeExecCount, writeSawReadCount atomic.Int32
		var readSawEarly atomic.Bool
		read := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				readExecCount.Add(1)
				if StartedEarly(ctx) {
					readSawEarly.Store(true)
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "read-ok"}}}, nil
			},
		}
		write := &earlyScriptTool{
			name: "write", mode: ToolModeSequential, early: false,
			execute: func(_ context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				writeExecCount.Add(1)
				writeSawReadCount.Store(readExecCount.Load())
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "write-ok"}}}, nil
			},
		}
		sawReadEnd := make(chan struct{})
		producerDone := make(chan struct{})
		var calls int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{read, write},
			OnEvent: func(ev AgentEvent) {
				if upd, ok := ev.(MessageUpdateEvent); ok {
					if end, ok := upd.AssistantMessageEvent.(ai.ToolCallEndEvent); ok && end.ContentIndex == 1 {
						select {
						case <-sawReadEnd:
						default:
							close(sawReadEnd)
						}
					}
				}
			},
			StreamFn: func(reqCtx context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				calls++
				if calls > 1 {
					return stopTextStream("done"), nil
				}
				builder := ai.NewObservedProviderBuilder(reqCtx, ai.APIOpenAICompletions, "openai", "m")
				builder.SetManaged(true)
				go func() {
					defer close(producerDone)
					// Open write at index 0 (incomplete JSON), then complete and end read at index 1 BEFORE write ends.
					_ = builder.ResponseTurn(func() error {
						builder.ToolCallStart(ai.NewStreamToolCallDelta(0, "w1", "write", ""))
						builder.ToolCallDelta(ai.NewStreamToolCallDelta(0, "", "", `{"path":`))
						builder.ToolCallStart(ai.NewStreamToolCallDelta(1, "r1", "read", ""))
						builder.ToolCallDelta(ai.NewStreamToolCallDelta(1, "", "", `{"path":"a.txt"}`))
						builder.EndToolCall(1)
						return nil
					})
					select {
					case <-sawReadEnd:
					case <-time.After(2 * time.Second):
						t.Error("timed out waiting for ToolCallEndEvent(1)")
					}
					time.Sleep(50 * time.Millisecond)
					_ = builder.ResponseTurn(func() error {
						builder.ToolCallDelta(ai.NewStreamToolCallDelta(0, "", "", `"a.txt"}`))
						builder.Done(ai.StopReasonToolUse, nil, "")
						return nil
					})
				}()
				return builder.Stream(), nil
			},
		})
		if _, err := a.Send(context.Background(), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		<-producerDone
		if readSawEarly.Load() {
			t.Fatal("read at index 1 started early ahead of open write at index 0 on live view")
		}
		if got := writeSawReadCount.Load(); got != 0 {
			t.Fatalf("read ran %d time(s) before write at index 0", got)
		}
		if readExecCount.Load() != 1 || writeExecCount.Load() != 1 {
			t.Fatalf("read=%d write=%d, want 1 each", readExecCount.Load(), writeExecCount.Load())
		}
	})
}

// µPi: guards that defer early.cancelAll() in runTurn cancels and joins in-flight
// speculative early-tool goroutines whenever an event sink, OnMessagePersist, or
// AfterEvent fails and unwinds via panic(runFailure) (verified by TestMain leak check).
func TestEarlyToolExecutionCancelsOnRunFailureUnwind(t *testing.T) {
	newBlockingEarlyTool := func() (*earlyScriptTool, chan struct{}, chan struct{}) {
		started := make(chan struct{})
		exited := make(chan struct{})
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				defer close(exited)
				close(started)
				<-ctx.Done()
				return AgentToolResult{}, ctx.Err()
			},
		}
		return tool, started, exited
	}

	assertExited := func(t *testing.T, exited <-chan struct{}, label string) {
		t.Helper()
		select {
		case <-exited:
		default:
			t.Fatalf("%s: early tool goroutine was still running when call returned", label)
		}
	}

	t.Run("sink_fails_on_message_update_after_early_start", func(t *testing.T) {
		tool, earlyStarted, earlyExited := newBlockingEarlyTool()
		stream := ai.NewAssistantMessageEventStream()
		sinkErr := errors.New("message_update sink failed")
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-earlyStarted:
			case <-time.After(2 * time.Second):
				t.Error("early tool did not start")
				stream.End(agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse))
				return
			}
			partial2 := agentTestAssistant([]ai.AssistantContentBlock{tc, ai.TextContent{Text: "after"}}, "")
			_ = stream.Push(ai.TextStartEvent{ContentIndex: 1, Partial: partial2})
			final := agentTestAssistant([]ai.AssistantContentBlock{tc, ai.TextContent{Text: "after"}}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, err := RunAgentLoop(
			context.Background(),
			[]AgentMessage{userMessage("go")},
			AgentContext{Tools: []AgentTool{tool}},
			AgentLoopConfig{Model: &ai.Model{ID: "m"}, ToolExecution: ToolModeParallel},
			func(ev AgentEvent) error {
				if upd, ok := ev.(MessageUpdateEvent); ok {
					if _, isText := upd.AssistantMessageEvent.(ai.TextStartEvent); isText {
						return sinkErr
					}
				}
				return nil
			},
			func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		)
		<-producerDone
		if !errors.Is(err, sinkErr) {
			t.Fatalf("RunAgentLoop err = %v, want %v", err, sinkErr)
		}
		assertExited(t, earlyExited, "message_update sink failure")
	})

	t.Run("sink_fails_on_tool_execution_start_in_parallel_prepare", func(t *testing.T) {
		tool, earlyStarted, earlyExited := newBlockingEarlyTool()
		stream := ai.NewAssistantMessageEventStream()
		sinkErr := errors.New("tool_execution_start sink failed")
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-earlyStarted:
			case <-time.After(2 * time.Second):
				t.Error("early tool did not start")
			}
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, err := RunAgentLoop(
			context.Background(),
			[]AgentMessage{userMessage("go")},
			AgentContext{Tools: []AgentTool{tool}},
			AgentLoopConfig{Model: &ai.Model{ID: "m"}, ToolExecution: ToolModeParallel},
			func(ev AgentEvent) error {
				if _, ok := ev.(ToolExecutionStartEvent); ok {
					return sinkErr
				}
				return nil
			},
			func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		)
		<-producerDone
		if !errors.Is(err, sinkErr) {
			t.Fatalf("RunAgentLoop err = %v, want %v", err, sinkErr)
		}
		assertExited(t, earlyExited, "tool_execution_start sink failure")
	})

	t.Run("agent_send_on_message_persist_error", func(t *testing.T) {
		tool, earlyStarted, earlyExited := newBlockingEarlyTool()
		stream := ai.NewAssistantMessageEventStream()
		persistErr := errors.New("persist assistant failed")
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			OnMessagePersist: func(msg AgentMessage) error {
				if msg.Assistant != nil {
					return persistErr
				}
				return nil
			},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		})
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-earlyStarted:
			case <-time.After(2 * time.Second):
				t.Error("early tool did not start")
			}
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, err := a.Send(context.Background(), "go")
		<-producerDone
		if !errors.Is(err, persistErr) {
			t.Fatalf("Agent.Send err = %v, want %v", err, persistErr)
		}
		assertExited(t, earlyExited, "Agent.Send OnMessagePersist failure")
	})

	t.Run("agent_send_after_event_error_in_parallel_prepare", func(t *testing.T) {
		tool, earlyStarted, earlyExited := newBlockingEarlyTool()
		stream := ai.NewAssistantMessageEventStream()
		afterErr := errors.New("after_event failed on tool_execution_start")
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			AfterEvent: func(ev AgentEvent) error {
				if _, ok := ev.(ToolExecutionStartEvent); ok {
					return afterErr
				}
				return nil
			},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return stream, nil
			},
		})
		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-earlyStarted:
			case <-time.After(2 * time.Second):
				t.Error("early tool did not start")
			}
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		_, err := a.Send(context.Background(), "go")
		<-producerDone
		if err != nil {
			t.Fatalf("Agent.Send err = %v, want nil (handleRunFailure records AfterEvent error on Agent)", err)
		}
		if got := a.ErrorMessage(); got != afterErr.Error() {
			t.Fatalf("Agent.ErrorMessage() = %q, want %q", got, afterErr.Error())
		}
		assertExited(t, earlyExited, "Agent.Send AfterEvent failure")
	})
}

// µPi: guards jsloop.Task and jsloop.Turns boundary isolation for speculative early tool
// execution: streaming speculative runs do not end the active task or open Turns.Wait
// mid-stream, and takeResult ends the task and opens Turns.Wait right after
// tool_execution_start while awaiting a slow early tool (strictly before tool_execution_end).
func TestEarlyToolExecutionPreservesTaskAndTurnsBoundaries(t *testing.T) {
	t.Run("slow_early_batch_preserves_streaming_task_and_ends_before_waiting", func(t *testing.T) {
		early1Started := make(chan struct{})
		early2Started := make(chan struct{})
		releaseEarly := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseEarly) }) }
		defer release()

		var execCount atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, id string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				execCount.Add(1)
				if jsloop.TaskFrom(ctx) != nil {
					t.Errorf("early tool %s saw non-nil jsloop.Task", id)
				}
				if !StartedEarly(ctx) {
					t.Errorf("tool %s did not start early", id)
				}
				switch id {
				case "call-1":
					close(early1Started)
				case "call-2":
					close(early2Started)
				}
				select {
				case <-releaseEarly:
				case <-ctx.Done():
					return AgentToolResult{}, ctx.Err()
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok:" + id}}}, nil
			},
		}

		tc1 := ai.ToolCall{ID: "call-1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
		tc2 := ai.ToolCall{ID: "call-2", Name: "read", Arguments: map[string]any{"path": "b.txt"}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, ai.StopReasonPending)
		final := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, ai.StopReasonToolUse)
		turn1Stream := agentTestStream([]ai.AssistantMessageEvent{
			ai.StartEvent{Partial: agentTestAssistant(nil, ai.StopReasonPending)},
			ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc1, Partial: partial},
			ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: tc2, Partial: partial},
			ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final},
		})

		var requests int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				requests++
				if requests == 1 {
					return turn1Stream, nil
				}
				return stopTextStream("done"), nil
			},
		})

		turns := &jsloop.Turns{}
		a.SetLoopTurns(turns)
		endChain := turns.Chain()
		defer endChain()

		log := &orderLog{}
		var sawAllStarts atomic.Bool
		postStartTaskEnded := make(chan struct{})
		var endedOnce sync.Once
		task := jsloop.NewTask(func(running bool) {
			if running {
				log.add("task{")
				return
			}
			log.add("}task")
			if sawAllStarts.Load() {
				endedOnce.Do(func() { close(postStartTaskEnded) })
			}
		})

		macrotaskRan := make(chan struct{})
		a.Subscribe(func(_ context.Context, ev AgentEvent) error {
			log.add(taskEventName(ev))
			switch ev := ev.(type) {
			case MessageUpdateEvent:
				if tcEnd, ok := ev.AssistantMessageEvent.(ai.ToolCallEndEvent); ok {
					switch tcEnd.ContentIndex {
					case 0:
						turns.Macrotask(func() { close(macrotaskRan) })
						select {
						case <-early1Started:
						case <-time.After(2 * time.Second):
							t.Error("call-1 did not start early during streaming")
						}
						if !task.Running() {
							t.Error("speculative call-1 prematurely ended streaming task mid-stream")
						}
						select {
						case <-macrotaskRan:
							t.Error("speculative call-1 prematurely opened Turns.Wait mid-stream")
						default:
						}
					case 1:
						select {
						case <-early2Started:
						case <-time.After(2 * time.Second):
							t.Error("call-2 did not start early during streaming")
						}
						if !task.Running() {
							t.Error("speculative call-2 prematurely ended streaming task mid-stream")
						}
						select {
						case <-macrotaskRan:
							t.Error("speculative call-2 prematurely opened Turns.Wait mid-stream")
						default:
						}
					}
				}
			case ToolExecutionStartEvent:
				if ev.ToolCallID == "call-2" {
					sawAllStarts.Store(true)
				}
			}
			return nil
		})

		sendDone := make(chan error, 1)
		go func() {
			_, err := a.Send(jsloop.WithTask(context.Background(), task), "go")
			sendDone <- err
		}()

		// While both slow early tools are still blocked on releaseEarly, takeResult must end
		// the task and open Turns.Wait after tool_execution_start and before tool_execution_end.
		waitSignal(t, postStartTaskEnded, "task.End() in takeResult while slow early tools are still blocked")
		waitSignal(t, macrotaskRan, "Turns.Wait() in takeResult while slow early tools are still blocked")

		mid := log.list()
		wantFirstTask := []string{
			"task{", "message_start", "message_update", "message_update", "message_end",
			"tool_execution_start:call-1", "tool_execution_start:call-2", "}task",
		}
		first := slices.Index(mid, "task{")
		if first < 0 || len(mid) < first+len(wantFirstTask) || !slices.Equal(mid[first:first+len(wantFirstTask)], wantFirstTask) {
			t.Fatalf("mid-wait events and task bounds = %q, want first task %q", mid, wantFirstTask)
		}
		if slices.Contains(mid, "tool_execution_end:call-1") || slices.Contains(mid, "tool_execution_end:call-2") {
			t.Fatalf("tool_execution_end emitted before slow early tools were released: %q", mid)
		}

		release()
		if err := <-sendDone; err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if got := execCount.Load(); got != 2 {
			t.Fatalf("execCount = %d, want 2 (both early runs reused)", got)
		}
		got := log.list()
		taskEndIdx := first + len(wantFirstTask) - 1
		for _, endEv := range []string{"tool_execution_end:call-1", "tool_execution_end:call-2"} {
			if at := slices.Index(got, endEv); at <= taskEndIdx {
				t.Fatalf("%s at %d, want strictly after }task at %d: %q", endEv, at, taskEndIdx, got)
			}
		}
	})

	t.Run("rejected_early_fallback_to_execute_tool_keeps_task_and_turns_clean", func(t *testing.T) {
		started := make(chan struct{})
		var execCount atomic.Int32
		tool := &earlyScriptTool{
			name: "read", mode: ToolModeParallel, early: true,
			execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
				execCount.Add(1)
				if StartedEarly(ctx) {
					close(started)
					return AgentToolResult{}, errors.New("early speculative failure")
				}
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "real-ok"}}}, nil
			},
		}
		stream := ai.NewAssistantMessageEventStream()
		var requests int
		a := mustNewAgent(AgentOptions{
			Model: &ai.Model{ID: "m"},
			Tools: []AgentTool{tool},
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				requests++
				if requests == 1 {
					return stream, nil
				}
				return stopTextStream("done"), nil
			},
		})
		turns := &jsloop.Turns{}
		a.SetLoopTurns(turns)
		endChain := turns.Chain()
		defer endChain()

		log := &orderLog{}
		a.Subscribe(func(_ context.Context, ev AgentEvent) error {
			log.add(taskEventName(ev))
			return nil
		})
		task := jsloop.NewTask(func(running bool) {
			if running {
				log.add("task{")
				return
			}
			log.add("}task")
		})

		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "a.txt"}}
			partial := agentTestAssistant([]ai.AssistantContentBlock{tc}, "")
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Error("early tool did not start")
			}
			final := agentTestAssistant([]ai.AssistantContentBlock{tc}, ai.StopReasonToolUse)
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()

		if _, err := a.Send(jsloop.WithTask(context.Background(), task), "go"); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		<-producerDone
		if got := execCount.Load(); got != 2 {
			t.Fatalf("execCount = %d, want 2 (rejected early run + executeTool fallback)", got)
		}
		if got := findToolResult(t, a.Messages(), "tc1"); got.IsError || got.Text() != "real-ok" {
			t.Fatalf("tool result = (%q, isError=%v), want (real-ok, false)", got.Text(), got.IsError)
		}
		// Task open/close must stay strictly balanced (no duplicate }task on takeResult -> executeTool fallback).
		depth := 0
		for _, entry := range log.list() {
			switch entry {
			case "task{":
				depth++
				if depth > 1 {
					t.Fatalf("nested task{ in %q", log.list())
				}
			case "}task":
				depth--
				if depth < 0 {
					t.Fatalf("unmatched }task in %q", log.list())
				}
			}
		}
		if depth != 0 {
			t.Fatalf("unclosed task at end of run: %q", log.list())
		}
	})
}

type earlyOrderableTool struct {
	*earlyScriptTool
	queue *fakeMutationQueue
	log   *orderLog
}

func (t *earlyOrderableTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{Name: t.name, Parameters: valueSchema}
}

func (t *earlyOrderableTool) ReserveMutationOrder(args json.RawMessage) (*MutationTicket, bool) {
	id := argValue(args)
	t.log.add("reserve:" + id)
	raw := t.queue.reserve()
	return &MutationTicket{
		Wait: func() {
			raw.Wait()
			t.log.add("wait:" + id)
		},
		Release: func() {
			t.log.add("release:" + id)
			raw.Release()
		},
	}, true
}

// µPi: guards that when an early-started QueueOrderable tool is accepted via tookEarly
// in executeToolCallsParallel, its reserved MutationTicket is retired (Wait then Release)
// so following QueueOrderable tools on the same queue are never stranded.
func TestEarlyToolExecutionParallelRetiresMutationTicket(t *testing.T) {
	var log orderLog
	queue := &fakeMutationQueue{}
	earlyStarted := make(chan struct{})
	var earlyExecCount atomic.Int32

	earlyBase := &earlyScriptTool{
		name: "early_q", mode: ToolModeParallel, early: true,
		execute: func(ctx context.Context, _ string, _ json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
			earlyExecCount.Add(1)
			if StartedEarly(ctx) {
				select {
				case <-earlyStarted:
				default:
					close(earlyStarted)
				}
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "early-ok"}}}, nil
		},
	}
	// Schema with "value" property so argValue(args) extracts the call label.
	earlyTool := &earlyOrderableTool{
		earlyScriptTool: earlyBase,
		queue:           queue,
		log:             &log,
	}
	followerBase := &scriptTool{
		name: "follow_q", mode: ToolModeParallel, params: valueSchema,
		execute: func(ctx context.Context, _ string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
			ticket, ok := MutationTicketFromContext(ctx)
			if !ok {
				t.Error("follower missing MutationTicket in context")
				return AgentToolResult{}, nil
			}
			ticket.Wait()
			log.add("run:" + argValue(args))
			ticket.Release()
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "follow-ok"}}}, nil
		},
	}
	followerTool := &orderableScriptTool{scriptTool: followerBase, queue: queue, log: &log}

	stream := ai.NewAssistantMessageEventStream()
	var requests int
	a := mustNewAgent(AgentOptions{
		Model: &ai.Model{ID: "m"},
		Tools: []AgentTool{earlyTool, followerTool},
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			requests++
			if requests == 1 {
				return stream, nil
			}
			return stopTextStream("done"), nil
		},
	})
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		tc1 := ai.ToolCall{ID: "e1", Name: "early_q", Arguments: map[string]any{"value": "e1"}}
		tc2 := ai.ToolCall{ID: "q2", Name: "follow_q", Arguments: map[string]any{"value": "q2"}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc1, Partial: partial})
		select {
		case <-earlyStarted:
		case <-time.After(2 * time.Second):
			t.Error("early_q did not start early")
		}
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: tc2, Partial: partial})
		final := agentTestAssistant([]ai.AssistantContentBlock{tc1, tc2}, ai.StopReasonToolUse)
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()

	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	<-producerDone
	if got := earlyExecCount.Load(); got != 1 {
		t.Fatalf("earlyExecCount = %d, want 1 (early run reused)", got)
	}
	if got := findToolResult(t, a.Messages(), "e1").Text(); got != "early-ok" {
		t.Fatalf("e1 result = %q, want early-ok", got)
	}
	if got := findToolResult(t, a.Messages(), "q2").Text(); got != "follow-ok" {
		t.Fatalf("q2 result = %q, want follow-ok", got)
	}
	want := []string{"reserve:e1", "reserve:q2", "wait:e1", "release:e1", "run:q2"}
	if got := log.list(); !slices.Equal(got, want) {
		t.Fatalf("mutation ticket order = %v, want %v", got, want)
	}
}
