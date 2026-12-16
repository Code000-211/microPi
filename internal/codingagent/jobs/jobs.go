// Package jobs manages backgrounded bash commands, wakeup notifications, and reporting.
package jobs

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// JobStatus represents the lifecycle state of a background job.
type JobStatus string

const (
	StatusRunning        JobStatus = "running"
	StatusIdle           JobStatus = "idle"
	StatusWaitingInput   JobStatus = "waiting_for_input"
	StatusWaitingMessage JobStatus = "waiting_for_message"
	StatusDone           JobStatus = "done"
	StatusFailed         JobStatus = "failed"
	StatusKilled         JobStatus = "killed"
	StatusTimedOut       JobStatus = "timed out"
)

// IsTerminal reports whether the status represents a finished job that cannot run again.
func (s JobStatus) IsTerminal() bool {
	switch s {
	case StatusDone, StatusFailed, StatusKilled, StatusTimedOut:
		return true
	default:
		return false
	}
}

// JobKind distinguishes background bash commands from subagents in the unified hub.
type JobKind string

const (
	KindBash     JobKind = "bash"
	KindSubagent JobKind = "subagent"
)

// ReportedBy indicates how an ended job was reported to the agent.
type ReportedBy string

const (
	ReportedWait    ReportedBy = "wait"
	ReportedBash    ReportedBy = "bash"
	ReportedMessage ReportedBy = "message"
)

const (
	// BackgroundJobMessageType is the customType of the message reporting ended jobs.
	BackgroundJobMessageType = "background-job"
	// JobSettleWindow is how long a waiter/reporter collects after one job ends so concurrent completions group together.
	JobSettleWindow = 1500 * time.Millisecond
	maxEndedJobs    = 50
	maxHubMessages  = 500
)

// TranscriptEntry is one structured entry of a subagent's live or recorded transcript.
type TranscriptEntry struct {
	Role      string    `json:"role"`
	Text      string    `json:"text"`
	ToolName  string    `json:"toolName,omitempty"`
	IsError   bool      `json:"isError,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// HubMessage is a message routed between agents (root <-> subagent, peer <-> peer) over the hub.
type HubMessage struct {
	ID        string    `json:"id"`
	Seq       uint64    `json:"seq"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"createdAt"`
}

// Job represents a command or subagent running or completed in the background hub.
type Job struct {
	ID             string
	Kind           JobKind
	ParentID       string
	Role           string
	AgentType      string
	Model          string
	ThinkingLevel  string
	WorktreePath   string
	WorktreeBranch string
	TranscriptPath string
	StateDetail    string
	LastMessage    string
	PendingReport  string
	Command        string
	CWD            string
	PID            int
	StartedAt      time.Time
	BackgroundedAt time.Time
	OutputFile     string
	Status         JobStatus
	ExitCode       *int
	EndedAt        *time.Time
	Tail           string
	ReportedBy     ReportedBy
}

// EffectiveKind returns KindBash when Kind is empty (preserving legacy bash job defaults).
func (j Job) EffectiveKind() JobKind {
	if j.Kind == "" {
		return KindBash
	}
	return j.Kind
}

// JobSpec describes a command or subagent being handed to the background job manager.
type JobSpec struct {
	IDPrefix       string
	Kind           JobKind
	ParentID       string
	Role           string
	AgentType      string
	Model          string
	ThinkingLevel  string
	WorktreePath   string
	WorktreeBranch string
	TranscriptPath string
	StateDetail    string
	Command        string
	CWD            string
	PID            int
	StartedAt      time.Time
	OutputFile     string
	Output         func() string
	Kill           func()
	Deliver        func(HubMessage) error
	Transcript     func() []TranscriptEntry
}

// JobHandle allows the running command or subagent to signal updates and completion.
type JobHandle struct {
	Job *Job
	mgr *Manager
}

// End marks the job as finished with the given status, exit code, and output tail.
func (h *JobHandle) End(status JobStatus, exitCode *int, tail string) {
	if h == nil || h.mgr == nil || h.Job == nil {
		return
	}
	h.mgr.endJob(h.Job.ID, status, exitCode, tail)
}

// Event is emitted on job start, update, end, or hub message delivery.
type Event struct {
	Type    string // "start", "update", "end", or "message"
	Job     Job
	Message *HubMessage
}

// WaitOutcome explains why WaitForEnd returned.
type WaitOutcome string

const (
	OutcomeEnded   WaitOutcome = "ended"
	OutcomeTimeout WaitOutcome = "timeout"
	OutcomeWoken   WaitOutcome = "woken"
	OutcomeAborted WaitOutcome = "aborted"
)

type waiterEntry struct {
	endCh  chan struct{}
	wakeCh chan struct{}
}

// Manager tracks background bash jobs, subagents, and hub mailbox messages for a session.
type Manager struct {
	mu           sync.Mutex
	jobs         []*Job
	specs        map[string]JobSpec
	killing      map[string]bool
	listeners    map[int]func(Event)
	nextLisID    int
	waiters      map[*waiterEntry]struct{}
	count        int
	subCount     int
	messages     []HubMessage
	msgSeq       uint64
	settleWindow time.Duration
	// µPi: per-job process-tree activity baselines for liveness delta reporting on wait timeout.
	lastActivity map[string]ActivitySample
}

func (m *Manager) settleDuration() time.Duration {
	if m.settleWindow > 0 {
		return m.settleWindow
	}
	return JobSettleWindow
}

// NewManager creates an empty background job Manager.
func NewManager() *Manager {
	return &Manager{
		specs:        make(map[string]JobSpec),
		killing:      make(map[string]bool),
		listeners:    make(map[int]func(Event)),
		waiters:      make(map[*waiterEntry]struct{}),
		lastActivity: make(map[string]ActivitySample),
	}
}

// Add registers a command or subagent in the hub.
func (m *Manager) Add(spec JobSpec, backgroundedAt time.Time) *JobHandle {
	if backgroundedAt.IsZero() {
		backgroundedAt = time.Now()
	}
	if spec.StartedAt.IsZero() {
		spec.StartedAt = backgroundedAt
	}
	kind := spec.Kind
	if kind == "" {
		kind = KindBash
	}
	var initActivity ActivitySample
	hasInitActivity := false
	if spec.PID > 0 && kind == KindBash && JobLivenessEnabled() {
		initActivity, hasInitActivity = SampleProcessTree(spec.PID)
	}
	m.mu.Lock()
	var id string
	switch {
	case spec.IDPrefix != "" && kind == KindSubagent:
		m.subCount++
		id = fmt.Sprintf("%s%d", spec.IDPrefix, m.subCount)
	case spec.IDPrefix != "":
		m.count++
		id = fmt.Sprintf("%s%d", spec.IDPrefix, m.count)
	case kind == KindSubagent:
		m.subCount++
		id = fmt.Sprintf("sub%d", m.subCount)
	default:
		m.count++
		id = fmt.Sprintf("bg%d", m.count)
	}
	job := &Job{
		ID:             id,
		Kind:           kind,
		ParentID:       spec.ParentID,
		Role:           spec.Role,
		AgentType:      spec.AgentType,
		Model:          spec.Model,
		ThinkingLevel:  spec.ThinkingLevel,
		WorktreePath:   spec.WorktreePath,
		WorktreeBranch: spec.WorktreeBranch,
		TranscriptPath: spec.TranscriptPath,
		StateDetail:    spec.StateDetail,
		Command:        spec.Command,
		CWD:            spec.CWD,
		PID:            spec.PID,
		StartedAt:      spec.StartedAt,
		BackgroundedAt: backgroundedAt,
		OutputFile:     spec.OutputFile,
		Status:         StatusRunning,
	}
	m.jobs = append(m.jobs, job)
	m.specs[id] = spec
	if hasInitActivity {
		if m.lastActivity == nil {
			m.lastActivity = make(map[string]ActivitySample)
		}
		m.lastActivity[id] = initActivity
	}
	lis := m.copyListenersLocked()
	snap := *job
	m.mu.Unlock()

	for _, fn := range lis {
		fn(Event{Type: "start", Job: snap})
	}
	return &JobHandle{Job: job, mgr: m}
}

func (m *Manager) endJob(id string, status JobStatus, exitCode *int, tail string) {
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
	if m.killing[id] {
		delete(m.killing, id)
		status = StatusKilled
	}
	now := time.Now()
	target.Status = status
	target.ExitCode = exitCode
	target.EndedAt = &now
	target.Tail = tail
	target.PendingReport = ""
	delete(m.specs, id)
	delete(m.lastActivity, id)
	m.pruneLocked()
	lis := m.copyListenersLocked()
	snap := *target
	waiters := m.copyWaitersLocked()
	m.mu.Unlock()

	for _, fn := range lis {
		fn(Event{Type: "end", Job: snap})
	}
	notifyWaiters(waiters, OutcomeEnded)
}

func (m *Manager) copyListenersLocked() []func(Event) {
	out := make([]func(Event), 0, len(m.listeners))
	for _, fn := range m.listeners {
		out = append(out, fn)
	}
	return out
}

func (m *Manager) pruneLocked() {
	ended := 0
	for _, j := range m.jobs {
		if j.Status.IsTerminal() {
			ended++
		}
	}
	for i := 0; i < len(m.jobs) && ended > maxEndedJobs; {
		j := m.jobs[i]
		if j.Status.IsTerminal() && j.ReportedBy != "" && j.PendingReport == "" {
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			ended--
		} else {
			i++
		}
	}
}

// List returns snapshots of all tracked jobs, oldest first.
func (m *Manager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, len(m.jobs))
	for i, j := range m.jobs {
		out[i] = *j
	}
	return out
}

// Get returns a snapshot of a job by ID.
func (m *Manager) Get(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.ID == id {
			return *j, true
		}
	}
	return Job{}, false
}

// Running returns snapshots of currently running jobs.
func (m *Manager) Running() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.jobs {
		if j.Status == StatusRunning {
			out = append(out, *j)
		}
	}
	return out
}

// Output returns live output for a running job or the stored tail for an ended job.
func (m *Manager) Output(id string) string {
	m.mu.Lock()
	spec, ok := m.specs[id]
	var tail string
	if !ok {
		for _, j := range m.jobs {
			if j.ID == id {
				tail = j.Tail
				break
			}
		}
	}
	m.mu.Unlock()
	if ok && spec.Output != nil {
		return spec.Output()
	}
	return tail
}

// Kill stops a running or idle job/subagent by ID.
func (m *Manager) Kill(id string) bool {
	m.mu.Lock()
	spec, ok := m.specs[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	m.killing[id] = true
	m.mu.Unlock()
	if spec.Kill != nil {
		spec.Kill()
	}
	return true
}

// KillAll stops every non-terminal job and subagent.
func (m *Manager) KillAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.specs))
	for _, j := range m.jobs {
		if !j.Status.IsTerminal() {
			ids = append(ids, j.ID)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Kill(id)
	}
}

// TakeUnreported returns ended jobs and subagents with pending parent reports, marking them as reported by `by`.
func (m *Manager) TakeUnreported(by ReportedBy) []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.takeUnreportedLocked(by)
}

func (m *Manager) takeUnreportedLocked(by ReportedBy) []Job {
	if by == "" {
		by = ReportedWait
	}
	var out []Job
	for _, j := range m.jobs {
		if (j.Status.IsTerminal() && j.ReportedBy == "") || j.PendingReport != "" {
			j.ReportedBy = by
			snap := *j
			j.PendingReport = ""
			out = append(out, snap)
		}
	}
	return out
}

// takeUnreportedIfNoWaiters atomically checks for active waiters and claims unreported jobs under m.mu.
// µPi: prevents JobReporter from stealing completions between HasWaiters and TakeUnreported.
func (m *Manager) takeUnreportedIfNoWaiters(by ReportedBy) ([]Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.waiters) > 0 {
		return nil, true
	}
	return m.takeUnreportedLocked(by), false
}

func (m *Manager) hasRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.Status == StatusRunning {
			return true
		}
	}
	return false
}

// HasUnreported reports whether any ended job or subagent report has not been reported yet.
func (m *Manager) HasUnreported() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hasUnreportedLocked()
}

// HasWaiters reports whether a wait call is currently blocked on jobs.
func (m *Manager) HasWaiters() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.waiters) > 0
}

// WaitForEnd blocks until a job ends or a subagent posts a parent report (plus JobSettleWindow if more are still running),
// or until d elapses, Wake is called, or ctx is canceled.
func (m *Manager) WaitForEnd(ctx context.Context, d time.Duration) WaitOutcome {
	outcome, _ := m.waitForEnd(ctx, d, false, "")
	return outcome
}

// WaitAndTakeUnreported blocks like WaitForEnd and atomically claims all unreported jobs
// before unregistering its waiter, preventing JobReporter from stealing completions during
// the settle window or between wait completion and TakeUnreported.
// µPi: atomic wait+take closing the WaitForEnd/TakeUnreported TOCTOU windows against JobReporter.
func (m *Manager) WaitAndTakeUnreported(ctx context.Context, d time.Duration, by ReportedBy) (WaitOutcome, []Job) {
	return m.waitForEnd(ctx, d, true, by)
}

func (m *Manager) waitForEnd(ctx context.Context, d time.Duration, take bool, by ReportedBy) (WaitOutcome, []Job) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return OutcomeAborted, nil
	}

	m.mu.Lock()
	if take {
		if ended := m.takeUnreportedLocked(by); len(ended) > 0 {
			m.mu.Unlock()
			return OutcomeEnded, ended
		}
	} else if m.hasUnreportedLocked() {
		m.mu.Unlock()
		return OutcomeEnded, nil
	}
	if d <= 0 {
		m.mu.Unlock()
		return OutcomeTimeout, nil
	}
	w := &waiterEntry{
		endCh:  make(chan struct{}, 1),
		wakeCh: make(chan struct{}, 1),
	}
	m.waiters[w] = struct{}{}
	m.mu.Unlock()

	removed := false
	defer func() {
		if !removed {
			m.mu.Lock()
			delete(m.waiters, w)
			m.mu.Unlock()
		}
	}()

	timer := time.NewTimer(d)
	defer timer.Stop()

	var outcome WaitOutcome
	select {
	case <-w.endCh:
		outcome = OutcomeEnded
	case <-w.wakeCh:
		outcome = OutcomeWoken
	case <-timer.C:
		outcome = OutcomeTimeout
	case <-ctx.Done():
		outcome = OutcomeAborted
	}

	if outcome == OutcomeEnded && m.hasRunning() {
		// Settle window: keep the same waiter w registered so concurrent completions
		// batch into one report without opening a gap for JobReporter.
		settleTimer := time.NewTimer(m.settleDuration())
		defer settleTimer.Stop()
	settleLoop:
		for m.hasRunning() {
			select {
			case <-w.endCh:
			case <-w.wakeCh:
				break settleLoop
			case <-settleTimer.C:
				break settleLoop
			case <-ctx.Done():
				break settleLoop
			}
		}
	}

	m.mu.Lock()
	var ended []Job
	if take && outcome != OutcomeAborted {
		ended = m.takeUnreportedLocked(by)
		if len(ended) > 0 {
			outcome = OutcomeEnded
		}
	}
	delete(m.waiters, w)
	removed = true
	m.mu.Unlock()

	return outcome, ended
}

func (m *Manager) hasUnreportedLocked() bool {
	for _, j := range m.jobs {
		if (j.Status.IsTerminal() && j.ReportedBy == "") || j.PendingReport != "" {
			return true
		}
	}
	return false
}

// Wake ends every blocked WaitForEnd early (e.g., user sent a message).
func (m *Manager) Wake() {
	m.mu.Lock()
	waiters := m.copyWaitersLocked()
	m.mu.Unlock()
	notifyWaiters(waiters, OutcomeWoken)
}

// Subscribe registers a listener for job start/update/end/message events and returns an unsubscribe function.
func (m *Manager) Subscribe(fn func(Event)) func() {
	m.mu.Lock()
	m.nextLisID++
	id := m.nextLisID
	m.listeners[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

// formatSeconds mirrors microPi's seconds() (background-jobs.ts): tenths of a second as JavaScript prints them
// ("12 s", "1.5 s"); from a minute on, whole minutes and the seconds rounded ("2 min 5 s").
func formatSeconds(d time.Duration) string {
	s := math.Round(float64(d)/float64(100*time.Millisecond)) / 10
	if s < 60 {
		return strconv.FormatFloat(s, 'f', -1, 64) + " s"
	}
	m := math.Floor(s / 60)
	return fmt.Sprintf("%d min %d s", int(m), int(math.Round(s-m*60)))
}

func describeEnd(job Job) string {
	end := time.Now()
	if job.EndedAt != nil {
		end = *job.EndedAt
	}
	after := formatSeconds(end.Sub(job.StartedAt))
	switch job.Status {
	case StatusKilled:
		return "was stopped after " + after
	case StatusTimedOut:
		return "was stopped by its timeout after " + after
	default:
		if job.ExitCode == nil {
			return "ended without an exit code after " + after
		}
		return fmt.Sprintf("ended with exit code %d after %s", *job.ExitCode, after)
	}
}

func formatSubagentReport(job Job) string {
	var b strings.Builder
	label := job.Role
	if label == "" {
		label = job.AgentType
	}
	if label == "" {
		label = "subagent"
	}
	fmt.Fprintf(&b, "Subagent %s (%s, status: %s)", job.ID, label, job.Status)
	if job.WorktreeBranch != "" {
		fmt.Fprintf(&b, " [worktree: %s]", job.WorktreeBranch)
	}
	b.WriteByte(':')
	body := job.PendingReport
	if body == "" {
		body = job.Tail
	}
	if body != "" {
		b.WriteString("\n\n")
		b.WriteString(body)
	}
	if job.TranscriptPath != "" {
		fmt.Fprintf(&b, "\n\n[Transcript: %s]", job.TranscriptPath)
	}
	return b.String()
}

// FormatJobReport formats one or more ended jobs or subagent updates into the agent report string.
func FormatJobReport(ended []Job) string {
	one := func(job Job) string {
		if job.EffectiveKind() == KindSubagent {
			return formatSubagentReport(job)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Background job %s (`%s`) %s.", job.ID, job.Command, describeEnd(job))
		if job.Tail != "" {
			b.WriteString("\n\nEnd of its output:\n")
			b.WriteString(job.Tail)
		}
		if job.OutputFile != "" {
			fmt.Fprintf(&b, "\n\n[Full output: %s]", job.OutputFile)
		}
		return b.String()
	}
	if len(ended) == 1 {
		return one(ended[0])
	}
	var b strings.Builder
	allBash := true
	for _, j := range ended {
		if j.EffectiveKind() != KindBash {
			allBash = false
			break
		}
	}
	if allBash {
		fmt.Fprintf(&b, "%d background jobs ended.\n\n", len(ended))
	} else {
		fmt.Fprintf(&b, "%d hub updates.\n\n", len(ended))
	}
	for i, j := range ended {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "── %s ──\n%s", j.ID, one(j))
	}
	return b.String()
}

// DescribeRunningJobs formats a summary of currently running jobs and subagents.
func DescribeRunningJobs(running []Job, now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	parts := make([]string, len(running))
	for i, j := range running {
		if j.EffectiveKind() == KindSubagent {
			label := j.Role
			if label == "" {
				label = j.AgentType
			}
			parts[i] = fmt.Sprintf("%s (subagent %s, running %s)", j.ID, label, formatSeconds(now.Sub(j.StartedAt)))
		} else {
			parts[i] = fmt.Sprintf("%s (`%s`, running %s)", j.ID, j.Command, formatSeconds(now.Sub(j.StartedAt)))
		}
	}
	return strings.Join(parts, ", ")
}

// DescribeRunningJobsWithLiveness formats running jobs and enriches bash jobs that have a PID
// with process-tree CPU/disk activity deltas since the last sample (µPi: MICROPI_JOB_LIVENESS=0 disables).
func (m *Manager) DescribeRunningJobsWithLiveness(running []Job, now time.Time) string {
	if m == nil || !JobLivenessEnabled() {
		return DescribeRunningJobs(running, now)
	}
	if now.IsZero() {
		now = time.Now()
	}
	parts := make([]string, len(running))
	for i, j := range running {
		if j.EffectiveKind() == KindSubagent {
			label := j.Role
			if label == "" {
				label = j.AgentType
			}
			parts[i] = fmt.Sprintf("%s (subagent %s, running %s)", j.ID, label, formatSeconds(now.Sub(j.StartedAt)))
			continue
		}
		liveness := ""
		if j.PID > 0 {
			if cur, ok := SampleProcessTree(j.PID); ok {
				m.mu.Lock()
				if m.lastActivity == nil {
					m.lastActivity = make(map[string]ActivitySample)
				}
				prev, hasPrev := m.lastActivity[j.ID]
				m.lastActivity[j.ID] = cur
				m.mu.Unlock()
				if hasPrev {
					liveness = ", " + FormatActivityDelta(prev, cur)
				}
			}
		}
		parts[i] = fmt.Sprintf("%s (`%s`, running %s%s)", j.ID, j.Command, formatSeconds(now.Sub(j.StartedAt)), liveness)
	}
	return strings.Join(parts, ", ")
}

// JobReporter batches ended jobs and subagent reports over JobSettleWindow and invokes send when no wait call is active.
type JobReporter struct {
	mgr         *Manager
	send        func([]Job)
	mu          sync.Mutex
	timer       *time.Timer
	disposed    bool
	unsubscribe func()
	wg          sync.WaitGroup
}

// NewJobReporter creates a JobReporter subscribed to mgr.
func NewJobReporter(mgr *Manager, send func([]Job)) *JobReporter {
	r := &JobReporter{mgr: mgr, send: send}
	r.unsubscribe = mgr.Subscribe(func(ev Event) {
		if ev.Type == "end" || (ev.Type == "update" && ev.Job.PendingReport != "") {
			r.schedule()
		}
	})
	return r
}

func (r *JobReporter) schedule() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disposed || r.timer != nil {
		return
	}
	r.timer = time.AfterFunc(r.mgr.settleDuration(), r.report)
}

func (r *JobReporter) report() {
	r.mu.Lock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if r.disposed {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()

	ended, hadWaiters := r.mgr.takeUnreportedIfNoWaiters(ReportedMessage)
	if hadWaiters {
		r.schedule()
		return
	}
	if len(ended) > 0 && r.send != nil {
		// The send is counted under mu, after disposed is checked again: Dispose waits for it, and a reporter disposed meanwhile sends nothing.
		r.mu.Lock()
		if r.disposed {
			r.mu.Unlock()
			return
		}
		r.wg.Add(1)
		r.mu.Unlock()
		go func() {
			defer r.wg.Done()
			r.send(ended)
		}()
	}
}

// jobReporterDisposeTimeout bounds how long Dispose waits for an in-flight report callback
// so a stalled turn or provider cannot hang /new or session close.
var jobReporterDisposeTimeout = 5 * time.Second

// Dispose stops pending timers and unsubscribes from the manager.
func (r *JobReporter) Dispose() {
	r.mu.Lock()
	r.disposed = true
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.mu.Unlock()
	if r.unsubscribe != nil {
		r.unsubscribe()
	}
	// µPi: bound wait so a hung send callback cannot block Session.Close / /new indefinitely.
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.wg.Wait()
	}()
	timer := time.NewTimer(jobReporterDisposeTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}
