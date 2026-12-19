package codingagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/tui"
)

// chatLineIndex is the index of the chat row whose text, without the padding, is exactly text, or -1.
// untrustedResumedMode is a resumed mode whose project holds resources that need trust and is not trusted, so the trust warning is painted.
func untrustedResumedMode(t *testing.T, build func(sess *Session)) *InteractiveMode {
	t.Helper()
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, CONFIG_DIR_NAME, "extensions"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := resumedModeWithOutputPad(t, 1, build)
	m.opts.CWD = cwd
	m.opts.SettingsManager = NewSettingsManagerWithProjectTrust(cwd, t.TempDir(), false)
	m.opts.ResumePath = m.currentSession().Path()
	m.editor = tui.NewEditor()
	return m
}

func chatLineIndex(chat, text string) int {
	for i, line := range strings.Split(chat, "\n") {
		if strings.TrimSpace(line) == text {
			return i
		}
	}
	return -1
}

// compactionEntriesInFile counts the compaction entries of a session file by its JSON lines: an independent denominator for the Session's own count.
func compactionEntriesInFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		var entry struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Type == "compaction" {
			n++
		}
	}
	return n
}

// The compaction count is every compaction entry of the file: a compaction on a branch the leaf left still counts, though the context entries that are painted
// no longer hold it (interactive-mode.ts renderInitialMessages reads sessionManager.getEntries(), not the context entries).
func TestRenderInitialMessagesCountsEveryCompactionOfTheFile(t *testing.T) {
	var firstID string
	m := untrustedResumedMode(t, func(sess *Session) {
		id, err := sess.AppendMessage(userMsg("first question"))
		if err != nil {
			t.Fatal(err)
		}
		firstID = id
		if _, err := sess.AppendCompaction("summary", id, 100, nil, false, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.AppendMessage(assistantMsg("", ai.TextContent{Text: "abandoned answer"})); err != nil {
			t.Fatal(err)
		}
		if err := sess.SetLeafID(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.AppendMessage(assistantMsg("", ai.TextContent{Text: "kept answer"})); err != nil {
			t.Fatal(err)
		}
	})
	if firstID == "" {
		t.Fatal("the fixture did not build")
	}
	session := m.currentSession()
	for _, entry := range session.GetBranch() {
		if entry.Base().Type == "compaction" {
			t.Fatal("the leaf's branch holds the compaction: the fixture does not abandon it")
		}
	}
	if got := compactionEntriesInFile(t, session.Path()); got != 1 {
		t.Fatalf("the file holds %d compaction entries, want 1", got)
	}
	m.renderInitialMessages()
	chat := renderedChat(m)
	if chatLineIndex(chat, "Session compacted 1 time") < 0 {
		t.Errorf("a compaction on an abandoned branch is not counted:\n%s", chat)
	}
	if strings.Contains(chat, "abandoned answer") || !strings.Contains(chat, "kept answer") {
		t.Errorf("the transcript is not the leaf's context:\n%s", chat)
	}
}

// renderInitialMessages paints after the rows already in the chat, such as the loaded resources, without clearing them, and a Session without entries paints no
// transcript and no status but still the trust warning of the project.
func TestRenderInitialMessagesKeepsTheLoadedRowsAndPaintsAnEmptySession(t *testing.T) {
	m := untrustedResumedMode(t, func(sess *Session) { compactedSession(t, 1)(sess) })
	m.chatContainer.Add(tui.NewText("LOADED-RESOURCES-ROW"))
	m.renderInitialMessages()
	chat := renderedChat(m)
	resources, transcript := strings.Index(chat, "LOADED-RESOURCES-ROW"), strings.Index(chat, "first question")
	if resources != 0 || transcript < 0 || transcript < resources {
		t.Errorf("want the loaded row first and kept, then the transcript:\n%s", chat)
	}

	empty := untrustedResumedMode(t, func(*Session) {})
	empty.renderInitialMessages()
	got := renderedChat(empty)
	if strings.Contains(got, "Session compacted") || !strings.Contains(got, "This project is not trusted.") {
		t.Errorf("an empty Session paints the trust warning alone:\n%s", got)
	}
	if strings.Contains(got, "first question") {
		t.Errorf("an empty Session paints a transcript:\n%s", got)
	}
}
