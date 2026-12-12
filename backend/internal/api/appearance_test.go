package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"testing"
)

const appearancePath = "/api/v1/preferences/appearance"

type appearancePair struct {
	Day     string `json:"day"`
	Night   string `json:"night"`
	Mode    string `json:"mode"`
	ModeSet bool   `json:"modeSet"`
}

func checkAppearance(t *testing.T, resp *http.Response, data []byte, want appearancePair) {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("appearance status = %d: %s", resp.StatusCode, data)
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	var got appearancePair
	if err := json.Unmarshal(data, &got); err != nil || got != want {
		t.Fatalf("appearance = %+v, want %+v (decode error: %v)", got, want, err)
	}
}

func TestAppearancePreferencesAcrossDevicesAndAccounts(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "appearance-device-a")
	resp, data := h.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"mono", "mono", "system", false})

	resp, data = h.do(http.MethodPut, appearancePath, h.csrf, map[string]string{"day": "ocean"})
	checkAppearance(t, resp, data, appearancePair{"ocean", "mono", "system", false})

	peer := *h
	peerClient := *h.client
	peerClient.Jar, _ = cookiejar.New(nil)
	peer.client = &peerClient
	peer.login("Demo A", "fixture-usr-a", "appearance-device-b")
	resp, data = peer.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"ocean", "mono", "system", false})
	resp, data = peer.do(http.MethodPut, appearancePath, peer.csrf, map[string]string{"night": "lilac"})
	checkAppearance(t, resp, data, appearancePair{"ocean", "lilac", "system", false})

	t.Run("concurrent writes", func(t *testing.T) {
		t.Run("day", func(t *testing.T) {
			t.Parallel()
			device := *h
			device.t = t
			resp, data := device.do(http.MethodPut, appearancePath, device.csrf, map[string]string{"day": "mono"})
			var pair appearancePair
			if err := json.Unmarshal(data, &pair); resp.StatusCode != http.StatusOK || err != nil || pair.Day != "mono" {
				t.Fatalf("day update = %d: %s", resp.StatusCode, data)
			}
		})
		t.Run("night", func(t *testing.T) {
			t.Parallel()
			device := peer
			device.t = t
			resp, data := device.do(http.MethodPut, appearancePath, device.csrf, map[string]string{"night": "ocean"})
			var pair appearancePair
			if err := json.Unmarshal(data, &pair); resp.StatusCode != http.StatusOK || err != nil || pair.Night != "ocean" {
				t.Fatalf("night update = %d: %s", resp.StatusCode, data)
			}
		})
	})
	resp, data = h.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"mono", "ocean", "system", false})

	// The theme mode is account state too: an explicit choice syncs across
	// devices, a palette-only write keeps it, and the palettes are untouched.
	resp, data = peer.do(http.MethodPut, appearancePath, peer.csrf, map[string]string{"mode": "dark"})
	checkAppearance(t, resp, data, appearancePair{"mono", "ocean", "dark", true})
	resp, data = h.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"mono", "ocean", "dark", true})
	resp, data = h.do(http.MethodPut, appearancePath, h.csrf, map[string]string{"day": "classic"})
	checkAppearance(t, resp, data, appearancePair{"classic", "ocean", "dark", true})
	resp, data = peer.do(http.MethodPut, appearancePath, peer.csrf, map[string]string{"mode": "system"})
	checkAppearance(t, resp, data, appearancePair{"classic", "ocean", "system", true})

	peer.login("Demo B", "fixture-usr-b", "appearance-device-b")
	resp, data = peer.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"mono", "mono", "system", false})
	resp, data = peer.do(http.MethodPut, appearancePath, peer.csrf, map[string]string{"day": "lilac", "night": "mono"})
	checkAppearance(t, resp, data, appearancePair{"lilac", "mono", "system", false})
	resp, data = peer.do(http.MethodPut, appearancePath, peer.csrf, map[string]string{"mode": "light"})
	checkAppearance(t, resp, data, appearancePair{"lilac", "mono", "light", true})
	resp, data = h.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"classic", "ocean", "system", true})
}

func TestAppearancePreferencesRejectInvalidOrUnauthorizedWrites(t *testing.T) {
	h := newHarness(t)
	body := map[string]string{"day": "ocean"}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		resp, data := h.do(method, appearancePath, "", nil)
		if resp.StatusCode != http.StatusUnauthorized || errorCode(t, data) != "unauthenticated" {
			t.Fatalf("%s without session = %d: %s", method, resp.StatusCode, data)
		}
	}

	h.login("Demo A", "fixture-usr-a", "appearance-device")
	resp, data := h.do(http.MethodPut, appearancePath, "", body)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("missing CSRF = %d: %s", resp.StatusCode, data)
	}
	wrongOrigin := *h
	wrongOrigin.origin = "https://other.test"
	resp, data = wrongOrigin.do(http.MethodPut, appearancePath, h.csrf, body)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("wrong Origin = %d: %s", resp.StatusCode, data)
	}

	for _, body := range []string{
		`{}`, `null`, `[]`, `{"day":42}`, `{"day":""}`,
		`{"day":"mono","night":null}`, `{"day":"mono","night":"invalid"}`,
		`{"mode":"auto"}`, `{"mode":""}`, `{"mode":42}`, `{"mode":null}`,
		`{"mode":"dark","modeSet":true}`, `{"day":"mono","extra":"dark"}`,
	} {
		resp, data := h.do(http.MethodPut, appearancePath, h.csrf, json.RawMessage(body))
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_request" {
			t.Errorf("PUT %s = %d: %s", body, resp.StatusCode, data)
		}
	}
	resp, data = h.do(http.MethodGet, appearancePath, "", nil)
	checkAppearance(t, resp, data, appearancePair{"mono", "mono", "system", false})
}
