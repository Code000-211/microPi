// µPi: narrow read-only observability and project search facade for external Go hosts
// (such as upi-daemon) that cannot name microPi's internal packages directly.
package coding

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
	"github.com/MichaelKinsy/PiG/internal/docsearch"
)

// ProjectConfigDir returns the workspace-local configuration directory (typically <cwd>/.micropi).
func ProjectConfigDir(cwd string) string {
	return icodingagent.ProjectConfigDir(cwd)
}

// ListAllSessions lists all valid session JSONL files across all project directories under agentDir/sessions,
// ordered newest activity first. Empty agentDir falls back to DefaultAgentDir().
func ListAllSessions(agentDir string) ([]SessionInfo, error) {
	if agentDir == "" {
		agentDir = DefaultAgentDir()
	}
	root := filepath.Join(agentDir, "sessions")
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SessionInfo{}, nil
		}
		return nil, err
	}
	out := make([]SessionInfo, 0)
	for _, entry := range entries {
		subDir := filepath.Join(root, entry.Name())
		info, statErr := os.Stat(subDir)
		if statErr != nil || !info.IsDir() {
			continue
		}
		list, listErr := icodingagent.NewSessionManagerWithDir("", subDir).ListSessions()
		if listErr != nil {
			continue
		}
		out = append(out, list...)
	}
	slices.SortStableFunc(out, func(a, b SessionInfo) int {
		return cmp.Compare(b.Modified.UnixMilli(), a.Modified.UnixMilli())
	})
	return out, nil
}

// ListSessionsForCWD lists all valid session JSONL files for cwd under agentDir, ordered newest activity first.
// Empty agentDir falls back to DefaultAgentDir().
func ListSessionsForCWD(cwd, agentDir string) ([]SessionInfo, error) {
	if agentDir == "" {
		agentDir = DefaultAgentDir()
	}
	dir := icodingagent.GetDefaultSessionDirPath(cwd, agentDir)
	return icodingagent.NewSessionManagerWithDir(cwd, dir).ListSessions()
}

// LoadSessionFile reads an existing session JSONL file from disk without creating a new session on ENOENT.
func LoadSessionFile(path string) (*SessionManager, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return icodingagent.NewSessionManagerWithDir("", filepath.Dir(path)).Load(path)
}

// JobSnapshot is a serializable snapshot of a background bash job tracked by a Session.
type JobSnapshot struct {
	ID             string     `json:"id"`
	Command        string     `json:"command"`
	CWD            string     `json:"cwd"`
	PID            int        `json:"pid"`
	StartedAt      time.Time  `json:"startedAt"`
	BackgroundedAt time.Time  `json:"backgroundedAt"`
	Status         string     `json:"status"`
	ExitCode       *int       `json:"exitCode,omitempty"`
	EndedAt        *time.Time `json:"endedAt,omitempty"`
	Tail           string     `json:"tail,omitempty"`
	OutputFile     string     `json:"outputFile,omitempty"`
}

func snapshotFromJob(mgr *jobs.Manager, j jobs.Job) JobSnapshot {
	tail := j.Tail
	if j.Status == jobs.StatusRunning && mgr != nil {
		if live := mgr.Output(j.ID); live != "" {
			tail = live
		}
	}
	return JobSnapshot{
		ID:             j.ID,
		Command:        j.Command,
		CWD:            j.CWD,
		PID:            j.PID,
		StartedAt:      j.StartedAt,
		BackgroundedAt: j.BackgroundedAt,
		Status:         string(j.Status),
		ExitCode:       j.ExitCode,
		EndedAt:        j.EndedAt,
		Tail:           tail,
		OutputFile:     j.OutputFile,
	}
}

// JobsSnapshot returns snapshots of all tracked background jobs for this session, oldest first.
func (s *Session) JobsSnapshot() []JobSnapshot {
	if s == nil || s.backgroundJobs == nil {
		return nil
	}
	list := s.backgroundJobs.List()
	out := make([]JobSnapshot, len(list))
	for i, j := range list {
		out[i] = snapshotFromJob(s.backgroundJobs, j)
	}
	return out
}

// KillJob stops a running background job by ID.
func (s *Session) KillJob(id string) bool {
	if s == nil || s.backgroundJobs == nil {
		return false
	}
	return s.backgroundJobs.Kill(id)
}

// SubscribeJobs registers a listener for background job start/end events and returns an unsubscribe function.
func (s *Session) SubscribeJobs(fn func(eventType string, job JobSnapshot)) func() {
	if s == nil || s.backgroundJobs == nil || fn == nil {
		return func() {}
	}
	return s.backgroundJobs.Subscribe(func(ev jobs.Event) {
		fn(ev.Type, snapshotFromJob(s.backgroundJobs, ev.Job))
	})
}

// ChecksEnabled reports whether background compiler checks are active for this session.
func (s *Session) ChecksEnabled() bool {
	return s != nil && s.backgroundChecks != nil && s.backgroundChecks.Enabled()
}

// ChecksBusy reports whether any post-edit background check is currently running or pending.
func (s *Session) ChecksBusy() bool {
	return s != nil && s.backgroundChecks != nil && s.backgroundChecks.Busy()
}

// ProjectSearchHit is one ranked code or documentation hit returned by SearchProject.
type ProjectSearchHit struct {
	Path      string  `json:"path"`
	LineStart uint32  `json:"lineStart"`
	LineEnd   uint32  `json:"lineEnd"`
	Heading   string  `json:"heading,omitempty"`
	Text      string  `json:"text,omitempty"`
	Score     float64 `json:"score"`
	Truncated bool    `json:"truncated,omitempty"`
}

// SearchProject queries µPi's local docsearch index for cwd and returns ranked hits.
// The bool reports whether the index was ready within wait.
func SearchProject(ctx context.Context, cwd, query string, limit int, wait time.Duration) ([]ProjectSearchHit, bool) {
	if docsearch.IsDisabled() || cwd == "" || query == "" {
		return nil, false
	}
	if limit <= 0 {
		limit = 10
	}
	if wait <= 0 {
		wait = 2 * time.Second
	}
	proj := docsearch.OpenProject(cwd)
	if proj.Engine == nil {
		return nil, false
	}
	res, ready := proj.Engine.Search(ctx, query, docsearch.SearchOpts{K: limit, MaxChars: 800}, wait)
	if !ready {
		return nil, false
	}
	hits := make([]ProjectSearchHit, len(res.Hits))
	for i, h := range res.Hits {
		path := h.Path
		if h.AbsPath != "" {
			path = proj.Show(h.AbsPath)
		}
		hits[i] = ProjectSearchHit{
			Path:      path,
			LineStart: h.LineStart,
			LineEnd:   h.LineEnd,
			Heading:   h.Heading,
			Text:      h.Text,
			Score:     h.Score,
			Truncated: h.Truncated,
		}
	}
	return hits, true
}
