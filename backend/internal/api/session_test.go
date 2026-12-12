package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
)

func TestLogoutClearsSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	resp, _ := h.do(http.MethodPost, "/api/v1/auth/logout", "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("logout without CSRF = %d, want 403", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", resp.StatusCode)
	}
	state := h.authState()
	if state.Authenticated || state.User != nil || state.Library != nil {
		t.Fatalf("state after logout = %+v", state)
	}
}

func TestUpstreamRevocationBecomesSessionRevoked(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	parsed, _ := url.Parse(h.server.URL)
	var rawSession string
	for _, cookie := range h.client.Jar.Cookies(parsed) {
		if cookie.Name == "__Host-music_session" {
			rawSession = cookie.Value
		}
	}
	if rawSession == "" {
		t.Fatal("session cookie missing")
	}
	session, err := h.app.Store.GetSession(context.Background(), rawSession)
	if err != nil {
		t.Fatal(err)
	}
	// Revoke the upstream token behind the app session.
	req, _ := http.NewRequest(http.MethodPost, h.app.FixtureURL+"/Sessions/Logout", nil)
	req.Header.Set("Authorization", mediaHeader(session.Token, "device-a"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("upstream logout = %d", resp.StatusCode)
	}

	resp, data := h.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked mutation = %d: %s", resp.StatusCode, string(data))
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.Code != "session_revoked" {
		t.Fatalf("revoked code = %q", envelope.Error.Code)
	}
	if state := h.authState(); state.Authenticated {
		t.Fatalf("state after revocation = %+v", state)
	}
}
