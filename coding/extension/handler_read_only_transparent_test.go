package extension_test

import (
	"testing"

	"github.com/MichaelKinsy/PiG/coding/extension"
)

// µPi: guards Extension.HasNonReadOnlyTransparentEventHandlers so early tool execution
// stays enabled only when every tool_call handler was explicitly registered via
// AddReadOnlyTransparentEventHandler, failing closed for regular, JSON/subprocess,
// returnsWithoutAwait, legacy, and mixed registrations.
func TestHasNonReadOnlyTransparentEventHandlers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(e *extension.Extension)
		want  bool
	}{
		{"no handler", func(*extension.Extension) {}, false},
		{"only read-only transparent handlers", func(e *extension.Extension) {
			e.AddReadOnlyTransparentEventHandler("tool_call", 1, noop)
			e.AddReadOnlyTransparentEventHandler("tool_call", 2, noop)
		}, false},
		{"regular handler", func(e *extension.Extension) {
			e.AddEventHandler("tool_call", 1, noop)
		}, true},
		{"JSON subprocess handler", func(e *extension.Extension) {
			e.AddJSONEventHandler("tool_call", 1, noop)
		}, true},
		{"returns-without-await handler is not read-only transparent", func(e *extension.Extension) {
			e.AddEventHandlerReturningWithoutAwait("tool_call", 1, noop)
		}, true},
		{"legacy Handlers entry", func(e *extension.Extension) {
			e.Handlers = map[string][]extension.HandlerFn{"tool_call": {noop}}
		}, true},
		{"mixed transparent and regular", func(e *extension.Extension) {
			e.AddReadOnlyTransparentEventHandler("tool_call", 1, noop)
			e.AddEventHandler("tool_call", 2, noop)
		}, true},
		{"non-transparent handler on another event", func(e *extension.Extension) {
			e.AddReadOnlyTransparentEventHandler("tool_call", 1, noop)
			e.AddEventHandler("session_start", 2, noop)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var e extension.Extension
			tc.build(&e)
			if got := e.HasNonReadOnlyTransparentEventHandlers("tool_call"); got != tc.want {
				t.Errorf("HasNonReadOnlyTransparentEventHandlers(tool_call) = %v, want %v", got, tc.want)
			}
		})
	}

	// Read-only transparency is independent of returnsWithoutAwait.
	var e extension.Extension
	e.AddReadOnlyTransparentEventHandler("tool_call", 1, noop)
	if !e.HasEventHandlers("tool_call") {
		t.Fatal("HasEventHandlers(tool_call) = false, want true")
	}
	if !e.HasEventHandlersThatMayAwait("tool_call") {
		t.Fatal("HasEventHandlersThatMayAwait(tool_call) = false, want true")
	}
}

// µPi: guards that readOnlyTransparent metadata survives ReplaceEventHandlers and
// that removing a non-transparent handler restores transparency without dropping
// the remaining read-only-transparent handler.
func TestReadOnlyTransparentHandlerSurvivesRemovalAndReplacement(t *testing.T) {
	var e extension.Extension
	e.AddReadOnlyTransparentEventHandler("tool_call", 1, noop)
	e.AddEventHandler("tool_call", 2, noop)

	var copied extension.Extension
	copied.ReplaceEventHandlers(&e)
	if !copied.HasNonReadOnlyTransparentEventHandlers("tool_call") {
		t.Fatal("copied registry with a regular handler answered false")
	}

	e.RemoveEventHandler("tool_call", 2)
	if e.HasNonReadOnlyTransparentEventHandlers("tool_call") {
		t.Fatal("after removing regular handler, registry still reported non-transparent")
	}
	if !e.HasEventHandlers("tool_call") {
		t.Fatal("removing regular handler dropped the transparent handler")
	}

	copied.RemoveEventHandler("tool_call", 1)
	if !copied.HasNonReadOnlyTransparentEventHandlers("tool_call") {
		t.Fatal("removing transparent handler dropped regular handler metadata")
	}

	var transparentOnly extension.Extension
	transparentOnly.ReplaceEventHandlers(&e)
	if transparentOnly.HasNonReadOnlyTransparentEventHandlers("tool_call") {
		t.Fatal("ReplaceEventHandlers lost readOnlyTransparent flag")
	}
	if !transparentOnly.HasEventHandlers("tool_call") {
		t.Fatal("ReplaceEventHandlers dropped transparent handler")
	}
}
