// SPDX-License-Identifier: MIT

package coding

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

func TestParseTokenBudget(t *testing.T) {
	valid := []struct {
		raw  string
		want int
	}{
		{"0", 0},
		{"0k", 0},
		{"0M", 0},
		{"4000000", 4_000_000},
		{"4_000_000", 4_000_000},
		{"4M", 4_000_000},
		{"4m", 4_000_000},
		{"500k", 500_000},
		{"500K", 500_000},
		{"1.5m", 1_500_000},
		{"2.5K", 2_500},
		{" 42k ", 42_000},
	}
	for _, tc := range valid {
		got, err := ParseTokenBudget(tc.raw)
		if err != nil {
			t.Errorf("ParseTokenBudget(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseTokenBudget(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"-1",
		"-5k",
		"abc",
		"4g",
		"4mm",
		"k",
		"M",
		"_100",
		"100_",
		"4__0",
		"1.5",
		"4_k",
	}
	for _, raw := range invalid {
		if got, err := ParseTokenBudget(raw); err == nil {
			t.Errorf("ParseTokenBudget(%q) = %d, want error", raw, got)
		}
	}
}

func TestFormatTokenMeterLine(t *testing.T) {
	ctxTok := 42_000
	stats := SessionStats{
		AssistantMessages: 15,
		Tokens: SessionStatsTokens{
			Input:      110_200,
			Output:     28_400,
			CacheRead:  1_280_000,
			CacheWrite: 2_000,
			Total:      1_420_000,
		},
		ContextUsage: &SessionContextUsage{
			Tokens:        &ctxTok,
			ContextWindow: 262_144,
		},
	}

	gotNoCap := formatTokenMeterLine(stats, 0)
	wantNoCap := "[µPi meter: 15 API calls | total 1.42M tok (in 110.2k, out 28.4k, cache_read 1.28M, cache_write 2.0k) | ctx 42k/262k]"
	if gotNoCap != wantNoCap {
		t.Errorf("without cap:\ngot:  %q\nwant: %q", gotNoCap, wantNoCap)
	}

	gotWithCap := formatTokenMeterLine(stats, 4_000_000)
	wantWithCap := "[µPi meter: 15 API calls | total 1.42M / 4.00M tok (35.5% of budget) (in 110.2k, out 28.4k, cache_read 1.28M, cache_write 2.0k) | ctx 42k/262k]"
	if gotWithCap != wantWithCap {
		t.Errorf("with cap:\ngot:  %q\nwant: %q", gotWithCap, wantWithCap)
	}

	statsNoCtx := stats
	statsNoCtx.AssistantMessages = 1
	statsNoCtx.ContextUsage = nil
	gotNoCtx := formatTokenMeterLine(statsNoCtx, 0)
	if strings.Contains(gotNoCtx, "ctx") {
		t.Errorf("expected ctx omitted when ContextUsage is nil, got %q", gotNoCtx)
	}
	if !strings.Contains(gotNoCtx, "1 API call |") {
		t.Errorf("expected singular '1 API call |', got %q", gotNoCtx)
	}

	statsNilTok := stats
	statsNilTok.ContextUsage = &SessionContextUsage{Tokens: nil, ContextWindow: 128_000}
	gotNilTok := formatTokenMeterLine(statsNilTok, 0)
	if strings.Contains(gotNilTok, "ctx") {
		t.Errorf("expected ctx omitted when ContextUsage.Tokens is nil, got %q", gotNilTok)
	}
}

type meterDummyTool struct {
	name string
}

func (d meterDummyTool) Name() string  { return d.name }
func (d meterDummyTool) Label() string { return d.name }
func (d meterDummyTool) Schema() ai.ToolSchema {
	return ai.ToolSchema{Name: d.name, Description: "dummy meter test tool", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}}
}
func (d meterDummyTool) ExecutionMode() agent.ToolExecutionMode { return agent.ToolModeSequential }
func (d meterDummyTool) Execute(_ context.Context, _ string, _ json.RawMessage, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	return agent.AgentToolResult{Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}}}, nil
}

func meterToolCall(id, toolName string, input, output, cacheRead, cacheWrite int) scriptedResponse {
	total := input + output + cacheRead + cacheWrite
	return func([]ai.Message) *ai.AssistantMessage {
		return &ai.AssistantMessage{
			Content:    []ai.AssistantContentBlock{ai.ToolCall{ID: id, Name: toolName, Arguments: ai.JsonObject{}}},
			Provider:   "faux",
			Model:      "faux-1",
			StopReason: ai.StopReasonToolUse,
			Usage: ai.Usage{
				Input:       input,
				Output:      output,
				CacheRead:   cacheRead,
				CacheWrite:  cacheWrite,
				TotalTokens: total,
			},
			Timestamp: time.Now().UnixMilli(),
		}
	}
}

func meterReply(text string, input, output int) scriptedResponse {
	return func([]ai.Message) *ai.AssistantMessage {
		return &ai.AssistantMessage{
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: text}},
			Provider:   "faux",
			Model:      "faux-1",
			StopReason: ai.StopReasonStop,
			Usage: ai.Usage{
				Input:       input,
				Output:      output,
				TotalTokens: input + output,
			},
			Timestamp: time.Now().UnixMilli(),
		}
	}
}

func TestSessionMeterDefaultUnlimited(t *testing.T) {
	tool := meterDummyTool{name: "noop"}
	h := newRecoveryHarness(t, harnessOptions{
		tools: []agent.AgentTool{tool},
	},
		meterToolCall("c1", "noop", 100, 20, 0, 0),
		meterToolCall("c2", "noop", 100, 20, 0, 0),
		meterToolCall("c3", "noop", 100, 20, 0, 0),
		meterToolCall("c4", "noop", 100, 20, 0, 0),
		meterToolCall("c5", "noop", 100, 20, 0, 0),
		meterReply("all done", 100, 20),
	)

	if h.session.MaxTokens() != 0 {
		t.Fatalf("default MaxTokens = %d, want 0", h.session.MaxTokens())
	}

	promptHarness(t, h, "run 5 tools then finish")

	if got := h.provider.callCount(); got != 6 {
		t.Fatalf("model calls = %d, want 6", got)
	}
	meterMsgs := customTypes(h, TokenMeterMessageType)
	if len(meterMsgs) != 1 {
		t.Fatalf("token-meter messages = %d, want 1 (at turn 5); all custom=%v", len(meterMsgs), customTypes(h, ""))
	}
	if budgetMsgs := customTypes(h, TokenBudgetMessageType); len(budgetMsgs) != 0 {
		t.Fatalf("token-budget messages = %d, want 0 when MaxTokens==0", len(budgetMsgs))
	}
	var foundMeter map[string]any
	for _, m := range h.session.Messages() {
		if m.Custom != nil && m.Custom["customType"] == TokenMeterMessageType {
			foundMeter = m.Custom
		}
	}
	content, _ := foundMeter["content"].(string)
	if !strings.HasPrefix(content, "[µPi meter: 5 API calls | total 600 tok") {
		t.Errorf("meter content = %q, want prefix for 5 API calls / 600 tok", content)
	}
	if foundMeter["display"] != false {
		t.Errorf("meter display = %v, want false", foundMeter["display"])
	}
	if last := lastAssistant(h); last == nil || last.StopReason != ai.StopReasonStop {
		t.Fatalf("last assistant = %+v, want StopReasonStop", last)
	}
}

func TestSessionMeterZeroUsageAndFinalTurnEmitNothing(t *testing.T) {
	tool := meterDummyTool{name: "noop"}
	h := newRecoveryHarness(t, harnessOptions{
		tools: []agent.AgentTool{tool},
	},
		fauxToolCall("noop"),
		fauxToolCall("noop"),
		fauxToolCall("noop"),
		fauxToolCall("noop"),
		fauxToolCall("noop"),
		fauxReply("done", ai.StopReasonStop, 0),
	)

	promptHarness(t, h, "run 5 zero-usage tools")

	if got := customTypes(h, TokenMeterMessageType); len(got) != 0 {
		t.Fatalf("expected 0 token-meter messages on zero-usage turns, got %d", len(got))
	}
	if got := customTypes(h, TokenBudgetMessageType); len(got) != 0 {
		t.Fatalf("expected 0 token-budget messages on zero-usage turns, got %d", len(got))
	}
}

func TestSessionMeterBudgetWarningsAndHardStop(t *testing.T) {
	tool := meterDummyTool{name: "noop"}
	h := newRecoveryHarness(t, harnessOptions{
		tools: []agent.AgentTool{tool},
	},
		meterToolCall("c1", "noop", 180, 20, 0, 0), // total 200 (20%)
		meterToolCall("c2", "noop", 180, 20, 0, 0), // total 400 (40%)
		meterToolCall("c3", "noop", 180, 20, 0, 0), // total 600 (60%) -> early meter at call 3
		meterToolCall("c4", "noop", 200, 20, 0, 0), // total 820 (82%) -> 80% warning
		meterToolCall("c5", "noop", 90, 10, 0, 0),  // total 920 (92%) -> 90% warning (no duplicate meter)
		meterToolCall("c6", "noop", 110, 20, 0, 0), // total 1050 (105%) -> hard stop
		meterReply("should never run", 10, 10),
	)
	h.session.SetMaxTokens(1000)

	promptHarness(t, h, "work until budget hits")

	if got := h.provider.callCount(); got != 6 {
		t.Fatalf("model calls = %d, want 6 (must stop cleanly without calling turn 7)", got)
	}

	var meterContents []string
	var softWarnings []string
	var hardStops []string
	for _, m := range h.session.Messages() {
		if m.Custom == nil {
			continue
		}
		ct, _ := m.Custom["customType"].(string)
		content, _ := m.Custom["content"].(string)
		display, _ := m.Custom["display"].(bool)
		switch ct {
		case TokenMeterMessageType:
			meterContents = append(meterContents, content)
		case TokenBudgetMessageType:
			if display {
				hardStops = append(hardStops, content)
			} else {
				softWarnings = append(softWarnings, content)
			}
		}
	}

	if len(meterContents) != 1 || !strings.Contains(meterContents[0], "3 API calls | total 600 / 1.0k tok (60.0% of budget)") {
		t.Fatalf("meterContents = %v, want 1 early meter at 3 calls / 60.0%%", meterContents)
	}
	if len(softWarnings) != 2 {
		t.Fatalf("softWarnings = %v, want 2 (80%% and 90%%)", softWarnings)
	}
	if !strings.Contains(softWarnings[0], "82.0%") || !strings.Contains(softWarnings[0], "Stop opening new work and wrap up cleanly.") {
		t.Errorf("first soft warning = %q", softWarnings[0])
	}
	if !strings.Contains(softWarnings[1], "92.0%") || !strings.Contains(softWarnings[1], "Stop opening new work and wrap up cleanly.") {
		t.Errorf("second soft warning = %q", softWarnings[1])
	}
	if len(hardStops) != 1 {
		t.Fatalf("hardStops = %v, want 1 displayed hard stop notice", hardStops)
	}
	if !strings.Contains(hardStops[0], "Token budget reached (1.1k / 1.0k tokens") || !strings.Contains(hardStops[0], "stopping run.") {
		t.Errorf("hard stop notice = %q", hardStops[0])
	}
	if !h.session.tokenBudgetStopped() {
		t.Errorf("expected tokenBudgetStopped() == true after hard stop")
	}

	// Raising the budget resets the stopped flag.
	h.session.SetMaxTokens(2000)
	if h.session.tokenBudgetStopped() {
		t.Errorf("expected tokenBudgetStopped() == false after raising MaxTokens")
	}
}
