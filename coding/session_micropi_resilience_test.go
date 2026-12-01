package coding

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

type failingCompactionCompleter struct {
	calls atomic.Int32
}

func (f *failingCompactionCompleter) CompleteSimple(context.Context, *ai.Model, string, []agent.AgentMessage, ai.StreamOptions) (string, *ai.Usage, error) {
	f.calls.Add(1)
	return "", nil, errors.New("summarizer down")
}

// TestThresholdCompactionDoesNotLoopAfterFailure guards Pi-Bolt 1.4.0:
// after a non-aborted automatic threshold compaction fails, subsequent
// checkCompaction calls must not blindly retry the failing summarizer before
// every turn until reset (e.g. manual /compact or model switch).
func TestThresholdCompactionDoesNotLoopAfterFailure(t *testing.T) {
	sess := buildSessionWithMessages(t, newTestServicesSmallKeep(t), 6)
	t.Cleanup(func() { _ = sess.Close() })

	fc := &failingCompactionCompleter{}
	sess.completer = fc

	overThreshold := &agent.AssistantMessage{
		Role:       agent.RoleAssistant,
		StopReason: ai.StopReasonStop,
		Provider:   sess.Model().ProviderMeta.ProviderID,
		ModelID:    sess.Model().ID,
		Usage:      &ai.Usage{Input: sess.Model().Capabilities.ContextWindow - 100, Output: 50, TotalTokens: sess.Model().Capabilities.ContextWindow - 50},
		Timestamp:  9999999999999,
	}

	if _, err := sess.checkCompaction(context.Background(), overThreshold, false); err != nil {
		t.Fatalf("first checkCompaction err = %v", err)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected 1 compaction attempt after first check, got %d", fc.calls.Load())
	}

	// Second check must be suppressed by thresholdCompactionFailed.
	if _, err := sess.checkCompaction(context.Background(), overThreshold, false); err != nil {
		t.Fatalf("second checkCompaction err = %v", err)
	}
	if fc.calls.Load() != 1 {
		t.Fatalf("expected failed threshold compaction not to retry automatically, got %d attempts", fc.calls.Load())
	}

	// Resetting via SetModel re-arms automatic threshold compaction.
	if err := sess.SetModel(sess.Model()); err != nil {
		t.Fatalf("SetModel: %v", err)
	}
	if _, err := sess.checkCompaction(context.Background(), overThreshold, false); err != nil {
		t.Fatalf("post-reset checkCompaction err = %v", err)
	}
	if fc.calls.Load() != 2 {
		t.Fatalf("expected re-armed threshold compaction after SetModel, got %d attempts", fc.calls.Load())
	}
}

// TestPromptQueuesWhenStreamingBeginsDuringPreflight guards Pi main c0b022eb (#12708):
// if another prompt starts a run while this prompt is inside ValidatePromptModelAuth
// (so IsStreaming was false before auth check, then prepareContentRun hits
// errAgentAlreadyProcessing), the prompt is queued according to StreamingBehavior
// instead of failing.
func TestPromptQueuesWhenStreamingBeginsDuringPreflight(t *testing.T) {
	services := newTestServicesSmallKeep(t)

	var (
		sess            *Session
		racedStart      *RunStart
		armRace         atomic.Bool
		checkAuthCalled atomic.Bool
	)
	model := nativeCompatModel("race-model", "race-provider", "https://example.test/v1")
	stream := func(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		return nil, errors.New("unused")
	}
	if err := services.ModelRuntime().RegisterNativeProvider(&ai.ModelsProvider{
		ID:           "race-provider",
		Name:         "race-provider",
		GetModels:    func() ([]*ai.Model, error) { return []*ai.Model{model}, nil },
		Stream:       stream,
		StreamSimple: stream,
		Auth: ai.ProviderAuth{
			APIKey: &ai.APIKeyAuth{
				Name: "Race auth",
				Resolve: func(context.Context, ai.APIKeyAuthInput) (*ai.AuthResult, error) {
					if !armRace.Load() {
						return nil, nil
					}
					checkAuthCalled.Store(true)
					var err error
					racedStart, err = sess.BeginRunStart()
					if err != nil {
						return nil, err
					}
					return &ai.AuthResult{Source: "test"}, nil
				},
			},
		},
	}); err != nil {
		t.Fatalf("RegisterNativeProvider: %v", err)
	}
	if res := services.ModelRuntime().Refresh(t.Context(), ai.ModelsRefreshOptions{AllowNetwork: new(false)}); res.Aborted || len(res.Errors) > 0 {
		t.Fatalf("Refresh: %+v", res)
	}

	resolvedModel := services.ModelRuntime().GetModel("race-provider", model.ID)
	if resolvedModel == nil {
		t.Fatal("missing registered race-provider/race-model")
	}
	var err error
	sess, err = NewSession(services, SessionOptions{Model: resolvedModel, NoSession: true, SkipBuiltinTools: true})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() {
		if racedStart != nil {
			racedStart.Abandon()
		}
		_ = sess.Close()
	})
	armRace.Store(true)

	if sess.IsStreaming() {
		t.Fatal("expected idle session before Prompt")
	}

	var disp PromptDisposition
	if err := sess.Prompt(context.Background(), "follow up text", &PromptOptions{
		StreamingBehavior: extension.DeliverAsFollowUp,
		PreflightResult:   func(d PromptDisposition) { disp = d },
	}); err != nil {
		t.Fatalf("Prompt while run began during auth preflight failed: %v", err)
	}
	if !checkAuthCalled.Load() {
		t.Fatal("expected ValidatePromptModelAuth/CheckAuth to run before queueing")
	}
	if disp != DispositionQueued {
		t.Fatalf("disposition = %q, want %q", disp, DispositionQueued)
	}
	if got := sess.GetFollowUpMessages(); len(got) != 1 || got[0] != "follow up text" {
		t.Fatalf("GetFollowUpMessages = %v, want [follow up text]", got)
	}
}
