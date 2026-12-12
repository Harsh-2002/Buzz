package affinity

import (
	"context"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

func seedTrack(t *testing.T, st *store.Store, id, genre string, nowMS int64) {
	t.Helper()
	if _, err := st.SQL().Exec(`
		INSERT INTO tracks(
			id, jellyfin_id, catalog_revision, media_revision, title,
			artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
		) VALUES(?, ?, 'cat', 'media', ?, '["Artist"]', ?, 240000, 1, ?)`,
		id, "jf-"+id, id, `["`+genre+`"]`, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO track_genres(track_id, genre_key, weight) VALUES(?, ?, 1)`, id, genre); err != nil {
		t.Fatal(err)
	}
}

func seedPlayed(t *testing.T, st *store.Store, slotID, userID, trackID string, startedAtMS int64) {
	t.Helper()
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(
			id, epoch, start_sample, end_sample, start_at_ms, track_id,
			media_revision, state, decision_json
		) VALUES(?, 'epoch', ?, ?, ?, ?, 'media', 'ended', '{}')`,
		slotID, startedAtMS, startedAtMS+10584000, startedAtMS, trackID); err != nil {
		t.Fatal(err)
	}
	_ = userID
}

func seedFeedback(t *testing.T, st *store.Store, slotID, userID string, heardMS int64, completed, skipped int) {
	t.Helper()
	if _, err := st.SQL().Exec(`
		INSERT INTO feedback(
			slot_id, user_id, handle_id, heard_ms, joined_early,
			completed, skipped, last_seq, last_position_ms, last_heartbeat_at_ms
		) VALUES(?, ?, 'handle', ?, 1, ?, ?, 1, ?, ?)`,
		slotID, userID, heardMS, completed, skipped, heardMS, heardMS); err != nil {
		t.Fatal(err)
	}
}

func TestAffinityLikesCompletionSkipsAndDecay(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u1', 'p1', 'Listener', 'listener', ?)`, nowMS); err != nil {
		t.Fatal(err)
	}
	seedTrack(t, st, "positive", "pop", nowMS)
	seedTrack(t, st, "neutral", "pop", nowMS)
	seedTrack(t, st, "skipped", "rock", nowMS)
	seedTrack(t, st, "recent", "jazz", nowMS)
	seedTrack(t, st, "old", "jazz", nowMS)

	seedPlayed(t, st, "slot-positive", "u1", "positive", nowMS-int64(time.Hour/time.Millisecond))
	seedFeedback(t, st, "slot-positive", "u1", 240000, 1, 0)
	if _, err := st.SQL().Exec(`
		INSERT INTO likes(user_id, track_id, created_at_ms, first_credited_at_ms)
		VALUES('u1', 'positive', ?, ?)`, nowMS, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO reactions(slot_id, user_id, kind, cue_sample, at_ms)
		VALUES('slot-positive', 'u1', 'fire', 1000, ?)`, nowMS); err != nil {
		t.Fatal(err)
	}

	seedPlayed(t, st, "slot-skipped", "u1", "skipped", nowMS-int64(2*time.Hour/time.Millisecond))
	seedFeedback(t, st, "slot-skipped", "u1", 1000, 0, 1)

	seedPlayed(t, st, "slot-recent", "u1", "recent", nowMS-int64(24*time.Hour/time.Millisecond))
	seedFeedback(t, st, "slot-recent", "u1", 240000, 1, 0)
	seedPlayed(t, st, "slot-old", "u1", "old", nowMS-int64(40*24*time.Hour/time.Millisecond))
	seedFeedback(t, st, "slot-old", "u1", 240000, 1, 0)

	service, err := New(st, Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Recompute(ctx); err != nil {
		t.Fatalf("Recompute: %v", err)
	}
	value := func(kind, key string) float64 {
		var v float64
		if err := st.SQL().QueryRow(`
			SELECT value FROM affinity WHERE kind = ? AND key = ?`, kind, key).Scan(&v); err != nil {
			return 0
		}
		return v
	}
	positive := value("track", "positive")
	neutral := value("track", "neutral")
	skipped := value("track", "skipped")
	recent := value("track", "recent")
	old := value("track", "old")
	if positive <= neutral {
		t.Errorf("positive %f <= neutral %f", positive, neutral)
	}
	if skipped >= 0 {
		t.Errorf("skipped affinity = %f, want negative", skipped)
	}
	if value("genre", "pop") <= 0 {
		t.Errorf("pop genre affinity = %f", value("genre", "pop"))
	}
	if value("genre", "rock") >= 0 {
		t.Errorf("rock genre affinity = %f", value("genre", "rock"))
	}
	if recent <= old {
		t.Errorf("recent %f <= old %f", recent, old)
	}
	for _, v := range []float64{positive, neutral, skipped, recent, old} {
		if v < -1 || v > 1 {
			t.Errorf("affinity out of bounds: %f", v)
		}
	}
}
