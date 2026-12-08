package ai

import "testing"

// TestMicroPiRetryAndOverflowRules guards the targeted upstream retry and
// context-overflow fixes (Pi 1.6.1 #12227/#12240/#12343, Pi main #12574/#12700).
func TestMicroPiRetryAndOverflowRules(t *testing.T) {
	retryCases := []struct {
		msg  string
		want bool
	}{
		{"HTTP 525 origin TLS handshake failed", true},
		{"The provider is temporarily unavailable. Retry shortly.", true},
		{"Throttling error: Too many tokens, please wait before trying again.", true},
		{"request rate increased too quickly", true},
		{`{"type":"error","error":{"type":"api_error","message":"Unable to complete this request right now."}}`, true},
		{"provider finish_reason: error", true},
		{"Provider returned an empty response", true},
		{"The model stopped before completing the response.", true},
		{"The provider ended the response before it was complete.", true},
		{"connection to the provider was reset", true},
		{"Provider reported a failure while generating the response", true},
		{"waited 73.4s in queue, reaching this model's admission ceiling of 60s", true},
		{"Unable to process request. Repeat the request later.", true},
		{"this model is stopping or leaving its cards; send the request again", true},
		// Plain permanent routing error without "temporarily" stays non-retryable.
		{"provider unavailable", false},
		// Subscription billing error still wins over retryable keywords.
		{"Throttling error: billing quota exceeded", false},
	}
	for _, tc := range retryCases {
		got := IsRetryableAssistantError(AssistantMessage{
			StopReason:   StopReasonError,
			ErrorMessage: tc.msg,
		})
		if got != tc.want {
			t.Errorf("IsRetryableAssistantError(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}

	overflowCases := []struct {
		msg  string
		want bool
	}{
		// #12343: request_too_large inside a longer identifier must not trigger overflow compaction.
		{`{"error":{"code":"plugin_request_too_large"}}`, false},
		{`{"error":{"code":"request_too_large_custom"}}`, false},
		{`{"error":{"type":"request_too_large"}}`, true},
		// #12700: OpenCode Go HTTP 400 body size overflow.
		{`400: {"message":"Upstream request failed: [invalid_request_error] decoded body exceeds 50331648 bytes"}`, true},
		// Bedrock throttling "Too many tokens" must remain non-overflow (handled by retry instead).
		{`Throttling error: Too many tokens, please wait before trying again.`, false},
	}
	for _, tc := range overflowCases {
		got := IsContextOverflow(AssistantMessage{
			Provider:     "opencode-go",
			StopReason:   StopReasonError,
			ErrorMessage: tc.msg,
		}, 0)
		if got != tc.want {
			t.Errorf("IsContextOverflow(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}
