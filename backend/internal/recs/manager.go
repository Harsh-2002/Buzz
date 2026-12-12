package recs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	recHistoryBudget = 5 * time.Second
	recPersistBudget = 10 * time.Second
	recRetryBase     = 30 * time.Second
	recRetryMax      = 30 * time.Minute
)

// DataStore is the store surface the recommendation manager needs. It keeps
// ranking and persistence separable, and it makes the background job testable
// with a small fake.
type DataStore interface {
	RecentHistory(ctx context.Context, userID string, limit int) ([]store.HistoryEvent, error)
	ActiveFeedback(ctx context.Context, userID string, now time.Time) ([]store.Feedback, error)
	LoadRecProfile(ctx context.Context, userID string) (*store.RecProfileRow, error)
	SaveRecProfile(ctx context.Context, row store.RecProfileRow) error
	ReplaceRecStats(ctx context.Context, userID string, items []store.RecItemStat, artists []store.RecArtistStat, genres []store.RecGenreStat) error
	ReplaceRecCooccur(ctx context.Context, scope string, edges []store.RecCooccur) error
	InsertRecDecisions(ctx context.Context, decisions []store.RecDecision) error
	MarkRecDecisionOutcome(ctx context.Context, userID, itemID, outcome string, at time.Time, window time.Duration) error
	PurgeRecDecisions(ctx context.Context, before time.Time) (int64, error)
	PurgeFeedback(ctx context.Context, before time.Time) (int64, error)
	RecordRecModel(ctx context.Context, model store.RecModel) error
	ClearRecommendationData(ctx context.Context, userID string) error
}

// Manager owns the cache, the single background builder, and the bounded
// decision log. Requests never wait for a rebuild: a missing profile falls
// back to the heuristic while the worker catches up.
type Manager struct {
	store     DataStore
	engine    *Engine
	cfg       Config
	logger    *slog.Logger
	now       func() time.Time
	closeOnce sync.Once
	wg        sync.WaitGroup
	done      chan struct{}
	wake      chan string

	mu         sync.Mutex
	profiles   map[string]*Profile
	inputs     map[string]*userInput
	building   map[string]bool
	dirty      map[string]bool
	pending    map[string]int // wake-ups queued or being processed, per user
	version    int64
	generation map[string]uint64
	failures   map[string]int
	retryAt    map[string]time.Time
	candidates map[string]candidateSnapshot

	// writeMu serializes Clear against an in-flight profile snapshot so a
	// completed clear can never be undone by the rebuild that was running.
	writeMu sync.Mutex

	catalogMu    sync.Mutex
	catalogs     map[*catalog.Projection]*Catalog
	catalogOrder []*catalog.Projection

	viewMu    sync.Mutex
	views     map[*catalog.Projection]*LibraryView
	viewOrder []*catalog.Projection

	decisionCh chan []store.RecDecision
	outcomeCh  chan outcomeEvent
}

// RequestHistoryWindow is how many of the newest history events a request
// hands to Observe. A slice that long may be a truncated view of the account's
// history, so the background worker never builds a profile from it: it reads
// the full history instead. A shorter slice is the whole history.
const RequestHistoryWindow = 500

// HomeCandidateLimit bounds the profile-scored set Home uses for its seed
// shelf. It is a retrieval stage, not a display cap.
const HomeCandidateLimit = 1500

type candidateSnapshot struct {
	version     int64
	fingerprint string
	ids         []string
}

type userInput struct {
	catalog  *Catalog
	history  []store.HistoryEvent
	feedback []store.Feedback
}

type outcomeEvent struct {
	userID string
	itemID string
	event  string
	at     time.Time
}

// Options configures the manager.
type Options struct {
	Store  DataStore
	Config Config
	Logger *slog.Logger
	Now    func() time.Time
}

// NewManager starts the one background worker. Call Close before the store.
func NewManager(opts Options) *Manager {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := &Manager{
		store: opts.Store, engine: NewEngine(opts.Config), cfg: NormalizeConfig(opts.Config),
		logger: opts.Logger, now: opts.Now, done: make(chan struct{}), wake: make(chan string, 64),
		profiles: make(map[string]*Profile), inputs: make(map[string]*userInput),
		building: make(map[string]bool), dirty: make(map[string]bool), pending: make(map[string]int),
		generation: make(map[string]uint64), failures: make(map[string]int),
		retryAt: make(map[string]time.Time), candidates: make(map[string]candidateSnapshot),
		catalogs:   make(map[*catalog.Projection]*Catalog),
		views:      make(map[*catalog.Projection]*LibraryView),
		decisionCh: make(chan []store.RecDecision, 32),
		outcomeCh:  make(chan outcomeEvent, 64),
	}
	m.wg.Add(1)
	go m.run()
	return m
}

// Engine returns the stateless ranker for callers that already have a profile.
func (m *Manager) Engine() *Engine { return m.engine }

// Mode returns the configured recommendation mode.
func (m *Manager) Mode() string {
	if m == nil {
		return ModeOff
	}
	return m.cfg.Mode
}

// Catalog builds or refreshes the cached engine view of one account's visible
// projection. Hidden tracks are absent from the projection, so they cannot
// enter this catalog.
func (m *Manager) Catalog(p *catalog.Projection) *Catalog {
	if m == nil || p == nil {
		return nil
	}
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()
	if c := m.catalogs[p]; c != nil {
		// A projection rebuild changes SyncedAt and brings fresh Jellyfin
		// state. Favorite writes mutate the same projection in place, so the
		// favorite handlers force RefreshCatalog explicitly.
		if c.syncedAt.Load() != p.SyncedAt.UnixNano() {
			c.RefreshState(p)
			c.syncedAt.Store(p.SyncedAt.UnixNano())
		}
		return c
	}
	c := NewCatalogFromProjection(p)
	if c == nil {
		return nil
	}
	m.catalogs[p] = c
	m.catalogOrder = append(m.catalogOrder, p)
	for len(m.catalogOrder) > 8 {
		oldest := m.catalogOrder[0]
		m.catalogOrder = m.catalogOrder[1:]
		delete(m.catalogs, oldest)
	}
	return c
}

// RefreshCatalog publishes current projection state after an in-place
// favorite write without rebuilding the content catalog.
func (m *Manager) RefreshCatalog(p *catalog.Projection) *Catalog {
	if m == nil || p == nil {
		return nil
	}
	c := m.Catalog(p)
	if c != nil {
		c.RefreshState(p)
		c.syncedAt.Store(p.SyncedAt.UnixNano())
	}
	return c
}

// LibraryView returns the cached Home orderings for one account's visible
// projection. The projection pointer is stable per account in the catalog
// manager, so the full-library sorts run only when the projection is replaced.
func (m *Manager) LibraryView(p *catalog.Projection) *LibraryView {
	if p == nil {
		return nil
	}
	if m == nil {
		return BuildLibraryView(p)
	}
	m.viewMu.Lock()
	defer m.viewMu.Unlock()
	if v := m.views[p]; v != nil {
		return v
	}
	v := BuildLibraryView(p)
	if v == nil {
		return nil
	}
	m.views[p] = v
	m.viewOrder = append(m.viewOrder, p)
	for len(m.viewOrder) > 8 {
		oldest := m.viewOrder[0]
		m.viewOrder = m.viewOrder[1:]
		delete(m.views, oldest)
	}
	return v
}

// Profile returns the cached profile, loading it from the store on first use.
// It never builds from history synchronously.
func (m *Manager) Profile(userID string) *Profile {
	if m == nil || userID == "" {
		return nil
	}
	m.mu.Lock()
	if p := m.profiles[userID]; p != nil {
		m.mu.Unlock()
		return p
	}
	m.mu.Unlock()
	if m.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	row, err := m.store.LoadRecProfile(ctx, userID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			m.logger.Warn("recommendation profile load failed", "error", err)
		}
		return nil
	}
	p, err := DecodeProfile(row.Data)
	if err != nil {
		m.logger.Warn("recommendation profile decode failed", "error", err)
		return nil
	}
	p.Version = row.Version
	m.mu.Lock()
	if existing := m.profiles[userID]; existing != nil {
		m.mu.Unlock()
		return existing
	}
	m.profiles[userID] = p
	if row.Version > m.version {
		m.version = row.Version
	}
	m.mu.Unlock()
	return p
}

// Observe hands the worker the latest request-time inputs. It is non-blocking
// and coalesces repeated requests for the same user.
func (m *Manager) Observe(userID string, cat *Catalog, history []store.HistoryEvent, feedback []store.Feedback) {
	if m == nil || userID == "" {
		return
	}
	m.mu.Lock()
	input := m.inputs[userID]
	if input == nil {
		input = &userInput{}
		m.inputs[userID] = input
	}
	if cat != nil {
		input.catalog = cat
	}
	if history != nil {
		input.history = history
	}
	input.feedback = feedback
	profile := m.profiles[userID]
	stale := profile == nil || len(history) > 0 && !history[0].At.IsZero() && history[0].At.After(profile.LastEventAt) ||
		profile != nil && newestSeq(history) > profile.HistorySeq
	if stale || m.dirty[userID] {
		m.dirty[userID] = true
	}
	m.mu.Unlock()
	if stale {
		m.enqueue(userID)
	}
}

// Notify schedules a rebuild after a history write without waiting for the
// next catalog request. A full history query runs in the worker.
func (m *Manager) Notify(userID string) {
	if m == nil || userID == "" {
		return
	}
	m.mu.Lock()
	m.dirty[userID] = true
	if input := m.inputs[userID]; input != nil {
		// Force the worker to read the new history/feedback rather than
		// rebuilding from a request snapshot taken before the write.
		input.history = nil
		input.feedback = nil
	}
	m.mu.Unlock()
	m.enqueue(userID)
}

func (m *Manager) enqueue(userID string) {
	// Count the wake-up before it is visible to the worker so Settled never
	// sees a gap between "queued" and "being processed".
	m.mu.Lock()
	m.pending[userID]++
	m.mu.Unlock()
	select {
	case m.wake <- userID:
	case <-m.done:
		m.wakeDone(userID)
	default:
		// The worker is busy; the user stays dirty and the five-minute
		// refresh retries. Losing a wake-up must not block a request.
		m.wakeDone(userID)
	}
}

// wakeDone retires one counted wake-up.
func (m *Manager) wakeDone(userID string) {
	m.mu.Lock()
	if m.pending[userID] <= 1 {
		delete(m.pending, userID)
	} else {
		m.pending[userID]--
	}
	m.mu.Unlock()
}

// RebuildNow is the synchronous test/admin path. It never runs in a request.
func (m *Manager) RebuildNow(ctx context.Context, userID string, cat *Catalog, history []store.HistoryEvent, feedback []store.Feedback) error {
	if m == nil || userID == "" || cat == nil {
		return errors.New("recs: rebuild requires a user and catalog")
	}
	if history == nil && m.store != nil {
		var err error
		history, err = m.store.RecentHistory(ctx, userID, 200000)
		if err != nil {
			return err
		}
	}
	if feedback == nil && m.store != nil {
		feedback, _ = m.store.ActiveFeedback(ctx, userID, m.now().UTC())
	}
	return m.rebuild(ctx, userID, cat, history, feedback)
}

func (m *Manager) rebuild(ctx context.Context, userID string, cat *Catalog, history []store.HistoryEvent, feedback []store.Feedback) error {
	events := fromStoreEvents(history)
	favorites := catalogFavorites(cat)
	recFeedback := make([]Feedback, 0, len(feedback))
	for _, fb := range feedback {
		recFeedback = append(recFeedback, Feedback{ItemID: fb.ItemID, Action: fb.Action, CreatedAt: fb.CreatedAt})
	}
	now := m.now().UTC()
	m.mu.Lock()
	prev := m.profiles[userID]
	version := m.version + 1
	m.version = version
	generation := m.generation[userID]
	m.mu.Unlock()

	var profile *Profile
	if prev != nil {
		switch fullRebuildReason(prev, cat, events, recFeedback) {
		case rebuildLateEvents:
			m.logger.Info("recommendation profile rebuilt in full for late history events")
		case rebuildLegacySeq:
			m.logger.Info("recommendation profile rebuilt in full to record its history watermark")
		}
		profile = UpdateProfile(prev, cat, events, favorites, recFeedback, now, m.cfg.HalfLife)
	} else {
		profile = BuildProfile(userID, cat, events, favorites, recFeedback, now, m.cfg.HalfLife)
	}
	profile.Version = version
	data, err := profile.Encode()
	if err != nil {
		m.noteFailure(userID)
		return err
	}
	if m.store != nil {
		// Persistence is bounded and chunked by the store. A stale clear wins:
		// the rebuild skips its snapshot instead of resurrecting deleted rows.
		ctx, cancel := context.WithTimeout(ctx, recPersistBudget)
		defer cancel()
		m.writeMu.Lock()
		m.mu.Lock()
		current := m.generation[userID]
		m.mu.Unlock()
		if current == generation {
			err = m.persist(ctx, userID, store.RecProfileRow{
				UserID: userID, Version: version, Data: data, UpdatedAt: now,
			}, profile, cat)
		}
		m.writeMu.Unlock()
		if err != nil {
			m.noteFailure(userID)
			return err
		}
	}
	m.mu.Lock()
	if m.generation[userID] != generation {
		m.building[userID] = false
		m.mu.Unlock()
		return nil
	}
	m.profiles[userID] = profile
	delete(m.dirty, userID)
	delete(m.failures, userID)
	delete(m.retryAt, userID)
	m.building[userID] = false
	m.mu.Unlock()
	// Warm the bounded Home candidate set in the worker so the first request
	// after a rebuild does not pay for the full-library profile scan. A clear
	// that raced this rebuild must not leave a candidate snapshot behind.
	m.mu.Lock()
	active := m.generation[userID] == generation
	m.mu.Unlock()
	if active && cat != nil {
		m.HomeCandidates(userID, cat, profile, now)
	}
	return nil
}

// HomeCandidates returns the cached profile-scored candidate IDs for Home. It
// is computed once per profile version and catalog, then reused by requests.
func (m *Manager) HomeCandidates(userID string, cat *Catalog, profile *Profile, now time.Time) []string {
	if m == nil || cat == nil || profile == nil {
		return nil
	}
	m.mu.Lock()
	cached := m.candidates[userID]
	m.mu.Unlock()
	if cached.version == profile.Version && cached.fingerprint == cat.Fingerprint {
		return cached.ids
	}
	ids := m.engine.TopCandidates(RankRequest{
		Catalog: cat, Profile: profile, Limit: HomeCandidateLimit, Now: now,
	}, HomeCandidateLimit)
	m.mu.Lock()
	m.candidates[userID] = candidateSnapshot{version: profile.Version, fingerprint: cat.Fingerprint, ids: ids}
	m.mu.Unlock()
	return ids
}

// persist writes the derived tables before the profile row. The profile row is
// the commit marker a later process loads; stats and co-occurrence are
// rebuildable and must never make an older profile look newer than its evidence.
func (m *Manager) persist(ctx context.Context, userID string, row store.RecProfileRow, profile *Profile, cat *Catalog) error {
	if err := m.store.ReplaceRecStats(ctx, userID, profileItemStats(profile), profileArtistStats(profile, cat), profileGenreStats(profile, cat)); err != nil {
		return err
	}
	if profile.Cooccur != nil {
		if err := m.store.ReplaceRecCooccur(ctx, "user:"+userID, profileCooccur(profile)); err != nil {
			return err
		}
	}
	if err := m.store.SaveRecProfile(ctx, row); err != nil {
		return err
	}
	_ = m.store.RecordRecModel(ctx, store.RecModel{
		Version: row.Version, Kind: "profile", TrainedAt: row.UpdatedAt,
		Params:  "half-life=" + itoa(int(profile.HalfLifeDays)) + "d",
		Metrics: "events=" + itoa(profile.EventCount),
		Status:  "ready",
	})
	return nil
}

// catalogFavorites expands current track and album favorites. A Jellyfin album
// favorite does not imply per-track favorite flags, so album favorites are
// expanded here to give their tracks the favorite affinity the user intended.
func catalogFavorites(cat *Catalog) []string {
	if cat == nil {
		return nil
	}
	albumFavorite := make(map[string]bool, len(cat.Albums))
	for id := range cat.Albums {
		albumFavorite[id] = cat.Favorite(id)
	}
	seen := make(map[string]bool, len(cat.Tracks))
	out := make([]string, 0)
	for _, id := range cat.TrackIDs {
		track := cat.Tracks[id]
		if track == nil || seen[id] {
			continue
		}
		if cat.Favorite(id) || albumFavorite[track.AlbumID] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (m *Manager) noteFailure(userID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failures[userID]++
	attempt := m.failures[userID]
	delay := recRetryBase
	for i := 1; i < attempt && delay < recRetryMax; i++ {
		delay *= 2
	}
	if delay > recRetryMax {
		delay = recRetryMax
	}
	m.retryAt[userID] = m.now().UTC().Add(delay)
}

func (m *Manager) backingOff(userID string) bool {
	m.mu.Lock()
	until := m.retryAt[userID]
	m.mu.Unlock()
	return !until.IsZero() && m.now().UTC().Before(until)
}

func (m *Manager) run() {
	defer m.wg.Done()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.done:
			return
		case userID := <-m.wake:
			m.process(userID)
			m.wakeDone(userID)
		case batch := <-m.decisionCh:
			m.writeDecisions(batch)
		case outcome := <-m.outcomeCh:
			m.writeOutcome(outcome)
		case <-ticker.C:
			m.refreshDirty()
			m.purge()
		}
	}
}

func (m *Manager) process(userID string) {
	if m.backingOff(userID) {
		return
	}
	m.mu.Lock()
	if m.building[userID] {
		m.dirty[userID] = true
		m.mu.Unlock()
		return
	}
	input := m.inputs[userID]
	if input == nil || input.catalog == nil {
		m.mu.Unlock()
		return
	}
	m.building[userID] = true
	history := input.history
	feedback := input.feedback
	cat := input.catalog
	m.mu.Unlock()

	readCtx, readCancel := context.WithTimeout(context.Background(), recHistoryBudget)
	if len(history) >= RequestHistoryWindow {
		// Possibly truncated: a profile built from it would ignore everything
		// older than the window until some unrelated full rebuild.
		history = nil
	}
	if history == nil && m.store != nil {
		var err error
		history, err = m.store.RecentHistory(readCtx, userID, 200000)
		if err != nil {
			readCancel()
			m.logger.Warn("recommendation history read failed", "error", err)
			m.mu.Lock()
			m.building[userID] = false
			m.mu.Unlock()
			m.noteFailure(userID)
			return
		}
	}
	if feedback == nil && m.store != nil {
		feedback, _ = m.store.ActiveFeedback(readCtx, userID, m.now().UTC())
	}
	readCancel()
	if err := m.rebuild(context.Background(), userID, cat, history, feedback); err != nil {
		m.mu.Lock()
		attempt := m.failures[userID]
		retry := m.retryAt[userID]
		m.mu.Unlock()
		m.logger.Warn("recommendation profile rebuild failed", "error", err, "attempt", attempt, "retry_at", retry)
		m.mu.Lock()
		m.building[userID] = false
		m.mu.Unlock()
	}
}

func (m *Manager) refreshDirty() {
	m.mu.Lock()
	users := make([]string, 0, len(m.dirty))
	for userID := range m.dirty {
		users = append(users, userID)
	}
	m.mu.Unlock()
	sort.Strings(users)
	for _, userID := range users {
		m.process(userID)
	}
}

func (m *Manager) purge() {
	if m.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	now := m.now().UTC()
	if n, err := m.store.PurgeRecDecisions(ctx, now.Add(-90*24*time.Hour)); err == nil && n > 0 {
		m.logger.Info("recommendation decision retention purge", "rows", n)
	}
	if n, err := m.store.PurgeFeedback(ctx, now); err == nil && n > 0 {
		m.logger.Info("recommendation feedback expiry purge", "rows", n)
	}
}

// LogImpressions queues what was shown. The channel is bounded; dropping an
// impression is preferable to blocking a Home response.
//
// profile is the snapshot that ranked the response, so each row records the
// model version that actually produced it. Re-reading the cache here would
// race a rebuild that finished after ranking and stamp a newer version on
// decisions it never made. A nil profile (heuristic ranking) logs version 0.
func (m *Manager) LogImpressions(userID, surface string, profile *Profile, scored []Scored) {
	if m == nil || userID == "" || len(scored) == 0 {
		return
	}
	version := int64(0)
	if profile != nil {
		version = profile.Version
	}
	batch := make([]store.RecDecision, 0, len(scored))
	now := m.now().UTC()
	for _, item := range scored {
		signals, _ := json.Marshal(item.SignalTexts(3))
		batch = append(batch, store.RecDecision{
			UserID: userID, Surface: surface, ItemID: item.Track.ID,
			ModelVersion: version, Score: item.Score, Signals: string(signals), CreatedAt: now,
		})
	}
	select {
	case m.decisionCh <- batch:
	case <-m.done:
	default:
	}
}

// LogOutcome attaches a play/skip result to recent impressions. It is called
// from the history write path and never blocks.
func (m *Manager) LogOutcome(userID, trackID, event string, at time.Time) {
	if m == nil || userID == "" || trackID == "" {
		return
	}
	outcome := ""
	switch event {
	case "start":
		outcome = "started"
	case "complete":
		outcome = "completed"
	case "skip":
		outcome = "skipped"
	}
	if outcome == "" {
		return
	}
	select {
	case m.outcomeCh <- outcomeEvent{userID: userID, itemID: trackID, event: outcome, at: at}:
	case <-m.done:
	default:
	}
}

func (m *Manager) writeDecisions(batch []store.RecDecision) {
	if m.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := m.store.InsertRecDecisions(ctx, batch); err != nil {
		m.logger.Warn("recommendation decision write failed", "error", err)
	}
}

func (m *Manager) writeOutcome(outcome outcomeEvent) {
	if m.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.store.MarkRecDecisionOutcome(ctx, outcome.userID, outcome.itemID, outcome.event, outcome.at, 10*time.Minute); err != nil {
		m.logger.Warn("recommendation outcome write failed", "error", err)
	}
}

// Clear removes one account's recommendation state and cached profile. It is
// for an explicit account-deletion/clear-history action, never sign-out.
func (m *Manager) Clear(ctx context.Context, userID string) error {
	if m == nil || m.store == nil {
		return nil
	}
	// The generation bump and delete are serialized with a rebuild's persist
	// step, so a rebuild that already read the old state cannot write it back
	// after this clear returns.
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.mu.Lock()
	m.generation[userID]++
	m.mu.Unlock()
	if err := m.store.ClearRecommendationData(ctx, userID); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.profiles, userID)
	delete(m.inputs, userID)
	delete(m.dirty, userID)
	delete(m.building, userID)
	delete(m.failures, userID)
	delete(m.retryAt, userID)
	delete(m.candidates, userID)
	m.mu.Unlock()
	return nil
}

// Close stops the worker and waits for it. It does not delete any data.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		close(m.done)
	})
	m.wg.Wait()
}

// ProfileReady reports whether a cached profile exists. Tests use it to avoid
// time-based waits without exposing profile contents.
func (m *Manager) ProfileReady(userID string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.profiles[userID] != nil
}

// WaitProfile waits for the background builder in tests.
func (m *Manager) WaitProfile(ctx context.Context, userID string) bool {
	if m == nil {
		return false
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if m.ProfileReady(userID) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// newestSeq is the highest store insertion order in a history slice.
func newestSeq(history []store.HistoryEvent) int64 {
	var max int64
	for _, e := range history {
		if e.Seq > max {
			max = e.Seq
		}
	}
	return max
}

func fromStoreEvents(events []store.HistoryEvent) []Event {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		out = append(out, Event{
			Seq: e.Seq, EventID: e.EventID, TrackID: e.TrackID, AlbumID: e.AlbumID, ArtistID: e.ArtistID,
			Event: e.Event, PositionMs: e.PositionMs, Source: e.Source, At: e.At,
		})
	}
	return out
}

func profileItemStats(p *Profile) []store.RecItemStat {
	out := make([]store.RecItemStat, 0, len(p.Items))
	for id := range p.Items {
		out = append(out, store.RecItemStat{
			TrackID: id, Starts: p.Starts[id], Completes: p.Completes[id], Skips: p.Skips[id],
			LastStartedAt: p.LastStarted[id], LastCompletedAt: p.LastCompleted[id],
			LastSkippedAt: p.LastSkipped[id], Affinity: p.Items[id],
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TrackID < out[j].TrackID })
	return out
}

func profileArtistStats(p *Profile, cat *Catalog) []store.RecArtistStat {
	if cat == nil {
		return nil
	}
	stats := make(map[string]*store.RecArtistStat)
	for id := range p.Items {
		track := cat.Tracks[id]
		if track == nil || track.ArtistID == "" {
			continue
		}
		s := stats[track.ArtistID]
		if s == nil {
			s = &store.RecArtistStat{ArtistID: track.ArtistID}
			stats[track.ArtistID] = s
		}
		s.Starts += p.Starts[id]
		s.Completes += p.Completes[id]
		s.Skips += p.Skips[id]
		s.Affinity += p.Items[id]
	}
	out := make([]store.RecArtistStat, 0, len(stats))
	for _, s := range stats {
		out = append(out, *s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ArtistID < out[j].ArtistID })
	return out
}

func profileGenreStats(p *Profile, cat *Catalog) []store.RecGenreStat {
	if cat == nil {
		return nil
	}
	stats := make(map[string]*store.RecGenreStat)
	for id := range p.Items {
		track := cat.Tracks[id]
		if track == nil {
			continue
		}
		genres := track.GenreIDs
		if len(genres) == 0 {
			genres = cat.AlbumGenreIDs(track.AlbumID)
		}
		for _, genre := range genres {
			s := stats[genre]
			if s == nil {
				s = &store.RecGenreStat{GenreID: genre}
				stats[genre] = s
			}
			s.Starts += p.Starts[id]
			s.Completes += p.Completes[id]
			s.Skips += p.Skips[id]
			s.Affinity += p.Items[id]
		}
	}
	out := make([]store.RecGenreStat, 0, len(stats))
	for _, s := range stats {
		out = append(out, *s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].GenreID < out[j].GenreID })
	return out
}

func profileCooccur(p *Profile) []store.RecCooccur {
	if p == nil || p.Cooccur == nil {
		return nil
	}
	out := make([]store.RecCooccur, 0, len(p.Cooccur.Edges))
	for _, e := range p.Cooccur.Edges {
		out = append(out, store.RecCooccur{Scope: "user:" + p.UserID, A: e.A, B: e.B,
			Count: e.Count, Weight: e.Weight, LastSeen: e.LastSeen})
	}
	return out
}

// ProfilePlays is a test/diagnostic accessor for the cached profile's start
// count. It never triggers a build.
func (m *Manager) ProfilePlays(userID string) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	profile := m.profiles[userID]
	m.mu.Unlock()
	if profile == nil {
		return 0
	}
	return profile.PlayCount
}

// Settled reports whether the user's profile has no rebuild running, owed, or
// queued behind a wake-up. Several requests can queue wake-ups for one change;
// the worker rebuilds again for each, so a profile can change after the first
// rebuild cleared the dirty flag. It is a test/diagnostic accessor: a profile
// read after Settled is the one a following request will rank with, unless
// that request itself finds newer history.
func (m *Manager) Settled(userID string) bool {
	if m == nil {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.building[userID] && !m.dirty[userID] && m.pending[userID] == 0
}

// WaitSettled waits until Settled holds for the user, so a test reads the
// profile only after the background worker has caught up.
func (m *Manager) WaitSettled(ctx context.Context, userID string) bool {
	if m == nil {
		return false
	}
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if m.Settled(userID) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

// WaitProfilePlays waits until the cached profile has at least min starts.
func (m *Manager) WaitProfilePlays(ctx context.Context, userID string, min int) bool {
	if m == nil {
		return false
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if m.ProfilePlays(userID) >= min {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}
