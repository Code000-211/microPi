package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// auditNewEnv creates an isolated TestEnv with explicit MICROPI_CODING_AGENT_DIR
// and PIG_CODING_AGENT_SESSION_DIR bindings so upi resolves settings, artifacts,
// roles, and worktrees inside the test temp tree rather than falling back to
// MICROPI_HOME/agent.
func auditNewEnv(t *testing.T) *TestEnv {
	t.Helper()
	env := NewTestEnv(t)
	env.Env["MICROPI_CODING_AGENT_DIR"] = env.AgentDir
	env.Env["PIG_CODING_AGENT_SESSION_DIR"] = env.SessionDir
	env.Env["PI_TELEMETRY"] = "0"
	env.Timeout = 45 * time.Second
	return env
}

func auditConfigDirs(env *TestEnv) []string {
	return []string{
		env.AgentDir,
		env.MicropiHome,
		filepath.Join(env.MicropiHome, "agent"),
		filepath.Join(env.Home, ".micropi", "agent"),
	}
}

// auditWriteSettings writes JSON-encoded settings to all config directories used
// by TestEnv so upi picks them up consistently.
func auditWriteSettings(t *testing.T, env *TestEnv, cfg any) {
	t.Helper()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	auditWriteSettingsRaw(t, env, string(data))
}

// auditWriteSettingsRaw writes raw JSON text into settings.json across config dirs.
func auditWriteSettingsRaw(t *testing.T, env *TestEnv, raw string) {
	t.Helper()
	for _, dir := range auditConfigDirs(env) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		p := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

// auditWriteModels writes JSON-encoded models.json to all config directories.
func auditWriteModels(t *testing.T, env *TestEnv, cfg any) {
	t.Helper()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal models.json: %v", err)
	}
	for _, dir := range auditConfigDirs(env) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		p := filepath.Join(dir, "models.json")
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
}

func auditDefaultModelsConfig(baseURL string, contextWindow int) map[string]any {
	if contextWindow <= 0 {
		contextWindow = 128000
	}
	return map[string]any{
		"providers": map[string]any{
			"mock": map[string]any{
				"baseUrl": baseURL,
				"apiKey":  "test-mock-key",
				"api":     "openai-completions",
				"models": []map[string]any{
					{
						"id":            "mock-coder",
						"name":          "Mock Coder",
						"reasoning":     true,
						"contextWindow": contextWindow,
						"maxTokens":     16384,
					},
				},
			},
			"melious": map[string]any{
				"baseUrl": baseURL,
				"apiKey":  "test-melious-key",
				"api":     "openai-completions",
				"models": []map[string]any{
					{
						"id":            "glm-5.3",
						"name":          "GLM 5.3",
						"reasoning":     true,
						"contextWindow": 200000,
						"maxTokens":     65536,
					},
					{
						"id":            "glm-5.3-flash",
						"name":          "GLM 5.3 Flash",
						"reasoning":     true,
						"contextWindow": 200000,
						"maxTokens":     65536,
					},
				},
			},
		},
	}
}

// auditWriteProjectRole writes raw bytes (preserving CRLF if given) to
// <WorkDir>/.micropi/agents/<filename>.
func auditWriteProjectRole(t *testing.T, env *TestEnv, filename, content string) string {
	t.Helper()
	dir := filepath.Join(env.WorkDir, ".micropi", "agents")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir agents dir: %v", err)
	}
	full := filepath.Join(dir, filename)
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write role %s: %v", full, err)
	}
	return full
}

// ============================================================================
// Lock-Free Concurrent Streaming LLM Server
// ============================================================================

// auditStreamStep emits one granular SSE chunk during streaming tool-call tests.
type auditStreamStep struct {
	DelayBefore       time.Duration
	OnBeforeStep      func(ctx context.Context)
	OnAfterStep       func(ctx context.Context)
	TextDelta         string
	ReasoningDelta    string
	IsToolDelta       bool
	ToolCallIndex     int
	ToolCallID        string
	ToolCallName      string
	ToolCallArgsDelta string
}

// auditTurn defines a single scripted response for auditLLMServer.
type auditTurn struct {
	StatusCode       int
	ErrorBody        string
	RetryAfter       string
	Text             string
	TextChunks       []string
	ReasoningChunks  []string
	ToolCalls        []MockToolCall
	StreamSteps      []auditStreamStep
	AbortAfterSteps  bool
	PauseBeforeAbort time.Duration
	FinishReason     string
	Delay            time.Duration
	Usage            *MockUsage
}

func auditTextTurn(text string) auditTurn {
	return auditTurn{
		TextChunks:   []string{text},
		FinishReason: "stop",
	}
}

func auditToolTurn(id, name string, args any) auditTurn {
	rawArgs := "{}"
	switch v := args.(type) {
	case string:
		rawArgs = v
	default:
		b, _ := json.Marshal(v)
		rawArgs = string(b)
	}
	return auditTurn{
		ToolCalls: []MockToolCall{{
			ID:        id,
			Name:      name,
			Arguments: rawArgs,
		}},
		FinishReason: "tool_calls",
	}
}

func auditToolsTurn(calls ...MockToolCall) auditTurn {
	return auditTurn{
		ToolCalls:    calls,
		FinishReason: "tool_calls",
	}
}

func auditErrorTurn(status int, msg string) auditTurn {
	if msg == "" {
		msg = fmt.Sprintf("mock error %d", status)
	}
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{"message": msg},
	})
	return auditTurn{
		StatusCode: status,
		ErrorBody:  string(body),
	}
}

// auditTurnQueue is a thread-safe scripted queue for per-route handlers.
type auditTurnQueue struct {
	mu       sync.Mutex
	turns    []auditTurn
	fallback auditTurn
}

func auditNewTurnQueue(fallback auditTurn, turns ...auditTurn) *auditTurnQueue {
	return &auditTurnQueue{
		turns:    append([]auditTurn(nil), turns...),
		fallback: fallback,
	}
}

func (q *auditTurnQueue) Next() auditTurn {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.turns) == 0 {
		return q.fallback
	}
	next := q.turns[0]
	q.turns = q.turns[1:]
	return next
}

func (q *auditTurnQueue) Push(turns ...auditTurn) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.turns = append(q.turns, turns...)
}

// auditFIFOProbe deterministically proves whether upi started a read-only tool
// mid-stream (before finish_reason or stream abort) by polling O_WRONLY|O_NONBLOCK
// on a POSIX FIFO while the SSE response stream is still open.
type auditFIFOProbe struct {
	Path             string
	StartedMidStream atomic.Bool

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func auditNewFIFOProbe(t *testing.T, dir, name string) *auditFIFOProbe {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", p, err)
	}
	probe := &auditFIFOProbe{
		Path: p,
		done: make(chan struct{}),
	}
	t.Cleanup(probe.Close)
	return probe
}

func (p *auditFIFOProbe) Close() {
	p.closeOnce.Do(func() {
		close(p.done)
	})
	p.wg.Wait()
}

// WaitMidStream waits up to timeout for a reader to open the FIFO while the
// SSE stream is still open. If a reader connects before timeout, it records
// StartedMidStream=true, writes earlyPayload, and closes the FIFO.
// If timeout expires without a mid-stream reader (Early Tool Start disabled)
// and latePayload is non-empty, it launches a background fallback writer so
// post-stream tool execution unblocks cleanly without deadlocking upi.
func (p *auditFIFOProbe) WaitMidStream(ctx context.Context, timeout time.Duration, earlyPayload, latePayload string) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f, err := os.OpenFile(p.Path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			p.StartedMidStream.Store(true)
			_, _ = f.WriteString(earlyPayload)
			_ = f.Close()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-p.done:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
	if latePayload == "" || ctx.Err() != nil {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			f, err := os.OpenFile(p.Path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				_, _ = f.WriteString(latePayload)
				_ = f.Close()
				return
			}
			select {
			case <-p.done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
}

// auditConcurrencyBarrier proves that at least target goroutines are inside
// Wait simultaneously (never tripped by sequential callers across timeouts).
type auditConcurrencyBarrier struct {
	mu       sync.Mutex
	target   int
	inFlight int
	opened   bool
	openCh   chan struct{}
}

func auditNewConcurrencyBarrier(target int) *auditConcurrencyBarrier {
	if target < 2 {
		target = 2
	}
	return &auditConcurrencyBarrier{
		target: target,
		openCh: make(chan struct{}),
	}
}

func (b *auditConcurrencyBarrier) Wait(ctx context.Context, timeout time.Duration) bool {
	b.mu.Lock()
	if b.opened {
		b.mu.Unlock()
		return true
	}
	b.inFlight++
	if b.inFlight >= b.target {
		b.opened = true
		close(b.openCh)
		b.inFlight--
		b.mu.Unlock()
		return true
	}
	b.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var ok bool
	select {
	case <-b.openCh:
		ok = true
	case <-ctx.Done():
		ok = false
	case <-timer.C:
		ok = false
	}

	b.mu.Lock()
	b.inFlight--
	if b.opened && ctx.Err() == nil {
		ok = true
	}
	b.mu.Unlock()
	return ok
}

func (b *auditConcurrencyBarrier) Proved() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.opened
}

// auditLLMServer is a lock-free concurrent OpenAI-compatible SSE mock server.
// Unlike harness.go's MockLLM, it never holds a mutex while executing the user
// handler, allowing parallel subagent barriers and targeted error injection.
type auditLLMServer struct {
	Server *httptest.Server

	mu        sync.Mutex
	requests  []CapturedRequest
	handler   func(ctx context.Context, req CapturedRequest, seq int) auditTurn
	seq       int
	models    []MockModel
	closeOnce sync.Once
	closeCh   chan struct{}
}

func auditNewLLMServer(t *testing.T, handler func(req CapturedRequest, seq int) auditTurn) *auditLLMServer {
	t.Helper()
	var wrapped func(ctx context.Context, req CapturedRequest, seq int) auditTurn
	if handler != nil {
		wrapped = func(_ context.Context, req CapturedRequest, seq int) auditTurn {
			return handler(req, seq)
		}
	}
	return auditNewLLMServerCtx(t, wrapped)
}

func auditNewLLMServerCtx(t *testing.T, handler func(ctx context.Context, req CapturedRequest, seq int) auditTurn) *auditLLMServer {
	t.Helper()
	s := &auditLLMServer{
		handler: handler,
		closeCh: make(chan struct{}),
		models: []MockModel{
			{ID: "mock-coder", Object: "model", OwnedBy: "mock", ContextWindow: 128000, MaxTokens: 16384},
			{ID: "glm-5.3", Object: "model", OwnedBy: "melious", ContextWindow: 200000, MaxTokens: 65536},
			{ID: "glm-5.3-flash", Object: "model", OwnedBy: "melious", ContextWindow: 200000, MaxTokens: 65536},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/v1/models", s.handleModels)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *auditLLMServer) Close() {
	s.closeOnce.Do(func() {
		close(s.closeCh)
		if s.Server != nil {
			s.Server.Close()
		}
	})
}

func (s *auditLLMServer) BaseURL() string {
	return s.Server.URL + "/v1"
}

func (s *auditLLMServer) SetHandler(fn func(req CapturedRequest, seq int) auditTurn) {
	var wrapped func(ctx context.Context, req CapturedRequest, seq int) auditTurn
	if fn != nil {
		wrapped = func(_ context.Context, req CapturedRequest, seq int) auditTurn {
			return fn(req, seq)
		}
	}
	s.SetHandlerCtx(wrapped)
}

func (s *auditLLMServer) SetHandlerCtx(fn func(ctx context.Context, req CapturedRequest, seq int) auditTurn) {
	s.mu.Lock()
	s.handler = fn
	s.mu.Unlock()
}

func (s *auditLLMServer) Requests() []CapturedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CapturedRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func auditAttachLLM(t *testing.T, env *TestEnv, srv *auditLLMServer, contextWindow int) {
	t.Helper()
	env.Env["OPENAI_BASE_URL"] = srv.BaseURL()
	auditWriteModels(t, env, auditDefaultModelsConfig(srv.BaseURL(), contextWindow))
}

func (s *auditLLMServer) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	models := append([]MockModel(nil), s.models...)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   models,
	})
}

func (s *auditLLMServer) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	var parsed struct {
		Model           string            `json:"model"`
		Messages        []ChatMessage     `json:"messages"`
		Tools           []json.RawMessage `json:"tools"`
		ReasoningEffort string            `json:"reasoning_effort"`
		MaxTokens       int               `json:"max_tokens"`
		Stream          bool              `json:"stream"`
	}
	_ = json.Unmarshal(rawBody, &parsed)

	var sysBuilder strings.Builder
	for _, msg := range parsed.Messages {
		if msg.Role == "system" || msg.Role == "developer" {
			if sysBuilder.Len() > 0 {
				sysBuilder.WriteString("\n")
			}
			sysBuilder.WriteString(msg.ContentText())
		}
	}

	var toolNames []string
	for _, rawTool := range parsed.Tools {
		var td struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
			Name string `json:"name"`
		}
		if json.Unmarshal(rawTool, &td) == nil {
			if td.Function.Name != "" {
				toolNames = append(toolNames, td.Function.Name)
			} else if td.Name != "" {
				toolNames = append(toolNames, td.Name)
			}
		}
	}

	capReq := CapturedRequest{
		Method:          r.Method,
		Path:            r.URL.Path,
		RawQuery:        r.URL.RawQuery,
		Headers:         r.Header.Clone(),
		Body:            string(rawBody),
		Model:           parsed.Model,
		Messages:        parsed.Messages,
		Tools:           parsed.Tools,
		ToolNames:       toolNames,
		SystemPrompt:    sysBuilder.String(),
		ReasoningEffort: parsed.ReasoningEffort,
		MaxTokens:       parsed.MaxTokens,
		Stream:          parsed.Stream,
	}

	s.mu.Lock()
	s.requests = append(s.requests, capReq)
	seq := s.seq
	s.seq++
	fn := s.handler
	s.mu.Unlock()

	reqCtx, cancelReq := context.WithCancel(r.Context())
	defer cancelReq()
	go func() {
		select {
		case <-s.closeCh:
			cancelReq()
		case <-reqCtx.Done():
		}
	}()

	var turn auditTurn
	if fn != nil {
		turn = fn(reqCtx, capReq, seq)
	} else {
		turn = auditTextTurn("ok")
	}
	if reqCtx.Err() != nil {
		return
	}

	if turn.Delay > 0 {
		select {
		case <-time.After(turn.Delay):
		case <-reqCtx.Done():
			return
		}
	}

	if turn.StatusCode >= 400 {
		if turn.RetryAfter != "" {
			w.Header().Set("Retry-After", turn.RetryAfter)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(turn.StatusCode)
		body := turn.ErrorBody
		if body == "" {
			body = fmt.Sprintf(`{"error":{"message":"mock error %d"}}`, turn.StatusCode)
		}
		_, _ = io.WriteString(w, body)
		return
	}

	textChunks := turn.TextChunks
	if turn.Text != "" && len(textChunks) == 0 {
		textChunks = []string{turn.Text}
	}

	finishReason := turn.FinishReason
	if finishReason == "" {
		hasTools := len(turn.ToolCalls) > 0
		for _, st := range turn.StreamSteps {
			if st.IsToolDelta {
				hasTools = true
				break
			}
		}
		if hasTools {
			finishReason = "tool_calls"
		} else {
			finishReason = "stop"
		}
	}

	modelName := parsed.Model
	if modelName == "" {
		modelName = "mock-coder"
	}

	if !parsed.Stream {
		w.Header().Set("Content-Type", "application/json")
		msg := map[string]any{
			"role":    "assistant",
			"content": strings.Join(textChunks, ""),
		}
		if len(turn.ReasoningChunks) > 0 {
			msg["reasoning_content"] = strings.Join(turn.ReasoningChunks, "")
		}
		if len(turn.ToolCalls) > 0 {
			tcs := make([]map[string]any, 0, len(turn.ToolCalls))
			for _, tc := range turn.ToolCalls {
				tcs = append(tcs, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}
			msg["tool_calls"] = tcs
		}
		resp := map[string]any{
			"id":      fmt.Sprintf("chatcmpl-audit-%d", seq),
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   modelName,
			"choices": []map[string]any{
				{
					"index":         0,
					"message":       msg,
					"finish_reason": finishReason,
				},
			},
		}
		if turn.Usage != nil {
			resp["usage"] = turn.Usage
		}
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)

	writeChunk := func(payload map[string]any) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	chunkID := fmt.Sprintf("chatcmpl-audit-%d", seq)
	created := time.Now().Unix()

	writeChunk(map[string]any{
		"id":      chunkID,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   modelName,
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         map[string]any{"role": "assistant"},
				"finish_reason": nil,
			},
		},
	})

	if len(turn.StreamSteps) > 0 {
		for _, step := range turn.StreamSteps {
			if step.DelayBefore > 0 {
				select {
				case <-time.After(step.DelayBefore):
				case <-reqCtx.Done():
					return
				}
			}
			if step.OnBeforeStep != nil {
				step.OnBeforeStep(reqCtx)
				if reqCtx.Err() != nil {
					return
				}
			}
			delta := map[string]any{}
			if step.ReasoningDelta != "" {
				delta["reasoning_content"] = step.ReasoningDelta
			}
			if step.TextDelta != "" {
				delta["content"] = step.TextDelta
			}
			if step.IsToolDelta {
				fnObj := map[string]any{}
				if step.ToolCallName != "" {
					fnObj["name"] = step.ToolCallName
				}
				if step.ToolCallArgsDelta != "" {
					fnObj["arguments"] = step.ToolCallArgsDelta
				}
				tcObj := map[string]any{
					"index":    step.ToolCallIndex,
					"function": fnObj,
				}
				if step.ToolCallID != "" {
					tcObj["id"] = step.ToolCallID
					tcObj["type"] = "function"
				}
				delta["tool_calls"] = []map[string]any{tcObj}
			}
			writeChunk(map[string]any{
				"id":      chunkID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   modelName,
				"choices": []map[string]any{
					{
						"index":         0,
						"delta":         delta,
						"finish_reason": nil,
					},
				},
			})
			if step.OnAfterStep != nil {
				step.OnAfterStep(reqCtx)
				if reqCtx.Err() != nil {
					return
				}
			}
		}
		if turn.AbortAfterSteps {
			if turn.PauseBeforeAbort > 0 {
				select {
				case <-time.After(turn.PauseBeforeAbort):
				case <-reqCtx.Done():
					return
				}
			}
			// Abruptly sever the HTTP stream to simulate a mid-stream provider abort
			// after speculative early tools may have started executing.
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, hErr := hj.Hijack(); hErr == nil {
					_ = conn.Close()
					return
				}
			}
			return
		}
	} else {
		for _, rc := range turn.ReasoningChunks {
			writeChunk(map[string]any{
				"id":      chunkID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   modelName,
				"choices": []map[string]any{
					{
						"index":         0,
						"delta":         map[string]any{"reasoning_content": rc},
						"finish_reason": nil,
					},
				},
			})
		}
		for _, tc := range textChunks {
			writeChunk(map[string]any{
				"id":      chunkID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   modelName,
				"choices": []map[string]any{
					{
						"index":         0,
						"delta":         map[string]any{"content": tc},
						"finish_reason": nil,
					},
				},
			})
		}
		for idx, call := range turn.ToolCalls {
			writeChunk(map[string]any{
				"id":      chunkID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   modelName,
				"choices": []map[string]any{
					{
						"index": 0,
						"delta": map[string]any{
							"tool_calls": []map[string]any{
								{
									"index": idx,
									"id":    call.ID,
									"type":  "function",
									"function": map[string]any{
										"name":      call.Name,
										"arguments": call.Arguments,
									},
								},
							},
						},
						"finish_reason": nil,
					},
				},
			})
		}
	}

	finalChunk := map[string]any{
		"id":      chunkID,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   modelName,
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": finishReason,
			},
		},
	}
	if turn.Usage != nil {
		finalChunk["usage"] = turn.Usage
	}
	writeChunk(finalChunk)

	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// ============================================================================
// Interactive RPC Session Driver (with UI responder + stderr capture)
// ============================================================================

type auditRPCSession struct {
	cmd       *exec.Cmd
	stdinMu   sync.Mutex
	stdin     io.WriteCloser
	events    chan JSONEvent
	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer
	cancel    context.CancelFunc
	done      chan error
	closeOnce sync.Once
	closeErr  error
}

// auditStartRPC launches `upi --mode rpc` with HasUI()==true, capturing stdout
// JSONL events and stderr.
func auditStartRPC(t *testing.T, env *TestEnv, args ...string) *auditRPCSession {
	t.Helper()
	bin := ResolveUPIBinary(t)
	fullArgs := append([]string{"--mode", "rpc"}, args...)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin, fullArgs...)
	cmd.Dir = env.WorkDir
	cmd.Env = env.ChildEnv()

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatalf("stdout pipe: %v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		t.Fatalf("stderr pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start rpc: %v", err)
	}

	sess := &auditRPCSession{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan JSONEvent, 512),
		cancel: cancel,
		done:   make(chan error, 1),
	}

	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil {
				typ, _ := m["type"].(string)
				sess.events <- JSONEvent{Raw: line, Type: typ, Data: m}
			}
		}
		close(sess.events)
	}()

	go func() {
		buf := make([]byte, 4096)
		for {
			n, rErr := stderr.Read(buf)
			if n > 0 {
				sess.stderrMu.Lock()
				_, _ = sess.stderrBuf.Write(buf[:n])
				sess.stderrMu.Unlock()
			}
			if rErr != nil {
				return
			}
		}
	}()

	go func() {
		sess.done <- cmd.Wait()
	}()

	t.Cleanup(func() {
		_ = sess.Close()
	})
	return sess
}

func (s *auditRPCSession) Send(cmd map[string]any) error {
	b, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	s.stdinMu.Lock()
	defer s.stdinMu.Unlock()
	_, err = fmt.Fprintf(s.stdin, "%s\n", b)
	return err
}

func (s *auditRPCSession) Prompt(msg string) error {
	return s.Send(map[string]any{"type": "prompt", "message": msg})
}

func (s *auditRPCSession) PromptFollowUp(msg string) error {
	return s.Send(map[string]any{
		"type":              "prompt",
		"message":           msg,
		"streamingBehavior": "followUp",
	})
}

func (s *auditRPCSession) Abort() error {
	return s.Send(map[string]any{"type": "abort"})
}

func (s *auditRPCSession) Compact() error {
	return s.Send(map[string]any{"type": "compact"})
}

func (s *auditRPCSession) RespondUI(id string, resp map[string]any) error {
	payload := map[string]any{
		"type": "extension_ui_response",
		"id":   id,
	}
	for k, v := range resp {
		payload[k] = v
	}
	return s.Send(payload)
}

func (s *auditRPCSession) ReadEvent(timeout time.Duration) (JSONEvent, error) {
	select {
	case ev, ok := <-s.events:
		if !ok {
			return JSONEvent{}, io.EOF
		}
		return ev, nil
	case <-time.After(timeout):
		return JSONEvent{}, fmt.Errorf("timed out waiting for RPC event after %s", timeout)
	}
}

func auditIsBlockingUIMethod(method string) bool {
	switch method {
	case "select", "confirm", "input", "editor":
		return true
	default:
		return false
	}
}

// DriveUntilSettled drains RPC events until one `agent_settled` arrives,
// invoking onUI for any blocking `extension_ui_request` dialog.
func (s *auditRPCSession) DriveUntilSettled(timeout time.Duration, onUI func(ev JSONEvent) map[string]any) ([]JSONEvent, error) {
	return s.DriveNSettles(1, timeout, onUI)
}

// DriveNSettles drains RPC events until n `agent_settled` events have arrived,
// responding automatically to any blocking `extension_ui_request` dialog.
func (s *auditRPCSession) DriveNSettles(n int, timeout time.Duration, onUI func(ev JSONEvent) map[string]any) ([]JSONEvent, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var collected []JSONEvent
	settled := 0
	for settled < n {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return collected, io.EOF
			}
			collected = append(collected, ev)
			if ev.Type == "extension_ui_request" {
				method, _ := ev.Data["method"].(string)
				id, _ := ev.Data["id"].(string)
				if auditIsBlockingUIMethod(method) && id != "" {
					var reply map[string]any
					if onUI != nil {
						reply = onUI(ev)
					}
					if reply == nil {
						reply = map[string]any{"cancelled": true}
					}
					if err := s.RespondUI(id, reply); err != nil {
						return collected, fmt.Errorf("respond ui %s: %w", id, err)
					}
				}
			}
			if ev.Type == "agent_settled" {
				settled++
			}
		case <-timer.C:
			return collected, fmt.Errorf("timed out after %s waiting for %d agent_settled events (got %d); stderr:\n%s",
				timeout, n, settled, s.Stderr())
		}
	}
	return collected, nil
}

// WaitForCommandResponse drains RPC events until a `response` event for
// command (e.g. "prompt") arrives, avoiding fragile fixed sleeps after
// non-LLM slash commands such as `/plan exit`, `/teamwork stop`, or `/deep on`.
func (s *auditRPCSession) WaitForCommandResponse(command string, timeout time.Duration) (JSONEvent, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return JSONEvent{}, io.EOF
			}
			if ev.Type == "response" {
				cmd, _ := ev.Data["command"].(string)
				if command == "" || cmd == command {
					return ev, nil
				}
			}
		case <-timer.C:
			return JSONEvent{}, fmt.Errorf("timed out after %s waiting for RPC %q response; stderr:\n%s",
				timeout, command, s.Stderr())
		}
	}
}

// DrainFor collects RPC events for duration d while still responding to blocking
// UI dialogs if onUI is non-nil.
func (s *auditRPCSession) DrainFor(d time.Duration, onUI func(ev JSONEvent) map[string]any) []JSONEvent {
	timer := time.NewTimer(d)
	defer timer.Stop()
	var collected []JSONEvent
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return collected
			}
			collected = append(collected, ev)
			if ev.Type == "extension_ui_request" {
				method, _ := ev.Data["method"].(string)
				id, _ := ev.Data["id"].(string)
				if auditIsBlockingUIMethod(method) && id != "" && onUI != nil {
					if reply := onUI(ev); reply != nil {
						_ = s.RespondUI(id, reply)
					}
				}
			}
		case <-timer.C:
			return collected
		}
	}
}

func (s *auditRPCSession) Stderr() string {
	s.stderrMu.Lock()
	defer s.stderrMu.Unlock()
	return s.stderrBuf.String()
}

func (s *auditRPCSession) Close() error {
	s.closeOnce.Do(func() {
		s.stdinMu.Lock()
		_ = s.stdin.Close()
		s.stdinMu.Unlock()
		select {
		case err := <-s.done:
			s.cancel()
			s.closeErr = err
			return
		case <-time.After(1 * time.Second):
		}
		s.cancel()
		select {
		case err := <-s.done:
			s.closeErr = err
		case <-time.After(3 * time.Second):
			if s.cmd.Process != nil {
				_ = s.cmd.Process.Kill()
			}
			s.closeErr = <-s.done
		}
	})
	return s.closeErr
}

// auditUISelectOption returns a select UI response choosing the first option
// containing substr (case-insensitive), or options[0] if substr is empty.
func auditUISelectOption(ev JSONEvent, substr string) map[string]any {
	rawOpts, _ := ev.Data["options"].([]any)
	lowerSub := strings.ToLower(substr)
	for _, raw := range rawOpts {
		opt, ok := raw.(string)
		if !ok {
			continue
		}
		if lowerSub == "" || strings.Contains(strings.ToLower(opt), lowerSub) {
			return map[string]any{"value": opt}
		}
	}
	if len(rawOpts) > 0 {
		if first, ok := rawOpts[0].(string); ok {
			return map[string]any{"value": first}
		}
	}
	return map[string]any{"cancelled": true}
}

// ============================================================================
// Hardened Fake SSH Fixture
// ============================================================================

type auditFakeSSHOpts struct {
	FakeHome     string
	StderrBanner string
	PIDLogPath   string
}

type auditFakeSSH struct {
	BinPath     string
	ArgvLogPath string
	RawLogPath  string
	FakeHome    string
}

// auditShellQuote single-quotes s for POSIX sh/bash so backticks, dollar signs,
// and backslashes are preserved literally without expansion.
func auditShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// auditInstallFakeSSH replaces PI_SSH_COMMAND with a hardened fake SSH wrapper
// that supports -O check/exit, -- host separation, FAKE_SSH_HOME tilde expansion
// via HOME + cd "$HOME", optional stderr banner injection, stdin pass-through,
// and exact per-invocation argv recording.
func auditInstallFakeSSH(t *testing.T, env *TestEnv, opts auditFakeSSHOpts) *auditFakeSSH {
	t.Helper()
	fakeHome := opts.FakeHome
	if fakeHome == "" {
		fakeHome = env.RemoteDir
	}
	if err := os.MkdirAll(fakeHome, 0o755); err != nil {
		t.Fatalf("mkdir fakeHome: %v", err)
	}
	dir := filepath.Join(env.FakeSSHDir, "audit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir fake ssh audit dir: %v", err)
	}
	binPath := filepath.Join(dir, "ssh")
	argvLog := filepath.Join(dir, "argv.bin")
	rawLog := filepath.Join(dir, "ssh.log")

	script := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
ARGV_LOG=%s
RAW_LOG=%s
FAKE_HOME=%s
STDERR_BANNER=%s
PID_LOG=%s

# Record raw line and NUL-delimited exact argv terminated by ASCII RS (0x1e).
printf '%%s\n' "$*" >> "$RAW_LOG"
for a in "$@"; do
  printf '%%s\0' "$a" >> "$ARGV_LOG"
done
printf '\036' >> "$ARGV_LOG"

# Parse ssh flags, stopping option parsing at --.
CMD_ARGS=()
SKIP_NEXT=0
PREV_OPT=""
FOUND_HOST=0
END_OPTS=0
IS_CTL_OP=0
for arg in "$@"; do
  if [ "$SKIP_NEXT" = "1" ]; then
    if [ "$PREV_OPT" = "-O" ]; then
      if [ "$arg" = "check" ] || [ "$arg" = "exit" ]; then
        IS_CTL_OP=1
      fi
    fi
    SKIP_NEXT=0
    PREV_OPT=""
    continue
  fi
  if [ "$FOUND_HOST" = "1" ]; then
    CMD_ARGS+=("$arg")
    continue
  fi
  if [ "$END_OPTS" = "1" ]; then
    FOUND_HOST=1
    continue
  fi
  if [ "$arg" = "--" ]; then
    END_OPTS=1
    continue
  fi
  case "$arg" in
    -Ocheck|-Oexit)
      IS_CTL_OP=1
      ;;
    -O|-o|-S|-p|-i|-l|-F|-J|-W|-L|-R|-D|-b|-c|-e|-m|-w)
      SKIP_NEXT=1
      PREV_OPT="$arg"
      ;;
    -*)
      ;;
    *)
      FOUND_HOST=1
      ;;
  esac
done

if [ "$IS_CTL_OP" = "1" ]; then
  exit 0
fi
if [ "${#CMD_ARGS[@]}" -eq 0 ]; then
  exit 0
fi

export HOME="$FAKE_HOME"
cd "$HOME"

if [ -n "$STDERR_BANNER" ]; then
  printf '%%s\n' "$STDERR_BANNER" >&2
fi
if [ -n "$PID_LOG" ]; then
  printf '%%s\n' "$$" >> "$PID_LOG"
fi

if [ "${#CMD_ARGS[@]}" -eq 1 ]; then
  exec bash -c "${CMD_ARGS[0]}"
else
  exec bash -c "${CMD_ARGS[*]}"
fi
`, auditShellQuote(argvLog), auditShellQuote(rawLog), auditShellQuote(fakeHome), auditShellQuote(opts.StderrBanner), auditShellQuote(opts.PIDLogPath))

	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write audit fake ssh: %v", err)
	}
	env.Env["PI_SSH_COMMAND"] = binPath
	return &auditFakeSSH{
		BinPath:     binPath,
		ArgvLogPath: argvLog,
		RawLogPath:  rawLog,
		FakeHome:    fakeHome,
	}
}

func (f *auditFakeSSH) Invocations(t *testing.T) [][]string {
	t.Helper()
	raw, err := os.ReadFile(f.ArgvLogPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read ssh argv log: %v", err)
	}
	var out [][]string
	for _, rec := range bytes.Split(raw, []byte{0x1e}) {
		if len(rec) == 0 {
			continue
		}
		parts := bytes.Split(rec, []byte{0x00})
		var argv []string
		for _, p := range parts {
			if len(p) == 0 && len(argv) == len(parts)-1 {
				continue
			}
			argv = append(argv, string(p))
		}
		if len(argv) > 0 {
			out = append(out, argv)
		}
	}
	return out
}

func (f *auditFakeSSH) RawLog(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(f.RawLogPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read ssh raw log: %v", err)
	}
	return string(raw)
}

// ============================================================================
// Hermetic PATH Shims
// ============================================================================

// auditResolveHostBinary locates a real host executable for name while skipping
// version-manager shim directories (such as pyenv/asdf/nvm shims) whose wrapper
// scripts require helper utilities absent from a minimal isolated PATH.
func auditResolveHostBinary(name string) (string, error) {
	isShimDir := func(dir string) bool {
		low := strings.ToLower(filepath.Clean(dir))
		return strings.Contains(low, "/shims") || strings.Contains(low, "pyenv")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || isShimDir(dir) {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	for _, fallbackDir := range []string{"/usr/bin", "/bin", "/usr/local/bin"} {
		candidate := filepath.Join(fallbackDir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return exec.LookPath(name)
}

// auditMakeIsolatedBinDir constructs a temp bin directory containing symlinks
// to allowRealTools resolved from the host PATH plus custom executable shims.
// Tools omitted from both lists (such as `ty`) will not exist on PATH.
func auditMakeIsolatedBinDir(t *testing.T, allowRealTools []string, shims map[string]string) string {
	t.Helper()
	binDir := t.TempDir()
	for _, name := range allowRealTools {
		if _, hasShim := shims[name]; hasShim {
			continue
		}
		resolved, err := auditResolveHostBinary(name)
		if err != nil {
			continue
		}
		dst := filepath.Join(binDir, name)
		if err := os.Symlink(resolved, dst); err != nil {
			t.Fatalf("symlink %s -> %s: %v", dst, resolved, err)
		}
	}
	for name, content := range shims {
		dst := filepath.Join(binDir, name)
		if err := os.WriteFile(dst, []byte(content), 0o755); err != nil {
			t.Fatalf("write shim %s: %v", dst, err)
		}
	}
	return binDir
}

// auditRuffShim creates a deterministic `ruff` shell shim for testing
// pythonChecker's ruff invocation when `ty` is absent from PATH.
func auditRuffShim(triggerSubstr, diagCode, diagMsg string) string {
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
TARGET=""
for arg in "$@"; do
  TARGET="$arg"
done
if [ -n "$TARGET" ] && [ -f "$TARGET" ] && grep -qF -- %s "$TARGET"; then
  printf '%%s:1:1: %%s %%s\n' "$TARGET" %s %s
  exit 1
fi
exit 0
`, auditShellQuote(triggerSubstr), auditShellQuote(diagCode), auditShellQuote(diagMsg))
}

// auditBSDSedShim creates a Linux-compatible wrapper around GNU sed that
// accepts macOS BSD `sed -i ”` (empty backup extension as separate argument)
// so bash_file_writes.go BSD syntax can be exercised end-to-end on Linux.
func auditBSDSedShim(t *testing.T) string {
	t.Helper()
	realSed, err := exec.LookPath("sed")
	if err != nil {
		t.Fatalf("locate host sed: %v", err)
	}
	return fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
REAL_SED=%s
ARGS=()
SKIP_EMPTY=0
for arg in "$@"; do
  if [ "$SKIP_EMPTY" = "1" ]; then
    SKIP_EMPTY=0
    if [ "$arg" = "" ]; then
      continue
    fi
    ARGS+=("$arg")
    continue
  fi
  if [ "$arg" = "-i" ]; then
    ARGS+=("-i")
    SKIP_EMPTY=1
    continue
  fi
  ARGS+=("$arg")
done
exec "$REAL_SED" "${ARGS[@]}"
`, auditShellQuote(realSed))
}

// ============================================================================
// Git & Worktree Helpers
// ============================================================================

func auditGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func auditGitCommitAll(t *testing.T, dir, msg string) {
	t.Helper()
	auditGit(t, dir, "add", "-A")
	auditGit(t, dir, "commit", "--allow-empty", "-m", msg)
}

func auditGitStatusPorcelain(t *testing.T, dir string) string {
	t.Helper()
	return auditGit(t, dir, "status", "--porcelain")
}

func auditGitBranches(t *testing.T, dir string) []string {
	t.Helper()
	raw := auditGit(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	if raw == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func auditGitWorktrees(t *testing.T, dir string) []string {
	t.Helper()
	raw := auditGit(t, dir, "worktree", "list", "--porcelain")
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "worktree ") {
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "worktree ")))
		}
	}
	return out
}

func auditGitPath(t *testing.T, dir, rel string) string {
	t.Helper()
	p := auditGit(t, dir, "rev-parse", "--git-path", rel)
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// ============================================================================
// Event & Request Assertion Helpers
// ============================================================================

// auditAssertPairedToolEvents verifies that every tool_execution_start event
// has a matching tool_execution_end event for the same toolCallId (guarding P0.1).
func auditAssertPairedToolEvents(t *testing.T, events []JSONEvent) {
	t.Helper()
	starts := map[string]string{}
	ends := map[string]string{}
	for _, ev := range events {
		switch ev.Type {
		case "tool_execution_start":
			id, _ := ev.Data["toolCallId"].(string)
			name, _ := ev.Data["toolName"].(string)
			if id != "" {
				starts[id] = name
			}
		case "tool_execution_end":
			id, _ := ev.Data["toolCallId"].(string)
			name, _ := ev.Data["toolName"].(string)
			if id != "" {
				ends[id] = name
			}
		}
	}
	if len(starts) == 0 {
		t.Fatalf("expected at least one tool_execution_start event, got 0")
	}
	for id, name := range starts {
		endName, ok := ends[id]
		if !ok {
			t.Fatalf("missing matching tool_execution_end for toolCallId=%q (%s); starts=%v ends=%v", id, name, starts, ends)
		}
		if name != "" && endName != "" && name != endName {
			t.Fatalf("tool_execution_end toolName mismatch for %q: start=%q end=%q", id, name, endName)
		}
	}
	for id, name := range ends {
		if _, ok := starts[id]; !ok {
			t.Fatalf("unexpected tool_execution_end without start for toolCallId=%q (%s)", id, name)
		}
	}
}

func auditAssertHasTools(t *testing.T, req CapturedRequest, want ...string) {
	t.Helper()
	for _, name := range want {
		if !hasToolName(req, name) {
			t.Fatalf("expected LLM request to declare tool %q; got tools=%v", name, req.ToolNames)
		}
	}
}

func auditAssertLacksTools(t *testing.T, req CapturedRequest, forbid ...string) {
	t.Helper()
	for _, name := range forbid {
		if hasToolName(req, name) {
			t.Fatalf("expected LLM request NOT to declare tool %q; got tools=%v", name, req.ToolNames)
		}
	}
}

func auditFindRequests(reqs []CapturedRequest, pred func(CapturedRequest) bool) []CapturedRequest {
	var out []CapturedRequest
	for _, r := range reqs {
		if pred(r) {
			out = append(out, r)
		}
	}
	return out
}

func auditEventsRaw(events []JSONEvent) string {
	var b strings.Builder
	for _, ev := range events {
		b.WriteString(ev.Raw)
		b.WriteByte('\n')
	}
	return b.String()
}

// auditIsCompactionRequest identifies both cached-prefix compaction requests
// (CompactOnCachedPrefix, which retain req.ToolNames to preserve the prompt
// cache prefix) and standalone compaction requests (Compact) by inspecting the
// final user message for the harness's exact compaction prompt templates.
func auditIsCompactionRequest(req CapturedRequest) bool {
	if len(req.Messages) == 0 {
		return false
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "user" {
		return false
	}
	lastLower := strings.ToLower(last.ContentText())
	return strings.Contains(lastLower, "the conversation above is being compacted to free context") ||
		strings.Contains(lastLower, "the messages above are a conversation to summarize") ||
		strings.Contains(lastLower, "the messages above are new conversation messages to incorporate into the existing summary") ||
		strings.Contains(lastLower, "create a structured context checkpoint summary") ||
		strings.Contains(lastLower, "create a concise checkpoint of the user's request")
}

// auditLastToolResult returns only the final tool-result message in req so
// assertions never accidentally match earlier tool results (e.g. o_spawn's
// transcriptPath containing the Go test name).
func auditLastToolResult(req CapturedRequest) string {
	msgs := toolResultMessages(req)
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1]
}

// auditAssertBlockedByReadOnlyGuard verifies a tool call failed specifically
// due to a workflow/subagent read-only guard rather than a shell runtime error
// (exit 127 command not found, non-zero exit code) or Linux-only powershell
// unavailability ("The powershell tool is only available on Windows.").
func auditAssertBlockedByReadOnlyGuard(t *testing.T, label, out string, isErr, found bool) {
	t.Helper()
	if !found {
		t.Fatalf("missing tool_execution_end for blocked vector %s", label)
	}
	if !isErr {
		t.Fatalf("vector %s MUST be blocked by read-only guard, but succeeded with output: %q", label, out)
	}
	low := strings.ToLower(out)
	for _, runtimeErr := range []string{
		"command not found",
		"command exited with code",
		"only available on windows",
		"no powershell executable found",
		"unknown tool",
	} {
		if strings.Contains(low, runtimeErr) {
			t.Fatalf("vector %s failed with runtime error (%q) instead of read-only guard block:\n%s", label, runtimeErr, out)
		}
	}
	if !strings.Contains(low, "blocked") &&
		!strings.Contains(low, "read-only") &&
		!strings.Contains(low, "not allowed") &&
		!strings.Contains(low, "cannot") &&
		!strings.Contains(low, "disabled") {
		t.Fatalf("vector %s error output did not contain a read-only guard block reason:\n%s", label, out)
	}
}

// auditIsSubagentRequest reports whether req came from a subagent matching
// roleSubstr (checks the injected "Subagent runtime identity:" block).
func auditIsSubagentRequest(req CapturedRequest, typeName string) bool {
	if !strings.Contains(req.SystemPrompt, "Subagent runtime identity:") {
		return false
	}
	if typeName == "" {
		return true
	}
	return strings.Contains(strings.ToLower(req.SystemPrompt), "(type: "+strings.ToLower(typeName)+")")
}

// auditToolResultForID finds the tool_execution_end event for toolCallID and
// returns its text content, isError flag, and whether it was found.
func auditToolResultForID(events []JSONEvent, toolCallID string) (text string, isError bool, found bool) {
	for _, ev := range events {
		if ev.Type != "tool_execution_end" {
			continue
		}
		id, _ := ev.Data["toolCallId"].(string)
		if id != toolCallID {
			continue
		}
		isErr, _ := ev.Data["isError"].(bool)
		var sb strings.Builder
		if resMap, ok := ev.Data["result"].(map[string]any); ok {
			if content, ok := resMap["content"].([]any); ok {
				for _, item := range content {
					if m, ok := item.(map[string]any); ok {
						if txt, ok := m["text"].(string); ok {
							sb.WriteString(txt)
						}
					}
				}
			}
		}
		return sb.String(), isErr, true
	}
	return "", false, false
}

// auditExtractSubagentIDs extracts subagent IDs ("sub1", "sub2", ...) from
// JSON payloads embedded in invoke_subagent tool results, preserving order.
func auditExtractSubagentIDs(toolOutputs []string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, out := range toolOutputs {
		start := strings.IndexByte(out, '[')
		if start < 0 {
			continue
		}
		var items []struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(out[start:]), &items) == nil {
			for _, it := range items {
				if strings.HasPrefix(it.ID, "sub") && !seen[it.ID] {
					seen[it.ID] = true
					ids = append(ids, it.ID)
				}
			}
		}
	}
	return ids
}

// auditMessagesAfterSubstring returns the concatenated text of messages in req
// starting at the last message containing marker (exclusive of earlier history),
// so post-exit assertions do not falsely match earlier workflow turns.
func auditMessagesAfterSubstring(req CapturedRequest, marker string) string {
	idx := -1
	for i, msg := range req.Messages {
		if strings.Contains(msg.ContentText(), marker) {
			idx = i
		}
	}
	if idx < 0 {
		return ""
	}
	var b strings.Builder
	for i := idx; i < len(req.Messages); i++ {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(req.Messages[i].ContentText())
	}
	return b.String()
}

// auditWaitForCondition polls cond until true or timeout expires.
func auditWaitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}
