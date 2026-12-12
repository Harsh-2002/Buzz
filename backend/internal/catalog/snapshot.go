package catalog

import (
	"encoding/json"
	"errors"
	"sort"
	"time"
)

// snapshotVersion 2: projections now carry the library-added dates. Version 1
// snapshots were built without DateCreated and hold zero dates; they are
// rejected on load and rebuilt from Jellyfin (the rebuild is additive).
const snapshotVersion = 2

var errInvalidSnapshot = errors.New("catalog: invalid snapshot")

type projectionSnapshot struct {
	Version   int
	Library   Library
	Albums    []*Album
	Tracks    []*Track
	Artists   []*Artist
	Genres    []*Genre
	States    map[string]ItemState
	SyncedAt  time.Time
	BuiltAt   time.Time
	Truncated bool
}

// MarshalJSON emits only validated, token-free projection data. Derived
// indexes are rebuilt on read; upstream transcoding URLs are deliberately
// omitted because they can contain Jellyfin credentials.
func (p *Projection) MarshalJSON() ([]byte, error) {
	if p == nil {
		return nil, errInvalidSnapshot
	}
	p.mu.RLock()
	states := make(map[string]ItemState, len(p.states))
	for id, state := range p.states {
		states[id] = state
	}
	p.mu.RUnlock()

	albums := make([]*Album, 0, len(p.Albums))
	for _, album := range p.Albums {
		albums = append(albums, album)
	}
	sort.Slice(albums, func(i, j int) bool { return albums[i].ID < albums[j].ID })

	tracks := make([]*Track, 0, len(p.Tracks))
	for _, track := range p.Tracks {
		copied := *track
		copied.MediaSources = make([]MediaSource, len(track.MediaSources))
		for index, source := range track.MediaSources {
			source.TranscodingURL = ""
			copied.MediaSources[index] = source
		}
		tracks = append(tracks, &copied)
	}
	sort.Slice(tracks, func(i, j int) bool { return tracks[i].ID < tracks[j].ID })

	artists := make([]*Artist, 0, len(p.Artists))
	for _, artist := range p.Artists {
		artists = append(artists, artist)
	}
	sort.Slice(artists, func(i, j int) bool { return artists[i].ID < artists[j].ID })

	genres := make([]*Genre, 0, len(p.Genres))
	for _, genre := range p.Genres {
		genres = append(genres, genre)
	}
	sort.Slice(genres, func(i, j int) bool { return genres[i].ID < genres[j].ID })

	// Drop any state entries that no longer name a projected item.
	for id := range states {
		if p.Albums[id] == nil && p.Tracks[id] == nil {
			delete(states, id)
		}
	}
	return json.Marshal(projectionSnapshot{
		Version: snapshotVersion, Library: p.Library, Albums: albums, Tracks: tracks,
		Artists: artists, Genres: genres, States: states, SyncedAt: p.SyncedAt,
		BuiltAt: p.BuiltAt, Truncated: p.Truncated,
	})
}

func (p *Projection) UnmarshalJSON(data []byte) error {
	var snapshot projectionSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return err
	}
	if snapshot.Version != snapshotVersion || snapshot.Truncated ||
		snapshot.Library.ID == "" || snapshot.Library.SourceID == "" ||
		snapshot.BuiltAt.IsZero() || snapshot.SyncedAt.IsZero() {
		return errInvalidSnapshot
	}
	restored := &Projection{
		Library:  snapshot.Library,
		Albums:   make(map[string]*Album, len(snapshot.Albums)),
		Tracks:   make(map[string]*Track, len(snapshot.Tracks)),
		Artists:  make(map[string]*Artist, len(snapshot.Artists)),
		Genres:   make(map[string]*Genre, len(snapshot.Genres)),
		SyncedAt: snapshot.SyncedAt,
		BuiltAt:  snapshot.BuiltAt,
		states:   make(map[string]ItemState, len(snapshot.States)),
	}
	albumSources := make(map[string]bool, len(snapshot.Albums))
	for _, album := range snapshot.Albums {
		if album == nil || album.ID == "" || album.SourceID == "" || restored.Albums[album.ID] != nil || albumSources[album.SourceID] {
			return errInvalidSnapshot
		}
		albumSources[album.SourceID] = true
		restored.Albums[album.ID] = album
	}
	trackSources := make(map[string]bool, len(snapshot.Tracks))
	for _, track := range snapshot.Tracks {
		if track == nil || track.ID == "" || track.SourceID == "" || restored.Tracks[track.ID] != nil || trackSources[track.SourceID] {
			return errInvalidSnapshot
		}
		if track.AlbumID != "" && restored.Albums[track.AlbumID] == nil {
			return errInvalidSnapshot
		}
		for index := range track.MediaSources {
			// Never revive an upstream URL that could carry a token.
			track.MediaSources[index].TranscodingURL = ""
		}
		trackSources[track.SourceID] = true
		restored.Tracks[track.ID] = track
	}
	for _, artist := range snapshot.Artists {
		if artist == nil || artist.ID == "" || restored.Artists[artist.ID] != nil {
			return errInvalidSnapshot
		}
		restored.Artists[artist.ID] = artist
	}
	for _, genre := range snapshot.Genres {
		if genre == nil || genre.ID == "" || restored.Genres[genre.ID] != nil {
			return errInvalidSnapshot
		}
		restored.Genres[genre.ID] = genre
	}
	for id, state := range snapshot.States {
		if restored.Albums[id] != nil || restored.Tracks[id] != nil {
			restored.states[id] = state
		}
	}
	restored.link()
	if err := validateProjection(restored); err != nil {
		return err
	}
	p.Library = restored.Library
	p.Albums = restored.Albums
	p.Tracks = restored.Tracks
	p.Artists = restored.Artists
	p.Genres = restored.Genres
	p.AlbumBySource = restored.AlbumBySource
	p.TrackBySource = restored.TrackBySource
	p.TracksByAlbum = restored.TracksByAlbum
	p.AlbumsByArtist = restored.AlbumsByArtist
	p.TracksByArtist = restored.TracksByArtist
	p.AlbumsByGenre = restored.AlbumsByGenre
	p.TracksByGenre = restored.TracksByGenre
	p.SyncedAt = restored.SyncedAt
	p.BuiltAt = restored.BuiltAt
	p.Truncated = restored.Truncated
	p.states = restored.states
	return nil
}

// link rebuilds derived indexes, album aggregates, and artist/genre
// memberships from the entity maps. Assemble and snapshot restore share it so a
// durable snapshot cannot drift from a fresh scan.
func (p *Projection) link() {
	if p.Albums == nil {
		p.Albums = make(map[string]*Album)
	}
	if p.Tracks == nil {
		p.Tracks = make(map[string]*Track)
	}
	if p.Artists == nil {
		p.Artists = make(map[string]*Artist)
	}
	if p.Genres == nil {
		p.Genres = make(map[string]*Genre)
	}
	if p.states == nil {
		p.states = make(map[string]ItemState)
	}
	p.AlbumBySource = make(map[string]*Album, len(p.Albums))
	for _, album := range p.Albums {
		p.AlbumBySource[album.SourceID] = album
	}
	p.TrackBySource = make(map[string]*Track, len(p.Tracks))
	for _, track := range p.Tracks {
		p.TrackBySource[track.SourceID] = track
	}
	p.TracksByAlbum = make(map[string][]*Track, len(p.Albums))
	p.AlbumsByArtist = make(map[string][]*Album, len(p.Artists))
	p.TracksByArtist = make(map[string][]*Track, len(p.Artists))
	p.AlbumsByGenre = make(map[string][]*Album, len(p.Genres))
	p.TracksByGenre = make(map[string][]*Track, len(p.Genres))

	for _, track := range p.Tracks {
		if track.AlbumID != "" {
			p.TracksByAlbum[track.AlbumID] = append(p.TracksByAlbum[track.AlbumID], track)
		}
		artistIDs := track.ArtistIDs
		if len(artistIDs) == 0 && track.ArtistID != "" {
			artistIDs = []string{track.ArtistID}
		}
		for _, artistID := range artistIDs {
			p.TracksByArtist[artistID] = append(p.TracksByArtist[artistID], track)
		}
		for _, genreID := range track.GenreIDs {
			p.TracksByGenre[genreID] = append(p.TracksByGenre[genreID], track)
		}
	}
	for _, album := range p.Albums {
		album.TrackIDs = album.TrackIDs[:0]
		album.TrackCount = 0
		album.DurationMs = 0
		album.DiscCount = 0
		sort.SliceStable(p.TracksByAlbum[album.ID], func(i, j int) bool {
			return trackLess(p.TracksByAlbum[album.ID][i], p.TracksByAlbum[album.ID][j])
		})
		for _, track := range p.TracksByAlbum[album.ID] {
			album.TrackIDs = append(album.TrackIDs, track.ID)
			album.TrackCount++
			album.DurationMs += track.DurationMs
			if track.Disc > album.DiscCount {
				album.DiscCount = track.Disc
			}
		}
		if _, ok := p.states[album.ID]; !ok {
			state := ItemState{}
			for _, track := range p.TracksByAlbum[album.ID] {
				ts := p.State(track.ID)
				state.Favorite = state.Favorite || ts.Favorite
				state.Played = state.Played || ts.Played
				state.PlayCount += ts.PlayCount
				if ts.LastPlayedAt != nil && (state.LastPlayedAt == nil || ts.LastPlayedAt.After(*state.LastPlayedAt)) {
					t := *ts.LastPlayedAt
					state.LastPlayedAt = &t
				}
			}
			p.states[album.ID] = state
		}
		if album.ArtistID != "" {
			p.AlbumsByArtist[album.ArtistID] = append(p.AlbumsByArtist[album.ArtistID], album)
		}
		for _, genreID := range album.GenreIDs {
			p.AlbumsByGenre[genreID] = append(p.AlbumsByGenre[genreID], album)
		}
	}
	for id, artist := range p.Artists {
		artist.AlbumIDs = artist.AlbumIDs[:0]
		artist.AppearsOnIDs = artist.AppearsOnIDs[:0]
		artist.GenreIDs = artist.GenreIDs[:0]
		for _, album := range p.AlbumsByArtist[id] {
			artist.AlbumIDs = append(artist.AlbumIDs, album.ID)
			for _, genreID := range album.GenreIDs {
				artist.GenreIDs = appendUnique(artist.GenreIDs, genreID)
			}
		}
		for _, track := range p.TracksByArtist[id] {
			for _, genreID := range track.GenreIDs {
				artist.GenreIDs = appendUnique(artist.GenreIDs, genreID)
			}
			if track.AlbumID != "" && !containsString(artist.AlbumIDs, track.AlbumID) {
				artist.AppearsOnIDs = appendUnique(artist.AppearsOnIDs, track.AlbumID)
			}
		}
		filtered := artist.AppearsOnIDs[:0]
		for _, albumID := range artist.AppearsOnIDs {
			if !containsString(artist.AlbumIDs, albumID) {
				filtered = append(filtered, albumID)
			}
		}
		artist.AppearsOnIDs = filtered
	}
	for id, genre := range p.Genres {
		genre.AlbumIDs = genre.AlbumIDs[:0]
		genre.TrackIDs = genre.TrackIDs[:0]
		for _, album := range p.AlbumsByGenre[id] {
			genre.AlbumIDs = append(genre.AlbumIDs, album.ID)
		}
		for _, track := range p.TracksByGenre[id] {
			genre.TrackIDs = append(genre.TrackIDs, track.ID)
		}
	}
}

func validateProjection(p *Projection) error {
	if p == nil || p.Library.ID == "" || p.Library.SourceID == "" ||
		p.BuiltAt.IsZero() || p.SyncedAt.IsZero() {
		return errInvalidSnapshot
	}
	for id, album := range p.Albums {
		if album == nil || id == "" || album.ID != id || album.SourceID == "" {
			return errInvalidSnapshot
		}
		for _, trackID := range album.TrackIDs {
			if p.Tracks[trackID] == nil {
				return errInvalidSnapshot
			}
		}
	}
	for id, track := range p.Tracks {
		if track == nil || id == "" || track.ID != id || track.SourceID == "" {
			return errInvalidSnapshot
		}
		if track.AlbumID != "" && p.Albums[track.AlbumID] == nil {
			return errInvalidSnapshot
		}
	}
	for id, artist := range p.Artists {
		if artist == nil || id == "" || artist.ID != id {
			return errInvalidSnapshot
		}
	}
	for id, genre := range p.Genres {
		if genre == nil || id == "" || genre.ID != id {
			return errInvalidSnapshot
		}
	}
	return nil
}
