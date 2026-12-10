package ai

// µPi: ports packages/ai/src/auth/oauth/google-ai-ultra.ts, packages/ai/catalog/providers/google-ai-ultra.ts,
// and packages/ai/src/providers/google-ai-ultra.ts (earendil-works/pi#12614).
//
// Google AI Ultra plan sign-in: Google OAuth for a Desktop app client with a loopback redirect,
// PKCE (S256), and DPoP (RFC 9449, ES256 P-256). Google binds the refresh token to a P-256 key
// pair created on this machine; every call to the token endpoint carries a DPoP proof signed with
// that key. Model calls use the access token as a plain Bearer token, without DPoP.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// GoogleAIUltraClient holds the Google Desktop app OAuth client credentials used for the Google AI
// Ultra plan. DefaultGoogleAIUltraClient() resolves them from env vars, build -ldflags, or the
// built-in client below.
type GoogleAIUltraClient struct {
	ClientID     string
	ClientSecret string
}

// Optional build-time defaults injectable via -ldflags "-X github.com/MichaelKinsy/PiG/ai.googleAIUltraDefaultClientID=...".
var (
	googleAIUltraDefaultClientID     string
	googleAIUltraDefaultClientSecret string
)

// DefaultGoogleAIUltraClient resolves the Google AI Ultra OAuth client pairwise from:
// 1. MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID + MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET
// 2. GOOGLE_AI_ULTRA_CLIENT_ID + GOOGLE_AI_ULTRA_CLIENT_SECRET
// 3. Build-time -ldflags defaults
// 4. The built-in client microPi ships (googleAIPiClientID)
func DefaultGoogleAIUltraClient() GoogleAIUltraClient {
	pairs := [][2]string{
		{strings.TrimSpace(os.Getenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID")), strings.TrimSpace(os.Getenv("MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET"))},
		{strings.TrimSpace(os.Getenv("GOOGLE_AI_ULTRA_CLIENT_ID")), strings.TrimSpace(os.Getenv("GOOGLE_AI_ULTRA_CLIENT_SECRET"))},
		{strings.TrimSpace(googleAIUltraDefaultClientID), strings.TrimSpace(googleAIUltraDefaultClientSecret)},
		{googleAIPiClientID, googleAIPiClientSecret},
	}
	for _, p := range pairs {
		if p[0] != "" && p[1] != "" {
			return GoogleAIUltraClient{ClientID: p[0], ClientSecret: p[1]}
		}
	}
	return GoogleAIUltraClient{}
}

// microPi ships the Google AI Ultra plan sign-in ready to use by reusing the Google "Desktop app"
// OAuth client of pi, the upstream implementation this port comes from
// (earendil-works/pi packages/coding-agent/src/core/client-identity.ts). An installed app's client
// secret cannot be kept secret (RFC 8252 sec. 8.5) and Google treats it as non-confidential, so the
// pair is public by design; the loopback redirect, PKCE and DPoP protect the user's sign-in.
const (
	googleAIPiClientID     = "1023131902207-qip7ip8p3hl0hi4cptjkv2dkigkt03om.apps.googleusercontent.com"
	googleAIPiClientSecret = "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"
)

const (
	googleAIUltraAuthorizeURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleAIUltraTokenURL         = "https://oauth2.googleapis.com/token"
	googleAIUltraQuotaScope       = "https://www.googleapis.com/auth/generative-language.peruserquota"
	googleAIUltraScopes           = "openid email profile " + googleAIUltraQuotaScope
	googleAIUltraCallbackPath     = "/oauth2callback"
	googleAIUltraCallbackTimeout  = 10 * time.Minute
	googleAIUltraSignInAgainMsg   = "Your Google AI Ultra plan sign-in is no longer valid. Run /login to sign in again."
	googleAIUltraUnpaidTermsURL   = "https://ai.google.dev/gemini-api/terms#unpaid-services"
	googleAIUltraMissingClientMsg = "Google AI Ultra OAuth client is not configured. Set MICROPI_GOOGLE_AI_ULTRA_CLIENT_ID and MICROPI_GOOGLE_AI_ULTRA_CLIENT_SECRET to your Google Cloud Desktop app OAuth client."
)

// googleAIUltraHTTPClient is a seam for unit tests; production reuses googleAIUltraDefaultHTTPClient.
var (
	googleAIUltraHTTPClient        *http.Client
	googleAIUltraDefaultHTTPClient = &http.Client{Timeout: 30 * time.Second}
)

func googleAIUltraClient() *http.Client {
	if googleAIUltraHTTPClient != nil {
		return googleAIUltraHTTPClient
	}
	return googleAIUltraDefaultHTTPClient
}

type googleAIUltraECPrivateJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

type googleAIUltraECPublicJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type googleAIUltraTokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int64  `json:"expires_in"`
	Scope            string `json:"scope"`
	IDToken          string `json:"id_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type googleAIUltraTokenResult struct {
	status     int
	body       googleAIUltraTokenResponse
	nonce      string
	serverTime int64
	hasTime    bool
}

func googleAIUltraRandomToken(byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func googleAIUltraPKCE() (verifier, challenge string, err error) {
	verifier, err = googleAIUltraRandomToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func padP256Coord(v *big.Int) []byte {
	out := make([]byte, 32)
	b := v.Bytes()
	copy(out[32-len(b):], b)
	return out
}

func createGoogleAIUltraDPoPKey() (googleAIUltraECPrivateJWK, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return googleAIUltraECPrivateJWK{}, fmt.Errorf("generate DPoP key: %w", err)
	}
	return googleAIUltraECPrivateJWK{
		Kty: "EC",
		Crv: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(padP256Coord(priv.X)),
		Y:   base64.RawURLEncoding.EncodeToString(padP256Coord(priv.Y)),
		D:   base64.RawURLEncoding.EncodeToString(padP256Coord(priv.D)),
	}, nil
}

func importGoogleAIUltraDPoPKey(jwk googleAIUltraECPrivateJWK) (*ecdsa.PrivateKey, error) {
	if jwk.Kty != "EC" || jwk.Crv != "P-256" || jwk.X == "" || jwk.Y == "" || jwk.D == "" {
		return nil, errors.New(googleAIUltraSignInAgainMsg)
	}
	xb, err := base64.RawURLEncoding.DecodeString(jwk.X)
	if err != nil {
		return nil, errors.New(googleAIUltraSignInAgainMsg)
	}
	yb, err := base64.RawURLEncoding.DecodeString(jwk.Y)
	if err != nil {
		return nil, errors.New(googleAIUltraSignInAgainMsg)
	}
	db, err := base64.RawURLEncoding.DecodeString(jwk.D)
	if err != nil {
		return nil, errors.New(googleAIUltraSignInAgainMsg)
	}
	curve := elliptic.P256()
	x := new(big.Int).SetBytes(xb)
	y := new(big.Int).SetBytes(yb)
	d := new(big.Int).SetBytes(db)
	if !curve.IsOnCurve(x, y) {
		return nil, errors.New(googleAIUltraSignInAgainMsg)
	}
	return &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
		D:         d,
	}, nil
}

// createGoogleAIUltraDPoPProof signs an RFC 9449 DPoP proof JWT using ES256 raw R||S (64 bytes).
func createGoogleAIUltraDPoPProof(jwk googleAIUltraECPrivateJWK, jti, nonce string, iat int64) (string, error) {
	priv, err := importGoogleAIUltraDPoPKey(jwk)
	if err != nil {
		return "", err
	}
	if iat == 0 {
		iat = time.Now().Unix()
	}
	header := struct {
		Typ string                   `json:"typ"`
		Alg string                   `json:"alg"`
		JWK googleAIUltraECPublicJWK `json:"jwk"`
	}{
		Typ: "dpop+jwt",
		Alg: "ES256",
		JWK: googleAIUltraECPublicJWK{Kty: jwk.Kty, Crv: jwk.Crv, X: jwk.X, Y: jwk.Y},
	}
	payload := struct {
		JTI   string `json:"jti"`
		Nonce string `json:"nonce,omitempty"`
		HTM   string `json:"htm"`
		HTU   string `json:"htu"`
		IAT   int64  `json:"iat"`
	}{
		JTI:   jti,
		Nonce: nonce,
		HTM:   http.MethodPost,
		HTU:   googleAIUltraTokenURL,
		IAT:   iat,
	}
	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	payJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	copy(sig[0:32], padP256Coord(r))
	copy(sig[32:64], padP256Coord(s))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func postGoogleAIUltraToken(ctx context.Context, client GoogleAIUltraClient, params url.Values, dpop string) (googleAIUltraTokenResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	form := url.Values{}
	for k, vals := range params {
		form[k] = vals
	}
	form.Set("client_id", client.ClientID)
	form.Set("client_secret", client.ClientSecret)

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, googleAIUltraTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return googleAIUltraTokenResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", dpop)

	resp, err := googleAIUltraClient().Do(req)
	if err != nil {
		return googleAIUltraTokenResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var body googleAIUltraTokenResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		body = googleAIUltraTokenResponse{
			Error:            fmt.Sprintf("HTTP %d", resp.StatusCode),
			ErrorDescription: string(raw),
		}
	}
	res := googleAIUltraTokenResult{
		status: resp.StatusCode,
		body:   body,
		nonce:  resp.Header.Get("DPoP-Nonce"),
	}
	if dateHdr := resp.Header.Get("Date"); dateHdr != "" {
		if parsed, err := http.ParseTime(dateHdr); err == nil {
			res.serverTime = parsed.Unix()
			res.hasTime = true
		}
	}
	return res, nil
}

func describeGoogleAIUltraTokenError(prefix string, status int, body googleAIUltraTokenResponse) error {
	msg := strings.TrimSpace(fmt.Sprintf("%s: %d %s %s", prefix, status, body.Error, body.ErrorDescription))
	return errors.New(msg)
}

func checkGoogleAIUltraIDToken(idToken, expectedNonce, clientID string) error {
	if idToken == "" {
		return errors.New("Google sign-in returned no ID token")
	}
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return errors.New("Google sign-in returned an ID token that failed validation")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return errors.New("Google sign-in returned an ID token that failed validation")
	}
	var claims struct {
		Iss   string `json:"iss"`
		Aud   string `json:"aud"`
		Exp   int64  `json:"exp"`
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(decoded, &claims); err != nil {
		return errors.New("Google sign-in returned an ID token that failed validation")
	}
	issuerOK := claims.Iss == "https://accounts.google.com" || claims.Iss == "accounts.google.com"
	notExpired := claims.Exp*1000 > time.Now().UnixMilli()-60_000
	if !issuerOK || claims.Aud != clientID || claims.Nonce != expectedNonce || !notExpired {
		return errors.New("Google sign-in returned an ID token that failed validation")
	}
	return nil
}

func googleAIUltraAccessExpiry(body googleAIUltraTokenResponse) int64 {
	expSec := body.ExpiresIn
	if expSec <= 0 {
		expSec = 3599
	}
	return time.Now().UnixMilli() + expSec*1000
}

func readGoogleAIUltraDPoPKey(cred Credential) (googleAIUltraECPrivateJWK, error) {
	if cred.Extra == nil {
		return googleAIUltraECPrivateJWK{}, errors.New(googleAIUltraSignInAgainMsg)
	}
	raw, ok := cred.Extra["dpopKey"]
	if !ok || len(raw) == 0 {
		return googleAIUltraECPrivateJWK{}, errors.New(googleAIUltraSignInAgainMsg)
	}
	var key googleAIUltraECPrivateJWK
	if err := json.Unmarshal(raw, &key); err != nil {
		return googleAIUltraECPrivateJWK{}, errors.New(googleAIUltraSignInAgainMsg)
	}
	if key.Kty == "" || key.Crv == "" || key.X == "" || key.Y == "" || key.D == "" {
		return googleAIUltraECPrivateJWK{}, errors.New(googleAIUltraSignInAgainMsg)
	}
	return key, nil
}

func loginGoogleAIUltra(ctx context.Context, client GoogleAIUltraClient, interaction AuthInteraction) (Credential, error) {
	if client.ClientID == "" || client.ClientSecret == "" {
		client = DefaultGoogleAIUltraClient()
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		return Credential{}, errors.New(googleAIUltraMissingClientMsg)
	}

	verifier, challenge, err := googleAIUltraPKCE()
	if err != nil {
		return Credential{}, err
	}
	state, err := googleAIUltraRandomToken(32)
	if err != nil {
		return Credential{}, err
	}
	nonce, err := googleAIUltraRandomToken(32)
	if err != nil {
		return Credential{}, err
	}
	dpopKey, err := createGoogleAIUltraDPoPKey()
	if err != nil {
		return Credential{}, err
	}

	var redirectURI string
	ready := make(chan struct{})
	finish := func(cbCtx context.Context, code string) (Credential, error) {
		<-ready
		return finishGoogleAIUltraSignIn(cbCtx, client, code, verifier, nonce, redirectURI, dpopKey, interaction)
	}

	callback, err := StartOAuthCallbackServer(ctx, OAuthCallbackServerOptions[Credential]{
		ProviderName: "Google AI Ultra plan",
		Host:         oauthCallbackHost(),
		Port:         0,
		Path:         googleAIUltraCallbackPath,
		State:        &state,
		Complete:     finish,
		Timeout:      googleAIUltraCallbackTimeout,
	})
	if err != nil {
		return Credential{}, err
	}
	defer callback.Close()
	redirectURI = callback.RedirectURI
	close(ready)

	q := url.Values{}
	q.Set("client_id", client.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", googleAIUltraScopes)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	q.Set("nonce", nonce)

	if interaction.Notify != nil {
		interaction.Notify(AuthURLEvent{URL: googleAIUltraAuthorizeURL + "?" + q.Encode()})
		interaction.Notify(AuthInfoEvent{
			Message: "Requests on the Google AI Ultra plan follow Google's Unpaid Services terms: Google may log and review prompts and responses.",
			Links:   []AuthInfoLink{{Label: "Unpaid Services terms", URL: googleAIUltraUnpaidTermsURL}},
		})
	}

	result, err := WaitForCallbackOrManualInput(ctx, interaction, callback, AuthManualCodePrompt{
		Message:     "Continue with Google in your browser. If the browser is on another machine, paste the final URL from its address bar here:",
		Placeholder: redirectURI,
	})
	if err != nil {
		return Credential{}, err
	}
	if result.Callback {
		return result.Value, nil
	}

	parsed, err := url.Parse(strings.TrimSpace(result.Input))
	if err != nil {
		return Credential{}, errors.New("Sign-in state mismatch")
	}
	if parsed.Query().Get("state") != state {
		return Credential{}, errors.New("Sign-in state mismatch")
	}
	if oauthErr := parsed.Query().Get("error"); oauthErr != "" {
		if oauthErr == "access_denied" {
			return Credential{}, errors.New("Sign-in was canceled")
		}
		return Credential{}, fmt.Errorf("Google sign-in failed: %s", oauthErr)
	}
	code := parsed.Query().Get("code")
	if code == "" {
		return Credential{}, errors.New("Missing authorization code")
	}
	return finish(ctx, code)
}

func finishGoogleAIUltraSignIn(
	ctx context.Context,
	client GoogleAIUltraClient,
	code, verifier, nonce, redirectURI string,
	dpopKey googleAIUltraECPrivateJWK,
	interaction AuthInteraction,
) (Credential, error) {
	if interaction.Notify != nil {
		interaction.Notify(AuthProgressEvent{Message: "Finishing sign-in..."})
	}
	// Code-exchange proof uses SHA-256(code) as jti.
	sum := sha256.Sum256([]byte(code))
	jti := base64.RawURLEncoding.EncodeToString(sum[:])

	var dpopNonce string
	var iat int64
	postOnce := func() (googleAIUltraTokenResult, error) {
		proof, err := createGoogleAIUltraDPoPProof(dpopKey, jti, dpopNonce, iat)
		if err != nil {
			return googleAIUltraTokenResult{}, err
		}
		params := url.Values{}
		params.Set("grant_type", "authorization_code")
		params.Set("code", code)
		params.Set("code_verifier", verifier)
		params.Set("redirect_uri", redirectURI)
		return postGoogleAIUltraToken(ctx, client, params, proof)
	}

	res, err := postOnce()
	if err != nil {
		return Credential{}, err
	}
	for retry := 0; retry < 2; retry++ {
		if res.body.Error == "use_dpop_nonce" && res.nonce != "" && dpopNonce != res.nonce {
			dpopNonce = res.nonce
		} else if res.body.Error == "invalid_dpop_proof" && iat == 0 && res.hasTime {
			iat = res.serverTime
		} else {
			break
		}
		res, err = postOnce()
		if err != nil {
			return Credential{}, err
		}
	}
	if res.status != http.StatusOK || res.body.AccessToken == "" || res.body.RefreshToken == "" {
		return Credential{}, describeGoogleAIUltraTokenError("Google sign-in failed", res.status, res.body)
	}
	hasScope := false
	for s := range strings.FieldsSeq(res.body.Scope) {
		if s == googleAIUltraQuotaScope {
			hasScope = true
			break
		}
	}
	if !hasScope {
		return Credential{}, errors.New("Google did not grant access to the Google AI Ultra plan. Try signing in again.")
	}
	if err := checkGoogleAIUltraIDToken(res.body.IDToken, nonce, client.ClientID); err != nil {
		return Credential{}, err
	}
	keyJSON, err := json.Marshal(dpopKey)
	if err != nil {
		return Credential{}, err
	}
	extra := map[string]json.RawMessage{"dpopKey": keyJSON}
	finalNonce := res.nonce
	if finalNonce == "" {
		finalNonce = dpopNonce
	}
	if finalNonce != "" {
		if rawNonce, err := json.Marshal(finalNonce); err == nil {
			extra["dpopNonce"] = rawNonce
		}
	}
	return Credential{
		Type:    CredentialOAuth,
		Access:  res.body.AccessToken,
		Refresh: res.body.RefreshToken,
		Expires: googleAIUltraAccessExpiry(res.body),
		Extra:   extra,
	}, nil
}

func refreshGoogleAIUltra(ctx context.Context, client GoogleAIUltraClient, cred Credential) (Credential, error) {
	if client.ClientID == "" || client.ClientSecret == "" {
		client = DefaultGoogleAIUltraClient()
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		return Credential{}, errors.New(googleAIUltraMissingClientMsg)
	}
	dpopKey, err := readGoogleAIUltraDPoPKey(cred)
	if err != nil {
		return Credential{}, err
	}

	var nonce string
	if cred.Extra != nil {
		if raw, ok := cred.Extra["dpopNonce"]; ok {
			_ = json.Unmarshal(raw, &nonce)
		}
	}
	var iat int64

	postOnce := func() (googleAIUltraTokenResult, error) {
		jti, err := googleAIUltraRandomToken(24)
		if err != nil {
			return googleAIUltraTokenResult{}, err
		}
		proof, err := createGoogleAIUltraDPoPProof(dpopKey, jti, nonce, iat)
		if err != nil {
			return googleAIUltraTokenResult{}, err
		}
		params := url.Values{}
		params.Set("grant_type", "refresh_token")
		params.Set("refresh_token", cred.Refresh)
		return postGoogleAIUltraToken(ctx, client, params, proof)
	}

	res, err := postOnce()
	if err != nil {
		return Credential{}, err
	}
	for retry := 0; retry < 2; retry++ {
		if res.body.Error == "use_dpop_nonce" && res.nonce != "" && nonce != res.nonce {
			nonce = res.nonce
		} else if res.body.Error == "invalid_dpop_proof" && iat == 0 && res.hasTime {
			iat = res.serverTime
		} else {
			break
		}
		res, err = postOnce()
		if err != nil {
			return Credential{}, err
		}
	}

	if res.status != http.StatusOK || res.body.AccessToken == "" {
		if res.body.Error == "invalid_grant" || res.body.Error == "unauthorized_client" {
			return Credential{}, errors.New(googleAIUltraSignInAgainMsg)
		}
		return Credential{}, describeGoogleAIUltraTokenError("Google token refresh failed", res.status, res.body)
	}

	next := cred
	next.Access = res.body.AccessToken
	if res.body.RefreshToken != "" {
		next.Refresh = res.body.RefreshToken
	}
	next.Expires = googleAIUltraAccessExpiry(res.body)
	extra := make(map[string]json.RawMessage, len(cred.Extra)+1)
	for k, v := range cred.Extra {
		extra[k] = v
	}
	finalNonce := res.nonce
	if finalNonce == "" {
		finalNonce = nonce
	}
	if finalNonce != "" {
		if rawNonce, err := json.Marshal(finalNonce); err == nil {
			extra["dpopNonce"] = rawNonce
		}
	}
	next.Extra = extra
	return next, nil
}

// CreateGoogleAIUltraOAuth returns the OAuthAuth flow for the Google AI Ultra plan.
func CreateGoogleAIUltraOAuth(client GoogleAIUltraClient) *OAuthAuth {
	return &OAuthAuth{
		Name:           "Google AI Ultra plan",
		IsSubscription: true,
		LoginLabel:     "Sign in with Google (AI Ultra)",
		SignedInLabel:  "Google AI Ultra plan connected",
		Login: func(ctx context.Context, interaction AuthInteraction, _ LoginOptions) (Credential, error) {
			return loginGoogleAIUltra(ctx, client, interaction)
		},
		Refresh: func(ctx context.Context, credential Credential) (Credential, error) {
			return refreshGoogleAIUltra(ctx, client, credential)
		},
		ToAuth: func(credential Credential) (ModelAuth, error) {
			bearer := "Bearer " + credential.Access
			return ModelAuth{Headers: ProviderHeaders{"Authorization": &bearer}}, nil
		},
	}
}

// GoogleAIUltraModels returns the fixed catalog of Google AI Ultra plan models.
func GoogleAIUltraModels() []*Model {
	lowStr, medStr, highStr, xhighStr, minStr := "low", "medium", "high", "xhigh", "minimal"
	low := ModelThinkingLevel(ThinkingLevelLow)
	med := ModelThinkingLevel(ThinkingLevelMedium)
	high := ModelThinkingLevel(ThinkingLevelHigh)
	xhigh := ModelThinkingLevel(ThinkingLevelXHigh)
	minimal := ModelThinkingLevel(ThinkingLevelMinimal)
	maxLvl := ModelThinkingLevel(ThinkingLevelMax)

	gemini4XHigh := ThinkingLevelMap{
		ThinkingOff: nil,
		minimal:     nil,
		low:         &lowStr,
		med:         &medStr,
		high:        &highStr,
		xhigh:       &xhighStr,
		maxLvl:      nil,
	}
	gemini4 := ThinkingLevelMap{
		ThinkingOff: nil,
		minimal:     nil,
		low:         &lowStr,
		med:         &medStr,
		high:        &highStr,
		xhigh:       nil,
		maxLvl:      nil,
	}
	flashLite := ThinkingLevelMap{
		ThinkingOff: nil,
		minimal:     &minStr,
		low:         &lowStr,
		med:         &medStr,
		high:        &highStr,
		xhigh:       nil,
		maxLvl:      nil,
	}

	specs := []struct {
		id       string
		name     string
		tmap     ThinkingLevelMap
		maxThink ThinkingLevel
	}{
		{"gemini-4-hydrogen", "Gemini 4 Hydrogen", gemini4XHigh, ThinkingLevelXHigh},
		{"gemini-4-neon", "Gemini 4 Neon", gemini4XHigh, ThinkingLevelXHigh},
		{"gemini-4-carbon", "Gemini 4 Carbon", gemini4, ThinkingLevelHigh},
		{"gemini-3.5-flash-lite", "Gemini 3.5 Flash-Lite", flashLite, ThinkingLevelHigh},
	}

	models := make([]*Model, 0, len(specs))
	for _, s := range specs {
		models = append(models, &Model{
			ID:               s.id,
			DisplayName:      s.name,
			ThinkingLevelMap: s.tmap,
			Input:            []string{"text", "image"},
			Capabilities: ModelCapabilities{
				SupportsImages:  true,
				SupportsToolUse: true,
				MaxThinking:     s.maxThink,
				ContextWindow:   1048576,
				MaxOutputTokens: 65536,
			},
			ProviderMeta: ProviderMetadata{
				API:        APIGoogleInteractions,
				ProviderID: string(KnownProviderGoogleAIUltra),
				BaseURL:    googleInteractionsDefaultBaseURL,
				Reasoning:  true,
			},
		})
	}
	return models
}

// GoogleAIUltraProvider builds the ModelsProvider for the Google AI Ultra plan.
// Not part of BuiltinProviders(); apps register it with their own Google OAuth client.
func GoogleAIUltraProvider(client GoogleAIUltraClient) *ModelsProvider {
	models := GoogleAIUltraModels()
	anyModels := make([]AnyModel, len(models))
	for i, m := range models {
		anyModels[i] = m
	}
	name := "Google AI Ultra plan"
	return CreateProvider(CreateProviderOptions{
		ID:      string(KnownProviderGoogleAIUltra),
		Name:    &name,
		BaseURL: googleInteractionsDefaultBaseURL,
		Auth: ProviderAuth{
			OAuth: LazyOAuth(LazyOAuthInput{
				Name:           "Google AI Ultra plan",
				IsSubscription: true,
				LoginLabel:     "Sign in with Google (AI Ultra)",
				SignedInLabel:  "Google AI Ultra plan connected",
				Load: func() (*OAuthAuth, error) {
					return CreateGoogleAIUltraOAuth(client), nil
				},
			}),
		},
		Models: anyModels,
		API:    GoogleInteractionsAPI(),
	})
}
