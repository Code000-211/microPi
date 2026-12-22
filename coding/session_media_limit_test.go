// SPDX-License-Identifier: MIT

package coding

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/compaction"
)

func countImagesInLLMMessages(messages []ai.Message) int {
	return compaction.MeasureLLMMedia(messages).ImageCount
}

func TestMediaLimitParseExplicitCapsAndRejections(t *testing.T) {
	cases := []struct {
		name string
		err  string
		want mediaLimitError
	}{
		{
			name: "maximum allowed images colon",
			err:  "400 maximum allowed images: 4",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 4},
		},
		{
			name: "too_many_images at most",
			err:  "too_many_images: at most 5 images are allowed per request",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 5},
		},
		{
			name: "images greater than",
			err:  "invalid request: images > 3",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 3},
		},
		{
			name: "limit of N images",
			err:  "400 bad request: exceeded limit of 2 images",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 2},
		},
		{
			name: "maximum number of images per request is",
			err:  "maximum number of images per request is 6",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 6},
		},
		{
			name: "too_many_images with limit",
			err:  "413 too_many_images (limit: 4)",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 4},
		},
		{
			name: "generic too_many_images without count",
			err:  "400 too_many_images: request rejected",
			want: mediaLimitError{kind: mediaLimitCount, explicit: 0},
		},
		{
			name: "413 payload too large",
			err:  "413 Payload Too Large",
			want: mediaLimitError{kind: mediaLimitPayloadBytes},
		},
		{
			name: "request entity too large",
			err:  "Request Entity Too Large",
			want: mediaLimitError{kind: mediaLimitPayloadBytes},
		},
		{
			name: "request too large",
			err:  "API error: request too large",
			want: mediaLimitError{kind: mediaLimitPayloadBytes},
		},
		{
			name: "body too large",
			err:  "http error: body too large",
			want: mediaLimitError{kind: mediaLimitPayloadBytes},
		},
		{
			name: "unrelated 400 error",
			err:  "400 unsupported_value: reasoning_effort=\"medium\"",
			want: mediaLimitError{},
		},
		{
			name: "unrelated 500 error",
			err:  "500 internal server error",
			want: mediaLimitError{},
		},
		{
			name: "zero explicit cap ignored",
			err:  "maximum allowed images: 0",
			want: mediaLimitError{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseMediaLimitError(tc.err); got != tc.want {
				t.Fatalf("parseMediaLimitError(%q) = %+v, want %+v", tc.err, got, tc.want)
			}
		})
	}
}

func TestMediaLimitHeadroomAndFallbackHalving(t *testing.T) {
	// Headroom formula: max(1, floor(cap * 0.75)) for cap > 1, 1 for cap == 1.
	for capVal, want := range map[int]int{
		1:  1,
		2:  1,
		3:  2,
		4:  3,
		5:  3,
		8:  6,
		10: 7,
	} {
		if got := headroomImageCap(capVal); got != want {
			t.Fatalf("headroomImageCap(%d) = %d, want %d", capVal, got, want)
		}
	}

	// Fallback halving when no explicit count is in the error message.
	var state mediaLimitState
	model := &ai.Model{
		ID:           "vision-1",
		ProviderMeta: ai.ProviderMetadata{ProviderID: "prov", BaseURL: "https://api.example/v1"},
	}
	state.lastSent = compaction.LLMMediaUsage{ImageCount: 6, ImageBytes: 60_000, BaseBytes: 1_000}
	errMsg := &agent.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "400 too_many_images"}

	if !state.willRecover(errMsg) {
		t.Fatal("expected willRecover to be true for 6 images with generic too_many_images")
	}
	if !state.learn(errMsg, model) {
		t.Fatal("expected learn to tighten limit")
	}
	eff := state.effectiveLimits(model, nil)
	if eff.Images == nil || eff.Images.MaxPerRequest != 3 {
		t.Fatalf("effective max images after fallback halving = %+v, want 3", eff.Images)
	}
	// Non-explicit halving is session-scoped only: clearing session limits restores default.
	state.clearSessionLimits()
	effAfterClear := state.effectiveLimits(model, nil)
	if effAfterClear.Images.MaxPerRequest != compaction.DefaultMaxWorkingSetImages {
		t.Fatalf("after clearSessionLimits, max images = %d, want %d", effAfterClear.Images.MaxPerRequest, compaction.DefaultMaxWorkingSetImages)
	}
}

func TestMediaLimitPayloadByteBudgetHalvingAndRouteIsolation(t *testing.T) {
	var state mediaLimitState
	modelA := &ai.Model{
		ID:           "vision-1",
		ProviderMeta: ai.ProviderMetadata{ProviderID: "prov", BaseURL: "https://a.example/v1"},
		InputLimits:  &ai.ModelInputLimits{MaxRequestBytes: 30 * 1024 * 1024, Images: &ai.ModelImageInputLimits{MaxPerRequest: 12}},
	}
	modelB := &ai.Model{
		ID:           "vision-1",
		ProviderMeta: ai.ProviderMetadata{ProviderID: "prov", BaseURL: "https://b.example/v1"},
		InputLimits:  &ai.ModelInputLimits{MaxRequestBytes: 30 * 1024 * 1024, Images: &ai.ModelImageInputLimits{MaxPerRequest: 12}},
	}

	// 413 with 0 images must not trigger recovery.
	state.lastSent = compaction.LLMMediaUsage{ImageCount: 0, ImageBytes: 0, BaseBytes: 20_000}
	err413 := &agent.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "413 payload too large"}
	if state.willRecover(err413) || state.learn(err413, modelA) {
		t.Fatal("413 with 0 images must not recover")
	}

	// 413 with 4 images totaling 400 KiB halves image bytes to 200 KiB (+ baseBytes).
	state.lastSent = compaction.LLMMediaUsage{ImageCount: 4, ImageBytes: 400_000, BaseBytes: 5_000}
	if !state.learn(err413, modelA) {
		t.Fatal("expected 413 with images to learn tighter byte budget")
	}
	eff := state.effectiveLimits(modelA, modelA.InputLimits)
	if got, want := eff.MaxRequestBytes, 5_000+200_000; got != want {
		t.Fatalf("MaxRequestBytes = %d, want %d", got, want)
	}
	if modelA.InputLimits.MaxRequestBytes != 30*1024*1024 {
		t.Fatalf("shared modelA.InputLimits was mutated: %d", modelA.InputLimits.MaxRequestBytes)
	}

	// Clearing session limits removes the byte budget; explicit route caps survive and stay route-scoped.
	explicitMsg := &agent.AssistantMessage{StopReason: ai.StopReasonError, ErrorMessage: "400 maximum allowed images: 4"}
	state.lastSent = compaction.LLMMediaUsage{ImageCount: 6, ImageBytes: 400_000, BaseBytes: 5_000}
	if !state.learn(explicitMsg, modelA) {
		t.Fatal("expected explicit cap learning to succeed")
	}
	state.clearSessionLimits()

	effA := state.effectiveLimits(modelA, modelA.InputLimits)
	if effA.MaxRequestBytes != 30*1024*1024 {
		t.Fatalf("expected session byte budget cleared, got %d", effA.MaxRequestBytes)
	}
	if effA.Images.MaxPerRequest != 3 {
		t.Fatalf("expected explicit route cap 3 to survive clearSessionLimits, got %d", effA.Images.MaxPerRequest)
	}
	effB := state.effectiveLimits(modelB, modelB.InputLimits)
	if effB.Images.MaxPerRequest != compaction.DefaultMaxWorkingSetImages {
		t.Fatalf("expected route cap not to leak to different baseURL, got %d", effB.Images.MaxPerRequest)
	}
}

func TestSessionMediaLimitExplicitCapRetryWithoutMutatingModel(t *testing.T) {
	sharedLimits := &ai.ModelInputLimits{
		MaxRequestBytes: 30 * 1024 * 1024,
		Images:          &ai.ModelImageInputLimits{MaxPerRequest: 10},
	}
	var mu sync.Mutex
	var seenCounts []int

	h := newRecoveryHarness(t, harnessOptions{
		inputLimits: sharedLimits,
		settings:    `{"images":{"autoResize":false}}`,
	},
		func(req []ai.Message) *ai.AssistantMessage {
			mu.Lock()
			seenCounts = append(seenCounts, countImagesInLLMMessages(req))
			mu.Unlock()
			return &ai.AssistantMessage{
				StopReason:   ai.StopReasonError,
				ErrorMessage: "400 maximum allowed images: 4",
				Provider:     "faux",
				Model:        "faux-1",
				Timestamp:    time.Now().UnixMilli(),
			}
		},
		func(req []ai.Message) *ai.AssistantMessage {
			mu.Lock()
			seenCounts = append(seenCounts, countImagesInLLMMessages(req))
			mu.Unlock()
			return &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "Recovered!"}},
				StopReason: ai.StopReasonStop,
				Provider:   "faux",
				Model:      "faux-1",
				Timestamp:  time.Now().UnixMilli(),
			}
		},
	)

	images := make([]ai.ImageContent, 6)
	fixture := sessionImageFixture(t)
	for i := range images {
		images[i] = fixture
	}
	if err := h.session.Prompt(context.Background(), "describe these images", &PromptOptions{Images: images}); err != nil {
		t.Fatal(err)
	}
	h.settle(t)

	mu.Lock()
	counts := append([]int(nil), seenCounts...)
	mu.Unlock()
	if len(counts) != 2 {
		t.Fatalf("provider calls = %d (%v), want 2", len(counts), counts)
	}
	if counts[0] != 6 {
		t.Fatalf("attempt 1 image count = %d, want 6", counts[0])
	}
	if counts[1] > 3 || counts[1] == 0 {
		t.Fatalf("attempt 2 image count = %d, want 1..3 (headroom from cap 4)", counts[1])
	}
	if sharedLimits.Images.MaxPerRequest != 10 {
		t.Fatalf("shared model InputLimits mutated: got %d, want 10", sharedLimits.Images.MaxPerRequest)
	}
	if last := lastAssistant(h); last == nil || last.StopReason != ai.StopReasonStop {
		t.Fatalf("last assistant = %+v, want normal stop", last)
	}
}

func TestSessionMediaLimit413PayloadRetry(t *testing.T) {
	var mu sync.Mutex
	var seenCounts []int
	var seenBytes []int

	h := newRecoveryHarness(t, harnessOptions{
		inputLimits: &ai.ModelInputLimits{
			MaxRequestBytes: 30 * 1024 * 1024,
			Images:          &ai.ModelImageInputLimits{MaxPerRequest: 10},
		},
		settings: `{"images":{"autoResize":false}}`,
	},
		func(req []ai.Message) *ai.AssistantMessage {
			usage := compaction.MeasureLLMMedia(req)
			mu.Lock()
			seenCounts = append(seenCounts, usage.ImageCount)
			seenBytes = append(seenBytes, usage.ImageBytes)
			mu.Unlock()
			return &ai.AssistantMessage{
				StopReason:   ai.StopReasonError,
				ErrorMessage: "413 payload too large",
				Provider:     "faux",
				Model:        "faux-1",
				Timestamp:    time.Now().UnixMilli(),
			}
		},
		func(req []ai.Message) *ai.AssistantMessage {
			usage := compaction.MeasureLLMMedia(req)
			mu.Lock()
			seenCounts = append(seenCounts, usage.ImageCount)
			seenBytes = append(seenBytes, usage.ImageBytes)
			mu.Unlock()
			return &ai.AssistantMessage{
				Content:    []ai.AssistantContentBlock{ai.TextContent{Text: "Smaller payload worked!"}},
				StopReason: ai.StopReasonStop,
				Provider:   "faux",
				Model:      "faux-1",
				Timestamp:  time.Now().UnixMilli(),
			}
		},
	)

	big := ai.ImageContent{Data: strings.Repeat("A", 16*1024), MimeType: "image/png"}
	images := []ai.ImageContent{big, big, big, big}
	if err := h.session.Prompt(context.Background(), "analyze images", &PromptOptions{Images: images}); err != nil {
		t.Fatal(err)
	}
	h.settle(t)

	mu.Lock()
	counts := append([]int(nil), seenCounts...)
	bytesSeen := append([]int(nil), seenBytes...)
	mu.Unlock()
	if len(counts) != 2 {
		t.Fatalf("provider calls = %d (%v), want 2", len(counts), counts)
	}
	if counts[0] != 4 || counts[1] >= counts[0] || bytesSeen[1] >= bytesSeen[0] {
		t.Fatalf("expected 413 retry to shrink request: counts=%v bytes=%v", counts, bytesSeen)
	}
	if last := lastAssistant(h); last == nil || last.StopReason != ai.StopReasonStop {
		t.Fatalf("last assistant = %+v, want normal stop", last)
	}
}

func TestSessionMediaLimitBoundedTermination(t *testing.T) {
	t.Run("stops when explicit cap cannot shrink further", func(t *testing.T) {
		var mu sync.Mutex
		var seenCounts []int
		reject := func(req []ai.Message) *ai.AssistantMessage {
			mu.Lock()
			seenCounts = append(seenCounts, countImagesInLLMMessages(req))
			mu.Unlock()
			return &ai.AssistantMessage{
				StopReason:   ai.StopReasonError,
				ErrorMessage: "400 maximum allowed images: 4",
				Provider:     "faux",
				Model:        "faux-1",
				Timestamp:    time.Now().UnixMilli(),
			}
		}
		h := newRecoveryHarness(t, harnessOptions{settings: `{"images":{"autoResize":false}}`}, reject, reject, reject, reject)
		fixture := sessionImageFixture(t)
		images := []ai.ImageContent{fixture, fixture, fixture, fixture, fixture, fixture}
		if err := h.session.Prompt(context.Background(), "go", &PromptOptions{Images: images}); err != nil {
			t.Fatal(err)
		}
		h.settle(t)

		mu.Lock()
		counts := append([]int(nil), seenCounts...)
		mu.Unlock()
		if len(counts) != 2 {
			t.Fatalf("expected exactly 2 attempts (6 -> 3 then stop), got %d: %v", len(counts), counts)
		}
		if counts[0] != 6 || counts[1] != 3 {
			t.Fatalf("unexpected counts = %v, want [6 3]", counts)
		}
	})

	t.Run("stops when zero images sent", func(t *testing.T) {
		reject := fauxError("400 maximum allowed images: 4")
		h := newRecoveryHarness(t, harnessOptions{settings: `{"retry":{"enabled":false}}`}, reject, reject, reject)
		if err := h.session.Prompt(context.Background(), "no images here"); err != nil {
			t.Fatal(err)
		}
		h.settle(t)
		if got := h.provider.callCount(); got != 1 {
			t.Fatalf("expected 1 call with 0 images, got %d", got)
		}
	})

	t.Run("stops after halving down to 1 image", func(t *testing.T) {
		var mu sync.Mutex
		var seenCounts []int
		reject := func(req []ai.Message) *ai.AssistantMessage {
			mu.Lock()
			seenCounts = append(seenCounts, countImagesInLLMMessages(req))
			mu.Unlock()
			return &ai.AssistantMessage{
				StopReason:   ai.StopReasonError,
				ErrorMessage: "400 too_many_images",
				Provider:     "faux",
				Model:        "faux-1",
				Timestamp:    time.Now().UnixMilli(),
			}
		}
		h := newRecoveryHarness(t, harnessOptions{settings: `{"images":{"autoResize":false},"retry":{"enabled":false}}`}, reject, reject, reject, reject, reject)
		fixture := sessionImageFixture(t)
		images := []ai.ImageContent{fixture, fixture, fixture, fixture}
		if err := h.session.Prompt(context.Background(), "go", &PromptOptions{Images: images}); err != nil {
			t.Fatal(err)
		}
		h.settle(t)

		mu.Lock()
		counts := append([]int(nil), seenCounts...)
		mu.Unlock()
		// 4 -> 2 -> 1 -> stop (cannot halve 1 below 1).
		if len(counts) != 3 || counts[0] != 4 || counts[1] != 2 || counts[2] != 1 {
			t.Fatalf("unexpected counts = %v, want [4 2 1]", counts)
		}
	})
}
