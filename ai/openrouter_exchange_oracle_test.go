package ai

// pi: packages/ai/src/auth/oauth/openrouter.ts

import (
	"net/http"
	"testing"
)

// openrouter.ts reads the body with response.json(), which rejects when the connection ends early: a truncated body is never parsed, even when the bytes that arrived are complete JSON. It is fatal only for a successful status.
func TestOpenRouterTruncatedBodyIsInvalidJSON(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{200, "OpenRouter OAuth returned invalid JSON"},
		{500, "OpenRouter OAuth key exchange failed (HTTP 500)"},
	} {
		withOpenRouterToken(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Body: &erroringBody{data: `{"key":"k","error":"boom"}`}, Header: http.Header{}}, nil
		})
		_, err := exchangeOpenRouterCode(t.Context(), "code", "verifier")
		if got := errorText(err); got != tc.want {
			t.Errorf("status %d: %q, want %q", tc.status, got, tc.want)
		}
	}
}
