package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
)

func TestArtistsGenresAndAlbumDetail(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/artists?limit=100", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artists status = %d", resp.StatusCode)
	}
	var artists struct {
		Items []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			AlbumCount int    `json:"albumCount"`
			TrackCount int    `json:"trackCount"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(data, &artists); err != nil {
		t.Fatal(err)
	}
	if artists.Total != 6 || len(artists.Items) != 6 || artists.Items[0].ID != "art-1" {
		t.Fatalf("artists = %+v", artists)
	}
	for _, artist := range artists.Items {
		if artist.Name == "Aster Vale" && (artist.AlbumCount != 1 || artist.TrackCount != 4) {
			t.Fatalf("Aster Vale summary = %+v", artist)
		}
	}

	resp, data = h.do(http.MethodGet, "/api/v1/artists/art-1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artist detail status = %d", resp.StatusCode)
	}
	var artist struct {
		ID     string `json:"id"`
		Albums []struct {
			ID string `json:"id"`
		} `json:"albums"`
		AppearsOn []struct {
			ID string `json:"id"`
		} `json:"appearsOn"`
	}
	if err := json.Unmarshal(data, &artist); err != nil {
		t.Fatal(err)
	}
	if artist.ID != "art-1" || len(artist.Albums) != 1 || artist.Albums[0].ID != "alb-1" || artist.AppearsOn == nil {
		t.Fatalf("artist detail = %+v", artist)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/genres?limit=100", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("genres status = %d", resp.StatusCode)
	}
	var genres struct {
		Items []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			AlbumCount int    `json:"albumCount"`
			TrackCount int    `json:"trackCount"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(data, &genres); err != nil {
		t.Fatal(err)
	}
	if genres.Total != 4 || len(genres.Items) != 4 || genres.Items[0].ID != "gen-1" || genres.Items[0].Name != "Ambient Pop" {
		t.Fatalf("genres = %+v", genres)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/genres/gen-1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("genre detail status = %d", resp.StatusCode)
	}
	var genre struct {
		ID     string `json:"id"`
		Albums []struct {
			ID string `json:"id"`
		} `json:"albums"`
	}
	if err := json.Unmarshal(data, &genre); err != nil {
		t.Fatal(err)
	}
	if genre.ID != "gen-1" || len(genre.Albums) == 0 {
		t.Fatalf("genre detail = %+v", genre)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/albums/alb-1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album detail status = %d", resp.StatusCode)
	}
	var album struct {
		ID           string `json:"id"`
		MoreByArtist []any  `json:"moreByArtist"`
		Similar      []any  `json:"similar"`
		Tracks       []struct {
			ID string `json:"id"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(data, &album); err != nil {
		t.Fatal(err)
	}
	if album.ID != "alb-1" || len(album.Tracks) != 4 || album.MoreByArtist == nil || album.Similar == nil {
		t.Fatalf("album detail = %+v", album)
	}
}

const creditArtistName = "Aster Vale feat. Brine Harbor"

// newCreditHarness serves a library derived from the shared seed with one extra
// track whose track-level artist is a credit string that owns no album.
func newCreditHarness(t *testing.T) *harness {
	t.Helper()
	data, err := os.ReadFile(seedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["artists"] = append(doc["artists"].([]any), map[string]any{
		"id": "art-7", "name": creditArtistName, "normalizedName": "aster vale feat. brine harbor",
		"genres": []any{"gen-1"}, "artAlbumId": "alb-1",
	})
	doc["tracks"] = append(doc["tracks"].([]any), map[string]any{
		"id": "trk-125", "albumId": "alb-1", "artistId": "art-7", "title": "Credit Line",
		"disc": 1, "no": 5, "durationMs": 180000, "genres": []any{"gen-1"},
		"playback": map[string]any{
			"container": "mp3", "codec": "mp3", "bitrateKbps": 192, "sampleRateHz": 44100,
			"channels": 2, "supported": true,
		},
		"hiddenFor": []any{},
	})
	fake := doc["fakeUpstream"].(map[string]any)
	fake["artists"].(map[string]any)["art-7"] = map[string]any{
		"personId": "person-credit", "artistItemId": "artist-credit",
	}
	fake["tracks"].(map[string]any)["trk-125"] = map[string]any{
		"itemId": "jf-track-125", "mediaSourceId": "jf-source-125",
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "library-credit.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := app.NewWithRecs(config.Config{
		DataDir: t.TempDir(), Fixtures: true, FixtureSeed: path, PublicOrigin: testOrigin,
	}, recs.Config{Mode: recs.ModeHeuristic})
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

type artistListResponse struct {
	Items []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		AlbumCount int    `json:"albumCount"`
		TrackCount int    `json:"trackCount"`
	} `json:"items"`
	Offset  int  `json:"offset"`
	Limit   int  `json:"limit"`
	Total   int  `json:"total"`
	HasMore bool `json:"hasMore"`
}

func (h *harness) artistList(path string) artistListResponse {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, path, "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("%s status = %d: %s", path, resp.StatusCode, data)
	}
	var out artistListResponse
	if err := json.Unmarshal(data, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (a artistListResponse) find(name string) (id string, ok bool) {
	for _, item := range a.Items {
		if item.Name == name {
			return item.ID, true
		}
	}
	return "", false
}

func TestArtistsAlbumArtistsFilter(t *testing.T) {
	h := newCreditHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	all := h.artistList("/api/v1/artists?limit=100")
	creditID, ok := all.find(creditArtistName)
	if !ok || all.Total != 7 || len(all.Items) != 7 {
		t.Fatalf("default list must keep track-only artists: %+v", all)
	}
	for _, item := range all.Items {
		if item.Name == creditArtistName && (item.AlbumCount != 0 || item.TrackCount != 1) {
			t.Fatalf("credit artist summary = %+v", item)
		}
	}
	for _, query := range []string{"albumArtists=false", "albumArtists=", "albumArtists=FALSE"} {
		if got := h.artistList("/api/v1/artists?limit=100&" + query); got.Total != 7 {
			t.Fatalf("%s total = %d, want 7", query, got.Total)
		}
	}

	for _, query := range []string{"albumArtists=true", "albumArtists=TRUE"} {
		filtered := h.artistList("/api/v1/artists?limit=100&" + query)
		if filtered.Total != 6 || len(filtered.Items) != 6 || filtered.HasMore {
			t.Fatalf("%s = %+v", query, filtered)
		}
		if _, found := filtered.find(creditArtistName); found {
			t.Fatalf("%s listed the credit artist", query)
		}
		for i, item := range filtered.Items {
			if item.AlbumCount == 0 {
				t.Fatalf("%s listed %q with no albums", query, item.Name)
			}
			if i > 0 && filtered.Items[i-1].ID >= item.ID {
				t.Fatalf("%s order changed: %+v", query, filtered.Items)
			}
		}
	}

	// total reflects the filter while paging stays bounded and consistent.
	page := h.artistList("/api/v1/artists?albumArtists=true&limit=2&offset=4")
	if page.Total != 6 || len(page.Items) != 2 || page.HasMore || page.Offset != 4 {
		t.Fatalf("paged filtered list = %+v", page)
	}
	page = h.artistList("/api/v1/artists?albumArtists=true&limit=4&offset=0")
	if page.Total != 6 || len(page.Items) != 4 || !page.HasMore {
		t.Fatalf("first filtered page = %+v", page)
	}
	desc := h.artistList("/api/v1/artists?albumArtists=true&order=desc&limit=100")
	if desc.Total != 6 || desc.Items[0].ID != "art-6" {
		t.Fatalf("descending filtered list = %+v", desc)
	}

	// Search with the filter leaves the credit artist out; without it, still found.
	if got := h.artistList("/api/v1/artists?albumArtists=true&q=brine+harbor"); got.Total != 1 || got.Items[0].ID != "art-2" {
		t.Fatalf("filtered search = %+v", got)
	}
	if _, found := h.artistList("/api/v1/artists?q=brine+harbor&limit=100").find(creditArtistName); !found {
		t.Fatal("unfiltered artist search lost the credit artist")
	}

	// The credit artist stays reachable everywhere else.
	resp, data := h.do(http.MethodGet, "/api/v1/artists/"+creditID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("credit artist detail status = %d: %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/search?q=feat.+brine&type=artists", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), creditID) {
		t.Fatalf("search lost the credit artist: %d %s", resp.StatusCode, data)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("library status = %d", resp.StatusCode)
	}
	var library struct {
		Projection struct {
			ArtistCount int `json:"artistCount"`
		} `json:"projection"`
	}
	if err := json.Unmarshal(data, &library); err != nil || library.Projection.ArtistCount != 7 {
		t.Fatalf("library artistCount = %d (%v), want 7", library.Projection.ArtistCount, err)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/tracks/trk-125", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), creditID) {
		t.Fatalf("track artist link = %d %s", resp.StatusCode, data)
	}
}

func TestArtistsAlbumArtistsRejectsInvalidValues(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	for _, query := range []string{
		"albumArtists=yes", "albumArtists=1", "albumArtists=maybe", "albumArtists=true&albumArtists=false",
	} {
		resp, data := h.do(http.MethodGet, "/api/v1/artists?"+query, "", nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status = %d: %s", query, resp.StatusCode, data)
		}
		var body struct {
			Error struct {
				Code  string `json:"code"`
				Field string `json:"field"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &body); err != nil || body.Error.Code != "invalid_request" || body.Error.Field != "albumArtists" {
			t.Fatalf("%s body = %s", query, data)
		}
	}
	if got := h.artistList("/api/v1/artists?limit=100"); got.Total != 6 {
		t.Fatalf("default total = %d", got.Total)
	}
	if got := h.artistList("/api/v1/artists?albumArtists=true&limit=100"); got.Total != 6 {
		t.Fatalf("filtered seed total = %d", got.Total)
	}
}
