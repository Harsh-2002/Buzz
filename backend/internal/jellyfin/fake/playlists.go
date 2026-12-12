package fake

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PlaylistCreateRequest records one upstream playlist create. Tests use it to
// prove the app always sends IsPublic explicitly.
type PlaylistCreateRequest struct {
	Name        string
	IDs         []string
	IsPublic    bool
	IsPublicSet bool
}

type fakePlaylistEntry struct {
	EntryID string
	TrackID string // upstream item ID
}

type fakePlaylist struct {
	ID         string
	Name       string
	MediaType  string // "Audio" or "Video"; audio is the app surface
	OwnerID    string // upstream user ID
	OpenAccess bool
	Shares     map[string]bool // upstream user ID -> can edit
	Entries    []fakePlaylistEntry
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type playlistStore struct {
	mu        sync.Mutex
	byID      map[string]*fakePlaylist
	order     []string
	nextID    int
	nextEntry int

	createLog          []PlaylistCreateRequest
	deleteUnauthorized bool
	renameRace         bool
	itemReadStatus     int // non-zero makes GET /Items/{playlistID} short-circuit
	addFailAt          int // 1-based AddPlaylistItems call that fails; 0 disables
	addCalls           int
	deleteFailures     int
	childCountZero     bool
	entriesDelay       time.Duration
}

func newPlaylistStore() *playlistStore {
	return &playlistStore{byID: make(map[string]*fakePlaylist)}
}

type playlistItemDTO struct {
	ID            string `json:"Id"`
	Name          string `json:"Name"`
	SortName      string `json:"SortName,omitempty"`
	Type          string `json:"Type"`
	MediaType     string `json:"MediaType,omitempty"`
	IsFolder      bool   `json:"IsFolder,omitempty"`
	ChildCount    int    `json:"ChildCount"`
	CanDelete     bool   `json:"CanDelete"`
	DateCreated   string `json:"DateCreated"`
	DateLastSaved string `json:"DateLastSaved"`
}

type playlistShareDTO struct {
	UserID  string `json:"UserId"`
	CanEdit bool   `json:"CanEdit"`
}

type playlistDTO struct {
	ID         string             `json:"Id"`
	Name       string             `json:"Name"`
	OpenAccess bool               `json:"OpenAccess"`
	Shares     []playlistShareDTO `json:"Shares"`
	ItemIDs    []string           `json:"ItemIds"`
}

type playlistEntryDTO struct {
	itemDTO
	PlaylistItemID string `json:"PlaylistItemId"`
}

// PlaylistCreateRequests returns a copy of the create log.
func (h *Handler) PlaylistCreateRequests() []PlaylistCreateRequest {
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	out := make([]PlaylistCreateRequest, len(h.playlists.createLog))
	copy(out, h.playlists.createLog)
	return out
}

// PlaylistIDs returns the current upstream playlist IDs in creation order.
func (h *Handler) PlaylistIDs() []string {
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	out := make([]string, 0, len(h.playlists.order))
	for _, id := range h.playlists.order {
		if h.playlists.byID[id] != nil {
			out = append(out, id)
		}
	}
	return out
}

// SharePlaylist grants an upstream user access to a playlist. Tests use it to
// cover a Jellyfin share that is still read-only in this app.
func (h *Handler) SharePlaylist(playlistID, userID string, canEdit bool) bool {
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[playlistID]
	if playlist == nil {
		return false
	}
	if playlist.Shares == nil {
		playlist.Shares = make(map[string]bool)
	}
	playlist.Shares[userID] = canEdit
	return true
}

// SetPlaylistDeleteUnauthorized makes every playlist delete return 401. It
// models the permission race the app must map to 403 rather than a revoked
// session.
func (h *Handler) SetPlaylistDeleteUnauthorized(enabled bool) {
	h.playlists.mu.Lock()
	h.playlists.deleteUnauthorized = enabled
	h.playlists.mu.Unlock()
}

// SetPlaylistRenameRace makes the first rename revert, as Jellyfin 12.2 can
// when a rename lands near an entry change. The app must re-read and retry.
func (h *Handler) SetPlaylistRenameRace(enabled bool) {
	h.playlists.mu.Lock()
	h.playlists.renameRace = enabled
	h.playlists.mu.Unlock()
}

// SetPlaylistReadStatus makes GET /Items/{playlistID} answer with the given
// status until reset. Tests use 403 for an explicit upstream denial and 500
// for a failed post-create re-read.
func (h *Handler) SetPlaylistReadStatus(status int) {
	h.playlists.mu.Lock()
	h.playlists.itemReadStatus = status
	h.playlists.mu.Unlock()
}

// SetPlaylistAddFailAt fails the n-th AddPlaylistItems call (1-based) once.
func (h *Handler) SetPlaylistAddFailAt(call int) {
	h.playlists.mu.Lock()
	h.playlists.addFailAt = call
	h.playlists.addCalls = 0
	h.playlists.mu.Unlock()
}

// SetPlaylistDeleteFailures fails the next n playlist deletes.
func (h *Handler) SetPlaylistDeleteFailures(count int) {
	h.playlists.mu.Lock()
	h.playlists.deleteFailures = count
	h.playlists.mu.Unlock()
}

// SetPlaylistChildCountZero reports ChildCount 0 for every playlist, modelling
// the post-create read race where entries are not counted yet.
func (h *Handler) SetPlaylistChildCountZero(enabled bool) {
	h.playlists.mu.Lock()
	h.playlists.childCountZero = enabled
	h.playlists.mu.Unlock()
}

// SetPlaylistEntriesDelay delays every playlist entry read. Tests use it to
// prove the list artwork enrichment has an aggregate deadline.
func (h *Handler) SetPlaylistEntriesDelay(delay time.Duration) {
	h.playlists.mu.Lock()
	h.playlists.entriesDelay = delay
	h.playlists.mu.Unlock()
}

// SetPlaylistMediaType changes one playlist's media type. Tests use Video to
// prove a non-audio playlist is invisible to the app.
func (h *Handler) SetPlaylistMediaType(playlistID, mediaType string) bool {
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[playlistID]
	if playlist == nil {
		return false
	}
	playlist.MediaType = mediaType
	return true
}

// SetTrackHiddenForUser hides or reveals one upstream track for a user.
func (h *Handler) SetTrackHiddenForUser(userID, trackID string, hidden bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hidden[userID] == nil {
		h.hidden[userID] = make(map[string]bool)
	}
	if hidden {
		h.hidden[userID][trackID] = true
	} else {
		delete(h.hidden[userID], trackID)
	}
}

func (p *fakePlaylist) visibleTo(user *User) bool {
	if user == nil {
		return false
	}
	if p.OwnerID == user.UpstreamID || p.OpenAccess {
		return true
	}
	_, shared := p.Shares[user.UpstreamID]
	return shared
}

func (p *fakePlaylist) canEdit(user *User) bool {
	if user == nil {
		return false
	}
	if p.OwnerID == user.UpstreamID {
		return true
	}
	return p.Shares[user.UpstreamID]
}

func (p *fakePlaylist) itemIDs() []string {
	out := make([]string, 0, len(p.Entries))
	for _, entry := range p.Entries {
		out = append(out, entry.TrackID)
	}
	return out
}

func playlistMediaType(playlist *fakePlaylist) string {
	if playlist.MediaType == "" {
		return "Audio"
	}
	return playlist.MediaType
}

func (h *Handler) playlistItemDTO(user *User, playlist *fakePlaylist) playlistItemDTO {
	childCount := len(playlist.Entries)
	if h.playlists.childCountZero {
		childCount = 0
	}
	mediaType := playlist.MediaType
	if mediaType == "" {
		mediaType = "Audio"
	}
	return playlistItemDTO{
		ID:            playlist.ID,
		Name:          playlist.Name,
		SortName:      playlist.Name,
		Type:          "Playlist",
		MediaType:     mediaType,
		IsFolder:      true,
		ChildCount:    childCount,
		CanDelete:     user != nil && playlist.OwnerID == user.UpstreamID,
		DateCreated:   formatTime(playlist.CreatedAt),
		DateLastSaved: formatTime(playlist.UpdatedAt),
	}
}

func (h *Handler) playlistDTO(playlist *fakePlaylist) playlistDTO {
	shares := make([]playlistShareDTO, 0, len(playlist.Shares))
	for userID, canEdit := range playlist.Shares {
		shares = append(shares, playlistShareDTO{UserID: userID, CanEdit: canEdit})
	}
	sort.SliceStable(shares, func(i, j int) bool { return shares[i].UserID < shares[j].UserID })
	return playlistDTO{
		ID:         playlist.ID,
		Name:       playlist.Name,
		OpenAccess: playlist.OpenAccess,
		Shares:     shares,
		ItemIDs:    playlist.itemIDs(),
	}
}

func (h *Handler) findPlaylistLocked(id string) *fakePlaylist {
	return h.playlists.byID[id]
}

// itemsWithPlaylists keeps the existing /Items handler for catalog queries and
// serves playlist-only listings from the runtime playlist store.
func (h *Handler) itemsWithPlaylists(w http.ResponseWriter, r *http.Request) {
	values := queryList(r, "includeItemTypes")
	hasPlaylist := false
	other := false
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), "playlist") {
			hasPlaylist = true
		} else {
			other = true
		}
	}
	if !hasPlaylist || other {
		h.items(w, r)
		return
	}
	h.playlistItems(w, r)
}

func (h *Handler) playlistItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if !h.checkUserQuery(w, r, user) {
		return
	}
	ids := queryList(r, "ids")
	sortKeys := queryList(r, "sortBy")
	if len(sortKeys) == 0 {
		sortKeys = []string{"SortName"}
	}
	descending := strings.EqualFold(r.URL.Query().Get("sortOrder"), "Descending")
	mediaTypes := queryList(r, "mediaTypes")

	h.playlists.mu.Lock()
	playlists := make([]*fakePlaylist, 0, len(h.playlists.order))
	for _, id := range h.playlists.order {
		playlist := h.playlists.byID[id]
		if playlist == nil || !playlist.visibleTo(user) {
			continue
		}
		if len(ids) > 0 && !contains(ids, playlist.ID) {
			continue
		}
		if len(mediaTypes) > 0 && !containsFold(mediaTypes, playlistMediaType(playlist)) {
			continue
		}
		playlists = append(playlists, playlist)
	}
	sort.SliceStable(playlists, func(i, j int) bool {
		a, b := playlists[i], playlists[j]
		for _, key := range sortKeys {
			cmp := 0
			switch strings.ToLower(key) {
			case "sortname", "name":
				cmp = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			case "datecreated":
				cmp = compareInt64(a.CreatedAt.UnixNano(), b.CreatedAt.UnixNano())
			case "datelastsaved":
				cmp = compareInt64(a.UpdatedAt.UnixNano(), b.UpdatedAt.UnixNano())
			}
			if cmp == 0 {
				continue
			}
			if descending {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.ID < b.ID
	})

	start, ok := queryInt(r, "startIndex", 0)
	if !ok || start < 0 {
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	limit, ok := queryInt(r, "limit", 100)
	if !ok || limit < 0 {
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	total := len(playlists)
	page := playlists
	if start >= len(page) {
		page = nil
	} else {
		page = page[start:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	items := make([]playlistItemDTO, 0, len(page))
	for _, playlist := range page {
		items = append(items, h.playlistItemDTO(user, playlist))
	}
	h.playlists.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Items            []playlistItemDTO `json:"Items"`
		TotalRecordCount int               `json:"TotalRecordCount"`
		StartIndex       int               `json:"StartIndex"`
	}{Items: items, TotalRecordCount: total, StartIndex: start})
}

// itemWithPlaylists serves a playlist item and otherwise delegates to the
// catalog item handler.
func (h *Handler) itemWithPlaylists(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("itemID")
	h.playlists.mu.Lock()
	playlist := h.playlists.byID[id]
	status := h.playlists.itemReadStatus
	h.playlists.mu.Unlock()
	if playlist == nil {
		h.item(w, r)
		return
	}
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	if !playlist.visibleTo(user) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, h.playlistItemDTO(user, playlist))
}

func (h *Handler) playlist(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.visibleTo(user) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, h.playlistDTO(playlist))
}

func (h *Handler) playlistEntries(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	h.playlists.mu.Lock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.visibleTo(user) {
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	delay := h.playlists.entriesDelay
	entries := append([]fakePlaylistEntry(nil), playlist.Entries...)
	h.playlists.mu.Unlock()
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
	}

	// Jellyfin filters playlist entries by item visibility before paging, so a
	// track hidden from this user never reaches the app.
	accessible := make([]fakePlaylistEntry, 0, len(entries))
	for _, entry := range entries {
		track := h.trackByUpstream[entry.TrackID]
		if track == nil || !h.visibleTrack(user, track) {
			continue
		}
		accessible = append(accessible, entry)
	}

	start, ok := queryInt(r, "startIndex", 0)
	if !ok || start < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	limit, ok := queryInt(r, "limit", 2000)
	if !ok || limit < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if limit == 0 || limit > 2000 {
		limit = 2000
	}
	total := len(accessible)
	page := accessible
	if start >= len(page) {
		page = nil
	} else {
		page = page[start:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	items := make([]playlistEntryDTO, 0, len(page))
	for _, entry := range page {
		track := h.trackByUpstream[entry.TrackID]
		dto := playlistEntryDTO{PlaylistItemID: entry.EntryID}
		dto.itemDTO = h.trackDTO(user, track)
		items = append(items, dto)
	}
	writeJSON(w, http.StatusOK, struct {
		Items            []playlistEntryDTO `json:"Items"`
		TotalRecordCount int                `json:"TotalRecordCount"`
		StartIndex       int                `json:"StartIndex"`
	}{Items: items, TotalRecordCount: total, StartIndex: start})
}

type createPlaylistBody struct {
	Name      string   `json:"Name"`
	Ids       []string `json:"Ids"`
	MediaType string   `json:"MediaType"`
	IsPublic  *bool    `json:"IsPublic"`
}

type updatePlaylistBody struct {
	Name     *string  `json:"Name"`
	IsPublic *bool    `json:"IsPublic"`
	Ids      []string `json:"Ids"`
}

func (h *Handler) createPlaylist(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body createPlaylistBody
	if !decodeBody(w, r, &body) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if body.MediaType != "" && !strings.EqualFold(body.MediaType, "Audio") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Name) == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, id := range body.Ids {
		if h.trackByUpstream[id] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	// Jellyfin's CreatePlaylistDto defaults IsPublic to true. A missing field
	// must therefore create a public playlist.
	isPublic := true
	if body.IsPublic != nil {
		isPublic = *body.IsPublic
	}
	now := h.now()
	h.playlists.mu.Lock()
	h.playlists.nextID++
	id := "jf-playlist-" + strconv.Itoa(h.playlists.nextID)
	playlist := &fakePlaylist{
		ID:         id,
		Name:       body.Name,
		MediaType:  "Audio",
		OwnerID:    user.UpstreamID,
		OpenAccess: isPublic,
		Shares:     make(map[string]bool),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	for _, trackID := range body.Ids {
		h.playlists.nextEntry++
		playlist.Entries = append(playlist.Entries, fakePlaylistEntry{
			EntryID: "jf-playlist-entry-" + strconv.Itoa(h.playlists.nextEntry),
			TrackID: trackID,
		})
	}
	h.playlists.byID[id] = playlist
	h.playlists.order = append(h.playlists.order, id)
	h.playlists.createLog = append(h.playlists.createLog, PlaylistCreateRequest{
		Name: body.Name, IDs: append([]string(nil), body.Ids...),
		IsPublic: isPublic, IsPublicSet: body.IsPublic != nil,
	})
	h.playlists.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		ID string `json:"Id"`
	}{ID: id})
}

func (h *Handler) updatePlaylist(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	var body updatePlaylistBody
	if !decodeBody(w, r, &body) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if body.Ids != nil {
		for _, id := range body.Ids {
			if h.trackByUpstream[id] == nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
	}
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.canEdit(user) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if body.Name != nil {
		old := playlist.Name
		playlist.Name = *body.Name
		if h.playlists.renameRace {
			// Simulate Jellyfin 12.2 losing the first rename after an entry
			// change. The second update sticks.
			playlist.Name = old
			h.playlists.renameRace = false
		}
	}
	if body.IsPublic != nil {
		playlist.OpenAccess = *body.IsPublic
	}
	if body.Ids != nil {
		playlist.Entries = playlist.Entries[:0]
		for _, trackID := range body.Ids {
			h.playlists.nextEntry++
			playlist.Entries = append(playlist.Entries, fakePlaylistEntry{
				EntryID: "jf-playlist-entry-" + strconv.Itoa(h.playlists.nextEntry),
				TrackID: trackID,
			})
		}
	}
	playlist.UpdatedAt = h.now()
	writeNoContent(w)
}

func (h *Handler) deleteItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("itemID")
	h.playlists.mu.Lock()
	playlist := h.playlists.byID[id]
	unauthorized := h.playlists.deleteUnauthorized
	if playlist != nil && (unauthorized || playlist.OwnerID != user.UpstreamID) {
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if playlist != nil && h.playlists.deleteFailures > 0 {
		h.playlists.deleteFailures--
		h.playlists.mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if playlist != nil {
		delete(h.playlists.byID, id)
	}
	h.playlists.mu.Unlock()
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeNoContent(w)
}

func (h *Handler) addPlaylistItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	ids := queryList(r, "ids")
	if len(ids) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	for _, id := range ids {
		if h.trackByUpstream[id] == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	positionRaw := r.URL.Query().Get("position")
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.canEdit(user) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	h.playlists.addCalls++
	if h.playlists.addFailAt > 0 && h.playlists.addCalls == h.playlists.addFailAt {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	index := len(playlist.Entries)
	if positionRaw != "" {
		parsed, err := strconv.Atoi(positionRaw)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// Jellyfin clamps a position into the full linked list rather than
		// rejecting it: <= 0 prepends and >= length appends.
		switch {
		case parsed <= 0:
			index = 0
		case parsed >= len(playlist.Entries):
			index = len(playlist.Entries)
		default:
			index = parsed
		}
	}
	added := make([]fakePlaylistEntry, 0, len(ids))
	for _, id := range ids {
		h.playlists.nextEntry++
		added = append(added, fakePlaylistEntry{
			EntryID: "jf-playlist-entry-" + strconv.Itoa(h.playlists.nextEntry),
			TrackID: id,
		})
	}
	tail := append([]fakePlaylistEntry(nil), playlist.Entries[index:]...)
	playlist.Entries = append(playlist.Entries[:index], added...)
	playlist.Entries = append(playlist.Entries, tail...)
	// Jellyfin recomputes PlaylistItemId when entries are inserted.
	for index := range playlist.Entries {
		h.playlists.nextEntry++
		playlist.Entries[index].EntryID = "jf-playlist-entry-" + strconv.Itoa(h.playlists.nextEntry)
	}
	playlist.UpdatedAt = h.now()
	writeNoContent(w)
}

func (h *Handler) removePlaylistItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	entryIDs := queryList(r, "entryIds")
	if len(entryIDs) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.canEdit(user) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	kept := playlist.Entries[:0]
	for _, entry := range playlist.Entries {
		if contains(entryIDs, entry.EntryID) {
			continue
		}
		kept = append(kept, entry)
	}
	playlist.Entries = kept
	playlist.UpdatedAt = h.now()
	writeNoContent(w)
}

func (h *Handler) movePlaylistItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.playlists.mu.Lock()
	defer h.playlists.mu.Unlock()
	playlist := h.playlists.byID[r.PathValue("playlistID")]
	if playlist == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !playlist.canEdit(user) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	entryID := r.PathValue("entryID")

	// Jellyfin's PlaylistManager.MoveItemAsync takes an index into the entries
	// visible to the caller and maps it onto the full linked list: it finds
	// the item that should precede the moved entry, then inserts after it.
	accessible := make([]int, 0, len(playlist.Entries))
	oldVisible := -1
	for full, entry := range playlist.Entries {
		track := h.trackByUpstream[entry.TrackID]
		if track == nil || !h.visibleTrack(user, track) {
			continue
		}
		if entry.EntryID == entryID {
			oldVisible = len(accessible)
		}
		accessible = append(accessible, full)
	}
	if oldVisible < 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if index == oldVisible {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if index >= len(accessible) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	priorVisible := index - 1
	if priorVisible < 0 {
		priorVisible = 0
	}
	priorEntryID := playlist.Entries[accessible[priorVisible]].EntryID
	priorFull := -1
	for full, entry := range playlist.Entries {
		if entry.EntryID == priorEntryID {
			priorFull = full
			break
		}
	}
	if priorFull < 0 {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	adjusted := priorFull + 1
	if index == 0 {
		adjusted = 0
		if priorFull > 0 {
			adjusted = priorFull - 1
		}
	}

	entry := playlist.Entries[accessible[oldVisible]]
	remaining := make([]fakePlaylistEntry, 0, len(playlist.Entries)-1)
	remaining = append(remaining, playlist.Entries[:accessible[oldVisible]]...)
	remaining = append(remaining, playlist.Entries[accessible[oldVisible]+1:]...)
	if index >= len(remaining) {
		remaining = append(remaining, entry)
	} else {
		remaining = append(remaining, fakePlaylistEntry{})
		copy(remaining[adjusted+1:], remaining[adjusted:len(remaining)-1])
		remaining[adjusted] = entry
	}
	playlist.Entries = remaining
	playlist.UpdatedAt = h.now()
	writeNoContent(w)
}
