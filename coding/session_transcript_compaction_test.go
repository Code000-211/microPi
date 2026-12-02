package coding

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

type turnProbe struct {
	calls   int32
	pending bool
	latched bool
}

type probeNoopTool struct {
	fakeTool
	mu      sync.Mutex
	onCall  func() turnProbe
	history []turnProbe
}

func (p *probeNoopTool) Execute(context.Context, string, json.RawMessage, agent.ToolUpdateCallback) (agent.AgentToolResult, error) {
	if p.onCall != nil {
		p.mu.Lock()
		p.history = append(p.history, p.onCall())
		p.mu.Unlock()
	}
	return agent.AgentToolResult{}, nil
}

// µPi: guards prepareNextTurn checking thresholdCompactionFailed so a failed threshold compaction does not
// repeatedly retry or spawn background compaction-ahead summaries on every subsequent tool turn.
func TestPrepareNextTurnDoesNotRetryFailedThresholdCompaction(t *testing.T) {
	t.Run("without ahead", func(t *testing.T) {
		withoutCompactionAhead(t)
		h := newRecoveryHarness(t, harnessOptions{
			settings:      `{"compaction":{"enabled":true,"reserveTokens":2000,"keepRecentTokens":1}}`,
			contextWindow: 10_000,
			maxTokens:     1000,
			tools:         []agent.AgentTool{&fakeTool{name: "noop"}},
		},
			fauxToolCallWithUsage("noop", 9_000),
			fauxToolCallWithUsage("noop", 9_500),
			fauxReply("done", ai.StopReasonStop, time.Second),
		)
		fc := &failingCompactionCompleter{}
		h.session.completer = fc

		if _, err := h.session.Send(t.Context(), "long task"); err != nil {
			t.Fatal(err)
		}
		h.settle(t)

		if got := h.provider.callCount(); got != 3 {
			t.Fatalf("model calls = %d, want 3", got)
		}
		if got := fc.calls.Load(); got != 1 {
			t.Fatalf("compaction attempts = %d, want 1 (latched after first failure)", got)
		}
		if !h.session.thresholdCompactionFailed.Load() {
			t.Fatal("expected thresholdCompactionFailed to be latched true")
		}
	})

	t.Run("with ahead enabled", func(t *testing.T) {
		fc := &failingCompactionCompleter{}
		probe := &probeNoopTool{fakeTool: fakeTool{name: "noop"}}
		lowUsageDone := func([]ai.Message) *ai.AssistantMessage {
			return &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "done"}},
				Provider:   "faux",
				Model:      "faux-1",
				StopReason: ai.StopReasonStop,
				Timestamp:  time.Now().Add(time.Second).UnixMilli(),
				Usage:      ai.Usage{Input: 100, TotalTokens: 100},
			}
		}
		h := newRecoveryHarness(t, harnessOptions{
			settings:      `{"compaction":{"enabled":true,"reserveTokens":2000,"keepRecentTokens":1}}`,
			contextWindow: 10_000,
			maxTokens:     1000,
			tools:         []agent.AgentTool{probe},
		},
			fauxToolCallWithUsage("noop", 9_000),
			fauxToolCallWithUsage("noop", 9_500),
			fauxToolCallWithUsage("noop", 9_600),
			fauxToolCallWithUsage("noop", 9_700),
			lowUsageDone,
		)
		h.session.completer = fc
		probe.onCall = func() turnProbe {
			return turnProbe{
				calls:   fc.calls.Load(),
				pending: h.session.compactionAhead.Pending(),
				latched: h.session.thresholdCompactionFailed.Load(),
			}
		}

		if _, err := h.session.Send(t.Context(), "long task"); err != nil {
			t.Fatal(err)
		}
		h.settle(t)
		h.session.compactionAhead.Wait(t.Context())

		if got := h.provider.callCount(); got != 5 {
			t.Fatalf("model calls = %d, want 5", got)
		}
		if !h.session.thresholdCompactionFailed.Load() {
			t.Fatal("expected thresholdCompactionFailed to be latched true")
		}
		// Turn 1 prepareNextTurn starts ahead (1) + fallback default compaction (2) and latches;
		// turns 2, 3, and 4 prepareNextTurn must not start new background summaries or retry.
		wantHistory := []turnProbe{
			{calls: 0, pending: false, latched: false},
			{calls: 2, pending: false, latched: true},
			{calls: 2, pending: false, latched: true},
			{calls: 2, pending: false, latched: true},
		}
		probe.mu.Lock()
		gotHistory := slices.Clone(probe.history)
		probe.mu.Unlock()
		if !slices.Equal(gotHistory, wantHistory) {
			t.Fatalf("per-turn probes = %+v, want %+v", gotHistory, wantHistory)
		}
		if got := fc.calls.Load(); got != 2 {
			t.Fatalf("compaction attempts = %d, want 2 (1 ahead + 1 fallback, then latched)", got)
		}
		if h.session.compactionAhead.Pending() {
			t.Fatal("expected no pending background summary after thresholdCompactionFailed latched")
		}
	})
}

// µPi: guards prepareRequest checking thresholdCompactionFailed on virtual-model routed requests,
// and verifies ReloadSettings resets the latch.
func TestPrepareRequestDoesNotRetryFailedThresholdCompaction(t *testing.T) {
	withoutCompactionAhead(t)
	// small has a 1000-token context window; reserveTokens=900 puts threshold at 100 while keeping
	// history well below small's 1000-token overflow limit (and below large's 49,100 threshold).
	const thresholdSettings = `"compaction":{"keepRecentTokens":1,"reserveTokens":900}`
	s := newVirtualSuite(t, defaultVirtualRoute, thresholdSettings, nil)
	fc := &failingCompactionCompleter{}
	s.session.completer = fc

	s.faux.SetResponses([]ai.FauxResponseStep{
		fauxText(strings.Repeat("y", 800)),
		fauxEchoCall(),
		fauxEchoCall(),
		fauxText("done"),
		fauxText("done 2"),
		fauxText("done 3"),
	})

	// Seed history on large (50k window, threshold 49.1k) with ~200 tokens (> small's 100 threshold, < 1k overflow).
	s.prompt(t, "seed")
	if got := fc.calls.Load(); got != 0 {
		t.Fatalf("seed compaction attempts = %d, want 0", got)
	}

	// Switch to low thinking so defaultVirtualRoute routes to small (1k window, 100 threshold).
	if err := s.session.SetThinkingLevel(ai.ThinkingLow); err != nil {
		t.Fatal(err)
	}

	// Three routed requests in one run: request 1 attempts threshold compaction and fails once; requests 2 and 3 must not retry.
	s.prompt(t, "run on small")
	if got := fc.calls.Load(); got != 1 {
		t.Fatalf("compaction attempts after 3-request run = %d, want 1 (reasons=%v)", got, s.compactionStartReasons())
	}
	if !s.session.thresholdCompactionFailed.Load() {
		t.Fatal("expected thresholdCompactionFailed to be latched true")
	}
	assertEqual(t, "compaction reasons after run", s.compactionStartReasons(), []string{"threshold"})

	// A subsequent prompt remains latched until reset.
	s.prompt(t, "follow up")
	if got := fc.calls.Load(); got != 1 {
		t.Fatalf("compaction attempts after follow-up = %d, want 1 (reasons=%v)", got, s.compactionStartReasons())
	}

	// ReloadSettings clears the latch so prepareRequest attempts threshold compaction again.
	s.session.ReloadSettings()
	s.prompt(t, "after reload")
	if got := fc.calls.Load(); got != 2 {
		t.Fatalf("compaction attempts after ReloadSettings = %d, want 2 (reasons=%v)", got, s.compactionStartReasons())
	}
	assertEqual(t, "compaction reasons after reload", s.compactionStartReasons(), []string{"threshold", "threshold"})
}
