package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
)

func TestResolveModelProviderFlagWithoutModelIsAnError(t *testing.T) {
	dir := isolateProviderAuthEnv(t)
	t.Setenv("TOGETHER_API_KEY", "sk-together")
	_, _, _, err := resolveModel("", "anthropic", codingagent.Settings{}, testServices(t, dir))
	const want = "--provider requires --model (for example: --provider anthropic --model <pattern>)"
	if err == nil || err.Error() != want {
		t.Fatalf("resolveModel error = %v, want %q", err, want)
	}
}

// TestResolveModel_ThreadsProviderEnvIntoProvider proves the factory wiring:
// resolveModel sets the built provider's cfg.Env from the resolved ModelEntry's
// provider-scoped env (auth.json env), so a scoped PI_CACHE_RETENTION="none"
// suppresses the OpenAI prompt_cache_key even though the process env sets
// "short". Drives the production path coding/cli/model.go buildProvider → cfg.Env.
func TestResolveModel_ThreadsProviderEnvIntoProvider(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	dir := t.TempDir()
	models := `{"providers":{"myco":{"baseUrl":"` + srv.URL + `","apiKey":"sk-x","api":"openai-completions",` +
		`"compat":{"sendSessionAffinityHeaders":true},` +
		`"models":[{"id":"m1","name":"M1"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"myco":{"type":"api_key","key":"sk-x","env":{"PI_CACHE_RETENTION":"none"}}}`
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(authJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	previousAgentDir := agentDirForModelOverride
	agentDirForModelOverride = dir
	t.Cleanup(func() { agentDirForModelOverride = previousAgentDir })

	// Process env would enable prompt caching; the scoped "none" must win.
	t.Setenv("PI_CACHE_RETENTION", "short")

	model, _, _, err := resolveModel("myco/m1", "", codingagent.Settings{}, testServices(t, dir))
	if err != nil {
		t.Fatalf("resolveModel: %v", err)
	}
	stream, err := model.Provider.Stream(context.Background(), ai.NormalizeContext(ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}},
	}), ai.StreamOptions{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_ = stream.Result()
	if _, ok := body["prompt_cache_key"]; ok {
		t.Fatalf("scoped PI_CACHE_RETENTION=none must omit prompt_cache_key, got %v", body["prompt_cache_key"])
	}
}

// TestResolveModel_ThreadsAzureScopedEnv proves cmd/pig wires entry.Env into the
// Azure provider config: a scoped AZURE_OPENAI_API_VERSION from auth.json must win
// over the process env and land in the request's api-version query.
func TestResolveModel_ThreadsAzureScopedEnv(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	dir := t.TempDir()
	models := `{"providers":{"azure":{"baseUrl":"` + srv.URL + `","apiKey":"k",` +
		`"api":"azure-openai-responses","models":[{"id":"m1","name":"M1"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"azure":{"type":"api_key","key":"k","env":{"AZURE_OPENAI_API_VERSION":"scoped-ver"}}}`
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(authJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	previousAgentDir := agentDirForModelOverride
	agentDirForModelOverride = dir
	t.Cleanup(func() { agentDirForModelOverride = previousAgentDir })

	// Process env would set a different api-version; the scoped value must win.
	t.Setenv("AZURE_OPENAI_API_VERSION", "process-ver")
	t.Setenv("AZURE_OPENAI_API_KEY", "k")

	model, _, _, err := resolveModel("azure/m1", "", codingagent.Settings{}, testServices(t, dir))
	if err != nil {
		t.Fatalf("resolveModel: %v", err)
	}
	stream, err := model.Provider.Stream(context.Background(), ai.NormalizeContext(ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}},
	}), ai.StreamOptions{})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_ = stream.Result()
	if gotQuery != "api-version=scoped-ver" {
		t.Fatalf("request query = %q, want api-version=scoped-ver (scoped env must win over process)", gotQuery)
	}
}

// TestResolveModel_ThreadsAnthropicScopedEnv proves the shared startup constructor retains provider-scoped env. Pi anthropic-messages.ts:60-82 maps scoped none to short retention, overriding ambient long without disabling affinity.
func TestResolveModel_ThreadsAnthropicScopedEnv(t *testing.T) {
	var gotHeader string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("x-session-affinity")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	dir := t.TempDir()
	models := `{"providers":{"myco-anthropic":{"baseUrl":"` + srv.URL + `","apiKey":"sk-x",` +
		`"api":"anthropic-messages",` +
		`"compat":{"sendSessionAffinityHeaders":true,"supportsLongCacheRetention":true},` +
		`"models":[{"id":"m1","name":"M1"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	authJSON := `{"myco-anthropic":{"type":"api_key","key":"sk-x","env":{"PI_CACHE_RETENTION":"none"}}}`
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(authJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Losing the scoped value would add a one-hour TTL from the ambient environment.
	t.Setenv("PI_CACHE_RETENTION", "long")

	model, _, _, err := resolveModel("myco-anthropic/m1", "", codingagent.Settings{}, testServices(t, dir))
	if err != nil {
		t.Fatalf("resolveModel: %v", err)
	}
	stream, err := model.Provider.Stream(context.Background(), ai.NormalizeContext(ai.Context{
		Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hi")}},
	}), ai.StreamOptions{SessionID: "sess-1"})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_ = stream.Result()
	if gotHeader != "sess-1" {
		t.Fatalf("scoped env none retains affinity under short caching, got %q", gotHeader)
	}
	var wantMessages any
	if err := json.Unmarshal([]byte(`[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]`), &wantMessages); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotBody["messages"], wantMessages) {
		t.Fatalf("scoped env did not override ambient long: messages=%#v want=%#v", gotBody["messages"], wantMessages)
	}
}
