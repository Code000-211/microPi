package ai

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// µPi: empirical sweep test and benchmark verifying ClampMaxTokensToContext
// prevents strict-ceiling (input + max_tokens > contextWindow) 400 overflows
// across 90%–99.9% context fill on 128K and 200K models.
func TestClampMaxTokensToContext_StrictCeilingSweep(t *testing.T) {
	windows := []struct {
		name      string
		window    int
		maxOutput int
	}{
		{"128K", 128_000, 16_384},
		{"200K", 200_000, 32_768},
	}
	fillPcts := []float64{
		0.900, 0.910, 0.920, 0.930, 0.940,
		0.950, 0.960, 0.965, 0.970, 0.975,
		0.980, 0.985, 0.990, 0.995, 0.999,
	}

	totalCases := 0
	baselineOverflows := 0
	clampedOverflows := 0
	minHeadroomBelowWindow := math.MaxInt

	for _, w := range windows {
		model := clampModel(w.window)
		for _, pct := range fillPcts {
			totalCases++
			input := int(math.Round(float64(w.window) * pct))
			ctx := clampContextWithInput(input)

			if input+w.maxOutput > w.window {
				baselineOverflows++
			}
			clamped := ClampMaxTokensToContext(model, ctx, w.maxOutput)
			if clamped < minMaxTokens {
				t.Fatalf("%s @ %.1f%% (input=%d): clamped=%d < %d", w.name, pct*100, input, clamped, minMaxTokens)
			}
			if clamped > w.maxOutput {
				t.Fatalf("%s @ %.1f%% (input=%d): clamped=%d > requested %d", w.name, pct*100, input, clamped, w.maxOutput)
			}
			if input+clamped > w.window {
				clampedOverflows++
				t.Errorf("%s @ %.1f%% (input=%d): overflow input+clamped=%d > window=%d", w.name, pct*100, input, input+clamped, w.window)
			}
			headroom := w.window - (input + clamped)
			if headroom < minHeadroomBelowWindow {
				minHeadroomBelowWindow = headroom
			}
		}
	}

	t.Logf("ClampMaxTokensToContext strict-ceiling sweep (90.0%%-99.9%% across 128K & 200K, %d cases): unclamped baseline overflows=%d/%d (%.1f%%), clamped overflows=%d/%d (0.0%%), min headroom=%d tokens",
		totalCases, baselineOverflows, totalCases, float64(baselineOverflows)*100/float64(totalCases),
		clampedOverflows, totalCases, minHeadroomBelowWindow)

	if clampedOverflows != 0 {
		t.Fatalf("expected 0 clamped overflow violations, got %d", clampedOverflows)
	}
	if baselineOverflows == 0 {
		t.Fatal("expected unclamped baseline to exhibit overflows in 90%-99.9% sweep")
	}
}

func BenchmarkClampMaxTokensToContext(b *testing.B) {
	cases := []struct {
		name      string
		window    int
		maxOutput int
		input     int
		trailing  int
	}{
		{"128K_anchored_95pct", 128_000, 16_384, 121_600, 0},
		{"200K_anchored_95pct", 200_000, 32_768, 190_000, 0},
		{"200K_anchored_plus_4_trailing", 200_000, 32_768, 185_000, 4},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			model := clampModel(tc.window)
			msgs := []Message{
				UserMessage{Content: UserText("hi"), Timestamp: 1},
				estimateAssistant(2, tc.input),
			}
			chunk := strings.Repeat("token ", 500)
			for i := range tc.trailing {
				msgs = append(msgs, UserMessage{
					Content:   UserText(fmt.Sprintf("turn %d: %s", i, chunk)),
					Timestamp: int64(3 + i),
				})
			}
			ctx := NormalizeContext(Context{Messages: msgs})
			b.ReportAllocs()
			b.ResetTimer()
			var sink int
			for range b.N {
				sink = ClampMaxTokensToContext(model, ctx, tc.maxOutput)
			}
			if sink < minMaxTokens {
				b.Fatalf("unexpected clamped maxTokens: %d", sink)
			}
		})
	}
}
