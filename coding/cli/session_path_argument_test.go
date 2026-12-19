package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Pi main.ts:251-255 resolves a --session argument that contains a path
// separator or ends in .jsonl with resolvePath(arg, cwd) (utils/paths.ts:77-106),
// whether or not the file exists: Git Bash drive paths are converted on
// Windows, a leading ~ expands to the home directory, file URLs become paths,
// and Node path.resolve handles rooted and drive-relative Windows paths.
// SessionManager.open (session-manager.ts:1763-1782) then keeps the launch cwd
// and the file's directory, and _setSessionFile (session-manager.ts:1050-1054)
// starts a new session that persists at the explicit path.
func TestResolveStartupSessionSelectionOpensMissingSessionPath(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	launchCWD := t.TempDir()
	base := canonicalStartupDir(launchCWD)
	absolute := filepath.Join(t.TempDir(), "absolute.jsonl")
	fileURLTarget := filepath.Join(t.TempDir(), "file url.jsonl")
	type pathCase struct {
		arg  string
		want string
	}
	cases := []pathCase{
		{arg: absolute, want: absolute},
		{arg: filepath.Join("nested", "relative.jsonl"), want: filepath.Join(base, "nested", "relative.jsonl")},
		{arg: "bare.jsonl", want: filepath.Join(base, "bare.jsonl")},
		{arg: "~/tilde.jsonl", want: filepath.Join(home, "tilde.jsonl")},
		{arg: "file:///" + strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(fileURLTarget), " ", "%20"), "/"), want: fileURLTarget},
	}
	if runtime.GOOS == "windows" {
		volume := filepath.VolumeName(base)
		processCWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		msysTarget := filepath.Join(t.TempDir(), "msys.jsonl")
		msysVolume := filepath.VolumeName(msysTarget)
		cases = append(cases,
			pathCase{arg: `~\tilde-backslash.jsonl`, want: filepath.Join(home, "tilde-backslash.jsonl")},
			// Node resolves a rooted path without a drive on the process cwd's drive.
			pathCase{arg: `\pig-rooted-session.jsonl`, want: filepath.VolumeName(processCWD) + `\pig-rooted-session.jsonl`},
			// A drive-relative path on the launch drive resolves against the launch cwd.
			pathCase{arg: volume + "drive-relative.jsonl", want: filepath.Join(base, "drive-relative.jsonl")},
			pathCase{arg: "/" + strings.ToLower(msysVolume[:1]) + filepath.ToSlash(msysTarget[len(msysVolume):]), want: msysTarget},
		)
	}
	for _, tc := range cases {
		got, err := resolveStartupSessionSelection(Args{Session: tc.arg}, launchCWD, "")
		if err != nil {
			t.Fatalf("--session %s: %v", tc.arg, err)
		}
		if got.resumePath != tc.want {
			t.Fatalf("--session %s: resumePath = %q, want %q", tc.arg, got.resumePath, tc.want)
		}
		if got.runtimeCWD != base {
			t.Fatalf("--session %s: runtimeCWD = %q, want %q", tc.arg, got.runtimeCWD, base)
		}
		if got.sessionDir != filepath.Dir(tc.want) {
			t.Fatalf("--session %s: sessionDir = %q, want %q", tc.arg, got.sessionDir, filepath.Dir(tc.want))
		}
		if _, err := os.Stat(tc.want); !os.IsNotExist(err) {
			t.Fatalf("--session %s: selection created the file early: %v", tc.arg, err)
		}
	}
}

// Pi's resolveSessionPath lets fileURLToPath throw, and main does not catch it:
// Node reports the uncaught error headed by its name, code and message, and
// exits 1. --fork resolves its argument the same way.
func TestResolveStartupSessionSelectionReportsFileURLError(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", t.TempDir())
	want := "TypeError [ERR_INVALID_FILE_URL_PATH]: File URL path must not include encoded / characters"
	if runtime.GOOS == "windows" {
		want = `TypeError [ERR_INVALID_FILE_URL_PATH]: File URL path must not include encoded \ or / characters`
	}
	for _, flags := range []Args{{Session: "file:///a%2Fb.jsonl"}, {Fork: "file:///a%2Fb.jsonl"}} {
		_, err := resolveStartupSessionSelection(flags, t.TempDir(), t.TempDir())
		if err == nil {
			t.Fatalf("flags=%+v: no error", flags)
		}
		if got := formatStartupSessionError(err, true); got != want {
			t.Fatalf("flags=%+v: error = %q, want %q", flags, got, want)
		}
	}
}
