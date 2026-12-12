package fake

import (
	"net/http"
	"strings"
	"testing"
)

func TestCatalogVisibilityAndProjectionIDs(t *testing.T) {
	f := newFixture(t)
	userToken, _ := f.login(t, "Test One", "fixture-usr-1")
	user2Token, _ := f.login(t, "Test Two", "fixture-usr-2")

	resp, data := do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicAlbum,Audio&recursive=true", userToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("items status = %d", resp.StatusCode)
	}
	all := decode[itemsResult](t, data)
	if all.TotalRecordCount != 8 || len(all.Items) != 8 {
		t.Fatalf("user 1 total = %d items=%d, want 8", all.TotalRecordCount, len(all.Items))
	}
	for _, item := range all.Items {
		if strings.HasPrefix(item.ID, "art-") || strings.HasPrefix(item.ID, "alb-") || strings.HasPrefix(item.ID, "trk-") {
			t.Fatalf("upstream item leaked an app alias: %q", item.ID)
		}
		if item.Type == "MusicAlbum" {
			if len(item.AlbumArtists) != 1 {
				t.Fatalf("album %s has no album artist", item.ID)
			}
			if strings.HasPrefix(item.AlbumArtists[0].ID, "art-") {
				t.Fatalf("album artist leaked app alias: %q", item.AlbumArtists[0].ID)
			}
			if item.AlbumArtists[0].ID != "jf-albumartist-a" && item.AlbumArtists[0].ID != "jf-albumartist-b" && item.AlbumArtists[0].ID != "jf-albumartist-h" {
				t.Fatalf("unexpected album artist ID %q", item.AlbumArtists[0].ID)
			}
		}
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicAlbum,Audio&recursive=true", user2Token, nil)
	visible2 := decode[itemsResult](t, data)
	if visible2.TotalRecordCount != 6 {
		t.Fatalf("user 2 total = %d, want 6 (hidden album and track absent)", visible2.TotalRecordCount)
	}
	for _, item := range visible2.Items {
		if item.ID == "jf-alb-h" || item.ID == "jf-track-h1" {
			t.Fatalf("hidden item leaked to user 2: %s", item.ID)
		}
	}

	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-alb-h", user2Token, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden album detail status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-track-h1", user2Token, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden track detail status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items?parentId=jf-alb-h&includeItemTypes=Audio", user2Token, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden parent status = %d, want 403", resp.StatusCode)
	}
}

func TestCatalogFiltersAndPaging(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")

	resp, data := do(t, http.MethodGet, f.server.URL+"/Items?parentId=jf-alb-a&includeItemTypes=Audio&sortBy=ParentIndexNumber,IndexNumber&sortOrder=Ascending", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album tracks status = %d", resp.StatusCode)
	}
	tracks := decode[itemsResult](t, data)
	if tracks.TotalRecordCount != 2 || len(tracks.Items) != 2 {
		t.Fatalf("album tracks = %+v", tracks)
	}
	if tracks.Items[0].ID != "jf-track-a1" || tracks.Items[1].ID != "jf-track-a2" {
		t.Fatalf("album order = %v", []string{tracks.Items[0].ID, tracks.Items[1].ID})
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&genres=ambient%20pop", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("genre filter status = %d", resp.StatusCode)
	}
	genre := decode[itemsResult](t, data)
	if genre.TotalRecordCount != 3 { // A1, A2, H1
		t.Fatalf("genre filter total = %d, want 3", genre.TotalRecordCount)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&filters=IsFavorite", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("favorite filter status = %d", resp.StatusCode)
	}
	favorites := decode[itemsResult](t, data)
	if favorites.TotalRecordCount != 1 || favorites.Items[0].ID != "jf-track-a1" {
		t.Fatalf("favorite filter = %+v", favorites)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&genreIds=gen-a", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("genre ID filter status = %d", resp.StatusCode)
	}
	byGenreID := decode[itemsResult](t, data)
	if byGenreID.TotalRecordCount != 3 {
		t.Fatalf("genre ID filter total = %d, want 3", byGenreID.TotalRecordCount)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicAlbum&albumArtistIds=jf-albumartist-a", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artist filter status = %d", resp.StatusCode)
	}
	byAlbumArtist := decode[itemsResult](t, data)
	if byAlbumArtist.TotalRecordCount != 1 || byAlbumArtist.Items[0].ID != "jf-alb-a" {
		t.Fatalf("albumArtistIds filter = %+v", byAlbumArtist)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&artistIds=artist-b", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("track artist filter status = %d", resp.StatusCode)
	}
	byTrackArtist := decode[itemsResult](t, data)
	if byTrackArtist.TotalRecordCount != 2 {
		t.Fatalf("artistIds filter total = %d, want 2", byTrackArtist.TotalRecordCount)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicAlbum&limit=1&startIndex=1&sortBy=SortName", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("paging status = %d", resp.StatusCode)
	}
	page := decode[itemsResult](t, data)
	if page.TotalRecordCount != 3 || len(page.Items) != 1 || page.StartIndex != 1 {
		t.Fatalf("paging = %+v", page)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=NotARealType", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown type status = %d", resp.StatusCode)
	}
	empty := decode[itemsResult](t, data)
	if empty.TotalRecordCount != 0 || len(empty.Items) != 0 {
		t.Fatalf("unknown type = %+v", empty)
	}
}

func TestPersonsAndSearchUseSeparateUpstreamIDs(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")

	resp, data := do(t, http.MethodGet, f.server.URL+"/Persons?personTypes=AlbumArtist", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("persons status = %d", resp.StatusCode)
	}
	persons := decode[itemsResult](t, data)
	if persons.TotalRecordCount != 3 {
		t.Fatalf("persons total = %d, want 3", persons.TotalRecordCount)
	}
	for _, person := range persons.Items {
		if !strings.HasPrefix(person.ID, "person-") {
			t.Fatalf("person ID = %q, want person-*", person.ID)
		}
		if strings.HasPrefix(person.ID, "art-") {
			t.Fatalf("person ID leaked app artist alias: %q", person.ID)
		}
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicArtist", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artist items status = %d", resp.StatusCode)
	}
	artistItems := decode[itemsResult](t, data)
	for _, artist := range artistItems.Items {
		if !strings.HasPrefix(artist.ID, "artist-") {
			t.Fatalf("artist item ID = %q, want artist-*", artist.ID)
		}
		if strings.HasPrefix(artist.ID, "person-") || strings.HasPrefix(artist.ID, "art-") {
			t.Fatalf("artist item ID used a person or app alias: %q", artist.ID)
		}
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Search/Hints?searchTerm=Artist&includeItemTypes=MusicArtist", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search hints status = %d", resp.StatusCode)
	}
	hints := decode[searchHintResult](t, data)
	if len(hints.SearchHints) == 0 {
		t.Fatal("no artist hints")
	}
	for _, hint := range hints.SearchHints {
		if hint.Type != "MusicArtist" {
			t.Fatalf("hint type = %q", hint.Type)
		}
		if !strings.HasPrefix(hint.ItemID, "artist-") {
			t.Fatalf("hint artist ID = %q, want artist-*", hint.ItemID)
		}
		if strings.HasPrefix(hint.ItemID, "person-") || strings.HasPrefix(hint.ItemID, "art-") {
			t.Fatalf("hint used a person or app alias: %q", hint.ItemID)
		}
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Search/Hints?searchTerm=Ambient", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("genre search status = %d", resp.StatusCode)
	}
	genreHints := decode[searchHintResult](t, data)
	if genreHints.TotalRecordCount == 0 {
		t.Fatal("genre search found no items")
	}
}

func TestImagesAndMissingArt(t *testing.T) {
	f := newFixture(t)
	token, _ := f.login(t, "Test One", "fixture-usr-1")
	user2, _ := f.login(t, "Test Two", "fixture-usr-2")

	resp, data := do(t, http.MethodGet, f.server.URL+"/Items/jf-alb-a/Images/Primary?tag=tag-a", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("art status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("art content type = %q", got)
	}
	if len(data) == 0 {
		t.Fatal("art body is empty")
	}

	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-alb-b/Images/Primary", token, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing art status = %d, want 404", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-alb-h/Images/Primary", user2, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden art status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-alb-a/Images/Primary?tag=stale", token, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stale tag status = %d, want 404", resp.StatusCode)
	}
}
