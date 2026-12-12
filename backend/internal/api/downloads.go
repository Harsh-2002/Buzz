package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	// downloadAuthTTL reuses the library and item visibility check for the
	// remaining Range parts of one transfer. The account policy and app
	// session are still checked on every request.
	downloadAuthTTL = 30 * time.Second
	// downloadAuthEntries bounds the per-server cache. Continuation requests
	// that miss simply re-run the live checks.
	downloadAuthEntries     = 4096
	downloadVisibilityBatch = 50
)

type downloadAuthKey struct {
	sessionID string
	trackID   string
	sourceID  string
	validator string
}

type downloadAuthCache struct {
	mu      sync.Mutex
	entries map[downloadAuthKey]time.Time
}

func (c *downloadAuthCache) allow(key downloadAuthKey, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	expires, ok := c.entries[key]
	if !ok {
		return false
	}
	if !now.Before(expires) {
		delete(c.entries, key)
		return false
	}
	return true
}

func (c *downloadAuthCache) remember(key downloadAuthKey, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[downloadAuthKey]time.Time)
	}
	for existing, expires := range c.entries {
		if !now.Before(expires) {
			delete(c.entries, existing)
		}
	}
	if len(c.entries) >= downloadAuthEntries {
		// Clearing beats an unbounded map. Missing entries only cost the
		// caller the live checks it would have made before this cache.
		clear(c.entries)
	}
	c.entries[key] = now.Add(downloadAuthTTL)
}

// forget drops every cached item check for one app session. Logout and
// revocation call it so a deleted session cannot leave reusable entries.
func (c *downloadAuthCache) forget(sessionID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if key.sessionID == sessionID {
			delete(c.entries, key)
		}
	}
}

type downloadArt struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	URL     string `json:"url"`
}

type downloadAlbumTrack struct {
	TrackID     string     `json:"trackId"`
	RenditionID string     `json:"renditionId"`
	Disc        int        `json:"disc"`
	No          int        `json:"no"`
	Title       string     `json:"title"`
	Artist      *artistRef `json:"artist"`
	DurationMs  int64      `json:"durationMs"`
	Bytes       int64      `json:"bytes"`
	SHA256      string     `json:"sha256"`
	ETag        string     `json:"etag"`
	ContentType string     `json:"contentType"`
	URL         string     `json:"url"`
}

type downloadMissing struct {
	TrackID    string `json:"trackId"`
	Disc       int    `json:"disc"`
	No         int    `json:"no"`
	Title      string `json:"title"`
	DurationMs int64  `json:"durationMs"`
	Reason     string `json:"reason"`
}

type downloadTrackManifest struct {
	State       string       `json:"state"`
	TrackID     string       `json:"trackId"`
	RenditionID string       `json:"renditionId"`
	Title       string       `json:"title"`
	Artist      *artistRef   `json:"artist"`
	AlbumID     string       `json:"albumId"`
	Disc        int          `json:"disc"`
	No          int          `json:"no"`
	DurationMs  int64        `json:"durationMs"`
	Art         *downloadArt `json:"art"`
	Bytes       int64        `json:"bytes"`
	SHA256      string       `json:"sha256"`
	ETag        string       `json:"etag"`
	ContentType string       `json:"contentType"`
	URL         string       `json:"url"`
}

type downloadAlbumManifest struct {
	State   string               `json:"state"`
	AlbumID string               `json:"albumId"`
	Title   string               `json:"title"`
	Artist  *artistRef           `json:"artist"`
	Year    int                  `json:"year"`
	Art     *downloadArt         `json:"art"`
	Tracks  []downloadAlbumTrack `json:"tracks"`
	Missing []downloadMissing    `json:"missing"`
}

type downloadTrackPreparing struct {
	State        string `json:"state"`
	TrackID      string `json:"trackId"`
	RetryAfterMs int    `json:"retryAfterMs"`
}

type downloadAlbumPreparing struct {
	State        string `json:"state"`
	AlbumID      string `json:"albumId"`
	RetryAfterMs int    `json:"retryAfterMs"`
}

func (s *Server) downloadTrack(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	if !sameSiteDownloadRequest(w, r) {
		return
	}
	if !s.requireDownloadPolicy(w, r, auth) {
		return
	}
	projection, _, ok := s.getLibraryProjection(w, r, auth)
	if !ok {
		return
	}
	track := projection.Tracks[r.PathValue("trackID")]
	if track == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	selection, ok := selectDownloadSource(track, downloadFormats(r))
	if !ok {
		writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media", "This format can't be downloaded here.", 0, "")
		return
	}
	artifact, state, err := s.downloads.Ensure(r.Context(), s.downloadInput(auth, track, selection))
	if err != nil {
		s.handleDownloadError(w, err)
		return
	}
	if state != download.Ready {
		writeJSON(w, http.StatusAccepted, downloadTrackPreparing{
			State: "preparing", TrackID: track.ID, RetryAfterMs: 1500,
		})
		return
	}
	// A cached catalog entry can outlive a live hide or removal. Bytes are
	// already gated by the file route; the metadata must not describe an item
	// this account can no longer see.
	if !s.requireUpstreamItem(w, r, auth, track.SourceID) {
		return
	}
	writeJSON(w, http.StatusOK, downloadTrackManifest{
		State: "ready", TrackID: track.ID, RenditionID: artifact.ID,
		Title: track.Title, Artist: s.artistRef(track.ArtistID, track.ArtistName),
		AlbumID: track.AlbumID, Disc: track.Disc, No: track.No, DurationMs: track.DurationMs,
		Art: s.albumDownloadArt(projection, track.AlbumID), Bytes: artifact.Bytes,
		SHA256: artifact.SHA256, ETag: artifact.ETag, ContentType: artifact.ContentType,
		URL: downloadURL(artifact.ID),
	})
}

func (s *Server) downloadAlbum(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	if !sameSiteDownloadRequest(w, r) {
		return
	}
	if !s.requireDownloadPolicy(w, r, auth) {
		return
	}
	projection, _, ok := s.getLibraryProjection(w, r, auth)
	if !ok {
		return
	}
	album := projection.Albums[r.PathValue("albumID")]
	if album == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	tracks := append([]*catalog.Track(nil), projection.TracksByAlbum[album.ID]...)
	sort.SliceStable(tracks, func(i, j int) bool {
		if tracks[i].Disc != tracks[j].Disc {
			return tracks[i].Disc < tracks[j].Disc
		}
		if tracks[i].No != tracks[j].No {
			return tracks[i].No < tracks[j].No
		}
		if tracks[i].Title != tracks[j].Title {
			return tracks[i].Title < tracks[j].Title
		}
		return tracks[i].ID < tracks[j].ID
	})
	ready := make([]downloadAlbumTrack, 0, len(tracks))
	readyTracks := make([]*catalog.Track, 0, len(tracks))
	unavailable := make(map[string]downloadMissing)
	hidden := make(map[string]bool)
	preparing := false
	formats := downloadFormats(r)
	for _, track := range tracks {
		selection, ok := selectDownloadSource(track, formats)
		if !ok {
			unavailable[track.ID] = downloadMissing{
				TrackID: track.ID, Disc: track.Disc, No: track.No, Title: track.Title,
				DurationMs: track.DurationMs, Reason: "unavailable",
			}
			continue
		}
		artifact, state, err := s.downloads.Ensure(r.Context(), s.downloadInput(auth, track, selection))
		if err != nil {
			s.handleDownloadError(w, err)
			return
		}
		if state != download.Ready {
			preparing = true
			continue
		}
		ready = append(ready, downloadAlbumTrack{
			TrackID: track.ID, RenditionID: artifact.ID, Disc: track.Disc, No: track.No,
			Title: track.Title, Artist: s.artistRef(track.ArtistID, track.ArtistName),
			DurationMs: track.DurationMs, Bytes: artifact.Bytes, SHA256: artifact.SHA256,
			ETag: artifact.ETag, ContentType: artifact.ContentType, URL: downloadURL(artifact.ID),
		})
		readyTracks = append(readyTracks, track)
	}
	if preparing {
		writeJSON(w, http.StatusAccepted, downloadAlbumPreparing{
			State: "preparing", AlbumID: album.ID, RetryAfterMs: 1500,
		})
		return
	}
	// A Ready rendition is metadata plus a file URL. Recheck the live album
	// and track visibility once for the whole manifest: the cached projection
	// may be stale, and a hidden track must become a disabled missing row
	// rather than a downloadable entry. The file route independently blocks
	// the bytes.
	ids := make([]string, 0, len(readyTracks)+1)
	ids = append(ids, album.SourceID)
	seenIDs := map[string]bool{album.SourceID: true}
	for _, track := range readyTracks {
		if track.SourceID != "" && !seenIDs[track.SourceID] {
			seenIDs[track.SourceID] = true
			ids = append(ids, track.SourceID)
		}
	}
	visible, err := s.liveVisibleItems(r.Context(), auth, projection, ids)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	if visible[album.SourceID].Type != "MusicAlbum" {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	kept := ready[:0]
	for index, row := range ready {
		if visible[readyTracks[index].SourceID].Type == "Audio" {
			kept = append(kept, row)
			continue
		}
		hidden[readyTracks[index].ID] = true
	}
	ready = kept
	missing := make([]downloadMissing, 0, len(unavailable)+len(hidden))
	for _, track := range tracks {
		if row, ok := unavailable[track.ID]; ok {
			missing = append(missing, row)
			continue
		}
		if hidden[track.ID] {
			missing = append(missing, downloadMissing{
				TrackID: track.ID, Disc: track.Disc, No: track.No, Title: track.Title,
				DurationMs: track.DurationMs, Reason: "unavailable",
			})
		}
	}
	state := "complete"
	if len(missing) > 0 {
		state = "partial"
	}
	writeJSON(w, http.StatusOK, downloadAlbumManifest{
		State: state, AlbumID: album.ID, Title: album.Title,
		Artist: s.artistRef(album.ArtistID, album.ArtistName), Year: album.Year,
		Art: s.albumDownloadArt(projection, album.ID), Tracks: ready, Missing: missing,
	})
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	if !s.requireDownloadPolicy(w, r, auth) {
		return
	}
	artifact, err := s.downloads.Get(r.Context(), r.PathValue("renditionID"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read the download.", 0, "")
		return
	}
	// The first part of a transfer and every manifest request revalidate the
	// library and item live. Later Range parts reuse that for a short window so
	// one file does not repeat /UserViews and /Items per part. The account
	// policy and app session remain live on every request.
	authKey := downloadAuthKey{
		sessionID: auth.Session.ID, trackID: artifact.TrackID,
		sourceID: artifact.SourceID, validator: artifact.SourceValidator,
	}
	cached := downloadRangeContinuation(r) && s.downloadAuth.allow(authKey, s.now())
	var projection *catalog.Projection
	if cached {
		projection, _, err = s.projections.GetCached(s.catalogUser(auth))
		if err != nil {
			cached = false
		}
	}
	if !cached {
		var ok bool
		projection, _, ok = s.getLibraryProjection(w, r, auth)
		if !ok {
			return
		}
	}
	track := projection.Tracks[artifact.TrackID]
	if track == nil || !download.IsDownloadProfile(artifact.Profile) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	switch artifact.State {
	case download.Preparing:
		writeAPIError(w, http.StatusConflict, "rendition_preparing", "Preparing this download.", 1, "")
		return
	case download.Failed:
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	source, ok := download.FindSource(track, artifact.SourceID)
	if !ok || artifact.SourceValidator != download.SourceValidator(track, source) {
		writeAPIError(w, http.StatusGone, "track_unavailable", "This download is no longer current.", 0, "")
		return
	}
	if !cached {
		if !s.requireUpstreamItem(w, r, auth, track.SourceID) {
			return
		}
		s.downloadAuth.remember(authKey, s.now())
	}
	file, err := s.downloads.Open(artifact)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != artifact.Bytes || artifact.Bytes <= 0 {
		writeAPIError(w, http.StatusGone, "track_unavailable", "This download is no longer current.", 0, "")
		return
	}
	serveDownloadFile(w, r, file, artifact.Bytes, artifact.ETag, artifact.SHA256, artifact.ContentType)
}

// requireDownloadPolicy rechecks the live Jellyfin account policy before any
// manifest or byte is served. Downloads are a separate permission from
// playback, and an administrator can revoke it, disable the account, or move
// the account off the local network while this app session is still open.
func (s *Server) requireDownloadPolicy(w http.ResponseWriter, r *http.Request, auth *sessionAuth) bool {
	me, err := s.jellyfin.Me(r.Context(), auth.Session.Token, auth.Session.DeviceID)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return false
	}
	if me.Policy.IsDisabled || !me.Policy.EnableMediaPlayback ||
		!me.Policy.AllowsContentDownloading() ||
		(!s.clientIsLocal(r) && !me.Policy.AllowsRemoteAccess()) {
		writeAPIError(w, http.StatusForbidden, "item_forbidden", "Not available to this account.", 0, "")
		return false
	}
	return true
}

type downloadSource struct {
	source    catalog.MediaSource
	converted bool
}

// allowsToken reports whether the request declared one playback-format token.
func (f playbackFormats) allowsToken(token string) bool {
	if f.legacy {
		// Legacy direct-play is MP3/AAC; an MP3 artifact is also the
		// compatibility fallback this server can always request.
		return token == "mp3"
	}
	return f.allowed[token]
}

// downloadFormats reads the browser's declared playback formats. The query is
// repeated (or comma-separated) so a manifest request stays a cache-safe GET.
// No parameter keeps the legacy MP3/AAC behavior for older clients; an
// explicit empty value declares that the device can play no direct format.
func downloadFormats(r *http.Request) playbackFormats {
	values, present := r.URL.Query()["audioFormats"]
	if !present {
		return newPlaybackFormats(nil)
	}
	tokens := make([]string, 0, len(values))
	for _, value := range values {
		for _, token := range strings.Split(value, ",") {
			tokens = append(tokens, strings.TrimSpace(token))
		}
	}
	return newPlaybackFormats(tokens)
}

// selectDownloadSource prefers a byte-for-byte original the browser can play
// offline. When no source is both direct-playable and browser-compatible it
// falls back to one Jellyfin-encoded MP3 rendition. A source that Jellyfin
// cannot transcode stays unavailable rather than failing after enqueueing.
func selectDownloadSource(track *catalog.Track, formats playbackFormats) (downloadSource, bool) {
	if track == nil {
		return downloadSource{}, false
	}
	for _, source := range track.MediaSources {
		if source.SourceID == "" || !source.SupportsDirectPlay {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(source.ContentType), "audio/") {
			continue
		}
		if formats.allows(source) || (formats.legacy && catalog.DirectPlayable(source)) {
			return downloadSource{source: source}, true
		}
	}
	// A request without audioFormats keeps the older MP3/AAC-only prototype
	// contract; it never starts an encoder for a format it did not declare.
	if formats.legacy {
		return downloadSource{}, false
	}
	if formats.allowsToken("mp3") {
		for _, source := range track.MediaSources {
			if source.SourceID == "" || !source.SupportsTranscoding {
				continue
			}
			return downloadSource{source: source, converted: true}, true
		}
	}
	return downloadSource{}, false
}

func (s *Server) downloadInput(auth *sessionAuth, track *catalog.Track, selection downloadSource) download.Input {
	contentType := selection.source.ContentType
	if selection.converted {
		contentType = "audio/mpeg"
	}
	return download.Input{
		Converted: selection.converted,
		TrackID:   track.ID, UpstreamTrackID: track.SourceID,
		SourceID: selection.source.SourceID, SourceValidator: download.SourceValidator(track, selection.source),
		ContentType: contentType, Token: auth.Session.Token,
		DeviceID: auth.Session.DeviceID, UserID: auth.Session.UserID,
	}
}

func (s *Server) artistRef(id, name string) *artistRef {
	if id == "" && name == "" {
		return nil
	}
	return &artistRef{ID: id, Name: name}
}

func (s *Server) albumDownloadArt(p *catalog.Projection, albumID string) *downloadArt {
	album := p.Albums[albumID]
	if album == nil || album.ArtTag == "" {
		return nil
	}
	artURL := s.artURL(album.ID, 640, album.ArtTag)
	if artURL == nil {
		return nil
	}
	return &downloadArt{ID: album.ID, Version: album.ArtTag, URL: *artURL}
}

func downloadURL(id string) string {
	return "/api/v1/downloads/renditions/" + id + "/file"
}

// sameSiteDownloadRequest rejects a manifest request a browser reports as
// cross-site. These GETs start server-side preparation work, so a cross-site
// top-level navigation must not be able to enqueue jobs with a SameSite=Lax
// session cookie. Browsers that send no Sec-Fetch-Site header (older clients,
// tools, tests) keep the previous behavior. The frontend fetches manifests
// same-origin through the API and its service worker passes /api/ through, so
// same-origin remains unaffected.
func sameSiteDownloadRequest(w http.ResponseWriter, r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "", "same-origin", "same-site", "none":
		return true
	default:
		writeAPIError(w, http.StatusForbidden, "forbidden", "Request origin is not allowed.", 0, "")
		return false
	}
}

// downloadRangeContinuation reports whether this request is a later part of a
// transfer rather than the first request for a rendition. Only a non-zero
// range start is treated as a continuation; the first part and every manifest
// request stay strict.
func downloadRangeContinuation(r *http.Request) bool {
	start, _, ok := parseByteRange(strings.TrimSpace(r.Header.Get("Range")), math.MaxInt64)
	return ok && start > 0
}

// liveVisibleItems rechecks a bounded set of upstream items in one pass. The
// parent library scopes membership as well as visibility.
func (s *Server) liveVisibleItems(ctx context.Context, auth *sessionAuth, projection *catalog.Projection,
	ids []string) (map[string]jellyfin.BaseItem, error) {
	visible := make(map[string]jellyfin.BaseItem, len(ids))
	for start := 0; start < len(ids); start += downloadVisibilityBatch {
		end := min(start+downloadVisibilityBatch, len(ids))
		chunk := ids[start:end]
		page, err := s.jellyfin.Items(ctx, auth.Session.Token, auth.Session.DeviceID, jellyfin.ItemsParams{
			UserID: auth.Session.UserID, ParentID: projection.Library.SourceID, Recursive: true,
			IncludeItemTypes: "MusicAlbum,Audio", Limit: len(chunk), ItemIDs: chunk,
		})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			visible[item.ID] = item
		}
	}
	return visible, nil
}

// requireUpstreamItem keeps a stale durable catalog from serving bytes for an
// item that was hidden or removed after the last scan. Cached downloads have
// no other Jellyfin request in their byte path.
func (s *Server) requireUpstreamItem(w http.ResponseWriter, r *http.Request, auth *sessionAuth, sourceID string) bool {
	if sourceID == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return false
	}
	item, err := s.jellyfin.Item(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, sourceID)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return false
	}
	if item.Type != "Audio" {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return false
	}
	return true
}

func (s *Server) handleDownloadError(w http.ResponseWriter, err error) {
	if errors.Is(err, download.ErrExhausted) {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "Could not prepare this download.", 2, "")
		return
	}
	if errors.Is(err, download.ErrClosed) {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "The service is shutting down.", 1, "")
		return
	}
	writeAPIError(w, http.StatusInternalServerError, "internal", "Could not prepare this download.", 0, "")
}

func serveDownloadFile(w http.ResponseWriter, r *http.Request, file *os.File, total int64, etag, sha256, contentType string) {
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("X-Music-SHA256", sha256)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	ifRange := strings.TrimSpace(r.Header.Get("If-Range"))
	if ifRange != "" && ifRange != etag {
		rangeHeader = ""
	}
	if rangeHeader == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = file.Seek(0, io.SeekStart)
			_, _ = io.CopyN(w, file, total)
		}
		return
	}
	start, end, ok := parseByteRange(rangeHeader, total)
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	length := end - start + 1
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	if r.Method != http.MethodHead {
		_, _ = file.Seek(start, io.SeekStart)
		_, _ = io.CopyN(w, file, length)
	}
}

func parseByteRange(header string, total int64) (int64, int64, bool) {
	if !strings.HasPrefix(header, "bytes=") || total <= 0 {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(header, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	startRaw, endRaw, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, false
	}
	startRaw, endRaw = strings.TrimSpace(startRaw), strings.TrimSpace(endRaw)
	if startRaw == "" {
		suffix, err := strconv.ParseInt(endRaw, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		if suffix > total {
			suffix = total
		}
		return total - suffix, total - 1, true
	}
	start, err := strconv.ParseInt(startRaw, 10, 64)
	if err != nil || start < 0 || start >= total {
		return 0, 0, false
	}
	end := total - 1
	if endRaw != "" {
		end, err = strconv.ParseInt(endRaw, 10, 64)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= total {
			end = total - 1
		}
	}
	return start, end, true
}
