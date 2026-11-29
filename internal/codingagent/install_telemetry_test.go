package codingagent

// µPi: guards that PiG install telemetry, analytics tracking IDs, and default
// automatic remote model catalog requests to pi-in-go.dev are permanently disabled,
// while local changelog version tracking and OpenRouter personalization keep working.

import (
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/MichaelKinsy/PiG/ai"
)

type fakeRoundTripper func(*http.Request) (*http.Response, error)

func (f fakeRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func interceptDefaultHTTPClient(t *testing.T) *atomic.Int32 {
	t.Helper()
	old := http.DefaultClient
	var count atomic.Int32
	http.DefaultClient = &http.Client{Transport: fakeRoundTripper(func(*http.Request) (*http.Response, error) {
		count.Add(1)
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	t.Cleanup(func() { http.DefaultClient = old })
	return &count
}

func assertNoRequestSpawned(t *testing.T, fn func()) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		count := interceptDefaultHTTPClient(t)
		fn()
		synctest.Wait()
		if n := count.Load(); n != 0 {
			t.Fatalf("unexpected outbound telemetry request(s): got %d, want 0", n)
		}
	})
}

func TestRecordChangelogVersion_FreshInstallRecordsLocallyWithoutTelemetry(t *testing.T) {
	t.Setenv("PIG_TELEMETRY", "1")
	t.Setenv("PI_TELEMETRY", "1")
	t.Setenv("PIG_INSTALL_TELEMETRY_URL", "https://example.invalid/api/report-install")

	sm := NewSettingsManager(t.TempDir(), t.TempDir())
	entries := []ChangelogEntry{{Major: 0, Minor: 2, Patch: 0, Content: "## [0.2.0]\nfirst"}}

	var got []ChangelogEntry
	assertNoRequestSpawned(t, func() {
		got = recordChangelogVersionAndMaybeReportInstall(sm, "0.2.0", entries)
	})
	if got != nil {
		t.Errorf("fresh install must not show a changelog banner, got %v", got)
	}
	if sm.GetLastChangelogVersion() != "0.2.0" {
		t.Errorf("fresh install must record the current version, got %q", sm.GetLastChangelogVersion())
	}
}

func TestRecordChangelogVersion_UpdateWithNewEntriesShowsBannerWithoutTelemetry(t *testing.T) {
	t.Setenv("PIG_TELEMETRY", "1")
	t.Setenv("PI_TELEMETRY", "1")
	t.Setenv("PIG_INSTALL_TELEMETRY_URL", "https://example.invalid/api/report-install")

	sm := NewSettingsManager(t.TempDir(), t.TempDir())
	if err := sm.SetLastChangelogVersion("0.1.0"); err != nil {
		t.Fatalf("SetLastChangelogVersion: %v", err)
	}
	entries := []ChangelogEntry{
		{Major: 0, Minor: 1, Patch: 0, Content: "## [0.1.0]\nold"},
		{Major: 0, Minor: 2, Patch: 0, Content: "## [0.2.0]\nnew"},
	}

	var got []ChangelogEntry
	assertNoRequestSpawned(t, func() {
		got = recordChangelogVersionAndMaybeReportInstall(sm, "0.2.0", entries)
	})
	if len(got) != 1 || got[0].Content != "## [0.2.0]\nnew" {
		t.Errorf("expected the one new entry, got %v", got)
	}
	if sm.GetLastChangelogVersion() != "0.2.0" {
		t.Errorf("update must record the new version, got %q", sm.GetLastChangelogVersion())
	}
}

func TestRecordChangelogVersion_SameVersionOrNoNewEntriesIsNoOp(t *testing.T) {
	sm := NewSettingsManager(t.TempDir(), t.TempDir())
	if err := sm.SetLastChangelogVersion("0.2.0"); err != nil {
		t.Fatalf("SetLastChangelogVersion: %v", err)
	}
	entries := []ChangelogEntry{{Major: 0, Minor: 2, Patch: 0, Content: "## [0.2.0]\nsame"}}

	var got []ChangelogEntry
	assertNoRequestSpawned(t, func() {
		got = recordChangelogVersionAndMaybeReportInstall(sm, "0.2.0", entries)
	})
	if got != nil {
		t.Errorf("unchanged version must not show a banner, got %v", got)
	}

	assertNoRequestSpawned(t, func() {
		got = recordChangelogVersionAndMaybeReportInstall(sm, "0.2.0-build.5", entries)
	})
	if got != nil {
		t.Errorf("no new entries must not show a banner, got %v", got)
	}
	if sm.GetLastChangelogVersion() != "0.2.0" {
		t.Errorf("version bump with no new entries must not record the new version, got %q", sm.GetLastChangelogVersion())
	}
}

// µPi: DefaultCatalogBaseURL is empty so built-in providers never contact pi-in-go.dev automatically.
func TestDefaultRemoteCatalogMakesNoNetworkRequests(t *testing.T) {
	if DefaultCatalogBaseURL != "" {
		t.Fatalf("DefaultCatalogBaseURL = %q, want empty (no automatic pi-in-go.dev fetches)", DefaultCatalogBaseURL)
	}
	store := ai.NewInMemoryModelsStore()
	provider := WithRemoteCatalog(catalogBuiltinProvider(), "", nil)
	assertNoRequestSpawned(t, func() {
		if err := refreshCatalogProvider(t, provider, store, refreshOverrides{}); err != nil {
			t.Errorf("WithRemoteCatalog refresh with empty DefaultCatalogBaseURL failed: %v", err)
		}
	})

	// Personalized provider (e.g. OpenRouter) skips pi-in-go.dev but still personalizes the bundled baseline.
	var personalizedCalled bool
	personalized := WithPersonalizedCatalog(catalogBuiltinProvider(), func(catalog []ai.AnyModel, _ ai.RefreshModelsContext) ([]ai.AnyModel, error) {
		personalizedCalled = true
		return catalog, nil
	}, "", nil)
	assertNoRequestSpawned(t, func() {
		if err := refreshCatalogProvider(t, personalized, ai.NewInMemoryModelsStore(), refreshOverrides{}); err != nil {
			t.Errorf("WithPersonalizedCatalog refresh with empty DefaultCatalogBaseURL failed: %v", err)
		}
	})
	if !personalizedCalled {
		t.Fatal("WithPersonalizedCatalog did not invoke personalize callback over bundled baseline")
	}
}
