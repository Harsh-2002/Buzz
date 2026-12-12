package catalog

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

// stubSource is a controllable Source for cold-start and lifecycle tests.
type stubSource struct {
	mu        sync.Mutex
	views     int
	active    int
	maxActive int
	viewErr   error
	block     <-chan struct{}
	started   chan struct{}
	canceled  chan struct{}
}

func newStubSource() *stubSource {
	return &stubSource{
		started:  make(chan struct{}, 4),
		canceled: make(chan struct{}, 1),
	}
}

func (s *stubSource) UserViews(ctx context.Context, token, deviceID, userID string) ([]jellyfin.BaseItem, error) {
	s.mu.Lock()
	s.views++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	block := s.block
	err := s.viewErr
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()

	select {
	case s.started <- struct{}{}:
	default:
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			select {
			case s.canceled <- struct{}{}:
			default:
			}
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	return []jellyfin.BaseItem{{ID: "lib-1", Name: "Music", CollectionType: "music"}}, nil
}

func (s *stubSource) Items(ctx context.Context, token, deviceID string, params jellyfin.ItemsParams) (*jellyfin.ItemsPage, error) {
	if params.StartIndex > 0 {
		return &jellyfin.ItemsPage{TotalRecordCount: 1}, nil
	}
	return &jellyfin.ItemsPage{
		Items: []jellyfin.BaseItem{{
			ID:             "trk-1",
			Name:           "Track",
			Type:           "Audio",
			Album:          "Album",
			AlbumID:        "alb-1",
			RunTimeTicks:   1_800_000_000,
			AlbumArtists:   []jellyfin.NameID{{ID: "artist-1", Name: "Artist"}},
			MediaSources:   []jellyfin.MediaSource{{ID: "src-1", Container: "mp3", SupportsDirectPlay: true}},
			DateCreated:    "2026-12-01T00:00:00Z",
			IndexNumber:    1,
			ProductionYear: 2026,
		}},
		TotalRecordCount: 1,
	}, nil
}

func (s *stubSource) viewCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.views
}

func (s *stubSource) peakActive() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

func (s *stubSource) setViewErr(err error) {
	s.mu.Lock()
	s.viewErr = err
	s.mu.Unlock()
}

func waitForProjection(t *testing.T, manager *Manager, user User) *Projection {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		projection, state, err := manager.GetCached(user)
		if err == nil && state == "ready" && projection != nil {
			return projection
		}
		if err != nil && !errors.Is(err, ErrBuilding) {
			t.Fatalf("waiting for projection: state=%q err=%v", state, err)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("projection did not become ready")
	return nil
}

func TestGetCachedStartsOneBackgroundScan(t *testing.T) {
	release := make(chan struct{})
	source := newStubSource()
	source.block = release
	manager := NewManager(source, nil, time.Minute)
	t.Cleanup(manager.Close)

	projection, state, err := manager.GetCached(User{ID: "user-1", Token: "sensitive-token"})
	if projection != nil || state != "building" || !errors.Is(err, ErrBuilding) {
		t.Fatalf("cold GetCached = %+v, %q, %v", projection, state, err)
	}
	select {
	case <-source.started:
	case <-time.After(2 * time.Second):
		t.Fatal("background scan did not start")
	}

	// A second cold request joins the same single-flight state rather than
	// blocking or starting another scan.
	if projection, state, err := manager.GetCached(User{ID: "user-1"}); projection != nil || state != "building" || !errors.Is(err, ErrBuilding) {
		t.Fatalf("second cold GetCached = %+v, %q, %v", projection, state, err)
	}
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("view calls = %d, want 1", calls)
	}

	close(release)
	projection = waitForProjection(t, manager, User{ID: "user-1"})
	if len(projection.Tracks) != 1 {
		t.Fatalf("tracks after release = %d", len(projection.Tracks))
	}
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("Get started a duplicate scan: %d calls", calls)
	}
}

func TestConcurrentColdGetCachedStartsOneScan(t *testing.T) {
	release := make(chan struct{})
	source := newStubSource()
	source.block = release
	manager := NewManager(source, nil, time.Minute)
	t.Cleanup(manager.Close)

	const callers = 8
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			projection, state, err := manager.GetCached(User{ID: "user-1"})
			if projection != nil || state != "building" || !errors.Is(err, ErrBuilding) {
				err = errors.New("unexpected cold state")
			} else {
				err = nil
			}
			results <- err
		}()
	}
	select {
	case <-source.started:
	case <-time.After(2 * time.Second):
		t.Fatal("cold scan did not start")
	}
	for i := 0; i < callers; i++ {
		if err := <-results; err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
	}
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("concurrent cold calls started %d scans, want 1", calls)
	}
	close(release)
	waitForProjection(t, manager, User{ID: "user-1"})
}

func TestColdScansShareBoundedConcurrency(t *testing.T) {
	release := make(chan struct{})
	source := newStubSource()
	source.block = release
	manager := NewManager(source, nil, time.Minute)
	t.Cleanup(manager.Close)

	users := []User{{ID: "user-1"}, {ID: "user-2"}, {ID: "user-3"}}
	for _, user := range users {
		if _, _, err := manager.GetCached(user); !errors.Is(err, ErrBuilding) {
			t.Fatalf("cold GetCached(%s) error = %v", user.ID, err)
		}
	}
	for i := 0; i < defaultMaxConcurrentScan; i++ {
		select {
		case <-source.started:
		case <-time.After(2 * time.Second):
			t.Fatal("cold scans did not start")
		}
	}
	if peak := source.peakActive(); peak != defaultMaxConcurrentScan {
		t.Fatalf("peak concurrent scans = %d, want %d", peak, defaultMaxConcurrentScan)
	}
	close(release)
	for _, user := range users {
		waitForProjection(t, manager, user)
	}
	if peak := source.peakActive(); peak > defaultMaxConcurrentScan {
		t.Fatalf("scan concurrency exceeded bound: %d", peak)
	}
	if calls := source.viewCalls(); calls != len(users) {
		t.Fatalf("view calls = %d, want %d", calls, len(users))
	}
}

func TestCanceledCallerLeavesSharedScanRunning(t *testing.T) {
	release := make(chan struct{})
	source := newStubSource()
	source.block = release
	manager := NewManager(source, nil, time.Minute)
	t.Cleanup(manager.Close)

	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, _, err := manager.Get(ctx, User{ID: "user-1"})
		result <- err
	}()
	select {
	case <-source.started:
	case <-time.After(2 * time.Second):
		t.Fatal("cold scan did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Get error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("canceled Get did not return")
	}

	close(release)
	waitForProjection(t, manager, User{ID: "user-1"})
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("canceled caller triggered %d scans, want 1", calls)
	}
}

func TestTransientFailureBacksOffBeforeRetry(t *testing.T) {
	source := newStubSource()
	source.setViewErr(jellyfin.ErrUnreachable)
	manager := NewManager(source, nil, time.Minute)
	manager.retryBase = time.Minute
	t.Cleanup(manager.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := manager.Get(ctx, User{ID: "user-1"})
	if !errors.Is(err, jellyfin.ErrUnreachable) {
		t.Fatalf("first Get error = %v, want ErrUnreachable", err)
	}
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("view calls after failure = %d, want 1", calls)
	}

	// The backoff is active: another request reports the last failure but
	// must not launch a second scan.
	_, _, err = manager.GetCached(User{ID: "user-1"})
	if !errors.Is(err, jellyfin.ErrUnreachable) {
		t.Fatalf("GetCached during backoff error = %v, want ErrUnreachable", err)
	}
	if calls := source.viewCalls(); calls != 1 {
		t.Fatalf("backoff launched another scan: %d calls", calls)
	}

	// Expire the backoff and recover.
	manager.mu.Lock()
	manager.entries[manager.entryKey(User{ID: "user-1"})].nextRetry = time.Now().Add(-time.Second)
	manager.mu.Unlock()
	source.setViewErr(nil)

	projection, state, err := manager.Get(ctx, User{ID: "user-1"})
	if err != nil || state != "ready" || projection == nil {
		t.Fatalf("retry after backoff = %v, %q, %v", projection, state, err)
	}
	if calls := source.viewCalls(); calls != 2 {
		t.Fatalf("view calls after recovery = %d, want 2", calls)
	}
}

func TestCloseCancelsInFlightScan(t *testing.T) {
	release := make(chan struct{})
	source := newStubSource()
	source.block = release
	manager := NewManager(source, nil, time.Minute)

	waiter := make(chan error, 1)
	go func() {
		_, _, err := manager.Get(context.Background(), User{ID: "user-1"})
		waiter <- err
	}()
	select {
	case <-source.started:
	case <-time.After(2 * time.Second):
		t.Fatal("cold scan did not start")
	}
	// Both read paths fail fast while the first scan runs; only the caller
	// that started the scan waits for it.
	if _, _, err := manager.Get(context.Background(), User{ID: "user-1"}); !errors.Is(err, ErrBuilding) {
		t.Fatalf("concurrent Get error = %v, want ErrBuilding", err)
	}
	if _, _, err := manager.GetCached(User{ID: "user-1"}); !errors.Is(err, ErrBuilding) {
		t.Fatalf("cold GetCached error = %v, want ErrBuilding", err)
	}

	closed := make(chan struct{})
	go func() {
		manager.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return after canceling the scan")
	}
	select {
	case err := <-waiter:
		if !errors.Is(err, ErrBuilding) {
			t.Fatalf("waiting Get after Close error = %v, want ErrBuilding", err)
		}
	case <-time.After(time.Second):
		t.Fatal("waiting Get did not unblock after Close")
	}
	select {
	case <-source.canceled:
	case <-time.After(time.Second):
		t.Fatal("source context was not canceled")
	}
	if _, _, err := manager.GetCached(User{ID: "user-1"}); !errors.Is(err, ErrBuilding) {
		t.Fatalf("GetCached after Close error = %v, want ErrBuilding", err)
	}
	// Close is idempotent and safe after the scan has stopped.
	manager.Close()
}

func TestSanitizeBuildErrorDropsUnknownDetail(t *testing.T) {
	secret := errors.New("https://jellyfin.internal/?api_key=secret")
	if got := sanitizeBuildError(secret); !errors.Is(got, jellyfin.ErrBadResponse) {
		t.Fatalf("unknown error sanitized to %v, want ErrBadResponse", got)
	}
	if got := sanitizeBuildError(context.DeadlineExceeded); !errors.Is(got, jellyfin.ErrTimeout) {
		t.Fatalf("deadline error sanitized to %v, want ErrTimeout", got)
	}
	if got := sanitizeBuildError(jellyfin.ErrRateLimited); !errors.Is(got, jellyfin.ErrRateLimited) {
		t.Fatalf("rate-limit error sanitized to %v", got)
	}
}
