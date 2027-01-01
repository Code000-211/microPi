package widthx

import "testing"

// µPi: guards GetLinkAtColumn OSC 8 lookup and Ctrl+Click plain http(s):// URL fallback.
func TestGetLinkAtColumn(t *testing.T) {
	oscLine := "see \x1b]8;;https://example.com/docs\x1b\\docs\x1b]8;;\x1b\\ now"
	if got, ok := GetLinkAtColumn(oscLine, 5, false); !ok || got != "https://example.com/docs" {
		t.Fatalf("OSC 8 match = (%q, %v), want https://example.com/docs", got, ok)
	}

	plainLine := "server at \x1b[36mhttp://localhost:8080/app).\x1b[0m done"
	if _, ok := GetLinkAtColumn(plainLine, 12, false); ok {
		t.Fatal("expected plain URL not matched when matchPlainURL=false")
	}
	if got, ok := GetLinkAtColumn(plainLine, 12, true); !ok || got != "http://localhost:8080/app" {
		t.Fatalf("plain URL match = (%q, %v), want http://localhost:8080/app", got, ok)
	}
	if _, ok := GetLinkAtColumn(plainLine, 35, true); ok {
		t.Fatal("expected trailing punctuation outside trimmed URL not to match")
	}

	wikiLine := "ref (https://en.wikipedia.org/wiki/Go_(programming_language))"
	if got, ok := GetLinkAtColumn(wikiLine, 10, true); !ok || got != "https://en.wikipedia.org/wiki/Go_(programming_language)" {
		t.Fatalf("balanced parens URL = (%q, %v), want Wikipedia URL", got, ok)
	}
}
