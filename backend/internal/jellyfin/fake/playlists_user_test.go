package fake

import (
	"net/http"
	"testing"
)

type fakePlaylistEntryPage struct {
	Items []struct {
		ID             string `json:"Id"`
		PlaylistItemID string `json:"PlaylistItemId"`
	} `json:"Items"`
	TotalRecordCount int `json:"TotalRecordCount"`
}

type fakePlaylistCreated struct {
	ID string `json:"Id"`
}

func playlistEntriesFor(t *testing.T, base, token, playlistID string) fakePlaylistEntryPage {
	t.Helper()
	resp, data := do(t, http.MethodGet, base+"/Playlists/"+playlistID+"/Items?limit=100", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("playlist entries status = %d: %s", resp.StatusCode, string(data))
	}
	return decode[fakePlaylistEntryPage](t, data)
}

func playlistEntryTrackIDs(page fakePlaylistEntryPage) []string {
	out := make([]string, len(page.Items))
	for index, item := range page.Items {
		out[index] = item.ID
	}
	return out
}

func createFakePlaylist(t *testing.T, base, token string, ids []string) string {
	t.Helper()
	var body string
	for index, id := range ids {
		if index > 0 {
			body += ","
		}
		body += `"` + id + `"`
	}
	resp, data := do(t, http.MethodPost, base+"/Playlists", token, []byte(
		`{"Name":"Visibility","Ids":[`+body+`],"MediaType":"Audio","IsPublic":true}`,
	))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create playlist status = %d: %s", resp.StatusCode, string(data))
	}
	return decode[fakePlaylistCreated](t, data).ID
}

// TestPlaylistEntriesAndMovesFollowJellyfinVisibility proves the fake filters
// entries like Jellyfin and maps a move index over visible entries, not over
// the full linked list.
func TestPlaylistEntriesAndMovesFollowJellyfinVisibility(t *testing.T) {
	f := newFixture(t)
	token1, _ := f.login(t, "Test One", "fixture-usr-1")
	token2, user2 := f.login(t, "Test Two", "fixture-usr-2")

	playlistID := createFakePlaylist(t, f.server.URL, token1, []string{"jf-track-a1", "jf-track-h1", "jf-track-a2"})
	if !f.handler.SharePlaylist(playlistID, user2, true) {
		t.Fatal("could not share fake playlist")
	}

	owner := playlistEntriesFor(t, f.server.URL, token1, playlistID)
	if got := playlistEntryTrackIDs(owner); len(got) != 3 {
		t.Fatalf("owner entries = %v", got)
	}
	visible := playlistEntriesFor(t, f.server.URL, token2, playlistID)
	got := playlistEntryTrackIDs(visible)
	if len(got) != 2 || got[0] != "jf-track-a1" || got[1] != "jf-track-a2" {
		t.Fatalf("user 2 entries = %v, want the hidden entry filtered", got)
	}

	// The second visible entry (a2) moves to the front. Jellyfin takes the
	// visible index; the hidden entry must stay between a1 and a2 upstream.
	moveURL := f.server.URL + "/Playlists/" + playlistID + "/Items/" + visible.Items[1].PlaylistItemID + "/Move/0"
	resp, data := do(t, http.MethodPost, moveURL, token2, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("move status = %d: %s", resp.StatusCode, string(data))
	}
	got = playlistEntryTrackIDs(playlistEntriesFor(t, f.server.URL, token2, playlistID))
	if len(got) != 2 || got[0] != "jf-track-a2" || got[1] != "jf-track-a1" {
		t.Fatalf("user 2 after move = %v", got)
	}
	got = playlistEntryTrackIDs(playlistEntriesFor(t, f.server.URL, token1, playlistID))
	if len(got) != 3 || got[0] != "jf-track-a2" || got[1] != "jf-track-a1" || got[2] != "jf-track-h1" {
		t.Fatalf("owner after move = %v", got)
	}

	// The downstream Jellyfin quirk: moving the first visible entry down one
	// lands after the following hidden entry, so the visible order is
	// unchanged. The app refuses positional edits in this state instead of
	// silently doing nothing.
	quirkID := createFakePlaylist(t, f.server.URL, token1, []string{"jf-track-a1", "jf-track-h1", "jf-track-a2"})
	if !f.handler.SharePlaylist(quirkID, user2, true) {
		t.Fatal("could not share quirk playlist")
	}
	quirkVisible := playlistEntriesFor(t, f.server.URL, token2, quirkID)
	resp, data = do(t, http.MethodPost, f.server.URL+"/Playlists/"+quirkID+"/Items/"+quirkVisible.Items[0].PlaylistItemID+"/Move/1", token2, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("quirk move status = %d: %s", resp.StatusCode, string(data))
	}
	got = playlistEntryTrackIDs(playlistEntriesFor(t, f.server.URL, token2, quirkID))
	if len(got) != 2 || got[0] != "jf-track-a1" || got[1] != "jf-track-a2" {
		t.Fatalf("quirk visible order = %v, want unchanged", got)
	}

	// Add position indexes the full linked list, not the visible list. This is
	// why the app only accepts a position when every entry is visible.
	positionID := createFakePlaylist(t, f.server.URL, token1, []string{"jf-track-a1", "jf-track-h1", "jf-track-a2"})
	if !f.handler.SharePlaylist(positionID, user2, true) {
		t.Fatal("could not share position playlist")
	}
	resp, data = do(t, http.MethodPost, f.server.URL+"/Playlists/"+positionID+"/Items?ids=jf-track-b1&position=1", token2, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("add position status = %d: %s", resp.StatusCode, string(data))
	}
	got = playlistEntryTrackIDs(playlistEntriesFor(t, f.server.URL, token1, positionID))
	if len(got) != 4 || got[0] != "jf-track-a1" || got[1] != "jf-track-b1" || got[2] != "jf-track-h1" || got[3] != "jf-track-a2" {
		t.Fatalf("full order after position add = %v", got)
	}
	got = playlistEntryTrackIDs(playlistEntriesFor(t, f.server.URL, token2, positionID))
	if len(got) != 3 || got[0] != "jf-track-a1" || got[1] != "jf-track-b1" || got[2] != "jf-track-a2" {
		t.Fatalf("visible order after position add = %v", got)
	}
}
