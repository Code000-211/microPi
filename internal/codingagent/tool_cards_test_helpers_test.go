package codingagent

// Shared card-rendering fixtures of the tool-card tests. The Pi oracle comparison tests that used them were removed with the rest of the
// oracle apparatus; the render path the remaining tests use stays.

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/testbudget"
	"github.com/MichaelKinsy/PiG/tui"
)

// renderRequestWatcher is the TUI a probe's card asks for repaints. The edit call's preview computes off the UI loop and, once it has stored
// the preview the next draw shows, asks for a repaint (editRenderCall). That request is the signal Settle waits for: the preview can land
// before the card's first frame is drawn, so a frame that differs from the first one is not a signal that the preview ever lands.
type renderRequestWatcher struct {
	tui.TUI
	requests chan struct{}
}

func (w *renderRequestWatcher) RequestRender(force ...bool) {
	select {
	case w.requests <- struct{}{}:
	default:
	}
	w.TUI.RequestRender(force...)
}

// toolCardClockStart is the Unix millisecond each probe's card clock starts at, on both sides (builtin_tool_cards.mjs).
const toolCardClockStart = 1_700_000_000_000

type toolCardResult struct {
	Content []map[string]any `json:"content"`
	IsError bool             `json:"isError"`
	Details map[string]any   `json:"details,omitempty"`
}

type toolCardProbe struct {
	Tool    string          `json:"tool"`
	Args    map[string]any  `json:"args"`
	Result  *toolCardResult `json:"result"`
	Partial bool            `json:"partial"`
	// Streaming draws the call while its arguments still arrive: no execution start and no completed arguments on either side.
	Streaming bool `json:"streaming,omitempty"`
	NoImages  bool `json:"noImages"`
	// Images is the terminal image protocol the card sees ("" shows image fallback text only).
	Images   string `json:"images,omitempty"`
	Expanded bool   `json:"expanded"`
	Width    int    `json:"width"`
	Theme    string `json:"theme"`
	CWD      string `json:"cwd"`
	// Hyperlinks is the terminal's OSC 8 support, which the path in a call header links through (renderToolPath).
	Hyperlinks bool `json:"hyperlinks,omitempty"`
	// DocsPage names a page of the documentation root (README.md, docs/x.md); the Pi oracle reads it from Pi's package and Args holds PiG's page.
	DocsPage string `json:"docsPage,omitempty"`
	// Settle waits for the edit call's diff preview before the card is drawn.
	Settle bool `json:"settle,omitempty"`
	// Bindings are user keybindings (the expand hint names the keys bound to app.tools.expand).
	Bindings map[string][]string `json:"bindings,omitempty"`
	// ElapsedMs is how far the card clock moves between the start event and the result: both sides fix the clock
	// (toolTimerNow, Date.now()) so the bash card's Elapsed and Took rows show this span, not the scheduler's.
	ElapsedMs int64 `json:"elapsedMs"`
	// NoDefinition draws a grep, find or ls card from the built-in renderers by tool name (withBuiltInRenderers), as for a call whose
	// tool has no registered definition; the Pi oracle never sees it.
	NoDefinition bool `json:"-"`
}

// renderBuiltinToolCards drives one card per probe through the interactive mode's tool events and returns its rows.
func renderBuiltinToolCards(t *testing.T, probes []toolCardProbe) [][]string {
	t.Helper()
	// A preview that never lands is a hang, not a slow machine: the wait for its repaint ends at the test's hang bound.
	waitCtx := testbudget.Context(t)
	restoreStartupTheme(t)
	tui.SetCapabilities(tui.TerminalCapabilities{TrueColor: true})
	t.Cleanup(func() { tui.SetAppKeyTextResolver(nil) })
	// The card clock reads cardClock, which stands at the probe's start until its result lands, as the Pi probe moves Date.now().
	var cardClock atomic.Int64
	previousNow := toolTimerNow
	t.Cleanup(func() { toolTimerNow = previousNow })
	toolTimerNow = func() time.Time { return time.UnixMilli(cardClock.Load()) }
	out := make([][]string, len(probes))
	for i, probe := range probes {
		tui.SetTheme(probe.Theme)
		tui.SetCapabilities(tui.TerminalCapabilities{TrueColor: true, Hyperlinks: probe.Hyperlinks})
		installCardBindings(t, probe)
		raw, _ := json.Marshal(probe.Args)
		// A session registers bash, powershell, grep, find and ls as tool definitions; bindToolCard gives read, write and edit their built-in definitions.
		var definition *extension.ToolDefinition
		if !probe.NoDefinition && slices.Contains([]string{"bash", "powershell", "grep", "find", "ls"}, probe.Tool) {
			base := baseToolDefinition(probe.Tool)
			definition = &base
		}
		cardClock.Store(toolCardClockStart)
		f := toolComponentRaw(t, probe.Tool, "id1", raw, definition)
		var watcher *renderRequestWatcher
		if probe.Settle {
			watcher = &renderRequestWatcher{TUI: f.mode.tuiInst, requests: make(chan struct{}, 1)}
			f.mode.tuiInst = watcher
		}
		if !probe.Streaming {
			f.mode.handleAgentEvent(agent.ToolExecutionStartEvent{ToolCallID: f.id, ToolName: f.name, Args: raw})
			if probe.Tool == "write" {
				// The Pi probe completes the arguments of every call, and the write card draws a complete call unlike a streaming one for a path whose language lookup throws.
				f.card.SetArgsComplete()
			}
		}
		if probe.Settle {
			f.card.SetArgsComplete()
			// As the Pi probe does, wait for the preview before the result lands. A result drawn first would start the preview inside the event handler,
			// and its request could arrive before the drain below, which then waits for a repaint that already happened.
			select {
			case <-watcher.requests:
			default:
			}
			f.card.Render(probe.Width)
			select {
			case <-watcher.requests:
			case <-waitCtx.Done():
				t.Fatalf("probe %d: the edit preview never asked for a repaint: %v", i, context.Cause(waitCtx))
			}
		}
		cardClock.Store(toolCardClockStart + probe.ElapsedMs)
		if r := probe.Result; r != nil {
			var content []ai.ToolResultMessageContent
			for _, block := range r.Content {
				if block["type"] == "image" {
					content = append(content, ai.ImageContent{Data: block["data"].(string), MimeType: block["mimeType"].(string)})
					continue
				}
				content = append(content, ai.TextContent{Text: block["text"].(string)})
			}
			var details any
			if r.Details != nil {
				details = r.Details
			}
			if probe.Partial {
				f.mode.handleAgentEvent(agent.ToolExecutionUpdateEvent{ToolCallID: f.id, ToolName: f.name, PartialResult: agent.AgentToolResult{Content: []ai.ToolResultMessageContent{}}})
			} else {
				f.mode.handleAgentEvent(agent.ToolExecutionEndEvent{ToolCallID: f.id, ToolName: f.name, IsError: r.IsError, Result: agent.AgentToolResult{Content: content, Details: details, IsError: r.IsError}})
			}
		}
		if probe.NoImages {
			f.card.SetShowImages(false)
		}
		f.card.SetExpanded(probe.Expanded)
		out[i] = f.card.Render(probe.Width)
		if probe.Result == nil || probe.Partial {
			// A running bash card ticks its elapsed time until a final result renders (Pi's bash.ts setInterval); finish the card so its ticker does not outlive the test.
			t.Cleanup(func() {
				f.mode.handleAgentEvent(agent.ToolExecutionEndEvent{ToolCallID: f.id, ToolName: f.name, Result: agent.AgentToolResult{Content: []ai.ToolResultMessageContent{}}})
				f.card.Render(probe.Width)
			})
		}
	}
	return out
}

// installCardBindings installs the interactive mode's merged tui and app table with the probe's user bindings, which the hints read.
// The process-wide keybindings are restored when the test ends, so a rebound expand key does not reach later tests.
func installCardBindings(t *testing.T, probe toolCardProbe) {
	t.Helper()
	restoreTUIKeybindings(t)
	userBindings := map[string][]KeyID{}
	for action, keys := range probe.Bindings {
		userBindings[action] = []KeyID{}
		for _, key := range keys {
			userBindings[action] = append(userBindings[action], KeyID(key))
		}
	}
	NewKeybindingsManagerFromBindings(userBindings, "")
}
