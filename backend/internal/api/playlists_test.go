package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"strings"
	"testing"
	"time"
)

type playlistSummaryResponse struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	TrackCount int      `json:"trackCount"`
	Owner      string   `json:"owner"`
	CanEdit    bool     `json:"canEdit"`
	CanDelete  bool     `json:"canDelete"`
	IsPublic   *bool    `json:"isPublic"`
	ArtURLs    []string `json:"artUrls"`
	UpdatedAt  string   `json:"updatedAt"`
}

type playlistTrackResponse struct {
	ID         string `json:"id"`
	EntryID    string `json:"entryId"`
	Position   int    `json:"position"`
	Title      string `json:"title"`
	DurationMs int64  `json:"durationMs"`
	Favorite   bool   `json:"favorite"`
}

type playlistDetailResponse struct {
	playlistSummaryResponse
	DurationMs       int64                   `json:"durationMs"`
	IsPublic         bool                    `json:"isPublic"`
	Revision         string                  `json:"revision"`
	Tracks           []playlistTrackResponse `json:"tracks"`
	Offset           int                     `json:"offset"`
	Limit            int                     `json:"limit"`
	Total            int                     `json:"total"`
	HasMore          bool                    `json:"hasMore"`
	UnavailableCount int                     `json:"unavailableCount"`
	SyncedAt         string                  `json:"syncedAt"`
}

type playlistListResponse struct {
	Items    []playlistSummaryResponse `json:"items"`
	Offset   int                       `json:"offset"`
	Limit    int                       `json:"limit"`
	Total    int                       `json:"total"`
	HasMore  bool                      `json:"hasMore"`
	SyncedAt string                    `json:"syncedAt"`
}

var playlistRevisionRE = regexp.MustCompile(`^rev-[0-9a-f]{12}$`)

// copyHarness returns a second client against the same app and fake upstream,
// with its own cookie jar. Cleanup stays with the original harness.
func copyHarness(t *testing.T, h *harness) *harness {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	base := h.server.Client()
	client := &http.Client{Transport: base.Transport, CheckRedirect: base.CheckRedirect, Jar: jar}
	clone := *h
	clone.client = client
	clone.csrf = ""
	return &clone
}

func decodeResponse[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("decode response: %v (%s)", err, string(data))
	}
	return value
}

func wantStatus(t *testing.T, resp *http.Response, body []byte, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("status = %d, want %d: %s", resp.StatusCode, want, string(body))
	}
}

func createPlaylist(t *testing.T, h *harness, name string, trackIDs []string) playlistSummaryResponse {
	t.Helper()
	body := map[string]any{"name": name}
	if trackIDs != nil {
		body["trackIds"] = trackIDs
	}
	resp, data := h.do(http.MethodPost, "/api/v1/playlists", h.csrf, body)
	wantStatus(t, resp, data, http.StatusCreated)
	return decodeResponse[playlistSummaryResponse](t, data)
}

func playlistDetail(t *testing.T, h *harness, id string) playlistDetailResponse {
	t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/playlists/"+id+"?limit=100", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	detail := decodeResponse[playlistDetailResponse](t, data)
	if !playlistRevisionRE.MatchString(detail.Revision) {
		t.Fatalf("revision = %q", detail.Revision)
	}
	return detail
}

func lastFakePlaylistID(t *testing.T, h *harness) string {
	t.Helper()
	ids := h.app.FixtureHandler.PlaylistIDs()
	if len(ids) == 0 {
		t.Fatal("fake has no playlists")
	}
	return ids[len(ids)-1]
}

func TestPlaylistLifecycle(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "playlist-device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/playlists", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	empty := decodeResponse[playlistListResponse](t, data)
	if empty.Total != 0 || len(empty.Items) != 0 || empty.Items == nil {
		t.Fatalf("empty list = %+v", empty)
	}

	created := createPlaylist(t, h, "  Late Night  ", nil)
	if created.Name != "Late Night" || created.TrackCount != 0 || created.Owner != "editable" ||
		!created.CanEdit || !created.CanDelete || created.IsPublic == nil || *created.IsPublic ||
		created.ArtURLs == nil || len(created.ArtURLs) != 0 {
		t.Fatalf("created = %+v", created)
	}
	if _, err := time.Parse(time.RFC3339Nano, created.UpdatedAt); err != nil {
		t.Fatalf("updatedAt = %q: %v", created.UpdatedAt, err)
	}
	log := h.app.FixtureHandler.PlaylistCreateRequests()
	last := log[len(log)-1]
	if last.Name != "Late Night" || !last.IsPublicSet || last.IsPublic {
		t.Fatalf("create request = %+v", last)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/playlists?sort=name&art=0", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	list := decodeResponse[playlistListResponse](t, data)
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}
	if list.Items[0].IsPublic != nil {
		t.Fatalf("list isPublic = %v, want null", *list.Items[0].IsPublic)
	}
	if list.Items[0].ArtURLs == nil || len(list.Items[0].ArtURLs) != 0 {
		t.Fatalf("art=0 items = %+v", list.Items[0])
	}

	withTracks := createPlaylist(t, h, "Glass", []string{"trk-101", "trk-102", "trk-101"})
	if withTracks.TrackCount != 3 {
		t.Fatalf("track count = %d", withTracks.TrackCount)
	}
	log = h.app.FixtureHandler.PlaylistCreateRequests()
	last = log[len(log)-1]
	if !last.IsPublicSet || last.IsPublic {
		t.Fatalf("create privacy = %+v", last)
	}
	if len(last.IDs) != 3 || last.IDs[0] != "jf-track-101" || last.IDs[2] != "jf-track-101" {
		t.Fatalf("upstream create IDs = %+v", last.IDs)
	}
	if withTracks.ArtURLs == nil || len(withTracks.ArtURLs) != 1 {
		t.Fatalf("create art = %+v", withTracks.ArtURLs)
	}

	detail := playlistDetail(t, h, withTracks.ID)
	if detail.IsPublic || detail.Total != 3 || detail.HasMore || detail.UnavailableCount != 0 {
		t.Fatalf("detail = %+v", detail)
	}
	if len(detail.Tracks) != 3 {
		t.Fatalf("tracks = %+v", detail.Tracks)
	}
	if detail.Tracks[0].ID != "trk-101" || detail.Tracks[1].ID != "trk-102" || detail.Tracks[2].ID != "trk-101" {
		t.Fatalf("track order = %+v", detail.Tracks)
	}
	if !regexp.MustCompile(`^ple-[0-9a-f]{12}$`).MatchString(detail.Tracks[0].EntryID) {
		t.Fatalf("entry ID = %q", detail.Tracks[0].EntryID)
	}
	if detail.Tracks[0].EntryID == detail.Tracks[2].EntryID {
		t.Fatal("duplicate tracks must have distinct entry IDs")
	}
	if detail.Tracks[0].Position != 0 || detail.Tracks[2].Position != 2 {
		t.Fatalf("positions = %+v", detail.Tracks)
	}
	var duration int64
	for _, track := range detail.Tracks {
		duration += track.DurationMs
	}
	if detail.DurationMs != duration {
		t.Fatalf("duration = %d, want %d", detail.DurationMs, duration)
	}

	// Adding an entry changes upstream entry IDs. The pre-add entry ID must
	// become a refresh, not a scary error.
	staleEntry := detail.Tracks[0].EntryID
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+withTracks.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-105"},
	})
	wantStatus(t, resp, data, http.StatusOK)
	added := decodeResponse[struct {
		Added      int `json:"added"`
		TrackCount int `json:"trackCount"`
	}](t, data)
	if added.Added != 1 || added.TrackCount != 4 {
		t.Fatalf("add = %+v", added)
	}
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+withTracks.ID+"/tracks/"+staleEntry+"?revision=", h.csrf, nil)
	wantStatus(t, resp, data, http.StatusNotFound)
	if code := errorCode(t, data); code != "not_found" {
		t.Fatalf("stale entry code = %q", code)
	}

	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+withTracks.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-106"}, "position": 0,
	})
	wantStatus(t, resp, data, http.StatusOK)
	detail = playlistDetail(t, h, withTracks.ID)
	if detail.Total != 5 || detail.Tracks[0].ID != "trk-106" {
		t.Fatalf("position 0 detail = %+v", detail.Tracks)
	}

	// Move the first visible entry to the end.
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID+"/tracks/"+detail.Tracks[0].EntryID+"/position", h.csrf, map[string]any{
		"index": 4,
	})
	wantStatus(t, resp, data, http.StatusNoContent)
	detail = playlistDetail(t, h, withTracks.ID)
	if detail.Tracks[len(detail.Tracks)-1].ID != "trk-106" {
		t.Fatalf("move order = %+v", detail.Tracks)
	}
	// Moving an entry onto its own index is a no-op success.
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID+"/tracks/"+detail.Tracks[4].EntryID+"/position", h.csrf, map[string]any{
		"index": 4,
	})
	wantStatus(t, resp, data, http.StatusNoContent)
	same := playlistDetail(t, h, withTracks.ID)
	if same.Tracks[4].ID != "trk-106" || len(same.Tracks) != 5 {
		t.Fatalf("same-index move = %+v", same.Tracks)
	}
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID+"/tracks/"+detail.Tracks[0].EntryID+"/position", h.csrf, map[string]any{
		"index": 5,
	})
	wantStatus(t, resp, data, http.StatusBadRequest)

	// Duplicate membership is allowed; removing one occurrence keeps the other.
	dup := createPlaylist(t, h, "Dup", []string{"trk-101", "trk-101"})
	dupDetail := playlistDetail(t, h, dup.ID)
	if dupDetail.Total != 2 || dupDetail.Tracks[0].EntryID == dupDetail.Tracks[1].EntryID {
		t.Fatalf("duplicate detail = %+v", dupDetail.Tracks)
	}
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+dup.ID+"/tracks/"+dupDetail.Tracks[1].EntryID, h.csrf, nil)
	wantStatus(t, resp, data, http.StatusNoContent)
	dupDetail = playlistDetail(t, h, dup.ID)
	if dupDetail.Total != 1 || len(dupDetail.Tracks) != 1 {
		t.Fatalf("after duplicate remove = %+v", dupDetail)
	}

	// Rename with a matching revision, then reject a stale one.
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID, h.csrf, map[string]any{
		"name": "Renamed", "revision": detail.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)
	renamed := decodeResponse[playlistSummaryResponse](t, data)
	if renamed.Name != "Renamed" {
		t.Fatalf("renamed = %+v", renamed)
	}
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID, h.csrf, map[string]any{
		"name": "Stale", "revision": detail.Revision,
	})
	wantStatus(t, resp, data, http.StatusConflict)
	if code := errorCode(t, data); code != "conflict" {
		t.Fatalf("stale revision code = %q", code)
	}

	// The fake loses the first rename once, modelling the Jellyfin 12.2 race.
	h.app.FixtureHandler.SetPlaylistRenameRace(true)
	current := playlistDetail(t, h, withTracks.ID)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID, h.csrf, map[string]any{
		"name": "Race Winner", "revision": current.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)
	current = playlistDetail(t, h, withTracks.ID)
	if current.Name != "Race Winner" {
		t.Fatalf("rename race final name = %q", current.Name)
	}

	// Visibility toggle and owner delete.
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+withTracks.ID, h.csrf, map[string]any{
		"isPublic": true, "revision": current.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)
	madePublic := decodeResponse[playlistSummaryResponse](t, data)
	if madePublic.IsPublic == nil || !*madePublic.IsPublic {
		t.Fatalf("update isPublic = %v", madePublic.IsPublic)
	}
	current = playlistDetail(t, h, withTracks.ID)
	if !current.IsPublic {
		t.Fatal("playlist did not become public")
	}
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+withTracks.ID+"?revision="+current.Revision, h.csrf, nil)
	wantStatus(t, resp, data, http.StatusNoContent)
	resp, data = h.do(http.MethodGet, "/api/v1/playlists/"+withTracks.ID, "", nil)
	wantStatus(t, resp, data, http.StatusNotFound)
}

func TestPlaylistVisibilityAndPermissions(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "playlist-device-a")
	clientB := copyHarness(t, h)
	clientB.login("Demo B", "fixture-usr-b", "playlist-device-b")

	privatePL := createPlaylist(t, h, "Private A", []string{"trk-101"})
	resp, data := clientB.do(http.MethodGet, "/api/v1/playlists/"+privatePL.ID, "", nil)
	wantStatus(t, resp, data, http.StatusNotFound)
	resp, data = clientB.do(http.MethodDelete, "/api/v1/playlists/"+privatePL.ID, clientB.csrf, nil)
	wantStatus(t, resp, data, http.StatusNotFound)

	publicPL := createPlaylist(t, h, "Public A", []string{"trk-101"})
	detail := playlistDetail(t, h, publicPL.ID)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+publicPL.ID, h.csrf, map[string]any{
		"isPublic": true, "revision": detail.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)

	resp, data = clientB.do(http.MethodGet, "/api/v1/playlists?limit=100", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	listB := decodeResponse[playlistListResponse](t, data)
	found := false
	for _, item := range listB.Items {
		if item.ID != publicPL.ID {
			continue
		}
		found = true
		if item.Owner != "shared" || item.CanEdit || item.CanDelete {
			t.Fatalf("list item for B = %+v", item)
		}
	}
	if !found {
		t.Fatalf("public playlist missing from B's list: %+v", listB.Items)
	}

	detailB := playlistDetail(t, clientB, publicPL.ID)
	if detailB.CanEdit || detailB.CanDelete || detailB.Owner != "shared" || detailB.Total != 1 {
		t.Fatalf("B detail = %+v", detailB)
	}
	resp, data = clientB.do(http.MethodPost, "/api/v1/playlists/"+publicPL.ID+"/tracks", clientB.csrf, map[string]any{
		"trackIds": []string{"trk-105"},
	})
	wantStatus(t, resp, data, http.StatusForbidden)
	resp, data = clientB.do(http.MethodPut, "/api/v1/playlists/"+publicPL.ID, clientB.csrf, map[string]any{"name": "Mine"})
	wantStatus(t, resp, data, http.StatusForbidden)
	resp, data = clientB.do(http.MethodDelete, "/api/v1/playlists/"+publicPL.ID, clientB.csrf, nil)
	wantStatus(t, resp, data, http.StatusForbidden)
	if code := errorCode(t, data); code != "forbidden" {
		t.Fatalf("delete code = %q", code)
	}
	if !clientB.authState().Authenticated {
		t.Fatal("B lost its app session after a playlist permission denial")
	}

	// A shared playlist stays visible but read-only in Phase 1.5.
	if !h.app.FixtureHandler.SharePlaylist(lastFakePlaylistID(t, h), "jf-user-b", true) {
		t.Fatal("could not share fake playlist")
	}
	sharedDetail := playlistDetail(t, clientB, publicPL.ID)
	if sharedDetail.CanEdit || sharedDetail.CanDelete {
		t.Fatalf("shared detail = %+v", sharedDetail)
	}
	resp, data = clientB.do(http.MethodPost, "/api/v1/playlists/"+publicPL.ID+"/tracks", clientB.csrf, map[string]any{
		"trackIds": []string{"trk-105"},
	})
	wantStatus(t, resp, data, http.StatusForbidden)
	// B can never create a playlist containing a track it cannot see.
	resp, data = clientB.do(http.MethodPost, "/api/v1/playlists", clientB.csrf, map[string]any{
		"name": "Hidden for B", "trackIds": []string{"trk-121"},
	})
	wantStatus(t, resp, data, http.StatusNotFound)

	hiddenPL := createPlaylist(t, h, "Hidden A", []string{"trk-121"})
	hiddenDetail := playlistDetail(t, h, hiddenPL.ID)
	if hiddenDetail.Total != 1 {
		t.Fatalf("owner hidden detail = %+v", hiddenDetail)
	}
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+hiddenPL.ID, h.csrf, map[string]any{
		"isPublic": true, "revision": hiddenDetail.Revision,
	})
	wantStatus(t, resp, data, http.StatusOK)
	resp, data = clientB.do(http.MethodGet, "/api/v1/playlists/"+hiddenPL.ID+"?limit=100", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	hiddenB := decodeResponse[playlistDetailResponse](t, data)
	// Jellyfin filters playlist entries by item visibility before returning
	// them, so B cannot see or count the hidden entry: total is 0, but
	// ChildCount still reports 1.
	if hiddenB.Total != 0 || hiddenB.UnavailableCount != 0 || hiddenB.TrackCount != 1 || len(hiddenB.Tracks) != 0 {
		t.Fatalf("hidden playlist for B = %+v", hiddenB)
	}
	if strings.Contains(string(data), "Circuit Bloom") {
		t.Fatalf("hidden title leaked: %s", string(data))
	}

	// A permission-race 401 from delete becomes 403, not session_revoked.
	racePL := createPlaylist(t, h, "Race A", []string{"trk-101"})
	raceDetail := playlistDetail(t, h, racePL.ID)
	h.app.FixtureHandler.SetPlaylistDeleteUnauthorized(true)
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+racePL.ID+"?revision="+raceDetail.Revision, h.csrf, nil)
	wantStatus(t, resp, data, http.StatusForbidden)
	if code := errorCode(t, data); code != "forbidden" {
		t.Fatalf("race delete code = %q", code)
	}
	if !h.authState().Authenticated {
		t.Fatal("owner lost the app session after an upstream playlist 401")
	}
	h.app.FixtureHandler.SetPlaylistDeleteUnauthorized(false)
}

func TestPlaylistValidationAndCaps(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "playlist-device-a")

	cases := []struct {
		name   string
		method string
		path   string
		body   any
		status int
		code   string
	}{
		{"empty name", http.MethodPost, "/api/v1/playlists", map[string]any{"name": "   "}, http.StatusBadRequest, "invalid_request"},
		{"control char", http.MethodPost, "/api/v1/playlists", map[string]any{"name": "bad\u0001name"}, http.StatusBadRequest, "invalid_request"},
		{"long name", http.MethodPost, "/api/v1/playlists", map[string]any{"name": strings.Repeat("x", 101)}, http.StatusBadRequest, "invalid_request"},
		{"malformed playlist", http.MethodGet, "/api/v1/playlists/pl-zzz", nil, http.StatusBadRequest, "invalid_id"},
		{"unknown playlist", http.MethodGet, "/api/v1/playlists/pl-000000000000", nil, http.StatusNotFound, "not_found"},
		{"bad sort", http.MethodGet, "/api/v1/playlists?sort=size", nil, http.StatusBadRequest, "invalid_request"},
		{"bad art", http.MethodGet, "/api/v1/playlists?art=2", nil, http.StatusBadRequest, "invalid_request"},
		{"bad order", http.MethodGet, "/api/v1/playlists?order=sideways", nil, http.StatusBadRequest, "invalid_request"},
		{"unknown track", http.MethodPost, "/api/v1/playlists", map[string]any{"name": "X", "trackIds": []string{"trk-999"}}, http.StatusNotFound, "not_found"},
		{"malformed track", http.MethodPost, "/api/v1/playlists", map[string]any{"name": "X", "trackIds": []string{"trk-!!!"}}, http.StatusBadRequest, "invalid_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, data := h.do(tc.method, tc.path, h.csrf, tc.body)
			wantStatus(t, resp, data, tc.status)
			if code := errorCode(t, data); code != tc.code {
				t.Fatalf("code = %q, want %q: %s", code, tc.code, string(data))
			}
		})
	}

	tooManyCreate := make([]string, 501)
	for index := range tooManyCreate {
		tooManyCreate[index] = "trk-101"
	}
	resp, data := h.do(http.MethodPost, "/api/v1/playlists", h.csrf, map[string]any{"name": "Big", "trackIds": tooManyCreate})
	wantStatus(t, resp, data, http.StatusRequestEntityTooLarge)
	if code := errorCode(t, data); code != "body_too_large" {
		t.Fatalf("create cap code = %q", code)
	}

	created := createPlaylist(t, h, "Caps", []string{"trk-101"})
	tooManyAdd := make([]string, 101)
	for index := range tooManyAdd {
		tooManyAdd[index] = "trk-101"
	}
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{"trackIds": tooManyAdd})
	wantStatus(t, resp, data, http.StatusRequestEntityTooLarge)
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{"trackIds": []string{}})
	wantStatus(t, resp, data, http.StatusBadRequest)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+created.ID, h.csrf, map[string]any{})
	wantStatus(t, resp, data, http.StatusBadRequest)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+created.ID, h.csrf, map[string]any{"name": "N", "revision": "rev-nope"})
	wantStatus(t, resp, data, http.StatusBadRequest)
	detail := playlistDetail(t, h, created.ID)
	resp, data = h.do(http.MethodPut, "/api/v1/playlists/"+created.ID+"/tracks/ple-zzz/position", h.csrf, map[string]any{"index": 0})
	wantStatus(t, resp, data, http.StatusBadRequest)
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+created.ID+"/tracks/ple-zzz?revision="+detail.Revision, h.csrf, nil)
	wantStatus(t, resp, data, http.StatusBadRequest)

	fiveHundred := make([]string, 500)
	for index := range fiveHundred {
		fiveHundred[index] = "trk-101"
	}
	full := createPlaylist(t, h, "Full", fiveHundred)
	if full.TrackCount != 500 {
		t.Fatalf("full track count = %d", full.TrackCount)
	}
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+full.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-101"},
	})
	wantStatus(t, resp, data, http.StatusBadRequest)
	if code := errorCode(t, data); code != "invalid_request" {
		t.Fatalf("total cap code = %q", code)
	}
}

func TestRecommendationIncludeTracks(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "include-device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/recommendations/similar?trackId=trk-101&limit=3", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	defaultShape := decodeResponse[struct {
		Items []map[string]any `json:"items"`
	}](t, data)
	for _, item := range defaultShape.Items {
		if _, present := item["track"]; present {
			t.Fatalf("default item gained a track object: %+v", item)
		}
	}

	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/similar?trackId=trk-101&limit=3&include=tracks", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	included := decodeResponse[struct {
		Items []struct {
			ID    string         `json:"id"`
			Track map[string]any `json:"track"`
		} `json:"items"`
	}](t, data)
	if len(included.Items) == 0 {
		t.Fatal("expected at least one related item")
	}
	for _, item := range included.Items {
		if item.Track == nil {
			t.Fatalf("missing track for %s", item.ID)
		}
		if item.Track["id"] != item.ID {
			t.Fatalf("track id = %v, item id = %s", item.Track["id"], item.ID)
		}
		for _, key := range []string{"title", "artist", "album", "durationMs", "genres", "addedAt"} {
			if _, present := item.Track[key]; !present {
				t.Fatalf("track missing %q: %+v", key, item.Track)
			}
		}
	}

	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/similar?trackId=trk-101&include=bogus", "", nil)
	wantStatus(t, resp, data, http.StatusBadRequest)
	if code := errorCode(t, data); code != "invalid_request" {
		t.Fatalf("include code = %q", code)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/next?seedTrackId=trk-101&include=tracks", "", nil)
	wantStatus(t, resp, data, http.StatusBadRequest)
	resp, data = h.do(http.MethodGet, "/api/v1/recommendations/similar?trackId=trk-101&limit=50&include=tracks", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	capped := decodeResponse[struct {
		Items []map[string]any `json:"items"`
	}](t, data)
	if len(capped.Items) > 10 {
		t.Fatalf("limit cap = %d", len(capped.Items))
	}
}

// playlistOrderIDs returns the visible track IDs in order.
func playlistOrderIDs(t *testing.T, h *harness, playlistID string) []string {
	t.Helper()
	detail := playlistDetail(t, h, playlistID)
	out := make([]string, len(detail.Tracks))
	for index, track := range detail.Tracks {
		out[index] = track.ID
	}
	return out
}

// movePlaylistEntry moves one entry by its visible index and re-reads the
// playlist.
func movePlaylistEntry(t *testing.T, h *harness, playlistID, entryID string, index int) []string {
	t.Helper()
	resp, data := h.do(http.MethodPut, "/api/v1/playlists/"+playlistID+"/tracks/"+entryID+"/position", h.csrf, map[string]any{
		"index": index,
	})
	wantStatus(t, resp, data, http.StatusNoContent)
	return playlistOrderIDs(t, h, playlistID)
}

func wantOrder(t *testing.T, label string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s order = %v, want %v", label, got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("%s order = %v, want %v", label, got, want)
		}
	}
}

func TestPlaylistReorderMatrix(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "reorder-device-a")

	created := createPlaylist(t, h, "Reorder", []string{"trk-101", "trk-102", "trk-103", "trk-105", "trk-106"})
	detail := playlistDetail(t, h, created.ID)
	wantOrder(t, "initial", playlistOrderIDs(t, h, created.ID), []string{"trk-101", "trk-102", "trk-103", "trk-105", "trk-106"})

	// Up by one: [A,B,C,D,E] move B to 0.
	order := movePlaylistEntry(t, h, created.ID, detail.Tracks[1].EntryID, 0)
	wantOrder(t, "up one", order, []string{"trk-102", "trk-101", "trk-103", "trk-105", "trk-106"})

	// To front from the middle.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[2].EntryID, 0)
	wantOrder(t, "to front", order, []string{"trk-103", "trk-102", "trk-101", "trk-105", "trk-106"})

	// Mid-list downward.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[1].EntryID, 3)
	wantOrder(t, "mid down", order, []string{"trk-103", "trk-101", "trk-105", "trk-102", "trk-106"})

	// Mid-list upward.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[4].EntryID, 1)
	wantOrder(t, "mid up", order, []string{"trk-103", "trk-106", "trk-101", "trk-105", "trk-102"})

	// To last.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[0].EntryID, 4)
	wantOrder(t, "to last", order, []string{"trk-106", "trk-101", "trk-105", "trk-102", "trk-103"})

	// Same index is a no-op success.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[2].EntryID, 2)
	wantOrder(t, "same index", order, []string{"trk-106", "trk-101", "trk-105", "trk-102", "trk-103"})

	// Up by one again.
	detail = playlistDetail(t, h, created.ID)
	order = movePlaylistEntry(t, h, created.ID, detail.Tracks[3].EntryID, 2)
	wantOrder(t, "up one twice", order, []string{"trk-106", "trk-101", "trk-102", "trk-105", "trk-103"})

	// Out of range.
	resp, data := h.do(http.MethodPut, "/api/v1/playlists/"+created.ID+"/tracks/"+detail.Tracks[0].EntryID+"/position", h.csrf, map[string]any{"index": 5})
	wantStatus(t, resp, data, http.StatusBadRequest)

	// Duplicate membership moves the right occurrence.
	dup := createPlaylist(t, h, "Reorder dup", []string{"trk-101", "trk-101", "trk-102"})
	dupDetail := playlistDetail(t, h, dup.ID)
	if dupDetail.Tracks[0].EntryID == dupDetail.Tracks[1].EntryID {
		t.Fatal("duplicate entries share an entry ID")
	}
	order = movePlaylistEntry(t, h, dup.ID, dupDetail.Tracks[1].EntryID, 0)
	if !(order[0] == "trk-101" && order[2] == "trk-102") {
		t.Fatalf("duplicate up = %v", order)
	}
	dupDetail = playlistDetail(t, h, dup.ID)
	order = movePlaylistEntry(t, h, dup.ID, dupDetail.Tracks[2].EntryID, 1)
	if !(order[0] == "trk-101" && order[1] == "trk-102" && order[2] == "trk-101") {
		t.Fatalf("duplicate down = %v", order)
	}
	dupDetail = playlistDetail(t, h, dup.ID)
	order = movePlaylistEntry(t, h, dup.ID, dupDetail.Tracks[2].EntryID, 0)
	if !(order[0] == "trk-101" && order[1] == "trk-101" && order[2] == "trk-102") {
		t.Fatalf("duplicate to front = %v", order)
	}
}

func TestPlaylistCreateFallbackSummary(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "create-fallback-device-a")

	// The post-create re-read can race or fail. The response must still use
	// the facts the write established.
	h.app.FixtureHandler.SetPlaylistReadStatus(http.StatusInternalServerError)
	created := createPlaylist(t, h, "Fallback", []string{"trk-101", "trk-102"})
	if created.Owner != "editable" || !created.CanEdit || !created.CanDelete {
		t.Fatalf("failed-read create = %+v", created)
	}
	if created.TrackCount != 2 || len(created.ArtURLs) == 0 {
		t.Fatalf("failed-read create counts = %+v", created)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, created.UpdatedAt)
	if err != nil || time.Since(updatedAt) > time.Minute {
		t.Fatalf("failed-read updatedAt = %q: %v", created.UpdatedAt, err)
	}
	h.app.FixtureHandler.SetPlaylistReadStatus(0)

	// Jellyfin can report ChildCount 0 before it saves the first entries.
	h.app.FixtureHandler.SetPlaylistChildCountZero(true)
	zero := createPlaylist(t, h, "Zero count", []string{"trk-101", "trk-102"})
	if zero.TrackCount != 2 || zero.Owner != "editable" || !zero.CanDelete {
		t.Fatalf("zero-count create = %+v", zero)
	}
	h.app.FixtureHandler.SetPlaylistChildCountZero(false)

	resp, data := h.do(http.MethodGet, "/api/v1/playlists?limit=100", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	list := decodeResponse[playlistListResponse](t, data)
	if list.Total != 2 {
		t.Fatalf("list after fallback creates = %+v", list)
	}
}

func TestPlaylistHiddenEntryPositionalRefusal(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "hidden-order-device-a")
	created := createPlaylist(t, h, "Partly hidden", []string{"trk-101", "trk-102", "trk-103"})

	// The playlist keeps three entries upstream, but the caller can no longer
	// see the middle one. Jellyfin filters the entry read, so the app cannot
	// know the full index of a visible position.
	h.app.FixtureHandler.SetTrackHiddenForUser("jf-user-a", "jf-track-102", true)
	defer h.app.FixtureHandler.SetTrackHiddenForUser("jf-user-a", "jf-track-102", false)

	detail := playlistDetail(t, h, created.ID)
	if detail.Total != 2 || detail.TrackCount != 3 || detail.UnavailableCount != 0 || len(detail.Tracks) != 2 {
		t.Fatalf("hidden-entry detail = %+v", detail)
	}

	resp, data := h.do(http.MethodPut, "/api/v1/playlists/"+created.ID+"/tracks/"+detail.Tracks[0].EntryID+"/position", h.csrf, map[string]any{
		"index": 1,
	})
	wantStatus(t, resp, data, http.StatusConflict)
	if code := errorCode(t, data); code != "conflict" {
		t.Fatalf("hidden move code = %q", code)
	}

	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-105"}, "position": 1,
	})
	wantStatus(t, resp, data, http.StatusConflict)
	if code := errorCode(t, data); code != "conflict" {
		t.Fatalf("hidden position add code = %q", code)
	}

	// Appending does not need the missing index, so it still works.
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-105"},
	})
	wantStatus(t, resp, data, http.StatusOK)
	detail = playlistDetail(t, h, created.ID)
	if detail.Total != 3 || detail.TrackCount != 4 || detail.Tracks[2].ID != "trk-105" {
		t.Fatalf("hidden-entry append = %+v", detail)
	}
}

func TestPlaylistReadErrorMapping(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "read-error-device-a")
	created := createPlaylist(t, h, "Read errors", []string{"trk-101"})

	h.app.FixtureHandler.SetPlaylistReadStatus(http.StatusForbidden)
	resp, data := h.do(http.MethodGet, "/api/v1/playlists/"+created.ID, "", nil)
	wantStatus(t, resp, data, http.StatusForbidden)
	if code := errorCode(t, data); code != "item_forbidden" {
		t.Fatalf("upstream 403 code = %q", code)
	}
	if !h.authState().Authenticated {
		t.Fatal("app session was cleared by an upstream playlist 403")
	}

	h.app.FixtureHandler.SetPlaylistReadStatus(0)
	h.revokeUpstream(t)
	resp, data = h.do(http.MethodGet, "/api/v1/playlists/"+created.ID, "", nil)
	wantStatus(t, resp, data, http.StatusUnauthorized)
	if code := errorCode(t, data); code != "session_revoked" {
		t.Fatalf("revoked read code = %q", code)
	}
}

func TestPlaylistCreateCompensation(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "compensation-device-a")
	before := len(h.app.FixtureHandler.PlaylistIDs())
	trackIDs := make([]string, 150)
	for index := range trackIDs {
		trackIDs[index] = "trk-101"
	}

	// The second chunk fails after the first 100 entries were written.
	h.app.FixtureHandler.SetPlaylistAddFailAt(2)
	resp, data := h.do(http.MethodPost, "/api/v1/playlists", h.csrf, map[string]any{
		"name": "Chunk fail", "trackIds": trackIDs,
	})
	wantStatus(t, resp, data, http.StatusBadGateway)
	if code := errorCode(t, data); code != "server_bad_response" {
		t.Fatalf("chunk failure code = %q", code)
	}
	if after := len(h.app.FixtureHandler.PlaylistIDs()); after != before {
		t.Fatalf("partial playlist survived: %d -> %d", before, after)
	}

	// A failed compensation delete is retried once.
	h.app.FixtureHandler.SetPlaylistAddFailAt(2)
	h.app.FixtureHandler.SetPlaylistDeleteFailures(1)
	resp, data = h.do(http.MethodPost, "/api/v1/playlists", h.csrf, map[string]any{
		"name": "Chunk retry", "trackIds": trackIDs,
	})
	wantStatus(t, resp, data, http.StatusBadGateway)
	if after := len(h.app.FixtureHandler.PlaylistIDs()); after != before {
		t.Fatalf("retried compensation left a playlist: %d -> %d", before, after)
	}
}

func TestPlaylistVideoInvisible(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "video-playlist-device-a")
	created := createPlaylist(t, h, "Audio only", []string{"trk-101"})
	// Warm the ID-resolution cache so the item-level filter is exercised too.
	_ = playlistDetail(t, h, created.ID)

	if !h.app.FixtureHandler.SetPlaylistMediaType(lastFakePlaylistID(t, h), "Video") {
		t.Fatal("could not change the fake playlist media type")
	}
	resp, data := h.do(http.MethodGet, "/api/v1/playlists?limit=100", "", nil)
	wantStatus(t, resp, data, http.StatusOK)
	list := decodeResponse[playlistListResponse](t, data)
	if list.Total != 0 || len(list.Items) != 0 {
		t.Fatalf("video playlist appeared in the list: %+v", list)
	}
	// Use a different page size to bypass the cached detail response and
	// exercise the item media-type check.
	resp, data = h.do(http.MethodGet, "/api/v1/playlists/"+created.ID+"?limit=50", "", nil)
	wantStatus(t, resp, data, http.StatusNotFound)
	resp, data = h.do(http.MethodDelete, "/api/v1/playlists/"+created.ID, h.csrf, nil)
	wantStatus(t, resp, data, http.StatusNotFound)
	resp, data = h.do(http.MethodPost, "/api/v1/playlists/"+created.ID+"/tracks", h.csrf, map[string]any{
		"trackIds": []string{"trk-102"},
	})
	wantStatus(t, resp, data, http.StatusNotFound)
}

func TestPlaylistCachedDetailRefreshesState(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "cached-state-device-a")
	created := createPlaylist(t, h, "Favorites", []string{"trk-102"})

	first := playlistDetail(t, h, created.ID)
	if first.Tracks[0].Favorite {
		t.Fatal("trk-102 unexpectedly starts as a favorite")
	}
	resp, data := h.do(http.MethodPut, "/api/v1/tracks/trk-102/favorite", h.csrf, nil)
	wantStatus(t, resp, data, http.StatusOK)
	second := playlistDetail(t, h, created.ID)
	if !second.Tracks[0].Favorite {
		t.Fatal("cached playlist detail did not pick up the favorite change")
	}
	resp, data = h.do(http.MethodDelete, "/api/v1/tracks/trk-102/favorite", h.csrf, nil)
	wantStatus(t, resp, data, http.StatusOK)
	third := playlistDetail(t, h, created.ID)
	if third.Tracks[0].Favorite {
		t.Fatal("cached playlist detail kept a removed favorite")
	}
}

func TestPlaylistArtEnrichmentBudget(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "art-budget-device-a")
	for index := 0; index < 12; index++ {
		createPlaylist(t, h, fmt.Sprintf("Art %02d", index), []string{"trk-101"})
	}

	// Three waves at 700 ms each cannot finish inside the 2 s aggregate
	// budget, so the last cards fall back to an empty art list.
	h.app.FixtureHandler.SetPlaylistEntriesDelay(700 * time.Millisecond)
	defer h.app.FixtureHandler.SetPlaylistEntriesDelay(0)
	started := time.Now()
	resp, data := h.do(http.MethodGet, "/api/v1/playlists?sort=name&limit=100&art=1", "", nil)
	elapsed := time.Since(started)
	wantStatus(t, resp, data, http.StatusOK)
	list := decodeResponse[playlistListResponse](t, data)
	if len(list.Items) != 12 {
		t.Fatalf("art budget list = %d items", len(list.Items))
	}
	withArt, withoutArt := 0, 0
	for _, item := range list.Items {
		if len(item.ArtURLs) > 0 {
			withArt++
		} else {
			withoutArt++
		}
	}
	if withArt == 0 || withoutArt == 0 {
		t.Fatalf("art budget withArt=%d withoutArt=%d", withArt, withoutArt)
	}
	if elapsed > 2600*time.Millisecond {
		t.Fatalf("art enrichment took %v, want the 2 s budget to bound it", elapsed)
	}
}
