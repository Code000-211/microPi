package tui

// Shared fixture types of the TUI tests: component stubs and probe records the surviving tests drive. The oracle comparison tests that
// defined or consumed them were removed with the rest of the oracle apparatus; the types stay because the surviving tests still use them.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// stoppedOracleTimer is a frame timer that reports itself stopped, for tests that drive rendering themselves.
type stoppedOracleTimer struct{}

func (stoppedOracleTimer) Stop() bool { return true }

// oracleLines is a component that renders fixed lines.
type oracleLines struct{ lines []string }

func (c *oracleLines) Render(int) []string { return append([]string(nil), c.lines...) }
func (*oracleLines) Invalidate()           {}

// oracleSize is upstream's SizeValue: a number or a percentage string.
type oracleSize struct {
	value   float64
	percent bool
	set     bool
}

func (s *oracleSize) UnmarshalJSON(data []byte) error {
	s.set = true
	var text string
	if json.Unmarshal(data, &text) == nil {
		s.percent = true
		_, err := fmt.Sscanf(strings.TrimSuffix(text, "%"), "%g", &s.value)
		return err
	}
	return json.Unmarshal(data, &s.value)
}

func (s *oracleSize) spec() *OverlayValue {
	if s == nil {
		return nil
	}
	return &OverlayValue{Value: s.value, Percent: s.percent}
}

type oracleOverlaySpec struct {
	Width, MaxHeight, Row, Col *oracleSize
	MinWidth                   *int
	Anchor                     string
	OffsetX, OffsetY           int
	Margin                     json.RawMessage
	NonCapturing               bool
}

func (s oracleOverlaySpec) options() OverlayOptions {
	spec := OverlaySpec{
		Width: s.Width.spec(), MinWidth: s.MinWidth, MaxHeight: s.MaxHeight.spec(), Anchor: s.Anchor,
		OffsetX: s.OffsetX, OffsetY: s.OffsetY, Row: s.Row.spec(), Col: s.Col.spec(), NonCapturing: s.NonCapturing,
	}
	if len(s.Margin) > 0 {
		var all int
		var sides struct{ Top, Right, Bottom, Left int }
		if json.Unmarshal(s.Margin, &all) == nil {
			spec.Margin = OverlayMarginAll(all)
		} else if json.Unmarshal(s.Margin, &sides) == nil {
			spec.Margin = OverlayMarginSpec{Top: sides.Top, Right: sides.Right, Bottom: sides.Bottom, Left: sides.Left}
		}
	}
	return spec.Options()
}

type dialogProbe struct {
	Kind      string              `json:"kind"`
	Title     string              `json:"title,omitempty"`
	Timeout   int                 `json:"timeout,omitempty"`
	Theme     string              `json:"theme"`
	TrueColor bool                `json:"trueColor"`
	Width     int                 `json:"width"`
	Bindings  map[string][]string `json:"bindings"`
	Options   []string            `json:"options"`
	Keys      []string            `json:"keys"`
	//portlint:allow emptydrop the oracle input treats an absent provider list and an empty one alike
	Providers     []map[string]any `json:"providers,omitempty"`
	InitialSearch string           `json:"initialSearch,omitempty"`
	// Description and InitialValue are ExtensionInputOptions (extension-input.ts:12-17); Unfocused leaves the component without focus.
	Description  string `json:"description,omitempty"`
	InitialValue string `json:"initialValue,omitempty"`
	Unfocused    bool   `json:"unfocused,omitempty"`
}

type dialogProbeState struct {
	Done      bool   `json:"done"`
	Cancelled bool   `json:"cancelled"`
	Value     string `json:"value"`
	Toggles   int    `json:"toggles"`
}

type dialogProbeResult struct {
	States []dialogProbeState `json:"states"`
	Frames [][]string         `json:"frames"`
}

type piColorCase struct {
	Env      map[string]string `json:"env"`
	Platform string            `json:"platform"`
	// TmuxProbe is what the tmux hyperlink probe reports; false when absent.
	TmuxProbe bool `json:"tmuxProbe,omitempty"`
}

// assistantLabelEscapes matches the ANSI escapes a rendered row may carry.
var assistantLabelEscapes = regexp.MustCompile("\x1b(?:\\[[0-9;?]*[A-Za-z]|\\][^\x07]*\x07)")

// testAuthCheck is a provider's configured auth for the selector tests.
type testAuthCheck struct{ typ, source string }

func (c testAuthCheck) AuthCheckType() string   { return c.typ }
func (c testAuthCheck) AuthCheckSource() string { return c.source }

// newManualRenderTUI is NewWithOutput with its frame timer disabled, for tests that call Render themselves. Opening or hiding an overlay requests a
// frame, as in Pi; a real timer would render on its own goroutine while the test drives the same components.
func newManualRenderTUI(out io.Writer, cols, rows int) *TuiMainScreen {
	ui := NewWithOutput(out, cols, rows)
	ui.afterFunc = func(time.Duration, func()) stoppableTimer { return stoppedOracleTimer{} }
	return ui
}

type acCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type acOp struct {
	Keys  *string `json:"keys,omitempty"`
	Max   *int    `json:"max,omitempty"`
	Width int     `json:"width"`
}

type acProbe struct {
	Theme    string      `json:"theme"`
	PaddingX int         `json:"paddingX"`
	MaxVis   *int        `json:"maxVisible"`
	Commands []acCommand `json:"commands"`
	Ops      []acOp      `json:"ops"`
}

type acFrame struct {
	Text string   `json:"text"`
	Rows []string `json:"rows"`
}

// acProvider is the slash-command provider the editor tests drive: a buffer that is "/" and non-space characters offers the commands
// whose names start with them; accepting replaces the prefix with the command and a space.
type acProvider struct{ commands []acCommand }

func (p acProvider) GetSuggestions(_ context.Context, lines []string, cursorLine, cursorCol int, _ AutocompleteSuggestionOptions) *AutocompleteSuggestions {
	before := lines[cursorLine][:cursorCol]
	if !strings.HasPrefix(before, "/") || strings.ContainsAny(before, " \t\n\r") {
		return nil
	}
	var items []AutocompleteItem
	for _, c := range p.commands {
		if strings.HasPrefix(c.Name, before[1:]) {
			items = append(items, AutocompleteItem{Value: c.Name, Label: c.Name, Description: c.Description})
		}
	}
	if len(items) == 0 {
		return nil
	}
	return &AutocompleteSuggestions{Items: items, Prefix: before}
}

func (p acProvider) ApplyCompletion(lines []string, cursorLine, cursorCol int, item AutocompleteItem, prefix string) ([]string, int, int) {
	line := lines[cursorLine]
	start := max(0, cursorCol-len(prefix))
	out := append([]string{}, lines...)
	out[cursorLine] = line[:start] + "/" + item.Value + " " + line[cursorCol:]
	return out, cursorLine, start + 1 + len(item.Value) + 1
}

func runACProbe(probe acProbe) []acFrame {
	SetCapabilities(TerminalCapabilities{TrueColor: true})
	SetTheme(probe.Theme)
	SetKeybindings(NewKeybindingsManager(TUIKeybindingDefinitionsFor(HostKeybindingPlatform()), nil))
	e := NewEditor()
	e.BorderColor = func(text string) string { return ActiveTheme().Fg("borderMuted", text) }
	e.SetFocused(true)
	e.SetPaddingX(probe.PaddingX)
	if probe.MaxVis != nil {
		e.SetAutocompleteMaxVisible(*probe.MaxVis)
	}
	e.SetAutocomplete(acProvider{commands: probe.Commands})
	var frames []acFrame
	for _, op := range probe.Ops {
		switch {
		case op.Keys != nil:
			e.HandleInput(*op.Keys)
		case op.Max != nil:
			e.SetAutocompleteMaxVisible(*op.Max)
		}
		frames = append(frames, acFrame{Text: e.Text(), Rows: e.Render(op.Width)})
	}
	return frames
}

func nonNil(lines []string) []string {
	if lines == nil {
		return []string{}
	}
	return lines
}

type markdownContractStyle struct {
	Color         bool `json:"color"`
	Bg            bool `json:"bg"`
	Bold          bool `json:"bold"`
	Italic        bool `json:"italic"`
	Strikethrough bool `json:"strikethrough"`
	Underline     bool `json:"underline"`
}

type markdownContractOptions struct {
	PreserveOrderedListMarkers bool   `json:"preserveOrderedListMarkers"`
	PreserveBackslashEscapes   bool   `json:"preserveBackslashEscapes"`
	RenderLatex                *bool  `json:"renderLatex"`
	Transform                  string `json:"transform,omitempty"`
}

type markdownContractOp struct {
	Op    string `json:"op"`
	Width int    `json:"width"`
	Text  string `json:"text"`
}

type markdownContractProbe struct {
	Text      string                  `json:"text"`
	PaddingX  int                     `json:"paddingX"`
	PaddingY  int                     `json:"paddingY"`
	Theme     string                  `json:"theme"`
	Style     *markdownContractStyle  `json:"style"`
	Options   markdownContractOptions `json:"options"`
	Links     bool                    `json:"links"`
	Highlight bool                    `json:"highlight"`
	Indent    *string                 `json:"indent"`
	Ops       []markdownContractOp    `json:"ops"`
}

type markdownContractLog struct {
	Transform [][2]any   `json:"transform"`
	Bg        int        `json:"bg"`
	Highlight [][]string `json:"highlight"`
}

// markdownContractTransforms are the display transforms the probes name.
var markdownContractTransforms = map[string]func(markdown string, width int) string{
	"append": func(markdown string, width int) string { return markdown + "\n\n[" + strconv.Itoa(width) + "]" },
	"empty":  func(string, int) string { return "" },
	"blank":  func(string, int) string { return "  \n" },
	"width":  func(_ string, width int) string { return strconv.Itoa(width) },
}

func (p markdownContractProbe) build(log *markdownContractLog) *Markdown {
	var theme *MarkdownTheme
	if p.Theme == "tagged" {
		tagged := taggedMarkdownTheme()
		theme = &tagged
		if p.Highlight {
			theme.HighlightCode = func(code, lang string) []string {
				log.Highlight = append(log.Highlight, []string{code, lang})
				lines := strings.Split(code, "\n")
				for i, line := range lines {
					lines[i] = "<hl " + lang + ">" + line + "</hl>"
				}
				return lines
			}
		}
		theme.CodeBlockIndent = p.Indent
	} else {
		SetTheme(p.Theme)
	}
	var style *DefaultTextStyle
	if p.Style != nil {
		style = &DefaultTextStyle{Bold: p.Style.Bold, Italic: p.Style.Italic, Strikethrough: p.Style.Strikethrough, Underline: p.Style.Underline}
		if p.Style.Color {
			style.Color = func(text string) string { return "<dc>" + text + "</dc>" }
		}
		if p.Style.Bg {
			style.BgColor = func(text string) string {
				log.Bg++
				return "<bg>" + text + "</bg>"
			}
		}
	}
	options := &MarkdownOptions{PreserveOrderedListMarkers: p.Options.PreserveOrderedListMarkers, PreserveBackslashEscapes: p.Options.PreserveBackslashEscapes, RenderLatex: p.Options.RenderLatex}
	if p.Options.Transform != "" {
		transform := markdownContractTransforms[p.Options.Transform]
		options.Transform = func(markdown string, width int) string {
			log.Transform = append(log.Transform, [2]any{markdown, float64(width)})
			return transform(markdown, width)
		}
	}
	return NewMarkdownWithOptions(p.Text, p.PaddingX, p.PaddingY, theme, style, options)
}

func markdownRandomDocs(seed uint64, count int) []string {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	pick := func(items ...string) string { return items[rng.IntN(len(items))] }
	words := []string{"a", "b", "word", "two words", "longer line of text here", "**bold**", "*it*", "~~s~~", "`code`", "[l](http://u.v)", "![i](u)", "http://a.b", "x_y_z", "**a", "b**", "日本語", "🙂", "a|b", "$x^2$", "<b>x</b>", "&amp;", "[ref]", "[a][ref]", "<http://a.b>", "\\*e\\*", "a\\", "&copy; &#35;", "_a_ __b__", "***x***", "``a ` b``", "a\tb", "www.a.b"}
	text := func() string {
		out := pick(words...)
		for rng.IntN(3) == 0 {
			out += " " + pick(words...)
		}
		if rng.IntN(12) == 0 {
			out += "  " // hard break when a line follows
		}
		return out
	}
	// lead is the indent a line may carry: most lines have none, the rest up to a tab.
	lead := func() string {
		if rng.IntN(4) > 0 {
			return ""
		}
		return pick(" ", "  ", "   ", "    ", "\t")
	}
	var block func(depth int) []string
	// quoteLine puts one block line behind a quote marker.
	quoteLine := func(line string) string {
		return pick("> ", "> ", ">", " > ", ">  ", "   > ", ">\t") + line
	}
	// inner are the lines a list item or quote holds after its first line: text, indented text, a lazy-able paragraph line, blank lines, spaces, nested blocks.
	list := func(depth int) []string {
		ordered := rng.IntN(3) == 0
		task := rng.IntN(5) == 0
		var lines []string
		bullet, delimiter := pick("- ", "- ", "* ", "+ ", "-", " - ", "  * "), pick("1. ", "1) ", "7. ", "1.", "10. ", " 2. ")
		for range 1 + rng.IntN(3) {
			marker := bullet
			if ordered {
				marker = delimiter
			}
			item := marker
			if task {
				item += pick("[ ] ", "[x] ")
			}
			if rng.IntN(8) > 0 {
				item += text()
			}
			lines = append(lines, item)
			pad := strings.Repeat(" ", len(strings.TrimRight(marker, " "))+1)
			switch rng.IntN(9) {
			case 0:
				lines = append(lines, pad+text())
			case 1:
				lines = append(lines, text()) // lazy line
			case 3:
				lines = append(lines, "", pad+text())
			case 4:
				lines = append(lines, pad+pick("- ", "* ", "1. ", "- [ ] ")+text())
				if rng.IntN(2) == 0 {
					lines = append(lines, pad+"  "+pick("- ", "1. ", "")+text())
				}
			case 5:
				if depth < 2 {
					for _, line := range block(depth + 1) {
						lines = append(lines, pad+line)
					}
				}
			case 6:
				lines = append(lines, pick("   ", "  ", " ", "\t", ""), pad+lead()+text())
			case 7:
				lines = append(lines, pick("    "+text(), pad+"    "+text(), "", "  ", pad+pick("```", "~~~", "$$", "\\[", "<div>", "> ")+text()))
			}
			if rng.IntN(6) == 0 {
				lines = append(lines, pick("", "", "  ", "   "))
			}
		}
		return lines
	}
	quote := func(depth int) []string {
		var lines []string
		for range 1 + rng.IntN(3) {
			switch rng.IntN(10) {
			case 0:
				lines = append(lines, quoteLine(pick("- ", "* ", "1. ", "- [ ] ")+text()))
			case 1:
				lines = append(lines, quoteLine(pick("", " ", "    ")+text()))
			case 2:
				lines = append(lines, quoteLine(""))
			case 3:
				if depth < 2 {
					lines = append(lines, quoteLine(pick(">", "> ", "> > ", ">>")+text()))
				}
			case 4:
				lines = append(lines, quoteLine(pick("# ", "## ", "---", "===", "```", "$$", "| a | b |", "|---|---|", "<div>", "    ", "  - ")+text()))
			default:
				lines = append(lines, quoteLine(text()))
			}
			for rng.IntN(5) == 0 {
				lines = append(lines, lead()+pick(text(), text(), "- "+text(), "    "+text(), "", "  ", "> "+text(), "```", "# h", "|---|---|", "$$", "  \\[ a"))
			}
		}
		return lines
	}
	block = func(depth int) []string {
		switch rng.IntN(20) {
		case 0, 1:
			lines := []string{lead() + text()}
			for rng.IntN(3) == 0 {
				lines = append(lines, lead()+text())
			}
			return lines
		case 2:
			return []string{lead() + strings.Repeat("#", 1+rng.IntN(6)) + " " + text() + pick("", "", " #", " ##", "#")}
		case 3, 4, 5:
			return list(depth)
		case 6, 7, 8:
			return quote(depth)
		case 9:
			fence := pick("```", "```go", "~~~", "``` go title", "~~~ a`b", "````", "   ```", "  ~~~js")
			lines := []string{fence, text()}
			if rng.IntN(2) == 0 {
				lines = append(lines, pick("", "  ", "    x"), text())
			}
			if rng.IntN(4) > 0 {
				c := strings.TrimLeft(fence, " ")[:1]
				lines = append(lines, pick("", "  ", " ")+c+strings.Repeat(c, 2+rng.IntN(2)-1))
			}
			return lines
		case 10:
			return []string{"    " + text(), pick("    ", "     ", "\t", "") + text()}
		case 11:
			lines := []string{lead() + "| " + text() + " | " + text() + " |", lead() + pick("|---|---|", "|:-|-:|", "| --- | :-: |", "---|---", "|-|")}
			for range rng.IntN(4) {
				lines = append(lines, "| "+text()+" | "+text()+" |")
			}
			return lines
		case 12:
			return []string{lead() + pick("---", "***", "___", "- - -", "-----", "* * *")}
		case 13:
			return []string{lead() + pick("<div>"+text()+"</div>", "<!-- c -->", "<div>\n"+text()+"\n</div>", "<pre>\nx\n\ny\n</pre>", "<br>", "<span>"+text(), "<?php x ?>", "<![CDATA[ a ]]>", "</div>", "<a href=\"u\">", "<script>\nx\n</script>")}
		case 14:
			return []string{lead() + pick("$$\nx^2\n$$", "$$x$$", "\\[\na+b\n\\]", "$$ x $$", "\\[ x \\]", "$$\n$$", "$$x", "\\[x")}
		case 15:
			return []string{pick("[ref]: http://x", "[a]: http://x \"t\"", "  [a]: <http://x> 'u'", "[b]:\nhttp://y", "[c]: http://z\n  \"title\"")}
		case 16:
			return []string{pick("", "   ", "  ", "\t", " ")}
		case 17:
			return []string{lead() + text(), lead() + pick("===", "---", "  ===", " --", "=")}
		case 18:
			return []string{pick("- ", "-", "1. ", "* ", "1)") + pick("", " "), pick("  ", "   ", "    ", "") + text()}
		default:
			return []string{lead() + text(), lead() + pick("$$", "\\[", "$$x$$", "\\[x\\]", "```", "# h", "> q", "- b", "1. b", "<div>", "|a|b|\n|-|-|", "***") + text()}
		}
	}
	docs := make([]string, 0, count)
	for range count {
		var lines []string
		for range 1 + rng.IntN(5) {
			lines = append(lines, block(0)...)
			if rng.IntN(5) > 1 {
				lines = append(lines, "")
			}
		}
		docs = append(docs, strings.Join(lines, "\n"))
	}
	return docs
}

// taggedMarkdownTheme tags each style call with its name, as the markdown render probes do, so every style call is visible.
func taggedMarkdownTheme() MarkdownTheme {
	tag := func(name string) func(string) string {
		return func(text string) string { return "<" + name + ">" + text + "</" + name + ">" }
	}
	return MarkdownTheme{
		Heading: tag("h"), Link: tag("a"), LinkUrl: tag("u"), Code: tag("c"), CodeBlock: tag("cb"), CodeBlockBorder: tag("cbb"),
		Quote: tag("q"), QuoteBorder: tag("qb"), Hr: tag("hr"), ListBullet: tag("lb"), Bold: tag("b"), Italic: tag("i"), Strikethrough: tag("s"), Underline: tag("ul"),
	}
}
