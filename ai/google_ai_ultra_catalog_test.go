package ai

import "testing"

// µPi: the plan is part of the catalog, so every surface that lists or resolves models sees it
// without an extension or an enable call.
func TestGoogleAIUltraIsInTheCatalog(t *testing.T) {
	var listed bool
	for _, providerID := range ListProviders() {
		if providerID == string(KnownProviderGoogleAIUltra) {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("ListProviders() = %v, want %q", ListProviders(), KnownProviderGoogleAIUltra)
	}

	models := ListModels(string(KnownProviderGoogleAIUltra))
	want := []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon", "gemini-3.5-flash-lite"}
	if len(models) != len(want) {
		t.Fatalf("models = %d (%v), want %d", len(models), models, len(want))
	}
	for index, model := range models {
		if model.ID != want[index] {
			t.Fatalf("models[%d] = %q, want %q", index, model.ID, want[index])
		}
		if model.API != APIGoogleInteractions {
			t.Fatalf("%s uses API %q, want %q", model.ID, model.API, APIGoogleInteractions)
		}
		if model.ContextWindow == 0 || model.MaxOutputTokens == 0 {
			t.Fatalf("%s has no context window or output limit: %+v", model.ID, model)
		}
		if model.Provider != string(KnownProviderGoogleAIUltra) {
			t.Fatalf("%s belongs to %q", model.ID, model.Provider)
		}
	}
}

// The plan signs in with an account: the catalog carries an OAuth entry and no API-key method, so
// `/login` and `upi login` offer it and `upi auth check` does not ask for a key.
func TestGoogleAIUltraAuthIsOAuthOnly(t *testing.T) {
	auth, err := BuiltinProviderAuth(string(KnownProviderGoogleAIUltra))
	if err != nil {
		t.Fatal(err)
	}
	if auth.APIKey != nil {
		t.Fatal("the plan gained an API-key method")
	}
	if auth.OAuth == nil || !auth.OAuth.IsSubscription {
		t.Fatalf("OAuth = %+v, want the plan's subscription sign-in", auth.OAuth)
	}
	if auth.OAuth.SignedInLabel != "Google AI Ultra plan connected" {
		t.Fatalf("SignedInLabel = %q, want %q", auth.OAuth.SignedInLabel, "Google AI Ultra plan connected")
	}
	provider, ok := GetOAuthProvider(string(KnownProviderGoogleAIUltra))
	if !ok {
		t.Fatal("the plan has no auth provider in the registry")
	}
	if provider.ID() != string(KnownProviderGoogleAIUltra) {
		t.Fatalf("auth provider = %s", provider.ID())
	}
	if adapter, isPlan := provider.(GoogleAIUltraOAuthProvider); !isPlan || !adapter.IsSubscription() {
		t.Fatalf("auth provider = %T, want the plan's subscription adapter", provider)
	}
}

// The registry entry is a zero-value adapter, so it resolves the built-in client when a flow starts
// rather than when the package loads.
func TestGoogleAIUltraAuthProviderResolvesTheClientAtCallTime(t *testing.T) {
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID", "own-client")
	t.Setenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET", "own-secret")

	if client := (GoogleAIUltraOAuthProvider{}).oauthClient(); client.ClientID != "own-client" || client.ClientSecret != "own-secret" {
		t.Fatalf("client = %q/%q, want the environment's client", client.ClientID, client.ClientSecret)
	}
	if client := (GoogleAIUltraOAuthProvider{Client: GoogleAIUltraClient{ClientID: "given", ClientSecret: "given"}}).oauthClient(); client.ClientID != "given" {
		t.Fatalf("client = %q, want the adapter's own client", client.ClientID)
	}
}
