package oauth_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/nodeurl"
	"github.com/MichaelKinsy/PiG/mcp/oauth"
)

type urlCase struct {
	Op       string `json:"op"`
	Server   string `json:"server,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Header   string `json:"header,omitempty"`
}

// searchParams is `url.searchParams` of an OAuth URL.
func searchParams(u oauth.URL) url.Values { return nodeurl.SearchParams(u.Query) }

// mustURL is `new URL(text)`.
func mustURL(t *testing.T, text string) oauth.URL {
	t.Helper()
	u, err := nodeurl.ParseURL(text)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// codeChallenge is the PKCE challenge, fresh on every call, in an authorization URL.
var codeChallenge = regexp.MustCompile(`code_challenge=[^&#]*`)

func goOAuthURL(c urlCase) string {
	switch c.Op {
	case "authorize":
		var metadata *oauth.AuthorizationServerMetadata
		if c.Endpoint != "" {
			metadata = &oauth.AuthorizationServerMetadata{Issuer: c.Server, AuthorizationEndpoint: c.Endpoint, TokenEndpoint: "https://as.example/token", ResponseTypesSupported: []string{"code"}}
		}
		u, _, err := oauth.StartAuthorization(c.Server, oauth.StartAuthorizationOptions{Metadata: metadata, ClientInformation: oauth.OAuthClientInformationMixed{ClientID: "c"}, RedirectURL: "http://127.0.0.1/cb"})
		if err != nil {
			return "error: " + err.Error()
		}
		return u.Href()
	case "token":
		metadata := &oauth.AuthorizationServerMetadata{Issuer: c.Server, AuthorizationEndpoint: "https://as.example/a", TokenEndpoint: c.Endpoint, ResponseTypesSupported: []string{"code"}}
		_, err := oauth.ExchangeAuthorizationCode(context.Background(), c.Server, oauth.ExchangeAuthorizationCodeOptions{
			Metadata: metadata, ClientInformation: oauth.OAuthClientInformationMixed{ClientID: "c"},
			Code: "x", CodeVerifier: "v", RedirectURL: "http://127.0.0.1/cb",
		})
		if err != nil {
			return "error: " + err.Error()
		}
		return "no error"
	case "challenge":
		if u := oauth.ParseWWWAuthenticate(c.Header).ResourceMetadataURL; u != nil {
			return u.Href()
		}
		return "undefined"
	case "resource":
		u, err := oauth.ResourceURLFromServerURL(c.Server)
		if err != nil {
			return "error: " + err.Error()
		}
		return u.Href()
	case "select":
		resource, err := oauth.SelectResource(c.Server, &oauth.OAuthProtectedResourceMetadata{Resource: c.Endpoint})
		if err != nil {
			return "error: " + err.Error()
		}
		return resource
	}
	return "unknown op " + c.Op
}

// A metadata request is the URL's fetch: the fragment, an empty or malformed one included, is not part of the request.
func TestDiscoveryRequestsTheURLWithoutItsFragment(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resource":"` + "http://" + r.Host + `/mcp","authorization_servers":["https://as.example"]}`))
	}))
	defer server.Close()
	for _, fragment := range []string{"#", "#%zz", "#a%20b"} {
		paths = nil
		metadata, err := oauth.DiscoverProtectedResourceMetadata(t.Context(), server.URL+"/mcp", oauth.DiscoveryOptions{ResourceMetadataURL: server.URL + "/meta?x=%zz" + fragment})
		if err != nil || metadata == nil {
			t.Fatalf("fragment %q: metadata %v, error %v", fragment, metadata, err)
		}
		if want := []string{"/meta?x=%zz"}; !slices.Equal(paths, want) {
			t.Errorf("fragment %q: requested %q, want %q", fragment, paths, want)
		}
	}
}
