package coding

import (
	"context"
	"testing"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: empirical faux-provider replay tests for EMPTY_RESPONSE retry (Item 5b):
// verifies recovery after 1-2 empty StopReasonStop responses, retry exhaustion
// with AutoRetryEndEvent{Success: false} and no infinite loop, kill-switch
// MICROPI_RETRY_EMPTY_RESPONSE=0, and 0-retry behavior on normal responses.

func collectRetryEvents(events []agent.AgentEvent) (starts []agent.AutoRetryStartEvent, ends []agent.AutoRetryEndEvent) {
	for _, ev := range events {
		switch e := ev.(type) {
		case agent.AutoRetryStartEvent:
			starts = append(starts, e)
		case agent.AutoRetryEndEvent:
			ends = append(ends, e)
		}
	}
	return starts, ends
}

func TestSessionRetryEmptyResponse_RecoveryAfter1And2EmptyResponses(t *testing.T) {
	cases := []struct {
		name       string
		emptyCount int
		responses  []scriptedResponse
	}{
		{
			name:       "1_empty_then_valid",
			emptyCount: 1,
			responses: []scriptedResponse{
				fauxReply("", ai.StopReasonStop, 0),
				fauxReply("recovered after 1 empty", ai.StopReasonStop, 0),
			},
		},
		{
			name:       "2_empty_then_valid",
			emptyCount: 2,
			responses: []scriptedResponse{
				fauxReply("", ai.StopReasonStop, 0),
				fauxReply("   \n\t  ", ai.StopReasonStop, 0),
				fauxReply("recovered after 2 empty", ai.StopReasonStop, 0),
			},
		},
	}

	recovered := 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newRecoveryHarness(t, harnessOptions{
				settings: `{"retry":{"enabled":true,"maxRetries":3,"baseDelayMs":1}}`,
			}, tc.responses...)

			msgs, err := harness.session.Send(context.Background(), "hello")
			if err != nil {
				t.Fatalf("Send failed: %v", err)
			}
			wantCalls := tc.emptyCount + 1
			if calls := harness.provider.callCount(); calls != wantCalls {
				t.Fatalf("provider calls = %d, want %d", calls, wantCalls)
			}

			starts, ends := collectRetryEvents(harness.settle(t))
			if len(starts) != tc.emptyCount {
				t.Fatalf("auto_retry_start count = %d, want %d (%#v)", len(starts), tc.emptyCount, starts)
			}
			for i, st := range starts {
				if st.Attempt != i+1 || st.ErrorMessage != emptyResponseRetryError {
					t.Fatalf("starts[%d] = %#v, want Attempt=%d ErrorMessage=%q", i, st, i+1, emptyResponseRetryError)
				}
			}
			if len(ends) != 1 || !ends[0].Success || ends[0].Attempt != tc.emptyCount {
				t.Fatalf("auto_retry_end = %#v, want 1 success at Attempt=%d", ends, tc.emptyCount)
			}
			last := lastAssistantMessage(msgs)
			var replyText string
			if last != nil {
				for _, block := range last.Content {
					if tc, ok := block.(ai.TextContent); ok {
						replyText += tc.Text
					}
				}
			}
			if replyText == "" {
				t.Fatalf("expected non-empty final assistant reply, got %#v", last)
			}
			recovered++
		})
	}
	t.Logf("EMPTY_RESPONSE recovery replay: %d/%d (100.0%%) recovered within retry budget", recovered, len(cases))
}

func TestSessionRetryEmptyResponse_ExhaustionEmitsEndAndStops(t *testing.T) {
	// 1 initial + 3 retries = 4 consecutive empty responses; must stop cleanly without infinite loop.
	harness := newRecoveryHarness(t, harnessOptions{
		settings: `{"retry":{"enabled":true,"maxRetries":3,"baseDelayMs":1}}`,
	},
		fauxReply("", ai.StopReasonStop, 0),
		fauxReply("", ai.StopReasonStop, 0),
		fauxReply("", ai.StopReasonStop, 0),
		fauxReply("", ai.StopReasonStop, 0),
		fauxReply("should never be called", ai.StopReasonStop, 0),
	)

	if _, err := harness.session.Send(context.Background(), "hello"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if calls := harness.provider.callCount(); calls != 4 {
		t.Fatalf("provider calls = %d, want 4 (1 initial + 3 retries, no infinite loop)", calls)
	}

	starts, ends := collectRetryEvents(harness.settle(t))
	if len(starts) != 3 {
		t.Fatalf("auto_retry_start count = %d, want 3 (%#v)", len(starts), starts)
	}
	if len(ends) != 1 || ends[0].Success || ends[0].Attempt != 3 || ends[0].FinalError != emptyResponseRetryError {
		t.Fatalf("auto_retry_end = %#v, want 1 failure at Attempt=3 FinalError=%q", ends, emptyResponseRetryError)
	}
	t.Logf("EMPTY_RESPONSE exhaustion replay: stopped at %d calls (3 retries), AutoRetryEndEvent={Success:%v Attempt:%d FinalError:%q}",
		harness.provider.callCount(), ends[0].Success, ends[0].Attempt, ends[0].FinalError)
}

func TestSessionRetryEmptyResponse_KillSwitchDisablesRetry(t *testing.T) {
	t.Setenv("MICROPI_RETRY_EMPTY_RESPONSE", "0")
	harness := newRecoveryHarness(t, harnessOptions{
		settings: `{"retry":{"enabled":true,"maxRetries":3,"baseDelayMs":1}}`,
	},
		fauxReply("", ai.StopReasonStop, 0),
		fauxReply("should not be reached", ai.StopReasonStop, 0),
	)

	if _, err := harness.session.Send(context.Background(), "hello"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if calls := harness.provider.callCount(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1 when MICROPI_RETRY_EMPTY_RESPONSE=0", calls)
	}
	starts, ends := collectRetryEvents(harness.settle(t))
	if len(starts) != 0 || len(ends) != 0 {
		t.Fatalf("expected 0 retry events with kill-switch off, got starts=%#v ends=%#v", starts, ends)
	}
}

func TestSessionRetryEmptyResponse_NormalResponseZeroRetries(t *testing.T) {
	harness := newRecoveryHarness(t, harnessOptions{
		settings: `{"retry":{"enabled":true,"maxRetries":3,"baseDelayMs":1}}`,
	}, fauxReply("normal answer", ai.StopReasonStop, 0))

	if _, err := harness.session.Send(context.Background(), "hello"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if calls := harness.provider.callCount(); calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
	starts, ends := collectRetryEvents(harness.settle(t))
	if len(starts) != 0 || len(ends) != 0 {
		t.Fatalf("expected 0 retry events on normal response, got starts=%#v ends=%#v", starts, ends)
	}
}
