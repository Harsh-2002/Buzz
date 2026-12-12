package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

const profilePath = "/api/v1/preferences/profile"

type profileResult struct {
	DisplayName *string `json:"displayName"`
	Revision    int64   `json:"revision"`
}

func readProfile(t *testing.T, resp *http.Response, data []byte) profileResult {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("profile status = %d: %s", resp.StatusCode, data)
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil || len(keys) != 2 {
		t.Fatalf("profile keys = %s (%v), want exactly displayName and revision", data, err)
	}
	var out profileResult
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantProfile(t *testing.T, got profileResult, name string, hasName bool, revision int64) {
	t.Helper()
	if (got.DisplayName != nil) != hasName || (hasName && *got.DisplayName != name) || got.Revision != revision {
		shown := "null"
		if got.DisplayName != nil {
			shown = *got.DisplayName
		}
		t.Fatalf("profile = {%s, %d}, want {%s (set=%v), %d}", shown, got.Revision, name, hasName, revision)
	}
}

func TestProfileNameDefaultsSaveAndClear(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "profile-device-a")

	resp, data := h.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "", false, 0)

	resp, data = h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "  Harsh   K  "})
	wantProfile(t, readProfile(t, resp, data), "Harsh K", true, 1)

	// The Jellyfin name stays the sign-in identity.
	_, state := h.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if !strings.Contains(string(state), `"Demo A"`) || strings.Contains(string(state), "Harsh") {
		t.Fatalf("auth state must keep the Jellyfin name and not carry the display name: %s", state)
	}

	for i, body := range []string{`{"displayName":null}`, `{"displayName":""}`, `{"displayName":" \u00a0 "}`} {
		h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "Name"})
		resp, data = h.do(http.MethodPut, profilePath, h.csrf, json.RawMessage(body))
		got := readProfile(t, resp, data)
		if got.DisplayName != nil {
			t.Fatalf("%s did not clear: %s", body, data)
		}
		if got.Revision != int64(3+2*i) {
			t.Fatalf("clear %s revision = %d", body, got.Revision)
		}
	}
	resp, data = h.do(http.MethodGet, profilePath, "", nil)
	if got := readProfile(t, resp, data); got.DisplayName != nil || got.Revision != 7 {
		t.Fatalf("after clear: %s", data)
	}
}

func TestProfileNamePersistsAcrossDevicesAndIsolatedBetweenAccounts(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "profile-device-a")
	h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "Álvaro 🎧"})

	peer := profilePeer(h)
	peer.login("Demo A", "fixture-usr-a", "profile-device-b")
	resp, data := peer.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "Álvaro 🎧", true, 1)

	other := profilePeer(h)
	other.login("Demo B", "fixture-usr-b", "profile-device-c")
	resp, data = other.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "", false, 0)
	other.do(http.MethodPut, profilePath, other.csrf, map[string]any{"displayName": "Bee"})
	resp, data = h.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "Álvaro 🎧", true, 1)
	resp, data = other.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "Bee", true, 1)

	// Signing out leaves the preference stored, as it does for appearance.
	h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil)
	again := profilePeer(h)
	again.login("Demo A", "fixture-usr-a", "profile-device-d")
	resp, data = again.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "Álvaro 🎧", true, 1)
}

func TestProfileNameRevisionConflict(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "profile-device-a")
	resp, data := h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "One", "revision": 0})
	wantProfile(t, readProfile(t, resp, data), "One", true, 1)

	// A stale revision changes nothing and returns 409 conflict.
	for _, body := range []map[string]any{
		{"displayName": "Stale", "revision": 0},
		{"displayName": nil, "revision": 7},
	} {
		resp, data = h.do(http.MethodPut, profilePath, h.csrf, body)
		if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "conflict" {
			t.Fatalf("stale write %v = %d: %s", body, resp.StatusCode, data)
		}
	}
	resp, data = h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "Two", "revision": 1})
	wantProfile(t, readProfile(t, resp, data), "Two", true, 2)
	// Omitting revision is last write wins.
	resp, data = h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": "Three"})
	wantProfile(t, readProfile(t, resp, data), "Three", true, 3)

	// Another account's revision is independent.
	other := profilePeer(h)
	other.login("Demo B", "fixture-usr-b", "profile-device-b")
	resp, data = other.do(http.MethodPut, profilePath, other.csrf, map[string]any{"displayName": "Bee", "revision": 0})
	wantProfile(t, readProfile(t, resp, data), "Bee", true, 1)

	// Two racing writers holding the same revision: exactly one wins.
	race := make(chan int, 2)
	for _, name := range []string{"Racer A", "Racer B"} {
		go func() {
			resp, _ := h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": name, "revision": 3})
			race <- resp.StatusCode
		}()
	}
	codes := []int{<-race, <-race}
	if !(codes[0] == 200 && codes[1] == 409 || codes[0] == 409 && codes[1] == 200) {
		t.Fatalf("racing writes = %v, want one 200 and one 409", codes)
	}
}

func TestProfileNameRejectsUnauthorizedAndInvalidWrites(t *testing.T) {
	h := newHarness(t)
	body := map[string]any{"displayName": "Sam"}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		resp, data := h.do(method, profilePath, "", body)
		if resp.StatusCode != http.StatusUnauthorized || errorCode(t, data) != "unauthenticated" {
			t.Fatalf("%s without session = %d: %s", method, resp.StatusCode, data)
		}
	}
	h.login("Demo A", "fixture-usr-a", "profile-device")
	resp, data := h.do(http.MethodPut, profilePath, "", body)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("missing CSRF = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodPut, profilePath, "wrong-token", body)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("wrong CSRF = %d: %s", resp.StatusCode, data)
	}
	wrongOrigin := *h
	wrongOrigin.origin = "https://other.test"
	resp, data = wrongOrigin.do(http.MethodPut, profilePath, h.csrf, body)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("wrong Origin = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodDelete, profilePath, h.csrf, nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE = %d: %s", resp.StatusCode, data)
	}

	invalidRequest := []string{
		`{}`, `null`, `[]`, `"x"`, `7`, `{`, ``, `{"displayName":42}`, `{"displayName":true}`, `{"displayName":["x"]}`,
		`{"displayName":{"a":1}}`, `{"name":"Sam"}`, `{"displayName":"Sam","extra":1}`,
		`{"displayName":"Sam","revision":-1}`, `{"displayName":"Sam","revision":"1"}`, `{"displayName":"Sam","revision":1.5}`,
		`{"displayName":"Sam","revision":null}`,
	}
	for _, raw := range invalidRequest {
		resp, data := rawProfilePut(h, raw)
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Errorf("PUT %s = %d: %s", raw, resp.StatusCode, data)
		}
	}
	long := strings.Repeat("é", 41)
	invalidName := []string{
		long, strings.Repeat("😀", 41),
		"Sam\u0000", "Sam\t2", "Sam\n2", "Sam\u0085", "Sam\u007f", // controls
		"\u202eSam", "Sam\u200b", "Sam\u200d", "Sam\u2066", "Sam\u200e", "\ufeffSam", "Sam\u00ad", "Sam\u2060", // format and bidi
		"Sam\u2028", "Sam\u2029", // separators
		"\u3164", "Sa\u3164m", "\u2800", "Sa\u2800", "Sa\u034fm", "Sa\u115fm", "Sa\u17b4m", "Sa\uffa0m", // blank glyphs
		"Sa\ufe00m", "Sam\U000e0101", // variation selectors other than the emoji pair
		"Sa\ue000m", "Sa\U000f0000m", "Sa͸m", // private use, unassigned
		"́Sam", "Sam ́", "Za" + strings.Repeat("ͅ", 4), // marks without a base or too many
	}
	for _, name := range invalidName {
		resp, data := h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": name})
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_name" {
			t.Errorf("PUT %q = %d: %s", name, resp.StatusCode, data)
			continue
		}
		var envelope struct {
			Error struct{ Field string }
		}
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Error.Field != "displayName" {
			t.Errorf("PUT %q error field = %q: %s", name, envelope.Error.Field, data)
		}
	}
	resp, data = rawProfilePut(h, `{"displayName":"`+strings.Repeat("a", 16*1024+1)+`"}`)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize body = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodGet, profilePath, "", nil)
	wantProfile(t, readProfile(t, resp, data), "", false, 0)
}

func TestProfileNameAcceptsOrdinaryNames(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "profile-device")
	for want, input := range map[string]string{
		"Sam":                         "Sam",
		"José Pérez":                 "José  Pérez", // decomposed é is stored composed
		"Amélie":                      "Amélie",
		"李小龍":                         "李小龍",
		"김 철수":                        "김\u3000철수", // ideographic space becomes U+0020
		"Zoë ❤\ufe0f":                 "Zoë ❤\ufe0f",
		"👩🏽 Dev":                      "👩🏽 Dev",
		"ไทย กรุงเทพ":                 "ไทย กรุงเทพ",
		strings.Repeat("é", 40):       strings.Repeat("é", 40),
		"a@b.example ·o'neil-smith_1": "  a@b.example ·o'neil-smith_1 ",
	} {
		resp, data := h.do(http.MethodPut, profilePath, h.csrf, map[string]any{"displayName": input})
		got := readProfile(t, resp, data)
		if got.DisplayName == nil || *got.DisplayName != norm.NFC.String(want) {
			t.Errorf("PUT %q stored %v, want %q", input, got.DisplayName, want)
		}
	}
}

// profilePeer is a second device on the same app: its own cookie jar and
// session, the same data directory.
func profilePeer(h *harness) *harness {
	peer := *h
	client := *h.client
	client.Jar, _ = cookiejar.New(nil)
	peer.client = &client
	peer.csrf = ""
	return &peer
}

// rawProfilePut sends an exact request body, including malformed JSON.
func rawProfilePut(h *harness, body string) (*http.Response, []byte) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodPut, h.server.URL+profilePath, strings.NewReader(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Origin", h.origin)
	req.Header.Set("X-CSRF-Token", h.csrf)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp, data
}
