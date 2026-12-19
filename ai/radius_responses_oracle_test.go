package ai

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// radius.ts reads an error body with response.text().catch(() => "") and a success body with response.json(), which rejects when the connection ends early: a truncated body is never parsed, even when the bytes that arrived are complete JSON. Discovery's error text() is not caught, so its failure propagates.
func TestRadiusTruncatedBodyReadsAsNoBody(t *testing.T) {
	status := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := `{"authorizationEndpoint":"https://a","access_token":"a","refresh_token":"r","expires_in":60,"error":"boom","error_description":"why"}`
		w.Header().Set("Content-Length", strconv.Itoa(len(body)+100))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	oauth := CreateRadiusOAuth(RadiusOAuthOptions{ID: "radius", Name: "Radius", Gateway: server.URL})
	for _, tc := range []struct {
		name   string
		status int
		run    func() (string, error)
		want   string
	}{
		{"token failed", 500, func() (string, error) {
			_, err := oauth.requestOAuthToken(t.Context(), formFields{{"a", "b"}})
			return errorText(err), err
		}, "Radius OAuth token request failed: 500"},
		{"device failed", 500, func() (string, error) {
			_, err := oauth.requestDeviceAuthorization(t.Context())
			return errorText(err), err
		}, "Radius OAuth device authorization failed: 500"},
	} {
		status = tc.status
		if got, _ := tc.run(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	// response.json() of a success and the discovery error's response.text() are not caught: they reject with undici's TypeError "terminated" (probed on Node 24).
	status = 200
	if _, err := oauth.requestOAuthToken(t.Context(), formFields{{"a", "b"}}); errorText(err) != "terminated" {
		t.Errorf("token response cut off: %v, want terminated", err)
	}
	if _, err := oauth.requestDeviceAuthorization(t.Context()); errorText(err) != "terminated" {
		t.Errorf("device response cut off: %v, want terminated", err)
	}
	if endpoint, err := oauth.loadOAuthDiscovery(t.Context()); errorText(err) != "terminated" {
		t.Errorf("discovery response cut off: %q %v, want terminated", endpoint, err)
	}
	status = 500
	if _, err := oauth.loadOAuthDiscovery(t.Context()); errorText(err) != "terminated" {
		t.Errorf("discovery error body cut off: %v, want terminated", err)
	}
}
