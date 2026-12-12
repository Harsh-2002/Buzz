package catalog

import (
	"context"
	"strings"
	"time"
)

// A projection is rebuilt from Jellyfin no more often than the account's
// refresh interval, whatever the request rate. Reads are always served from the
// cached projection (memory, then the durable snapshot); an expired interval
// only starts one background rebuild on the next request, so an idle account
// leaves no timer behind. "Refresh now" is the only way to refresh sooner.
const (
	DefaultRefreshInterval = 15 * time.Minute
	MinRefreshInterval     = time.Minute
	MaxRefreshInterval     = 24 * time.Hour
)

// WithClock replaces the wall clock used for staleness and retry decisions.
// It is meant for tests; the build time of a projection then also comes from
// this clock.
func WithClock(now func() time.Time) Option {
	return func(m *Manager) {
		if now != nil {
			m.nowFn = now
		}
	}
}

// WithRefreshIntervals reads each account's saved refresh interval. ok=false
// means "no saved value, use the default". The function is called outside
// every manager lock, once when an account's entry is first loaded; later
// changes arrive through SetRefreshInterval.
func WithRefreshIntervals(read func(ctx context.Context, serverID, userID string) (time.Duration, bool)) Option {
	return func(m *Manager) {
		m.intervals = read
	}
}

func (m *Manager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// builtTime is when a freshly built projection counts as built.
func (m *Manager) builtTime(p *Projection) time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return p.BuiltAt
}

// ClampRefreshInterval limits d to the supported range.
func ClampRefreshInterval(d time.Duration) time.Duration {
	switch {
	case d < MinRefreshInterval:
		return MinRefreshInterval
	case d > MaxRefreshInterval:
		return MaxRefreshInterval
	default:
		return d
	}
}

func (m *Manager) intervalOf(e *entry) time.Duration {
	if e.interval > 0 {
		return e.interval
	}
	return m.ttl
}

func (m *Manager) savedInterval(ctx context.Context, user User) time.Duration {
	if m.intervals == nil || user.ServerID == "" || user.ID == "" {
		return 0
	}
	d, ok := m.intervals(ctx, user.ServerID, user.ID)
	if !ok || d <= 0 {
		return 0
	}
	return ClampRefreshInterval(d)
}

// SetRefreshInterval applies a newly saved interval to this account's cached
// entries. It never starts a build by itself: a shorter interval takes effect
// on the next request, and only once that much time has passed since the last
// build.
func (m *Manager) SetRefreshInterval(serverID, userID string, d time.Duration) {
	d = ClampRefreshInterval(d)
	needle := serverID + "\x00" + userID + "\x00"
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, e := range m.entries {
		if strings.HasPrefix(key, needle) {
			e.interval = d
		}
	}
}

// RefreshStatus describes one account's projection freshness for Settings.
type RefreshStatus struct {
	// BuiltAt is when the cached projection was built; zero before the first
	// build completes.
	BuiltAt time.Time
	// NextAt is the earliest time the next automatic refresh may start; zero
	// while there is no projection yet or one is building.
	NextAt     time.Time
	Interval   time.Duration
	Refreshing bool
}

// Status reports the account's projection freshness. Like any read it may
// start the single automatic refresh whose interval has elapsed, but never
// more.
func (m *Manager) Status(user User) RefreshStatus {
	_, _, _ = m.get(context.Background(), user, false)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[m.entryKey(user)]
	if e == nil {
		return RefreshStatus{Interval: m.ttl}
	}
	return m.statusLocked(e)
}

func (m *Manager) statusLocked(e *entry) RefreshStatus {
	status := RefreshStatus{Interval: m.intervalOf(e), Refreshing: e.building}
	if e.projection == nil {
		return status
	}
	status.BuiltAt = e.builtAt
	if !e.building {
		status.NextAt = e.builtAt.Add(status.Interval)
		if e.nextRetry.After(status.NextAt) {
			status.NextAt = e.nextRetry
		}
	}
	return status
}

// RefreshNow starts a rebuild immediately, ignoring the interval and any
// failure backoff, unless one is already running. The caller rate limits it.
// It reports whether a rebuild is now running and the resulting status.
func (m *Manager) RefreshNow(user User) (bool, RefreshStatus) {
	_, _, _ = m.get(context.Background(), user, false)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[m.entryKey(user)]
	if e == nil || m.closed {
		return false, RefreshStatus{Interval: m.ttl}
	}
	m.startBuildLocked(e, user)
	return e.building, m.statusLocked(e)
}
