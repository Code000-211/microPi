package codingagent

// µPi: Native Herdr terminal-multiplexer integration (https://herdr.dev/tui/docs/add-herdr-support/).
// When running inside a Herdr pane (HERDR_ENV=1, HERDR_PANE_ID, HERDR_BIN_PATH),
// upi reports its lifecycle state (idle, working, blocked), resume command, and
// releases the pane on exit without requiring any external plugin install.

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/PiG/tui"
)

const (
	herdrSourceName    = "micropi"
	herdrAgentName     = "upi"
	herdrReportTimeout = 1500 * time.Millisecond
	herdrExitTimeout   = 500 * time.Millisecond
	herdrMaxResumeByte = 8 * 1024
)

type herdrRunner func(ctx context.Context, bin string, args []string) error

func defaultHerdrRunner(ctx context.Context, bin string, args []string) error {
	//nolint:gosec // G204: bin is HERDR_BIN_PATH provided by the enclosing Herdr multiplexer; args are structured flags.
	cmd := exec.CommandContext(ctx, bin, args...)
	return cmd.Run()
}

type herdrSnapshot struct {
	state       string
	message     string
	sessionID   string
	sessionPath string
}

// HerdrReporter pushes upi's lifecycle state and session resume command to Herdr
// when running inside a Herdr pane. Outside Herdr, NewHerdrReporter returns nil.
type HerdrReporter struct {
	binPath    string
	paneID     string
	getSession func() (id, path string)
	run        herdrRunner
	nowMilli   func() int64

	mu          sync.Mutex
	lastSeq     int64
	pending     *herdrSnapshot
	closed      bool
	notifyCh    chan struct{}
	doneCh      chan struct{}
	releaseOnce sync.Once
}

// NewHerdrReporter returns a reporter if running inside Herdr, else nil.
func NewHerdrReporter(getSession func() (id, path string)) *HerdrReporter {
	return newHerdrReporterWith(os.Getenv, getSession, defaultHerdrRunner, func() int64 { return time.Now().UnixMilli() })
}

func newHerdrReporterWith(
	getenv func(string) string,
	getSession func() (id, path string),
	run herdrRunner,
	nowMilli func() int64,
) *HerdrReporter {
	if getenv("HERDR_ENV") != "1" {
		return nil
	}
	paneID := strings.TrimSpace(getenv("HERDR_PANE_ID"))
	binPath := strings.TrimSpace(getenv("HERDR_BIN_PATH"))
	if paneID == "" || binPath == "" {
		return nil
	}
	r := &HerdrReporter{
		binPath:    binPath,
		paneID:     paneID,
		getSession: getSession,
		run:        run,
		nowMilli:   nowMilli,
		notifyCh:   make(chan struct{}, 1),
		doneCh:     make(chan struct{}),
	}
	go r.worker()
	return r
}

// Report queues the latest ProgramStatus for asynchronous delivery to Herdr.
// Rapid updates coalesce so only the newest state is sent.
func (r *HerdrReporter) Report(status tui.ProgramStatus) {
	if r == nil {
		return
	}
	snap := herdrSnapshot{
		state: mapProgramStateToHerdr(status.State),
	}
	if snap.state == "blocked" {
		snap.message = strings.TrimSpace(status.Message)
	}
	if r.getSession != nil {
		snap.sessionID, snap.sessionPath = r.getSession()
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.pending = &snap
	r.mu.Unlock()

	select {
	case r.notifyCh <- struct{}{}:
	default:
	}
}

// Release stops background reporting and releases the pane in Herdr.
func (r *HerdrReporter) Release() {
	if r == nil {
		return
	}
	r.releaseOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.pending = nil
		r.mu.Unlock()
		close(r.notifyCh)
		<-r.doneCh

		seq := r.nextSeq()
		args := []string{
			"pane", "release-agent", r.paneID,
			"--source", herdrSourceName,
			"--agent", herdrAgentName,
			"--seq", strconv.FormatInt(seq, 10),
		}
		ctx, cancel := context.WithTimeout(context.Background(), herdrExitTimeout)
		defer cancel()
		_ = r.run(ctx, r.binPath, args)
	})
}

func (r *HerdrReporter) worker() {
	defer close(r.doneCh)
	for range r.notifyCh {
		for {
			r.mu.Lock()
			if r.closed || r.pending == nil {
				r.mu.Unlock()
				break
			}
			snap := *r.pending
			r.pending = nil
			r.mu.Unlock()

			args := r.buildReportArgs(snap, r.nextSeq())
			ctx, cancel := context.WithTimeout(context.Background(), herdrReportTimeout)
			_ = r.run(ctx, r.binPath, args)
			cancel()
		}
	}
}

func (r *HerdrReporter) nextSeq() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowMilli()
	if now <= r.lastSeq {
		now = r.lastSeq + 1
	}
	r.lastSeq = now
	return now
}

func (r *HerdrReporter) buildReportArgs(snap herdrSnapshot, seq int64) []string {
	args := []string{
		"pane", "report-agent", r.paneID,
		"--source", herdrSourceName,
		"--agent", herdrAgentName,
		"--state", snap.state,
		"--seq", strconv.FormatInt(seq, 10),
	}
	if snap.state == "blocked" && snap.message != "" {
		args = append(args, "--message", snap.message)
	}
	if snap.sessionID != "" && isValidHerdrArg(snap.sessionID) {
		args = append(args, "--agent-session-id", snap.sessionID)
	}
	if resume := buildHerdrResumeArgv(snap.sessionPath); len(resume) > 0 {
		args = append(args, "--")
		args = append(args, resume...)
	}
	return args
}

func mapProgramStateToHerdr(state tui.ProgramState) string {
	switch state {
	case tui.ProgramStateWorking:
		return "working"
	case tui.ProgramStateBlocked:
		return "blocked"
	default:
		return "idle"
	}
}

// buildHerdrResumeArgv returns `upi --session <path>` when path satisfies Herdr's
// resume_argv validation rules (plain command name, no apostrophes or control chars, <= 8 KiB).
func buildHerdrResumeArgv(sessionPath string) []string {
	if sessionPath == "" || !isValidHerdrArg(sessionPath) {
		return nil
	}
	argv := []string{herdrAgentName, "--session", sessionPath}
	total := 0
	for _, a := range argv {
		total += len(a)
	}
	if total > herdrMaxResumeByte {
		return nil
	}
	return argv
}

func isValidHerdrArg(s string) bool {
	if strings.ContainsRune(s, '\'') {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
