// SPDX-License-Identifier: MIT

package coding

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

const (
	// TokenMeterMessageType is the customType of µPi's periodic KV-cache-friendly self-meter message.
	TokenMeterMessageType = "token-meter"
	// TokenBudgetMessageType is the customType of µPi's opt-in token budget soft warnings and hard stop notice.
	TokenBudgetMessageType = "token-budget"

	tokenMeterInterval = 5
	tokenMeterEarly    = 3
)

// sessionMeterState tracks one-shot budget warnings and hard-stop emission per Session.
// Guarded by Session.meterMu.
type sessionMeterState struct {
	warned80      bool
	warned90      bool
	budgetStopped bool
}

// MaxTokens returns the session's opt-in token budget (0 = unlimited/disabled).
func (s *Session) MaxTokens() int {
	if s == nil {
		return 0
	}
	return int(s.maxTokens.Load())
}

// SetMaxTokens updates the session's opt-in token budget (values <= 0 disable it).
// Changing the budget resets one-shot warning and hard-stop flags.
func (s *Session) SetMaxTokens(limit int) {
	if s == nil {
		return
	}
	if limit < 0 {
		limit = 0
	}
	prev := int(s.maxTokens.Swap(int64(limit)))
	if prev != limit {
		s.meterMu.Lock()
		s.meter = sessionMeterState{}
		s.meterMu.Unlock()
	}
}

func (s *Session) tokenBudgetStopped() bool {
	if s == nil || s.maxTokens.Load() <= 0 {
		return false
	}
	s.meterMu.Lock()
	defer s.meterMu.Unlock()
	return s.meter.budgetStopped
}

// ParseTokenBudget parses an opt-in token budget string such as "4000000", "4M", "4m",
// "500k", "500K", or "4_000_000". "0" (including "0k"/"0m") returns (0, nil) meaning disabled.
// Negative values, empty strings, unknown suffixes, and overflows return an error.
func ParseTokenBudget(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("empty token budget")
	}
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("token budget must be non-negative: %q", raw)
	}
	if strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return 0, fmt.Errorf("invalid token budget %q", raw)
	}

	multiplier := int64(1)
	hasSuffix := false
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'k', 'K':
			multiplier = 1_000
			s = s[:n-1]
			hasSuffix = true
		case 'm', 'M':
			multiplier = 1_000_000
			s = s[:n-1]
			hasSuffix = true
		}
	}
	if s == "" || strings.HasSuffix(s, "_") {
		return 0, fmt.Errorf("invalid token budget %q", raw)
	}
	numStr := strings.ReplaceAll(s, "_", "")
	if numStr == "" {
		return 0, fmt.Errorf("invalid token budget %q", raw)
	}

	if strings.Contains(numStr, ".") {
		if !hasSuffix {
			return 0, fmt.Errorf("invalid token budget %q (fractional values require k/m suffix)", raw)
		}
		f, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return 0, fmt.Errorf("invalid token budget %q", raw)
		}
		scaled := f * float64(multiplier)
		if scaled > float64(math.MaxInt) {
			return 0, fmt.Errorf("token budget overflows int: %q", raw)
		}
		return int(math.Round(scaled)), nil
	}

	v, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid token budget %q", raw)
	}
	if v > math.MaxInt/multiplier {
		return 0, fmt.Errorf("token budget overflows int: %q", raw)
	}
	return int(v * multiplier), nil
}

func formatCompactTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.Itoa(n)
	}
}

func formatContextTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%dk", int(math.Round(float64(n)/1_000)))
	default:
		return strconv.Itoa(n)
	}
}

func formatTokenMeterLine(stats SessionStats, maxTokens int) string {
	callWord := "calls"
	if stats.AssistantMessages == 1 {
		callWord = "call"
	}
	var totalPart string
	if maxTokens > 0 {
		pct := float64(stats.Tokens.Total) * 100 / float64(maxTokens)
		totalPart = fmt.Sprintf("total %s / %s tok (%.1f%% of budget)",
			formatCompactTokens(stats.Tokens.Total),
			formatCompactTokens(maxTokens),
			pct,
		)
	} else {
		totalPart = fmt.Sprintf("total %s tok", formatCompactTokens(stats.Tokens.Total))
	}
	breakdown := fmt.Sprintf("(in %s, out %s, cache_read %s, cache_write %s)",
		formatCompactTokens(stats.Tokens.Input),
		formatCompactTokens(stats.Tokens.Output),
		formatCompactTokens(stats.Tokens.CacheRead),
		formatCompactTokens(stats.Tokens.CacheWrite),
	)
	var b strings.Builder
	fmt.Fprintf(&b, "[µPi meter: %d API %s | %s %s", stats.AssistantMessages, callWord, totalPart, breakdown)
	if stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil {
		fmt.Fprintf(&b, " | ctx %s/%s",
			formatContextTokens(*stats.ContextUsage.Tokens),
			formatContextTokens(stats.ContextUsage.ContextWindow),
		)
	}
	b.WriteByte(']')
	return b.String()
}

func newMeterCustomMessage(customType, content string, display bool) agent.AgentMessage {
	return agent.AgentMessage{Custom: map[string]any{
		"role":       agent.RoleCustom,
		"customType": customType,
		"content":    content,
		"display":    display,
		"timestamp":  time.Now().UnixMilli(),
	}}.WithOrderRecord()
}

// onTurnEndMeter runs on each completed turn from dispatchTurnEndBoundary (even with no extensions).
// It enforces the opt-in hard token budget stop (only when maxTokens > 0), emits one-shot soft warnings
// at 80% and 90% of the budget, and injects the periodic KV-cache-friendly self-meter line on tool turns.
// Returns true when the hard budget stop has fired and the run must stop immediately.
func (s *Session) onTurnEndMeter(event agent.TurnEndEvent) bool {
	if s == nil || event.Message.Assistant == nil {
		return false
	}
	cap := s.MaxTokens()
	stats := s.GetSessionStats()

	// Hard budget stop (ONLY when opted in with maxTokens > 0).
	if cap > 0 && stats.Tokens.Total >= cap {
		s.meterMu.Lock()
		emitNotice := !s.meter.budgetStopped
		s.meter.budgetStopped = true
		s.meterMu.Unlock()
		if emitNotice {
			msg := fmt.Sprintf(
				"Token budget reached (%s / %s tokens; in %s, out %s, cache_read %s, cache_write %s); stopping run.",
				formatCompactTokens(stats.Tokens.Total),
				formatCompactTokens(cap),
				formatCompactTokens(stats.Tokens.Input),
				formatCompactTokens(stats.Tokens.Output),
				formatCompactTokens(stats.Tokens.CacheRead),
				formatCompactTokens(stats.Tokens.CacheWrite),
			)
			// Persist and display the notice on TurnEndEvent without triggering another turn.
			//portlint:allow ctxbackground boundary notice runs without a caller cancellation context
			_ = s.SendCustomMessage(context.Background(), extension.CustomMessageRef{
				CustomType: TokenBudgetMessageType,
				Content:    msg,
				Display:    true,
			}, &extension.SendMessageOptions{TriggerTurn: new(false)})
		}
		if s.agent != nil {
			s.agent.Abort()
		}
		return true
	}

	// Soft warnings and periodic self-meter run ONLY on tool-result turns with non-zero usage,
	// so we never restart a finishing turn and zero-usage mock tests remain untouched.
	if len(event.ToolResults) == 0 || stats.Tokens.Total <= 0 || s.agent == nil {
		return false
	}

	warnedThisTurn := false
	if cap > 0 {
		pct := float64(stats.Tokens.Total) * 100 / float64(cap)
		var warningMsg string
		s.meterMu.Lock()
		switch {
		case pct >= 90 && !s.meter.warned90:
			s.meter.warned90 = true
			s.meter.warned80 = true
			warningMsg = fmt.Sprintf(
				"Token budget at %.1f%% (%s / %s tokens; in %s, out %s, cache_read %s, cache_write %s). Stop opening new work and wrap up cleanly.",
				pct,
				formatCompactTokens(stats.Tokens.Total),
				formatCompactTokens(cap),
				formatCompactTokens(stats.Tokens.Input),
				formatCompactTokens(stats.Tokens.Output),
				formatCompactTokens(stats.Tokens.CacheRead),
				formatCompactTokens(stats.Tokens.CacheWrite),
			)
		case pct >= 80 && !s.meter.warned80:
			s.meter.warned80 = true
			warningMsg = fmt.Sprintf(
				"Token budget at %.1f%% (%s / %s tokens; in %s, out %s, cache_read %s, cache_write %s). Stop opening new work and wrap up cleanly.",
				pct,
				formatCompactTokens(stats.Tokens.Total),
				formatCompactTokens(cap),
				formatCompactTokens(stats.Tokens.Input),
				formatCompactTokens(stats.Tokens.Output),
				formatCompactTokens(stats.Tokens.CacheRead),
				formatCompactTokens(stats.Tokens.CacheWrite),
			)
		}
		s.meterMu.Unlock()
		if warningMsg != "" {
			s.agent.Steer(newMeterCustomMessage(TokenBudgetMessageType, warningMsg, false))
			warnedThisTurn = true
		}
	}

	if !warnedThisTurn && stats.AssistantMessages > 0 && (stats.AssistantMessages%tokenMeterInterval == 0 || (cap > 0 && stats.AssistantMessages == tokenMeterEarly)) {
		line := formatTokenMeterLine(stats, cap)
		s.agent.Steer(newMeterCustomMessage(TokenMeterMessageType, line, false))
	}
	return false
}
