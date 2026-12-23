package websearchext

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// µPi: guards SearXNG search execution, host dedup, URL filtering, HTML excerpting, and search/excerpt TTL caching.
func TestClientExecuteAndCaching(t *testing.T) {
	var searchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searchCalls.Add(1)
		if r.URL.Path != "/api/search" || r.URL.Query().Get("q") != "go & rust" || r.URL.Query().Get("format") != "json" {
			t.Errorf("unexpected request %s", r.URL)
		}
		_, _ = io.WriteString(w, `{"results":[
			{"title":"  Alpha  \n  Title ","url":"https://a.example:443/doc#frag","content":"snippet  one"},
			{"title":"Dup","url":"https://a.example/double","content":"dup"},
			{"title":"Beta","url":"https://b.example/page","content":"fallback"},
			{"title":"Local","url":"file:///etc/passwd"},
			{"title":"WeirdPort","url":"https://c.example:8443/secret"}
		]}`)
	}))
	defer srv.Close()

	var pageCalls atomic.Int32
	pages := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		pageCalls.Add(1)
		status := http.StatusOK
		if r.URL.Host == "b.example" {
			status = http.StatusForbidden
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"text/html; charset=utf-8"}},
			Body:       io.NopCloser(strings.NewReader("<SCRIPT>bad</SCRIPT><nav>menu<nav>sub</nav>still-menu</nav><p>useful &amp; readable</p>")),
		}, nil
	})}

	client := NewClient(srv.URL+"/api", srv.Client(), pages)

	// 1) fetch=false hits SearXNG once, no page fetches.
	rawFalse, _ := json.Marshal(map[string]any{"query": "go & rust", "fetch": false})
	out1, err := client.Execute(context.Background(), rawFalse)
	if err != nil {
		t.Fatalf("Execute(fetch=false): %v", err)
	}
	var hits1 []WebHit
	if err := json.Unmarshal([]byte(out1.Content[0].(ai.TextContent).Text), &hits1); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(hits1) != 2 || hits1[0].Title != "Alpha Title" || hits1[0].URL != "https://a.example:443/doc" || hits1[0].Excerpt != "" || hits1[1].Content != "fallback" {
		t.Fatalf("unexpected hits1: %+v", hits1)
	}
	if searchCalls.Load() != 1 || pageCalls.Load() != 0 {
		t.Fatalf("calls after fetch=false: search=%d page=%d", searchCalls.Load(), pageCalls.Load())
	}

	// 2) fetch=true reuses cached SearXNG hits (still 1 search call) and fetches pages.
	rawTrue, _ := json.Marshal(map[string]any{"query": "go & rust", "fetch": true})
	out2, err := client.Execute(context.Background(), rawTrue)
	if err != nil {
		t.Fatalf("Execute(fetch=true): %v", err)
	}
	var hits2 []WebHit
	if err := json.Unmarshal([]byte(out2.Content[0].(ai.TextContent).Text), &hits2); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(hits2) != 2 || hits2[0].Excerpt != "useful & readable" || hits2[1].Excerpt != "" {
		t.Fatalf("unexpected hits2: %+v", hits2)
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("expected search cache hit, got searchCalls=%d", searchCalls.Load())
	}
	callsAfterFirstFetch := pageCalls.Load()

	// 3) Repeated fetch=true reuses cached excerpt for a.example (no extra request for a.example).
	out3, err := client.Execute(context.Background(), rawTrue)
	if err != nil {
		t.Fatalf("Execute(fetch=true repeat): %v", err)
	}
	var hits3 []WebHit
	if err := json.Unmarshal([]byte(out3.Content[0].(ai.TextContent).Text), &hits3); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if hits3[0].Excerpt != "useful & readable" {
		t.Fatalf("expected cached excerpt, got %+v", hits3)
	}
	// Both a.example (positive cache) and b.example (negative cache for 403) hit the cache on repeat.
	if pageCalls.Load() != callsAfterFirstFetch {
		t.Fatalf("expected positive and negative excerpt cache hits: before=%d after=%d", callsAfterFirstFetch, pageCalls.Load())
	}
}

// µPi: guards SSRF IP filtering (private, loopback, link-local, IMDS, CGNAT, NAT64, ULA, IPv4-mapped) and webURL validation.
func TestPublicIPAndWebURL(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "169.254.169.254", "10.0.0.1", "192.168.1.1",
		"::1", "::ffff:192.168.1.1", "fc00::1", "100.64.0.1",
		"64:ff9b::a00:1", "168.63.129.16", "198.18.0.1", "2002::1",
	}
	for _, ip := range blocked {
		if publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("expected %s to be blocked", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(ip)) {
			t.Errorf("expected %s to be allowed", ip)
		}
	}

	mustValid := []string{"https://example.com/a", "https://example.com:443/a", "http://example.com:80/a"}
	for _, raw := range mustValid {
		u, _ := url.Parse(raw)
		if !webURL(u) {
			t.Errorf("expected %q to be valid", raw)
		}
	}
	mustInvalid := []string{"file:///etc/passwd", "https://user:pass@example.com/", "https://example.com:8443/", "http://example.com:443/"}
	for _, raw := range mustInvalid {
		u, _ := url.Parse(raw)
		if webURL(u) {
			t.Errorf("expected %q to be rejected", raw)
		}
	}
}

// µPi: guards nested skipped HTML tags, whitespace collapsing, and rune-limit early stop.
func TestExtractHTMLTextNestedSkipAndLimit(t *testing.T) {
	htmlDoc := `<head><title>Ignored</title></head><nav>outer<nav>inner</nav>still-outer</nav><svg><g><svg>x</svg></g>y</svg><main>  Hello   <b>world</b>  </main>`
	got := extractHTMLText(strings.NewReader(htmlDoc), 100)
	if got != "Hello world" {
		t.Fatalf("got %q, want %q", got, "Hello world")
	}
	clipped := extractHTMLText(strings.NewReader("<p>abcdefghij</p>"), 5)
	if clipped != "abcde" {
		t.Fatalf("clipped = %q, want %q", clipped, "abcde")
	}
}

// µPi: guards early cancellation and WaitGroup cleanup in enrich once 3 excerpts succeed.
func TestEnrichStopsEarlyAtThreeAndCleansUp(t *testing.T) {
	pages := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Host, "slow") {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("fast excerpt from " + r.URL.Host)),
		}, nil
	})}
	client := NewClient("http://searx.local", nil, pages)
	hits := []WebHit{
		{URL: "https://fast1.example/"},
		{URL: "https://fast2.example/"},
		{URL: "https://fast3.example/"},
		{URL: "https://slow1.example/"},
		{URL: "https://slow2.example/"},
	}
	start := time.Now()
	client.enrich(context.Background(), hits)
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Fatalf("enrich took %v; expected early cancel after 3 fast hits", elapsed)
	}
	enriched := 0
	for _, h := range hits {
		if h.Excerpt != "" {
			enriched++
		}
	}
	if enriched != 3 {
		t.Fatalf("enriched=%d, want 3", enriched)
	}
	if _, ok := client.getCachedExcerpt("https://slow1.example/"); ok {
		t.Fatal("cancelled excerpt fetch should not be negatively cached")
	}
}

// µPi: guards opt-in registration via builtin:websearch extension (absent when unconfigured, active when MICROPI_SEARXNG_URL is set).
func TestExtensionOptInRegistration(t *testing.T) {
	t.Run("disabled when unconfigured", func(t *testing.T) {
		t.Setenv(EndpointEnvVar, "")
		dir := t.TempDir()
		services, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
			CWD:      dir,
			AgentDir: dir,
			ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
				ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
				AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
			},
		})
		if err != nil {
			t.Fatalf("CreateAgentSessionServices: %v", err)
		}
		defer services.Close()
		res, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{Services: services})
		if err != nil {
			t.Fatalf("CreateAgentSessionFromServices: %v", err)
		}
		defer res.Session.Dispose()
		if slices.Contains(res.Session.ActiveToolNames(), ToolName) {
			t.Fatalf("expected %q absent when unconfigured, got %v", ToolName, res.Session.ActiveToolNames())
		}
	})

	t.Run("active when MICROPI_SEARXNG_URL is set", func(t *testing.T) {
		t.Setenv(EndpointEnvVar, "http://127.0.0.1:8080")
		dir := t.TempDir()
		services, err := coding.CreateAgentSessionServices(coding.CreateAgentSessionServicesOptions{
			CWD:      dir,
			AgentDir: dir,
			ResourceLoaderOptions: &coding.DefaultResourceLoaderOptions{
				ExtensionFactories:       []extension.InlineExtension{InlineExtension()},
				AdditionalExtensionPaths: []string{"builtin:" + ExtensionName},
			},
		})
		if err != nil {
			t.Fatalf("CreateAgentSessionServices: %v", err)
		}
		defer services.Close()
		res, err := coding.CreateAgentSessionFromServices(coding.CreateAgentSessionFromServicesOptions{Services: services})
		if err != nil {
			t.Fatalf("CreateAgentSessionFromServices: %v", err)
		}
		defer res.Session.Dispose()
		if !slices.Contains(res.Session.ActiveToolNames(), ToolName) {
			t.Fatalf("expected %q active when configured, got %v", ToolName, res.Session.ActiveToolNames())
		}
	})
}
