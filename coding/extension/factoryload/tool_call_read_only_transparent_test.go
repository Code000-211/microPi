package factoryload_test

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/extensiontest"
	"github.com/MichaelKinsy/PiG/coding/extension/host/inproc"
)

// µPi: guards extension.OnReadOnlyTransparentToolCall through factoryload so
// read-only-transparent tool_call handlers stay dispatchable and awaitable while
// keeping inproc.HasNonReadOnlyTransparentHandlers false, and unsubscribe cleanly.
func TestOnReadOnlyTransparentToolCall(t *testing.T) {
	var remove func()
	var called int
	runner := loadWithRunner(t, func(pi extension.API) error {
		remove = extension.OnReadOnlyTransparentToolCall(pi, func(_ context.Context, evt extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			called++
			if custom, ok := evt.(extension.CustomToolCallEvent); ok && custom.ToolName == "write" {
				return extension.ToolCallEventResult{Block: true, Reason: "blocked"}, nil
			}
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	if !runner.HasHandlers("tool_call") {
		t.Fatal("HasHandlers(tool_call) = false, want true")
	}
	if !runner.HasHandlersThatMayAwait("tool_call") {
		t.Fatal("HasHandlersThatMayAwait(tool_call) = false, want true")
	}
	if inproc.HasNonReadOnlyTransparentHandlers(runner, "tool_call") {
		t.Fatal("HasNonReadOnlyTransparentHandlers(tool_call) = true, want false")
	}

	res, err := runner.EmitToolCall(context.Background(), extension.CustomToolCallEvent{
		Type: "tool_call", ToolCallID: "tc1", ToolName: "write",
	})
	if err != nil {
		t.Fatalf("EmitToolCall failed: %v", err)
	}
	if called != 1 || res == nil || !res.Block || res.Reason != "blocked" {
		t.Fatalf("EmitToolCall = (%+v, called=%d), want blocked result", res, called)
	}

	remove()
	if runner.HasHandlers("tool_call") {
		t.Fatal("unsubscribe did not remove the tool_call handler")
	}

	plain := loadWithRunner(t, func(pi extension.API) error {
		pi.OnToolCall(func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	if !inproc.HasNonReadOnlyTransparentHandlers(plain, "tool_call") {
		t.Fatal("regular OnToolCall should report HasNonReadOnlyTransparentHandlers = true")
	}

	mixed := loadWithRunner(t, func(pi extension.API) error {
		extension.OnReadOnlyTransparentToolCall(pi, func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		pi.OnToolCall(func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	})
	if !inproc.HasNonReadOnlyTransparentHandlers(mixed, "tool_call") {
		t.Fatal("mixed transparent + regular OnToolCall should report HasNonReadOnlyTransparentHandlers = true")
	}
}

// µPi: guards fallback to api.OnToolCall for API doubles (such as extensiontest.Fake)
// that do not implement ReadOnlyTransparentToolCallRegistrar.
func TestOnReadOnlyTransparentToolCallFallsBackToOnToolCall(t *testing.T) {
	fake := extensiontest.NewFake()
	extension.OnReadOnlyTransparentToolCall(fake, func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
		return extension.ToolCallEventResult{}, nil
	})
	if len(fake.OnToolCallHandlers) != 1 {
		t.Fatalf("OnToolCallHandlers = %d, want 1", len(fake.OnToolCallHandlers))
	}
}
