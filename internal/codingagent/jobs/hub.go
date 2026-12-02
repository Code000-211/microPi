package jobs

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// RootAgentID identifies the top-level parent session in hub mailbox routing.
const RootAgentID = "root"

func (m *Manager) copyWaitersLocked() []*waiterEntry {
	waiters := make([]*waiterEntry, 0, len(m.waiters))
	for w := range m.waiters {
		waiters = append(waiters, w)
	}
	return waiters
}

func notifyWaiters(waiters []*waiterEntry, outcome WaitOutcome) {
	for _, w := range waiters {
		ch := w.endCh
		if outcome == OutcomeWoken {
			ch = w.wakeCh
		}
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Update mutates a non-terminal job under the manager lock and emits an "update" event.
func (h *JobHandle) Update(fn func(*Job)) {
	if h == nil || h.mgr == nil || h.Job == nil || fn == nil {
		return
	}
	h.mgr.updateJob(h.Job.ID, fn)
}

// NotifyParent records a turn result or message from a non-terminal subagent and wakes parent waiters/reporters.
func (h *JobHandle) NotifyParent(summary string) {
	if h == nil || h.mgr == nil || h.Job == nil {
		return
	}
	h.mgr.notifyParent(h.Job.ID, summary)
}

func (m *Manager) updateJob(id string, fn func(*Job)) {
	m.mu.Lock()
	var target *Job
	for _, j := range m.jobs {
		if j.ID == id {
			target = j
			break
		}
	}
	if target == nil || target.Status.IsTerminal() {
		m.mu.Unlock()
		return
	}
	fn(target)
	lis := m.copyListenersLocked()
	snap := *target
	m.mu.Unlock()

	for _, fn := range lis {
		fn(Event{Type: "update", Job: snap})
	}
}

func (m *Manager) notifyParent(id, summary string) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return
	}
	m.mu.Lock()
	var target *Job
	for _, j := range m.jobs {
		if j.ID == id {
			target = j
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return
	}
	if target.PendingReport != "" {
		target.PendingReport += "\n\n---\n\n" + summary
	} else {
		target.PendingReport = summary
	}
	target.LastMessage = summary
	target.ReportedBy = ""
	lis := m.copyListenersLocked()
	snap := *target
	waiters := m.copyWaitersLocked()
	m.mu.Unlock()

	for _, fn := range lis {
		fn(Event{Type: "update", Job: snap})
	}
	notifyWaiters(waiters, OutcomeEnded)
}

// SendMessage routes a message between agents (root <-> subagent, or peer <-> peer) through the hub mailbox.
// Recipient delivery callbacks and listeners always run outside the manager mutex.
func (m *Manager) SendMessage(from, to, body string) (HubMessage, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return HubMessage{}, errors.New("message body is empty")
	}
	if from == "" {
		from = RootAgentID
	}
	if to == "" {
		to = RootAgentID
	}

	m.mu.Lock()
	m.msgSeq++
	msg := HubMessage{
		ID:        fmt.Sprintf("msg%d", m.msgSeq),
		Seq:       m.msgSeq,
		From:      from,
		To:        to,
		Body:      body,
		CreatedAt: time.Now(),
	}

	if to == RootAgentID {
		var sender *Job
		for _, j := range m.jobs {
			if j.ID == from {
				sender = j
				break
			}
		}
		m.appendMessageLocked(msg)
		var snap Job
		var waiters []*waiterEntry
		if sender != nil {
			prefix := fmt.Sprintf("Message from %s", sender.ID)
			if sender.Role != "" {
				prefix = fmt.Sprintf("Message from %s (%s)", sender.ID, sender.Role)
			}
			report := prefix + ":\n" + body
			if sender.PendingReport != "" {
				sender.PendingReport += "\n\n---\n\n" + report
			} else {
				sender.PendingReport = report
			}
			sender.LastMessage = body
			sender.ReportedBy = ""
			snap = *sender
			waiters = m.copyWaitersLocked()
		}
		lis := m.copyListenersLocked()
		m.mu.Unlock()

		msgCopy := msg
		for _, fn := range lis {
			fn(Event{Type: "message", Job: snap, Message: &msgCopy})
			if snap.ID != "" {
				fn(Event{Type: "update", Job: snap})
			}
		}
		if len(waiters) > 0 {
			notifyWaiters(waiters, OutcomeEnded)
		}
		return msg, nil
	}

	var target *Job
	for _, j := range m.jobs {
		if j.ID == to {
			target = j
			break
		}
	}
	spec, hasSpec := m.specs[to]
	if target == nil {
		m.mu.Unlock()
		return HubMessage{}, fmt.Errorf("unknown recipient %q", to)
	}
	if target.Status.IsTerminal() || !hasSpec || spec.Deliver == nil {
		status := target.Status
		m.mu.Unlock()
		return HubMessage{}, fmt.Errorf("recipient %q cannot receive messages (status: %s)", to, status)
	}
	m.appendMessageLocked(msg)
	target.LastMessage = body
	snap := *target
	lis := m.copyListenersLocked()
	m.mu.Unlock()

	if err := spec.Deliver(msg); err != nil {
		return HubMessage{}, err
	}
	msgCopy := msg
	for _, fn := range lis {
		fn(Event{Type: "message", Job: snap, Message: &msgCopy})
	}
	return msg, nil
}

func (m *Manager) appendMessageLocked(msg HubMessage) {
	m.messages = append(m.messages, msg)
	if len(m.messages) > maxHubMessages {
		m.messages = m.messages[len(m.messages)-maxHubMessages:]
	}
}

// Messages returns hub messages involving agentID (or all messages if agentID is empty).
func (m *Manager) Messages(agentID string) []HubMessage {
	m.mu.Lock()
	defer m.mu.Unlock()
	if agentID == "" {
		out := make([]HubMessage, len(m.messages))
		copy(out, m.messages)
		return out
	}
	var out []HubMessage
	for _, msg := range m.messages {
		if msg.From == agentID || msg.To == agentID {
			out = append(out, msg)
		}
	}
	return out
}

// Transcript returns structured transcript entries for a job/subagent.
func (m *Manager) Transcript(id string) []TranscriptEntry {
	m.mu.Lock()
	spec, ok := m.specs[id]
	var tail string
	var endedAt time.Time
	for _, j := range m.jobs {
		if j.ID == id {
			tail = j.Tail
			if j.EndedAt != nil {
				endedAt = *j.EndedAt
			} else {
				endedAt = j.StartedAt
			}
			break
		}
	}
	m.mu.Unlock()

	if ok && spec.Transcript != nil {
		return spec.Transcript()
	}
	if ok && spec.Output != nil {
		tail = spec.Output()
	}
	if strings.TrimSpace(tail) == "" {
		return nil
	}
	return []TranscriptEntry{{
		Role:      "assistant",
		Text:      tail,
		Timestamp: endedAt,
	}}
}

// Subagents returns snapshots of all tracked subagent jobs, oldest first.
func (m *Manager) Subagents() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.EffectiveKind() == KindSubagent {
			out = append(out, *j)
		}
	}
	return out
}

// ActiveSubagents returns snapshots of non-terminal subagents (running, idle, or waiting).
func (m *Manager) ActiveSubagents() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.EffectiveKind() == KindSubagent && !j.Status.IsTerminal() {
			out = append(out, *j)
		}
	}
	return out
}
