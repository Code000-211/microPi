package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/checks"
	"github.com/MichaelKinsy/PiG/internal/codingagent/filetracking"
	"github.com/MichaelKinsy/PiG/internal/codingagent/remote"
)

func newEarlyTestAgent(t *testing.T, onStream func(call int) *ai.AssistantMessageEventStream, toolList ...agent.AgentTool) *agent.Agent {
	t.Helper()
	var mu sync.Mutex
	var calls int
	ag, err := agent.NewAgent(agent.AgentOptions{
		Model: &ai.Model{
			ID:           "faux-1",
			DisplayName:  "faux-1",
			Capabilities: ai.ModelCapabilities{ContextWindow: 128000, MaxOutputTokens: 4096, SupportsToolUse: true},
		},
		Tools: toolList,
		StreamFn: func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			mu.Lock()
			calls++
			call := calls
			mu.Unlock()
			return onStream(call), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ag
}

func stopTurnStream(text string) *ai.AssistantMessageEventStream {
	stream := ai.NewAssistantMessageEventStream()
	msg := &ai.AssistantMessage{
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: text}},
		Provider:   "faux-tools-early",
		Model:      "faux-1",
		StopReason: ai.StopReasonStop,
		Timestamp:  time.Now().UnixMilli(),
	}
	go func() {
		_ = stream.Push(ai.StartEvent{Partial: msg})
		_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
		stream.End(msg)
	}()
	return stream
}

// µPi: guards that early ReadTool calls defer Tracker.OnFileRead (including nested AGENTS.md reminder
// and StructuredContent update) and Checks.OnRead until the speculative read is committed.
func TestReadToolEarlyStartDefersCommitUntilAccepted(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("SUB RULE 42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	codePath := filepath.Join(subDir, "code.go")
	if err := os.WriteFile(codePath, []byte("package sub\nfunc F() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tracker := filetracking.NewTracker()
	spy := &spyChecker{name: "early-spy"}
	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      dir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	readExecDone := make(chan struct{})
	releaseStream := make(chan struct{})
	var readDoneOnce sync.Once

	// Embed *ReadTool so Execute signals completion of the speculative run before DoneEvent arrives.
	baseRead := CreateReadTool(dir, &ReadToolOptions{Tracker: tracker, Checks: bgChecks})
	signalingRead := &signalingReadTool{ReadTool: baseRead, onDone: func(early bool) {
		if early {
			readDoneOnce.Do(func() { close(readExecDone) })
		}
	}}

	var toolResult agent.AgentToolResult
	var toolResultMu sync.Mutex

	onStream := func(call int) *ai.AssistantMessageEventStream {
		if call > 1 {
			return stopTurnStream("done")
		}
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "sub/code.go"}}
			partial := &ai.AssistantMessage{
				Content:   []ai.AssistantContentBlock{tc},
				Provider:  "faux-tools-early",
				Model:     "faux-1",
				Timestamp: time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-releaseStream
			final := &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{tc},
				Provider:   "faux-tools-early",
				Model:      "faux-1",
				StopReason: ai.StopReasonToolUse,
				Timestamp:  time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
			stream.End(final)
		}()
		return stream
	}

	ag := newEarlyTestAgent(t, onStream, signalingRead)
	unsub := ag.Subscribe(func(_ context.Context, ev agent.AgentEvent) error {
		if endEv, ok := ev.(agent.ToolExecutionEndEvent); ok {
			toolResultMu.Lock()
			toolResult = endEv.Result
			toolResultMu.Unlock()
		}
		return nil
	})
	defer unsub()

	promptDone := make(chan error, 1)
	go func() {
		_, err := ag.Send(context.Background(), "read sub/code.go")
		promptDone <- err
	}()

	// Wait until speculative early Execute has finished, BEFORE DoneEvent arrives.
	select {
	case <-readExecDone:
	case <-time.After(5 * time.Second):
		close(releaseStream)
		t.Fatal("timed out waiting for early ReadTool.Execute to finish")
	}

	// Assert side effects are strictly deferred before DoneEvent!
	if tracker.StateTracker().HasBeenRead(codePath) {
		close(releaseStream)
		t.Fatal("Tracker mutated BEFORE speculative read was committed")
	}
	if spy.runs.Load() != 0 {
		close(releaseStream)
		t.Fatalf("Checks.OnRead ran %d times BEFORE speculative read was committed", spy.runs.Load())
	}

	// Release DoneEvent so the early read commits.
	close(releaseStream)
	if err := <-promptDone; err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}

	// Assert side effects ran upon commit.
	tracked, ok := tracker.StateTracker().GetTrackedState(codePath)
	if !ok || !tracked.ContentComplete {
		t.Fatalf("Tracker state after commit = (%+v, %v), want ContentComplete=true", tracked, ok)
	}
	toolResultMu.Lock()
	res := toolResult
	toolResultMu.Unlock()
	if !strings.Contains(res.Text(), "SUB RULE 42") {
		t.Fatalf("committed ReadTool text missing nested AGENTS.md reminder: %q", res.Text())
	}
	if !strings.Contains(string(res.StructuredContent), "SUB RULE 42") {
		t.Fatalf("committed ReadTool StructuredContent missing nested AGENTS.md reminder: %s", res.StructuredContent)
	}
	if !StructuredContentMatches("read", res.Content, res.StructuredContent) {
		t.Fatal("StructuredContentMatches returned false after deferred reminder append")
	}
	bgChecks.AwaitBaseline(context.Background(), codePath)
	if spy.runs.Load() == 0 {
		t.Fatal("Checks.OnRead baseline did not run after speculative read committed")
	}
}

type signalingReadTool struct {
	*ReadTool
	onDone func(early bool)
}

func (s *signalingReadTool) Execute(ctx context.Context, id string, raw json.RawMessage, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	res, err := s.ReadTool.Execute(ctx, id, raw, onUpdate)
	if s.onDone != nil {
		s.onDone(agent.StartedEarly(ctx))
	}
	return res, err
}

// µPi: guards that a discarded early ReadTool call never mutates FileStateTracker, NestedInstructions, or BackgroundChecks.
func TestReadToolEarlyStartDiscardedDoesNotMutateTrackerOrChecks(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "AGENTS.md"), []byte("DISCARDED RULE 99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	codePath := filepath.Join(subDir, "code.go")
	if err := os.WriteFile(codePath, []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tracker := filetracking.NewTracker()
	spy := &spyChecker{name: "discard-spy"}
	bgChecks := checks.NewBackgroundChecks(checks.BackgroundChecksOptions{
		CWD:      dir,
		Checkers: []checks.Checker{spy},
	})
	defer bgChecks.Dispose()

	readExecDone := make(chan struct{})
	var doneOnce sync.Once
	baseRead := CreateReadTool(dir, &ReadToolOptions{Tracker: tracker, Checks: bgChecks})
	signalingRead := &signalingReadTool{ReadTool: baseRead, onDone: func(early bool) {
		if early {
			doneOnce.Do(func() { close(readExecDone) })
		}
	}}

	onStream := func(call int) *ai.AssistantMessageEventStream {
		if call > 1 {
			return stopTurnStream("done")
		}
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			tc := ai.ToolCall{ID: "tc1", Name: "read", Arguments: map[string]any{"path": "sub/code.go"}}
			partial := &ai.AssistantMessage{
				Content:   []ai.AssistantContentBlock{tc},
				Provider:  "faux-tools-early",
				Model:     "faux-1",
				Timestamp: time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.StartEvent{Partial: partial})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
			<-readExecDone
			// End with StopReasonLength so the speculative early call is discarded!
			final := &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{tc},
				Provider:   "faux-tools-early",
				Model:      "faux-1",
				StopReason: ai.StopReasonLength,
				Timestamp:  time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonLength, Message: final})
			stream.End(final)
		}()
		return stream
	}

	ag := newEarlyTestAgent(t, onStream, signalingRead)
	if _, err := ag.Send(context.Background(), "read sub/code.go"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}

	if tracker.StateTracker().HasBeenRead(codePath) {
		t.Fatal("discarded early read mutated FileStateTracker")
	}
	bgChecks.Settle(context.Background(), nil)
	if spy.runs.Load() != 0 {
		t.Fatalf("discarded early read ran Checks.OnRead %d times", spy.runs.Load())
	}

	// Subsequent real read must STILL receive the nested AGENTS.md reminder (NestedInstructions was untouched).
	args, _ := json.Marshal(map[string]any{"path": "sub/code.go"})
	res, err := baseRead.Execute(context.Background(), "r-real", args, nil)
	if err != nil || res.IsError {
		t.Fatalf("subsequent real read failed: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Text(), "DISCARDED RULE 99") {
		t.Fatalf("subsequent real read lost nested AGENTS.md reminder: %q", res.Text())
	}
}

type signalingBashTool struct {
	*BashTool
	onDone func(early bool)
}

func (s *signalingBashTool) Execute(ctx context.Context, id string, raw json.RawMessage, onUpdate agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	res, err := s.BashTool.Execute(ctx, id, raw, onUpdate)
	if s.onDone != nil {
		s.onDone(agent.StartedEarly(ctx))
	}
	return res, err
}

// µPi: guards that early BashTool defers markCatFilesRead until accepted and never marks files read when discarded.
func TestBashToolEarlyStartDefersMarkCatFilesRead(t *testing.T) {
	for _, tc := range []struct {
		name      string
		discard   bool
		wantAfter bool
	}{
		{"accepted", false, true},
		{"discarded", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			filePath := filepath.Join(dir, "a.txt")
			if err := os.WriteFile(filePath, []byte("hello cat\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			tracker := filetracking.NewTracker()
			execDone := make(chan struct{})
			releaseStream := make(chan struct{})
			var execDoneOnce sync.Once

			baseBash := CreateBashTool(dir, &BashToolOptions{Tracker: tracker})
			bt := &signalingBashTool{BashTool: baseBash, onDone: func(early bool) {
				if early {
					execDoneOnce.Do(func() { close(execDone) })
				}
			}}

			onStream := func(call int) *ai.AssistantMessageEventStream {
				if call > 1 {
					return stopTurnStream("done")
				}
				stream := ai.NewAssistantMessageEventStream()
				go func() {
					tcCall := ai.ToolCall{ID: "b1", Name: "bash", Arguments: map[string]any{"command": "cat a.txt"}}
					partial := &ai.AssistantMessage{
						Content:   []ai.AssistantContentBlock{tcCall},
						Provider:  "faux-tools-early",
						Model:     "faux-1",
						Timestamp: time.Now().UnixMilli(),
					}
					_ = stream.Push(ai.StartEvent{Partial: partial})
					_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tcCall, Partial: partial})
					<-releaseStream
					reason := ai.StopReasonToolUse
					if tc.discard {
						reason = ai.StopReasonLength
					}
					final := &ai.AssistantMessage{
						Content:    []ai.AssistantContentBlock{tcCall},
						Provider:   "faux-tools-early",
						Model:      "faux-1",
						StopReason: reason,
						Timestamp:  time.Now().UnixMilli(),
					}
					_ = stream.Push(ai.DoneEvent{Reason: reason, Message: final})
					stream.End(final)
				}()
				return stream
			}

			ag := newEarlyTestAgent(t, onStream, bt)
			promptDone := make(chan error, 1)
			go func() {
				_, err := ag.Send(context.Background(), "cat a.txt")
				promptDone <- err
			}()

			select {
			case <-execDone:
			case <-time.After(5 * time.Second):
				close(releaseStream)
				t.Fatal("timed out waiting for early BashTool.Execute")
			}

			if tracker.StateTracker().HasBeenRead(filePath) {
				close(releaseStream)
				t.Fatal("markCatFilesRead ran BEFORE commit")
			}

			close(releaseStream)
			if err := <-promptDone; err != nil {
				t.Fatalf("Prompt failed: %v", err)
			}
			if got := tracker.StateTracker().HasBeenRead(filePath); got != tc.wantAfter {
				t.Fatalf("HasBeenRead after %s = %v, want %v", tc.name, got, tc.wantAfter)
			}
		})
	}
}

type envRecordingOps struct {
	mu    sync.Mutex
	envs  [][]string
	early []bool
}

func (e *envRecordingOps) Exec(ctx context.Context, _, _ string, opts BashOperationsExecOptions) (BashOperationsResult, error) {
	e.mu.Lock()
	e.envs = append(e.envs, append([]string(nil), opts.Env...))
	e.early = append(e.early, agent.StartedEarly(ctx))
	e.mu.Unlock()
	code := 0
	return BashOperationsResult{ExitCode: &code}, nil
}

// µPi: guards that early bash injects GIT_OPTIONAL_LOCKS=0 only when started early and not already present in env.
func TestBashToolEarlyStartSetsGitOptionalLocksWithoutOverriding(t *testing.T) {
	findAll := func(env []string, key string) []string {
		var out []string
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok && k == key {
				out = append(out, v)
			}
		}
		return out
	}

	t.Run("sets_when_absent", func(t *testing.T) {
		t.Setenv("GIT_OPTIONAL_LOCKS", "")
		_ = os.Unsetenv("GIT_OPTIONAL_LOCKS")
		ops := &envRecordingOps{}
		bt := &BashTool{CWD: t.TempDir(), Operations: ops}
		onStream := func(call int) *ai.AssistantMessageEventStream {
			if call > 1 {
				return stopTurnStream("done")
			}
			stream := ai.NewAssistantMessageEventStream()
			go func() {
				tc := ai.ToolCall{ID: "g1", Name: "bash", Arguments: map[string]any{"command": "git status"}}
				partial := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{tc}, Provider: "faux-tools-early", Model: "faux-1"}
				_ = stream.Push(ai.StartEvent{Partial: partial})
				_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
				final := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{tc}, Provider: "faux-tools-early", Model: "faux-1", StopReason: ai.StopReasonToolUse}
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
				stream.End(final)
			}()
			return stream
		}
		ag := newEarlyTestAgent(t, onStream, bt)
		if _, err := ag.Send(context.Background(), "git status"); err != nil {
			t.Fatal(err)
		}
		ops.mu.Lock()
		defer ops.mu.Unlock()
		if len(ops.envs) != 1 || !ops.early[0] {
			t.Fatalf("Exec calls=%d early=%v, want 1 early call", len(ops.envs), ops.early)
		}
		vals := findAll(ops.envs[0], "GIT_OPTIONAL_LOCKS")
		if len(vals) != 1 || vals[0] != "0" {
			t.Fatalf("GIT_OPTIONAL_LOCKS = %v, want [0]", vals)
		}
	})

	t.Run("preserves_existing", func(t *testing.T) {
		t.Setenv("GIT_OPTIONAL_LOCKS", "1")
		ops := &envRecordingOps{}
		bt := &BashTool{CWD: t.TempDir(), Operations: ops}
		onStream := func(call int) *ai.AssistantMessageEventStream {
			if call > 1 {
				return stopTurnStream("done")
			}
			stream := ai.NewAssistantMessageEventStream()
			go func() {
				tc := ai.ToolCall{ID: "g2", Name: "bash", Arguments: map[string]any{"command": "git status"}}
				partial := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{tc}, Provider: "faux-tools-early", Model: "faux-1"}
				_ = stream.Push(ai.StartEvent{Partial: partial})
				_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: 0, ToolCall: tc, Partial: partial})
				final := &ai.AssistantMessage{Content: []ai.AssistantContentBlock{tc}, Provider: "faux-tools-early", Model: "faux-1", StopReason: ai.StopReasonToolUse}
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: final})
				stream.End(final)
			}()
			return stream
		}
		ag := newEarlyTestAgent(t, onStream, bt)
		if _, err := ag.Send(context.Background(), "git status"); err != nil {
			t.Fatal(err)
		}
		ops.mu.Lock()
		defer ops.mu.Unlock()
		if len(ops.envs) != 1 || !ops.early[0] {
			t.Fatalf("Exec calls=%d early=%v, want 1 early call", len(ops.envs), ops.early)
		}
		vals := findAll(ops.envs[0], "GIT_OPTIONAL_LOCKS")
		if len(vals) != 1 || vals[0] != "1" {
			t.Fatalf("GIT_OPTIONAL_LOCKS = %v, want [1] without duplicate", vals)
		}
	})

	t.Run("absent_when_not_early", func(t *testing.T) {
		t.Setenv("GIT_OPTIONAL_LOCKS", "")
		_ = os.Unsetenv("GIT_OPTIONAL_LOCKS")
		ops := &envRecordingOps{}
		bt := &BashTool{CWD: t.TempDir(), Operations: ops}
		args, _ := json.Marshal(map[string]any{"command": "git status"})
		if _, err := bt.Execute(context.Background(), "g3", args, nil); err != nil {
			t.Fatal(err)
		}
		ops.mu.Lock()
		defer ops.mu.Unlock()
		if len(ops.envs) != 1 || ops.early[0] {
			t.Fatalf("Exec calls=%d early=%v, want 1 non-early call", len(ops.envs), ops.early)
		}
		if vals := findAll(ops.envs[0], "GIT_OPTIONAL_LOCKS"); len(vals) != 0 {
			t.Fatalf("non-early bash injected GIT_OPTIONAL_LOCKS=%v, want none", vals)
		}
	})
}

// µPi: guards that BashTool.StartsEarly returns false while remote SSH is active and re-enables on Disconnect.
func TestBashToolStartsEarlyDisabledWhenRemoteActive(t *testing.T) {
	remoteDir := t.TempDir()
	setupFakeRemoteSSH(t, remoteDir)

	mgr := remote.NewManager(t.TempDir())
	args, _ := json.Marshal(map[string]any{"command": "git status"})

	btDirect := &BashTool{CWD: t.TempDir(), Remote: mgr}
	btWrapped := &BashTool{CWD: t.TempDir(), Operations: &RemoteBashOperations{Remote: mgr, Local: CreateLocalBashOperations(nil)}}

	// Disconnected: early start allowed (critical so RemoteBashOperations wrapper does not disable local early start!).
	if !btDirect.StartsEarly(args) {
		t.Fatal("btDirect.StartsEarly = false when disconnected, want true")
	}
	if !btWrapped.StartsEarly(args) {
		t.Fatal("btWrapped.StartsEarly = false when disconnected, want true")
	}

	if _, err := mgr.Connect("dev:" + remoteDir); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if btDirect.StartsEarly(args) {
		t.Fatal("btDirect.StartsEarly = true while remote active, want false")
	}
	if btWrapped.StartsEarly(args) {
		t.Fatal("btWrapped.StartsEarly = true while remote active, want false")
	}

	mgr.Disconnect()
	if !btDirect.StartsEarly(args) {
		t.Fatal("btDirect.StartsEarly = false after Disconnect, want true")
	}
	if !btWrapped.StartsEarly(args) {
		t.Fatal("btWrapped.StartsEarly = false after Disconnect, want true")
	}
}
