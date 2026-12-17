package ai

import (
	"context"
	"strings"
	"testing"

	stdjson "encoding/json"
)

func withNowMillis(t *testing.T, now int64) {
	t.Helper()
	previous := nowMillis
	nowMillis = func() int64 { return now }
	t.Cleanup(func() { nowMillis = previous })
}

// expiryEntry builds one stored credential record from its expires member and a trailing fragment.
func expiryEntry(raw *string, tail string) string {
	if raw == nil {
		return `{"type":"oauth","refresh":"r","access":"a"` + tail + `}`
	}
	return `{"type":"oauth","refresh":"r","access":"a","expires":` + *raw + tail + `}`
}

// jsonInt formats an int64 as a JSON number literal for the probe's refresh value.
func jsonInt(value int64) string { return strings.TrimSpace(stdjsonNumber(value)) }

func stdjsonNumber(value int64) string {
	data, _ := stdjson.Marshal(value)
	return string(data)
}

func expiryProvider(counter *int, refreshed *string) *ModelsProvider {
	return &ModelsProvider{
		ID:   "p",
		Name: "p",
		Auth: ProviderAuth{OAuth: &OAuthAuth{
			Name: "o",
			Refresh: func(_ context.Context, credential Credential) (Credential, error) {
				*counter++
				next := cloneCredential(credential)
				next.Access = "fresh"
				if refreshed == nil {
					next.ClearExpires()
					return next, nil
				}
				var decoded Credential
				if err := stdjson.Unmarshal([]byte(expiryEntry(refreshed, "")), &decoded); err != nil {
					return Credential{}, err
				}
				next.Expires, next.expiry = decoded.Expires, decoded.expiry
				return next, nil
			},
			ToAuth: func(credential Credential) (ModelAuth, error) { return ModelAuth{APIKey: credential.Access}, nil },
		}},
		GetModels:     func() ([]*Model, error) { return nil, nil },
		RefreshModels: func(RefreshModelsContext) error { return nil },
	}
}

func expiryModels(t *testing.T, stored Credential, provider *ModelsProvider) *Models {
	t.Helper()
	store := NewInMemoryCredentialStore()
	if _, err := store.Modify(context.Background(), "p", func(*Credential) (*Credential, error) { return &stored, nil }); err != nil {
		t.Fatal(err)
	}
	models := CreateModels(CreateModelsOptions{Credentials: store})
	models.SetProvider(provider)
	return models
}

func expiryGetAuthRefreshes(t *testing.T, stored Credential, refreshed *string, minimum *float64) bool {
	t.Helper()
	counter := 0
	models := expiryModels(t, stored, expiryProvider(&counter, refreshed))
	if _, err := models.GetAuth(context.Background(), "p", AuthResolutionOverrides{MinOAuthValidityMs: minimum}); err != nil {
		t.Fatalf("GetAuth: %v", err)
	}
	return counter > 0
}

func expiryGetAuthError(t *testing.T, stored Credential, refreshed *string, minimum *float64) bool {
	t.Helper()
	counter := 0
	models := expiryModels(t, stored, expiryProvider(&counter, refreshed))
	_, err := models.GetAuth(context.Background(), "p", AuthResolutionOverrides{MinOAuthValidityMs: minimum})
	return err != nil && strings.Contains(err.Error(), "expires too soon")
}

func expiryModelRefreshRefreshes(t *testing.T, stored Credential) bool {
	t.Helper()
	counter := 0
	refreshed := jsonInt(nowMillis() + 3_600_000)
	models := expiryModels(t, stored, expiryProvider(&counter, &refreshed))
	result := models.Refresh(context.Background())
	if len(result.Errors) != 0 {
		t.Fatalf("Refresh errors: %v", result.Errors)
	}
	return counter > 0
}
