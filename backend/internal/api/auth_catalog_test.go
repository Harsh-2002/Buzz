package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
)

const testOrigin = "https://music.test"

// These mirror the auth throttle bounds; the handlers keep them unexported.
const (
	testLoginIPLimit       = 20
	testLoginUserLimit     = 10
	testQCStartIPLimit     = 10
	testQCStartDeviceLimit = 10
	testQCCompleteIPLimit  = 20
)

type harness struct {
	t          *testing.T
	app        *app.App
	server     *httptest.Server
	client     *http.Client
	origin     string
	csrf       string
	fixtureURL string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessMode(t, "heuristic")
}

func newHarnessMode(t *testing.T, mode string) *harness {
	t.Helper()
	service, err := app.NewWithRecs(config.Config{
		DataDir:      t.TempDir(),
		Fixtures:     true,
		FixtureSeed:  seedPath(t),
		PublicOrigin: testOrigin,
	}, recs.Config{Mode: mode})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewTLSServer(service.Handler)
	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	h := &harness{t: t, app: service, server: server, client: client, origin: testOrigin, fixtureURL: service.FixtureURL}
	t.Cleanup(func() {
		server.Close()
		_ = service.Close()
	})
	return h
}

func (h *harness) do(method, path, csrf string, body any) (*http.Response, []byte) {
	h.t.Helper()
	return h.doWithHeader(method, path, csrf, body, "")
}

func (h *harness) doWithHeader(method, path, csrf string, body any, forwardedFor string) (*http.Response, []byte) {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		h.t.Fatal(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", h.origin)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		h.t.Fatal(err)
	}
	return resp, data
}

func (h *harness) login(username, password, device string) {
	h.t.Helper()
	resp, data := h.do(http.MethodPost, "/api/v1/auth/password", "", map[string]string{
		"username": username, "password": password, "deviceId": device,
	})
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("login status = %d: %s", resp.StatusCode, string(data))
	}
	state := h.authState()
	if !state.Authenticated || state.CSRFToken == nil || *state.CSRFToken == "" {
		h.t.Fatalf("auth state after login = %+v", state)
	}
	h.csrf = *state.CSRFToken
	h.warmProjection()
}

// warmProjection waits for the first background catalog scan so tests that
// exercise catalog routes start from a ready projection. The dedicated cold
// test bypasses this helper and uses the raw login endpoint.
func (h *harness) warmProjection() {
	h.t.Helper()
	for attempt := 0; attempt < 300; attempt++ {
		resp, data := h.do(http.MethodGet, "/api/v1/library", "", nil)
		switch resp.StatusCode {
		case http.StatusOK:
			return
		case http.StatusServiceUnavailable:
			if code := errorCode(h.t, data); code != "projection_building" {
				h.t.Fatalf("projection warm status = %d code %q: %s", resp.StatusCode, code, string(data))
			}
			time.Sleep(5 * time.Millisecond)
		default:
			h.t.Fatalf("projection warm status = %d: %s", resp.StatusCode, string(data))
		}
	}
	h.t.Fatal("projection did not become ready")
}

type authStateResponse struct {
	Authenticated bool       `json:"authenticated"`
	CSRFToken     *string    `json:"csrfToken"`
	AccountKey    *string    `json:"accountKey"`
	ExpiresAt     *time.Time `json:"expiresAt"`
	User          *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Server *struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"server"`
	Library *struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		TrackCount int    `json:"trackCount"`
		AlbumCount int    `json:"albumCount"`
	} `json:"library"`
	QuickConnectEnabled bool `json:"quickConnectEnabled"`
}

func (h *harness) authState() authStateResponse {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("auth state status = %d: %s", resp.StatusCode, string(data))
	}
	var state authStateResponse
	if err := json.Unmarshal(data, &state); err != nil {
		h.t.Fatal(err)
	}
	return state
}

func (h *harness) loginFake(username, password, device string) (token, userID string) {
	h.t.Helper()
	base := h.fixtureURL
	if base == "" {
		base = h.app.FixtureURL
	}
	body, _ := json.Marshal(map[string]string{"Username": username, "Pw": password})
	req, err := http.NewRequest(http.MethodPost, base+"/Users/AuthenticateByName", bytes.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Authorization", mediaHeader("", device))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		h.t.Fatalf("fake login status = %d: %s", resp.StatusCode, string(data))
	}
	var result struct {
		AccessToken string `json:"AccessToken"`
		User        struct {
			ID string `json:"Id"`
		} `json:"User"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		h.t.Fatal(err)
	}
	return result.AccessToken, result.User.ID
}

func mediaHeader(token, device string) string {
	header := `MediaBrowser Client="Music", Device="Music Web", DeviceId="` + device + `", Version="0.1.0-phase1"`
	if token != "" {
		header += `, Token="` + token + `"`
	}
	return header
}

func seedPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, "fixtures", "seed", "library.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			if os.Getenv("MUSIC_REQUIRE_FIXTURE_SEED") == "1" {
				t.Fatal("MUSIC_REQUIRE_FIXTURE_SEED=1 but the shared fixture seed is missing")
			}
			t.Skip("shared fixture seed is not present")
		}
		dir = parent
	}
}

func TestAuthStateLoginAndCSRF(t *testing.T) {
	h := newHarness(t)
	state := h.authState()
	if state.Authenticated || state.CSRFToken != nil || state.User != nil || state.Library != nil {
		t.Fatalf("initial auth state = %+v", state)
	}
	if state.Server == nil || state.Server.ID == "" || !state.QuickConnectEnabled {
		t.Fatalf("unauthenticated server state = %+v", state)
	}

	h.login("Demo A", "fixture-usr-a", "device-a")
	state = h.authState()
	if !state.Authenticated || state.User == nil || state.User.ID != "usr-a" {
		t.Fatalf("authenticated state = %+v", state)
	}
	if state.Library == nil || state.Library.ID != "lib-music" || state.Library.TrackCount != 24 || state.Library.AlbumCount != 6 {
		t.Fatalf("library = %+v", state.Library)
	}
	if state.AccountKey == nil || state.ExpiresAt == nil || state.Server == nil || state.Server.Version != "12.4.0" {
		t.Fatalf("state = %+v", state)
	}

	// CSRF is mandatory for a session mutation.
	resp, _ := h.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("favorite without CSRF status = %d, want 403", resp.StatusCode)
	}
	// Missing Origin is also rejected.
	req, _ := http.NewRequest(http.MethodPut, h.server.URL+"/api/v1/tracks/trk-101/favorite", nil)
	req.Header.Set("X-CSRF-Token", h.csrf)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("favorite without Origin status = %d, want 403", resp.StatusCode)
	}
}

func TestAuthStateAndCatalogUseCachedProjection(t *testing.T) {
	base := newHarness(t)
	blocking := &blockingItems{
		base:    base.app.FixtureHandler,
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	upstream := httptest.NewServer(blocking)
	service, err := app.New(config.Config{
		DataDir:      t.TempDir(),
		JellyfinURL:  upstream.URL,
		PublicOrigin: testOrigin,
	})
	if err != nil {
		upstream.Close()
		t.Fatalf("app.New: %v", err)
	}
	server := httptest.NewTLSServer(service.Handler)
	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	client.Timeout = 2 * time.Second
	h := &harness{
		t: t, app: service, server: server, client: client,
		origin: testOrigin, fixtureURL: upstream.URL,
	}
	t.Cleanup(func() {
		blocking.unblock()
		server.Close()
		_ = service.Close()
		upstream.Close()
	})

	// Raw login bypasses harness.login and its projection warm-up.
	resp, data := h.do(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-cached"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login = %d: %s", resp.StatusCode, string(data))
	}

	// Auth state starts the scan but must not wait for the blocked catalog.
	start := time.Now()
	state := h.authState()
	if !state.Authenticated {
		t.Fatalf("auth state = %+v", state)
	}
	if state.Library != nil {
		t.Fatalf("cold auth state unexpectedly had a library: %+v", state.Library)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("auth state waited %s for a cold projection", elapsed)
	}
	select {
	case <-blocking.started:
	case <-time.After(2 * time.Second):
		t.Fatal("projection scan did not start")
	}

	// Catalog reads report the building state and a retry hint instead of
	// blocking on the scan.
	resp, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("cold library = %d: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "projection_building" {
		t.Fatalf("cold library code = %q, want projection_building", code)
	}
	if retry := resp.Header.Get("Retry-After"); retry == "" {
		t.Fatal("cold library response has no Retry-After")
	}

	blocking.unblock()
	ready := false
	for attempt := 0; attempt < 300; attempt++ {
		resp, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
		if resp.StatusCode == http.StatusOK {
			ready = true
			break
		}
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("library warm status = %d: %s", resp.StatusCode, string(data))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !ready {
		t.Fatal("projection did not become ready")
	}
	state = h.authState()
	if state.Library == nil || state.Library.TrackCount != 24 || state.Library.AlbumCount != 6 {
		t.Fatalf("warm auth library = %+v", state.Library)
	}
}

type policyOverride struct {
	base   http.Handler
	mutate func(map[string]any)
}

// ServeHTTP rewrites only the /Users/Me policy document so a test can model an
// administrator changing a Jellyfin account without editing the shared fake.
func (p *policyOverride) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/Users/Me" {
		p.base.ServeHTTP(w, r)
		return
	}
	recorder := httptest.NewRecorder()
	p.base.ServeHTTP(recorder, r)
	body := recorder.Body.Bytes()
	if recorder.Code == http.StatusOK && p.mutate != nil {
		var document map[string]any
		if err := json.Unmarshal(body, &document); err == nil {
			if policy, ok := document["Policy"].(map[string]any); ok {
				p.mutate(policy)
				if encoded, err := json.Marshal(document); err == nil {
					body = encoded
				}
			}
		}
	}
	for key, values := range recorder.Header() {
		if strings.EqualFold(key, "Content-Length") {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(recorder.Code)
	_, _ = w.Write(body)
}

type blockingItems struct {
	base        http.Handler
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func (b *blockingItems) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/Items" {
		b.startOnce.Do(func() { close(b.started) })
		<-b.release
	}
	b.base.ServeHTTP(w, r)
}

func (b *blockingItems) unblock() {
	b.releaseOnce.Do(func() { close(b.release) })
}

// newPolicyHarness runs a second app against a copy of the fixture Jellyfin
// whose /Users/Me policy can be changed per request. It keeps the fake
// untouched, so shared fixture parity stays intact.
func newPolicyHarness(t *testing.T, base *harness, mutate func(map[string]any), trusted ...netip.Prefix) (*harness, *policyOverride) {
	t.Helper()
	override := &policyOverride{base: base.app.FixtureHandler, mutate: mutate}
	upstream := httptest.NewServer(override)
	t.Cleanup(upstream.Close)
	service, err := app.New(config.Config{
		DataDir:        t.TempDir(),
		JellyfinURL:    upstream.URL,
		PublicOrigin:   testOrigin,
		TrustedProxies: trusted,
	})
	if err != nil {
		t.Fatalf("app.New policy harness: %v", err)
	}
	server := httptest.NewTLSServer(service.Handler)
	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	h := &harness{
		t: t, app: service, server: server, client: client,
		origin: testOrigin, fixtureURL: upstream.URL,
	}
	t.Cleanup(func() {
		server.Close()
		_ = service.Close()
	})
	return h, override
}

func loginBody(username, password, device string) map[string]string {
	return map[string]string{"username": username, "password": password, "deviceId": device}
}

func errorCode(t *testing.T, data []byte) string {
	t.Helper()
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatalf("decode error envelope: %v (%s)", err, string(data))
	}
	return envelope.Error.Code
}

func TestRemoteAccessPolicyDoesNotBlockLocalClients(t *testing.T) {
	var remoteAllowed atomic.Bool
	remoteAllowed.Store(false)
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, func(policy map[string]any) {
		policy["EnableRemoteAccess"] = remoteAllowed.Load()
	}, netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("192.0.2.0/24"))

	// A direct loopback client is local even when Jellyfin disables remote
	// access.
	resp, data := h.do(http.MethodPost, "/api/v1/auth/password", "", loginBody("Demo A", "fixture-usr-a", "device-local"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local login = %d: %s", resp.StatusCode, string(data))
	}

	// The trusted private preview can arrive through a local reverse proxy.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-lan"), "198.51.100.20")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("LAN login = %d: %s", resp.StatusCode, string(data))
	}

	// A public client is denied, with the same generic login error as a wrong
	// password.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote"), "203.0.113.10")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("remote login = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "invalid_credentials" {
		t.Fatalf("remote login code = %q, want invalid_credentials", code)
	}

	// A client-supplied prefix cannot hide the public address appended by the
	// local proxy.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote-spoofed"), "127.0.0.1, 203.0.113.14")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("spoofed-forwarded login = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "invalid_credentials" {
		t.Fatalf("spoofed-forwarded code = %q, want invalid_credentials", code)
	}

	// Trusted hops on the proxy side are skipped from the right; the first
	// untrusted address is still the public client.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote-chain"), "203.0.113.20, 192.0.2.5")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("chained login = %d, want 401: %s", resp.StatusCode, string(data))
	}

	// A trusted address on the left cannot mask the untrusted client on the
	// right.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote-left-spoof"), "192.0.2.99, 203.0.113.40")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("left-spoofed login = %d, want 401: %s", resp.StatusCode, string(data))
	}

	// Malformed forwarded chains fail closed instead of falling back to the
	// trusted proxy's private address.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote-malformed"), "203.0.113.30, not-an-ip")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("malformed-forwarded login = %d, want 401: %s", resp.StatusCode, string(data))
	}
}

func TestForwardedClientRequiresTrustedProxy(t *testing.T) {
	base := newHarness(t)
	denyRemote := func(policy map[string]any) { policy["EnableRemoteAccess"] = false }

	// Without a configured proxy, a forwarded address is not authoritative.
	h, _ := newPolicyHarness(t, base, denyRemote)
	resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-no-proxy"), "203.0.113.50")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("untrusted-forwarded login without proxies = %d: %s", resp.StatusCode, string(data))
	}

	// A direct peer outside the configured proxy list cannot spoof the client
	// address either.
	h, _ = newPolicyHarness(t, base, denyRemote, netip.MustParsePrefix("10.99.0.0/16"))
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-untrusted-proxy"), "203.0.113.51")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("untrusted-peer login = %d: %s", resp.StatusCode, string(data))
	}
}

func TestRemoteAccessPolicyDefaultsWhenOmitted(t *testing.T) {
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, func(policy map[string]any) {
		delete(policy, "EnableRemoteAccess")
	}, netip.MustParsePrefix("127.0.0.1/32"))
	resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
		loginBody("Demo A", "fixture-usr-a", "device-remote-default"), "203.0.113.11")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remote login with omitted policy = %d: %s", resp.StatusCode, string(data))
	}
}

func TestQuickConnectRechecksRemoteAccessPolicy(t *testing.T) {
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, func(policy map[string]any) {
		policy["EnableRemoteAccess"] = false
	}, netip.MustParsePrefix("127.0.0.1/32"))
	resp, data := h.do(http.MethodPost, "/api/v1/auth/quick-connect/start", "",
		map[string]string{"deviceId": "device-qc-policy"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("QC start = %d: %s", resp.StatusCode, string(data))
	}
	var start struct {
		FlowID string `json:"flowId"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	token, userID := h.loginFake("Demo A", "fixture-usr-a", "device-qc-policy-authorizer")
	req, _ := http.NewRequest(http.MethodPost, h.fixtureURL+"/QuickConnect/Authorize?code="+start.Code+"&userId="+userID, nil)
	req.Header.Set("Authorization", mediaHeader(token, "device-qc-policy-authorizer"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("upstream authorize = %d", resp.StatusCode)
	}

	// Completion from a remote client is denied and no app session is created.
	resp, data = h.doWithHeader(http.MethodPost, "/api/v1/auth/quick-connect/"+start.FlowID+"/complete", "",
		nil, "203.0.113.12")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("remote QC complete = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "invalid_credentials" {
		t.Fatalf("remote QC code = %q, want invalid_credentials", code)
	}
	if state := h.authState(); state.Authenticated {
		t.Fatalf("remote QC created a session: %+v", state)
	}

	// The same authorized flow still completes for a local client.
	resp, data = h.do(http.MethodPost, "/api/v1/auth/quick-connect/"+start.FlowID+"/complete", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("local QC complete = %d: %s", resp.StatusCode, string(data))
	}
	if state := h.authState(); !state.Authenticated {
		t.Fatalf("local QC did not create a session: %+v", state)
	}
}

func TestAuthRateLimitsUseVerifiedClientIP(t *testing.T) {
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, nil, netip.MustParsePrefix("127.0.0.1/32"))

	// Distinct verified addresses are distinct buckets. If the app keyed rates
	// on the proxy peer instead, these attempts would trip the per-IP bound.
	for index := 0; index < testLoginIPLimit+1; index++ {
		xff := fmt.Sprintf("198.51.100.%d", index+1)
		resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
			loginBody(fmt.Sprintf("missing-%d", index), "wrong", fmt.Sprintf("device-ip-%d", index)), xff)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("distinct-IP login %d = %d: %s", index, resp.StatusCode, string(data))
		}
	}

	// One verified address reaches the independent per-IP bound while each
	// username remains unique.
	for index := 0; index < testLoginIPLimit+1; index++ {
		resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
			loginBody(fmt.Sprintf("same-ip-%d", index), "wrong", fmt.Sprintf("device-same-%d", index)), "203.0.113.60")
		want := http.StatusUnauthorized
		if index == testLoginIPLimit {
			want = http.StatusTooManyRequests
		}
		if resp.StatusCode != want {
			t.Fatalf("same-IP login %d = %d, want %d: %s", index, resp.StatusCode, want, string(data))
		}
		if want == http.StatusTooManyRequests {
			if code := errorCode(t, data); code != "rate_limited" {
				t.Fatalf("same-IP code = %q, want rate_limited", code)
			}
		}
	}
}

func TestLoginUsernameRateLimitSpansAddresses(t *testing.T) {
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, nil, netip.MustParsePrefix("127.0.0.1/32"))
	for index := 0; index < testLoginUserLimit+1; index++ {
		xff := fmt.Sprintf("198.51.100.%d", 100+index)
		resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/password", "",
			loginBody("Demo A", "wrong", fmt.Sprintf("device-user-%d", index)), xff)
		want := http.StatusUnauthorized
		if index == testLoginUserLimit {
			want = http.StatusTooManyRequests
		}
		if resp.StatusCode != want {
			t.Fatalf("username login %d = %d, want %d: %s", index, resp.StatusCode, want, string(data))
		}
		if want == http.StatusTooManyRequests {
			if code := errorCode(t, data); code != "rate_limited" {
				t.Fatalf("username code = %q, want rate_limited", code)
			}
		}
	}
}

func TestQuickConnectStartRateLimits(t *testing.T) {
	base := newHarness(t)

	t.Run("device across addresses", func(t *testing.T) {
		h, _ := newPolicyHarness(t, base, nil, netip.MustParsePrefix("127.0.0.1/32"))
		for index := 0; index < testQCStartDeviceLimit+1; index++ {
			xff := fmt.Sprintf("198.51.100.%d", 120+index)
			resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/quick-connect/start", "",
				map[string]string{"deviceId": "device-qc-shared"}, xff)
			want := http.StatusCreated
			if index == testQCStartDeviceLimit {
				want = http.StatusTooManyRequests
			}
			if resp.StatusCode != want {
				t.Fatalf("QC device start %d = %d, want %d: %s", index, resp.StatusCode, want, string(data))
			}
			if want == http.StatusTooManyRequests {
				if code := errorCode(t, data); code != "rate_limited" {
					t.Fatalf("QC device code = %q, want rate_limited", code)
				}
			}
		}
	})

	t.Run("address across devices", func(t *testing.T) {
		h, _ := newPolicyHarness(t, base, nil, netip.MustParsePrefix("127.0.0.1/32"))
		for index := 0; index < testQCStartIPLimit+1; index++ {
			resp, data := h.doWithHeader(http.MethodPost, "/api/v1/auth/quick-connect/start", "",
				map[string]string{"deviceId": fmt.Sprintf("device-qc-ip-%d", index)}, "203.0.113.70")
			want := http.StatusCreated
			if index == testQCStartIPLimit {
				want = http.StatusTooManyRequests
			}
			if resp.StatusCode != want {
				t.Fatalf("QC address start %d = %d, want %d: %s", index, resp.StatusCode, want, string(data))
			}
			if want == http.StatusTooManyRequests {
				if code := errorCode(t, data); code != "rate_limited" {
					t.Fatalf("QC address code = %q, want rate_limited", code)
				}
			}
		}
	})
}

func TestQuickConnectCompleteRateLimit(t *testing.T) {
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, nil)
	for index := 0; index < testQCCompleteIPLimit+1; index++ {
		resp, data := h.do(http.MethodPost, "/api/v1/auth/quick-connect/qc_missing/complete", "", nil)
		want := http.StatusForbidden
		if index == testQCCompleteIPLimit {
			want = http.StatusTooManyRequests
		}
		if resp.StatusCode != want {
			t.Fatalf("QC complete %d = %d, want %d: %s", index, resp.StatusCode, want, string(data))
		}
		if want == http.StatusTooManyRequests {
			if code := errorCode(t, data); code != "rate_limited" {
				t.Fatalf("QC complete code = %q, want rate_limited", code)
			}
		}
	}
}

func TestLogoutPreservesHistoryAndRecommendations(t *testing.T) {
	h := newHarness(t)
	h.login("Demo B", "fixture-usr-b", "device-b")
	events := make([]map[string]any, 0, 4)
	for index, trackID := range []string{"trk-101", "trk-102", "trk-105", "trk-109"} {
		events = append(events, map[string]any{
			"eventId": "evt-persist-" + trackID, "trackId": trackID,
			"event": "start", "positionMs": 0, "source": "album",
			"at": time.Date(2026, 12, 1, 10, index, 0, 0, time.UTC).Format(time.RFC3339),
		})
	}
	resp, data := h.do(http.MethodPost, "/api/v1/history/events", h.csrf, map[string]any{"events": events})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("history write = %d: %s", resp.StatusCode, string(data))
	}
	resp, data = h.do(http.MethodPost, "/api/v1/recommendations/feedback", h.csrf, map[string]any{
		"feedbackId": "fb-persist-genres", "shelfId": "genres", "itemId": "", "action": "dismiss_shelf",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("feedback write = %d: %s", resp.StatusCode, string(data))
	}

	assertHome := func(client *harness) {
		t.Helper()
		resp, data := client.do(http.MethodGet, "/api/v1/home", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("home = %d: %s", resp.StatusCode, string(data))
		}
		var home struct {
			Shelves []struct {
				ID    string `json:"id"`
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"shelves"`
		}
		if err := json.Unmarshal(data, &home); err != nil {
			t.Fatal(err)
		}
		played := []string{}
		rendered := map[string]bool{}
		sawGenres := false
		for _, shelf := range home.Shelves {
			if shelf.ID == "genres" {
				sawGenres = true
			}
			for _, item := range shelf.Items {
				rendered[item.ID] = true
			}
			if shelf.ID != "recently_played" {
				continue
			}
			for _, item := range shelf.Items {
				played = append(played, item.ID)
			}
		}
		// Events were written 101, 102, 105, 109 in increasing time order, so
		// the newest-first shelf starts with 109. On this library the wider
		// recently_added shelf carries those tracks first and recently_played
		// dedupes away, so accept either home (ordering itself is covered by
		// TestRecentlyPlayedTracksIsNewestFirst).
		for _, id := range []string{"trk-109", "trk-105", "trk-102", "trk-101"} {
			if !rendered[id] {
				t.Fatalf("played track %s missing from home after logout/device switch: %v", id, rendered)
			}
		}
		if len(played) > 0 && strings.Join(played, ",") != "trk-109,trk-105,trk-102,trk-101" {
			t.Fatalf("recently played = %v", played)
		}
		if sawGenres {
			t.Fatal("dismissed genres shelf returned")
		}
	}

	// A second signed-in device sees the same account history. Signing out on
	// the first device must not erase what the other device is showing.
	jar, _ := cookiejar.New(nil)
	other := &harness{
		t: t, app: h.app, server: h.server, origin: h.origin, fixtureURL: h.fixtureURL,
		client: &http.Client{Transport: h.client.Transport, Jar: jar},
	}
	other.login("Demo B", "fixture-usr-b", "device-b-other")
	assertHome(other)

	resp, data = h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d: %s", resp.StatusCode, string(data))
	}
	assertHome(other)

	h.login("Demo B", "fixture-usr-b", "device-b")
	assertHome(h)
}

func TestCatalogSearchFavoritesAndVisibility(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/library", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("library status = %d", resp.StatusCode)
	}
	var library struct {
		Library struct {
			ID         string `json:"id"`
			TrackCount int    `json:"trackCount"`
			AlbumCount int    `json:"albumCount"`
		} `json:"library"`
		Projection struct {
			State string `json:"state"`
		} `json:"projection"`
	}
	if err := json.Unmarshal(data, &library); err != nil {
		t.Fatal(err)
	}
	if library.Library.ID != "lib-music" || library.Library.TrackCount != 24 || library.Projection.State != "ready" {
		t.Fatalf("library = %+v", library)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/albums?limit=100&sort=title", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("albums status = %d: %s", resp.StatusCode, string(data))
	}
	var albums struct {
		Items []struct {
			ID     string `json:"id"`
			Title  string `json:"title"`
			Artist *struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(data, &albums); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "jf-") || strings.Contains(string(data), "person-") {
		t.Fatalf("album response leaked an upstream ID: %s", string(data))
	}
	if albums.Total != 6 || len(albums.Items) != 6 {
		t.Fatalf("albums = %+v", albums)
	}
	foundFirst := false
	for _, album := range albums.Items {
		if album.ID == "alb-1" {
			foundFirst = true
			if album.Artist == nil || album.Artist.ID != "art-1" || album.Artist.Name != "Aster Vale" {
				t.Fatalf("alb-1 artist = %+v", album.Artist)
			}
		}
	}
	if !foundFirst {
		t.Fatalf("alb-1 missing from albums: %+v", albums.Items)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/tracks?favorite=true&sort=title", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("liked tracks status = %d", resp.StatusCode)
	}
	var liked struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(data, &liked); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "jf-") || strings.Contains(string(data), "person-") {
		t.Fatalf("track response leaked an upstream ID: %s", string(data))
	}
	if liked.Total != 2 || liked.Items[0].ID != "trk-101" || liked.Items[1].ID != "trk-105" {
		t.Fatalf("liked = %+v", liked)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/albums/alb-6", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album detail status = %d", resp.StatusCode)
	}
	var detail struct {
		ID     string `json:"id"`
		Tracks []struct {
			ID          string `json:"id"`
			DiscNumber  int    `json:"discNumber"`
			TrackNumber int    `json:"trackNumber"`
		} `json:"tracks"`
		DiscCount int `json:"discCount"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ID != "alb-6" || len(detail.Tracks) != 4 || detail.DiscCount != 2 {
		t.Fatalf("album detail = %+v", detail)
	}
	if detail.Tracks[1].DiscNumber != 2 || detail.Tracks[2].DiscNumber != 2 ||
		detail.Tracks[1].TrackNumber != 1 || detail.Tracks[2].TrackNumber != 1 {
		t.Fatalf("duplicate positions were lost: %+v", detail.Tracks)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/search?q=aster&type=all", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search status = %d", resp.StatusCode)
	}
	var search struct {
		Groups struct {
			Top *struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"top"`
			Artists []struct {
				ID string `json:"id"`
			} `json:"artists"`
			Albums []struct {
				ID string `json:"id"`
			} `json:"albums"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(data, &search); err != nil {
		t.Fatal(err)
	}
	if search.Groups.Top == nil || search.Groups.Top.Type != "artist" || search.Groups.Top.ID != "art-1" {
		t.Fatalf("search top = %+v", search.Groups.Top)
	}

	// Favorites write through and are visible in the Liked query.
	resp, data = h.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("favorite status = %d: %s", resp.StatusCode, string(data))
	}
	var favorite struct {
		Favorite bool `json:"favorite"`
		Track    struct {
			ID       string `json:"id"`
			Favorite bool   `json:"favorite"`
		} `json:"track"`
	}
	if err := json.Unmarshal(data, &favorite); err != nil {
		t.Fatal(err)
	}
	if !favorite.Favorite || favorite.Track.ID != "trk-101" || !favorite.Track.Favorite {
		t.Fatalf("favorite response = %+v", favorite)
	}
	resp, _ = h.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent favorite status = %d", resp.StatusCode)
	}

	// User B cannot see the hidden album or track.
	b := newHarness(t)
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, _ = b.do(http.MethodGet, "/api/v1/albums/alb-5", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden album status = %d, want 404", resp.StatusCode)
	}
	resp, _ = b.do(http.MethodGet, "/api/v1/tracks/trk-121", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden track status = %d, want 404", resp.StatusCode)
	}
	resp, data = b.do(http.MethodGet, "/api/v1/tracks?limit=100", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user B tracks status = %d", resp.StatusCode)
	}
	var bTracks struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(data, &bTracks); err != nil {
		t.Fatal(err)
	}
	if bTracks.Total != 19 {
		t.Fatalf("user B track total = %d, want 19", bTracks.Total)
	}
}

func TestHomeAndRecommendations(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	resp, data := h.do(http.MethodGet, "/api/v1/home", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("home status = %d: %s", resp.StatusCode, string(data))
	}
	var home struct {
		Continue *struct {
			TrackID    string  `json:"trackId"`
			AlbumID    *string `json:"albumId"`
			PositionMs int64   `json:"positionMs"`
		} `json:"continue"`
		Shelves []struct {
			ID     string  `json:"id"`
			Reason *string `json:"reason"`
			SeeAll *string `json:"seeAll"`
			Items  []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"items"`
		} `json:"shelves"`
		Fallback struct {
			Label string `json:"label"`
		} `json:"fallback"`
	}
	if err := json.Unmarshal(data, &home); err != nil {
		t.Fatal(err)
	}
	if home.Continue == nil || home.Continue.TrackID != "trk-103" || home.Continue.AlbumID == nil || *home.Continue.AlbumID != "alb-1" || home.Continue.PositionMs != 96000 {
		t.Fatalf("continue = %+v", home.Continue)
	}
	if home.Fallback.Label != "All albums" {
		t.Fatalf("fallback = %+v", home.Fallback)
	}
	// The canonical library has 24 visible tracks for A, so the wider
	// recently_added shelf (up to 24) carries them all and every
	// recently_played track dedupes away; the shelf is omitted rather than
	// repeated. The listed IDs are the expected prefix of each shelf.
	if len(home.Shelves) != 3 {
		t.Fatalf("shelves = %d, want 3", len(home.Shelves))
	}
	expected := map[string]struct {
		prefix []string
		length int
	}{
		"recently_added":       {[]string{"trk-121", "trk-122", "trk-123", "trk-124"}, 24},
		"because-artist-art-1": {[]string{"alb-2", "alb-3", "alb-4", "alb-5"}, 4},
		"genres":               {[]string{"gen-1", "gen-2", "gen-3", "gen-4"}, 4},
	}
	for _, shelf := range home.Shelves {
		want, ok := expected[shelf.ID]
		if !ok {
			t.Fatalf("unexpected shelf %q", shelf.ID)
		}
		got := make([]string, 0, len(shelf.Items))
		for _, item := range shelf.Items {
			got = append(got, item.ID)
		}
		if len(got) != want.length || strings.Join(got[:len(want.prefix)], ",") != strings.Join(want.prefix, ",") {
			t.Fatalf("shelf %s = %v, want prefix %v of length %d", shelf.ID, got, want.prefix, want.length)
		}
		// The shelf is the newest-added tracks, so "See all" opens the albums
		// sorted the same way; the Songs page has no recency order.
		if shelf.ID == "recently_added" && (shelf.SeeAll == nil || *shelf.SeeAll != "/library/albums?sort=added&order=desc") {
			t.Fatalf("recently_added seeAll = %v", shelf.SeeAll)
		}
		if shelf.ID == "because-artist-art-1" && (shelf.Reason == nil || *shelf.Reason != "Because you played Aster Vale.") {
			t.Fatalf("because reason = %+v", shelf.Reason)
		}
	}

	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/similar?trackId=trk-101", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("similar status = %d: %s", resp.StatusCode, string(data))
	}
	var similar struct {
		Items []struct {
			ID      string   `json:"id"`
			Reason  string   `json:"reason"`
			Signals []string `json:"signals"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &similar); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, item := range similar.Items {
		ids = append(ids, item.ID)
		if item.Reason == "" || len(item.Signals) == 0 {
			t.Fatalf("recommendation lacks explanation: %+v", item)
		}
	}
	if strings.Join(ids, ",") != "trk-106,trk-110,trk-113,trk-117" {
		t.Fatalf("similar = %v", ids)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/next?seedTrackId=trk-101&exclude=trk-106,trk-107,trk-108", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("next status = %d", resp.StatusCode)
	}
	var next struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &next); err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, item := range next.Items {
		ids = append(ids, item.ID)
	}
	if strings.Join(ids, ",") != "trk-110,trk-113,trk-117" {
		t.Fatalf("next = %v", ids)
	}

	// Cold user B: no continue, no played/because/liked shelves.
	b := newHarness(t)
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, data = b.do(http.MethodGet, "/api/v1/home", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cold home status = %d", resp.StatusCode)
	}
	var cold struct {
		Continue *json.RawMessage `json:"continue"`
		Shelves  []struct {
			ID    string `json:"id"`
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		} `json:"shelves"`
	}
	if err := json.Unmarshal(data, &cold); err != nil {
		t.Fatal(err)
	}
	if cold.Continue != nil {
		t.Fatalf("cold continue = %s", string(*cold.Continue))
	}
	if len(cold.Shelves) != 2 || cold.Shelves[0].ID != "recently_added" || cold.Shelves[1].ID != "genres" {
		t.Fatalf("cold shelves = %+v", cold.Shelves)
	}
	// B sees 19 tracks (alb-5 and trk-121 are hidden), all on recently_added.
	if got := cold.Shelves[0].Items; len(got) != 19 || got[0].ID != "trk-122" || got[1].ID != "trk-123" || got[2].ID != "trk-124" || got[3].ID != "trk-113" {
		t.Fatalf("cold recently_added = %+v", got)
	}
}
