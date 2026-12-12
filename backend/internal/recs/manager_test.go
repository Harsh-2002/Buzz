package recs

import (
	"context"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func testCatalog(size int) *Catalog {
	tracks := make([]*Track, 0, size)
	albums := make([]*Album, 0, size)
	for i := 0; i < size; i++ {
		artist := "art-" + itoa(i%20+1)
		album := "alb-" + itoa(i+1)
		tracks = append(tracks, &Track{
			ID: "trk-" + itoa(i+1), AlbumID: album, AlbumTitle: "Album " + itoa(i+1),
			ArtistID: artist, ArtistIDs: []string{artist}, ArtistName: "Artist " + itoa(i%20+1),
			AlbumArtistID: artist, Title: "Track " + itoa(i+1),
			GenreIDs: []string{"gen-" + itoa(i%5+1)}, Year: 2000 + i%25,
			DurationMs: 180000, AddedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		albums = append(albums, &Album{ID: album, Title: "Album " + itoa(i+1), ArtistID: artist,
			Year: 2000 + i%25, GenreIDs: []string{"gen-" + itoa(i%5+1)}})
	}
	genres := map[string]string{"gen-1": "One", "gen-2": "Two", "gen-3": "Three", "gen-4": "Four", "gen-5": "Five"}
	return NewCatalogFromParts("test", tracks, albums, nil, genres, "test")
}

func TestManagerRebuildAndDecisionLog(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cat := testCatalog(60)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid, HalfLife: 90}})
	defer manager.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	history := []store.HistoryEvent{
		{EventID: "e1", TrackID: "trk-1", Event: "start", At: now.Add(-2 * time.Hour)},
		{EventID: "e2", TrackID: "trk-1", Event: "complete", At: now.Add(-110 * time.Minute)},
		{EventID: "e3", TrackID: "trk-2", Event: "start", At: now.Add(-100 * time.Minute)},
		{EventID: "e4", TrackID: "trk-2", Event: "complete", At: now.Add(-99 * time.Minute)},
	}
	if err := manager.RebuildNow(ctx, "usr-a", cat, history, nil); err != nil {
		t.Fatal(err)
	}
	profile := manager.Profile("usr-a")
	if profile == nil || profile.PlayCount != 2 || !manager.ProfileReady("usr-a") {
		t.Fatalf("profile = %+v", profile)
	}
	row, err := st.LoadRecProfile(ctx, "usr-a")
	if err != nil || row.Version == 0 || len(row.Data) == 0 {
		t.Fatalf("stored profile = %+v err=%v", row, err)
	}
	edges, err := st.LoadRecCooccur(ctx, "user:usr-a")
	if err != nil || len(edges) == 0 {
		t.Fatalf("cooccur = %+v err=%v", edges, err)
	}

	manager.LogImpressions("usr-a", "similar", manager.Profile("usr-a"), []Scored{{Track: &Track{ID: "trk-3"}, Score: 0.5,
		Contributions: []Contribution{{Code: "seed_genre", Value: 1, Text: "Shared genre: One"}}}})
	deadline := time.Now().Add(2 * time.Second)
	var rows []store.RecDecision
	for time.Now().Before(deadline) {
		rows, _ = st.RecentRecDecisions(ctx, "usr-a", 10)
		if len(rows) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(rows) == 0 || rows[0].ItemID != "trk-3" || rows[0].Surface != "similar" {
		t.Fatalf("decision rows = %+v", rows)
	}
	manager.LogOutcome("usr-a", "trk-3", "complete", time.Now().UTC())
	for time.Now().Before(deadline) {
		rows, _ = st.RecentRecDecisions(ctx, "usr-a", 10)
		if len(rows) > 0 && rows[0].Outcome == "completed" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("decision outcome = %+v", rows)
}

func TestManagerBackgroundObserve(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cat := testCatalog(40)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid}})
	defer manager.Close()
	now := time.Now().UTC()
	history := []store.HistoryEvent{
		{EventID: "b1", TrackID: "trk-1", Event: "start", At: now.Add(-100 * time.Minute)},
		{EventID: "b2", TrackID: "trk-1", Event: "complete", At: now.Add(-time.Hour + time.Minute)},
	}
	manager.Observe("usr-b", cat, history, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !manager.WaitProfile(ctx, "usr-b") {
		t.Fatal("background profile did not build")
	}
	if manager.ProfilePlays("usr-b") != 1 {
		t.Fatalf("background profile plays = %d", manager.ProfilePlays("usr-b"))
	}
}

func TestUpdateProfileAppliesOnlyNewEvents(t *testing.T) {
	cat := testCatalog(30)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	old := []Event{{EventID: "o1", TrackID: "trk-1", Event: "complete", At: now.Add(-200 * 24 * time.Hour)}}
	first := BuildProfile("u", cat, old, nil, nil, now, 90)
	if first.Completes["trk-1"] != 1 {
		t.Fatalf("first completes = %+v", first.Completes)
	}
	fresh := []Event{{EventID: "n1", TrackID: "trk-2", Event: "complete", At: now.Add(-time.Hour)}}
	updated := UpdateProfile(first, cat, append(old, fresh...), nil, nil, now, 90)
	if updated.Completes["trk-2"] != 1 || updated.Completes["trk-1"] != 1 {
		t.Fatalf("updated completes = %+v", updated.Completes)
	}
	if updated.LastEventAt.Before(fresh[0].At) {
		t.Fatalf("last event = %v", updated.LastEventAt)
	}
}

// A rebuild that finishes after a request ranked, but before its impressions
// are queued, must not change the model version the log records.
func TestLogImpressionsRecordsTheRankingProfileVersion(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cat := testCatalog(60)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid, HalfLife: 90}})
	defer manager.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	history := []store.HistoryEvent{
		{EventID: "e1", TrackID: "trk-1", Event: "start", At: now.Add(-2 * time.Hour)},
		{EventID: "e2", TrackID: "trk-1", Event: "complete", At: now.Add(-110 * time.Minute)},
	}
	if err := manager.RebuildNow(ctx, "usr-a", cat, history, nil); err != nil {
		t.Fatal(err)
	}
	ranked := manager.Profile("usr-a")
	if ranked == nil {
		t.Fatal("profile missing")
	}
	// The request ranked with `ranked`; a rebuild then replaces the cache.
	history = append(history,
		store.HistoryEvent{EventID: "e3", TrackID: "trk-2", Event: "start", At: now.Add(-time.Hour)},
		store.HistoryEvent{EventID: "e4", TrackID: "trk-2", Event: "complete", At: now.Add(-59 * time.Minute)})
	if err := manager.RebuildNow(ctx, "usr-a", cat, history, nil); err != nil {
		t.Fatal(err)
	}
	if current := manager.Profile("usr-a"); current.Version <= ranked.Version {
		t.Fatalf("rebuild did not advance the version: %d -> %d", ranked.Version, current.Version)
	}

	manager.LogImpressions("usr-a", "similar", ranked, []Scored{{Track: &Track{ID: "trk-3"}, Score: 0.5}})
	manager.LogImpressions("usr-a", "home", nil, []Scored{{Track: &Track{ID: "trk-4"}, Score: 0.4}})
	deadline := time.Now().Add(2 * time.Second)
	var rows []store.RecDecision
	for time.Now().Before(deadline) {
		rows, _ = st.RecentRecDecisions(ctx, "usr-a", 10)
		if len(rows) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(rows) != 2 {
		t.Fatalf("decision rows = %d, want 2", len(rows))
	}
	for _, row := range rows {
		want := ranked.Version
		if row.Surface == "home" {
			want = 0 // no profile ranked this one
		}
		if row.ModelVersion != want {
			t.Fatalf("%s decision logged version %d, want %d", row.Surface, row.ModelVersion, want)
		}
	}
}
