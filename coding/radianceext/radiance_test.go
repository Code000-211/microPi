package radianceext

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: guards Radiance URL normalization (strips trailing / and /v1 so InferenceURL never produces /v1/v1).
func TestNormalizeServerURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"http://127.0.0.1:8000", "http://127.0.0.1:8000", false},
		{"http://127.0.0.1:8080/v1/", "http://127.0.0.1:8080", false},
		{"https://scar.lab:8080/api/v1", "https://scar.lab:8080/api", false},
		{"ftp://127.0.0.1:8000", "", true},
		{"", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeServerURL(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeServerURL(%q) err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeServerURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// µPi: guards Radiance login, auth check/resolve, and /v1/models discovery without llama.cpp router mode.
func TestRadianceLoginAndModelDiscovery(t *testing.T) {
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		sawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data": []map[string]any{
				{"id": "qwen4-35b-a3b", "max_model_len": 262144},
				{"id": "qwen3.8-27b", "context_length": 131072, "max_output_tokens": 16384},
			},
		})
	}))
	defer srv.Close()

	ctrl := NewController()
	mp := ctrl.ModelsProvider()

	promptIdx := 0
	cred, err := mp.Auth.APIKey.Login(context.Background(), ai.AuthInteraction{
		Prompt: func(_ context.Context, _ ai.AuthPrompt) (string, error) {
			promptIdx++
			if promptIdx == 1 {
				return srv.URL + "/v1/", nil
			}
			return "rad-secret", nil
		},
	})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if sawAuth != "Bearer rad-secret" {
		t.Fatalf("Authorization header = %q, want %q", sawAuth, "Bearer rad-secret")
	}
	if cred.Env[envBaseURL] != srv.URL {
		t.Fatalf("stored %s = %q, want %q", envBaseURL, cred.Env[envBaseURL], srv.URL)
	}

	resolved, err := mp.Auth.APIKey.Resolve(context.Background(), ai.APIKeyAuthInput{Credential: &cred})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if resolved.Auth.BaseURL != srv.URL+"/v1" || resolved.Auth.APIKey != "rad-secret" {
		t.Fatalf("unexpected resolved auth: %+v", resolved.Auth)
	}

	var persisted *ai.ModelsStoreEntry
	err = mp.RefreshModels(ai.RefreshModelsContext{
		Signal:       context.Background(),
		Credential:   &cred,
		AllowNetwork: true,
		Publish: func(pub ai.ModelsPublication) (bool, error) {
			persisted = pub.Persist
			if pub.Update != nil {
				pub.Update()
			}
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("RefreshModels failed: %v", err)
	}
	models, err := mp.GetModels()
	if err != nil || len(models) != 2 {
		t.Fatalf("GetModels = (%d, %v), want 2 models", len(models), err)
	}
	if models[0].ID != "qwen4-35b-a3b" || models[0].Capabilities.ContextWindow != 262144 {
		t.Fatalf("unexpected model[0]: %+v", models[0])
	}
	if models[1].ID != "qwen3.8-27b" || models[1].Capabilities.MaxOutputTokens != 16384 {
		t.Fatalf("unexpected model[1]: %+v", models[1])
	}
	if persisted == nil || len(persisted.Models) != 2 {
		t.Fatalf("expected 2 persisted models, got %+v", persisted)
	}

	// Offline restore from persisted cache must keep models available without network.
	ctrl2 := NewController()
	mp2 := ctrl2.ModelsProvider()
	if err := mp2.RefreshModels(ai.RefreshModelsContext{
		Signal:       context.Background(),
		Credential:   &cred,
		AllowNetwork: false,
		Stored:       persisted,
		Publish: func(pub ai.ModelsPublication) (bool, error) {
			if pub.Update != nil {
				pub.Update()
			}
			return true, nil
		},
	}); err != nil {
		t.Fatalf("offline RefreshModels failed: %v", err)
	}
	restored, _ := mp2.GetModels()
	if len(restored) != 2 {
		t.Fatalf("offline restored models = %d, want 2", len(restored))
	}
}
