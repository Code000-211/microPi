// SPDX-License-Identifier: MIT

package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

type cacheHygieneCaptureProvider struct {
	mu          sync.Mutex
	msg0History [][]byte
	lastMsgs    []ai.Message
}

func (p *cacheHygieneCaptureProvider) ID() string   { return "faux-cache-hygiene" }
func (p *cacheHygieneCaptureProvider) Close() error { return nil }

func (p *cacheHygieneCaptureProvider) Stream(_ context.Context, transcript ai.TranscriptContext, _ ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	msgs := transcript.Messages()
	var msg0Bytes []byte
	if len(msgs) > 0 {
		if sm, ok := msgs[0].(ai.SystemMessage); ok {
			sm.Timestamp = 0
			msg0Bytes, _ = json.Marshal(sm)
		}
	}
	p.mu.Lock()
	p.msg0History = append(p.msg0History, msg0Bytes)
	p.lastMsgs = msgs
	callNum := len(p.msg0History)
	p.mu.Unlock()

	reply := fmt.Sprintf("turn-%d ok", callNum)
	msg := &ai.AssistantMessage{
		Provider:   p.ID(),
		Model:      "faux-hygiene-1",
		StopReason: ai.StopReasonStop,
		Content:    []ai.AssistantContentBlock{ai.TextContent{Text: reply}},
	}
	stream := ai.NewAssistantMessageEventStream()
	_ = stream.Push(ai.StartEvent{Partial: msg})
	_ = stream.Push(ai.TextStartEvent{ContentIndex: 0})
	_ = stream.Push(ai.TextDeltaEvent{ContentIndex: 0, Delta: reply})
	_ = stream.Push(ai.TextEndEvent{ContentIndex: 0, Content: reply})
	_ = stream.Push(ai.DoneEvent{Reason: ai.StopReasonStop, Message: msg})
	return stream, nil
}

// Guards Item 9b: Message 0 remains 100% byte-identical across turns, tool-loadout changes,
// and wall-clock advances; runtime changes are delivered via tail SystemMessage diffs instead of
// mutating Message 0.
func TestPromptCacheHygiene_Message0ByteIdenticalAcrossTurnsToolLoadoutAndClock(t *testing.T) {
	prov := &cacheHygieneCaptureProvider{}
	model := &ai.Model{
		ID:          "faux-hygiene-1",
		DisplayName: "Faux Hygiene 1",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 64000,
		},
	}

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      t.TempDir(),
		AgentDir: t.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    model,
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	defer func() { _ = res.Session.Close() }()

	// Turn 1: initial prompt.
	if _, err := res.Session.Send(context.Background(), "turn 1: hello"); err != nil {
		t.Fatalf("turn 1: %v", err)
	}
	// Advance wall clock slightly and change active tool loadout (subset of tools).
	time.Sleep(15 * time.Millisecond)
	res.Session.SetActiveToolsByName([]string{"read", "grep"})

	// Turn 2: after loadout narrowing.
	if _, err := res.Session.Send(context.Background(), "turn 2: after loadout change"); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	// Restore broader loadout and advance clock again.
	time.Sleep(15 * time.Millisecond)
	res.Session.SetActiveToolsByName([]string{"read", "bash", "edit", "write"})

	// Turn 3: after loadout restoration.
	if _, err := res.Session.Send(context.Background(), "turn 3: after restore"); err != nil {
		t.Fatalf("turn 3: %v", err)
	}

	prov.mu.Lock()
	history := append([][]byte(nil), prov.msg0History...)
	prov.mu.Unlock()

	if len(history) != 3 {
		t.Fatalf("expected 3 provider calls, got %d", len(history))
	}
	if len(history[0]) == 0 {
		t.Fatalf("expected non-empty Message 0 on turn 1")
	}
	identical := 0
	for i := 1; i < len(history); i++ {
		if !bytes.Equal(history[0], history[i]) {
			t.Fatalf("Message 0 mutated between turn 1 and turn %d!\nturn1: %s\nturn%d: %s",
				i+1, string(history[0]), i+1, string(history[i]))
		}
		identical++
	}
	t.Logf("EMPIRICAL_9B: turns=3 msg0_bytes=%d msg0_byte_identical=%d/%d (100%%) across tool-loadout changes and clock advances",
		len(history[0]), identical, len(history)-1)
}

// Guards Item 9a session wiring: Session's transformLLMMessages enforces model.InputLimits
// via EvictImagesBlockCutLLM without mutating persisted session messages.
func TestSessionTransformLLMMessages_EvictImagesBlockCut(t *testing.T) {
	prov := &cacheHygieneCaptureProvider{}
	model := &ai.Model{
		ID:          "faux-img-limit",
		DisplayName: "Faux Img Limit",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow:  64000,
			SupportsImages: true,
		},
		InputLimits: &ai.ModelInputLimits{
			MaxRequestBytes: 32 * 1024 * 1024,
			Images:          &ai.ModelImageInputLimits{MaxPerRequest: 4},
		},
	}

	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      t.TempDir(),
		AgentDir: t.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    model,
	})
	if err != nil {
		t.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	defer func() { _ = res.Session.Close() }()

	// Seed 6 user messages each with 1 image (exceeds MaxPerRequest=4).
	imgData := strings.Repeat("A", 1024)
	seeded := make([]agent.AgentMessage, 0, 6)
	for i := 0; i < 6; i++ {
		seeded = append(seeded, agent.AgentMessage{
			User: &agent.UserMessage{
				Role: "user",
				Content: ai.UserContentBlocks{
					ai.TextContent{Text: fmt.Sprintf("img %d", i)},
					ai.ImageContent{Data: imgData, MimeType: "image/png"},
				},
			},
		})
	}
	res.Session.Agent().SetMessages(seeded)

	if _, err := res.Session.Send(context.Background(), "describe latest"); err != nil {
		t.Fatalf("Send: %v", err)
	}

	prov.mu.Lock()
	sent := prov.lastMsgs
	prov.mu.Unlock()

	sentImages := 0
	for _, m := range sent {
		if um, ok := m.(ai.UserMessage); ok {
			if blocks, ok := um.Content.(ai.UserContentBlocks); ok {
				for _, b := range blocks {
					if _, isImg := b.(ai.ImageContent); isImg {
						sentImages++
					}
				}
			}
		}
	}
	if sentImages > 4 {
		t.Fatalf("expected transformLLMMessages to cap images <=4, provider received %d", sentImages)
	}
	// Verify persisted in-memory session messages were NOT mutated (all 6 images still present).
	persistedImages := 0
	for _, m := range res.Session.Messages() {
		if m.User != nil {
			if blocks, ok := m.User.Content.(ai.UserContentBlocks); ok {
				for _, b := range blocks {
					if _, isImg := b.(ai.ImageContent); isImg {
						persistedImages++
					}
				}
			}
		}
	}
	if persistedImages != 6 {
		t.Fatalf("expected persisted session history untouched (6 images), got %d", persistedImages)
	}
}

func BenchmarkPromptCacheHygiene_Message0Stability(b *testing.B) {
	prov := &cacheHygieneCaptureProvider{}
	model := &ai.Model{
		ID:          "faux-hygiene-bench",
		DisplayName: "Faux Hygiene Bench",
		Provider:    prov,
		ProviderMeta: ai.ProviderMetadata{
			ProviderID: prov.ID(),
		},
		Capabilities: ai.ModelCapabilities{
			ContextWindow: 64000,
		},
	}
	svcs, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{
		CWD:      b.TempDir(),
		AgentDir: b.TempDir(),
		ResourceLoaderOptions: &DefaultResourceLoaderOptions{
			NoExtensions: true,
			NoThemes:     true,
		},
	})
	if err != nil {
		b.Fatalf("CreateAgentSessionServices: %v", err)
	}
	defer svcs.Close()

	res, err := CreateAgentSessionFromServices(CreateAgentSessionFromServicesOptions{
		Services: svcs,
		Model:    model,
	})
	if err != nil {
		b.Fatalf("CreateAgentSessionFromServices: %v", err)
	}
	defer func() { _ = res.Session.Close() }()

	if _, err := res.Session.Send(context.Background(), "warmup"); err != nil {
		b.Fatalf("warmup: %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := res.Session.promptSectionUpdate(res.Session.Messages())
		if err != nil {
			b.Fatal(err)
		}
	}
}
