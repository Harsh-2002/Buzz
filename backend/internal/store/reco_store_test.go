package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"
)

func TestPurgeFeedbackRemovesOnlyExpiredRows(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := st.InsertFeedback(ctx, "u", Feedback{
		FeedbackID: "expired", ShelfID: "s", Action: "less_like_this",
		CreatedAt: now.Add(-40 * 24 * time.Hour), ExpiresAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertFeedback(ctx, "u", Feedback{
		FeedbackID: "active", ShelfID: "s", Action: "less_like_this",
		CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := st.PurgeFeedback(ctx, now)
	if err != nil || deleted != 1 {
		t.Fatalf("purge = %d %v", deleted, err)
	}
	active, err := st.ActiveFeedback(ctx, "u", now)
	if err != nil || len(active) != 1 || active[0].FeedbackID != "active" {
		t.Fatalf("active feedback = %+v %v", active, err)
	}
}

func TestRecDecisionCreatedIndexExists(t *testing.T) {
	st := openTest(t)
	var name string
	err := st.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'rec_decision_created'`).Scan(&name)
	if err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if name != "rec_decision_created" {
		t.Fatalf("retention index missing: %q %v", name, err)
	}
}

func TestReplaceRecStatsWritesLargeProfileInChunks(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	items := make([]RecItemStat, 5000)
	for i := range items {
		items[i] = RecItemStat{TrackID: fmt.Sprintf("trk-%05d", i), Starts: i, Completes: i / 2}
	}
	artists := []RecArtistStat{{ArtistID: "art-1", Starts: 100, Completes: 90}}
	genres := []RecGenreStat{{GenreID: "gen-1", Starts: 100, Completes: 90}}
	start := time.Now()
	if err := st.ReplaceRecStats(ctx, "u", items, artists, genres); err != nil {
		t.Fatal(err)
	}
	t.Logf("5000-item stats write: %v", time.Since(start))
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM rec_item_stat WHERE user_id = 'u'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(items) {
		t.Fatalf("item rows = %d, want %d", count, len(items))
	}
	// A second call replaces rather than duplicates.
	if err := st.ReplaceRecStats(ctx, "u", items[:10], artists, genres); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM rec_item_stat WHERE user_id = 'u'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 10 {
		t.Fatalf("replaced item rows = %d, want 10", count)
	}
}

func TestReplaceRecCooccurWritesLargeScopeInChunks(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	edges := make([]RecCooccur, 5000)
	for i := range edges {
		edges[i] = RecCooccur{Scope: "user:u", A: fmt.Sprintf("a-%05d", i), B: fmt.Sprintf("b-%05d", i), Count: 1, Weight: 1}
	}
	if err := st.ReplaceRecCooccur(ctx, "user:u", edges); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadRecCooccur(ctx, "user:u")
	if err != nil || len(loaded) != len(edges) {
		t.Fatalf("loaded %d edges, want %d: %v", len(loaded), len(edges), err)
	}
}

func TestReplaceRecCooccurCanonicalizesAndDeduplicates(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	edges := []RecCooccur{
		{Scope: "user:u", A: "b", B: "a", Count: 1, Weight: 1},
		{Scope: "user:u", A: "a", B: "b", Count: 3, Weight: 2},
		{Scope: "user:u", A: "a", B: "a", Count: 9, Weight: 9},
		{Scope: "user:u", A: "", B: "c", Count: 9, Weight: 9},
	}
	if err := st.ReplaceRecCooccur(ctx, "user:u", edges); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadRecCooccur(ctx, "user:u")
	if err != nil || len(loaded) != 1 {
		t.Fatalf("loaded %+v %v", loaded, err)
	}
	edge := loaded[0]
	if edge.A != "a" || edge.B != "b" || edge.Count != 3 || edge.Weight != 2 {
		t.Fatalf("canonical edge = %+v", edge)
	}
}

func BenchmarkReplaceRecStats5000(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	items := make([]RecItemStat, 5000)
	for i := range items {
		items[i] = RecItemStat{TrackID: fmt.Sprintf("trk-%05d", i), Starts: i}
	}
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := st.ReplaceRecStats(ctx, "u", items, nil, nil); err != nil {
			b.Fatal(err)
		}
	}
}
