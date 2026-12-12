package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

const (
	maxPlaylistResolve  = 500
	maxPlaylistEntries  = 2000
	maxCreateTracks     = 500
	maxAddTracks        = 100
	maxPlaylistArtReads = 24
	playlistArtBudget   = 2 * time.Second
	playlistArtParallel = 4
	playlistResolveTTL  = 30 * time.Second
	playlistReadTTL     = 30 * time.Second
	playlistDetailLimit = 100
	playlistMediaType   = "Audio"
)

var playlistRevisionPattern = regexp.MustCompile(`^rev-[0-9a-f]{12}$`)
var playlistIDPattern = regexp.MustCompile(`^pl-[0-9a-f]{12}$`)
var playlistEntryIDPattern = regexp.MustCompile(`^ple-[0-9a-f]{12}$`)

// playlistState holds the per-account playlist ID cache and the write locks
// that serialize mutations per playlist. The zero value is ready.
type playlistState struct {
	mu      sync.Mutex
	resolve map[string]playlistResolveEntry
	reads   map[string]playlistReadEntry
	locks   [64]sync.Mutex
}

type playlistResolveEntry struct {
	ids       map[string]string
	expiresAt time.Time
}

type playlistReadEntry struct {
	value     any
	expiresAt time.Time
}

func (p *playlistState) cached(account string, now time.Time) (map[string]string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.resolve[account]
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	return entry.ids, true
}

func (p *playlistState) put(account string, ids map[string]string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.resolve == nil {
		p.resolve = make(map[string]playlistResolveEntry)
	}
	if len(p.resolve) >= 64 {
		for key, entry := range p.resolve {
			if now.After(entry.expiresAt) {
				delete(p.resolve, key)
			}
		}
	}
	if len(p.resolve) >= 64 {
		for key := range p.resolve {
			delete(p.resolve, key)
			break
		}
	}
	p.resolve[account] = playlistResolveEntry{ids: ids, expiresAt: now.Add(playlistResolveTTL)}
}

func (p *playlistState) invalidateAll() {
	p.mu.Lock()
	p.resolve = nil
	p.reads = nil
	p.mu.Unlock()
}

func (p *playlistState) cachedRead(key string, now time.Time) (any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.reads[key]
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	return entry.value, true
}

func (p *playlistState) keepRead(key string, value any, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reads == nil {
		p.reads = make(map[string]playlistReadEntry)
	}
	if len(p.reads) >= 128 {
		for existing, entry := range p.reads {
			if now.After(entry.expiresAt) {
				delete(p.reads, existing)
			}
		}
	}
	if len(p.reads) >= 128 {
		for existing := range p.reads {
			delete(p.reads, existing)
			break
		}
	}
	p.reads[key] = playlistReadEntry{value: value, expiresAt: now.Add(playlistReadTTL)}
}

func (p *playlistState) lockFor(key string) *sync.Mutex {
	sum := sha256.Sum256([]byte(key))
	return &p.locks[int(sum[0])%len(p.locks)]
}

type playlistSummaryDTO struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	TrackCount int       `json:"trackCount"`
	Owner      string    `json:"owner"`
	CanEdit    bool      `json:"canEdit"`
	CanDelete  bool      `json:"canDelete"`
	IsPublic   *bool     `json:"isPublic"`
	ArtURLs    []string  `json:"artUrls"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type playlistTrackDTO struct {
	trackDTO
	EntryID  string `json:"entryId"`
	Position int    `json:"position"`
}

type playlistDetailDTO struct {
	playlistSummaryDTO
	DurationMs       int64              `json:"durationMs"`
	Revision         string             `json:"revision"`
	Tracks           []playlistTrackDTO `json:"tracks"`
	Offset           int                `json:"offset"`
	Limit            int                `json:"limit"`
	Total            int                `json:"total"`
	HasMore          bool               `json:"hasMore"`
	UnavailableCount int                `json:"unavailableCount"`
	SyncedAt         time.Time          `json:"syncedAt"`
}

type playlistCreateBody struct {
	Name     string   `json:"name"`
	TrackIDs []string `json:"trackIds"`
	IsPublic *bool    `json:"isPublic"`
}

type playlistUpdateBody struct {
	Name     *string `json:"name"`
	IsPublic *bool   `json:"isPublic"`
	Revision string  `json:"revision"`
}

type playlistAddBody struct {
	TrackIDs []string `json:"trackIds"`
	Position *int     `json:"position"`
	Revision string   `json:"revision"`
}

type playlistMoveBody struct {
	Index    *int   `json:"index"`
	Revision string `json:"revision"`
}

type playlistSnapshot struct {
	AppID      string
	UpstreamID string
	Item       jellyfin.PlaylistItem
	Playlist   jellyfin.Playlist
	Entries    []jellyfin.PlaylistItem
}

type visiblePlaylistTrack struct {
	track *catalog.Track
	entry jellyfin.PlaylistItem
}

type playlistArtTarget struct {
	card       int
	upstreamID string
}

func playlistAppID(serverID, upstreamID string) string {
	sum := sha256.Sum256([]byte("playlist\x00" + serverID + "\x00" + upstreamID))
	return "pl-" + hex.EncodeToString(sum[:])[:12]
}

func playlistEntryAppID(playlistID, upstreamEntryID string) string {
	sum := sha256.Sum256([]byte("playlist-entry\x00" + playlistID + "\x00" + upstreamEntryID))
	return "ple-" + hex.EncodeToString(sum[:])[:12]
}

func playlistRevision(name string, isPublic bool, entryIDs []string) string {
	hash := sha256.New()
	hash.Write([]byte(name))
	hash.Write([]byte{0})
	if isPublic {
		hash.Write([]byte("true"))
	} else {
		hash.Write([]byte("false"))
	}
	hash.Write([]byte{0})
	for index, id := range entryIDs {
		if index > 0 {
			hash.Write([]byte{0})
		}
		hash.Write([]byte(id))
	}
	return "rev-" + hex.EncodeToString(hash.Sum(nil))[:12]
}

func playlistOwner(canDelete bool) string {
	if canDelete {
		return "editable"
	}
	return "shared"
}

// playlistAudioItem reports whether an upstream playlist belongs to the audio
// surface. Music only writes and lists Audio playlists; a video playlist
// created elsewhere stays invisible here. An empty media type is accepted for
// older servers that omit it.
func playlistAudioItem(item jellyfin.PlaylistItem) bool {
	return item.MediaType == "" || strings.EqualFold(item.MediaType, playlistMediaType)
}

// playlistOrderExact reports whether the entries returned for this account are
// the whole playlist in the order Jellyfin positions writes in. Jellyfin
// filters its entry read by user visibility but indexes an add position into
// the full linked-children list, so a filtered or partly unrenderable playlist
// cannot be mapped safely.
func playlistOrderExact(snapshot *playlistSnapshot, visibleCount int) bool {
	return visibleCount == len(snapshot.Entries) && snapshot.Item.ChildCount == len(snapshot.Entries)
}

func validPlaylistName(value string) (string, bool) {
	name := strings.TrimSpace(value)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		return "", false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return name, true
}

func validPrefixedID(value, prefix string) bool {
	return strings.HasPrefix(value, prefix) && catalog.ValidID(value)
}

func parsePlaylistTime(values ...string) time.Time {
	for _, raw := range values {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.9999999Z07:00"} {
			if parsed, err := time.Parse(layout, raw); err == nil {
				return parsed.UTC()
			}
		}
	}
	return time.Time{}
}

func (s *Server) playlistAccountKey(auth *sessionAuth) string {
	return auth.Session.ServerID + "\x00" + auth.Session.UserID
}

func (s *Server) invalidatePlaylists(auth *sessionAuth) {
	// Playlist visibility is user-scoped: a public playlist created by one
	// account must resolve for another immediately. Clearing every account's
	// short cache on a mutation is cheap and avoids stale 404s.
	_ = auth
	s.playlists.invalidateAll()
}

// resolvePlaylistID maps one app playlist ID to the current user's visible
// Jellyfin playlist. The visible list is bounded and cached for 30 s; a
// private playlist owned by another user never resolves and therefore stays a
// 404.
func (s *Server) resolvePlaylistID(ctx context.Context, auth *sessionAuth, appID string) (string, error) {
	account := s.playlistAccountKey(auth)
	if ids, ok := s.playlists.cached(account, s.now()); ok {
		upstream, found := ids[appID]
		if !found {
			return "", jellyfin.ErrNotFound
		}
		return upstream, nil
	}
	page, err := s.jellyfin.PlaylistItems(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, 0, maxPlaylistResolve, "SortName", "Ascending")
	if err != nil {
		return "", err
	}
	ids := make(map[string]string, len(page.Items))
	for _, item := range page.Items {
		if item.ID == "" || (item.Type != "" && !strings.EqualFold(item.Type, "Playlist")) || !playlistAudioItem(item) {
			continue
		}
		ids[playlistAppID(auth.Session.ServerID, item.ID)] = item.ID
	}
	s.playlists.put(account, ids, s.now())
	upstream, found := ids[appID]
	if !found {
		return "", jellyfin.ErrNotFound
	}
	return upstream, nil
}

// readPlaylist loads the item, share flags, and optional ordered entries for
// one playlist. A playlist absent from the visible list maps to ErrNotFound; an
// explicit upstream denial stays ErrForbidden so the route can answer 403
// item_forbidden, and a revoked token stays ErrUnauthorized.
func (s *Server) readPlaylist(ctx context.Context, auth *sessionAuth, appID string, withEntries bool) (*playlistSnapshot, error) {
	upstreamID, err := s.resolvePlaylistID(ctx, auth, appID)
	if err != nil {
		return nil, err
	}
	item, err := s.jellyfin.PlaylistItemByID(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, upstreamID)
	if err != nil {
		return nil, err
	}
	if item.Type != "" && !strings.EqualFold(item.Type, "Playlist") {
		return nil, jellyfin.ErrNotFound
	}
	if !playlistAudioItem(*item) {
		return nil, jellyfin.ErrNotFound
	}
	playlist, err := s.jellyfin.Playlist(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, upstreamID)
	if err != nil {
		return nil, err
	}
	snapshot := &playlistSnapshot{AppID: appID, UpstreamID: upstreamID, Item: *item, Playlist: *playlist}
	if withEntries {
		entries, err := s.jellyfin.PlaylistEntries(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, upstreamID)
		if err != nil {
			return nil, err
		}
		snapshot.Entries = entries.Items
		if len(snapshot.Entries) > maxPlaylistEntries {
			snapshot.Entries = snapshot.Entries[:maxPlaylistEntries]
		}
	}
	return snapshot, nil
}

func (s *Server) playlistVisibleTracks(projection *catalog.Projection, snapshot *playlistSnapshot) ([]visiblePlaylistTrack, int) {
	visible := make([]visiblePlaylistTrack, 0, len(snapshot.Entries))
	unavailable := 0
	for _, entry := range snapshot.Entries {
		if entry.Type != "" && !strings.EqualFold(entry.Type, "Audio") {
			unavailable++
			continue
		}
		track := projection.TrackBySource[entry.ID]
		if track == nil {
			unavailable++
			continue
		}
		visible = append(visible, visiblePlaylistTrack{track: track, entry: entry})
	}
	return visible, unavailable
}

func (s *Server) playlistArtURLs(projection *catalog.Projection, tracks []*catalog.Track) []string {
	out := make([]string, 0, 4)
	seen := make(map[string]bool, 4)
	if len(tracks) > 4 {
		tracks = tracks[:4]
	}
	for _, track := range tracks {
		if track.AlbumID == "" || seen[track.AlbumID] {
			continue
		}
		album := projection.Albums[track.AlbumID]
		if album == nil || album.ArtTag == "" {
			continue
		}
		seen[track.AlbumID] = true
		if url := s.artURL(album.ID, 320, album.ArtTag); url != nil {
			out = append(out, *url)
		}
	}
	return out
}

func (s *Server) playlistArtURLsForEntries(ctx context.Context, auth *sessionAuth, projection *catalog.Projection, upstreamID string) []string {
	entries, err := s.jellyfin.PlaylistEntriesPage(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, upstreamID, 0, 4)
	if err != nil {
		return []string{}
	}
	tracks := make([]*catalog.Track, 0, len(entries.Items))
	for _, entry := range entries.Items {
		if track := projection.TrackBySource[entry.ID]; track != nil {
			tracks = append(tracks, track)
		}
	}
	return s.playlistArtURLs(projection, tracks)
}

// enrichPlaylistArt fills card artwork within one aggregate deadline. One slow
// playlist cannot consume the list response; cards that miss the budget keep
// their empty art list and the client draws the generated fallback.
func (s *Server) enrichPlaylistArt(ctx context.Context, auth *sessionAuth, projection *catalog.Projection, targets []playlistArtTarget, items []playlistSummaryDTO) {
	ctx, cancel := context.WithTimeout(ctx, playlistArtBudget)
	defer cancel()
	sem := make(chan struct{}, playlistArtParallel)
	var wg sync.WaitGroup
	for _, target := range targets {
		wg.Add(1)
		go func(target playlistArtTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			items[target.card].ArtURLs = s.playlistArtURLsForEntries(ctx, auth, projection, target.upstreamID)
		}(target)
	}
	wg.Wait()
}

func (s *Server) playlistSummary(snapshot *playlistSnapshot, artURLs []string) playlistSummaryDTO {
	trackCount := snapshot.Item.ChildCount
	if trackCount == 0 && len(snapshot.Entries) > 0 {
		trackCount = len(snapshot.Entries)
	}
	return playlistSummaryDTO{
		ID:         snapshot.AppID,
		Name:       snapshot.Item.Name,
		TrackCount: trackCount,
		Owner:      playlistOwner(snapshot.Item.CanDelete),
		CanEdit:    snapshot.Item.CanDelete,
		CanDelete:  snapshot.Item.CanDelete,
		ArtURLs:    artURLs,
		UpdatedAt:  parsePlaylistTime(snapshot.Item.DateLastSaved, snapshot.Item.DateCreated),
	}
}

func playlistEntryIDs(playlistID string, entries []jellyfin.PlaylistItem) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, playlistEntryAppID(playlistID, entry.PlaylistItemID))
	}
	return out
}

// refreshPlaylistTrackState keeps the cached playlist page but mixes in the
// current favorite and play state from the projection, so a favorite change is
// visible immediately instead of after the 30 s read cache expires.
func refreshPlaylistTrackState(projection *catalog.Projection, detail playlistDetailDTO) playlistDetailDTO {
	tracks := make([]playlistTrackDTO, len(detail.Tracks))
	copy(tracks, detail.Tracks)
	for index := range tracks {
		track := projection.Tracks[tracks[index].ID]
		if track == nil {
			continue
		}
		state := projection.StateForTrack(track)
		tracks[index].Favorite = state.Favorite
		tracks[index].Played = state.Played
		tracks[index].PlayCount = state.PlayCount
		tracks[index].LastPlayedAt = state.LastPlayedAt
	}
	detail.Tracks = tracks
	return detail
}

func playlistLimitParam(r *http.Request, fallback int) (offset, limit int, ok bool) {
	offset, err := intQuery(r, "offset", 0)
	if err != nil || offset < 0 || offset > 10000 {
		return 0, 0, false
	}
	limit, err = intQuery(r, "limit", fallback)
	if err != nil || limit < 1 {
		return 0, 0, false
	}
	if limit > playlistDetailLimit {
		limit = playlistDetailLimit
	}
	return offset, limit, true
}

func playlistRevisionParam(r *http.Request) (string, bool) {
	value := strings.TrimSpace(r.URL.Query().Get("revision"))
	if value == "" {
		return "", true
	}
	if !playlistRevisionPattern.MatchString(value) {
		return "", false
	}
	return value, true
}

func checkPlaylistRevision(supplied, current string) bool {
	if supplied == "" {
		return true
	}
	return supplied == current
}

func (s *Server) playlistsList(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	params, ok := parseListParams(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "")
		return
	}
	sortValue := strings.TrimSpace(r.URL.Query().Get("sort"))
	if sortValue == "" {
		sortValue = "name"
	}
	sortBy := "SortName"
	defaultOrder := "Ascending"
	switch sortValue {
	case "name":
	case "created":
		sortBy, defaultOrder = "DateCreated", "Descending"
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "sort")
		return
	}
	sortOrder := defaultOrder
	switch strings.TrimSpace(r.URL.Query().Get("order")) {
	case "":
	case "asc":
		sortOrder = "Ascending"
	case "desc":
		sortOrder = "Descending"
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "order")
		return
	}
	artRaw := strings.TrimSpace(r.URL.Query().Get("art"))
	withArt := false
	switch artRaw {
	case "", "0":
	case "1":
		withArt = true
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "art")
		return
	}
	now := s.now().UTC()
	cacheKey := strings.Join([]string{
		"list", s.playlistAccountKey(auth), sortValue, sortOrder, artRaw,
		strconv.Itoa(params.Offset), strconv.Itoa(params.Limit),
	}, "\x00")
	if cached, ok := s.playlists.cachedRead(cacheKey, now); ok {
		if out, ok := cached.(list[playlistSummaryDTO]); ok {
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	page, err := s.jellyfin.PlaylistItems(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID,
		params.Offset, params.Limit, sortBy, sortOrder)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	var projection *catalog.Projection
	if withArt && len(page.Items) > 0 {
		projection, _, ok = s.getProjection(w, r, auth)
		if !ok {
			return
		}
	}
	items := make([]playlistSummaryDTO, 0, len(page.Items))
	artTargets := make([]playlistArtTarget, 0, maxPlaylistArtReads)
	for _, item := range page.Items {
		if item.Type != "" && !strings.EqualFold(item.Type, "Playlist") {
			continue
		}
		if !playlistAudioItem(item) {
			continue
		}
		snapshot := &playlistSnapshot{
			AppID: playlistAppID(auth.Session.ServerID, item.ID), UpstreamID: item.ID, Item: item,
		}
		if withArt && projection != nil && len(artTargets) < maxPlaylistArtReads {
			artTargets = append(artTargets, playlistArtTarget{card: len(items), upstreamID: item.ID})
		}
		items = append(items, s.playlistSummary(snapshot, []string{}))
	}
	if len(artTargets) > 0 {
		s.enrichPlaylistArt(r.Context(), auth, projection, artTargets, items)
	}
	total := page.TotalRecordCount
	if total < params.Offset+len(items) {
		total = params.Offset + len(items)
	}
	out := list[playlistSummaryDTO]{
		Items:    items,
		Offset:   params.Offset,
		Limit:    params.Limit,
		Total:    total,
		HasMore:  params.Offset+len(page.Items) < total,
		SyncedAt: now,
	}
	s.playlists.keepRead(cacheKey, out, now)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) playlistCreate(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body playlistCreateBody
	if !readJSON(w, r, &body) {
		return
	}
	name, ok := validPlaylistName(body.Name)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Give the playlist a name of 1–100 characters.", 0, "name")
		return
	}
	if len(body.TrackIDs) > maxCreateTracks {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "A playlist can hold 500 songs here.", 0, "trackIds")
		return
	}
	projection, _, ok := s.getFreshProjection(w, r, auth)
	if !ok {
		return
	}
	ids := make([]string, 0, len(body.TrackIDs))
	tracks := make([]*catalog.Track, 0, len(body.TrackIDs))
	for _, trackID := range body.TrackIDs {
		if !validPrefixedID(trackID, "trk-") {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid track.", 0, "trackIds")
			return
		}
		track := projection.Tracks[trackID]
		if track == nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
			return
		}
		ids = append(ids, track.SourceID)
		tracks = append(tracks, track)
	}
	isPublic := false
	if body.IsPublic != nil {
		isPublic = *body.IsPublic
	}

	var upstreamID string
	var err error
	if len(ids) <= maxAddTracks {
		upstreamID, err = s.jellyfin.CreatePlaylist(r.Context(), auth.Session.Token, auth.Session.DeviceID, name, ids, isPublic)
	} else {
		upstreamID, err = s.jellyfin.CreatePlaylist(r.Context(), auth.Session.Token, auth.Session.DeviceID, name, nil, isPublic)
		if err == nil {
			for start := 0; start < len(ids); start += maxAddTracks {
				end := start + maxAddTracks
				if end > len(ids) {
					end = len(ids)
				}
				if addErr := s.jellyfin.AddPlaylistItems(r.Context(), auth.Session.Token, auth.Session.DeviceID, upstreamID, ids[start:end], nil); addErr != nil {
					// Compensating write: never leave a partial playlist behind.
					s.deletePlaylistCompensation(context.WithoutCancel(r.Context()), auth, upstreamID)
					err = addErr
					break
				}
			}
		}
	}
	if err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	s.invalidatePlaylists(auth)
	now := s.now().UTC()
	item, readErr := s.jellyfin.PlaylistItemByID(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, upstreamID)
	if readErr != nil || item == nil {
		item = &jellyfin.PlaylistItem{
			ID:          upstreamID,
			Name:        name,
			ChildCount:  len(ids),
			CanDelete:   true,
			DateCreated: now.Format(time.RFC3339Nano),
		}
	}
	if item.Name == "" {
		item.Name = name
	}
	// The caller created this playlist, so it owns it even when the re-read
	// raced or failed. The same re-read can report ChildCount 0 before
	// Jellyfin saves the entries; the accepted IDs are the known count.
	item.CanDelete = true
	if item.ChildCount == 0 && len(ids) > 0 {
		item.ChildCount = len(ids)
	}
	if parsePlaylistTime(item.DateLastSaved, item.DateCreated).IsZero() {
		item.DateCreated = now.Format(time.RFC3339Nano)
	}
	snapshot := &playlistSnapshot{
		AppID: playlistAppID(auth.Session.ServerID, upstreamID), UpstreamID: upstreamID, Item: *item,
	}
	summary := s.playlistSummary(snapshot, s.playlistArtURLs(projection, tracks))
	summary.IsPublic = &isPublic
	writeJSON(w, http.StatusCreated, summary)
}

func (s *Server) playlistDetail(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	offset, limit, ok := playlistLimitParam(r, playlistDetailLimit)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "")
		return
	}
	now := s.now().UTC()
	cacheKey := strings.Join([]string{
		"detail", s.playlistAccountKey(auth), appID, strconv.Itoa(offset), strconv.Itoa(limit),
	}, "\x00")
	if cached, ok := s.playlists.cachedRead(cacheKey, now); ok {
		if out, ok := cached.(playlistDetailDTO); ok {
			if projection, _, err := s.projections.GetCached(s.catalogUser(auth)); err == nil {
				out = refreshPlaylistTrackState(projection, out)
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	visible, unavailable := s.playlistVisibleTracks(projection, snapshot)
	tracks := make([]*catalog.Track, 0, len(visible))
	for _, entry := range visible {
		tracks = append(tracks, entry.track)
	}
	summary := s.playlistSummary(snapshot, s.playlistArtURLs(projection, tracks))
	summary.Owner = playlistOwner(snapshot.Item.CanDelete)
	summary.CanEdit = snapshot.Item.CanDelete
	canDelete := snapshot.Item.CanDelete
	summary.CanDelete = canDelete
	isPublic := snapshot.Playlist.OpenAccess
	summary.IsPublic = &isPublic

	var duration int64
	for _, entry := range visible {
		duration += entry.track.DurationMs
	}
	page := visible
	if offset >= len(page) {
		page = nil
	} else {
		page = page[offset:]
	}
	if len(page) > limit {
		page = page[:limit]
	}
	outTracks := make([]playlistTrackDTO, 0, len(page))
	for index, entry := range page {
		outTracks = append(outTracks, playlistTrackDTO{
			trackDTO: s.trackItem(projection, entry.track),
			EntryID:  playlistEntryAppID(appID, entry.entry.PlaylistItemID),
			Position: offset + index,
		})
	}
	out := playlistDetailDTO{
		playlistSummaryDTO: summary,
		DurationMs:         duration,
		Revision:           playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries)),
		Tracks:             outTracks,
		Offset:             offset,
		Limit:              limit,
		Total:              len(visible),
		HasMore:            offset+len(page) < len(visible),
		UnavailableCount:   unavailable,
		SyncedAt:           now,
	}
	s.playlists.keepRead(cacheKey, out, now)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) playlistUpdate(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	var body playlistUpdateBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Name == nil && body.IsPublic == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Change the name or visibility.", 0, "")
		return
	}
	var name string
	if body.Name != nil {
		name, ok = validPlaylistName(*body.Name)
		if !ok {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Give the playlist a name of 1–100 characters.", 0, "name")
			return
		}
	}
	if body.Revision != "" && !playlistRevisionPattern.MatchString(body.Revision) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid revision.", 0, "revision")
		return
	}
	lock := s.playlists.lockFor(s.playlistAccountKey(auth) + "\x00" + appID)
	lock.Lock()
	defer lock.Unlock()

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	if !snapshot.Item.CanDelete {
		writeAPIError(w, http.StatusForbidden, "forbidden", "This playlist isn’t available for editing.", 0, "")
		return
	}
	current := playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries))
	if !checkPlaylistRevision(body.Revision, current) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
		return
	}
	var namePtr *string
	if body.Name != nil {
		namePtr = &name
	}
	if err := s.jellyfin.UpdatePlaylist(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID, namePtr, body.IsPublic); err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	updated, err := s.jellyfin.PlaylistItemByID(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, snapshot.UpstreamID)
	if err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	if namePtr != nil && updated.Name != name {
		// Jellyfin 12.2 can lose a rename that lands near an entry change.
		// Re-read, wait for the upstream write to settle, and retry once.
		if err := waitPlaylistSettle(r.Context()); err != nil {
			s.writePlaylistTimeout(w)
			return
		}
		if err := s.jellyfin.UpdatePlaylist(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID, namePtr, body.IsPublic); err != nil {
			s.handlePlaylistWriteError(w, auth, err)
			return
		}
		updated, err = s.jellyfin.PlaylistItemByID(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, snapshot.UpstreamID)
		if err != nil {
			s.handlePlaylistWriteError(w, auth, err)
			return
		}
		if updated.Name != name {
			writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
			return
		}
	}
	snapshot.Item = *updated
	if body.IsPublic != nil {
		snapshot.Playlist.OpenAccess = *body.IsPublic
	}
	s.invalidatePlaylists(auth)
	artURLs := []string{}
	if projection, _, err := s.projections.GetCached(s.catalogUser(auth)); err == nil {
		visible, _ := s.playlistVisibleTracks(projection, snapshot)
		tracks := make([]*catalog.Track, 0, len(visible))
		for _, entry := range visible {
			tracks = append(tracks, entry.track)
		}
		artURLs = s.playlistArtURLs(projection, tracks)
	}
	summary := s.playlistSummary(snapshot, artURLs)
	summary.CanEdit = snapshot.Item.CanDelete
	isPublic := snapshot.Playlist.OpenAccess
	summary.IsPublic = &isPublic
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) playlistDelete(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	revision, ok := playlistRevisionParam(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid revision.", 0, "revision")
		return
	}
	lock := s.playlists.lockFor(s.playlistAccountKey(auth) + "\x00" + appID)
	lock.Lock()
	defer lock.Unlock()

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	if !snapshot.Item.CanDelete {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Only the playlist owner can delete it.", 0, "")
		return
	}
	current := playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries))
	if !checkPlaylistRevision(revision, current) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
		return
	}
	if err := s.jellyfin.DeleteItem(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID); err != nil {
		// A visible but non-owned playlist gets upstream 401. That is a
		// permission race, not a revoked app session.
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	s.invalidatePlaylists(auth)
	writeNoContent(w)
}

func (s *Server) playlistAddTracks(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	var body playlistAddBody
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.TrackIDs) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose at least one song.", 0, "trackIds")
		return
	}
	if len(body.TrackIDs) > maxAddTracks {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Add at most 100 songs at a time.", 0, "trackIds")
		return
	}
	if body.Revision != "" && !playlistRevisionPattern.MatchString(body.Revision) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid revision.", 0, "revision")
		return
	}
	lock := s.playlists.lockFor(s.playlistAccountKey(auth) + "\x00" + appID)
	lock.Lock()
	defer lock.Unlock()

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	if !snapshot.Item.CanDelete {
		writeAPIError(w, http.StatusForbidden, "forbidden", "This playlist isn’t available for editing.", 0, "")
		return
	}
	current := playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries))
	if !checkPlaylistRevision(body.Revision, current) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
		return
	}
	projection, _, ok := s.getFreshProjection(w, r, auth)
	if !ok {
		return
	}
	ids := make([]string, 0, len(body.TrackIDs))
	for _, trackID := range body.TrackIDs {
		if !validPrefixedID(trackID, "trk-") {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid track.", 0, "trackIds")
			return
		}
		track := projection.Tracks[trackID]
		if track == nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
			return
		}
		ids = append(ids, track.SourceID)
	}
	if len(snapshot.Entries)+len(ids) > maxCreateTracks {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "A playlist can hold 500 songs here.", 0, "trackIds")
		return
	}
	visible, _ := s.playlistVisibleTracks(projection, snapshot)
	var position *int
	if body.Position != nil {
		index := *body.Position
		if index < 0 || index > len(visible) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Position is out of range.", 0, "position")
			return
		}
		if !playlistOrderExact(snapshot, len(visible)) {
			writeAPIError(w, http.StatusConflict, "conflict", "This playlist has songs outside your library. Add songs at the end, or edit it in Jellyfin.", 0, "")
			return
		}
		position = &index
	}
	if err := s.jellyfin.AddPlaylistItems(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID, ids, position); err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	s.invalidatePlaylists(auth)
	trackCount := snapshot.Item.ChildCount
	if updated, err := s.jellyfin.PlaylistItemByID(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, snapshot.UpstreamID); err == nil {
		trackCount = updated.ChildCount
	}
	if trackCount == 0 {
		trackCount = len(snapshot.Entries) + len(ids)
	}
	writeJSON(w, http.StatusOK, struct {
		Added      int `json:"added"`
		TrackCount int `json:"trackCount"`
	}{Added: len(ids), TrackCount: trackCount})
}

func (s *Server) playlistRemoveTrack(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	entryID := r.PathValue("entryID")
	if !playlistEntryIDPattern.MatchString(entryID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist entry.", 0, "")
		return
	}
	revision, ok := playlistRevisionParam(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid revision.", 0, "revision")
		return
	}
	lock := s.playlists.lockFor(s.playlistAccountKey(auth) + "\x00" + appID)
	lock.Lock()
	defer lock.Unlock()

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	if !snapshot.Item.CanDelete {
		writeAPIError(w, http.StatusForbidden, "forbidden", "This playlist isn’t available for editing.", 0, "")
		return
	}
	current := playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries))
	if !checkPlaylistRevision(revision, current) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
		return
	}
	var target string
	for _, entry := range snapshot.Entries {
		if playlistEntryAppID(appID, entry.PlaylistItemID) == entryID {
			target = entry.PlaylistItemID
			break
		}
	}
	if target == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "This playlist changed. Refresh it.", 0, "")
		return
	}
	if err := s.jellyfin.RemovePlaylistEntry(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID, target); err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	s.invalidatePlaylists(auth)
	writeNoContent(w)
}

func (s *Server) playlistMoveTrack(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	entryID := r.PathValue("entryID")
	if !playlistEntryIDPattern.MatchString(entryID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist entry.", 0, "")
		return
	}
	var body playlistMoveBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Index == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose a position.", 0, "index")
		return
	}
	if body.Revision != "" && !playlistRevisionPattern.MatchString(body.Revision) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid revision.", 0, "revision")
		return
	}
	lock := s.playlists.lockFor(s.playlistAccountKey(auth) + "\x00" + appID)
	lock.Lock()
	defer lock.Unlock()

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	if !snapshot.Item.CanDelete {
		writeAPIError(w, http.StatusForbidden, "forbidden", "This playlist isn’t available for editing.", 0, "")
		return
	}
	current := playlistRevision(snapshot.Item.Name, snapshot.Playlist.OpenAccess, playlistEntryIDs(appID, snapshot.Entries))
	if !checkPlaylistRevision(body.Revision, current) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist changed. Review and try again.", 0, "")
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	visible, _ := s.playlistVisibleTracks(projection, snapshot)
	targetIndex := -1
	for index, entry := range visible {
		if playlistEntryAppID(appID, entry.entry.PlaylistItemID) == entryID {
			targetIndex = index
			break
		}
	}
	if targetIndex < 0 {
		writeAPIError(w, http.StatusNotFound, "not_found", "This playlist changed. Refresh it.", 0, "")
		return
	}
	destination := *body.Index
	if destination < 0 || destination >= len(visible) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Position is out of range.", 0, "index")
		return
	}
	if !playlistOrderExact(snapshot, len(visible)) {
		writeAPIError(w, http.StatusConflict, "conflict", "This playlist has songs outside your library. Edit it in Jellyfin to change its order.", 0, "")
		return
	}
	// Jellyfin's move takes an index over the entries visible to the caller and
	// maps it inside the full linked list itself. Passing a precomputed full
	// index flips every upward move.
	if err := s.jellyfin.MovePlaylistEntry(r.Context(), auth.Session.Token, auth.Session.DeviceID, snapshot.UpstreamID, visible[targetIndex].entry.PlaylistItemID, destination); err != nil {
		s.handlePlaylistWriteError(w, auth, err)
		return
	}
	s.invalidatePlaylists(auth)
	writeNoContent(w)
}

func waitPlaylistSettle(ctx context.Context) error {
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// deletePlaylistCompensation removes a partially created playlist. The delete
// is retried once; the log omits the upstream item ID and URL.
func (s *Server) deletePlaylistCompensation(ctx context.Context, auth *sessionAuth, upstreamID string) {
	for attempt := 1; attempt <= 2; attempt++ {
		err := s.jellyfin.DeleteItem(ctx, auth.Session.Token, auth.Session.DeviceID, upstreamID)
		if err == nil {
			return
		}
		if s.logger == nil {
			continue
		}
		if attempt == 1 {
			s.logger.Debug("playlist compensation delete retrying", "error", err)
		} else {
			s.logger.Warn("playlist compensation delete failed", "error", err)
		}
	}
}

func (s *Server) writePlaylistTimeout(w http.ResponseWriter) {
	writeAPIError(w, http.StatusGatewayTimeout, "server_timeout", "The music server timed out.", 0, "")
}

func (s *Server) handlePlaylistWriteError(w http.ResponseWriter, auth *sessionAuth, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, jellyfin.ErrUnauthorized) {
		// Jellyfin returns 401 for a non-owner delete or a lost share. The app
		// pre-checks these, so this is a permission race, not a revoked app
		// session. Never call sessionRevoked here.
		writeAPIError(w, http.StatusForbidden, "forbidden", "This playlist isn’t available to this account.", 0, "")
		return true
	}
	if errors.Is(err, jellyfin.ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "not_found", "This playlist changed. Refresh it.", 0, "")
		return true
	}
	return s.handleUpstreamError(w, auth, err)
}

func (s *Server) handlePlaylistReadError(w http.ResponseWriter, auth *sessionAuth, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, jellyfin.ErrNotFound) {
		// A playlist absent from the visible list is absent, not forbidden.
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return true
	}
	// An explicit upstream 403 is item_forbidden and an upstream 401 means the
	// token was revoked; never collapse either into a 404.
	return s.handleUpstreamError(w, auth, err)
}
