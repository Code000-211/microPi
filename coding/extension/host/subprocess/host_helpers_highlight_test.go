package subprocess

import "testing"

func TestHighlightCodeLinesRejectsAPaletteMissingAToken(t *testing.T) {
	if _, err := HighlightCodeLines("x", "javascript", []byte(`{"name":"bad","foregrounds":{"accent":"<a>"},"backgrounds":{}}`)); err == nil {
		t.Fatal("a palette without the interface's tokens drew")
	}
}
