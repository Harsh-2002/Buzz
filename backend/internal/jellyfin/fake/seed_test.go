package fake

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestCanonicalSharedSeed(t *testing.T) {
	seed, err := LoadSeed(canonicalSeedPath(t))
	if err != nil {
		t.Fatalf("LoadSeed: %v", err)
	}
	if seed.Library.AppID != "lib-music" || seed.Library.UpstreamID != "jf-lib-music" {
		t.Fatalf("library mapping = %+v", seed.Library)
	}
	if len(seed.Users) != 2 || len(seed.Artists) != 6 || len(seed.Genres) != 4 || len(seed.Albums) != 6 || len(seed.Tracks) != 24 {
		t.Fatalf("unexpected seed counts: users=%d artists=%d genres=%d albums=%d tracks=%d",
			len(seed.Users), len(seed.Artists), len(seed.Genres), len(seed.Albums), len(seed.Tracks))
	}
	for _, album := range seed.Albums {
		if !strings.HasPrefix(album.UpstreamID, "jf-album-") || strings.HasPrefix(album.UpstreamID, "alb-") {
			t.Fatalf("album upstream ID = %q, want jf-album-*", album.UpstreamID)
		}
		if !strings.HasPrefix(album.AlbumArtistID, "jf-albumartist-") {
			t.Fatalf("album artist upstream ID = %q, want jf-albumartist-*", album.AlbumArtistID)
		}
	}
	for _, track := range seed.Tracks {
		if !strings.HasPrefix(track.UpstreamID, "jf-track-") || strings.HasPrefix(track.UpstreamID, "trk-") {
			t.Fatalf("track upstream ID = %q, want jf-track-*", track.UpstreamID)
		}
		if !strings.HasPrefix(track.MediaSourceID, "jf-source-") || strings.HasPrefix(track.MediaSourceID, "src-") {
			t.Fatalf("track media source ID = %q, want jf-source-*", track.MediaSourceID)
		}
	}
	for _, user := range seed.Users {
		if !strings.HasPrefix(user.UpstreamID, "jf-user-") || strings.HasPrefix(user.UpstreamID, "usr-") {
			t.Fatalf("user upstream ID = %q, want jf-user-*", user.UpstreamID)
		}
	}

	artist := seed.Artists[0]
	if artist.AppID != "art-1" || artist.PersonID != "person-aster" || artist.ArtistItemID != "artist-alpha" {
		t.Fatalf("artist mapping = %+v", artist)
	}
	if artist.PersonID == artist.AppID || artist.ArtistItemID == artist.AppID {
		t.Fatal("fake upstream artist reused the app alias")
	}
	if seed.Albums[0].UpstreamID != "jf-album-001" || seed.Albums[0].AlbumArtistID != "jf-albumartist-001" {
		t.Fatalf("album mapping = %+v", seed.Albums[0])
	}
	if seed.Tracks[0].UpstreamID != "jf-track-101" || seed.Tracks[0].MediaSourceID != "jf-source-101" {
		t.Fatalf("track mapping = %+v", seed.Tracks[0])
	}
	if seed.Albums[3].ArtTag != "" {
		t.Fatalf("alb-4 should have no art, got %q", seed.Albums[3].ArtTag)
	}
	if unsupported := seed.Tracks[23]; unsupported.AppID != "trk-124" || unsupported.Playback.Supported || unsupported.Playback.Codec != "alac" {
		t.Fatalf("trk-124 playback = %+v", unsupported.Playback)
	}

	handler, err := NewHandler(seed)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := newServerForHandler(t, handler)
	f := &fixture{handler: handler, server: server, seed: seed}
	userA, _ := f.login(t, "Demo A", "fixture-usr-a")
	userB, _ := f.login(t, "Demo B", "fixture-usr-b")

	resp, data := do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&recursive=true&userId=jf-user-a", userA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user A tracks status = %d", resp.StatusCode)
	}
	userATracks := decode[itemsResult](t, data)
	if got := userATracks.TotalRecordCount; got != 24 {
		t.Fatalf("user A tracks = %d, want 24", got)
	}
	for _, track := range userATracks.Items {
		for _, item := range track.ArtistItems {
			if !strings.HasPrefix(item.ID, "artist-") {
				t.Fatalf("track %s artist item ID = %q, want artist-*", track.ID, item.ID)
			}
		}
		for _, item := range track.AlbumArtists {
			if !strings.HasPrefix(item.ID, "jf-albumartist-") {
				t.Fatalf("track %s album artist ID = %q, want jf-albumartist-*", track.ID, item.ID)
			}
		}
	}
	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&recursive=true&userId=jf-user-b", userB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user B tracks status = %d", resp.StatusCode)
	}
	if got := decode[itemsResult](t, data).TotalRecordCount; got != 19 {
		t.Fatalf("user B tracks = %d, want 19", got)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Persons?personTypes=AlbumArtist&userId=jf-user-b", userB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user B persons status = %d", resp.StatusCode)
	}
	persons := decode[itemsResult](t, data)
	if persons.TotalRecordCount != 5 {
		t.Fatalf("user B persons = %d, want 5", persons.TotalRecordCount)
	}
	for _, person := range persons.Items {
		if !strings.HasPrefix(person.ID, "person-") || strings.HasPrefix(person.ID, "art-") {
			t.Fatalf("person ID = %q", person.ID)
		}
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=MusicArtist&userId=jf-user-a", userA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artist items status = %d", resp.StatusCode)
	}
	for _, item := range decode[itemsResult](t, data).Items {
		if !strings.HasPrefix(item.ID, "artist-") {
			t.Fatalf("artist item ID = %q, want artist-*", item.ID)
		}
	}

	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-album-005?userId=jf-user-b", userB, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden canonical album status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-track-121?userId=jf-user-b", userB, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden canonical track status = %d, want 403", resp.StatusCode)
	}
	resp, _ = do(t, http.MethodGet, f.server.URL+"/Items/jf-album-004/Images/Primary", userA, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing canonical art status = %d, want 404", resp.StatusCode)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?includeItemTypes=Audio&filters=IsFavorite&userId=jf-user-a", userA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("canonical favorites status = %d", resp.StatusCode)
	}
	liked := decode[itemsResult](t, data)
	if liked.TotalRecordCount != 2 || liked.Items[0].ID != "jf-track-101" || liked.Items[1].ID != "jf-track-105" {
		t.Fatalf("canonical favorites = %+v", liked)
	}

	resp, data = do(t, http.MethodGet, f.server.URL+"/Items?parentId=jf-album-006&includeItemTypes=Audio&sortBy=ParentIndexNumber,IndexNumber&sortOrder=Ascending", userA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album 6 tracks status = %d", resp.StatusCode)
	}
	album6 := decode[itemsResult](t, data)
	if len(album6.Items) != 4 {
		t.Fatalf("album 6 tracks = %d, want 4", len(album6.Items))
	}
	want := []string{"jf-track-121", "jf-track-122", "jf-track-123", "jf-track-124"}
	for i, item := range album6.Items {
		if item.ID != want[i] {
			t.Fatalf("album 6 order[%d] = %q, want %q", i, item.ID, want[i])
		}
	}
	if album6.Items[1].ParentIndexNumber != 2 || album6.Items[2].ParentIndexNumber != 2 ||
		album6.Items[1].IndexNumber != 1 || album6.Items[2].IndexNumber != 1 {
		t.Fatalf("duplicate disc/track position was not preserved: %+v", album6.Items)
	}
}

func TestCanonicalUpstreamAuthAndPlaybackSeams(t *testing.T) {
	seedPath := canonicalSeedPath(t)
	seed, err := LoadSeed(seedPath)
	if err != nil {
		t.Fatalf("LoadSeed: %v", err)
	}
	handler, err := NewHandler(seed)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := newServerForHandler(t, handler)
	f := &fixture{handler: handler, server: server, seed: seed}

	// The fake authenticates with the documented synthetic credential, but
	// returns only the upstream user ID.
	token, userID := f.login(t, "Demo A", "fixture-usr-a")
	if userID != "jf-user-a" {
		t.Fatalf("login user ID = %q, want jf-user-a", userID)
	}
	if userID == "usr-a" {
		t.Fatal("login leaked the app user alias")
	}
	resp, data := do(t, http.MethodGet, f.server.URL+"/Users/Me", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/Users/Me status = %d", resp.StatusCode)
	}
	me := decode[userDTO](t, data)
	if me.ID != "jf-user-a" || !me.Policy.EnableMediaPlayback {
		t.Fatalf("/Users/Me = %+v", me)
	}

	// The scenario expects the app-owned opaque source alias src-101. The
	// upstream PlaybackInfo response must use the fakeUpstream media source ID.
	var doc struct {
		Scenarios struct {
			Playback struct {
				Direct struct {
					Expect struct {
						MediaSourceID string `json:"mediaSourceId"`
					} `json:"expect"`
				} `json:"direct"`
			} `json:"playback"`
		} `json:"scenarios"`
	}
	raw, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	appAlias := doc.Scenarios.Playback.Direct.Expect.MediaSourceID
	if appAlias == "" {
		t.Fatal("canonical scenario has no direct-play mediaSourceId")
	}
	if appAlias != "src-101" {
		t.Fatalf("scenario mediaSourceId = %q, want the documented app alias src-101", appAlias)
	}
	if appAlias == seed.Tracks[0].MediaSourceID {
		t.Fatalf("app alias %q must not be reused as the upstream media source", appAlias)
	}

	resp, data = do(t, http.MethodPost, f.server.URL+"/Items/jf-track-101/PlaybackInfo?userId=jf-user-a", token, []byte(`{}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PlaybackInfo status = %d: %s", resp.StatusCode, string(data))
	}
	var info struct {
		MediaSources []mediaSource `json:"MediaSources"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if len(info.MediaSources) != 1 {
		t.Fatalf("media sources = %d, want 1", len(info.MediaSources))
	}
	source := info.MediaSources[0]
	if source.ID != "jf-source-101" {
		t.Fatalf("upstream mediaSourceId = %q, want jf-source-101", source.ID)
	}
	if source.ID == appAlias {
		t.Fatal("upstream PlaybackInfo reused the app-owned source alias")
	}
	if !source.SupportsDirectPlay || source.Container != "mp3" {
		t.Fatalf("direct-play source = %+v", source)
	}
	if len(source.MediaStreams) != 1 || source.MediaStreams[0].Codec != "mp3" {
		t.Fatalf("media streams = %+v", source.MediaStreams)
	}
}

func TestSeedValidationRejectsUnsafeMappings(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Seed)
	}{
		{"artist reuses app alias", func(s *Seed) { s.Artists[0].PersonID = s.Artists[0].AppID }},
		{"duplicate track item", func(s *Seed) { s.Tracks[1].UpstreamID = s.Tracks[0].UpstreamID }},
		{"missing media source", func(s *Seed) { s.Tracks[0].MediaSourceID = "" }},
		{"unknown album", func(s *Seed) { s.Tracks[0].AlbumAppID = "alb-missing" }},
		{"user reuses app alias", func(s *Seed) { s.Users[0].UpstreamID = s.Users[0].AppID }},
		{"artist item equals person", func(s *Seed) { s.Artists[0].ArtistItemID = s.Artists[0].PersonID }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seed := testSeed()
			tc.mutate(&seed)
			if _, err := NewHandler(seed); err == nil {
				t.Fatal("NewHandler accepted an unsafe seed")
			}
		})
	}
}
