package recs

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

// TrackState is the dynamic Jellyfin user state for one catalog track or
// album. It is stored in an immutable snapshot that a refresh swaps atomically,
// so ranking readers never observe a partial favorite/played update.
type TrackState struct {
	Favorite     bool
	Played       bool
	PlayCount    int
	LastPlayedAt *time.Time
}

// Catalog is the immutable recommendation view of one account's visible
// library. It is keyed by projection pointer in Manager and contains no track
// that was absent from that projection, which is the strict visibility
// boundary for the engine.
type Catalog struct {
	LibraryID   string
	Fingerprint string
	Tracks      map[string]*Track
	TrackIDs    []string
	Albums      map[string]*Album
	ArtistNames map[string]string
	GenreNames  map[string]string
	buildAt     time.Time
	syncedAt    atomic.Int64
	vectors     map[string]*contentVector
	popularity  atomic.Pointer[popularitySnapshot]

	state atomic.Pointer[map[string]TrackState]

	spaceMu     sync.Mutex
	spaceKey    spaceCacheKey
	space       map[string]float64
	spaceBuilt  bool
	spaceBuilds int

	simMu     sync.Mutex
	simKey    spaceCacheKey
	sims      map[string]float64
	simsBuilt bool

	seedMu    sync.Mutex
	seedID    string
	seedSims  map[string]float64
	seedBuilt bool
}

type spaceCacheKey struct {
	user        string
	version     int64
	fingerprint string
	builtAt     int64
}

// NewCatalogFromProjection builds the engine view from an already per-user
// visible projection. It never queries Jellyfin and never adds a track that
// the projection did not expose.
func NewCatalogFromProjection(p *catalog.Projection) *Catalog {
	if p == nil {
		return nil
	}
	c := &Catalog{
		LibraryID:   p.Library.ID,
		Fingerprint: projectionFingerprint(p),
		Tracks:      make(map[string]*Track, len(p.Tracks)),
		TrackIDs:    make([]string, 0, len(p.Tracks)),
		Albums:      make(map[string]*Album, len(p.Albums)),
		ArtistNames: make(map[string]string, len(p.Artists)),
		GenreNames:  make(map[string]string, len(p.Genres)),
		buildAt:     time.Now().UTC(),
	}
	c.syncedAt.Store(p.SyncedAt.UnixNano())
	for id, album := range p.Albums {
		c.Albums[id] = &Album{
			ID: album.ID, Title: album.Title, ArtistID: album.ArtistID,
			Year: album.Year, GenreIDs: append([]string(nil), album.GenreIDs...),
		}
	}
	for id, artist := range p.Artists {
		c.ArtistNames[id] = artist.Name
	}
	for id, genre := range p.Genres {
		c.GenreNames[id] = genre.Name
	}
	for id, track := range p.Tracks {
		year := 0
		if album := p.Albums[track.AlbumID]; album != nil {
			year = album.Year
		}
		copy := &Track{
			ID: track.ID, AlbumID: track.AlbumID, AlbumTitle: track.AlbumTitle,
			ArtistID: track.ArtistID, ArtistIDs: append([]string(nil), track.ArtistIDs...),
			ArtistName: track.ArtistName, AlbumArtistID: track.AlbumArtistID,
			AlbumArtist: track.AlbumArtist, Title: track.Title,
			GenreIDs: append([]string(nil), track.GenreIDs...), Year: year,
			DurationMs: track.DurationMs, AddedAt: track.AddedAt,
		}
		c.Tracks[id] = copy
		c.TrackIDs = append(c.TrackIDs, id)
	}
	sort.Strings(c.TrackIDs)
	c.storeStates(projectionStates(p))
	c.refreshPopularity()
	c.buildTFIDF()
	return c
}

func projectionStates(p *catalog.Projection) map[string]TrackState {
	states := make(map[string]TrackState, len(p.Tracks)+len(p.Albums))
	for id, track := range p.Tracks {
		state := p.StateForTrack(track)
		states[id] = TrackState{
			Favorite: state.Favorite, Played: state.Played, PlayCount: state.PlayCount,
			LastPlayedAt: state.LastPlayedAt,
		}
	}
	for id, album := range p.Albums {
		state := p.StateForAlbum(album)
		states[id] = TrackState{Favorite: state.Favorite}
	}
	return states
}

func (c *Catalog) storeStates(states map[string]TrackState) {
	c.state.Store(&states)
}

// State returns the last atomically published dynamic state for a track or
// album. It is safe to call while a request refreshes the projection.
func (c *Catalog) State(id string) TrackState {
	if c == nil {
		return TrackState{}
	}
	states := c.state.Load()
	if states == nil {
		return TrackState{}
	}
	return (*states)[id]
}

// Favorite reports whether a track or album is currently favorited.
func (c *Catalog) Favorite(id string) bool { return c.State(id).Favorite }

// NewCatalogFromParts is the offline/harness constructor. It is exported so
// replay fixtures and the evaluation command can build the same engine view
// without a Jellyfin projection.
func NewCatalogFromParts(libraryID string, tracks []*Track, albums []*Album, artistNames, genreNames map[string]string, fingerprint string) *Catalog {
	c := &Catalog{
		LibraryID: libraryID, Fingerprint: fingerprint,
		Tracks: make(map[string]*Track, len(tracks)), TrackIDs: make([]string, 0, len(tracks)),
		Albums:      make(map[string]*Album, len(albums)),
		ArtistNames: copyStringMap(artistNames), GenreNames: copyStringMap(genreNames),
		buildAt: time.Now().UTC(),
	}
	for _, album := range albums {
		if album == nil {
			continue
		}
		c.Albums[album.ID] = &Album{ID: album.ID, Title: album.Title, ArtistID: album.ArtistID,
			Year: album.Year, GenreIDs: append([]string(nil), album.GenreIDs...)}
	}
	for _, track := range tracks {
		if track == nil {
			continue
		}
		copy := *track
		copy.ArtistIDs = append([]string(nil), track.ArtistIDs...)
		copy.GenreIDs = append([]string(nil), track.GenreIDs...)
		if copy.Year == 0 {
			if album := c.Albums[copy.AlbumID]; album != nil {
				copy.Year = album.Year
			}
		}
		c.Tracks[copy.ID] = &copy
		c.TrackIDs = append(c.TrackIDs, copy.ID)
	}
	sort.Strings(c.TrackIDs)
	c.storeStates(make(map[string]TrackState, len(c.Tracks)))
	c.refreshPopularity()
	c.buildTFIDF()
	return c
}

func copyStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func projectionFingerprint(p *catalog.Projection) string {
	var b strings.Builder
	b.WriteString(p.Library.ID)
	b.WriteString("\x00")
	b.WriteString(p.SyncedAt.UTC().Format(time.RFC3339Nano))
	b.WriteString("\x00")
	b.WriteString(strconv.Itoa(len(p.Tracks)))
	return b.String()
}

// RefreshState publishes the live favorite and played state from the
// projection as one immutable snapshot. Content vectors stay cached; readers
// keep using the previous snapshot until the new one is stored, so a favorite
// write is visible on the very next recommendation request without a data race.
func (c *Catalog) RefreshState(p *catalog.Projection) {
	if c == nil || p == nil {
		return
	}
	c.storeStates(projectionStates(p))
	c.refreshPopularity()
}

type popularitySnapshot struct {
	counts map[string]int
	total  int
}

func (c *Catalog) refreshPopularity() {
	counts := make(map[string]int, len(c.TrackIDs))
	total := 0
	for _, id := range c.TrackIDs {
		count := c.State(id).PlayCount
		if count < 0 {
			count = 0
		}
		counts[id] = count
		total += count
	}
	c.popularity.Store(&popularitySnapshot{counts: counts, total: total})
}

// Similarity returns content cosine in [0,1].
func (c *Catalog) Similarity(a, b string) float64 {
	if a == b {
		return 1
	}
	return c.vectors[a].dot(c.vectors[b])
}

// VectorDot returns the cosine between an item and a sparse profile vector.
func (c *Catalog) VectorDot(itemID string, vector map[string]float64) float64 {
	return c.vectors[itemID].dotMap(vector)
}

// Popularity returns the play count share in [0,1] using the projection's
// Jellyfin play counts. This is only a cold-start/exploration prior; it is
// never presented as a personal reason.
func (c *Catalog) Popularity(id string) float64 {
	if c == nil {
		return 0
	}
	snapshot := c.popularity.Load()
	if snapshot == nil || snapshot.total <= 0 {
		return 0
	}
	return float64(snapshot.counts[id]) / float64(snapshot.total)
}

// profileSpace projects the profile's item affinities into the catalog's
// content space. buildSpace L2-normalizes the result, and a uniform decay
// factor cancels in that normalization, so the stored space is already the
// decayed, normalized view. When the catalog fingerprint changed, the rebuild
// is cached per profile version/fingerprint instead of running on every
// request until the next profile rebuild.
func (c *Catalog) profileSpace(view *profileView) map[string]float64 {
	if view == nil || view.profile == nil || len(view.profile.Items) == 0 {
		return nil
	}
	if view.profile.Space != nil && view.profile.CatalogFingerprint == c.Fingerprint {
		return view.profile.Space
	}
	key := spaceCacheKey{
		user: view.profile.UserID, version: view.profile.Version, fingerprint: c.Fingerprint,
		builtAt: view.profile.BuiltAt.UnixNano(),
	}
	c.spaceMu.Lock()
	if c.spaceBuilt && c.spaceKey == key {
		space := c.space
		c.spaceMu.Unlock()
		return space
	}
	c.spaceMu.Unlock()

	space := c.buildSpace(view.profile.Items, 1)

	c.spaceMu.Lock()
	c.spaceKey = key
	c.space = space
	c.spaceBuilt = true
	c.spaceBuilds++
	c.spaceMu.Unlock()
	return space
}

// profileSimilarities caches the profile-space dot product for every track at
// one profile version. The dot itself is cheap, but doing it for every
// candidate on every Home shelf was the largest single contributor term.
func (c *Catalog) profileSimilarities(view *profileView, space map[string]float64) map[string]float64 {
	if c == nil || view == nil || view.profile == nil || len(space) == 0 {
		return nil
	}
	key := spaceCacheKey{
		user: view.profile.UserID, version: view.profile.Version, fingerprint: c.Fingerprint,
		builtAt: view.profile.BuiltAt.UnixNano(),
	}
	c.simMu.Lock()
	if c.simsBuilt && c.simKey == key {
		sims := c.sims
		c.simMu.Unlock()
		return sims
	}
	c.simMu.Unlock()
	sims := make(map[string]float64, len(c.TrackIDs))
	for _, id := range c.TrackIDs {
		if value := c.VectorDot(id, space); value > 0 {
			sims[id] = value
		}
	}
	c.simMu.Lock()
	c.simKey = key
	c.sims = sims
	c.simsBuilt = true
	c.simMu.Unlock()
	return sims
}

// seedSimilarities caches the content similarity from one seed to every
// track. A seed surface would otherwise run a sparse vector dot for every
// candidate in the library on every request; the cache is reused until the
// seed changes or the catalog is rebuilt.
func (c *Catalog) seedSimilarities(seed *Track, ids []string) map[string]float64 {
	if c == nil || seed == nil {
		return nil
	}
	if len(ids) > 0 {
		sims := make(map[string]float64, len(ids))
		for _, id := range ids {
			if id == seed.ID {
				continue
			}
			if value := c.Similarity(seed.ID, id); value > 0 {
				sims[id] = value
			}
		}
		return sims
	}
	c.seedMu.Lock()
	if c.seedBuilt && c.seedID == seed.ID {
		sims := c.seedSims
		c.seedMu.Unlock()
		return sims
	}
	c.seedMu.Unlock()
	sims := make(map[string]float64, len(c.TrackIDs))
	for _, id := range c.TrackIDs {
		if id == seed.ID {
			continue
		}
		if value := c.Similarity(seed.ID, id); value > 0 {
			sims[id] = value
		}
	}
	c.seedMu.Lock()
	c.seedID = seed.ID
	c.seedSims = sims
	c.seedBuilt = true
	c.seedMu.Unlock()
	return sims
}

// spaceBuildCount reports how many times a cross-fingerprint space was built.
// It is a test/diagnostic accessor and never changes ranking.
func (c *Catalog) spaceBuildCount() int {
	c.spaceMu.Lock()
	defer c.spaceMu.Unlock()
	return c.spaceBuilds
}

func (c *Catalog) buildSpace(items map[string]float64, decay float64) map[string]float64 {
	out := make(map[string]float64, 256)
	itemIDs := make([]string, 0, len(items))
	for id := range items {
		itemIDs = append(itemIDs, id)
	}
	sort.Strings(itemIDs)
	for _, id := range itemIDs {
		weight := items[id]
		value := weight * decay
		if value <= 0 {
			continue
		}
		vector := c.vectors[id]
		if vector == nil {
			continue
		}
		tokens := make([]string, 0, len(vector.weights))
		for token := range vector.weights {
			tokens = append(tokens, token)
		}
		sort.Strings(tokens)
		for _, token := range tokens {
			out[token] += vector.weights[token] * value
		}
	}
	norm := 0.0
	tokensForNorm := make([]string, 0, len(out))
	for token := range out {
		tokensForNorm = append(tokensForNorm, token)
	}
	sort.Strings(tokensForNorm)
	for _, token := range tokensForNorm {
		norm += out[token] * out[token]
	}
	if norm == 0 {
		return nil
	}
	norm = sqrt(norm)
	for token := range out {
		out[token] /= norm
	}
	return out
}

// GenreName resolves an opaque genre ID for an explanation. An unknown ID is
// never shown as a name.
func (c *Catalog) GenreName(id string) string { return c.GenreNames[id] }

// ArtistName resolves an opaque artist ID for an explanation.
func (c *Catalog) ArtistName(id string) string { return c.ArtistNames[id] }

// AlbumYear returns the album year, or 0 when unknown.
func (c *Catalog) AlbumYear(id string) int {
	if album := c.Albums[id]; album != nil {
		return album.Year
	}
	return 0
}

// AlbumGenreIDs returns album genres for the seed-genre fallback.
func (c *Catalog) AlbumGenreIDs(id string) []string {
	if album := c.Albums[id]; album != nil {
		return album.GenreIDs
	}
	return nil
}

func sqrt(v float64) float64 {
	// A tiny local wrapper keeps content.go free of a second math import in
	// hot paths and makes the intent obvious.
	if v <= 0 {
		return 0
	}
	// Newton's method is deterministic and accurate enough for L2 norms.
	x := v
	for i := 0; i < 12; i++ {
		x = 0.5 * (x + v/x)
	}
	return x
}
