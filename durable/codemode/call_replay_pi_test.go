package codemode

// pi: packages/durable/src/codemode/codemode.ts

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

// codemode.ts builds the namespaces of the start data from the extensions' declared namespaces: every tool of an extension
// that declares one is in that namespace's `tools`, in registry order (Pi 5e24c6b1f). describeNamespace() answers from them, matching the name or its identifier
// form, and the first match is the one it describes.
func TestDescribeNamespaceListsEveryToolOfItsNamespaceAndMatchesItByIdentifier(t *testing.T) {
	chat := codemodeChatWith(t, ToolOptions{})
	noop := func(context.Context, toolArgs, durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
		return durable.ToolExecutionResult{}, nil
	}
	tools := func(names ...string) []*durable.ToolRegistration {
		var out []*durable.ToolRegistration
		for _, name := range names {
			out = append(out, tool(name, noop, durable.ReplayUnsafe))
		}
		return out
	}
	addNamespaced(t, chat.setup.registry, "mcp:my-github", durable.ToolNamespace{Name: "my-github", Description: "Two words"}, tools("mcp__my_github__a", "mcp__my_github__b", "mcp__my_github__c")...)
	addNamespaced(t, chat.setup.registry, "mcp:slack", durable.ToolNamespace{Name: "slack", Description: "Slack"}, tools("mcp__slack__post")...)
	run := runScript(t, `return {
		byName: await describeNamespace("my-github"),
		byIdentifier: await describeNamespace("my_github"),
		second: await describeNamespace("slack"),
	};`, chat)
	var got map[string]map[string]any
	if err := json.Unmarshal([]byte(scriptHeader.ReplaceAllString(run.text, "")), &got); err != nil {
		t.Fatalf("%q: %v", run.text, err)
	}
	github := map[string]any{"name": "my-github", "description": "Two words", "tools": []any{"mcp__my_github__a", "mcp__my_github__b", "mcp__my_github__c"}}
	slack := map[string]any{"name": "slack", "description": "Slack", "tools": []any{"mcp__slack__post"}}
	for key, want := range map[string]map[string]any{"byName": github, "byIdentifier": github, "second": slack} {
		if !equalJSON(got[key], want) {
			t.Errorf("%s = %s, want %s", key, mustJSON(got[key]), mustJSON(want))
		}
	}
}

// codemode.ts:456-458 `remaining <= 0`: a resume at or past the stored deadline ends the call; one millisecond before it
// does not.
func TestResumeAtTheDeadlineEndsTheCallAndOneMillisecondBeforeDoesNot(t *testing.T) {
	for _, c := range []struct {
		name    string
		advance time.Duration
		expired bool
	}{{"at the deadline", 300 * time.Millisecond, true}, {"one millisecond before it", 299 * time.Millisecond, false}} {
		t.Run(c.name, func(t *testing.T) {
			f := codemodeChat(t)
			clock := newManualClock()
			f.setup.now = clock.now
			f.vm.noTimer.Store(true)
			opened, root := f.restart(t, `// @options: {"timeout_ms": 300}
				await tools.hold({}); await tools.echo({ text: "late" });`, func(harness.Harness, durable.TaskId) {
				clock.advance(c.advance)
			})
			text, isError := resultText(t, root)
			passed := isError && strings.Contains(text, "deadline passed")
			if passed != c.expired {
				t.Errorf("result = %q (error %v), deadline passed = %v, want %v", text, isError, passed, c.expired)
			}
			if ran := f.echoCounts()["late"]; (ran == 0) != c.expired {
				t.Errorf("echo ran %d times, want it to run only when the deadline had not passed", ran)
			}
			mustClose(t, opened)
		})
	}
}

// models.ts MAX_CONCURRENT_MODEL_CALLS = 4 limits `models.classify()` and `models.generateImages()` only: a script's calls of
// ordinary tools all run at once, however many it makes.
func TestOrdinaryToolCallsAreNotLimitedToTheModelCallSlots(t *testing.T) {
	const calls = 6
	var started atomic.Int32
	allStarted := make(chan struct{})
	chat := codemodeChat(t)
	addTool(t, chat.setup.registry, tool("meet", func(ctx context.Context, _ toolArgs, _ durable.ToolExecutionApi) (durable.ToolExecutionResult, error) {
		if started.Add(1) == calls {
			close(allStarted)
		}
		select {
		case <-allStarted:
			return durable.ToolExecutionResult{}, nil
		case <-time.After(10 * time.Second):
			return durable.ToolExecutionResult{}, context.DeadlineExceeded
		}
	}, durable.ReplayUnsafe))
	run := runScript(t, `await Promise.all([1, 2, 3, 4, 5, 6].map((id) => tools.meet({ id }))); return "met";`, chat)
	if run.isError || !strings.Contains(run.text, "met") {
		t.Errorf("result %q (error %v), want all %d calls to run at once", run.text, run.isError, calls)
	}
}
