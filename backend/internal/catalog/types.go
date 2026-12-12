package catalog

import (
	"sync"
	"time"
)

type Projection struct {
	Library Library
	Albums  map[string]*Album
	Tracks  map[string]*Track
	Artists map[string]*Artist
	Genres  map[string]*Genre

	AlbumBySource  map[string]*Album
	TrackBySource  map[string]*Track
	TracksByAlbum  map[string][]*Track
	AlbumsByArtist map[string][]*Album
	TracksByArtist map[string][]*Track
	AlbumsByGenre  map[string][]*Album
	TracksByGenre  map[string][]*Track

	SyncedAt  time.Time
	BuiltAt   time.Time
	Truncated bool

	mu     sync.RWMutex
	states map[string]ItemState
}

type Library struct {
	ID       string
	SourceID string
	Name     string
}

type ItemState struct {
	Favorite     bool
	Played       bool
	PlayCount    int
	LastPlayedAt *time.Time
}

type Album struct {
	ID          string
	SourceID    string
	Title       string
	ArtistID    string
	ArtistName  string
	Year        int
	GenreIDs    []string
	TrackIDs    []string
	TrackCount  int
	DurationMs  int64
	DiscCount   int
	ArtTag      string
	ArtSourceID string
	AddedAt     time.Time
	State       ItemState
}

type Track struct {
	ID            string
	SourceID      string
	AlbumID       string
	AlbumSourceID string
	AlbumTitle    string
	ArtistID      string
	ArtistName    string
	ArtistIDs     []string
	ArtistNames   map[string]string
	AlbumArtistID string
	AlbumArtist   string
	Title         string
	Disc          int
	No            int
	DurationMs    int64
	GenreIDs      []string
	ArtTag        string
	ArtSourceID   string
	AddedAt       time.Time
	MediaSources  []MediaSource
	State         ItemState
}

type MediaSource struct {
	SourceID            string
	ID                  string
	Container           string
	Codec               string
	ContentType         string
	Size                int64
	Bitrate             int
	SupportsDirectPlay  bool
	SupportsTranscoding bool
	ETag                string
	TranscodingURL      string
}

type Artist struct {
	ID             string
	Name           string
	NormalizedName string
	GenreIDs       []string
	AlbumIDs       []string
	AppearsOnIDs   []string
}

type Genre struct {
	ID             string
	Name           string
	NormalizedName string
	AlbumIDs       []string
	TrackIDs       []string
}

func (p *Projection) State(id string) ItemState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.states[id]
}

func (p *Projection) SetState(id string, state ItemState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.states[id] = state
}

func (p *Projection) SetFavorite(id string, favorite bool) ItemState {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.states[id]
	state.Favorite = favorite
	p.states[id] = state
	return state
}

func (p *Projection) StateForTrack(t *Track) ItemState {
	if t == nil {
		return ItemState{}
	}
	return p.State(t.ID)
}

func (p *Projection) StateForAlbum(a *Album) ItemState {
	if a == nil {
		return ItemState{}
	}
	return p.State(a.ID)
}
