package playout

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/scheduler"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type fakeFetcher struct {
	mu    sync.Mutex
	data  map[string][]byte
	calls map[string]int
	wait  map[string]<-chan struct{}
}

func (f *fakeFetcher) Fetch(ctx context.Context, profile audio.Profile, itemID string) ([]byte, error) {
	f.mu.Lock()
	f.calls[itemID]++
	f.mu.Unlock()
	if gate := f.wait[itemID]; gate != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gate:
		}
	}
	return f.data[itemID], nil
}

func (f *fakeFetcher) callCount(itemID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[itemID]
}

func TestLockedMP3IsPreparedBeforeHandoff(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	frame := make([]byte, 417)
	copy(frame, []byte{0xff, 0xfb, 0x90, 0x00})
	media := bytes.Repeat(frame, 200)
	engine.fetcher = &fakeFetcher{
		data:  map[string][]byte{"next-item": media},
		calls: make(map[string]int),
	}
	next := &program{
		SlotID: "locked", JellyfinID: "next-item", StartSample: 100,
		EndSample: 100 + 200*audio.MP3FrameSamples,
	}
	engine.current = &program{SlotID: "current"}
	engine.mp3Handles["listener"] = &mp3Handle{Active: true}
	engine.warmTransitionMP3(t.Context(), next)
	if engine.mp3WarmedNextID != "" {
		t.Fatal("provisional slot was warmed before the vote lock")
	}
	engine.lockedNextID = next.SlotID
	engine.warmTransitionMP3(t.Context(), next)
	key := programInput{SlotID: next.SlotID, StartSample: next.StartSample}
	deadline := time.Now().Add(time.Second)
	for engine.cachedMP3(key, next.EndSample) == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if cached := engine.cachedMP3(key, next.EndSample); cached == nil || len(cached.Frames) != 200 {
		t.Fatal("next MP3 was not ready before handoff")
	}
	if engine.current.SlotID != "current" {
		t.Fatal("preparing MP3 advanced the station")
	}
}

func tickPrepared(t *testing.T, e *Engine, ctx context.Context) {
	t.Helper()
	e.tick(ctx)
	if job := e.pendingNext; job != nil {
		select {
		case result := <-job.result:
			job.result <- result
			e.collectNext(ctx, e.current)
		case <-time.After(2 * time.Second):
			t.Fatal("next-track fixture was not prepared")
		}
	}
}

func aacFixture(segments int) []byte {
	frames := segments * audio.SegmentFrames
	out := make([]byte, 0, frames*24)
	for i := 0; i < frames; i++ {
		frameLen := 7 + 8
		frame := make([]byte, frameLen)
		frame[0] = 0xFF
		frame[1] = 0xF1
		frame[2] = 1<<6 | 4<<2
		frame[3] = 2 << 6
		frame[3] |= byte((frameLen >> 11) & 3)
		frame[4] = byte((frameLen >> 3) & 0xFF)
		frame[5] = byte((frameLen&7)<<5) | 0x1F
		frame[6] = 0xFC
		out = append(out, frame...)
	}
	return out
}

func insertProgramTrack(t *testing.T, st *store.Store, id, jellyfinID, title, mediaRev string, runtimeMS int64) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO tracks(
			id, jellyfin_id, catalog_revision, media_revision, title, album_name,
			artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
		) VALUES(?, ?, 'cat', ?, ?, 'Album', '["Artist"]', '["pop"]', ?, 1, ?)`,
		id, jellyfinID, mediaRev, title, runtimeMS, now); err != nil {
		t.Fatal(err)
	}
}

func TestEngineStartsPrefetchesAndTransitions(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	insertProgramTrack(t, st, "trkA", "jfA", "Track A", "mediaA", 240000)
	insertProgramTrack(t, st, "trkB", "jfB", "Track B", "mediaB", 240000)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round', 'epoch', ?, ?, 9216, 1, '{}')`, nowMS-1000, nowMS+100000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('entryA', 'round', 'trkA', 1, 0.5, 0, '{}'), ('entryB', 'round', 'trkB', 2, 0.5, 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slotA', 'epoch', 0, 960000, ?, 'trkA', 'entryA', 'mediaA', 'planned', '{}')`, nowMS); err != nil {
		t.Fatal(err)
	}
	delayed := make(chan struct{})
	fetcher := &fakeFetcher{
		data: map[string][]byte{
			"jfA": aacFixture(4),
			"jfB": aacFixture(4),
		},
		calls: make(map[string]int),
		wait:  map[string]<-chan struct{}{"jfB": delayed},
	}
	engine, err := New(st, fetcher, "epoch", Options{
		Now:             func() time.Time { return now },
		InitialSegments: 2,
		Delay:           100 * time.Millisecond,
		FetchTimeout:    time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	engine.tick(ctx)
	if engine.current == nil {
		t.Fatal("current program not loaded")
	}
	engine.promotedFor = engine.current.SlotID
	before := engine.ring.Len()
	now = now.Add(time.Second)
	engine.tick(ctx)
	if engine.ring.Len() <= before || engine.next != nil {
		t.Fatal("a blocked next-track fetch must not stall publishing the current song")
	}
	close(delayed)
	tickPrepared(t, engine, ctx)
	if got := fetcher.callCount("jfA"); got != 1 {
		t.Errorf("A fetches = %d", got)
	}
	if got := fetcher.callCount("jfB"); got != 1 {
		t.Errorf("B prefetch count = %d", got)
	}
	if engine.next == nil {
		t.Fatal("next program was not prefetched")
	}
	var state string
	if err := st.SQL().QueryRow("SELECT state FROM slots WHERE id = 'slotA'").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "playing" {
		t.Errorf("slot A state = %q", state)
	}
	var planned int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM slots WHERE state = 'planned'").Scan(&planned); err != nil {
		t.Fatal(err)
	}
	if planned != 1 {
		t.Errorf("planned slots = %d", planned)
	}
	if engine.ring.Len() == 0 {
		t.Error("no segments published")
	}
	if info := engine.PlaybackInfo(); !info.Ready {
		t.Error("playback info not ready")
	}

	// Repeated polling and multiple listener leases must not refetch.
	lease1, err := engine.AcquireHLSLease("session-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.HLSRequest("session-1", lease1, HLSPlaylist); err != nil {
		t.Fatal(err)
	}
	lease2, err := engine.AcquireHLSLease("session-2")
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.HLSRequest("session-2", lease2, HLSPlaylist); err != nil {
		t.Fatal(err)
	}
	tickPrepared(t, engine, ctx)
	if got := fetcher.callCount("jfA"); got != 1 {
		t.Errorf("A fetches after listeners = %d", got)
	}

	// Late beyond the audible listener target delay (publisher delay + buffer):
	// the recovered track starts at the audible edge rather than producer-live.
	now = now.Add(13 * time.Second)
	tickPrepared(t, engine, ctx)
	if engine.current == nil || engine.current.TrackID != "trkB" {
		t.Fatalf("current after transition = %+v", engine.current)
	}
	if state := engine.Status(); state != "on_air" {
		t.Errorf("status = %q", state)
	}
	recovered := false
	for _, segment := range engine.ring.Latest(8) {
		if segment.StartSample == engine.current.StartSample && segment.Discontinuity == 1 {
			recovered = true
			break
		}
	}
	if engine.current.StartSample <= engine.previous.EndSample || !recovered {
		t.Errorf("late recovery did not publish a dated discontinuity at the start of the new track: current=%d previousEnd=%d",
			engine.current.StartSample, engine.previous.EndSample)
	}
	if got := fetcher.callCount("jfB"); got != 1 {
		t.Errorf("B refetched: %d", got)
	}
	var ended, playing int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM slots WHERE state = 'ended'").Scan(&ended); err != nil {
		t.Fatal(err)
	}
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM slots WHERE state = 'playing'").Scan(&playing); err != nil {
		t.Fatal(err)
	}
	if ended != 1 || playing != 1 {
		t.Errorf("slots ended=%d playing=%d", ended, playing)
	}
	var events int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM events WHERE type = 'program.changed'").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events < 2 {
		t.Errorf("program.changed events = %d", events)
	}
	var queueEvents int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM events WHERE type = 'queue.changed'").Scan(&queueEvents); err != nil {
		t.Fatal(err)
	}
	if queueEvents < 2 {
		t.Errorf("queue.changed events = %d", queueEvents)
	}
}

func TestEngineHonorsLockedVoteWinner(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	insertProgramTrack(t, st, "trkA", "jfA", "A", "mediaA", 240000)
	insertProgramTrack(t, st, "trkB", "jfB", "B", "mediaB", 240000)
	insertProgramTrack(t, st, "trkC", "jfC", "C", "mediaC", 240000)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u1','p1','Voter','listener',?)`, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round','epoch',?,?,9216,2,'{}')`, nowMS-1000, nowMS+100000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('eA','round','trkA',1,0.8,0,'{}'),('eB','round','trkB',2,0.7,0,'{}'),('eC','round','trkC',3,0.6,0,'{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slotA','epoch',0,960000,?,'trkA','eA','mediaA','planned','{}')`, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES('eC','u1',?,?)`, nowMS, now.Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeFetcher{
		data:  map[string][]byte{"jfA": aacFixture(4), "jfB": aacFixture(4), "jfC": aacFixture(4)},
		calls: make(map[string]int),
	}
	engine, err := New(st, fetcher, "epoch", Options{
		Now: func() time.Time { return now }, InitialSegments: 2,
		Delay: 100 * time.Millisecond, Lookahead: 100 * time.Millisecond, FetchTimeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tickPrepared(t, engine, ctx)
	if engine.next == nil || engine.next.EntryID != "eB" {
		t.Fatalf("provisional next = %+v", engine.next)
	}
	now = now.Add(time.Second)
	tickPrepared(t, engine, ctx)
	if engine.next == nil || engine.next.EntryID != "eC" {
		t.Fatalf("locked next = %+v", engine.next)
	}
	if _, err := st.ApplyVote(ctx, store.VoteParams{
		EntryID: "eB", UserID: "u1", Epoch: "epoch", Add: true, NowMS: now.UnixMilli(),
	}); err != nil {
		t.Fatalf("vote for a waiting track after Next was selected: %v", err)
	}
	if _, err := st.ApplyVote(ctx, store.VoteParams{
		EntryID: "eC", UserID: "u1", Epoch: "epoch", Add: false, NowMS: now.UnixMilli(),
	}); !errors.Is(err, store.ErrRoundClosed) {
		t.Fatalf("withdraw from scheduled track = %v, want round_closed", err)
	}
	if got := fetcher.callCount("jfC"); got != 1 {
		t.Errorf("C fetches = %d", got)
	}
	// Supply a prepared result for the locked winner. The real encoder is
	// tested separately; here verify the station publishes the boundary once.
	locked := engine.next
	boundary := locked.StartSample
	mixed := engine.current.Segments[len(engine.current.Segments)-1]
	mixed.Bytes = append([]byte(nil), mixed.Bytes...)
	mixed.Bytes[len(mixed.Bytes)-1] = 77
	head, err := audio.TrimAACHead(locked.Segments[0], audio.CrossfadeSamples)
	if err != nil {
		t.Fatal(err)
	}
	remainder := []audio.Segment{head}
	for _, segment := range locked.Segments[1:] {
		retimed, err := audio.RetimeAAC(segment, segment.StartSample-audio.CrossfadeSamples)
		if err != nil {
			t.Fatal(err)
		}
		remainder = append(remainder, retimed)
	}
	engine.crossfader = &audio.Crossfader{}
	engine.fade = &crossfadeJob{
		outgoing: engine.current, incoming: locked,
		result: make(chan crossfadeResult, 1), cancel: func() {},
	}
	engine.fade.result <- crossfadeResult{mixed: mixed, rest: remainder, mp3: []audio.Frame{{Bytes: []byte{77}}}}
	now = time.UnixMilli(engine.sampleToWall(boundary) + 1)
	tickPrepared(t, engine, ctx)
	if engine.current == nil || engine.current.TrackID != "trkC" {
		t.Fatalf("current after locked advance = %+v", engine.current)
	}
	if len(engine.current.Segments) != 4 || engine.current.Segments[0].StartSample != boundary ||
		engine.current.EndSample != locked.EndSample-audio.CrossfadeSamples {
		t.Fatal("incoming audio did not consume exactly the overlapped samples")
	}
	mp3 := MP3Playback{
		Frames:      []audio.Frame{{Bytes: []byte{0}}, {Bytes: []byte{0}}},
		FrameStarts: []int64{mixed.StartSample - audio.MP3FrameSamples, mixed.StartSample},
		tailStart:   mixed.StartSample, mixedTail: engine.mp3Tail(engine.previous),
	}
	if mp3.Frame(0).Bytes[0] != 0 || mp3.Frame(1).Bytes[0] != 77 {
		t.Fatal("MP3 rendition did not switch to the committed mixed tail")
	}
	var mixedCount int
	for _, segment := range engine.ring.Latest(8) {
		if segment.StartSample == mixed.StartSample && segment.Bytes[len(segment.Bytes)-1] == 77 {
			mixedCount++
		}
	}
	if mixedCount != 1 {
		t.Fatalf("mixed boundary published %d times", mixedCount)
	}
	var state string
	if err := st.SQL().QueryRow("SELECT state FROM slots WHERE id = 'slotA'").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ended" {
		t.Errorf("slotA state = %q", state)
	}
}

func TestTransitionRotatesToFreshRound(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UTC()
	insertProgramTrack(t, st, "trkA", "jfA", "A", "mediaA", 240000)
	insertProgramTrack(t, st, "trkB", "jfB", "B", "mediaB", 240000)
	insertProgramTrack(t, st, "trkC", "jfC", "C", "mediaC", 240000)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u1','p1','One','listener',?),('u2','p2','Two','listener',?)`, nowMS, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round1','epoch',?,?,9216,2,'{}')`, nowMS-1000, nowMS+100000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('eA','round1','trkA',1,0.8,0,'{}'),('eB','round1','trkB',2,0.7,0,'{}'),('eC','round1','trkC',3,0.6,0,'{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slotA','epoch',0,960000,?,'trkA','eA','mediaA','planned','{}')`, nowMS); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES('eC','u1',?,?)`, nowMS, now.Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	schedulerService, err := scheduler.New(st, scheduler.Options{
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeFetcher{
		data:  map[string][]byte{"jfA": aacFixture(4), "jfB": aacFixture(4), "jfC": aacFixture(4)},
		calls: make(map[string]int),
	}
	engine, err := New(st, fetcher, "epoch", Options{
		Now: func() time.Time { return now }, InitialSegments: 2,
		Delay: 100 * time.Millisecond, FetchTimeout: time.Second,
		Rounds: schedulerService,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tickPrepared(t, engine, ctx)
	now = now.Add(time.Second)
	tickPrepared(t, engine, ctx)
	now = now.Add(5 * time.Second)
	tickPrepared(t, engine, ctx)
	if engine.current == nil || engine.current.TrackID != "trkC" {
		t.Fatalf("current = %+v", engine.current)
	}

	var openCount int
	if err := st.SQL().QueryRow("SELECT COUNT(*) FROM rounds WHERE closed_at_ms IS NULL").Scan(&openCount); err != nil {
		t.Fatal(err)
	}
	if openCount != 1 {
		t.Fatalf("open rounds = %d", openCount)
	}
	var newRoundID string
	var newCutoff int64
	if err := st.SQL().QueryRow(
		"SELECT id, cutoff_at_ms FROM rounds WHERE closed_at_ms IS NULL").Scan(&newRoundID, &newCutoff); err != nil {
		t.Fatal(err)
	}
	if newRoundID == "round1" || newCutoff <= now.UnixMilli() {
		t.Errorf("new round = %q cutoff=%d", newRoundID, newCutoff)
	}
	var oldClosed int64
	if err := st.SQL().QueryRow("SELECT closed_at_ms FROM rounds WHERE id = 'round1'").Scan(&oldClosed); err != nil {
		t.Fatal(err)
	}
	if oldClosed == 0 {
		t.Error("old round is not closed")
	}
	var newEntryIDs []string
	rows, err := st.SQL().Query(
		"SELECT id FROM entries WHERE round_id = ? ORDER BY rank", newRoundID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		newEntryIDs = append(newEntryIDs, id)
	}
	rows.Close()
	if len(newEntryIDs) == 0 {
		t.Fatal("new round has no entries")
	}
	if newEntryIDs[0] == "eA" || newEntryIDs[0] == "eB" || newEntryIDs[0] == "eC" {
		t.Errorf("new round reused an old entry ID: %v", newEntryIDs)
	}

	if _, err := st.ApplyVote(ctx, store.VoteParams{
		EntryID: newEntryIDs[0], UserID: "u2", Epoch: "epoch", Add: true,
		NowMS: now.UnixMilli(),
	}); err != nil {
		t.Errorf("vote on new round: %v", err)
	}
	if _, err := st.ApplyVote(ctx, store.VoteParams{
		EntryID: "eB", UserID: "u2", Epoch: "epoch", Add: true,
		NowMS: now.UnixMilli(),
	}); !errors.Is(err, store.ErrRoundClosed) {
		t.Errorf("old round vote error = %v, want round_closed", err)
	}

	snapshot, err := st.LoadState(ctx, "epoch", "u1", now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Round == nil || snapshot.Round.ID != newRoundID {
		t.Errorf("state round = %+v", snapshot.Round)
	}
	if snapshot.Planned != nil {
		t.Error("a prefetched candidate must not appear as the committed next track")
	}

	var queueRoundID string
	var eventData string
	if err := st.SQL().QueryRow(`
		SELECT data_json FROM events WHERE type = 'queue.changed' ORDER BY seq DESC LIMIT 1`).
		Scan(&eventData); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Round *struct {
			ID string `json:"id"`
		} `json:"round"`
	}
	if err := json.Unmarshal([]byte(eventData), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Round != nil {
		queueRoundID = payload.Round.ID
	}
	if queueRoundID != newRoundID {
		t.Errorf("latest queue event round = %q, want %q", queueRoundID, newRoundID)
	}
}

func TestUnusableLockedNextIsSuppressedAndFallbackPlays(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	insertProgramTrack(t, st, "trkA", "jfA", "Track A", "mediaA", 240000)
	insertProgramTrack(t, st, "trkB", "jfB-bad", "Broken track", "mediaB", 240000)
	insertProgramTrack(t, st, "trkC", "jfC", "Track C", "mediaC", 240000)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round', 'epoch', ?, ?, 9216, 1, ?)`,
		nowMS-1000, nowMS+100000,
		`{"promotion":{"frozenOrder":["entryB","entryC"]}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('entryA', 'round', 'trkA', 1, 0.5, 0, '{}'),
		       ('entryB', 'round', 'trkB', 2, 0.5, 0, '{}'),
		       ('entryC', 'round', 'trkC', 3, 0.5, 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slotA', 'epoch', 0, 10584000, ?, 'trkA', 'entryA', 'mediaA', 'playing', '{}'),
		       ('slotB', 'epoch', 10584000, 21168000, ?, 'trkB', 'entryB', 'mediaB', 'planned', '{"winnerReason":"votes"}')`,
		nowMS, nowMS+240000); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeFetcher{
		data: map[string][]byte{
			"jfA":     aacFixture(4),
			"jfB-bad": []byte("not an ADTS stream"),
			"jfC":     aacFixture(4),
		},
		calls: make(map[string]int),
	}
	engine, err := New(st, fetcher, "epoch", Options{
		Now:             func() time.Time { return now },
		InitialSegments: 2,
		Delay:           100 * time.Millisecond,
		FetchTimeout:    time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tickPrepared(t, engine, ctx)
	if engine.current == nil || engine.current.TrackID != "trkA" {
		t.Fatalf("current = %+v", engine.current)
	}
	// The first prefetch failure is collected and replaced by the fallback
	// candidate; collect that replacement on the next tick.
	tickPrepared(t, engine, ctx)
	if engine.next == nil || engine.next.TrackID != "trkC" || engine.next.EntryID != "entryC" {
		t.Fatalf("fallback next = %+v", engine.next)
	}
	var suppressed sql.NullInt64
	if err := st.SQL().QueryRow("SELECT suppressed_at_ms FROM tracks WHERE id = 'trkB'").Scan(&suppressed); err != nil {
		t.Fatal(err)
	}
	if !suppressed.Valid {
		t.Fatal("unusable track was not suppressed")
	}
	var invalidated sql.NullInt64
	if err := st.SQL().QueryRow("SELECT invalidated_at_ms FROM entries WHERE id = 'entryB'").Scan(&invalidated); err != nil {
		t.Fatal(err)
	}
	if !invalidated.Valid {
		t.Fatal("unusable entry was not invalidated")
	}
	var trackID string
	if err := st.SQL().QueryRow("SELECT track_id FROM slots WHERE id = 'slotB'").Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	if trackID != "trkC" {
		t.Fatalf("fallback slot track = %q, want trkC", trackID)
	}
	if state := engine.Status(); state != "on_air" {
		t.Fatalf("status = %q, want on_air", state)
	}
}

func TestOverlongLockedNextIsSkippedWithoutFetch(t *testing.T) {
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	insertProgramTrack(t, st, "trkA", "jfA", "Track A", "mediaA", 240000)
	insertProgramTrack(t, st, "trkB", "jfB-long", "Long mix", "mediaB", 3681840)
	insertProgramTrack(t, st, "trkC", "jfC", "Track C", "mediaC", 240000)
	nowMS := now.UnixMilli()
	if _, err := st.SQL().Exec(`
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round', 'epoch', ?, ?, 9216, 1, ?)`,
		nowMS-1000, nowMS+100000,
		`{"promotion":{"frozenOrder":["entryB","entryC"]}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('entryA', 'round', 'trkA', 1, 0.5, 0, '{}'),
		       ('entryB', 'round', 'trkB', 2, 0.5, 0, '{}'),
		       ('entryC', 'round', 'trkC', 3, 0.5, 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slotA', 'epoch', 0, 10584000, ?, 'trkA', 'entryA', 'mediaA', 'playing', '{}'),
		       ('slotB', 'epoch', 10584000, 21168000, ?, 'trkB', 'entryB', 'mediaB', 'planned', '{"winnerReason":"votes"}')`,
		nowMS, nowMS+240000); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeFetcher{
		data:  map[string][]byte{"jfA": aacFixture(4), "jfC": aacFixture(4)},
		calls: make(map[string]int),
	}
	engine, err := New(st, fetcher, "epoch", Options{
		Now:             func() time.Time { return now },
		InitialSegments: 2,
		Delay:           100 * time.Millisecond,
		FetchTimeout:    time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tickPrepared(t, engine, ctx)
	if engine.current == nil || engine.current.TrackID != "trkA" {
		t.Fatalf("current = %+v", engine.current)
	}
	tickPrepared(t, engine, ctx)
	if engine.next == nil || engine.next.TrackID != "trkC" {
		t.Fatalf("fallback next = %+v", engine.next)
	}
	if got := fetcher.callCount("jfB-long"); got != 0 {
		t.Fatalf("overlong rendition was fetched %d times", got)
	}
	var suppressed sql.NullInt64
	if err := st.SQL().QueryRow("SELECT suppressed_at_ms FROM tracks WHERE id = 'trkB'").Scan(&suppressed); err != nil {
		t.Fatal(err)
	}
	if !suppressed.Valid {
		t.Fatal("overlong track was not suppressed")
	}
	var trackID string
	if err := st.SQL().QueryRow("SELECT track_id FROM slots WHERE id = 'slotB'").Scan(&trackID); err != nil {
		t.Fatal(err)
	}
	if trackID != "trkC" {
		t.Fatalf("fallback slot track = %q, want trkC", trackID)
	}
}

func TestRestartResumesCheckpointAndKeepsConfirmedNext(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	insertProgramTrack(t, st, "trkA", "jfA", "A", "mediaA", 60000)
	insertProgramTrack(t, st, "trkB", "jfB", "B", "mediaB", 60000)
	if _, err := st.SQL().Exec(`
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, media_revision, state, decision_json)
		VALUES ('slotA', 'before', 0, 2646000, 1000, 'trkA', 'mediaA', 'playing', '{}'),
		       ('slotB', 'before', 2646000, 5292000, 61000, 'trkB', 'mediaB', 'planned', '{"winnerReason":"votes"}')`); err != nil {
		t.Fatal(err)
	}
	const resume = 12 * audio.StationSampleRate
	if err := st.SavePlayoutCheckpoint(ctx, "slotA", resume); err != nil {
		t.Fatal(err)
	}
	if err := st.ContinueEpoch(ctx, "after"); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeFetcher{
		data:  map[string][]byte{"jfA": aacFixture(28), "jfB": aacFixture(28)},
		calls: make(map[string]int),
	}
	engine, err := New(st, fetcher, "after", Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	seed := engine.ring.Latest(100)[0]
	if seed.StartSample > resume || seed.StartSample+int64(seed.SampleCount) <= resume {
		t.Fatalf("first resumed segment %d does not contain checkpoint %d", seed.StartSample, resume)
	}
	if engine.current.SlotID != "slotA" || engine.lockedNextID != "slotB" || engine.promotedFor != "slotA" {
		t.Fatal("restart did not restore the current track and frozen next selection")
	}
	if !engine.PlaybackInfo().Ready {
		t.Fatal("restart did not prime a playable AAC window")
	}
	tickPrepared(t, engine, ctx)
}
