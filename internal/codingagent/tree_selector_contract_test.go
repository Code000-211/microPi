package codingagent

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MichaelKinsy/PiG/internal/goroutineid"
	"github.com/MichaelKinsy/PiG/internal/sessionentry"
	"github.com/MichaelKinsy/PiG/tui"
)

type treeOracleNode struct {
	Entry          json.RawMessage   `json:"entry"`
	Children       []*treeOracleNode `json:"children"`
	Label          string            `json:"label,omitempty"`
	LabelTimestamp string            `json:"labelTimestamp,omitempty"`
}

type treeOracleProbe struct {
	Theme           string              `json:"theme"`
	Width           int                 `json:"width"`
	Height          int                 `json:"height"`
	Tree            []*treeOracleNode   `json:"tree"`
	Leaf            string              `json:"leaf,omitempty"`
	InitialSelected string              `json:"initialSelected,omitempty"`
	Filter          string              `json:"filter,omitempty"`
	Bindings        map[string][]string `json:"bindings,omitempty"`
	Keys            []string            `json:"keys"`
	// afterBuild runs in replayTreeContract between building the selector and the first frame.
	afterBuild func()
}

// treeContractTrace is what one run observed: index 0 is the state before any key.
type treeContractTrace struct {
	Steps  [][]string
	Frames [][]string
}

func (tr treeContractTrace) lastFrame() []string { return tr.Frames[len(tr.Frames)-1] }
func (tr treeContractTrace) events() []string    { return tr.Steps[len(tr.Steps)-1] }

// treeSelectedRow is the plain text of the highlighted row after its cursor, or "".
func treeSelectedRow(frame []string) string {
	for _, line := range frame {
		if plain := treePlain(line); strings.HasPrefix(plain, "› ") {
			return strings.TrimPrefix(plain, "› ")
		}
	}
	return ""
}

var treeAPC = regexp.MustCompile("\x1b_[^\x07]*\x07")

// treePlain drops the style sequences and the hardware-cursor markers of one line.
func treePlain(line string) string { return treeAPC.ReplaceAllString(stripANSITest(line), "") }

const (
	tkUp         = "\x1b[A"
	tkDown       = "\x1b[B"
	tkLeft       = "\x1b[D"
	tkRight      = "\x1b[C"
	tkPageUp     = "\x1b[5~"
	tkPageDown   = "\x1b[6~"
	tkEnter      = "\r"
	tkEscape     = "\x1b"
	tkCtrlLeft   = "\x1b[1;5D"
	tkCtrlRight  = "\x1b[1;5C"
	tkAltLeft    = "\x1b[1;3D"
	tkAltRight   = "\x1b[1;3C"
	tkBackspace  = "\x7f"
	tkCtrlD      = "\x04"
	tkCtrlT      = "\x14"
	tkCtrlU      = "\x15"
	tkCtrlL      = "\x0c"
	tkCtrlA      = "\x01"
	tkCtrlO      = "\x0f"
	tkShiftCtrlO = "\x1b[111;6u"
	tkCopy       = "\x18"
)

// replayTreeContract drives PiG's production constructor: callbacks append events and every key is followed by a render.
func replayTreeContract(t *testing.T, probe treeOracleProbe) treeContractTrace {
	t.Helper()
	tui.SetCapabilities(tui.TerminalCapabilities{TrueColor: true})
	tui.SetTheme(probe.Theme)
	bindingMap := map[string][]KeyID{}
	for action, keys := range probe.Bindings {
		bindingMap[action] = []KeyID{}
		for _, key := range keys {
			bindingMap[action] = append(bindingMap[action], KeyID(key))
		}
	}
	km := DefaultKeybindingsManager()
	km.SetUserBindings(bindingMap)
	km.syncToTUI()
	var toSession func(n *treeOracleNode) *SessionTreeNode
	toSession = func(n *treeOracleNode) *SessionTreeNode {
		out := &SessionTreeNode{Entry: sessionentry.DecodeSessionEntry(n.Entry), Label: n.Label, LabelTimestamp: n.LabelTimestamp}
		for _, c := range n.Children {
			out.Children = append(out.Children, toSession(c))
		}
		return out
	}
	roots := make([]*SessionTreeNode, 0, len(probe.Tree))
	for _, r := range probe.Tree {
		roots = append(roots, toSession(r))
	}
	var events []string
	// tree-selector.ts's constructor arms setTimeout(onCancel, 100) for an empty tree. Pi's harness replays synchronously, so that callback runs on its
	// event loop after the replay and no step of Pi's trace holds it. PiG's timer fires on its own goroutine, mid-replay once a slow -race run outlasts
	// 100ms: only the goroutine that replays records an event, so the timer's cancel is neither in the trace nor a race with the replay's reads of it.
	replayer := goroutineid.Current()
	record := func(event string) {
		if goroutineid.Current() == replayer {
			events = append(events, event)
		}
	}
	var leaf, initial *string
	if probe.Leaf != "" {
		leaf = &probe.Leaf
	}
	if probe.InitialSelected != "" {
		initial = &probe.InitialSelected
	}
	selector := NewTreeSelectorComponent(roots, leaf, probe.Height,
		func(id string) { record("select:" + id) },
		func() { record("cancel") },
		func(id string, label *string) {
			text := ""
			if label != nil {
				text = *label
			}
			record("label:" + id + ":" + text)
		}, initial, probe.Filter)
	selector.OnCopy = func(text *string) {
		if text == nil {
			record("copy:")
		} else {
			record("copy:" + *text)
		}
	}
	selector.SetFocused(true)
	if probe.afterBuild != nil {
		probe.afterBuild()
	}
	got := treeContractTrace{Steps: [][]string{append([]string{}, events...)}, Frames: [][]string{piJSONLines(selector.Render(probe.Width))}}
	for _, key := range probe.Keys {
		selector.HandleInput(key)
		got.Steps = append(got.Steps, append([]string{}, events...))
		got.Frames = append(got.Frames, piJSONLines(selector.Render(probe.Width)))
	}
	return got
}

// An empty tree's setTimeout(onCancel, 100) lands in no step of the replay: the fake clock passes the 100ms while the replay is between building
// the selector and its first key, as a slow -race run does; the timer's cancel must stay out of the trace, and recording it from the timer's
// goroutine is what raced the replay's reads of the trace.
func TestTreeContractReplayLeavesTheEmptyTreeSelfCancelOutOfTheTrace(t *testing.T) {
	restoreStartupTheme(t)
	previousKeys := tui.GetTUIKeybindings()
	t.Cleanup(func() { tui.SetTUIKeybindings(previousKeys) })
	synctest.Test(t, func(t *testing.T) {
		got := replayTreeContract(t, treeOracleProbe{Theme: "dark", Width: 100, Height: 40, Keys: []string{tkDown}, afterBuild: func() {
			time.Sleep(150 * time.Millisecond)
			synctest.Wait()
		}})
		if want := [][]string{{}, {}}; !reflect.DeepEqual(got.Steps, want) {
			t.Fatalf("steps = %q, want %q: the empty tree's self-cancel timer reached the trace", got.Steps, want)
		}
	})
}
