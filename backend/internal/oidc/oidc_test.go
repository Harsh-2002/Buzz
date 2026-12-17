package oidc

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNormalizeAndAllowlist(t *testing.T) {
	base := Settings{
		Enabled: true, ProviderName: "Pocket ID", IssuerURL: "https://auth.example.test/",
		ClientID: "buzz", Scopes: DefaultScopes, AllowedEmails: []string{"Owner@Example.test"},
	}
	got, err := Normalize(base)
	if err != nil {
		t.Fatal(err)
	}
	if got.IssuerURL != "https://auth.example.test" || len(got.AllowedEmails) != 1 || got.AllowedEmails[0] != "owner@example.test" {
		t.Fatalf("normalized settings: %+v", got)
	}
	if local, err := Normalize(Settings{IssuerURL: "http://127.0.0.1:1411", ClientID: "buzz"}); err != nil || local.IssuerURL != "http://127.0.0.1:1411" {
		t.Fatalf("loopback issuer rejected: %v %+v", err, local)
	}
	for _, issuer := range []string{"http://auth.example.test", "https://user:pass@auth.example.test", "https://auth.example.test?x=1", "javascript:alert(1)"} {
		if _, err := Normalize(Settings{IssuerURL: issuer}); err == nil {
			t.Errorf("issuer %q accepted", issuer)
		}
	}
	if _, err := Normalize(Settings{Enabled: true, IssuerURL: "https://auth.example.test", ClientID: "buzz", Scopes: DefaultScopes}); err == nil {
		t.Error("enabled settings without allowlist accepted")
	}
	if _, err := Normalize(Settings{IssuerURL: "https://auth.example.test", ClientID: "buzz", Scopes: "openid profile", AllowedGroups: []string{"admins"}}); err == nil {
		t.Error("groups allowlist without groups scope accepted")
	}
	yes, no := true, false
	settings := Settings{AllowedEmails: []string{"owner@example.test"}, AllowedGroups: []string{"admins"}}
	if !settings.Allows(Claims{Email: "OWNER@example.test", EmailVerified: &yes}) {
		t.Fatal("verified allowlisted email denied")
	}
	if settings.Allows(Claims{Email: "owner@example.test", EmailVerified: &no}) || settings.Allows(Claims{Email: "owner@example.test"}) {
		t.Fatal("unverified or missing email_verified authorized")
	}
	if !settings.Allows(Claims{Groups: []string{"ADMINS"}}) {
		t.Fatal("group authorization failed")
	}
	if settings.Allows(Claims{Groups: []string{"other"}}) {
		t.Fatal("unrelated group authorized")
	}
}

type mockProvider struct {
	t            *testing.T
	server       *httptest.Server
	key          *rsa.PrivateKey
	mu           sync.Mutex
	nonce        string
	challenge    string
	email        string
	groups       []string
	omitIDGroups bool
	tokenCalls   int
	realClientID string
	redirectURI  string
	serverURL    string
}

func newMockProvider(t *testing.T) *mockProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := &mockProvider{t: t, key: key, email: "owner@example.test", groups: []string{"admins"}, realClientID: "buzz", redirectURI: "https://music.example.test/api/v1/auth/oidc/callback"}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": m.server.URL, "authorization_endpoint": m.server.URL + "/authorize",
			"token_endpoint": m.server.URL + "/token", "userinfo_endpoint": m.server.URL + "/userinfo",
			"jwks_uri": m.server.URL + "/jwks", "response_types_supported": []string{"code"},
			"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported": []string{"openid", "profile", "email", "groups"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		m.mu.Lock()
		m.tokenCalls++
		nonce, challenge := m.nonce, m.challenge
		m.mu.Unlock()
		digest := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "code-1" ||
			r.Form.Get("redirect_uri") != m.redirectURI || base64.RawURLEncoding.EncodeToString(digest[:]) != challenge {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		clientID := r.Form.Get("client_id")
		user, pass, hasBasic := r.BasicAuth()
		if clientID == "" {
			clientID = user
		}
		secret := r.Form.Get("client_secret")
		if secret == "" && hasBasic {
			secret = pass
		}
		if clientID != m.realClientID || secret != "client-secret" {
			http.Error(w, "invalid_client", http.StatusUnauthorized)
			return
		}
		claims := map[string]any{
			"iss": m.server.URL, "sub": "subject-1", "aud": m.realClientID,
			"exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": nonce,
			"email": m.email, "email_verified": true, "preferred_username": "owner", "name": "Owner",
		}
		if !m.omitIDGroups {
			claims["groups"] = m.groups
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
			"access_token": "access-token", "token_type": "Bearer", "expires_in": 300, "id_token": input + "." + encode(sig),
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub": "subject-1", "email": m.email, "email_verified": true, "groups": m.groups,
		})
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func mockSettings(issuer string) Settings {
	return Settings{
		Enabled: true, ProviderName: "Pocket ID", IssuerURL: issuer, ClientID: "buzz",
		ClientSecret: "client-secret", Scopes: DefaultScopes,
		AllowedEmails: []string{"owner@example.test"}, AllowedGroups: []string{"admins"},
	}
}

func TestAuthURLAndExchangeVerifiesPKCENonceAndUserInfo(t *testing.T) {
	op := newMockProvider(t)
	op.omitIDGroups = true
	svc := NewService()
	settings := mockSettings(op.server.URL)
	flow, err := NewFlow("login", settings.IssuerURL, "/radio", "")
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := svc.AuthURL(t.Context(), settings, op.redirectURI, flow)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "/authorize" || parsed.Query().Get("state") != flow.State ||
		parsed.Query().Get("nonce") != flow.Nonce || parsed.Query().Get("code_challenge_method") != "S256" ||
		parsed.Query().Get("client_id") != "buzz" || parsed.Query().Get("redirect_uri") != op.redirectURI {
		t.Fatalf("unexpected auth URL: %s", authURL)
	}
	op.mu.Lock()
	op.nonce = flow.Nonce
	op.challenge = parsed.Query().Get("code_challenge")
	op.mu.Unlock()
	claims, err := svc.ExchangeAndVerify(t.Context(), settings, op.redirectURI, "code-1", flow)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Subject != "subject-1" || claims.Email != "owner@example.test" || claims.EmailVerified == nil ||
		!*claims.EmailVerified || len(claims.Groups) != 1 || claims.Groups[0] != "admins" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if !settings.Allows(*claims) {
		t.Fatal("verified claims did not satisfy allowlist")
	}

	wrongNonce := *flow
	wrongNonce.Nonce = "different-nonce"
	if _, err := svc.ExchangeAndVerify(t.Context(), settings, op.redirectURI, "code-1", &wrongNonce); err == nil || !strings.Contains(err.Error(), "nonce") {
		t.Fatalf("nonce mismatch err = %v", err)
	}
	badSecret := settings
	badSecret.ClientSecret = "wrong-secret"
	if _, err := svc.ExchangeAndVerify(t.Context(), badSecret, op.redirectURI, "code-1", flow); err == nil {
		t.Fatal("wrong client secret accepted")
	}
}

func TestFlowEncodingAndRedirectSanitize(t *testing.T) {
	flow, err := NewFlow("link", "https://idp.example", "/radio", "session-1")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := EncodeFlow(flow)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeFlow(payload)
	if err != nil || decoded.Mode != "link" || decoded.SessionID != "session-1" || decoded.Redirect != "/radio" {
		t.Fatalf("flow round trip: %+v err=%v", decoded, err)
	}
	expired := *flow
	expired.ExpiresAt = time.Now().Add(-time.Second).Unix()
	expiredPayload, _ := EncodeFlow(&expired)
	if _, err := DecodeFlow(expiredPayload); err == nil {
		t.Fatal("expired flow accepted")
	}
	if got := SanitizeRedirect("/functions?x=1"); got != "/functions?x=1" {
		t.Fatalf("safe redirect changed: %q", got)
	}
	for _, bad := range []string{"", "https://evil.test", "//evil.test", "/\\evil", "/api/v1/auth/radio", "/x\r\nSet-Cookie: x"} {
		if got := SanitizeRedirect(bad); got != "/" {
			t.Errorf("SanitizeRedirect(%q) = %q, want /", bad, got)
		}
	}
}
