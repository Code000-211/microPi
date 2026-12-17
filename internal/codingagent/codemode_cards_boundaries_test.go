package codingagent

import (
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// Pi's getTextOutput names an image without a MIME type "image/unknown" (`img.mimeType ?? "image/unknown"`); a Go ImageContent cannot tell an
// absent type from an empty one, so the oracle probes never use it.
func TestCodemodeTextOutputNamesAnImageWithoutMimeType(t *testing.T) {
	got := codemodeTextOutput([]ai.ToolResultMessageContent{ai.ImageContent{}}, true)
	if want := "[Image: [image/unknown]]"; got != want {
		t.Fatalf("codemodeTextOutput = %q, want %q", got, want)
	}
}
