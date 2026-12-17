package ai

// pi: packages/ai/src/auth/oauth/meta.ts

import (
	"net/http"
	"testing"
)

// meta.ts readJson is `try { await response.json() } catch { null }`: a body that fails to read is null, even when the bytes that arrived are complete JSON.
func TestMetaTruncatedBodyReadsAsNull(t *testing.T) {
	complete := `{"api_key":"k","device_code":"d","user_code":"u","verification_uri":"https://v","access_token":"t","error":"slow_down","message":"boom"}`
	provider := testMetaProvider(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: &erroringBody{data: complete}, Header: http.Header{}}, nil
	})
	if _, err := provider.mintAPIKey(t.Context(), "tok"); err == nil || err.Error() != "Meta did not issue an API key." {
		t.Errorf("mint of a truncated body: %v", err)
	}
	if _, err := provider.startDeviceAuthorization(t.Context()); err == nil || err.Error() != "Invalid Meta device authorization response: null" {
		t.Errorf("device authorization of a truncated body: %v", err)
	}
	result, err := provider.pollIdentityToken(t.Context(), "dc")
	if err != nil || result.Status != DevicePollFailed || result.Message != "Meta device token request failed with status 200" {
		t.Errorf("poll of a truncated body: %+v %v", result, err)
	}
}
