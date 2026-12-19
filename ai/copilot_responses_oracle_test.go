package ai

// pi: packages/ai/src/auth/oauth/github-copilot.ts

import (
	"fmt"
	"net/http"
	"testing"
)

// github-copilot.ts fetchJson reads an error body with response.text() (uncaught) and a success body with response.json(): neither survives a connection that ends early, even when the bytes that arrived are complete JSON.
func TestCopilotTruncatedBodyIsAnError(t *testing.T) {
	complete := `{"access_token":"t","token":"k","expires_at":1,"device_code":"d","user_code":"u","verification_uri":"https://g.example","expires_in":9}`
	for _, status := range []int{200, 500} {
		withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d x", status), Body: &erroringBody{data: complete}, Header: http.Header{}}, nil
		})
		// Both reads reject with undici's TypeError "terminated" (probed on Node 24).
		if _, err := startDeviceFlow(t.Context(), "github.com"); errorText(err) != "terminated" {
			t.Errorf("status %d device: %v, want terminated", status, err)
		}
		if _, err := copilotPollStep(t.Context(), "github.com", &deviceCodeResponse{}); errorText(err) != "terminated" {
			t.Errorf("status %d poll: %v, want terminated", status, err)
		}
		if _, err := refreshCopilotAccessToken(t.Context(), "gh", ""); errorText(err) != "terminated" {
			t.Errorf("status %d token: %v, want terminated", status, err)
		}
	}
}

// github-copilot.ts returns a response from fetchWithRateLimitRetry before its body is read: fetchGitHubCopilotModels fails when reading it does, and a policy POST that is neither rate limited nor read still succeeds.
func TestCopilotTruncatedCatalogAndPolicyBodies(t *testing.T) {
	for _, status := range []int{200, 500} {
		withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d x", status), Body: &erroringBody{data: `{"data":[]}`}, Header: http.Header{}}, nil
		})
		if _, err := fetchGitHubCopilotModels(t.Context(), "", "", copilotRetryPolicy{}); errorText(err) != "terminated" {
			t.Errorf("status %d catalog: %v, want terminated", status, err)
		}
	}
	for _, tc := range []struct {
		status      int
		enabled     bool
		stopBatch   bool
		description string
	}{{200, true, false, "a successful policy POST is never read"}, {500, false, false, "a failed policy POST is never read"}} {
		withMockCodexClient(t, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Status: fmt.Sprintf("%d x", tc.status), Body: &erroringBody{data: `{}`}, Header: http.Header{}}, nil
		})
		enabled, stop, err := enableGitHubCopilotModel(t.Context(), "", "claude-sonnet-4.6", "")
		if err != nil || enabled != tc.enabled || stop != tc.stopBatch {
			t.Errorf("%s: enabled %v stop %v err %v", tc.description, enabled, stop, err)
		}
	}
}
