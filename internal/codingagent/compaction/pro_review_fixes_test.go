package compaction

import (
	"strings"
	"testing"
)

// µPi: guards Pro-review Blocker 2 — stripTaggedBlock must be line-anchored and never truncate
// summary prose when a tag like <subagents> is mentioned inline or left unclosed.
func TestStripTaggedBlockPreservesInlineAndUnclosedMentions(t *testing.T) {
	prose := "Discussed <subagents> handling in the summary.\nKept important details below."
	if got := StripActiveJobsCheckpoint(prose); got != prose {
		t.Fatalf("inline unclosed <subagents> truncated prose:\ngot:  %q\nwant: %q", got, prose)
	}

	unclosed := "Before\n<active-background-jobs>\nunclosed body\nStill important."
	if got := StripActiveJobsCheckpoint(unclosed); got != unclosed {
		t.Fatalf("unclosed block truncated prose:\ngot:  %q\nwant: %q", got, unclosed)
	}

	inlinePlusReal := "Mentioned <subagents> inline.\nMiddle paragraph.\n\n<subagents>\n- sub1 (running)\n</subagents>"
	got := StripActiveJobsCheckpoint(inlinePlusReal)
	if !strings.Contains(got, "Mentioned <subagents> inline.") || !strings.Contains(got, "Middle paragraph.") {
		t.Fatalf("lost prose before real block: %q", got)
	}
	if strings.Contains(got, "sub1 (running)") {
		t.Fatalf("failed to strip real block: %q", got)
	}
}
