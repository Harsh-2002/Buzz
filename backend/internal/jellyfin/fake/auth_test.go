package fake

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestPasswordLoginUsesModernHeader(t *testing.T) {
	f := newFixture(t)

	body, _ := json.Marshal(map[string]string{"Username": "Test One", "Pw": "fixture-usr-1"})
	req, _ := http.NewRequest(http.MethodPost, f.server.URL+"/Users/AuthenticateByName", strings.NewReader(string(body)))
	req.Header.Set("Authorization", clientHeader(""))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
	var result authResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.AccessToken == "" {
		t.Fatal("login returned an empty access token")
	}
	if result.User.ID != "jf-user-1" {
		t.Fatalf("user ID = %q, want upstream jf-user-1", result.User.ID)
	}
	if result.User.ID == "usr-1" {
		t.Fatal("fake upstream leaked the app user alias")
	}

	resp, data := do(t, http.MethodGet, f.server.URL+"/Users/Me", result.AccessToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/Users/Me status = %d, want 200", resp.StatusCode)
	}
	me := decode[userDTO](t, data)
	if me.ID != "jf-user-1" {
		t.Fatalf("/Users/Me ID = %q, want jf-user-1", me.ID)
	}

	resp, _ = do(t, http.MethodPost, f.server.URL+"/Sessions/Logout", result.AccessToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Users/Me", result.AccessToken, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("post-logout /Users/Me status = %d, want 401", resp.StatusCode)
	}
}

func TestLoginFailuresAndLegacyAuth(t *testing.T) {
	f := newFixture(t)

	body, _ := json.Marshal(map[string]string{"Username": "Test One", "Pw": "wrong"})
	resp, _ := do(t, http.MethodPost, f.server.URL+"/Users/AuthenticateByName", "", body)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d, want 401", resp.StatusCode)
	}

	// Legacy token headers are not accepted.
	req, _ := http.NewRequest(http.MethodGet, f.server.URL+"/Users/Me", nil)
	req.Header.Set("X-Emby-Token", "legacy-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("X-Emby-Token status = %d, want 401", resp.StatusCode)
	}

	// Legacy path prefixes are absent, not redirected.
	for _, path := range []string{"/emby/Users/Me", "/mediabrowser/Users/Me"} {
		resp, _ := do(t, http.MethodGet, f.server.URL+path, "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, resp.StatusCode)
		}
	}

	// A client info header is required for password login.
	req, _ = http.NewRequest(http.MethodPost, f.server.URL+"/Users/AuthenticateByName", strings.NewReader(`{"Username":"Test One","Pw":"fixture-usr-1"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing client info status = %d, want 400", resp.StatusCode)
	}
}

func TestQuickConnectLifecycle(t *testing.T) {
	clock := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	f := newFixture(t, WithClock(func() time.Time { return clock }))

	// A second, already signed-in Jellyfin client authorizes the code.
	authToken, authUserID := f.login(t, "Test One", "fixture-usr-1")

	startBody := []byte(`{}`)
	resp, data := do(t, http.MethodPost, f.server.URL+"/QuickConnect/Initiate", "", startBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initiate status = %d, want 200", resp.StatusCode)
	}
	start := decode[quickConnectResult](t, data)
	if len(start.Code) != 6 || start.Secret == "" || start.Authenticated {
		t.Fatalf("unexpected initiate result: %+v", start)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/QuickConnect/Connect?secret="+start.Secret, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pending connect status = %d, want 200", resp.StatusCode)
	}
	if decode[quickConnectResult](t, data).Authenticated {
		t.Fatal("pending flow reported authorized")
	}

	authorizeURL := f.server.URL + "/QuickConnect/Authorize?code=" + start.Code + "&userId=" + authUserID
	resp, _ = do(t, http.MethodPost, authorizeURL, authToken, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("authorize status = %d, want 204", resp.StatusCode)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/QuickConnect/Connect?secret="+start.Secret, "", nil)
	if resp.StatusCode != http.StatusOK || !decode[quickConnectResult](t, data).Authenticated {
		t.Fatalf("authorized poll status=%d body=%s", resp.StatusCode, string(data))
	}

	before := f.handler.ActiveTokens()
	exchangeBody, _ := json.Marshal(map[string]string{"Secret": start.Secret})
	resp, data = do(t, http.MethodPost, f.server.URL+"/Users/AuthenticateWithQuickConnect", "", exchangeBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exchange status = %d, want 200: %s", resp.StatusCode, string(data))
	}
	result := decode[authResult](t, data)
	if result.AccessToken == "" || result.User.ID != "jf-user-1" {
		t.Fatalf("unexpected exchange result: %+v", result)
	}
	// The authorizing client and this exchange share the (user, device) pair,
	// so Jellyfin hands back the token that device already holds.
	if f.handler.ActiveTokens() != before || result.AccessToken != authToken {
		t.Fatalf("active tokens = %d, want %d (same user and device reuse one token)", f.handler.ActiveTokens(), before)
	}

	// Jellyfin's secret remains exchangeable until expiry. App-side
	// idempotence is the app's responsibility, not this fake's.
	resp, _ = do(t, http.MethodPost, f.server.URL+"/Users/AuthenticateWithQuickConnect", "", exchangeBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second exchange status = %d, want 200", resp.StatusCode)
	}

	// Expiry is measured from the injected clock.
	clock = clock.Add(11 * time.Minute)
	resp, _ = do(t, http.MethodGet, f.server.URL+"/QuickConnect/Connect?secret="+start.Secret, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired connect status = %d, want 404", resp.StatusCode)
	}
}

func TestQuickConnectDisabled(t *testing.T) {
	f := newFixture(t, WithQuickConnectEnabled(false))
	resp, data := do(t, http.MethodGet, f.server.URL+"/QuickConnect/Enabled", "", nil)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(data)) != "false" {
		t.Fatalf("enabled status=%d body=%s, want false", resp.StatusCode, string(data))
	}
	resp, _ = do(t, http.MethodPost, f.server.URL+"/QuickConnect/Initiate", "", []byte(`{}`))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled initiate status = %d, want 401", resp.StatusCode)
	}
}

func TestRequestLogRedactsSecretsAndNeverStoresTokens(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")
	_, data := do(t, http.MethodPost, f.server.URL+"/QuickConnect/Initiate", "", []byte(`{}`))
	start := decode[quickConnectResult](t, data)
	do(t, http.MethodGet, f.server.URL+"/QuickConnect/Connect?secret="+start.Secret, "", nil)
	do(t, http.MethodGet, f.server.URL+"/Users/Me", token, nil)

	requests := f.handler.Requests()
	var sawConnect, sawAuthed bool
	for _, request := range requests {
		if request.Path == "/QuickConnect/Connect" {
			sawConnect = true
			if got := request.Query.Get("secret"); got != "[redacted]" {
				t.Fatalf("logged secret = %q, want redacted", got)
			}
		}
		if request.Path == "/Users/Me" {
			sawAuthed = request.HasToken
			if request.DeviceID != "device-1" || request.Client != "Music" {
				t.Fatalf("request metadata = %+v", request)
			}
		}
		if strings.Contains(strings.ToLower(request.Query.Encode()), "fixture-usr") {
			t.Fatalf("request log contains a credential: %+v", request)
		}
	}
	if !sawConnect || !sawAuthed {
		t.Fatalf("request log missing entries: %+v", requests)
	}
}

func TestQuickConnectCookieMismatchIsNotModeledUpstream(t *testing.T) {
	// The qc cookie is app-owned. The fake only exposes Jellyfin's secret and
	// code, so a caller cannot use it to authorize another user's code.
	f := newFixture(t)
	token, userID := f.login(t, "Test One", "fixture-usr-1")
	resp, data := do(t, http.MethodPost, f.server.URL+"/QuickConnect/Initiate", "", []byte(`{}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initiate status = %d", resp.StatusCode)
	}
	start := decode[quickConnectResult](t, data)
	resp, _ = do(t, http.MethodPost, f.server.URL+"/QuickConnect/Authorize?code="+start.Code+"&userId=jf-user-2", token, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign authorize status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodPost, f.server.URL+"/QuickConnect/Authorize?code="+start.Code+"&userId="+userID, token, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("own authorize status = %d, want 204", resp.StatusCode)
	}
}
