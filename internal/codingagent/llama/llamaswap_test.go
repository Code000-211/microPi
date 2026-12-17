package llama

// pi: packages/coding-agent/src/extensions/llama/client.ts, provider.ts, index.ts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// fakeLlamaSwap serves the HTTP surface of llama-swap (github.com/mostlygeek/llama-swap, internal/server/server.go and api.go) and nothing else:
// GET /models and /v1/models list the configured models with a llama.cpp router style status.value, and GET /props?model= answers for (and loads) the model it names;
// every other path is Go's ServeMux 404. It has no /models/load, /models/unload or /models/sse, which Pi's /llama calls.
type fakeLlamaSwap struct {
	mu       sync.Mutex
	models   []string
	running  string
	requests []string
}

func newFakeLlamaSwap(t *testing.T, models ...string) (*fakeLlamaSwap, string) {
	swap := &fakeLlamaSwap{models: models}
	server := httptest.NewServer(swap)
	t.Cleanup(server.Close)
	return swap, server.URL
}

func (s *fakeLlamaSwap) configured(id string) bool { return slices.Contains(s.models, id) }

func (s *fakeLlamaSwap) envelope(w http.ResponseWriter, status int, message, typ, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"src": "llama-swap", "error": map[string]any{"message": message, "type": typ, "code": code}})
}

func (s *fakeLlamaSwap) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	s.requests = append(s.requests, fmt.Sprintf("%s %s %s", r.Method, r.URL.RequestURI(), strings.TrimSpace(string(body))))
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/models" || r.URL.Path == "/v1/models"):
		data := []any{}
		for _, id := range s.models {
			status := "unloaded"
			if id == s.running {
				status = "loaded"
			}
			data = append(data, map[string]any{"id": id, "object": "model", "created": 1700000000, "owned_by": "llama-swap",
				"status": map[string]any{"value": status}, "meta": map[string]any{"n_ctx": 131072}})
		}
		writeJSON(w, map[string]any{"object": "list", "data": data})
	case r.Method == http.MethodGet && r.URL.Path == "/running":
		running := []any{}
		if s.running != "" {
			running = append(running, map[string]any{"model": s.running, "state": "ready"})
		}
		writeJSON(w, map[string]any{"running": running})
	case r.Method == http.MethodGet && r.URL.Path == "/props":
		id := r.URL.Query().Get("model")
		switch {
		case id == "":
			s.envelope(w, http.StatusNotFound, "no model id could be identified", "not_found_error", "not_found")
		case !s.configured(id):
			s.envelope(w, http.StatusNotFound, "no local server found for requested model", "not_found_error", "not_found")
		default:
			s.running = id
			writeJSON(w, map[string]any{"chat_template": "{{ messages }}"})
		}
	// POST /v1/chat/completions, GET /running, GET /unload and POST /api/models/unload[/<model>] also exist on llama-swap; /llama calls none of them.
	default:
		http.NotFound(w, r)
	}
}

func (s *fakeLlamaSwap) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// fakeLlamaServer is a plain single-model llama-server: /models and /v1/models list the model in the OpenAI shape with no status, and the router endpoints do not exist.
func newFakeLlamaServer(t *testing.T) (*[]string, string) {
	var mu sync.Mutex
	var requests []string
	url := listen(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/models", "/v1/models":
			writeJSON(w, map[string]any{"object": "list", "data": []any{map[string]any{"id": "model.gguf", "object": "model", "created": 1700000000, "owned_by": "llamacpp", "meta": map[string]any{"n_ctx_train": 32768}}}})
		case "/props":
			writeJSON(w, map[string]any{"chat_template": "{{ messages }}"})
		default:
			http.NotFound(w, r)
		}
	})
	return &requests, url
}

const (
	swapAlpha = "qwen3.8-q4-uncensored-split-layer"
	swapBeta  = "qwen3.8-q6-uncensored-split-tensor"
	swapGamma = "qwen3.8-flash-next-q2"
)

type clientOutcome struct {
	Step string   `json:"step"`
	Err  string   `json:"err"`
	IDs  []string `json:"ids"`
}

func outcomeOfRefresh(t *testing.T, controller *LlamaProviderController, url string) clientOutcome {
	t.Helper()
	outcome := clientOutcome{Step: "refresh", IDs: []string{}}
	err := controller.Provider.RefreshModels(RefreshModelsContext{
		Ctx:          context.Background(),
		AllowNetwork: true,
		Credential:   &ai.Credential{Type: ai.CredentialAPIKey, Env: map[string]string{"LLAMA_BASE_URL": url}},
		Publish: func(publication ModelsPublication) (bool, error) {
			if publication.Update != nil {
				publication.Update()
			}
			return true, nil
		},
	})
	if err != nil {
		outcome.Err = err.Error()
	}
	for _, model := range controller.Provider.GetAllModels() {
		var identity struct{ Provider, ID string }
		encoded, _ := json.Marshal(model)
		_ = json.Unmarshal(encoded, &identity)
		outcome.IDs = append(outcome.IDs, identity.Provider+"/"+identity.ID)
	}
	return outcome
}

// llamaSwapMessage is what /llama says when load or unload hits llama-swap (D212). Written out here so the production text cannot drift without this test noticing.
func llamaSwapMessage(serverURL string) string {
	return "/llama cannot load or unload models on llama-swap: it loads a model when a request names it. Add llama-swap to models.json as an openai-completions provider with baseUrl " + serverURL +
		"/v1, then pick models with /model. See https://github.com/MichaelKinsy/PiG/blob/main/docs/site/docs/llama-cpp.md#llama-swap"
}

// /llama pointed at llama-swap: the catalog lists every configured model, and loading or unloading one fails with the llama-swap message (D212) instead of Pi's bare
// "llama.cpp returned HTTP 404", because the /models/load and /models/unload that index.ts calls do not exist on llama-swap. The command refreshes the catalog afterwards and loses
// nothing, and llama-swap never receives a chat request: /llama does not load a model by sending one.
func TestLlamaCommandAgainstLlamaSwapExplainsTheMissingEndpoints(t *testing.T) {
	swap, url := newFakeLlamaSwap(t, swapAlpha, swapBeta, swapGamma)
	swap.running = swapAlpha
	session, notices := commandFixture(t, url)
	ui := &fakeUI{t: t, confirm: true, selects: map[string]string{"1 model is loaded": "Keep loaded and load"}, actions: []LlamaManagerAction{
		{Type: LlamaManagerActionModel, Model: model(swapBeta, LlamaModelStatusUnloaded)},
		{Type: LlamaManagerActionModel, Model: model(swapAlpha, LlamaModelStatusLoaded)},
	}}
	if err := session.manage(ui); err != nil {
		t.Fatal(err)
	}
	want := []notification{{llamaSwapMessage(url), "error"}, {llamaSwapMessage(url), "error"}}
	if !reflect.DeepEqual(*notices, want) {
		t.Fatalf("notices = %+v, want %+v", *notices, want)
	}
	var posts []string
	for _, request := range swap.log() {
		if strings.HasPrefix(request, "POST") {
			posts = append(posts, request)
		}
	}
	wantPosts := []string{`POST /models/load {"model":"` + swapBeta + `"}`, `POST /models/unload {"model":"` + swapAlpha + `"}`}
	if !reflect.DeepEqual(posts, wantPosts) {
		t.Fatalf("POSTs = %q, want %q", posts, wantPosts)
	}
	if swap.running != swapAlpha {
		t.Fatalf("llama-swap runs %q after the failed load and unload, want %q", swap.running, swapAlpha)
	}
}

// llama-swap is recognized by the 404 itself when it names llama-swap in its error envelope's "src", with no GET /running needed.
func TestLoadAndUnloadRecognizeLlamaSwapByItsErrorEnvelope(t *testing.T) {
	url := listen(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"src":"llama-swap","error":{"message":"no router for requested model","type":"not_found_error","code":"not_found"}}`))
	})
	client, err := NewLlamaClient(url, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"load":   func() error { return client.Load(t.Context(), swapBeta) },
		"unload": func() error { return client.Unload(t.Context(), swapAlpha) },
	} {
		if err := call(); err == nil || err.Error() != llamaSwapMessage(url) {
			t.Errorf("%s = %v, want the llama-swap message", name, err)
		}
	}
}

// A 404 from a server that is not llama-swap keeps Pi's text: the bare "llama.cpp returned HTTP 404" when the body says nothing (a router build without the endpoint, a proxy in
// front of one), and the server's own message when the body carries one. GET /running is not llama-swap's there.
func TestLoadAndUnloadKeepPisTextForA404ThatIsNotLlamaSwap(t *testing.T) {
	for _, test := range []struct{ name, body, want string }{
		{"bare 404", "404 page not found\n", "llama.cpp returned HTTP 404"},
		{"server message", `{"error":{"message":"model not found"}}`, "model not found"},
		{"running is not llama-swap's", "404 page not found\n", "llama.cpp returned HTTP 404"},
	} {
		t.Run(test.name, func(t *testing.T) {
			url := listen(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/running" && test.name == "running is not llama-swap's" {
					writeJSON(w, map[string]any{"status": "ok"}) // 200, but not llama-swap's {"running": [...]}
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(test.body))
			})
			client, err := NewLlamaClient(url, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Load(t.Context(), swapBeta); err == nil || err.Error() != test.want {
				t.Errorf("load = %v, want %q", err, test.want)
			}
			if err := client.Unload(t.Context(), swapAlpha); err == nil || err.Error() != test.want {
				t.Errorf("unload = %v, want %q", err, test.want)
			}
		})
	}
}

// /llama against a llama.cpp router that answers 404 for load: the notice is Pi's text.
func TestLlamaCommandKeepsPisTextForARouter404(t *testing.T) {
	url := listen(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/models" {
			writeJSON(w, map[string]any{"data": []any{map[string]any{"id": "alpha", "status": map[string]any{"value": "unloaded"}}}})
			return
		}
		http.NotFound(w, r)
	})
	session, notices := commandFixture(t, url)
	ui := &fakeUI{t: t, actions: []LlamaManagerAction{{Type: LlamaManagerActionModel, Model: model("alpha", LlamaModelStatusUnloaded)}}}
	if err := session.manage(ui); err != nil {
		t.Fatal(err)
	}
	if want := []notification{{"llama.cpp returned HTTP 404", "error"}}; !reflect.DeepEqual(*notices, want) {
		t.Fatalf("notices = %+v, want %+v", *notices, want)
	}
}
