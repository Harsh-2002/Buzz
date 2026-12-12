package fake

import (
	"net/http"
	"sort"
	"strings"
)

type catalogKind string

const (
	kindAlbum  catalogKind = "album"
	kindTrack  catalogKind = "track"
	kindArtist catalogKind = "artist"
)

type catalogEntry struct {
	kind   catalogKind
	album  *Album
	track  *Track
	artist *Artist
}

func (e catalogEntry) upstreamID() string {
	switch e.kind {
	case kindAlbum:
		return e.album.UpstreamID
	case kindTrack:
		return e.track.UpstreamID
	case kindArtist:
		return e.artist.ArtistItemID
	}
	return ""
}

func (e catalogEntry) itemType() string {
	switch e.kind {
	case kindAlbum:
		return "MusicAlbum"
	case kindTrack:
		return "Audio"
	case kindArtist:
		return "MusicArtist"
	}
	return ""
}

func (e catalogEntry) name() string {
	switch e.kind {
	case kindAlbum:
		return e.album.Title
	case kindTrack:
		return e.track.Title
	case kindArtist:
		return e.artist.Name
	}
	return ""
}

func (e catalogEntry) genreIDs() []string {
	switch e.kind {
	case kindAlbum:
		return e.album.GenreIDs
	case kindTrack:
		return e.track.GenreIDs
	case kindArtist:
		return e.artist.GenreIDs
	}
	return nil
}

func (e catalogEntry) albumID(h *Handler) string {
	switch e.kind {
	case kindAlbum:
		return e.album.UpstreamID
	case kindTrack:
		if album := h.albumsByApp[e.track.AlbumAppID]; album != nil {
			return album.UpstreamID
		}
	}
	return ""
}

func (e catalogEntry) albumArtistID(h *Handler) string {
	switch e.kind {
	case kindAlbum:
		return e.album.AlbumArtistID
	case kindTrack:
		if album := h.albumsByApp[e.track.AlbumAppID]; album != nil {
			return album.AlbumArtistID
		}
	case kindArtist:
		return e.artist.ArtistItemID
	}
	return ""
}

func (e catalogEntry) trackArtistID(h *Handler) string {
	switch e.kind {
	case kindTrack:
		album := h.albumsByApp[e.track.AlbumAppID]
		return h.trackArtistItemID(album, e.track)
	case kindAlbum:
		return e.album.AlbumArtistID
	case kindArtist:
		return e.artist.ArtistItemID
	}
	return ""
}

func (h *Handler) entrySearchText(e catalogEntry) string {
	parts := []string{e.name()}
	switch e.kind {
	case kindAlbum:
		parts = append(parts, h.artistNameForAlbum(e.album))
	case kindTrack:
		album := h.albumsByApp[e.track.AlbumAppID]
		if album != nil {
			parts = append(parts, album.Title, h.artistNameForAlbum(album))
			parts = append(parts, h.trackArtistName(album, e.track))
		}
	case kindArtist:
		parts = append(parts, e.artist.Name)
	}
	parts = append(parts, h.genreNames(e.genreIDs())...)
	return strings.ToLower(strings.Join(parts, " "))
}

func (h *Handler) entryMatchesGenre(e catalogEntry, genreIDs, genreNames []string) bool {
	if len(genreIDs) == 0 && len(genreNames) == 0 {
		return true
	}
	for _, id := range e.genreIDs() {
		if contains(genreIDs, id) {
			return true
		}
		genre := h.genresByApp[id]
		if genre == nil {
			continue
		}
		for _, source := range genre.SourceNames {
			for _, want := range genreNames {
				if strings.EqualFold(source, want) {
					return true
				}
			}
		}
	}
	return false
}

func (h *Handler) checkUserQuery(w http.ResponseWriter, r *http.Request, user *User) bool {
	requested := strings.TrimSpace(r.URL.Query().Get("userId"))
	if requested != "" && requested != user.UpstreamID {
		w.WriteHeader(http.StatusForbidden)
		return false
	}
	return true
}

func (h *Handler) items(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	includeValues := queryList(r, "includeItemTypes")
	include := parseItemTypes(includeValues)
	exclude := parseItemTypes(queryList(r, "excludeItemTypes"))
	if len(includeValues) > 0 && len(include) == 0 {
		writeJSON(w, http.StatusOK, itemsResult{Items: []itemDTO{}, TotalRecordCount: 0})
		return
	}
	if len(include) == 0 {
		include = map[string]bool{"MusicAlbum": true, "Audio": true}
	}
	parentID := strings.TrimSpace(r.URL.Query().Get("parentId"))
	recursive := queryBool(r, "recursive")

	var entries []catalogEntry
	switch {
	case parentID == "":
		entries = h.allEntries(user, include)
	case parentID == h.seed.Library.UpstreamID:
		entries = h.libraryEntries(user, include, recursive)
	case h.albumByUpstream[parentID] != nil:
		album := h.albumByUpstream[parentID]
		if !h.visibleAlbum(user, album) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if include["Audio"] {
			for _, track := range h.tracksByAlbum[album.AppID] {
				if h.visibleTrack(user, track) {
					entries = append(entries, catalogEntry{kind: kindTrack, track: track})
				}
			}
		}
	case h.artistByItemID[parentID] != nil:
		artist := h.artistByItemID[parentID]
		if !h.visibleArtist(user, artist) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if include["MusicAlbum"] {
			for _, album := range h.albumsByArtist[artist.AppID] {
				if h.visibleAlbum(user, album) {
					entries = append(entries, catalogEntry{kind: kindAlbum, album: album})
				}
			}
		}
	default:
		// Jellyfin returns an empty result for an unknown parent rather than
		// leaking whether the ID exists.
		entries = nil
	}
	entries = filterEntries(entries, include, exclude)

	searchTerm := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("searchTerm")))
	if searchTerm != "" {
		filtered := entries[:0]
		for _, entry := range entries {
			if strings.Contains(h.entrySearchText(entry), searchTerm) {
				filtered = append(filtered, entry)
			}
		}
		entries = filtered
	}
	ids := queryList(r, "ids")
	if len(ids) > 0 {
		filtered := entries[:0]
		for _, entry := range entries {
			if contains(ids, entry.upstreamID()) {
				filtered = append(filtered, entry)
			}
		}
		entries = filtered
	}
	artistIDs := queryList(r, "artistIds")
	albumArtistIDs := queryList(r, "albumArtistIds")
	albumIDs := queryList(r, "albumIds")
	genreIDs := queryList(r, "genreIds")
	genreNames := queryList(r, "genres")
	filters := queryList(r, "filters")
	favoriteOnly := queryBool(r, "isFavorite") || containsFold(filters, "IsFavorite")
	playedOnly := queryBool(r, "isPlayed") || containsFold(filters, "IsPlayed")
	unplayedOnly := containsFold(filters, "IsUnplayed")

	filtered := entries[:0]
	for _, entry := range entries {
		if len(artistIDs) > 0 && !contains(artistIDs, entry.trackArtistID(h)) {
			continue
		}
		if len(albumArtistIDs) > 0 && !contains(albumArtistIDs, entry.albumArtistID(h)) {
			continue
		}
		if len(albumIDs) > 0 && !contains(albumIDs, entry.albumID(h)) {
			continue
		}
		if !h.entryMatchesGenre(entry, genreIDs, genreNames) {
			continue
		}
		if favoriteOnly && (entry.kind == kindArtist || !h.isFavorite(user, entry.upstreamID())) {
			continue
		}
		if playedOnly {
			continue // the fixture has no upstream played state
		}
		_ = unplayedOnly // no played state; every fixture item is unplayed
		filtered = append(filtered, entry)
	}
	entries = filtered

	sortEntries(h, entries, h.sortKeys(r), strings.EqualFold(r.URL.Query().Get("sortOrder"), "Descending"))

	start, ok := queryInt(r, "startIndex", 0)
	if !ok || start < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	limit, ok := queryInt(r, "limit", 100)
	if !ok || limit < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	total := len(entries)
	page := entries
	if start >= len(page) {
		page = nil
	} else {
		page = page[start:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	fields := requestedFields(r)
	items := make([]itemDTO, 0, len(page))
	for _, entry := range page {
		var dto itemDTO
		switch entry.kind {
		case kindAlbum:
			dto = h.albumDTO(user, entry.album)
		case kindTrack:
			dto = h.trackDTO(user, entry.track)
		case kindArtist:
			dto = h.artistItemDTO(user, entry.artist)
		default:
			continue
		}
		items = append(items, applyFields(dto, fields))
	}
	writeJSON(w, http.StatusOK, itemsResult{Items: items, TotalRecordCount: total, StartIndex: start})
}

func (h *Handler) allEntries(user *User, include map[string]bool) []catalogEntry {
	var entries []catalogEntry
	if include["MusicAlbum"] {
		for i := range h.seed.Albums {
			album := &h.seed.Albums[i]
			if h.visibleAlbum(user, album) {
				entries = append(entries, catalogEntry{kind: kindAlbum, album: album})
			}
		}
	}
	if include["Audio"] {
		for i := range h.seed.Tracks {
			track := &h.seed.Tracks[i]
			if h.visibleTrack(user, track) {
				entries = append(entries, catalogEntry{kind: kindTrack, track: track})
			}
		}
	}
	if include["MusicArtist"] {
		for i := range h.seed.Artists {
			artist := &h.seed.Artists[i]
			if h.visibleArtist(user, artist) {
				entries = append(entries, catalogEntry{kind: kindArtist, artist: artist})
			}
		}
	}
	return entries
}

func (h *Handler) libraryEntries(user *User, include map[string]bool, recursive bool) []catalogEntry {
	entries := make([]catalogEntry, 0, len(h.seed.Albums))
	if include["MusicAlbum"] || include["MusicArtist"] {
		for i := range h.seed.Albums {
			album := &h.seed.Albums[i]
			if h.visibleAlbum(user, album) && include["MusicAlbum"] {
				entries = append(entries, catalogEntry{kind: kindAlbum, album: album})
			}
		}
	}
	if recursive {
		if include["Audio"] {
			for i := range h.seed.Tracks {
				track := &h.seed.Tracks[i]
				if h.visibleTrack(user, track) {
					entries = append(entries, catalogEntry{kind: kindTrack, track: track})
				}
			}
		}
		if include["MusicArtist"] {
			for i := range h.seed.Artists {
				artist := &h.seed.Artists[i]
				if h.visibleArtist(user, artist) {
					entries = append(entries, catalogEntry{kind: kindArtist, artist: artist})
				}
			}
		}
	}
	return entries
}

func parseItemTypes(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "musicalbum", "music_album":
			out["MusicAlbum"] = true
		case "audio", "track":
			out["Audio"] = true
		case "musicartist", "artist":
			out["MusicArtist"] = true
		}
	}
	return out
}

func filterEntries(entries []catalogEntry, include, exclude map[string]bool) []catalogEntry {
	out := entries[:0]
	for _, entry := range entries {
		if len(include) > 0 && !include[entry.itemType()] {
			continue
		}
		if exclude[entry.itemType()] {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (h *Handler) sortKeys(r *http.Request) []string {
	keys := queryList(r, "sortBy")
	if len(keys) == 0 {
		return []string{"SortName"}
	}
	return keys
}

func sortEntries(h *Handler, entries []catalogEntry, keys []string, descending bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		for _, key := range keys {
			cmp := compareEntry(h, a, b, key)
			if cmp == 0 {
				continue
			}
			if descending {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.upstreamID() < b.upstreamID()
	})
}

func compareEntry(h *Handler, a, b catalogEntry, key string) int {
	switch strings.ToLower(key) {
	case "sortname", "name", "title":
		return strings.Compare(strings.ToLower(a.name()), strings.ToLower(b.name()))
	case "productionyear", "year":
		return compareInt(entryYear(h, a), entryYear(h, b))
	case "datecreated", "added":
		return strings.Compare(entryDate(h, a), entryDate(h, b))
	case "parentindexnumber", "disc":
		return compareInt(entryDisc(a), entryDisc(b))
	case "indexnumber", "track":
		return compareInt(entryNo(a), entryNo(b))
	case "runtime", "runtimeticks", "duration":
		return compareInt64(entryDuration(a), entryDuration(b))
	case "random":
		return strings.Compare(a.upstreamID(), b.upstreamID())
	default:
		return 0
	}
}

func entryYear(h *Handler, e catalogEntry) int {
	switch e.kind {
	case kindAlbum:
		return e.album.Year
	case kindTrack:
		if album := h.albumsByApp[e.track.AlbumAppID]; album != nil {
			return album.Year
		}
	}
	return 0
}

func entryDate(h *Handler, e catalogEntry) string {
	switch e.kind {
	case kindAlbum:
		return formatTime(e.album.AddedAt)
	case kindTrack:
		if album := h.albumsByApp[e.track.AlbumAppID]; album != nil {
			return formatTime(album.AddedAt)
		}
	}
	return ""
}

func entryDisc(e catalogEntry) int {
	if e.kind == kindTrack {
		return e.track.Disc
	}
	return 0
}

func entryNo(e catalogEntry) int {
	if e.kind == kindTrack {
		return e.track.No
	}
	return 0
}

func entryDuration(e catalogEntry) int64 {
	if e.kind == kindTrack {
		return int64(e.track.DurationMs)
	}
	return 0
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

func (h *Handler) isFavorite(user *User, itemID string) bool {
	if user == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.favorites[user.UpstreamID][itemID]
}

func (h *Handler) item(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("itemID")
	if album := h.albumByUpstream[id]; album != nil {
		if !h.visibleAlbum(user, album) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, h.albumDTO(user, album))
		return
	}
	if track := h.trackByUpstream[id]; track != nil {
		if !h.visibleTrack(user, track) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, h.trackDTO(user, track))
		return
	}
	if artist := h.artistByItemID[id]; artist != nil {
		if !h.visibleArtist(user, artist) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		writeJSON(w, http.StatusOK, h.artistItemDTO(user, artist))
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (h *Handler) persons(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	personTypes := queryList(r, "personTypes")
	if len(personTypes) > 0 {
		valid := false
		for _, t := range personTypes {
			switch strings.ToLower(t) {
			case "albumartist", "artist", "musicartist":
				valid = true
			}
		}
		if !valid {
			writeJSON(w, http.StatusOK, itemsResult{Items: []itemDTO{}, TotalRecordCount: 0})
			return
		}
	}
	parentID := strings.TrimSpace(r.URL.Query().Get("parentId"))
	if parentID != "" && parentID != h.seed.Library.UpstreamID {
		writeJSON(w, http.StatusOK, itemsResult{Items: []itemDTO{}, TotalRecordCount: 0})
		return
	}
	searchTerm := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("searchTerm")))
	artists := make([]*Artist, 0, len(h.seed.Artists))
	for i := range h.seed.Artists {
		artist := &h.seed.Artists[i]
		if !h.visibleArtist(user, artist) {
			continue
		}
		if searchTerm != "" && !strings.Contains(strings.ToLower(artist.Name), searchTerm) {
			continue
		}
		artists = append(artists, artist)
	}
	sort.SliceStable(artists, func(i, j int) bool {
		if strings.ToLower(artists[i].Name) != strings.ToLower(artists[j].Name) {
			return strings.ToLower(artists[i].Name) < strings.ToLower(artists[j].Name)
		}
		return artists[i].PersonID < artists[j].PersonID
	})
	start, ok := queryInt(r, "startIndex", 0)
	if !ok || start < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	limit, ok := queryInt(r, "limit", 100)
	if !ok || limit < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	total := len(artists)
	page := artists
	if start >= len(page) {
		page = nil
	} else {
		page = page[start:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	items := make([]itemDTO, 0, len(page))
	for _, artist := range page {
		items = append(items, h.personDTO(user, artist))
	}
	writeJSON(w, http.StatusOK, itemsResult{Items: items, TotalRecordCount: total, StartIndex: start})
}

func (h *Handler) person(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	artist := h.artistByPerson[r.PathValue("personID")]
	if artist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !h.visibleArtist(user, artist) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, h.personDTO(user, artist))
}

func (h *Handler) searchHints(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	term := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("searchTerm")))
	if term == "" {
		writeJSON(w, http.StatusOK, searchHintResult{SearchHints: []searchHint{}, TotalRecordCount: 0})
		return
	}
	includeValues := queryList(r, "includeItemTypes")
	include := parseItemTypes(includeValues)
	if len(includeValues) > 0 && len(include) == 0 {
		writeJSON(w, http.StatusOK, searchHintResult{SearchHints: []searchHint{}, TotalRecordCount: 0})
		return
	}
	if len(include) == 0 {
		include = map[string]bool{"Audio": true, "MusicAlbum": true, "MusicArtist": true}
	}
	entries := h.allEntries(user, include)
	type ranked struct {
		hint searchHint
		rank int
	}
	var matches []ranked
	for _, entry := range entries {
		rank := searchRank(entry.name(), term)
		if rank == 3 && !strings.Contains(h.entrySearchText(entry), term) {
			continue
		}
		hint := h.hintFor(user, entry)
		matches = append(matches, ranked{hint: hint, rank: rank})
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return matches[i].hint.ItemID < matches[j].hint.ItemID
	})
	start, ok := queryInt(r, "startIndex", 0)
	if !ok || start < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	limit, ok := queryInt(r, "limit", 10)
	if !ok || limit < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	total := len(matches)
	page := matches
	if start >= len(page) {
		page = nil
	} else {
		page = page[start:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	hints := make([]searchHint, 0, len(page))
	for _, match := range page {
		hints = append(hints, match.hint)
	}
	writeJSON(w, http.StatusOK, searchHintResult{SearchHints: hints, TotalRecordCount: total})
}

func (h *Handler) hintFor(user *User, entry catalogEntry) searchHint {
	hint := searchHint{Name: entry.name(), Type: entry.itemType()}
	switch entry.kind {
	case kindAlbum:
		album := entry.album
		hint.ItemID = album.UpstreamID
		hint.ID = album.UpstreamID
		hint.MediaType = "Audio"
		hint.Album = album.Title
		hint.AlbumID = album.UpstreamID
		hint.AlbumArtist = h.artistNameForAlbum(album)
		hint.Artists = []string{hint.AlbumArtist}
		hint.ProductionYear = album.Year
		hint.PrimaryImageTag = album.ArtTag
	case kindTrack:
		track := entry.track
		album := h.albumsByApp[track.AlbumAppID]
		hint.ItemID = track.UpstreamID
		hint.ID = track.UpstreamID
		hint.MediaType = "Audio"
		hint.Album = album.Title
		hint.AlbumID = album.UpstreamID
		hint.AlbumArtist = h.artistNameForAlbum(album)
		hint.Artists = []string{h.trackArtistName(album, track)}
		hint.RunTimeTicks = int64(track.DurationMs) * 10_000
		hint.PrimaryImageTag = h.trackImageTag(album)
		hint.ProductionYear = album.Year
		hint.IndexNumber = track.No
		hint.ParentIndexNumber = track.Disc
	case kindArtist:
		artist := entry.artist
		hint.ItemID = artist.ArtistItemID
		hint.ID = artist.ArtistItemID
		hint.MediaType = "Audio"
		hint.AlbumArtist = artist.Name
		hint.Artists = []string{artist.Name}
		hint.PrimaryImageTag = h.artistImageTag(user, artist)
	}
	return hint
}
