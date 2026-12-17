package ai

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

// Node's fetch refuses the Fetch standard's blocked ports without connecting (`fetch failed: bad port`); every other port connects.
func TestFetchRefusesBadPortsLikeNode(t *testing.T) {
	for _, port := range []int{1, 7, 25, 6000, 6669, 10080} {
		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := (&nodeFetchTransport{base: http.DefaultTransport, connectionIdle: true}).RoundTrip(request)
		if response != nil {
			_ = response.Body.Close()
		}
		if err == nil || FormatProviderError(NormalizeProviderError(err)) != "fetch failed: bad port" {
			t.Errorf("port %d: %v", port, err)
		}
	}
	for _, port := range []int{2, 8, 6670, 10081} {
		u, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(port) + "/")
		if isFetchBadPort(u) {
			t.Errorf("port %d is not blocked", port)
		}
	}
}
