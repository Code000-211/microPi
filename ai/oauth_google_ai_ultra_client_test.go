package ai

import (
	"strings"
	"testing"
)

// µPi: the plan's sign-in works without configuration, so the resolved client must be pi's own
// Desktop app client when no environment variable and no -ldflags default is set.
func TestDefaultGoogleAIUltraClientFallsBackToTheBuiltInClient(t *testing.T) {
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID", "")
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET", "")
	t.Setenv("GOOGLE_AI_ULTRA_CLIENT_ID", "")
	t.Setenv("GOOGLE_AI_ULTRA_CLIENT_SECRET", "")

	client := DefaultGoogleAIUltraClient()
	if client.ClientID != googleAIPiClientID || client.ClientSecret != googleAIPiClientSecret {
		t.Fatalf("client = %q/%q, want the built-in client", client.ClientID, client.ClientSecret)
	}
	if !strings.HasSuffix(client.ClientID, ".apps.googleusercontent.com") {
		t.Fatalf("client ID %q is not a Google OAuth client ID", client.ClientID)
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		t.Fatal("the built-in client is incomplete")
	}
}

// An app that registers its own client keeps it: the environment wins over the built-in pair.
func TestDefaultGoogleAIUltraClientPrefersTheEnvironment(t *testing.T) {
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID", "own-client")
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET", "own-secret")

	client := DefaultGoogleAIUltraClient()
	if client.ClientID != "own-client" || client.ClientSecret != "own-secret" {
		t.Fatalf("client = %q/%q, want the environment's client", client.ClientID, client.ClientSecret)
	}
}

// The registry entry carries the plan's identity, and its credential survives the conversion into
// the registry's OAuth credential shape.
func TestGoogleAIUltraOAuthProviderDescribesThePlan(t *testing.T) {
	provider := GoogleAIUltraOAuthProvider{Client: DefaultGoogleAIUltraClient()}
	if provider.ID() != string(KnownProviderGoogleAIUltra) {
		t.Fatalf("id = %q", provider.ID())
	}
	if provider.Name() != "Google AI Ultra plan" {
		t.Fatalf("name = %q", provider.Name())
	}
	if !provider.IsSubscription() || !provider.UsesCallbackServer() {
		t.Fatal("the plan signs in as a subscription over a loopback callback server")
	}
	// The registry stores OAuthProviderInterface values, so the adapter must satisfy it.
	var registered OAuthProviderInterface = provider
	if key := registered.GetAPIKey(OAuthCredentials{Access: "token"}); key != "token" {
		t.Fatalf("api key = %q", key)
	}
}
