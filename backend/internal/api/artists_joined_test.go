package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

// A real Jellyfin library can tag a collaboration as ONE artist item whose
// name joins the people with ";". Those joined names must not appear next to
// the people they name.
const (
	joinedDuo     = "Aster Vale; Brine Harbor"
	joinedReverse = "  brine harbor ;  ASTER VALE "
	joinedUnknown = "Aster Vale; Nobody Known"
	joinedAmp     = "Simon & Garfunkel"
	joinedTrio    = "Aster Vale; Brine Harbor; Cinder Row"
)

func newJoinedCreditHarness(t *testing.T) *harness {
	t.Helper()
	data, err := os.ReadFile(seedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	fake := doc["fakeUpstream"].(map[string]any)
	playback := map[string]any{
		"container": "mp3", "codec": "mp3", "bitrateKbps": 192, "sampleRateHz": 44100,
		"channels": 2, "supported": true,
	}
	next := 7
	add := func(name string) (artistID, albumID string) {
		artistID = fmt.Sprintf("art-%d", next)
		albumID = fmt.Sprintf("alb-%d", next)
		trackID := fmt.Sprintf("trk-%d00", next)
		doc["artists"] = append(doc["artists"].([]any), map[string]any{
			"id": artistID, "name": name, "normalizedName": strings.ToLower(strings.Join(strings.Fields(name), " ")),
			"genres": []any{"gen-1"}, "artAlbumId": albumID,
		})
		doc["albums"] = append(doc["albums"].([]any), map[string]any{
			"id": albumID, "title": "Duet " + artistID, "artistId": artistID, "year": 2026,
			"genres": []any{"gen-1"}, "discCount": 1, "artTag": "tag-" + albumID, "addedAt": "2026-11-01T00:00:00Z",
			"hiddenFor": []any{},
		})
		doc["tracks"] = append(doc["tracks"].([]any), map[string]any{
			"id": trackID, "albumId": albumID, "artistId": artistID, "title": "Song " + artistID,
			"disc": 1, "no": 1, "durationMs": 180000, "genres": []any{"gen-1"},
			"playback": playback, "hiddenFor": []any{},
		})
		fake["artists"].(map[string]any)[artistID] = map[string]any{
			"personId": "person-" + artistID, "artistItemId": "artist-" + artistID,
		}
		fake["albums"].(map[string]any)[albumID] = map[string]any{
			"itemId": "jf-album-" + artistID, "albumArtistId": "jf-albumartist-" + artistID,
		}
		fake["tracks"].(map[string]any)[trackID] = map[string]any{
			"itemId": "jf-track-" + artistID, "mediaSourceId": "jf-source-" + artistID,
		}
		next++
		return artistID, albumID
	}
	for _, name := range []string{joinedDuo, joinedReverse, joinedUnknown, joinedAmp, joinedTrio} {
		add(name)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "library-joined.json")
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := app.New(config.Config{
		DataDir: t.TempDir(), Fixtures: true, FixtureSeed: path, PublicOrigin: testOrigin,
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

func TestArtistsListHidesJoinedCreditsWhoseMembersAreListed(t *testing.T) {
	h := newJoinedCreditHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	filtered := h.artistList("/api/v1/artists?albumArtists=true&limit=100")
	names := map[string]bool{}
	for _, item := range filtered.Items {
		names[item.Name] = true
	}
	// "Aster Vale" and "Brine Harbor" are listed, so their joined duo credits
	// (any order, spacing or case) are not. The trio names Cinder Row, who is
	// not an artist of this library, and the unknown duo names Nobody Known:
	// each keeps its entry so nobody disappears. A plain "&" name is never split.
	for name, want := range map[string]bool{
		"Aster Vale": true, "Brine Harbor": true,
		joinedDuo: false, "brine harbor ;  ASTER VALE": false,
		joinedUnknown: true, joinedAmp: true, joinedTrio: true,
	} {
		if names[name] != want {
			t.Errorf("%q listed = %v, want %v (listed: %v)", name, names[name], want, names)
		}
	}
	// Hidden credits are not counted: total, paging and order agree.
	if filtered.Total != len(filtered.Items) || filtered.HasMore {
		t.Fatalf("filtered list total = %d, items = %d", filtered.Total, len(filtered.Items))
	}
	page := h.artistList("/api/v1/artists?albumArtists=true&limit=3&offset=0")
	if page.Total != filtered.Total || len(page.Items) != 3 || !page.HasMore {
		t.Fatalf("first page = %+v", page)
	}

	// Without the album-artists filter nothing is hidden, so search and the
	// raw list still reach every credit, and the artist keeps its page.
	all := h.artistList("/api/v1/artists?limit=100")
	id, ok := all.find(joinedDuo)
	if !ok {
		t.Fatal("the default artist list lost a joined credit")
	}
	if _, ok := h.artistList("/api/v1/artists?q=brine&albumArtists=false&limit=100").find(joinedDuo); !ok {
		t.Fatal("album-artists=false must list joined credits")
	}
	if resp, data := h.do(http.MethodGet, "/api/v1/artists/"+id, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("joined credit detail = %d: %s", resp.StatusCode, data)
	}
	if resp, data := h.do(http.MethodGet, "/api/v1/search?q=brine&type=artists", "", nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(data), id) {
		t.Fatalf("search lost the joined credit: %d %s", resp.StatusCode, data)
	}
	// The album stays credited with the joined string, and /library still
	// counts every artist in the projection.
	resp, data := h.do(http.MethodGet, "/api/v1/albums?limit=100", "", nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), joinedDuo) {
		t.Fatalf("albums lost the joined display credit: %d", resp.StatusCode)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
	var library struct {
		Projection struct {
			ArtistCount int `json:"artistCount"`
		} `json:"projection"`
	}
	if err := json.Unmarshal(data, &library); err != nil || library.Projection.ArtistCount != all.Total {
		t.Fatalf("library artistCount = %d (%v), want the default list's %d", library.Projection.ArtistCount, err, all.Total)
	}
}
