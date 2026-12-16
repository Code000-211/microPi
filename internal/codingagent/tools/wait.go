package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

var (
	// WaitLadder defines the progressive wait durations for back-to-back empty waits.
	WaitLadder = [3]time.Duration{
		120 * time.Second,
		300 * time.Second,
		600 * time.Second,
	}
	waitLadderReset    = 60 * time.Second
	jobReportMsgWindow = 60 * time.Second
)

type waitIdleState struct {
	rung    int
	endedAt time.Time
	waited  time.Duration
	jobIDs  []string
}

// WaitTool blocks until a background job finishes, wakes on user input, or times out along WaitLadder.
type WaitTool struct {
	BackgroundJobs *jobs.Manager

	// AgentID is the hub agent ID of the session this tool belongs to: "" for the root session, a subagent's instance ID otherwise.
	// µPi: S3 of 'Hardened wait' computes the per-call wait scope from it; plumbing only for now.
	AgentID string

	mu   sync.Mutex
	idle *waitIdleState
}

func (t *WaitTool) Name() string  { return "wait" }
func (t *WaitTool) Label() string { return "wait" }

func (t *WaitTool) Schema() ai.ToolSchema {
	return toolSchemaWithParameters(ai.ToolSchema{
		Name:        "wait",
		Description: "Wait for one of your background jobs to end and get its report. Only when nothing else is left to do.",
	}, `{"type":"object","properties":{}}`, false)
}

func (t *WaitTool) ExecutionMode() agent.ToolExecutionMode { return agent.ToolModeParallel }

func (t *WaitTool) Execute(ctx context.Context, _ string, _ json.RawMessage, _ agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mgr := t.BackgroundJobs

	t.mu.Lock()
	var streak *waitIdleState
	if t.idle != nil {
		held := time.Since(t.idle.endedAt) < waitLadderReset
		if !held && mgr != nil {
			for _, j := range mgr.Running() {
				if slices.Contains(t.idle.jobIDs, j.ID) {
					held = true
					break
				}
			}
		}
		if held {
			streak = t.idle
		}
		t.idle = nil
	}
	t.mu.Unlock()

	formatReport := func(ended []jobs.Job) agent.AgentToolResult {
		t.mu.Lock()
		t.idle = nil
		t.mu.Unlock()
		ids := make([]string, len(ended))
		for i, j := range ended {
			ids[i] = j.ID
		}
		return agent.AgentToolResult{
			Content: []ai.ToolResultMessageContent{ai.TextContent{Text: jobs.FormatJobReport(ended)}},
			Details: map[string]any{"jobs": ids},
		}
	}

	formatNoRunning := func() (agent.AgentToolResult, error) {
		if mgr != nil {
			// µPi: close the race where the last running job finished between the initial TakeUnreported and len(Running()) == 0.
			if ended := mgr.TakeUnreported(jobs.ReportedWait); len(ended) > 0 {
				return formatReport(ended), nil
			}
			var messaged []jobs.Job
			for _, j := range mgr.List() {
				if j.ReportedBy == jobs.ReportedMessage && j.EndedAt != nil && time.Since(*j.EndedAt) < jobReportMsgWindow {
					messaged = append(messaged, j)
				}
			}
			if len(messaged) > 0 {
				named := make([]string, len(messaged))
				ids := make([]string, len(messaged))
				for i, j := range messaged {
					named[i] = fmt.Sprintf("%s (`%s`)", j.ID, j.Command)
					ids[i] = j.ID
				}
				var msg string
				if len(messaged) == 1 {
					msg = fmt.Sprintf("Nothing to wait for: no background job is running. The report of %s came as its own message just now.", strings.Join(named, ", "))
				} else {
					msg = fmt.Sprintf("Nothing to wait for: no background job is running. The reports of %s came as their own messages just now.", strings.Join(named, ", "))
				}
				return agent.AgentToolResult{
					Content: []ai.ToolResultMessageContent{ai.TextContent{Text: msg}},
					Details: map[string]any{"jobs": ids},
				}, nil
			}
		}
		return agent.AgentToolResult{
			Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "Nothing to wait for: no background job is running."}},
			Details: map[string]any{"jobs": []string{}},
		}, nil
	}

	if mgr == nil {
		return formatNoRunning()
	}

	// µPi: subscribe before checking TakeUnreported/Running so any job completion in the
	// TOCTOU window before WaitAndTakeUnreported registers its waiter signals sawEnd.
	// Only terminal transitions and parent reports signal sawEnd; plain non-terminal idle
	// updates precede NotifyParent and must not cancel the wait before NotifyParent runs.
	sawEnd := make(chan struct{}, 1)
	unsub := mgr.Subscribe(func(ev jobs.Event) {
		if ev.Type == "end" || (ev.Type == "update" && (ev.Job.PendingReport != "" || ev.Job.Status.IsTerminal())) {
			select {
			case sawEnd <- struct{}{}:
			default:
			}
		}
	})
	defer unsub()

	rung := 0
	if streak != nil {
		rung = min(streak.rung+1, len(WaitLadder)-1)
	}
	waitDur := WaitLadder[rung]
	deadline := time.Now().Add(waitDur)
	remaining := waitDur
	for {
		if ended := mgr.TakeUnreported(jobs.ReportedWait); len(ended) > 0 {
			return formatReport(ended), nil
		}
		if len(mgr.Running()) == 0 {
			return formatNoRunning()
		}
		if ctx.Err() != nil {
			return agent.AgentToolResult{}, errors.New("Wait aborted")
		}

		// µPi: cancel WaitAndTakeUnreported internally if sawEnd fired and all running
		// and unreported jobs were drained by another waiter or JobReporter.
		waitCtx, cancelWait := context.WithCancel(ctx)
		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			waitWatchStop(ctx, mgr, sawEnd, done, cancelWait)
		}()

		// µPi: atomically wait and claim unreported completions so JobReporter cannot steal them between WaitForEnd and TakeUnreported.
		outcome, ended := mgr.WaitAndTakeUnreported(waitCtx, remaining, jobs.ReportedWait)
		cancelWait()
		close(done)
		wg.Wait()

		if len(ended) > 0 {
			return formatReport(ended), nil
		}
		switch outcome {
		case jobs.OutcomeAborted:
			if ctx.Err() != nil {
				return agent.AgentToolResult{}, errors.New("Wait aborted")
			}
			// µPi: internal cancelWait fired because no running or unreported jobs remained;
			// re-check state in case a job ended or a new job started concurrently.
			if ended := mgr.TakeUnreported(jobs.ReportedWait); len(ended) > 0 {
				return formatReport(ended), nil
			}
			if len(mgr.Running()) == 0 {
				return formatNoRunning()
			}
			remaining = time.Until(deadline)
			if remaining > 0 {
				continue
			}
		case jobs.OutcomeWoken:
			return agent.AgentToolResult{
				Content: []ai.ToolResultMessageContent{ai.TextContent{Text: "Wait ended for a message from the user."}},
				Details: map[string]any{"jobs": []string{}},
			}, nil
		case jobs.OutcomeEnded:
			// µPi: another concurrent waiter (parallel WaitTool or sleepUntilJobEnds) claimed the ended job first.
			// Exit cleanly if no jobs remain running (without advancing WaitLadder); otherwise keep waiting until deadline.
			if len(mgr.Running()) == 0 {
				return formatNoRunning()
			}
			if ctx.Err() != nil {
				return agent.AgentToolResult{}, errors.New("Wait aborted")
			}
			remaining = time.Until(deadline)
			if remaining > 0 {
				continue
			}
		}
		break
	}

	// µPi: guard against the last job finishing or draining right at timeout so WaitTool
	// never advances WaitLadder or emits "Running: ." with zero running jobs.
	if ended := mgr.TakeUnreported(jobs.ReportedWait); len(ended) > 0 {
		return formatReport(ended), nil
	}
	running := mgr.Running()
	if len(running) == 0 {
		return formatNoRunning()
	}

	var prevWaited time.Duration
	if streak != nil {
		prevWaited = streak.waited
	}
	waited := prevWaited + waitDur
	jobIDs := make([]string, len(running))
	for i, j := range running {
		jobIDs[i] = j.ID
	}
	t.mu.Lock()
	t.idle = &waitIdleState{
		rung:    rung,
		endedAt: time.Now(),
		waited:  waited,
		jobIDs:  jobIDs,
	}
	t.mu.Unlock()

	msg := fmt.Sprintf("No background job ended within %d s. Running: %s.", int(waitDur/time.Second), mgr.DescribeRunningJobsWithLiveness(running, time.Now()))
	if rung >= 1 {
		msg += fmt.Sprintf("\n\nNothing ended after %d s of back-to-back waits. Waiting is not progress: go on with everything that does not need these jobs, and call wait again only when nothing else is left. Their reports come on their own.", int(waited.Round(time.Second)/time.Second))
	}
	return agent.AgentToolResult{
		Content: []ai.ToolResultMessageContent{ai.TextContent{Text: msg}},
		Details: map[string]any{"jobs": []string{}},
	}, nil
}

// µPi: waitWatchStop observes job completion events via sawEnd and cancels waitCtx once
// neither running nor unreported jobs remain, closing the TOCTOU window before
// WaitAndTakeUnreported registers its waiter in jobs.Manager.
func waitWatchStop(ctx context.Context, mgr *jobs.Manager, sawEnd <-chan struct{}, done <-chan struct{}, cancelWait context.CancelFunc) {
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-sawEnd:
			select {
			case <-done:
				return
			default:
			}
		}
		if len(mgr.Running()) > 0 {
			continue
		}
		if !mgr.HasUnreported() {
			cancelWait()
			return
		}
		if waitPollDrain(ctx, mgr, sawEnd, done, cancelWait) {
			return
		}
	}
}

func waitPollDrain(ctx context.Context, mgr *jobs.Manager, sawEnd <-chan struct{}, done <-chan struct{}, cancelWait context.CancelFunc) bool {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return true
		case <-ctx.Done():
			return true
		case <-sawEnd:
			select {
			case <-done:
				return true
			default:
			}
		case <-ticker.C:
		}
		if len(mgr.Running()) > 0 {
			return false
		}
		if !mgr.HasUnreported() {
			cancelWait()
			return true
		}
	}
}
