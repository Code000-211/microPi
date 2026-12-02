package tools

// µPi: ports microPi's bash-self-kill.ts. Whether a bash command would kill the agent itself: `pkill -f` (and `pgrep -f`
// feeding `kill`) match a pattern against the whole command line of every process, and the agent's own holds its prompt
// when it was given on the command line, as in `upi -p "…"` and in benchmark runs. A task that mentions a file, say
// `analysis.R`, and a model that stops its script with `pkill -f analysis.R` stopped the agent with it. The bash tool
// refuses such a command and says how to stop the process instead.

import (
	"os"
	"regexp"
	"strings"
	"sync"
)

// selfKillShortValueOptions are short pkill/pgrep options that take a separate value argument.
var selfKillShortValueOptions = map[string]bool{
	"-u": true, "-U": true, "-g": true, "-G": true, "-P": true, "-s": true, "-t": true, "-F": true,
	"-d": true, "-O": true, "-q": true, "-r": true,
}

// selfKillLongValuePrefixes lists [fullOption, minUnambiguousPrefix] for pkill/pgrep long options
// that take a value argument (covering GNU getopt_long abbreviations such as --si, --pi, --u).
var selfKillLongValuePrefixes = [][2]string{
	{"--signal", "--si"},
	{"--pidfile", "--pi"},
	{"--nslist", "--ns"},
	{"--euid", "--eu"},
	{"--uid", "--u"},
	{"--pgroup", "--pg"},
	{"--group", "--g"},
	{"--parent", "--pa"},
	{"--session", "--se"},
	{"--terminal", "--t"},
	{"--delimiter", "--d"},
	{"--older", "--older"},
	{"--queue", "--q"},
	{"--runstates", "--ru"},
	{"--cgroup", "--cg"},
}

// selfKillShortValueFlags are single-letter pkill/pgrep options that take an argument
// (either attached as the remainder of the token or as the next argv element).
const selfKillShortValueFlags = "uUgGPstFdOqr"

// selfKillSignalNames are POSIX/Linux/BSD signal names accepted case-insensitively by pkill
// (with or without a leading SIG prefix). None collide with pkill short-flag clusters such as -fi/-if/-fxi.
var selfKillSignalNames = map[string]struct{}{
	"HUP": {}, "INT": {}, "QUIT": {}, "ILL": {}, "TRAP": {}, "ABRT": {}, "IOT": {},
	"BUS": {}, "EMT": {}, "FPE": {}, "KILL": {}, "USR1": {}, "SEGV": {}, "USR2": {},
	"PIPE": {}, "ALRM": {}, "TERM": {}, "STKFLT": {}, "CHLD": {}, "CLD": {},
	"CONT": {}, "STOP": {}, "TSTP": {}, "TTIN": {}, "TTOU": {}, "URG": {},
	"XCPU": {}, "XFSZ": {}, "VTALRM": {}, "PROF": {}, "WINCH": {}, "IO": {},
	"POLL": {}, "PWR": {}, "INFO": {}, "SYS": {}, "RTMIN": {}, "RTMAX": {},
}

var (
	killWordRE      = regexp.MustCompile(`\bkill\b|\bpkill\b|\bxargs\b`)
	numericSignalRE = regexp.MustCompile(`^-\d+$`)
	ownCommandLine  string
	ownCommandOnce  sync.Once
	ownCommandFound bool
)

func isSelfKillSignalFlag(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	if numericSignalRE.MatchString(arg) {
		return true
	}
	upper := strings.TrimPrefix(strings.ToUpper(arg[1:]), "SIG")
	if _, ok := selfKillSignalNames[upper]; ok {
		return true
	}
	if rest, ok := strings.CutPrefix(upper, "RTMIN+"); ok && digitsOnlyRE.MatchString(rest) {
		return true
	}
	if rest, ok := strings.CutPrefix(upper, "RTMAX-"); ok && digitsOnlyRE.MatchString(rest) {
		return true
	}
	return false
}

func isSelfKillLongValueOption(arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	for _, spec := range selfKillLongValuePrefixes {
		if isLongOptionPrefix(arg, spec[0], spec[1]) {
			return true
		}
	}
	return false
}

const (
	maxSelfKillBacktickDepth = 16
	// selfKillSubstPlaceholder is a 2-byte O(1) non-wildcard sentinel written into an enclosing word
	// when a dynamic substitution ($(...), ${...}, `...`, $((...)), $[...], <(...), inline (...))
	// closes. Two NUL bytes ensure postfix RE2 quantifiers (*, ?, {0,n}) only quantify the second
	// byte while the first NUL remains mandatory (preventing false positives on "${SAFE}*" or
	// "analysis.R${SAFE}?"), keep dynamic arguments non-empty (distinct from `pkill -f ""`), avoid
	// O(n^2) byte copying on deep nesting, and can never appear in an OS process command line.
	selfKillSubstPlaceholder = "\x00\x00"
)

var selfKillEnvAssignRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

// decodeSelfKillANSIC decodes bash $'...' ANSI-C escapes starting after "$'" at command[from:]
// in two phases via the shared scanANSICEnd/decodeANSICBytes helpers: Phase 1 finds the closing
// unescaped '\” (so $'\c' does not eat the closing quote and $'\c\'x' does not close early);
// Phase 2 decodes escapes and truncates at the first NUL byte while returning the Phase 1 index.
func decodeSelfKillANSIC(command string, from int, dst *[]byte) int {
	end, _ := scanANSICEnd(command, from)
	*dst = decodeANSICBytes(command[from:end], *dst)
	return end
}

// scanBacktick scans a backtick command substitution starting at the opening '`' at command[openIdx].
// In bash, backticks drop \<newline> line continuations and unescape \$, \`, \\ (and \" when inside
// double quotes) before parsing the inner command.
// Returns the unescaped inner command and the index after the closing '`' (or len(command) if unclosed).
func scanBacktick(command string, openIdx int, doubleQuoted bool) (string, int) {
	escaped := "$`\\"
	if doubleQuoted {
		escaped = "$`\\\""
	}
	var b strings.Builder
	n := len(command)
	j := openIdx + 1
	for j < n {
		c := command[j]
		if c == '\\' && j+1 < n {
			if command[j+1] == '\n' {
				j += 2
				continue
			}
			if strings.IndexByte(escaped, command[j+1]) >= 0 {
				b.WriteByte(command[j+1])
				j += 2
				continue
			}
		}
		if c == '`' {
			return b.String(), j + 1
		}
		b.WriteByte(c)
		j++
	}
	return b.String(), n
}

type skFrameKind uint8

const (
	skFrameTop          skFrameKind = iota
	skFrameCmdSubst                 // $(...), <(...), >(...)
	skFrameSubshell                 // bare (...)
	skFrameArith                    // $((...)) — transitions in-place to skFrameCmdSubst if first ')' not followed by ')'
	skFrameArithCmd                 // ((...))  — transitions in-place to skFrameSubshell if first ')' not followed by ')'
	skFrameBracketArith             // $[...]
	skFrameCond                     // [[ ... ]] conditional compound command
	skFrameParenInWord              // mid-word (...), e.g. a=(1 2), f(), @(a|b) outside case
	skFrameDoubleQuote              // "..." or $"..."
	skFrameBrace                    // ${...} (inDoubleQuote distinguishes unquoted vs double-quoted rules)
	skFrameBraceSingleQuote
	skFrameCase // case WORD in pat) body ;; esac
	skFrameHeredocExpand
)

type skCmdPrefix uint8

const (
	skPrefixNone        skCmdPrefix = iota
	skPrefixTime                    // saw `time`: accepts optional `-p` or `--`
	skPrefixTimeP                   // saw `time -p`: accepts optional `--`
	skPrefixTimeDD                  // saw `time --` or `time -p --`
	skPrefixCoproc                  // saw `coproc`: next word may be coproc NAME or simple cmd
	skPrefixCoprocNamed             // saw `coproc WORD`: compound command opener may follow
	skPrefixFunction                // saw `function`: expects function NAME word
	skPrefixFuncName                // saw `function NAME`: optional `()` or compound cmd follows
	skPrefixWordAtCmd               // saw single unquoted word at cmd pos: `()` makes it `f()`
)

type skCaseState uint8

const (
	skCaseWord skCaseState = iota
	skCaseIn
	skCasePattern
	skCaseBody
)

type skHeredoc struct {
	delim     string
	stripTabs bool
	quoted    bool
}

type skFrame struct {
	kind            skFrameKind
	heredocOwnerIdx int

	// Command-frame fields:
	words            []string
	word             []byte
	inWord           bool
	wordQuoted       bool
	atCmdPos         bool
	afterCompoundCmd bool
	cmdPrefix        skCmdPrefix
	forHeader        uint8 // 0=none, 1=saw for/select, 2=saw loop variable
	isForArith       bool  // true for `for ((...))` arithmetic header
	pendingRedirect  bool
	heredocs         []skHeredoc

	// Arithmetic / bracket / cond / inline-paren nesting depth:
	nestDepth int

	// skFrameDoubleQuote fields:
	emitToWord          bool
	backtickDoubleQuote bool

	// skFrameBrace fields:
	inDoubleQuote bool

	// skFrameCase fields:
	caseState      skCaseState
	caseAtPatStart bool
	caseHasLParen  bool
	caseSawPipe    bool
	caseExtglob    int
}

type selfKillLexer struct {
	src      string
	pos      int
	depth    int
	stack    []*skFrame
	segments [][]string
}

func isSelfKillDelim(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', ';', '&', '|', '(', ')', '<', '>':
		return true
	default:
		return false
	}
}

func isSelfKillWordFrame(f *skFrame) bool {
	switch f.kind {
	case skFrameTop, skFrameCmdSubst, skFrameSubshell, skFrameArith, skFrameArithCmd:
		return true
	case skFrameCase:
		return f.caseState == skCaseBody
	default:
		return false
	}
}

// tokenizeSelfKill splits command into isolated command word-lists for pkill/pgrep scanning
// using a single-pass explicit-stack bash lexer. Every substitution runs in its own frame so
// outer flags (e.g. `echo "$(pgrep -f X)" -i`) never bleed inward, while preserving exact
// bash quote, ANSI-C, parameter-expansion, arithmetic, case, comment, and heredoc boundaries.
func tokenizeSelfKill(command string) [][]string {
	return tokenizeSelfKillDepth(command, 0)
}

func tokenizeSelfKillDepth(command string, depth int) [][]string {
	l := selfKillLexer{
		src:   command,
		depth: depth,
		stack: []*skFrame{{
			kind:            skFrameTop,
			heredocOwnerIdx: 0,
			atCmdPos:        true,
		}},
	}
	l.run()
	return l.segments
}

func tokenizeHeredocBody(body string, depth int) [][]string {
	l := selfKillLexer{
		src:   body,
		depth: depth,
		stack: []*skFrame{{
			kind:            skFrameHeredocExpand,
			heredocOwnerIdx: -1,
		}},
	}
	l.run()
	return l.segments
}

func (l *selfKillLexer) run() {
	n := len(l.src)
	for l.pos < n && len(l.stack) > 0 {
		top := l.stack[len(l.stack)-1]
		switch top.kind {
		case skFrameTop, skFrameCmdSubst, skFrameSubshell, skFrameArith, skFrameArithCmd, skFrameCase:
			l.stepCmd(top)
		case skFrameCond:
			l.stepCond(top)
		case skFrameParenInWord:
			l.stepParenInWord(top)
		case skFrameDoubleQuote:
			l.stepDoubleQuote(top)
		case skFrameBrace:
			l.stepBrace(top)
		case skFrameBraceSingleQuote:
			l.stepBraceSingleQuote()
		case skFrameBracketArith:
			l.stepBracketArith(top)
		case skFrameHeredocExpand:
			l.stepHeredocExpand()
		}
	}
	// Flush any remaining open command frames (handles malformed/unclosed inputs safely).
	for len(l.stack) > 0 {
		top := l.stack[len(l.stack)-1]
		if isSelfKillWordFrame(top) {
			l.endSegment(top)
			if len(l.stack) > 0 && l.stack[len(l.stack)-1] == top {
				l.stack = l.stack[:len(l.stack)-1]
			}
		} else {
			l.stack = l.stack[:len(l.stack)-1]
		}
	}
}

func (l *selfKillLexer) pushFrame(f *skFrame) {
	switch {
	case f.kind == skFrameTop || f.kind == skFrameCmdSubst:
		f.heredocOwnerIdx = len(l.stack)
	case len(l.stack) > 0:
		f.heredocOwnerIdx = l.stack[len(l.stack)-1].heredocOwnerIdx
	default:
		f.heredocOwnerIdx = -1
	}
	l.stack = append(l.stack, f)
}

func (l *selfKillLexer) heredocOwner() *skFrame {
	if len(l.stack) == 0 {
		return nil
	}
	if idx := l.stack[len(l.stack)-1].heredocOwnerIdx; idx >= 0 && idx < len(l.stack) {
		return l.stack[idx]
	}
	return nil
}

func (l *selfKillLexer) afterStandaloneFrame() {
	if len(l.stack) == 0 {
		return
	}
	parent := l.stack[len(l.stack)-1]
	switch parent.kind {
	case skFrameTop, skFrameCmdSubst, skFrameSubshell, skFrameArith, skFrameArithCmd, skFrameCase:
		parent.inWord = false
		parent.wordQuoted = false
		parent.atCmdPos = false
		parent.afterCompoundCmd = true
		parent.cmdPrefix = skPrefixNone
		parent.forHeader = 0
	}
}

func (l *selfKillLexer) noteParentWord(placeholder string) {
	if len(l.stack) == 0 {
		return
	}
	parent := l.stack[len(l.stack)-1]
	switch parent.kind {
	case skFrameTop, skFrameCmdSubst, skFrameSubshell, skFrameArith, skFrameArithCmd, skFrameCase:
		parent.word = append(parent.word, placeholder...)
		parent.inWord = true
		parent.wordQuoted = true
		if parent.kind == skFrameCase && parent.caseState == skCasePattern {
			parent.caseAtPatStart = false
		}
	case skFrameCond:
		parent.inWord = true
		parent.wordQuoted = true
	case skFrameParenInWord:
		parent.inWord = true
	case skFrameDoubleQuote:
		if parent.emitToWord && len(l.stack) >= 2 {
			gp := l.stack[len(l.stack)-2]
			gp.word = append(gp.word, placeholder...)
			gp.inWord = true
			gp.wordQuoted = true
			if gp.kind == skFrameCase && gp.caseState == skCasePattern {
				gp.caseAtPatStart = false
			}
		}
	}
}

func (l *selfKillLexer) pushCmdSubst(openParenIdx int) {
	next := skipLineCont(l.src, openParenIdx+1)
	if next < len(l.src) && l.src[next] == '(' {
		l.pos = next + 1
		l.pushFrame(&skFrame{kind: skFrameArith, atCmdPos: true})
		return
	}
	l.pos = next
	l.pushFrame(&skFrame{kind: skFrameCmdSubst, atCmdPos: true})
}

func (l *selfKillLexer) emitBacktick(doubleQuoted bool) {
	inner, nextPos := scanBacktick(l.src, l.pos, doubleQuoted)
	if l.depth < maxSelfKillBacktickDepth {
		l.segments = append(l.segments, tokenizeSelfKillDepth(inner, l.depth+1)...)
	}
	l.pos = nextPos
	l.noteParentWord(selfKillSubstPlaceholder)
}

func (l *selfKillLexer) popCaseFrame() {
	if len(l.stack) > 0 && l.stack[len(l.stack)-1].kind == skFrameCase {
		f := l.stack[len(l.stack)-1]
		if len(f.words) > 0 {
			l.segments = append(l.segments, f.words)
			f.words = nil
		}
		l.stack = l.stack[:len(l.stack)-1]
		l.afterStandaloneFrame()
	}
}

func (l *selfKillLexer) tryConsumeEmptyParens() (int, bool) {
	src := l.src
	n := len(src)
	j := skipSpacesAndLineCont(src, l.pos+1)
	if j < n && src[j] == ')' {
		return j, true
	}
	return 0, false
}

// endWord finishes the current word in f. It returns stackChanged=true if finishing this word
// pushed or popped a compound frame (`case`, `[[`, `esac`, malformed `case`, or arith split),
// in which case the caller MUST return without consuming the delimiter byte.
func (l *selfKillLexer) endWord(f *skFrame) (stackChanged bool) {
	if !f.inWord {
		return false
	}
	w := string(f.word)
	wasQuoted := f.wordQuoted
	f.word = f.word[:0]
	f.inWord = false
	f.wordQuoted = false

	if f.pendingRedirect {
		f.pendingRedirect = false
		f.afterCompoundCmd = false
		f.forHeader = 0
		return false
	}

	if f.kind == skFrameCase {
		switch f.caseState {
		case skCaseWord:
			f.caseState = skCaseIn
			f.atCmdPos = false
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			return false
		case skCaseIn:
			if !wasQuoted && w == "in" {
				f.caseState = skCasePattern
				f.caseAtPatStart = true
				f.caseHasLParen = false
				f.caseSawPipe = false
				f.caseExtglob = 0
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				return false
			}
			// Malformed case missing "in": pop case frame and preserve w in parent.
			l.popCaseFrame()
			if len(l.stack) > 0 && isSelfKillWordFrame(l.stack[len(l.stack)-1]) {
				parent := l.stack[len(l.stack)-1]
				parent.words = append(parent.words, w)
				parent.atCmdPos = false
				parent.afterCompoundCmd = false
				parent.cmdPrefix = skPrefixNone
				parent.forHeader = 0
			}
			return true
		case skCasePattern:
			if !wasQuoted && w == "esac" && !f.caseHasLParen && !f.caseSawPipe && f.caseExtglob == 0 {
				l.popCaseFrame()
				return true
			}
			f.caseAtPatStart = false
			f.atCmdPos = false
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			return false
		case skCaseBody:
			if (f.atCmdPos || f.afterCompoundCmd) && !wasQuoted && w == "esac" {
				l.popCaseFrame()
				return true
			}
		}
	}

	isArith := f.kind == skFrameArith || f.kind == skFrameArithCmd
	if isArith && !f.isForArith && f.nestDepth == 0 && f.atCmdPos && !wasQuoted && w == "case" {
		if next := skipSpacesAndLineCont(l.src, l.pos); next < len(l.src) && strings.IndexByte("=+-*/%<>&|^?:,)[];", l.src[next]) < 0 {
			if len(f.words) > 0 {
				l.segments = append(l.segments, f.words)
				f.words = nil
			}
			if f.kind == skFrameArith {
				f.kind = skFrameCmdSubst
				f.heredocOwnerIdx = len(l.stack) - 1
			} else {
				f.kind = skFrameSubshell
			}
			f.atCmdPos = false
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			l.pushFrame(&skFrame{kind: skFrameSubshell, atCmdPos: false})
			l.pushFrame(&skFrame{kind: skFrameCase, caseState: skCaseWord})
			return true
		}
	}

	if !isArith && !wasQuoted {
		if (f.atCmdPos || f.afterCompoundCmd) && (w == "fi" || w == "done") {
			if len(f.words) > 0 {
				l.segments = append(l.segments, f.words)
				f.words = nil
			}
			f.atCmdPos = false
			f.afterCompoundCmd = true
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			return false
		}
		if (f.atCmdPos || f.afterCompoundCmd || (f.forHeader == 2 && w == "do")) &&
			(w == "then" || w == "elif" || w == "else" || w == "do") {
			if len(f.words) > 0 {
				l.segments = append(l.segments, f.words)
				f.words = nil
			}
			f.atCmdPos = true
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			return false
		}
		if f.cmdPrefix == skPrefixTime && w == "-p" {
			f.atCmdPos = true
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixTimeP
			f.forHeader = 0
			return false
		}
		if (f.cmdPrefix == skPrefixTime || f.cmdPrefix == skPrefixTimeP) && w == "--" {
			f.atCmdPos = true
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixTimeDD
			f.forHeader = 0
			return false
		}
		if f.atCmdPos || f.cmdPrefix == skPrefixCoprocNamed {
			if w == "case" {
				if f.cmdPrefix == skPrefixCoprocNamed {
					f.words = nil
				}
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				l.pushFrame(&skFrame{
					kind:      skFrameCase,
					caseState: skCaseWord,
				})
				return true
			}
			if w == "[[" {
				next := skipLineCont(l.src, l.pos)
				if next < len(l.src) && (l.src[next] == ' ' || l.src[next] == '\t' || l.src[next] == '\n' || l.src[next] == '\r') {
					if f.cmdPrefix == skPrefixCoprocNamed {
						f.words = nil
					}
					f.atCmdPos = false
					f.afterCompoundCmd = false
					f.cmdPrefix = skPrefixNone
					f.forHeader = 0
					l.pushFrame(&skFrame{kind: skFrameCond})
					return true
				}
			}
			if f.cmdPrefix == skPrefixCoprocNamed {
				switch w {
				case "if", "while", "until":
					f.words = nil
					f.atCmdPos = true
					f.afterCompoundCmd = false
					f.cmdPrefix = skPrefixNone
					f.forHeader = 0
					return false
				case "for", "select":
					f.words = nil
					f.atCmdPos = false
					f.afterCompoundCmd = false
					f.cmdPrefix = skPrefixNone
					f.forHeader = 1
					return false
				}
			}
		}
		if f.atCmdPos {
			switch w {
			case "time":
				if len(f.words) > 0 {
					l.segments = append(l.segments, f.words)
					f.words = nil
				}
				f.atCmdPos = true
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixTime
				f.forHeader = 0
				return false
			case "coproc":
				if len(f.words) > 0 {
					l.segments = append(l.segments, f.words)
					f.words = nil
				}
				f.atCmdPos = true
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixCoproc
				f.forHeader = 0
				return false
			case "function":
				if len(f.words) > 0 {
					l.segments = append(l.segments, f.words)
					f.words = nil
				}
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixFunction
				f.forHeader = 0
				return false
			case "for", "select":
				if len(f.words) > 0 {
					l.segments = append(l.segments, f.words)
					f.words = nil
				}
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 1
				return false
			case "if", "while", "until", "!":
				if len(f.words) > 0 {
					l.segments = append(l.segments, f.words)
					f.words = nil
				}
				f.atCmdPos = true
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				return false
			}
		}
	}

	if !isArith && f.cmdPrefix == skPrefixFunction {
		f.atCmdPos = true
		f.afterCompoundCmd = false
		f.cmdPrefix = skPrefixFuncName
		f.forHeader = 0
		return false
	}
	if !isArith && f.forHeader == 1 {
		f.atCmdPos = false
		f.afterCompoundCmd = false
		f.cmdPrefix = skPrefixNone
		f.forHeader = 2
		return false
	}
	if !isArith && f.cmdPrefix == skPrefixCoproc {
		f.words = append(f.words, w)
		f.atCmdPos = false
		f.afterCompoundCmd = false
		f.cmdPrefix = skPrefixCoprocNamed
		f.forHeader = 0
		return false
	}

	wasAtCmdPos := f.atCmdPos
	f.atCmdPos = false
	f.afterCompoundCmd = false
	f.forHeader = 0
	if !isArith && wasAtCmdPos && !wasQuoted && len(f.words) == 0 && !selfKillEnvAssignRE.MatchString(w) {
		f.cmdPrefix = skPrefixWordAtCmd
	} else {
		f.cmdPrefix = skPrefixNone
	}
	f.words = append(f.words, w)
	return false
}

// endSegment finishes the current word and flushes f.words into l.segments.
// Returns popped=true if endWord pushed or popped a compound frame.
func (l *selfKillLexer) endSegment(f *skFrame) (popped bool) {
	if l.endWord(f) {
		return true
	}
	f.pendingRedirect = false
	f.atCmdPos = true
	f.afterCompoundCmd = false
	f.cmdPrefix = skPrefixNone
	f.forHeader = 0
	if len(f.words) > 0 {
		l.segments = append(l.segments, f.words)
		f.words = nil
	}
	return false
}

func (l *selfKillLexer) discardFDOrEndWord(f *skFrame) (popped bool) {
	if !f.pendingRedirect && f.inWord && !f.wordQuoted {
		if digitsOnlyRE.Match(f.word) ||
			(len(f.word) >= 3 && f.word[0] == '{' && f.word[len(f.word)-1] == '}' && namedFDRE.Match(f.word[1:len(f.word)-1])) {
			f.word = f.word[:0]
			f.inWord = false
			return false
		}
	}
	return l.endWord(f)
}

func (l *selfKillLexer) drainHeredocs(owner *skFrame) {
	if owner == nil || len(owner.heredocs) == 0 {
		return
	}
	n := len(l.src)
	for len(owner.heredocs) > 0 {
		if l.pos >= n {
			owner.heredocs = nil
			break
		}
		hd := owner.heredocs[0]
		owner.heredocs = owner.heredocs[1:]
		bodyStart := l.pos
		bodyEnd := n
		for {
			relEnd := strings.IndexByte(l.src[l.pos:], '\n')
			var line string
			var lineEnd int
			if relEnd < 0 {
				line = l.src[l.pos:]
				lineEnd = -1
			} else {
				lineEnd = l.pos + relEnd
				line = l.src[l.pos:lineEnd]
			}
			candidate := strings.TrimSuffix(line, "\r")
			if hd.stripTabs {
				candidate = strings.TrimLeft(candidate, "\t")
			}
			if candidate == hd.delim {
				bodyEnd = l.pos
				if lineEnd < 0 {
					l.pos = n
				} else {
					l.pos = lineEnd + 1
				}
				break
			}
			if lineEnd < 0 {
				bodyEnd = n
				l.pos = n
				break
			}
			l.pos = lineEnd + 1
		}
		if !hd.quoted && bodyStart < bodyEnd && l.depth < maxSelfKillBacktickDepth {
			l.segments = append(l.segments, tokenizeHeredocBody(l.src[bodyStart:bodyEnd], l.depth+1)...)
		}
	}
}

func (l *selfKillLexer) stepCmd(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	isArith := f.kind == skFrameArith || f.kind == skFrameArithCmd
	inCaseHeader := f.kind == skFrameCase && (f.caseState == skCaseWord || f.caseState == skCaseIn)
	inCasePattern := f.kind == skFrameCase && f.caseState == skCasePattern

	switch {
	case c == '\'':
		l.pos++
		end := strings.IndexByte(src[l.pos:], '\'')
		if end < 0 {
			f.word = append(f.word, src[l.pos:]...)
			l.pos = n
		} else {
			f.word = append(f.word, src[l.pos:l.pos+end]...)
			l.pos += end + 1
		}
		f.inWord = true
		f.wordQuoted = true
		if inCasePattern {
			f.caseAtPatStart = false
		}
	case c == '"':
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: true, backtickDoubleQuote: true})
	case c == '\\':
		if l.pos+1 < n && src[l.pos+1] == '\n' {
			l.pos += 2
			return
		}
		if l.pos+1 < n {
			f.word = append(f.word, src[l.pos+1])
			l.pos += 2
		} else {
			l.pos++
		}
		f.inWord = true
		f.wordQuoted = true
		if inCasePattern {
			f.caseAtPatStart = false
		}
	case c == '\n':
		if inCaseHeader || inCasePattern {
			if l.endWord(f) {
				return
			}
		} else {
			if l.endSegment(f) {
				return
			}
		}
		l.pos++
		l.drainHeredocs(l.heredocOwner())
	case c == '#' && !f.inWord && !isArith:
		relEnd := strings.IndexByte(src[l.pos:], '\n')
		if relEnd < 0 {
			l.pos = n
		} else {
			l.pos += relEnd
		}
	case c == ';':
		if isArith && !f.isForArith && f.nestDepth == 0 {
			l.endSegment(f)
			if f.kind == skFrameArith {
				f.kind = skFrameCmdSubst
				f.heredocOwnerIdx = len(l.stack) - 1
			} else {
				f.kind = skFrameSubshell
			}
			f.atCmdPos = true
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			l.pushFrame(&skFrame{kind: skFrameSubshell, atCmdPos: true})
			return
		}
		if inCaseHeader {
			if l.endWord(f) {
				return
			}
			if f.caseState == skCaseWord || f.caseState == skCaseIn {
				l.popCaseFrame()
				return
			}
		}
		if f.kind == skFrameCase && f.caseState == skCaseBody {
			if l.endSegment(f) {
				return
			}
			next1 := skipLineCont(src, l.pos+1)
			if next1 < n && src[next1] == ';' {
				next2 := skipLineCont(src, next1+1)
				f.caseState = skCasePattern
				f.caseAtPatStart = true
				f.caseHasLParen = false
				f.caseSawPipe = false
				f.caseExtglob = 0
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				if next2 < n && src[next2] == '&' {
					l.pos = next2 + 1
				} else {
					l.pos = next2
				}
				return
			}
			if next1 < n && src[next1] == '&' {
				f.caseState = skCasePattern
				f.caseAtPatStart = true
				f.caseHasLParen = false
				f.caseSawPipe = false
				f.caseExtglob = 0
				f.atCmdPos = false
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				l.pos = next1 + 1
				return
			}
			l.pos = next1
			return
		}
		if l.endSegment(f) {
			return
		}
		l.pos = skipLineCont(src, l.pos+1)
	case c == '|':
		next := skipLineCont(src, l.pos+1)
		if inCaseHeader {
			if l.endWord(f) {
				return
			}
			if f.caseState == skCaseWord || f.caseState == skCaseIn {
				l.popCaseFrame()
				return
			}
		}
		if inCasePattern {
			if f.caseExtglob > 0 {
				f.inWord = true
				l.pos++
				return
			}
			if next >= n || src[next] != '|' {
				if l.endWord(f) {
					return
				}
				f.caseSawPipe = true
				f.caseAtPatStart = false
				l.pos = next
				return
			}
		}
		if l.endSegment(f) {
			return
		}
		if next < n && (src[next] == '|' || src[next] == '&') {
			l.pos = next + 1
		} else {
			l.pos = next
		}
	case c == '&':
		next := skipLineCont(src, l.pos+1)
		if next < n && src[next] == '>' {
			if l.endWord(f) {
				return
			}
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			next2 := skipLineCont(src, next+1)
			if next2 < n && src[next2] == '>' {
				l.pos = next2 + 1
			} else {
				l.pos = next2
			}
			f.pendingRedirect = true
			return
		}
		if inCaseHeader {
			if l.endWord(f) {
				return
			}
			if f.caseState == skCaseWord || f.caseState == skCaseIn {
				l.popCaseFrame()
				return
			}
		}
		if l.endSegment(f) {
			return
		}
		if next < n && src[next] == '&' {
			l.pos = next + 1
		} else {
			l.pos = next
		}
	case c == '{' && (f.atCmdPos || f.afterCompoundCmd || f.forHeader == 2 || f.cmdPrefix == skPrefixCoprocNamed) && !f.inWord && !isArith && !inCaseHeader && !inCasePattern:
		next := skipLineCont(src, l.pos+1)
		if next >= n || isSelfKillDelim(src[next]) {
			if f.cmdPrefix == skPrefixCoprocNamed {
				f.words = nil
				f.cmdPrefix = skPrefixNone
			}
			if l.endSegment(f) {
				return
			}
			l.pos = next
			return
		}
		f.word = append(f.word, c)
		f.inWord = true
		l.pos++
	case c == '}' && (f.atCmdPos || f.afterCompoundCmd) && !f.inWord && !isArith && !inCaseHeader && !inCasePattern:
		next := skipLineCont(src, l.pos+1)
		if next >= n || isSelfKillDelim(src[next]) {
			if l.endSegment(f) {
				return
			}
			f.atCmdPos = false
			f.afterCompoundCmd = true
			l.pos = next
			return
		}
		f.word = append(f.word, c)
		f.inWord = true
		l.pos++
	case c == '(':
		if f.kind == skFrameCase && f.caseState == skCaseIn && f.inWord && !f.wordQuoted && string(f.word) == "in" {
			l.endWord(f)
			return
		}
		if inCasePattern {
			if !f.inWord && f.caseAtPatStart && !f.caseHasLParen && !f.caseSawPipe && f.caseExtglob == 0 {
				f.caseHasLParen = true
				f.caseAtPatStart = false
				l.pos++
				return
			}
			f.caseExtglob++
			f.caseAtPatStart = false
			f.inWord = true
			l.pos++
			return
		}
		if isArith {
			l.endSegment(f)
			f.nestDepth++
			l.pos++
			return
		}
		if f.inWord {
			if !f.wordQuoted && ((f.atCmdPos && len(f.words) == 0) || f.cmdPrefix == skPrefixCoprocNamed) {
				w := string(f.word)
				if w == "[[" {
					f.word = f.word[:0]
					f.inWord = false
					f.wordQuoted = false
					f.words = nil
					f.atCmdPos = false
					f.afterCompoundCmd = false
					f.cmdPrefix = skPrefixNone
					f.forHeader = 0
					l.pushFrame(&skFrame{kind: skFrameCond})
					return
				}
				if w == "for" {
					if next := skipLineCont(src, l.pos+1); next < n && src[next] == '(' {
						f.word = f.word[:0]
						f.inWord = false
						f.wordQuoted = false
						f.words = nil
						f.atCmdPos = false
						f.afterCompoundCmd = false
						f.cmdPrefix = skPrefixNone
						f.forHeader = 0
						l.pos = next + 1
						l.pushFrame(&skFrame{kind: skFrameArithCmd, isForArith: true, atCmdPos: true})
						return
					}
				}
			}
			if !f.wordQuoted && (f.cmdPrefix == skPrefixFunction || (f.atCmdPos && len(f.words) == 0 && !selfKillEnvAssignRE.Match(f.word))) {
				if closePos, ok := l.tryConsumeEmptyParens(); ok {
					f.word = f.word[:0]
					f.inWord = false
					f.wordQuoted = false
					f.words = nil
					f.atCmdPos = true
					f.afterCompoundCmd = false
					f.cmdPrefix = skPrefixNone
					f.forHeader = 0
					l.pos = closePos + 1
					return
				}
			}
			l.pos++
			l.pushFrame(&skFrame{kind: skFrameParenInWord})
			return
		}
		if f.cmdPrefix == skPrefixWordAtCmd || f.cmdPrefix == skPrefixFuncName {
			if closePos, ok := l.tryConsumeEmptyParens(); ok {
				f.words = nil
				f.atCmdPos = true
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				l.pos = closePos + 1
				return
			}
		}
		wasFor := f.forHeader == 1
		if l.endSegment(f) {
			return
		}
		next := skipLineCont(src, l.pos+1)
		if next < n && src[next] == '(' {
			l.pos = next + 1
			l.pushFrame(&skFrame{kind: skFrameArithCmd, isForArith: wasFor, atCmdPos: true})
			return
		}
		l.pos = next
		l.pushFrame(&skFrame{kind: skFrameSubshell, atCmdPos: true})
	case c == ')':
		if inCasePattern {
			if f.caseExtglob > 0 {
				f.caseExtglob--
				f.inWord = true
				l.pos++
				return
			}
			if l.endWord(f) {
				return
			}
			f.caseState = skCaseBody
			f.atCmdPos = true
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			l.pos++
			return
		}
		if inCaseHeader {
			if l.endWord(f) {
				return
			}
			l.popCaseFrame()
			return
		}
		if isArith {
			if f.nestDepth > 0 {
				l.endSegment(f)
				f.nestDepth--
				l.pos++
				return
			}
			next := l.pos + 1
			if f.kind == skFrameArith {
				next = skipLineCont(src, l.pos+1)
			}
			if next < n && src[next] == ')' {
				l.endSegment(f)
				wasArith := f.kind == skFrameArith
				l.stack = l.stack[:len(l.stack)-1]
				l.pos = next + 1
				if wasArith {
					l.noteParentWord(selfKillSubstPlaceholder)
				} else {
					l.afterStandaloneFrame()
				}
				return
			}
			// Zero-rewind transition: $((echo a); (cmd)) is $( (echo a); (cmd) ).
			l.endSegment(f)
			if f.kind == skFrameArith {
				f.kind = skFrameCmdSubst
				f.heredocOwnerIdx = len(l.stack) - 1
			} else {
				f.kind = skFrameSubshell
			}
			f.isForArith = false
			f.inWord = false
			f.wordQuoted = false
			f.atCmdPos = false
			f.afterCompoundCmd = true
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			l.pos = next
			return
		}
		if l.endSegment(f) {
			return
		}
		switch f.kind {
		case skFrameCmdSubst:
			l.stack = l.stack[:len(l.stack)-1]
			l.pos++
			l.noteParentWord(selfKillSubstPlaceholder)
		case skFrameSubshell:
			l.stack = l.stack[:len(l.stack)-1]
			l.pos++
			l.afterStandaloneFrame()
		default:
			// Stray ')' at top level or inside skCaseBody.
			l.pos++
		}
	case c == '`':
		l.emitBacktick(false)
	case c == '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '\'':
				end := decodeSelfKillANSIC(src, next+1, &f.word)
				f.inWord = true
				f.wordQuoted = true
				if inCasePattern {
					f.caseAtPatStart = false
				}
				if end < n {
					l.pos = end + 1
				} else {
					l.pos = n
				}
				return
			case '"':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: true, backtickDoubleQuote: true})
				return
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: false})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			}
		}
		f.word = append(f.word, '$')
		f.inWord = true
		if inCasePattern {
			f.caseAtPatStart = false
		}
		l.pos = next
	case c == '<' || c == '>':
		next := skipLineCont(src, l.pos+1)
		if !isArith && next < n && src[next] == '(' {
			l.pos = next + 1
			l.pushFrame(&skFrame{kind: skFrameCmdSubst, atCmdPos: true})
			return
		}
		if c == '<' && next < n && src[next] == '<' {
			next2 := skipLineCont(src, next+1)
			if !isArith && next2 < n && src[next2] == '<' {
				if l.discardFDOrEndWord(f) {
					return
				}
				f.afterCompoundCmd = false
				f.cmdPrefix = skPrefixNone
				f.forHeader = 0
				l.pos = next2 + 1
				f.pendingRedirect = true
				return
			}
			if isArith {
				l.endWord(f)
				l.pos = next2
				return
			}
			if l.discardFDOrEndWord(f) {
				return
			}
			f.afterCompoundCmd = false
			f.cmdPrefix = skPrefixNone
			f.forHeader = 0
			j := next2
			stripTabs := false
			if j < n && src[j] == '-' {
				stripTabs = true
				j++
			}
			j = skipSpacesAndLineCont(src, j)
			if delim, consumed, quoted, ok := parseHeredocDelim(src[j:]); ok {
				if owner := l.heredocOwner(); owner != nil {
					owner.heredocs = append(owner.heredocs, skHeredoc{delim: delim, stripTabs: stripTabs, quoted: quoted})
				}
				l.pos = j + consumed
			} else {
				l.pos = next2
			}
			return
		}
		if isArith {
			l.endWord(f)
			l.pos = next
			return
		}
		if l.discardFDOrEndWord(f) {
			return
		}
		f.afterCompoundCmd = false
		f.cmdPrefix = skPrefixNone
		f.forHeader = 0
		j := next
		if c == '>' && j < n && (src[j] == '>' || src[j] == '|') {
			j = skipLineCont(src, j+1)
		} else if c == '<' && j < n && src[j] == '>' {
			j = skipLineCont(src, j+1)
		}
		if j < n && src[j] == '&' {
			startK := skipLineCont(src, j+1)
			k := startK
			for k < n && ((src[k] >= '0' && src[k] <= '9') || src[k] == '-') {
				k = skipLineCont(src, k+1)
			}
			if k > startK && (k >= n || isSelfKillDelim(src[k])) {
				// Pure FD duplication or close (e.g. 2>&1, >&-, <&0): no filename target follows.
				l.pos = k
				return
			}
			// >&file or >& file redirects stdout+stderr to a filename target.
			l.pos = startK
			f.pendingRedirect = true
			return
		}
		l.pos = j
		f.pendingRedirect = true
	case c == ' ' || c == '\t' || c == '\r':
		if l.endWord(f) {
			return
		}
		l.pos++
	default:
		f.word = append(f.word, c)
		f.inWord = true
		if inCasePattern {
			f.caseAtPatStart = false
		}
		l.pos++
	}
}

func (l *selfKillLexer) stepCond(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	switch {
	case c == '\\':
		if l.pos+1 < n && src[l.pos+1] == '\n' {
			l.pos += 2
			return
		}
		if l.pos+1 < n {
			l.pos += 2
		} else {
			l.pos++
		}
		f.inWord = true
		f.wordQuoted = true
	case c == '\'':
		end := strings.IndexByte(src[l.pos+1:], '\'')
		if end < 0 {
			l.pos = n
		} else {
			l.pos += end + 2
		}
		f.inWord = true
		f.wordQuoted = true
	case c == '"':
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
	case c == '#' && !f.inWord:
		relEnd := strings.IndexByte(src[l.pos:], '\n')
		if relEnd < 0 {
			l.pos = n
		} else {
			l.pos += relEnd
		}
	case c == '`':
		l.emitBacktick(false)
	case c == '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '\'':
				end, closed := scanANSICEnd(src, next+1)
				if closed {
					l.pos = end + 1
				} else {
					l.pos = n
				}
				f.inWord = true
				f.wordQuoted = true
				return
			case '"':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
				return
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: false})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			}
		}
		if len(f.word) < 3 {
			f.word = append(f.word, '$')
		}
		f.inWord = true
		l.pos = next
	case c == '(':
		f.word = f.word[:0]
		f.inWord = false
		f.wordQuoted = false
		f.nestDepth++
		l.pos++
	case c == ')':
		if f.inWord && !f.wordQuoted && string(f.word) == "]]" {
			l.stack = l.stack[:len(l.stack)-1]
			l.afterStandaloneFrame()
			return
		}
		if f.nestDepth > 0 {
			f.nestDepth--
			f.word = f.word[:0]
			f.inWord = false
			f.wordQuoted = false
			l.pos++
			return
		}
		// Unmatched ')' at depth 0 inside [[ ... ]]: close malformed cond so parent handles ')'.
		l.stack = l.stack[:len(l.stack)-1]
	case isSelfKillDelim(c):
		if f.inWord && !f.wordQuoted && string(f.word) == "]]" {
			l.stack = l.stack[:len(l.stack)-1]
			l.afterStandaloneFrame()
			return
		}
		f.word = f.word[:0]
		f.inWord = false
		f.wordQuoted = false
		l.pos++
		if c == '\n' {
			l.drainHeredocs(l.heredocOwner())
		}
	default:
		if len(f.word) < 3 {
			f.word = append(f.word, c)
		}
		f.inWord = true
		l.pos++
	}
}

func (l *selfKillLexer) stepParenInWord(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	switch {
	case c == '\\':
		if l.pos+1 < n && src[l.pos+1] == '\n' {
			l.pos += 2
			return
		}
		if l.pos+1 < n {
			l.pos += 2
		} else {
			l.pos++
		}
		f.inWord = true
	case c == '\'':
		end := strings.IndexByte(src[l.pos+1:], '\'')
		if end < 0 {
			l.pos = n
		} else {
			l.pos += end + 2
		}
		f.inWord = true
	case c == '"':
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
	case c == '#' && !f.inWord:
		relEnd := strings.IndexByte(src[l.pos:], '\n')
		if relEnd < 0 {
			l.pos = n
		} else {
			l.pos += relEnd
		}
	case c == '(':
		f.nestDepth++
		f.inWord = false
		l.pos++
	case c == ')':
		if f.nestDepth > 0 {
			f.nestDepth--
			f.inWord = true
			l.pos++
			return
		}
		l.stack = l.stack[:len(l.stack)-1]
		l.pos++
		l.noteParentWord(selfKillSubstPlaceholder)
	case c == '`':
		l.emitBacktick(false)
	case c == '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '\'':
				end, closed := scanANSICEnd(src, next+1)
				if closed {
					l.pos = end + 1
				} else {
					l.pos = n
				}
				f.inWord = true
				return
			case '"':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
				return
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: false})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			}
		}
		f.inWord = true
		l.pos = next
	case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		f.inWord = false
		l.pos++
	default:
		f.inWord = true
		l.pos++
	}
}

func (l *selfKillLexer) stepDoubleQuote(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	var dst *skFrame
	if f.emitToWord && len(l.stack) >= 2 {
		dst = l.stack[len(l.stack)-2]
	}
	switch c {
	case '\\':
		if l.pos+1 < n {
			next := src[l.pos+1]
			if next == '\n' {
				l.pos += 2
				return
			}
			if dst != nil {
				if strings.IndexByte("\"\\$`", next) >= 0 {
					dst.word = append(dst.word, next)
				} else {
					dst.word = append(dst.word, '\\', next)
				}
			}
			l.pos += 2
			return
		}
		if dst != nil {
			dst.word = append(dst.word, '\\')
		}
		l.pos++
	case '"':
		l.stack = l.stack[:len(l.stack)-1]
		l.pos++
		if dst != nil {
			dst.inWord = true
			dst.wordQuoted = true
			if dst.kind == skFrameCase && dst.caseState == skCasePattern {
				dst.caseAtPatStart = false
			}
		} else if len(l.stack) > 0 {
			switch parent := l.stack[len(l.stack)-1]; parent.kind {
			case skFrameParenInWord:
				parent.inWord = true
			case skFrameCond:
				parent.inWord = true
				parent.wordQuoted = true
			}
		}
	case '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: true})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			}
		}
		if dst != nil {
			dst.word = append(dst.word, '$')
		}
		l.pos = next
	case '`':
		l.emitBacktick(f.backtickDoubleQuote)
	default:
		if dst != nil {
			dst.word = append(dst.word, c)
		}
		l.pos++
	}
}

func (l *selfKillLexer) stepBrace(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	switch c {
	case '\\':
		if l.pos+1 < n {
			l.pos += 2
		} else {
			l.pos++
		}
	case '}':
		l.stack = l.stack[:len(l.stack)-1]
		l.pos++
		l.noteParentWord(selfKillSubstPlaceholder)
	case '"':
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: !f.inDoubleQuote})
	case '\'':
		if !f.inDoubleQuote {
			end := strings.IndexByte(src[l.pos+1:], '\'')
			if end < 0 {
				l.pos = n
			} else {
				l.pos += end + 2
			}
			return
		}
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameBraceSingleQuote})
	case '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: f.inDoubleQuote})
				return
			case '(':
				l.pushCmdSubst(next)
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			case '\'':
				if !f.inDoubleQuote {
					end, closed := scanANSICEnd(src, next+1)
					if closed {
						l.pos = end + 1
					} else {
						l.pos = n
					}
					return
				}
				// Inside double-quoted "${...}", bash lexes $'...' with single-quote nesting where
				// '}' is protected and inner $(...)/`...`/${...} still expand.
				l.pos = next
				return
			case '"':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: !f.inDoubleQuote})
				return
			}
		}
		l.pos = next
	case '`':
		l.emitBacktick(false)
	default:
		l.pos++
	}
}

func (l *selfKillLexer) stepBraceSingleQuote() {
	src := l.src
	n := len(src)
	c := src[l.pos]
	// Live GNU bash 5.2 does not expand $\<LF>(...) inside "${...:-'...'}": keep $ lookahead direct.
	switch {
	case c == '\\':
		if l.pos+1 < n && strings.IndexByte("\"\\$`\n", src[l.pos+1]) >= 0 {
			l.pos += 2
		} else {
			l.pos++
		}
	case c == '\'':
		l.stack = l.stack[:len(l.stack)-1]
		l.pos++
	case c == '$' && l.pos+1 < n && src[l.pos+1] == '(':
		l.pushCmdSubst(l.pos + 1)
	case c == '$' && l.pos+1 < n && src[l.pos+1] == '{':
		l.pos += 2
		l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: true})
	case c == '$' && l.pos+1 < n && src[l.pos+1] == '[':
		l.pos += 2
		l.pushFrame(&skFrame{kind: skFrameBracketArith})
	case c == '`':
		l.emitBacktick(false)
	default:
		l.pos++
	}
}

func (l *selfKillLexer) stepBracketArith(f *skFrame) {
	src := l.src
	n := len(src)
	c := src[l.pos]
	switch c {
	case '\\':
		if l.pos+1 < n {
			l.pos += 2
		} else {
			l.pos++
		}
	case '[':
		f.nestDepth++
		l.pos++
	case ']':
		if f.nestDepth > 0 {
			f.nestDepth--
			l.pos++
			return
		}
		l.stack = l.stack[:len(l.stack)-1]
		l.pos++
		l.noteParentWord(selfKillSubstPlaceholder)
	case '"':
		l.pos++
		l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
	case '\'':
		end := strings.IndexByte(src[l.pos+1:], '\'')
		if end < 0 {
			l.pos = n
		} else {
			l.pos += end + 2
		}
	case '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: false})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			case '\'':
				end, closed := scanANSICEnd(src, next+1)
				if closed {
					l.pos = end + 1
				} else {
					l.pos = n
				}
				return
			case '"':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameDoubleQuote, emitToWord: false, backtickDoubleQuote: true})
				return
			}
		}
		l.pos = next
	case '`':
		l.emitBacktick(false)
	default:
		l.pos++
	}
}

func (l *selfKillLexer) stepHeredocExpand() {
	src := l.src
	n := len(src)
	c := src[l.pos]
	switch c {
	case '\\':
		if l.pos+1 < n && strings.IndexByte("$`\\\n", src[l.pos+1]) >= 0 {
			l.pos += 2
		} else {
			l.pos++
		}
	case '$':
		next := skipLineCont(src, l.pos+1)
		if next < n {
			switch src[next] {
			case '(':
				l.pushCmdSubst(next)
				return
			case '{':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBrace, inDoubleQuote: true})
				return
			case '[':
				l.pos = next + 1
				l.pushFrame(&skFrame{kind: skFrameBracketArith})
				return
			}
		}
		l.pos = next
	case '`':
		l.emitBacktick(false)
	default:
		l.pos++
	}
}

// fullMatchKill is a pattern `pkill -f` matches against whole command lines; exact is `-x`, ignoreCase is `-i`/`--ignore-case`.
type fullMatchKill struct {
	pattern    string
	exact      bool
	ignoreCase bool
}

func isSelfKillCmdWord(w string, kills bool) (string, bool) {
	if selfKillEnvAssignRE.MatchString(w) {
		return "", false
	}
	name := w[strings.LastIndexByte(w, '/')+1:]
	if name == "pkill" || (name == "pgrep" && kills) {
		return name, true
	}
	return "", false
}

// fullMatchKillPatterns returns the patterns that `pkill -f`, or `pgrep -f` in a command that also kills, match against
// whole command lines.
func fullMatchKillPatterns(command string) []fullMatchKill {
	var found []fullMatchKill
	segments := tokenizeSelfKill(command)
	kills := killWordRE.MatchString(command)
	if !kills {
	findKill:
		for _, words := range segments {
			for _, w := range words {
				if selfKillEnvAssignRE.MatchString(w) {
					continue
				}
				base := w[strings.LastIndexByte(w, '/')+1:]
				if base == "kill" || base == "pkill" || base == "xargs" {
					kills = true
					break findKill
				}
			}
		}
	}
	for _, words := range segments {
		cmdIdx := 0
		for cmdIdx < len(words) && selfKillEnvAssignRE.MatchString(words[cmdIdx]) {
			cmdIdx++
		}
		if cmdIdx >= len(words) {
			continue
		}
		_, directKillCmd := isSelfKillCmdWord(words[cmdIdx], kills)
		// For wrapper segments (sudo, find, xargs, env, ...) with multiple kill-command words,
		// memoize visited (isPkill, full, exact, ignoreCase) pre-pattern states at each word index
		// to guarantee strict worst-case O(N) time even on `echo pkill -x -u pkill -x -u ...`.
		var seen []uint16
		if !directKillCmd {
			killCount := 0
			for i := cmdIdx + 1; i < len(words); i++ {
				if _, ok := isSelfKillCmdWord(words[i], kills); ok {
					killCount++
					if killCount > 1 {
						seen = make([]uint16, len(words))
						break
					}
				}
			}
		}
		for idx := cmdIdx; idx < len(words); idx++ {
			name, ok := isSelfKillCmdWord(words[idx], kills)
			if !ok {
				if directKillCmd {
					break
				}
				continue
			}
			isPkill := name == "pkill"
			args := words[idx+1:]
			full, exact, ignoreCase := false, false, false
			endOfOpts := false
			pattern, hasPattern := "", false
			sawSecondPositional := false
			duplicateState := false
		argLoop:
			for j := 0; j < len(args); j++ {
				if seen != nil && !hasPattern && !endOfOpts {
					pos := idx + 1 + j
					var stateIdx uint16
					if isPkill {
						stateIdx |= 1
					}
					if full {
						stateIdx |= 2
					}
					if exact {
						stateIdx |= 4
					}
					if ignoreCase {
						stateIdx |= 8
					}
					bit := uint16(1) << stateIdx
					if seen[pos]&bit != 0 {
						duplicateState = true
						break argLoop
					}
					seen[pos] |= bit
				}
				arg := args[j]
				if endOfOpts {
					if hasPattern {
						if arg != ";" && arg != "+" {
							sawSecondPositional = true
						}
						break argLoop
					}
					pattern, hasPattern = arg, true
					continue
				}
				switch {
				case arg == "--":
					endOfOpts = true
				case strings.HasPrefix(arg, "--"):
					switch {
					case !strings.Contains(arg, "=") && isLongOptionPrefix(arg, "--full", "--f"):
						full = true
					case !strings.Contains(arg, "=") && isLongOptionPrefix(arg, "--exact", "--ex"):
						exact = true
					case !strings.Contains(arg, "=") && isLongOptionPrefix(arg, "--ignore-case", "--ignore-c"):
						ignoreCase = true
					case isSelfKillLongValueOption(arg):
						if j+1 < len(args) {
							j++
						}
					}
				case selfKillShortValueOptions[arg]:
					if j+1 < len(args) {
						j++
					}
				case isPkill && isSelfKillSignalFlag(arg):
					// Standalone signal flag (-9, -KILL, -int, -Int, -cont, -xcpu, -sigterm): not a pattern or flag cluster.
				case strings.HasPrefix(arg, "-") && len(arg) > 1:
					// Combined short flags (-fx, -fi, -if, -fxi, -9f, -fu root, -uadmin).
					for k := 1; k < len(arg); k++ {
						ch := arg[k]
						switch ch {
						case 'f':
							full = true
						case 'x':
							exact = true
						case 'i':
							ignoreCase = true
						default:
							if strings.IndexByte(selfKillShortValueFlags, ch) >= 0 {
								if k == len(arg)-1 && j+1 < len(args) {
									j++
								}
								// Remainder of token (if any) is the option's attached value, not flags.
								k = len(arg)
							}
						}
					}
				default:
					if hasPattern {
						// procps-ng pkill/pgrep accepts at most one pattern argument; a second
						// positional (such as `find -exec` `;`/`+`, or the real pattern after an
						// earlier wrapper arg named "pkill") ends this invocation.
						if arg != ";" && arg != "+" {
							sawSecondPositional = true
						}
						break argLoop
					}
					pattern, hasPattern = arg, true
				}
			}
			// If a non-command "pkill"/"pgrep" word inside a wrapper consumed the real "pkill"/"pgrep"
			// as its pattern and then hit the real pattern as a second positional (e.g.
			// `sudo -u pkill pkill -f unrelated` or `find ! -name pkill -exec pkill -f unrelated \;`),
			// discard the bogus pattern so we do not false-positive on prompts mentioning "pkill".
			if !duplicateState && full && hasPattern {
				_, patIsKillCmd := isSelfKillCmdWord(pattern, kills)
				if directKillCmd || !sawSecondPositional || !patIsKillCmd {
					found = append(found, fullMatchKill{pattern: pattern, exact: exact, ignoreCase: ignoreCase})
				}
			}
			if directKillCmd {
				break
			}
		}
	}
	return found
}

// resolveAgentCommandLine returns the process command line as pkill -f sees it, reading /proc/self/cmdline
// first and falling back to args (os.Args) on platforms without /proc (macOS, BSD).
func resolveAgentCommandLine(readProc func() ([]byte, error), args []string) (string, bool) {
	if readProc != nil {
		if data, err := readProc(); err == nil {
			var parts []string
			for _, part := range strings.Split(string(data), "\x00") {
				if part != "" {
					parts = append(parts, part)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, " "), true
			}
		}
	}
	var parts []string
	for _, arg := range args {
		if arg != "" {
			parts = append(parts, arg)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, " "), true
}

// agentCommandLine is this process's command line as pkill -f sees it.
func agentCommandLine() (string, bool) {
	ownCommandOnce.Do(func() {
		ownCommandLine, ownCommandFound = resolveAgentCommandLine(
			func() ([]byte, error) { return os.ReadFile("/proc/self/cmdline") },
			os.Args,
		)
	})
	return ownCommandLine, ownCommandFound
}

// selfKillPattern returns the pattern in command that would kill the agent's own process, if one would.
func selfKillPattern(command string) (string, bool) {
	line, ok := agentCommandLine()
	if !ok {
		return "", false
	}
	return selfKillPatternFor(command, line)
}

// sanitizeSelfKillPattern replaces internal substitution sentinels (and any raw NUL bytes)
// with a readable placeholder so NUL bytes never leak into returned patterns or user refusal text.
func sanitizeSelfKillPattern(pattern string) string {
	clean := strings.ReplaceAll(pattern, selfKillSubstPlaceholder, "<subst>")
	return strings.ReplaceAll(clean, "\x00", "")
}

// selfKillPatternFor returns the pattern in command that would kill the process with command line line, if one would.
// µPi: JavaScript regular expressions there, RE2 here; a pattern RE2 cannot compile is compared as text, as microPi does
// for a pattern JavaScript cannot compile.
func selfKillPatternFor(command, line string) (string, bool) {
	if line == "" {
		return "", false
	}
	for _, kill := range fullMatchKillPatterns(command) {
		expr := kill.pattern
		if kill.exact {
			expr = "^(?:" + kill.pattern + ")$"
		}
		if kill.ignoreCase {
			expr = "(?i:" + expr + ")"
		}
		var matches bool
		if re, err := regexp.Compile(expr); err == nil {
			matches = re.MatchString(line)
		} else {
			switch {
			case kill.ignoreCase && kill.exact:
				matches = strings.EqualFold(line, kill.pattern)
			case kill.ignoreCase:
				matches = strings.Contains(strings.ToLower(line), strings.ToLower(kill.pattern))
			case kill.exact:
				matches = line == kill.pattern
			default:
				matches = strings.Contains(line, kill.pattern)
			}
		}
		if matches {
			return sanitizeSelfKillPattern(kill.pattern), true
		}
	}
	return "", false
}

// selfKillRefusal says why such a command was not run, and what to do instead.
func selfKillRefusal(pattern string) string {
	clean := sanitizeSelfKillPattern(pattern)
	shown := clean
	if shown == "" {
		shown = "''"
	}
	return "Not run: `-f " + shown + "` matches the command line of the agent itself (it holds the task's text), so it would end this session. Stop the process by its PID instead (from `pgrep -af '" + clean + "'`, choosing the right one, or `$!` after starting it), or use a pattern only that process's command line has."
}
