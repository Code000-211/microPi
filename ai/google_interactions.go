package ai

// µPi: ports packages/ai/src/api/google-interactions.ts (earendil-works/pi#12614).
//
// Google Interactions API on the Google AI Ultra plan:
// POST <baseUrl>/interactions:createPerUserQuota with OAuth Bearer token in Authorization header.
// Stateless use only: every request sends store: false and the full conversation as typed steps
// (user_input, thought, function_call, function_result, model_output). The response is an SSE
// stream of step events (step.start, step.delta, step.stop) closed by interaction.completed.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	googleInteractionsDefaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	googleInteractionsSkipSignature  = "skip_thought_signature_validator"
)

// GoogleInteractionsConfig configures a google-interactions API provider.
type GoogleInteractionsConfig struct {
	BaseURL          string
	APIKey           string
	Model            string
	ProviderID       string
	ExtraHeaders     map[string]string
	ThinkingLevelMap ThinkingLevelMap
	ModelMetadata    *Model
	HTTPClient       *http.Client
}

type googleInteractionsProvider struct {
	cfg    GoogleInteractionsConfig
	client *http.Client
}

// NewGoogleInteractionsProvider builds a Provider for the google-interactions API.
func NewGoogleInteractionsProvider(cfg GoogleInteractionsConfig) Provider {
	if cfg.BaseURL == "" {
		cfg.BaseURL = googleInteractionsDefaultBaseURL
	}
	if cfg.ProviderID == "" {
		cfg.ProviderID = string(KnownProviderGoogleAIUltra)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = streamingHTTPClientNoRetry()
	}
	return &googleInteractionsProvider{cfg: cfg, client: client}
}

func (p *googleInteractionsProvider) ID() string   { return p.cfg.ProviderID }
func (p *googleInteractionsProvider) Close() error { return nil }

func (p *googleInteractionsProvider) effectiveModel() *Model {
	if p.cfg.ModelMetadata != nil {
		cp := *p.cfg.ModelMetadata
		if cp.ProviderMeta.API == "" {
			cp.ProviderMeta.API = APIGoogleInteractions
		}
		if cp.ProviderMeta.ProviderID == "" {
			cp.ProviderMeta.ProviderID = p.cfg.ProviderID
		}
		if cp.ID == "" {
			cp.ID = p.cfg.Model
		}
		return &cp
	}
	return &Model{
		ID:               p.cfg.Model,
		ThinkingLevelMap: p.cfg.ThinkingLevelMap,
		Capabilities:     ModelCapabilities{MaxThinking: ThinkingLevelHigh},
		ProviderMeta: ProviderMetadata{
			API:        APIGoogleInteractions,
			ProviderID: p.cfg.ProviderID,
			BaseURL:    p.cfg.BaseURL,
			Reasoning:  true,
		},
	}
}

func (p *googleInteractionsProvider) Stream(ctx context.Context, transcript TranscriptContext, opts StreamOptions) (*AssistantMessageEventStream, error) {
	if err := validateProviderRequest(ctx, transcript); err != nil {
		return nil, fmt.Errorf("google-interactions: invalid transcript: %w", err)
	}
	stream := NewAssistantMessageEventStream()
	ctx = stream.ObservationContext(ctx)
	go p.run(ctx, transcript, opts, stream)
	return stream, nil
}

func (p *googleInteractionsProvider) run(ctx context.Context, transcript TranscriptContext, opts StreamOptions, stream *AssistantMessageEventStream) {
	model := p.effectiveModel()
	output := AssistantMessage{
		Content:    []AssistantContentBlock{},
		API:        outputAPI(p.cfg.ModelMetadata, APIGoogleInteractions),
		Provider:   p.cfg.ProviderID,
		Model:      p.cfg.Model,
		StopReason: StopReasonPending,
		Timestamp:  time.Now().UnixMilli(),
	}

	fail := func(err error) {
		if ctx.Err() != nil {
			output.StopReason = StopReasonAborted
		} else {
			output.StopReason = StopReasonError
		}
		output.ErrorMessage = err.Error()
		msgCopy := output
		_ = stream.Push(ErrorEvent{Reason: output.StopReason, Error: &msgCopy})
	}

	// Verify Authorization header (from opts.Headers, ExtraHeaders, or APIKey).
	headers := p.buildRequestHeaders(model, opts)
	if headers.Get("Authorization") == "" {
		fail(fmt.Errorf("No credentials for provider: %s", p.cfg.ProviderID))
		return
	}

	payload, err := p.buildRequest(model, transcript, opts)
	if err != nil {
		fail(err)
		return
	}

	var bodyBytes []byte
	if opts.OnPayload != nil {
		next, hookErr := opts.OnPayload(payload, model)
		if hookErr != nil {
			fail(hookErr)
			return
		}
		if next != nil {
			bodyBytes, err = json.Marshal(next)
		} else {
			bodyBytes, err = json.Marshal(payload)
		}
	} else {
		bodyBytes, err = json.Marshal(payload)
	}
	if err != nil {
		fail(fmt.Errorf("google-interactions: marshal request: %w", err))
		return
	}

	url := strings.TrimRight(p.cfg.BaseURL, "/") + "/interactions:createPerUserQuota"
	resp, err := p.sendWithRetry(ctx, url, headers, bodyBytes, model, opts)
	if err != nil {
		fail(err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	_ = stream.Push(StartEvent{Partial: &output})
	conv := newGoogleInteractionsStepConverter(model, &output, func(ev AssistantMessageEvent) {
		_ = stream.Push(ev)
	})

	if err := readGoogleInteractionsSSE(ctx, resp.Body, func(eventName string, raw json.RawMessage) error {
		if opts.OnProviderStreamEvent != nil {
			var parsed any
			if json.Unmarshal(raw, &parsed) == nil {
				if err := opts.OnProviderStreamEvent(ctx, parsed, model); err != nil {
					return err
				}
			}
		}
		return conv.handle(eventName, raw)
	}, func() bool { return conv.status != "" }); err != nil {
		fail(err)
		return
	}

	if ctx.Err() != nil {
		fail(errors.New("Request was aborted"))
		return
	}
	if conv.status == "" {
		fail(errors.New("Google stream ended before interaction.completed"))
		return
	}
	output.RawStopReason = conv.status
	reason := mapGoogleInteractionsStatus(conv.status)
	if reason == StopReasonError {
		fail(fmt.Errorf("Interaction ended with status %s", conv.status))
		return
	}
	output.StopReason = reason
	_ = stream.Push(DoneEvent{Reason: reason, Message: &output})
}

func (p *googleInteractionsProvider) buildRequestHeaders(model *Model, opts StreamOptions) http.Header {
	h := make(http.Header)
	applyIdentityHeaders(h, ClientIdentityTarget{
		Provider: p.cfg.ProviderID,
		BaseURL:  p.cfg.BaseURL,
	}, opts.Identity)
	h.Set("Accept", "text/event-stream")
	h.Set("Content-Type", "application/json")
	for k, v := range p.cfg.ExtraHeaders {
		if v != "" {
			h.Set(k, v)
		}
	}
	// Apply opts.Headers with ProviderHeaders semantics (nil deletes inherited header).
	tmpReq := &http.Request{Header: h}
	applyProviderHeaders(tmpReq, opts.Headers)

	if h.Get("Authorization") == "" {
		key := opts.APIKey
		if key == "" {
			key = p.cfg.APIKey
		}
		if key != "" {
			if strings.HasPrefix(strings.ToLower(key), "bearer ") {
				h.Set("Authorization", key)
			} else {
				h.Set("Authorization", "Bearer "+key)
			}
		}
	}
	return h
}

func (p *googleInteractionsProvider) sendWithRetry(
	ctx context.Context,
	url string,
	headers http.Header,
	bodyBytes []byte,
	model *Model,
	opts StreamOptions,
) (*http.Response, error) {
	resolved := providerRetryStreamOptions(ctx, opts)
	maxRetries := 0
	if resolved.MaxRetries != nil && *resolved.MaxRetries > 0 {
		maxRetries = *resolved.MaxRetries
	}
	maxDelayMs := defaultProviderMaxRetryDelayMs
	if resolved.MaxRetryDelayMs != nil {
		maxDelayMs = *resolved.MaxRetryDelayMs
	}
	httpClient := providerHTTPClient(p.client, opts.Fetch)

	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil, errors.New("Request was aborted")
		}

		// Header-only timeout: covers waiting for response headers, not the SSE body stream.
		reqCtx := ctx
		var cancelHeader context.CancelCauseFunc
		var headerTimer *time.Timer
		if opts.TimeoutMs != nil && *opts.TimeoutMs > 0 {
			timeoutMs := *opts.TimeoutMs
			reqCtx, cancelHeader = context.WithCancelCause(ctx)
			headerTimer = time.AfterFunc(time.Duration(timeoutMs)*time.Millisecond, func() {
				cancelHeader(fmt.Errorf("Google response headers timed out after %dms", timeoutMs))
			})
		}

		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(bodyBytes))
		if err != nil {
			if headerTimer != nil {
				headerTimer.Stop()
			}
			if cancelHeader != nil {
				cancelHeader(nil)
			}
			return nil, err
		}
		req.Header = headers.Clone()

		resp, err := httpClient.Do(req)
		if headerTimer != nil {
			headerTimer.Stop()
		}
		if err == nil && cancelHeader != nil && reqCtx.Err() != nil && ctx.Err() == nil {
			// Header timer fired just as Do(req) returned: surface the timeout cause cleanly.
			_ = resp.Body.Close()
			err = context.Cause(reqCtx)
			resp = nil
		}
		if err != nil {
			if cancelHeader != nil {
				cause := context.Cause(reqCtx)
				cancelHeader(nil)
				if ctx.Err() == nil && cause != nil && !errors.Is(cause, context.Canceled) {
					err = cause
				}
			}
			if attempt >= maxRetries || ctx.Err() != nil {
				return nil, err
			}
			delay, delayErr := providerRetryDelay(nil, attempt, maxDelayMs, err.Error())
			if delayErr != nil {
				return nil, delayErr
			}
			if sleepErr := abortableSleep(ctx, delay); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}
		// Keep cancelHeader uncancelled while body streams; wait — header timer is already stopped,
		// so release the child context resources on error or when done (only cancel on error here).
		if opts.OnResponse != nil {
			hdrMap := make(map[string]string, len(resp.Header))
			for k, vals := range resp.Header {
				hdrMap[strings.ToLower(k)] = strings.Join(vals, ", ")
			}
			if hookErr := opts.OnResponse(ctx, ProviderResponse{Status: resp.StatusCode, Headers: hdrMap}, model); hookErr != nil {
				_ = resp.Body.Close()
				if cancelHeader != nil {
					cancelHeader(nil)
				}
				return nil, hookErr
			}
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if cancelHeader != nil {
				// Wrap body close to release header context cleanly after stream finishes.
				resp.Body = &cancelOnCloseReadCloser{ReadCloser: resp.Body, cancel: func() { cancelHeader(nil) }}
			}
			return resp, nil
		}

		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if cancelHeader != nil {
			cancelHeader(nil)
		}

		classified := ClassifyGoogleInteractionsError(resp.StatusCode, resp.Header, string(rawBody), model.ID)
		if classified.Final || attempt >= maxRetries || !isRetryableProviderResponse(resp.StatusCode, resp.Header) {
			return nil, errors.New(classified.Message)
		}

		delay, delayErr := providerRetryDelay(resp.Header, attempt, maxDelayMs, classified.Message)
		if delayErr != nil {
			return nil, delayErr
		}
		if sleepErr := abortableSleep(ctx, delay); sleepErr != nil {
			return nil, sleepErr
		}
	}
}

type cancelOnCloseReadCloser struct {
	io.ReadCloser
	cancel func()
}

func (c *cancelOnCloseReadCloser) Close() error {
	err := c.ReadCloser.Close()
	if c.cancel != nil {
		c.cancel()
	}
	return err
}

// ─── Request Building ─────────────────────────────────────────────────────────

type googleInteractionsRequest struct {
	Model             string                       `json:"model"`
	Store             bool                         `json:"store"`
	Stream            bool                         `json:"stream"`
	SystemInstruction string                       `json:"system_instruction,omitempty"`
	Tools             []googleInteractionsTool     `json:"tools,omitempty"`
	GenerationConfig  *googleInteractionsGenConfig `json:"generation_config,omitempty"`
	Input             []googleInteractionsStepWire `json:"input"`
}

type googleInteractionsTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type googleInteractionsGenConfig struct {
	ThinkingLevel     string `json:"thinking_level,omitempty"`
	ThinkingSummaries string `json:"thinking_summaries,omitempty"`
	MaxOutputTokens   *int   `json:"max_output_tokens,omitempty"`
	ToolChoice        string `json:"tool_choice,omitempty"`
}

type googleInteractionsContentWire struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Data     string `json:"data,omitempty"`
}

type googleInteractionsStepWire struct {
	Type      string                          `json:"type"`
	Content   []googleInteractionsContentWire `json:"content,omitempty"`
	Signature string                          `json:"signature,omitempty"`
	Summary   []googleInteractionsContentWire `json:"summary,omitempty"`
	ID        string                          `json:"id,omitempty"`
	Name      string                          `json:"name,omitempty"`
	Arguments any                             `json:"arguments,omitempty"`
	CallID    string                          `json:"call_id,omitempty"`
	Result    any                             `json:"result,omitempty"`
	IsError   bool                            `json:"is_error,omitempty"`
}

func (p *googleInteractionsProvider) buildRequest(model *Model, transcript TranscriptContext, opts StreamOptions) (*googleInteractionsRequest, error) {
	normalized := CollapseSystemMessages(transcript)
	msgs := normalized.Messages()
	sysMsg := GetInitialSystemMessage(msgs)
	systemInstruction := ""
	if sysMsg != nil {
		systemInstruction = sanitizeSurrogates(GetSystemMessageText(*sysMsg))
	}
	tools := GetCurrentTools(msgs)

	var genCfg googleInteractionsGenConfig
	hasGenCfg := false

	// Resolve thinking level: clamp requested level to model's supported thinking levels (minimal..xhigh).
	reqLevel := ModelThinkingLevel(opts.Thinking)
	if reqLevel == "" {
		reqLevel = ThinkingOff
	}
	clamped := ClampThinkingLevel(model, reqLevel)
	if clamped != ThinkingOff {
		wireLevel, err := resolveGoogleInteractionsThinkingLevel(model, clamped)
		if err != nil {
			return nil, err
		}
		if wireLevel != "" {
			genCfg.ThinkingLevel = wireLevel
			genCfg.ThinkingSummaries = "auto"
			hasGenCfg = true
		}
	}
	if opts.MaxTokens > 0 {
		mt := opts.MaxTokens
		genCfg.MaxOutputTokens = &mt
		hasGenCfg = true
	}
	if len(tools) > 0 {
		if tc, ok := toolChoiceName(opts.ToolChoice); ok && tc != "" {
			switch strings.ToLower(tc) {
			case "auto", "none", "any":
				genCfg.ToolChoice = strings.ToLower(tc)
				hasGenCfg = true
			case "required":
				genCfg.ToolChoice = "any"
				hasGenCfg = true
			}
		}
	}

	wireTools := make([]googleInteractionsTool, 0, len(tools))
	for _, t := range tools {
		wireTools = append(wireTools, googleInteractionsTool{
			Type:        "function",
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}

	steps := convertGoogleInteractionsMessages(model, msgs)
	req := &googleInteractionsRequest{
		Model:             model.ID,
		Store:             false,
		Stream:            true,
		SystemInstruction: systemInstruction,
		Tools:             wireTools,
		Input:             steps,
	}
	if hasGenCfg {
		req.GenerationConfig = &genCfg
	}
	return req, nil
}

func convertGoogleInteractionsMessages(model *Model, messages []Message) []googleInteractionsStepWire {
	transformed := TransformMessages(WithoutInitialSystemMessage(messages), model, nil)
	steps := make([]googleInteractionsStepWire, 0, len(transformed))

	for _, msg := range transformed {
		switch m := msg.(type) {
		case UserMessage:
			var content []googleInteractionsContentWire
			switch uc := m.Content.(type) {
			case UserText:
				content = append(content, googleInteractionsContentWire{Type: "text", Text: sanitizeSurrogates(string(uc))})
			case UserContentBlocks:
				for _, block := range uc {
					switch b := block.(type) {
					case TextContent:
						content = append(content, googleInteractionsContentWire{Type: "text", Text: sanitizeSurrogates(b.Text)})
					case ImageContent:
						content = append(content, googleInteractionsContentWire{Type: "image", MimeType: b.MimeType, Data: b.Data})
					}
				}
			}
			if len(content) > 0 {
				steps = append(steps, googleInteractionsStepWire{Type: "user_input", Content: content})
			}
		case AssistantMessage:
			signed := false
			for _, block := range m.Content {
				switch b := block.(type) {
				case ThinkingContent:
					if b.ThinkingSignature != "" {
						signed = true
					}
					step := googleInteractionsStepWire{
						Type:      "thought",
						Signature: b.ThinkingSignature,
					}
					if strings.TrimSpace(b.Thinking) != "" {
						step.Summary = []googleInteractionsContentWire{{Type: "text", Text: sanitizeSurrogates(b.Thinking)}}
					}
					steps = append(steps, step)
				case TextContent:
					if b.Text == "" {
						continue
					}
					item := googleInteractionsContentWire{Type: "text", Text: sanitizeSurrogates(b.Text)}
					if len(steps) > 0 && steps[len(steps)-1].Type == "model_output" {
						steps[len(steps)-1].Content = append(steps[len(steps)-1].Content, item)
					} else {
						steps = append(steps, googleInteractionsStepWire{Type: "model_output", Content: []googleInteractionsContentWire{item}})
					}
				case ToolCall:
					if !signed {
						steps = append(steps, googleInteractionsStepWire{Type: "thought", Signature: googleInteractionsSkipSignature})
						signed = true
					}
					args := b.Arguments
					if args == nil {
						args = JsonObject{}
					}
					steps = append(steps, googleInteractionsStepWire{
						Type:      "function_call",
						ID:        b.ID,
						Name:      b.Name,
						Arguments: args,
					})
				}
			}
		case ToolResultMessage:
			var textParts []string
			var images []ImageContent
			for _, block := range m.Content {
				switch b := block.(type) {
				case TextContent:
					textParts = append(textParts, b.Text)
				case ImageContent:
					images = append(images, b)
				}
			}
			joined := strings.Join(textParts, "\n")
			var result any
			if len(images) > 0 {
				items := make([]googleInteractionsContentWire, 0, len(images)+1)
				if joined != "" {
					items = append(items, googleInteractionsContentWire{Type: "text", Text: sanitizeSurrogates(joined)})
				}
				for _, img := range images {
					items = append(items, googleInteractionsContentWire{Type: "image", MimeType: img.MimeType, Data: img.Data})
				}
				result = items
			} else {
				result = sanitizeSurrogates(joined)
			}
			steps = append(steps, googleInteractionsStepWire{
				Type:    "function_result",
				CallID:  m.ToolCallID,
				Name:    m.ToolName,
				Result:  result,
				IsError: m.IsError,
			})
		}
	}
	return steps
}

// ─── SSE Step Converter ───────────────────────────────────────────────────────

type googleInteractionsStepConverter struct {
	model         *Model
	output        *AssistantMessage
	emit          func(AssistantMessageEvent)
	status        string
	blocks        map[int]int
	toolArguments map[int]*ToolCallArgumentsStream
}

func newGoogleInteractionsStepConverter(model *Model, output *AssistantMessage, emit func(AssistantMessageEvent)) *googleInteractionsStepConverter {
	return &googleInteractionsStepConverter{
		model:         model,
		output:        output,
		emit:          emit,
		blocks:        make(map[int]int),
		toolArguments: make(map[int]*ToolCallArgumentsStream),
	}
}

func resolveGoogleInteractionsThinkingLevel(model *Model, level ModelThinkingLevel) (string, error) {
	raw := string(level)
	if model != nil && model.ThinkingLevelMap != nil {
		if mapped, ok := model.ThinkingLevelMap[level]; ok {
			if mapped == nil {
				return "", nil
			}
			raw = *mapped
		}
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "minimal", "low", "medium", "high", "xhigh":
		return strings.ToLower(strings.TrimSpace(raw)), nil
	case "":
		return "", nil
	default:
		return "", fmt.Errorf("google-interactions: unsupported thinking level %q", raw)
	}
}

type googleInteractionsSSEEvent struct {
	EventType string `json:"event_type"`
	Index     int    `json:"index"`
	Step      *struct {
		Type      string     `json:"type"`
		Signature string     `json:"signature"`
		ID        string     `json:"id"`
		Name      string     `json:"name"`
		Arguments JsonObject `json:"arguments"`
	} `json:"step"`
	Delta *struct {
		Type      string `json:"type"`
		Text      string `json:"text"`
		Signature string `json:"signature"`
		Arguments string `json:"arguments"`
		Content   *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"delta"`
	Interaction *struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Usage  *struct {
			TotalTokens        int64 `json:"total_tokens"`
			TotalInputTokens   int64 `json:"total_input_tokens"`
			TotalCachedTokens  int64 `json:"total_cached_tokens"`
			TotalOutputTokens  int64 `json:"total_output_tokens"`
			TotalThoughtTokens int64 `json:"total_thought_tokens"`
		} `json:"usage"`
	} `json:"interaction"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *googleInteractionsStepConverter) handle(eventName string, raw json.RawMessage) error {
	var ev googleInteractionsSSEEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return fmt.Errorf("google-interactions: invalid SSE event: %w", err)
	}
	evType := ev.EventType
	if evType == "" {
		if eventName == "error" || ev.Error != nil {
			evType = "error"
		} else {
			evType = eventName
		}
	}
	switch evType {
	case "step.start":
		if ev.Step == nil {
			return nil
		}
		switch ev.Step.Type {
		case "thought":
			c.output.Content = append(c.output.Content, ThinkingContent{
				Thinking:          "",
				ThinkingSignature: ev.Step.Signature,
			})
			idx := len(c.output.Content) - 1
			c.blocks[ev.Index] = idx
			c.emit(ThinkingStartEvent{ContentIndex: idx, Partial: c.output})
		case "model_output":
			c.output.Content = append(c.output.Content, TextContent{Text: ""})
			idx := len(c.output.Content) - 1
			c.blocks[ev.Index] = idx
			c.emit(TextStartEvent{ContentIndex: idx, Partial: c.output})
		case "function_call":
			initArgs := ev.Step.Arguments
			if initArgs == nil {
				initArgs = JsonObject{}
			}
			c.output.Content = append(c.output.Content, ToolCall{
				ID:        ev.Step.ID,
				Name:      ev.Step.Name,
				Arguments: initArgs,
			})
			idx := len(c.output.Content) - 1
			c.blocks[ev.Index] = idx
			c.toolArguments[ev.Index] = NewToolCallArgumentsStream()
			c.emit(ToolCallStartEvent{ContentIndex: idx, Partial: c.output})
		}
	case "step.delta":
		if ev.Delta == nil {
			return nil
		}
		contentIdx, ok := c.blocks[ev.Index]
		if !ok || contentIdx < 0 || contentIdx >= len(c.output.Content) {
			return nil
		}
		switch ev.Delta.Type {
		case "text":
			if block, ok := c.output.Content[contentIdx].(TextContent); ok {
				block.Text += ev.Delta.Text
				c.output.Content[contentIdx] = block
				c.emit(TextDeltaEvent{ContentIndex: contentIdx, Delta: ev.Delta.Text, Partial: c.output})
			}
		case "thought_summary":
			if block, ok := c.output.Content[contentIdx].(ThinkingContent); ok {
				text := ""
				if ev.Delta.Content != nil && ev.Delta.Content.Type == "text" {
					text = ev.Delta.Content.Text
				}
				if text == "" {
					return nil
				}
				block.Thinking += text
				c.output.Content[contentIdx] = block
				c.emit(ThinkingDeltaEvent{ContentIndex: contentIdx, Delta: text, Partial: c.output})
			}
		case "thought_signature":
			if block, ok := c.output.Content[contentIdx].(ThinkingContent); ok {
				block.ThinkingSignature += ev.Delta.Signature
				c.output.Content[contentIdx] = block
			}
		case "arguments_delta":
			if block, ok := c.output.Content[contentIdx].(ToolCall); ok {
				args := c.toolArguments[ev.Index]
				if args == nil || ev.Delta.Arguments == "" {
					return nil
				}
				block.Arguments, _ = args.Append(ev.Delta.Arguments)
				c.output.Content[contentIdx] = block
				c.emit(ToolCallDeltaEvent{ContentIndex: contentIdx, Delta: ev.Delta.Arguments, Partial: c.output})
			}
		}
	case "step.stop":
		contentIdx, ok := c.blocks[ev.Index]
		if !ok {
			return nil
		}
		delete(c.blocks, ev.Index)
		switch block := c.output.Content[contentIdx].(type) {
		case TextContent:
			c.emit(TextEndEvent{ContentIndex: contentIdx, Content: block.Text, Partial: c.output})
		case ThinkingContent:
			c.emit(ThinkingEndEvent{ContentIndex: contentIdx, Content: block.Thinking, Partial: c.output})
		case ToolCall:
			args := c.toolArguments[ev.Index]
			delete(c.toolArguments, ev.Index)
			if args != nil {
				rawText := args.Text()
				if strings.TrimSpace(rawText) != "" {
					var parsed JsonObject
					if err := json.Unmarshal([]byte(rawText), &parsed); err == nil && parsed != nil {
						block.Arguments = parsed
					}
				}
			}
			c.output.Content[contentIdx] = block
			c.emit(ToolCallEndEvent{ContentIndex: contentIdx, ToolCall: block, Partial: c.output})
		}
	case "interaction.completed":
		if ev.Interaction != nil {
			if c.output.ResponseID == "" {
				c.output.ResponseID = ev.Interaction.ID
			}
			if u := ev.Interaction.Usage; u != nil {
				cached := max(0, int(u.TotalCachedTokens))
				thought := max(0, int(u.TotalThoughtTokens))
				usage := Usage{
					Input:       max(0, int(u.TotalInputTokens)-cached),
					Output:      max(0, int(u.TotalOutputTokens)) + thought,
					CacheRead:   cached,
					CacheWrite:  0,
					TotalTokens: max(0, int(u.TotalTokens)),
				}
				if thought > 0 {
					usage.Reasoning = &thought
				}
				c.output.Usage = usage
				CalculateCost(c.model, &c.output.Usage)
			}
			c.status = ev.Interaction.Status
		}
	case "error":
		msg := "Google stream error"
		if ev.Error != nil && ev.Error.Message != "" {
			msg = ev.Error.Message
		}
		return errors.New(msg)
	}
	return nil
}

func mapGoogleInteractionsStatus(status string) StopReason {
	switch status {
	case "completed":
		return StopReasonStop
	case "requires_action":
		return StopReasonToolUse
	case "incomplete":
		return StopReasonLength
	default:
		return StopReasonError
	}
}

func readGoogleInteractionsSSE(ctx context.Context, r io.Reader, onEvent func(eventName string, data json.RawMessage) error, shouldStop func() bool) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var eventName string
	var dataLines []string

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		ev := eventName
		data := strings.TrimSpace(strings.Join(dataLines, "\n"))
		eventName = ""
		dataLines = dataLines[:0]
		if data == "" || data == "[DONE]" {
			return nil
		}
		return onEvent(ev, json.RawMessage(data))
	}

	for scanner.Scan() {
		if ctx.Err() != nil {
			return errors.New("Request was aborted")
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			if shouldStop != nil && shouldStop() {
				return nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			val := strings.TrimPrefix(line, "event:")
			if strings.HasPrefix(val, " ") {
				val = val[1:]
			}
			eventName = strings.TrimSpace(val)
			continue
		}
		if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line, "data:")
			if strings.HasPrefix(val, " ") {
				val = val[1:]
			}
			dataLines = append(dataLines, val)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}
