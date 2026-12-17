package ai

// pi: packages/ai/src/auth/oauth/openai-codex.ts

import (
	"fmt"
	"io"
	"net/http"
	"testing"
)

type erroringBody struct{ data string }

func (b *erroringBody) Read(p []byte) (int, error) {
	if b.data == "" {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

func (*erroringBody) Close() error { return nil }

// openai-codex.ts reads an error body with response.text().catch(() => "") and a success body with response.json(), which rejects with undici's TypeError "terminated" when the connection ends early (probed on Node 24): a truncated body is never parsed, even when the bytes that arrived are complete JSON.
func TestCodexTruncatedBodyReadsAsNoBody(t *testing.T) {
	complete := `{"access_token":"a","refresh_token":"r","expires_in":60,"device_auth_id":"i","user_code":"u","interval":5,"authorization_code":"c","code_verifier":"v"}`
	for _, tc := range []struct {
		name   string
		status int
		run    func() string
		want   string
	}{
		{"exchange ok", 200, func() string {
			_, err := postCodexTokenForm(t.Context(), formFields{{"a", "b"}}, "exchange")
			return errorText(err)
		}, "terminated"},
		{"exchange failed", 500, func() string {
			_, err := postCodexTokenForm(t.Context(), formFields{{"a", "b"}}, "exchange")
			return errorText(err)
		}, "OpenAI Codex token exchange failed (500): x"},
		{"device ok", 200, func() string {
			_, err := startCodexDeviceAuth(t.Context())
			return errorText(err)
		}, "terminated"},
		{"device failed", 500, func() string {
			_, err := startCodexDeviceAuth(t.Context())
			return errorText(err)
		}, "OpenAI Codex device code request failed with status 500"},
		{"poll ok", 200, func() string {
			_, err := codexPollStep(t.Context(), codexDeviceAuthInfo{deviceAuthID: "id", userCode: "uc"})
			return errorText(err)
		}, "terminated"},
		{"poll failed", 500, func() string {
			result, err := codexPollStep(t.Context(), codexDeviceAuthInfo{deviceAuthID: "id", userCode: "uc"})
			if err != nil {
				return errorText(err)
			}
			return result.Message
		}, "OpenAI Codex device auth failed with status 500"},
	} {
		withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Status: fmt.Sprintf("%d x", tc.status), Body: &erroringBody{data: complete}, Header: http.Header{}}, nil
		})
		if got := tc.run(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
