package codingagent

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
)

// tinyValidPNG is a minimal 1x1 PNG header + bytes for bridge/data-URI tests.
var tinyValidPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// TestClipboardBridgeHandlerAndClient guards µPi's `upi clip-serve` HTTP bridge
// used to paste local clipboard images into a remote SSH/tmux `upi` session.
func TestClipboardBridgeHandlerAndClient(t *testing.T) {
	var payload []byte
	srv := httptest.NewServer(NewClipboardBridgeHandler("secret-tok", func(context.Context) ([]byte, string, error) {
		return payload, "image/png", nil
	}))
	defer srv.Close()

	// Health check succeeds without auth.
	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health status = %d, want 200", resp.StatusCode)
	}

	// Wrong token returns 401.
	if _, _, err := readClipboardImageFromBridge(t.Context(), srv.URL, "wrong", clipboardBridgeExplicitWait); err == nil {
		t.Fatal("expected error for wrong bearer token")
	}

	// Empty clipboard returns (nil, "", nil) (HTTP 204).
	data, mime, err := readClipboardImageFromBridge(t.Context(), srv.URL, "secret-tok", clipboardBridgeExplicitWait)
	if err != nil || data != nil || mime != "" {
		t.Fatalf("empty bridge = (%v, %q, %v), want (nil, \"\", nil)", data, mime, err)
	}

	// Non-empty clipboard returns image bytes via ReadClipboardImageContext when MICROPI_CLIPBOARD_URL is set.
	payload = tinyValidPNG
	origEnv := clipboardEnv
	t.Cleanup(func() { clipboardEnv = origEnv })
	clipboardEnv = func(k string) string {
		switch k {
		case EnvClipboardURL:
			return srv.URL
		case EnvClipboardToken:
			return "secret-tok"
		default:
			return ""
		}
	}

	gotData, gotMime, err := ReadClipboardImageContext(t.Context())
	if err != nil {
		t.Fatalf("ReadClipboardImageContext via bridge: %v", err)
	}
	if gotMime != "image/png" || !bytes.Equal(gotData, tinyValidPNG) {
		t.Fatalf("got mime=%q len=%d, want image/png len=%d", gotMime, len(gotData), len(tinyValidPNG))
	}
}

// TestDecodeDataURIImage guards pasting base64 data:image/... URIs as image attachments.
func TestDecodeDataURIImage(t *testing.T) {
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(tinyValidPNG)
	data, mime, ok := decodeDataURIImage(uri)
	if !ok || mime != "image/png" || !bytes.Equal(data, tinyValidPNG) {
		t.Fatalf("decodeDataURIImage valid = (%v, %q, len=%d), want (true, image/png, len=%d)", ok, mime, len(data), len(tinyValidPNG))
	}
	if _, _, ok := decodeDataURIImage("https://example.com/a.png"); ok {
		t.Fatal("plain URL must not decode as data URI")
	}
	if _, _, ok := decodeDataURIImage("data:image/png;base64,!!!not-base64!!!"); ok {
		t.Fatal("invalid base64 must not decode")
	}
}
