package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// piMessagesToolFixture is a pi-messages `done` stream with one tool call and usage {input: 10}: the stream the
// shallow-copy test below replays.
const piMessagesToolFixture = "data: {\"type\":\"start\"}\n\n" +
	"data: {\"type\":\"toolcall_start\",\"contentIndex\":0,\"id\":\"strictread1\",\"toolName\":\"read\"}\n\n" +
	"data: {\"type\":\"toolcall_delta\",\"contentIndex\":0,\"delta\":\"{\\\"path\\\":\\\"parity-read-target.txt\\\"}\"}\n\n" +
	"data: {\"type\":\"toolcall_end\",\"contentIndex\":0,\"toolCall\":{\"type\":\"toolCall\",\"id\":\"strictread1\",\"name\":\"read\",\"arguments\":{\"path\":\"parity-read-target.txt\"}}}\n\n" +
	"data: {\"type\":\"done\",\"reason\":\"toolUse\",\"usage\":{\"input\":10,\"output\":3,\"cacheRead\":0,\"cacheWrite\":0,\"totalTokens\":13,\"cost\":{\"input\":0,\"output\":0,\"cacheRead\":0,\"cacheWrite\":0,\"total\":0}},\"responseId\":\"msg-strict\"}\n\n"

// servePiMessagesFixture serves the fixture under the two deliveries the test replays: buffered writes the whole
// response in one write; pending flushes the headers and delivers the body after the first body read is pending.
func servePiMessagesFixture(t *testing.T, body, delivery string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if delivery == "buffered" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = io.WriteString(w, body)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-time.After(150 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// pi-messages.ts:195-205 (`done`): `Object.assign(partial, { stopReason, usage: event.usage, responseId })` assigns a new usage object to the
// partial. agent-loop.ts:408-416 emits `{ ...partialMessage }` at `start`, so that copy keeps the usage object the partial had then, while
// its content array stays shared with the partial. A consumer that reads the copy after `done` sees zero usage and the tool call.
func TestPiMessagesDoneReplacesUsageRetainedByEarlierShallowCopy(t *testing.T) {
	for _, delivery := range []string{"buffered", "pending"} {
		t.Run(delivery, func(t *testing.T) {
			baseURL := servePiMessagesFixture(t, piMessagesToolFixture, delivery)
			provider := NewPiMessagesProvider(PiMessagesConfig{BaseURL: baseURL, APIKey: "k", Model: "strict", ProviderID: "p"})
			defer func() { _ = provider.Close() }()
			ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
			defer stop()
			_, executor := withContinuationExecutor(ctx)
			ctx = context.WithValue(ctx, continuationExecutorKey{}, executor)
			var copied *AssistantMessage
			var final *AssistantMessage
			executor.run(func(turn *continuationTurn) {
				stream, err := provider.Stream(ctx, NormalizeContext(Context{Messages: []Message{UserMessage{Content: UserText("probe"), Timestamp: 1}}}), StreamOptions{})
				if err != nil {
					t.Error(err)
					return
				}
				for event := range stream.Events(context.WithValue(ctx, continuationTurnKey{}, turn)) {
					if start, ok := event.(StartEvent); ok {
						copied = start.Partial.ShallowCopy()
					}
				}
				final = stream.Result()
			})
			if copied == nil || final == nil || final.Usage.Input != 10 {
				t.Fatalf("copied=%v final=%+v", copied, final)
			}
			if got := copied.ObserveUsage(); got != (Usage{}) {
				t.Fatalf("shallow copy taken at start observes usage %+v after done; the copy keeps the usage object the partial had at the copy", got)
			}
			if got := copied.Observe().Usage; got != (Usage{}) {
				t.Fatalf("Observe of the start copy reports usage %+v after done, want zero", got)
			}
			if got := copied.Observe().StopReason; got != StopReasonPending {
				t.Fatalf("start copy stopReason = %q, want pending", got)
			}
		})
	}
}
