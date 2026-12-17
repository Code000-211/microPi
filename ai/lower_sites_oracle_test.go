package ai

// pi: packages/ai/src/api/anthropic-messages.ts

import (
	"slices"
	"testing"
)

// anthropic-messages.ts:1090 compares name.toLowerCase() with "anthropic-beta": "anthropİc-beta" lowercases to "anthropi̇c-beta" in JavaScript (Go's ToLower and EqualFold fold it to "i"), so it is not the beta header and
// the computed list stays; "ANTHROPIC-BETA" is.
func TestAnthropicBetaHeaderNameMatchesWithJSToLowerCase(t *testing.T) {
	inputs := anthropicBetaInputs{interleavedThinking: true, hasFallbacks: true}
	computed := getBetaFeatures(anthropicHeaders{}, anthropicHeaders{}, inputs)
	if len(computed) == 0 {
		t.Fatal("expected computed beta features without a configured header")
	}
	for name, want := range map[string][]string{"anthropİc-beta": computed, "ANTHROPIC-BETA": {"only"}, "Anthropic-Beta": {"only"}} {
		got := getBetaFeatures(anthropicHeaders{}, anthropicHeadersFromProviderHeaders(ProviderHeaders{name: new("only")}), inputs)
		if !slices.Equal(got, want) {
			t.Errorf("header %q: features %q, want %q", name, got, want)
		}
	}
}
