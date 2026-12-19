package codingagent

// pi: packages/coding-agent/src/modes/interactive/components/easter-egg-3d.ts

// pi: packages/coding-agent/src/modes/interactive/components/easter-egg-3d.lazy.ts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/coding/piglogin"
	"github.com/MichaelKinsy/PiG/tui"
	"github.com/MichaelKinsy/PiG/tui/widthx"
)

// pig3dOraclePixels is the model's bitmap as rows of block colors, or nil for an empty pixel.
func pig3dOraclePixels(model egg3dModel) [][]any {
	pixels := make([][]any, model.rows)
	for row := range pixels {
		pixels[row] = make([]any, model.columns)
	}
	for _, block := range model.blocks {
		pixels[int(block.home[1])][int(block.home[0])] = block.color
	}
	return pixels
}

// Pi's handleArminSaysHi plays the 3D Armin when playArmin3d can (fullscreen mode only) and otherwise shows the inline
// image (interactive-mode.ts, easter-egg-3d.lazy.ts playEasterEgg3d). PiG plays the 3D pig in fullscreen mode for
// /arminsayshi and /pigsayhi, does nothing while another overlay is open, and keeps the inline pig head inline.
func TestPig3dPlaysOnlyInFullscreen(t *testing.T) {
	pinHeaderTerminal(t, tui.TerminalColorModeTrueColor)
	t.Run("fullscreen plays the 3D pig", func(t *testing.T) {
		m, alt := newLogoClickMode(t, 100, 30)
		m.chatContainer = tui.NewContainer()
		m.handleArminSaysHi()
		if len(m.arminComponents) != 0 || len(m.chatContainer.Children()) != 0 {
			t.Fatal("fullscreen /pigsayhi drew the inline pig head")
		}
		runOwnerTasks(t, m, func() bool { return m.logoAnimation != nil })
		a := m.logoAnimation
		if a.model.puzzleMoves == nil || a.model.origin || a.model.cameraDistance != 80 || !alt.HasOverlay() {
			t.Fatalf("fullscreen /pigsayhi played %+v, want the 3D pig growing out of the center", a.model)
		}
		// A second command while it plays starts nothing else.
		m.handleArminSaysHi()
		if len(m.arminComponents) != 0 || m.logoAnimation != a {
			t.Fatal("a second /pigsayhi while the 3D pig plays changed what plays")
		}
		a.close()
		a.close()
		if m.logoAnimationPlaying || alt.HasOverlay() {
			t.Fatal("the 3D pig did not close")
		}
		m.disposeLogoAnimation()
	})
	t.Run("an open overlay plays nothing", func(t *testing.T) {
		m, alt := newLogoClickMode(t, 100, 30)
		m.chatContainer = tui.NewContainer()
		dialog := alt.ShowOverlay(tui.NewText("dialog"), tui.OverlaySpec{Anchor: "center"}.Options())
		m.handleArminSaysHi()
		if m.logoAnimationPlaying || len(m.arminComponents) != 0 || len(m.chatContainer.Children()) != 0 {
			t.Fatal("/pigsayhi over an open overlay played or drew something")
		}
		dialog.Hide()
	})
	t.Run("inline keeps the flat pig head", func(t *testing.T) {
		m := newPendingDisplayHarness(t)
		m.chatContainer = tui.NewContainer()
		m.handleArminSaysHi()
		if len(m.arminComponents) != 1 || m.logoAnimationPlaying {
			t.Fatal("inline /pigsayhi did not draw the inline pig head")
		}
		m.disposeArminComponents()
	})
}

// TestPig3dFramesAreBoundedAndAnimate renders the default sprite's 3D pig at the growing, spinning, mid-shuffle, flying-home and
// leaving phases. Every frame fits the screen, and no two phases draw the same frame. The engine's pixels are compared with
// the pinned Pi in TestPig3dAnimationMatchesPinnedPi.
func TestPig3dFramesAreBoundedAndAnimate(t *testing.T) {
	pinHeaderTerminal(t, tui.TerminalColorModeTrueColor)
	const width, height = 60, 20
	clock := &logoTestClock{}
	clock.at(0)
	a := newPig3dAnimation(func() int { return height }, logoTestScreen(), piglogin.Default(), logoRgb{220, 220, 220}, logoRgb{12, 14, 18}, func() time.Time { return clock.now }, func() {})
	frames := map[string][]string{}
	for _, at := range []float64{0.3, 1.4, 3.0, logoPuzzleStart + 1.5, logoPuzzleStart + logoShuffleEnd + 0.5} {
		clock.at(at * 1000)
		frames[fmt.Sprintf("%.3f", at)] = a.Render(width)
	}
	exit := logoPuzzleStart + 2.0
	clock.at(exit * 1000)
	a.close()
	clock.at((exit + 0.4) * 1000)
	frames["exit"] = a.Render(width)
	seen := map[string]string{}
	for name, lines := range frames {
		if len(lines) == 0 || len(lines) > height {
			t.Errorf("frame %s has %d lines, want 1..%d", name, len(lines), height)
		}
		for i, line := range lines {
			if w := widthx.VisibleWidth(line); w > width {
				t.Errorf("frame %s line %d is %d cells wide, want at most %d", name, i, w, width)
			}
		}
		key := strings.Join(lines, "\n")
		if other, dup := seen[key]; dup {
			t.Errorf("frames %s and %s are identical: the animation did not advance", name, other)
		}
		seen[key] = name
	}
}

// blockOffsets flies every block home as Pi's does (easter-egg-3d.ts:1148-1155): `remaining = 1 - smooth(u)` and
// `z * remaining + (index % 2 === 0 ? arc : -arc)` with `arc = Math.sin(Math.PI * clamp01(u)) * 0.8`, each product and
// return value rounded before the next sum. The expected numbers are node's for that expression at the same times, where a
// fused multiply-add changes the last bit.
func TestPig3dFlightHomeOffsetsRoundLikePi(t *testing.T) {
	clock := &logoTestClock{}
	clock.at(0)
	a := newPig3dAnimation(func() int { return 30 }, logoTestScreen(), piglogin.Default(), logoRgb{220, 220, 220}, logoRgb{12, 14, 18}, func() time.Time { return clock.now }, func() {})
	for _, tc := range []struct {
		ms   float64
		want [2][3]float64
	}{
		{8813.754, [2][3]float64{{0.04790037906517408, 0, 0.44183224652396497}, {0, -0.04790037906517408, -0.48973262558913905}}},
		{8630.198, [2][3]float64{{0.26668954198746375, 0, 0.7340059264976962}, {0, -0.26668954198746375, -1.00069546848516}}},
	} {
		offsets := a.blockOffsets(tc.ms / 1000)
		// The expected values assume block 0 starts the flight one pixel right of home and block 1 one pixel up and nearer.
		for index, moved := range [2]logoCell3{{1, 0, 0}, {0, -1, -1}} {
			home := a.model.blocks[index].home
			position := a.shuffle.steps[logoPuzzleSteps][index]
			if displacement := (logoCell3{position[0] - home[0], position[1] - home[1], position[2] - home[2]}); displacement != moved {
				t.Fatalf("block %d starts the flight home displaced by %v, want %v", index, displacement, moved)
			}
			if got := offsets[index]; got != tc.want[index] {
				t.Errorf("at %v ms block %d offset = %v, want %v", tc.ms, index, got, tc.want[index])
			}
		}
	}
}
