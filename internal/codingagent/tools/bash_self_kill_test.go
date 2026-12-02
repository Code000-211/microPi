package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// µPi: ports microPi's test/bash-self-kill.test.ts.
const selfKillAgentLine = "/opt/pi-harness/pi --mode json --no-session -- Save your results to /app/posterior_alpha_mean.txt and /app/analysis.R"

func killPatterns(command string) []string {
	var out []string
	for _, m := range fullMatchKillPatterns(command) {
		out = append(out, m.pattern)
	}
	return out
}

func TestFullMatchKillPatternsFindsPkillF(t *testing.T) {
	for _, command := range []string{`pkill -f "analysis.R"`, "pkill -9f analysis.R", "pkill -KILL --full -u root analysis.R", "kill $(pgrep -f analysis.R)"} {
		if got := killPatterns(command); !slices.Equal(got, []string{"analysis.R"}) {
			t.Errorf("%s: patterns = %q, want [analysis.R]", command, got)
		}
	}
}

func TestFullMatchKillPatternsLeavesPkillByNameAndListingPgrep(t *testing.T) {
	for _, command := range []string{"pkill Rscript", "pgrep -af analysis.R"} {
		if got := killPatterns(command); len(got) != 0 {
			t.Errorf("%s: patterns = %q, want none", command, got)
		}
	}
}

func TestSelfKillPatternRefusesTheTerminalBenchCommand(t *testing.T) {
	command := `sed -n '1,45p' /tmp/run.log; pkill -f "analysis.R"; sleep 1; pkill -9 -f "exec/R"; echo KILLED`
	if got, ok := selfKillPatternFor(command, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Fatalf("selfKillPatternFor = %q, %v; want analysis.R", got, ok)
	}
}

func TestSelfKillPatternLetsOtherPatternsThrough(t *testing.T) {
	for _, command := range []string{`pkill -f "exec/R"`, "pkill -f 'Rscript /app/analysis'", "pkill -xf analysis.R"} {
		if got, ok := selfKillPatternFor(command, selfKillAgentLine); ok {
			t.Errorf("%s: matched %q, want none", command, got)
		}
	}
	if _, ok := selfKillPatternFor(`pkill -f "analysis.R"`, ""); ok {
		t.Error("an unknown command line must match nothing")
	}
}

// The bash tool refuses a pkill -f whose pattern is in the agent's own command line, before running anything.
func TestBashToolRefusesSelfKill(t *testing.T) {
	line, ok := agentCommandLine()
	if !ok || line == "" {
		t.Skip("no /proc/self/cmdline")
	}
	// The test binary's own path is in its command line.
	pattern := strings.Fields(line)[0]
	pattern = pattern[strings.LastIndexByte(pattern, '/')+1:]
	bt := &BashTool{CWD: t.TempDir()}
	args, _ := json.Marshal(map[string]any{"command": "pkill -f " + pattern})
	res, err := bt.Execute(context.Background(), "", args, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || res.Text() != selfKillRefusal(pattern) {
		t.Fatalf("res = %+v, want the self-kill refusal", res)
	}
}

// µPi: guards macOS/BSD os.Args fallback when /proc/self/cmdline is unavailable or empty.
func TestResolveAgentCommandLineFallback(t *testing.T) {
	if got, ok := resolveAgentCommandLine(
		func() ([]byte, error) { return nil, errNotExistForTest },
		[]string{"upi", "-p", "inspect analysis.R"},
	); !ok || got != "upi -p inspect analysis.R" {
		t.Fatalf("fallback on missing /proc = (%q, %v), want (%q, true)", got, ok, "upi -p inspect analysis.R")
	}

	if got, ok := resolveAgentCommandLine(
		func() ([]byte, error) { return []byte{}, nil },
		[]string{"upi", "-p", "foo"},
	); !ok || got != "upi -p foo" {
		t.Fatalf("fallback on empty /proc = (%q, %v), want (%q, true)", got, ok, "upi -p foo")
	}

	if got, ok := resolveAgentCommandLine(
		func() ([]byte, error) { return []byte("/opt/upi\x00-p\x00prompt\x00"), nil },
		[]string{"other"},
	); !ok || got != "/opt/upi -p prompt" {
		t.Fatalf("/proc preferred = (%q, %v), want (%q, true)", got, ok, "/opt/upi -p prompt")
	}

	if got, ok := resolveAgentCommandLine(
		func() ([]byte, error) { return nil, errNotExistForTest },
		nil,
	); ok || got != "" {
		t.Fatalf("both empty = (%q, %v), want (\"\", false)", got, ok)
	}
}

var errNotExistForTest = &testErr{"not exist"}

type testErr struct{ msg string }

func (e *testErr) Error() string { return e.msg }

// µPi: guards -i/--ignore-case, multiple pgrep/pkill occurrences per segment, value options, and -- end-of-options.
func TestSelfKillIgnoreCaseMultiPgrepAndOptions(t *testing.T) {
	// Case-insensitive matches return the original pattern.
	for _, cmd := range []string{
		`pkill -fi ANALYSIS.R`,
		`pkill -if analysis.r`,
		`pkill -f -i ANALYSIS.R`,
		`pkill --ignore-case -f ANALYSIS.R`,
		`pkill -9fi ANALYSIS.R`,
		`pkill -fi -- --mode`,
	} {
		if _, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok {
			t.Errorf("selfKillPatternFor(%q) = false, want true", cmd)
		}
	}

	// Without -i, wrong-case pattern does not match.
	if got, ok := selfKillPatternFor(`pkill -f ANALYSIS.R`, selfKillAgentLine); ok {
		t.Errorf("pkill -f ANALYSIS.R matched %q without -i", got)
	}

	// -xfi exact + ignore-case behavior.
	if _, ok := selfKillPatternFor(`pkill -xfi analysis.r`, selfKillAgentLine); ok {
		t.Error("pkill -xfi partial pattern must not match full line")
	}
	if _, ok := selfKillPatternFor("pkill -xfi '"+strings.ToLower(selfKillAgentLine)+"'", selfKillAgentLine); !ok {
		t.Error("pkill -xfi full lowercased line must match")
	}

	// Invalid RE2 fallback with -i (substring and exact).
	if got, ok := selfKillPatternFor(`pkill -fi "[ANALYSIS"`, "run [analysis script"); !ok || got != "[ANALYSIS" {
		t.Errorf("invalid RE2 -fi = (%q, %v), want ([ANALYSIS, true)", got, ok)
	}
	if got, ok := selfKillPatternFor(`pkill -xfi "[ANALYSIS"`, "[analysis"); !ok || got != "[ANALYSIS" {
		t.Errorf("invalid RE2 -xfi = (%q, %v), want ([ANALYSIS, true)", got, ok)
	}

	// Multiple pgrep/pkill occurrences in one segment without flag bleed or duplicate extraction.
	multi := `kill $(pgrep -f nope_xyz_123) $(pgrep -f analysis.R)`
	if got := killPatterns(multi); !slices.Equal(got, []string{"nope_xyz_123", "analysis.R"}) {
		t.Fatalf("multi pgrep patterns = %q, want [nope_xyz_123 analysis.R]", got)
	}
	if got, ok := selfKillPatternFor(multi, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Fatalf("multi pgrep match = (%q, %v), want (analysis.R, true)", got, ok)
	}
	if got, ok := selfKillPatternFor(`kill $(pgrep -f nope) $(pgrep -fi ANALYSIS.R)`, selfKillAgentLine); !ok || got != "ANALYSIS.R" {
		t.Fatalf("multi pgrep -fi match = (%q, %v), want (ANALYSIS.R, true)", got, ok)
	}

	// No flag bleed across $(pgrep ...) boundaries.
	parsed := fullMatchKillPatterns(`kill $(pgrep -f foo) $(pgrep -fxi bar)`)
	if len(parsed) != 2 || parsed[0].exact || parsed[0].ignoreCase || !parsed[1].exact || !parsed[1].ignoreCase {
		t.Fatalf("flag bleed across pgrep calls: %+v", parsed)
	}

	// No duplicate extraction for sudo wrapper or pattern named "pkill".
	if got := killPatterns(`sudo pkill -f analysis.R`); !slices.Equal(got, []string{"analysis.R"}) {
		t.Fatalf("sudo pkill patterns = %q, want [analysis.R]", got)
	}
	if got := killPatterns(`pkill -f pkill`); !slices.Equal(got, []string{"pkill"}) {
		t.Fatalf("pkill -f pkill patterns = %q, want [pkill]", got)
	}

	// Value options (including attached values like -uadmin where 'i' must NOT trigger ignoreCase).
	for _, cmd := range []string{
		`kill $(pgrep -d ' ' -f analysis.R)`,
		`pkill -O 10 -f analysis.R`,
		`pkill -fu root analysis.R`,
		`pkill -furoot analysis.R`,
	} {
		if got := killPatterns(cmd); !slices.Equal(got, []string{"analysis.R"}) {
			t.Errorf("%s: patterns = %q, want [analysis.R]", cmd, got)
		}
	}
	if _, ok := selfKillPatternFor(`pkill -uadmin -f ANALYSIS.R`, selfKillAgentLine); ok {
		t.Error("pkill -uadmin -f ANALYSIS.R falsely treated 'i' in attached username as -i")
	}

	// Leading env-var assignment ending in /pkill must not mask the real pkill invocation.
	if got, ok := selfKillPatternFor(`BIN=/usr/bin/pkill pkill -f analysis.R`, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Fatalf("env-assign prefix match = (%q, %v), want (analysis.R, true)", got, ok)
	}
	if got := killPatterns(`BIN=/usr/bin/pkill`); len(got) != 0 {
		t.Fatalf("bare env-assign patterns = %q, want none", got)
	}

	// Case-insensitive signal flags must not consume -f or trigger false -i.
	for _, cmd := range []string{
		`pkill -int -f analysis.R`,
		`pkill -Int -f analysis.R`,
		`pkill -cont -f analysis.R`,
		`pkill -xcpu -f analysis.R`,
		`pkill -abrt -f analysis.R`,
		`pkill -sigterm -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -kill -f ANALYSIS.R`, selfKillAgentLine); ok {
		t.Errorf("pkill -kill -f ANALYSIS.R falsely treated 'i' in -kill as -i (matched %q)", got)
	}

	// GNU getopt_long abbreviated long options (--f, --fu, --ful, --ignore-c, --ex, --si, --pi, --u).
	for _, cmd := range []string{
		`pkill --f analysis.R`,
		`pkill --fu analysis.R`,
		`pkill --ful analysis.R`,
		`pkill --ignore-c -f ANALYSIS.R`,
		`pkill --si TERM --f analysis.R`,
		`pkill --pi /tmp/x.pid --f analysis.R`,
		`pkill --u root --f analysis.R`,
	} {
		if _, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok {
			t.Errorf("abbreviated long option selfKillPatternFor(%q) = false, want true", cmd)
		}
	}
	if got, ok := selfKillPatternFor(`pkill --ex --ful analysis.R`, selfKillAgentLine); ok {
		t.Errorf("pkill --ex --ful partial pattern matched %q, want false", got)
	}

	// Pattern "$" matches every process command line and must not be dropped as a command-substitution prefix.
	for _, cmd := range []string{
		`pkill -f '$'`,
		`pkill -f "$"`,
		`pkill -f "\$"`,
		`pkill -f \$`,
		`pkill -f $`,
		`kill $(pgrep -f '$')`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "$" {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want ($, true)", cmd, got, ok)
		}
	}

	// Outer command flags after `$(pgrep ...)` must not bleed into the inner pgrep invocation.
	if got, ok := selfKillPatternFor(`echo $(pgrep -f ANALYSIS.R) -i; kill 1`, selfKillAgentLine); ok {
		t.Errorf("outer -i flag bled into $(pgrep -f ANALYSIS.R): matched %q", got)
	}
	if got, ok := selfKillPatternFor(`echo $(pgrep -fi ANALYSIS.R); kill 1`, selfKillAgentLine); !ok || got != "ANALYSIS.R" {
		t.Errorf("inner -fi in $(pgrep -fi ANALYSIS.R) = (%q, %v), want (ANALYSIS.R, true)", got, ok)
	}
}

// µPi: guards lone "-" pattern, --g (--group) abbreviation, bash $'...' ANSI-C / $"..." quoting,
// and double-quoted "$(pgrep ...)" / "`pgrep ...`" command substitution extraction (plus escape and fuzz safety).
func TestSelfKillLoneDashGroupANSICAndQuotedSubst(t *testing.T) {
	// 1. Lone "-" is a real pattern matching any command line containing "-" (e.g. upi -p / --mode).
	for _, cmd := range []string{
		`pkill -f -`,
		`kill $(pgrep -f -)`,
		`pkill -f -- -`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "-" {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want (-, true)", cmd, got, ok)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -`, selfKillAgentLine); ok {
		t.Errorf("pkill - without -f matched %q, want false", got)
	}

	// 2. Unambiguous GNU getopt_long --group abbreviation --g.
	for _, cmd := range []string{
		`pkill --g 1000 -f analysis.R`,
		`pkill --g=1000 -f analysis.R`,
		`kill $(pgrep --g 1000 -f analysis.R)`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}

	// 3. Bash ANSI-C quoting $'...' (and locale quoting $"...") in flags, commands, and patterns.
	for _, cmd := range []string{
		`pkill $'-f' analysis.R`,
		`pkill -f $'analysis.R'`,
		`pkill $'-\x66' analysis.R`,
		`pkill -f $'anal\x79sis.R'`,
		`pkill -f $'anal\171sis.R'`,
		`pkill -f $'anal\u0079sis.R'`,
		`pkill -f $'anal\U00000079sis.R'`,
		`pkill -$'\x66' analysis.R`,
		`pkill $"-f" analysis.R`,
		`pkill -f $"analysis.R"`,
		`$'kill' "$(pgrep -f analysis.R)"`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	// Literal command substitution text inside $'...' is not executed by bash.
	if got, ok := selfKillPatternFor(`kill $'$(pgrep -f analysis.R)'`, selfKillAgentLine); ok {
		t.Errorf("literal $'$(pgrep ...)' falsely matched %q", got)
	}

	// 4. Double-quoted "$(...)" and "`...`" (and ${X:-$(...)}) command substitutions.
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{`kill "$(pgrep -f analysis.R)"`, "analysis.R"},
		{`kill "$(pgrep -f "analysis.R")"`, "analysis.R"},
		{"kill \"`pgrep -f analysis.R`\"", "analysis.R"},
		{"kill \"`pgrep -f \\\"analysis.R\\\"`\"", "analysis.R"},
		{`kill "$(pgrep -fi "ANALYSIS.R")"`, "ANALYSIS.R"},
		{`kill "$(echo "$(pgrep -f "analysis.R")")"`, "analysis.R"},
		{`kill "$(pgrep -f $'anal\x79sis.R')"`, "analysis.R"},
		{`echo "$(pkill -f analysis.R)"`, "analysis.R"},
		{`kill "${X:-$(pgrep -f analysis.R)}"`, "analysis.R"},
		{`kill ${X:-$(pgrep -f analysis.R)}`, "analysis.R"},
		{`kill "\\$(pgrep -f analysis.R)"`, "analysis.R"},
	} {
		if got, ok := selfKillPatternFor(tc.cmd, selfKillAgentLine); !ok || got != tc.want {
			t.Errorf("selfKillPatternFor(%q) = (%q, %v), want (%q, true)", tc.cmd, got, ok, tc.want)
		}
	}

	// Outer flags after double-quoted "$(...)" must not bleed inward, and escaped \$ / \` are literal.
	for _, cmd := range []string{
		`echo "$(pgrep -f ANALYSIS.R)" -i; kill 1`,
		`kill "\$(pgrep -f analysis.R)"`,
		"kill \"\\`pgrep -f analysis.R\\`\"",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Malformed, unclosed, and deeply nested inputs must never panic or hang.
	deepNested := strings.Repeat(`"$(`, 500) + `pgrep -f analysis.R` + strings.Repeat(`)"`, 500)
	for _, cmd := range []string{
		`kill "$(pgrep -f analysis.R`,
		`kill "$(pgrep -f "a`,
		"kill \"`pgrep -f analysis.R",
		`pkill -f $'\x'`,
		`pkill -f $'\u'`,
		`pkill -f $'\c'`,
		`pkill -f $'\cA'`,
		`pkill -f $'\c?'`,
		`pkill -f $'unclosed`,
		deepNested,
	} {
		_, _ = selfKillPatternFor(cmd, selfKillAgentLine)
	}
}

// µPi: guards direct two-phase decodeSelfKillANSIC escape decoding, quote boundaries, and first-NUL truncation.
func TestDecodeSelfKillANSICTwoPhase(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantEnd int
	}{
		{"trailing_ctrl_c", `\c'`, `\c`, 2},
		{"ctrl_escaped_sq_x", `\c\'x'`, "\x1c'x", 5},
		{"ctrl_double_bs", `\c\\'`, "\x1c", 4},
		{"ctrl_triple_bs_sq_x", `\c\\\'x'`, "\x1c'x", 7},
		{"ctrl_quad_bs", `\c\\\\'`, "\x1c\\", 6},
		{"ctrl_bs_sq_close", `\c\''`, "\x1c'", 4},
		{"ctrl_bs_a", `\c\a'`, "\x1ca", 4},
		{"ctrl_question", `\c?'`, "\x7f", 3},
		{"ctrl_upper_A", `\cA'`, "\x01", 3},
		{"ctrl_lower_a", `\ca'`, "\x01", 3},
		{"ctrl_zero", `\c0'`, "\x10", 3},
		{"ctrl_at_nul", `ab\c@cd'`, "ab", 7},
		{"ctrl_backtick_nul", "ab\\c`cd'", "ab", 7},
		{"ctrl_space_nul", `ab\c cd'`, "ab", 7},
		{"esc_lower_upper", `\e\E'`, "\x1b\x1b", 4},
		{"invalid_x", `\x'`, `\x`, 2},
		{"invalid_xG", `\xG'`, `\xG`, 3},
		{"hex_two_digits_max", `\x4142'`, "A42", 6},
		{"hex_nul_one_digit", `ab\x0gz'`, "ab", 7},
		{"hex_nul_two_digits", `ab\x00cd'`, "ab", 8},
		{"invalid_u", `\u'`, `\u`, 2},
		{"unicode_u41", `\u0041'`, "A", 6},
		{"unicode_U41", `\U00000041'`, "A", 10},
		{"unicode_u_nul", `ab\u0gz'`, "ab", 7},
		{"unicode_U_nul", `ab\U00000000cd'`, "ab", 14},
		{"unicode_U_overflow_safe", `\UFFFFFFFF'`, "", 10},
		{"octal_0_nul", `ab\0cd'`, "ab", 6},
		{"octal_000_nul", `ab\000cd'`, "ab", 8},
		{"octal_400_mod256_nul", `ab\400cd'`, "ab", 8},
		{"octal_401_mod256", `\401'`, "\x01", 4},
		{"octal_777_mod256", `\777'`, "\xff", 4},
		{"octal_stops_before_8", `a\08b'`, "a", 5},
		{"non_octal_8_literal", `\8'`, `\8`, 2},
		{"literal_nul_truncates", "ab\x00cd'", "ab", 5},
		{"line_cont_kept_literal", "a\\\nb'", "a\\\nb", 4},
		{"unclosed_plain", `abc`, "abc", 3},
		{"unclosed_escaped_sq", `abc\'`, "abc'", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dst []byte
			end := decodeSelfKillANSIC(tc.input, 0, &dst)
			if string(dst) != tc.want || end != tc.wantEnd {
				t.Fatalf("decodeSelfKillANSIC(%q) = (%q, %d), want (%q, %d)", tc.input, string(dst), end, tc.want, tc.wantEnd)
			}
		})
	}
}

// µPi: guards unified explicit-stack selfKillLexer across ANSI-C NUL truncation, comment/inWord
// isolation (Iter 3 regression), backticks, double-quoted "${...}", case...esac, heredocs,
// empty patterns, arithmetic, redirects, line continuations, and 5000-deep O(n) stress inputs.
func TestSelfKillUnifiedLexerAndEdgeCases(t *testing.T) {
	// Group A: ANSI-C two-phase boundary and NUL truncation in commands, flags, and patterns.
	for _, cmd := range []string{
		`echo $'\c' && pkill -f analysis.R`,
		`echo $'\c\'x' && pkill -f analysis.R`,
		`echo $'\c\\' && pkill -f analysis.R`,
		`echo $'\c\\\'x' && pkill -f analysis.R`,
		`echo $'\c\\\\' && pkill -f analysis.R`,
		`echo $'\c\'' && pkill -f analysis.R`,
		`echo $'\\''x' && pkill -f analysis.R`,
		`echo $'\'' && pkill -f analysis.R`,
		`pkill -f $'analysis.R\0garbage'`,
		`pkill -f $'analysis.R\00garbage'`,
		`pkill -f $'analysis.R\000garbage'`,
		`pkill -f $'analysis.R\400garbage'`,
		`pkill -f $'analysis.R\x0garbage'`,
		`pkill -f $'analysis.R\x00garbage'`,
		`pkill -f $'analysis.R\u0garbage'`,
		`pkill -f $'analysis.R\u0000garbage'`,
		`pkill -f $'analysis.R\U00000000garbage'`,
		`pkill -f $'analysis.R\c@garbage'`,
		"pkill -f $'analysis.R\\c`garbage'",
		`pkill -f $'analysis.R\c garbage'`,
		`pkill -f $'anal\x00IGNORE'ysis.R`,
		`pkill -f $'anal\0IGNORE'ysis.R`,
		`pkill -f $'anal\400IGNORE'ysis.R`,
		`pkill -f $'anal\u0000IGNORE'ysis.R`,
		`pkill -f $'anal\U00000000IGNORE'ysis.R`,
		`pkill -f $'anal\c@IGNORE'ysis.R`,
		`pkill $'-f\x00u' analysis.R`,
		`$'pkill\x00XXXX' -f analysis.R`,
		`$'pk\c@JUNK'ill -f analysis.R`,
		`kill "$(pgrep -f $'analysis.R\x00XXXX')"`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group A selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}

	// Group B: Comments & inWord isolation (guards Iter 3 regression on $(...)#, "$(...)"#, ${...}#).
	for _, cmd := range []string{
		`echo "$(echo $(true)#)"; pkill -f analysis.R`,
		`echo "$(echo "$(true)"#)"; pkill -f analysis.R`,
		`echo "$(echo ${X:-$(true)}#)"; pkill -f analysis.R`,
		"echo \"$( (true)#comment\n)\"; pkill -f analysis.R",
		"echo \"$( ((1))#comment\n)\"; pkill -f analysis.R",
		"echo \"$( (true)#)\npkill -f analysis.R)\"",
		`echo "$(echo $((1+1))#)"; pkill -f analysis.R`,
		`echo "$(echo $[1+1]#)"; pkill -f analysis.R`,
		`echo "$(cat <(true)#)"; pkill -f analysis.R`,
		"echo \"$(a=(1 2)#comment\ntrue)\"; pkill -f analysis.R",
		`echo $(true)#; pkill -f analysis.R`,
		"echo `true`#; pkill -f analysis.R",
		`echo $((1+1))#; pkill -f analysis.R`,
		`echo $[1+1]#; pkill -f analysis.R`,
		`echo <(true)#; pkill -f analysis.R`,
		`echo \#; pkill -f analysis.R`,
		`echo a\ #notcomment; pkill -f analysis.R`,
		`echo "$(echo a\ #notcomment)"; pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group B match selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	for _, cmd := range []string{
		`echo "$( (true)#comment )"; pkill -f analysis.R`,
		`echo "$( ((1))#comment )"; pkill -f analysis.R`,
		`(true)#pkill -f analysis.R`,
		`# pkill -f analysis.R`,
		`echo ok; # pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group B no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group C: Backticks (unquoted, double-quoted, inside ${...}, multi-level nested, line continuations).
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"kill `echo \\`pgrep -f analysis.R\\``", "analysis.R"},
		{"kill `pgrep -f \\\\$`", "$"},
		{"kill `pgrep -f \\$'\\x61nalysis.R'`", "analysis.R"},
		{"kill `pgrep \\$'-f' analysis.R`", "analysis.R"},
		{"kill \"`echo \\`echo \\\\\\`pgrep -f analysis.R\\\\\\`\\``\"", "analysis.R"},
		{"kill \"${X:-`pgrep -f analysis.R`}\"", "analysis.R"},
		{"kill `p\\\ngrep -f analysis.R`", "analysis.R"},
	} {
		if got, ok := selfKillPatternFor(tc.cmd, selfKillAgentLine); !ok || got != tc.want {
			t.Errorf("Group C selfKillPatternFor(%q) = (%q, %v), want (%q, true)", tc.cmd, got, ok, tc.want)
		}
	}
	for _, cmd := range []string{
		"echo `pgrep -f ANALYSIS.R` -i; kill 1",
		"kill \"\\`pgrep -f analysis.R\\`\"",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group C no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group D: ${...} and double-quoted "${...}" nesting.
	for _, cmd := range []string{
		`X="${UNSET:-"'"}"; pkill -f analysis.R`,
		`X=""; kill "${X:+"'"}$(pgrep -f analysis.R)"`,
		`echo "${X:-"a"}" && pkill -f analysis.R`,
		`echo ${X:-"${Y:-"a"}"} && pkill -f analysis.R`,
		`echo "${X:-'}'}" && pkill -f analysis.R`,
		`echo "${X:-$'}'}" && pkill -f analysis.R`,
		`echo "${X:-"}"}" && pkill -f analysis.R`,
		`echo "${X:-\}}" && pkill -f analysis.R`,
		`echo "${UNSET:-'a"b'}"; pkill -f analysis.R`,
		`echo "${UNSET:-'a\'}" && pkill -f analysis.R`,
		`kill "${X:-'$(pgrep -f analysis.R)'}"`,
		`kill "${X:-$'$(pgrep -f analysis.R)'}"`,
		"kill \"${X:-'`pgrep -f analysis.R`'}\"",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group D selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	for _, cmd := range []string{
		`kill ${X:-'$(pgrep -f analysis.R)'}`,
		`kill ${X:-$'$(pgrep -f analysis.R)'}`,
		`kill "${X:-'\$(pgrep -f analysis.R)'}"`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group D no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group E: case statements inside $(...), ${...}, <(...), nested, extglob, comments, and keywords.
	for _, cmd := range []string{
		`kill "$(case x in a) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in (a) pgrep -f analysis.R ;; esac)"`,
		`kill ${X:-$(case x in a) pgrep -f analysis.R ;; esac)}`,
		`kill "$(case x in a|b) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in (a|b) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case a in @(a|b)) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in a) echo 1 ;& b) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in a) echo 1 ;;& b) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in a) pgrep -f analysis.R ; esac)"`,
		"kill \"$(case x in a)\npgrep -f analysis.R\nesac)\"",
		`kill "$(case x in a) echo esac; pgrep -f analysis.R ;; b) echo 2 ;; esac)"; pkill -f nope`,
		`echo "$(echo case; echo ok)"; pkill -f analysis.R`,
		`kill "$(case x in a) case y in b) pgrep -f analysis.R ;; esac ;; esac)"`,
		`kill "$(case x in a) (true); pgrep -f analysis.R ;; esac)"`,
		`kill "$(if true; then case x in a) pgrep -f analysis.R ;; esac; fi)"`,
		`kill "$(case x in a|esac) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in (esac) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case x in "esac") pgrep -f analysis.R ;; esac)"`,
		"kill \"$(case x in #comment )\n a) pgrep -f analysis.R ;; #comment2 )\n esac)\"",
		`cat <(case x in a) pgrep -f analysis.R ;; esac) | xargs kill`,
		"kill \"$(case\nx\nin\na) pgrep -f analysis.R ;; esac)\"",
		`echo "$(case)"; pkill -f analysis.R`,
		`echo "$(case x)"; pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group E selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}

	// Group F: Heredocs inside $(...), <<-, quoted vs unquoted expansion, comments after delim.
	for _, cmd := range []string{
		"kill \"$(cat <<EOF\n)\nEOF\npgrep -f analysis.R)\"",
		"kill \"$(cat <<-EOF\n\t)\n\tEOF\npgrep -f analysis.R)\"",
		"kill \"$(cat <<'EOF'\n)\nEOF\npgrep -f analysis.R)\"",
		"kill \"$(cat <<\\EOF\n)\nEOF\npgrep -f analysis.R)\"",
		"kill \"$(cat <<A; cat <<B\n)\nA\n)\nB\npgrep -f analysis.R)\"",
		"kill \"$(cat <<EOF # comment )\n)\nEOF\npgrep -f analysis.R)\"",
		"cat <<EOF\n$(pkill -f analysis.R)\nEOF",
		"cat <<EOF\n`pkill -f analysis.R`\nEOF",
		"kill \"$(cat <<EOF\n)\n$(pgrep -f analysis.R)\nEOF\n)\"",
		"echo \"$(case x in x) cat <<EOF\n)\n;;\nesac\nEOF\necho ok ;; esac)\"; pkill -f analysis.R",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group F selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	for _, cmd := range []string{
		"cat <<'EOF'\n$(pkill -f analysis.R)\nEOF",
		"cat <<\"EOF\"\n$(pkill -f analysis.R)\nEOF",
		"cat <<\\EOF\n$(pkill -f analysis.R)\nEOF",
		"cat <<E'O'F\n$(pkill -f analysis.R)\nEOF",
		"cat <<$'EOF'\n$(pkill -f analysis.R)\nEOF",
		"cat <<EOF\n\\$(pkill -f analysis.R)\nEOF",
		"cat <<EOF\npkill -f analysis.R\nEOF",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group F no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group G: Empty pattern "", placeholder wildcard safety, arithmetic, line continuations,
	// env append +=, >&file redirect, quoted FD digits, and stress tests.
	for _, cmd := range []string{
		`pkill -f ""`,
		`pkill -f ''`,
		`pkill -f $''`,
		`pkill -f $""`,
		`pkill -f $'\x00junk'`,
		`pkill -f -- ""`,
		`pkill -fi ""`,
		`kill $(pgrep -f "")`,
		`kill "$(pgrep -f '')"`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "" {
			t.Errorf("Group G empty-pattern selfKillPatternFor(%q) = (%q, %v), want (\"\", true)", cmd, got, ok)
		}
	}

	// Must NOT match: exact empty pattern, missing pattern, dynamic substitutions (even when
	// the agent prompt literally mentions `foo`, $(...), ${...}, and (...)).
	promptWithMetachars := selfKillAgentLine + " debug `foo` $(...) ${...} (abc)"
	for _, cmd := range []string{
		`pkill -xf ""`,
		`pkill -xfi ""`,
		`pkill -f`,
		`pkill -f --`,
		`pkill -f "${SAFE_VAR}"`,
		`pkill -f ${UNSET_VAR}`,
		`pkill -f "$(echo safe_worker)"`,
		"pkill -f \"`echo safe_worker`\"",
		`pkill -f "$((1+2))"`,
		`pkill -f "$[1+2]"`,
		`a=(pkill -f analysis.R)`,
		``,
		"   \t\n",
		`# empty`,
	} {
		if got, ok := selfKillPatternFor(cmd, promptWithMetachars); ok {
			t.Errorf("Group G no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}
	if _, ok := selfKillPatternFor(`pkill -f ""`, ""); ok {
		t.Error(`selfKillPatternFor('pkill -f ""', "") = true, want false`)
	}

	// Arithmetic, line continuations, += env prefix, >&file redirect, quoted FD digits, array subst.
	for _, cmd := range []string{
		"echo $(( 1 << 2 ))\npkill -f analysis.R",
		"echo \"$(( 1 << 2 ))\"\npkill -f analysis.R",
		"(( 1 << 2 ))\npkill -f analysis.R",
		`kill "$(( $(pgrep -f analysis.R) + 0 ))"`,
		`kill "$[ $(pgrep -f analysis.R) + 0 ]"`,
		`kill "$((echo a); (pgrep -f analysis.R))"`,
		`((echo a); (pkill -f analysis.R))`,
		`kill -9 $(pgrep -f analysis.R)`,
		`pgrep -f analysis.R | xargs kill -9`,
		`xargs kill < <(pgrep -f analysis.R)`,
		`cat <<< "$(pkill -f analysis.R)"`,
		"p\\\nkill -f analysis.R",
		"pkill -f \"anal\\\nysis.R\"",
		`VAR+=/bin/pkill pkill -f analysis.R`,
		`>&/tmp/pkill pkill -f analysis.R`,
		`a=( $(pkill -f analysis.R) )`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group G extra selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -f "123">out`, "upi -p run 123"); !ok || got != "123" {
		t.Errorf(`quoted FD digit pkill -f "123">out = (%q, %v), want (123, true)`, got, ok)
	}
	if got, ok := selfKillPatternFor(`pkill -f 123>out`, "upi -p run 123"); ok {
		t.Errorf(`unquoted FD digit pkill -f 123>out matched (%q, true), want false`, got)
	}

	// Verify selfKillRefusal formatting for empty vs non-empty patterns.
	if got := selfKillRefusal(""); !strings.Contains(got, "`-f ''`") {
		t.Errorf("selfKillRefusal(\"\") = %q, want `-f ''`", got)
	}
	wantNonEmpty := "Not run: `-f analysis.R` matches the command line of the agent itself (it holds the task's text), so it would end this session. Stop the process by its PID instead (from `pgrep -af 'analysis.R'`, choosing the right one, or `$!` after starting it), or use a pattern only that process's command line has."
	if got := selfKillRefusal("analysis.R"); got != wantNonEmpty {
		t.Errorf("selfKillRefusal(\"analysis.R\") = %q, want %q", got, wantNonEmpty)
	}

	// Pathological & deep-nesting O(n) stress tests (explicit stack, zero overflow, never loses sync).
	deepSync := strings.Repeat(`"$(`, 500) + `echo ok` + strings.Repeat(`)"`, 500) + `; pkill -f analysis.R`
	if got, ok := selfKillPatternFor(deepSync, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Errorf("500-deep sync selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
	}
	deepInner := `kill ` + strings.Repeat(`"$(`, 1000) + `pgrep -f analysis.R` + strings.Repeat(`)"`, 1000)
	if got, ok := selfKillPatternFor(deepInner, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Errorf("1000-deep inner selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
	}
	deepParens := strings.Repeat(`(`, 5000) + `true` + strings.Repeat(`)`, 5000) + `; pkill -f analysis.R`
	if got, ok := selfKillPatternFor(deepParens, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Errorf("5000-deep parens trailing selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
	}
	deepParensInner := strings.Repeat(`(`, 5000) + `pkill -f analysis.R` + strings.Repeat(`)`, 5000)
	if got, ok := selfKillPatternFor(deepParensInner, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Errorf("5000-deep parens inner selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
	}
	// Zero-rewind $(( stress + unclosed inputs must complete fast with zero panics.
	for _, cmd := range []string{
		strings.Repeat(`$((`, 1000) + `a);` + strings.Repeat(`)`, 1000),
		`case x in a) echo hi; esac`,
		`case x in a) unclosed`,
		"cat <<EOF\nunterminated",
		`echo ${UNCLOSED`,
		`echo $'unclosed`,
		"echo `unclosed",
		`echo $((unclosed`,
		`echo $[unclosed`,
	} {
		_, _ = selfKillPatternFor(cmd, selfKillAgentLine)
	}
}

type recordingBashOps struct {
	calls int
}

func (r *recordingBashOps) Exec(_ context.Context, _, _ string, _ BashOperationsExecOptions) (BashOperationsResult, error) {
	r.calls++
	return BashOperationsResult{ExitCode: new(0)}, nil
}

// µPi: guards BashTool.Execute refusing `pkill -f ""` without invoking underlying shell Ops.
func TestBashToolRefusesEmptyPatternSelfKill(t *testing.T) {
	line, ok := agentCommandLine()
	if !ok || line == "" {
		t.Skip("no agent command line")
	}
	rec := &recordingBashOps{}
	bt := &BashTool{
		CWD:        t.TempDir(),
		Operations: &RemoteBashOperations{Local: rec},
	}
	args, _ := json.Marshal(map[string]any{"command": `pkill -f ""`})
	res, err := bt.Execute(context.Background(), "", args, nil)
	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if rec.calls != 0 {
		t.Fatalf("Exec called %d times, want 0", rec.calls)
	}
	if !res.IsError || !res.Thrown {
		t.Fatalf("res = %+v, want IsError=true Thrown=true", res)
	}
	if res.Text() != selfKillRefusal("") || !strings.Contains(res.Text(), "`-f ''`") {
		t.Fatalf("res.Text() = %q, want %q", res.Text(), selfKillRefusal(""))
	}
}

// µPi: guards Iteration 5 self-kill hardening — 2-byte placeholder RE2 quantifier safety & NUL-free
// refusal text, strict O(N) multi-occurrence fullMatchKillPatterns, backtick \" inside nested
// "${...}", complete case/compound/[[ ... ]]/prefix/for-header/for((...))/arith-split grammar,
// unquoted { and } in argument position, named-FD redirects, POSIX \<LF> line continuations,
// and RFC 2279 UTF-8 ANSI-C decoding.
func TestSelfKillIter5EdgeCases(t *testing.T) {
	// Group 1: 2-byte placeholder RE2 quantifiers & selfKillRefusal sanitization.
	for _, cmd := range []string{
		`pkill -f "${SAFE_WORKER}*"`,
		`pkill -f "${SAFE_WORKER}?"`,
		`pkill -f "${SAFE_WORKER}{0,5}"`,
		`pkill -f "$(echo safe_worker)*"`,
		`pkill -f "$(echo safe_worker)+"`,
		`pkill -f "analysis.R${SAFE_SUFFIX}?"`,
		`pkill -f "analysis.R${SAFE_SUFFIX}{0,1}"`,
		`pkill -f "[${SAFE_WORKER}"`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group 1 quantifier FP selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -f "analysis.R|$(echo safe)"`, selfKillAgentLine); !ok || got != "analysis.R|<subst>" || strings.Contains(got, "\x00") {
		t.Fatalf(`Group 1 alternation match = (%q, %v), want ("analysis.R|<subst>", true) with no NUL`, got, ok)
	}
	refusalAlt := selfKillRefusal("analysis.R|" + selfKillSubstPlaceholder)
	if strings.Contains(refusalAlt, "\x00") ||
		!strings.Contains(refusalAlt, "`-f analysis.R|<subst>`") ||
		!strings.Contains(refusalAlt, "`pgrep -af 'analysis.R|<subst>'`") {
		t.Fatalf("selfKillRefusal(alt) = %q, want sanitized <subst> with zero NUL bytes", refusalAlt)
	}
	if got, ok := selfKillPatternFor(`pkill -f "(${SAFE_WORKER})*"`, selfKillAgentLine); !ok || strings.Contains(got, "\x00") {
		t.Fatalf(`Group 1 grouped star match = (%q, %v), want sanitized match`, got, ok)
	}
	refusalNul := selfKillRefusal("\x00")
	if strings.Contains(refusalNul, "\x00") || !strings.Contains(refusalNul, "`-f ''`") {
		t.Fatalf("selfKillRefusal(NUL) = %q, want `-f ''` with zero NUL bytes", refusalNul)
	}

	// Group 2: Multi-occurrence fullMatchKillPatterns & strict O(N) bitmask memoization.
	for _, cmd := range []string{
		`find . -maxdepth 0 ! -name pkill -exec pkill -f analysis.R \;`,
		`find . -name pkill -exec pkill -f analysis.R +`,
		`find . -maxdepth 0 -exec pkill -f analysis.R \; -exec true \;`,
		`find . -exec pkill -f nope \; -exec pkill -f analysis.R \;`,
		`sudo -u pkill pkill -f analysis.R`,
		`env FOO=pkill pkill -f analysis.R`,
		`env -u pkill pkill -f analysis.R`,
		`xargs -I pkill pkill -f analysis.R`,
		`xargs -I pkill -x -r pkill -f analysis.R`,
		`echo pkill pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group 2 selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	if got := killPatterns(`pkill -f analysis.R; pkill -f other`); !slices.Equal(got, []string{"analysis.R", "other"}) {
		t.Errorf("multi-segment patterns = %q, want [analysis.R other]", got)
	}
	if got := killPatterns(`pkill -f pkill`); !slices.Equal(got, []string{"pkill"}) {
		t.Errorf("pkill -f pkill patterns = %q, want [pkill]", got)
	}
	if got := killPatterns(`pkill -u pkill -f analysis.R`); !slices.Equal(got, []string{"analysis.R"}) {
		t.Errorf("pkill -u pkill patterns = %q, want [analysis.R]", got)
	}
	if got := killPatterns(`sudo pkill -u pkill -f analysis.R`); !slices.Equal(got, []string{"analysis.R"}) {
		t.Errorf("sudo pkill -u pkill patterns = %q, want [analysis.R]", got)
	}
	if got := killPatterns(`find . -name pkill -exec pkill -f pkill \;`); !slices.Equal(got, []string{"pkill"}) {
		t.Errorf("find -exec pkill -f pkill patterns = %q, want [pkill]", got)
	}
	promptMentioningPkill := "upi -p 'Fix the pkill guard in bash_self_kill.go'"
	for _, cmd := range []string{
		`sudo -u pkill pkill -f unrelated_worker`,
		`env -u pkill pkill -f unrelated_worker`,
		`xargs -I pkill pkill -f unrelated_worker`,
		`find . -maxdepth 0 ! -name pkill -exec pkill -f unrelated_worker \;`,
	} {
		if got, ok := selfKillPatternFor(cmd, promptMentioningPkill); ok {
			t.Errorf("Group 2 wrapper FP selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -x -u pkill -f analysis.R`, selfKillAgentLine); ok {
		t.Errorf("pkill -x -u pkill -f analysis.R = (%q, true), want false", got)
	}
	t.Run("linear_time_repeated_pkill_wrapper_3000", func(t *testing.T) {
		cmd := "echo " + strings.Repeat("pkill -x -u ", 3000) + "pkill -f analysis.R"
		start := time.Now()
		got, ok := selfKillPatternFor(cmd, selfKillAgentLine)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("3000 repeated pkill wrapper took %v, want < 2s (O(N))", d)
		}
		if !ok || got != "analysis.R" {
			t.Fatalf("3000 repeated pkill wrapper = (%q, %v), want (analysis.R, true)", got, ok)
		}
	})

	// Group 3: Backtick \" inside nested double quotes inside "${...}", $"...", and heredocs.
	for _, cmd := range []string{
		"echo \"${UNSET:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}\"",
		"echo \"${UNSET:-${U2:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}}\"",
		"echo \"${UNSET:-$\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}\"",
		"echo \"${UNSET:-\"x${U2:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}\"}\"",
		"echo ${UNSET:-\"x${U2:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}\"}",
		"cat <<EOF\n${UNSET:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}\nEOF",
		"cat <<EOF\n\"`echo \\\"a; pkill -f analysis.R #\\\"`\"\nEOF",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group 3 match selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	for _, cmd := range []string{
		"echo \"`echo \\\"a; pkill -f analysis.R #\\\"`\"",
		"echo ${UNSET:-\"`echo \\\"a; pkill -f analysis.R #\\\"`\"}",
		"echo \"${UNSET:-\"$(echo \"`echo \\\"a; pkill -f analysis.R #\\\"`\")\"}\"",
		"echo \"${UNSET:-'$(echo \"`echo \\\"a; pkill -f analysis.R #\\\"`\")'}\"",
		"echo $\"`echo \\\"a; pkill -f analysis.R #\\\"`\"",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group 3 no-match selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group 4: Complete case grammar, compound commands, [[ ... ]], prefixes, for-header, for((...)), arith split.
	for _, cmd := range []string{
		`echo "$(case x in a) (true) esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) (true)esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) ((1)) esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) ((1))esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) { true; } esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) { (true) } esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) case y in b) true;; esac esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) if true; then true; fi esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) if true; then (true) fi esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) for i in 1; do true; done esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) while false; do true; done esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) until true; do true; done esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) select i in 1; do break; done esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) [[ 1 == 1 ]] esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) [[ a == a && esac == esac ]] esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) [[ a == a && case == case ]] esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) [[ ( a == a ) && esac == esac ]] esac)"; pkill -f analysis.R`,
		`echo "$(case x in a) [[ -n $(pkill -f analysis.R) ]] esac)"`,
		`echo "$([[ a == a && case == in ]] || echo '"')"; pkill -f analysis.R`,
		`echo "$([[ a == b || case == in ]] || echo '"')"; pkill -f analysis.R`,
		`echo "$([[ ( case == in ) ]] || echo '"')"; pkill -f analysis.R`,
		`echo "$([[ a < b && case == in ]] || echo '"')"; pkill -f analysis.R`,
		`echo "$([[ a == a && ! case == in ]] && echo '"')"; pkill -f analysis.R`,
		`echo "$([[ a == ']]' && case == in ]] || echo '"')"; pkill -f analysis.R`,
		`echo "$([[(a == a) ]] && echo '"')"; pkill -f analysis.R`,
		`echo "$([[ (a == a)]] && echo '"')"; pkill -f analysis.R`,
		`echo "$(case x in a) f() { true; } esac)"; pkill -f analysis.R`,
		`echo "$(if (true) then case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(if ((1)) then case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(if ((1))then case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(if { true; } then case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(if false; then (true) else case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(if false; then (true) elif case x in a) echo '"' ;; esac; then true; fi)"; pkill -f analysis.R`,
		`echo "$(if [[ 1 == 1 ]] then case x in a) echo '"' ;; esac; fi)"; pkill -f analysis.R`,
		`echo "$(while ((0)) do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(while [[ 0 == 1 ]] do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(until ((1)) do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(for (( i=0; i < 1; i++ )) do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(for((i=0;i<1;i++)) do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(for (( i=0; i < 1; i++ )) { case x in a) echo '"' ;; esac; })"; pkill -f analysis.R`,
		`echo "$(for (( i=0; i < 1; i++ )){ case x in a) echo '"' ;; esac; })"; pkill -f analysis.R`,
		`echo "$(for i do case x in a) echo '"' ;; esac; done)"; pkill -f analysis.R`,
		`echo "$(select i do case x in a) echo '"' ;; esac; break; done <<<1)"; pkill -f analysis.R`,
		`echo "$( { (true) } )"; pkill -f analysis.R`,
		`kill "$(case b in(a) echo 1 ;; b) pgrep -f analysis.R ;; esac)"`,
		`echo "$(case x in(a) echo hi ;; b) echo '"' ;; esac)"; pkill -f analysis.R`,
		`kill "$(case b in(a|b) pgrep -f analysis.R ;; esac)"`,
		`kill "$(case esac in(esac) pgrep -f analysis.R ;; esac)"`,
		`echo "$(time case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(time -p case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(time -- case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(time -p -- case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(time -p ! case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(! time -p case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`time -p pkill -f analysis.R`,
		`echo "$(coproc case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(coproc myp case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(coproc "myp" case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(coproc myp { case x in a) echo '"' ;; esac; })"; pkill -f analysis.R`,
		`coproc pkill -f analysis.R`,
		`echo "$(f() case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(f()case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(f () case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(f ( ) case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(f(){ case x in a) echo '"' ;; esac; })"; pkill -f analysis.R`,
		"echo \"$(f()\ncase x in a) echo '\"' ;; esac)\"; pkill -f analysis.R",
		`echo "$(function f case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(function f() case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(function f () case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(function f()case x in a) echo '"' ;; esac)"; pkill -f analysis.R`,
		`echo "$(function f(){ case x in a) echo '"' ;; esac; })"; pkill -f analysis.R`,
		"echo \"$(function f\ncase x in a) echo '\"' ;; esac)\"; pkill -f analysis.R",
		`echo "$( (( (true); case x in a) echo 1 ;; b) echo 2 ;; c) echo '"' ;; esac ) ) )"; pkill -f analysis.R`,
		`echo "$( (( (true) && case x in a) echo 1 ;; b) echo 2 ;; c) echo '"' ;; esac ) ) )"; pkill -f analysis.R`,
		`echo "$( (( case = in )); echo '"' )"; pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group 4 selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	kwLine := "upi -p 'test esac fi done time coproc function case [[ ]] { } then else do for select'"
	for _, kw := range []string{"esac", "fi", "done", "time", "coproc", "function", "case", "]]", "[[", "then", "else", "do", "for", "select"} {
		if got, ok := selfKillPatternFor("pkill -f "+kw, kwLine); !ok || got != kw {
			t.Errorf("Group 4 keyword arg pkill -f %s = (%q, %v), want (%q, true)", kw, got, ok, kw)
		}
	}

	// Group 5: Unquoted { and } in argument position, # non-delim ({#, }#, >&1#), and named FDs.
	braceLine := "upi -p 'fix func() { return }'"
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{`pkill -f }`, "}"},
		{`pkill -f '}'`, "}"},
		{`pkill -f {`, "{"},
		{`pkill -f '{'`, "{"},
	} {
		if got, ok := selfKillPatternFor(tc.cmd, braceLine); !ok || got != tc.want {
			t.Errorf("Group 5 brace arg selfKillPatternFor(%q) = (%q, %v), want (%q, true)", tc.cmd, got, ok, tc.want)
		}
	}
	for _, cmd := range []string{
		`{ pkill -f analysis.R; }`,
		`echo "$( { case x in a) echo '"' ;; esac; } )"; pkill -f analysis.R`,
		`echo {#; pkill -f analysis.R`,
		`echo }#; pkill -f analysis.R`,
		`echo hi >&1#; pkill -f analysis.R`,
		`pkill >&1#a -f analysis.R`,
		`pkill {fd}>/dev/null -f analysis.R`,
		`pkill {fd}<>/dev/null -f analysis.R`,
		`pkill {fd[0]}>/dev/null -f analysis.R`,
		`{fd}>/dev/null pkill -f analysis.R`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group 5 extra selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}

	// Group 6: POSIX \<LF> line continuations (and live bash 5.2 non-continuation controls).
	for _, cmd := range []string{
		"echo $\\\n(pkill -f analysis.R)",
		"echo $\\\n\\\n(pkill -f analysis.R)",
		"echo \"a$\\\n(pkill -f analysis.R)\"",
		"echo \"$\\\n{X:-'a\\\"b'}\"; pkill -f analysis.R",
		"$\\\n'pkill' -f analysis.R",
		"pkill -f $\\\n'analysis.R'",
		"pkill -f $\\\n\"analysis.R\"",
		"echo \"$\\\n[$(pkill -f analysis.R)+0]\"",
		"echo \"$\\\n(\\\n($(pkill -f analysis.R)+0)\\\n)\"",
		"cat <<EOF\n$\\\n(pkill -f analysis.R)\nEOF",
		"cat <<EOF\n$\\\n{X:-$(pkill -f analysis.R)}\nEOF",
		"cat <\\\n<EOF\n'\nEOF\npkill -f analysis.R",
		"cat <<\\\n-EOF\n\t'\n\tEOF\npkill -f analysis.R",
		"cat <<-\\\nEOF\n\t'\n\tEOF\npkill -f analysis.R",
		"cat <<\\\nEOF\n'\nEOF\npkill -f analysis.R",
		"cat <<E\\\nOF\n'\nEOF\npkill -f analysis.R",
		"cat <<E\\\nOF\n$(pkill -f analysis.R)\nEOF",
		"cat <\\\n(pgrep -f analysis.R) | xargs kill",
		"echo <\\\n(true)#; pkill -f analysis.R",
		"(\\\n(1 << 2))\npkill -f analysis.R",
		"echo \"$(ca\\\nse x in a) echo '\"' ;\\\n; es\\\nac)\"; pkill -f analysis.R",
		"echo \"$(case x i\\\nn\\\n(a) echo '\"' ;; esac)\"; pkill -f analysis.R",
		"echo \"$(case x in a) [\\\n[ 1 == 1 ]\\\n] es\\\nac)\"; pkill -f analysis.R",
		"echo \"$(f(\\\n)\\\n{ case x in a) echo '\"' ;; esac; })\"; pkill -f analysis.R",
		"true &\\\n& pkill -f analysis.R",
		"false |\\\n| pkill -f analysis.R",
		"echo a 2>\\\n&1; pkill -f analysis.R",
		"a=($\\\n(pkill -f analysis.R))",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "analysis.R" {
			t.Errorf("Group 6 line-cont selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", cmd, got, ok)
		}
	}
	for _, cmd := range []string{
		"echo \"$\\\r\n(pkill -f analysis.R)\"",
		"echo \"${UNSET:-'$\\\n(pkill -f analysis.R)'}\"",
		"echo '$\\\n(pkill -f analysis.R)'",
		"echo $'$\\\n(pkill -f analysis.R)'",
		"echo \"\\$\\\n(pkill -f analysis.R)\"",
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group 6 non-cont selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}

	// Group 7: RFC 2279 1-to-6-byte UTF-8 ANSI-C decoding & non-FP / TP verification.
	for _, tc := range []struct {
		input string
		want  string
	}{
		{`\u0001'`, "\x01"},
		{`\u007F'`, "\x7f"},
		{`\u0080'`, "\xc2\x80"},
		{`\u07FF'`, "\xdf\xbf"},
		{`\u0800'`, "\xe0\xa0\x80"},
		{`\uD7FF'`, "\xed\x9f\xbf"},
		{`\uD800'`, "\xed\xa0\x80"},
		{`\uDFFF'`, "\xed\xbf\xbf"},
		{`\uE000'`, "\xee\x80\x80"},
		{`\uFFFF'`, "\xef\xbf\xbf"},
		{`\U00010000'`, "\xf0\x90\x80\x80"},
		{`\U0010FFFF'`, "\xf4\x8f\xbf\xbf"},
		{`\U00110000'`, "\xf4\x90\x80\x80"},
		{`\U001FFFFF'`, "\xf7\xbf\xbf\xbf"},
		{`\U00200000'`, "\xf8\x88\x80\x80\x80"},
		{`\U03FFFFFF'`, "\xfb\xbf\xbf\xbf\xbf"},
		{`\U04000000'`, "\xfc\x84\x80\x80\x80\x80"},
		{`\U7FFFFFFF'`, "\xfd\xbf\xbf\xbf\xbf\xbf"},
		{`\U80000000xyz'`, "xyz"},
		{`\UFFFFFFFFxyz'`, "xyz"},
		{`\u0000abc'`, ""},
	} {
		var dst []byte
		decodeSelfKillANSIC(tc.input, 0, &dst)
		if string(dst) != tc.want {
			t.Errorf("decodeSelfKillANSIC(%q) = %x, want %x", tc.input, dst, tc.want)
		}
	}
	for _, cmd := range []string{
		`pkill -f $'\uD800'`,
		`pkill -f $'\U00110000'`,
		`pkill -f $'\U7FFFFFFF'`,
		`pkill -f $'anal\uD800ysis.R'`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Errorf("Group 7 RFC2279 non-FP selfKillPatternFor(%q) = (%q, true), want false", cmd, got)
		}
	}
	for _, cmd := range []string{
		`pkill -f $'\U80000000'`,
		`pkill -f $'\UFFFFFFFF'`,
	} {
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); !ok || got != "" {
			t.Errorf("Group 7 >=0x80000000 empty match selfKillPatternFor(%q) = (%q, %v), want (\"\", true)", cmd, got, ok)
		}
	}
	if got, ok := selfKillPatternFor(`pkill -f $'anal\U80000000ysis.R'`, selfKillAgentLine); !ok || got != "analysis.R" {
		t.Errorf("Group 7 >=0x80000000 continue match = (%q, %v), want (analysis.R, true)", got, ok)
	}
}

// µPi: guards BashTool.Execute end-to-end refusal of wrapper multi-pkill & sanitized placeholder
// refusals, and non-refusal of dynamic quantifier patterns like "${SAFE_WORKER}*".
func TestBashToolIter5SelfKillEndToEnd(t *testing.T) {
	line, ok := agentCommandLine()
	if !ok || line == "" {
		t.Skip("no agent command line")
	}
	pattern := strings.Fields(line)[0]
	pattern = pattern[strings.LastIndexByte(pattern, '/')+1:]

	// 1. find ! -name pkill -exec pkill -f <pattern> \; MUST be refused without calling Exec.
	rec := &recordingBashOps{}
	bt := &BashTool{
		CWD:        t.TempDir(),
		Operations: &RemoteBashOperations{Local: rec},
	}
	args, _ := json.Marshal(map[string]any{"command": `find . -maxdepth 0 ! -name pkill -exec pkill -f ` + pattern + ` \;`})
	res, err := bt.Execute(context.Background(), "", args, nil)
	if err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}
	if rec.calls != 0 || !res.IsError || res.Text() != selfKillRefusal(pattern) {
		t.Fatalf("find -exec pkill: calls=%d isErr=%v text=%q", rec.calls, res.IsError, res.Text())
	}

	// 2. Dynamic substitution with alternation MUST refuse with sanitized <subst> and ZERO NUL bytes.
	argsAlt, _ := json.Marshal(map[string]any{"command": `pkill -f "` + pattern + `|$(echo safe)"`})
	resAlt, err := bt.Execute(context.Background(), "", argsAlt, nil)
	if err != nil {
		t.Fatalf("Execute(alt) returned unexpected error: %v", err)
	}
	if rec.calls != 0 || !resAlt.IsError || strings.Contains(resAlt.Text(), "\x00") || !strings.Contains(resAlt.Text(), "<subst>") {
		t.Fatalf("alt refusal: calls=%d isErr=%v text=%q", rec.calls, resAlt.IsError, resAlt.Text())
	}

	// 3. pkill -f "${SAFE_WORKER}*" MUST NOT false-positive (Exec MUST be invoked once).
	argsSafe, _ := json.Marshal(map[string]any{"command": `pkill -f "${SAFE_WORKER}*"`})
	resSafe, err := bt.Execute(context.Background(), "", argsSafe, nil)
	if err != nil {
		t.Fatalf("Execute(safe) returned unexpected error: %v", err)
	}
	if rec.calls != 1 || resSafe.IsError {
		t.Fatalf("safe quantifier command: calls=%d isErr=%v text=%q", rec.calls, resSafe.IsError, resSafe.Text())
	}
}

// µPi: guards O(1) cached heredocOwnerIdx against Theta(N^2) stack walks on deeply nested frames
// enclosing newlines or heredoc operators, and verifies heredoc ownership across in-place
// skFrameArith->skFrameCmdSubst and skFrameArithCmd->skFrameSubshell transitions.
func TestSelfKillHeredocOwnerO1AndArithDemotion(t *testing.T) {
	t.Run("linear_time_nested_subshells_newlines_4000", func(t *testing.T) {
		cmd := strings.Repeat("( ", 4000) + strings.Repeat("\n", 4000) + strings.Repeat(") ", 4000) + "; pkill -f analysis.R"
		start := time.Now()
		got, ok := selfKillPatternFor(cmd, selfKillAgentLine)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("4000 nested subshells + newlines took %v, want < 2s (O(N))", d)
		}
		if !ok || got != "analysis.R" {
			t.Fatalf("selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
		}
	})
	t.Run("linear_time_nested_case_newlines_4000", func(t *testing.T) {
		cmd := strings.Repeat("case x in a) ", 4000) + strings.Repeat("\n", 4000) + strings.Repeat(";; esac ", 4000) + "; pkill -f analysis.R"
		start := time.Now()
		got, ok := selfKillPatternFor(cmd, selfKillAgentLine)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("4000 nested case + newlines took %v, want < 2s (O(N))", d)
		}
		if !ok || got != "analysis.R" {
			t.Fatalf("selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
		}
	})
	t.Run("linear_time_nested_subshells_cond_newlines_4000", func(t *testing.T) {
		cmd := strings.Repeat("( ", 4000) + "[[ a == a" + strings.Repeat("\n", 4000) + " ]]" + strings.Repeat(") ", 4000) + "; pkill -f analysis.R"
		start := time.Now()
		got, ok := selfKillPatternFor(cmd, selfKillAgentLine)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("4000 nested subshells + [[ ... ]] newlines took %v, want < 2s (O(N))", d)
		}
		if !ok || got != "analysis.R" {
			t.Fatalf("selfKillPatternFor = (%q, %v), want (analysis.R, true)", got, ok)
		}
	})
	t.Run("linear_time_nested_subshells_heredoc_ops_4000", func(t *testing.T) {
		cmd := strings.Repeat("( ", 4000) + strings.Repeat("<<E ", 4000) + strings.Repeat(") ", 4000)
		start := time.Now()
		if got, ok := selfKillPatternFor(cmd, selfKillAgentLine); ok {
			t.Fatalf("selfKillPatternFor = (%q, true), want false", got)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("4000 nested subshells + <<E ops took %v, want < 2s (O(N))", d)
		}
	})

	// Heredoc ownership after in-place skFrameArith -> skFrameCmdSubst demotions/splits
	// and skFrameArithCmd -> skFrameSubshell splits.
	for _, tc := range []struct {
		name string
		cmd  string
	}{
		{
			"arith_semi_split_heredoc_expand",
			"echo \"$(( (true); cat <<EOF\n)\n$(pgrep -f analysis.R)\nEOF\n ))\" ; kill 1",
		},
		{
			"arith_semi_split_heredoc_skip_quote",
			"echo \"$(( (true); cat <<EOF\n)\n)\n\"\nEOF\n ))\" ; pkill -f analysis.R",
		},
		{
			"arith_rparen_demote_heredoc_expand",
			"echo \"$(( (true) ); cat <<EOF\n)\n$(pgrep -f analysis.R)\nEOF\n)\" ; kill 1",
		},
		{
			"arith_rparen_demote_heredoc_skip_quote",
			"echo \"$(( (true) ); cat <<EOF\n)\n\"\nEOF\n)\" ; pkill -f analysis.R",
		},
		{
			"arith_case_split_heredoc_expand",
			"echo \"$(( case x in a) cat <<EOF\n)\n$(pgrep -f analysis.R)\nEOF\n;; esac ))\" ; kill 1",
		},
		{
			"arith_case_split_heredoc_skip_quote",
			"echo \"$(( case x in a) cat <<EOF\n)\n)\n\"\nEOF\n;; esac ))\" ; pkill -f analysis.R",
		},
		{
			"arith_cmd_semi_split_preserves_outer_heredoc_owner",
			"echo \"$( cat <<OUTER; (( (true); echo hi\n)\n)\n\"\nOUTER\n )) )\" ; pkill -f analysis.R",
		},
		{
			"arith_cmd_case_split_preserves_outer_heredoc_owner",
			"echo \"$( cat <<OUTER; (( case x in a) echo hi\n)\n)\n\"\nOUTER\n;; esac )) )\" ; pkill -f analysis.R",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := selfKillPatternFor(tc.cmd, selfKillAgentLine); !ok || got != "analysis.R" {
				t.Fatalf("selfKillPatternFor(%q) = (%q, %v), want (analysis.R, true)", tc.cmd, got, ok)
			}
		})
	}
}
