package api_test

import (
	"net/http"
	"testing"
)

func (h *harness) browserLogin(username, password, device string) {
	h.t.Helper()
	h.login(username, password, device)
}

func (h *harness) status(method, path string) int {
	h.t.Helper()
	resp, _ := h.do(method, path, h.csrf, nil)
	return resp.StatusCode
}

// R4-03: two sign-ins of one account from one browser device ID (two tabs, or
// two profiles sharing local storage) must not share an upstream Jellyfin
// token. Jellyfin hands the same token to the same (user, device) pair, so a
// sign-out in one would revoke the other.
func TestSigningOutOneDeviceKeepsAnotherSignedIn(t *testing.T) {
	a := newHarness(t)
	a.login("Demo A", "fixture-usr-a", "shared-device-id")
	b := otherPartyBrowser(a)
	b.login("Demo A", "fixture-usr-a", "shared-device-id")

	if a.currentSession(t).Token == b.currentSession(t).Token {
		t.Fatal("two app sessions share one upstream token")
	}
	if a.currentSession(t).DeviceID == b.currentSession(t).DeviceID {
		t.Fatal("two app sessions share one upstream device ID")
	}
	if got := a.app.FixtureHandler.ActiveTokens(); got != 2 {
		t.Fatalf("active upstream tokens = %d, want one per sign-in", got)
	}

	if got := b.status(http.MethodGet, "/api/v1/home"); got != http.StatusOK {
		t.Fatalf("B home = %d", got)
	}
	if resp, _ := b.do(http.MethodPost, "/api/v1/auth/logout", b.csrf, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("B logout = %d", resp.StatusCode)
	}
	if got := a.app.FixtureHandler.ActiveTokens(); got != 1 {
		t.Fatalf("B's sign-out left %d upstream tokens, want exactly A's", got)
	}

	// A keeps working, repeatedly, and the projection is still there.
	for i := 0; i < 3; i++ {
		if got := a.status(http.MethodGet, "/api/v1/home"); got != http.StatusOK {
			t.Fatalf("A home #%d after B signed out = %d", i, got)
		}
		if got := a.status(http.MethodGet, "/api/v1/library"); got != http.StatusOK {
			t.Fatalf("A library #%d after B signed out = %d", i, got)
		}
	}
	if resp, _ := a.do(http.MethodPost, "/api/v1/auth/logout", a.csrf, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("A logout = %d", resp.StatusCode)
	}
	if got := a.app.FixtureHandler.ActiveTokens(); got != 0 {
		t.Fatalf("%d upstream tokens leaked after both signed out", got)
	}
}

// One session's dead upstream token revokes that session only. The account's
// projection stays for the other sessions instead of being purged.
func TestOneSessionRevocationLeavesOtherSessionsAndProjection(t *testing.T) {
	a := newHarness(t)
	a.login("Demo A", "fixture-usr-a", "device-aaaa")
	b := otherPartyBrowser(a)
	b.login("Demo A", "fixture-usr-a", "device-bbbb")

	a.revokeUpstream(t)
	if resp, _ := a.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", a.csrf, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("A mutation with a dead token = %d, want 401", resp.StatusCode)
	}
	// B's very next request is served from the warm projection, not a rebuild.
	if got := b.status(http.MethodGet, "/api/v1/library"); got != http.StatusOK {
		t.Fatalf("B library after A's revocation = %d, want 200 (projection must survive)", got)
	}
	if got := b.status(http.MethodGet, "/api/v1/home"); got != http.StatusOK {
		t.Fatalf("B home after A's revocation = %d", got)
	}
	if resp, _ := b.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", b.csrf, nil); resp.StatusCode >= 400 {
		t.Fatalf("B mutation after A's revocation = %d", resp.StatusCode)
	}
}

// Signing in over an existing session in the same browser releases that old
// session's upstream device instead of leaking it.
func TestReplacingASessionReleasesItsUpstreamDevice(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-aaaa")
	h.login("Demo A", "fixture-usr-a", "device-bbbb")
	if got := h.app.FixtureHandler.ActiveTokens(); got != 1 {
		t.Fatalf("active upstream tokens = %d, want 1 after the first session was replaced", got)
	}
}

// A revoked session (its token already dead upstream, or its account denied)
// leaves no upstream device behind once the server notices.
func TestRevokedSessionLeavesNoUpstreamDevice(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-aaaa")
	h.revokeUpstream(t)
	if resp, _ := h.do(http.MethodPut, "/api/v1/tracks/trk-101/favorite", h.csrf, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked mutation = %d", resp.StatusCode)
	}
	if got := h.app.FixtureHandler.ActiveTokens(); got != 0 {
		t.Fatalf("%d upstream tokens remain after revocation", got)
	}
}
