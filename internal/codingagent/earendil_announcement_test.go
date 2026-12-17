package codingagent

// pi: packages/coding-agent/src/modes/interactive/components/earendil-announcement.ts

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

func TestEarendilInvalidationRefreshesImageCapabilities(t *testing.T) {
	caps := tui.GetCapabilities()
	t.Cleanup(func() { tui.SetCapabilities(caps) })
	tui.SetCapabilities(tui.TerminalCapabilities{})
	component := newEarendilAnnouncementComponent()
	if got := strings.Join(component.Render(80), "\n"); !strings.Contains(got, "clankolas.png") {
		t.Fatal("missing fallback before capability negotiation")
	}
	tui.SetCapabilities(tui.TerminalCapabilities{Images: tui.ImageProtocolKitty})
	component.Invalidate()
	if got := strings.Join(component.Render(80), "\n"); !strings.Contains(got, "\x1b_G") {
		t.Fatal("announcement retained fallback after image capability invalidation")
	}
}

func BenchmarkEarendilAnnouncementRender(b *testing.B) {
	caps := tui.GetCapabilities()
	b.Cleanup(func() { tui.SetCapabilities(caps) })
	tui.SetCapabilities(tui.TerminalCapabilities{})
	component := newEarendilAnnouncementComponent()
	component.Render(100)
	b.ReportAllocs()
	for b.Loop() {
		component.Render(100)
	}
}

func TestEarendilAssetRecordedHash(t *testing.T) {
	const recorded = "169acd0dfe6fbb8d8742ed24a3fc654fd0b2e2d4223c733249c5493723f1b72d"
	if got := fmt.Sprintf("%x", sha256.Sum256(clankolasPNG)); got != recorded {
		t.Fatalf("asset changed: %s; review assets/README.md attribution and upstream pin", got)
	}
}

// earendil-announcement.ts:30-52: a Container of border, title, spacer, two texts, spacer, image, spacer, border.
func TestEarendilAnnouncementIsAContainerOfPisChildren(t *testing.T) {
	children := newEarendilAnnouncementComponent().Children()
	if len(children) != 9 {
		t.Fatalf("children = %d, want 9", len(children))
	}
	for _, i := range []int{0, 8} {
		if _, ok := children[i].(*tui.DynamicBorder); !ok {
			t.Fatalf("child %d is %T, want the border", i, children[i])
		}
	}
}
