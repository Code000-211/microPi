package ai

import (
	"context"
	"io"
	"testing"
)

// abortFirstRecord is the first SSE record abort-probe.mjs sends in its mid-body phase.
func abortFirstRecord(api API) string {
	switch api {
	case APIAnthropicMessages:
		return "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"strict\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\n"
	case APIOpenAIResponses:
		return "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n" +
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"message\",\"id\":\"m1\",\"role\":\"assistant\",\"status\":\"in_progress\",\"content\":[]}}\n\n" +
			"event: response.content_part.added\ndata: {\"type\":\"response.content_part.added\",\"output_index\":0,\"content_index\":0,\"part\":{\"type\":\"output_text\",\"text\":\"\",\"annotations\":[]}}\n\n" +
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"delta\":\"a\"}\n\n"
	default:
		return "data: {\"id\":\"c\",\"model\":\"strict\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"a\"},\"finish_reason\":null}]}\n\n"
	}
}

type abortAfterReader struct {
	frames []string
	index  int
	// atRead runs before read i; it returns a non-nil error to fail that read.
	atRead func(int) error
}

func (r *abortAfterReader) Read(p []byte) (int, error) {
	if r.atRead != nil {
		if err := r.atRead(r.index); err != nil {
			return 0, err
		}
	}
	if r.index == len(r.frames) {
		return 0, io.EOF
	}
	n := copy(p, r.frames[r.index])
	r.index++
	return n, nil
}

// anthropic-messages.ts:iterateSseMessages checks the signal before every read (:422-424) and again after the loop (:791-793). A read the abort interrupts rejects with the signal's reason, which the SDK's fetch body reports as "This operation was aborted".
func TestAnthropicAbortAtParserReadBoundaries(t *testing.T) {
	prefix := abortFirstRecord(APIAnthropicMessages)
	done := "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	for _, boundary := range []struct{ name, want string }{
		{"next-event", "Request was aborted"},
		{"interrupted-read", "This operation was aborted"},
		{"after-last-read", "Request was aborted"},
	} {
		t.Run(boundary.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reader := &abortAfterReader{}
			switch boundary.name {
			case "next-event":
				// The abort lands while buffered records are still being handled.
				reader.frames = []string{prefix, done}
				reader.atRead = func(i int) error {
					if i == 1 {
						cancel()
					}
					return nil
				}
			case "interrupted-read":
				reader.frames = []string{prefix}
				reader.atRead = func(i int) error {
					if i == 1 {
						cancel()
						return fetchAbortError(ctx)
					}
					return nil
				}
			default:
				// The stream ends normally, then the signal is found aborted.
				reader.frames = []string{prefix, done}
				reader.atRead = func(i int) error {
					if i == 2 {
						cancel()
					}
					return nil
				}
			}
			builder := newAssistantStreamBuilder(ctx, APIAnthropicMessages, "p", "strict")
			(&anthropicProvider{cfg: AnthropicConfig{ProviderID: "p", Model: "strict"}}).parseAnthropicSSE(ctx, reader, builder, anthropicStreamNames{})
			result := builder.stream.Result()
			if result.StopReason != StopReasonAborted || result.ErrorMessage != boundary.want {
				t.Errorf("stop = %q, error = %q; want aborted / %q", result.StopReason, result.ErrorMessage, boundary.want)
			}
		})
	}
}
