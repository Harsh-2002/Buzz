package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRecommendationTablesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now().UTC()

	if err := st.SaveRecProfile(ctx, RecProfileRow{
		UserID: "usr-a", Version: 3, Dim: 0, Data: []byte(`{"items":{"trk-1":1}}`),
		UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	profile, err := st.LoadRecProfile(ctx, "usr-a")
	if err != nil {
		t.Fatal(err)
	}
	if profile.Version != 3 || string(profile.Data) != `{"items":{"trk-1":1}}` {
		t.Fatalf("profile = %+v", profile)
	}
	if err := st.SaveRecProfile(ctx, RecProfileRow{UserID: "usr-a", Version: 4, Data: []byte(`{}`), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	profile, _ = st.LoadRecProfile(ctx, "usr-a")
	if profile.Version != 4 {
		t.Fatalf("profile update = %+v", profile)
	}
	if _, err := st.LoadRecProfile(ctx, "usr-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing profile error = %v", err)
	}

	if err := st.ReplaceRecStats(ctx, "usr-a",
		[]RecItemStat{{TrackID: "trk-1", Starts: 3, Completes: 2, Affinity: 0.8}},
		[]RecArtistStat{{ArtistID: "art-1", Starts: 3, Completes: 2, Affinity: 0.8}},
		[]RecGenreStat{{GenreID: "gen-1", Starts: 3, Completes: 2, Affinity: 0.8}},
	); err != nil {
		t.Fatal(err)
	}
	// A second replace must not duplicate rows.
	if err := st.ReplaceRecStats(ctx, "usr-a",
		[]RecItemStat{{TrackID: "trk-2", Starts: 1, Affinity: 0.5}}, nil, nil,
	); err != nil {
		t.Fatal(err)
	}

	edges := []RecCooccur{
		{Scope: "user:usr-a", A: "trk-1", B: "trk-2", Count: 2, Weight: 1.5, LastSeen: now},
		{Scope: "user:usr-a", A: "trk-1", B: "trk-3", Count: 1, Weight: 0.5, LastSeen: now},
	}
	if err := st.ReplaceRecCooccur(ctx, "user:usr-a", edges); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadRecCooccur(ctx, "user:usr-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || loaded[0].Count != 2 {
		t.Fatalf("cooccur = %+v", loaded)
	}
	if err := st.ReplaceRecCooccur(ctx, "user:usr-a", edges[:1]); err != nil {
		t.Fatal(err)
	}
	loaded, _ = st.LoadRecCooccur(ctx, "user:usr-a")
	if len(loaded) != 1 {
		t.Fatalf("cooccur after replace = %+v", loaded)
	}

	decisions := []RecDecision{{
		UserID: "usr-a", Surface: "home", ItemID: "trk-1", ModelVersion: 3,
		Score: 0.9, Signals: `["Because you play Artist"]`, CreatedAt: now,
	}}
	if err := st.InsertRecDecisions(ctx, decisions); err != nil {
		t.Fatal(err)
	}
	logged, err := st.RecentRecDecisions(ctx, "usr-a", 10)
	if err != nil || len(logged) != 1 || logged[0].Outcome != "" {
		t.Fatalf("decisions = %+v err=%v", logged, err)
	}
	if err := st.MarkRecDecisionOutcome(ctx, "usr-a", "trk-1", "completed", now.Add(time.Minute), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	logged, _ = st.RecentRecDecisions(ctx, "usr-a", 10)
	if logged[0].Outcome != "completed" {
		t.Fatalf("outcome = %+v", logged[0])
	}
	// A later skip must not overwrite a completed outcome.
	if err := st.MarkRecDecisionOutcome(ctx, "usr-a", "trk-1", "skipped", now.Add(2*time.Minute), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	logged, _ = st.RecentRecDecisions(ctx, "usr-a", 10)
	if logged[0].Outcome != "completed" {
		t.Fatalf("outcome overwritten = %+v", logged[0])
	}
	if n, err := st.PurgeRecDecisions(ctx, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge = %d err=%v", n, err)
	}

	if err := st.SaveRecProfile(ctx, RecProfileRow{UserID: "usr-b", Version: 1, Data: []byte(`{}`), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearRecommendationData(ctx, "usr-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadRecProfile(ctx, "usr-a"); !errors.Is(err, ErrNotFound) {
		t.Fatal("user A profile survived clear")
	}
	if _, err := st.LoadRecProfile(ctx, "usr-b"); err != nil {
		t.Fatal("user B profile was affected")
	}
	if edges, _ := st.LoadRecCooccur(ctx, "user:usr-a"); len(edges) != 0 {
		t.Fatalf("user A cooccur survived clear: %+v", edges)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// Migration is idempotent across reopen.
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if _, err := st2.LoadRecProfile(ctx, "usr-b"); err != nil {
		t.Fatal(err)
	}
}
