package api

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

type projectionDTO struct {
	State       string    `json:"state"`
	Truncated   bool      `json:"truncated"`
	ArtistCount int       `json:"artistCount"`
	GenreCount  int       `json:"genreCount"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type libraryResponse struct {
	Library    *authLibrary   `json:"library"`
	Projection *projectionDTO `json:"projection"`
	SyncedAt   time.Time      `json:"syncedAt"`
	Reason     string         `json:"reason,omitempty"`
}

func (s *Server) library(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, state, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, libraryResponse{
		Library: &authLibrary{
			ID:         projection.Library.ID,
			Name:       projection.Library.Name,
			TrackCount: len(projection.Tracks),
			AlbumCount: len(projection.Albums),
		},
		Projection: &projectionDTO{
			State:       state,
			Truncated:   projection.Truncated,
			ArtistCount: len(projection.Artists),
			GenreCount:  len(projection.Genres),
			UpdatedAt:   projection.BuiltAt.UTC(),
		},
		SyncedAt: projection.SyncedAt.UTC(),
	})
}

func (s *Server) albums(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	params, ok := parseListParams(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check paging parameters.", 0, "")
		return
	}
	sortKey := stringQuery(r, "sort")
	if sortKey == "" {
		sortKey = "title"
	}
	switch sortKey {
	case "title", "artist", "year", "added", "played":
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown album sort.", 0, "sort")
		return
	}
	order := stringQuery(r, "order")
	desc := strings.EqualFold(order, "desc")
	if order != "" && order != "asc" && order != "desc" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown sort order.", 0, "order")
		return
	}
	artistID := stringQuery(r, "artistId")
	genreID := stringQuery(r, "genreId")
	if (artistID != "" && !catalog.ValidID(artistID)) || (genreID != "" && !catalog.ValidID(genreID)) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid filter.", 0, "")
		return
	}
	decade, ok := parseDecade(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid decade.", 0, "decade")
		return
	}
	favorite := boolQuery(r, "favorite")
	q := newSearchQuery(stringQuery(r, "q"))
	fuzzy := make(map[string]bool)
	var items []*catalog.Album
	for _, album := range projection.Albums {
		if artistID != "" && album.ArtistID != artistID {
			continue
		}
		if genreID != "" && !contains(album.GenreIDs, genreID) {
			continue
		}
		if decade != 0 && (album.Year/10)*10 != decade {
			continue
		}
		if favorite && !projection.StateForAlbum(album).Favorite {
			continue
		}
		if q.text != "" {
			score := q.score(albumSearchFields(projection, album)...)
			if score == noSearchMatch {
				continue
			}
			if score == fuzzySearchScore {
				fuzzy[album.ID] = true
			}
		}
		items = append(items, album)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if fuzzy[a.ID] != fuzzy[b.ID] {
			return !fuzzy[a.ID]
		}
		if decided, before := addedUnknownLast(sortKey, a.AddedAt, b.AddedAt); decided {
			return before
		}
		cmp := compareAlbums(projection, a, b, sortKey)
		if cmp == 0 {
			return a.ID < b.ID
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	page, total, hasMore := pageSlice(items, params)
	out := make([]albumSummary, 0, len(page))
	for _, album := range page {
		out = append(out, s.albumSummary(projection, album, 320))
	}
	writeJSON(w, http.StatusOK, list[albumSummary]{
		Items: out, Offset: params.Offset, Limit: params.Limit, Total: total, HasMore: hasMore, SyncedAt: projection.SyncedAt.UTC(),
	})
}

func (s *Server) album(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	album := projection.Albums[r.PathValue("albumID")]
	if album == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.albumDetailDTO(projection, album))
}

func (s *Server) artists(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	params, ok := parseListParams(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check paging parameters.", 0, "")
		return
	}
	genreID := stringQuery(r, "genreId")
	if genreID != "" && !catalog.ValidID(genreID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid genre filter.", 0, "")
		return
	}
	albumArtistsOnly, ok := strictBoolQuery(r, "albumArtists")
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid albumArtists.", 0, "albumArtists")
		return
	}
	q := newSearchQuery(stringQuery(r, "q"))
	fuzzy := make(map[string]bool)
	desc := strings.EqualFold(stringQuery(r, "order"), "desc")
	var items []*catalog.Artist
	var listed map[string]bool
	if albumArtistsOnly {
		listed = albumArtistKeys(projection)
	}
	for _, artist := range projection.Artists {
		if len(projection.TracksByArtist[artist.ID]) == 0 {
			continue
		}
		if albumArtistsOnly && len(artist.AlbumIDs) == 0 {
			continue
		}
		if albumArtistsOnly && joinedCreditOfListed(artist, listed) {
			continue
		}
		if genreID != "" && !contains(artist.GenreIDs, genreID) {
			continue
		}
		if q.text != "" {
			score := q.score(artist.Name)
			if score == noSearchMatch {
				continue
			}
			if score == fuzzySearchScore {
				fuzzy[artist.ID] = true
			}
		}
		items = append(items, artist)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if fuzzy[items[i].ID] != fuzzy[items[j].ID] {
			return !fuzzy[items[i].ID]
		}
		ai, aj := catalog.NormalizeName(items[i].Name), catalog.NormalizeName(items[j].Name)
		if ai != aj {
			if desc {
				return ai > aj
			}
			return ai < aj
		}
		return items[i].ID < items[j].ID
	})
	page, total, hasMore := pageSlice(items, params)
	out := make([]artistSummary, 0, len(page))
	for _, artist := range page {
		out = append(out, s.artistSummary(projection, artist))
	}
	writeJSON(w, http.StatusOK, list[artistSummary]{
		Items: out, Offset: params.Offset, Limit: params.Limit, Total: total, HasMore: hasMore, SyncedAt: projection.SyncedAt.UTC(),
	})
}

func (s *Server) artist(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	artist := projection.Artists[r.PathValue("artistID")]
	if artist == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.artistDetailDTO(projection, artist))
}

func (s *Server) genres(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	params, ok := parseListParams(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check paging parameters.", 0, "")
		return
	}
	q := newSearchQuery(stringQuery(r, "q"))
	fuzzy := make(map[string]bool)
	var items []*catalog.Genre
	for _, genre := range projection.Genres {
		if len(genre.AlbumIDs) == 0 && len(genre.TrackIDs) == 0 {
			continue
		}
		if q.text != "" {
			score := q.score(genre.Name)
			if score == noSearchMatch {
				continue
			}
			if score == fuzzySearchScore {
				fuzzy[genre.ID] = true
			}
		}
		items = append(items, genre)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if fuzzy[items[i].ID] != fuzzy[items[j].ID] {
			return !fuzzy[items[i].ID]
		}
		ni, nj := catalog.NormalizeName(items[i].Name), catalog.NormalizeName(items[j].Name)
		if ni != nj {
			return ni < nj
		}
		return items[i].ID < items[j].ID
	})
	page, total, hasMore := pageSlice(items, params)
	out := make([]genreSummary, 0, len(page))
	for _, genre := range page {
		out = append(out, s.genreSummary(projection, genre))
	}
	writeJSON(w, http.StatusOK, list[genreSummary]{
		Items: out, Offset: params.Offset, Limit: params.Limit, Total: total, HasMore: hasMore, SyncedAt: projection.SyncedAt.UTC(),
	})
}

func (s *Server) genre(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	genre := projection.Genres[r.PathValue("genreID")]
	if genre == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.genreDetailDTO(projection, genre))
}

func (s *Server) tracks(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	params, ok := parseListParams(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check paging parameters.", 0, "")
		return
	}
	sortKey := stringQuery(r, "sort")
	if sortKey == "" {
		sortKey = "title"
	}
	switch sortKey {
	case "title", "artist", "album", "added", "played", "duration":
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown track sort.", 0, "sort")
		return
	}
	order := stringQuery(r, "order")
	desc := strings.EqualFold(order, "desc")
	if order != "" && order != "asc" && order != "desc" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown sort order.", 0, "order")
		return
	}
	artistID := stringQuery(r, "artistId")
	genreID := stringQuery(r, "genreId")
	albumID := stringQuery(r, "albumId")
	for _, id := range []string{artistID, genreID, albumID} {
		if id != "" && !catalog.ValidID(id) {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid filter.", 0, "")
			return
		}
	}
	decade, ok := parseDecade(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid decade.", 0, "decade")
		return
	}
	favorite := boolQuery(r, "favorite")
	q := newSearchQuery(stringQuery(r, "q"))
	fuzzy := make(map[string]bool)
	var items []*catalog.Track
	for _, track := range projection.Tracks {
		if albumID != "" && track.AlbumID != albumID {
			continue
		}
		if artistID != "" && !contains(track.ArtistIDs, artistID) {
			continue
		}
		if genreID != "" && !contains(track.GenreIDs, genreID) {
			continue
		}
		if favorite && !projection.StateForTrack(track).Favorite {
			continue
		}
		if decade != 0 {
			album := projection.Albums[track.AlbumID]
			if album == nil || (album.Year/10)*10 != decade {
				continue
			}
		}
		if q.text != "" {
			score := q.score(trackSearchFields(projection, track)...)
			if score == noSearchMatch {
				continue
			}
			if score == fuzzySearchScore {
				fuzzy[track.ID] = true
			}
		}
		items = append(items, track)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if fuzzy[a.ID] != fuzzy[b.ID] {
			return !fuzzy[a.ID]
		}
		if decided, before := addedUnknownLast(sortKey, a.AddedAt, b.AddedAt); decided {
			return before
		}
		cmp := compareTracks(projection, a, b, sortKey)
		if cmp == 0 {
			return a.ID < b.ID
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	page, total, hasMore := pageSlice(items, params)
	out := make([]trackDTO, 0, len(page))
	for _, track := range page {
		out = append(out, s.trackItem(projection, track))
	}
	writeJSON(w, http.StatusOK, list[trackDTO]{
		Items: out, Offset: params.Offset, Limit: params.Limit, Total: total, HasMore: hasMore, SyncedAt: projection.SyncedAt.UTC(),
	})
}

func (s *Server) track(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	track := projection.Tracks[r.PathValue("trackID")]
	if track == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.trackItem(projection, track))
}

func parseDecade(r *http.Request) (int, bool) {
	raw := stringQuery(r, "decade")
	if raw == "" {
		return 0, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1900 || value > 2090 || value%10 != 0 {
		return 0, false
	}
	return value, true
}

func albumSearchFields(projection *catalog.Projection, album *catalog.Album) []string {
	values := []string{album.Title, album.ArtistName}
	for _, genreID := range album.GenreIDs {
		if genre := projection.Genres[genreID]; genre != nil {
			values = append(values, genre.Name)
		}
	}
	return values
}

func trackSearchFields(projection *catalog.Projection, track *catalog.Track) []string {
	values := []string{track.Title, track.ArtistName, track.AlbumTitle}
	for _, genreID := range track.GenreIDs {
		if genre := projection.Genres[genreID]; genre != nil {
			values = append(values, genre.Name)
		}
	}
	return values
}

func compareAlbums(projection *catalog.Projection, a, b *catalog.Album, key string) int {
	switch key {
	case "artist":
		return strings.Compare(catalog.NormalizeName(a.ArtistName), catalog.NormalizeName(b.ArtistName))
	case "year":
		return compareInt(a.Year, b.Year)
	case "added":
		return a.AddedAt.Compare(b.AddedAt)
	case "played":
		return compareInt(projection.StateForAlbum(a).PlayCount, projection.StateForAlbum(b).PlayCount)
	default:
		return strings.Compare(catalog.NormalizeName(a.Title), catalog.NormalizeName(b.Title))
	}
}

func compareTracks(projection *catalog.Projection, a, b *catalog.Track, key string) int {
	switch key {
	case "artist":
		return strings.Compare(catalog.NormalizeName(a.ArtistName), catalog.NormalizeName(b.ArtistName))
	case "album":
		return strings.Compare(catalog.NormalizeName(a.AlbumTitle), catalog.NormalizeName(b.AlbumTitle))
	case "added":
		return a.AddedAt.Compare(b.AddedAt)
	case "played":
		return compareInt(projection.StateForTrack(a).PlayCount, projection.StateForTrack(b).PlayCount)
	case "duration":
		return compareInt64(a.DurationMs, b.DurationMs)
	default:
		return strings.Compare(catalog.NormalizeName(a.Title), catalog.NormalizeName(b.Title))
	}
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || len([]rune(query)) > 120 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Search needs 1–120 characters.", 0, "q")
		return
	}
	searchType := stringQuery(r, "type")
	if searchType == "" {
		searchType = "all"
	}
	switch searchType {
	case "all", "songs", "albums", "artists", "genres":
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown search type.", 0, "type")
		return
	}
	limit, err := intQuery(r, "limit", 12)
	if err != nil || limit < 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid search limit.", 0, "limit")
		return
	}
	if limit > 20 {
		limit = 20
	}
	q := newSearchQuery(query)
	type scoredAlbum struct {
		score int
		album *catalog.Album
	}
	type scoredTrack struct {
		score int
		track *catalog.Track
	}
	type scoredArtist struct {
		score  int
		artist *catalog.Artist
	}
	type scoredGenre struct {
		score int
		genre *catalog.Genre
	}
	var albumScores []scoredAlbum
	var trackScores []scoredTrack
	var artistScores []scoredArtist
	var genreScores []scoredGenre
	for _, album := range projection.Albums {
		if score := q.score(albumSearchFields(projection, album)...); score != noSearchMatch {
			albumScores = append(albumScores, scoredAlbum{score: score, album: album})
		}
	}
	for _, track := range projection.Tracks {
		if score := q.score(trackSearchFields(projection, track)...); score != noSearchMatch {
			trackScores = append(trackScores, scoredTrack{score: score, track: track})
		}
	}
	for _, artist := range projection.Artists {
		if len(projection.TracksByArtist[artist.ID]) == 0 {
			continue
		}
		values := []string{artist.Name}
		for _, genreID := range artist.GenreIDs {
			if genre := projection.Genres[genreID]; genre != nil {
				values = append(values, genre.Name)
			}
		}
		if score := q.score(values...); score != noSearchMatch {
			artistScores = append(artistScores, scoredArtist{score: score, artist: artist})
		}
	}
	for _, genre := range projection.Genres {
		if len(genre.AlbumIDs) == 0 && len(genre.TrackIDs) == 0 {
			continue
		}
		if score := q.score(genre.Name); score != noSearchMatch {
			genreScores = append(genreScores, scoredGenre{score: score, genre: genre})
		}
	}
	sort.SliceStable(albumScores, func(i, j int) bool {
		if albumScores[i].score != albumScores[j].score {
			return albumScores[i].score < albumScores[j].score
		}
		return albumScores[i].album.ID < albumScores[j].album.ID
	})
	sort.SliceStable(trackScores, func(i, j int) bool {
		if trackScores[i].score != trackScores[j].score {
			return trackScores[i].score < trackScores[j].score
		}
		return trackScores[i].track.ID < trackScores[j].track.ID
	})
	sort.SliceStable(artistScores, func(i, j int) bool {
		if artistScores[i].score != artistScores[j].score {
			return artistScores[i].score < artistScores[j].score
		}
		return artistScores[i].artist.ID < artistScores[j].artist.ID
	})
	sort.SliceStable(genreScores, func(i, j int) bool {
		if genreScores[i].score != genreScores[j].score {
			return genreScores[i].score < genreScores[j].score
		}
		return genreScores[i].genre.ID < genreScores[j].genre.ID
	})
	groups := searchGroups{
		Songs:   []trackDTO{},
		Albums:  []albumSummary{},
		Artists: []artistSummary{},
		Genres:  []genreSummary{},
	}
	if searchType == "all" || searchType == "songs" {
		for i := 0; i < len(trackScores) && i < limit; i++ {
			groups.Songs = append(groups.Songs, s.trackItem(projection, trackScores[i].track))
		}
	}
	if searchType == "all" || searchType == "albums" {
		for i := 0; i < len(albumScores) && i < limit; i++ {
			groups.Albums = append(groups.Albums, s.albumSummary(projection, albumScores[i].album, 320))
		}
	}
	if searchType == "all" || searchType == "artists" {
		for i := 0; i < len(artistScores) && i < limit; i++ {
			groups.Artists = append(groups.Artists, s.artistSummary(projection, artistScores[i].artist))
		}
	}
	if searchType == "all" || searchType == "genres" {
		for i := 0; i < len(genreScores) && i < limit; i++ {
			groups.Genres = append(groups.Genres, s.genreSummary(projection, genreScores[i].genre))
		}
	}
	if searchType == "all" {
		type topCandidate struct {
			score int
			order int
			id    string
			build func() *searchTop
		}
		var candidates []topCandidate
		if len(artistScores) > 0 {
			score, artist := artistScores[0].score, artistScores[0].artist
			candidates = append(candidates, topCandidate{score: score, order: 0, id: artist.ID, build: func() *searchTop {
				summary := s.artistSummary(projection, artist)
				subtitle := "Artist"
				if len(summary.Genres) > 0 {
					names := make([]string, 0, len(summary.Genres))
					for _, genre := range summary.Genres {
						names = append(names, genre.Name)
					}
					subtitle = strings.Join(names, ", ")
				}
				return &searchTop{Type: "artist", ID: artist.ID, Title: artist.Name, Subtitle: subtitle, ArtURL: summary.ArtURL}
			}})
		}
		if len(albumScores) > 0 {
			score, album := albumScores[0].score, albumScores[0].album
			candidates = append(candidates, topCandidate{score: score, order: 1, id: album.ID, build: func() *searchTop {
				summary := s.albumSummary(projection, album, 320)
				subtitle := album.ArtistName
				if subtitle == "" {
					subtitle = "Album"
				}
				return &searchTop{Type: "album", ID: album.ID, Title: album.Title, Subtitle: subtitle, ArtURL: summary.ArtURL}
			}})
		}
		if len(trackScores) > 0 {
			score, track := trackScores[0].score, trackScores[0].track
			candidates = append(candidates, topCandidate{score: score, order: 2, id: track.ID, build: func() *searchTop {
				dto := s.trackItem(projection, track)
				artistName, albumTitle := "", ""
				if dto.Artist != nil {
					artistName = dto.Artist.Name
				}
				if dto.Album != nil {
					albumTitle = dto.Album.Title
				}
				subtitle := strings.Join(nonEmpty(artistName, albumTitle), " · ")
				if subtitle == "" {
					subtitle = "Song"
				}
				var art *string
				if track.AlbumID != "" {
					if album := projection.Albums[track.AlbumID]; album != nil {
						art = s.artURL(album.ID, 320, album.ArtTag)
					}
				}
				return &searchTop{Type: "track", ID: track.ID, Title: track.Title, Subtitle: subtitle, ArtURL: art}
			}})
		}
		if len(genreScores) > 0 {
			score, genre := genreScores[0].score, genreScores[0].genre
			candidates = append(candidates, topCandidate{score: score, order: 3, id: genre.ID, build: func() *searchTop {
				summary := s.genreSummary(projection, genre)
				return &searchTop{Type: "genre", ID: genre.ID, Title: genre.Name, Subtitle: plural(summary.AlbumCount, "album") + " · " + plural(summary.TrackCount, "song"), ArtURL: nil}
			}})
		}
		sort.SliceStable(candidates, func(i, j int) bool {
			if candidates[i].score != candidates[j].score {
				return candidates[i].score < candidates[j].score
			}
			if candidates[i].order != candidates[j].order {
				return candidates[i].order < candidates[j].order
			}
			return candidates[i].id < candidates[j].id
		})
		if len(candidates) > 0 {
			groups.Top = candidates[0].build()
		}
	}
	writeJSON(w, http.StatusOK, searchResponse{Query: query, Partial: false, Groups: groups})
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(count) + " " + noun + "s"
}

// albumArtistKeys is the set of normalized names that the album-artists list
// would show before any joined credit is hidden: artists with visible tracks and
// at least one album. It does not depend on the search or genre filters, so a
// query never changes which credits count as covered.
func albumArtistKeys(projection *catalog.Projection) map[string]bool {
	keys := make(map[string]bool, len(projection.Artists))
	for _, artist := range projection.Artists {
		if len(artist.AlbumIDs) > 0 && len(projection.TracksByArtist[artist.ID]) > 0 {
			keys[artist.NormalizedName] = true
		}
	}
	return keys
}

// joinedCreditOfListed reports whether artist is a ";"-joined credit ("A; B")
// whose every member is itself in the album-artists list. Jellyfin returns such
// a tag as a single artist item, so the list would otherwise show the joined
// string next to the people it names. A credit with any member missing from the
// list is kept, so nobody disappears. The artist keeps its id, page, search hit
// and the display credit on its albums; only this list leaves it out.
func joinedCreditOfListed(artist *catalog.Artist, listed map[string]bool) bool {
	members := catalog.CreditMembers(artist.Name)
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if !listed[member] {
			return false
		}
	}
	return true
}
