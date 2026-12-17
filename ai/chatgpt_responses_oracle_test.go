package ai

// pi: packages/ai/src/auth/oauth/openai-chatgpt.ts

import (
	"fmt"
	"net/http"
	"testing"
)

// openai-chatgpt.ts reads an error body with response.text().catch(() => ""), falling back to the status line's reason phrase (statusText), and a success body with response.json(), which rejects with undici's TypeError "terminated" when the connection ends early: a truncated body is never parsed, even when the bytes that arrived are complete JSON.
func TestChatGPTTruncatedBodyReadsAsNoBody(t *testing.T) {
	complete := `{"access_token":"a","refresh_token":"r","expires_in":3600,"id_token":"i","scope":"chatgpt.tokens.use.direct","error":"boom"}`
	for _, tc := range []struct {
		status int
		want   string
	}{{500, "OpenAI OAuth token request failed (500): x"}} {
		withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Status: fmt.Sprintf("%d x", tc.status), Body: &erroringBody{data: complete}, Header: http.Header{}}, nil
		})
		_, err := exchangeChatGPTAuthorizationCode(t.Context(), "code", "verifier", "cid")
		if got := errorText(err); got != tc.want {
			t.Errorf("status %d: %q, want %q", tc.status, got, tc.want)
		}
	}
	withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: &erroringBody{data: complete}, Header: http.Header{}}, nil
	})
	if _, err := exchangeChatGPTAuthorizationCode(t.Context(), "code", "verifier", "cid"); errorText(err) != "terminated" {
		t.Errorf("a truncated success body: %v, want terminated", err)
	}
}
