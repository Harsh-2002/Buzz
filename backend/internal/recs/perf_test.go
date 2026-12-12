package recs

import (
	"sort"
	"testing"
	"time"
)

func BenchmarkRankSeed2325(b *testing.B) {
	ds := GenerateDataset(EvalConfig{Seed: 9, Users: 8, Tracks: 2325, Artists: 200, Genres: 12})
	cat := ds.Catalog
	user := ds.Users[2]
	events := sortedEvents(user.Events)
	profile := BuildProfile(user.ID, cat, events, user.Favorites, nil, ds.Now, defaultHalfLife)
	seed := lastPlayed(events)
	exclude := make(map[string]bool)
	for i := len(events) - 1; i >= 0 && i >= len(events)-10; i-- {
		exclude[events[i].TrackID] = true
	}
	engine := NewEngine(Config{Mode: ModeHybrid})
	req := RankRequest{Catalog: cat, Profile: profile, SeedID: seed, Exclude: exclude,
		Limit: 10, Now: ds.Now, PerArtist: 2, PerAlbum: 1}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = engine.Rank(req)
	}
}

func TestRankBudget2325(t *testing.T) {
	if raceEnabled {
		t.Skip("wall-clock budget is not meaningful under the race detector")
	}
	ds := GenerateDataset(EvalConfig{Seed: 9, Users: 8, Tracks: 2325, Artists: 200, Genres: 12})
	cat := ds.Catalog
	user := ds.Users[2]
	events := sortedEvents(user.Events)
	profile := BuildProfile(user.ID, cat, events, user.Favorites, nil, ds.Now, defaultHalfLife)
	seed := lastPlayed(events)
	exclude := make(map[string]bool)
	for i := len(events) - 1; i >= 0 && i >= len(events)-10; i-- {
		exclude[events[i].TrackID] = true
	}
	engine := NewEngine(Config{Mode: ModeHybrid})
	req := RankRequest{Catalog: cat, Profile: profile, SeedID: seed, Exclude: exclude,
		Limit: 10, Now: ds.Now, PerArtist: 2, PerAlbum: 1}
	samples := make([]time.Duration, 20)
	for i := range samples {
		start := time.Now()
		_ = engine.Rank(req)
		samples[i] = time.Since(start)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50, p95 := samples[len(samples)/2], samples[len(samples)*95/100]
	t.Logf("2325-item rank p50=%v p95=%v", p50, p95)
	if p50 > 10*time.Millisecond {
		t.Fatalf("rank p50 %v exceeds the 10ms budget", p50)
	}
}
