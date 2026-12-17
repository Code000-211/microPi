//go:build !pig_strip_mistral_conversations && !pig_strip_openai_codex_responses && !pig_strip_google_vertex

package ai

import (
	"context"
	"testing"
)

// Every API module's `stream` (packages/ai/src/api/<api>.ts) runs its request inside its own `(async () => { try { ... } catch (error) { ... } })()`, so a failure there,
// the missing API key included, ends the module's stream with the module's output message: its `api` is model.api for anthropic-messages, mistral-conversations,
// openai-completions, openai-responses and pi-messages and the module's own API for azure-openai-responses, google-generative-ai, google-vertex and
// openai-codex-responses (google-vertex.ts:80, openai-codex-responses.ts:249), and its stop reason is "aborted" when the request's signal was aborted
// (`output.stopReason = options?.signal?.aborted ? "aborted" : "error"`). Only the synchronous authentication throw of a module's `streamSimple` (for example
// openai-codex-responses.ts:505-508) rejects lazyApi's setup, and lazyStream's createSetupErrorMessage reports it with model.api and "error" (lazy.ts:4-23, :47-60).
func TestLazyAPIEntryPointsEndModuleFailuresLikeTheModuleUpstream(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("GCLOUD_PROJECT", "")
	cases := []struct {
		name string
		api  API
		// streams returns the entry point under test.
		streams func() *ProviderStreams
		// moduleAPI is the api of the module's own output message.
		moduleAPI API
		// simpleThrows says the module's streamSimple throws synchronously on a missing key.
		simpleThrows bool
	}{
		{"anthropic-messages", APIAnthropicMessages, AnthropicMessagesAPI, "", true},
		{"azure-openai-responses", APIAzureOpenAIResponses, AzureOpenAIResponsesAPI, APIAzureOpenAIResponses, true},
		{"google-generative-ai", APIGoogleGenerativeAI, GoogleGenerativeAIAPI, APIGoogleGenerativeAI, true},
		{"google-vertex", APIGoogleVertex, GoogleVertexAPI, APIGoogleVertex, false},
		{"mistral-conversations", APIMistralConversations, MistralConversationsAPI, "", true},
		{"openai-codex-responses", APIOpenAICodexResponses, OpenAICodexResponsesAPI, APIOpenAICodexResponses, true},
		{"openai-completions", APIOpenAICompletions, OpenAICompletionsAPI, "", true},
		{"openai-responses", APIOpenAIResponses, OpenAIResponsesAPI, "", true},
		{"pi-messages", APIPiMessages, PiMessagesAPI, "", false},
	}
	for _, tc := range cases {
		// model.api names another API, so the two api sources differ.
		modelAPI := APIAnthropicMessages
		if tc.api == APIAnthropicMessages {
			modelAPI = APIOpenAICompletions
		}
		moduleAPI := tc.moduleAPI
		if moduleAPI == "" {
			moduleAPI = modelAPI
		}
		transcript := NormalizeContext(Context{Messages: []Message{UserMessage{Content: UserText("hi")}}})
		for _, simple := range []bool{false, true} {
			call := func(ctx context.Context, model *Model, options StreamOptions) *AssistantMessage {
				t.Helper()
				streams := tc.streams()
				entry := streams.Stream
				if simple {
					entry = streams.StreamSimple
				}
				stream, err := entry(ctx, model, transcript, options)
				if err != nil {
					t.Fatalf("the call failed: %v", err)
				}
				return stream.Result()
			}
			name := tc.name + "/stream"
			if simple {
				name = tc.name + "/streamSimple"
			}
			t.Run(name+"/missing key", func(t *testing.T) {
				srv, seen := recordingEndpoint(t)
				model := &Model{ID: "model-x", DisplayName: "model-x", Input: []string{"text"}, ProviderMeta: ProviderMetadata{API: modelAPI, ProviderID: "p", BaseURL: srv.URL}}
				message := call(t.Context(), model, StreamOptions{})
				want := moduleAPI
				if simple && tc.simpleThrows {
					want = modelAPI
				}
				if message.StopReason != StopReasonError || message.API != want {
					t.Errorf("result = api %q %v %q, want api %q and an error", message.API, message.StopReason, message.ErrorMessage, want)
				}
				if got := seen(); got.path != "" {
					t.Errorf("a missing key still sent a request to %q", got.path)
				}
			})
			t.Run(name+"/aborted before the request", func(t *testing.T) {
				srv, _ := recordingEndpoint(t)
				model := &Model{ID: "model-x", DisplayName: "model-x", Input: []string{"text"}, ProviderMeta: ProviderMetadata{API: modelAPI, ProviderID: "p", BaseURL: srv.URL}}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				key := "k"
				if tc.api == APIOpenAICodexResponses {
					key = codexToken()
				}
				if message := call(ctx, model, StreamOptions{APIKey: key}); message.StopReason != StopReasonAborted {
					t.Errorf("result = %v %q, want aborted", message.StopReason, message.ErrorMessage)
				}
			})
		}
	}
}
