package tui

import (
	"slices"
	"strings"
	"testing"
)

// TestMarkdownDisplayMathWiderThanTheContentWidthFallsBackToRawSource ports packages/tui/test/markdown.test.ts "falls back to
// raw source when display math is wider than the content width" (cd1ea342, #11483): Markdown with no padding, ANSI stripped, trimEnd per line.
func TestMarkdownDisplayMathWiderThanTheContentWidthFallsBackToRawSource(t *testing.T) {
	source := strings.Join([]string{
		"\\[",
		`\frac{\partial^2 u}{\partial x^2} + \frac{\partial^2 u}{\partial y^2} = \sum_{i=1}^{n} \frac{1}{i^2} + \int_0^1 f(x)\,dx`,
		"\\]",
	}, "\n")
	render := func(width int) []string {
		return markdownPlainLines(NewMarkdownWithOptions(source, 0, 0, nil, nil, nil).Render(width))
	}

	if got, want := render(40), []string{
		"∂² u   ∂² u   n   1   1",
		"──── + ──── = ∑   ── +∫ f(x) dx",
		"∂ x²   ∂ y²  i=1  i²  0",
	}; !slices.Equal(got, want) {
		t.Fatalf("width 40: got %q, want %q", got, want)
	}

	narrow := render(30)
	if narrow[0] != "\\[" {
		t.Errorf("first row %q, want \\[", narrow[0])
	}
	if last := narrow[len(narrow)-1]; last != "\\]" {
		t.Errorf("last row %q, want \\]", last)
	}
	for _, line := range narrow {
		if strings.Contains(line, "─") {
			t.Errorf("row %q keeps the fraction bar", line)
		}
		if len([]rune(line)) > 30 {
			t.Errorf("row %q is wider than 30", line)
		}
	}
}
