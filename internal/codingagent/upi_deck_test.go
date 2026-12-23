package codingagent

import (
	"io"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/coding/piglogin"
	"github.com/MichaelKinsy/PiG/internal/coding/pigversion"
	"github.com/MichaelKinsy/PiG/internal/codingagent/jobs"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

func TestUpiDarkThemeLoadsAndRendersAccentBarCodeBlock(t *testing.T) {
	prev := tui.ActiveTheme()
	t.Cleanup(func() { tui.SetThemeInstance(prev) })

	th, err := tui.LoadBuiltinThemeWithMode("upi-dark", tui.TerminalColorModeTrueColor)
	if err != nil {
		t.Fatalf("LoadBuiltinThemeWithMode(upi-dark): %v", err)
	}
	if th.Name != "upi-dark" {
		t.Fatalf("theme name = %q, want upi-dark", th.Name)
	}
	tui.SetThemeInstance(th)

	md := tui.NewMarkdown("```go\nfunc main() {}\n```")
	lines := md.Render(80)
	joined := strings.Join(lines, "\n")
	plain := stripANSITest(joined)
	if !strings.Contains(plain, "▎ go") {
		t.Fatalf("expected frameless accent-bar header '▎ go', got:\n%s", plain)
	}
	if strings.Contains(plain, "```") {
		t.Fatalf("expected no raw backtick fences in upi-dark codeblock, got:\n%s", plain)
	}
	// Verify cool charcoal-slate #25282D (37;40;45) background escape sequence is present.
	if !strings.Contains(joined, "48;2;37;40;45") {
		t.Fatalf("expected #25282D background in upi-dark codeblock, got raw:\n%q", joined)
	}
}

func TestUpiStartupHeaderUsesMicroPiBrandingAndGoldLogo(t *testing.T) {
	head := piglogin.MicroPiHeadLines(tui.TerminalColorModeTrueColor)
	if len(head) != piglogin.HeadRows {
		t.Fatalf("MicroPiHeadLines rows = %d, want %d", len(head), piglogin.HeadRows)
	}
	m := &InteractiveMode{
		opts:      InteractiveModeOptions{LoginVisible: true, MicroPiUI: true},
		extHeader: newSpecialLinesComponent(nil),
		tuiInst:   tui.NewWithOutput(io.Discard, 100, 45),
	}
	m.restoreBuiltInHeader()
	lines := m.extHeader.Render(100)
	plain := stripANSITest(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "µPi v"+pigversion.MicroPiVersion) {
		t.Fatalf("expected µPi version in startup header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "µPi can explain its own features") || !strings.Contains(plain, "extend µPi.") {
		t.Fatalf("expected µPi onboarding text, got:\n%s", plain)
	}
	if strings.Contains(plain, "PiG can explain") {
		t.Fatalf("unexpected PiG onboarding text in MicroPiUI header:\n%s", plain)
	}
}

func TestUpiDeckTopBarAndCollapsibleLiveHUD(t *testing.T) {
	mgr := jobs.NewManager()
	m := &InteractiveMode{
		opts:       InteractiveModeOptions{MicroPiUI: true, BackgroundJobs: mgr},
		statusLine: NewFooterComponent(nil, "default", nil),
		tuiInst:    tui.NewWithOutput(io.Discard, 120, 40),
	}
	m.statusLine.SetCwd("/root/microPi")

	if topBar := m.upiDeckTopBarComponent(); topBar != nil {
		t.Fatal("expected nil UpiDeckTopBar (topbar removed)")
	}

	hud := m.upiLiveHUDComponent().(*UpiLiveHUD)
	if !hud.IsExpanded() {
		t.Fatal("expected Live Activity drawer to be expanded by default")
	}
	expanded := hud.Render(120)
	if len(expanded) < 3 {
		t.Fatalf("expanded drawer lines = %d, want >= 3", len(expanded))
	}
	for i, line := range expanded {
		if w := widthx.VisibleWidth(line); w > 120 {
			t.Fatalf("expanded drawer line %d width = %d exceeds 120", i, w)
		}
	}

	bar := m.upiPowerlineBarComponent()
	if bar == nil {
		t.Fatal("expected non-nil UpiPowerlineBar")
	}
	barLines := bar.Render(120)
	if len(barLines) != 1 {
		t.Fatalf("O2 powerline bar lines = %d, want 1", len(barLines))
	}
	if w := widthx.VisibleWidth(barLines[0]); w > 120 {
		t.Fatalf("O2 powerline bar width = %d exceeds 120", w)
	}
	barPlain := stripANSITest(barLines[0])
	for _, want := range []string{"µPi", "microPi", "alt+a", "Ctx"} {
		if !strings.Contains(barPlain, want) {
			t.Fatalf("O2 powerline bar missing %q in %q", want, barPlain)
		}
	}

	// Toggle via Alt+A shortcut -> collapses to 0 lines above composer
	if !m.handleUpiDeckKey("\x1ba") {
		t.Fatal("expected Alt+A to be handled by handleUpiDeckKey")
	}
	if hud.IsExpanded() {
		t.Fatal("expected HUD to be collapsed after Alt+A")
	}
	if collapsed := hud.Render(120); len(collapsed) != 0 {
		t.Fatalf("collapsed O2 HUD should render 0 lines, got %d", len(collapsed))
	}

	// Re-open via Alt+A, then click header row (Y==0) -> collapses back
	if !m.handleUpiDeckKey("\x1ba") || !hud.IsExpanded() {
		t.Fatal("expected second Alt+A to re-expand HUD")
	}
	res := hud.HandleMouse(tui.TuiMouseEvent{Type: tui.MouseClick, X: 5, Y: 0})
	if res == nil || !res.Handled {
		t.Fatal("expected mouse click on HUD header to be handled")
	}
	if hud.IsExpanded() {
		t.Fatal("expected HUD to collapse after clicking header")
	}
}
