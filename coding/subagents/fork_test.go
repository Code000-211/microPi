// SPDX-License-Identifier: MIT

package subagents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

type capturedLLMRequest struct {
	SessionID    string
	SystemPrompt string
	ToolSchemas  []ai.ToolSchema
	Messages     []ai.Message
	Canonical    []byte
}

type capturingForkProvider struct {
	mu        sync.Mutex
	requests  []capturedLLMRequest
	responder func(reqNum int, msgs []ai.Message) *ai.AssistantMessage
}

func (p *capturingForkProvider) ID() string   { return "faux-fork" }
func (p *capturingForkProvider) Close() error { return nil }

func (p *capturingForkProvider) Stream(_ context.Context, transcript ai.TranscriptContext, opts ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	msgs := transcript.Messages()
	var sysPrompt string
	var toolSchemas []ai.ToolSchema
	if len(msgs) > 0 {
		if sm, ok := msgs[0].(ai.SystemMessage); ok {
			sysPrompt = flattenSystemMessage(sm)
			toolSchemas = sm.ToolsAdded
		}
	}
	canonical := canonicalizePrefix(sysPrompt, toolSchemas, msgs)

	p.mu.Lock()
	n := len(p.requests) + 1
	p.requests = append(p.requests, capturedLLMRequest{
		SessionID:    opts.SessionID,
		SystemPrompt: sysPrompt,
		ToolSchemas:  toolSchemas,
		Messages:     msgs,
		Canonical:    canonical,
	})
	respFn := p.responder
	p.mu.Unlock()

	var msg *ai.AssistantMessage
	if respFn != nil {
		msg = respFn(n, msgs)
	}
	if msg == nil {
		reply := fmt.Sprintf("ack#%d (history_msgs=%d)", n, len(msgs))
		msg = &ai.AssistantMessage{
			Provider:   p.ID(),
			Model:      "faux-fork-1",
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: reply}},
		}
	}
	stream := ai.NewAssistantMessageEventStream()
	_ = stream.Push(ai.StartEvent{Partial: msg})
	for i, blk := range msg.Content {
		switch b := blk.(type) {
		case ai.TextContent:
			_ = stream.Push(ai.TextStartEvent{ContentIndex: i})
			_ = stream.Push(ai.TextDeltaEvent{ContentIndex: i, Delta: b.Text})
			_ = stream.Push(ai.TextEndEvent{ContentIndex: i, Content: b.Text})
		case ai.ToolCall:
			_ = stream.Push(ai.ToolCallStartEvent{ContentIndex: i})
			_ = stream.Push(ai.ToolCallEndEvent{ContentIndex: i, ToolCall: b})
		}
	}
	if msg.StopReason == ai.StopReasonError || msg.StopReason == ai.StopReasonAborted {
		_ = stream.Push(ai.ErrorEvent{Reason: msg.StopReason, Error: msg})
	} else {
		_ = stream.Push(ai.DoneEvent{Reason: msg.StopReason, Message: msg})
	}
	return stream, nil
}

func (p *capturingForkProvider) snapshot() []capturedLLMRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]capturedLLMRequest, len(p.requests))
	copy(out, p.requests)
	return out
}

func flattenSystemMessage(sm ai.SystemMessage) string {
	var b strings.Builder
	if t, ok := sm.Content.(ai.SystemText); ok {
		b.WriteString(string(t))
	}
	for _, s := range sm.Sections {
		b.WriteString("\n[")
		b.WriteString(s.Name)
		b.WriteString("]\n")
		if s.Value != nil {
			b.WriteString(*s.Value)
		}
	}
	return b.String()
}

// canonicalizePrefix serializes (systemPrompt, toolSchemas, messages) ignoring per-request timestamps
// so KV-cache prefix byte identity is measured deterministically.
func canonicalizePrefix(sysPrompt string, tools []ai.ToolSchema, msgs []ai.Message) []byte {
	type normMsg struct {
		Role    string `json:"role"`
		Payload any    `json:"payload"`
	}
	normMsgs := make([]normMsg, 0, len(msgs))
	for _, m := range msgs {
		switch v := m.(type) {
		case ai.SystemMessage:
			v.Timestamp = 0
			normMsgs = append(normMsgs, normMsg{Role: "system", Payload: v})
		case ai.UserMessage:
			v.Timestamp = 0
			normMsgs = append(normMsgs, normMsg{Role: "user", Payload: v})
		case ai.AssistantMessage:
			v.Timestamp = 0
			normMsgs = append(normMsgs, normMsg{Role: "assistant", Payload: v})
		case ai.ToolResultMessage:
			v.Timestamp = 0
			normMsgs = append(normMsgs, normMsg{Role: "toolResult", Payload: v})
		}
	}
	raw, _ := json.Marshal(struct {
		System   string          `json:"system"`
		Tools    []ai.ToolSchema `json:"tools"`
		Messages []normMsg       `json:"messages"`
	}{
		System:   sysPrompt,
		Tools:    tools,
		Messages: normMsgs,
	})
	return raw
}

func longestCommonPrefixBytes(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func newCapturingRootSession(t *testing.T, prov *capturingForkProvider) *coding.Session {
	t.Helper()
	cwd := t.TempDir()
	agentDir := t.TempDir()
	model := &ai.Model{
		ID:          "faux-fork-1",
		DisplayName: "Faux Fork 1",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
			Reasoning:  true,
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 128000,
			MaxThinking:   ai.ThinkingLevelHigh,
		},
	}
	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions:             true,
			NoThemes:                 true,
			ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
			AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	res, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    model,
	})
	if err != nil {
		svcs.Close()
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	if err := res.Session.BindExtensions(context.Background(), coding.ExtensionBindings{Mode: extension.ModePrint}); err != nil {
		_ = res.Session.Close()
		svcs.Close()
		t.Fatalf("BindExtensions: %v", err)
	}
	t.Cleanup(func() {
		ReleaseSession(res.Session)
		_ = res.Session.Close()
		svcs.Close()
	})
	return res.Session
}

// Guards Item 10: 5-turn parent (~4k+ tokens) -> fork: true shares 100% byte-identical prefix
// (systemPrompt, toolSchemas, completed turns) vs 0% for fork: false; measures shared prefix ratio.
func TestSubagentFork_EmpiricalKVCachePrefixIdentity(t *testing.T) {
	prov := &capturingForkProvider{}
	root := newCapturingRootSession(t, prov)

	// Run 5 multi-turn exchanges (~4,000+ tokens of context).
	for i := 1; i <= 5; i++ {
		payload := fmt.Sprintf("Turn %d context block: %s", i, strings.Repeat("architecture-design-detail ", 120))
		if _, err := root.Send(context.Background(), payload); err != nil {
			t.Fatalf("parent turn %d: %v", i, err)
		}
	}

	parentReqs := prov.snapshot()
	if len(parentReqs) < 5 {
		t.Fatalf("expected >=5 parent requests, got %d", len(parentReqs))
	}
	parentLast := parentReqs[len(parentReqs)-1]
	parentFullMsgs := root.Messages()
	// Canonical prefix of parent's completed history (all messages currently in parent).
	parentCompletedLLM := make([]ai.Message, 0, len(parentFullMsgs))
	parentCompletedLLM = append(parentCompletedLLM, parentLast.Messages...)
	// Append the final assistant message from parent's last turn to compare against child's seeded prefix.
	if last := parentFullMsgs[len(parentFullMsgs)-1]; last.Assistant != nil {
		parentCompletedLLM = append(parentCompletedLLM, agent.ConvertToLLM([]agent.AgentMessage{last})...)
	}

	mgr := ForSession(root)

	// 1. Fresh spawn (fork: false).
	freshRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		TypeName: "self",
		Role:     "fresh-worker",
		Prompt:   "Analyze module X",
		Fork:     false,
		OneShot:  true,
	})
	if err != nil {
		t.Fatalf("fresh InvokeAndWait: %v", err)
	}
	if freshRes.CachePrefixShared || freshRes.ForkedPrefixMessages != 0 {
		t.Fatalf("expected fresh spawn not to share cache prefix, got %+v", freshRes)
	}
	allAfterFresh := prov.snapshot()
	freshReq := allAfterFresh[len(allAfterFresh)-1]

	// 2. Forked spawn (fork: true, omitted TypeName defaults to "self").
	forkRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		Role:    "forked-worker",
		Prompt:  "Analyze module X with full parent context",
		Fork:    true,
		OneShot: true,
	})
	if err != nil {
		t.Fatalf("fork InvokeAndWait: %v", err)
	}
	if forkRes.TypeName != "self" {
		t.Fatalf("expected omitted TypeName on fork to default to 'self', got %q", forkRes.TypeName)
	}
	if !forkRes.CachePrefixShared {
		t.Fatalf("expected CachePrefixShared=true for self fork, got %+v", forkRes)
	}
	if forkRes.ForkedPrefixMessages != len(parentFullMsgs) {
		t.Fatalf("expected ForkedPrefixMessages=%d, got %d", len(parentFullMsgs), forkRes.ForkedPrefixMessages)
	}

	allAfterFork := prov.snapshot()
	forkReq := allAfterFork[len(allAfterFork)-1]

	// Verify 100% byte-identical prefix between parent's completed transcript and child's seeded prefix.
	parentPrefixBytes := canonicalizePrefix(parentLast.SystemPrompt, parentLast.ToolSchemas, parentCompletedLLM)
	if len(forkReq.Messages) <= len(parentCompletedLLM) {
		t.Fatalf("expected fork child to have parent prefix (%d) + new user prompt, got %d (forkRes.Output=%q)", len(parentCompletedLLM), len(forkReq.Messages), forkRes.Output)
	}
	childPrefixBytes := canonicalizePrefix(forkReq.SystemPrompt, forkReq.ToolSchemas, forkReq.Messages[:len(parentCompletedLLM)])
	if !bytes.Equal(parentPrefixBytes, childPrefixBytes) {
		lcp := longestCommonPrefixBytes(parentPrefixBytes, childPrefixBytes)
		t.Fatalf("fork child prefix diverged at byte %d of %d!\nparent: %s\nchild:  %s",
			lcp, len(parentPrefixBytes),
			string(parentPrefixBytes[max(0, lcp-80):min(len(parentPrefixBytes), lcp+80)]),
			string(childPrefixBytes[max(0, lcp-80):min(len(childPrefixBytes), lcp+80)]))
	}

	// Compare fresh vs forked prefix sharing against parent's last request.
	forkSharedBytes := longestCommonPrefixBytes(parentLast.Canonical, forkReq.Canonical)
	freshSharedBytes := longestCommonPrefixBytes(parentLast.Canonical, freshReq.Canonical)
	forkPrefixPct := float64(len(childPrefixBytes)) * 100 / float64(len(forkReq.Canonical))
	freshPrefixPct := float64(freshSharedBytes) * 100 / float64(len(freshReq.Canonical))

	if forkPrefixPct < 80.0 {
		t.Fatalf("expected >80%% shared prefix token ratio on 5-turn fork, got %.1f%%", forkPrefixPct)
	}
	if freshReq.SystemPrompt == parentLast.SystemPrompt {
		t.Fatalf("expected fresh spawn to have distinct system prompt from parent")
	}

	t.Logf("EMPIRICAL_10: parent_turns=5 parent_prefix_bytes=%d (~%d tok) fork_prefix_exact_match=100%% fork_shared_ratio=%.1f%% (lcp_vs_last=%d B) vs fresh_lcp=%d B (%.1f%%)",
		len(parentPrefixBytes), len(parentPrefixBytes)/4, forkPrefixPct, forkSharedBytes, freshSharedBytes, freshPrefixPct)
}

// Guards Item 10: mid-turn unbalanced tool call is stripped cleanly so forked child has 0 orphaned tool calls.
func TestSubagentFork_UnbalancedMidTurnStripped(t *testing.T) {
	msgs := []agent.AgentMessage{
		{System: &ai.SystemMessage{Content: ai.SystemText("sys")}},
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText("turn 1")}},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-1", Name: "read", Arguments: map[string]any{"path": "a.go"}},
			},
		}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "tc-1", ToolName: "read"}},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done turn 1"}},
		}},
		// In-flight unbalanced turn (parent calling invoke_subagent right now!).
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText("turn 2")}},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-inflight", Name: "invoke_subagent", Arguments: map[string]any{"fork": true}},
			},
		}},
	}

	prefix := completedTurnPrefix(msgs)
	if len(prefix) != 5 {
		t.Fatalf("expected completedTurnPrefix to keep 5 messages (stripping in-flight turn), got %d", len(prefix))
	}
	// Verify 0 orphaned tool calls and deep-clone isolation.
	orphaned := 0
	for i, m := range prefix {
		if m.Assistant != nil {
			for _, blk := range m.Assistant.Content {
				if tc, ok := blk.(ai.ToolCall); ok {
					found := false
					for j := i + 1; j < len(prefix) && prefix[j].ToolResult != nil; j++ {
						if prefix[j].ToolResult.ToolCallID == tc.ID {
							found = true
							break
						}
					}
					if !found {
						orphaned++
					}
				}
			}
		}
	}
	if orphaned != 0 {
		t.Fatalf("expected 0 orphaned tool calls, got %d", orphaned)
	}
	// Mutate cloned prefix and ensure original is unaffected.
	prefix[1].User.Content = ai.UserText("mutated")
	if msgs[1].User.Content != ai.UserText("turn 1") {
		t.Fatalf("completedTurnPrefix did not deep-clone messages!")
	}
}

// Guards Item 10: nested fork (root -> child -> grandchild) reads prefix from parent subagent session.
func TestSubagentFork_NestedFork(t *testing.T) {
	prov := &capturingForkProvider{}
	root := newCapturingRootSession(t, prov)
	if _, err := root.Send(context.Background(), "root turn 1"); err != nil {
		t.Fatalf("root Send: %v", err)
	}
	mgr := ForSession(root)

	childRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		TypeName: "self",
		Role:     "child",
		Prompt:   "child turn 1",
		Fork:     true,
		Depth:    1,
	})
	if err != nil {
		t.Fatalf("child fork: %v", err)
	}
	if childRes.ForkedPrefixMessages == 0 {
		t.Fatalf("expected non-zero forked prefix for child")
	}

	grandRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		TypeName: "self",
		Role:     "grandchild",
		Prompt:   "grandchild turn 1",
		Fork:     true,
		ParentID: childRes.ID,
		Depth:    2,
		OneShot:  true,
	})
	if err != nil {
		t.Fatalf("grandchild fork: %v", err)
	}
	// Grandchild must inherit MORE messages than child (child's seeded prefix + child's own turn).
	if grandRes.ForkedPrefixMessages <= childRes.ForkedPrefixMessages {
		t.Fatalf("expected grandchild prefix (%d) > child prefix (%d)", grandRes.ForkedPrefixMessages, childRes.ForkedPrefixMessages)
	}
	if !grandRes.CachePrefixShared {
		t.Fatalf("expected grandchild CachePrefixShared=true, got %+v", grandRes)
	}
}

// Guards Item 10: MICROPI_SUBAGENT_CACHE_REUSE=0 and subagents.cacheReuse=false disable cache reuse cleanly.
func TestSubagentFork_KillSwitch(t *testing.T) {
	if !(Config{}).CacheReuseEnabled() {
		t.Fatal("default Config.CacheReuseEnabled() must be true")
	}
	f := false
	if (Config{CacheReuse: &f}).CacheReuseEnabled() {
		t.Fatal("Config{CacheReuse: false}.CacheReuseEnabled() must be false")
	}

	t.Setenv("MICROPI_SUBAGENT_CACHE_REUSE", "0")
	prov := &capturingForkProvider{}
	root := newCapturingRootSession(t, prov)
	mgr := ForSession(root)

	_, err := mgr.Invoke(context.Background(), InvokeSpec{
		Role:   "forked",
		Prompt: "should fail when disabled",
		Fork:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "MICROPI_SUBAGENT_CACHE_REUSE=0") {
		t.Fatalf("expected MICROPI_SUBAGENT_CACHE_REUSE=0 disabled error, got %v", err)
	}
}

// Guards Item 10 (Iter 2): forked read-only research subagent preserves CachePrefixShared=true
// and byte-identical prefix while edit, write, write_stdin, bash(tty: true), mutating bash,
// and invoke_subagent are all blocked at execution time. Also verifies explicit RoleSpec.Tools allowlist.
func TestSubagentFork_ReadOnlyRoleIsolationPreservesPrefix(t *testing.T) {
	var scriptMu sync.Mutex
	childReqSeen := 0
	var toolResults []ai.ToolResultMessage

	prov := &capturingForkProvider{}
	prov.responder = func(reqNum int, msgs []ai.Message) *ai.AssistantMessage {
		scriptMu.Lock()
		defer scriptMu.Unlock()
		// Request 1 is the parent's initial turn.
		if reqNum == 1 {
			return &ai.AssistantMessage{
				Provider:   prov.ID(),
				Model:      "faux-fork-1",
				StopReason: ai.StopReasonStop,
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "parent turn 1 complete"}},
			}
		}
		// Child turn 1: attempt all forbidden tools in one turn.
		childReqSeen++
		if childReqSeen == 1 {
			return &ai.AssistantMessage{
				Provider:   prov.ID(),
				Model:      "faux-fork-1",
				StopReason: ai.StopReasonToolUse,
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "tc-edit", Name: "edit", Arguments: map[string]any{"path": "a.txt", "oldText": "a", "newText": "b"}},
					ai.ToolCall{ID: "tc-write", Name: "write", Arguments: map[string]any{"path": "b.txt", "content": "hi"}},
					ai.ToolCall{ID: "tc-stdin", Name: "write_stdin", Arguments: map[string]any{"id": "pty1", "chars": "ls\n"}},
					ai.ToolCall{ID: "tc-tty", Name: "bash", Arguments: map[string]any{"command": "echo hi", "tty": true}},
					ai.ToolCall{ID: "tc-mutbash", Name: "bash", Arguments: map[string]any{"command": "rm -rf /tmp/nonexistent-micropi-test"}},
					ai.ToolCall{ID: "tc-sub", Name: "invoke_subagent", Arguments: map[string]any{"subagents": []any{map[string]any{"role": "nested", "prompt": "hi"}}}},
				},
			}
		}
		// Capture tool results returned to the child on its follow-up LLM request.
		if childReqSeen == 2 {
			for _, m := range msgs {
				if tr, ok := m.(ai.ToolResultMessage); ok {
					toolResults = append(toolResults, tr)
				}
			}
			return &ai.AssistantMessage{
				Provider:   prov.ID(),
				Model:      "faux-fork-1",
				StopReason: ai.StopReasonStop,
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "all blocked as expected"}},
			}
		}
		return nil
	}

	root := newCapturingRootSession(t, prov)
	if _, err := root.Send(context.Background(), "parent context turn"); err != nil {
		t.Fatalf("root Send: %v", err)
	}
	parentReqs := prov.snapshot()
	parentLast := parentReqs[len(parentReqs)-1]
	parentFullMsgs := root.Messages()
	parentCompletedLLM := append([]ai.Message(nil), parentLast.Messages...)
	if last := parentFullMsgs[len(parentFullMsgs)-1]; last.Assistant != nil {
		parentCompletedLLM = append(parentCompletedLLM, agent.ConvertToLLM([]agent.AgentMessage{last})...)
	}

	mgr := ForSession(root)
	forkRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "readonly-research",
		Prompt:   "Attempt mutations",
		Fork:     true,
		OneShot:  true,
	})
	if err != nil {
		t.Fatalf("fork InvokeAndWait: %v", err)
	}
	if !forkRes.CachePrefixShared {
		t.Fatalf("expected CachePrefixShared=true for forked research subagent, got %+v", forkRes)
	}

	// Verify byte-identical prefix on child's first request.
	allReqs := prov.snapshot()
	if len(allReqs) < 3 {
		t.Fatalf("expected >=3 requests (parent + child tool call + child final), got %d", len(allReqs))
	}
	childFirstReq := allReqs[1]
	parentPrefixBytes := canonicalizePrefix(parentLast.SystemPrompt, parentLast.ToolSchemas, parentCompletedLLM)
	childPrefixBytes := canonicalizePrefix(childFirstReq.SystemPrompt, childFirstReq.ToolSchemas, childFirstReq.Messages[:len(parentCompletedLLM)])
	if !bytes.Equal(parentPrefixBytes, childPrefixBytes) {
		t.Fatalf("forked research child prefix diverged from parent prefix")
	}

	// Verify all 6 forbidden tool calls were blocked at execution time.
	scriptMu.Lock()
	gotResults := append([]ai.ToolResultMessage(nil), toolResults...)
	scriptMu.Unlock()

	expectedBlocked := map[string]string{
		"tc-edit":    "edit",
		"tc-write":   "write",
		"tc-stdin":   "write_stdin",
		"tc-tty":     "tty",
		"tc-mutbash": "mutating bash",
		"tc-sub":     "invoke_subagent",
	}
	seenBlocked := make(map[string]bool, len(expectedBlocked))
	for _, tr := range gotResults {
		if wantSub, ok := expectedBlocked[tr.ToolCallID]; ok {
			if !tr.IsError {
				t.Errorf("expected tool call %s (%s) to be blocked with IsError=true, got success", tr.ToolCallID, tr.ToolName)
			}
			var txt strings.Builder
			for _, c := range tr.Content {
				if tc, ok := c.(ai.TextContent); ok {
					txt.WriteString(tc.Text)
				}
			}
			if !strings.Contains(strings.ToLower(txt.String()), wantSub) {
				t.Errorf("expected blocked reason for %s to mention %q, got %q", tr.ToolCallID, wantSub, txt.String())
			}
			seenBlocked[tr.ToolCallID] = true
		}
	}
	for id := range expectedBlocked {
		if !seenBlocked[id] {
			t.Errorf("missing tool result for blocked call %s", id)
		}
	}

	// Also verify explicit RoleSpec.Tools allowlist enforcement in fork mode.
	if err := mgr.DefineRole(RoleSpec{
		Name:         "read-only-custom",
		Description:  "Only read tool allowed",
		SystemPrompt: "Only use read.",
		EnableWrite:  true, // intentionally true so only RoleSpec.Tools blocks grep
		Tools:        []string{"read"},
	}); err != nil {
		t.Fatalf("DefineRole: %v", err)
	}
	customStep := 0
	var customResults []ai.ToolResultMessage
	prov.mu.Lock()
	prov.responder = func(_ int, msgs []ai.Message) *ai.AssistantMessage {
		customStep++
		if customStep == 1 {
			return &ai.AssistantMessage{
				Provider:   prov.ID(),
				Model:      "faux-fork-1",
				StopReason: ai.StopReasonToolUse,
				Content: []ai.AssistantContentBlock{
					ai.ToolCall{ID: "tc-grep", Name: "grep", Arguments: map[string]any{"pattern": "foo"}},
				},
			}
		}
		for _, m := range msgs {
			if tr, ok := m.(ai.ToolResultMessage); ok && tr.ToolCallID == "tc-grep" {
				customResults = append(customResults, tr)
			}
		}
		return &ai.AssistantMessage{
			Provider:   prov.ID(),
			Model:      "faux-fork-1",
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
		}
	}
	prov.mu.Unlock()

	customRes, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		TypeName: "read-only-custom",
		Role:     "custom-allowlist",
		Prompt:   "Try grep",
		Fork:     true,
		OneShot:  true,
	})
	if err != nil {
		t.Fatalf("custom fork InvokeAndWait: %v", err)
	}
	if !customRes.CachePrefixShared {
		t.Fatalf("expected CachePrefixShared=true for custom forked subagent")
	}
	if len(customResults) != 1 || !customResults[0].IsError {
		t.Fatalf("expected grep to be blocked by RoleSpec.Tools allowlist in fork mode, got %+v", customResults)
	}
}

// Guards Item 10 (Iter 2): partial tool results (2 calls, 1 result) strip the entire unbalanced
// turn, and cloneAgentMessages recursively deep-clones nested maps/slices in Arguments and Custom.
func TestSubagentFork_PartialToolResultsAndDeepClone(t *testing.T) {
	nestedArgs := map[string]any{
		"nested": map[string]any{"k": "orig"},
		"list":   []any{"a", map[string]any{"x": 1}},
	}
	customMap := map[string]any{
		"meta": map[string]any{"flag": "orig"},
	}
	msgs := []agent.AgentMessage{
		{System: &ai.SystemMessage{Content: ai.SystemText("sys")}},
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText("turn 1")}},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-1", Name: "read", Arguments: nestedArgs},
			},
		}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "tc-1", ToolName: "read"}},
		{Custom: customMap},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonStop,
			Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done turn 1"}},
		}},
		// Partial tool results: 2 tool calls emitted, only 1 tool result arrived!
		{User: &agent.UserMessage{Role: "user", Content: ai.UserText("turn 2")}},
		{Assistant: &agent.AssistantMessage{
			Role:       "assistant",
			StopReason: ai.StopReasonToolUse,
			Content: []ai.AssistantContentBlock{
				ai.ToolCall{ID: "tc-2a", Name: "read", Arguments: map[string]any{"path": "a.go"}},
				ai.ToolCall{ID: "tc-2b", Name: "read", Arguments: map[string]any{"path": "b.go"}},
			},
		}},
		{ToolResult: &agent.ToolResultMessage{ToolCallID: "tc-2a", ToolName: "read"}},
	}

	prefix := completedTurnPrefix(msgs)
	if len(prefix) != 6 {
		t.Fatalf("expected partial tool-result turn stripped (6 messages kept), got %d", len(prefix))
	}

	// Mutate nested ToolCall.Arguments and Custom in cloned prefix and verify parent is untouched.
	clonedTC := prefix[2].Assistant.Content[0].(ai.ToolCall)
	clonedTC.Arguments["nested"].(map[string]any)["k"] = "mutated"
	clonedTC.Arguments["list"].([]any)[0] = "mutated"
	clonedTC.Arguments["list"].([]any)[1].(map[string]any)["x"] = 999
	prefix[4].Custom["meta"].(map[string]any)["flag"] = "mutated"

	if nestedArgs["nested"].(map[string]any)["k"] != "orig" {
		t.Fatalf("nested ToolCall.Arguments map aliased parent memory")
	}
	if nestedArgs["list"].([]any)[0] != "a" || nestedArgs["list"].([]any)[1].(map[string]any)["x"] != 1 {
		t.Fatalf("nested ToolCall.Arguments slice aliased parent memory")
	}
	if customMap["meta"].(map[string]any)["flag"] != "orig" {
		t.Fatalf("nested Custom map aliased parent memory")
	}
}

// Guards Item 10 (Iter 2): forking from an empty parent history reports ForkedPrefixMessages=0 and CachePrefixShared=false.
func TestSubagentFork_EmptyParentHistory(t *testing.T) {
	prov := &capturingForkProvider{}
	root := newCapturingRootSession(t, prov)
	mgr := ForSession(root)

	res, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		Role:    "empty-fork",
		Prompt:  "hello",
		Fork:    true,
		OneShot: true,
	})
	if err != nil {
		t.Fatalf("InvokeAndWait: %v", err)
	}
	if res.ForkedPrefixMessages != 0 || res.CachePrefixShared {
		t.Fatalf("expected ForkedPrefixMessages=0 and CachePrefixShared=false for empty parent, got %+v", res)
	}
}

// Guards Item 10 (Iter 2): overriding Model on fork disables CachePrefixShared while still seeding prefix.
func TestSubagentFork_OverriddenModelDisablesCachePrefixShared(t *testing.T) {
	prov := &capturingForkProvider{}
	altModel := &ai.Model{
		ID:          "faux-fork-2",
		DisplayName: "Faux Fork 2",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: "faux-alt",
			Reasoning:  true,
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 128000,
			MaxThinking:   ai.ThinkingLevelHigh,
		},
	}
	cwd := t.TempDir()
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), []byte(`{"faux-alt":{"type":"api_key","key":"test-key"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	parentModel := &ai.Model{
		ID:          "faux-fork-1",
		DisplayName: "Faux Fork 1",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
			Reasoning:  true,
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 128000,
			MaxThinking:   ai.ThinkingLevelHigh,
		},
	}
	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions:             true,
			NoThemes:                 true,
			ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
			AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	if err := svcs.ModelRuntime().RegisterNativeProvider(&ai.ModelsProvider{
		ID:   "faux-alt",
		Name: "Faux Alt",
		GetModels: func() ([]*ai.Model, error) {
			return []*ai.Model{altModel}, nil
		},
	}); err != nil {
		svcs.Close()
		t.Fatalf("RegisterNativeProvider: %v", err)
	}
	created, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    parentModel,
	})
	if err != nil {
		svcs.Close()
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	if err := created.Session.BindExtensions(context.Background(), coding.ExtensionBindings{Mode: extension.ModePrint}); err != nil {
		_ = created.Session.Close()
		svcs.Close()
		t.Fatalf("BindExtensions: %v", err)
	}
	t.Cleanup(func() {
		ReleaseSession(created.Session)
		_ = created.Session.Close()
		svcs.Close()
	})

	if _, err := created.Session.Send(context.Background(), "parent turn 1"); err != nil {
		t.Fatalf("parent Send: %v", err)
	}
	mgr := ForSession(created.Session)
	res, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		Role:    "alt-model-fork",
		Prompt:  "run on alt model",
		Model:   "faux-alt/faux-fork-2",
		Fork:    true,
		OneShot: true,
	})
	if err != nil {
		t.Fatalf("InvokeAndWait: %v", err)
	}
	if res.Model != "faux-alt/faux-fork-2" {
		t.Fatalf("expected overridden model faux-alt/faux-fork-2, got %q", res.Model)
	}
	if res.ForkedPrefixMessages == 0 {
		t.Fatalf("expected non-zero ForkedPrefixMessages even with model override")
	}
	if res.CachePrefixShared {
		t.Fatalf("expected CachePrefixShared=false when Model is overridden, got %+v", res)
	}
}

// Guards Item 10 (Iter 2): failed or empty child turn must never leak parent's last assistant message.
func TestSubagentFork_FailedChildTurnDoesNotLeakParentReply(t *testing.T) {
	prov := &capturingForkProvider{}
	prov.responder = func(reqNum int, _ []ai.Message) *ai.AssistantMessage {
		if reqNum == 1 {
			return &ai.AssistantMessage{
				Provider:   prov.ID(),
				Model:      "faux-fork-1",
				StopReason: ai.StopReasonStop,
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "PARENT_SECRET_REPLY"}},
			}
		}
		return &ai.AssistantMessage{
			Provider:     prov.ID(),
			Model:        "faux-fork-1",
			StopReason:   ai.StopReasonError,
			ErrorMessage: "simulated child provider failure",
		}
	}
	root := newCapturingRootSession(t, prov)
	if _, err := root.Send(context.Background(), "parent turn"); err != nil {
		t.Fatalf("parent Send: %v", err)
	}
	mgr := ForSession(root)
	res, err := mgr.InvokeAndWait(context.Background(), InvokeSpec{
		Role:    "failing-fork",
		Prompt:  "trigger error",
		Fork:    true,
		OneShot: true,
	})
	if err != nil {
		t.Fatalf("InvokeAndWait: %v", err)
	}
	if strings.Contains(res.Output, "PARENT_SECRET_REPLY") {
		t.Fatalf("failed child turn leaked parent assistant reply: %+v", res)
	}
	if !strings.Contains(res.Error, "simulated child provider failure") {
		t.Fatalf("expected child error to be surfaced, got %+v", res)
	}
}

// Guards Item 10 (Iter 2): concurrent forks from the same parent session are race-free.
func TestSubagentFork_ConcurrentForksRace(t *testing.T) {
	prov := &capturingForkProvider{}
	root := newCapturingRootSession(t, prov)
	for i := 1; i <= 2; i++ {
		if _, err := root.Send(context.Background(), fmt.Sprintf("parent turn %d", i)); err != nil {
			t.Fatalf("parent turn %d: %v", i, err)
		}
	}
	wantPrefixLen := len(root.Messages())
	mgr := ForSession(root)

	const workers = 4
	results := make([]InvokeResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = mgr.InvokeAndWait(context.Background(), InvokeSpec{
				Role:    fmt.Sprintf("concurrent-fork-%d", idx),
				Prompt:  fmt.Sprintf("parallel task %d", idx),
				Fork:    true,
				OneShot: true,
			})
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent fork %d failed: %v", i, errs[i])
		}
		if !results[i].CachePrefixShared || results[i].ForkedPrefixMessages != wantPrefixLen {
			t.Fatalf("concurrent fork %d unexpected result: %+v (want prefix=%d)", i, results[i], wantPrefixLen)
		}
	}
}
