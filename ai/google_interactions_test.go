package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// µPi: guards Google Interactions API error classification, SSE streaming, thought-signature
// replay, header timeout, and Google AI Ultra DPoP OAuth (ported from earendil-works/pi#12614).

func TestClassifyGoogleInteractionsError(t *testing.T) {
	const allowanceMsg = "You've reached your monthly Google AI Ultra allowance in third-party apps. Switch to a Gemini API key (https://aistudio.google.com/apikey) or wait for it to reset."
	allowanceBody := `{"error":{"code":"too_many_requests","message":"` + allowanceMsg + `"}}`

	hLong := http.Header{"Retry-After": []string{"1050000"}}
	got := ClassifyGoogleInteractionsError(429, hLong, allowanceBody, "gemini-4-hydrogen")
	if !got.Final || got.Message != "429 "+allowanceMsg+" Resets in 12d 3h. Learn more: https://ai.dev/connect" {
		t.Fatalf("long Retry-After allowance = %+v", got)
	}

	hShort := http.Header{"Retry-After": []string{"30"}}
	got = ClassifyGoogleInteractionsError(429, hShort, allowanceBody, "gemini-4-hydrogen")
	if !got.Final || got.Message != "429 "+allowanceMsg+" Learn more: https://ai.dev/connect" {
		t.Fatalf("short Retry-After allowance = %+v", got)
	}

	quotaBody := `{"error":{"message":"Resource exhausted.","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaId":"GenerateTokensPer30DaysPerUser","quotaValue":"1000000"}]}]}}`
	got = ClassifyGoogleInteractionsError(429, nil, quotaBody, "gemini-4-hydrogen")
	if !got.Final || !strings.Contains(got.Message, "Monthly Google AI Ultra allowance reached. Use a Gemini API key until then.") {
		t.Fatalf("quota allowance = %+v", got)
	}

	zeroQuota := `{"error":{"message":"Resource exhausted.","details":[{"@type":"type.googleapis.com/google.rpc.QuotaFailure","violations":[{"quotaId":"GenerateRequestsPerMinutePerUserPerModel","quotaValue":"0"}]}]}}`
	got = ClassifyGoogleInteractionsError(429, nil, zeroQuota, "gemini-4-hydrogen")
	if !got.Final || !strings.Contains(got.Message, "gemini-4-hydrogen is not available on the Google AI Ultra plan. Choose another model.") {
		t.Fatalf("zero quota = %+v", got)
	}

	perMin := `{"error":{"message":"Too many requests."}}`
	got = ClassifyGoogleInteractionsError(429, hShort, perMin, "gemini-4-hydrogen")
	if got.Final || got.Message != "429 Too many requests." {
		t.Fatalf("per-minute 429 = %+v", got)
	}

	arr401 := `[{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}]`
	got = ClassifyGoogleInteractionsError(401, nil, arr401, "gemini-4-hydrogen")
	if got.Message != "401 Request had invalid authentication credentials. Run /login to sign in again." {
		t.Fatalf("401 array = %+v", got)
	}

	scope403 := `[{"error":{"code":403,"message":"Permission denied.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}]`
	got = ClassifyGoogleInteractionsError(403, nil, scope403, "gemini-4-hydrogen")
	if got.Message != "403 Permission denied. Run /login to sign in again." {
		t.Fatalf("403 scope = %+v", got)
	}

	plan403 := `{"error":{"message":"Permission denied."}}`
	got = ClassifyGoogleInteractionsError(403, nil, plan403, "gemini-4-hydrogen")
	if !strings.Contains(got.Message, "Upgrade at https://ai.dev/ultra") {
		t.Fatalf("403 plan = %+v", got)
	}

	sseErr := "event: error\ndata: {\"error\":{\"message\":\"Function call is missing a thought_signature.\",\"code\":\"invalid_request\"},\"event_type\":\"error\"}\n\n"
	got = ClassifyGoogleInteractionsError(400, nil, sseErr, "gemini-4-hydrogen")
	if got.Message != "400 Function call is missing a thought_signature." {
		t.Fatalf("sse error frame = %+v", got)
	}
}

func TestGoogleInteractionsStreamAndReplay(t *testing.T) {
	sseBody := strings.Join([]string{
		`event: step.start` + "\n" + `data: {"event_type":"step.start","index":0,"step":{"type":"thought"}}` + "\n\n",
		`event: step.delta` + "\n" + `data: {"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Need the file."}}}` + "\n\n",
		`event: step.delta` + "\n" + `data: {"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"c2ln"}}` + "\n\n",
		`event: step.stop` + "\n" + `data: {"event_type":"step.stop","index":0}` + "\n\n",
		`event: step.start` + "\n" + `data: {"event_type":"step.start","index":1,"step":{"type":"model_output"}}` + "\n\n",
		`event: step.delta` + "\n" + `data: {"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Reading it."}}` + "\n\n",
		`event: step.stop` + "\n" + `data: {"event_type":"step.stop","index":1}` + "\n\n",
		`event: step.start` + "\n" + `data: {"event_type":"step.start","index":2,"step":{"type":"function_call","id":"call_1","name":"read_file","arguments":{}}}` + "\n\n",
		`event: step.delta` + "\n" + `data: {"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"{\"path\":"}}` + "\n\n",
		`event: step.delta` + "\n" + `data: {"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"\"a.py\"}"}}` + "\n\n",
		`event: step.stop` + "\n" + `data: {"event_type":"step.stop","index":2}` + "\n\n",
		`event: interaction.completed` + "\n" + `data: {"event_type":"interaction.completed","interaction":{"id":"i1","status":"requires_action","usage":{"total_tokens":184,"total_input_tokens":114,"total_cached_tokens":10,"total_output_tokens":26,"total_thought_tokens":44}}}` + "\n\n",
		"event: done\ndata: [DONE]\n\n",
	}, "")

	var capturedBody []byte
	var attempt atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/interactions:createPerUserQuota" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		capturedBody, _ = io.ReadAll(r.Body)
		if attempt.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"Too many requests."}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseBody))
	}))
	defer srv.Close()

	model := GoogleAIUltraModels()[0]
	prov := NewGoogleInteractionsProvider(GoogleInteractionsConfig{
		BaseURL:       srv.URL + "/v1beta",
		Model:         model.ID,
		ProviderID:    string(KnownProviderGoogleAIUltra),
		ModelMetadata: model,
		HTTPClient:    srv.Client(),
	})

	// Include a cross-model assistant turn with a toolCall to verify skip_thought_signature_validator injection.
	transcript := NormalizeContext(Context{
		SystemPrompt: "Be brief.",
		Messages: []Message{
			UserMessage{Content: UserContentBlocks{TextContent{Text: "Read a.py"}}},
			AssistantMessage{
				API:        APIAnthropicMessages,
				Provider:   "anthropic",
				Model:      "claude-opus-5-5",
				StopReason: StopReasonToolUse,
				Content: []AssistantContentBlock{
					ThinkingContent{Thinking: "other model thought", ThinkingSignature: "other"},
					ToolCall{ID: "call_0", Name: "read_file", Arguments: JsonObject{"path": "a.py"}},
				},
			},
			ToolResultMessage{
				ToolCallID: "call_0",
				ToolName:   "read_file",
				Content:    []ToolResultMessageContent{TextContent{Text: "x = 1"}},
			},
		},
	})

	maxRetries := 2
	authHdr := ProviderHeaders{"Authorization": new("Bearer test-token")}
	stream, err := prov.Stream(context.Background(), transcript, StreamOptions{
		Headers:    authHdr,
		Thinking:   ThinkingLevelMinimal, // clamped to low for gemini-4-hydrogen
		MaxRetries: &maxRetries,
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	msg := stream.Result()
	if attempt.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 retry on per-minute 429), got %d", attempt.Load())
	}
	if msg.StopReason != StopReasonToolUse {
		t.Fatalf("StopReason = %q, want toolUse", msg.StopReason)
	}
	if len(msg.Content) != 3 {
		t.Fatalf("expected 3 content blocks, got %d: %+v", len(msg.Content), msg.Content)
	}
	if msg.Usage.Input != 104 || msg.Usage.CacheRead != 10 || msg.Usage.Output != 70 || msg.Usage.Reasoning == nil || *msg.Usage.Reasoning != 44 || msg.Usage.TotalTokens != 184 {
		t.Fatalf("unexpected usage: %+v", msg.Usage)
	}

	var sent map[string]any
	if err := json.Unmarshal(capturedBody, &sent); err != nil {
		t.Fatalf("unmarshal sent body: %v", err)
	}
	genCfg, _ := sent["generation_config"].(map[string]any)
	if genCfg["thinking_level"] != "low" {
		t.Fatalf("thinking_level = %v, want low", genCfg["thinking_level"])
	}
	if !strings.Contains(string(capturedBody), googleInteractionsSkipSignature) {
		t.Fatalf("expected skip_thought_signature_validator in cross-model replay: %s", string(capturedBody))
	}

	// Verify monthly allowance 429 is NOT retried at request or agent level.
	var allowanceCalls atomic.Int32
	allowanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		allowanceCalls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"You've reached your monthly Google AI Ultra allowance in third-party apps."}}`))
	}))
	defer allowanceSrv.Close()
	allowanceProv := NewGoogleInteractionsProvider(GoogleInteractionsConfig{
		BaseURL:       allowanceSrv.URL + "/v1beta",
		Model:         model.ID,
		ProviderID:    string(KnownProviderGoogleAIUltra),
		ModelMetadata: model,
		HTTPClient:    allowanceSrv.Client(),
	})
	s2, err := allowanceProv.Stream(context.Background(), NormalizeContext(Context{
		Messages: []Message{UserMessage{Content: UserText("hi")}},
	}), StreamOptions{
		Headers:    authHdr,
		MaxRetries: &maxRetries,
	})
	if err != nil {
		t.Fatalf("allowance Stream failed: %v", err)
	}
	res2 := s2.Result()
	if allowanceCalls.Load() != 1 {
		t.Fatalf("expected 1 attempt for monthly allowance 429, got %d", allowanceCalls.Load())
	}
	if IsRetryableAssistantError(*res2) {
		t.Fatalf("monthly allowance error should not be retryable at agent level: %q", res2.ErrorMessage)
	}
}

func TestGoogleAIUltraOAuthDPoP(t *testing.T) {
	if models := GoogleAIUltraModels(); len(models) != 4 {
		t.Fatalf("expected 4 Google AI Ultra models, got %d", len(models))
	}

	client := GoogleAIUltraClient{ClientID: "test-client", ClientSecret: "test-secret"}
	oauth := CreateGoogleAIUltraOAuth(client)
	if oauth.SignedInLabel != "Google AI Ultra plan connected" || oauth.LoginLabel != "Sign in with Google (AI Ultra)" {
		t.Fatalf("unexpected OAuth labels: %+v", oauth)
	}

	// Test pasted URL state mismatch rejected before any HTTP call + notice ordering.
	var events []string
	var infoLinks []AuthInfoLink
	_, err := oauth.Login(context.Background(), AuthInteraction{
		Notify: func(ev AuthEvent) {
			events = append(events, ev.Type())
			if info, ok := ev.(AuthInfoEvent); ok {
				infoLinks = info.Links
			}
		},
		Prompt: func(context.Context, AuthPrompt) (string, error) {
			return "http://127.0.0.1:1234/oauth2callback?state=wrong&code=abc", nil
		},
	}, LoginOptions{})
	if err == nil || !strings.Contains(err.Error(), "Sign-in state mismatch") {
		t.Fatalf("expected state mismatch error, got %v", err)
	}
	if len(events) < 2 || events[0] != "auth_url" || events[1] != "info" {
		t.Fatalf("expected [auth_url, info], got %v", events)
	}
	if len(infoLinks) != 1 || infoLinks[0].URL != googleAIUltraUnpaidTermsURL {
		t.Fatalf("unexpected info links: %+v", infoLinks)
	}

	// Test DPoP refresh handling both use_dpop_nonce and invalid_dpop_proof clock skew in one refresh.
	serverDate := "Wed, 25 Nov 2026 12:00:00 GMT"
	serverUnix, _ := http.ParseTime(serverDate)
	var proofNonces []string
	var proofIATs []int64
	var calls int

	prevClient := googleAIUltraHTTPClient
	t.Cleanup(func() { googleAIUltraHTTPClient = prevClient })
	googleAIUltraHTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			dpop := r.Header.Get("DPoP")
			parts := strings.Split(dpop, ".")
			if len(parts) != 3 {
				t.Fatalf("invalid DPoP JWT: %q", dpop)
			}
			rawPayload, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var claims struct {
				Nonce string `json:"nonce"`
				IAT   int64  `json:"iat"`
			}
			_ = json.Unmarshal(rawPayload, &claims)
			proofNonces = append(proofNonces, claims.Nonce)
			proofIATs = append(proofIATs, claims.IAT)

			calls++
			hdr := make(http.Header)
			hdr.Set("Date", serverDate)
			switch calls {
			case 1:
				hdr.Set("DPoP-Nonce", "n1")
				return &http.Response{
					StatusCode: 400,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{"error":"use_dpop_nonce"}`)),
				}, nil
			case 2:
				return &http.Response{
					StatusCode: 400,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{"error":"invalid_dpop_proof"}`)),
				}, nil
			default:
				return &http.Response{
					StatusCode: 200,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"fresh-access","expires_in":3599}`)),
				}, nil
			}
		}),
	}

	key, err := createGoogleAIUltraDPoPKey()
	if err != nil {
		t.Fatalf("createGoogleAIUltraDPoPKey: %v", err)
	}
	keyJSON, _ := json.Marshal(key)
	next, err := oauth.Refresh(context.Background(), Credential{
		Type:    CredentialOAuth,
		Access:  "old",
		Refresh: "refresh-tok",
		Expires: 0,
		Extra:   map[string]json.RawMessage{"dpopKey": keyJSON},
	})
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if next.Access != "fresh-access" {
		t.Fatalf("Access = %q, want fresh-access", next.Access)
	}
	if len(proofNonces) != 3 || proofNonces[0] != "" || proofNonces[1] != "n1" || proofNonces[2] != "n1" {
		t.Fatalf("unexpected proof nonces: %v", proofNonces)
	}
	if proofIATs[2] != serverUnix.Unix() {
		t.Fatalf("expected 3rd proof iat=%d, got %d", serverUnix.Unix(), proofIATs[2])
	}
	var savedNonce string
	_ = json.Unmarshal(next.Extra["dpopNonce"], &savedNonce)
	if savedNonce != "n1" {
		t.Fatalf("saved dpopNonce = %q, want n1", savedNonce)
	}

	// Verify invalid_grant asks to sign in again.
	googleAIUltraHTTPClient = &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 400,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`)),
			}, nil
		}),
	}
	_, err = oauth.Refresh(context.Background(), Credential{
		Type:    CredentialOAuth,
		Refresh: "revoked",
		Extra:   map[string]json.RawMessage{"dpopKey": keyJSON},
	})
	if err == nil || !strings.Contains(err.Error(), "Run /login to sign in again.") {
		t.Fatalf("expected sign-in-again error on invalid_grant, got %v", err)
	}

	// Verify URL parsing helper for query params in pasted URLs.
	u, _ := url.Parse("http://127.0.0.1:9999/oauth2callback?code=4%2F0Aabc&state=s1")
	if u.Query().Get("code") != "4/0Aabc" {
		t.Fatalf("unexpected decoded code: %q", u.Query().Get("code"))
	}
}

// µPi: guards StreamSimple with OAuth Bearer Authorization (empty APIKey), thinking_level="xhigh",
// opts.Fetch, identity User-Agent header, and inline function_call arguments on step.start.
func TestGoogleInteractionsStreamSimpleOAuthAndXHigh(t *testing.T) {
	var gotBody []byte
	var gotUA string
	var gotAuth string
	sse := strings.Join([]string{
		`event: step.start` + "\n" + `data: {"event_type":"step.start","index":0,"step":{"type":"function_call","id":"c1","name":"ls","arguments":{"dir":"."}}}` + "\n\n",
		`event: step.stop` + "\n" + `data: {"event_type":"step.stop","index":0}` + "\n\n",
		`event: interaction.completed` + "\n" + `data: {"event_type":"interaction.completed","interaction":{"id":"i2","status":"requires_action"}}` + "\n\n",
	}, "")
	fetchClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotUA = r.Header.Get("User-Agent")
			gotAuth = r.Header.Get("Authorization")
			gotBody, _ = io.ReadAll(r.Body)
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		}),
	}

	model := GoogleAIUltraModels()[0] // gemini-4-hydrogen (supports xhigh)
	stream, err := GoogleInteractionsAPI().StreamSimple(context.Background(), model, NormalizeContext(Context{
		Messages: []Message{UserMessage{Content: UserText("list files")}},
	}), StreamOptions{
		Headers:  ProviderHeaders{"Authorization": new("Bearer oauth-tok")},
		Thinking: ThinkingLevelXHigh,
		Fetch:    fetchClient,
	})
	if err != nil {
		t.Fatalf("StreamSimple with OAuth Authorization failed: %v", err)
	}
	msg := stream.Result()
	if msg.StopReason != StopReasonToolUse {
		t.Fatalf("StopReason = %q (err=%q), want toolUse", msg.StopReason, msg.ErrorMessage)
	}
	if gotAuth != "Bearer oauth-tok" {
		t.Fatalf("Authorization = %q, want Bearer oauth-tok", gotAuth)
	}
	if gotUA == "" || strings.HasPrefix(gotUA, "Go-http-client") {
		t.Fatalf("expected identity User-Agent header, got %q", gotUA)
	}
	var payload map[string]any
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	genCfg, _ := payload["generation_config"].(map[string]any)
	if genCfg["thinking_level"] != "xhigh" {
		t.Fatalf("thinking_level = %v, want xhigh", genCfg["thinking_level"])
	}
	if len(msg.Content) != 1 {
		t.Fatalf("expected 1 toolCall block, got %+v", msg.Content)
	}
	tc, ok := msg.Content[0].(ToolCall)
	if !ok || tc.Arguments["dir"] != "." {
		t.Fatalf("expected inline function_call arguments preserved, got %+v", msg.Content[0])
	}
}
