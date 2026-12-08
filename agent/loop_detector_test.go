package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func makeToolCall(id, name, rawArgs string) ai.ToolCall {
	payload := fmt.Sprintf(`{"type":"toolCall","id":%q,"name":%q,"arguments":%s}`, id, name, rawArgs)
	var tc ai.ToolCall
	if err := json.Unmarshal([]byte(payload), &tc); err != nil {
		panic(fmt.Sprintf("makeToolCall(%q, %q, %s): %v", id, name, rawArgs, err))
	}
	return tc
}

func makeAssistantToolTurn(calls ...ai.ToolCall) *AssistantMessage {
	blocks := make([]ai.AssistantContentBlock, len(calls))
	for i, c := range calls {
		blocks[i] = c
	}
	return &AssistantMessage{
		Role:       RoleAssistant,
		Content:    blocks,
		StopReason: ai.StopReasonToolUse,
	}
}

func makeToolResult(id, name, text string, isError bool) ToolResultMessage {
	return ToolResultMessage{
		Role:       RoleToolResult,
		ToolCallID: id,
		ToolName:   name,
		Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		IsError:    isError,
	}
}

// Guards µPi's Rule 1 (repeating action-error): 1-shot nudge at 3, hard stop at 4,
// and episode reset on genuine progress or recovery.
func TestLoopDetector_ActionErrorNudgeStopAndReset(t *testing.T) {
	d := newLoopDetector(DefaultLoopDetectorConfig())
	call := makeToolCall("c1", "edit", `{"path":"a.go","oldText":"x","newText":"y"}`)
	msg := makeAssistantToolTurn(call)
	res := []ToolResultMessage{makeToolResult("c1", "edit", "oldText not found in a.go", true)}

	// Turns 1..2: below threshold.
	for turn := 1; turn <= 2; turn++ {
		if got := d.observe(msg, res); got.action != loopActionNone {
			t.Fatalf("turn %d: got action %v, want none", turn, got.action)
		}
	}
	// Turn 3: 1-shot nudge with tool name and error snippet.
	dec3 := d.observe(msg, res)
	if dec3.action != loopActionNudge || dec3.rule != "action-error" {
		t.Fatalf("turn 3: got (%v, %q), want (nudge, action-error)", dec3.action, dec3.rule)
	}
	if !strings.Contains(dec3.message, `"edit"`) || !strings.Contains(dec3.message, "oldText not found") {
		t.Fatalf("turn 3 nudge missing expected context: %q", dec3.message)
	}

	// Recovery on turn 4: different call resets episode.
	readCall := makeToolCall("c2", "read", `{"path":"a.go"}`)
	if got := d.observe(makeAssistantToolTurn(readCall), []ToolResultMessage{makeToolResult("c2", "read", "content", false)}); got.action != loopActionNone {
		t.Fatalf("recovery turn: got action %v, want none", got.action)
	}

	// New failing episode gets a fresh 1-shot nudge at 3, then hard stop at 4.
	for turn := 1; turn <= 2; turn++ {
		if got := d.observe(msg, res); got.action != loopActionNone {
			t.Fatalf("second episode turn %d: got action %v, want none", turn, got.action)
		}
	}
	if got := d.observe(msg, res); got.action != loopActionNudge {
		t.Fatalf("second episode turn 3: got action %v, want nudge", got.action)
	}
	dec4 := d.observe(msg, res)
	if dec4.action != loopActionStop || dec4.rule != "action-error" {
		t.Fatalf("second episode turn 4: got (%v, %q), want (stop, action-error)", dec4.action, dec4.rule)
	}
}

// Guards µPi's per-turn counting: 4 parallel failing calls in one assistant turn count as 1 attempt, not 4.
func TestLoopDetector_ParallelCallsCountAsOneTurn(t *testing.T) {
	d := newLoopDetector(DefaultLoopDetectorConfig())
	msg := makeAssistantToolTurn(
		makeToolCall("c1", "edit", `{"path":"a.go"}`),
		makeToolCall("c2", "edit", `{"path":"b.go"}`),
		makeToolCall("c3", "edit", `{"path":"c.go"}`),
		makeToolCall("c4", "edit", `{"path":"d.go"}`),
	)
	res := []ToolResultMessage{
		makeToolResult("c1", "edit", "err", true),
		makeToolResult("c2", "edit", "err", true),
		makeToolResult("c3", "edit", "err", true),
		makeToolResult("c4", "edit", "err", true),
	}
	if got := d.observe(msg, res); got.action != loopActionNone {
		t.Fatalf("single parallel turn of 4 errors should count as 1 attempt, got %v", got.action)
	}
}

// Guards µPi's Rule 2 (identical read-only calls: default 4 nudge / 20 stop, plus custom config)
// and canonical JSON key-order independence.
func TestLoopDetector_IdenticalReadOnlyAndCanonicalJSON(t *testing.T) {
	variants := []string{
		`{"path":"a.go","offset":1,"limit":100,"meta":{"b":2,"a":1}}`,
		`{"limit":100,"meta":{"a":1,"b":2},"path":"a.go","offset":1}`,
	}
	// Sanity-check that the two variants serialize differently before canonicalization.
	raw0, _ := makeToolCall("c", "read", variants[0]).ArgumentsJSON()
	raw1, _ := makeToolCall("c", "read", variants[1]).ArgumentsJSON()
	if bytes.Equal(raw0, raw1) {
		t.Fatalf("test setup: expected differently ordered raw args, both were %s", raw0)
	}

	res := []ToolResultMessage{makeToolResult("c", "read", "file contents", false)}

	t.Run("DefaultThresholds", func(t *testing.T) {
		d := newLoopDetector(DefaultLoopDetectorConfig())
		for turn := 1; turn <= 20; turn++ {
			raw := variants[turn%len(variants)]
			msg := makeAssistantToolTurn(makeToolCall("c", "read", raw))
			got := d.observe(msg, res)
			switch turn {
			case 4:
				if got.action != loopActionNudge || got.rule != "identical-readonly" {
					t.Fatalf("turn 4: got (%v, %q), want (nudge, identical-readonly)", got.action, got.rule)
				}
			case 20:
				if got.action != loopActionStop || got.rule != "identical-readonly" {
					t.Fatalf("turn 20: got (%v, %q), want (stop, identical-readonly)", got.action, got.rule)
				}
			default:
				if got.action != loopActionNone {
					t.Fatalf("turn %d: got action %v, want none (1-shot nudge only at 4, stop at 20)", turn, got.action)
				}
			}
		}
	})

	t.Run("ExplicitReadOnlyStopAt", func(t *testing.T) {
		cfg := DefaultLoopDetectorConfig()
		cfg.ReadOnlyStopAt = 8
		d := newLoopDetector(cfg)
		for turn := 1; turn <= 8; turn++ {
			raw := variants[turn%len(variants)]
			msg := makeAssistantToolTurn(makeToolCall("c", "read", raw))
			got := d.observe(msg, res)
			switch turn {
			case 4:
				if got.action != loopActionNudge || got.rule != "identical-readonly" {
					t.Fatalf("turn 4: got (%v, %q), want (nudge, identical-readonly)", got.action, got.rule)
				}
			case 8:
				if got.action != loopActionStop || got.rule != "identical-readonly" {
					t.Fatalf("turn 8: got (%v, %q), want (stop, identical-readonly)", got.action, got.rule)
				}
			default:
				if got.action != loopActionNone {
					t.Fatalf("turn %d: got action %v, want none", turn, got.action)
				}
			}
		}
	})
}

// Guards µPi's alternatingRun() < 4 guard: low AlternatingNudgeAt values (< 4) must not emit
// empty tool names (between "" and "") or fire repeated nudges before 2 full [A, B] cycles.
func TestLoopDetector_AlternatingLowThresholdGuard(t *testing.T) {
	msgA := makeAssistantToolTurn(makeToolCall("a", "read", `{"path":"a.go"}`))
	msgB := makeAssistantToolTurn(makeToolCall("b", "grep", `{"pattern":"foo"}`))
	resA := []ToolResultMessage{makeToolResult("a", "read", "same content A", false)}
	resB := []ToolResultMessage{makeToolResult("b", "grep", "same content B", false)}

	d := newLoopDetector(&LoopDetectorConfig{
		AlternatingNudgeAt: 2,
		AlternatingStopAt:  6,
	})
	for turn := 1; turn <= 6; turn++ {
		var got loopDecision
		if turn%2 == 1 {
			got = d.observe(msgA, resA)
		} else {
			got = d.observe(msgB, resB)
		}
		switch turn {
		case 4:
			if got.action != loopActionNudge || got.rule != "alternating" {
				t.Fatalf("turn 4: got (%v, %q), want (nudge, alternating)", got.action, got.rule)
			}
			if strings.Contains(got.message, `""`) {
				t.Fatalf("turn 4 nudge emitted empty tool name: %q", got.message)
			}
			if !strings.Contains(got.message, `"read"`) || !strings.Contains(got.message, `"grep"`) {
				t.Fatalf("turn 4 nudge missing tool names: %q", got.message)
			}
		case 6:
			if got.action != loopActionStop || got.rule != "alternating" {
				t.Fatalf("turn 6: got (%v, %q), want (stop, alternating)", got.action, got.rule)
			}
		default:
			if got.action != loopActionNone {
				t.Fatalf("turn %d: got (%v, %q, %q), want none", turn, got.action, got.rule, got.message)
			}
		}
	}
}

// Guards µPi's Rule 2 (identical general calls: 8 nudge / 12 stop).
func TestLoopDetector_IdenticalGeneralCalls(t *testing.T) {
	d := newLoopDetector(DefaultLoopDetectorConfig())
	msg := makeAssistantToolTurn(makeToolCall("c", "bash", `{"command":"go test ./..."}`))
	res := []ToolResultMessage{makeToolResult("c", "bash", "ok", false)}

	for turn := 1; turn <= 12; turn++ {
		got := d.observe(msg, res)
		switch turn {
		case 8:
			if got.action != loopActionNudge || got.rule != "identical-general" {
				t.Fatalf("turn 8: got (%v, %q), want (nudge, identical-general)", got.action, got.rule)
			}
		case 12:
			if got.action != loopActionStop || got.rule != "identical-general" {
				t.Fatalf("turn 12: got (%v, %q), want (stop, identical-general)", got.action, got.rule)
			}
		default:
			if got.action != loopActionNone {
				t.Fatalf("turn %d: got action %v, want none", turn, got.action)
			}
		}
	}
}

// Guards µPi's Rule 3 (alternating [A, B] ping-pong loop: 6 nudge / 8 stop) and
// verifies that changing results (polling progress) do NOT trigger a false positive.
func TestLoopDetector_AlternatingPingPongAndChangingResults(t *testing.T) {
	d := newLoopDetector(DefaultLoopDetectorConfig())
	msgA := makeAssistantToolTurn(makeToolCall("a", "read", `{"path":"a.go"}`))
	msgB := makeAssistantToolTurn(makeToolCall("b", "grep", `{"pattern":"foo"}`))
	resA := []ToolResultMessage{makeToolResult("a", "read", "same content A", false)}
	resB := []ToolResultMessage{makeToolResult("b", "grep", "same content B", false)}

	// First verify changing results do NOT trigger even over 10 alternating turns.
	for turn := 1; turn <= 10; turn++ {
		if turn%2 == 1 {
			if got := d.observe(msgA, []ToolResultMessage{makeToolResult("a", "read", fmt.Sprintf("progress %d", turn), false)}); got.action != loopActionNone {
				t.Fatalf("changing results turn %d: unexpected action %v", turn, got.action)
			}
		} else {
			if got := d.observe(msgB, []ToolResultMessage{makeToolResult("b", "grep", fmt.Sprintf("matches %d", turn), false)}); got.action != loopActionNone {
				t.Fatalf("changing results turn %d: unexpected action %v", turn, got.action)
			}
		}
	}

	// Now repeat [A, B] with identical results: nudge at 6, none at 7, stop at 8.
	d.reset()
	for turn := 1; turn <= 8; turn++ {
		var got loopDecision
		if turn%2 == 1 {
			got = d.observe(msgA, resA)
		} else {
			got = d.observe(msgB, resB)
		}
		switch turn {
		case 6:
			if got.action != loopActionNudge || got.rule != "alternating" {
				t.Fatalf("turn 6: got (%v, %q), want (nudge, alternating)", got.action, got.rule)
			}
		case 8:
			if got.action != loopActionStop || got.rule != "alternating" {
				t.Fatalf("turn 8: got (%v, %q), want (stop, alternating)", got.action, got.rule)
			}
		default:
			if got.action != loopActionNone {
				t.Fatalf("turn %d: got action %v, want none", turn, got.action)
			}
		}
	}
}

// Guards µPi's zero-false-positive guarantee on legitimate iterative coding workflows:
// reading different files, paginating a file, build-edit-build cycles, and multi-target edits.
func TestLoopDetector_NoFalsePositivesOnLegitimateWorkflows(t *testing.T) {
	d := newLoopDetector(DefaultLoopDetectorConfig())

	// 1. Reading 10 different files.
	for i := range 10 {
		msg := makeAssistantToolTurn(makeToolCall("r", "read", fmt.Sprintf(`{"path":"file_%d.go"}`, i)))
		if got := d.observe(msg, []ToolResultMessage{makeToolResult("r", "read", "ok", false)}); got.action != loopActionNone {
			t.Fatalf("different files iter %d: unexpected %v", i, got)
		}
	}

	// 2. Paginating the same file with sliding offsets.
	for i := range 10 {
		msg := makeAssistantToolTurn(makeToolCall("p", "read", fmt.Sprintf(`{"path":"big.go","offset":%d,"limit":100}`, i*100+1)))
		if got := d.observe(msg, []ToolResultMessage{makeToolResult("p", "read", fmt.Sprintf("chunk %d", i), false)}); got.action != loopActionNone {
			t.Fatalf("pagination iter %d: unexpected %v", i, got)
		}
	}

	// 3. Build-edit-build-edit cycle where bash("go test") fails each time, but edits differ in between.
	bashMsg := makeAssistantToolTurn(makeToolCall("b", "bash", `{"command":"go test ./..."}`))
	bashFail := []ToolResultMessage{makeToolResult("b", "bash", "FAIL: TestFoo", true)}
	for i := range 8 {
		if got := d.observe(bashMsg, bashFail); got.action != loopActionNone {
			t.Fatalf("build-edit cycle bash iter %d: unexpected %v", i, got)
		}
		editMsg := makeAssistantToolTurn(makeToolCall("e", "edit", fmt.Sprintf(`{"path":"a.go","oldText":"v%d","newText":"v%d"}`, i, i+1)))
		if got := d.observe(editMsg, []ToolResultMessage{makeToolResult("e", "edit", "ok", false)}); got.action != loopActionNone {
			t.Fatalf("build-edit cycle edit iter %d: unexpected %v", i, got)
		}
	}
}

type scriptedTool struct {
	name    string
	fn      func(args json.RawMessage) (string, bool)
	execCnt int
}

func (s *scriptedTool) Name() string          { return s.name }
func (s *scriptedTool) Label() string         { return s.name }
func (s *scriptedTool) Schema() ai.ToolSchema { return ai.ToolSchema{Name: s.name} }
func (s *scriptedTool) ExecutionMode() ToolExecutionMode {
	return ToolModeSequential
}
func (s *scriptedTool) Execute(_ context.Context, _ string, params json.RawMessage, _ ToolUpdateCallback) (AgentToolResult, error) {
	s.execCnt++
	text, isErr := s.fn(params)
	return AgentToolResult{
		Content: []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		IsError: isErr,
	}, nil
}

func toolCallSeqWithArgs(id, name, rawArgs string) []ai.AssistantMessageEvent {
	msg := &ai.AssistantMessage{
		StopReason: ai.StopReasonToolUse,
		Content: []ai.AssistantContentBlock{
			makeToolCall(id, name, rawArgs),
		},
	}
	return []ai.AssistantMessageEvent{
		ai.StartEvent{Partial: msg},
		ai.DoneEvent{Reason: ai.StopReasonToolUse, Message: msg},
	}
}

// Guards µPi's end-to-end 1-shot nudge recovery through Agent: when the model
// sees [Automatic µPi message: loop warning] on turn 4 and switches strategy,
// the run recovers cleanly without hitting ErrLoopDetected or MaxTurns.
func TestAgentLoop_LoopDetectorNudgeRecovery(t *testing.T) {
	editTool := &scriptedTool{
		name: "edit",
		fn:   func(json.RawMessage) (string, bool) { return "oldText not found", true },
	}
	readTool := &scriptedTool{
		name: "read",
		fn:   func(json.RawMessage) (string, bool) { return "actual file contents", false },
	}

	var sawLoopWarningHeader bool
	var requestCount int
	streamFn := func(_ context.Context, _ *ai.Model, transcript ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		requestCount++
		// Inspect whether the provider received the labeled automatic loop warning.
		hasWarning := false
		for _, m := range transcript.Messages() {
			if um, ok := m.(ai.UserMessage); ok {
				if blocks, ok := um.Content.(ai.UserContentBlocks); ok {
					for _, b := range blocks {
						if tc, ok := b.(ai.TextContent); ok && strings.Contains(tc.Text, "[Automatic µPi message: loop warning.") {
							hasWarning = true
							sawLoopWarningHeader = true
						}
					}
				}
			}
		}

		var evs []ai.AssistantMessageEvent
		switch {
		case !hasWarning:
			// Repeat the exact same failing edit until nudged.
			evs = toolCallSeqWithArgs(fmt.Sprintf("c%d", requestCount), "edit", `{"path":"a.go","oldText":"stale","newText":"new"}`)
		case requestCount == 4:
			// Model reacts to the 1-shot nudge by reading the file instead.
			evs = toolCallSeqWithArgs("c4", "read", `{"path":"a.go"}`)
		default:
			evs = textSeq("recovered after reading the file")
		}

		stream := ai.NewAssistantMessageEventStream()
		go func() {
			for _, ev := range evs {
				_ = stream.Push(ev)
			}
			stream.End(nil)
		}()
		return stream, nil
	}

	a := mustNewAgent(AgentOptions{
		Model:        &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
		StreamFn:     streamFn,
		Tools:        []AgentTool{editTool, readTool},
		MaxTurns:     50,
		LoopDetector: DefaultLoopDetectorConfig(),
	})

	msgs, err := a.Send(context.Background(), "fix a.go")
	if err != nil {
		t.Fatalf("Send returned unexpected error: %v", err)
	}
	if !sawLoopWarningHeader {
		t.Fatal("provider did not receive [Automatic µPi message: loop warning.] header")
	}
	if requestCount != 5 {
		t.Fatalf("requestCount = %d, want 5 (3 failing edits + 1 recovery read + 1 final answer; saves 45 turns vs MaxTurns=50)", requestCount)
	}

	warningCount := 0
	for _, m := range msgs {
		if m.Custom != nil && m.Custom["customType"] == LoopWarningMessageType {
			warningCount++
		}
	}
	if warningCount != 1 {
		t.Fatalf("loop-warning messages in transcript = %d, want 1", warningCount)
	}
}

// Guards µPi's end-to-end hard stop through Agent when the model ignores the 1-shot nudge.
func TestAgentLoop_LoopDetectorHardStop(t *testing.T) {
	editTool := &scriptedTool{
		name: "edit",
		fn:   func(json.RawMessage) (string, bool) { return "oldText not found", true },
	}

	var requestCount int
	streamFn := func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		requestCount++
		evs := toolCallSeqWithArgs(fmt.Sprintf("c%d", requestCount), "edit", `{"path":"a.go","oldText":"stale","newText":"new"}`)
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			for _, ev := range evs {
				_ = stream.Push(ev)
			}
			stream.End(nil)
		}()
		return stream, nil
	}

	a := mustNewAgent(AgentOptions{
		Model:        &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
		StreamFn:     streamFn,
		Tools:        []AgentTool{editTool},
		MaxTurns:     50,
		LoopDetector: DefaultLoopDetectorConfig(),
	})

	msgs, err := a.Send(context.Background(), "fix a.go")
	if !errors.Is(err, ErrLoopDetected) {
		t.Fatalf("Send err = %v, want ErrLoopDetected", err)
	}
	if requestCount != 4 {
		t.Fatalf("requestCount = %d, want 4 (hard stop at ActionErrorStopAt=4, saving 46 turns vs MaxTurns=50)", requestCount)
	}
	warningCount := 0
	for _, m := range msgs {
		if m.Custom != nil && m.Custom["customType"] == LoopWarningMessageType {
			warningCount++
		}
	}
	if warningCount != 1 {
		t.Fatalf("loop-warning messages = %d, want exactly 1 (1-shot nudge before hard stop)", warningCount)
	}
}

// Guards PiG parity: when LoopDetector is nil, bare AgentLoop does not inject nudges or stop early.
func TestAgentLoop_NilLoopDetectorPreservesParity(t *testing.T) {
	editTool := &scriptedTool{
		name: "edit",
		fn:   func(json.RawMessage) (string, bool) { return "oldText not found", true },
	}

	var requestCount int
	streamFn := func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		requestCount++
		var evs []ai.AssistantMessageEvent
		if requestCount <= 6 {
			evs = toolCallSeqWithArgs(fmt.Sprintf("c%d", requestCount), "edit", `{"path":"a.go","oldText":"stale","newText":"new"}`)
		} else {
			evs = textSeq("done")
		}
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			for _, ev := range evs {
				_ = stream.Push(ev)
			}
			stream.End(nil)
		}()
		return stream, nil
	}

	a := mustNewAgent(AgentOptions{
		Model:    &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
		StreamFn: streamFn,
		Tools:    []AgentTool{editTool},
	})

	msgs, err := a.Send(context.Background(), "fix a.go")
	if err != nil {
		t.Fatalf("Send err = %v, want nil when LoopDetector is nil", err)
	}
	if requestCount != 7 {
		t.Fatalf("requestCount = %d, want 7", requestCount)
	}
	for _, m := range msgs {
		if m.Custom != nil && m.Custom["customType"] == LoopWarningMessageType {
			t.Fatal("unexpected loop-warning message when LoopDetector is nil")
		}
	}
}

// Guards µPi's state reset across new user prompts on the same Agent instance.
func TestAgentLoop_LoopDetectorResetsBetweenPrompts(t *testing.T) {
	editTool := &scriptedTool{
		name: "edit",
		fn:   func(json.RawMessage) (string, bool) { return "oldText not found", true },
	}

	callNum := 0
	streamFn := func(_ context.Context, _ *ai.Model, _ ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		callNum++
		var evs []ai.AssistantMessageEvent
		// Prompt 1: 2 failing edits then text. Prompt 2: 2 failing edits then text.
		// Without reset between prompts, prompt 2's first edit would be #3 and trigger a nudge.
		if callNum%3 == 0 {
			evs = textSeq("stopping for now")
		} else {
			evs = toolCallSeqWithArgs(fmt.Sprintf("c%d", callNum), "edit", `{"path":"a.go","oldText":"stale","newText":"new"}`)
		}
		stream := ai.NewAssistantMessageEventStream()
		go func() {
			for _, ev := range evs {
				_ = stream.Push(ev)
			}
			stream.End(nil)
		}()
		return stream, nil
	}

	a := mustNewAgent(AgentOptions{
		Model:        &ai.Model{ID: "mock", ProviderMeta: ai.ProviderMetadata{ProviderID: "mock", API: "mock"}},
		StreamFn:     streamFn,
		Tools:        []AgentTool{editTool},
		LoopDetector: DefaultLoopDetectorConfig(),
	})

	if _, err := a.Send(context.Background(), "first prompt"); err != nil {
		t.Fatalf("first Send err = %v", err)
	}
	msgs, err := a.Send(context.Background(), "second prompt")
	if err != nil {
		t.Fatalf("second Send err = %v", err)
	}
	for _, m := range msgs {
		if m.Custom != nil && m.Custom["customType"] == LoopWarningMessageType {
			t.Fatal("unexpected loop-warning across separate user prompts; state should reset per prompt")
		}
	}
}

// BenchmarkLoopDetectorRecord measures per-turn CPU and allocation overhead of observe().
func BenchmarkLoopDetectorRecord(b *testing.B) {
	b.Run("SingleToolCall", func(b *testing.B) {
		d := newLoopDetector(DefaultLoopDetectorConfig())
		msgs := make([]*AssistantMessage, 16)
		results := make([][]ToolResultMessage, 16)
		for i := range msgs {
			msgs[i] = makeAssistantToolTurn(makeToolCall(
				"c1",
				"read",
				fmt.Sprintf(`{"path":"internal/codingagent/tools/file_%d.go","offset":%d,"limit":100}`, i, i*100+1),
			))
			results[i] = []ToolResultMessage{makeToolResult("c1", "read", "package tools\n// file content...\n", false)}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			idx := i & 15
			_ = d.observe(msgs[idx], results[idx])
		}
	})

	b.Run("ParallelBatch4Calls", func(b *testing.B) {
		d := newLoopDetector(DefaultLoopDetectorConfig())
		msgs := make([]*AssistantMessage, 8)
		results := make([][]ToolResultMessage, 8)
		for i := range msgs {
			msgs[i] = makeAssistantToolTurn(
				makeToolCall("c1", "read", fmt.Sprintf(`{"path":"a_%d.go"}`, i)),
				makeToolCall("c2", "read", fmt.Sprintf(`{"path":"b_%d.go"}`, i)),
				makeToolCall("c3", "grep", fmt.Sprintf(`{"pattern":"p%d","path":"src"}`, i)),
				makeToolCall("c4", "find", fmt.Sprintf(`{"pattern":"*%d.go"}`, i)),
			)
			results[i] = []ToolResultMessage{
				makeToolResult("c1", "read", "ok", false),
				makeToolResult("c2", "read", "ok", false),
				makeToolResult("c3", "grep", "ok", false),
				makeToolResult("c4", "find", "ok", false),
			}
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			idx := i & 7
			_ = d.observe(msgs[idx], results[idx])
		}
	})
}
