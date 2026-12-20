package subagents

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
)

// stalledPlanningProvider blocks indefinitely on Call 1 (simulating a worker stuck in extended
// planning/generation without issuing tool calls) until its stream context is canceled, then
// answers Call 2 immediately with the steering prompt it received.
type stalledPlanningProvider struct {
	mu           sync.Mutex
	calls        int
	call1Started chan struct{}
	call1Aborted chan struct{}
	call2Prompt  chan string
}

func (p *stalledPlanningProvider) ID() string   { return "faux-stalled" }
func (p *stalledPlanningProvider) Close() error { return nil }

func (p *stalledPlanningProvider) Stream(ctx context.Context, transcript ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()

	stream := ai.NewAssistantMessageEventStream()
	if n == 1 {
		partial := &ai.AssistantMessage{
			Provider: p.ID(),
			Model:    "faux-stalled-1",
			Content:  []ai.AssistantContentBlock{ai.TextContent{Text: "Still planning..."}},
		}
		_ = stream.Push(ai.StartEvent{Partial: partial})
		_ = stream.Push(ai.TextStartEvent{ContentIndex: 0})
		_ = stream.Push(ai.TextDeltaEvent{ContentIndex: 0, Delta: "Still planning..."})
		select {
		case <-p.call1Started:
		default:
			close(p.call1Started)
		}
		go func() {
			<-ctx.Done()
			aborted := &ai.AssistantMessage{
				Provider:     p.ID(),
				Model:        "faux-stalled-1",
				StopReason:   ai.StopReasonAborted,
				ErrorMessage: "Request was aborted",
				Content:      []ai.AssistantContentBlock{ai.TextContent{Text: "Still planning..."}},
			}
			_ = stream.Push(ai.ErrorEvent{Reason: ai.StopReasonAborted, Error: aborted})
			select {
			case <-p.call1Aborted:
			default:
				close(p.call1Aborted)
			}
		}()
		return stream, nil
	}

	msgs := transcript.Messages()
	lastUser := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if um, ok := msgs[i].(ai.UserMessage); ok {
			switch c := um.Content.(type) {
			case ai.UserText:
				lastUser = string(c)
			case ai.UserContentBlocks:
				for _, b := range c {
					if tc, ok := b.(ai.TextContent); ok {
						lastUser = tc.Text
						break
					}
				}
			}
			break
		}
	}
	select {
	case p.call2Prompt <- lastUser:
	default:
	}

	reply := "steered-ok: " + strings.TrimSpace(lastUser)
	msg := &ai.AssistantMessage{
		Provider:   p.ID(),
		Model:      "faux-stalled-1",
		StopReason: ai.StopReasonStop,
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: reply}},
	}
	_ = stream.Push(ai.StartEvent{Partial: msg})
	_ = stream.Push(ai.TextStartEvent{ContentIndex: 0})
	_ = stream.Push(ai.TextDeltaEvent{ContentIndex: 0, Delta: reply})
	_ = stream.Push(ai.TextEndEvent{ContentIndex: 0, Content: reply})
	_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
	return stream, nil
}

// µPi: guards #96 — a steering message sent to a subagent stuck in extended model generation
// (0 in-flight tool calls) must interrupt the active stream immediately and pivot to the steer
// without reporting a spurious abort error.
func TestSteeringInterruptsStalledSubagentGeneration(t *testing.T) {
	cwd := t.TempDir()
	agentDir := t.TempDir()
	prov := &stalledPlanningProvider{
		call1Started: make(chan struct{}),
		call1Aborted: make(chan struct{}),
		call2Prompt:  make(chan string, 1),
	}
	model := &ai.Model{
		ID:          "faux-stalled-1",
		DisplayName: "Faux Stalled 1",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
			Reasoning:  true,
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 64000,
			MaxThinking:   ai.ThinkingLevelHigh,
		},
	}
	svcs, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
		CWD:      cwd,
		AgentDir: agentDir,
		ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
			NoExtensions:             true,
			NoThemes:                 true,
			ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
			AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	created, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    model,
	})
	if err != nil {
		svcs.Close()
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	if err := created.Session.BindExtensions(context.Background(), coding.ExtensionBindings{Mode: extension.ModePrint}); err != nil {
		_ = created.Session.Close()
		svcs.Close()
		t.Fatalf("BindExtensions: %v", err)
	}
	t.Cleanup(func() {
		ReleaseSession(created.Session)
		_ = created.Session.Close()
		svcs.Close()
	})

	mgr := ForSession(created.Session)
	if mgr == nil {
		t.Fatal("expected subagent manager")
	}

	res, err := mgr.Invoke(context.Background(), InvokeSpec{
		TypeName: "research",
		Role:     "Stalled Planner",
		Prompt:   "Plan forever without calling tools",
	})
	if err != nil {
		t.Fatalf("Invoke failed: %v", err)
	}

	// Wait until the worker is actively inside Call 1's stalled generation stream.
	select {
	case <-prov.call1Started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never entered Call 1 generation")
	}

	// Send steering message while the worker is stuck generating with 0 tool calls.
	if _, err := mgr.SendMessage(jobs.RootAgentID, res.ID, "Pivot now: return final summary"); err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	// Call 1 must be aborted promptly without waiting for a tool call.
	select {
	case <-prov.call1Aborted:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled generation was not interrupted by steering message")
	}

	// Call 2 must receive the steering message immediately.
	select {
	case got := <-prov.call2Prompt:
		if !strings.Contains(got, "Pivot now: return final summary") {
			t.Fatalf("Call 2 prompt = %q, want steering body", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not pivot to Call 2 with the steering message")
	}

	// Wait for the worker to finish Turn 2 cleanly and settle to StatusIdle with no error.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, ok := created.Session.BackgroundJobs().Get(res.ID)
		if ok && job.Status == jobs.StatusIdle {
			if strings.HasPrefix(job.StateDetail, "error:") {
				t.Fatalf("unexpected error state after steer interrupt: %q", job.StateDetail)
			}
			if !strings.Contains(job.LastMessage, "steered-ok:") {
				t.Fatalf("LastMessage = %q, want steered-ok reply", job.LastMessage)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	job, _ := created.Session.BackgroundJobs().Get(res.ID)
	t.Fatalf("worker did not settle to idle after steer interrupt; status=%s detail=%q", job.Status, job.StateDetail)
}
