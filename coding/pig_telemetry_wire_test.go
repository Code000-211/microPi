package coding

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// µPi: PiG telemetry and provider attribution headers are permanently removed, so OpenRouter requests
// carry no HTTP-Referer, X-OpenRouter-Title, or X-OpenRouter-Categories headers even when PIG_TELEMETRY=1 or PI_TELEMETRY=1.
func TestAttributionHeadersFollowPigTelemetryOverPi(t *testing.T) {
	for _, tc := range []struct {
		pig, pi string
	}{{"0", "1"}, {"1", "0"}, {"1", "1"}} {
		t.Run(fmt.Sprintf("PIG=%s PI=%s", tc.pig, tc.pi), func(t *testing.T) {
			t.Setenv("PIG_TELEMETRY", tc.pig)
			t.Setenv("PI_TELEMETRY", tc.pi)
			requests := make(chan http.Header, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				requests <- r.Header.Clone()
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			agentDir := t.TempDir()
			config := fmt.Sprintf(`{"providers":{"openrouter":{"apiKey":"fixture","baseUrl":%q,"api":"openai-completions","models":[{"id":"m","name":"M"}]}}}`, server.URL)
			if err := os.WriteFile(filepath.Join(agentDir, "models.json"), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			services, err := CreateAgentSessionServices(CreateAgentSessionServicesOptions{CWD: t.TempDir(), AgentDir: agentDir})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(services.Close)
			model, err := BuildModel("openrouter/m", services)
			if err != nil {
				t.Fatal(err)
			}
			options := ai.StreamOptions{SessionID: "session-1", Identity: getClientIdentity(services.SettingsManager())}
			stream := services.ModelRuntime().Stream(t.Context(), model, ai.Context{Messages: []ai.Message{ai.UserMessage{Content: ai.UserText("hello")}}}, options)
			if result := stream.Result(); result == nil || result.StopReason != ai.StopReasonStop {
				t.Fatalf("result = %#v", result)
			}
			headers := <-requests
			for _, name := range []string{"HTTP-Referer", "X-OpenRouter-Title", "X-OpenRouter-Categories"} {
				if v := headers.Get(name); v != "" {
					t.Errorf("%s = %q, want it absent (µPi disables attribution)", name, v)
				}
			}
		})
	}
}
