package radio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

func testCookieValue(t *testing.T, recorder *httptest.ResponseRecorder, name string) string {
	t.Helper()
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

func publicState(t *testing.T, env *testEnv, token string) (*httptest.ResponseRecorder, stateResponse, string) {
	t.Helper()
	recorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, token)
	var state stateResponse
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
			t.Fatalf("decode state: %v", err)
		}
	}
	return recorder, state, testCookieValue(t, recorder, authpkg.SessionCookieName)
}

func TestPublicModeGuestCreationAndReuse(t *testing.T) {
	env := newTestEnv(t)
	env.api.public = func() bool { return true }
	env.handler = newHandler(env.api)

	firstRecorder, firstState, token := publicState(t, env, "")
	if firstRecorder.Code != http.StatusOK {
		t.Fatalf("first state = %d %s", firstRecorder.Code, firstRecorder.Body.String())
	}
	if firstState.Me.ID == "" || firstState.Me.DisplayName != "Listener" {
		t.Errorf("guest identity = %+v", firstState.Me)
	}
	if firstState.CSRFToken == "" {
		t.Error("guest CSRF token missing")
	}
	if token == "" {
		t.Fatal("guest session cookie missing")
	}
	if got := countUsers(t, env); got != 1 {
		t.Fatalf("guest users = %d", got)
	}

	secondRecorder, secondState, secondCookie := publicState(t, env, token)
	if secondRecorder.Code != http.StatusOK {
		t.Fatalf("second state = %d", secondRecorder.Code)
	}
	if secondState.Me.ID != firstState.Me.ID {
		t.Errorf("guest id changed: %q -> %q", firstState.Me.ID, secondState.Me.ID)
	}
	if secondCookie != "" {
		t.Error("valid guest session unexpectedly issued a new cookie")
	}
	if got := countUsers(t, env); got != 1 {
		t.Errorf("duplicate guests created: %d", got)
	}
}

func TestCrossOriginBrowserDoesNotMintGuest(t *testing.T) {
	env := newTestEnv(t)
	env.api.public = func() bool { return true }
	for _, site := range []string{"cross-site", "same-site"} {
		response := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil,
			map[string]string{"Sec-Fetch-Site": site}, "")
		if response.Code != http.StatusForbidden {
			t.Errorf("%s browser response = %d", site, response.Code)
		}
		if cookie := testCookieValue(t, response, authpkg.SessionCookieName); cookie != "" {
			t.Errorf("%s browser received a guest cookie", site)
		}
	}
	if got := countUsers(t, env); got != 0 {
		t.Errorf("cross-origin requests created %d guest accounts", got)
	}
}

func TestPublicModeGuestActionsAndAdminGate(t *testing.T) {
	env := newTestEnv(t)
	env.api.public = func() bool { return true }
	env.handler = newHandler(env.api)
	_, state, token := publicState(t, env, "")
	if token == "" {
		t.Fatal("missing guest cookie")
	}
	seedCrowd(t, env, store.User{ID: state.Me.ID})
	headers := map[string]string{"Origin": testOrigin, "X-CSRF-Token": state.CSRFToken}

	vote := request(t, env.handler, http.MethodPut, "/api/v1/radio/entries/entry1/vote", nil, headers, token)
	if vote.Code != http.StatusOK {
		t.Errorf("guest vote = %d %s", vote.Code, vote.Body.String())
	}
	like := request(t, env.handler, http.MethodPut, "/api/v1/radio/tracks/trk1/like", nil, headers, token)
	if like.Code != http.StatusOK {
		t.Errorf("guest like = %d %s", like.Code, like.Body.String())
	}
	reaction := request(t, env.handler, http.MethodPost, "/api/v1/radio/slots/slot-playing/reactions",
		[]byte(`{"kind":"fire","cueSample":1000}`), headers, token)
	if reaction.Code != http.StatusOK {
		t.Errorf("guest reaction = %d %s", reaction.Code, reaction.Body.String())
	}
	timeRecorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/time", nil, nil, token)
	if timeRecorder.Code != http.StatusOK {
		t.Errorf("guest time = %d", timeRecorder.Code)
	}
	admin := request(t, env.handler, http.MethodGet, "/api/v1/radio/admin/users", nil, nil, token)
	if admin.Code != http.StatusNotFound {
		t.Errorf("guest admin route = %d", admin.Code)
	}
}

func TestPublicModeInvalidAndExpiredCookiesCreateFreshGuest(t *testing.T) {
	env := newTestEnv(t)
	env.api.public = func() bool { return true }
	env.handler = newHandler(env.api)
	_, first, _ := publicState(t, env, "")
	if first.Me.ID == "" {
		t.Fatal("missing first guest")
	}

	invalidRecorder, invalidState, invalidToken := publicState(t, env, "not-a-valid-session")
	if invalidRecorder.Code != http.StatusOK || invalidState.Me.ID == "" {
		t.Fatalf("invalid cookie state = %d %+v", invalidRecorder.Code, invalidState)
	}
	if invalidState.Me.ID == first.Me.ID {
		t.Error("invalid cookie reused the first guest")
	}
	if invalidToken == "" {
		t.Error("fresh guest cookie missing")
	}
	if got := countUsers(t, env); got != 2 {
		t.Errorf("users after invalid cookie = %d", got)
	}

	if _, err := env.store.SQL().Exec(
		"UPDATE sessions SET expires_at_ms = 0 WHERE user_id = ?", invalidState.Me.ID); err != nil {
		t.Fatal(err)
	}
	expiredRecorder, expiredState, expiredToken := publicState(t, env, invalidToken)
	if expiredRecorder.Code != http.StatusOK || expiredState.Me.ID == "" {
		t.Fatalf("expired cookie state = %d", expiredRecorder.Code)
	}
	if expiredState.Me.ID == invalidState.Me.ID {
		t.Error("expired cookie reused the expired guest")
	}
	if expiredToken == "" {
		t.Error("expired-cookie replacement cookie missing")
	}
	if got := countUsers(t, env); got != 3 {
		t.Errorf("users after expired cookie = %d", got)
	}
}

func TestInviteModeStillRequiresSession(t *testing.T) {
	env := newTestEnv(t)
	env.api.public = func() bool { return false }
	env.handler = newHandler(env.api)
	recorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, "")
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("invite-mode state = %d", recorder.Code)
	}
	if got := countUsers(t, env); got != 0 {
		t.Errorf("invite mode created users: %d", got)
	}
}

func countUsers(t *testing.T, env *testEnv) int64 {
	t.Helper()
	count, err := env.store.CountUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return count
}
