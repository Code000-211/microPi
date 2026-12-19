// SPDX-License-Identifier: MIT

package agent

import (
	"encoding/json"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestCompletedTurnPrefix_EmptyAndNoAssistant(t *testing.T) {
	if got := CompletedTurnPrefix(nil); got != nil {
		t.Fatalf("CompletedTurnPrefix(nil) = %v, want nil", got)
	}
	if got := CompletedTurnPrefix([]AgentMessage{}); got != nil {
		t.Fatalf("CompletedTurnPrefix([]) = %v, want nil", got)
	}
	onlyUser := []AgentMessage{
		{System: &ai.SystemMessage{Content: ai.SystemText("sys")}},
		{User: &UserMessage{Role: RoleUser, Content: ai.UserText("hello")}},
	}
	if got := CompletedTurnPrefix(onlyUser); got != nil {
		t.Fatalf("CompletedTurnPrefix(system+user only) = %v, want nil", got)
	}
	if got := CloneMessages(nil); got != nil {
		t.Fatalf("CloneMessages(nil) = %v, want nil", got)
	}
	if got := CloneMessages([]AgentMessage{}); got != nil {
		t.Fatalf("CloneMessages([]) = %v, want nil", got)
	}
}

func TestCompletedTurnPrefix_CompletedMultiToolTurnPreserved(t *testing.T) {
	msgs := []AgentMessage{
		{System: &ai.SystemMessage{Content: ai.SystemText("sys")}},
		{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q1")}},
		{Assistant: &AssistantMessage{
			Role:       RoleAssistant,
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-1", Name: "read", Arguments: ai.JsonObject{"path": "a.go"}},
				ai.ToolCall{ID: "tc-2", Name: "read", Arguments: ai.JsonObject{"path": "b.go"}},
			},
		}},
		{ToolResult: &ToolResultMessage{Role: RoleToolResult, ToolCallID: "tc-1", ToolName: "read"}},
		{ToolResult: &ToolResultMessage{Role: RoleToolResult, ToolCallID: "tc-2", ToolName: "read"}},
		{Assistant: &AssistantMessage{
			Role:       RoleAssistant,
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
		}},
	}

	got := CompletedTurnPrefix(msgs)
	if len(got) != len(msgs) {
		t.Fatalf("len(CompletedTurnPrefix) = %d, want %d", len(got), len(msgs))
	}
}

func TestCompletedTurnPrefix_StripsUnbalancedAndEmptyIDToolCalls(t *testing.T) {
	base := []AgentMessage{
		{System: &ai.SystemMessage{Content: ai.SystemText("sys")}},
		{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q1")}},
		{Assistant: &AssistantMessage{
			Role:       RoleAssistant,
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "a1"}},
		}},
	}

	t.Run("missing_tool_result", func(t *testing.T) {
		msgs := append(append([]AgentMessage{}, base...),
			AgentMessage{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q2")}},
			AgentMessage{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonToolUse,
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "tc-a", Name: "read"},
					ai.ToolCall{ID: "tc-b", Name: "read"},
				},
			}},
			AgentMessage{ToolResult: &ToolResultMessage{Role: RoleToolResult, ToolCallID: "tc-a", ToolName: "read"}},
		)
		got := CompletedTurnPrefix(msgs)
		if len(got) != 3 {
			t.Fatalf("len = %d, want 3", len(got))
		}
	})

	t.Run("mixed_resolved_and_empty_id_tool_call", func(t *testing.T) {
		msgs := append(append([]AgentMessage{}, base...),
			AgentMessage{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q2")}},
			AgentMessage{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonToolUse,
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "tc-a", Name: "read"},
					ai.ToolCall{ID: "", Name: "edit"},
				},
			}},
			AgentMessage{ToolResult: &ToolResultMessage{Role: RoleToolResult, ToolCallID: "tc-a", ToolName: "read"}},
		)
		got := CompletedTurnPrefix(msgs)
		if len(got) != 3 {
			t.Fatalf("expected mixed resolved + empty-ID tool call turn stripped, got len=%d", len(got))
		}
	})

	t.Run("empty_id_pointer_tool_call_with_stop_reason_stop", func(t *testing.T) {
		msgs := append(append([]AgentMessage{}, base...),
			AgentMessage{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q2")}},
			AgentMessage{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonStop,
				Content: []ai.AssistantContentBlock{
					&ai.ToolCall{ID: "", Name: "partial"},
				},
			}},
		)
		got := CompletedTurnPrefix(msgs)
		if len(got) != 3 {
			t.Fatalf("expected empty-ID *ToolCall turn stripped, got len=%d", len(got))
		}
	})
}

func TestCompletedTurnPrefix_StripsToolUseWithoutCallsAndErrorOrAborted(t *testing.T) {
	base := []AgentMessage{
		{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q1")}},
		{Assistant: &AssistantMessage{
			Role:       RoleAssistant,
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "a1"}},
		}},
	}

	for _, tc := range []struct {
		name       string
		stopReason ai.StopReason
	}{
		{name: "toolUse_no_calls", stopReason: ai.StopReasonToolUse},
		{name: "error", stopReason: ai.StopReasonError},
		{name: "aborted", stopReason: ai.StopReasonAborted},
		{name: "pending", stopReason: ai.StopReasonPending},
		{name: "deferred", stopReason: ai.StopReasonDeferred},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := append(append([]AgentMessage{}, base...),
				AgentMessage{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q2")}},
				AgentMessage{Assistant: &AssistantMessage{
					Role:       RoleAssistant,
					StopReason: tc.stopReason,
					Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "partial"}},
				}},
			)
			got := CompletedTurnPrefix(msgs)
			if len(got) != 2 {
				t.Fatalf("%s: len = %d, want 2", tc.name, len(got))
			}
		})
	}
}

func TestCloneMessages_DeepCloneIsolation(t *testing.T) {
	secVal := "orig-section"
	cw1h := 10
	reasoning := 20
	totalFromProvider := true
	endTurn := true
	asstDur := int64(123)
	trDur := int64(45)
	expiresAt := int64(999)
	pollAfter := int64(50)
	argBytes := 42
	nestedDur := int64(7)

	msgs := []AgentMessage{
		{System: &ai.SystemMessage{
			Content: ai.SystemTextBlocks{{Text: "sys-block"}},
			Sections: ai.OrderedSections{
				{Name: "s1", Value: &secVal},
			},
			ToolsAdded: []ai.ToolSchema{
				{
					Name:             "toolA",
					Parameters:       map[string]any{"nested": map[string]any{"type": "string"}},
					PromptGuidelines: []string{"g1"},
					ConstrainedSampling: &ai.ConstrainedSamplingConfig{
						Type:     ai.ConstrainedSamplingGrammar,
						Variants: ai.GrammarVariants{ai.GrammarFormatOpenAILark: "start: WORD"},
					},
				},
			},
			ToolsRemoved: []ai.ToolReference{{Name: "oldTool"}},
		}},
		{User: &UserMessage{
			Role:    RoleUser,
			Content: ai.UserContentBlocks{ai.TextContent{Text: "hello"}},
		}},
		{Assistant: &AssistantMessage{
			Role:       RoleAssistant,
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{
					ID:   "tc-1",
					Name: "edit",
					Arguments: ai.JsonObject{
						"obj": ai.JsonObject{"k": "orig"},
						"raw": json.RawMessage(`{"a":1}`),
					},
				},
				&ai.ToolCall{
					ID:        "tc-2",
					Name:      "read",
					Arguments: ai.JsonObject{"path": "orig.go"},
				},
			},
			Usage: &ai.Usage{
				Input:        5,
				CacheWrite1h: &cw1h,
				Reasoning:    &reasoning,
				Cost:         ai.UsageCost{TotalFromProvider: &totalFromProvider},
			},
			Diagnostics: []ai.AssistantMessageDiagnostic{
				{
					Type:    "warn",
					Error:   &ai.DiagnosticErrorInfo{Message: "err", Code: []string{"E1"}},
					Details: map[string]any{"d": map[string]any{"x": 1}},
				},
			},
			Deferred: &ai.DeferredHandle{
				ID:          "def-1",
				ExpiresAt:   &expiresAt,
				PollAfterMS: &pollAfter,
				Data:        ai.JsonObject{"state": "pending"},
			},
			EndTurn:         &endTurn,
			DurationMs:      &asstDur,
			FailureResponse: &ai.FailureResponse{Status: 429, Headers: map[string]string{"retry-after": "3"}},
		}},
		{ToolResult: &ToolResultMessage{
			Role:       RoleToolResult,
			ToolCallID: "tc-1",
			ToolName:   "edit",
			Content:    []ai.ToolResultMessageContent{ai.TextContent{Text: "ok"}},
			Details: map[string]any{
				"nested": ai.JsonObject{"flag": true},
				"raw":    json.RawMessage(`[1,2]`),
			},
			Usage: &ai.Usage{
				Output:       3,
				CacheWrite1h: &cw1h,
				Reasoning:    &reasoning,
			},
			NestedCalls: &ai.NestedToolCalls{
				Calls: []ai.NestedToolCallRecord{
					{
						ID:             "nc-1",
						Name:           "sub",
						Arguments:      ai.JsonObject{"nested": map[string]any{"k": "orig"}},
						ArgumentsBytes: &argBytes,
						DurationMs:     &nestedDur,
					},
				},
				Complete: true,
			},
			DurationMs: &trDur,
		}},
		{Custom: map[string]any{
			"role": "custom",
			"obj":  ai.JsonObject{"k": "orig"},
			"raw":  json.RawMessage(`"orig"`),
			"list": []any{"a", []string{"s1"}, []byte("abc")},
		}},
	}

	cloned := CloneMessages(msgs)
	if len(cloned) != len(msgs) {
		t.Fatalf("len(cloned) = %d, want %d", len(cloned), len(msgs))
	}

	// Mutate System
	sysBlocks := cloned[0].System.Content.(ai.SystemTextBlocks)
	sysBlocks[0] = ai.TextContent{Text: "mutated"}
	*cloned[0].System.Sections[0].Value = "mutated-section"
	cloned[0].System.ToolsAdded[0].Parameters["nested"].(map[string]any)["type"] = "number"
	cloned[0].System.ToolsAdded[0].PromptGuidelines[0] = "mutated"
	cloned[0].System.ToolsAdded[0].ConstrainedSampling.Variants[ai.GrammarFormatOpenAILark] = "mutated"
	cloned[0].System.ToolsRemoved[0] = ai.ToolReference{Name: "mutated"}

	if msgs[0].System.Content.(ai.SystemTextBlocks)[0].Text != "sys-block" {
		t.Fatalf("SystemTextBlocks aliased parent")
	}
	if *msgs[0].System.Sections[0].Value != "orig-section" {
		t.Fatalf("System.Sections.Value aliased parent")
	}
	if msgs[0].System.ToolsAdded[0].Parameters["nested"].(map[string]any)["type"] != "string" {
		t.Fatalf("System.ToolsAdded.Parameters aliased parent")
	}
	if msgs[0].System.ToolsAdded[0].PromptGuidelines[0] != "g1" {
		t.Fatalf("System.ToolsAdded.PromptGuidelines aliased parent")
	}
	if msgs[0].System.ToolsAdded[0].ConstrainedSampling.Variants[ai.GrammarFormatOpenAILark] != "start: WORD" {
		t.Fatalf("System.ToolsAdded.ConstrainedSampling.Variants aliased parent")
	}
	if msgs[0].System.ToolsRemoved[0].Name != "oldTool" {
		t.Fatalf("System.ToolsRemoved aliased parent")
	}

	// Mutate User
	cloned[1].User.Content.(ai.UserContentBlocks)[0] = ai.TextContent{Text: "mutated"}
	if msgs[1].User.Content.(ai.UserContentBlocks)[0].(ai.TextContent).Text != "hello" {
		t.Fatalf("UserContentBlocks aliased parent")
	}

	// Mutate Assistant
	tc1 := cloned[2].Assistant.Content[0].(ai.ToolCall)
	tc1.Arguments["obj"].(ai.JsonObject)["k"] = "mutated"
	tc1.Arguments["raw"].(json.RawMessage)[0] = 'X'
	cloned[2].Assistant.Content[1].(*ai.ToolCall).Arguments["path"] = "mutated.go"
	*cloned[2].Assistant.Usage.CacheWrite1h = 999
	*cloned[2].Assistant.Usage.Reasoning = 888
	*cloned[2].Assistant.Usage.Cost.TotalFromProvider = false
	cloned[2].Assistant.Diagnostics[0].Error.Code.([]string)[0] = "MUTATED"
	cloned[2].Assistant.Diagnostics[0].Details["d"].(map[string]any)["x"] = 999
	*cloned[2].Assistant.Deferred.ExpiresAt = 0
	*cloned[2].Assistant.Deferred.PollAfterMS = 0
	cloned[2].Assistant.Deferred.Data.(ai.JsonObject)["state"] = "mutated"
	*cloned[2].Assistant.EndTurn = false
	*cloned[2].Assistant.DurationMs = 0
	cloned[2].Assistant.FailureResponse.Headers["retry-after"] = "99"

	origTC1 := msgs[2].Assistant.Content[0].(ai.ToolCall)
	if origTC1.Arguments["obj"].(ai.JsonObject)["k"] != "orig" {
		t.Fatalf("Assistant ToolCall.Arguments nested ai.JsonObject aliased parent")
	}
	if string(origTC1.Arguments["raw"].(json.RawMessage)) != `{"a":1}` {
		t.Fatalf("Assistant ToolCall.Arguments json.RawMessage aliased parent")
	}
	if msgs[2].Assistant.Content[1].(*ai.ToolCall).Arguments["path"] != "orig.go" {
		t.Fatalf("Assistant *ToolCall.Arguments aliased parent")
	}
	if *msgs[2].Assistant.Usage.CacheWrite1h != 10 || *msgs[2].Assistant.Usage.Reasoning != 20 || !*msgs[2].Assistant.Usage.Cost.TotalFromProvider {
		t.Fatalf("Assistant Usage pointers aliased parent")
	}
	if msgs[2].Assistant.Diagnostics[0].Error.Code.([]string)[0] != "E1" || msgs[2].Assistant.Diagnostics[0].Details["d"].(map[string]any)["x"] != 1 {
		t.Fatalf("Assistant Diagnostics aliased parent")
	}
	if *msgs[2].Assistant.Deferred.ExpiresAt != 999 || *msgs[2].Assistant.Deferred.PollAfterMS != 50 || msgs[2].Assistant.Deferred.Data.(ai.JsonObject)["state"] != "pending" {
		t.Fatalf("Assistant Deferred aliased parent")
	}
	if !*msgs[2].Assistant.EndTurn || *msgs[2].Assistant.DurationMs != 123 || msgs[2].Assistant.FailureResponse.Headers["retry-after"] != "3" {
		t.Fatalf("Assistant EndTurn/DurationMs/FailureResponse aliased parent")
	}

	// Mutate ToolResult
	cloned[3].ToolResult.Content[0] = ai.TextContent{Text: "mutated"}
	trDetails := cloned[3].ToolResult.Details.(map[string]any)
	trDetails["nested"].(ai.JsonObject)["flag"] = false
	trDetails["raw"].(json.RawMessage)[0] = 'X'
	*cloned[3].ToolResult.Usage.CacheWrite1h = 777
	*cloned[3].ToolResult.Usage.Reasoning = 666
	cloned[3].ToolResult.NestedCalls.Calls[0].Arguments["nested"].(map[string]any)["k"] = "mutated"
	*cloned[3].ToolResult.NestedCalls.Calls[0].ArgumentsBytes = 0
	*cloned[3].ToolResult.NestedCalls.Calls[0].DurationMs = 0
	*cloned[3].ToolResult.DurationMs = 0

	if msgs[3].ToolResult.Content[0].(ai.TextContent).Text != "ok" {
		t.Fatalf("ToolResult.Content aliased parent")
	}
	origDetails := msgs[3].ToolResult.Details.(map[string]any)
	if origDetails["nested"].(ai.JsonObject)["flag"] != true || string(origDetails["raw"].(json.RawMessage)) != `[1,2]` {
		t.Fatalf("ToolResult.Details aliased parent")
	}
	if *msgs[3].ToolResult.Usage.CacheWrite1h != 10 || *msgs[3].ToolResult.Usage.Reasoning != 20 {
		t.Fatalf("ToolResult.Usage aliased parent")
	}
	if msgs[3].ToolResult.NestedCalls.Calls[0].Arguments["nested"].(map[string]any)["k"] != "orig" ||
		*msgs[3].ToolResult.NestedCalls.Calls[0].ArgumentsBytes != 42 ||
		*msgs[3].ToolResult.NestedCalls.Calls[0].DurationMs != 7 ||
		*msgs[3].ToolResult.DurationMs != 45 {
		t.Fatalf("ToolResult.NestedCalls/DurationMs aliased parent")
	}

	// Mutate Custom
	cloned[4].Custom["obj"].(ai.JsonObject)["k"] = "mutated"
	cloned[4].Custom["raw"].(json.RawMessage)[0] = 'X'
	clonedList := cloned[4].Custom["list"].([]any)
	clonedList[0] = "mutated"
	clonedList[1].([]string)[0] = "mutated"
	clonedList[2].([]byte)[0] = 'X'

	if msgs[4].Custom["obj"].(ai.JsonObject)["k"] != "orig" {
		t.Fatalf("Custom ai.JsonObject aliased parent")
	}
	if string(msgs[4].Custom["raw"].(json.RawMessage)) != `"orig"` {
		t.Fatalf("Custom json.RawMessage aliased parent")
	}
	origList := msgs[4].Custom["list"].([]any)
	if origList[0] != "a" || origList[1].([]string)[0] != "s1" || string(origList[2].([]byte)) != "abc" {
		t.Fatalf("Custom nested slices aliased parent")
	}
}

func TestCompletedTurnPrefixAndCloneMessages_StreamView(t *testing.T) {
	t.Run("active_pending_streamView_stripped", func(t *testing.T) {
		pendingView := &ai.AssistantMessage{
			StopReason: ai.StopReasonPending,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "streaming..."}},
		}
		msgs := []AgentMessage{
			{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q1")}},
			{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonStop,
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "a1"}},
			}},
			{User: &UserMessage{Role: RoleUser, Content: ai.UserText("q2")}},
			{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonStop, // stale outer field; live streamView is pending
				streamView: pendingView,
			}},
		}
		got := CompletedTurnPrefix(msgs)
		if len(got) != 2 {
			t.Fatalf("expected active pending streamView turn stripped (len=2), got %d", len(got))
		}
	})

	t.Run("finalized_streamView_snapshotted_without_aliasing", func(t *testing.T) {
		finalView := &ai.AssistantMessage{
			StopReason: ai.StopReasonStop,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-1", Name: "read", Arguments: ai.JsonObject{"path": "orig.go"}},
			},
			Usage: ai.Usage{Input: 42},
		}
		msgs := []AgentMessage{
			{Assistant: &AssistantMessage{
				Role:       RoleAssistant,
				StopReason: ai.StopReasonPending, // stale outer field; live streamView is finalized
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "stale"}},
				Usage:      &ai.Usage{Input: 1},
				streamView: finalView,
			}},
		}

		cloned := CloneMessages(msgs)
		if len(cloned) != 1 || cloned[0].Assistant == nil {
			t.Fatalf("expected 1 cloned assistant message, got %+v", cloned)
		}
		if cloned[0].Assistant.streamView != nil {
			t.Fatalf("expected cloned assistant message to clear streamView")
		}
		if cloned[0].Assistant.StopReason != ai.StopReasonStop || cloned[0].Assistant.Usage.Input != 42 {
			t.Fatalf("expected finalized streamView state, got stopReason=%s usage=%+v", cloned[0].Assistant.StopReason, cloned[0].Assistant.Usage)
		}

		// Mutate both the clone and the original streamView to verify full isolation.
		cloned[0].Assistant.Content[0].(ai.ToolCall).Arguments["path"] = "mutated-clone.go"
		cloned[0].Assistant.Usage.Input = 999
		finalView.Content[0].(ai.ToolCall).Arguments["path"] = "mutated-view.go"
		finalView.Usage.Input = 777

		if cloned[0].Assistant.Content[0].(ai.ToolCall).Arguments["path"] != "mutated-clone.go" || cloned[0].Assistant.Usage.Input != 999 {
			t.Fatalf("clone was affected by streamView mutation")
		}
		if finalView.Content[0].(ai.ToolCall).Arguments["path"] != "mutated-view.go" || finalView.Usage.Input != 777 {
			t.Fatalf("streamView was affected by clone mutation")
		}
	})
}
