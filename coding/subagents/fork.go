// SPDX-License-Identifier: MIT

package subagents

import (
	"fmt"
	"os"
	"strings"

	"github.com/MichaelKinsy/PiG/agent"
)

// µPi: Item 10 — KV-cache-sharing subagent_fork (inspired by deepseek-harness subagent-fork-in-process).

// SubagentCacheReuseEnabled reports whether subagent prompt-cache reuse (fork mode) is enabled.
// Opt-out via MICROPI_SUBAGENT_CACHE_REUSE=0 or settings.json subagents.cacheReuse=false.
func SubagentCacheReuseEnabled() bool {
	return os.Getenv("MICROPI_SUBAGENT_CACHE_REUSE") != "0"
}

// completedTurnPrefix returns a deep-cloned prefix of msgs ending at the last completed turn
// boundary by delegating to agent.CompletedTurnPrefix.
func completedTurnPrefix(msgs []agent.AgentMessage) []agent.AgentMessage {
	return agent.CompletedTurnPrefix(msgs)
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
