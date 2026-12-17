package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

// Models.classify runs assertClassifierInputSupported before it asks the provider (models.ts:976-979): an unsupported image request is an error
// result and the provider is never called; a model that accepts images reaches the provider with the images.
func TestModelsClassifyChecksImageInputBeforeTheProvider(t *testing.T) {
	auth := ProviderAuth{APIKey: &APIKeyAuth{Name: "Test", Resolve: func(context.Context, APIKeyAuthInput) (*AuthResult, error) { return &AuthResult{}, nil }}}
	for _, test := range []struct {
		name      string
		input     []string
		wantCalls int32
		wantError string
	}{
		{"text-only model", []string{"text"}, 0, "Model test/cls does not accept image input"},
		{"image-capable model", []string{"text", "image"}, 1, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			var seen []ImageContent
			classifier := classifierTestModel("test", "cls")
			classifier.Input = test.input
			models := CreateModels()
			models.SetProvider(CreateProvider(CreateProviderOptions{ID: "test", Auth: auth, Models: []AnyModel{classifier},
				Classifiers: ProviderClassifierMap{"test-classifier": {Classify: func(_ context.Context, model *ClassifierModel, request ClassifierContext, _ ClassifierOptions) (ClassifierResult, error) {
					calls.Add(1)
					seen = request.Images
					return ClassifierResult{API: model.API, Provider: model.Provider, Model: model.ID, StopReason: "stop", Timestamp: time.Now().UnixMilli()}, nil
				}}}}))
			request := classifierTestContext()
			request.Images = []ImageContent{{Data: "AAAA", MimeType: "image/png"}}

			result := models.Classify(t.Context(), classifier, request)

			if calls.Load() != test.wantCalls || result.ErrorMessage != test.wantError {
				t.Fatalf("calls=%d result=%+v", calls.Load(), result)
			}
			if test.wantCalls == 1 && (len(seen) != 1 || seen[0] != request.Images[0]) {
				t.Fatalf("provider saw images %v", seen)
			}
		})
	}
}

// The context JSON carries images between state and questions and omits them when absent (types.ts:669-677).
func TestClassifierContextJSONCarriesImages(t *testing.T) {
	request := classifierTestContext()
	without, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	request.Images = []ImageContent{{Data: "AAAA", MimeType: "image/png"}}
	with, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ClassifierContext
	if err := json.Unmarshal(with, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Images) != 1 || decoded.Images[0] != request.Images[0] || bytes.Contains(without, []byte(`"images"`)) || !bytes.Contains(with, []byte(`"images":[{"type":"image","data":"AAAA","mimeType":"image/png"}],"questions"`)) {
		t.Fatalf("without=%s with=%s decoded=%+v", without, with, decoded)
	}
}
