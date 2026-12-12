package recs

import (
	"fmt"
	"testing"
	"time"
)

func benchmarkCatalog20k() (*Catalog, *Profile, time.Time) {
	cat := testCatalog(20000)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	var events []Event
	for i := 0; i < 8; i++ {
		id := "trk-" + itoa(i*10+1)
		events = append(events, Event{EventID: fmt.Sprintf("e-%d", i), TrackID: id, Event: "complete", At: now.Add(-time.Duration(i+1) * 24 * time.Hour)})
	}
	return cat, BuildProfile("u", cat, events, nil, nil, now, 90), now
}

func BenchmarkRankHome20k(b *testing.B) {
	cat, profile, now := benchmarkCatalog20k()
	engine := NewEngine(Config{Mode: ModeHybrid})
	req := RankRequest{Catalog: cat, Profile: profile, Limit: 12, Now: now, PerArtist: 2, PerAlbum: 2, Exploration: true}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = engine.Rank(req)
	}
}

func BenchmarkRankSeed20k(b *testing.B) {
	cat, profile, now := benchmarkCatalog20k()
	engine := NewEngine(Config{Mode: ModeHybrid})
	req := RankRequest{Catalog: cat, Profile: profile, SeedID: "trk-1", Limit: 12, Now: now, PerArtist: 2, PerAlbum: 2, Exploration: true}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = engine.Rank(req)
	}
}
