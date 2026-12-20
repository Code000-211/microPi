package memoryext

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// RunCLI executes the standalone `upi memory <subcommand>` CLI outside an interactive session.
// It operates strictly as ActorHuman over the same SQLite store as the TUI and microPi-Desktop.
func RunCLI(ctx context.Context, cwd string, args []string, stdout, stderr io.Writer) int {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}
	rest := []string{}
	if len(args) > 1 {
		rest = args[1:]
	}

	switch sub {
	case "help", "-h", "--help":
		_, _ = fmt.Fprintln(stdout, `Usage: upi memory <command>
Commands:
  status                               Show opt-in status and project/system counts
  enable | disable                     Toggle persistent memory opt-in in memory.json
  review                               List pending proposals awaiting human approval
  due                                  List verified memories due for periodic review
  approve <id> [supersedes_id]         Approve a candidate memory
  confirm <id>                         Confirm a due/stale memory is still valid
  edit <id> <new value...>             Edit a memory value in place
  reject <id> [reason...]              Reject a proposal and record a tombstone
  retract <id> [reason...]             Retract a verified memory and record a tombstone
  forget <id> [reason...]              Delete a memory (with audit precondition)
  blocked                              List active rejected-value tombstones
  unblock <tombstone_id> [reason...]   Lift a rejected-value tombstone
  list [project|system]                List verified memories
  audit                                Show recent mutation audit entries
  rebuild                              Rebuild FTS5 index from retained evidence`)
		return 0

	case "enable", "on":
		if err := SetHostEnabled(true); err != nil {
			_, _ = fmt.Fprintf(stderr, "memory enable: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "Persistent memory enabled (memory.json).")
		return 0

	case "disable", "off":
		if err := SetHostEnabled(false); err != nil {
			_, _ = fmt.Fprintf(stderr, "memory disable: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "Persistent memory disabled.")
		return 0
	}

	snap, err := LoadHostSnapshot(ctx, cwd)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "memory: %v\n", err)
		return 1
	}

	if sub == "status" {
		if !snap.Enabled {
			_, _ = fmt.Fprintf(stdout, "Memory: disabled (opt-in). Scope: %s (+ system)\nRun `upi memory enable` or set MICROPI_MEMORY=on.\n", snap.ScopeKey)
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Memory: enabled | scope=%s | pending=%d | due=%d | verified=%d | blocked=%d\n",
			snap.ScopeKey, snap.PendingCount, snap.DueCount, len(snap.Verified), len(snap.Tombstones))
		return 0
	}

	if !snap.Enabled {
		_, _ = fmt.Fprintln(stderr, "Persistent memory is disabled (opt-in). Run `upi memory enable` first.")
		return 1
	}

	switch sub {
	case "review":
		if len(snap.Candidates) == 0 {
			_, _ = fmt.Fprintln(stdout, "No pending proposals.")
			return 0
		}
		for _, c := range snap.Candidates {
			conflict := ""
			if len(c.ConflictIDs) > 0 {
				conflict = " [conflicts: " + strings.Join(c.ConflictIDs, ",") + "]"
			}
			_, _ = fmt.Fprintf(stdout, "%s [%s|%s] %s (%s): %s%s\n", c.ID, c.ScopeLabel, c.Kind, c.Subject, c.Predicate, c.Value, conflict)
		}
		return 0

	case "due":
		if len(snap.DueForReview) == 0 {
			_, _ = fmt.Fprintln(stdout, "No verified memories due for review.")
			return 0
		}
		for _, m := range snap.DueForReview {
			_, _ = fmt.Fprintf(stdout, "%s [%s|%s] %s (%s): %s (last reviewed: %s)\n",
				m.ID, m.ScopeLabel, m.Kind, m.Subject, m.Predicate, m.Value, m.LastReviewedAt)
		}
		return 0

	case "list":
		scopeFilter := ""
		if len(rest) > 0 {
			scopeFilter = strings.ToLower(strings.TrimSpace(rest[0]))
			if scopeFilter != "" && scopeFilter != "project" && scopeFilter != "system" {
				_, _ = fmt.Fprintf(stderr, "Usage: upi memory list [project|system]\n")
				return 1
			}
		}
		count := 0
		for _, m := range snap.Verified {
			if scopeFilter != "" && m.ScopeLabel != scopeFilter {
				continue
			}
			_, _ = fmt.Fprintf(stdout, "%s [%s|%s] %s (%s): %s\n", m.ID, m.ScopeLabel, m.Kind, m.Subject, m.Predicate, m.Value)
			count++
		}
		if count == 0 {
			_, _ = fmt.Fprintln(stdout, "No verified memories.")
		}
		return 0

	case "blocked", "tombstones":
		if len(snap.Tombstones) == 0 {
			_, _ = fmt.Fprintln(stdout, "No blocked values (tombstones).")
			return 0
		}
		for _, t := range snap.Tombstones {
			_, _ = fmt.Fprintf(stdout, "%s [%s] %s = %q (%s)\n", t.ID, t.ScopeLabel, t.CanonicalKey, t.NormalizedValue, t.Reason)
		}
		return 0

	case "audit":
		if len(snap.Audit) == 0 {
			_, _ = fmt.Fprintln(stdout, "Audit log is empty.")
			return 0
		}
		for _, a := range snap.Audit {
			_, _ = fmt.Fprintf(stdout, "#%d %s [%s|%s] %s target=%s %s\n", a.Seq, a.Timestamp, a.ScopeLabel, a.Actor, a.Action, a.TargetID, a.Reason)
		}
		return 0

	case "approve":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory approve <id> [supersedes_id]")
			return 1
		}
		sup := ""
		if len(rest) >= 2 {
			sup = rest[1]
		}
		if err := HostApprove(ctx, cwd, rest[0], sup); err != nil {
			_, _ = fmt.Fprintf(stderr, "approve: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Approved %s.\n", rest[0])
		return 0

	case "confirm":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory confirm <id>")
			return 1
		}
		if err := HostConfirmReviewed(ctx, cwd, rest[0]); err != nil {
			_, _ = fmt.Fprintf(stderr, "confirm: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Confirmed %s still valid.\n", rest[0])
		return 0

	case "edit":
		if len(rest) < 2 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory edit <id> <new value...>")
			return 1
		}
		if err := HostEdit(ctx, cwd, rest[0], strings.Join(rest[1:], " "), "cli edit"); err != nil {
			_, _ = fmt.Fprintf(stderr, "edit: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Updated %s.\n", rest[0])
		return 0

	case "reject":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory reject <id> [reason...]")
			return 1
		}
		if err := HostReject(ctx, cwd, rest[0], strings.Join(rest[1:], " ")); err != nil {
			_, _ = fmt.Fprintf(stderr, "reject: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Rejected %s and recorded tombstone.\n", rest[0])
		return 0

	case "retract":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory retract <id> [reason...]")
			return 1
		}
		if err := HostRetract(ctx, cwd, rest[0], strings.Join(rest[1:], " ")); err != nil {
			_, _ = fmt.Fprintf(stderr, "retract: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Retracted %s and recorded tombstone.\n", rest[0])
		return 0

	case "forget":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory forget <id> [reason...]")
			return 1
		}
		if err := HostForget(ctx, cwd, rest[0], strings.Join(rest[1:], " ")); err != nil {
			_, _ = fmt.Fprintf(stderr, "forget: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Deleted %s.\n", rest[0])
		return 0

	case "unblock":
		if len(rest) < 1 {
			_, _ = fmt.Fprintln(stderr, "Usage: upi memory unblock <tombstone_id> [reason...]")
			return 1
		}
		if err := HostLiftTombstone(ctx, cwd, rest[0], strings.Join(rest[1:], " ")); err != nil {
			_, _ = fmt.Fprintf(stderr, "unblock: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "Lifted tombstone %s.\n", rest[0])
		return 0

	case "rebuild":
		if err := HostRebuild(ctx, cwd); err != nil {
			_, _ = fmt.Fprintf(stderr, "rebuild: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, "Rebuilt FTS5 index.")
		return 0

	default:
		_, _ = fmt.Fprintf(stderr, "Unknown subcommand %q. Run `upi memory help`.\n", sub)
		return 1
	}
}
