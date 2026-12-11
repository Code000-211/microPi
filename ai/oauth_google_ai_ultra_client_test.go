package ai

import (
	"context"
	"encoding/json"
	"errors"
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

// µPi: guards that Google AI Ultra's DPoP key, nonce, and email extra fields survive the
// Credential -> OAuthCredentials -> Credential roundtrip used by Login and RefreshToken.
func TestGoogleAIUltraOAuthCredentialsPreserveDPoPFields(t *testing.T) {
	jwk, err := createGoogleAIUltraDPoPKey()
	if err != nil {
		t.Fatalf("createGoogleAIUltraDPoPKey: %v", err)
	}
	jwkRaw, err := json.Marshal(jwk)
	if err != nil {
		t.Fatalf("marshal jwk: %v", err)
	}
	orig := Credential{
		Type:    CredentialOAuth,
		Access:  "access-1",
		Refresh: "refresh-1",
		Expires: 4102444800000,
		Extra: map[string]json.RawMessage{
			"dpopKey":   jwkRaw,
			"dpopNonce": json.RawMessage(`"nonce-abc"`),
			"email":     json.RawMessage(`"user@example.com"`),
		},
	}

	oauthCreds, err := googleAIUltraOAuthCredentials(orig)
	if err != nil {
		t.Fatalf("googleAIUltraOAuthCredentials: %v", err)
	}
	roundtripped, err := credentialFromOAuth(oauthCreds)
	if err != nil {
		t.Fatalf("credentialFromOAuth: %v", err)
	}
	if roundtripped.Access != orig.Access || roundtripped.Refresh != orig.Refresh || roundtripped.Expires != orig.Expires {
		t.Fatalf("core fields changed: got %+v, want %+v", roundtripped, orig)
	}
	var gotJWK googleAIUltraECPrivateJWK
	if err := json.Unmarshal(roundtripped.Extra["dpopKey"], &gotJWK); err != nil {
		t.Fatalf("unmarshal dpopKey: %v", err)
	}
	if gotJWK != jwk {
		t.Fatalf("dpopKey = %+v, want %+v", gotJWK, jwk)
	}
	if got := string(roundtripped.Extra["dpopNonce"]); got != `"nonce-abc"` {
		t.Fatalf("dpopNonce = %s, want %q", got, "nonce-abc")
	}
	if got := string(roundtripped.Extra["email"]); got != `"user@example.com"` {
		t.Fatalf("email = %s, want %q", got, "user@example.com")
	}
}

// µPi: guards that LoginContext and RefreshTokenContext respect context cancellation.
func TestGoogleAIUltraOAuthProviderRespectsContextCancellation(t *testing.T) {
	provider := GoogleAIUltraOAuthProvider{Client: DefaultGoogleAIUltraClient()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := provider.LoginContext(ctx, OAuthLoginCallbacks{}); err == nil || (!errors.Is(err, context.Canceled) && err.Error() != "Login cancelled") {
		t.Fatalf("LoginContext with canceled ctx = %v, want cancellation error", err)
	}

	jwk, err := createGoogleAIUltraDPoPKey()
	if err != nil {
		t.Fatalf("createGoogleAIUltraDPoPKey: %v", err)
	}
	jwkRaw, _ := json.Marshal(jwk)
	creds, err := googleAIUltraOAuthCredentials(Credential{
		Type:    CredentialOAuth,
		Access:  "old-access",
		Refresh: "old-refresh",
		Expires: 1,
		Extra:   map[string]json.RawMessage{"dpopKey": jwkRaw},
	})
	if err != nil {
		t.Fatalf("googleAIUltraOAuthCredentials: %v", err)
	}
	if _, err := provider.RefreshTokenContext(ctx, creds); !errors.Is(err, context.Canceled) {
		t.Fatalf("RefreshTokenContext with canceled ctx = %v, want context.Canceled", err)
	}
}
