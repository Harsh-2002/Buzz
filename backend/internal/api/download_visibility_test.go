package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

// TestReadyDownloadManifestRechecksLiveVisibility proves a cached catalog
// snapshot cannot keep advertising a hidden track or its prepared bytes. The
// track and album manifests re-run the live item check for Ready renditions.
func TestReadyDownloadManifestRechecksLiveVisibility(t *testing.T) {
	fixture := newHarness(t)
	base := fixture.app.FixtureHandler
	var hidden atomic.Bool
	h := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hidden.Load() {
			if r.Method == http.MethodGet && r.URL.Path == "/Items/jf-track-101" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/Items" && r.URL.Query().Get("ids") != "" {
				recorder := httptest.NewRecorder()
				base.ServeHTTP(recorder, r)
				var page jellyfin.ItemsPage
				if recorder.Code == http.StatusOK && json.Unmarshal(recorder.Body.Bytes(), &page) == nil {
					page.Items = slices.DeleteFunc(page.Items, func(item jellyfin.BaseItem) bool {
						return item.ID == "jf-track-101"
					})
					page.TotalRecordCount = len(page.Items)
					_ = json.NewEncoder(w).Encode(page)
					return
				}
			}
		}
		base.ServeHTTP(w, r)
	}))
	h.login("Demo A", "fixture-usr-a", "visibility-device")
	libraryID := catalog.LibraryID("jf-lib-music")
	trackID := catalog.TrackID(libraryID, "jf-track-101")
	albumID := catalog.AlbumID(libraryID, "jf-album-001")

	data := waitDownload(t, h, "/api/v1/downloads/tracks/"+trackID)
	var manifest trackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.do(http.MethodGet, manifest.URL, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("ready file status = %d", resp.StatusCode)
	}

	hidden.Store(true)
	resp, data := h.do(http.MethodGet, "/api/v1/downloads/tracks/"+trackID, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden track manifest status = %d: %s", resp.StatusCode, string(data))
	}
	resp, data = h.do(http.MethodGet, manifest.URL, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden file status = %d: %s", resp.StatusCode, string(data))
	}

	hidden.Store(false)
	data = waitDownload(t, h, "/api/v1/downloads/albums/"+albumID)
	var album albumManifest
	if err := json.Unmarshal(data, &album); err != nil {
		t.Fatal(err)
	}
	if album.State != "complete" {
		t.Fatalf("album state = %q", album.State)
	}

	hidden.Store(true)
	resp, data = h.do(http.MethodGet, "/api/v1/downloads/albums/"+albumID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hidden album track status = %d: %s", resp.StatusCode, string(data))
	}
	if err := json.Unmarshal(data, &album); err != nil {
		t.Fatal(err)
	}
	if album.State != "partial" {
		t.Fatalf("album state with hidden track = %q", album.State)
	}
	found := false
	for _, row := range album.Missing {
		if row.TrackID == trackID {
			found = true
		}
	}
	if !found {
		t.Fatalf("hidden track missing from album manifest: %+v", album.Missing)
	}
	for _, row := range album.Tracks {
		if row.TrackID == trackID {
			t.Fatal("hidden track remained downloadable in the album manifest")
		}
	}
}

func TestDownloadRangeContinuationUsesBoundedAuthCache(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "auth-cache-device")
	data := waitDownload(t, h, "/api/v1/downloads/tracks/trk-101")
	var manifest trackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	count := func(suffix string) int {
		n := 0
		for _, record := range h.app.FixtureHandler.Requests() {
			if record.Path == suffix {
				n++
			}
		}
		return n
	}
	get := func(h *harness, byteRange, ifRange string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, h.server.URL+manifest.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		if ifRange != "" {
			req.Header.Set("If-Range", ifRange)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}

	views, items := count("/UserViews"), count("/Items/jf-track-101")
	resp := get(h, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("full download status = %d", resp.StatusCode)
	}
	if count("/UserViews")-views != 1 || count("/Items/jf-track-101")-items != 1 {
		t.Fatalf("first part checks = %d UserViews, %d items",
			count("/UserViews")-views, count("/Items/jf-track-101")-items)
	}

	// A range starting at zero is still the first part and stays strict.
	views, items = count("/UserViews"), count("/Items/jf-track-101")
	resp = get(h, "bytes=0-9", "")
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("first range status = %d", resp.StatusCode)
	}
	if count("/UserViews")-views != 1 || count("/Items/jf-track-101")-items != 1 {
		t.Fatalf("first range checks = %d UserViews, %d items",
			count("/UserViews")-views, count("/Items/jf-track-101")-items)
	}

	// A later part reuses the short-lived visibility check.
	views, items = count("/UserViews"), count("/Items/jf-track-101")
	resp = get(h, "bytes=10-19", manifest.ETag)
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("continuation status = %d", resp.StatusCode)
	}
	if count("/UserViews")-views != 0 || count("/Items/jf-track-101")-items != 0 {
		t.Fatalf("continuation repeated checks = %d UserViews, %d items",
			count("/UserViews")-views, count("/Items/jf-track-101")-items)
	}

	// The cache is per session; a different account session must revalidate.
	peer := otherPartyBrowser(h)
	peer.login("Demo B", "fixture-usr-b", "auth-cache-peer")
	peerManifest := manifest
	views, items = count("/UserViews"), count("/Items/jf-track-101")
	// Use the peer's client but the same artifact URL.
	req, err := http.NewRequest(http.MethodGet, peer.server.URL+peerManifest.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=10-19")
	req.Header.Set("If-Range", peerManifest.ETag)
	peerResp, err := peer.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, peerResp.Body)
	peerResp.Body.Close()
	if peerResp.StatusCode != http.StatusPartialContent {
		t.Fatalf("peer continuation status = %d", peerResp.StatusCode)
	}
	if count("/UserViews")-views == 0 || count("/Items/jf-track-101")-items == 0 {
		t.Fatalf("peer reused another session's cache: %d UserViews, %d items",
			count("/UserViews")-views, count("/Items/jf-track-101")-items)
	}
}

func TestDownloadManifestRejectsCrossSiteFetch(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "fetch-site-device")
	request := func(site string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, h.server.URL+"/api/v1/downloads/tracks/trk-101", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Sec-Fetch-Site", site)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp
	}
	if resp := request("cross-site"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site manifest status = %d, want 403", resp.StatusCode)
	}
	for _, site := range []string{"same-origin", "same-site", "none"} {
		if resp := request(site); resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s manifest status = %d", site, resp.StatusCode)
		}
	}
}
