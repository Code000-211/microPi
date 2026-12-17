package codingagent

import (
	"testing"
)

// Pi runs /reload and /fork only for their exact text; PiG's approved additive arguments are /reload --explain (D21) and, for Session.DispatchSlash,
// the entry id of /fork. A mutant that drops either additive rule, or that lets /fork take an argument interactively, fails here.
func TestSlashAdditiveArgumentsStayOutsidePiLines(t *testing.T) {
	registry := NewSlashRegistry()
	for _, tc := range []struct {
		line     string
		headless bool
		builtin  string
		args     string
	}{
		{"/reload", false, "reload", ""},
		{"/reload --explain", false, "reload", "--explain"},
		{"/reload explain", false, "reload", "explain"},
		{"/reload now", false, "", ""},
		{"/fork", false, "fork", ""},
		{"/fork abc123", false, "", ""},
		{"/fork abc123", true, "fork", "abc123"},
		{"/fork   ", true, "fork", ""},
		{"/session x", true, "", ""},
	} {
		match, ok := registry.match(tc.line, tc.headless)
		got := ""
		if ok && match.Builtin != nil {
			got = match.Builtin.Name
		}
		if got != tc.builtin || (got != "" && match.Args != tc.args) {
			t.Errorf("match(%q, headless %v) = builtin %q args %q, want %q %q", tc.line, tc.headless, got, match.Args, tc.builtin, tc.args)
		}
	}
}
