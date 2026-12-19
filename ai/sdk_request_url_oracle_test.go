package ai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// streamErrorText is the message a provider reports for a request that fails before or during the request: the error Stream returns, or the error message of the stream's result.
func streamErrorText(stream *AssistantMessageEventStream, err error) string {
	if err != nil {
		return err.Error()
	}
	for range stream.Events(context.Background()) {
	}
	return stream.Result().ErrorMessage
}

// recordingFetch answers 400 and stores the URL it was asked for.
func recordingFetch(seen *string) *http.Client {
	return &http.Client{Transport: FetchFunction(func(request *http.Request) (*http.Response, error) {
		*seen = request.URL.String()
		return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: request}, nil
	})}
}

// sdkAPIRequest sends one request through Pig's provider for api with baseURL and returns the error message the request reports.
func sdkAPIRequest(t *testing.T, api, baseURL string, fetch *http.Client) string {
	t.Helper()
	user := NormalizeContext(Context{Messages: []Message{UserMessage{Content: UserContentBlocks{TextContent{Text: "hi"}}}}})
	switch api {
	case "openai-completions":
		stream, err := NewOpenAIProvider(OpenAIConfig{APIKey: "k", Model: "m", ProviderID: "oracle", BaseURL: baseURL}).Stream(t.Context(), user, StreamOptions{Fetch: fetch})
		return streamErrorText(stream, err)
	case "openai-responses":
		stream, err := NewOpenAIResponsesProvider(OpenAIResponsesConfig{APIKey: "k", Model: "m", ProviderID: "oracle", BaseURL: baseURL}).Stream(t.Context(), user, StreamOptions{Fetch: fetch})
		return streamErrorText(stream, err)
	case "anthropic-messages":
		stream, err := NewAnthropicProvider(AnthropicConfig{APIKey: "k", Model: "claude-haiku-4-5", BaseURL: baseURL}).Stream(t.Context(), user, StreamOptions{Fetch: fetch})
		return streamErrorText(stream, err)
	case "pi-messages":
		stream, err := NewPiMessagesProvider(PiMessagesConfig{APIKey: "k", Model: "m", ProviderID: "oracle", BaseURL: baseURL}).Stream(t.Context(), user, StreamOptions{Fetch: fetch})
		return streamErrorText(stream, err)
	case "google-generative-ai":
		// The adapter refuses a custom fetch and requests through the global one, so the provider's own client records the request.
		provider := NewGoogleProvider(GoogleConfig{APIKey: "k", Model: "m", BaseURL: baseURL})
		if fetch != nil {
			provider.(*googleProvider).client = fetch
		}
		stream, err := provider.Stream(t.Context(), user, StreamOptions{})
		return streamErrorText(stream, err)
	case "openrouter-images":
		out := GenerateImagesOpenRouter(t.Context(), ImageModel{ID: "m", Provider: "openrouter", BaseURL: baseURL, Input: []string{"text"}, Output: []string{"image", "text"}},
			ImagesContext{Input: []ImagesInputContent{TextContent{Text: "hi"}}}, ImagesOptions{APIKey: "k", Fetch: fetch})
		return out.ErrorMessage
	}
	t.Fatalf("unknown api %s", api)
	return ""
}

// TestSDKProvidersRefuseCredentialsLikeFetch: global fetch refuses a URL with a username or password before it connects, so the server sees no request, and a custom fetch receives the URL as written.
func TestSDKProvidersRefuseCredentialsLikeFetch(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	base := strings.Replace(server.URL, "http://", "http://u:p@", 1) + "/v1"
	for _, api := range []string{"openai-completions", "openai-responses", "openrouter-images", "anthropic-messages"} {
		hits = 0
		if got := sdkAPIRequest(t, api, base, nil); got != "Connection error." || hits != 0 {
			t.Errorf("%s: error %q, %d requests reached the server; want Connection error. and none", api, got, hits)
		}
		var seen string
		sdkAPIRequest(t, api, base, recordingFetch(&seen))
		if !strings.HasPrefix(seen, base) {
			t.Errorf("%s: a custom fetch saw %q, want the URL with its credentials", api, seen)
		}
	}
	// @google/genai requests through the global fetch, whose TypeError names the whole URL.
	hits = 0
	want := "Request cannot be constructed from a URL that includes credentials: " + base + "/models/m:streamGenerateContent?alt=sse"
	if got := sdkAPIRequest(t, "google-generative-ai", base, nil); got != want || hits != 0 {
		t.Errorf("google-generative-ai: error %q, %d requests reached the server; want %q and none", got, hits, want)
	}
}

// TestPostClassifierRequestRefusesCredentialsLikeFetch: classifier-shared.ts:73 sends the target with `options.fetch ?? globalThis.fetch`, so global fetch refuses a URL with credentials before it connects, naming the URL, and a custom fetch receives it as written.
func TestPostClassifierRequestRefusesCredentialsLikeFetch(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	target := strings.Replace(server.URL, "http://", "http://u:p@", 1) + "/classify?x=1"
	model := ClassifierModel{ID: "m", Provider: "oracle"}
	_, err := PostClassifierRequest(t.Context(), "Label", target, model, map[string]any{}, ClassifierOptions{APIKey: "k"}, nil)
	if want := "Request cannot be constructed from a URL that includes credentials: " + target; err == nil || err.Error() != want || hits != 0 {
		t.Errorf("error %v, %d requests reached the server; want %q and none", err, hits, want)
	}
	var seen string
	_, _ = PostClassifierRequest(t.Context(), "Label", target, model, map[string]any{}, ClassifierOptions{APIKey: "k", Fetch: recordingFetch(&seen)}, nil)
	if seen != target {
		t.Errorf("a custom fetch saw %q, want %q", seen, target)
	}
}
