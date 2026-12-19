package ai

import (
	"context"
	"errors"
	"testing"
)

func TestBuiltinProviderLoginCancellationNeverStoresPartialCredential(t *testing.T) {
	for _, id := range []string{"amazon-bedrock", "google-vertex", "cloudflare-ai-gateway", "cloudflare-workers-ai", "anthropic", "openai"} {
		t.Run(id, func(t *testing.T) {
			auth, err := BuiltinProviderAuth(id)
			if err != nil {
				t.Fatal(err)
			}
			if auth.APIKey.Login == nil {
				t.Fatal("provider-owned login missing")
			}
			credentials := NewInMemoryCredentialStore()
			models := CreateModels(CreateModelsOptions{Credentials: credentials})
			models.SetProvider(&ModelsProvider{ID: id, Name: id, Auth: auth})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			_, err = models.Login(ctx, id, CredentialAPIKey, AuthInteraction{Prompt: func(context.Context, AuthPrompt) (string, error) { cancel(); return "", context.Canceled }, Notify: func(AuthEvent) {}})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("error=%v", err)
			}
			models.operations.Wait()
			credentials.operations.Wait()
			stored, err := credentials.Read(t.Context(), id)
			if err != nil || stored != nil {
				t.Fatalf("stored=%v err=%v", stored, err)
			}
		})
	}
}
