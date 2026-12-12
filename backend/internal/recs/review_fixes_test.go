package recs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// recordingStore wraps the real store to observe write order and inject
// failures without changing the manager's DataStore contract.
type recordingStore struct {
	*store.Store
	mu        sync.Mutex
	calls     []string
	failStats bool
	blockSave chan struct{}
	saveSeen  chan struct{}
	once      sync.Once
}

func (r *recordingStore) record(call string) {
	r.mu.Lock()
	r.calls = append(r.calls, call)
	r.mu.Unlock()
}

func (r *recordingStore) CallNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func (r *recordingStore) ReplaceRecStats(ctx context.Context, userID string, items []store.RecItemStat, artists []store.RecArtistStat, genres []store.RecGenreStat) error {
	r.record("stats")
	if r.failStats {
		return errors.New("injected stats failure")
	}
	return r.Store.ReplaceRecStats(ctx, userID, items, artists, genres)
}

func (r *recordingStore) ReplaceRecCooccur(ctx context.Context, scope string, edges []store.RecCooccur) error {
	r.record("cooccur")
	return r.Store.ReplaceRecCooccur(ctx, scope, edges)
}

func (r *recordingStore) SaveRecProfile(ctx context.Context, row store.RecProfileRow) error {
	r.record("profile")
	if r.blockSave != nil {
		r.once.Do(func() { close(r.saveSeen) })
		<-r.blockSave
	}
	return r.Store.SaveRecProfile(ctx, row)
}

func newRecordingStore(t *testing.T) *recordingStore {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &recordingStore{Store: st}
}

func sampleHistory(now time.Time) []store.HistoryEvent {
	return []store.HistoryEvent{
		{EventID: "e1", TrackID: "trk-1", Event: "start", At: now.Add(-2 * time.Hour)},
		{EventID: "e2", TrackID: "trk-1", Event: "complete", At: now.Add(-110 * time.Minute)},
		{EventID: "e3", TrackID: "trk-2", Event: "complete", At: now.Add(-time.Hour)},
	}
}

func TestRebuildWritesProfileLastAndKeepsOldProfileOnFailure(t *testing.T) {
	now := time.Now().UTC()
	st := newRecordingStore(t)
	cat := testCatalog(60)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid}, Now: func() time.Time { return now }})
	defer manager.Close()

	st.failStats = true
	if err := manager.RebuildNow(context.Background(), "usr-a", cat, sampleHistory(now), nil); err == nil {
		t.Fatal("expected stats failure")
	}
	if names := st.CallNames(); len(names) == 0 || names[len(names)-1] == "profile" {
		t.Fatalf("profile was written despite the stats failure: %v", names)
	}
	if manager.ProfileReady("usr-a") {
		t.Fatal("failed rebuild installed a cached profile")
	}
	if _, err := st.LoadRecProfile(context.Background(), "usr-a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("profile row after failure: %v", err)
	}

	st.failStats = false
	if err := manager.RebuildNow(context.Background(), "usr-a", cat, sampleHistory(now), nil); err != nil {
		t.Fatal(err)
	}
	if names := st.CallNames(); names[len(names)-1] != "profile" {
		t.Fatalf("profile was not the commit marker: %v", names)
	}
	if !manager.ProfileReady("usr-a") {
		t.Fatal("successful rebuild did not install the profile")
	}
}

func TestRebuildFailureSetsBackoffAndSkipsRetry(t *testing.T) {
	now := time.Now().UTC()
	st := newRecordingStore(t)
	cat := testCatalog(40)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid}, Now: func() time.Time { return now }})
	defer manager.Close()

	st.failStats = true
	if err := manager.RebuildNow(context.Background(), "usr-b", cat, sampleHistory(now), nil); err == nil {
		t.Fatal("expected failure")
	}
	manager.mu.Lock()
	failures, retryAt := manager.failures["usr-b"], manager.retryAt["usr-b"]
	manager.mu.Unlock()
	if failures == 0 || !retryAt.After(now) {
		t.Fatalf("backoff = failures:%d retryAt:%v", failures, retryAt)
	}
	manager.Observe("usr-b", cat, sampleHistory(now), nil)
	before := len(st.CallNames())
	manager.process("usr-b")
	if after := len(st.CallNames()); after != before {
		t.Fatalf("backing-off rebuild retried: %v", st.CallNames()[before:])
	}
}

func TestClearIsNotUndoneByInFlightRebuild(t *testing.T) {
	now := time.Now().UTC()
	st := newRecordingStore(t)
	cat := testCatalog(60)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid}, Now: func() time.Time { return now }})
	defer manager.Close()

	st.blockSave = make(chan struct{})
	st.saveSeen = make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- manager.RebuildNow(context.Background(), "usr-c", cat, sampleHistory(now), nil)
	}()
	<-st.saveSeen
	clearDone := make(chan error, 1)
	go func() { clearDone <- manager.Clear(context.Background(), "usr-c") }()
	close(st.blockSave)
	if err := <-done; err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if err := <-clearDone; err != nil {
		t.Fatalf("clear: %v", err)
	}
	if manager.ProfileReady("usr-c") {
		t.Fatal("clear left a cached profile behind")
	}
	if _, err := st.LoadRecProfile(context.Background(), "usr-c"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("clear was undone by the rebuild: %v", err)
	}
}

func TestCooccurTrimCapsDegreeAndTotal(t *testing.T) {
	co := newCooccur("u")
	for i := 0; i < 100; i++ {
		co.Edges = append(co.Edges, CooccurEdge{
			A: fmt.Sprintf("a-%02d", i%10), B: fmt.Sprintf("b-%02d", i/10),
			Weight: float64(100 - i),
		})
	}
	co.trim(3, 10)
	if len(co.Edges) > 10 {
		t.Fatalf("trim kept %d edges", len(co.Edges))
	}
	degree := make(map[string]int)
	for _, edge := range co.Edges {
		degree[edge.A]++
		degree[edge.B]++
		if degree[edge.A] > 3 || degree[edge.B] > 3 {
			t.Fatalf("degree cap exceeded: %+v", degree)
		}
	}
}

func TestBuildProfileCapsCooccurrence(t *testing.T) {
	cat := testCatalog(3000)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	events := make([]Event, 0, 3000)
	for i := 0; i < 3000; i++ {
		events = append(events, Event{
			EventID: fmt.Sprintf("e-%d", i), TrackID: fmt.Sprintf("trk-%d", i+1),
			Event: "complete", At: now.Add(-time.Duration(i) * 10 * time.Second),
		})
	}
	profile := BuildProfile("u", cat, events, nil, nil, now, 90)
	encoded, _ := profile.Encode()
	t.Logf("3000-event profile: %d co-occurrence edges, %d bytes", len(profile.Cooccur.Edges), len(encoded))
	if len(profile.Cooccur.Edges) > maxCooccurEdges {
		t.Fatalf("profile co-occurrence has %d edges, cap %d", len(profile.Cooccur.Edges), maxCooccurEdges)
	}
	degree := make(map[string]int)
	for _, edge := range profile.Cooccur.Edges {
		degree[edge.A]++
		degree[edge.B]++
		if degree[edge.A] > maxCooccurNeighbors || degree[edge.B] > maxCooccurNeighbors {
			t.Fatalf("profile co-occurrence degree exceeds cap: %+v", degree)
		}
	}
}

func TestSelectTopCandidatesMatchesFullSort(t *testing.T) {
	all := make([]rankCandidate, 0, 500)
	for i := 0; i < 500; i++ {
		all = append(all, rankCandidate{
			track: &Track{ID: fmt.Sprintf("trk-%03d", i)},
			score: float64((i*37)%101) / 100,
		})
	}
	expected := append([]rankCandidate(nil), all...)
	slices.SortFunc(expected, rankCandidateOrder)
	got := selectTopCandidates(append([]rankCandidate(nil), all...), 40)
	if len(got) != 40 {
		t.Fatalf("selected %d candidates", len(got))
	}
	for i := range got {
		if got[i].track.ID != expected[i].track.ID {
			t.Fatalf("top-%d differs at %d: %s vs %s", 40, i, got[i].track.ID, expected[i].track.ID)
		}
	}
}

func TestCooccurScoreUsesDecayedWeight(t *testing.T) {
	co := newCooccur("u")
	co.Edges = []CooccurEdge{
		{A: "a", B: "old", Count: 2, Weight: 0.2},
		{A: "a", B: "fresh", Count: 2, Weight: 1.8},
	}
	co.rebuildIndex()
	oldScore := co.Score([]string{"a"}, "old")
	freshScore := co.Score([]string{"a"}, "fresh")
	if freshScore <= oldScore {
		t.Fatalf("fresh score %.4f did not beat decayed old score %.4f", freshScore, oldScore)
	}
}

func TestExplorationComesFromLowerScoreBand(t *testing.T) {
	tracks := make([]*Track, 0, 80)
	albums := make([]*Album, 0, 80)
	for i := 0; i < 80; i++ {
		id := fmt.Sprintf("trk-%02d", i+1)
		artist := fmt.Sprintf("art-%02d", i+1)
		album := fmt.Sprintf("alb-%02d", i+1)
		tracks = append(tracks, &Track{
			ID: id, AlbumID: album, AlbumTitle: "Album " + id, ArtistID: artist,
			ArtistIDs: []string{artist}, ArtistName: artist, AlbumArtistID: artist,
			Title: "Track " + id, GenreIDs: []string{"gen-1"}, Year: 2000,
			DurationMs: 180000, AddedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		albums = append(albums, &Album{ID: album, Title: "Album " + id, ArtistID: artist,
			Year: 2000, GenreIDs: []string{"gen-1"}})
	}
	cat := NewCatalogFromParts("test", tracks, albums, nil, map[string]string{"gen-1": "One"}, "test")
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	var events []Event
	for i := 60; i < 80; i++ {
		events = append(events, Event{
			EventID: fmt.Sprintf("e-%d", i), TrackID: fmt.Sprintf("trk-%02d", i+1),
			Event: "complete", At: now.Add(-time.Duration(i) * time.Minute),
		})
	}
	profile := BuildProfile("u", cat, events, nil, nil, now, 90)
	engine := NewEngine(Config{Mode: ModeHybrid, Exploration: 1})
	base := RankRequest{Catalog: cat, Profile: profile, Limit: 10, Now: now, RandomSeed: 2, PerArtist: 100, PerAlbum: 100}

	plain := engine.Rank(base)
	full := engine.Rank(RankRequest{Catalog: cat, Profile: profile, Limit: 80, Now: now, RandomSeed: 2,
		PerArtist: 100, PerAlbum: 100})
	scores := make([]float64, 0, len(full))
	byID := make(map[string]float64, len(full))
	for _, item := range full {
		if item.Score > 0 {
			scores = append(scores, item.Score)
			byID[item.Track.ID] = item.Score
		}
	}
	if len(scores) < 10 {
		t.Fatalf("not enough scored candidates: %d", len(scores))
	}
	sortFloatDesc(scores)
	median := scores[len(scores)/2]

	explored := Scored{}
	found := false
	req := base
	req.Exploration = true
	withExplore := engine.Rank(req)
	for _, item := range withExplore {
		if item.Exploration {
			explored, found = item, true
		}
	}
	if !found {
		t.Fatal("exploration did not replace a slot")
	}
	exploredScore, ok := byID[explored.Track.ID]
	if !ok {
		t.Fatalf("explored item %s has no full-ranking score", explored.Track.ID)
	}
	if exploredScore > median {
		t.Fatalf("explored score %.4f is outside the lower band (median %.4f)", exploredScore, median)
	}
	if explored.Score != exploredScore {
		t.Fatalf("explored item reports score %.4f, full ranking has %.4f", explored.Score, exploredScore)
	}
	for i := 0; i < 4; i++ {
		if withExplore[i].Track.ID != plain[i].Track.ID {
			t.Fatalf("exploration displaced top result %d: %s vs %s", i, withExplore[i].Track.ID, plain[i].Track.ID)
		}
	}
}

func sortFloatDesc(values []float64) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] > values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func TestProfileSpaceCacheAndUniformDecay(t *testing.T) {
	cat := testCatalog(80)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	var events []Event
	for i := 0; i < 8; i++ {
		events = append(events, Event{EventID: fmt.Sprintf("e-%d", i), TrackID: fmt.Sprintf("trk-%d", i+1), Event: "complete", At: now.Add(-time.Duration(i) * time.Hour)})
	}
	profile := BuildProfile("u", cat, events, nil, nil, now, 90)
	profile.CatalogFingerprint = "old-fingerprint"
	view := newProfileView(profile, now, 90)
	first := cat.profileSpace(view)
	second := cat.profileSpace(view)
	if len(first) == 0 || len(second) != len(first) {
		t.Fatalf("space sizes = %d/%d", len(first), len(second))
	}
	if builds := cat.spaceBuildCount(); builds != 1 {
		t.Fatalf("profile space built %d times, want 1", builds)
	}
	for key, value := range first {
		if math.Abs(value-second[key]) > 1e-12 {
			t.Fatalf("cached space differs at %s: %v vs %v", key, value, second[key])
		}
	}
	a := cat.buildSpace(profile.Items, 1)
	b := cat.buildSpace(profile.Items, 0.5)
	if len(a) != len(b) {
		t.Fatalf("decay changed token count: %d vs %d", len(a), len(b))
	}
	for key, value := range a {
		if math.Abs(value-b[key]) > 1e-9 {
			t.Fatalf("uniform decay changed normalized space at %s: %v vs %v", key, value, b[key])
		}
	}
}

// TestConcurrentCatalogRankRebuild exercises the copy-on-write catalog state
// under the race detector: requests refresh/read state while the worker
// rebuilds the same account.
func TestConcurrentCatalogRankRebuild(t *testing.T) {
	now := time.Now().UTC()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cat := testCatalog(300)
	p := projectionForCatalog(cat, now)
	manager := NewManager(Options{Store: st, Config: Config{Mode: ModeHybrid}, Now: func() time.Time { return now }})
	defer manager.Close()
	engine := manager.Engine()
	history := sampleHistory(now)
	if err := manager.RebuildNow(context.Background(), "usr-d", cat, history, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				c := manager.Catalog(p)
				manager.RefreshCatalog(p)
				profile := manager.Profile("usr-d")
				_ = engine.Rank(RankRequest{Catalog: c, Profile: profile, Limit: 5, Now: now,
					Exploration: worker%2 == 0, RandomSeed: int64(j + 1)})
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		if err := manager.RebuildNow(context.Background(), "usr-d", manager.Catalog(p), history, nil); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
}

func projectionForCatalog(cat *Catalog, now time.Time) *catalog.Projection {
	p := &catalog.Projection{
		Library: catalog.Library{ID: cat.LibraryID, Name: "Test"},
		Albums:  make(map[string]*catalog.Album), Tracks: make(map[string]*catalog.Track),
		Artists: make(map[string]*catalog.Artist), Genres: make(map[string]*catalog.Genre),
		SyncedAt: now,
	}
	for id, track := range cat.Tracks {
		p.Tracks[id] = &catalog.Track{
			ID: id, AlbumID: track.AlbumID, AlbumTitle: track.AlbumTitle,
			ArtistID: track.ArtistID, ArtistIDs: append([]string(nil), track.ArtistIDs...),
			ArtistName: track.ArtistName, AlbumArtistID: track.AlbumArtistID,
			Title: track.Title, GenreIDs: append([]string(nil), track.GenreIDs...),
			DurationMs: track.DurationMs, AddedAt: track.AddedAt,
		}
	}
	for id, album := range cat.Albums {
		p.Albums[id] = &catalog.Album{ID: id, Title: album.Title, ArtistID: album.ArtistID,
			Year: album.Year, GenreIDs: append([]string(nil), album.GenreIDs...)}
	}
	return p
}
