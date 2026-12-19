// SPDX-License-Identifier: MIT

package agent

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: Shared completed-turn prefix snapshot and deep-clone helpers for subagent_fork and /btw.

// CompletedTurnPrefix returns a deep-cloned prefix of msgs ending at the last completed turn
// boundary, stripping any unbalanced trailing in-flight assistant tool-call turn (where one or
// more ToolCall blocks lack a corresponding ToolResultMessage, or where any ToolCall block has
// an empty ID), StopReasonToolUse without resolved calls, or non-terminal/failed assistant turns
// (StopReasonError, StopReasonAborted, StopReasonPending, StopReasonDeferred).
func CompletedTurnPrefix(msgs []AgentMessage) []AgentMessage {
	if len(msgs) == 0 {
		return nil
	}
	// Snapshot each observed assistant message once so validation and cloning
	// inspect the exact same state (avoiding TOCTOU on a live streamView).
	snapped := make([]AgentMessage, len(msgs))
	copy(snapped, msgs)
	lastSafeEnd := 0
	for i := 0; i < len(snapped); i++ {
		asst := snapped[i].Assistant
		if asst == nil {
			continue
		}
		if asst.streamView != nil {
			asst = asst.Observe()
			snapped[i].Assistant = asst
		}
		if asst.StopReason == ai.StopReasonError || asst.StopReason == ai.StopReasonAborted ||
			asst.StopReason == ai.StopReasonPending || asst.StopReason == ai.StopReasonDeferred {
			// Incomplete, pending, deferred, or failed assistant turn — stop before it.
			break
		}
		var callIDs []string
		hasEmptyCallID := false
		for _, blk := range asst.Content {
			switch c := blk.(type) {
			case ai.ToolCall:
				if c.ID == "" {
					hasEmptyCallID = true
				} else {
					callIDs = append(callIDs, c.ID)
				}
			case *ai.ToolCall:
				if c == nil || c.ID == "" {
					hasEmptyCallID = true
				} else {
					callIDs = append(callIDs, c.ID)
				}
			}
			if hasEmptyCallID {
				break
			}
		}
		if hasEmptyCallID {
			// Partial or empty-ID tool call is unresolved — stop before this assistant message.
			break
		}
		if len(callIDs) == 0 {
			if asst.StopReason == ai.StopReasonToolUse {
				// Tool-use stop reason without resolved calls is unbalanced.
				break
			}
			lastSafeEnd = i + 1
			continue
		}
		resolved := make(map[string]struct{}, len(callIDs))
		j := i + 1
		for j < len(snapped) && snapped[j].ToolResult != nil {
			if snapped[j].ToolResult.ToolCallID != "" {
				resolved[snapped[j].ToolResult.ToolCallID] = struct{}{}
			}
			j++
		}
		allResolved := true
		for _, id := range callIDs {
			if _, ok := resolved[id]; !ok {
				allResolved = false
				break
			}
		}
		if !allResolved {
			// In-flight unbalanced tool-call turn: stop before this assistant message.
			break
		}
		lastSafeEnd = j
		i = j - 1
	}
	if lastSafeEnd <= 0 {
		return nil
	}
	return CloneMessages(snapped[:lastSafeEnd])
}

// CloneMessages deep-clones messages so child or side-conversation mutations never alias parent session memory.
func CloneMessages(msgs []AgentMessage) []AgentMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]AgentMessage, len(msgs))
	for i, m := range msgs {
		var cp AgentMessage
		if m.System != nil {
			cp.System = cloneSystemMessage(m.System)
		}
		if m.User != nil {
			u := *m.User
			u.source = nil
			if blocks, ok := u.Content.(ai.UserContentBlocks); ok {
				u.Content = slices.Clone(blocks)
			}
			cp.User = &u
		}
		if m.Assistant != nil {
			cp.Assistant = cloneAgentAssistantMessage(m.Assistant)
		}
		if m.ToolResult != nil {
			cp.ToolResult = cloneToolResultMessage(m.ToolResult)
		}
		if m.Custom != nil {
			cp.Custom = cloneMap(m.Custom)
		}
		out[i] = cp
	}
	return out
}

func cloneSystemMessage(src *ai.SystemMessage) *ai.SystemMessage {
	sys := *src
	if blocks, ok := sys.Content.(ai.SystemTextBlocks); ok {
		sys.Content = slices.Clone(blocks)
	}
	if sys.Sections != nil {
		sys.Sections = slices.Clone(sys.Sections)
		for idx := range sys.Sections {
			if sys.Sections[idx].Value != nil {
				v := *sys.Sections[idx].Value
				sys.Sections[idx].Value = &v
			}
		}
	}
	if sys.ToolsAdded != nil {
		sys.ToolsAdded = slices.Clone(sys.ToolsAdded)
		for idx := range sys.ToolsAdded {
			if sys.ToolsAdded[idx].Parameters != nil {
				sys.ToolsAdded[idx].Parameters = cloneMap(sys.ToolsAdded[idx].Parameters)
			}
			if sys.ToolsAdded[idx].PromptGuidelines != nil {
				sys.ToolsAdded[idx].PromptGuidelines = slices.Clone(sys.ToolsAdded[idx].PromptGuidelines)
			}
			if sys.ToolsAdded[idx].ConstrainedSampling != nil {
				cs := *sys.ToolsAdded[idx].ConstrainedSampling
				if cs.Variants != nil {
					cs.Variants = maps.Clone(cs.Variants)
				}
				sys.ToolsAdded[idx].ConstrainedSampling = &cs
			}
		}
	}
	if sys.ToolsRemoved != nil {
		sys.ToolsRemoved = slices.Clone(sys.ToolsRemoved)
	}
	return &sys
}

func cloneAgentAssistantMessage(src *AssistantMessage) *AssistantMessage {
	if src.streamView != nil {
		src = src.Observe()
	}
	a := *src
	a.source = nil
	if a.Content != nil {
		content := make([]ai.AssistantContentBlock, len(a.Content))
		for idx, blk := range a.Content {
			switch c := blk.(type) {
			case ai.ToolCall:
				if c.Arguments != nil {
					c.Arguments = cloneMap(c.Arguments)
				}
				content[idx] = c
			case *ai.ToolCall:
				if c != nil {
					tc := *c
					if tc.Arguments != nil {
						tc.Arguments = cloneMap(tc.Arguments)
					}
					content[idx] = &tc
				}
			default:
				content[idx] = blk
			}
		}
		a.Content = content
	}
	a.Usage = cloneUsagePtr(a.Usage)
	if a.Diagnostics != nil {
		diags := slices.Clone(a.Diagnostics)
		for idx := range diags {
			if diags[idx].Error != nil {
				errCopy := *diags[idx].Error
				errCopy.Code = cloneAny(errCopy.Code)
				diags[idx].Error = &errCopy
			}
			if diags[idx].Details != nil {
				diags[idx].Details = cloneMap(diags[idx].Details)
			}
		}
		a.Diagnostics = diags
	}
	if a.Deferred != nil {
		d := *a.Deferred
		if d.ExpiresAt != nil {
			v := *d.ExpiresAt
			d.ExpiresAt = &v
		}
		if d.PollAfterMS != nil {
			v := *d.PollAfterMS
			d.PollAfterMS = &v
		}
		d.Data = cloneAny(d.Data)
		a.Deferred = &d
	}
	if a.EndTurn != nil {
		v := *a.EndTurn
		a.EndTurn = &v
	}
	if a.DurationMs != nil {
		v := *a.DurationMs
		a.DurationMs = &v
	}
	if a.FailureResponse != nil {
		fr := *a.FailureResponse
		if fr.Headers != nil {
			fr.Headers = maps.Clone(fr.Headers)
		}
		a.FailureResponse = &fr
	}
	return &a
}

func cloneToolResultMessage(src *ToolResultMessage) *ToolResultMessage {
	tr := *src
	tr.source = nil
	if tr.Content != nil {
		tr.Content = slices.Clone(tr.Content)
	}
	tr.Details = cloneAny(tr.Details)
	tr.Usage = cloneUsagePtr(tr.Usage)
	if tr.NestedCalls != nil {
		nc := &ai.NestedToolCalls{
			Calls:    slices.Clone(tr.NestedCalls.Calls),
			Complete: tr.NestedCalls.Complete,
		}
		for idx := range nc.Calls {
			if nc.Calls[idx].Arguments != nil {
				nc.Calls[idx].Arguments = cloneMap(nc.Calls[idx].Arguments)
			}
			if nc.Calls[idx].ArgumentsBytes != nil {
				v := *nc.Calls[idx].ArgumentsBytes
				nc.Calls[idx].ArgumentsBytes = &v
			}
			if nc.Calls[idx].DurationMs != nil {
				v := *nc.Calls[idx].DurationMs
				nc.Calls[idx].DurationMs = &v
			}
		}
		tr.NestedCalls = nc
	}
	if tr.DurationMs != nil {
		v := *tr.DurationMs
		tr.DurationMs = &v
	}
	return &tr
}

func cloneUsagePtr(u *ai.Usage) *ai.Usage {
	if u == nil {
		return nil
	}
	cp := *u
	if u.CacheWrite1h != nil {
		v := *u.CacheWrite1h
		cp.CacheWrite1h = &v
	}
	if u.Reasoning != nil {
		v := *u.Reasoning
		cp.Reasoning = &v
	}
	if u.Cost.TotalFromProvider != nil {
		v := *u.Cost.TotalFromProvider
		cp.Cost.TotalFromProvider = &v
	}
	return &cp
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case ai.JsonObject:
		if x == nil {
			return ai.JsonObject(nil)
		}
		return ai.JsonObject(cloneMap(x))
	case []any:
		if x == nil {
			return []any(nil)
		}
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = cloneAny(elem)
		}
		return out
	case []string:
		return slices.Clone(x)
	case []byte:
		return slices.Clone(x)
	case json.RawMessage:
		return slices.Clone(x)
	default:
		return v
	}
}
