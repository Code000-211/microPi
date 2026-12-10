package ai

// µPi: ports packages/ai/src/api/google-interactions-errors.ts (earendil-works/pi#12614).
//
// Error responses of the Google AI Ultra plan endpoint (:createPerUserQuota), turned into
// user-facing messages with retry finality decisions.

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// GoogleInteractionsError is the classified user-facing error from the Google Interactions API.
// Final true means the request must fail immediately rather than retrying.
type GoogleInteractionsError struct {
	Message string
	Final   bool
}

type googleInteractionsErrorBody struct {
	message string
	reason  string
	quota   *googleInteractionsQuota
}

type googleInteractionsQuota struct {
	allowance bool
	hasLimit  bool
	limit     float64
}

type googleInteractionsRateLimitKind int

const (
	googleInteractionsRateLimitPerMinute googleInteractionsRateLimitKind = iota
	googleInteractionsRateLimitNotOnPlan
	googleInteractionsRateLimitAllowance
)

type googleInteractionsRateLimit struct {
	kind         googleInteractionsRateLimitKind
	explained    bool
	hasReset     bool
	resetSeconds float64
}

const (
	googleAIUltraUpgradeURL      = "https://ai.dev/ultra"
	googleAIUltraGuideURL        = "https://ai.dev/connect"
	googleAIUltraSignInAgain     = "Run /login to sign in again."
	googleAIUltraMinResetSeconds = 300
)

var (
	googleInteractionsAllowanceMessageRE = regexp.MustCompile(`(?i)reached (?:your monthly|today's) .*?(?:allowance|limit)`)
	googleInteractionsSanitizedLimitRE   = regexp.MustCompile(`(?i)rate limit exceeded(?: for model \S+)? \((?:limit: (\d+) )?(?:tokens|requests|usage|allowance) per (?:month|day)\)`)
	googleInteractionsUnsupported400RE   = regexp.MustCompile(`(?i)not supported for per-user quota|(?:isn't|aren't) supported for this request`)
	googleInteractionsInsufficientScpRE  = regexp.MustCompile(`(?i)insufficient authentication scopes`)
	googleInteractionsOAuthNotAuthRE     = regexp.MustCompile(`(?i)oauth client is not authorized`)
	googleInteractionsAllowanceQuotaIDRE = regexp.MustCompile(`Month|Per30Days|Week|PerDay`)
)

// ClassifyGoogleInteractionsError turns a non-2xx Interactions API response into a readable
// message with a hint and indicates whether a 429 must not be retried.
func ClassifyGoogleInteractionsError(status int, headers http.Header, body, modelID string) GoogleInteractionsError {
	errBody := parseGoogleInteractionsErrorBody(body)
	formatMsg := func(hint string) string {
		parts := make([]string, 0, 3)
		parts = append(parts, strconv.Itoa(status))
		if errBody.message != "" {
			parts = append(parts, errBody.message)
		}
		if hint != "" {
			parts = append(parts, hint)
		}
		return strings.Join(parts, " ")
	}

	if status == http.StatusTooManyRequests {
		limit := classifyGoogleInteractionsRateLimit(errBody, headers)
		switch limit.kind {
		case googleInteractionsRateLimitPerMinute:
			return GoogleInteractionsError{Message: formatMsg(""), Final: false}
		case googleInteractionsRateLimitNotOnPlan:
			return GoogleInteractionsError{Message: formatMsg(googleInteractionsNotOnPlan(modelID)), Final: true}
		case googleInteractionsRateLimitAllowance:
			resetsIn := ""
			if limit.hasReset {
				resetsIn = formatGoogleInteractionsDuration(limit.resetSeconds)
			}
			learnMore := "Learn more: " + googleAIUltraGuideURL
			var hint string
			if limit.explained {
				var parts []string
				if resetsIn != "" {
					parts = append(parts, "Resets in "+resetsIn+".")
				}
				parts = append(parts, learnMore)
				hint = strings.Join(parts, " ")
			} else {
				resetSuffix := ""
				if resetsIn != "" {
					resetSuffix = " (resets in " + resetsIn + ")"
				}
				hint = fmt.Sprintf("Monthly Google AI Ultra allowance reached%s. Use a Gemini API key until then. %s", resetSuffix, learnMore)
			}
			return GoogleInteractionsError{Message: formatMsg(hint), Final: true}
		}
	}

	return GoogleInteractionsError{Message: formatMsg(googleInteractionsHintFor(status, errBody, modelID)), Final: false}
}

func classifyGoogleInteractionsRateLimit(errBody googleInteractionsErrorBody, headers http.Header) googleInteractionsRateLimit {
	var hasWait bool
	var wait float64
	if headers != nil {
		if raw := strings.TrimSpace(headers.Get("Retry-After")); raw != "" {
			if parsed, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 {
				hasWait = true
				wait = parsed
			}
		}
	}

	allowanceMsg := googleInteractionsAllowanceMessageRE.MatchString(errBody.message)
	sanitized := googleInteractionsSanitizedLimitRE.FindStringSubmatch(errBody.message)
	upgradeOnly := strings.Contains(errBody.message, "Please upgrade your tier") &&
		!strings.Contains(errBody.message, "Please retry in") &&
		!hasWait

	zeroQuota := errBody.quota != nil && errBody.quota.hasLimit && errBody.quota.limit == 0
	if (len(sanitized) > 1 && sanitized[1] == "0") || (!allowanceMsg && (zeroQuota || upgradeOnly)) {
		return googleInteractionsRateLimit{kind: googleInteractionsRateLimitNotOnPlan}
	}
	isAllowanceQuota := errBody.quota != nil && errBody.quota.allowance
	if allowanceMsg || len(sanitized) > 0 || isAllowanceQuota || (hasWait && wait >= googleAIUltraMinResetSeconds) {
		res := googleInteractionsRateLimit{
			kind:      googleInteractionsRateLimitAllowance,
			explained: allowanceMsg,
		}
		if hasWait && wait >= googleAIUltraMinResetSeconds {
			res.hasReset = true
			res.resetSeconds = wait
		}
		return res
	}
	return googleInteractionsRateLimit{kind: googleInteractionsRateLimitPerMinute}
}

func googleInteractionsHintFor(status int, errBody googleInteractionsErrorBody, modelID string) string {
	if status == http.StatusBadRequest && googleInteractionsUnsupported400RE.MatchString(errBody.message) {
		return googleInteractionsNotOnPlan(modelID)
	}
	if status == http.StatusUnauthorized {
		return googleAIUltraSignInAgain
	}
	if status == http.StatusForbidden &&
		(errBody.reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" || googleInteractionsInsufficientScpRE.MatchString(errBody.message)) {
		return googleAIUltraSignInAgain
	}
	if status == http.StatusForbidden &&
		(errBody.reason == "SERVICE_DISABLED" || googleInteractionsOAuthNotAuthRE.MatchString(errBody.message)) {
		return "The Google AI Ultra plan is currently unavailable in µPi."
	}
	if status == http.StatusPaymentRequired || status == http.StatusForbidden {
		return fmt.Sprintf("Your Google account does not have an eligible Google AI Ultra plan. Upgrade at %s, or use a Gemini API key.", googleAIUltraUpgradeURL)
	}
	return ""
}

func googleInteractionsNotOnPlan(modelID string) string {
	return modelID + " is not available on the Google AI Ultra plan. Choose another model."
}

func formatGoogleInteractionsDuration(seconds float64) string {
	totalMinutes := int(math.Ceil(seconds / 60))
	days := totalMinutes / 1440
	hours := (totalMinutes % 1440) / 60
	minutes := totalMinutes % 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dm", minutes)
}

func parseGoogleInteractionsErrorBody(body string) googleInteractionsErrorBody {
	trimmed := strings.TrimSpace(body)
	jsonText := ""
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		jsonText = trimmed
	} else {
		for line := range strings.SplitSeq(trimmed, "\n") {
			if strings.HasPrefix(line, "data:") {
				jsonText = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				break
			}
		}
	}
	if jsonText == "" {
		return googleInteractionsErrorBody{message: trimmed}
	}

	var parsed any
	if err := json.Unmarshal([]byte(jsonText), &parsed); err != nil {
		return googleInteractionsErrorBody{message: trimmed}
	}
	if arr, ok := parsed.([]any); ok {
		if len(arr) == 0 {
			return googleInteractionsErrorBody{message: trimmed}
		}
		parsed = arr[0]
	}
	root, ok := parsed.(map[string]any)
	if !ok {
		return googleInteractionsErrorBody{message: trimmed}
	}
	errObj, ok := root["error"].(map[string]any)
	if !ok {
		return googleInteractionsErrorBody{message: trimmed}
	}
	msg, ok := errObj["message"].(string)
	if !ok {
		return googleInteractionsErrorBody{message: trimmed}
	}

	out := googleInteractionsErrorBody{message: msg}
	details, _ := errObj["details"].([]any)
	var violations []map[string]any
	for _, rawDetail := range details {
		d, ok := rawDetail.(map[string]any)
		if !ok {
			continue
		}
		typeName, _ := d["@type"].(string)
		if out.reason == "" && strings.HasSuffix(typeName, "google.rpc.ErrorInfo") {
			if r, ok := d["reason"].(string); ok {
				out.reason = r
			}
		}
		if len(violations) == 0 && strings.HasSuffix(typeName, "google.rpc.QuotaFailure") {
			if list, ok := d["violations"].([]any); ok {
				for _, rv := range list {
					if vm, ok := rv.(map[string]any); ok {
						violations = append(violations, vm)
					}
				}
			}
		}
	}

	isAllowance := func(v map[string]any) bool {
		qid, _ := v["quotaId"].(string)
		return qid != "" && googleInteractionsAllowanceQuotaIDRE.MatchString(qid)
	}
	var chosen map[string]any
	for _, v := range violations {
		if isAllowance(v) {
			chosen = v
			break
		}
	}
	if chosen == nil && len(violations) > 0 {
		chosen = violations[0]
	}
	if chosen != nil {
		q := &googleInteractionsQuota{allowance: isAllowance(chosen)}
		switch val := chosen["quotaValue"].(type) {
		case float64:
			if !math.IsNaN(val) && !math.IsInf(val, 0) {
				q.hasLimit = true
				q.limit = val
			}
		case string:
			if s := strings.TrimSpace(val); s != "" {
				if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					q.hasLimit = true
					q.limit = f
				}
			}
		}
		out.quota = q
	}
	return out
}
