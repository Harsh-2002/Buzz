package api_test

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type oidcTestProvider struct {
	t           *testing.T
	server      *httptest.Server
	key         *rsa.PrivateKey
	redirectURI string
	mu          sync.Mutex
	nonce       string
	challenge   string
	subject     string
	email       string
	groups      []string
	emailOK     bool
	tokenCalls  int
}

func newOIDCTestProvider(t *testing.T, redirectURI string) *oidcTestProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcTestProvider{
		t: t, key: key, redirectURI: redirectURI,
		subject: "subject-1", email: "owner@example.test", groups: []string{"admins"}, emailOK: true,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
			"token_endpoint": p.server.URL + "/token", "userinfo_endpoint": p.server.URL + "/userinfo",
			"jwks_uri": p.server.URL + "/jwks", "response_types_supported": []string{"code"},
			"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                 []string{"openid", "profile", "email", "groups"},
			"code_challenge_methods_supported": []string{"S256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		p.mu.Lock()
		p.tokenCalls++
		nonce, challenge, subject, email, groups, emailOK := p.nonce, p.challenge, p.subject, p.email, p.groups, p.emailOK
		p.mu.Unlock()
		digest := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		clientID := r.Form.Get("client_id")
		secret := r.Form.Get("client_secret")
		if user, pass, ok := r.BasicAuth(); ok {
			if clientID == "" {
				clientID = user
			}
			if secret == "" {
				secret = pass
			}
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "code-1" ||
			r.Form.Get("redirect_uri") != p.redirectURI || clientID != "buzz" || secret != "client-secret" ||
			base64.RawURLEncoding.EncodeToString(digest[:]) != challenge {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		claims := map[string]any{
			"iss": p.server.URL, "sub": subject, "aud": "buzz",
			"exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(),
			"nonce": nonce, "email": email, "email_verified": emailOK,
			"preferred_username": "owner", "name": "Owner", "groups": groups,
		}
		header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "k1"})
		payload, _ := json.Marshal(claims)
		encode := base64.RawURLEncoding.EncodeToString
		input := encode(header) + "." + encode(payload)
		sum := sha256.Sum256([]byte(input))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "test-access", "token_type": "Bearer", "expires_in": 300,
			"id_token": input + "." + encode(sig),
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub": p.subject, "email": p.email, "email_verified": p.emailOK, "groups": p.groups,
		})
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *oidcTestProvider) arm(authURL string) {
	p.t.Helper()
	parsed, err := url.Parse(authURL)
	if err != nil {
		p.t.Fatal(err)
	}
	p.mu.Lock()
	p.nonce = parsed.Query().Get("nonce")
	p.challenge = parsed.Query().Get("code_challenge")
	p.mu.Unlock()
	if p.nonce == "" || p.challenge == "" {
		p.t.Fatalf("authorization URL missing nonce/PKCE: %s", authURL)
	}
}

func (p *oidcTestProvider) setClaims(fn func(*oidcTestProvider)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(p)
}

type oidcHTTP struct {
	t      *testing.T
	client *http.Client
	origin string
	jar    http.CookieJar
}

func newOIDCHTTP(t *testing.T, h *harness) *oidcHTTP {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: h.client.Transport, Timeout: h.client.Timeout, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &oidcHTTP{t: t, client: client, origin: h.server.URL, jar: jar}
}

func (c *oidcHTTP) do(method, path, csrf string, body any, cookies ...*http.Cookie) (*http.Response, []byte) {
	c.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.origin+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", testOrigin)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		c.t.Fatal(err)
	}
	// Remember cookies even when the client did not follow a redirect.
	if c.jar != nil {
		if u, err := url.Parse(c.origin); err == nil {
			if got := resp.Cookies(); len(got) > 0 {
				c.jar.SetCookies(u, got)
			}
		}
	}
	return resp, data
}

func (c *oidcHTTP) cookie(name string) *http.Cookie {
	for _, cookie := range c.jar.Cookies(oidcMustURL(c.t, c.origin)) {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func oidcMustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func settingsBody(provider *oidcTestProvider, enabled bool) map[string]any {
	return map[string]any{
		"enabled": enabled, "providerName": "Pocket ID", "issuerUrl": provider.server.URL,
		"clientId": "buzz", "clientSecret": "client-secret", "scopes": "openid profile email groups",
		"allowedEmails": []string{"owner@example.test"}, "allowedGroups": []string{"admins"},
	}
}

func decodeLocation(t *testing.T, resp *http.Response) string {
	t.Helper()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302; location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	return resp.Header.Get("Location")
}

func anonAuthState(t *testing.T, c *oidcHTTP) authOIDCState {
	t.Helper()
	resp, data := c.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("auth/state = %d %s", resp.StatusCode, data)
	}
	var out struct {
		OIDC authOIDCState `json:"oidc"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out.OIDC
}

func TestOIDCSettingsAdminSecretAndPersistence(t *testing.T) {
	h := newHarness(t)
	provider := newOIDCTestProvider(t, testOrigin+"/api/v1/auth/oidc/callback")
	anon := newOIDCHTTP(t, h)
	if state := anonAuthState(t, anon); state.Enabled || state.ProviderName != "SSO" {
		t.Fatalf("default OIDC auth state = %+v", state)
	}
	if resp, _ := anon.do(http.MethodGet, "/api/v1/auth/oidc/settings", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("guest settings = %d, want 401", resp.StatusCode)
	}

	// Demo B is a regular Jellyfin user.
	h.login("Demo B", "fixture-usr-b", "oidc-nonadmin")
	body := settingsBody(provider, true)
	if resp, data := h.do(http.MethodGet, "/api/v1/auth/oidc/settings", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin GET settings = %d %s", resp.StatusCode, data)
	}
	if resp, _ := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin PUT settings = %d, want 403", resp.StatusCode)
	}

	// Demo A is the fixture Jellyfin administrator (a fresh harness avoids
	// carrying the Demo B session cookie).
	h = newHarness(t)
	h.login("Demo A", "fixture-usr-a", "oidc-admin")
	if resp, _ := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", "", body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF-less settings PUT = %d, want 403", resp.StatusCode)
	}
	var got struct {
		Enabled         bool     `json:"enabled"`
		ProviderName    string   `json:"providerName"`
		IssuerURL       string   `json:"issuerUrl"`
		ClientID        string   `json:"clientId"`
		ClientSecretSet bool     `json:"clientSecretSet"`
		Scopes          string   `json:"scopes"`
		AllowedEmails   []string `json:"allowedEmails"`
		AllowedGroups   []string `json:"allowedGroups"`
		RedirectURL     string   `json:"redirectUrl"`
		QuickConnect    bool     `json:"quickConnectEnabled"`
	}
	resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin PUT settings = %d %s", resp.StatusCode, data)
	}
	if bytes.Contains(data, []byte("client-secret")) {
		t.Fatalf("settings response leaked secret: %s", data)
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || !got.ClientSecretSet || got.RedirectURL != testOrigin+"/api/v1/auth/oidc/callback" ||
		!got.QuickConnect || got.ProviderName != "Pocket ID" {
		t.Fatalf("saved settings mismatch: %+v", got)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/auth/oidc/settings", "", nil)
	if resp.StatusCode != http.StatusOK || bytes.Contains(data, []byte("client-secret")) {
		t.Fatalf("GET settings = %d %s", resp.StatusCode, data)
	}
	state := h.authStateWithOIDC()
	if !state.Enabled || state.ProviderName != "Pocket ID" {
		t.Fatalf("auth state missed OIDC availability: %+v", state)
	}

	// Omitting clientSecret preserves it; clearClientSecret removes it.
	preserve := settingsBody(provider, true)
	delete(preserve, "clientSecret")
	if resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, preserve); resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(data), `"clientSecretSet":true`) {
		t.Fatalf("preserve secret PUT = %d %s", resp.StatusCode, data)
	}
	clear := settingsBody(provider, false)
	delete(clear, "clientSecret")
	clear["clearClientSecret"] = true
	if resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, clear); resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(data), `"clientSecretSet":false`) || !strings.Contains(string(data), `"enabled":false`) {
		t.Fatalf("clear secret PUT = %d %s", resp.StatusCode, data)
	}

	// Invalid discovery is refused before saving.
	bad := settingsBody(provider, true)
	bad["issuerUrl"] = "http://127.0.0.1:1"
	resp, data = h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, bad)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad discovery PUT = %d %s", resp.StatusCode, data)
	}
}

type authOIDCState struct {
	Enabled      bool   `json:"enabled"`
	ProviderName string `json:"providerName"`
}

func (h *harness) authStateWithOIDC() authOIDCState {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("auth/state = %d %s", resp.StatusCode, data)
	}
	var out struct {
		OIDC authOIDCState `json:"oidc"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		h.t.Fatal(err)
	}
	return out.OIDC
}

func TestOIDCLinkRequiresQuickConnect(t *testing.T) {
	h := newHarness(t)
	provider := newOIDCTestProvider(t, testOrigin+"/api/v1/auth/oidc/callback")
	h.login("Demo A", "fixture-usr-a", "oidc-qc-owner")
	if resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, settingsBody(provider, true)); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable settings = %d %s", resp.StatusCode, data)
	}
	h.app.FixtureHandler.SetQuickConnectEnabled(false)
	resp, data := h.do(http.MethodPost, "/api/v1/auth/oidc/link/start", h.csrf, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(data), `"code":"quick_connect_disabled"`) {
		t.Fatalf("link start with Quick Connect off = %d %s", resp.StatusCode, data)
	}
}

func TestOIDCLinkLoginLogoutAndUnlink(t *testing.T) {
	h := newHarness(t)
	provider := newOIDCTestProvider(t, testOrigin+"/api/v1/auth/oidc/callback")
	h.login("Demo A", "fixture-usr-a", "oidc-link-owner")
	resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, settingsBody(provider, true))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable settings = %d %s", resp.StatusCode, data)
	}

	// Link start is CSRF protected and returns the provider URL plus flow cookie.
	if resp, _ := h.do(http.MethodPost, "/api/v1/auth/oidc/link/start", "", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("link start without CSRF = %d, want 403", resp.StatusCode)
	}
	resp, data = h.do(http.MethodPost, "/api/v1/auth/oidc/link/start", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("link start = %d %s", resp.StatusCode, data)
	}
	var start struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	provider.arm(start.URL)
	location, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	flowCookie := h.lookupCookie(resp, "__Host-music_oidc")
	if flowCookie == nil {
		t.Fatal("link start did not set flow cookie")
	}
	// A link callback from a different signed-in session must fail.
	other := newOIDCHTTP(t, h)
	callback := "/api/v1/auth/oidc/callback?code=code-1&state=" + url.QueryEscape(location.Query().Get("state"))
	if resp, _ := other.do(http.MethodGet, callback, "", nil, flowCookie); resp.StatusCode != http.StatusFound ||
		resp.Header.Get("Location") != "/settings?oidc_error=oidc_state#sign-in" {
		t.Fatalf("cross-session link callback = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Use the real session cookie on h.client.
	sessionCookie := h.jarCookie(h.server.URL, "__Host-music_session")
	if sessionCookie == nil {
		t.Fatal("missing session cookie")
	}
	linkCallback, err := h.newNoRedirectClient()
	if err != nil {
		t.Fatal(err)
	}
	resp2, _ := linkCallback.do(http.MethodGet, callback, "", nil, flowCookie, sessionCookie)
	if loc := decodeLocation(t, resp2); loc != "/settings?oidc=linked#sign-in" {
		t.Fatalf("link callback redirect = %q", loc)
	}
	if resp, data := h.do(http.MethodGet, "/api/v1/auth/oidc/link", "", nil); resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(data), `"linked":true`) {
		t.Fatalf("link status = %d %s", resp.StatusCode, data)
	}

	// Sign out. The link credential must survive the session logout.
	if resp, _ := h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d", resp.StatusCode)
	}
	browser := newOIDCHTTP(t, h)
	resp3, _ := browser.do(http.MethodGet, "/api/v1/auth/oidc/start?redirect=/radio", "", nil)
	authRedirect := decodeLocation(t, resp3)
	provider.arm(authRedirect)
	parsed, _ := url.Parse(authRedirect)
	flow := browser.cookie("__Host-music_oidc")
	if flow == nil {
		t.Fatal("login start did not set flow cookie")
	}
	loginCallback := "/api/v1/auth/oidc/callback?code=code-1&state=" + url.QueryEscape(parsed.Query().Get("state"))
	resp4, _ := browser.do(http.MethodGet, loginCallback, "", nil, flow)
	if loc := decodeLocation(t, resp4); loc != "/radio" {
		t.Fatalf("OIDC login redirect = %q", loc)
	}
	if browser.cookie("__Host-music_session") == nil {
		t.Fatal("OIDC login did not set a session cookie")
	}
	stateResp, stateData := browser.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if stateResp.StatusCode != http.StatusOK || !strings.Contains(string(stateData), `"authenticated":true`) ||
		!strings.Contains(string(stateData), `"name":"Demo A"`) {
		t.Fatalf("OIDC session state = %d %s", stateResp.StatusCode, stateData)
	}
	var state struct {
		CSRFToken string `json:"csrfToken"`
	}
	if err := json.Unmarshal(stateData, &state); err != nil || state.CSRFToken == "" {
		t.Fatalf("missing csrf after OIDC login: %s", stateData)
	}

	// Unlink removes the link and reports not linked.
	if resp, _ := browser.do(http.MethodDelete, "/api/v1/auth/oidc/link", state.CSRFToken, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unlink = %d", resp.StatusCode)
	}
	linkStatus, linkData := browser.do(http.MethodGet, "/api/v1/auth/oidc/link", "", nil)
	if linkStatus.StatusCode != http.StatusOK || !strings.Contains(string(linkData), `"linked":false`) {
		t.Fatalf("status after unlink = %d %s", linkStatus.StatusCode, linkData)
	}

	// A fresh unlinked login is denied with a clear callback error.
	signedOut := newOIDCHTTP(t, h)
	resp5, _ := signedOut.do(http.MethodGet, "/api/v1/auth/oidc/start", "", nil)
	authRedirect = decodeLocation(t, resp5)
	provider.arm(authRedirect)
	parsed, _ = url.Parse(authRedirect)
	flow = signedOut.cookie("__Host-music_oidc")
	resp6, _ := signedOut.do(http.MethodGet, "/api/v1/auth/oidc/callback?code=code-1&state="+url.QueryEscape(parsed.Query().Get("state")), "", nil, flow)
	if loc := decodeLocation(t, resp6); loc != "/setup?oidc_error=oidc_not_linked" {
		t.Fatalf("unlinked login redirect = %q", loc)
	}

	// Allowlist denial is reported without issuing a session.
	h = newHarness(t)
	provider = newOIDCTestProvider(t, testOrigin+"/api/v1/auth/oidc/callback")
	h.login("Demo A", "fixture-usr-a", "oidc-deny-owner")
	settings := settingsBody(provider, true)
	settings["allowedEmails"] = []string{"someone-else@example.test"}
	settings["allowedGroups"] = []string{}
	if resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, settings); resp.StatusCode != http.StatusOK {
		t.Fatalf("deny settings = %d %s", resp.StatusCode, data)
	}
	// Link first, then change claims to deny OIDC login.
	resp, data = h.do(http.MethodPost, "/api/v1/auth/oidc/link/start", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deny link start = %d %s", resp.StatusCode, data)
	}
	var start2 struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(data, &start2)
	provider.arm(start2.URL)
	parsed, _ = url.Parse(start2.URL)
	flow = h.lookupCookie(resp, "__Host-music_oidc")
	sessionCookie = h.jarCookie(h.server.URL, "__Host-music_session")
	linkClient, _ := h.newNoRedirectClient()
	// The first allowlist in the fixture is owner@example.test; this test
	// changes the allowlist after linking only for the login callback below.
	provider.setClaims(func(p *oidcTestProvider) { p.groups = nil })
	// Re-enable owner allowlist so linking succeeds, then deny on login.
	allow := settingsBody(provider, true)
	if resp, data := h.do(http.MethodPut, "/api/v1/auth/oidc/settings", h.csrf, allow); resp.StatusCode != http.StatusOK {
		t.Fatalf("re-enable allowlist = %d %s", resp.StatusCode, data)
	}
	resp2, _ = linkClient.do(http.MethodGet, "/api/v1/auth/oidc/callback?code=code-1&state="+url.QueryEscape(parsed.Query().Get("state")), "", nil, flow, sessionCookie)
	if loc := decodeLocation(t, resp2); loc != "/settings?oidc=linked#sign-in" {
		t.Fatalf("link under allowlist redirect = %q", loc)
	}
	if resp, _ := h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout after link = %d", resp.StatusCode)
	}
	provider.setClaims(func(p *oidcTestProvider) { p.email = "stranger@example.test"; p.groups = nil })
	signedOut = newOIDCHTTP(t, h)
	resp3, _ = signedOut.do(http.MethodGet, "/api/v1/auth/oidc/start", "", nil)
	authRedirect = decodeLocation(t, resp3)
	provider.arm(authRedirect)
	parsed, _ = url.Parse(authRedirect)
	flow = signedOut.cookie("__Host-music_oidc")
	resp4, _ = signedOut.do(http.MethodGet, "/api/v1/auth/oidc/callback?code=code-1&state="+url.QueryEscape(parsed.Query().Get("state")), "", nil, flow)
	if loc := decodeLocation(t, resp4); loc != "/setup?oidc_error=oidc_denied" {
		t.Fatalf("allowlist denial redirect = %q", loc)
	}
}

func (h *harness) jarCookie(rawURL, name string) *http.Cookie {
	h.t.Helper()
	for _, cookie := range h.client.Jar.Cookies(oidcMustURL(h.t, rawURL)) {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func (h *harness) lookupCookie(resp *http.Response, name string) *http.Cookie {
	h.t.Helper()
	for _, cookie := range resp.Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func (h *harness) newNoRedirectClient() (*oidcHTTP, error) {
	h.t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: h.client.Transport, Timeout: h.client.Timeout, Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &oidcHTTP{t: h.t, client: client, origin: h.server.URL, jar: jar}, nil
}
