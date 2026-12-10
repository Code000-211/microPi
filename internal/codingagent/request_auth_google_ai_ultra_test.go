package codingagent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: `upi auth check|print-api-key|print-bearer-token` compose providers from the catalog, so the
// Google AI Ultra plan must reach them without an extension-backed session.
func TestRequestAuthRuntimeComposesTheGoogleAIUltraPlan(t *testing.T) {
	runtime, err := NewRequestAuthRuntime(t.Context(), RequestAuthRuntimeOptions{
		Credentials: ai.NewInMemoryAuthStorage(nil),
		ModelsStore: ai.NewInMemoryModelsStore(),
	})
	if err != nil {
		t.Fatal(err)
	}

	provider := runtime.GetProvider(string(ai.KnownProviderGoogleAIUltra))
	if provider == nil {
		t.Fatalf("providers = %v, want the Google AI Ultra plan", runtime.GetProviders())
	}
	if provider.Auth.OAuth == nil || !provider.Auth.OAuth.IsSubscription {
		t.Fatalf("auth = %+v, want the plan's OAuth subscription", provider.Auth)
	}
	if provider.Auth.APIKey != nil {
		t.Fatal("the plan gained an API-key method")
	}
	models := runtimeModelsOf(provider)
	if len(models) == 0 {
		t.Fatal("the plan lists no models")
	}
	for _, model := range models {
		if model.Provider != string(ai.KnownProviderGoogleAIUltra) {
			t.Fatalf("model %s belongs to %s", model.ID, model.Provider)
		}
	}
}

// runtimeModelsOf lists a composed provider's models.
func runtimeModelsOf(provider *RuntimeProvider) []RuntimeModel {
	return provider.models
}
