package recs

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func playlistRanker(contentOnly bool) PlaylistRankFunc {
	engine := NewEngine(Config{Mode: ModeHybrid})
	return func(cat *Catalog, profile *Profile, _ string, playlist []string, exclude map[string]bool, limit int) []string {
		return ids(engine.RankPlaylist(PlaylistRequest{
			Catalog: cat, Profile: profile, SeedIDs: playlist, Exclude: exclude,
			Limit: limit, Now: replayNow, ContentOnly: contentOnly,
		}))
	}
}

// lastTrackRanker is what a listener could already get without this feature:
// the existing "similar" scorer seeded from the playlist's last track.
func lastTrackRanker(cat *Catalog, profile *Profile, _ string, playlist []string, exclude map[string]bool, limit int) []string {
	seed := playlist[len(playlist)-1]
	skip := make(map[string]bool, len(exclude))
	for id := range exclude {
		skip[id] = true
	}
	return ids(BaselineSeedRank(cat, seed, skip, replayStats(profile), limit,
		BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true}))
}

// TestPlaylistGolden freezes the replay numbers and the evidence behind each
// claim: the playlist centroid beats the existing seed scorer with a positive
// CI lower bound; the personal term is NOT claimed to help, and the test
// guards that it never costs more than a small tolerance.
func TestPlaylistGolden(t *testing.T) {
	ds := GenerateDataset(homeConfig)
	last := EvaluatePlaylist(ds, lastTrackRanker, 20)
	content := EvaluatePlaylist(ds, playlistRanker(true), 20)
	hybrid := EvaluatePlaylist(ds, playlistRanker(false), 20)
	centroidLift := ComparePaired(content, last, 7)
	personalLift := ComparePaired(hybrid, content, 7)
	t.Logf("queries=%d", hybrid.Metrics.Queries)
	t.Logf("last-track seed scorer: NDCG10=%.4f Recall20=%.4f Hit5=%.4f", last.Metrics.NDCG10, last.Metrics.Recall20, last.Metrics.Hit5)
	t.Logf("playlist centroid:      NDCG10=%.4f Recall20=%.4f Hit5=%.4f", content.Metrics.NDCG10, content.Metrics.Recall20, content.Metrics.Hit5)
	t.Logf("centroid + profile:     NDCG10=%.4f Recall20=%.4f Hit5=%.4f", hybrid.Metrics.NDCG10, hybrid.Metrics.Recall20, hybrid.Metrics.Hit5)
	t.Logf("centroid vs last-track: mean=%.4f CI [%.4f, %.4f]", centroidLift.Mean, centroidLift.Lower, centroidLift.Upper)
	t.Logf("profile vs centroid:    mean=%.4f CI [%.4f, %.4f]", personalLift.Mean, personalLift.Lower, personalLift.Upper)

	if hybrid.Metrics.Queries < 30 {
		t.Fatalf("replay produced only %d playlist queries", hybrid.Metrics.Queries)
	}
	if !closeEnough(last.Metrics.NDCG10, playlistGoldenLast, 0.01) ||
		!closeEnough(content.Metrics.NDCG10, playlistGoldenContent, 0.01) ||
		!closeEnough(hybrid.Metrics.NDCG10, playlistGoldenHybrid, 0.01) {
		t.Fatalf("playlist golden moved: last=%.4f content=%.4f hybrid=%.4f",
			last.Metrics.NDCG10, content.Metrics.NDCG10, hybrid.Metrics.NDCG10)
	}
	if centroidLift.Lower <= 0 {
		t.Fatalf("playlist centroid lift over the seed scorer is not significant: %+v", centroidLift)
	}
	if hybrid.Metrics.NDCG10 < content.Metrics.NDCG10-0.03 {
		t.Fatalf("personal term costs too much: %.4f vs %.4f", hybrid.Metrics.NDCG10, content.Metrics.NDCG10)
	}
}

// Measured on the committed synthetic corpus (seed 42, 64 users, 1,600 tracks).
const (
	playlistGoldenLast    = 0.1918
	playlistGoldenContent = 0.3746
	playlistGoldenHybrid  = 0.3673
)

func playlistFixture(t *testing.T) (*Dataset, *Profile, []string) {
	t.Helper()
	ds := GenerateDataset(EvalConfig{Seed: 11, Users: 8, Tracks: 600, Artists: 60, Genres: 8})
	user := ds.Users[3]
	events := sortedEvents(user.Events)
	profile := BuildProfile(user.ID, ds.Catalog, events, user.Favorites, nil, ds.Now, defaultHalfLife)
	var playlist []string
	seen := map[string]bool{}
	for _, e := range events {
		if e.Event == "complete" && !seen[e.TrackID] {
			seen[e.TrackID] = true
			playlist = append(playlist, e.TrackID)
			if len(playlist) == 12 {
				break
			}
		}
	}
	if len(playlist) < 6 {
		t.Fatalf("fixture playlist too short: %d", len(playlist))
	}
	return ds, profile, playlist
}

func TestPlaylistSuggestionsAreExplainedDiverseAndDeterministic(t *testing.T) {
	ds, profile, playlist := playlistFixture(t)
	engine := NewEngine(Config{Mode: ModeHybrid, Exploration: 0.25})
	req := PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: playlist, Limit: 12, Now: ds.Now}
	first := engine.RankPlaylist(req)
	second := engine.RankPlaylist(req)
	if len(first) == 0 {
		t.Fatal("no suggestions")
	}
	if !reflect.DeepEqual(ids(first), ids(second)) {
		t.Fatal("suggestions are not deterministic (exploration must not apply)")
	}
	inPlaylist := make(map[string]bool)
	for _, id := range playlist {
		inPlaylist[id] = true
	}
	perArtist := map[string]int{}
	seen := map[string]bool{}
	for _, item := range first {
		if inPlaylist[item.Track.ID] {
			t.Fatalf("%s is already in the playlist", item.Track.ID)
		}
		if seen[item.Track.ID] {
			t.Fatalf("%s suggested twice", item.Track.ID)
		}
		seen[item.Track.ID] = true
		perArtist[item.Track.ArtistID]++
		if perArtist[item.Track.ArtistID] > 2 {
			t.Fatalf("artist %s has more than two suggestions", item.Track.ArtistID)
		}
		if item.Exploration {
			t.Fatalf("%s is an exploration slot", item.Track.ID)
		}
		if len(item.SignalTexts(3)) == 0 {
			t.Fatalf("%s has no computed signal", item.Track.ID)
		}
	}
}

func TestPlaylistSuggestionsIgnoreInvisibleAndEmptySeeds(t *testing.T) {
	ds, profile, playlist := playlistFixture(t)
	engine := NewEngine(Config{Mode: ModeHybrid})
	// A seed the catalog does not hold (hidden from this account) is ignored:
	// the result is exactly the result without it.
	withGhost := append([]string{"trk-hidden-from-this-account"}, playlist...)
	a := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: playlist, Limit: 10, Now: ds.Now})
	b := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: withGhost, Limit: 10, Now: ds.Now})
	if !reflect.DeepEqual(ids(a), ids(b)) {
		t.Fatal("an unknown seed changed the result")
	}
	if got := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: nil, Limit: 10, Now: ds.Now}); got != nil {
		t.Fatalf("empty playlist returned %d suggestions", len(got))
	}
	if got := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: []string{"nope"}, Limit: 10, Now: ds.Now}); got != nil {
		t.Fatalf("playlist of only invisible tracks returned %d suggestions", len(got))
	}
	// Exclusions are honoured.
	excluded := map[string]bool{ids(a)[0]: true}
	c := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: playlist, Exclude: excluded, Limit: 10, Now: ds.Now})
	for _, id := range ids(c) {
		if excluded[id] {
			t.Fatalf("excluded %s returned", id)
		}
	}
}

// A listener's skips must be able to demote a song the playlist otherwise
// favours. This is the term the replay cannot measure (its skips are random).
func TestPlaylistSuggestionsHonourSkips(t *testing.T) {
	ds, _, playlist := playlistFixture(t)
	engine := NewEngine(Config{Mode: ModeHybrid})
	plain := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, SeedIDs: playlist, Limit: 3, Now: ds.Now})
	if len(plain) == 0 {
		t.Fatal("no baseline suggestions")
	}
	target := plain[0].Track.ID
	events := []Event{}
	for i := 0; i < 6; i++ {
		events = append(events,
			Event{EventID: "s" + itoa(i), TrackID: target, Event: "start", At: ds.Now.Add(-time.Duration(i+2) * time.Hour)},
			Event{EventID: "k" + itoa(i), TrackID: target, Event: "skip", PositionMs: 3000, At: ds.Now.Add(-time.Duration(i+2)*time.Hour + 4*time.Second)})
	}
	// Give the profile real positive history too, so the ranking is personal.
	for i, id := range playlist {
		events = append(events, Event{EventID: "p" + itoa(i), TrackID: id, Event: "complete", At: ds.Now.Add(-time.Duration(i+20) * time.Hour)})
	}
	profile := BuildProfile("u", ds.Catalog, events, nil, nil, ds.Now, defaultHalfLife)
	personal := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: playlist, Limit: 12, Now: ds.Now})
	for i, item := range personal {
		if item.Track.ID == target && i < 3 {
			t.Fatalf("a track the listener skipped six times is still suggestion #%d", i+1)
		}
	}
}

func TestPlaylistSignalsStateComputedFacts(t *testing.T) {
	ds, profile, playlist := playlistFixture(t)
	engine := NewEngine(Config{Mode: ModeHybrid})
	out := engine.RankPlaylist(PlaylistRequest{Catalog: ds.Catalog, Profile: profile, SeedIDs: playlist, Limit: 12, Now: ds.Now})
	playlistArtists := map[string]bool{}
	for _, id := range playlist {
		for _, artist := range trackArtists(ds.Catalog.Tracks[id]) {
			playlistArtists[artist] = true
		}
	}
	for _, item := range out {
		for _, term := range item.Contributions {
			switch term.Code {
			case "playlist_artist":
				if term.Text != "" && !playlistArtists[item.Track.ArtistID] {
					t.Fatalf("%q claims a playlist artist for %s", term.Text, item.Track.ArtistID)
				}
			case "playlist_genre":
				if strings.HasPrefix(term.Text, "Shared genre: ") {
					name := strings.TrimPrefix(term.Text, "Shared genre: ")
					found := false
					for _, g := range trackGenres(ds.Catalog, item.Track) {
						if ds.Catalog.GenreName(g) == name {
							found = true
						}
					}
					if !found {
						t.Fatalf("%q is not a genre of %s", term.Text, item.Track.ID)
					}
				}
			case "playlist_similarity":
				if term.Text != "" && term.Value < 0.2 {
					t.Fatalf("similarity claim at %.2f", term.Value)
				}
			}
		}
	}
}

func TestSampleEvenlyIsDeterministicAndBounded(t *testing.T) {
	var all []string
	for i := 0; i < 500; i++ {
		all = append(all, "trk-"+itoa(i))
	}
	got := sampleEvenly(all, 120)
	if len(got) != 120 || got[0] != "trk-0" {
		t.Fatalf("sample = %d first=%s", len(got), got[0])
	}
	if !reflect.DeepEqual(got, sampleEvenly(all, 120)) {
		t.Fatal("sample is not deterministic")
	}
	if got := sampleEvenly(all[:50], 120); len(got) != 50 {
		t.Fatalf("short playlist sample = %d", len(got))
	}
}

func playlistBudgetInputs(playlistSize int) (*Catalog, *Profile, []string, time.Time) {
	ds := GenerateDataset(EvalConfig{Seed: 9, Users: 8, Tracks: 2325, Artists: 200, Genres: 12})
	cat := ds.Catalog
	user := ds.Users[2]
	events := sortedEvents(user.Events)
	profile := BuildProfile(user.ID, cat, events, user.Favorites, nil, ds.Now, defaultHalfLife)
	playlist := make([]string, 0, playlistSize)
	for _, id := range cat.TrackIDs {
		playlist = append(playlist, id)
		if len(playlist) == playlistSize {
			break
		}
	}
	return cat, profile, playlist, ds.Now
}

func BenchmarkRankPlaylist2325x500(b *testing.B) {
	cat, profile, playlist, now := playlistBudgetInputs(500)
	engine := NewEngine(Config{Mode: ModeHybrid})
	req := PlaylistRequest{Catalog: cat, Profile: profile, SeedIDs: playlist, Limit: 12, Now: now}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = engine.RankPlaylist(req)
	}
}

func TestPlaylistRankBudget(t *testing.T) {
	if raceEnabled {
		t.Skip("wall-clock budget is not meaningful under the race detector")
	}
	for _, size := range []int{20, 500} {
		cat, profile, playlist, now := playlistBudgetInputs(size)
		engine := NewEngine(Config{Mode: ModeHybrid})
		req := PlaylistRequest{Catalog: cat, Profile: profile, SeedIDs: playlist, Limit: 12, Now: now}
		_ = engine.RankPlaylist(req) // warm the per-profile caches, as a real second request would
		samples := make([]time.Duration, 25)
		for i := range samples {
			start := time.Now()
			_ = engine.RankPlaylist(req)
			samples[i] = time.Since(start)
		}
		sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
		p50, p95 := samples[len(samples)/2], samples[len(samples)*95/100]
		t.Logf("2325 tracks, %d-track playlist: p50=%v p95=%v", size, p50, p95)
		if p50 > 30*time.Millisecond {
			t.Fatalf("playlist suggestions p50 %v exceeds the 30ms budget (%d-track playlist)", p50, size)
		}
	}
}
