package catalog

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/fixture"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

var (
	ErrBuilding          = errors.New("projection building")
	ErrNoMusicLibrary    = errors.New("no music library")
	ErrLibraryNotVisible = errors.New("selected library not visible")
)

type Source interface {
	UserViews(ctx context.Context, token, deviceID, userID string) ([]jellyfin.BaseItem, error)
	Items(ctx context.Context, token, deviceID string, params jellyfin.ItemsParams) (*jellyfin.ItemsPage, error)
}

type User struct {
	ID       string // upstream Jellyfin user ID
	ServerID string // upstream Jellyfin server ID
	Name     string
	Token    string
	DeviceID string
}

// projectionFields lists every optional BaseItem member the projection reads.
// Jellyfin sends DateCreated, Genres and MediaSources only when the request
// names them (DtoService gates each behind ItemFields), so a member read below
// but missing here silently arrives empty from a real server. Keep this in step
// with assemble; the fake Jellyfin omits unrequested members to enforce it.
// ProductionYear, RunTimeTicks, IndexNumber, ParentIndexNumber, Album, AlbumId,
// Artists, ArtistItems, AlbumArtists, ImageTags and UserData always arrive.
const projectionFields = "AlbumArtists,ArtistItems,Genres,ProductionYear,DateCreated,DateLastSaved,MediaSources"

const (
	defaultBuildTimeout      = 5 * time.Minute
	defaultMaxConcurrentScan = 2
	defaultRetryBase         = 2 * time.Second
	defaultRetryMax          = time.Minute
)

// Manager caches one bounded projection per Jellyfin user. At most one scan
// runs per user; scans across users share a small concurrency cap. Scans use a
// manager-owned context, so one canceled request cannot abort a scan another
// request is waiting for or leave an unowned goroutine behind.
type Manager struct {
	source    Source
	aliases   *fixture.Fixture
	libraryID string
	ttl       time.Duration

	// nowFn replaces time.Now in tests; nil means the real clock.
	nowFn func() time.Time
	// intervals reads one account's saved refresh interval. It runs outside
	// every lock, once per account entry.
	intervals func(ctx context.Context, serverID, userID string) (time.Duration, bool)

	ctx       context.Context
	cancel    context.CancelFunc
	sem       chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once

	buildTimeout time.Duration
	retryBase    time.Duration
	retryMax     time.Duration

	// others lists an account's other live sessions (see WithSessionFallback).
	others func(ctx context.Context, serverID, userID, excludeToken string) []User

	snapshots        SnapshotStore
	snapshotMaxBytes int
	snapshotMaxAge   time.Duration

	// snapshotMu serializes durable snapshot reads/writes/deletes. It is
	// separate from mu so SQLite and JSON work never extend the state lock.
	snapshotMu sync.Mutex

	mu     sync.Mutex
	closed bool
	// epochs invalidates delayed snapshot work after an entry is removed or
	// replaced. Entries and epochs are both guarded by mu.
	epochs  map[string]uint64
	entries map[string]*entry
}

type entry struct {
	projection *Projection
	builtAt    time.Time
	building   bool
	buildEpoch uint64
	lastErr    error
	failures   int
	nextRetry  time.Time
	done       chan struct{}
	cancel     context.CancelFunc

	loaded   bool
	loading  bool
	loadDone chan struct{}

	// interval is this account's refresh interval; zero means the manager
	// default. A projection is rebuilt from Jellyfin no sooner than this after
	// it was built, whatever the request rate.
	interval time.Duration
}

func NewManager(source Source, aliases *fixture.Fixture, ttl time.Duration, opts ...Option) *Manager {
	if ttl <= 0 {
		ttl = DefaultRefreshInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	manager := &Manager{
		source:           source,
		aliases:          aliases,
		ttl:              ttl,
		ctx:              ctx,
		cancel:           cancel,
		sem:              make(chan struct{}, defaultMaxConcurrentScan),
		buildTimeout:     defaultBuildTimeout,
		retryBase:        defaultRetryBase,
		retryMax:         defaultRetryMax,
		snapshotMaxBytes: 64 << 20,
		snapshotMaxAge:   30 * 24 * time.Hour,
		epochs:           make(map[string]uint64),
		entries:          make(map[string]*entry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(manager)
		}
	}
	return manager
}

// Get returns a ready projection or a stale one while a refresh runs. On a
// cold cache it starts one bounded background scan and waits for that scan,
// preserving the existing blocking contract for current callers. If another
// cold scan is already running it returns ErrBuilding, as before. Canceling ctx
// only stops this caller's wait; the shared scan continues for other requests.
func (m *Manager) Get(ctx context.Context, user User) (*Projection, string, error) {
	return m.get(ctx, user, true)
}

// GetCached is the non-blocking cold-start path. It returns a ready projection
// or a stale one while a refresh runs. When no projection exists it starts at
// most one bounded background scan for the user and returns ErrBuilding
// immediately, so auth and state responses do not wait on a large library.
// After a transient failure it reports the sanitized failure and starts another
// build only once a later request finds the retry backoff elapsed, so an idle
// user leaves no timer or retry loop behind.
func (m *Manager) GetCached(user User) (*Projection, string, error) {
	return m.get(context.Background(), user, false)
}

func (m *Manager) get(ctx context.Context, user User, wait bool) (*Projection, string, error) {
	key := m.entryKey(user)
	var (
		waited      bool
		waitedEntry *entry
	)
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, "building", ErrBuilding
		}
		e := m.entries[key]
		if waited && e != waitedEntry {
			// Invalidate removed the entry while this caller was waiting.
			m.mu.Unlock()
			return nil, "building", ErrBuilding
		}
		if e == nil {
			e = &entry{}
			m.entries[key] = e
		}
		if !e.loaded {
			if e.loading {
				done := e.loadDone
				m.mu.Unlock()
				select {
				case <-done:
					continue
				case <-ctx.Done():
					return nil, "building", ctx.Err()
				}
			}
			e.loading = true
			e.loadDone = make(chan struct{})
			done := e.loadDone
			m.mu.Unlock()

			interval := m.savedInterval(ctx, user)
			projection := m.loadSnapshot(ctx, user)

			m.mu.Lock()
			if m.entries[key] == e {
				e.loading = false
				e.interval = interval
				if projection != nil {
					e.loaded = true
					e.projection = projection
					e.builtAt = projection.BuiltAt
					// A snapshot is durable across restarts and keeps its
					// build time, so it is refreshed only once its age
					// reaches the interval, like any other projection.
				} else if ctx.Err() == nil {
					e.loaded = true
				}
			}
			close(done)
			m.mu.Unlock()
			if projection == nil && ctx.Err() != nil {
				return nil, "building", ctx.Err()
			}
			continue
		}
		now := m.now()
		if e.projection != nil {
			stale := now.Sub(e.builtAt) >= m.intervalOf(e)
			if !stale {
				projection := e.projection
				m.mu.Unlock()
				return projection, "ready", nil
			}
			projection := e.projection
			if !e.building && !now.Before(e.nextRetry) {
				m.startBuildLocked(e, user)
			}
			m.mu.Unlock()
			return projection, "stale", nil
		}
		if e.building {
			// Preserve the existing cold-cache contract: the caller that
			// started the scan waits for it, while concurrent callers fail
			// fast instead of piling up on a large library.
			m.mu.Unlock()
			return nil, "building", ErrBuilding
		}
		if now.Before(e.nextRetry) {
			err := e.lastErr
			if err == nil {
				err = ErrBuilding
			}
			m.mu.Unlock()
			return nil, "building", err
		}
		m.startBuildLocked(e, user)
		if !wait {
			m.mu.Unlock()
			return nil, "building", ErrBuilding
		}
		done := e.done
		m.mu.Unlock()
		waited, waitedEntry = true, e
		select {
		case <-done:
			continue
		case <-ctx.Done():
			return nil, "building", ctx.Err()
		}
	}
}

// startBuildLocked starts a background build for e. The caller holds m.mu.
func (m *Manager) startBuildLocked(e *entry, user User) {
	if m.closed || e.building {
		return
	}
	buildCtx, cancel := context.WithCancel(m.ctx)
	e.building = true
	m.epochs[m.entryKey(user)]++
	e.buildEpoch = m.epochs[m.entryKey(user)]
	epoch := e.buildEpoch
	e.done = make(chan struct{})
	e.cancel = cancel
	done := e.done
	m.wg.Add(1)
	go m.runBuild(e, user, buildCtx, done, epoch)
}

func (m *Manager) runBuild(e *entry, user User, parent context.Context, done chan struct{}, epoch uint64) {
	defer m.wg.Done()
	defer close(done)

	ctx, cancel := context.WithTimeout(parent, m.buildTimeout)
	defer cancel()

	var (
		projection *Projection
		err        error
	)
	select {
	case m.sem <- struct{}{}:
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else {
			projection, err = m.buildWithFallback(ctx, user)
		}
		<-m.sem
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil && projection == nil {
		err = jellyfin.ErrBadResponse
	}
	if err == nil {
		err = validateProjection(projection)
	}

	key := m.entryKey(user)
	storeSnapshot := false
	permanentDenial := err != nil && shouldDeleteSnapshot(err)
	m.mu.Lock()
	if m.entries[key] == e && e.buildEpoch == epoch {
		if err == nil {
			e.projection = projection
			e.builtAt = m.builtTime(projection)
			e.failures = 0
			e.lastErr = nil
			e.nextRetry = time.Time{}
			storeSnapshot = true
		} else if !m.closed {
			// A permanent denial must not leave the previous projection
			// eligible for browsing, even while retry backoff is active.
			if permanentDenial {
				e.projection = nil
				e.builtAt = time.Time{}
			}
			e.lastErr = sanitizeBuildError(err)
			e.failures++
			e.nextRetry = m.now().Add(m.retryDelay(e.failures))
		}
	}
	e.building = false
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	m.mu.Unlock()
	if storeSnapshot {
		m.saveSnapshot(user, projection, epoch)
	}
	if permanentDenial {
		m.discardSnapshotIfCurrent(user, key, e, epoch)
	}
}

// sanitizeBuildError reduces a build failure to an error the API already
// knows how to map. Arbitrary Source errors may carry upstream URLs or other
// internal detail, so they never leave this package unchanged.
func sanitizeBuildError(err error) error {
	switch {
	case errors.Is(err, ErrNoMusicLibrary):
		return ErrNoMusicLibrary
	case errors.Is(err, ErrLibraryNotVisible):
		return ErrLibraryNotVisible
	case errors.Is(err, jellyfin.ErrUnauthorized):
		return jellyfin.ErrUnauthorized
	case errors.Is(err, jellyfin.ErrForbidden):
		return jellyfin.ErrForbidden
	case errors.Is(err, jellyfin.ErrNotFound):
		return jellyfin.ErrNotFound
	case errors.Is(err, jellyfin.ErrConflict):
		return jellyfin.ErrConflict
	case errors.Is(err, jellyfin.ErrRateLimited):
		return jellyfin.ErrRateLimited
	case errors.Is(err, jellyfin.ErrServerStarting):
		return jellyfin.ErrServerStarting
	case errors.Is(err, jellyfin.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return jellyfin.ErrTimeout
	case errors.Is(err, jellyfin.ErrUnreachable):
		return jellyfin.ErrUnreachable
	case errors.Is(err, context.Canceled):
		return ErrBuilding
	default:
		return jellyfin.ErrBadResponse
	}
}

func (m *Manager) retryDelay(failures int) time.Duration {
	base := m.retryBase
	if base <= 0 {
		base = defaultRetryBase
	}
	max := m.retryMax
	if max < base {
		max = base
	}
	delay := base
	for attempt := 1; attempt < failures && delay < max; attempt++ {
		if delay > max/2 {
			return max
		}
		delay *= 2
	}
	if delay > max {
		return max
	}
	return delay
}

// Invalidate discards a user's projections across servers/libraries and
// cancels any in-flight scan. The next request rebuilds from the source; no
// other account's entry is touched.
func (m *Manager) Invalidate(userID string) {
	// snapshotMu is held from the first step to the last, so a snapshot load
	// that starts after the entries are dropped cannot read the old row before
	// the purge below removes it. (An old row served then would count as fresh:
	// a restored snapshot is rebuilt only once it is older than the interval.)
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	m.mu.Lock()
	needle := "\x00" + userID + "\x00"
	for key, e := range m.entries {
		if !strings.Contains(key, needle) {
			continue
		}
		delete(m.entries, key)
		m.epochs[key]++
		if e != nil && e.cancel != nil {
			e.cancel()
		}
	}
	m.mu.Unlock()
	if purger, ok := m.snapshots.(interface {
		DeleteCatalogSnapshotsForUser(ctx context.Context, userID string) error
	}); ok {
		ctx, cancel := context.WithTimeout(context.Background(), snapshotValidationTimeout)
		_ = purger.DeleteCatalogSnapshotsForUser(ctx, userID)
		cancel()
	}
}

// Close cancels in-flight scans and waits for their goroutines. It is
// idempotent; after Close, Get and GetCached return ErrBuilding.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		if m.cancel != nil {
			m.cancel()
		}
		m.mu.Unlock()
		m.wg.Wait()
	})
}

func (m *Manager) Entries() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.entries)
}

func (m *Manager) build(ctx context.Context, user User) (*Projection, error) {
	if err := m.checkAccountPolicy(ctx, user); err != nil {
		return nil, err
	}
	views, err := m.source.UserViews(ctx, user.Token, user.DeviceID, user.ID)
	if err != nil {
		return nil, err
	}
	var music []jellyfin.BaseItem
	for _, view := range views {
		if strings.EqualFold(view.CollectionType, "music") {
			music = append(music, view)
		}
	}
	if len(music) == 0 {
		return nil, ErrNoMusicLibrary
	}
	selected := chooseMusicLibrary(music)
	libraryID := m.appLibraryID(selected.ID)
	libraryName := strings.TrimSpace(selected.Name)
	if libraryName == "" {
		libraryName = "Music"
	}

	start := 0
	const pageSize = 500
	var raw []jellyfin.BaseItem
	trackCount := 0
	truncated := false
	for {
		page, err := m.source.Items(ctx, user.Token, user.DeviceID, jellyfin.ItemsParams{
			UserID:           user.ID,
			ParentID:         selected.ID,
			Recursive:        true,
			IncludeItemTypes: "MusicAlbum,Audio",
			SortBy:           "SortName",
			SortOrder:        "Ascending",
			StartIndex:       start,
			Limit:            pageSize,
			Fields:           projectionFields,
		})
		if err != nil {
			return nil, err
		}
		if len(page.Items) == 0 {
			break
		}
		for _, item := range page.Items {
			if item.Type == "Audio" {
				trackCount++
				if trackCount > 50000 {
					truncated = true
					break
				}
			}
			raw = append(raw, item)
		}
		if truncated {
			break
		}
		start += len(page.Items)
		if page.TotalRecordCount > 0 && start >= page.TotalRecordCount {
			break
		}
	}
	projection := m.assemble(libraryID, libraryName, selected.ID, raw, truncated)
	return projection, nil
}

// chooseMusicLibrary picks the library to project when the account sees one or
// more Music views, in Jellyfin's view order: the one named exactly "Music"
// (ignoring case and surrounding space) if there is one, otherwise the first.
// The rule is fixed and holds no state, so the same views always give the same
// library; the chosen library's id and name are reported in the projection's
// Library. music must not be empty.
func chooseMusicLibrary(music []jellyfin.BaseItem) jellyfin.BaseItem {
	for _, view := range music {
		if strings.EqualFold(strings.TrimSpace(view.Name), "Music") {
			return view
		}
	}
	return music[0]
}

func (m *Manager) appLibraryID(sourceID string) string {
	if m.aliases != nil {
		if id := m.aliases.Library.AppID; id != "" {
			return id
		}
	}
	return LibraryID(sourceID)
}

func (m *Manager) appArtistID(libraryID, normalized string) string {
	if m.aliases != nil {
		if id := m.aliases.ArtistID(normalized); id != "" {
			return id
		}
	}
	return ArtistID(libraryID, normalized)
}

func (m *Manager) appGenreID(libraryID, normalized string) string {
	if m.aliases != nil {
		if id := m.aliases.GenreID(normalized); id != "" {
			return id
		}
	}
	return GenreID(libraryID, normalized)
}

func (m *Manager) appAlbumID(libraryID, sourceID string) string {
	if m.aliases != nil {
		if id := m.aliases.AlbumID(sourceID); id != "" {
			return id
		}
	}
	return AlbumID(libraryID, sourceID)
}

func (m *Manager) appTrackID(libraryID, sourceID string) string {
	if m.aliases != nil {
		if id := m.aliases.TrackID(sourceID); id != "" {
			return id
		}
	}
	return TrackID(libraryID, sourceID)
}

func (m *Manager) appMediaSourceID(sourceID string) string {
	if m.aliases != nil {
		if id := m.aliases.MediaSourceID(sourceID); id != "" {
			return id
		}
	}
	return MediaSourceID(sourceID)
}

type artistCandidate struct {
	name     string
	sourceID string
}
type genreCandidate struct {
	name     string
	sourceID string
}

func (m *Manager) assemble(libraryID, libraryName, librarySourceID string, items []jellyfin.BaseItem, truncated bool) *Projection {
	p := &Projection{
		Library:        Library{ID: libraryID, SourceID: librarySourceID, Name: libraryName},
		Albums:         make(map[string]*Album),
		Tracks:         make(map[string]*Track),
		Artists:        make(map[string]*Artist),
		Genres:         make(map[string]*Genre),
		AlbumBySource:  make(map[string]*Album),
		TrackBySource:  make(map[string]*Track),
		TracksByAlbum:  make(map[string][]*Track),
		AlbumsByArtist: make(map[string][]*Album),
		TracksByArtist: make(map[string][]*Track),
		AlbumsByGenre:  make(map[string][]*Album),
		TracksByGenre:  make(map[string][]*Track),
		Truncated:      truncated,
		states:         make(map[string]ItemState),
	}
	artistCandidates := make(map[string]artistCandidate)
	genreCandidates := make(map[string]genreCandidate)
	albumItems := make(map[string]jellyfin.BaseItem)
	var trackItems []jellyfin.BaseItem
	for _, item := range items {
		switch item.Type {
		case "MusicAlbum":
			albumItems[item.ID] = item
		case "Audio":
			trackItems = append(trackItems, item)
		}
	}
	// First pass: choose display names and collect genre/artist keys.
	for _, item := range albumItems {
		if name := firstAlbumArtist(item); name != "" {
			addArtistCandidate(artistCandidates, name, firstAlbumArtistID(item))
		}
		for _, name := range item.Genres {
			addGenreCandidate(genreCandidates, name, name)
		}
	}
	for _, item := range trackItems {
		name := firstTrackArtist(item)
		if name == "" {
			if album, ok := albumItems[item.AlbumID]; ok {
				name = firstAlbumArtist(album)
			}
		}
		if name != "" {
			addArtistCandidate(artistCandidates, name, firstTrackArtistID(item))
		}
		for _, name := range item.Genres {
			addGenreCandidate(genreCandidates, name, name)
		}
	}
	for key, candidate := range artistCandidates {
		id := m.appArtistID(libraryID, key)
		artist := p.Artists[id]
		if artist == nil {
			artist = &Artist{ID: id, NormalizedName: key}
			p.Artists[id] = artist
		}
		if artist.Name == "" {
			artist.Name = candidate.name
		}
	}
	for key, candidate := range genreCandidates {
		id := m.appGenreID(libraryID, key)
		genre := p.Genres[id]
		if genre == nil {
			genre = &Genre{ID: id, NormalizedName: key}
			p.Genres[id] = genre
		}
		if genre.Name == "" {
			genre.Name = candidate.name
			if m.aliases != nil {
				if canonical := m.aliases.GenreName(id); canonical != "" {
					genre.Name = canonical
				}
			}
		}
	}
	// Build albums.
	for sourceID, item := range albumItems {
		album := &Album{
			ID:          m.appAlbumID(libraryID, sourceID),
			SourceID:    sourceID,
			Title:       item.Name,
			Year:        item.ProductionYear,
			ArtSourceID: sourceID,
			ArtTag:      primaryImageTag(item),
			AddedAt:     parseTime(item.DateCreated),
		}
		if name := firstAlbumArtist(item); name != "" {
			key := NormalizeName(name)
			album.ArtistID = m.appArtistID(libraryID, key)
			album.ArtistName = DisplayName(name)
		}
		for _, name := range item.Genres {
			if key := NormalizeName(name); key != "" {
				album.GenreIDs = appendUnique(album.GenreIDs, m.appGenreID(libraryID, key))
			}
		}
		p.Albums[album.ID] = album
		p.AlbumBySource[sourceID] = album
		if item.UserData != nil {
			p.states[album.ID] = stateFromUserData(item.UserData)
		}
	}
	// Build tracks and album membership.
	for _, item := range trackItems {
		album := p.AlbumBySource[item.AlbumID]
		track := &Track{
			ID:            m.appTrackID(libraryID, item.ID),
			SourceID:      item.ID,
			Title:         item.Name,
			Disc:          item.ParentIndexNumber,
			No:            item.IndexNumber,
			DurationMs:    item.RunTimeTicks / 10_000,
			AlbumTitle:    item.Album,
			AlbumSourceID: item.AlbumID,
			ArtSourceID:   item.AlbumID,
			AddedAt:       parseTime(item.DateCreated),
			ArtistNames:   make(map[string]string),
		}
		if album != nil {
			track.AlbumID = album.ID
			track.AlbumTitle = album.Title
			track.ArtTag = album.ArtTag
			album.TrackIDs = append(album.TrackIDs, track.ID)
		}
		if track.ArtTag == "" {
			if tag := primaryImageTag(item); tag != "" {
				track.ArtTag = tag
				track.ArtSourceID = item.ID
			}
		}
		name := firstTrackArtist(item)
		if name == "" && album != nil {
			name = album.ArtistName
		}
		if name != "" {
			key := NormalizeName(name)
			track.ArtistID = m.appArtistID(libraryID, key)
			track.ArtistName = DisplayName(name)
			track.ArtistIDs = appendUnique(track.ArtistIDs, track.ArtistID)
			track.ArtistNames[track.ArtistID] = track.ArtistName
		}
		for _, artist := range item.ArtistItems {
			if strings.TrimSpace(artist.Name) == "" {
				continue
			}
			key := NormalizeName(artist.Name)
			id := m.appArtistID(libraryID, key)
			track.ArtistIDs = appendUnique(track.ArtistIDs, id)
			track.ArtistNames[id] = DisplayName(artist.Name)
			if track.ArtistID == "" {
				track.ArtistID = id
				track.ArtistName = DisplayName(artist.Name)
			}
		}
		if album != nil {
			track.AlbumArtistID = album.ArtistID
			track.AlbumArtist = album.ArtistName
			if len(track.ArtistIDs) == 0 && album.ArtistID != "" {
				track.ArtistIDs = append(track.ArtistIDs, album.ArtistID)
			}
		}
		for _, name := range item.Genres {
			if key := NormalizeName(name); key != "" {
				track.GenreIDs = appendUnique(track.GenreIDs, m.appGenreID(libraryID, key))
			}
		}
		for _, source := range item.MediaSources {
			ms := MediaSource{
				SourceID:            source.ID,
				ID:                  m.appMediaSourceID(source.ID),
				Container:           source.Container,
				Size:                source.Size,
				Bitrate:             source.Bitrate,
				SupportsDirectPlay:  source.SupportsDirectPlay,
				SupportsTranscoding: source.SupportsTranscoding,
				ETag:                source.ETag,
				TranscodingURL:      source.TranscodingURL,
			}
			for _, stream := range source.MediaStreams {
				if strings.EqualFold(stream.Type, "Audio") {
					ms.Codec = stream.Codec
					if stream.Container != "" {
						ms.Container = stream.Container
					}
					break
				}
			}
			ms.ContentType = ContentType(ms.Container, ms.Codec)
			track.MediaSources = append(track.MediaSources, ms)
		}
		p.Tracks[track.ID] = track
		p.TrackBySource[item.ID] = track
		if track.AlbumID != "" {
			p.TracksByAlbum[track.AlbumID] = append(p.TracksByAlbum[track.AlbumID], track)
		}
		if item.UserData != nil {
			p.states[track.ID] = stateFromUserData(item.UserData)
		}
	}
	fillAddedDates(p)
	p.link()
	p.SyncedAt = time.Now().UTC()
	p.BuiltAt = p.SyncedAt
	return p
}

// fillAddedDates completes the library-added date in both directions. An album
// Jellyfin gave no DateCreated takes its newest track's date, and a track with
// none takes its album's. Where neither exists the value stays zero, which
// callers treat as "unknown": it sorts last and is never shown as a date.
func fillAddedDates(p *Projection) {
	for _, album := range p.Albums {
		if !album.AddedAt.IsZero() {
			continue
		}
		for _, id := range album.TrackIDs {
			if track := p.Tracks[id]; track != nil && track.AddedAt.After(album.AddedAt) {
				album.AddedAt = track.AddedAt
			}
		}
	}
	for _, track := range p.Tracks {
		if track.AddedAt.IsZero() {
			if album := p.Albums[track.AlbumID]; album != nil {
				track.AddedAt = album.AddedAt
			}
		}
	}
}

func stateFromUserData(data *jellyfin.UserData) ItemState {
	if data == nil {
		return ItemState{}
	}
	state := ItemState{
		Favorite:  data.IsFavorite,
		Played:    data.Played,
		PlayCount: data.PlayCount,
	}
	if data.LastPlayedDate != nil && !data.LastPlayedDate.IsZero() {
		t := data.LastPlayedDate.UTC()
		state.LastPlayedAt = &t
	}
	return state
}

func firstAlbumArtist(item jellyfin.BaseItem) string {
	for _, artist := range item.AlbumArtists {
		if name := strings.TrimSpace(artist.Name); name != "" {
			return name
		}
	}
	return firstTrackArtist(item)
}

func firstAlbumArtistID(item jellyfin.BaseItem) string {
	for _, artist := range item.AlbumArtists {
		if strings.TrimSpace(artist.Name) != "" {
			return artist.ID
		}
	}
	return firstTrackArtistID(item)
}

func firstTrackArtist(item jellyfin.BaseItem) string {
	for _, artist := range item.ArtistItems {
		if name := strings.TrimSpace(artist.Name); name != "" {
			return name
		}
	}
	return ""
}

func firstTrackArtistID(item jellyfin.BaseItem) string {
	for _, artist := range item.ArtistItems {
		if strings.TrimSpace(artist.Name) != "" {
			return artist.ID
		}
	}
	return ""
}

func addArtistCandidate(candidates map[string]artistCandidate, name, sourceID string) {
	key := NormalizeName(name)
	if key == "" {
		return
	}
	display := DisplayName(name)
	old, ok := candidates[key]
	if !ok || display < old.name || (display == old.name && sourceID < old.sourceID) {
		candidates[key] = artistCandidate{name: display, sourceID: sourceID}
	}
}

func addGenreCandidate(candidates map[string]genreCandidate, name, sourceID string) {
	key := NormalizeName(name)
	if key == "" {
		return
	}
	display := DisplayName(name)
	old, ok := candidates[key]
	if !ok || display < old.name || (display == old.name && sourceID < old.sourceID) {
		candidates[key] = genreCandidate{name: display, sourceID: sourceID}
	}
}

func primaryImageTag(item jellyfin.BaseItem) string {
	if tag := item.ImageTags["Primary"]; tag != "" {
		return tag
	}
	return item.AlbumPrimaryImageTag
}

func parseTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.9999999Z07:00"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

// ContainerTokens splits Jellyfin's comma-delimited container list (for
// example "mov,mp4,m4a,3gp,3g2,mj2") into normalized tokens.
func ContainerTokens(container string) []string {
	parts := strings.Split(container, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		token := strings.ToLower(strings.TrimSpace(part))
		if token == "" || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

// ContainerMatches reports whether any token in a Jellyfin container list
// matches one of the exact, normalized values.
func ContainerMatches(container string, values ...string) bool {
	for _, token := range ContainerTokens(container) {
		for _, value := range values {
			if token == strings.ToLower(strings.TrimSpace(value)) {
				return true
			}
		}
	}
	return false
}

// ContentType maps a Jellyfin container list/codec pair to a browser-safe
// audio MIME type. It is shared by the projection and fresh playback sources
// so a source is described consistently during direct-play negotiation.
func ContentType(container, codec string) string {
	has := func(values ...string) bool {
		return ContainerMatches(container, values...)
	}
	// Prefer a recognized container from the comma-delimited list. This keeps
	// the old container-first behavior while accepting the MP4 family aliases
	// used by real Jellyfin servers.
	switch {
	case has("mp3"):
		return "audio/mpeg"
	case has("m4a", "m4b", "mp4", "mov", "3gp", "3g2", "mj2"):
		return "audio/mp4"
	case has("aac", "adts"):
		return "audio/aac"
	case has("flac"):
		return "audio/flac"
	case has("ogg", "oga"):
		return "audio/ogg"
	case has("webm"):
		return "audio/webm"
	case has("opus"):
		return "audio/opus"
	case has("wav", "wave", "pcm"):
		return "audio/wav"
	}
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "mp3":
		return "audio/mpeg"
	case "aac", "alac":
		return "audio/mp4"
	case "flac":
		return "audio/flac"
	case "opus":
		return "audio/opus"
	case "vorbis":
		return "audio/ogg"
	case "pcm":
		return "audio/wav"
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(codec)), "pcm_") {
		return "audio/wav"
	}
	return "application/octet-stream"
}

func trackLess(a, b *Track) bool {
	if a.Disc != b.Disc {
		return a.Disc < b.Disc
	}
	if a.No != b.No {
		return a.No < b.No
	}
	if a.Title != b.Title {
		return a.Title < b.Title
	}
	return a.ID < b.ID
}

func appendUnique(list []string, value string) []string {
	if value == "" || containsString(list, value) {
		return list
	}
	return append(list, value)
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// SupportedMediaSource selects the fixed direct-play allowlist. No transcode
// URL is ever used.
func SupportedMediaSource(track *Track) (MediaSource, bool) {
	for _, source := range track.MediaSources {
		if source.SupportsDirectPlay && DirectPlayable(source) {
			return source, true
		}
	}
	return MediaSource{}, false
}

// DirectPlayable reports whether a source is in the fixed direct-play
// allowlist. Container tokens, codec, and content type all have to agree so a
// stale projection cannot direct-play a source the browser cannot decode.
func DirectPlayable(source MediaSource) bool {
	switch strings.ToLower(strings.TrimSpace(source.Codec)) {
	case "mp3":
		return ContainerMatches(source.Container, "mp3", "m4a", "m4b", "mp4", "mov") &&
			strings.HasPrefix(strings.ToLower(source.ContentType), "audio/")
	case "aac":
		return ContainerMatches(source.Container,
			"aac", "adts", "m4a", "m4b", "mp4", "mov", "3gp", "3g2", "mj2") &&
			strings.HasPrefix(strings.ToLower(source.ContentType), "audio/")
	default:
		return false
	}
}
