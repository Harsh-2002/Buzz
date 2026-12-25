package scheduler

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/eligibility"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

func testLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(DefaultTimeZone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func newSchedulerEnv(t *testing.T, now *time.Time) (*Service, *store.Store, *time.Location) {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	loc := testLocation(t)
	service, err := New(st, Options{
		Location: loc,
		Now:      func() time.Time { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, st, loc
}

func insertTrack(t *testing.T, st *store.Store, id, title, artist, album, genre string, runtimeMS int64) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO tracks(
			id, jellyfin_id, catalog_revision, media_revision, title, album_key, album_name,
			artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
		) VALUES(?, ?, 'cat', 'media', ?, ?, ?, ?, ?, ?, 1, ?)`,
		id, "jf-"+id, title, "album:"+album, album,
		`["`+artist+`"]`, `["`+genre+`"]`, runtimeMS, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO track_artists(track_id, artist_key, role) VALUES(?, ?, 'primary')`,
		id, "id:"+artist); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO track_genres(track_id, genre_key, weight) VALUES(?, ?, 1)`,
		id, genre); err != nil {
		t.Fatal(err)
	}
}

func insertPlayed(t *testing.T, st *store.Store, epoch, id, trackID string, startSample, startAtMS int64) {
	t.Helper()
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(
			id, epoch, start_sample, end_sample, start_at_ms, track_id,
			media_revision, state, decision_json
		) VALUES(?, ?, ?, ?, ?, ?, 'media', 'ended', '{}')`,
		id, epoch, startSample, startSample+1_000_000, startAtMS, trackID); err != nil {
		t.Fatal(err)
	}
}

func insertLibrary(t *testing.T, st *store.Store, count int) []string {
	t.Helper()
	ids := make([]string, 0, count)
	genres := []string{"pop", "rock", "dance", "jazz", "ambient"}
	for i := 0; i < count; i++ {
		id := "trk_" + string(rune('a'+i))
		ids = append(ids, id)
		insertTrack(t, st,
			id,
			"Track "+string(rune('A'+i)),
			"Artist "+string(rune('A'+i)),
			"Album "+string(rune('A'+i)),
			genres[i%len(genres)],
			240_000)
	}
	return ids
}

func TestSchedulerExcludesOverlongTracks(t *testing.T) {
	now := time.Now()
	service, st, _ := newSchedulerEnv(t, &now)
	ctx := context.Background()
	insertTrack(t, st, "trk_long", "Long Mix", "Long Artist", "Long Album", "pop", eligibility.MaxTrackRuntimeMS+1)
	insertTrack(t, st, "trk_ok", "Normal", "Normal Artist", "Normal Album", "pop", 240_000)
	result, err := service.Ensure(ctx, "test-epoch")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].TrackID != "trk_ok" {
		t.Fatalf("entries = %+v, want only trk_ok", result.Entries)
	}
}

func TestWaitingBallotsCarryThroughHandoff(t *testing.T) {
	now := time.Now()
	service, st, _ := newSchedulerEnv(t, &now)
	ctx := context.Background()
	const epoch = "test-epoch"
	insertLibrary(t, st, 12)
	first, err := service.Ensure(ctx, epoch)
	if err != nil {
		t.Fatal(err)
	}
	played, waiting, withdrawn := first.Entries[0], first.Entries[8], first.Entries[9]
	if _, err := st.SQL().Exec(`
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('listener', 'listener', 'Listener', 'listener', ?)`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []Entry{played, waiting, withdrawn} {
		for _, active := range []bool{true, false} {
			if !active && entry.ID != withdrawn.ID {
				continue
			}
			if _, err := st.ApplyVote(ctx, store.VoteParams{
				Epoch: epoch, EntryID: entry.ID, UserID: "listener", Add: active, NowMS: now.UnixMilli(),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	now = time.UnixMilli(first.CutoffAtMS + 15_000)
	if _, err := st.SQL().Exec(`UPDATE slots SET state = 'playing' WHERE id = ?`, first.SlotID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`UPDATE rounds SET closed_at_ms = ? WHERE id = ?`, now.UnixMilli(), first.RoundID); err != nil {
		t.Fatal(err)
	}
	next, err := service.Ensure(ctx, epoch)
	if err != nil {
		t.Fatal(err)
	}
	if next.Entries[0].TrackID != waiting.TrackID {
		t.Fatalf("waiting track disappeared: %v", next.Entries)
	}
	var votes int
	if err := st.SQL().QueryRow(`
		SELECT COUNT(*) FROM votes v JOIN entries e ON e.id = v.entry_id
		WHERE e.round_id = ? AND v.user_id = 'listener' AND v.invalidated_at_ms IS NULL`, next.RoundID).Scan(&votes); err != nil {
		t.Fatal(err)
	}
	if votes != 1 {
		t.Fatalf("carried votes = %d, want only the waiting pick", votes)
	}
	ballot, err := st.ApplyVote(ctx, store.VoteParams{
		Epoch: epoch, EntryID: next.Entries[0].ID, UserID: "listener", Add: false, NowMS: now.UnixMilli(),
	})
	if err != nil || !ballot.Changed || ballot.VoteCount != 0 || ballot.VotesUsed != 0 {
		t.Fatalf("withdraw carried ballot: %+v, %v", ballot, err)
	}
}

func TestEnsureCreatesRoundSlotAndQueueEvent(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, testLocation(t))
	service, st, _ := newSchedulerEnv(t, &now)
	ctx := context.Background()
	insertLibrary(t, st, 12)

	result, err := service.Ensure(ctx, "epoch-1")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !result.Created || len(result.Entries) != 10 {
		t.Fatalf("result = %+v", result)
	}
	if result.Block != "upbeat" {
		t.Errorf("block = %q", result.Block)
	}
	if result.CutoffAtMS <= now.UnixMilli() || result.CutoffSample <= 0 {
		t.Errorf("cutoff = %d / %d", result.CutoffAtMS, result.CutoffSample)
	}

	var opened, cutoffAt, cutoffSample, closed int64
	var details string
	if err := st.SQL().QueryRow(`
		SELECT opened_at_ms, cutoff_at_ms, cutoff_sample, COALESCE(closed_at_ms, 0), details_json
		FROM rounds WHERE id = ?`, result.RoundID).
		Scan(&opened, &cutoffAt, &cutoffSample, &closed, &details); err != nil {
		t.Fatal(err)
	}
	if cutoffAt <= opened || cutoffSample <= 0 || closed != 0 {
		t.Errorf("round persistence = opened %d cutoff %d sample %d closed %d", opened, cutoffAt, cutoffSample, closed)
	}
	var detailsMap map[string]any
	if err := json.Unmarshal([]byte(details), &detailsMap); err != nil {
		t.Fatal(err)
	}
	if detailsMap["block"] != "upbeat" {
		t.Errorf("details = %v", detailsMap)
	}

	var entryCount int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM entries WHERE round_id = ?", result.RoundID).Scan(&entryCount); err != nil {
		t.Fatal(err)
	}
	if entryCount != 10 {
		t.Errorf("entry count = %d", entryCount)
	}
	var reasonJSON string
	if err := st.SQL().QueryRow(`
		SELECT reason_json FROM entries WHERE round_id = ? ORDER BY rank LIMIT 1`, result.RoundID).
		Scan(&reasonJSON); err != nil {
		t.Fatal(err)
	}
	var reason map[string]any
	if err := json.Unmarshal([]byte(reasonJSON), &reason); err != nil {
		t.Fatal(err)
	}
	if _, ok := reason["components"].(map[string]any); !ok {
		t.Errorf("entry reason has no score components: %v", reason)
	}
	var firstTrack, firstEntry, state string
	var startSample, endSample int64
	if err := st.SQL().QueryRow(`
		SELECT track_id, entry_id, state, start_sample, end_sample
		FROM slots WHERE id = ?`, result.SlotID).
		Scan(&firstTrack, &firstEntry, &state, &startSample, &endSample); err != nil {
		t.Fatal(err)
	}
	if state != "planned" || endSample <= startSample {
		t.Errorf("slot = state %q samples %d..%d", state, startSample, endSample)
	}
	if firstEntry != result.Entries[0].ID {
		t.Errorf("slot entry = %q, want %q", firstEntry, result.Entries[0].ID)
	}
	if firstTrack != result.Entries[0].TrackID {
		t.Errorf("slot track = %q", firstTrack)
	}
	var eventData string
	if err := st.SQL().QueryRow(`
		SELECT data_json FROM events WHERE type = 'queue.changed' ORDER BY seq DESC LIMIT 1`).
		Scan(&eventData); err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(eventData), &event); err != nil {
		t.Fatal(err)
	}
	roundData, ok := event["round"].(map[string]any)
	if !ok {
		t.Fatalf("event = %v", event)
	}
	if roundData["id"] != result.RoundID {
		t.Errorf("event round = %v", roundData["id"])
	}
	entries, ok := roundData["entries"].([]any)
	if !ok || len(entries) != 10 {
		t.Errorf("event entries = %v", roundData["entries"])
	}

	if _, err := service.Ensure(ctx, "epoch-1"); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if got := countRows(t, st, "rounds"); got != 1 {
		t.Errorf("rounds after second Ensure = %d", got)
	}
}

func TestCooldownsExcludeRecentTrackArtistAndAlbum(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, testLocation(t))
	service, st, _ := newSchedulerEnv(t, &now)
	ids := insertLibrary(t, st, 14)
	epoch := "epoch-1"

	// Track 0 was played, track 1 shares its artist, track 2 shares its album.
	insertPlayed(t, st, epoch, "hist-track", ids[0], 0, now.Add(-5*time.Minute).UnixMilli())
	if _, err := st.SQL().Exec(`UPDATE tracks SET album_key = 'album:shared' WHERE id IN (?, ?)`, ids[0], ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`UPDATE track_artists SET artist_key = 'id:Shared' WHERE track_id IN (?, ?)`, ids[0], ids[1]); err != nil {
		t.Fatal(err)
	}
	result, err := service.Ensure(context.Background(), epoch)
	if err != nil {
		t.Fatal(err)
	}
	selected := make(map[string]bool)
	for _, entry := range result.Entries {
		selected[entry.TrackID] = true
	}
	for _, id := range ids[:3] {
		if selected[id] {
			t.Errorf("cooldown track %s was selected", id)
		}
	}
}

func TestSmallCatalogRelaxesCooldowns(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, testLocation(t))
	service, st, _ := newSchedulerEnv(t, &now)
	ids := insertLibrary(t, st, 3)
	insertPlayed(t, st, "epoch-1", "hist", ids[0], 0, now.Add(-5*time.Minute).UnixMilli())

	result, err := service.Ensure(context.Background(), "epoch-1")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(result.Entries))
	}
	foundRelaxed := false
	for _, entry := range result.Entries {
		if entry.TrackID == ids[0] {
			var reason map[string]any
			if err := json.Unmarshal([]byte(entry.Reason), &reason); err != nil {
				t.Fatal(err)
			}
			if reason["relaxation"] == "no_cooldown" {
				foundRelaxed = true
			}
		}
	}
	if !foundRelaxed {
		t.Error("recent track was not selected under no_cooldown relaxation")
	}
}

func TestExpiredRoundRegenerates(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, testLocation(t))
	service, st, _ := newSchedulerEnv(t, &now)
	insertLibrary(t, st, 12)
	ctx := context.Background()
	first, err := service.Ensure(ctx, "epoch-1")
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Hour)
	second, err := service.Ensure(ctx, "epoch-1")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Created || second.RoundID == first.RoundID {
		t.Fatalf("second result = %+v", second)
	}
	if got := countRows(t, st, "rounds WHERE closed_at_ms IS NULL"); got != 1 {
		t.Errorf("open rounds = %d", got)
	}
	if got := countRows(t, st, "rounds WHERE closed_at_ms IS NOT NULL"); got != 1 {
		t.Errorf("closed rounds = %d", got)
	}
	if got := countRows(t, st, "slots WHERE state = 'planned'"); got != 1 {
		t.Errorf("planned slots = %d", got)
	}
	if got := countRows(t, st, "slots WHERE state = 'aborted'"); got != 1 {
		t.Errorf("aborted slots = %d", got)
	}
}

func countRows(t *testing.T, st *store.Store, where string) int {
	t.Helper()
	var count int
	query := "SELECT COUNT(*) FROM " + where
	if err := st.SQL().QueryRow(query).Scan(&count); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return count
}

func TestSoleTrackCanBeRescheduledAfterExpiry(t *testing.T) {
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, testLocation(t))
	service, st, _ := newSchedulerEnv(t, &now)
	insertLibrary(t, st, 1)
	ctx := context.Background()
	if _, err := service.Ensure(ctx, "epoch-1"); err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	now = now.Add(5 * time.Hour)
	result, err := service.Ensure(ctx, "epoch-1")
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if len(result.Entries) != 1 || result.Entries[0].TrackID != "trk_a" {
		t.Errorf("sole track result = %+v", result)
	}
}

func TestAffinityComponentsAffectScore(t *testing.T) {
	loc := testLocation(t)
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, loc)
	block := blockAt(now)
	positive := scoreTrack(candidate{
		Genres:        []string{"pop"},
		GenreAffinity: 0.8,
		TrackAffinity: 0.8,
	}, block, now.UnixMilli())
	neutral := scoreTrack(candidate{
		Genres: []string{"pop"},
	}, block, now.UnixMilli())
	if positive.Total <= neutral.Total {
		t.Errorf("positive score %f <= neutral %f", positive.Total, neutral.Total)
	}
	for name, value := range map[string]float64{
		"block": positive.BlockFit, "genre": positive.GenreAffinity,
		"track": positive.TrackAffinity, "recency": positive.Recency,
		"explore": positive.Explore,
	} {
		if value < 0 || value > 1 {
			t.Errorf("%s component = %f", name, value)
		}
	}
}

func TestExplorationIsDeterministicAndCapped(t *testing.T) {
	loc := testLocation(t)
	now := time.Date(2026, 12, 6, 19, 0, 0, 0, loc)
	tracks := make([]candidate, 0, 12)
	for i := 0; i < 12; i++ {
		tracks = append(tracks, candidate{
			ID:        "trk_" + string(rune('a'+i)),
			Title:     "Track",
			RuntimeMS: 240000,
			Genres:    []string{"pop"},
			Active:    true,
		})
	}
	empty := map[string]bool{}
	noLast := map[string]int64{}
	roundsWithExplore := 0
	for round := 1; round <= 10; round++ {
		first := selectCandidates(tracks, empty, noLast, noLast, now.UnixMilli(), now, round)
		second := selectCandidates(tracks, empty, noLast, noLast, now.UnixMilli(), now, round)
		if len(first) != len(second) {
			t.Fatalf("round %d unstable length", round)
		}
		explored := 0
		for i := range first {
			if first[i].ID != second[i].ID || first[i].Explore != second[i].Explore {
				t.Fatalf("round %d is not deterministic", round)
			}
			if first[i].Explore {
				explored++
			}
		}
		if explored > 1 {
			t.Errorf("round %d explored %d entries", round, explored)
		}
		if round%5 == 0 && explored != 1 {
			t.Errorf("round %d did not reserve one exploration entry", round)
		}
		if round%5 != 0 && explored != 0 {
			t.Errorf("round %d explored outside the cadence", round)
		}
		roundsWithExplore += explored
	}
	if roundsWithExplore != 2 {
		t.Errorf("exploration rounds = %d, want 2", roundsWithExplore)
	}
}
