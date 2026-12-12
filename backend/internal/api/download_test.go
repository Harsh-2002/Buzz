package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// newFormatHarness copies the canonical seed into a temporary file with the
// requested track playback overrides. It keeps the shared seed untouched while
// exercising formats the production library actually contains.
func newFormatHarness(t *testing.T, overrides map[string]map[string]any) *harness {
	t.Helper()
	raw, err := os.ReadFile(seedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	tracks, _ := root["tracks"].([]any)
	for _, entry := range tracks {
		track, _ := entry.(map[string]any)
		id, _ := track["id"].(string)
		playback := overrides[id]
		if playback == nil {
			continue
		}
		current, _ := track["playback"].(map[string]any)
		for key, value := range playback {
			current[key] = value
		}
		track["playback"] = current
	}
	path := filepath.Join(t.TempDir(), "library.json")
	data, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	service, err := app.New(config.Config{
		DataDir:      t.TempDir(),
		Fixtures:     true,
		FixtureSeed:  path,
		PublicOrigin: testOrigin,
	})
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

func downloadFormatQuery(tokens ...string) string {
	query := make(url.Values)
	for _, token := range tokens {
		query.Add("audioFormats", token)
	}
	return "?" + query.Encode()
}

type trackManifest struct {
	State       string `json:"state"`
	TrackID     string `json:"trackId"`
	RenditionID string `json:"renditionId"`
	Title       string `json:"title"`
	AlbumID     string `json:"albumId"`
	Disc        int    `json:"disc"`
	No          int    `json:"no"`
	DurationMs  int64  `json:"durationMs"`
	Art         *struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		URL     string `json:"url"`
	} `json:"art"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	ETag        string `json:"etag"`
	ContentType string `json:"contentType"`
	URL         string `json:"url"`
}

type albumManifest struct {
	State   string `json:"state"`
	AlbumID string `json:"albumId"`
	Title   string `json:"title"`
	Year    int    `json:"year"`
	Tracks  []struct {
		TrackID     string `json:"trackId"`
		RenditionID string `json:"renditionId"`
		Disc        int    `json:"disc"`
		No          int    `json:"no"`
		Title       string `json:"title"`
		Bytes       int64  `json:"bytes"`
		SHA256      string `json:"sha256"`
		ETag        string `json:"etag"`
		ContentType string `json:"contentType"`
		URL         string `json:"url"`
	} `json:"tracks"`
	Missing []struct {
		TrackID string `json:"trackId"`
		Disc    int    `json:"disc"`
		No      int    `json:"no"`
		Title   string `json:"title"`
		Reason  string `json:"reason"`
	} `json:"missing"`
}

func waitDownload(t *testing.T, h *harness, path string) []byte {
	t.Helper()
	for i := 0; i < 300; i++ {
		resp, data := h.do(http.MethodGet, path, "", nil)
		switch resp.StatusCode {
		case http.StatusOK:
			return data
		case http.StatusAccepted:
			var preparing struct {
				State string `json:"state"`
			}
			if err := json.Unmarshal(data, &preparing); err != nil || preparing.State != "preparing" {
				t.Fatalf("202 body = %s", string(data))
			}
			time.Sleep(10 * time.Millisecond)
		default:
			t.Fatalf("%s status = %d: %s", path, resp.StatusCode, string(data))
		}
	}
	t.Fatalf("%s did not become ready", path)
	return nil
}

func TestTrackDownloadManifestAndRange(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/downloads/tracks/trk-101", "", nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("first manifest = %d, want 202: %s", resp.StatusCode, string(data))
	}
	var preparing struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(data, &preparing); err != nil || preparing.State != "preparing" {
		t.Fatalf("202 body = %s", string(data))
	}
	data = waitDownload(t, h, "/api/v1/downloads/tracks/trk-101")
	var manifest trackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.State != "ready" || manifest.TrackID != "trk-101" || manifest.RenditionID == "" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.ContentType != "audio/mpeg" || manifest.Bytes <= 0 || len(manifest.SHA256) != 64 || manifest.ETag == "" {
		t.Fatalf("digest fields = %+v", manifest)
	}
	if manifest.Art == nil || manifest.Art.ID != "alb-1" || manifest.Art.Version != "tag-alb-1" {
		t.Fatalf("art = %+v", manifest.Art)
	}
	if manifest.Disc != 1 || manifest.No != 1 || manifest.AlbumID != "alb-1" {
		t.Fatalf("order fields = %+v", manifest)
	}

	req, _ := http.NewRequest(http.MethodGet, h.server.URL+manifest.URL, nil)
	req.Header.Set("Range", "bytes=0-99")
	stream, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 100)
	n, _ := io.ReadFull(stream.Body, body)
	stream.Body.Close()
	if stream.StatusCode != http.StatusPartialContent || n != 100 {
		t.Fatalf("file range status=%d bytes=%d", stream.StatusCode, n)
	}
	if got := stream.Header.Get("Content-Range"); !strings.HasPrefix(got, "bytes 0-99/") {
		t.Fatalf("Content-Range = %q", got)
	}
	if stream.Header.Get("X-Music-SHA256") != manifest.SHA256 || stream.Header.Get("ETag") != manifest.ETag {
		t.Fatalf("file digest headers = %v", stream.Header)
	}

	head, headBody := h.do(http.MethodHead, manifest.URL, "", nil)
	if head.StatusCode != http.StatusOK || len(headBody) != 0 || head.Header.Get("Content-Length") != strconv.FormatInt(manifest.Bytes, 10) {
		t.Fatalf("HEAD download = %d %d %q", head.StatusCode, len(headBody), head.Header.Get("Content-Length"))
	}

	req, _ = http.NewRequest(http.MethodGet, h.server.URL+manifest.URL, nil)
	req.Header.Set("Range", "bytes=0-9")
	req.Header.Set("If-Range", `"stale"`)
	full, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, full.Body)
	full.Body.Close()
	if full.StatusCode != http.StatusOK {
		t.Fatalf("If-Range mismatch status = %d", full.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, h.server.URL+manifest.URL, nil)
	req.Header.Set("Range", "bytes=0-9")
	req.Header.Set("If-Range", manifest.ETag)
	matching, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	matching.Body.Close()
	if matching.StatusCode != http.StatusPartialContent {
		t.Fatalf("If-Range match status = %d", matching.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodGet, h.server.URL+manifest.URL, nil)
	req.Header.Set("Range", "bytes="+strconv.FormatInt(manifest.Bytes+10, 10)+"-")
	bad, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	badBody, _ := io.ReadAll(bad.Body)
	bad.Body.Close()
	if bad.StatusCode != http.StatusRequestedRangeNotSatisfiable || len(badBody) != 0 {
		t.Fatalf("416 status=%d bytes=%d", bad.StatusCode, len(badBody))
	}
	if got := bad.Header.Get("Content-Range"); got != "bytes */"+strconv.FormatInt(manifest.Bytes, 10) {
		t.Fatalf("416 Content-Range = %q", got)
	}

	// A rendition still preparing returns 409 with a retry hint.
	preparingID := "rnd_preparing_test"
	if err := h.app.Store.BeginRendition(context.Background(), store.RenditionInput{
		ID: preparingID, TrackID: "trk-101", SourceID: "jf-source-101",
		SourceValidator: "preparing", Profile: download.Profile,
	}); err != nil {
		t.Fatal(err)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/downloads/renditions/"+preparingID+"/file", "", nil)
	if resp.StatusCode != http.StatusConflict || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("preparing file status=%d retry=%q body=%s", resp.StatusCode, resp.Header.Get("Retry-After"), string(data))
	}
	if err := json.Unmarshal(data, &preparing); err != nil || preparing.State == "" {
		// The error envelope has no state; just prove it is JSON.
		if !strings.Contains(string(data), "rendition_preparing") {
			t.Fatalf("409 body = %s", string(data))
		}
	}

	// A stale rendition (old source validator) is rejected without touching the
	// current artifact.
	current, err := h.app.Downloads.Get(context.Background(), manifest.RenditionID)
	if err != nil {
		t.Fatal(err)
	}
	staleID := download.RenditionID("trk-101", current.SourceID, "old-validator")
	if err := h.app.Store.BeginRendition(context.Background(), store.RenditionInput{
		ID: staleID, TrackID: "trk-101", SourceID: current.SourceID,
		SourceValidator: "old-validator", Profile: download.Profile,
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.app.Store.MarkRenditionReady(context.Background(), staleID, current.ContentType,
		current.Bytes, current.SHA256, current.ETag, current.Path); err != nil {
		t.Fatal(err)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/downloads/renditions/"+staleID+"/file", "", nil)
	if resp.StatusCode != http.StatusGone || !strings.Contains(string(data), "track_unavailable") {
		t.Fatalf("stale rendition status=%d body=%s", resp.StatusCode, string(data))
	}
}

func TestAlbumManifestPartialOrderAndVisibility(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/downloads/albums/alb-6", "", nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("album manifest start = %d, want 202: %s", resp.StatusCode, string(data))
	}
	data = waitDownload(t, h, "/api/v1/downloads/albums/alb-6")
	var album albumManifest
	if err := json.Unmarshal(data, &album); err != nil {
		t.Fatal(err)
	}
	if album.State != "partial" || album.AlbumID != "alb-6" || album.Year != 2025 {
		t.Fatalf("album = %+v", album)
	}
	if len(album.Tracks) != 3 || len(album.Missing) != 1 || album.Missing[0].TrackID != "trk-124" || album.Missing[0].Reason != "unavailable" {
		t.Fatalf("partial manifest = %+v", album)
	}
	want := []string{"trk-121", "trk-122", "trk-123"}
	for i, row := range album.Tracks {
		if row.TrackID != want[i] {
			t.Fatalf("track order = %v", []string{album.Tracks[0].TrackID, album.Tracks[1].TrackID, album.Tracks[2].TrackID})
		}
	}
	if album.Tracks[1].Disc != 2 || album.Tracks[2].Disc != 2 ||
		album.Tracks[1].No != 1 || album.Tracks[2].No != 1 {
		t.Fatalf("duplicate positions were lost: %+v", album.Tracks)
	}

	resp, _ = h.do(http.MethodGet, "/api/v1/downloads/tracks/trk-124", "", nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("gated track status = %d, want 415", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/downloads/albums/does-not-exist", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown album status = %d, want 404", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/downloads/renditions/rnd_missing/file", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown rendition status = %d, want 404", resp.StatusCode)
	}

	// User B shares the same store/artifacts but has a different visibility
	// projection.
	jar, _ := cookiejar.New(nil)
	bClient := &http.Client{Transport: h.client.Transport, Jar: jar}
	b := &harness{t: t, app: h.app, server: h.server, client: bClient, origin: h.origin}
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, _ = b.do(http.MethodGet, "/api/v1/downloads/albums/alb-6", "", nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		t.Fatalf("user B canonical partial album status = %d", resp.StatusCode)
	}
	bData := waitDownload(t, b, "/api/v1/downloads/albums/alb-6")
	var bAlbum albumManifest
	if err := json.Unmarshal(bData, &bAlbum); err != nil {
		t.Fatal(err)
	}
	for _, row := range bAlbum.Tracks {
		if row.TrackID == "trk-121" {
			t.Fatal("hidden track appeared in user B manifest")
		}
	}
	resp, _ = b.do(http.MethodGet, "/api/v1/downloads/albums/alb-5", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden album status = %d, want 404", resp.StatusCode)
	}

	// Prepare a track user B cannot see and verify the file route still
	// enforces visibility on the shared artifact.
	aData := waitDownload(t, h, "/api/v1/downloads/tracks/trk-117")
	var hidden trackManifest
	if err := json.Unmarshal(aData, &hidden); err != nil {
		t.Fatal(err)
	}
	resp, _ = b.do(http.MethodGet, hidden.URL, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("user B hidden rendition status = %d, want 404", resp.StatusCode)
	}
	resp, _ = b.do(http.MethodGet, "/api/v1/downloads/tracks/trk-117", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("user B hidden track manifest status = %d, want 404", resp.StatusCode)
	}
}

func TestOriginalAndConvertedDownloadsAcrossFormats(t *testing.T) {
	h := newFormatHarness(t, map[string]map[string]any{
		"trk-105": {"container": "ogg", "codec": "opus", "supported": true},
		"trk-107": {"container": "wav", "codec": "pcm_s16le", "supported": true},
		"trk-108": {"container": "m4a", "codec": "alac", "supported": true},
		"trk-124": {"container": "m4a", "codec": "alac", "supported": true},
	})
	h.login("Demo A", "fixture-usr-a", "device-formats")

	// An Opus original is served byte-for-byte with its own content type.
	opusPath := "/api/v1/downloads/tracks/trk-105" + downloadFormatQuery("opus-ogg", "mp3")
	data := waitDownload(t, h, opusPath)
	var opus trackManifest
	if err := json.Unmarshal(data, &opus); err != nil {
		t.Fatal(err)
	}
	if opus.ContentType != "audio/ogg" || opus.Bytes <= 0 || len(opus.SHA256) != 64 {
		t.Fatalf("opus manifest = %+v", opus)
	}
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+opus.URL, nil)
	req.Header.Set("Range", "bytes=0-31")
	response, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 32)
	n, _ := io.ReadFull(response.Body, body)
	response.Body.Close()
	if response.StatusCode != http.StatusPartialContent || n != 32 {
		t.Fatalf("opus range status=%d bytes=%d", response.StatusCode, n)
	}
	if response.Header.Get("Content-Type") != "audio/ogg" ||
		response.Header.Get("X-Music-SHA256") != opus.SHA256 {
		t.Fatalf("opus file headers = %v", response.Header)
	}

	wavPath := "/api/v1/downloads/tracks/trk-107" + downloadFormatQuery("pcm-wav")
	data = waitDownload(t, h, wavPath)
	var wav trackManifest
	if err := json.Unmarshal(data, &wav); err != nil {
		t.Fatal(err)
	}
	if wav.ContentType != "audio/wav" || wav.Bytes <= 0 {
		t.Fatalf("wav manifest = %+v", wav)
	}

	// A mixed album keeps one rendition per track and preserves order.
	albumPath := "/api/v1/downloads/albums/alb-2" +
		downloadFormatQuery("opus-ogg", "pcm-wav", "mp3")
	data = waitDownload(t, h, albumPath)
	var album albumManifest
	if err := json.Unmarshal(data, &album); err != nil {
		t.Fatal(err)
	}
	if album.State != "complete" || len(album.Tracks) != 4 || len(album.Missing) != 0 {
		t.Fatalf("mixed album = %+v", album)
	}
	wantTypes := []string{"audio/ogg", "audio/mpeg", "audio/wav", "audio/mpeg"}
	for index, row := range album.Tracks {
		if row.ContentType != wantTypes[index] {
			t.Fatalf("album track %d content type = %q, want %q", index, row.ContentType, wantTypes[index])
		}
	}

	// A source the device cannot play is converted through Jellyfin when it
	// allows transcoding.
	convertedPath := "/api/v1/downloads/tracks/trk-124" + downloadFormatQuery("mp3")
	data = waitDownload(t, h, convertedPath)
	var converted trackManifest
	if err := json.Unmarshal(data, &converted); err != nil {
		t.Fatal(err)
	}
	if converted.ContentType != "audio/mpeg" || converted.Bytes <= 0 {
		t.Fatalf("converted manifest = %+v", converted)
	}
	if converted.RenditionID == "" || converted.RenditionID == wav.RenditionID {
		t.Fatalf("converted rendition ID = %q", converted.RenditionID)
	}

	// Without a playable direct format and without MP3 support, the device is
	// told before a job or artifact exists.
	resp, data := h.do(http.MethodGet, "/api/v1/downloads/tracks/trk-124"+downloadFormatQuery("flac"), "", nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported status = %d: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "unsupported_media" {
		t.Fatalf("unsupported code = %q", code)
	}
}

func TestDownloadPolicyIsRecheckedForManifestAndFile(t *testing.T) {
	var downloadsAllowed atomic.Bool
	downloadsAllowed.Store(true)
	base := newHarness(t)
	h, _ := newPolicyHarness(t, base, func(policy map[string]any) {
		policy["EnableContentDownloading"] = downloadsAllowed.Load()
	})
	h.login("Demo A", "fixture-usr-a", "device-download-policy")

	resp, data := h.do(http.MethodGet, "/api/v1/tracks?limit=1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tracks = %d: %s", resp.StatusCode, string(data))
	}
	var tracks struct {
		Items []struct {
			ID    string `json:"id"`
			Album *struct {
				ID string `json:"id"`
			} `json:"album"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &tracks); err != nil {
		t.Fatal(err)
	}
	if len(tracks.Items) != 1 || tracks.Items[0].ID == "" || tracks.Items[0].Album == nil || tracks.Items[0].Album.ID == "" {
		t.Fatalf("tracks = %+v", tracks.Items)
	}
	trackID := tracks.Items[0].ID
	albumID := tracks.Items[0].Album.ID

	data = waitDownload(t, h, "/api/v1/downloads/tracks/"+trackID)
	var manifest trackManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.do(http.MethodGet, manifest.URL, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("file with downloads allowed = %d", resp.StatusCode)
	}

	// Revoke the policy after the session and rendition already exist.
	downloadsAllowed.Store(false)
	assertDownloadDenied := func(path string) {
		t.Helper()
		resp, data := h.do(http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403: %s", path, resp.StatusCode, string(data))
		}
		if code := errorCode(t, data); code != "item_forbidden" {
			t.Fatalf("%s code = %q, want item_forbidden", path, code)
		}
	}
	assertDownloadDenied("/api/v1/downloads/tracks/" + trackID)
	assertDownloadDenied("/api/v1/downloads/albums/" + albumID)
	assertDownloadDenied(manifest.URL)

	// Restoring the policy makes the same prepared artifact available again.
	downloadsAllowed.Store(true)
	if resp, _ := h.do(http.MethodGet, manifest.URL, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("file after restoring downloads = %d", resp.StatusCode)
	}
}

func TestDownloadRevocationRevokesSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	h.revokeUpstream(t)

	resp, data := h.do(http.MethodGet, "/api/v1/downloads/tracks/trk-101", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked download = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "session_revoked" {
		t.Fatalf("revoked download code = %q, want session_revoked", code)
	}
	if state := h.authState(); state.Authenticated {
		t.Fatalf("session survived revoked download: %+v", state)
	}
}
