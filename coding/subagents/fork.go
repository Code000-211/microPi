// SPDX-License-Identifier: MIT

package subagents

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: Item 10 — KV-cache-sharing subagent_fork (inspired by deepseek-harness subagent-fork-in-process).

// SubagentCacheReuseEnabled reports whether subagent prompt-cache reuse (fork mode) is enabled.
// Opt-out via MICROPI_SUBAGENT_CACHE_REUSE=0 or settings.json subagents.cacheReuse=false.
func SubagentCacheReuseEnabled() bool {
	return os.Getenv("MICROPI_SUBAGENT_CACHE_REUSE") != "0"
}

// completedTurnPrefix returns a deep-cloned prefix of msgs ending at the last completed turn
// boundary, stripping any unbalanced trailing in-flight assistant tool-call turn (where one or
// more ToolCall blocks lack a corresponding ToolResultMessage) or errored/aborted assistant turn.
func completedTurnPrefix(msgs []agent.AgentMessage) []agent.AgentMessage {
	if len(msgs) == 0 {
		return nil
	}
	lastSafeEnd := 0
	for i := 0; i < len(msgs); i++ {
		asst := msgs[i].Assistant
		if asst == nil {
			continue
		}
		if asst.StopReason == ai.StopReasonError || asst.StopReason == ai.StopReasonAborted {
			// Incomplete or failed assistant turn — stop before it.
			break
		}
		var callIDs []string
		for _, blk := range asst.Content {
			switch c := blk.(type) {
			case ai.ToolCall:
				if c.ID != "" {
					callIDs = append(callIDs, c.ID)
				}
			case *ai.ToolCall:
				if c != nil && c.ID != "" {
					callIDs = append(callIDs, c.ID)
				}
			}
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
		for j < len(msgs) && msgs[j].ToolResult != nil {
			if msgs[j].ToolResult.ToolCallID != "" {
				resolved[msgs[j].ToolResult.ToolCallID] = struct{}{}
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
	return cloneAgentMessages(msgs[:lastSafeEnd])
}

// cloneAgentMessages deep-clones messages so child mutations never alias parent session memory.
func cloneAgentMessages(msgs []agent.AgentMessage) []agent.AgentMessage {
	if len(msgs) == 0 {
		return nil
	}
	out := make([]agent.AgentMessage, len(msgs))
	for i, m := range msgs {
		var cp agent.AgentMessage
		if m.System != nil {
			sys := *m.System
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
			}
			if sys.ToolsRemoved != nil {
				sys.ToolsRemoved = slices.Clone(sys.ToolsRemoved)
			}
			cp.System = &sys
		}
		if m.User != nil {
			u := *m.User
			if blocks, ok := u.Content.(ai.UserContentBlocks); ok {
				u.Content = slices.Clone(blocks)
			}
			cp.User = &u
		}
		if m.Assistant != nil {
			a := *m.Assistant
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
			cp.Assistant = &a
		}
		if m.ToolResult != nil {
			tr := *m.ToolResult
			if tr.Content != nil {
				tr.Content = slices.Clone(tr.Content)
			}
			cp.ToolResult = &tr
		}
		if m.Custom != nil {
			cp.Custom = cloneMap(m.Custom)
		}
		out[i] = cp
	}
	return out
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
	case []any:
		if x == nil {
			return nil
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
	default:
		return v
	}
}

// buildForkUserPrompt delivers subagent runtime identity, role instructions (if any), and the fork
// task in the appended user message after the seeded completedTurnPrefix so Message 0 stays
// byte-identical to the parent for KV-cache prefix reuse.
func buildForkUserPrompt(agentID, roleLabel string, roleSpec RoleSpec, parentID, wtBranch, wtPath, taskPrompt string) string {
	var b strings.Builder
	b.WriteString("<subagent-fork-context>\n")
	fmt.Fprintf(&b, "You are a forked subagent inheriting the parent conversation up to the last completed turn.\n")
	fmt.Fprintf(&b, "- Your hub ID: %s\n", agentID)
	fmt.Fprintf(&b, "- Your role: %s (type: %s)\n", roleLabel, roleSpec.Name)
	fmt.Fprintf(&b, "- Parent recipient ID: %s\n", parentRecipient(parentID))
	if wtBranch != "" {
		fmt.Fprintf(&b, "- Isolated git worktree branch: %s (path: %s)\n", wtBranch, wtPath)
	}
	b.WriteString("- Use send_message to communicate asynchronously with your parent or peers. Your final reply automatically reports back to your parent.\n")
	if roleSpec.Name != "self" && strings.TrimSpace(roleSpec.SystemPrompt) != "" {
		fmt.Fprintf(&b, "\nRole instructions (%s):\n%s\n", roleSpec.Name, strings.TrimSpace(roleSpec.SystemPrompt))
	}
	b.WriteString("</subagent-fork-context>\n\n")
	b.WriteString(taskPrompt)
	return b.String()
}
