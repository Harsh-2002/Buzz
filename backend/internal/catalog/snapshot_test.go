package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

type snapshotAccount struct {
	userID  string
	policy  jellyfin.Policy
	views   []jellyfin.BaseItem
	items   []jellyfin.BaseItem
	viewErr error
	itemErr error
}

// snapshotSource models per-token Jellyfin accounts so restart and isolation
// tests can prove one account's snapshot is never served to another.
type snapshotSource struct {
	mu         sync.Mutex
	accounts   map[string]*snapshotAccount
	viewCalls  int
	itemCalls  int
	blockItems <-chan struct{}
}

func (s *snapshotSource) UserViews(ctx context.Context, token, deviceID, userID string) ([]jellyfin.BaseItem, error) {
	s.mu.Lock()
	s.viewCalls++
	account := s.accounts[token]
	var views []jellyfin.BaseItem
	var err error
	if account == nil {
		err = jellyfin.ErrUnauthorized
	} else {
		views = append(views, account.views...)
		err = account.viewErr
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return views, nil
}

func (s *snapshotSource) Items(ctx context.Context, token, deviceID string, params jellyfin.ItemsParams) (*jellyfin.ItemsPage, error) {
	s.mu.Lock()
	s.itemCalls++
	account := s.accounts[token]
	block := s.blockItems
	var items []jellyfin.BaseItem
	var err error
	if account == nil {
		err = jellyfin.ErrUnauthorized
	} else {
		items = append(items, account.items...)
		err = account.itemErr
	}
	s.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	if params.StartIndex > 0 {
		return &jellyfin.ItemsPage{TotalRecordCount: len(items)}, nil
	}
	return &jellyfin.ItemsPage{Items: items, TotalRecordCount: len(items)}, nil
}

func (s *snapshotSource) Me(ctx context.Context, token, deviceID string) (*jellyfin.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	account := s.accounts[token]
	if account == nil {
		return nil, jellyfin.ErrUnauthorized
	}
	return &jellyfin.User{ID: account.userID, Name: account.userID, Policy: account.policy}, nil
}

func (s *snapshotSource) setViews(token string, views []jellyfin.BaseItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account := s.accounts[token]; account != nil {
		account.views = append([]jellyfin.BaseItem(nil), views...)
	}
}

func (s *snapshotSource) setPolicy(token string, policy jellyfin.Policy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account := s.accounts[token]; account != nil {
		account.policy = policy
	}
}

func (s *snapshotSource) setViewErr(token string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account := s.accounts[token]; account != nil {
		account.viewErr = err
	}
}

func (s *snapshotSource) setItems(token string, items []jellyfin.BaseItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if account := s.accounts[token]; account != nil {
		account.items = append([]jellyfin.BaseItem(nil), items...)
	}
}

func (s *snapshotSource) calls() (views, items int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewCalls, s.itemCalls
}

func newSnapshotSource() *snapshotSource {
	return &snapshotSource{accounts: make(map[string]*snapshotAccount)}
}

func snapshotAccountFor(userID, libraryID, suffix, title string) *snapshotAccount {
	albumID := "alb-" + suffix
	trackID := "trk-" + suffix
	artist := jellyfin.NameID{ID: "art-" + suffix, Name: "Artist " + suffix}
	return &snapshotAccount{
		userID: userID,
		policy: jellyfin.Policy{EnableMediaPlayback: true},
		views: []jellyfin.BaseItem{{
			ID: libraryID, Name: "Music " + suffix, CollectionType: "music",
		}},
		items: []jellyfin.BaseItem{
			{
				ID: albumID, Name: "Album " + suffix, Type: "MusicAlbum",
				AlbumArtists: []jellyfin.NameID{artist}, Genres: []string{"Rock"},
				ProductionYear: 2026,
			},
			{
				ID: trackID, Name: title, Type: "Audio", Album: "Album " + suffix,
				AlbumID: albumID, RunTimeTicks: 1_800_000_000, IndexNumber: 1,
				ParentIndexNumber: 1, AlbumArtists: []jellyfin.NameID{artist},
				ArtistItems: []jellyfin.NameID{artist}, Genres: []string{"Rock"},
				UserData: &jellyfin.UserData{IsFavorite: true, PlayCount: 2},
				MediaSources: []jellyfin.MediaSource{{
					ID: "src-" + suffix, Container: "flac", SupportsDirectPlay: true,
					TranscodingURL: "https://jellyfin.invalid/Audio/" + trackID + "/universal?ApiKey=Bearer-secret-" + suffix,
				}},
			},
		},
	}
}

func newSnapshotManager(t *testing.T, source Source, snapshots SnapshotStore, ttl time.Duration) *Manager {
	t.Helper()
	manager := NewManager(source, nil, ttl, WithSnapshotStore(snapshots))
	t.Cleanup(manager.Close)
	return manager
}

func snapshotUser(userID, serverID, token string) User {
	return User{ID: userID, ServerID: serverID, Token: token, DeviceID: "device-" + userID}
}

func waitFor(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(message)
}

func TestSnapshotSurvivesRestartAndRefreshesOnce(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")

	first := newSnapshotManager(t, source, st, time.Hour)
	projection, state, err := first.Get(context.Background(), user)
	if err != nil || state != "ready" || projection == nil {
		t.Fatalf("first projection = %v, %q, %v", projection, state, err)
	}
	track := projection.TrackBySource["trk-a"]
	if track == nil {
		t.Fatal("fresh projection did not contain the source track")
	}
	first.Close()

	row, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
	if err != nil {
		t.Fatalf("load persisted snapshot: %v", err)
	}
	if strings.Contains(string(row.Data), "Bearer-secret-a") ||
		strings.Contains(string(row.Data), "token-a") ||
		strings.Contains(string(row.Data), "ApiKey") ||
		strings.Contains(string(row.Data), "TranscodingUrl") {
		t.Fatal("snapshot persisted an upstream token-bearing URL or credential")
	}

	block := make(chan struct{})
	var unblockOnce sync.Once
	unblock := func() { unblockOnce.Do(func() { close(block) }) }
	t.Cleanup(unblock)
	secondSource := newSnapshotSource()
	secondSource.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A refreshed")
	secondSource.blockItems = block
	// Two hours later the snapshot is older than the one-hour interval, so the
	// restart reuses it and refreshes exactly once. (Inside the interval it
	// would not refresh at all: see TestRestartInsideIntervalDoesNotRefresh.)
	later := time.Now().Add(2 * time.Hour)
	second := NewManager(secondSource, nil, time.Hour, WithSnapshotStore(st),
		WithClock(func() time.Time { return later }))
	t.Cleanup(second.Close)

	projection, state, err = second.GetCached(user)
	if err != nil || projection == nil || state != "stale" {
		t.Fatalf("cold snapshot = %v, %q, %v", projection, state, err)
	}
	if track := projection.TrackBySource["trk-a"]; track == nil || track.Title != "Track A" {
		t.Fatalf("first snapshot track = %+v", track)
	}
	// Reuse must not wait for the live refresh. At most the one background
	// scan may have started; concurrent callers must not add another.
	if views, items := secondSource.calls(); items > 1 {
		t.Fatalf("cold snapshot started %d item scans (views=%d)", items, views)
	}

	// Concurrent callers share the one refresh started by the load.
	for i := 0; i < 5; i++ {
		if _, _, err := second.GetCached(user); err != nil {
			t.Fatalf("concurrent cached read: %v", err)
		}
	}
	if views, items := secondSource.calls(); items > 1 {
		t.Fatalf("concurrent reads started %d item scans (views=%d)", items, views)
	}
	unblock()
	waitFor(t, func() bool {
		_, items := secondSource.calls()
		return items == 1
	}, "background refresh did not scan exactly once")

	waitFor(t, func() bool {
		refreshed, state, err := second.GetCached(user)
		return err == nil && state == "ready" && refreshed != nil &&
			refreshed.TrackBySource["trk-a"].Title == "Track A refreshed"
	}, "refreshed snapshot was not promoted")

	// The promoted projection is visible in memory before its snapshot is
	// serialized and written, so wait for the durable row rather than reading
	// it the instant the in-memory state flips.
	waitFor(t, func() bool {
		row, err = st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
		return err == nil && strings.Contains(string(row.Data), "Track A refreshed")
	}, "refreshed snapshot row was not persisted")

	projection, _, err = second.GetCached(user)
	if err != nil {
		t.Fatal(err)
	}
	album := projection.AlbumBySource["alb-a"]
	if album == nil || len(album.TrackIDs) != 1 || len(projection.TracksByAlbum[album.ID]) != 1 {
		t.Fatalf("restored album indexes = %+v", album)
	}
	if len(projection.AlbumsByArtist[album.ArtistID]) != 1 {
		t.Fatalf("restored artist index = %+v", projection.AlbumsByArtist[album.ArtistID])
	}
	if len(projection.Genres) != 1 {
		t.Fatalf("restored genres = %+v", projection.Genres)
	}
	itemState := projection.State(album.TrackIDs[0])
	if !itemState.Favorite || itemState.PlayCount != 2 {
		t.Fatalf("restored track state = %+v", itemState)
	}
}

// A restart reuses the saved snapshot without touching Jellyfin while the
// snapshot is younger than the interval.
func TestRestartInsideIntervalDoesNotRefresh(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	first := newSnapshotManager(t, source, st, time.Hour)
	if _, _, err := first.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	first.Close()

	secondSource := newSnapshotSource()
	secondSource.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A refreshed")
	second := newSnapshotManager(t, secondSource, st, time.Hour)
	for i := 0; i < 5; i++ {
		projection, state, err := second.GetCached(user)
		if err != nil || projection == nil || state != "ready" {
			t.Fatalf("restored read %d = %v, %q, %v", i, projection, state, err)
		}
	}
	if _, items := secondSource.calls(); items != 0 {
		t.Fatalf("restart inside the interval scanned Jellyfin %d times", items)
	}
}

func TestSnapshotsAreScopedByAccountAndServer(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	source.accounts["token-b"] = snapshotAccountFor("jf-b", "lib-b", "b", "Track B")
	source.accounts["token-a2"] = snapshotAccountFor("jf-a", "lib-a2", "a2", "Track A2")
	manager := newSnapshotManager(t, source, st, time.Hour)

	userA := snapshotUser("jf-a", "srv-a", "token-a")
	userB := snapshotUser("jf-b", "srv-a", "token-b")
	userA2 := snapshotUser("jf-a", "srv-b", "token-a2")
	for _, user := range []User{userA, userB, userA2} {
		if _, _, err := manager.Get(context.Background(), user); err != nil {
			t.Fatalf("build %s: %v", user.ID, err)
		}
	}

	ctx := context.Background()
	rowA, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-a", "auto")
	if err != nil {
		t.Fatal(err)
	}
	rowB, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-b", "auto")
	if err != nil {
		t.Fatal(err)
	}
	rowA2, err := st.LoadCatalogSnapshot(ctx, "srv-b", "jf-a", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rowA.Data), "Track B") || strings.Contains(string(rowA.Data), "Track A2") {
		t.Fatal("account A snapshot contains another account's catalog")
	}
	if strings.Contains(string(rowB.Data), "Track A") {
		t.Fatal("account B snapshot contains account A's catalog")
	}
	if strings.Contains(string(rowA2.Data), "Track A\"") {
		t.Fatal("server B snapshot reused server A's catalog")
	}

	manager.Close()
	restarted := newSnapshotManager(t, source, st, time.Hour)
	projection, _, err := restarted.GetCached(userA)
	if err != nil || projection == nil || projection.TrackBySource["trk-a"] == nil {
		t.Fatalf("restart account A = %v, %v", projection, err)
	}
	if projection.TrackBySource["trk-b"] != nil || projection.TrackBySource["trk-a2"] != nil {
		t.Fatal("restart account A loaded another snapshot")
	}
}

func TestAuthorizeRejectsRevokedLibraryAndPurgesSnapshot(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := newSnapshotManager(t, source, st, time.Hour)

	projection, _, err := manager.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	source.setViews("token-a", nil)

	if err := manager.Authorize(context.Background(), user, projection.Library.SourceID); !errors.Is(err, ErrLibraryNotVisible) {
		t.Fatalf("Authorize after library revocation = %v, want ErrLibraryNotVisible", err)
	}
	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("snapshot after denial = %v, want ErrNotFound", err)
	}
	if projectionNow, _, _ := manager.GetCached(user); projectionNow != nil {
		t.Fatal("revoked library still served from memory")
	}
	waitFor(t, func() bool {
		_, _, err := manager.GetCached(user)
		return errors.Is(err, ErrNoMusicLibrary)
	}, "revoked library did not settle on a no-library scan")
}

func TestAuthorizeRejectsDisabledAccountAndKeepsSnapshotOnOutage(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := newSnapshotManager(t, source, st, time.Hour)
	projection, _, err := manager.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}

	source.setViewErr("token-a", jellyfin.ErrUnreachable)
	if err := manager.Authorize(context.Background(), user, projection.Library.SourceID); !errors.Is(err, jellyfin.ErrUnreachable) {
		t.Fatalf("Authorize during outage = %v", err)
	}
	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); err != nil {
		t.Fatalf("outage erased the snapshot: %v", err)
	}

	source.setViewErr("token-a", nil)
	source.setPolicy("token-a", jellyfin.Policy{IsDisabled: true})
	if err := manager.Authorize(context.Background(), user, projection.Library.SourceID); !errors.Is(err, jellyfin.ErrForbidden) {
		t.Fatalf("Authorize for disabled account = %v, want ErrForbidden", err)
	}
	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("disabled account snapshot = %v, want ErrNotFound", err)
	}
}

func TestSnapshotColdStartDoesNotServeRevokedLibrary(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	first := newSnapshotManager(t, source, st, time.Hour)
	if _, _, err := first.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	first.Close()

	revoked := newSnapshotSource()
	revoked.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	revoked.accounts["token-a"].views = nil
	second := newSnapshotManager(t, revoked, st, time.Hour)

	projection, _, err := second.Get(context.Background(), user)
	if projection != nil || !errors.Is(err, ErrNoMusicLibrary) {
		t.Fatalf("cold start with revoked library = %v, %v", projection, err)
	}
	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked snapshot row = %v, want ErrNotFound", err)
	}
}

func TestInvalidatePurgesOnlyThatAccountsSnapshots(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	source.accounts["token-b"] = snapshotAccountFor("jf-b", "lib-b", "b", "Track B")
	manager := newSnapshotManager(t, source, st, time.Hour)
	userA := snapshotUser("jf-a", "srv-a", "token-a")
	userB := snapshotUser("jf-b", "srv-a", "token-b")
	if _, _, err := manager.Get(context.Background(), userA); err != nil {
		t.Fatal(err)
	}
	if _, _, err := manager.Get(context.Background(), userB); err != nil {
		t.Fatal(err)
	}

	manager.Invalidate("jf-a")
	ctx := context.Background()
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("invalidated snapshot = %v, want ErrNotFound", err)
	}
	if _, err := st.LoadCatalogSnapshot(ctx, "srv-a", "jf-b", "auto"); err != nil {
		t.Fatalf("other account snapshot was purged: %v", err)
	}
	if projection, _, _ := manager.GetCached(userA); projection != nil {
		t.Fatal("invalidated projection remained in memory")
	}
}

func TestInvalidSnapshotIsDiscardedAndRebuilt(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	if err := st.SaveCatalogSnapshot(context.Background(), store.CatalogSnapshot{
		ServerID: "srv-a", UserID: "jf-a", LibraryKey: "auto",
		LibraryID: "lib-a", LibrarySourceID: "lib-a",
		BuiltAt: time.Now().UTC(), SyncedAt: time.Now().UTC(),
		Data: []byte(`{"Version":1,"Library":{"ID":"lib-a"}}`),
	}); err != nil {
		t.Fatal(err)
	}

	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := newSnapshotManager(t, source, st, time.Hour)
	projection, state, err := manager.Get(context.Background(), user)
	if err != nil || state != "ready" || projection == nil || projection.TrackBySource["trk-a"] == nil {
		t.Fatalf("rebuild after invalid snapshot = %v, %q, %v", projection, state, err)
	}
	row, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
	if err != nil || !strings.Contains(string(row.Data), `"Track A"`) {
		t.Fatalf("rebuilt snapshot = %v, %v", row, err)
	}
}

func TestSnapshotRestoreStripsUpstreamTranscodingURLs(t *testing.T) {
	built := time.Now().UTC()
	data, err := json.Marshal(projectionSnapshot{
		Version: snapshotVersion,
		Library: Library{ID: "lib-app", SourceID: "lib-1", Name: "Music"},
		Tracks: []*Track{{
			ID: "trk-app", SourceID: "trk-1", Title: "Track",
			MediaSources: []MediaSource{{
				SourceID: "src-1", TranscodingURL: "https://jellyfin.invalid/universal?ApiKey=secret",
			}},
		}},
		States:  map[string]ItemState{},
		BuiltAt: built, SyncedAt: built,
	})
	if err != nil {
		t.Fatal(err)
	}
	var projection Projection
	if err := json.Unmarshal(data, &projection); err != nil {
		t.Fatal(err)
	}
	track := projection.Tracks["trk-app"]
	if track == nil || len(track.MediaSources) != 1 {
		t.Fatalf("restored track = %+v", track)
	}
	if track.MediaSources[0].TranscodingURL != "" {
		t.Fatal("restored snapshot revived a token-bearing transcoding URL")
	}
}

func TestTruncatedProjectionIsNeverPersisted(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := newSnapshotManager(t, source, st, time.Hour)
	user := snapshotUser("jf-a", "srv-a", "token-a")
	projection := manager.assemble("lib-app-a", "Music", "lib-a", source.accounts["token-a"].items, true)
	if projection.BuiltAt.IsZero() {
		t.Fatal("assembled projection has no build time")
	}
	manager.saveSnapshot(user, projection, 0)
	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("truncated snapshot = %v, want ErrNotFound", err)
	}
}

func TestBackgroundRefreshDropsWarmProjectionOnPermanentDenial(t *testing.T) {
	for _, tc := range []struct {
		name      string
		deny      func(*snapshotSource)
		wantError error
	}{
		{
			name: "disabled account",
			deny: func(source *snapshotSource) {
				source.setPolicy("token-a", jellyfin.Policy{IsDisabled: true})
			},
			wantError: jellyfin.ErrForbidden,
		},
		{
			name: "revoked library",
			deny: func(source *snapshotSource) {
				source.setViews("token-a", nil)
			},
			wantError: ErrNoMusicLibrary,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })

			user := snapshotUser("jf-a", "srv-a", "token-a")
			source := newSnapshotSource()
			source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
			manager := newSnapshotManager(t, source, st, time.Hour)
			if _, _, err := manager.Get(context.Background(), user); err != nil {
				t.Fatal(err)
			}

			tc.deny(source)
			manager.mu.Lock()
			manager.entries[manager.entryKey(user)].builtAt = time.Now().Add(-time.Hour)
			manager.mu.Unlock()

			// The first stale read is still served while the refresh runs.
			stale, _, err := manager.GetCached(user)
			if err != nil || stale == nil {
				t.Fatalf("stale read = %v, %v", stale, err)
			}

			// Once the refresh observes the denial, the warm projection must
			// not remain eligible for browsing.
			waitFor(t, func() bool {
				projection, _, err := manager.GetCached(user)
				return projection == nil && errors.Is(err, tc.wantError)
			}, "permanent denial did not clear the warm projection")
			if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("denial left a durable snapshot: %v", err)
			}
		})
	}
}

type blockingSnapshotStore struct {
	SnapshotStore
	mu sync.Mutex

	blockSave   bool
	saveOnce    sync.Once
	saveStarted chan struct{}
	saveRelease chan struct{}
	blockLoad   bool
	loadOnce    sync.Once
	loadStarted chan struct{}
	loadRelease chan struct{}
}

func (b *blockingSnapshotStore) enableBlockingSave() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blockSave = true
	b.saveOnce = sync.Once{}
	b.saveStarted = make(chan struct{})
	b.saveRelease = make(chan struct{})
}

func (b *blockingSnapshotStore) enableBlockingLoad() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blockLoad = true
	b.loadOnce = sync.Once{}
	b.loadStarted = make(chan struct{})
	b.loadRelease = make(chan struct{})
}

func (b *blockingSnapshotStore) unblockSave() {
	b.mu.Lock()
	release := b.saveRelease
	b.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}

func (b *blockingSnapshotStore) unblockLoad() {
	b.mu.Lock()
	release := b.loadRelease
	b.mu.Unlock()
	if release != nil {
		select {
		case <-release:
		default:
			close(release)
		}
	}
}

func (b *blockingSnapshotStore) LoadCatalogSnapshot(ctx context.Context, serverID, userID, libraryKey string) (*store.CatalogSnapshot, error) {
	b.mu.Lock()
	block, started, release := b.blockLoad, b.loadStarted, b.loadRelease
	b.mu.Unlock()
	if block {
		b.loadOnce.Do(func() {
			if started != nil {
				close(started)
			}
		})
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return b.SnapshotStore.LoadCatalogSnapshot(ctx, serverID, userID, libraryKey)
}

func (b *blockingSnapshotStore) DeleteCatalogSnapshotsForUser(ctx context.Context, userID string) error {
	if purger, ok := b.SnapshotStore.(interface {
		DeleteCatalogSnapshotsForUser(context.Context, string) error
	}); ok {
		return purger.DeleteCatalogSnapshotsForUser(ctx, userID)
	}
	return nil
}

func (b *blockingSnapshotStore) SaveCatalogSnapshot(ctx context.Context, snapshot store.CatalogSnapshot) error {
	b.mu.Lock()
	block, started, release := b.blockSave, b.saveStarted, b.saveRelease
	b.mu.Unlock()
	if block {
		b.saveOnce.Do(func() {
			if started != nil {
				close(started)
			}
		})
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return b.SnapshotStore.SaveCatalogSnapshot(ctx, snapshot)
}

func TestInvalidateWaitsForInFlightSnapshotSaveAndLeavesNoRow(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	durable := &blockingSnapshotStore{SnapshotStore: st}
	t.Cleanup(durable.unblockSave)
	manager := newSnapshotManager(t, source, durable, time.Hour)
	if _, _, err := manager.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}

	durable.enableBlockingSave()
	manager.mu.Lock()
	manager.entries[manager.entryKey(user)].builtAt = time.Now().Add(-time.Hour)
	manager.mu.Unlock()
	if _, _, err := manager.GetCached(user); err != nil {
		t.Fatalf("stale read: %v", err)
	}
	select {
	case <-durable.saveStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not reach the snapshot save")
	}

	invalidated := make(chan struct{})
	go func() {
		manager.Invalidate(user.ID)
		close(invalidated)
	}()
	time.Sleep(5 * time.Millisecond)
	durable.unblockSave()
	select {
	case <-invalidated:
	case <-time.After(5 * time.Second):
		t.Fatal("Invalidate did not finish after the save was released")
	}

	if _, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("in-flight save resurrected an invalidated snapshot: %v", err)
	}
	if entries := manager.Entries(); entries != 0 {
		t.Fatalf("Invalidate left %d memory entries", entries)
	}
}

func TestStaleBuildSaveCannotOverwriteReplacementSnapshot(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	source := newSnapshotSource()
	source.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Track A")
	manager := newSnapshotManager(t, source, st, time.Hour)
	oldProjection, _, err := manager.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	oldEpoch := manager.entries[manager.entryKey(user)].buildEpoch
	manager.mu.Unlock()

	source.setItems("token-a", snapshotAccountFor("jf-a", "lib-a", "a", "Track B").items)
	manager.Invalidate(user.ID)
	replacement, _, err := manager.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.TrackBySource["trk-a"] == nil {
		t.Fatal("replacement projection is missing")
	}

	// A delayed save from the superseded generation must be ignored.
	manager.saveSnapshot(user, oldProjection, oldEpoch)
	row, err := st.LoadCatalogSnapshot(context.Background(), "srv-a", "jf-a", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(row.Data), "Track B") || strings.Contains(string(row.Data), "Track A\"") {
		t.Fatalf("stale build overwrote the replacement snapshot: %s", string(row.Data))
	}
}

func TestInvalidateDuringSnapshotLoadWinsOverOldRow(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user := snapshotUser("jf-a", "srv-a", "token-a")
	oldSource := newSnapshotSource()
	oldSource.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Stale Track")
	oldManager := newSnapshotManager(t, oldSource, st, time.Hour)
	if _, _, err := oldManager.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	oldManager.Close()

	durable := &blockingSnapshotStore{SnapshotStore: st}
	t.Cleanup(durable.unblockLoad)
	durable.enableBlockingLoad()
	freshSource := newSnapshotSource()
	freshSource.accounts["token-a"] = snapshotAccountFor("jf-a", "lib-a", "a", "Fresh Track")
	manager := newSnapshotManager(t, freshSource, durable, time.Hour)

	loadResult := make(chan struct{})
	go func() {
		_, _, _ = manager.GetCached(user)
		close(loadResult)
	}()
	select {
	case <-durable.loadStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("cold start did not reach the snapshot read")
	}

	invalidated := make(chan struct{})
	go func() {
		manager.Invalidate(user.ID)
		close(invalidated)
	}()
	time.Sleep(5 * time.Millisecond)
	durable.unblockLoad()
	select {
	case <-loadResult:
	case <-time.After(5 * time.Second):
		t.Fatal("cold read did not finish")
	}
	select {
	case <-invalidated:
	case <-time.After(5 * time.Second):
		t.Fatal("Invalidate did not finish")
	}

	waitFor(t, func() bool {
		projection, _, err := manager.GetCached(user)
		return err == nil && projection != nil &&
			projection.TrackBySource["trk-a"] != nil &&
			projection.TrackBySource["trk-a"].Title == "Fresh Track"
	}, "invalidation did not win over the old snapshot read")
}
