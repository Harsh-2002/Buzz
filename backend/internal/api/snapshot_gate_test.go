package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

// userViewsGate lets a test revoke the music library for an account while the
// app session and Jellyfin token remain valid.
type userViewsGate struct {
	base       http.Handler
	revoked    atomic.Bool
	itemHidden atomic.Bool
}

func (g *userViewsGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/UserViews" && g.revoked.Load() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"Items":[],"TotalRecordCount":0,"StartIndex":0}`)
		return
	}
	if g.itemHidden.Load() && strings.HasPrefix(r.URL.Path, "/Items/") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	g.base.ServeHTTP(w, r)
}

func newUserViewsGateHarness(t *testing.T) (*harness, *userViewsGate) {
	t.Helper()
	base := newHarness(t)
	gate := &userViewsGate{base: base.app.FixtureHandler}
	upstream := httptest.NewServer(gate)
	t.Cleanup(upstream.Close)
	service, err := app.New(config.Config{
		DataDir:      t.TempDir(),
		JellyfinURL:  upstream.URL,
		PublicOrigin: testOrigin,
	})
	if err != nil {
		t.Fatalf("app.New gate harness: %v", err)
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
	return h, gate
}

func reportedFavorite(t *testing.T, h *harness, trackID string) bool {
	t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/tracks/"+trackID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("track %s = %d: %s", trackID, resp.StatusCode, string(data))
	}
	var track struct {
		Favorite bool `json:"favorite"`
	}
	if err := json.Unmarshal(data, &track); err != nil {
		t.Fatal(err)
	}
	return track.Favorite
}

func TestStaleCatalogCannotMutateOrStartMediaAfterLibraryRevoked(t *testing.T) {
	h, gate := newUserViewsGateHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-gate")
	trackID := projectedTrackID(t, h, "Glass Meridian")

	// The catalog is warm and a stale read is still allowed, which is the
	// reason mutations and media starts need their own live gate.
	gate.revoked.Store(true)
	if resp, data := h.do(http.MethodGet, "/api/v1/tracks?limit=1", "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("stale read = %d: %s", resp.StatusCode, string(data))
	}

	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{
		"trackId": trackID,
	})
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("playback start after revocation = %d %q: %s", resp.StatusCode, errorCode(t, data), string(data))
	}

	// Restore visibility, rebuild, then test a favorite mutation and a
	// download manifest against the same stale-cache setup.
	gate.revoked.Store(false)
	h.warmProjection()
	gate.revoked.Store(true)

	resp, data = h.do(http.MethodPut, "/api/v1/tracks/trk-103/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("favorite after revocation = %d %q: %s", resp.StatusCode, errorCode(t, data), string(data))
	}

	gate.revoked.Store(false)
	h.warmProjection()
	gate.revoked.Store(true)

	resp, data = h.do(http.MethodGet, "/api/v1/downloads/tracks/"+trackID, "", nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("download after revocation = %d %q: %s", resp.StatusCode, errorCode(t, data), string(data))
	}

	// The denial dropped the cached projection, so a later read cannot keep
	// serving the revoked library from memory.
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, data = h.do(http.MethodGet, "/api/v1/tracks?limit=1", "", nil)
		if resp.StatusCode != http.StatusServiceUnavailable || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-revocation read = %d: %s", resp.StatusCode, string(data))
	}
	var after struct {
		Items   []json.RawMessage `json:"items"`
		Library json.RawMessage   `json:"library"`
	}
	if err := json.Unmarshal(data, &after); err != nil {
		t.Fatalf("post-revocation read JSON: %v (%s)", err, string(data))
	}
	if len(after.Items) != 0 || (len(after.Library) > 0 && string(after.Library) != "null") {
		t.Fatalf("revoked catalog survived in memory: %s", string(data))
	}
}

func TestFavoriteStillWorksWhileLibraryVisible(t *testing.T) {
	h, gate := newUserViewsGateHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-favorite-gate")
	if gate.revoked.Load() {
		t.Fatal("gate should start visible")
	}
	trackID := projectedTrackID(t, h, "Low Tide Letters")
	if reportedFavorite(t, h, trackID) {
		t.Fatal("fixture track started favorited")
	}
	resp, data := h.do(http.MethodPut, "/api/v1/tracks/"+trackID+"/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("favorite = %d: %s", resp.StatusCode, string(data))
	}
	if !reportedFavorite(t, h, trackID) {
		t.Fatal("favorite mutation did not persist in the projection")
	}
}

func TestDownloadFileRechecksItemVisibility(t *testing.T) {
	h, gate := newUserViewsGateHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-download-item-gate")
	trackID := projectedTrackID(t, h, "Glass Meridian")

	data := waitDownload(t, h, "/api/v1/downloads/tracks/"+trackID)
	var manifest trackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.URL == "" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if resp, body := h.do(http.MethodGet, manifest.URL, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("visible download = %d: %s", resp.StatusCode, string(body))
	}

	gate.itemHidden.Store(true)
	resp, body := h.do(http.MethodGet, manifest.URL, "", nil)
	if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "item_forbidden" {
		t.Fatalf("hidden item download = %d %q: %s", resp.StatusCode, errorCode(t, body), string(body))
	}
}
