// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseArgsMaxTokens(t *testing.T) {
	cases := []struct {
		args    []string
		want    int
		wantSet bool
		wantWrn bool
	}{
		{[]string{}, 0, false, false},
		{[]string{"--max-tokens", "4000000"}, 4_000_000, true, false},
		{[]string{"--max-tokens", "4M"}, 4_000_000, true, false},
		{[]string{"--max-tokens", "4m"}, 4_000_000, true, false},
		{[]string{"--max-tokens", "500k"}, 500_000, true, false},
		{[]string{"--max-tokens=4_000_000"}, 4_000_000, true, false},
		{[]string{"--max-tokens", "0"}, 0, true, false},
		{[]string{"--max-tokens", "bogus"}, 0, false, true},
		{[]string{"--max-tokens=-5k"}, 0, false, true},
		{[]string{"--max-tokens"}, 0, false, true},
	}
	for _, tc := range cases {
		flags := parseArgs(tc.args)
		if flags.MaxTokens != tc.want || flags.maxTokensSet != tc.wantSet {
			t.Errorf("%v: got (MaxTokens=%d, set=%v), want (%d, %v)", tc.args, flags.MaxTokens, flags.maxTokensSet, tc.want, tc.wantSet)
		}
		hasWarn := false
		for _, d := range flags.Diagnostics {
			if d.Type == "warning" && strings.Contains(d.Message, "--max-tokens") {
				hasWarn = true
			}
		}
		if hasWarn != tc.wantWrn {
			t.Errorf("%v: hasWarn=%v, want %v (diagnostics=%+v)", tc.args, hasWarn, tc.wantWrn, flags.Diagnostics)
		}
	}
}

func TestMaxTokensEnvFallback(t *testing.T) {
	t.Setenv("MICROPI_MAX_TOKENS", "2m")
	got, diag := resolveMaxTokens(parseArgs(nil))
	if got != 2_000_000 || diag != nil {
		t.Fatalf("env fallback: got (%d, %+v), want (2000000, nil)", got, diag)
	}

	// Explicit --max-tokens 0 overrides MICROPI_MAX_TOKENS.
	got, diag = resolveMaxTokens(parseArgs([]string{"--max-tokens", "0"}))
	if got != 0 || diag != nil {
		t.Fatalf("explicit 0 override: got (%d, %+v), want (0, nil)", got, diag)
	}

	t.Setenv("MICROPI_MAX_TOKENS", "invalid")
	got, diag = resolveMaxTokens(parseArgs(nil))
	if got != 0 || diag == nil || diag.Type != "warning" {
		t.Fatalf("invalid env: got (%d, %+v), want (0, warning)", got, diag)
	}
}

func TestMaxTokensHelpText(t *testing.T) {
	var buf bytes.Buffer
	printHelp(&buf, false)
	text := buf.String()
	for _, want := range []string{"--max-tokens <N>", "MICROPI_MAX_TOKENS", "default: 0/unlimited"} {
		if !strings.Contains(text, want) {
			t.Errorf("help text missing %q", want)
		}
	}
}
