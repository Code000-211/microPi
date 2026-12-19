package codingagent

import (
	"os"
	"testing"
)

// pi: packages/coding-agent/src/core/experimental.ts

// Ports test/experimental.test.ts: PI_EXPERIMENTAL enables experimental features only when it is exactly "1". The PiG-only PIG_EXPERIMENTAL
// spelling is cleared so the cases isolate Pi's variable.
func TestAreExperimentalFeaturesEnabledMatchesPi(t *testing.T) {
	t.Setenv("PIG_EXPERIMENTAL", "")
	cases := []struct {
		name  string
		value string
		set   bool
		want  bool
	}{
		{"unset", "", false, false},
		{"empty", "", true, false},
		{"one", "1", true, true},
		{"zero", "0", true, false},
		{"true is not 1", "true", true, false},
		{"padded one is not 1", " 1 ", true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.set {
				t.Setenv("PI_EXPERIMENTAL", c.value)
			} else {
				t.Setenv("PI_EXPERIMENTAL", "")
				_ = os.Unsetenv("PI_EXPERIMENTAL")
			}
			if got := AreExperimentalFeaturesEnabled(); got != c.want {
				t.Fatalf("PI_EXPERIMENTAL=%q (set=%v): %v, want %v", c.value, c.set, got, c.want)
			}
		})
	}
}
