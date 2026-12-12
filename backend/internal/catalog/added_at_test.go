package catalog

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

// The fake Jellyfin omits DateCreated unless the request names it, as a real
// server does. Every album and track must still come out with its added date.
func TestProjectionRequestsAndReadsDateCreated(t *testing.T) {
	a, _ := canonicalProjection(t)
	want := map[string]time.Time{
		"alb-1": time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		"alb-2": time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
	}
	for id, date := range want {
		album := a.Albums[id]
		if album == nil || !album.AddedAt.Equal(date) {
			t.Fatalf("%s AddedAt = %v, want %v", id, album, date)
		}
	}
	for id, album := range a.Albums {
		if album.AddedAt.IsZero() {
			t.Fatalf("album %s has no added date", id)
		}
	}
	for id, track := range a.Tracks {
		if track.AddedAt.IsZero() {
			t.Fatalf("track %s has no added date", id)
		}
	}
}

// Every optional field the projection reads must be in the request's Fields.
func TestProjectionRequestsEveryOptionalFieldItReads(t *testing.T) {
	source := &recordingSource{}
	manager := NewManager(source, nil, time.Minute)
	t.Cleanup(manager.Close)
	if _, _, err := manager.Get(context.Background(), User{ID: "u", Token: "t", DeviceID: "d"}); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"DateCreated", "Genres", "MediaSources", "AlbumArtists", "ArtistItems"} {
		if !source.fields[field] {
			t.Fatalf("projection request omits %s: %v", field, source.fields)
		}
	}
}

type recordingSource struct{ fields map[string]bool }

func (s *recordingSource) UserViews(context.Context, string, string, string) ([]jellyfin.BaseItem, error) {
	return []jellyfin.BaseItem{{ID: "lib", Name: "Music", CollectionType: "music"}}, nil
}

func (s *recordingSource) Items(_ context.Context, _, _ string, params jellyfin.ItemsParams) (*jellyfin.ItemsPage, error) {
	s.fields = map[string]bool{}
	for _, field := range splitCSV(params.Fields) {
		s.fields[field] = true
	}
	return &jellyfin.ItemsPage{}, nil
}

func splitCSV(value string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(value); i++ {
		if i == len(value) || value[i] == ',' {
			if i > start {
				out = append(out, value[start:i])
			}
			start = i + 1
		}
	}
	return out
}

func dateItems(albumDate string, trackDates ...string) []jellyfin.BaseItem {
	items := []jellyfin.BaseItem{{
		ID: "alb", Type: "MusicAlbum", Name: "Album", DateCreated: albumDate,
		AlbumArtists: []jellyfin.NameID{{Name: "Artist", ID: "a1"}},
	}}
	for i, date := range trackDates {
		items = append(items, jellyfin.BaseItem{
			ID: "trk" + string(rune('a'+i)), Type: "Audio", Name: "Track", AlbumID: "alb",
			Album: "Album", DateCreated: date, RunTimeTicks: 10_000_000,
			ArtistItems: []jellyfin.NameID{{Name: "Artist", ID: "a1"}},
		})
	}
	return items
}

// An album with no DateCreated takes its newest track's date; a track with
// none takes its album's; a library with no dates keeps the zero value.
func TestAddedAtFallsBackBetweenAlbumAndTracks(t *testing.T) {
	manager := NewManager(&recordingSource{}, nil, time.Minute)
	t.Cleanup(manager.Close)

	p := manager.assemble("lib", "Music", "src", dateItems("", "2026-03-01T00:00:00Z", "2026-05-01T00:00:00Z", ""), false)
	album := p.AlbumBySource["alb"]
	want := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	if !album.AddedAt.Equal(want) {
		t.Fatalf("album AddedAt = %v, want newest track date %v", album.AddedAt, want)
	}
	for _, track := range p.TrackBySource {
		if track.AddedAt.IsZero() {
			t.Fatalf("track %s kept a zero date although its album has one", track.SourceID)
		}
	}
	if got := p.TrackBySource["trka"].AddedAt; !got.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("a track's own date must win over the album's: %v", got)
	}

	p = manager.assemble("lib", "Music", "src", dateItems("", "", ""), false)
	if !p.AlbumBySource["alb"].AddedAt.IsZero() {
		t.Fatal("no dates anywhere must stay the zero value, not a made-up date")
	}
	if p.AlbumBySource["alb"].AddedAt.Year() != 1 {
		t.Fatal("zero value expected")
	}
	// Unparseable text is also "no date".
	p = manager.assemble("lib", "Music", "src", dateItems("not a date"), false)
	if !p.AlbumBySource["alb"].AddedAt.IsZero() {
		t.Fatal("an unparseable date must be treated as missing")
	}
}

// A snapshot saved before dates were requested has the old version and zero
// dates; it must be discarded so the projection rebuilds with real dates.
func TestPreDateSnapshotVersionIsRejected(t *testing.T) {
	old := `{"Version":1,"Library":{"ID":"lib-a","SourceID":"lib"},"BuiltAt":"2026-12-01T00:00:00Z","SyncedAt":"2026-12-01T00:00:00Z"}`
	var p Projection
	if err := json.Unmarshal([]byte(old), &p); err == nil {
		t.Fatal("a version 1 snapshot (no added dates) must be rejected")
	}
	if snapshotVersion < 2 {
		t.Fatalf("snapshotVersion = %d, want >= 2", snapshotVersion)
	}
}
