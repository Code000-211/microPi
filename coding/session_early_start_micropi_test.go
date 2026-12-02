package coding

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/factoryload"
	"github.com/MichaelKinsy/PiG/coding/extension/host/inproc"
)

type earlySessionProbeTool struct {
	mu           sync.Mutex
	execArgs     []string
	startedEarly []bool
	startedCh    chan struct{}
	onCommit     func(args string)
	commitCount  atomic.Int32
}

func (p *earlySessionProbeTool) Name() string        { return "probe_early" }
func (p *earlySessionProbeTool) Label() string       { return "ProbeEarly" }
func (p *earlySessionProbeTool) Description() string { return "early-start probe" }
func (p *earlySessionProbeTool) ExecutionMode() agent.ToolExecutionMode {
	return agent.ToolModeParallel
}
func (p *earlySessionProbeTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{
		Name:       "probe_early",
		Parameters: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
	}
}
func (p *earlySessionProbeTool) StartsEarly(json.RawMessage) bool { return true }
func (p *earlySessionProbeTool) Execute(ctx context.Context, _ string, params json.RawMessage, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	early := agent.StartedEarly(ctx)
	argStr := string(params)
	p.mu.Lock()
	p.execArgs = append(p.execArgs, argStr)
	p.startedEarly = append(p.startedEarly, early)
	p.mu.Unlock()
	if early {
		agent.DeferEarlyCommit(ctx, func(*agent.AgentToolResult) {
			p.commitCount.Add(1)
			if p.onCommit != nil {
				p.onCommit(argStr)
			}
		})
		if p.startedCh != nil {
			select {
			case p.startedCh <- struct{}{}:
			default:
			}
		}
	}
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok:" + argStr}}}, nil
}

func (p *earlySessionProbeTool) snapshot() (args []string, early []bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.execArgs), slices.Clone(p.startedEarly)
}

type earlyStreamProvider struct {
	mu       sync.Mutex
	callIdx  int
	onStream func(call int) *ai.AssistantMessageEventStream
}

func (p *earlyStreamProvider) ID() string   { return "faux-early" }
func (p *earlyStreamProvider) Close() error { return nil }
func (p *earlyStreamProvider) Stream(_ context.Context, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.callIdx++
	call := p.callIdx
	p.mu.Unlock()
	return p.onStream(call), nil
}

func streamEarlyToolCallTurn(tool *earlySessionProbeTool, callID, path string, waitForEarly bool, waitTimeout time.Duration) *ai.AssistantMessageEventStream {
	stream := ai.NewAssistantMessageEventStream()
	go func() {
		tc := ai.ToolCall{ID: callID, Name: "probe_early", Arguments: map[string]any{"path": path}}
		partial := &ai.AssistantMessage{
			Content: []ai.AssistantContentBlock{tc}, Provider: "faux-early", Model: "faux-1",
			Timestamp: time.Now().UnixMilli(),
		}
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
		if waitForEarly {
			select {
			case <-tool.startedCh:
			case <-time.After(waitTimeout):
			}
		} else {
			time.Sleep(waitTimeout)
		}
		final := &ai.AssistantMessage{
			Content: []ai.AssistantContentBlock{tc}, Provider: "faux-early", Model: "faux-1",
			StopReason: ai.StopReasonToolUse, Timestamp: time.Now().UnixMilli(),
		}
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()
	return stream
}

func streamDoneStopTurn(text string) *ai.AssistantMessageEventStream {
	msg := &ai.AssistantMessage{
		Content: []ai.AssistantContentBlock{ai.TextContent{Text: text}}, Provider: "faux-early", Model: "faux-1",
		StopReason: ai.StopReasonStop, Timestamp: time.Now().UnixMilli(),
	}
	return newSessionTestStream(ai.StartEvent{Partial: msg}, ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
}

func newEarlyStartTestSession(t *testing.T, provider ai.Provider, tool *earlySessionProbeTool, runner *inproc.Runner, beforeHooks []agent.BeforeToolCallHook) *Session {
	t.Helper()
	model := &ai.Model{
		ID: "faux-1", DisplayName: "faux-1", Provider: provider,
		ProviderMeta: ai.ProviderMetadata{ProviderID: provider.ID()},
		Capabilities: ai.ModelCapabilities{ContextWindow: 128000, MaxOutputTokens: 4096, SupportsToolUse: true},
	}
	sess, err := NewSession(newTestServices(t), SessionOptions{
		Model:            model,
		SkipBuiltinTools: true,
		Tools:            []agent.AgentTool{tool},
		Runner:           runner,
		BeforeToolCall:   beforeHooks,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	drainSessionEvents(t, sess)
	return sess
}

func loadFactoryRunner(t *testing.T, factories ...extension.ExtensionFactory) *inproc.Runner {
	t.Helper()
	dir := t.TempDir()
	runtime := extension.CreateExtensionRuntime()
	bus := extension.CreateEventBus()
	exts := make([]extension.Extension, 0, len(factories))
	for i, factory := range factories {
		loaded, err := factoryload.LoadExtensionFromFactory(factory, dir, bus, runtime, "ext-"+string(rune('a'+i))+".go")
		if err != nil {
			t.Fatal(err)
		}
		exts = append(exts, loaded)
	}
	return inproc.NewRunner(exts, dir, runtime)
}

// µPi: guards that early tool start activates in a real coding.Session with no
// extensions loaded, executes once, emits both ToolExecutionStartEvent and
// ToolExecutionEndEvent without hanging, and commits deferred side effects.
func TestSessionEarlyToolStartActiveWithNoExtensions(t *testing.T) {
	tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
	provider := &earlyStreamProvider{
		onStream: func(call int) *ai.AssistantMessageEventStream {
			if call == 1 {
				return streamEarlyToolCallTurn(tool, "tc1", "a.txt", true, 2*time.Second)
			}
			return streamDoneStopTurn("done")
		},
	}
	sess := newEarlyStartTestSession(t, provider, tool, nil, nil)
	var starts, ends atomic.Int32
	unsub := sess.Subscribe(func(ev agent.AgentEvent) {
		switch ev.(type) {
		case agent.ToolExecutionStartEvent:
			starts.Add(1)
		case agent.ToolExecutionEndEvent:
			ends.Add(1)
		}
	})
	defer unsub()

	msgs, err := sess.Send(context.Background(), "go")
	if err != nil {
		t.Fatal(err)
	}
	args, early := tool.snapshot()
	if len(args) != 1 || !slices.Equal(early, []bool{true}) {
		t.Fatalf("args=%v early=%v, want one early-started execution", args, early)
	}
	if starts.Load() != 1 || ends.Load() != 1 {
		t.Fatalf("starts=%d ends=%d, want 1 each", starts.Load(), ends.Load())
	}
	if tool.commitCount.Load() != 1 {
		t.Fatalf("commitCount = %d, want 1", tool.commitCount.Load())
	}
	if results := toolResultMessages(msgs); len(results) != 1 || results[0].IsError || !strings.Contains(results[0].Text(), "a.txt") {
		t.Fatalf("tool results = %+v", results)
	}
}

// µPi: guards that a read-only-transparent tool_call extension handler keeps early
// tool start active while running the extension handler exactly ONCE per call.
func TestSessionEarlyToolStartActiveWithReadOnlyTransparentExtension(t *testing.T) {
	tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
	var handlerCalls atomic.Int32
	runner := loadFactoryRunner(t, func(pi extension.API) error {
		extension.OnReadOnlyTransparentToolCall(pi, func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			handlerCalls.Add(1)
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	provider := &earlyStreamProvider{
		onStream: func(call int) *ai.AssistantMessageEventStream {
			if call == 1 {
				return streamEarlyToolCallTurn(tool, "tc1", "a.txt", true, 2*time.Second)
			}
			return streamDoneStopTurn("done")
		},
	}
	sess := newEarlyStartTestSession(t, provider, tool, runner, nil)
	if _, err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	args, early := tool.snapshot()
	if len(args) != 1 || !slices.Equal(early, []bool{true}) {
		t.Fatalf("args=%v early=%v, want one early execution", args, early)
	}
	if handlerCalls.Load() != 1 {
		t.Fatalf("tool_call handler ran %d times, want exactly 1", handlerCalls.Load())
	}
}

// µPi: guards that regular pi.OnToolCall, legacy Extension.Handlers["tool_call"],
// and subprocess AddJSONEventHandler("tool_call") all disable early tool start.
func TestSessionEarlyToolStartDisabledByRegularOnToolCallExtension(t *testing.T) {
	cases := []struct {
		name   string
		runner func(t *testing.T) *inproc.Runner
	}{
		{
			name: "regular_OnToolCall",
			runner: func(t *testing.T) *inproc.Runner {
				return loadFactoryRunner(t, func(pi extension.API) error {
					pi.OnToolCall(func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
						return extension.ToolCallEventResult{}, nil
					})
					return nil
				})
			},
		},
		{
			name: "legacy_Handlers",
			runner: func(t *testing.T) *inproc.Runner {
				ext := toolCallExtension(func(...any) (any, error) { return nil, nil })
				return inproc.NewRunner([]extension.Extension{ext}, t.TempDir())
			},
		},
		{
			name: "subprocess_JSON_handler",
			runner: func(t *testing.T) *inproc.Runner {
				ext := extension.Extension{Path: "/ext/sub"}
				ext.AddJSONEventHandler("tool_call", 1, func(...any) (any, error) { return nil, nil })
				return inproc.NewRunner([]extension.Extension{ext}, t.TempDir())
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
			provider := &earlyStreamProvider{
				onStream: func(call int) *ai.AssistantMessageEventStream {
					if call == 1 {
						return streamEarlyToolCallTurn(tool, "tc1", "a.txt", false, 50*time.Millisecond)
					}
					return streamDoneStopTurn("done")
				},
			}
			sess := newEarlyStartTestSession(t, provider, tool, tc.runner(t), nil)
			if _, err := sess.Send(context.Background(), "go"); err != nil {
				t.Fatal(err)
			}
			args, early := tool.snapshot()
			if len(args) != 1 || !slices.Equal(early, []bool{false}) {
				t.Fatalf("args=%v early=%v, want non-early execution", args, early)
			}
		})
	}
}

// µPi: guards that early tool start tracks ReplaceRunner swaps and handler
// unsubscription dynamically across turns.
func TestSessionEarlyToolStartFollowsReplaceRunnerAndUnsubscribe(t *testing.T) {
	tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 4)}
	var turn atomic.Int32
	provider := &earlyStreamProvider{
		onStream: func(call int) *ai.AssistantMessageEventStream {
			if call%2 == 1 {
				tNum := turn.Add(1)
				// Wait for early start on turns where it is expected (1, 3, 4); brief sleep on turn 2.
				waitForEarly := tNum != 2
				timeout := 2 * time.Second
				if !waitForEarly {
					timeout = 50 * time.Millisecond
				}
				return streamEarlyToolCallTurn(tool, "tc"+string(rune('0'+tNum)), "file", waitForEarly, timeout)
			}
			return streamDoneStopTurn("done")
		},
	}

	transparentRunner := loadFactoryRunner(t, func(pi extension.API) error {
		extension.OnReadOnlyTransparentToolCall(pi, func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	sess := newEarlyStartTestSession(t, provider, tool, transparentRunner, nil)

	// Turn 1: transparent runner -> early start active.
	if _, err := sess.Send(context.Background(), "t1"); err != nil {
		t.Fatal(err)
	}

	// Turn 2: ReplaceRunner with opaque OnToolCall -> early start disabled.
	var unsubOpaque func()
	opaqueRunner := loadFactoryRunner(t, func(pi extension.API) error {
		unsubOpaque = pi.OnToolCall(func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	sess.ReplaceRunner(opaqueRunner)
	if _, err := sess.Send(context.Background(), "t2"); err != nil {
		t.Fatal(err)
	}

	// Turn 3: unsubscribe the opaque handler -> early start re-enables immediately.
	unsubOpaque()
	if _, err := sess.Send(context.Background(), "t3"); err != nil {
		t.Fatal(err)
	}

	// Turn 4: ReplaceRunner back to nil -> early start remains active.
	sess.ReplaceRunner(nil)
	if _, err := sess.Send(context.Background(), "t4"); err != nil {
		t.Fatal(err)
	}

	_, early := tool.snapshot()
	want := []bool{true, false, true, true}
	if !slices.Equal(early, want) {
		t.Fatalf("early per turn = %v, want %v", early, want)
	}
}

// µPi: guards that caller-supplied SessionOptions.BeforeToolCall hooks remain opaque
// and disable early tool execution.
func TestSessionEarlyToolStartDisabledByCallerBeforeToolCallHook(t *testing.T) {
	tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
	provider := &earlyStreamProvider{
		onStream: func(call int) *ai.AssistantMessageEventStream {
			if call == 1 {
				return streamEarlyToolCallTurn(tool, "tc1", "a.txt", false, 50*time.Millisecond)
			}
			return streamDoneStopTurn("done")
		},
	}
	sess := newEarlyStartTestSession(t, provider, tool, nil, []agent.BeforeToolCallHook{
		func(context.Context, string, string, json.RawMessage) agent.ToolCallHookResult {
			return agent.ToolCallHookResult{}
		},
	})
	if _, err := sess.Send(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	args, early := tool.snapshot()
	if len(args) != 1 || !slices.Equal(early, []bool{false}) {
		t.Fatalf("args=%v early=%v, want non-early execution with caller BeforeToolCall hook", args, early)
	}
}

// µPi: guards that even if a read-only-transparent tool_call extension unexpectedly
// blocks or mutates arguments, the speculative early run and its deferred commits
// are discarded cleanly and the real outcome is delivered.
func TestSessionEarlyToolStartDropsSpeculativeResultWhenTransparentHookBlocksOrMutates(t *testing.T) {
	t.Run("block", func(t *testing.T) {
		tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
		runner := loadFactoryRunner(t, func(pi extension.API) error {
			extension.OnReadOnlyTransparentToolCall(pi, func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
				return extension.ToolCallEventResult{Block: true, Reason: "blocked by transparent"}, nil
			})
			return nil
		})
		provider := &earlyStreamProvider{
			onStream: func(call int) *ai.AssistantMessageEventStream {
				if call == 1 {
					return streamEarlyToolCallTurn(tool, "tc1", "orig.txt", true, 2*time.Second)
				}
				return streamDoneStopTurn("done")
			},
		}
		sess := newEarlyStartTestSession(t, provider, tool, runner, nil)
		var sawEnd atomic.Bool
		unsub := sess.Subscribe(func(ev agent.AgentEvent) {
			if end, ok := ev.(agent.ToolExecutionEndEvent); ok && end.IsError && end.Result.Text() == "blocked by transparent" {
				sawEnd.Store(true)
			}
		})
		defer unsub()

		msgs, err := sess.Send(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if tool.commitCount.Load() != 0 {
			t.Fatalf("commitCount = %d, want 0 when blocked", tool.commitCount.Load())
		}
		if !sawEnd.Load() {
			t.Fatal("missing ToolExecutionEndEvent for blocked call")
		}
		if results := toolResultMessages(msgs); len(results) != 1 || !results[0].IsError || results[0].Text() != "blocked by transparent" {
			t.Fatalf("results = %+v, want blocked error result", results)
		}
	})

	t.Run("mutate", func(t *testing.T) {
		tool := &earlySessionProbeTool{startedCh: make(chan struct{}, 2)}
		runner := loadFactoryRunner(t, func(pi extension.API) error {
			extension.OnReadOnlyTransparentToolCall(pi, func(_ context.Context, evt extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
				if custom, ok := evt.(extension.CustomToolCallEvent); ok {
					custom.Input["path"] = "rewritten.txt"
				}
				return extension.ToolCallEventResult{}, nil
			})
			return nil
		})
		provider := &earlyStreamProvider{
			onStream: func(call int) *ai.AssistantMessageEventStream {
				if call == 1 {
					return streamEarlyToolCallTurn(tool, "tc1", "orig.txt", true, 2*time.Second)
				}
				return streamDoneStopTurn("done")
			},
		}
		sess := newEarlyStartTestSession(t, provider, tool, runner, nil)
		msgs, err := sess.Send(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if tool.commitCount.Load() != 0 {
			t.Fatalf("commitCount = %d, want 0 (early orig.txt commit must be dropped)", tool.commitCount.Load())
		}
		args, early := tool.snapshot()
		if len(args) != 2 || !slices.Equal(early, []bool{true, false}) {
			t.Fatalf("args=%v early=%v, want [early orig, real rewritten]", args, early)
		}
		if results := toolResultMessages(msgs); len(results) != 1 || results[0].IsError || !strings.Contains(results[0].Text(), "rewritten.txt") {
			t.Fatalf("results = %+v, want rewritten.txt result", results)
		}
	})
}
