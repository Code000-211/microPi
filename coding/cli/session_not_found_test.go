package cli

import (
	"testing"
)

// Pi main.ts:251-281 returns one not_found result for an unmatched ID/prefix; both session and fork print the same diagnostic at lines 385 and 409.
func TestMissingSessionArgumentDiagnostic(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	for _, flags := range []Args{{Session: "nosuch-id"}, {Fork: "nosuch-id"}, {Session: "no'such"}, {Fork: "no'such"}} {
		arg := flags.Session
		if arg == "" {
			arg = flags.Fork
		}
		_, err := resolveStartupSessionSelection(flags, t.TempDir(), t.TempDir())
		want := "No session found matching '" + arg + "'"
		if err == nil || err.Error() != want {
			t.Errorf("flags=%+v error=%v, want %q", flags, err, want)
		}
	}
}
