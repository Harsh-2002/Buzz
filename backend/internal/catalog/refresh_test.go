package catalog

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeClock is a manually advanced clock for the refresh scheduler.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// refreshScans counts the item scans a source has served; one build is one
// scan of a one-page library.
func refreshScans(source *stubSource) int {
	source.mu.Lock()
	defer source.mu.Unlock()
	return source.views
}

func waitForScans(t *testing.T, source *stubSource, want int) {
	t.Helper()
	waitFor(t, func() bool { return refreshScans(source) >= want }, "scan count did not reach target")
	// A scan in flight finishes before the next assertion.
	time.Sleep(20 * time.Millisecond)
	if got := refreshScans(source); got != want {
		t.Fatalf("scans = %d, want %d", got, want)
	}
}

func TestRefreshHappensOnlyAtTheInterval(t *testing.T) {
	clock := newFakeClock()
	source := newStubSource()
	manager := NewManager(source, nil, 10*time.Minute, WithClock(clock.Now))
	t.Cleanup(manager.Close)
	user := User{ID: "u1", ServerID: "s1", Token: "t", DeviceID: "d"}

	// The first read builds the projection once.
	if _, _, err := manager.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	waitForScans(t, source, 1)

	// Hundreds of reads inside the interval, at any pace, never reach Jellyfin.
	for i := 0; i < 200; i++ {
		clock.Advance(2 * time.Second) // 400s in total, under 10 minutes
		if _, state, err := manager.GetCached(user); err != nil || state != "ready" {
			t.Fatalf("read %d: state=%q err=%v", i, state, err)
		}
	}
	waitForScans(t, source, 1)

	// Past the interval one read serves the old data and starts one refresh;
	// further reads join it instead of starting another.
	clock.Advance(10 * time.Minute)
	for i := 0; i < 20; i++ {
		if _, _, err := manager.GetCached(user); err != nil {
			t.Fatal(err)
		}
	}
	waitForScans(t, source, 2)

	// The refresh reset the clock for the next interval.
	status := manager.Status(user)
	if !status.BuiltAt.Equal(clock.Now()) {
		t.Fatalf("built at %v, want the refresh time %v", status.BuiltAt, clock.Now())
	}
	if want := clock.Now().Add(10 * time.Minute); !status.NextAt.Equal(want) {
		t.Fatalf("next refresh at %v, want %v", status.NextAt, want)
	}
	clock.Advance(9 * time.Minute)
	_, _, _ = manager.GetCached(user)
	waitForScans(t, source, 2)
}

func TestRefreshIntervalIsPerAccount(t *testing.T) {
	clock := newFakeClock()
	source := newStubSource()
	saved := map[string]time.Duration{"a": 5 * time.Minute, "b": 60 * time.Minute}
	manager := NewManager(source, nil, 15*time.Minute, WithClock(clock.Now),
		WithRefreshIntervals(func(_ context.Context, _, userID string) (time.Duration, bool) {
			d, ok := saved[userID]
			return d, ok
		}))
	t.Cleanup(manager.Close)
	a := User{ID: "a", ServerID: "s", Token: "ta", DeviceID: "d"}
	b := User{ID: "b", ServerID: "s", Token: "tb", DeviceID: "d"}
	c := User{ID: "c", ServerID: "s", Token: "tc", DeviceID: "d"} // nothing saved: the default

	for _, user := range []User{a, b, c} {
		if _, _, err := manager.Get(context.Background(), user); err != nil {
			t.Fatal(err)
		}
	}
	waitForScans(t, source, 3)

	clock.Advance(6 * time.Minute) // only a's 5 minutes have passed
	for _, user := range []User{a, b, c} {
		_, _, _ = manager.GetCached(user)
	}
	waitForScans(t, source, 4)

	clock.Advance(10 * time.Minute) // 16 minutes: c's default 15 has passed, b's 60 has not
	for _, user := range []User{b, c} {
		_, _, _ = manager.GetCached(user)
	}
	waitForScans(t, source, 5)

	if got := manager.Status(a).Interval; got != 5*time.Minute {
		t.Fatalf("a interval = %v", got)
	}
	if got := manager.Status(c).Interval; got != 15*time.Minute {
		t.Fatalf("c interval = %v", got)
	}
}

func TestSetRefreshIntervalAppliesWithoutBuilding(t *testing.T) {
	clock := newFakeClock()
	source := newStubSource()
	manager := NewManager(source, nil, 15*time.Minute, WithClock(clock.Now))
	t.Cleanup(manager.Close)
	user := User{ID: "u", ServerID: "s", Token: "t", DeviceID: "d"}
	if _, _, err := manager.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	waitForScans(t, source, 1)

	// Raising the interval postpones the next refresh; lowering it never
	// refreshes by itself, only when asked again after the new interval.
	manager.SetRefreshInterval("s", "u", time.Hour)
	clock.Advance(30 * time.Minute)
	_, _, _ = manager.GetCached(user)
	waitForScans(t, source, 1)

	manager.SetRefreshInterval("s", "u", 20*time.Minute)
	waitForScans(t, source, 1)
	_, _, _ = manager.GetCached(user)
	waitForScans(t, source, 2)

	// Out-of-range values are clamped rather than disabling or hammering.
	manager.SetRefreshInterval("s", "u", time.Second)
	if got := manager.Status(user).Interval; got != MinRefreshInterval {
		t.Fatalf("interval = %v, want the minimum", got)
	}
}

func TestRefreshNowIgnoresIntervalAndBackoffButNotARunningBuild(t *testing.T) {
	clock := newFakeClock()
	source := newStubSource()
	manager := NewManager(source, nil, time.Hour, WithClock(clock.Now))
	t.Cleanup(manager.Close)
	user := User{ID: "u", ServerID: "s", Token: "t", DeviceID: "d"}
	if _, _, err := manager.Get(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	waitForScans(t, source, 1)

	clock.Advance(time.Minute)
	started, status := manager.RefreshNow(user)
	if !started || !status.Refreshing {
		t.Fatalf("RefreshNow = %v, %+v", started, status)
	}
	waitForScans(t, source, 2)
	if got := manager.Status(user); got.Refreshing || !got.BuiltAt.Equal(clock.Now()) {
		t.Fatalf("after refresh: %+v", got)
	}

	// While one build runs, another request does not start a second.
	release := make(chan struct{})
	source.mu.Lock()
	source.block = release
	source.mu.Unlock()
	if started, _ := manager.RefreshNow(user); !started {
		t.Fatal("RefreshNow did not start")
	}
	waitFor(t, func() bool { return manager.Status(user).Refreshing }, "build did not begin")
	manager.RefreshNow(user)
	manager.RefreshNow(user)
	close(release)
	waitFor(t, func() bool { return !manager.Status(user).Refreshing }, "build did not finish")
	waitForScans(t, source, 3)
}
