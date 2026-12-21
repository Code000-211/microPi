package fastxivext

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeArxivID(t *testing.T) {
	valid := map[string]string{
		"2408.11850":        "2408.11850",
		"arXiv:2408.11850v2": "2408.11850v2",
		"  hep-th/9901001 ": "hep-th/9901001",
		"cs.CL/0102003v1":   "cs.CL/0102003v1",
	}
	for in, want := range valid {
		got, err := normalizeArxivID(in)
		if err != nil || got != want {
			t.Errorf("normalizeArxivID(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	invalid := []string{"", "../etc/passwd", "2408.11850;rm", "not-an-id"}
	for _, in := range invalid {
		if _, err := normalizeArxivID(in); err == nil {
			t.Errorf("expected normalizeArxivID(%q) to fail", in)
		}
	}
}

func TestFetchPaperPDFSourceAndCache(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/pdf/2408.11850.pdf":
			_, _ = w.Write([]byte("%PDF-1.4 fake paper"))
		case "/e-print/2408.11850":
			_, _ = w.Write([]byte("fake-latex-tar-gz"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()

	// First PDF fetch downloads
	res, err := FetchPaper(context.Background(), srv.Client(), srv.URL, dir, "2408.11850", "pdf", "")
	if err != nil {
		t.Fatalf("FetchPaper pdf: %v", err)
	}
	if res.Cached || res.Format != "pdf" || !strings.HasSuffix(res.Path, filepath.Join("papers", "2408.11850.pdf")) {
		t.Fatalf("unexpected pdf result: %+v", res)
	}
	data, err := os.ReadFile(res.Path)
	if err != nil || string(data) != "%PDF-1.4 fake paper" {
		t.Fatalf("unexpected file contents: %q, err=%v", data, err)
	}

	// Second PDF fetch reuses cache without hitting server
	res2, err := FetchPaper(context.Background(), srv.Client(), srv.URL, dir, "2408.11850", "pdf", "")
	if err != nil || !res2.Cached || hits != 1 {
		t.Fatalf("expected cached hit without network call: res=%+v, err=%v, hits=%d", res2, err, hits)
	}

	// Source bundle fetch into custom destDir
	customDir := filepath.Join(dir, "custom")
	srcRes, err := FetchPaper(context.Background(), srv.Client(), srv.URL, dir, "arXiv:2408.11850", "source", customDir)
	if err != nil {
		t.Fatalf("FetchPaper source: %v", err)
	}
	if srcRes.Format != "source" || !strings.HasPrefix(srcRes.Path, customDir) || !strings.HasSuffix(srcRes.Path, ".tar.gz") {
		t.Fatalf("unexpected source result: %+v", srcRes)
	}
}
