package jobs

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// µPi: guards unified hub subagent idle lifecycle, parent/peer mailbox delivery,
// JobReporter wakeup for idle subagents, and KillAll cleanup of idle subagents.
func TestSubagentHubMailboxAndIdleWakeup(t *testing.T) {
	mgr := NewManager()

	var (
		mu        sync.Mutex
		delivered []HubMessage
		killed    bool
	)
	var handle *JobHandle
	handle = mgr.Add(JobSpec{
		Kind:      KindSubagent,
		Role:      "research",
		AgentType: "research",
		Model:     "faux/fast",
		Command:   "inspect hub",
		Deliver: func(msg HubMessage) error {
			mu.Lock()
			delivered = append(delivered, msg)
			mu.Unlock()
			// Simulate waking up on incoming message and reporting back to root.
			handle.Update(func(j *Job) { j.Status = StatusRunning; j.StateDetail = "handling follow-up" })
			return nil
		},
		Kill: func() {
			mu.Lock()
			killed = true
			mu.Unlock()
			handle.End(StatusKilled, nil, "stopped")
		},
		Transcript: func() []TranscriptEntry {
			return []TranscriptEntry{{Role: "assistant", Text: "found 3 callers", Timestamp: time.Now()}}
		},
	}, time.Now())

	if handle.Job.ID != "sub1" {
		t.Fatalf("subagent ID = %q, want sub1", handle.Job.ID)
	}

	// Transition subagent to idle and post a turn report to parent without ending it.
	handle.Update(func(j *Job) {
		j.Status = StatusIdle
		j.StateDetail = ""
	})
	handle.NotifyParent("Analysis done: 3 callers found.")

	if len(mgr.Running()) != 0 {
		t.Fatalf("idle subagent must not count as running: %d", len(mgr.Running()))
	}
	if len(mgr.ActiveSubagents()) != 1 {
		t.Fatalf("expected 1 active subagent, got %d", len(mgr.ActiveSubagents()))
	}
	if !mgr.HasUnreported() {
		t.Fatal("expected HasUnreported = true after NotifyParent")
	}

	// WaitForEnd must return immediately on pending subagent report.
	if outcome := mgr.WaitForEnd(context.Background(), time.Second); outcome != OutcomeEnded {
		t.Fatalf("WaitForEnd outcome = %q, want ended", outcome)
	}
	unreported := mgr.TakeUnreported(ReportedWait)
	if len(unreported) != 1 || unreported[0].ID != "sub1" {
		t.Fatalf("unexpected unreported = %+v", unreported)
	}
	report := FormatJobReport(unreported)
	if !strings.Contains(report, "Subagent sub1 (research, status: idle)") || !strings.Contains(report, "3 callers found") {
		t.Fatalf("unexpected subagent report: %s", report)
	}

	// Send follow-up message from root to idle subagent -> delivers outside mutex & wakes it.
	msg, err := mgr.SendMessage(RootAgentID, "sub1", "check race conditions too")
	if err != nil {
		t.Fatalf("SendMessage(root->sub1): %v", err)
	}
	if msg.From != RootAgentID || msg.To != "sub1" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
	mu.Lock()
	gotDelivered := len(delivered)
	mu.Unlock()
	if gotDelivered != 1 {
		t.Fatalf("delivered count = %d, want 1", gotDelivered)
	}
	if j, ok := mgr.Get("sub1"); !ok || j.Status != StatusRunning {
		t.Fatalf("sub1 status after message = %+v, want running", j)
	}

	// Subagent sends message back to root -> marks unreported and wakes waiters.
	if _, err := mgr.SendMessage("sub1", RootAgentID, "no races detected"); err != nil {
		t.Fatalf("SendMessage(sub1->root): %v", err)
	}
	if !mgr.HasUnreported() {
		t.Fatal("expected HasUnreported = true after subagent message to root")
	}
	if msgs := mgr.Messages("sub1"); len(msgs) != 2 {
		t.Fatalf("Messages(sub1) = %d, want 2", len(msgs))
	}
	if tr := mgr.Transcript("sub1"); len(tr) != 1 || tr[0].Text != "found 3 callers" {
		t.Fatalf("unexpected transcript: %+v", tr)
	}

	// Idle subagent must be stopped by KillAll.
	handle.Update(func(j *Job) { j.Status = StatusIdle })
	mgr.KillAll()
	mu.Lock()
	wasKilled := killed
	mu.Unlock()
	if !wasKilled {
		t.Fatal("expected KillAll to stop idle subagent")
	}
	if j, ok := mgr.Get("sub1"); !ok || j.Status != StatusKilled {
		t.Fatalf("sub1 after KillAll = %+v, want killed", j)
	}
	if _, err := mgr.SendMessage(RootAgentID, "sub1", "after kill"); err == nil {
		t.Fatal("expected error sending message to killed subagent")
	}
}
