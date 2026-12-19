package tui

// Component width sweep: renders PiG components with adversarial width
// content (emoji ZWJ/flags/keycaps/VS16, CJK, combining marks, Indic
// conjuncts, zero-width and control chars, tabs, SGR and OSC 8) at every
// width 20..200 and asserts no row's widthx.VisibleWidth (Pi's visibleWidth
// exactly, see widthx/pi_width_diff_test.go) exceeds the allotted width,
// which is the condition Pi's renderer crashes on.

import (
	"io"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui/widthx"
)

var sweepContent = []string{
	"👨‍👩‍👧‍👦🏳️‍🌈🇺🇸🇬🇧1️⃣⚠️❤️‍🔥👍🏽🫱🏻‍🫲🏿 family flags keycaps",
	"日本語のテキストと한국어와中文混合ｈａｌｆ ｶﾀｶﾅ テスト",
	"Z̴̢̛̗͓͖̹a̷͚͎l̶̰g̵̝o क्ष स्त्र ক্ষ กำ ລຳ \u200b\u200d\ufeff\u00ad",
	"\x1b[1;31mbold red\x1b[0m \x1b]8;;https://example.com/very/long/path/that/keeps/going\x1b\\link text here\x1b]8;;\x1b\\ tail",
	"tabs\tin\tthe\tmiddle\tof\ttext and a verylongunbrokenwordthatmustbebrokenacrosslines" + strings.Repeat("🚀", 40),
	"| 名前 | 説明 | ✓ |\n|---|---|---|\n| 👨‍👩‍👧 | テキスト | ⚠️ |",
	"`code 👍🏽 span` **bold 日本** _it_ ~~del~~ > quote ⎿ → ⏺ ●",
	"```\nfunc main() {\t// 日本語 👨‍👩‍👧‍👦\n}\n```",
}

type sweepCase struct {
	name   string
	render func(width int) []string
}

func sweepCases() []sweepCase {
	all := strings.Join(sweepContent, "\n\n")
	var cs []sweepCase
	//nolint:gocritic // appendCombine: one case per line keeps each sweep case readable.
	cs = append(cs, sweepCase{"Markdown", func(w int) []string { return NewMarkdown(all).Render(w) }})
	cs = append(cs, sweepCase{"Text", func(w int) []string { return NewText(all).Render(w) }})
	cs = append(cs, sweepCase{"TruncatedText", func(w int) []string { return NewTruncatedText(all, 0, 0).Render(w) }})
	cs = append(cs, sweepCase{"Box(Text)", func(w int) []string {
		b := NewBox()
		b.AddChild(NewText(all))
		return b.Render(w)
	}})
	cs = append(cs, sweepCase{"Editor", func(w int) []string {
		e := NewEditor()
		e.SetText(all)
		return e.Render(w)
	}})
	cs = append(cs, sweepCase{"FilterableList", func(w int) []string {
		return NewFilterableList("選択 👨‍👩‍👧‍👦 title", sweepContent).Render(w)
	}})
	cs = append(cs, sweepCase{"SettingsList", func(w int) []string {
		var items []SettingItem
		for i, s := range sweepContent {
			items = append(items, SettingItem{ID: string(rune('a' + i)), Label: s, Description: s, CurrentValue: s, Values: []string{s}})
		}
		return NewSettingsList(items, 10, GetSettingsListTheme(), nil, nil, SettingsListOptions{EnableSearch: true}).Render(w)
	}})
	cs = append(cs, sweepCase{"UserMessageComponent", func(w int) []string { return NewUserMessageComponent(all, nil, 1, nil, "", "").Render(w) }})
	cs = append(cs, sweepCase{"UserMessageSelectorComponent", func(w int) []string { return newUserMessageSelectorForTest(sweepContent).Render(w) }})
	cs = append(cs, sweepCase{"ToolExecution", func(w int) []string {
		c := newToolCardForTest("bash 👨‍👩‍👧‍👦", all)
		c.SetResult(all, true, 0)
		c.SetExpanded(true)
		return c.Render(w)
	}})
	cs = append(cs, sweepCase{"Loader", func(w int) []string { return NewLoader(nil, nil, nil, sweepContent[0]+sweepContent[1], nil).Render(w) }})
	cs = append(cs, sweepCase{"BorderedLoader", func(w int) []string {
		return NewBorderedLoader(nil, ActiveTheme(), sweepContent[0]+sweepContent[1]).Render(w)
	}})
	return cs
}

// openWidthViolations lists overflow cases found by this sweep that are not
// yet fixed (none today). Add an entry only with a note on whether upstream
// overflows identically.
var openWidthViolations = map[string]func(width int) bool{}

func TestComponentWidthSweep(t *testing.T) {
	rows, violations, open := 0, 0, 0
	cases := sweepCases()
	for _, c := range cases {
		for w := 20; w <= 200; w++ {
			for i, line := range c.render(w) {
				rows++
				if vw := widthx.VisibleWidth(line); vw > w {
					if known := openWidthViolations[c.name]; known != nil && known(w) {
						open++
						t.Logf("OPEN %s width=%d row %d: visibleWidth %d > %d: %+q", c.name, w, i, vw, w, line)
						continue
					}
					violations++
					if violations <= 30 {
						t.Errorf("%s width=%d row %d: visibleWidth %d > %d: %+q", c.name, w, i, vw, w, line)
					}
				}
			}
		}
	}
	t.Logf("component width sweep: components=%d widths=20..200 rows=%d violations=%d open=%d", len(cases), rows, violations, open)
}

// TestOverlayCompositeWidthSweep composites an adversarial overlay over an
// adversarial background at every column and several overlay widths, for
// terminal widths 20..80, and asserts no composited row is over-wide.
func TestOverlayCompositeWidthSweep(t *testing.T) {
	rows, violations := 0, 0
	for tw := 20; tw <= 80; tw += 3 {
		var bg []string
		for _, s := range sweepContent {
			for l := range strings.SplitSeq(s, "\n") {
				bg = append(bg, widthx.TruncateToWidth(l, tw, "", false))
			}
		}
		for col := 0; col < tw; col += 2 {
			for _, ow := range []int{3, 7, 12} {
				ui := newManualRenderTUI(io.Discard, tw, len(bg))
				ui.ShowOverlay(&recordingComponent{lines: strings.Split(strings.Join(sweepContent, "\n"), "\n")},
					OverlayOptions{width: overlayCells(ow), anchor: overlayTopLeft, row: overlayCells(1), col: overlayCells(col)})
				for i, line := range ui.composeOverlayLines(bg, tw, len(bg)) {
					rows++
					if vw := widthx.VisibleWidth(line); vw > tw {
						violations++
						if violations <= 20 {
							t.Errorf("overlay tw=%d col=%d ow=%d row %d: visibleWidth %d: %+q", tw, col, ow, i, vw, line)
						}
					}
				}
			}
		}
	}
	t.Logf("overlay composite sweep: rows=%d violations=%d", rows, violations)
}
