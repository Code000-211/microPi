// µPi: end-to-end integration tests for /btw slash command, InteractiveMode wiring, BtwModalComponent, and BtwRunner.
package codingagent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
)

func waitForBtwCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}

func btwModalRenderedText(modal *BtwModalComponent) string {
	return stripANSITest(strings.Join(modal.Render(90), "\n"))
}

func btwModalStreaming(modal *BtwModalComponent) bool {
	modal.mu.Lock()
	defer modal.mu.Unlock()
	return modal.streaming
}

func extractLastBtwPrompt(transcript ai.TranscriptContext) string {
	msgs := transcript.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if um, ok := msgs[i].(ai.UserMessage); ok {
			switch c := um.Content.(type) {
			case ai.UserText:
				return string(c)
			case ai.UserContentBlocks:
				var sb strings.Builder
				for _, b := range c {
					if tc, ok := b.(ai.TextContent); ok {
						sb.WriteString(tc.Text)
					}
				}
				return sb.String()
			}
		}
	}
	return ""
}

func newBtwIntegrationParentAgent(t *testing.T, tools []agent.AgentTool, streamFn agent.StreamFn) *agent.Agent {
	t.Helper()
	model := &ai.Model{
		ID:          "test-btw-model",
		DisplayName: "Test BTW Model",
		Input:       []ai.ModelInputModality{ai.ModelInputText},
	}
	a, err := agent.NewAgent(agent.AgentOptions{
		InitialState: &agent.AgentInitialState{
			Model:        model,
			SystemPrompt: "parent system prompt",
			Tools:        tools,
			Messages: []agent.AgentMessage{
				{User: &agent.UserMessage{
					Role:      agent.RoleUser,
					Content:   ai.UserText("main conversation turn"),
					Timestamp: 1,
				}},
				{Assistant: &agent.AssistantMessage{
					Role:       agent.RoleAssistant,
					Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "main assistant reply"}},
					StopReason: ai.StopReasonStop,
					Timestamp:  2,
				}},
			},
		},
		StreamFn: streamFn,
	})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	return a
}

func TestBtwIntegration_SlashDispatchesModalAndStreamsReadOnly(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.slashRegistry = NewSlashRegistry()

	readTool := &btwStubTool{name: "read"}
	writeTool := &btwStubTool{name: "write"}

	var (
		mu          sync.Mutex
		callNum     int
		seenPrompts []string
	)
	streamFn := func(_ context.Context, _ *ai.Model, transcript ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		mu.Lock()
		callNum++
		n := callNum
		if p := extractLastBtwPrompt(transcript); p != "" {
			seenPrompts = append(seenPrompts, p)
		}
		mu.Unlock()

		switch n {
		case 1:
			// First call: request both read (allowed) and write (blocked).
			stream := ai.NewAssistantMessageEventStream()
			go func() {
				toolMsg := &ai.AssistantMessage{
					Content: []ai.AssistantContentBlock{
						ai.ToolCall{ID: "tc-read", Name: "read", Arguments: map[string]any{"path": "a.go"}},
						ai.ToolCall{ID: "tc-write", Name: "write", Arguments: map[string]any{"path": "a.go"}},
					},
					Provider:   "test-provider",
					Model:      "test-btw-model",
					StopReason: ai.StopReasonToolUse,
					Timestamp:  time.Now().UnixMilli(),
				}
				_ = stream.Push(ai.StartEvent{Partial: toolMsg})
				_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: toolMsg})
				stream.End(toolMsg)
			}()
			return stream, nil
		case 2:
			// Second call (after tool results): stream assistant deltas.
			return newBtwTextStream("answer part 1", " part 2"), nil
		default:
			// Follow-up turn.
			return newBtwTextStream("follow-up answer"), nil
		}
	}

	parent := newBtwIntegrationParentAgent(t, []agent.AgentTool{readTool, writeTool}, streamFn)
	m.agent = parent
	parentBefore := len(parent.MessagesSnapshot())

	sc := m.buildSlashContext(ctx)
	if err := m.slashRegistry.Dispatch(sc, "/btw what is X?", nil); err != nil {
		t.Fatalf("Dispatch /btw: %v", err)
	}

	if !m.tuiInst.HasOverlay() {
		t.Fatal("expected /btw to show overlay on TUI")
	}
	modal, ok := m.tuiInst.ActiveOverlay().(*BtwModalComponent)
	if !ok || modal == nil {
		t.Fatalf("expected ActiveOverlay to be *BtwModalComponent, got %T", m.tuiInst.ActiveOverlay())
	}

	// Wait for the initial turn (including tool calls and streamed response) to finish.
	waitForBtwCondition(t, 5*time.Second, "initial /btw turn to finish streaming", func() bool {
		return !btwModalStreaming(modal) && strings.Contains(btwModalRenderedText(modal), "answer part 1 part 2")
	})

	if got := readTool.executed.Load(); got != 1 {
		t.Fatalf("read tool executed %d times, want 1", got)
	}
	if got := writeTool.executed.Load(); got != 0 {
		t.Fatalf("write tool executed %d times, want 0 (blocked by read-only guard)", got)
	}

	// Duplicate /btw while modal is open must not stack another overlay.
	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw another", nil); err != nil {
		t.Fatalf("duplicate /btw returned error: %v", err)
	}
	if m.tuiInst.ActiveOverlay() != modal {
		t.Fatal("duplicate /btw replaced or stacked over existing modal")
	}

	// Send follow-up question inside the modal.
	modal.HandleInput("follow up?")
	modal.HandleInput("\r")
	waitForBtwCondition(t, 5*time.Second, "follow-up /btw turn to finish", func() bool {
		return !btwModalStreaming(modal) && strings.Contains(btwModalRenderedText(modal), "follow-up answer")
	})

	// Verify first prompt was wrapped with <btw-side-conversation> and follow-up was NOT wrapped.
	mu.Lock()
	promptsCopy := append([]string(nil), seenPrompts...)
	mu.Unlock()
	if len(promptsCopy) < 2 {
		t.Fatalf("expected at least 2 user prompts seen by streamFn, got %d (%v)", len(promptsCopy), promptsCopy)
	}
	if !strings.Contains(promptsCopy[0], "<btw-side-conversation>") {
		t.Fatalf("first /btw prompt missing <btw-side-conversation> wrapper: %q", promptsCopy[0])
	}
	if strings.Contains(promptsCopy[len(promptsCopy)-1], "<btw-side-conversation>") {
		t.Fatalf("follow-up /btw prompt should not re-wrap <btw-side-conversation>: %q", promptsCopy[len(promptsCopy)-1])
	}

	// Parent agent messages must remain completely untouched.
	if got := len(parent.MessagesSnapshot()); got != parentBefore {
		t.Fatalf("parent agent message count changed from %d to %d", parentBefore, got)
	}

	// Esc closes the modal and cleans up active tracking + overlay.
	modal.HandleInput("\x1b")
	if m.tuiInst.HasOverlay() {
		t.Fatal("expected Esc to hide /btw overlay")
	}
	m.btwMu.Lock()
	stillActive := m.btwClose != nil
	m.btwMu.Unlock()
	if stillActive {
		t.Fatal("expected btwClose to be cleared after Esc")
	}
}

func TestBtwIntegration_SendErrorSurfacesToModal(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.slashRegistry = NewSlashRegistry()

	streamFn := func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		return nil, errors.New("upstream stream failed")
	}

	m.agent = newBtwIntegrationParentAgent(t, nil, streamFn)
	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw trigger error", nil); err != nil {
		t.Fatalf("Dispatch /btw: %v", err)
	}

	modal, ok := m.tuiInst.ActiveOverlay().(*BtwModalComponent)
	if !ok || modal == nil {
		t.Fatalf("expected ActiveOverlay to be *BtwModalComponent, got %T", m.tuiInst.ActiveOverlay())
	}

	waitForBtwCondition(t, 5*time.Second, "error surfaced to modal", func() bool {
		return !btwModalStreaming(modal) && strings.Contains(btwModalRenderedText(modal), "upstream stream failed")
	})

	modal.HandleInput("\x1b")
	if m.tuiInst.HasOverlay() {
		t.Fatal("expected Esc to hide /btw overlay after error")
	}
}

func TestBtwIntegration_InteractiveStopClosesOpenBtw(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.slashRegistry = NewSlashRegistry()

	var started atomic.Bool
	streamFn := func(streamCtx context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		started.Store(true)
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			<-streamCtx.Done()
			errMsg := &ai.AssistantMessage{
				Provider:     "test-provider",
				Model:        "test-btw-model",
				StopReason:   ai.StopReasonAborted,
				ErrorMessage: "aborted",
				Timestamp:    time.Now().UnixMilli(),
			}
			_ = stream.Push(ai.ErrorEvent{Reason: ai.StopReasonAborted, Error: errMsg})
			stream.End(errMsg)
		}()
		return stream, nil
	}

	m.agent = newBtwIntegrationParentAgent(t, nil, streamFn)
	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw slow question", nil); err != nil {
		t.Fatalf("Dispatch /btw: %v", err)
	}

	waitForBtwCondition(t, 5*time.Second, "streamFn to start", started.Load)
	if !m.tuiInst.HasOverlay() {
		t.Fatal("expected overlay to be open before Stop")
	}

	done := make(chan error, 1)
	go func() {
		done <- m.Stop()
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stop returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("InteractiveMode.Stop timed out with open /btw runner")
	}

	m.btwMu.Lock()
	stillActive := m.btwClose != nil
	m.btwMu.Unlock()
	if stillActive {
		t.Fatal("expected btwClose to be cleared by InteractiveMode.Stop")
	}
	if m.tuiInst.HasOverlay() {
		t.Fatal("expected /btw overlay to be hidden by InteractiveMode.Stop")
	}
}

func TestBtwIntegration_ReopenMultipleTimesWithoutTeardownLeak(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.slashRegistry = NewSlashRegistry()

	streamFn := func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		return newBtwTextStream("ok"), nil
	}
	m.agent = newBtwIntegrationParentAgent(t, nil, streamFn)

	m.stopMu.Lock()
	initialTeardowns := len(m.teardowns)
	m.stopMu.Unlock()

	for i := range 5 {
		if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw q", nil); err != nil {
			t.Fatalf("iteration %d Dispatch /btw: %v", i, err)
		}
		modal, ok := m.tuiInst.ActiveOverlay().(*BtwModalComponent)
		if !ok || modal == nil {
			t.Fatalf("iteration %d: expected *BtwModalComponent", i)
		}
		waitForBtwCondition(t, 5*time.Second, "turn finish", func() bool {
			return !btwModalStreaming(modal)
		})
		modal.HandleInput("\x1b")
		if m.tuiInst.HasOverlay() {
			t.Fatalf("iteration %d: overlay still open after Esc", i)
		}
	}

	m.stopMu.Lock()
	finalTeardowns := len(m.teardowns)
	m.stopMu.Unlock()
	if finalTeardowns != initialTeardowns {
		t.Fatalf("teardowns grew from %d to %d across /btw open/close cycles", initialTeardowns, finalTeardowns)
	}
}

func TestBtwIntegration_ConcurrentOpenAndStop(t *testing.T) {
	for i := range 20 {
		m, _ := newCustomEditorDispatchMode(t)
		m.slashRegistry = NewSlashRegistry()
		m.agent = newBtwIntegrationParentAgent(t, nil, func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
			return newBtwTextStream("ok"), nil
		})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = m.openBtwModal("concurrent question")
		}()
		go func() {
			defer wg.Done()
			_ = m.Stop()
		}()
		wg.Wait()

		m.btwMu.Lock()
		stillActive := m.btwClose != nil
		opening := m.btwOpening
		stopped := m.btwStopped
		m.btwMu.Unlock()

		if !stopped || opening || stillActive {
			t.Fatalf("iter %d: unexpected state stopped=%v opening=%v stillActive=%v", i, stopped, opening, stillActive)
		}
		if m.tuiInst.HasOverlay() {
			t.Fatalf("iter %d: orphaned overlay remained after concurrent openBtwModal + Stop", i)
		}
	}
}

type escDuringShowOverlayTUI struct {
	tui.TUI
}

func (w escDuringShowOverlayTUI) ShowOverlay(c tui.Component, opts tui.OverlayOptions) *tui.OverlayHandle {
	h := w.TUI.ShowOverlay(c, opts)
	if ih, ok := c.(tui.InputHandler); ok {
		ih.HandleInput("\x1b")
	}
	return h
}

func TestBtwIntegration_EscDuringShowOverlayNoOrphanAndNoSubmit(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.tuiInst = escDuringShowOverlayTUI{TUI: m.tuiInst}
	m.slashRegistry = NewSlashRegistry()

	var streamCalls atomic.Int32
	m.agent = newBtwIntegrationParentAgent(t, nil, func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		streamCalls.Add(1)
		return newBtwTextStream("should not run"), nil
	})

	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw initial question", nil); err != nil {
		t.Fatalf("Dispatch /btw: %v", err)
	}

	if m.tuiInst.HasOverlay() {
		t.Fatal("expected no orphaned overlay when Esc fired during ShowOverlay")
	}
	if streamCalls.Load() != 0 {
		t.Fatalf("expected 0 stream calls after Esc during ShowOverlay, got %d", streamCalls.Load())
	}

	m.btwMu.Lock()
	stillActive := m.btwClose != nil
	opening := m.btwOpening
	m.btwMu.Unlock()
	if stillActive || opening {
		t.Fatalf("expected btwClose=nil and btwOpening=false, got stillActive=%v opening=%v", stillActive, opening)
	}
}

func TestBtwIntegration_StopBlocksNewOpenUntilReInit(t *testing.T) {
	m, ctx := newCustomEditorDispatchMode(t)
	m.slashRegistry = NewSlashRegistry()
	m.agent = newBtwIntegrationParentAgent(t, nil, func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		return newBtwTextStream("ok"), nil
	})

	if err := m.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw after stop", nil); err != nil {
		t.Fatalf("Dispatch /btw after Stop: %v", err)
	}
	if m.tuiInst.HasOverlay() {
		t.Fatal("expected /btw after Stop to be ignored")
	}

	// Simulate re-initialization reset (as InteractiveMode.Init does at startup).
	m.btwMu.Lock()
	m.btwStopped = false
	m.btwMu.Unlock()

	if err := m.slashRegistry.Dispatch(m.buildSlashContext(ctx), "/btw after reinit", nil); err != nil {
		t.Fatalf("Dispatch /btw after reinit: %v", err)
	}
	if !m.tuiInst.HasOverlay() {
		t.Fatal("expected /btw to open after btwStopped reset")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

// µPi: verifies full TUI overlay compositing (composeOverlaySnapshot -> modalOverlay.renderModal -> drawBox)
// includes the BTW title, bottom border, input line, and footer without height clipping.
func TestBtwIntegration_OverlayBoxIncludesInputAndFooter(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{name: "80x24", w: 80, h: 24},
		{name: "80x12", w: 80, h: 12},
		{name: "80x10", w: 80, h: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out synchronizedOutput
			ui := tui.NewWithOutput(&out, tc.w, tc.h)

			editor := tui.NewEditor()
			editorContainer := tui.NewContainer()
			editorContainer.SetChildren(editor)
			ui.Add(editorContainer)
			ui.SetFocus(editor)

			abortCtx, abort := context.WithCancel(context.Background())
			m := &InteractiveMode{
				tuiInst:         ui,
				editor:          editor,
				editorContainer: editorContainer,
				keybindings:     DefaultKeybindingsManager(),
				slashRegistry:   NewSlashRegistry(),
				abortCtx:        abortCtx,
				abortFn:         abort,
				chatContainer:   tui.NewContainer(),
				uiTaskCh:        make(chan func(), 64),
			}
			t.Cleanup(func() {
				_ = m.Stop()
				ui.CancelPendingRender()
			})

			m.agent = newBtwIntegrationParentAgent(t, nil, func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
				return newBtwTextStream("ok"), nil
			})

			if err := m.slashRegistry.Dispatch(m.buildSlashContext(abortCtx), "/btw hello", nil); err != nil {
				t.Fatalf("Dispatch /btw: %v", err)
			}
			modal, ok := m.tuiInst.ActiveOverlay().(*BtwModalComponent)
			if !ok || modal == nil {
				t.Fatalf("expected ActiveOverlay to be *BtwModalComponent, got %T", m.tuiInst.ActiveOverlay())
			}

			waitForBtwCondition(t, 5*time.Second, "turn finish", func() bool {
				return !btwModalStreaming(modal) && strings.Contains(btwModalRenderedText(modal), "ok")
			})

			modal.HandleInput("draft")

			out.Reset()
			ui.ForceFullRender()
			ui.Render()

			plain := stripANSITest(out.String())
			for _, want := range []string{"BTW", "└", "┘", "> draft", "Enter send"} {
				if !strings.Contains(plain, want) {
					t.Fatalf("rendered %s overlay frame missing %q:\n%s", tc.name, want, plain)
				}
			}
		})
	}
}
