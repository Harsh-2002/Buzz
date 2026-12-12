package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func rankingProjection() *catalog.Projection {
	return &catalog.Projection{
		Albums:        make(map[string]*catalog.Album),
		Tracks:        make(map[string]*catalog.Track),
		Artists:       make(map[string]*catalog.Artist),
		Genres:        make(map[string]*catalog.Genre),
		TracksByAlbum: make(map[string][]*catalog.Track),
	}
}

func addRankingTrack(p *catalog.Projection, id, albumID, artistID string, artistIDs, genres []string) *catalog.Track {
	album := p.Albums[albumID]
	if album == nil {
		album = &catalog.Album{
			ID: albumID, Title: "Album " + albumID, ArtistID: artistID,
			Year: 2024, GenreIDs: append([]string(nil), genres...), ArtTag: "tag-" + albumID,
		}
		p.Albums[albumID] = album
	}
	track := &catalog.Track{
		ID: id, AlbumID: albumID, AlbumTitle: album.Title,
		ArtistID: artistID, ArtistIDs: append([]string(nil), artistIDs...),
		AlbumArtistID: album.ArtistID, ArtistName: "Artist " + artistID,
		Title: "Track " + id, GenreIDs: append([]string(nil), genres...), ArtTag: album.ArtTag,
	}
	p.Tracks[id] = track
	p.TracksByAlbum[albumID] = append(p.TracksByAlbum[albumID], track)
	return track
}

func rankingIDs(items []recs.Scored) string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Track.ID)
	}
	return strings.Join(ids, ",")
}

func hasSignal(signals []string, want string) bool {
	for _, signal := range signals {
		if signal == want {
			return true
		}
	}
	return false
}

func fixedBaseline() recs.BaselineOptions {
	return recs.BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true}
}

func TestRecommendationSparseTagsKeepArtistNeighbours(t *testing.T) {
	p := rankingProjection()
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, nil)
	addRankingTrack(p, "trk-album", "alb-album", "art-seed", []string{"art-seed"}, nil)
	addRankingTrack(p, "trk-track", "alb-track", "art-feature", []string{"art-feature", "art-seed"}, nil)
	addRankingTrack(p, "trk-unrelated", "alb-unrelated", "art-other", []string{"art-other"}, nil)

	cat := recs.NewCatalogFromProjection(p)
	excluded := recommendationExclusions(p, seed, nil, nil, nil, time.Now().UTC())
	items := recs.BaselineSeedRank(cat, seed.ID, excluded, nil, 10, fixedBaseline())

	if got := rankingIDs(items); got != "trk-album,trk-track" {
		t.Fatalf("sparse-tag candidates = %s", got)
	}
	for _, item := range items {
		if !hasSignal(item.SignalTexts(3), "Same artist") {
			t.Fatalf("%s lacks the shared-artist signal: %+v", item.Track.ID, item.Contributions)
		}
		if hasSignal(item.SignalTexts(3), "Often played through") {
			t.Fatalf("%s claims a play that never happened: %+v", item.Track.ID, item.Contributions)
		}
	}
}

func TestRecommendationCompletionSignalRequiresActualRepeats(t *testing.T) {
	p := rankingProjection()
	p.Genres["gen-1"] = &catalog.Genre{ID: "gen-1", Name: "Ambient"}
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-1"})
	for _, id := range []string{"trk-no-history", "trk-played", "trk-mostly-skipped", "trk-one-complete", "trk-skip-only"} {
		addRankingTrack(p, id, "alb-"+id, "art-"+id, []string{"art-" + id}, []string{"gen-1"})
	}
	stats := map[string]recs.TrackStat{
		"trk-played":         {Starts: 4, Completes: 3},
		"trk-mostly-skipped": {Starts: 4, Completes: 1},
		"trk-one-complete":   {Starts: 1, Completes: 1},
		"trk-skip-only":      {Starts: 2, Completes: 0},
	}
	cat := recs.NewCatalogFromProjection(p)
	excluded := recommendationExclusions(p, seed, nil, nil, nil, time.Now().UTC())
	items := recs.BaselineSeedRank(cat, seed.ID, excluded, stats, 10, fixedBaseline())

	signals := make(map[string][]string, len(items))
	for _, item := range items {
		signals[item.Track.ID] = item.SignalTexts(3)
	}
	for _, id := range []string{"trk-no-history", "trk-mostly-skipped", "trk-one-complete", "trk-skip-only"} {
		if hasSignal(signals[id], "Often played through") {
			t.Fatalf("%s claims completion from %+v", id, stats[id])
		}
	}
	if !hasSignal(signals["trk-played"], "Often played through") {
		t.Fatalf("trk-played lacks the repeat completion signal: %+v", signals["trk-played"])
	}
}

func TestRecommendationExclusionsUseLastTenDistinctPlays(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	p := rankingProjection()
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-1"})
	addRankingTrack(p, "trk-seed-2", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-1"})
	addRankingTrack(p, "trk-blocked-1", "alb-blocked", "art-blocked", []string{"art-blocked"}, []string{"gen-1"})
	addRankingTrack(p, "trk-blocked-2", "alb-blocked", "art-blocked", []string{"art-blocked"}, []string{"gen-1"})
	addRankingTrack(p, "trk-blocked-track", "alb-blocked-track", "art-blocked-track", []string{"art-blocked-track"}, []string{"gen-1"})

	history := []store.HistoryEvent{
		{EventID: "evt-1", TrackID: "trk-1", Event: "start", At: now.Add(-7 * time.Hour)},
		{EventID: "evt-2", TrackID: "trk-1", Event: "complete", At: now.Add(-7*time.Hour + 30*time.Second)},
		{EventID: "evt-3", TrackID: "trk-2", Event: "start", At: now.Add(-8 * time.Hour)},
		{EventID: "evt-4", TrackID: "trk-3", Event: "start", At: now.Add(-9 * time.Hour)},
		{EventID: "evt-5", TrackID: "trk-4", Event: "start", At: now.Add(-10 * time.Hour)},
		{EventID: "evt-6", TrackID: "trk-5", Event: "start", At: now.Add(-11 * time.Hour)},
		{EventID: "evt-7", TrackID: "trk-6", Event: "start", At: now.Add(-12 * time.Hour)},
		{EventID: "evt-8", TrackID: "trk-7", Event: "start", At: now.Add(-13 * time.Hour)},
		{EventID: "evt-9", TrackID: "trk-8", Event: "start", At: now.Add(-14 * time.Hour)},
		{EventID: "evt-10", TrackID: "trk-9", Event: "start", At: now.Add(-15 * time.Hour)},
		{EventID: "evt-11", TrackID: "trk-10", Event: "start", At: now.Add(-16 * time.Hour)},
		{EventID: "evt-12", TrackID: "trk-11", Event: "start", At: now.Add(-17 * time.Hour)},
		{EventID: "evt-13", TrackID: "trk-12", Event: "start", At: now.Add(-18 * time.Hour)},
		{EventID: "evt-14", TrackID: "trk-recent-play", Event: "start", At: now.Add(-time.Hour)},
		{EventID: "evt-15", TrackID: "trk-recent-skip", Event: "skip", At: now.Add(-2 * time.Hour)},
		{EventID: "evt-16", TrackID: "trk-old-skip", Event: "skip", At: now.Add(-7 * time.Hour)},
	}
	feedback := []store.Feedback{
		{Action: "less_like_this", ItemID: "alb-blocked"},
		{Action: "less_like_this", ItemID: "trk-blocked-track"},
	}

	excluded := recommendationExclusions(p, seed, []string{"trk-requested"}, history, feedback, now)

	for _, id := range []string{
		"trk-seed", "trk-seed-2", "trk-requested", "trk-blocked-1", "trk-blocked-2",
		"trk-blocked-track", "trk-recent-play", "trk-recent-skip",
	} {
		if !excluded[id] {
			t.Errorf("%s should be excluded", id)
		}
	}
	for i := 1; i <= 9; i++ {
		id := fmt.Sprintf("trk-%d", i)
		if !excluded[id] {
			t.Errorf("%s is one of the last ten distinct plays and should be excluded", id)
		}
	}
	for _, id := range []string{"trk-10", "trk-11", "trk-12", "trk-old-skip"} {
		if excluded[id] {
			t.Errorf("%s is older than the last ten plays and should stay eligible", id)
		}
	}
}

func TestRecommendationDiversityCapsSmallLibrary(t *testing.T) {
	p := rankingProjection()
	p.Genres["gen-1"] = &catalog.Genre{ID: "gen-1", Name: "Ambient"}
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-1"})
	addRankingTrack(p, "trk-a1", "alb-a1", "art-a", []string{"art-a"}, []string{"gen-1"})
	addRankingTrack(p, "trk-a2", "alb-a1", "art-a", []string{"art-a"}, []string{"gen-1"})
	addRankingTrack(p, "trk-a3", "alb-a2", "art-a", []string{"art-a"}, []string{"gen-1"})
	addRankingTrack(p, "trk-a4", "alb-a3", "art-a", []string{"art-a"}, []string{"gen-1"})
	addRankingTrack(p, "trk-b", "alb-b", "art-b", []string{"art-b"}, []string{"gen-1"})
	addRankingTrack(p, "trk-c", "alb-c", "art-c", []string{"art-c"}, []string{"gen-1"})

	cat := recs.NewCatalogFromProjection(p)
	excluded := recommendationExclusions(p, seed, nil, nil, nil, time.Now().UTC())
	items := recs.BaselineSeedRank(cat, seed.ID, excluded, nil, 10, fixedBaseline())

	if got := rankingIDs(items); got != "trk-a1,trk-a3,trk-b,trk-c" {
		t.Fatalf("diversity caps = %s", got)
	}
	perArtist := make(map[string]int)
	perAlbum := make(map[string]bool)
	for _, item := range items {
		perArtist[item.Track.ArtistID]++
		if perAlbum[item.Track.AlbumID] && item.Track.AlbumID != "" {
			t.Fatalf("album repeated: %s", item.Track.AlbumID)
		}
		perAlbum[item.Track.AlbumID] = true
	}
	for artist, count := range perArtist {
		if count > recommendationTracksPerArtist {
			t.Fatalf("artist %s appeared %d times", artist, count)
		}
	}
}

func TestHybridRankIsExplainedAndDeterministic(t *testing.T) {
	p := rankingProjection()
	p.Genres["gen-1"] = &catalog.Genre{ID: "gen-1", Name: "Ambient"}
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-1"})
	for i := 0; i < 6; i++ {
		addRankingTrack(p, fmt.Sprintf("trk-%d", i), fmt.Sprintf("alb-%d", i), fmt.Sprintf("art-%d", i),
			[]string{fmt.Sprintf("art-%d", i)}, []string{"gen-1"})
	}
	cat := recs.NewCatalogFromProjection(p)
	engine := recs.NewEngine(recs.Config{Mode: recs.ModeHybrid, Exploration: 0})
	req := recs.RankRequest{Catalog: cat, SeedID: seed.ID, Limit: 4, Now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	first := engine.Rank(req)
	second := engine.Rank(req)
	if rankingIDs(first) != rankingIDs(second) {
		t.Fatalf("rank is not deterministic: %s vs %s", rankingIDs(first), rankingIDs(second))
	}
	for _, item := range first {
		if len(item.SignalTexts(3)) == 0 {
			t.Fatalf("%s has no explainable signal: %+v", item.Track.ID, item.Contributions)
		}
	}
}

func TestRecentlyPlayedTracksIsNewestFirst(t *testing.T) {
	p := rankingProjection()
	for i := 0; i < 7; i++ {
		addRankingTrack(p, fmt.Sprintf("trk-r%d", i), fmt.Sprintf("alb-r%d", i), fmt.Sprintf("art-r%d", i),
			[]string{fmt.Sprintf("art-r%d", i)}, nil)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	history := make([]store.HistoryEvent, 0, 7)
	for i := 0; i < 7; i++ {
		history = append(history, store.HistoryEvent{
			EventID: fmt.Sprintf("evt-r%d", i), TrackID: fmt.Sprintf("trk-r%d", i),
			Event: "start", At: now.Add(time.Duration(i) * time.Minute),
		})
	}
	got := recentlyPlayedTracks(p, history, 4)
	want := []string{"trk-r6", "trk-r5", "trk-r4", "trk-r3"}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("recently played[%d] = %s, want %s", i, got[i].ID, want[i])
		}
	}
}

func TestSeedGenresComeFromTrackBeforeAlbum(t *testing.T) {
	p := rankingProjection()
	p.Genres["gen-album"] = &catalog.Genre{ID: "gen-album", Name: "Album Genre"}
	p.Genres["gen-track"] = &catalog.Genre{ID: "gen-track", Name: "Track Genre"}
	seed := addRankingTrack(p, "trk-seed", "alb-seed", "art-seed", []string{"art-seed"}, []string{"gen-track"})
	p.Albums["alb-seed"].GenreIDs = []string{"gen-album"}
	addRankingTrack(p, "trk-track-genre", "alb-track", "art-other", []string{"art-other"}, []string{"gen-track"})
	addRankingTrack(p, "trk-album-genre", "alb-album", "art-third", []string{"art-third"}, []string{"gen-album"})
	cat := recs.NewCatalogFromProjection(p)
	excluded := recommendationExclusions(p, seed, nil, nil, nil, time.Now().UTC())
	items := recs.BaselineSeedRank(cat, seed.ID, excluded, nil, 10,
		recs.BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true})
	found := false
	for _, item := range items {
		if item.Track.ID == "trk-track-genre" {
			found = true
		}
	}
	if !found {
		t.Fatalf("track genre seed did not reach its genre neighbour: %s", rankingIDs(items))
	}
}
