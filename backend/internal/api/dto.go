package api

import (
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

type artistRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type albumRef struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type genreRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type albumSummary struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Artist     *artistRef `json:"artist"`
	Year       int        `json:"year"`
	Genres     []genreRef `json:"genres"`
	TrackCount int        `json:"trackCount"`
	DurationMs int64      `json:"durationMs"`
	Favorite   bool       `json:"favorite"`
	ArtURL     *string    `json:"artUrl"`
	AddedAt    *time.Time `json:"addedAt"`
	Played     bool       `json:"played"`
	PlayCount  int        `json:"playCount"`
}

type trackDTO struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Artist       *artistRef `json:"artist"`
	Album        *albumRef  `json:"album"`
	DiscNumber   int        `json:"discNumber"`
	TrackNumber  int        `json:"trackNumber"`
	DurationMs   int64      `json:"durationMs"`
	Genres       []genreRef `json:"genres"`
	Favorite     bool       `json:"favorite"`
	Played       bool       `json:"played"`
	PlayCount    int        `json:"playCount"`
	LastPlayedAt *time.Time `json:"lastPlayedAt"`
	AddedAt      *time.Time `json:"addedAt"`
}

type albumDetail struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Artist       *artistRef     `json:"artist"`
	Year         int            `json:"year"`
	Genres       []genreRef     `json:"genres"`
	TrackCount   int            `json:"trackCount"`
	DurationMs   int64          `json:"durationMs"`
	Favorite     bool           `json:"favorite"`
	ArtURL       *string        `json:"artUrl"`
	AddedAt      *time.Time     `json:"addedAt"`
	DiscCount    int            `json:"discCount"`
	Tracks       []trackDTO     `json:"tracks"`
	MoreByArtist []albumSummary `json:"moreByArtist"`
	Similar      []albumSummary `json:"similar"`
}

type artistSummary struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	AlbumCount int        `json:"albumCount"`
	TrackCount int        `json:"trackCount"`
	Genres     []genreRef `json:"genres"`
	ArtURL     *string    `json:"artUrl"`
}

type artistDetail struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	ArtURL     *string        `json:"artUrl"`
	AlbumCount int            `json:"albumCount"`
	TrackCount int            `json:"trackCount"`
	Genres     []genreRef     `json:"genres"`
	Albums     []albumSummary `json:"albums"`
	AppearsOn  []albumSummary `json:"appearsOn"`
}

type genreSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	AlbumCount int    `json:"albumCount"`
	TrackCount int    `json:"trackCount"`
}

type genreDetail struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	AlbumCount int            `json:"albumCount"`
	TrackCount int            `json:"trackCount"`
	Albums     []albumSummary `json:"albums"`
}

type list[T any] struct {
	Items    []T       `json:"items"`
	Offset   int       `json:"offset"`
	Limit    int       `json:"limit"`
	Total    int       `json:"total"`
	HasMore  bool      `json:"hasMore"`
	SyncedAt time.Time `json:"syncedAt"`
}

type authUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type authServer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

type authLibrary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	TrackCount int    `json:"trackCount"`
	AlbumCount int    `json:"albumCount"`
}

type authOIDC struct {
	Enabled      bool   `json:"enabled"`
	ProviderName string `json:"providerName"`
}

type authStateDTO struct {
	Authenticated       bool         `json:"authenticated"`
	CSRFToken           *string      `json:"csrfToken"`
	AccountKey          *string      `json:"accountKey"`
	ExpiresAt           *time.Time   `json:"expiresAt"`
	User                *authUser    `json:"user"`
	Server              *authServer  `json:"server"`
	Library             *authLibrary `json:"library"`
	QuickConnectEnabled bool         `json:"quickConnectEnabled"`
	OIDC                authOIDC     `json:"oidc"`
	JellyfinWebURL      string       `json:"jellyfinWebUrl,omitempty"`
}

type searchTop struct {
	Type     string  `json:"type"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle"`
	ArtURL   *string `json:"artUrl"`
}

type searchGroups struct {
	Top     *searchTop      `json:"top"`
	Songs   []trackDTO      `json:"songs"`
	Albums  []albumSummary  `json:"albums"`
	Artists []artistSummary `json:"artists"`
	Genres  []genreSummary  `json:"genres"`
}

type searchResponse struct {
	Query   string       `json:"query"`
	Partial bool         `json:"partial"`
	Groups  searchGroups `json:"groups"`
}

func (s *Server) artURL(itemID string, width int, tag string) *string {
	if itemID == "" || tag == "" {
		return nil
	}
	value := "/api/v1/art/" + url.PathEscape(itemID) + "?w=" + strconv.Itoa(width) + "&v=" + url.QueryEscape(tag)
	return &value
}

func (s *Server) albumSummary(p *catalog.Projection, album *catalog.Album, width int) albumSummary {
	state := p.StateForAlbum(album)
	out := albumSummary{
		ID:         album.ID,
		Title:      album.Title,
		Year:       album.Year,
		Genres:     s.genreRefs(p, album.GenreIDs),
		TrackCount: album.TrackCount,
		DurationMs: album.DurationMs,
		Favorite:   state.Favorite,
		ArtURL:     s.artURL(album.ID, width, album.ArtTag),
		AddedAt:    addedAtOrNil(album.AddedAt),
		Played:     state.Played,
		PlayCount:  state.PlayCount,
	}
	if album.ArtistID != "" {
		out.Artist = &artistRef{ID: album.ArtistID, Name: album.ArtistName}
	}
	return out
}

func (s *Server) trackItem(p *catalog.Projection, track *catalog.Track) trackDTO {
	state := p.StateForTrack(track)
	out := trackDTO{
		ID:           track.ID,
		Title:        track.Title,
		DiscNumber:   track.Disc,
		TrackNumber:  track.No,
		DurationMs:   track.DurationMs,
		Genres:       s.genreRefs(p, track.GenreIDs),
		Favorite:     state.Favorite,
		Played:       state.Played,
		PlayCount:    state.PlayCount,
		LastPlayedAt: state.LastPlayedAt,
		AddedAt:      addedAtOrNil(track.AddedAt),
	}
	if track.ArtistID != "" {
		out.Artist = &artistRef{ID: track.ArtistID, Name: track.ArtistName}
	}
	if track.AlbumID != "" {
		out.Album = &albumRef{ID: track.AlbumID, Title: track.AlbumTitle}
	}
	return out
}

func (s *Server) genreRefs(p *catalog.Projection, ids []string) []genreRef {
	out := make([]genreRef, 0, len(ids))
	for _, id := range ids {
		if genre := p.Genres[id]; genre != nil {
			out = append(out, genreRef{ID: genre.ID, Name: genre.Name})
		}
	}
	return out
}

func (s *Server) artistSummary(p *catalog.Projection, artist *catalog.Artist) artistSummary {
	return artistSummary{
		ID:         artist.ID,
		Name:       artist.Name,
		AlbumCount: len(artist.AlbumIDs),
		TrackCount: len(p.TracksByArtist[artist.ID]),
		Genres:     s.genreRefs(p, artist.GenreIDs),
		ArtURL:     s.artistArtURL(p, artist, 320),
	}
}

func (s *Server) artistDetailDTO(p *catalog.Projection, artist *catalog.Artist) artistDetail {
	albums := make([]*catalog.Album, 0, len(artist.AlbumIDs))
	for _, id := range artist.AlbumIDs {
		if album := p.Albums[id]; album != nil {
			albums = append(albums, album)
		}
	}
	sort.SliceStable(albums, func(i, j int) bool {
		if !albums[i].AddedAt.Equal(albums[j].AddedAt) {
			return albums[i].AddedAt.After(albums[j].AddedAt)
		}
		if albums[i].Title != albums[j].Title {
			return albums[i].Title < albums[j].Title
		}
		return albums[i].ID < albums[j].ID
	})
	appears := make([]*catalog.Album, 0, len(artist.AppearsOnIDs))
	for _, id := range artist.AppearsOnIDs {
		if album := p.Albums[id]; album != nil {
			appears = append(appears, album)
		}
	}
	sort.SliceStable(appears, func(i, j int) bool {
		if appears[i].Year != appears[j].Year {
			return appears[i].Year < appears[j].Year
		}
		if appears[i].Title != appears[j].Title {
			return appears[i].Title < appears[j].Title
		}
		return appears[i].ID < appears[j].ID
	})
	out := artistDetail{
		ID:         artist.ID,
		Name:       artist.Name,
		ArtURL:     s.artistArtURL(p, artist, 640),
		AlbumCount: len(artist.AlbumIDs),
		TrackCount: len(p.TracksByArtist[artist.ID]),
		Genres:     s.genreRefs(p, artist.GenreIDs),
		Albums:     make([]albumSummary, 0, len(albums)),
		AppearsOn:  make([]albumSummary, 0, len(appears)),
	}
	for _, album := range albums {
		out.Albums = append(out.Albums, s.albumSummary(p, album, 320))
	}
	for _, album := range appears {
		out.AppearsOn = append(out.AppearsOn, s.albumSummary(p, album, 320))
	}
	return out
}

func (s *Server) genreSummary(p *catalog.Projection, genre *catalog.Genre) genreSummary {
	return genreSummary{
		ID:         genre.ID,
		Name:       genre.Name,
		AlbumCount: len(genre.AlbumIDs),
		TrackCount: len(genre.TrackIDs),
	}
}

func (s *Server) genreDetailDTO(p *catalog.Projection, genre *catalog.Genre) genreDetail {
	albums := make([]*catalog.Album, 0, len(genre.AlbumIDs))
	for _, id := range genre.AlbumIDs {
		if album := p.Albums[id]; album != nil {
			albums = append(albums, album)
		}
	}
	sort.SliceStable(albums, func(i, j int) bool {
		if albums[i].Title != albums[j].Title {
			return albums[i].Title < albums[j].Title
		}
		return albums[i].ID < albums[j].ID
	})
	if len(albums) > 100 {
		albums = albums[:100]
	}
	out := genreDetail{
		ID:         genre.ID,
		Name:       genre.Name,
		AlbumCount: len(genre.AlbumIDs),
		TrackCount: len(genre.TrackIDs),
		Albums:     make([]albumSummary, 0, len(albums)),
	}
	for _, album := range albums {
		out.Albums = append(out.Albums, s.albumSummary(p, album, 320))
	}
	return out
}

func (s *Server) artistArtURL(p *catalog.Projection, artist *catalog.Artist, width int) *string {
	var candidates []*catalog.Album
	for _, id := range artist.AlbumIDs {
		if album := p.Albums[id]; album != nil {
			candidates = append(candidates, album)
		}
	}
	for _, id := range artist.AppearsOnIDs {
		if album := p.Albums[id]; album != nil {
			candidates = append(candidates, album)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Title != candidates[j].Title {
			return candidates[i].Title < candidates[j].Title
		}
		return candidates[i].ID < candidates[j].ID
	})
	for _, album := range candidates {
		if album.ArtTag != "" {
			return s.artURL(album.ID, width, album.ArtTag)
		}
	}
	return nil
}

func (s *Server) albumDetailDTO(p *catalog.Projection, album *catalog.Album) albumDetail {
	summary := s.albumSummary(p, album, 640)
	out := albumDetail{
		ID:           summary.ID,
		Title:        summary.Title,
		Artist:       summary.Artist,
		Year:         summary.Year,
		Genres:       summary.Genres,
		TrackCount:   summary.TrackCount,
		DurationMs:   summary.DurationMs,
		Favorite:     summary.Favorite,
		ArtURL:       summary.ArtURL,
		AddedAt:      summary.AddedAt,
		DiscCount:    album.DiscCount,
		Tracks:       make([]trackDTO, 0, len(p.TracksByAlbum[album.ID])),
		MoreByArtist: []albumSummary{},
		Similar:      []albumSummary{},
	}
	for _, track := range p.TracksByAlbum[album.ID] {
		out.Tracks = append(out.Tracks, s.trackItem(p, track))
	}
	if album.ArtistID != "" {
		others := make([]*catalog.Album, 0, len(p.AlbumsByArtist[album.ArtistID]))
		for _, other := range p.AlbumsByArtist[album.ArtistID] {
			if other.ID != album.ID {
				others = append(others, other)
			}
		}
		sort.SliceStable(others, func(i, j int) bool {
			if !others[i].AddedAt.Equal(others[j].AddedAt) {
				return others[i].AddedAt.After(others[j].AddedAt)
			}
			if others[i].Title != others[j].Title {
				return others[i].Title < others[j].Title
			}
			return others[i].ID < others[j].ID
		})
		for _, other := range others {
			out.MoreByArtist = append(out.MoreByArtist, s.albumSummary(p, other, 320))
			if len(out.MoreByArtist) == 24 {
				break
			}
		}
	}
	out.Similar = s.similarAlbums(p, album, 24)
	return out
}

func (s *Server) similarAlbums(p *catalog.Projection, seed *catalog.Album, limit int) []albumSummary {
	seedGenres := make(map[string]bool, len(seed.GenreIDs))
	for _, id := range seed.GenreIDs {
		seedGenres[id] = true
	}
	type candidate struct {
		album *catalog.Album
		score int
	}
	var candidates []candidate
	for _, album := range p.Albums {
		if album.ID == seed.ID {
			continue
		}
		score := 0
		if seed.ArtistID != "" && album.ArtistID == seed.ArtistID {
			score += 3
		}
		for _, id := range album.GenreIDs {
			if seedGenres[id] {
				score++
			}
		}
		if score > 0 {
			candidates = append(candidates, candidate{album: album, score: score})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].album.ID < candidates[j].album.ID
	})
	out := make([]albumSummary, 0, limit)
	for _, candidate := range candidates {
		if len(out) >= limit {
			break
		}
		out = append(out, s.albumSummary(p, candidate.album, 320))
	}
	return out
}

// addedAtOrNil reports the library-added date, or nil when the projection has
// none. Jellyfin gives no date for some items and the projection keeps the zero
// time for them; that is "unknown", and it must reach the browser as null
// rather than as 0001-01-01.
func addedAtOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	utc := t.UTC()
	return &utc
}

// addedUnknownLast orders items with an unknown added date after every dated
// item, whichever direction the list is sorted. It reports whether the pair was
// decided and, if so, whether a sorts before b.
func addedUnknownLast(sortKey string, a, b time.Time) (decided, before bool) {
	if sortKey != "added" {
		return false, false
	}
	aZero, bZero := a.IsZero(), b.IsZero()
	if aZero == bZero {
		return false, false
	}
	return true, bZero
}
