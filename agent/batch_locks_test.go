package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

type batchLockTestTool struct {
	name      string
	mode      ToolExecutionMode
	write     bool
	isDir     bool
	failLock  bool
	early     bool
	execFn    func(ctx context.Context, id string, args json.RawMessage) (AgentToolResult, error)
	accessFn  func(ctx context.Context, args json.RawMessage) (FileLockAccess, bool)
	schemaRaw map[string]any
}

func (t *batchLockTestTool) Name() string        { return t.name }
func (t *batchLockTestTool) Label() string       { return t.name }
func (t *batchLockTestTool) Description() string { return t.name }
func (t *batchLockTestTool) ExecutionMode() ToolExecutionMode {
	if t.mode != "" {
		return t.mode
	}
	return ToolModeParallel
}

func (t *batchLockTestTool) Schema() ai.ToolSchema {
	params := t.schemaRaw
	if params == nil {
		params = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string"},
				"content": map[string]any{"type": "string"},
				"tag":     map[string]any{"type": "string"},
			},
		}
	}
	return ai.ToolSchema{Name: t.name, Parameters: params}
}

func (t *batchLockTestTool) FileLockAccess(ctx context.Context, args json.RawMessage) (FileLockAccess, bool) {
	if t.accessFn != nil {
		return t.accessFn(ctx, args)
	}
	if t.failLock {
		return FileLockAccess{}, false
	}
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &p); err != nil || p.Path == "" {
		return FileLockAccess{}, false
	}
	return FileLockAccess{Path: p.Path, Write: t.write, IsDir: t.isDir}, true
}

func (t *batchLockTestTool) StartsEarly(json.RawMessage) bool { return t.early }

func (t *batchLockTestTool) Execute(ctx context.Context, id string, args json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
	if t.execFn != nil {
		return t.execFn(ctx, id, args)
	}
	return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
}

func runBatchToolCalls(t *testing.T, tools []AgentTool, mode ToolExecutionMode, calls []ai.ToolCall) ([]AgentMessage, error) {
	t.Helper()
	var turn int
	a := mustNewAgent(AgentOptions{
		Model:         &ai.Model{ID: "m"},
		Tools:         tools,
		ToolExecution: mode,
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			turn++
			stream := ai.NewAssistantMessageEventStream()
			if turn == 1 {
				blocks := make([]ai.AssistantContentBlock, len(calls))
				for i, tc := range calls {
					blocks[i] = tc
				}
				msg := agentTestAssistant(blocks, ai.StopReasonToolUse)
				_ = stream.Push(ai.StartEvent{Partial: msg})
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: msg})
				stream.End(msg)
				return stream, nil
			}
			msg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)
			_ = stream.Push(ai.StartEvent{Partial: msg})
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
			stream.End(msg)
			return stream, nil
		},
	})
	return a.Send(context.Background(), "go")
}

// µPi: guards per-file mutex concurrency — disjoint-file writes run concurrently via barrier synchronization.
func TestBatchLockDisjointFilesRunConcurrently(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "a.go")
	pathB := filepath.Join(dir, "b.go")

	bothEntered := make(chan struct{})
	var entered atomic.Int32
	editTool := &batchLockTestTool{
		name:  "edit",
		write: true,
		execFn: func(_ context.Context, _ string, _ json.RawMessage) (AgentToolResult, error) {
			if entered.Add(1) == 2 {
				close(bothEntered)
			}
			select {
			case <-bothEntered:
			case <-time.After(2 * time.Second):
				return AgentToolResult{}, errors.New("disjoint edits did not run concurrently")
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "edited"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "c1", Name: "edit", Arguments: map[string]any{"path": pathA}},
		{ID: "c2", Name: "edit", Arguments: map[string]any{"path": pathB}},
	}
	msgs, err := runBatchToolCalls(t, []AgentTool{editTool}, ToolModeParallel, calls)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("tool call %s failed: %+v", m.ToolResult.ToolCallID, m.ToolResult.Content)
		}
	}
}

// µPi: guards strict source-order serialization for same-file write -> edit -> read with zero overlap.
func TestBatchLockSameFileWriteEditReadStrictSourceOrder(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "same.go")

	var mu sync.Mutex
	var events []string
	var active atomic.Int32
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	makeStep := func(name string, write bool) *batchLockTestTool {
		return &batchLockTestTool{
			name:  name,
			write: write,
			execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
				if cur := active.Add(1); cur != 1 {
					return AgentToolResult{}, fmt.Errorf("overlap detected on same file during %s (%s): active=%d", name, id, cur)
				}
				record("start:" + name + ":" + id)
				time.Sleep(15 * time.Millisecond)
				record("end:" + name + ":" + id)
				active.Add(-1)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: name}}}, nil
			},
		}
	}

	tools := []AgentTool{
		makeStep("write", true),
		makeStep("edit", true),
		makeStep("read", false),
	}
	calls := []ai.ToolCall{
		{ID: "1", Name: "write", Arguments: map[string]any{"path": target}},
		{ID: "2", Name: "edit", Arguments: map[string]any{"path": target}},
		{ID: "3", Name: "read", Arguments: map[string]any{"path": target}},
	}

	msgs, err := runBatchToolCalls(t, tools, ToolModeParallel, calls)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("unexpected tool error: %+v", m.ToolResult.Content)
		}
	}

	want := []string{
		"start:write:1", "end:write:1",
		"start:edit:2", "end:edit:2",
		"start:read:3", "end:read:3",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

// µPi: guards concurrent readers on the same file while serializing an intervening write.
func TestBatchLockMultipleReadersSameFileConcurrent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "shared.go")

	beforeBarrier := make(chan struct{})
	var beforeCount atomic.Int32
	afterBarrier := make(chan struct{})
	var afterCount atomic.Int32
	var writeStarted atomic.Bool
	var writeDone atomic.Bool

	readTool := &batchLockTestTool{
		name:  "read",
		write: false,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			switch id {
			case "r1", "r2":
				if writeStarted.Load() {
					return AgentToolResult{}, errors.New("write started before earlier readers finished")
				}
				if beforeCount.Add(1) == 2 {
					close(beforeBarrier)
				}
				select {
				case <-beforeBarrier:
				case <-time.After(2 * time.Second):
					return AgentToolResult{}, errors.New("earlier readers did not run concurrently")
				}
			case "r3", "r4":
				if !writeDone.Load() {
					return AgentToolResult{}, errors.New("later reader started before earlier write finished")
				}
				if afterCount.Add(1) == 2 {
					close(afterBarrier)
				}
				select {
				case <-afterBarrier:
				case <-time.After(2 * time.Second):
					return AgentToolResult{}, errors.New("later readers did not run concurrently")
				}
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, _ string, _ json.RawMessage) (AgentToolResult, error) {
			writeStarted.Store(true)
			if beforeCount.Load() != 2 {
				return AgentToolResult{}, errors.New("write ran before both earlier readers completed")
			}
			time.Sleep(10 * time.Millisecond)
			writeDone.Store(true)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "r1", Name: "read", Arguments: map[string]any{"path": target}},
		{ID: "r2", Name: "read", Arguments: map[string]any{"path": target}},
		{ID: "w1", Name: "write", Arguments: map[string]any{"path": target}},
		{ID: "r3", Name: "read", Arguments: map[string]any{"path": target}},
		{ID: "r4", Name: "read", Arguments: map[string]any{"path": target}},
	}
	msgs, err := runBatchToolCalls(t, []AgentTool{readTool, writeTool}, ToolModeParallel, calls)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("tool %s failed: %+v", m.ToolResult.ToolCallID, m.ToolResult.Content)
		}
	}
}

// µPi: guards directory-level read/write conflict ordering (write(dir/a.go) -> grep/find/ls(dir) -> write(dir/b.go))
// while allowing a write in a sibling directory to run concurrently.
func TestBatchLockDirectoryConflictsInSourceOrder(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "pkg")
	siblingDir := filepath.Join(dir, "other")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var events []string
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			record("start:write:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:write:" + id)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	makeDirReader := func(name string) *batchLockTestTool {
		return &batchLockTestTool{
			name:  name,
			write: false,
			isDir: true,
			execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
				record("start:" + name + ":" + id)
				time.Sleep(15 * time.Millisecond)
				record("end:" + name + ":" + id)
				return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
			},
		}
	}

	tools := []AgentTool{writeTool, makeDirReader("grep"), makeDirReader("find"), makeDirReader("ls")}
	calls := []ai.ToolCall{
		{ID: "w1", Name: "write", Arguments: map[string]any{"path": filepath.Join(subDir, "a.go")}},
		{ID: "g1", Name: "grep", Arguments: map[string]any{"path": subDir}},
		{ID: "f1", Name: "find", Arguments: map[string]any{"path": subDir}},
		{ID: "l1", Name: "ls", Arguments: map[string]any{"path": subDir}},
		{ID: "w2", Name: "write", Arguments: map[string]any{"path": filepath.Join(subDir, "b.go")}},
	}
	msgs, err := runBatchToolCalls(t, tools, ToolModeParallel, calls)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("tool %s failed: %+v", m.ToolResult.ToolCallID, m.ToolResult.Content)
		}
	}

	idx := func(ev string) int {
		i := slices.Index(events, ev)
		if i < 0 {
			t.Fatalf("missing event %q in %v", ev, events)
		}
		return i
	}
	// w1 must finish before grep, find, and ls start; all three must finish before w2 starts.
	w1End := idx("end:write:w1")
	w2Start := idx("start:write:w2")
	for _, reader := range []string{"grep:g1", "find:f1", "ls:l1"} {
		if idx("start:"+reader) < w1End {
			t.Fatalf("%s started before w1 ended: %v", reader, events)
		}
		if idx("end:"+reader) > w2Start {
			t.Fatalf("%s ended after w2 started: %v", reader, events)
		}
	}

	// Verify a write in a sibling directory does NOT conflict with grep(subDir).
	var s batchLockScheduler
	s.register(context.Background(), writeTool, json.RawMessage(fmt.Sprintf(`{"path":%q}`, filepath.Join(siblingDir, "c.go"))))
	s.register(context.Background(), makeDirReader("grep"), json.RawMessage(fmt.Sprintf(`{"path":%q}`, subDir)))
	if tickets := s.build(); tickets != nil {
		t.Fatalf("expected no lock tickets for sibling directory write vs grep, got %+v", tickets)
	}
}

// µPi: guards that bash (ToolModeSequential) acts as a full sequential barrier between edits.
func TestBatchLockBashSequentialBarrierBetweenEdits(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var events []string
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	editTool := &batchLockTestTool{
		name:  "edit",
		mode:  ToolModeParallel,
		write: true,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			record("start:edit:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:edit:" + id)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	bashTool := &batchLockTestTool{
		name: "bash",
		mode: ToolModeSequential,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			record("start:bash:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:bash:" + id)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "e1", Name: "edit", Arguments: map[string]any{"path": filepath.Join(dir, "a.go")}},
		{ID: "b1", Name: "bash", Arguments: map[string]any{"path": "ignored"}},
		{ID: "e2", Name: "edit", Arguments: map[string]any{"path": filepath.Join(dir, "b.go")}},
	}
	if _, err := runBatchToolCalls(t, []AgentTool{editTool, bashTool}, ToolModeParallel, calls); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	want := []string{
		"start:edit:e1", "end:edit:e1",
		"start:bash:b1", "end:bash:b1",
		"start:edit:e2", "end:edit:e2",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

// µPi: guards symlink aliasing — both existing symlinked files and non-existent files under symlinked parent dirs serialize.
func TestBatchLockSymlinkAliasingSerializes(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "target.go")
	if err := os.WriteFile(realFile, []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "linkdir")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	linkFile := filepath.Join(dir, "link_target.go")
	if err := os.Symlink(realFile, linkFile); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	var mu sync.Mutex
	var events []string
	var active atomic.Int32
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			if cur := active.Add(1); cur != 1 {
				return AgentToolResult{}, fmt.Errorf("symlink write overlap on %s: active=%d", id, cur)
			}
			record("start:write:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:write:" + id)
			active.Add(-1)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	readTool := &batchLockTestTool{
		name:  "read",
		write: false,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			if cur := active.Add(1); cur != 1 {
				return AgentToolResult{}, fmt.Errorf("symlink read overlap on %s: active=%d", id, cur)
			}
			record("start:read:" + id)
			time.Sleep(10 * time.Millisecond)
			record("end:read:" + id)
			active.Add(-1)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	// Case 1: existing symlinked file vs real file.
	calls := []ai.ToolCall{
		{ID: "1", Name: "write", Arguments: map[string]any{"path": linkFile}},
		{ID: "2", Name: "read", Arguments: map[string]any{"path": realFile}},
	}
	msgs, err := runBatchToolCalls(t, []AgentTool{writeTool, readTool}, ToolModeParallel, calls)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("tool %s failed: %+v", m.ToolResult.ToolCallID, m.ToolResult.Content)
		}
	}
	want := []string{"start:write:1", "end:write:1", "start:read:2", "end:read:2"}
	if !slices.Equal(events, want) {
		t.Fatalf("existing symlink events = %v, want %v", events, want)
	}

	// Case 2: non-existent nested file under symlinked parent dir vs real parent dir.
	events = nil
	newViaLink := filepath.Join(linkDir, "nested", "new.go")
	newViaReal := filepath.Join(realDir, "nested", "new.go")
	calls2 := []ai.ToolCall{
		{ID: "3", Name: "write", Arguments: map[string]any{"path": newViaLink}},
		{ID: "4", Name: "read", Arguments: map[string]any{"path": newViaReal}},
	}
	msgs, err = runBatchToolCalls(t, []AgentTool{writeTool, readTool}, ToolModeParallel, calls2)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	for _, m := range msgs {
		if m.ToolResult != nil && m.ToolResult.IsError {
			t.Fatalf("tool %s failed: %+v", m.ToolResult.ToolCallID, m.ToolResult.Content)
		}
	}
	want2 := []string{"start:write:3", "end:write:3", "start:read:4", "end:read:4"}
	if !slices.Equal(events, want2) {
		t.Fatalf("non-existent under symlink parent events = %v, want %v", events, want2)
	}
}

// µPi: guards safe barrier fallback when a FileLockParticipant returns ok=false.
func TestBatchLockFallbackBarrierWhenParticipantReturnsFalse(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var events []string
	record := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			record("start:write:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:write:" + id)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	unknownTool := &batchLockTestTool{
		name:     "unknown_path_writer",
		write:    true,
		failLock: true,
		execFn: func(_ context.Context, id string, _ json.RawMessage) (AgentToolResult, error) {
			record("start:barrier:" + id)
			time.Sleep(15 * time.Millisecond)
			record("end:barrier:" + id)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "w1", Name: "write", Arguments: map[string]any{"path": filepath.Join(dir, "a.go")}},
		{ID: "u1", Name: "unknown_path_writer", Arguments: map[string]any{}},
		{ID: "w2", Name: "write", Arguments: map[string]any{"path": filepath.Join(dir, "b.go")}},
	}
	if _, err := runBatchToolCalls(t, []AgentTool{writeTool, unknownTool}, ToolModeParallel, calls); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	want := []string{
		"start:write:w1", "end:write:w1",
		"start:barrier:u1", "end:barrier:u1",
		"start:write:w2", "end:write:w2",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

// µPi: guards that context cancellation while waiting on a batch lock returns promptly without deadlock.
func TestBatchLockContextCancellationNoDeadlock(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "blocked.go")
	writeTool := &batchLockTestTool{name: "write", write: true}
	readTool := &batchLockTestTool{name: "read", write: false}

	var sched batchLockScheduler
	rawArgs := json.RawMessage(fmt.Sprintf(`{"path":%q}`, target))
	sched.register(context.Background(), writeTool, rawArgs)
	sched.register(context.Background(), readTool, rawArgs)
	tickets := sched.build()
	if len(tickets) != 2 || tickets[0] == nil || tickets[1] == nil {
		t.Fatalf("expected 2 tickets, got %+v", tickets)
	}

	ctx, cancel := context.WithCancel(context.Background())
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- tickets[1].Wait(ctx)
	}()

	time.Sleep(10 * time.Millisecond)
	cancel()

	select {
	case err := <-waitDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Wait error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Wait did not return promptly after context cancellation")
	}
	// Releasing ticket 0 afterward is safe and does not panic.
	tickets[0].Release()
	tickets[1].Release()
}

// µPi: guards that batch lock is acquired BEFORE early.takeResult so DeferEarlyCommit completes
// under the lock before any later conflicting write/edit starts.
func TestBatchLockEarlyStartDeferEarlyCommitRunsBeforeConflictingWrite(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "early.go")

	readStarted := make(chan struct{})
	var committed atomic.Bool
	var editSawCommitted atomic.Bool

	readTool := &batchLockTestTool{
		name:  "read",
		write: false,
		early: true,
		execFn: func(ctx context.Context, _ string, _ json.RawMessage) (AgentToolResult, error) {
			if StartedEarly(ctx) {
				DeferEarlyCommit(ctx, func(_ *AgentToolResult) {
					// Delay commit slightly to expose any lock-ordering race with edit.
					time.Sleep(25 * time.Millisecond)
					committed.Store(true)
				})
				select {
				case <-readStarted:
				default:
					close(readStarted)
				}
			} else {
				committed.Store(true)
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "contents"}}}, nil
		},
	}
	editTool := &batchLockTestTool{
		name:  "edit",
		write: true,
		execFn: func(_ context.Context, _ string, _ json.RawMessage) (AgentToolResult, error) {
			editSawCommitted.Store(committed.Load())
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "edited"}}}, nil
		},
	}

	stream := ai.NewAssistantMessageEventStream()
	var turn int
	a := mustNewAgent(AgentOptions{
		Model:         &ai.Model{ID: "m"},
		Tools:         []AgentTool{readTool, editTool},
		ToolExecution: ToolModeParallel,
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			turn++
			if turn == 1 {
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
		tcRead := ai.ToolCall{ID: "tc-read", Name: "read", Arguments: map[string]any{"path": target}}
		tcEdit := ai.ToolCall{ID: "tc-edit", Name: "edit", Arguments: map[string]any{"path": target}}
		partial := agentTestAssistant([]ai.AssistantContentBlock{tcRead}, "")
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tcRead, Partial: partial})

		select {
		case <-readStarted:
		case <-time.After(2 * time.Second):
			t.Error("expected early read to start before DoneEvent")
		}

		final := agentTestAssistant([]ai.AssistantContentBlock{tcRead, tcEdit}, ai.StopReasonToolUse)
		_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 1, ToolCall: tcEdit, Partial: final})
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
		stream.End(final)
	}()

	if _, err := a.Send(context.Background(), "go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !committed.Load() {
		t.Fatal("expected DeferEarlyCommit to have run")
	}
	if !editSawCommitted.Load() {
		t.Fatal("edit started before early read's DeferEarlyCommit completed under batch lock")
	}
}

// µPi: guards that a dangling symlink (link.txt -> nonexistent target.txt) canonicalizes to
// the same lock key as target.txt so concurrent writes serialize, and that symlink loops terminate.
func TestBatchLockDanglingSymlinkAliasing(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink("target.txt", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	// Verify symlink loops terminate cleanly without hanging.
	loopA := filepath.Join(dir, "loopA")
	loopB := filepath.Join(dir, "loopB")
	_ = os.Symlink(loopB, loopA)
	_ = os.Symlink(loopA, loopB)
	if got := canonicalizeLockPath(loopA); got == "" {
		t.Fatal("expected non-empty canonical path for symlink loop")
	}

	if gotLink, gotTarget := canonicalizeLockPath(link), canonicalizeLockPath(target); gotLink != gotTarget {
		t.Fatalf("dangling symlink canonical mismatch: link=%q target=%q", gotLink, gotTarget)
	}

	var active, maxActive atomic.Int32
	var orderMu sync.Mutex
	var events []string

	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, callID string, _ json.RawMessage) (AgentToolResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			orderMu.Lock()
			events = append(events, "start:"+callID)
			orderMu.Unlock()
			time.Sleep(25 * time.Millisecond)
			orderMu.Lock()
			events = append(events, "end:"+callID)
			orderMu.Unlock()
			active.Add(-1)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "tc-link", Name: "write", Arguments: map[string]any{"path": link}},
		{ID: "tc-target", Name: "write", Arguments: map[string]any{"path": target}},
	}
	if _, err := runBatchToolCalls(t, []AgentTool{writeTool}, ToolModeParallel, calls); err != nil {
		t.Fatalf("runBatchToolCalls failed: %v", err)
	}
	if maxActive.Load() != 1 {
		t.Fatalf("dangling symlink and target overlapped: maxActive=%d events=%v", maxActive.Load(), events)
	}
	want := []string{"start:tc-link", "end:tc-link", "start:tc-target", "end:tc-target"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

// µPi: guards that relative and absolute paths to the same file serialize under one lock key.
func TestBatchLockRelativeVsAbsolutePathAliasing(t *testing.T) {
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	relPath := "target.txt"
	absPath := filepath.Join(dir, "target.txt")

	if gotRel, gotAbs := canonicalizeLockPath(relPath), canonicalizeLockPath(absPath); gotRel != gotAbs {
		t.Fatalf("relative vs absolute canonical mismatch: rel=%q abs=%q", gotRel, gotAbs)
	}

	var active, maxActive atomic.Int32
	var orderMu sync.Mutex
	var events []string

	writeTool := &batchLockTestTool{
		name:  "write",
		write: true,
		execFn: func(_ context.Context, callID string, _ json.RawMessage) (AgentToolResult, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			orderMu.Lock()
			events = append(events, "start:"+callID)
			orderMu.Unlock()
			time.Sleep(25 * time.Millisecond)
			orderMu.Lock()
			events = append(events, "end:"+callID)
			orderMu.Unlock()
			active.Add(-1)
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}

	calls := []ai.ToolCall{
		{ID: "tc-rel", Name: "write", Arguments: map[string]any{"path": relPath}},
		{ID: "tc-abs", Name: "write", Arguments: map[string]any{"path": absPath}},
	}
	if _, err := runBatchToolCalls(t, []AgentTool{writeTool}, ToolModeParallel, calls); err != nil {
		t.Fatalf("runBatchToolCalls failed: %v", err)
	}
	if maxActive.Load() != 1 {
		t.Fatalf("relative and absolute paths overlapped: maxActive=%d events=%v", maxActive.Load(), events)
	}
	want := []string{"start:tc-rel", "end:tc-rel", "start:tc-abs", "end:tc-abs"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
}

// BenchmarkBatchExecutionDisjointFiles compares sequential vs per-file-mutex parallel execution
// across multi-file batches (both simulated I/O latency and real disk writes).
func BenchmarkBatchExecutionDisjointFiles(b *testing.B) {
	for _, n := range []int{4, 8} {
		b.Run(fmt.Sprintf("SimulatedIO_1ms_%dFiles/Sequential", n), func(b *testing.B) {
			benchmarkDisjointBatch(b, n, ToolModeSequential, time.Millisecond, false)
		})
		b.Run(fmt.Sprintf("SimulatedIO_1ms_%dFiles/PerFileMutex", n), func(b *testing.B) {
			benchmarkDisjointBatch(b, n, ToolModeParallel, time.Millisecond, false)
		})
		b.Run(fmt.Sprintf("RealDiskWrite_%dFiles/Sequential", n), func(b *testing.B) {
			benchmarkDisjointBatch(b, n, ToolModeSequential, 0, true)
		})
		b.Run(fmt.Sprintf("RealDiskWrite_%dFiles/PerFileMutex", n), func(b *testing.B) {
			benchmarkDisjointBatch(b, n, ToolModeParallel, 0, true)
		})
	}
}

func benchmarkDisjointBatch(b *testing.B, n int, mode ToolExecutionMode, delay time.Duration, realDisk bool) {
	dir := b.TempDir()
	payload := make([]byte, 16*1024)
	for i := range payload {
		payload[i] = 'a'
	}
	calls := make([]ai.ToolCall, n)
	for i := range n {
		calls[i] = ai.ToolCall{
			ID:        fmt.Sprintf("c%d", i),
			Name:      "edit",
			Arguments: map[string]any{"path": filepath.Join(dir, fmt.Sprintf("f%d.go", i))},
		}
	}
	editTool := &batchLockTestTool{
		name:  "edit",
		mode:  ToolModeParallel,
		write: true,
		execFn: func(_ context.Context, _ string, args json.RawMessage) (AgentToolResult, error) {
			if delay > 0 {
				time.Sleep(delay)
			}
			if realDisk {
				var p struct {
					Path string `json:"path"`
				}
				_ = json.Unmarshal(args, &p)
				if err := os.WriteFile(p.Path, payload, 0o644); err != nil {
					return AgentToolResult{}, err
				}
			}
			return AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
		},
	}
	blocks := make([]ai.AssistantContentBlock, len(calls))
	for i, tc := range calls {
		blocks[i] = tc
	}
	toolMsg := agentTestAssistant(blocks, ai.StopReasonToolUse)
	doneMsg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)

	b.ResetTimer()
	for range b.N {
		var turn int
		a := mustNewAgent(AgentOptions{
			Model:         &ai.Model{ID: "m"},
			Tools:         []AgentTool{editTool},
			ToolExecution: mode,
			StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				turn++
				stream := ai.NewAssistantMessageEventStream()
				if turn == 1 {
					_ = stream.Push(ai.StartEvent{Partial: toolMsg})
					_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: toolMsg})
					stream.End(toolMsg)
					return stream, nil
				}
				_ = stream.Push(ai.StartEvent{Partial: doneMsg})
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: doneMsg})
				stream.End(doneMsg)
				return stream, nil
			},
		})
		if _, err := a.Send(context.Background(), "go"); err != nil {
			b.Fatalf("Send: %v", err)
		}
	}
}

// BenchmarkBatchExecutionSameFile measures same-file serialization overhead vs sequential mode
// plus pure lock scheduler overhead.
func BenchmarkBatchExecutionSameFile(b *testing.B) {
	dir := b.TempDir()
	target := filepath.Join(dir, "same.go")
	calls := make([]ai.ToolCall, 4)
	for i := range 4 {
		calls[i] = ai.ToolCall{
			ID:        fmt.Sprintf("c%d", i),
			Name:      "edit",
			Arguments: map[string]any{"path": target},
		}
	}
	editTool := &batchLockTestTool{name: "edit", mode: ToolModeParallel, write: true}
	blocks := make([]ai.AssistantContentBlock, len(calls))
	for i, tc := range calls {
		blocks[i] = tc
	}
	toolMsg := agentTestAssistant(blocks, ai.StopReasonToolUse)
	doneMsg := agentTestAssistant([]ai.AssistantContentBlock{ai.TextContent{Text: "done"}}, ai.StopReasonStop)

	for _, tc := range []struct {
		name string
		mode ToolExecutionMode
	}{
		{"4SameFile/Sequential", ToolModeSequential},
		{"4SameFile/PerFileMutex", ToolModeParallel},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ResetTimer()
			for range b.N {
				var turn int
				a := mustNewAgent(AgentOptions{
					Model:         &ai.Model{ID: "m"},
					Tools:         []AgentTool{editTool},
					ToolExecution: tc.mode,
					StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
						turn++
						stream := ai.NewAssistantMessageEventStream()
						if turn == 1 {
							_ = stream.Push(ai.StartEvent{Partial: toolMsg})
							_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: toolMsg})
							stream.End(toolMsg)
							return stream, nil
						}
						_ = stream.Push(ai.StartEvent{Partial: doneMsg})
						_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: doneMsg})
						stream.End(doneMsg)
						return stream, nil
					},
				})
				if _, err := a.Send(context.Background(), "go"); err != nil {
					b.Fatalf("Send: %v", err)
				}
			}
		})
	}

	b.Run("SchedulerOverhead_8Disjoint", func(b *testing.B) {
		raws := make([]json.RawMessage, 8)
		for i := range 8 {
			raws[i] = json.RawMessage(fmt.Sprintf(`{"path":%q}`, filepath.Join(dir, fmt.Sprintf("f%d.go", i))))
		}
		ctx := context.Background()
		b.ResetTimer()
		for range b.N {
			var s batchLockScheduler
			for _, raw := range raws {
				s.register(ctx, editTool, raw)
			}
			_ = s.build()
		}
	})
}
