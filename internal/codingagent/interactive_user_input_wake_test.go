package codingagent

import (
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// 'Hardened wait' Bug A: user steer and follow-up input queued onto an active run must wake the
// session's parked background waits. steerMessageWithImages/followUpMessageWithImages queue
// straight onto the Agent and bypassed Session.Steer's wake, so a parked wait tool was released
// only by its timeout even though the user had just sent a message. The interactive boundary now
// wakes the hub waits owned by this session (interactive mode hosts the root session, hub agent
// ID "") and the wait ends early: WaitTool reports it as "Wait ended for a message from the
// user." The wake is idempotent, so the extra wake at Session.Steer/FollowUp/Prompt is harmless.
func TestUserSteerWakesParkedWait(t *testing.T) {
	for _, tc := range []struct {
		name     string
		followUp bool
	}{
		{"steer", false},
		{"follow-up", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, ctx, _ := newStreamingRoutingMode(t)
			mgr := jobs.NewManager()
			m.opts.BackgroundJobs = mgr
			mgr.Add(jobs.JobSpec{Command: "sleep 60"}, time.Now())
			t.Cleanup(func() { mgr.KillAll() })

			woken := make(chan jobs.WaitOutcome, 1)
			go func() {
				woken <- mgr.WaitForEnd(ctx, 10*time.Second)
			}()
			for !mgr.HasWaiters() {
				time.Sleep(time.Millisecond)
			}

			onLoop(m, ctx, func() {
				m.promptUserInput(ctx, "user nudge", nil, tc.followUp, extension.InputSourceUser, true)
			})

			select {
			case outcome := <-woken:
				if outcome != jobs.OutcomeWoken {
					t.Fatalf("parked wait outcome = %q, want woken", outcome)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("user input did not wake the parked wait")
			}

			// The message is still queued for the active run: the wake interrupts the wait, not
			// the input.
			deadline := time.Now().Add(5 * time.Second)
			var queued int
			for {
				onLoop(m, ctx, func() {
					steering, followUps := m.agent.PendingMessages()
					queued = len(steering) + len(followUps)
				})
				if queued == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d messages are queued, want 1", queued)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
}
