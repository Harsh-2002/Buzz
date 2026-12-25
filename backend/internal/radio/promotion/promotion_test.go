package promotion

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/eligibility"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type fixture struct {
	store   *store.Store
	now     time.Time
	roundID string
	playID  string
	planID  string
	entries []string
	tracks  []string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u1','p1','One','listener',?),('u2','p2','Two','listener',?)`, nowMS, nowMS); err != nil {
		t.Fatal(err)
	}
	f := &fixture{store: st, now: now, roundID: "round", playID: "playing", planID: "planned",
		entries: []string{"e1", "e2", "e3"}, tracks: []string{"t1", "t2", "t3"}}
	for i, trackID := range f.tracks {
		if _, err := st.SQL().Exec(`
			INSERT INTO tracks(
				id, jellyfin_id, catalog_revision, media_revision, title,
				artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
			) VALUES(?, ?, 'cat', 'media', ?, '["Artist"]', '["pop"]', 240000, 1, ?)`,
			trackID, "jf-"+trackID, trackID, nowMS); err != nil {
			t.Fatal(err)
		}
		_ = i
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round','epoch',?,?,9000000,2,'{}')`, nowMS-10000, nowMS-1000); err != nil {
		t.Fatal(err)
	}
	for i, entryID := range f.entries {
		if _, err := st.SQL().Exec(`
			INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
			VALUES(?, 'round', ?, ?, ?, 0, '{}')`,
			entryID, f.tracks[i], i+1, 0.8-float64(i)*0.1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('playing','epoch',0,11000000,?,'t1','e1','media','playing','{}')`, nowMS-60000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('planned','epoch',11000000,22000000,?,'t2','e2','media','planned','{}')`, nowMS); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) vote(t *testing.T, entryID, userID string, firstCastMS int64) {
	t.Helper()
	if _, err := f.store.SQL().Exec(`
		INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES(?, ?, ?, ?)`, entryID, userID, firstCastMS, f.now.Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
}

func TestPromotionOneVoteBeatsZeroAndEventsOrder(t *testing.T) {
	f := newFixture(t)
	f.vote(t, "e3", "u1", f.now.Add(-time.Minute).UnixMilli())
	result, err := Promote(context.Background(), f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatalf("Promote: %v", err)
	}
	if result.WinnerEntryID != "e3" || result.VoteCount != 1 {
		t.Errorf("result = %+v", result)
	}
	var plannedEntry string
	if err := f.store.SQL().QueryRow(
		"SELECT entry_id FROM slots WHERE id = 'planned'").Scan(&plannedEntry); err != nil {
		t.Fatal(err)
	}
	if plannedEntry != "e3" {
		t.Errorf("planned entry = %q", plannedEntry)
	}
	var revision int64
	if err := f.store.SQL().QueryRow(
		"SELECT revision FROM entries WHERE id = 'e3'").Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if revision != 1 || result.WinnerRevision != 1 {
		t.Errorf("revision = %d result=%d", revision, result.WinnerRevision)
	}
	if len(result.Events) != 3 {
		t.Fatalf("events = %d", len(result.Events))
	}
	want := []string{"vote.changed", "queue.changed", "program.changed"}
	for i, event := range result.Events {
		if event.Type != want[i] {
			t.Errorf("event %d = %s, want %s", i, event.Type, want[i])
		}
	}
	var ordered []string
	rows, err := f.store.SQL().Query(
		"SELECT type FROM events WHERE epoch = 'epoch' ORDER BY seq ASC")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		ordered = append(ordered, name)
	}
	rows.Close()
	if len(ordered) != 3 {
		t.Fatalf("event rows = %v", ordered)
	}
	for i := range want {
		if ordered[i] != want[i] {
			t.Errorf("event order = %v", ordered)
		}
	}
}

func TestPromotionMostDistinctVotersWins(t *testing.T) {
	f := newFixture(t)
	f.vote(t, "e2", "u1", f.now.Add(-time.Minute).UnixMilli())
	f.vote(t, "e2", "u2", f.now.Add(-time.Minute).UnixMilli())
	f.vote(t, "e3", "u1", f.now.Add(-time.Minute).UnixMilli())
	result, err := Promote(context.Background(), f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if result.WinnerEntryID != "e2" || result.VoteCount != 2 {
		t.Errorf("result = %+v", result)
	}
}

func TestPromotionTieFavorsLongestWaitingVote(t *testing.T) {
	f := newFixture(t)
	f.vote(t, "e2", "u1", f.now.Add(-20*time.Minute).UnixMilli())
	f.vote(t, "e3", "u2", f.now.Add(-time.Minute).UnixMilli())
	result, err := Promote(context.Background(), f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if result.WinnerEntryID != "e2" {
		t.Errorf("oldest vote tie winner = %s, events=%v", result.WinnerEntryID, result.Events)
	}
	if result.TieBreak != "oldest_vote" {
		t.Errorf("tie break = %q", result.TieBreak)
	}
}

func TestPromotionNoVotesUsesRankAndFallback(t *testing.T) {
	f := newFixture(t)
	result, err := Promote(context.Background(), f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if result.WinnerEntryID != "e2" {
		t.Errorf("no-vote winner = %s", result.WinnerEntryID)
	}
	if _, err := f.store.SQL().Exec(
		"UPDATE tracks SET suppressed_at_ms = ? WHERE id = 't2'", f.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	fallback, err := Fallback(context.Background(), f.store, "epoch", result.PlannedSlotID, f.now.UnixMilli())
	if err != nil {
		t.Fatalf("Fallback: %v", err)
	}
	if fallback.WinnerEntryID != "e3" {
		t.Errorf("fallback = %+v", fallback)
	}
	var planned string
	if err := f.store.SQL().QueryRow(
		"SELECT entry_id FROM slots WHERE id = 'planned'").Scan(&planned); err != nil {
		t.Fatal(err)
	}
	if planned != "e3" {
		t.Errorf("fallback planned = %q", planned)
	}
	var published string
	if err := f.store.SQL().QueryRow(`
		SELECT json_extract(data_json, '$.next.entryId') FROM events
		WHERE type = 'program.changed' ORDER BY seq DESC LIMIT 1`).Scan(&published); err != nil {
		t.Fatal(err)
	}
	if published != planned {
		t.Errorf("fallback event announced %q, want %q", published, planned)
	}
}

func TestPromotionSkipsOverlongTrack(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.store.SQL().Exec(
		"UPDATE tracks SET runtime_ms = ? WHERE id = 't2'", eligibility.MaxTrackRuntimeMS+1); err != nil {
		t.Fatal(err)
	}
	result, err := Promote(ctx, f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if result.WinnerEntryID != "e3" {
		t.Fatalf("winner = %s, want e3", result.WinnerEntryID)
	}
	if _, err := f.store.SQL().Exec(
		"UPDATE tracks SET runtime_ms = ? WHERE id = 't3'", eligibility.MaxTrackRuntimeMS+1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SQL().Exec(
		"UPDATE tracks SET suppressed_at_ms = ? WHERE id = 't2'", f.now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := Fallback(ctx, f.store, "epoch", result.PlannedSlotID, f.now.UnixMilli()); !errors.Is(err, ErrNoEligible) {
		t.Fatalf("fallback error = %v, want ErrNoEligible", err)
	}
}

func TestLateVoteRejected(t *testing.T) {
	f := newFixture(t)
	_, err := f.store.ApplyVote(context.Background(), store.VoteParams{
		EntryID: "e3", UserID: "u1", Epoch: "epoch", Add: true,
		NowMS: f.now.UnixMilli(),
	})
	if !errors.Is(err, store.ErrRoundClosed) {
		t.Errorf("late vote error = %v", err)
	}
}

func TestFallbackCanSelectNextWithNoPlayingSlot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	result, err := Promote(ctx, f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SQL().Exec("UPDATE slots SET state = 'aborted' WHERE state = 'playing'"); err != nil {
		t.Fatal(err)
	}
	next, err := Fallback(ctx, f.store, "epoch", result.PlannedSlotID, f.now.UnixMilli())
	if err != nil || next.WinnerEntryID == result.WinnerEntryID {
		t.Fatalf("replacement after losing the current slot = %+v, error = %v", next, err)
	}
}

func TestPromotionTieUsesFrozenScoreThenRank(t *testing.T) {
	f := newFixture(t)
	f.vote(t, "e2", "u1", f.now.Add(-time.Minute).UnixMilli())
	f.vote(t, "e3", "u2", f.now.Add(-time.Minute).UnixMilli())
	result, err := Promote(context.Background(), f.store, "epoch", f.now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if result.WinnerEntryID != "e2" {
		t.Errorf("score tie winner = %s", result.WinnerEntryID)
	}
	if result.TieBreak != "score" {
		t.Errorf("tie break = %q", result.TieBreak)
	}
}
