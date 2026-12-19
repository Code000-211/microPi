package codingagent

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/tui"
)

const (
	skCtrlS = "\x13"
	skCtrlD = "\x04"
	skEnter = "\r"
)

func sessionPlain(line string) string { return treePlain(line) }

func sessionFrameText(frame []string) string {
	plain := make([]string, len(frame))
	for i, line := range frame {
		plain[i] = sessionPlain(line)
	}
	return strings.Join(plain, "\n")
}

// A confirmed delete reports its outcome in the header (session-selector.ts:836-860): trash and unlink successes in the accent colour with
// their own messages, a failure in the error colour with "Failed to delete: " and the error text ("Unknown error" when there is none). The
// outcomes are driven through the injected delete operation.
func TestSessionSelectorDeleteOutcomeReportsInTheHeader(t *testing.T) {
	restoreStartupTheme(t)
	previousKeys := tui.GetTUIKeybindings()
	t.Cleanup(func() {
		tui.SetTUIKeybindings(previousKeys)
	})
	tui.SetCapabilities(tui.TerminalCapabilities{TrueColor: true})
	tui.SetTheme("dark")
	DefaultKeybindingsManager().syncToTUI()
	_, big, _ := sessionOracleFixtures()
	toSessions := func() ([]SessionInfo, error) {
		var out []SessionInfo
		for _, s := range big {
			modified, _ := time.Parse("2006-01-02T15:04:05.000Z", s.Modified)
			out = append(out, SessionInfo{Path: s.Path, ID: s.ID, CWD: s.CWD, Name: s.Name, Created: modified, Modified: modified, MessageCount: s.MessageCount, FirstMessage: s.FirstMessage, AllMessagesText: s.AllMessagesText})
		}
		return out, nil
	}
	th := tui.ActiveTheme()
	for _, tc := range []struct {
		name   string
		result sessionDeleteResult
		want   string
		color  string
	}{
		{"trash", sessionDeleteResult{ok: true, method: sessionDeleteTrash}, "Session moved to trash", th.Accent},
		{"unlink", sessionDeleteResult{ok: true, method: sessionDeleteUnlink}, "Session deleted", th.Accent},
		{"failure", sessionDeleteResult{error: "disk on fire"}, "Failed to delete: disk on fire", th.Error},
		{"failure without text", sessionDeleteResult{}, "Failed to delete: Unknown error", th.Error},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deleted []string
			selector := newLoadedSessionSelector(toSessions, toSessions, nil, nil, "", DefaultKeybindingsManager())
			selector.deleteSession = func(path string) sessionDeleteResult { deleted = append(deleted, path); return tc.result }
			selector.HandleInput(skCtrlS)
			selector.HandleInput(skCtrlD)
			selector.HandleInput(skEnter)
			selector.drainLoadUpdates()
			if !slices.Equal(deleted, []string{"/work/sessions/s00.jsonl"}) {
				t.Fatalf("deleted %q, want the highlighted session once", deleted)
			}
			var status string
			for _, line := range selector.Render(100) {
				if strings.Contains(sessionPlain(line), tc.want) {
					status = line
				}
			}
			if status == "" || !strings.Contains(status, tc.color) {
				t.Errorf("header status %q lacks %q in colour %q:\n%s", status, tc.want, tc.color, strings.Join(selector.Render(100), "\n"))
			}
			if strings.Contains(sessionFrameText(selector.Render(100)), "Delete session?") {
				t.Error("the confirmation stays open after the outcome")
			}
		})
	}
}
