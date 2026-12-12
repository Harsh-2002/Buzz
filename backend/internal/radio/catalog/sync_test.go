package catalog

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type catalogTestItem map[string]any

func testItem(id, title, albumID, album string, primaryTag string) catalogTestItem {
	return catalogTestItem{
		"Id":                   id,
		"Name":                 title,
		"AlbumId":              albumID,
		"Album":                album,
		"ArtistItems":          []map[string]string{{"Id": "artist-1", "Name": "Primary Artist"}},
		"AlbumArtists":         []map[string]string{{"Id": "artist-2", "Name": "Album Artist"}},
		"Artists":              []string{"Primary Artist", "Featured Artist"},
		"Genres":               []string{"Pop", "Rock"},
		"RunTimeTicks":         1_800_000_000,
		"Etag":                 "etag-" + id,
		"DateLastSaved":        "2026-12-01T00:00:00Z",
		"ImageTags":            map[string]string{"Primary": primaryTag},
		"AlbumPrimaryImageTag": "album-tag-" + albumID,
		"MediaSources": []map[string]any{{
			"Id":           "source-" + id,
			"Container":    "flac",
			"Size":         12_345,
			"RunTimeTicks": 1_800_000_000,
			"ETag":         "source-etag-" + id,
		}},
	}
}

type fakeJellyfin struct {
	items       []catalogTestItem
	failAtStart int
	requests    int
}

func (f *fakeJellyfin) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests++
		start, _ := strconv.Atoi(r.URL.Query().Get("startIndex"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 {
			limit = 200
		}
		if f.failAtStart >= 0 && start == f.failAtStart {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"denied"}`))
			return
		}
		end := start + limit
		if end > len(f.items) {
			end = len(f.items)
		}
		page := make([]catalogTestItem, 0)
		if start < len(f.items) {
			page = f.items[start:end]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Items":            page,
			"TotalRecordCount": len(f.items),
			"StartIndex":       start,
		})
	})
}

func newCatalogService(t *testing.T, fake *fakeJellyfin, pageSize int) (*Service, *store.Store) {
	t.Helper()
	fake.failAtStart = -1
	server := httptest.NewServer(fake.handler(t))
	t.Cleanup(server.Close)
	client, err := jellyfin.New(jellyfin.Options{
		BaseURL:        server.URL,
		APIKey:         secret.New("test-token"),
		InstallationID: "catalog-test",
		LibraryID:      "library-1",
		AllowHTTP:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service, err := New(st, client, Options{PageSize: pageSize})
	if err != nil {
		t.Fatal(err)
	}
	return service, st
}

func TestSyncPaginatesAndMapsCatalog(t *testing.T) {
	items := []catalogTestItem{
		testItem("item-a", "Alpha", "album-a", "First", "tag-a"),
		testItem("item-b", "Beta", "album-b", "Second", "tag-b"),
		testItem("item-c", "Gamma", "album-c", "Third", "tag-c"),
	}
	fake := &fakeJellyfin{items: items}
	service, st := newCatalogService(t, fake, 2)
	if err := service.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if fake.requests < 2 {
		t.Errorf("requests = %d, want pagination", fake.requests)
	}
	status := service.Status()
	if !status.Ready() || status.Tracks != 3 || status.State != "ready" {
		t.Errorf("status = %+v", status)
	}

	var count int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM tracks WHERE catalog_active = 1").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Errorf("active tracks = %d", count)
	}
	var sourceID, artistsJSON, genresJSON, imageJSON, catalogRev, mediaRev string
	if err := st.SQL().QueryRow(`
		SELECT source_id, artists_json, genres_json, image_json, catalog_revision, media_revision
		FROM tracks WHERE jellyfin_id = 'item-a'`).
		Scan(&sourceID, &artistsJSON, &genresJSON, &imageJSON, &catalogRev, &mediaRev); err != nil {
		t.Fatal(err)
	}
	if sourceID != "source-item-a" {
		t.Errorf("source_id = %q", sourceID)
	}
	if catalogRev == "" || mediaRev == "" || catalogRev == mediaRev {
		t.Errorf("revisions = %q / %q", catalogRev, mediaRev)
	}
	var artists []string
	if err := json.Unmarshal([]byte(artistsJSON), &artists); err != nil {
		t.Fatal(err)
	}
	if len(artists) < 2 || artists[0] != "Primary Artist" {
		t.Errorf("artists = %v", artists)
	}
	var genres []string
	if err := json.Unmarshal([]byte(genresJSON), &genres); err != nil {
		t.Fatal(err)
	}
	if len(genres) != 2 || genres[0] != "Pop" {
		t.Errorf("genres = %v", genres)
	}
	if imageJSON == "" {
		t.Error("image keys were not cached")
	}

	var roles []string
	rows, err := st.SQL().Query(`
		SELECT ta.role FROM track_artists ta
		JOIN tracks t ON t.id = ta.track_id
		WHERE t.jellyfin_id = 'item-a' ORDER BY ta.role`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, role)
	}
	rows.Close()
	if len(roles) < 2 {
		t.Errorf("artist roles = %v", roles)
	}
	if got := func() int {
		var n int
		if err := st.SQL().QueryRow(`
			SELECT COUNT(*) FROM track_genres tg
			JOIN tracks t ON t.id = tg.track_id
			WHERE t.jellyfin_id = 'item-a'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}(); got != 2 {
		t.Errorf("genre rows = %d", got)
	}

	// A metadata-only change updates catalog_revision but not media_revision.
	beforeCatalog, beforeMedia := catalogRev, mediaRev
	fake.items[0]["Name"] = "Alpha Renamed"
	fake.items[0]["ImageTags"].(map[string]string)["Primary"] = "tag-a2"
	if err := service.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := st.SQL().QueryRow(`
		SELECT catalog_revision, media_revision FROM tracks WHERE jellyfin_id = 'item-a'`).
		Scan(&catalogRev, &mediaRev); err != nil {
		t.Fatal(err)
	}
	if catalogRev == beforeCatalog {
		t.Error("catalog revision did not change")
	}
	if mediaRev != beforeMedia {
		t.Error("media revision changed for metadata-only update")
	}
}

func TestMissingItemsDeactivateAfterTwoCompleteScans(t *testing.T) {
	items := []catalogTestItem{
		testItem("item-a", "Alpha", "album-a", "First", "tag-a"),
		testItem("item-b", "Beta", "album-b", "Second", "tag-b"),
	}
	fake := &fakeJellyfin{items: items}
	service, st := newCatalogService(t, fake, 10)
	ctx := context.Background()
	if err := service.Sync(ctx); err != nil {
		t.Fatal(err)
	}

	fake.items = []catalogTestItem{items[0]}
	if err := service.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	active, missed := trackState(t, st, "item-b")
	if !active || missed != 1 {
		t.Fatalf("after first miss active=%v missed=%d", active, missed)
	}

	if err := service.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	active, missed = trackState(t, st, "item-b")
	if active || missed != 2 {
		t.Fatalf("after second miss active=%v missed=%d", active, missed)
	}

	fake.items = items
	if err := service.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	active, missed = trackState(t, st, "item-b")
	if !active || missed != 0 {
		t.Fatalf("after reappearance active=%v missed=%d", active, missed)
	}
}

func TestPartialScanDoesNotAgeTracks(t *testing.T) {
	items := []catalogTestItem{
		testItem("item-a", "Alpha", "album-a", "First", "tag-a"),
		testItem("item-b", "Beta", "album-b", "Second", "tag-b"),
	}
	fake := &fakeJellyfin{items: items}
	service, st := newCatalogService(t, fake, 2)
	ctx := context.Background()
	if err := service.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	beforeActive, beforeMissed := trackState(t, st, "item-b")

	fake.items = append(items, testItem("item-c", "Gamma", "album-c", "Third", "tag-c"))
	fake.failAtStart = 2
	if err := service.Sync(ctx); err == nil {
		t.Fatal("partial scan unexpectedly succeeded")
	}
	active, missed := trackState(t, st, "item-b")
	if active != beforeActive || missed != beforeMissed {
		t.Errorf("partial scan aged track: active=%v missed=%d", active, missed)
	}
	if status := service.Status(); status.State != "degraded" {
		t.Errorf("status after partial scan = %+v", status)
	}

	// Recover and run a complete scan.
	fake.failAtStart = -1
	if err := service.Sync(ctx); err != nil {
		t.Fatalf("recovery sync: %v", err)
	}
	if status := service.Status(); status.State != "ready" || status.Tracks != 3 {
		t.Errorf("recovered status = %+v", status)
	}
}

func trackState(t *testing.T, st *store.Store, jellyfinID string) (bool, int) {
	t.Helper()
	var active, missed int
	if err := st.SQL().QueryRow(`
		SELECT catalog_active, missed_scans FROM tracks WHERE jellyfin_id = ?`, jellyfinID).
		Scan(&active, &missed); err != nil {
		t.Fatalf("track %s: %v", jellyfinID, err)
	}
	return active == 1, missed
}
