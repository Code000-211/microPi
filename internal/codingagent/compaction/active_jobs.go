// SPDX-License-Identifier: MIT

package compaction

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// µPi: Item 6a — snapshot live running background jobs and active subagents into compaction checkpoints
// so the post-compaction model knows which background work is still running (inspired by opencode).

const (
	maxCheckpointBashJobs      = 20
	maxCheckpointSubagents     = 20
	maxCheckpointIdleSubagents = 10
	maxCheckpointCommandChars  = 200
	maxCheckpointTitleChars    = 120

	activeJobsOpenTag  = "<active-background-jobs>"
	activeJobsCloseTag = "</active-background-jobs>"
	subagentsOpenTag   = "<subagents>"
	subagentsCloseTag  = "</subagents>"
)

// FormatActiveJobsCheckpoint snapshots currently running background bash jobs and active subagents
// from mgr as XML-tagged checkpoint sections to append to a compaction summary.
// Returns "" when disabled, mgr is nil, or no live jobs/subagents exist.
func FormatActiveJobsCheckpoint(mgr *jobs.Manager, now time.Time) string {
	if mgr == nil || !ActiveJobsCheckpointEnabled() {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}

	var bashJobs []jobs.Job
	for _, j := range mgr.Running() {
		if j.EffectiveKind() == jobs.KindSubagent {
			continue
		}
		bashJobs = append(bashJobs, j)
	}

	activeSubs := mgr.ActiveSubagents()
	var runningSubs, idleSubs []jobs.Job
	for _, j := range activeSubs {
		if j.Status == jobs.StatusRunning {
			runningSubs = append(runningSubs, j)
		} else {
			idleSubs = append(idleSubs, j)
		}
	}
	// Keep most recently started idle/waiting subagents first when capping idle count.
	slices.SortFunc(idleSubs, func(a, b jobs.Job) int {
		if b.StartedAt.After(a.StartedAt) {
			return 1
		}
		if a.StartedAt.After(b.StartedAt) {
			return -1
		}
		return strings.Compare(a.ID, b.ID)
	})

	if len(bashJobs) == 0 && len(runningSubs) == 0 && len(idleSubs) == 0 {
		return ""
	}

	var b strings.Builder
	if len(bashJobs) > 0 {
		b.WriteString("\n\n")
		b.WriteString(activeJobsOpenTag)
		b.WriteString("\nNOTE: The following background shell jobs are STILL RUNNING across compaction. Use wait to observe completion and do not duplicate them.\n")
		shown := min(len(bashJobs), maxCheckpointBashJobs)
		for _, j := range bashJobs[:shown] {
			elapsed := max(int(now.Sub(j.StartedAt).Seconds()), 0)
			cmd := truncateCheckpointText(j.Command, maxCheckpointCommandChars)
			fmt.Fprintf(&b, "- %s [%s, running %ds]: %s\n", j.ID, j.Status, elapsed, cmd)
		}
		if len(bashJobs) > shown {
			fmt.Fprintf(&b, "- ... and %d more running background job(s)\n", len(bashJobs)-shown)
		}
		b.WriteString(activeJobsCloseTag)
	}

	if len(runningSubs) > 0 || len(idleSubs) > 0 {
		b.WriteString("\n\n")
		b.WriteString(subagentsOpenTag)
		b.WriteString("\nNOTE: The following subagents are STILL ACTIVE across compaction. Do not re-launch them; use send_message or wait for their hub reports.\n")

		totalSubs := len(runningSubs) + len(idleSubs)
		shownRunning := min(len(runningSubs), maxCheckpointSubagents)
		remainingSlots := maxCheckpointSubagents - shownRunning
		shownIdle := min(len(idleSubs), min(maxCheckpointIdleSubagents, remainingSlots))

		writeSub := func(j jobs.Job) {
			role := truncateCheckpointText(j.Role, maxCheckpointTitleChars)
			agentType := truncateCheckpointText(j.AgentType, maxCheckpointTitleChars)
			detail := truncateCheckpointText(j.StateDetail, maxCheckpointTitleChars)
			task := truncateCheckpointText(j.Command, maxCheckpointCommandChars)
			fmt.Fprintf(&b, "- %s [%s]", j.ID, j.Status)
			if role != "" {
				fmt.Fprintf(&b, " role=%q", role)
			}
			if agentType != "" {
				fmt.Fprintf(&b, " type=%s", agentType)
			}
			if detail != "" {
				fmt.Fprintf(&b, " detail=%q", detail)
			}
			if task != "" {
				fmt.Fprintf(&b, ": %s", task)
			}
			b.WriteByte('\n')
		}
		for _, j := range runningSubs[:shownRunning] {
			writeSub(j)
		}
		for _, j := range idleSubs[:shownIdle] {
			writeSub(j)
		}
		if omitted := totalSubs - (shownRunning + shownIdle); omitted > 0 {
			fmt.Fprintf(&b, "- ... and %d more active subagent(s)\n", omitted)
		}
		b.WriteString(subagentsCloseTag)
	}
	return b.String()
}

// StripActiveJobsCheckpoint removes any previously appended <active-background-jobs> and <subagents>
// checkpoint blocks from summary so repeated compactions do not duplicate stale snapshots.
func StripActiveJobsCheckpoint(summary string) string {
	summary = stripTaggedBlock(summary, activeJobsOpenTag, activeJobsCloseTag)
	summary = stripTaggedBlock(summary, subagentsOpenTag, subagentsCloseTag)
	return strings.TrimRight(summary, "\n")
}

func stripTaggedBlock(text, openTag, closeTag string) string {
	for {
		start, end, ok := findLineAnchoredTaggedBlock(text, openTag, closeTag)
		if !ok {
			return text
		}
		before := strings.TrimRight(text[:start], "\n")
		rest := strings.TrimLeft(text[end:], "\n")
		switch {
		case before == "":
			text = rest
		case rest == "":
			text = before
		default:
			text = before + "\n\n" + rest
		}
	}
}

// findLineAnchoredTaggedBlock locates a checkpoint block whose openTag and closeTag each occupy their own line.
// Inline mentions or unclosed tags are left untouched so summary prose is never truncated.
func findLineAnchoredTaggedBlock(text, openTag, closeTag string) (start, end int, ok bool) {
	offset := 0
	for offset < len(text) {
		lineEnd := strings.IndexByte(text[offset:], '\n')
		var line string
		var nextOffset int
		if lineEnd < 0 {
			line = text[offset:]
			nextOffset = len(text)
		} else {
			line = text[offset : offset+lineEnd]
			nextOffset = offset + lineEnd + 1
		}
		if strings.TrimRight(line, "\r") == openTag {
			// Scan forward for a matching closeTag on its own line.
			scan := nextOffset
			for scan < len(text) {
				cEnd := strings.IndexByte(text[scan:], '\n')
				var cLine string
				var cNext int
				if cEnd < 0 {
					cLine = text[scan:]
					cNext = len(text)
				} else {
					cLine = text[scan : scan+cEnd]
					cNext = scan + cEnd + 1
				}
				if strings.TrimRight(cLine, "\r") == closeTag {
					return offset, cNext, true
				}
				scan = cNext
			}
			// Unclosed tag: do not truncate the rest of the summary.
			return 0, 0, false
		}
		offset = nextOffset
	}
	return 0, 0, false
}

func truncateCheckpointText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		runes := []rune(s)
		return string(runes[:maxRunes])
	}
	limit := maxRunes - 3
	count := 0
	for idx := range s {
		if count == limit {
			return s[:idx] + "..."
		}
		count++
	}
	return s
}
