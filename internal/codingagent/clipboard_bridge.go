package codingagent

// µPi: SSH clipboard image bridge (`upi clip-serve`) and data-URI image paste support.
// Enables pasting screenshots from the local OS clipboard into a remote `upi`
// session running inside SSH/tmux/byobu via `ssh -R 4178:127.0.0.1:4178`.

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/MichaelKinsy/PiG/internal/imageprocessing"
)

const (
	// DefaultClipboardBridgeAddr is the localhost address `upi clip-serve` listens on.
	DefaultClipboardBridgeAddr = "127.0.0.1:4178"
	// EnvClipboardURL points remote `upi` to a clipboard bridge (e.g. http://127.0.0.1:4178).
	EnvClipboardURL = "MICROPI_CLIPBOARD_URL"
	// EnvClipboardToken sets an optional bearer token for the clipboard bridge.
	EnvClipboardToken = "MICROPI_CLIPBOARD_TOKEN"

	clipboardBridgeMaxBytes     = 20 * 1024 * 1024
	clipboardBridgeExplicitWait = 2 * time.Second
	clipboardBridgeAutoWait     = 300 * time.Millisecond
)

// clipboardBridgeRead is a test seam for remote clipboard bridge HTTP reads.
var clipboardBridgeRead = readClipboardImageFromBridge

// NewClipboardBridgeHandler returns an HTTP handler serving local clipboard
// images at GET /image and liveness at GET /health.
func NewClipboardBridgeHandler(token string, readImage func(context.Context) ([]byte, string, error)) http.Handler {
	if readImage == nil {
		readImage = ReadClipboardImageContext
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /image", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && !validBearerToken(r.Header.Get("Authorization"), token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		data, mime, err := readImage(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if len(data) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if mime == "" {
			mime = "image/png"
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
	return mux
}

func validBearerToken(header, want string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := strings.TrimSpace(header[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// RunClipServeCLI runs `upi clip-serve [--listen 127.0.0.1:4178] [--token <secret>]`.
func RunClipServeCLI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("clip-serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", DefaultClipboardBridgeAddr, "Local address to bind (host:port)")
	token := fs.String("token", os.Getenv(EnvClipboardToken), "Optional bearer token (or set MICROPI_CLIPBOARD_TOKEN)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "clip-serve: listen %s: %v\n", *listen, err)
		return 1
	}
	addr := ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	if port == "" {
		port = "4178"
	}

	srv := &http.Server{
		Handler:           NewClipboardBridgeHandler(*token, ReadClipboardImageContext),
		ReadHeaderTimeout: 5 * time.Second,
	}

	fmt.Fprintf(stdout, "upi clipboard bridge listening on http://%s\n", addr)
	fmt.Fprintf(stdout, "Forward over SSH:  ssh -R %s:%s user@host\n", port, addr)
	if port != "4178" {
		fmt.Fprintf(stdout, "Remote env:        export %s=http://127.0.0.1:%s\n", EnvClipboardURL, port)
	} else {
		fmt.Fprintf(stdout, "Remote upi auto-detects 127.0.0.1:4178 inside SSH sessions (Ctrl+V to paste).\n")
	}
	if *token != "" {
		fmt.Fprintf(stdout, "Auth enabled:      export %s=<your-token> on the remote host\n", EnvClipboardToken)
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-sigCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(stderr, "clip-serve: %v\n", err)
		return 1
	}
	return 0
}

func readClipboardImageFromBridge(ctx context.Context, baseURL, token string, timeout time.Duration) ([]byte, string, error) {
	url := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/image"
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNoContent {
		return nil, "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("clipboard bridge HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, clipboardBridgeMaxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 {
		return nil, "", nil
	}
	if len(data) > clipboardBridgeMaxBytes {
		return nil, "", errors.New("clipboard bridge image exceeds 20 MB limit")
	}
	mime := baseMIME(resp.Header.Get("Content-Type"))
	if mime == "" {
		mime = imageprocessing.DetectSupportedImageMimeType(data)
	}
	if mime == "" {
		mime = "application/octet-stream"
	}
	return data, mime, nil
}

func isSSHSessionEnv() bool {
	return clipboardEnv("SSH_CONNECTION") != "" ||
		clipboardEnv("SSH_CLIENT") != "" ||
		clipboardEnv("SSH_TTY") != ""
}

// decodeDataURIImage decodes a base64 `data:image/...;base64,...` string into
// raw bytes and MIME type so users can also paste encoded images directly.
func decodeDataURIImage(text string) ([]byte, string, bool) {
	s := strings.TrimSpace(text)
	if !strings.HasPrefix(s, "data:image/") {
		return nil, "", false
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return nil, "", false
	}
	meta := s[len("data:"):comma]
	if !strings.HasSuffix(strings.ToLower(meta), ";base64") {
		return nil, "", false
	}
	mime := baseMIME(strings.TrimSuffix(meta, meta[len(meta)-len(";base64"):]))
	b64 := strings.TrimSpace(s[comma+1:])
	if b64 == "" || len(b64) > (clipboardBridgeMaxBytes*4/3)+16 {
		return nil, "", false
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 || len(data) > clipboardBridgeMaxBytes {
		return nil, "", false
	}
	if detected := imageprocessing.DetectSupportedImageMimeType(data); detected != "" {
		mime = detected
	}
	if mime == "" {
		return nil, "", false
	}
	return data, mime, true
}
