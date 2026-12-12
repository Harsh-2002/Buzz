package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const libraryPrefsPath = "/api/v1/preferences/library"

type libraryPrefsResult struct {
	RefreshMinutes  int        `json:"refreshMinutes"`
	Revision        int64      `json:"revision"`
	LastRefreshedAt *time.Time `json:"lastRefreshedAt"`
	NextRefreshAt   *time.Time `json:"nextRefreshAt"`
	Refreshing      bool       `json:"refreshing"`
}

func readLibraryPrefs(t *testing.T, resp *http.Response, data []byte, wantStatus int) libraryPrefsResult {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("library prefs status = %d, want %d: %s", resp.StatusCode, wantStatus, data)
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil || len(keys) != 5 {
		t.Fatalf("keys = %s (%v), want exactly five", data, err)
	}
	var out libraryPrefsResult
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLibraryPreferencesDefaultSaveAndMetadata(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "lib-device-a")

	resp, data := h.do(http.MethodGet, libraryPrefsPath, "", nil)
	got := readLibraryPrefs(t, resp, data, http.StatusOK)
	if got.RefreshMinutes != 15 || got.Revision != 0 {
		t.Fatalf("default = %+v", got)
	}
	// The projection was built at sign-in: its build time and the next
	// scheduled refresh (one interval later) come from the cache.
	if got.LastRefreshedAt == nil || got.NextRefreshAt == nil ||
		!got.NextRefreshAt.Equal(got.LastRefreshedAt.Add(15*time.Minute)) {
		t.Fatalf("metadata = %+v", got)
	}

	resp, data = h.do(http.MethodPut, libraryPrefsPath, h.csrf, map[string]any{"refreshMinutes": 45})
	got = readLibraryPrefs(t, resp, data, http.StatusOK)
	if got.RefreshMinutes != 45 || got.Revision != 1 ||
		!got.NextRefreshAt.Equal(got.LastRefreshedAt.Add(45*time.Minute)) {
		t.Fatalf("after save = %+v", got)
	}

	// Bounds are inclusive at both ends.
	for _, minutes := range []int{1, 1440} {
		resp, data = h.do(http.MethodPut, libraryPrefsPath, h.csrf, map[string]any{"refreshMinutes": minutes})
		if got = readLibraryPrefs(t, resp, data, http.StatusOK); got.RefreshMinutes != minutes {
			t.Fatalf("minutes %d saved as %d", minutes, got.RefreshMinutes)
		}
	}
}

func TestLibraryPreferencesValidationRevisionAndAccess(t *testing.T) {
	h := newHarness(t)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		resp, data := h.do(method, libraryPrefsPath, "", map[string]any{"refreshMinutes": 20})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without session = %d: %s", method, resp.StatusCode, data)
		}
	}
	h.login("Demo A", "fixture-usr-a", "lib-device-a")
	body := map[string]any{"refreshMinutes": 20}
	resp, data := h.do(http.MethodPut, libraryPrefsPath, "", body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF = %d: %s", resp.StatusCode, data)
	}
	wrongOrigin := *h
	wrongOrigin.origin = "https://other.test"
	resp, data = wrongOrigin.do(http.MethodPut, libraryPrefsPath, h.csrf, body)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong Origin = %d: %s", resp.StatusCode, data)
	}

	for _, raw := range []string{
		`{}`, `null`, `[]`, `{"refreshMinutes":0}`, `{"refreshMinutes":-5}`, `{"refreshMinutes":1441}`,
		`{"refreshMinutes":2.5}`, `{"refreshMinutes":1e1}`, `{"refreshMinutes":"15"}`, `{"refreshMinutes":null}`,
		`{"refreshMinutes":true}`, `{"refreshMinutes":9999999999999999999999}`,
		`{"refreshMinutes":15,"extra":1}`, `{"refreshMinutes":15,"revision":-1}`, `{"refreshMinutes":15,"revision":"1"}`,
		`{"refreshMinutes":15,"revision":null}`,
	} {
		req, _ := http.NewRequest(http.MethodPut, h.server.URL+libraryPrefsPath, strings.NewReader(raw))
		req.Header.Set("Origin", h.origin)
		req.Header.Set("X-CSRF-Token", h.csrf)
		req.Header.Set("Content-Type", "application/json")
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", raw, resp.StatusCode)
		}
	}
	resp, data = h.do(http.MethodGet, libraryPrefsPath, "", nil)
	if got := readLibraryPrefs(t, resp, data, http.StatusOK); got.RefreshMinutes != 15 || got.Revision != 0 {
		t.Fatalf("refused writes changed state: %+v", got)
	}

	resp, data = h.do(http.MethodPut, libraryPrefsPath, h.csrf, map[string]any{"refreshMinutes": 30, "revision": 0})
	readLibraryPrefs(t, resp, data, http.StatusOK)
	resp, data = h.do(http.MethodPut, libraryPrefsPath, h.csrf, map[string]any{"refreshMinutes": 60, "revision": 0})
	if resp.StatusCode != http.StatusConflict || errorCode(t, data) != "conflict" {
		t.Fatalf("stale revision = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodGet, libraryPrefsPath, "", nil)
	if got := readLibraryPrefs(t, resp, data, http.StatusOK); got.RefreshMinutes != 30 || got.Revision != 1 {
		t.Fatalf("conflict changed state: %+v", got)
	}
}

func TestLibraryPreferencesAreIsolatedPerAccount(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "lib-device-a")
	h.do(http.MethodPut, libraryPrefsPath, h.csrf, map[string]any{"refreshMinutes": 90})

	other := profilePeer(h)
	other.login("Demo B", "fixture-usr-b", "lib-device-b")
	resp, data := other.do(http.MethodGet, libraryPrefsPath, "", nil)
	if got := readLibraryPrefs(t, resp, data, http.StatusOK); got.RefreshMinutes != 15 || got.Revision != 0 {
		t.Fatalf("other account saw %+v", got)
	}
	// Same account on a second device shares the saved value.
	again := profilePeer(h)
	again.login("Demo A", "fixture-usr-a", "lib-device-c")
	resp, data = again.do(http.MethodGet, libraryPrefsPath, "", nil)
	if got := readLibraryPrefs(t, resp, data, http.StatusOK); got.RefreshMinutes != 90 || got.Revision != 1 {
		t.Fatalf("second device saw %+v", got)
	}
}

func TestRefreshNowIsRateLimitedPerAccount(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "lib-device-a")
	other := profilePeer(h)
	other.login("Demo B", "fixture-usr-b", "lib-device-b")

	resp, data := h.do(http.MethodPost, "/api/v1/library/refresh", "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("refresh without CSRF = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodPost, "/api/v1/library/refresh", h.csrf, nil)
	readLibraryPrefs(t, resp, data, http.StatusAccepted)

	resp, data = h.do(http.MethodPost, "/api/v1/library/refresh", h.csrf, nil)
	if resp.StatusCode != http.StatusTooManyRequests || errorCode(t, data) != "rate_limited" ||
		resp.Header.Get("Retry-After") != "30" {
		t.Fatalf("second refresh = %d (Retry-After %q): %s", resp.StatusCode, resp.Header.Get("Retry-After"), data)
	}

	// Another account has its own allowance.
	resp, data = other.do(http.MethodPost, "/api/v1/library/refresh", other.csrf, nil)
	readLibraryPrefs(t, resp, data, http.StatusAccepted)

	// The refresh finishes and the library stays readable throughout.
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, data = h.do(http.MethodGet, libraryPrefsPath, "", nil)
		if got := readLibraryPrefs(t, resp, data, http.StatusOK); !got.Refreshing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("refresh did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
