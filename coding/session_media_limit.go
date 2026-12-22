// SPDX-License-Identifier: MIT

package coding

import (
	"regexp"
	"strconv"
	"sync"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/internal/codingagent/compaction"
)

// µPi: adaptive media-limit recovery (inspired by OpenCode's media-limit.ts).
// When a provider rejects a request containing images with a 400 too_many_images
// (or explicit image-count cap) or 413 payload-too-large error, learns a tighter
// per-session limit (and per-route explicit count cap) without mutating shared
// *ai.Model values, applies ~25% KV-cache headroom on explicit caps, and retries
// only when the tighter limit actually shrinks the outgoing request.

const (
	// maxMediaLimitRetries bounds consecutive automatic media-limit recoveries
	// before surfacing the provider error.
	maxMediaLimitRetries = 3

	// minLearnedImageBytes is the safe floor when halving image byte budgets
	// after 413 payload-too-large failures.
	minLearnedImageBytes = 1024
)

type mediaLimitKind uint8

const (
	mediaLimitNone mediaLimitKind = iota
	mediaLimitCount
	mediaLimitPayloadBytes
)

type mediaLimitError struct {
	kind     mediaLimitKind
	explicit int // > 0 when provider reported an explicit max image count
}

type mediaLimitRouteKey struct {
	providerID string
	modelID    string
	baseURL    string
}

func modelMediaLimitKey(model *ai.Model) mediaLimitRouteKey {
	if model == nil {
		return mediaLimitRouteKey{}
	}
	return mediaLimitRouteKey{
		providerID: providerID(model),
		modelID:    model.ID,
		baseURL:    model.ProviderMeta.BaseURL,
	}
}

type learnedMediaLimit struct {
	maxImages       int // 0 = unset
	maxRequestBytes int // 0 = unset
}

type mediaLimitPlan struct {
	kind            mediaLimitKind
	explicit        bool
	maxImages       int // > 0 when tightening count
	maxRequestBytes int // > 0 when tightening request bytes
}

// mediaLimitState tracks learned image count and byte limits for one Session
// without mutating shared *ai.Model structs.
type mediaLimitState struct {
	mu            sync.RWMutex
	routeCaps     map[mediaLimitRouteKey]learnedMediaLimit
	sessionCap    learnedMediaLimit
	lastSent      compaction.LLMMediaUsage
	retriesInARow int
}

var (
	// Explicit image-count limit patterns (checked before generic fallbacks).
	explicitImageCapPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)maximum\s+allowed\s+images?\s*[:=]\s*(\d+)`),
		regexp.MustCompile(`(?i)at\s+most\s+(\d+)\s+images?\b`),
		regexp.MustCompile(`(?i)limit\s+of\s+(\d+)\s+images?\b`),
		regexp.MustCompile(`(?i)max(?:imum)?(?:\s+of)?\s+(\d+)\s+images?\b`),
		regexp.MustCompile(`(?i)maximum\s+(?:number\s+of\s+)?images?(?:\s+(?:is|allowed|per\s+request))*\s*[:=]?\s*(\d+)`),
		regexp.MustCompile(`(?i)(?:images?|image_count|num_images)\s*(?:>|>=|exceeds?)\s*(\d+)`),
		regexp.MustCompile(`(?i)exceed(?:s|ed)?\s+(?:the\s+)?(?:max(?:imum)?\s+)?(\d+)\s+images?\b`),
		regexp.MustCompile(`(?i)too[_ ]many[_ ]images?.{0,60}(?:max(?:imum)?|limit)\s*[:=]?\s*(\d+)`),
		regexp.MustCompile(`(?i)\b(\d+)\s+images?\s+(?:allowed|max(?:imum)?|limit)\b`),
	}

	genericTooManyImagesRe = regexp.MustCompile(`(?i)(?:too[_ ]many[_ ]images?|exceed(?:s|ed)?[^.\n]{0,40}\bimage(?:s|\s+limit)\b|image\s+count\s+(?:limit|exceeded)|maximum\s+(?:number\s+of\s+)?images?\s+exceeded)`)
	payloadTooLargeRe      = regexp.MustCompile(`(?i)(?:\b413\b|payload\s+too\s+large|request\s+entity\s+too\s+large|request\s+too\s+large|body\s+too\s+large)`)
)

// parseMediaLimitError classifies provider image-count and payload-size errors.
// Explicit image-count caps are checked before generic count and payload markers.
func parseMediaLimitError(errMsg string) mediaLimitError {
	if errMsg == "" {
		return mediaLimitError{}
	}
	for _, re := range explicitImageCapPatterns {
		if m := re.FindStringSubmatch(errMsg); len(m) >= 2 {
			n, err := strconv.Atoi(m[1])
			if err == nil && n > 0 && n < 1_000_000 {
				return mediaLimitError{kind: mediaLimitCount, explicit: n}
			}
		}
	}
	if genericTooManyImagesRe.MatchString(errMsg) {
		return mediaLimitError{kind: mediaLimitCount}
	}
	if payloadTooLargeRe.MatchString(errMsg) {
		return mediaLimitError{kind: mediaLimitPayloadBytes}
	}
	return mediaLimitError{}
}

// headroomImageCap applies ~25% KV-cache headroom when tightening an explicit
// image-count cap (floor(cap * 0.75) for cap > 1, floored at 1).
func headroomImageCap(explicitCap int) int {
	if explicitCap <= 1 {
		return 1
	}
	return max(1, (explicitCap*3)/4)
}

func minPositive(a, b int) int {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	case b < a:
		return b
	default:
		return a
	}
}

func planMediaLimitRecovery(errMsg string, lastSent compaction.LLMMediaUsage, retriesInARow int) (mediaLimitPlan, bool) {
	if !compaction.ImageEvictionEnabled() || retriesInARow >= maxMediaLimitRetries || lastSent.ImageCount <= 0 {
		return mediaLimitPlan{}, false
	}
	parsed := parseMediaLimitError(errMsg)
	switch parsed.kind {
	case mediaLimitCount:
		target := 0
		if parsed.explicit > 0 {
			target = headroomImageCap(parsed.explicit)
		} else {
			target = max(1, lastSent.ImageCount/2)
		}
		if target >= lastSent.ImageCount {
			return mediaLimitPlan{}, false
		}
		return mediaLimitPlan{
			kind:      mediaLimitCount,
			explicit:  parsed.explicit > 0,
			maxImages: target,
		}, true
	case mediaLimitPayloadBytes:
		if lastSent.ImageBytes <= minLearnedImageBytes {
			return mediaLimitPlan{}, false
		}
		targetImageBytes := max(minLearnedImageBytes, lastSent.ImageBytes/2)
		if targetImageBytes >= lastSent.ImageBytes {
			return mediaLimitPlan{}, false
		}
		return mediaLimitPlan{
			kind:            mediaLimitPayloadBytes,
			maxRequestBytes: lastSent.BaseBytes + targetImageBytes,
		}, true
	default:
		return mediaLimitPlan{}, false
	}
}

// recordSent records the exact image count and byte sizes of an outgoing LLM request.
func (m *mediaLimitState) recordSent(messages []ai.Message) {
	usage := compaction.MeasureLLMMedia(messages)
	m.mu.Lock()
	m.lastSent = usage
	m.mu.Unlock()
}

// resetRetries clears the consecutive retry counter (new user prompt or non-error turn).
func (m *mediaLimitState) resetRetries() {
	m.mu.Lock()
	m.retriesInARow = 0
	m.mu.Unlock()
}

// clearSessionLimits clears session-scoped tightened limits after compaction shrinks history.
// Explicit per-route caps remain cached because provider API ceilings do not change on compaction.
func (m *mediaLimitState) clearSessionLimits() {
	m.mu.Lock()
	m.sessionCap = learnedMediaLimit{}
	m.mu.Unlock()
}

// effectiveLimits returns a cloned *ai.ModelInputLimits tightened by any learned
// route-scoped or session-scoped caps. Never mutates base.
func (m *mediaLimitState) effectiveLimits(model *ai.Model, base *ai.ModelInputLimits) *ai.ModelInputLimits {
	out := compaction.EffectiveImageLimits(base)
	key := modelMediaLimitKey(model)

	m.mu.RLock()
	route := m.routeCaps[key]
	sess := m.sessionCap
	m.mu.RUnlock()

	maxImages := minPositive(route.maxImages, sess.maxImages)
	if maxImages > 0 {
		if out.Images == nil {
			out.Images = &ai.ModelImageInputLimits{MaxPerRequest: maxImages}
		} else if out.Images.MaxPerRequest <= 0 || maxImages < out.Images.MaxPerRequest {
			out.Images.MaxPerRequest = maxImages
		}
	}
	maxBytes := minPositive(route.maxRequestBytes, sess.maxRequestBytes)
	if maxBytes > 0 && (out.MaxRequestBytes <= 0 || maxBytes < out.MaxRequestBytes) {
		out.MaxRequestBytes = maxBytes
	}
	return out
}

// willRecover reports without mutating state whether message is a recoverable
// media-limit StopReasonError that will shrink the next request.
func (m *mediaLimitState) willRecover(message *agent.AssistantMessage) bool {
	if message == nil || message.StopReason != ai.StopReasonError {
		return false
	}
	m.mu.RLock()
	lastSent := m.lastSent
	retries := m.retriesInARow
	m.mu.RUnlock()
	_, ok := planMediaLimitRecovery(message.ErrorMessage, lastSent, retries)
	return ok
}

// learn records the tightened limit for message and model without mutating model.
// Returns true when limits tightened and the caller should retry.
func (m *mediaLimitState) learn(message *agent.AssistantMessage, model *ai.Model) bool {
	if message == nil || message.StopReason != ai.StopReasonError {
		return false
	}
	key := modelMediaLimitKey(model)
	m.mu.Lock()
	defer m.mu.Unlock()

	plan, ok := planMediaLimitRecovery(message.ErrorMessage, m.lastSent, m.retriesInARow)
	if !ok {
		return false
	}
	m.retriesInARow++
	if plan.maxImages > 0 {
		m.sessionCap.maxImages = minPositive(m.sessionCap.maxImages, plan.maxImages)
		if plan.explicit && model != nil {
			if m.routeCaps == nil {
				m.routeCaps = make(map[mediaLimitRouteKey]learnedMediaLimit)
			}
			rc := m.routeCaps[key]
			rc.maxImages = minPositive(rc.maxImages, plan.maxImages)
			m.routeCaps[key] = rc
		}
	}
	if plan.maxRequestBytes > 0 {
		m.sessionCap.maxRequestBytes = minPositive(m.sessionCap.maxRequestBytes, plan.maxRequestBytes)
	}
	return true
}

// canRecoverMediaLimit reports without mutating state whether message is a
// recoverable image-count or payload-size StopReasonError.
func (s *Session) canRecoverMediaLimit(message *agent.AssistantMessage) bool {
	return s.mediaLimits.willRecover(message)
}
