package coding

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// TestDesktopFacade guards the public µPi facade used by external Go hosts (upi-daemon):
// PackageManager list/persist, Session job snapshot/subscription/kill, ProjectConfigDir,
// SearchProject, and session listing/loading helpers.
func TestDesktopFacade(t *testing.T) {
	t.Run("package manager lists configured sources", func(t *testing.T) {
		cwd := t.TempDir()
		agentDir := t.TempDir()
		sm := NewInMemorySettingsManager(Settings{})
		pm := NewPackageManager(cwd, agentDir, sm, PackageCommandOutputCapture)
		if got := pm.ListConfiguredPackages(); len(got) != 0 {
			t.Fatalf("expected 0 packages, got %d", len(got))
		}
		if got := pm.CheckForAvailableUpdates(); len(got) != 0 {
			t.Fatalf("expected 0 updates, got %d", len(got))
		}
	})

	t.Run("session jobs snapshot subscribe and kill", func(t *testing.T) {
		mgr := jobs.NewManager()
		sess := &Session{backgroundJobs: mgr}

		var (
			mu     sync.Mutex
			events []string
		)
		unsub := sess.SubscribeJobs(func(eventType string, job JobSnapshot) {
			mu.Lock()
			events = append(events, eventType+":"+job.ID)
			mu.Unlock()
		})
		defer unsub()

		killed := make(chan struct{})
		handle := mgr.Add(jobs.JobSpec{
			Command: "sleep 60",
			CWD:     t.TempDir(),
			Output:  func() string { return "live line\n" },
			Kill:    func() { close(killed) },
		}, time.Now())

		snaps := sess.JobsSnapshot()
		if len(snaps) != 1 || snaps[0].ID != handle.Job.ID || snaps[0].Tail != "live line\n" {
			t.Fatalf("unexpected jobs snapshot: %+v", snaps)
		}
		if !sess.KillJob(handle.Job.ID) {
			t.Fatalf("expected KillJob to succeed")
		}
		<-killed
		code := 143
		handle.End(jobs.StatusKilled, &code, "done tail")

		mu.Lock()
		gotEvents := append([]string(nil), events...)
		mu.Unlock()
		if len(gotEvents) != 2 || gotEvents[0] != "start:bg1" || gotEvents[1] != "end:bg1" {
			t.Fatalf("unexpected job events: %v", gotEvents)
		}
	})

	t.Run("project config dir and docsearch", func(t *testing.T) {
		dir := t.TempDir()
		if got := ProjectConfigDir(dir); filepath.Dir(got) != dir {
			t.Fatalf("ProjectConfigDir(%q) = %q", dir, got)
		}
		src := filepath.Join(dir, "hello.go")
		if err := os.WriteFile(src, []byte("package demo\n\n// BarrierSchedulerMarker finds mixed batches.\nfunc BarrierSchedulerMarker() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, ready := SearchProject(context.Background(), dir, "BarrierSchedulerMarker", 5, 5*time.Second)
		if !ready {
			t.Fatalf("expected docsearch index to become ready")
		}
		if len(hits) == 0 || hits[0].Path != "hello.go" {
			t.Fatalf("expected hello.go hit, got %+v", hits)
		}
	})

	t.Run("list and load persisted sessions across workspaces", func(t *testing.T) {
		agentDir := t.TempDir()
		cwdA := t.TempDir()
		cwdB := t.TempDir()

		empty, err := ListAllSessions(agentDir)
		if err != nil || len(empty) != 0 {
			t.Fatalf("ListAllSessions(empty) = (%d, %v)", len(empty), err)
		}
		if _, err := LoadSessionFile(filepath.Join(agentDir, "does-not-exist.jsonl")); err == nil {
			t.Fatalf("expected LoadSessionFile to fail on missing file")
		}

		makePersisted := func(cwd, name, text string) string {
			t.Helper()
			svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
				CWD:      cwd,
				AgentDir: agentDir,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer svcs.Close()
			sm, err := SessionManagerFor(svcs, SessionStartOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sm.AppendSessionInfo(name); err != nil {
				t.Fatal(err)
			}
			if _, err := sm.AppendMessage(agent.AgentMessage{
				User: &agent.UserMessage{
					Role:      agent.RoleUser,
					Content:   ai.UserText(text),
					Timestamp: time.Now().UnixMilli(),
				},
			}); err != nil {
				t.Fatal(err)
			}
			return sm.Path()
		}

		pathA := makePersisted(cwdA, "Session A", "hello from A")
		time.Sleep(5 * time.Millisecond)
		pathB := makePersisted(cwdB, "Session B", "hello from B")

		all, err := ListAllSessions(agentDir)
		if err != nil {
			t.Fatalf("ListAllSessions: %v", err)
		}
		if len(all) != 2 || all[0].Path != pathB || all[1].Path != pathA {
			t.Fatalf("unexpected ListAllSessions ordering/count: %+v", all)
		}

		onlyA, err := ListSessionsForCWD(cwdA, agentDir)
		if err != nil {
			t.Fatalf("ListSessionsForCWD: %v", err)
		}
		if len(onlyA) != 1 || onlyA[0].Path != pathA || onlyA[0].Name != "Session A" {
			t.Fatalf("unexpected ListSessionsForCWD: %+v", onlyA)
		}

		loaded, err := LoadSessionFile(pathA)
		if err != nil {
			t.Fatalf("LoadSessionFile: %v", err)
		}
		if loaded.GetSessionName() != "Session A" || len(loaded.BuildSessionContext().Messages) != 1 {
			t.Fatalf("unexpected loaded session: name=%q msgs=%d", loaded.GetSessionName(), len(loaded.BuildSessionContext().Messages))
		}
	})
}
