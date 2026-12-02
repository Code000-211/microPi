package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/jsloop"
)

type earlyToolResult struct {
	prepared chan struct{}
	done     chan struct{}
	executed *finalizedToolCall
	err      error
	early    *earlyStartState
	// index is the call's content index, rawArgs its pre-prepare arguments in canonical form
	// (for maybeStartFromEvent), preparedArgs its post-prepare/validate canonical arguments
	// (for takeResult), runsInExtension matches executeTool's jsloop.Turns gate, cancel ends this run alone.
	index           int
	rawArgs         string
	preparedArgs    string
	preparedOK      bool
	runsInExtension bool
	cancel          context.CancelFunc
}

// canonicalArgs is the arguments' JSON re-encoded (sorted keys, no spacing), so arguments streamed, ended and stored compare equal
// whatever their byte form; ok is false for anything but a JSON object.
func canonicalArgs(raw []byte) (string, bool) {
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", false
	}
	out, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(out), true
}

// EarlyStarter is a tool whose calls may start while the assistant message is still streaming. StartsEarly is asked with a call's complete
// arguments (before PrepareArguments) and returns true only for a call without side effects, whose result may be dropped.
//
// µPi: ports microPi's EarlyToolExecution (agent-loop.ts EarlyToolCalls, agent-session.ts _earlyToolExecution).
type EarlyStarter interface {
	StartsEarly(args json.RawMessage) bool
}

// earlyToolExecutor runs the tool calls of one assistant message that may start while the message still streams. A call starts once its
// arguments are complete and every tool call before it in the message has started early; the first call that cannot start early ends early
// starts for the rest of the message, so an early run never runs ahead of a call that may have side effects. The loop uses a run in place of
// executing its call (take), in parallel and in sequential batches alike; runs it does not take are canceled and dropped.
type earlyToolExecutor struct {
	ctx    context.Context
	cancel context.CancelFunc
	tools  []AgentTool

	mu       sync.Mutex
	inflight map[string]*earlyToolResult
	// started holds the content indexes of the message's tool calls that started early; closed is set once a call could not.
	started map[int]struct{}
	closed  bool
	// streamed holds the arguments streamed so far of calls not started yet, by content index (agent-loop.ts streamedArguments).
	streamed map[int]*strings.Builder
	wg       sync.WaitGroup
}

func newEarlyToolExecutor(parent context.Context, h *loopHost) *earlyToolExecutor {
	if h == nil || h.cfg.ToolExecution == ToolModeSequential {
		return nil
	}
	hooks := h.toolCallHooks()
	// µPi: allow early start when all registered before-tool-call hooks are currently
	// read-only transparent; opaque hooks or any false predicate disable it.
	if len(hooks.before()) > 0 && (h.cfg.allowEarlyStartWithBeforeHooks == nil || !h.cfg.allowEarlyStartWithBeforeHooks()) {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	return &earlyToolExecutor{
		ctx:      ctx,
		cancel:   cancel,
		tools:    h.tools(),
		inflight: make(map[string]*earlyToolResult),
		started:  make(map[int]struct{}),
		streamed: make(map[int]*strings.Builder),
	}
}

// observeDelta follows a streamed piece of a tool call's arguments. Once they form a complete JSON object the call may start, before the
// provider ends the call: a provider such as openai-completions ends every call only when the whole message ends (agent-loop.ts
// EarlyToolCalls.observe). The end event then keeps the run if its final arguments are the same, else restarts it.
func (e *earlyToolExecutor) observeDelta(index int, partial *ai.AssistantMessage, delta string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.ctx.Err() != nil {
		return
	}
	if _, started := e.started[index]; started {
		return
	}
	buf := e.streamed[index]
	if buf == nil {
		buf = &strings.Builder{}
		e.streamed[index] = buf
	}
	buf.WriteString(delta)
	// A complete JSON object cannot be continued: these are the call's arguments, unless the provider changes them.
	if trimmed := strings.TrimRight(delta, " \t\r\n"); trimmed == "" || !strings.HasSuffix(trimmed, "}") {
		return
	}
	if partial == nil || index < 0 {
		return
	}
	// µPi: stream.ObservePublishedEvents delivers unrefreshed live views whose exported
	// Content slice is frozen at StartEvent; ObserveToolCallIdentity reads the cell's
	// current published block under its read lock with zero allocations.
	id, name, isCall, _ := partial.ObserveToolCallIdentity(index)
	if !isCall || id == "" || name == "" {
		return
	}
	raw := []byte(buf.String())
	if !json.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return
	}
	delete(e.streamed, index)
	e.startFromArgsLocked(index, partial, id, name, raw)
}

// maybeStartFromEvent follows the end of a streamed tool call: the call at content index of partial, with its complete arguments.
func (e *earlyToolExecutor) maybeStartFromEvent(index int, partial *ai.AssistantMessage, tc ai.ToolCall) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.streamed, index)
	if e.closed || e.ctx.Err() != nil {
		return
	}
	argsBytes, err := tc.ArgumentsJSON()
	if err != nil {
		e.closed = true
		return
	}
	if run, ok := e.inflight[tc.ID]; ok && run.index == index {
		// Started from its streamed arguments: kept if the final arguments are the same, else run again with them.
		if final, ok := canonicalArgs(argsBytes); ok && final == run.rawArgs {
			return
		}
		run.cancel()
		delete(e.inflight, tc.ID)
		delete(e.started, index)
	}
	e.startFromArgsLocked(index, partial, tc.ID, tc.Name, argsBytes)
}

// startFromArgsLocked starts the call at index with argsBytes when every call before it started early and its tool takes these
// arguments early; otherwise no later call of the message starts early.
func (e *earlyToolExecutor) startFromArgsLocked(index int, partial *ai.AssistantMessage, id, name string, argsBytes []byte) {
	if !e.earlierCallsStartedLocked(index, partial) || id == "" {
		e.closed = true
		return
	}
	canonical, ok := canonicalArgs(argsBytes)
	if !ok {
		e.closed = true
		return
	}
	tool := findTool(e.tools, name)
	starter, ok := tool.(EarlyStarter)
	if !ok || !starter.StartsEarly(argsBytes) {
		e.closed = true
		return
	}
	if _, exists := e.inflight[id]; exists {
		return
	}
	ext, isExt := tool.(ExtensionTool)
	runsInExtension := isExt && ext.RunsInExtension()
	e.started[index] = struct{}{}
	e.startLocked(index, canonical, runsInExtension, pendingToolCall{id: id, name: name, args: toolCallArguments(argsBytes)})
}

// earlierCallsStartedLocked reports whether every tool call before index in partial started early.
func (e *earlyToolExecutor) earlierCallsStartedLocked(index int, partial *ai.AssistantMessage) bool {
	if index < 0 {
		return false
	}
	if partial == nil {
		return len(e.started) == 0 && index == 0
	}
	// µPi: inspect published live views via ObserveToolCallIdentity so an unrefreshed
	// partial with empty exported Content cannot bypass earlier non-early calls, while
	// leading non-tool blocks (text/thinking) still return isCall == false, valid == true.
	for i := range index {
		_, _, isCall, valid := partial.ObserveToolCallIdentity(i)
		if !valid {
			return false
		}
		if isCall {
			if _, ok := e.started[i]; !ok {
				return false
			}
		}
	}
	return true
}

// earlyStartState is attached to the context of an early-started tool call.
type earlyStartState struct {
	mu      sync.Mutex
	commits []func(*AgentToolResult)
}

// earlyStartKey marks the context of a tool call started before the model's message ended (StartedEarly).
type earlyStartKey struct{}

// StartedEarly reports whether ctx is the context of a call started early. Such a run may still be dropped (its final arguments differ, the
// turn ends otherwise), so a tool keeps it cancellable: bash does not move it to the background.
func StartedEarly(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	state, _ := ctx.Value(earlyStartKey{}).(*earlyStartState)
	return state != nil
}

// DeferEarlyCommit registers fn to run if and only if an early-started tool call
// is accepted by takeResult (right before finalizing the tool result). If ctx is not
// an early-started call, DeferEarlyCommit is a no-op (callers run side effects inline).
// If the speculative early run is cancelled or discarded, fn is never called.
//
// µPi: defers session side effects (file-read tracking, checks, cat-read marking) until
// a speculative early run is actually committed into the turn.
func DeferEarlyCommit(ctx context.Context, fn func(*AgentToolResult)) {
	if ctx == nil || fn == nil {
		return
	}
	state, _ := ctx.Value(earlyStartKey{}).(*earlyStartState)
	if state == nil {
		return
	}
	state.mu.Lock()
	state.commits = append(state.commits, fn)
	state.mu.Unlock()
}

func (e *earlyToolExecutor) startLocked(index int, canonicalRaw string, runsInExtension bool, call pendingToolCall) {
	earlyState := &earlyStartState{}
	// µPi: speculative runs execute while streaming is still active; strip the run's
	// jsloop.Task here (and executeTool skips Task.End/Turns.Wait when StartedEarly(ctx))
	// so streaming task boundaries and held timers are unaffected until takeResult.
	specParent := jsloop.WithTask(e.ctx, nil)
	ctx, cancel := context.WithCancel(context.WithValue(specParent, earlyStartKey{}, earlyState))
	res := &earlyToolResult{
		prepared:        make(chan struct{}),
		done:            make(chan struct{}),
		early:           earlyState,
		index:           index,
		rawArgs:         canonicalRaw,
		runsInExtension: runsInExtension,
		cancel:          cancel,
	}
	e.inflight[call.id] = res
	e.wg.Add(1)

	go func() {
		preparedClosed := false
		closePrepared := func() {
			if !preparedClosed {
				preparedClosed = true
				close(res.prepared)
			}
		}
		defer e.wg.Done()
		defer close(res.done)
		defer closePrepared()
		defer cancel()
		// µPi: run argument preparation and schema validation without before-hooks:
		// before-hooks run once in source order during the real turn with full
		// ToolCallHookContext, and takeResult validates that post-hook prepared
		// arguments still match what Execute ran with.
		outcome := prepareToolCall(ctx, e.tools, ToolCallHooks{}, call)
		if outcome.prepared == nil {
			return
		}
		res.preparedArgs, res.preparedOK = canonicalArgs(outcome.prepared.args)
		closePrepared()
		execRes, execErr := executePreparedToolCall(ctx, *outcome.prepared, func(AgentToolResult) error { return nil }, func() bool { return false })
		if execErr != nil {
			res.err = execErr
			return
		}
		res.executed = &execRes
	}()
}

func (e *earlyToolExecutor) take(callID string) (*earlyToolResult, bool) {
	if e == nil {
		return nil, false
	}
	e.mu.Lock()
	res, ok := e.inflight[callID]
	if ok {
		delete(e.inflight, callID)
	}
	e.mu.Unlock()
	return res, ok
}

// discard cancels and drops the speculative run for callID without waiting for it to finish.
func (e *earlyToolExecutor) discard(callID string) {
	if spec, ok := e.take(callID); ok {
		spec.cancel()
	}
}

func (e *earlyToolExecutor) cancelAll() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	e.cancel()
	e.wg.Wait()
}

// takeResult waits for the early run of call and returns it, or false when the call did not start early, ran with other arguments than
// preparedArgs (the call's final post-hook arguments), was aborted, or failed. A run not used is canceled and its deferred commits are dropped.
func (e *earlyToolExecutor) takeResult(ctx context.Context, callID string, preparedArgs []byte) (finalizedToolCall, bool) {
	spec, ok := e.take(callID)
	if !ok {
		return finalizedToolCall{}, false
	}
	if ctx.Err() != nil {
		spec.cancel()
		return finalizedToolCall{}, false
	}
	// µPi: mirror executeTool's jsloop boundaries once the real turn awaits/commits
	// an early-started call: end the response/tool_execution_start task and open a
	// Turns wait while waiting for the speculative run to finish.
	if task := jsloop.TaskFrom(ctx); task != nil {
		task.End()
	}
	if !spec.runsInExtension {
		defer jsloop.TurnsFrom(ctx).Wait()()
	}
	final, ok := canonicalArgs(preparedArgs)
	if !ok {
		spec.cancel()
		return finalizedToolCall{}, false
	}
	select {
	case <-spec.prepared:
	case <-ctx.Done():
		spec.cancel()
		return finalizedToolCall{}, false
	}
	if !spec.preparedOK || final != spec.preparedArgs {
		spec.cancel()
		return finalizedToolCall{}, false
	}
	select {
	case <-spec.done:
	case <-ctx.Done():
		spec.cancel()
		return finalizedToolCall{}, false
	}
	if ctx.Err() != nil || spec.err != nil || spec.executed == nil || spec.executed.isError {
		spec.cancel()
		return finalizedToolCall{}, false
	}
	executed := *spec.executed
	spec.early.mu.Lock()
	commits := spec.early.commits
	spec.early.commits = nil
	spec.early.mu.Unlock()
	if len(commits) > 0 {
		var commitPanic any
		func() {
			defer func() {
				commitPanic = recover()
			}()
			for _, fn := range commits {
				fn(&executed.result)
			}
		}()
		if commitPanic != nil {
			executed.result = errorToolResult(thrownMessage(commitPanic))
			executed.isError = true
		} else if executed.result.IsError {
			executed.isError = true
		}
	}
	return executed, true
}
