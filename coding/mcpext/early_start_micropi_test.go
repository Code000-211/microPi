package mcpext_test

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/extension/factoryload"
	"github.com/MichaelKinsy/PiG/coding/extension/host/inproc"
	"github.com/MichaelKinsy/PiG/coding/mcpext"
)

// µPi: guards that builtin:mcp registers its tool_call handler as read-only
// transparent (so early tool execution stays active when builtin:mcp is loaded)
// while keeping HasHandlersThatMayAwait("tool_call") true and failing closed
// whenever combined with an opaque OnToolCall extension.
func TestBuiltinMCPToolCallHandlerIsReadOnlyTransparent(t *testing.T) {
	runtime := extension.CreateExtensionRuntime()
	dir := t.TempDir()
	mcpLoaded, err := factoryload.LoadExtensionFromFactory(
		mcpext.CreateMcpExtension(mcpext.Options{
			LoadConfig: func(context.Context) mcpext.LoadedMcpConfig { return mcpext.LoadedMcpConfig{} },
		}),
		dir, extension.CreateEventBus(), runtime, "builtin:mcp",
	)
	if err != nil {
		t.Fatal(err)
	}
	runner := inproc.NewRunner([]extension.Extension{mcpLoaded}, dir, runtime)
	if !runner.HasHandlers("tool_call") {
		t.Fatal("HasHandlers(tool_call) = false, want true")
	}
	if !runner.HasHandlersThatMayAwait("tool_call") {
		t.Fatal("HasHandlersThatMayAwait(tool_call) = false, want true")
	}
	if inproc.HasNonReadOnlyTransparentHandlers(runner, "tool_call") {
		t.Fatal("HasNonReadOnlyTransparentHandlers(runner, tool_call) = true, want false for builtin:mcp alone")
	}

	userLoaded, err := factoryload.LoadExtensionFromFactory(func(pi extension.API) error {
		pi.OnToolCall(func(context.Context, extension.ToolCallEvent) (extension.ToolCallEventResult, error) {
			return extension.ToolCallEventResult{}, nil
		})
		return nil
	}, dir, extension.CreateEventBus(), runtime, "user-guard.go")
	if err != nil {
		t.Fatal(err)
	}
	combined := inproc.NewRunner([]extension.Extension{mcpLoaded, userLoaded}, dir, runtime)
	if !inproc.HasNonReadOnlyTransparentHandlers(combined, "tool_call") {
		t.Fatal("HasNonReadOnlyTransparentHandlers(combined, tool_call) = false, want true when combined with regular OnToolCall")
	}
}
