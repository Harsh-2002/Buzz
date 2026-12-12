package api

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const homeBenchTracks = 20000

func syntheticProjection(tracks int, now time.Time) *catalog.Projection {
	p := &catalog.Projection{
		Library: catalog.Library{ID: "lib-test", Name: "Test"},
		Albums:  make(map[string]*catalog.Album), Tracks: make(map[string]*catalog.Track),
		Artists: make(map[string]*catalog.Artist), Genres: make(map[string]*catalog.Genre),
		SyncedAt: now,
	}
	perAlbum := 10
	albumCount := tracks / perAlbum
	for i := 0; i < albumCount; i++ {
		artistID := fmt.Sprintf("art-%03d", i%500+1)
		genreID := fmt.Sprintf("gen-%02d", i%20+1)
		albumID := fmt.Sprintf("alb-%05d", i+1)
		added := now.Add(-400 * 24 * time.Hour)
		if i%3 == 0 {
			added = now.Add(-10 * 24 * time.Hour)
		}
		p.Albums[albumID] = &catalog.Album{
			ID: albumID, Title: fmt.Sprintf("Album %05d", i+1), ArtistID: artistID,
			ArtistName: "Artist " + artistID, Year: 1990 + i%35, GenreIDs: []string{genreID},
			AddedAt: added,
		}
		for j := 0; j < perAlbum; j++ {
			id := fmt.Sprintf("trk-%05d", i*perAlbum+j+1)
			p.Tracks[id] = &catalog.Track{
				ID: id, AlbumID: albumID, AlbumTitle: p.Albums[albumID].Title,
				ArtistID: artistID, ArtistIDs: []string{artistID}, ArtistName: "Artist " + artistID,
				AlbumArtistID: artistID, Title: fmt.Sprintf("Track %05d", i*perAlbum+j+1),
				Disc: 1, No: j + 1, DurationMs: 200000, GenreIDs: []string{genreID},
				AddedAt: added,
			}
		}
	}
	for i := 0; i < 500; i++ {
		artistID := fmt.Sprintf("art-%03d", i+1)
		p.Artists[artistID] = &catalog.Artist{
			ID: artistID, Name: "Artist " + artistID,
			GenreIDs: []string{fmt.Sprintf("gen-%02d", i%20+1), fmt.Sprintf("gen-%02d", (i+1)%20+1)},
		}
	}
	for i := 0; i < 20; i++ {
		genreID := fmt.Sprintf("gen-%02d", i+1)
		p.Genres[genreID] = &catalog.Genre{ID: genreID, Name: "Genre " + genreID}
	}
	return p
}

func syntheticHistory(now time.Time) ([]store.HistoryEvent, []store.HistoryEvent) {
	var all, recent []store.HistoryEvent
	for i := 0; i < 4; i++ {
		track := fmt.Sprintf("trk-%05d", i*10+1)
		at := now.Add(-time.Duration(i+1) * 24 * time.Hour)
		all = append(all,
			store.HistoryEvent{EventID: fmt.Sprintf("start-%d", i), TrackID: track, Event: "start", At: at},
			store.HistoryEvent{EventID: fmt.Sprintf("done-%d", i), TrackID: track, Event: "complete", At: at.Add(3 * time.Minute)},
		)
		recent = append(recent, store.HistoryEvent{EventID: fmt.Sprintf("recent-%d", i), TrackID: track, Event: "complete", At: at})
	}
	for i := 0; i < 4; i++ {
		track := fmt.Sprintf("trk-%05d", i*10+2)
		at := now.Add(-time.Duration(120+i) * 24 * time.Hour)
		all = append(all,
			store.HistoryEvent{EventID: fmt.Sprintf("old-start-%d", i), TrackID: track, Event: "start", At: at},
			store.HistoryEvent{EventID: fmt.Sprintf("old-done-%d", i), TrackID: track, Event: "complete", At: at.Add(3 * time.Minute)},
		)
	}
	return all, recent
}

func newHomeBench(b testing.TB) (*Server, *catalog.Projection, string, []store.HistoryEvent) {
	b.Helper()
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	projection := syntheticProjection(homeBenchTracks, now)
	manager := recs.NewManager(recs.Options{
		Config: recs.Config{Mode: recs.ModeHybrid, HalfLife: 90},
		Now:    func() time.Time { return now },
	})
	b.Cleanup(manager.Close)
	cat := manager.Catalog(projection)
	all, _ := syntheticHistory(now)
	if err := manager.RebuildNow(context.Background(), "bench-user", cat, all, nil); err != nil {
		b.Fatal(err)
	}
	s := &Server{recs: manager, now: func() time.Time { return now }}
	return s, projection, "bench-user", all
}

func BenchmarkHome20k(b *testing.B) {
	s, projection, user, history := newHomeBench(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		response := s.buildHome(user, projection, history, nil, nil)
		if len(response.Shelves) == 0 {
			b.Fatal("empty Home")
		}
	}
}

func TestHome20kBudget(t *testing.T) {
	if apiRaceEnabled || testing.Short() {
		t.Skip("wall-clock budget is not meaningful under the race detector")
	}
	data, err := os.ReadFile("/proc/loadavg")
	if err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if load, _ := strconv.ParseFloat(fields[0], 64); load > float64(runtime.NumCPU()) {
				t.Skipf("host load %.2f exceeds %d CPUs; wall-clock budget is not meaningful", load, runtime.NumCPU())
			}
		}
	}
	s, projection, user, history := newHomeBench(t)
	// Warm the per-projection view and profile space caches first.
	s.buildHome(user, projection, history, nil, nil)
	samples := make([]time.Duration, 30)
	for i := range samples {
		start := time.Now()
		response := s.buildHome(user, projection, history, nil, nil)
		samples[i] = time.Since(start)
		if len(response.Shelves) == 0 {
			t.Fatal("empty Home")
		}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50, p95 := samples[len(samples)/2], samples[len(samples)*95/100]
	t.Logf("20k Home p50=%v p95=%v", p50, p95)
	if p95 > 30*time.Millisecond {
		t.Fatalf("20k Home p95 %v exceeds the 30ms budget", p95)
	}
}
