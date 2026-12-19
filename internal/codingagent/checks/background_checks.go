package checks

import (
	"context"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// CheckReportMessageType is the message type used for background check reports.
	CheckReportMessageType = "check-report"
	// SettleDelay is how long edits settle before their check starts.
	SettleDelay = 150 * time.Millisecond
	// MaxReported is the maximum number of diagnostics listed in one report.
	MaxReported = 15
	// DefaultChecksWait is the default maximum wait in Settle (PI_CHECKS_WAIT).
	DefaultChecksWait = 30 * time.Second
)

// ChecksWaitDuration is how long a run that would end waits for the checks of its edits (PI_CHECKS_WAIT, seconds): long enough for a warm
// `cargo check` or `tsc`, short enough that a cold one on a large project does not hold the run.
//
// µPi: as background-checks.ts `(Number(process.env.PI_CHECKS_WAIT) || 30) * 1000`: unset, empty, 0 and a value that is not a number all
// mean the default 30 s; a negative value waits not at all (a timer with a negative delay fires at once).
func ChecksWaitDuration() time.Duration {
	raw := strings.TrimSpace(os.Getenv("PI_CHECKS_WAIT"))
	secs, err := strconv.ParseFloat(raw, 64)
	if err != nil || secs == 0 || math.IsNaN(secs) || math.IsInf(secs, 0) {
		return DefaultChecksWait
	}
	if secs < 0 {
		return 0
	}
	return time.Duration(secs * float64(time.Second))
}

type unitState struct {
	unit            *CheckUnit
	errors          map[string]int
	hasErrors       bool
	lintBaseline    map[string]int
	hasLintBaseline bool
	lint            []Diagnostic
	edited          map[string]struct{}
	editedEver      map[string]struct{}
	dirty           bool
	running         bool
	runningForEdits bool
	timer           *time.Timer
	// runDone is closed when the running check ends; nil while none runs.
	runDone     chan struct{}
	lastDiags   []Diagnostic
	lastUpdated time.Time
}

// BackgroundChecksOptions configures BackgroundChecks.
type BackgroundChecksOptions struct {
	CWD      string
	Report   func(text string)
	Checkers []Checker
	// µPi: Disabled starts BackgroundChecks paused; InitCheckers initializes checkers lazily on the first SetEnabled(true).
	Disabled     bool
	InitCheckers func() []Checker
}

// SnapshotDiagnostic is one diagnostic captured in a CheckSnapshot, tagged with its checker name
// and with File formatted relative to BackgroundChecks.cwd via ShownPath.
type SnapshotDiagnostic struct {
	Checker  string
	File     string
	Line     int
	Column   int
	Severity DiagnosticSeverity
	Code     string
	Message  string
}

// CheckSnapshot is a point-in-time summary of BackgroundChecks state and latest diagnostics.
type CheckSnapshot struct {
	Enabled     bool
	Busy        bool
	UpdatedAt   time.Time
	Diagnostics []SnapshotDiagnostic
}

// BackgroundChecks runs language checkers after file reads and edits, so that no tool call waits for them, and reports what is new against
// the state before (background-checks.ts).
//
// Errors are reported through Report as soon as a check finds them, against the unit's errors at its check before. Lint findings are
// collected against the unit's findings before the agent first changed it and reported once, when the model would end its run (Settle).
type BackgroundChecks struct {
	cwd string

	ctx    context.Context
	cancel context.CancelFunc

	// initMu serializes lazy InitCheckers calls outside mu.
	// Lock order: initMu -> mu (never acquire initMu while holding mu).
	initMu sync.Mutex

	mu           sync.Mutex
	checkers     []Checker
	initCheckers func() []Checker
	initDone     bool
	disableSeq   uint64
	disabled     bool
	runCtx       context.Context
	runCancel    context.CancelFunc
	report       func(text string)
	units        map[string]*unitState
	// order holds the units in the order they were first seen, as the Map of background-checks.ts iterates them: lint reports list
	// their findings in that order.
	order       []*unitState
	idleWaiters []chan struct{}
	nextSubID   uint64
	subscribers map[uint64]func()
	disposed    bool
}

// NewBackgroundChecks creates a BackgroundChecks coordinator.
func NewBackgroundChecks(opts BackgroundChecksOptions) *BackgroundChecks {
	checkers := slices.Clone(opts.Checkers)
	initCheckers := opts.InitCheckers
	initDone := false
	if opts.Checkers == nil && initCheckers == nil {
		checkers = EnabledCheckersFromEnv()
	} else if !opts.Disabled && len(checkers) == 0 && initCheckers != nil {
		checkers = slices.Clone(initCheckers())
		initDone = true
		initCheckers = nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	runCtx, runCancel := context.WithCancel(ctx)
	return &BackgroundChecks{
		cwd:          opts.CWD,
		report:       opts.Report,
		checkers:     checkers,
		initCheckers: initCheckers,
		initDone:     initDone,
		disabled:     opts.Disabled,
		ctx:          ctx,
		cancel:       cancel,
		runCtx:       runCtx,
		runCancel:    runCancel,
		units:        make(map[string]*unitState),
		subscribers:  make(map[uint64]func()),
	}
}

// SetReport sets the callback that receives each report of new errors: the session's check-report message (agent-session.ts
// _sendCheckReport). A Session sets it on the BackgroundChecks it is given, which are made before it.
func (b *BackgroundChecks) SetReport(report func(text string)) {
	b.mu.Lock()
	b.report = report
	b.mu.Unlock()
}

// Enabled reports whether any checker is configured and background checks are currently enabled.
func (b *BackgroundChecks) Enabled() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.checkers) > 0 && !b.disabled
}

func (b *BackgroundChecks) ensureCheckersInitialized() {
	b.initMu.Lock()
	defer b.initMu.Unlock()

	b.mu.Lock()
	if b.disposed || len(b.checkers) > 0 || b.initDone || b.initCheckers == nil {
		b.mu.Unlock()
		return
	}
	initFn := b.initCheckers
	b.mu.Unlock()

	loaded := slices.Clone(initFn())

	b.mu.Lock()
	b.initDone = true
	b.initCheckers = nil
	if len(b.checkers) == 0 && len(loaded) > 0 {
		b.checkers = loaded
	}
	b.mu.Unlock()
}

// SetEnabled enables or disables background checks at runtime and returns the resulting Enabled state.
// Disabling cancels pending timers and in-flight checks, clears current diagnostics, and notifies subscribers.
// Enabling lazily invokes InitCheckers once when no checkers have been initialized yet.
func (b *BackgroundChecks) SetEnabled(enabled bool) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	if b.disposed {
		b.mu.Unlock()
		return false
	}
	if !enabled {
		prev := len(b.checkers) > 0 && !b.disabled
		changed := false
		if !b.disabled {
			changed = true
		}
		b.disabled = true
		b.disableSeq++
		if b.runCancel != nil {
			b.runCancel()
		}
		for _, state := range b.units {
			if state.timer != nil {
				state.timer.Stop()
				state.timer = nil
			}
			if len(state.edited) > 0 || len(state.lastDiags) > 0 || state.dirty || len(state.lint) > 0 {
				changed = true
			}
			clear(state.edited)
			state.dirty = false
			state.lint = nil
			state.lastDiags = nil
			state.lastUpdated = time.Time{}
		}
		b.notifyIfIdleLocked()
		next := len(b.checkers) > 0 && !b.disabled
		var subs []func()
		if (next != prev || changed) && !b.disposed {
			subs = b.snapshotSubscribersLocked()
		}
		b.mu.Unlock()
		notifySubscribers(subs)
		return next
	}

	// µPi: run lazy InitCheckers outside b.mu, guarding against concurrent SetEnabled(false) or Dispose.
	seq := b.disableSeq
	needInit := len(b.checkers) == 0 && !b.initDone && b.initCheckers != nil
	if needInit {
		b.mu.Unlock()
		b.ensureCheckersInitialized()
		b.mu.Lock()
		if b.disposed {
			b.mu.Unlock()
			return false
		}
		if b.disableSeq != seq {
			res := len(b.checkers) > 0 && !b.disabled
			b.mu.Unlock()
			return res
		}
	}

	prev := len(b.checkers) > 0 && !b.disabled
	changed := false
	if len(b.checkers) > 0 {
		if b.disabled {
			changed = true
		}
		b.disabled = false
		if b.runCtx == nil || b.runCtx.Err() != nil {
			b.runCtx, b.runCancel = context.WithCancel(b.ctx)
		}
	}
	next := len(b.checkers) > 0 && !b.disabled
	var subs []func()
	if (next != prev || changed) && !b.disposed {
		subs = b.snapshotSubscribersLocked()
	}
	b.mu.Unlock()
	notifySubscribers(subs)
	return next
}

// Runs reports whether the named checker is enabled.
func (b *BackgroundChecks) Runs(name string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	if b.disabled {
		b.mu.Unlock()
		return false
	}
	checkers := b.checkers
	b.mu.Unlock()
	for _, c := range checkers {
		if c.Name() == name {
			return true
		}
	}
	return false
}

// messageLineRE matches a line number a checker writes into a message ("toml: line 2 (last key ...)", "yaml: line 2: ...", go vet's "defined on
// line 12", bash's "from `if' command on line 7").
var messageLineRE = regexp.MustCompile(`\b([Ll]ine) \d+`)

// Fingerprint returns a position-independent key for a diagnostic (file, severity, code, message). A line number inside the message is part of
// the position too: an edit above a pre-existing error changes it, and the error must still match its baseline.
func Fingerprint(d Diagnostic) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%s", d.File, d.Severity, d.Code, messageLineRE.ReplaceAllString(d.Message, "$1 N"))
}

func countDiagnostics(diags []Diagnostic) map[string]int {
	m := make(map[string]int, len(diags))
	for _, d := range diags {
		m[Fingerprint(d)]++
	}
	return m
}

func newAgainst(diags []Diagnostic, before map[string]int, hasBefore bool, files map[string]struct{}) []Diagnostic {
	remaining := make(map[string]int, len(before))
	for k, v := range before {
		remaining[k] = v
	}
	var fresh []Diagnostic
	for _, d := range diags {
		key := Fingerprint(d)
		if remaining[key] > 0 {
			remaining[key]--
			continue
		}
		if !hasBefore {
			if _, ok := files[d.File]; !ok {
				continue
			}
		}
		fresh = append(fresh, d)
	}
	return fresh
}

// µPi: run checker.Matches and checker.Unit outside b.mu so filesystem/config probing never blocks Snapshot, Busy, or SetEnabled.
func (b *BackgroundChecks) discoverUnits(path string) []*CheckUnit {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	if b.disposed || b.disabled || b.ctx.Err() != nil || len(b.checkers) == 0 {
		b.mu.Unlock()
		return nil
	}
	checkers := b.checkers
	b.mu.Unlock()

	var units []*CheckUnit
	for _, checker := range checkers {
		if !checker.Matches(path) {
			continue
		}
		if unit := checker.Unit(path); unit != nil {
			units = append(units, unit)
		}
	}
	return units
}

func (b *BackgroundChecks) registerUnitsLocked(units []*CheckUnit) []*unitState {
	states := make([]*unitState, 0, len(units))
	for _, unit := range units {
		state, ok := b.units[unit.Key]
		if !ok {
			state = &unitState{
				unit:       unit,
				edited:     make(map[string]struct{}),
				editedEver: make(map[string]struct{}),
				dirty:      true,
			}
			b.units[unit.Key] = state
			b.order = append(b.order, state)
		}
		states = append(states, state)
	}
	return states
}

// OnRead starts a 0ms baseline check for any matching unit that has not yet been checked.
// Baseline checks do not mark BackgroundChecks as busy.
func (b *BackgroundChecks) OnRead(path string) {
	units := b.discoverUnits(path)
	if len(units) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disposed || b.disabled || b.ctx.Err() != nil {
		return
	}
	for _, state := range b.registerUnitsLocked(units) {
		if !state.hasErrors && !state.running && state.timer == nil {
			b.scheduleLocked(state, 0)
		}
	}
}

// AwaitBaseline is called before path is written. It waits, up to ChecksWaitDuration, for the baseline check of each of path's units that has
// none yet, and starts a baseline that is still scheduled. It is not capped lower: an edit that does not wait for a slow baseline gets the
// file's old errors reported as new, and the model then chases errors it did not make.
//
// Without it, an edit that lands while the baseline started by a read still runs makes that run's result stale, so it is dropped. The check after
// the edit then has no baseline, and every error in the edited file counts as new: an error the file had before the edit is reported as "New
// errors after your changes".
func (b *BackgroundChecks) AwaitBaseline(ctx context.Context, path string) {
	wait := ChecksWaitDuration()
	if wait <= 0 {
		return
	}
	units := b.discoverUnits(path)
	if len(units) == 0 {
		return
	}
	b.mu.Lock()
	if b.disposed || b.disabled || b.ctx.Err() != nil {
		b.mu.Unlock()
		return
	}
	var pending []chan struct{}
	for _, state := range b.registerUnitsLocked(units) {
		if state.hasErrors || len(state.editedEver) > 0 {
			continue
		}
		if !state.running && state.timer != nil {
			state.timer.Stop()
			state.timer = nil
			b.startLocked(state)
		}
		if state.running && !state.runningForEdits {
			pending = append(pending, state.runDone)
		}
	}
	b.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// OnEdited marks path as edited and schedules a debounced check after SettleDelay (150ms).
func (b *BackgroundChecks) OnEdited(path string) {
	units := b.discoverUnits(path)
	if len(units) == 0 {
		return
	}
	b.mu.Lock()
	if b.disposed || b.disabled || b.ctx.Err() != nil {
		b.mu.Unlock()
		return
	}
	states := b.registerUnitsLocked(units)
	for _, state := range states {
		state.edited[path] = struct{}{}
		state.editedEver[path] = struct{}{}
		state.dirty = true
		b.scheduleLocked(state, SettleDelay)
	}
	var subs []func()
	if len(states) > 0 && !b.disposed {
		subs = b.snapshotSubscribersLocked()
	}
	b.mu.Unlock()
	notifySubscribers(subs)
}

func (b *BackgroundChecks) scheduleLocked(state *unitState, delay time.Duration) {
	if b.disposed || b.disabled || b.ctx.Err() != nil {
		return
	}
	if state.timer != nil {
		state.timer.Stop()
		state.timer = nil
	}
	state.timer = time.AfterFunc(delay, func() {
		b.mu.Lock()
		state.timer = nil
		if b.disposed || b.disabled || b.ctx.Err() != nil || state.running {
			b.mu.Unlock()
			return
		}
		b.startLocked(state)
		b.mu.Unlock()
	})
}

func (b *BackgroundChecks) startLocked(state *unitState) {
	if b.runCtx == nil || b.runCtx.Err() != nil {
		b.runCtx, b.runCancel = context.WithCancel(b.ctx)
	}
	runCtx := b.runCtx
	state.dirty = false
	edited := make(map[string]struct{}, len(state.edited))
	for k := range state.edited {
		edited[k] = struct{}{}
	}
	state.running = true
	state.runningForEdits = len(edited) > 0
	state.runDone = make(chan struct{})

	go b.runUnit(state, edited, runCtx)
}

func (b *BackgroundChecks) runUnit(state *unitState, edited map[string]struct{}, runCtx context.Context) {
	diags, err := state.unit.Checker.Run(runCtx, state.unit)

	var reportMsg string

	b.mu.Lock()
	canceled := b.disabled || b.disposed || runCtx.Err() != nil
	if !canceled {
		if err != nil {
			// A file edited again during the run stays edited: the rerun (state.dirty) reports its errors.
			if !state.dirty {
				for f := range edited {
					delete(state.edited, f)
				}
			}
		} else if !state.dirty {
			for f := range edited {
				delete(state.edited, f)
			}
			state.lastDiags = append([]Diagnostic(nil), diags...)
			state.lastUpdated = time.Now()
			var errs, lints []Diagnostic
			for _, d := range diags {
				if d.Severity == SeverityError {
					errs = append(errs, d)
				} else {
					lints = append(lints, d)
				}
			}
			errorsBefore := state.errors
			hadErrorsBefore := state.hasErrors
			state.errors = countDiagnostics(errs)
			state.hasErrors = true

			if len(state.editedEver) == 0 {
				state.lintBaseline = countDiagnostics(lints)
				state.hasLintBaseline = true
			} else {
				state.lint = newAgainst(lints, state.lintBaseline, state.hasLintBaseline, state.editedEver)
				if len(edited) > 0 {
					fresh := newAgainst(errs, errorsBefore, hadErrorsBefore, edited)
					if len(fresh) > 0 {
						reportMsg = b.format(fmt.Sprintf("New errors after your changes (%s check):", state.unit.Checker.Name()), fresh)
					}
				}
			}
		}
		if report := b.report; reportMsg != "" && report != nil && !b.disposed && !b.disabled && runCtx.Err() == nil {
			// The report is sent before the check counts as done, so a run that waits for its checks (Settle) finds it queued, as the
			// setImmediate in background-checks.ts settle lets it reach the queue first. The unit still counts as running meanwhile, so no
			// check of it starts.
			b.mu.Unlock()
			report(reportMsg)
			b.mu.Lock()
		}
	}

	state.running = false
	state.runningForEdits = false
	close(state.runDone)
	state.runDone = nil
	shouldRestart := state.dirty && state.timer == nil && !b.disabled && !b.disposed && b.ctx.Err() == nil && b.runCtx != nil && b.runCtx.Err() == nil
	if shouldRestart {
		b.startLocked(state)
	} else {
		b.notifyIfIdleLocked()
	}
	var subs []func()
	if !b.disposed && !canceled {
		subs = b.snapshotSubscribersLocked()
	}
	b.mu.Unlock()
	notifySubscribers(subs)
}

func (b *BackgroundChecks) format(title string, diags []Diagnostic) string {
	limit := min(len(diags), MaxReported)
	lines := make([]string, 0, limit+2)
	lines = append(lines, title)
	for i := 0; i < limit; i++ {
		d := diags[i]
		codePart := ""
		if d.Code != "" {
			codePart = " " + d.Code
		}
		lines = append(lines, fmt.Sprintf("  %s:%d:%d%s: %s", ShownPath(d.File, b.cwd), d.Line, d.Column, codePart, d.Message))
	}
	if len(diags) > MaxReported {
		lines = append(lines, fmt.Sprintf("  ... and %d more", len(diags)-MaxReported))
	}
	return strings.Join(lines, "\n")
}

// TakeLintReport returns formatted lint findings introduced since the baseline and promotes them
// into the baseline so they are not reported again. Returns "" when there are none.
func (b *BackgroundChecks) TakeLintReport() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.disabled {
		return ""
	}

	var findings []Diagnostic
	var linters []string
	seenLinter := make(map[string]struct{})
	for _, state := range b.order {
		if len(state.lint) == 0 {
			continue
		}
		findings = append(findings, state.lint...)
		name := state.unit.Checker.Name()
		if _, ok := seenLinter[name]; !ok {
			seenLinter[name] = struct{}{}
			linters = append(linters, name)
		}
		if state.lintBaseline == nil {
			state.lintBaseline = make(map[string]int)
		}
		for k, v := range countDiagnostics(state.lint) {
			state.lintBaseline[k] += v
		}
		state.hasLintBaseline = true
		state.lint = nil
	}
	if len(findings) == 0 {
		return ""
	}
	return b.format(
		fmt.Sprintf("Lint findings in what you changed (%s, as this project configures them); fix them, or say why they stay:", strings.Join(linters, ", ")),
		findings,
	)
}

// Busy reports whether any check for edits is running or pending.
func (b *BackgroundChecks) Busy() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.busyLocked()
}

func (b *BackgroundChecks) busyLocked() bool {
	if b.disabled {
		return false
	}
	for _, state := range b.units {
		if state.runningForEdits || len(state.edited) > 0 {
			return true
		}
	}
	return false
}

func (b *BackgroundChecks) notifyIfIdleLocked() {
	if b.busyLocked() {
		return
	}
	for _, ch := range b.idleWaiters {
		close(ch)
	}
	b.idleWaiters = nil
}

// WaitForIdle blocks until no check for edits is running or pending, timeout expires, or ctx is canceled.
func (b *BackgroundChecks) WaitForIdle(ctx context.Context, timeout time.Duration) {
	b.mu.Lock()
	if !b.busyLocked() || b.disposed {
		b.mu.Unlock()
		return
	}
	ch := make(chan struct{})
	b.idleWaiters = append(b.idleWaiters, ch)
	b.mu.Unlock()
	removeWaiter := func() {
		b.mu.Lock()
		for i, w := range b.idleWaiters {
			if w == ch {
				b.idleWaiters = append(b.idleWaiters[:i], b.idleWaiters[i+1:]...)
				break
			}
		}
		b.mu.Unlock()
	}

	if timeout <= 0 {
		select {
		case <-ch:
		case <-ctx.Done():
			removeWaiter()
		}
		return
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		removeWaiter()
	case <-ctx.Done():
		removeWaiter()
	}
}

// Settle runs before a run ends: it waits for the checks of the run's edits, up to ChecksWaitDuration, so their errors (sent through
// Report) still reach it. Then, when hasQueued says nothing is waiting for the agent, it returns the lint findings the agent's changes
// brought, which wait until the run would end so as not to interrupt it; "" when there are none (background-checks.ts settle).
func (b *BackgroundChecks) Settle(ctx context.Context, hasQueued func() bool) string {
	if !b.Enabled() {
		return ""
	}
	if wait := ChecksWaitDuration(); wait > 0 && b.Busy() {
		b.WaitForIdle(ctx, wait)
	}
	if hasQueued != nil && hasQueued() {
		return ""
	}
	return b.TakeLintReport()
}

// Snapshot returns a point-in-time summary of BackgroundChecks state and latest diagnostics.
func (b *BackgroundChecks) Snapshot() CheckSnapshot {
	if b == nil {
		return CheckSnapshot{Diagnostics: []SnapshotDiagnostic{}}
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	enabled := len(b.checkers) > 0 && !b.disabled
	snap := CheckSnapshot{
		Enabled:     enabled,
		Busy:        enabled && b.busyLocked(),
		Diagnostics: make([]SnapshotDiagnostic, 0),
	}
	if !enabled {
		return snap
	}
	for _, state := range b.order {
		if state.lastUpdated.After(snap.UpdatedAt) {
			snap.UpdatedAt = state.lastUpdated
		}
		checkerName := ""
		if state.unit != nil && state.unit.Checker != nil {
			checkerName = state.unit.Checker.Name()
		}
		for _, d := range state.lastDiags {
			snap.Diagnostics = append(snap.Diagnostics, SnapshotDiagnostic{
				Checker:  checkerName,
				File:     ShownPath(d.File, b.cwd),
				Line:     d.Line,
				Column:   d.Column,
				Severity: d.Severity,
				Code:     d.Code,
				Message:  d.Message,
			})
		}
	}
	return snap
}

// Subscribe registers a listener called whenever check busy state or diagnostics update.
// Callbacks are invoked outside b.mu so they may safely call Snapshot().
func (b *BackgroundChecks) Subscribe(fn func()) func() {
	if b == nil || fn == nil {
		return func() {}
	}
	b.mu.Lock()
	if b.disposed {
		b.mu.Unlock()
		return func() {}
	}
	b.nextSubID++
	id := b.nextSubID
	if b.subscribers == nil {
		b.subscribers = make(map[uint64]func())
	}
	b.subscribers[id] = fn
	b.mu.Unlock()

	return func() {
		b.mu.Lock()
		delete(b.subscribers, id)
		b.mu.Unlock()
	}
}

func (b *BackgroundChecks) snapshotSubscribersLocked() []func() {
	if len(b.subscribers) == 0 {
		return nil
	}
	subs := make([]func(), 0, len(b.subscribers))
	for _, fn := range b.subscribers {
		subs = append(subs, fn)
	}
	return subs
}

func notifySubscribers(subs []func()) {
	for _, fn := range subs {
		fn()
	}
}

// Dispose cancels all running/pending checks and wakes any WaitForIdle callers.
func (b *BackgroundChecks) Dispose() {
	b.cancel()
	b.mu.Lock()
	b.disposed = true
	if b.runCancel != nil {
		b.runCancel()
	}
	b.subscribers = nil
	for _, state := range b.units {
		if state.timer != nil {
			state.timer.Stop()
			state.timer = nil
		}
	}
	for _, ch := range b.idleWaiters {
		close(ch)
	}
	b.idleWaiters = nil
	b.mu.Unlock()
}
