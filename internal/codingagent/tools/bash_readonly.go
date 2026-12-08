package tools

import (
	"regexp"
	"strings"
)

// IsReadOnlyCommand reports whether a bash command only reads, so it may start while the model's message is still streaming: an early run that is
// then dropped (an abort, a retried stream, other final arguments) must leave nothing behind.
//
// Deliberately narrow: commands from a fixed list, with the options that write or run other programs refused, joined by |, &&, || and ;,
// optionally after cd. No redirections, command or process substitution, backgrounding, variable assignments or line breaks. Anything else runs
// as usual, after the message.
//
// µPi: ports microPi's bash-read-only.ts.
func IsReadOnlyCommand(command string) bool {
	segments, ok := tokenizeReadOnly(strings.TrimSpace(command))
	if !ok || len(segments) == 0 {
		return false
	}
	for i, words := range segments {
		if len(words) == 0 || !readsOnly(words, i == 0) {
			return false
		}
	}
	return true
}

// IsReadOnlyCommandStateful reports whether a bash command only reads when shell state persists
// across calls: unlike IsReadOnlyCommand, a leading `cd` mutates session cwd and is disallowed.
// µPi: prevents speculative early execution from racing or mutating ShellState.
func IsReadOnlyCommandStateful(command string) bool {
	segments, ok := tokenizeReadOnly(strings.TrimSpace(command))
	if !ok || len(segments) == 0 {
		return false
	}
	for _, words := range segments {
		if len(words) == 0 || !readsOnly(words, false) {
			return false
		}
	}
	return true
}

var findWrites = regexp.MustCompile(`^-(exec|execdir|ok|okdir|delete|fprint|fprint0|fprintf|fls)$`)

// hasShortOption reports whether arg is a short option token (single leading "-", not "--")
// containing any flag byte in flags, covering standalone (-C), clustered (-bC, -Cm), and attached (-oout, -Ovim).
func hasShortOption(arg, flags string) bool {
	return len(arg) >= 2 && arg[0] == '-' && arg[1] != '-' && strings.ContainsAny(arg[1:], flags)
}

// isLongOptionPrefix reports whether arg is an unambiguous long-option prefix of fullOpt
// (at least minPrefix), ignoring any "=value" suffix. Covers GNU getopt_long and git
// parse-options abbreviations (e.g. --op=... for --open-files-in-pager, --o=... for --output).
func isLongOptionPrefix(arg, fullOpt, minPrefix string) bool {
	opt, _, _ := strings.Cut(arg, "=")
	return strings.HasPrefix(opt, minPrefix) && strings.HasPrefix(fullOpt, opt)
}

// readOnlyRefusedOptions are the options that make an otherwise reading command write a file or run another program.
var readOnlyRefusedOptions = map[string]func(arg string) bool{
	"tail": func(a string) bool {
		return isLongOptionPrefix(a, "--follow", "--f") || hasShortOption(a, "fF")
	},
	"sort": func(a string) bool {
		return isLongOptionPrefix(a, "--output", "--o") ||
			isLongOptionPrefix(a, "--compress-program", "--co") ||
			hasShortOption(a, "o")
	},
	// file -C (including clustered -bC, -Cm) compiles a magic file.
	"file": func(a string) bool {
		return isLongOptionPrefix(a, "--compile", "--co") || hasShortOption(a, "C")
	},
	// tree -o (including clustered -ao, attached -oout) writes output to a file.
	"tree": func(a string) bool {
		return isLongOptionPrefix(a, "--output", "--o") || hasShortOption(a, "o")
	},
	// rg --pre runs a preprocessor and --hostname-bin executes a command to resolve {host} hyperlinks.
	"rg": func(a string) bool {
		return strings.HasPrefix(a, "--pre") || a == "--hostname-bin" || strings.HasPrefix(a, "--hostname-bin=")
	},
	"find": func(a string) bool { return findWrites.MatchString(a) },
}

var readOnlyCommands = map[string]struct{}{
	"cat": {}, "head": {}, "tail": {}, "ls": {}, "wc": {}, "pwd": {}, "echo": {}, "stat": {}, "file": {}, "du": {}, "df": {}, "tree": {},
	"realpath": {}, "readlink": {}, "basename": {}, "dirname": {}, "which": {}, "nl": {}, "cut": {}, "sort": {}, "comm": {}, "diff": {},
	"cmp": {}, "md5sum": {}, "sha1sum": {}, "sha256sum": {}, "grep": {}, "egrep": {}, "fgrep": {}, "rg": {}, "find": {}, "jq": {},
	"true": {}, "false": {}, "date": {}, "uname": {}, "whoami": {}, "id": {},
}

// gitReadSubcommands are the git subcommands that only read the repository.
var gitReadSubcommands = map[string]struct{}{
	"status": {}, "log": {}, "diff": {}, "show": {}, "blame": {}, "ls-files": {}, "ls-tree": {}, "rev-parse": {}, "describe": {},
	"shortlog": {}, "grep": {}, "cat-file": {},
}

var (
	goDocSafeFlags     = map[string]struct{}{"all": {}, "c": {}, "cmd": {}, "ex": {}, "short": {}, "src": {}, "u": {}}
	goVersionSafeFlags = map[string]struct{}{"m": {}, "v": {}, "json": {}}
)

// scanSimpleParamExpansion accepts only bare ${IDENT} (identical in bash semantics to $IDENT),
// rejecting side-effecting, default/alternate, subscript, slice, and indirect expansions.
func scanSimpleParamExpansion(command string, openBrace int) (int, bool) {
	j := openBrace + 1
	if j >= len(command) {
		return 0, false
	}
	c := command[j]
	if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' {
		return 0, false
	}
	j++
	for j < len(command) {
		c = command[j]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			j++
			continue
		}
		break
	}
	if j >= len(command) || command[j] != '}' {
		return 0, false
	}
	return j, true
}

// scanANSICQuote decodes $'...' into dst while rejecting hex, octal, unicode, and control escapes
// that could smuggle refused option flags past static inspection.
func scanANSICQuote(command string, from int, dst *strings.Builder) (int, bool) {
	for j := from; j < len(command); j++ {
		switch command[j] {
		case '\n', '\r':
			return 0, false
		case '\'':
			return j, true
		case '\\':
			if j+1 >= len(command) {
				return 0, false
			}
			j++
			switch command[j] {
			case 'a':
				dst.WriteByte('\a')
			case 'b':
				dst.WriteByte('\b')
			case 'e', 'E':
				dst.WriteByte(0x1b)
			case 'f':
				dst.WriteByte('\f')
			case 'n':
				dst.WriteByte('\n')
			case 'r':
				dst.WriteByte('\r')
			case 't':
				dst.WriteByte('\t')
			case 'v':
				dst.WriteByte('\v')
			case '\\', '\'', '"', '?':
				dst.WriteByte(command[j])
			case 'x', 'u', 'U', 'c', '0', '1', '2', '3', '4', '5', '6', '7', '\n', '\r':
				return 0, false
			default:
				dst.WriteByte('\\')
				dst.WriteByte(command[j])
			}
		default:
			dst.WriteByte(command[j])
		}
	}
	return 0, false
}

// tokenizeReadOnly splits a command into unquoted operator-separated segments; ok is false for
// syntax this check refuses (redirections, command/process substitutions, subshells, brace expansion,
// complex parameter expansions, backgrounding, comments, line breaks, or unclosed quotes).
func tokenizeReadOnly(command string) ([][]string, bool) {
	var segments [][]string
	var words []string
	var word strings.Builder
	inWord := false

	endWord := func() {
		if inWord {
			words = append(words, word.String())
		}
		word.Reset()
		inWord = false
	}
	endSegment := func() bool {
		endWord()
		if len(words) == 0 {
			return false
		}
		segments = append(segments, words)
		words = nil
		return true
	}

	for i := 0; i < len(command); i++ {
		switch c := command[i]; c {
		case '\n', '\r', '<', '>', '`', '(', ')', '{', '}':
			return nil, false
		case '\'':
			// Single quotes take no escapes: the quote ends at the next '.
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			inner := command[i+1 : i+1+end]
			if strings.ContainsAny(inner, "\n\r") {
				return nil, false
			}
			word.WriteString(inner)
			inWord = true
			i += end + 1
		case '"':
			// In double quotes a backslash escapes only ", \, $ and ` (bash).
			// Unescaped `, $(, $((, and complex ${...} are rejected inside double quotes.
			closed := false
			for j := i + 1; j < len(command); j++ {
				switch command[j] {
				case '\n', '\r', '`':
					return nil, false
				case '\\':
					if j+1 >= len(command) {
						return nil, false
					}
					next := command[j+1]
					if next == '\n' || next == '\r' {
						return nil, false
					}
					if strings.IndexByte("\"\\$`", next) >= 0 {
						word.WriteByte(next)
						j++
					} else {
						word.WriteByte('\\')
					}
				case '$':
					if j+1 < len(command) {
						switch command[j+1] {
						case '(', '[':
							return nil, false
						case '{':
							endBrace, ok := scanSimpleParamExpansion(command, j+1)
							if !ok {
								return nil, false
							}
							word.WriteString(command[j : endBrace+1])
							j = endBrace
							continue
						}
					}
					word.WriteByte('$')
				case '"':
					inWord = true
					i = j
					closed = true
				default:
					word.WriteByte(command[j])
				}
				if closed {
					break
				}
			}
			if !closed {
				return nil, false
			}
		case '$':
			if i+1 < len(command) {
				switch command[i+1] {
				case '\'':
					end, ok := scanANSICQuote(command, i+2, &word)
					if !ok {
						return nil, false
					}
					inWord = true
					i = end
					continue
				case '"', '(', '[':
					return nil, false
				case '{':
					endBrace, ok := scanSimpleParamExpansion(command, i+1)
					if !ok {
						return nil, false
					}
					word.WriteString(command[i : endBrace+1])
					inWord = true
					i = endBrace
					continue
				}
			}
			word.WriteByte('$')
			inWord = true
		case '#':
			if !inWord {
				// A comment: what follows is not run, but this check does not read it as the shell does.
				return nil, false
			}
			word.WriteByte('#')
		case ' ', '\t':
			endWord()
		case ';':
			if !endSegment() {
				return nil, false
			}
		case '|':
			if i+1 < len(command) && command[i+1] == '|' {
				i++
			}
			if !endSegment() {
				return nil, false
			}
		case '&':
			if i+1 < len(command) && command[i+1] == '&' {
				i++
				if !endSegment() {
					return nil, false
				}
			} else {
				return nil, false
			}
		case '\\':
			if i+1 >= len(command) || command[i+1] == '\n' || command[i+1] == '\r' {
				return nil, false
			}
			word.WriteByte(command[i+1])
			inWord = true
			i++
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if !endSegment() {
		return nil, false
	}
	return segments, true
}

func goReadOnlyArgs(args []string, allowed map[string]struct{}, allowC bool) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		// Go's flag package accepts -flag and --flag (not ---flag).
		flag := strings.TrimPrefix(a, "-")
		flag = strings.TrimPrefix(flag, "-")
		if allowC && flag == "C" {
			if i+1 >= len(args) {
				return false
			}
			i++
			continue
		}
		if allowC && strings.HasPrefix(flag, "C=") {
			if len(flag) == 2 {
				return false
			}
			continue
		}
		if eq := strings.IndexByte(flag, '='); eq >= 0 {
			val := flag[eq+1:]
			if val != "true" && val != "false" && val != "1" && val != "0" {
				return false
			}
			flag = flag[:eq]
		}
		if _, ok := allowed[flag]; !ok {
			return false
		}
	}
	return true
}

// dateReadOnlyArgs reports whether arguments to date only read the clock/time.
// GNU/POSIX/BSD date sets the system clock via -s/--set or any positional operand
// not starting with '+' (such as `date 010100002020` or `date -- 010100002020`).
func dateReadOnlyArgs(args []string) bool {
	endOfOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if endOfOpts {
			if !strings.HasPrefix(a, "+") {
				return false
			}
			continue
		}
		if a == "--" {
			endOfOpts = true
			continue
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if !strings.HasPrefix(a, "+") {
				return false
			}
			continue
		}
		if strings.HasPrefix(a, "--") {
			if isLongOptionPrefix(a, "--set", "--s") {
				return false
			}
			if !strings.Contains(a, "=") &&
				(isLongOptionPrefix(a, "--date", "--da") ||
					isLongOptionPrefix(a, "--file", "--f") ||
					isLongOptionPrefix(a, "--reference", "--ref") ||
					isLongOptionPrefix(a, "--rfc-3339", "--rfc-3")) {
				if i+1 >= len(args) {
					return false
				}
				i++
			}
			continue
		}
		for j := 1; j < len(a); j++ {
			switch a[j] {
			case 's':
				return false
			case 'd', 'f', 'r':
				if j == len(a)-1 {
					if i+1 >= len(args) {
						return false
					}
					i++
				}
				// Attached value (e.g. -dyesterday, -rfile.txt) consumes the rest of this token.
				j = len(a)
			case 'I':
				// -I[FMT] takes only an optional attached format (e.g. -Iseconds), never the next argument.
				j = len(a)
			}
		}
	}
	return true
}

func readsOnly(words []string, first bool) bool {
	name, args := words[0], words[1:]
	if name == "" || strings.Contains(name, "=") {
		return false
	}
	// cd dir && ...: the shell's own folder, gone with it.
	if name == "cd" {
		return first && len(args) <= 1
	}
	if name == "git" {
		i := 0
		for i < len(args) && (args[i] == "--no-pager" || args[i] == "-C") {
			if args[i] == "-C" {
				i += 2
			} else {
				i++
			}
		}
		if i >= len(args) {
			return false
		}
		sub := args[i]
		if _, ok := gitReadSubcommands[sub]; !ok {
			return false
		}
		// --output=<file> writes; -O/--open-files-in-pager opens a pager; --ext-diff/--textconv/--filters run external commands.
		for _, a := range args[i+1:] {
			if a == "--" {
				break
			}
			if isLongOptionPrefix(a, "--output", "--ou") ||
				hasShortOption(a, "O") ||
				isLongOptionPrefix(a, "--open-files-in-pager", "--op") ||
				isLongOptionPrefix(a, "--ext-diff", "--ext") ||
				isLongOptionPrefix(a, "--textconv", "--textc") ||
				isLongOptionPrefix(a, "--filters", "--fil") ||
				(sub == "cat-file" && (isLongOptionPrefix(a, "--textconv", "--t") || isLongOptionPrefix(a, "--filters", "--fi"))) {
				return false
			}
		}
		return true
	}
	if name == "go" {
		if len(args) == 0 {
			return false
		}
		switch args[0] {
		case "doc":
			return goReadOnlyArgs(args[1:], goDocSafeFlags, true)
		case "version":
			return goReadOnlyArgs(args[1:], goVersionSafeFlags, false)
		default:
			return false
		}
	}
	if _, ok := readOnlyCommands[name]; !ok {
		return false
	}
	if name == "date" {
		return dateReadOnlyArgs(args)
	}
	refused := readOnlyRefusedOptions[name]
	if refused == nil {
		return true
	}
	// find treats -- as a path/expression separator without disabling -delete/-exec primaries.
	stopAtDoubleDash := name != "find"
	for _, a := range args {
		if stopAtDoubleDash && a == "--" {
			break
		}
		if refused(a) {
			return false
		}
	}
	return true
}
