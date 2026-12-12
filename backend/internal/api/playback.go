package api

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	playbackStreamID          = "stream-mp3"
	maxPlaybackPositionMs     = int64(1<<63-1) / 10_000
	playbackStreamBufferBytes = 64 << 10
	transcodeTailMs           = int64(5_000)
	progressiveWriteTimeout   = 20 * time.Second
	progressiveIdleTimeout    = 30 * time.Second
	playbackCleanupTimeout    = 2 * time.Second
)

// directWriteTimeout is a variable only so the stalled-reader test can shorten
// it. Production always uses the same bound as a progressive response.
var directWriteTimeout = progressiveWriteTimeout

type playbackStartBody struct {
	TrackID          string   `json:"trackId"`
	PositionMs       int64    `json:"positionMs"`
	RequestID        string   `json:"requestId"`
	AudioFormats     []string `json:"audioFormats"`
	PreferCompatible bool     `json:"preferCompatible"`
}

// Wire contract for the optional native-format negotiation:
//   - audioFormats omitted: legacy MP3/AAC direct-play behavior.
//   - audioFormats []: no native formats; use progressive MP3.
//   - known tokens: mp3, aac-adts, aac-mp4, alac-mp4, flac, opus-ogg,
//     vorbis-ogg, opus-webm, pcm-wav. Unknown tokens are ignored safely.
//   - preferCompatible true: force the progressive MP3 fallback.
// A direct response has rangeSupported=true. A progressive response has
// rangeSupported=false and timebase.basePositionMs as the absolute stream
// offset; seeking/reconnect must start a new playback session.

type timebaseDTO struct {
	ID             string    `json:"id"`
	StartedAt      time.Time `json:"startedAt"`
	BasePositionMs int64     `json:"basePositionMs"`
}

type playbackStartResponse struct {
	TrackID        string      `json:"trackId"`
	PlaySessionID  string      `json:"playSessionId"`
	MediaSourceID  string      `json:"mediaSourceId"`
	StreamURL      string      `json:"streamUrl"`
	DurationMs     int64       `json:"durationMs"`
	PlayMethod     string      `json:"playMethod"`
	RangeSupported bool        `json:"rangeSupported"`
	ServerTimeMs   int64       `json:"serverTimeMs"`
	Timebase       timebaseDTO `json:"timebase"`
	Replaced       bool        `json:"replaced"`
}

type progressBody struct {
	PlaySessionID string `json:"playSessionId"`
	Sequence      int64  `json:"sequence"`
	PositionMs    int64  `json:"positionMs"`
	IsPaused      bool   `json:"isPaused"`
}

type stopBody struct {
	PlaySessionID string `json:"playSessionId"`
	Sequence      int64  `json:"sequence"`
	PositionMs    int64  `json:"positionMs"`
	Completed     bool   `json:"completed"`
}

// These are the only direct-play tokens accepted on /playback/start. Each one
// maps to a verified container/codec pair, not merely a browser MIME claim.
var knownPlaybackFormats = map[string]bool{
	"mp3":        true,
	"aac-adts":   true,
	"aac-mp4":    true,
	"alac-mp4":   true,
	"flac":       true,
	"opus-ogg":   true,
	"vorbis-ogg": true,
	"opus-webm":  true,
	"pcm-wav":    true,
}

type playbackFormats struct {
	legacy  bool
	allowed map[string]bool
}

// newPlaybackFormats distinguishes an omitted list (legacy MP3/AAC behavior)
// from an explicit empty list (no direct formats). Unknown tokens are ignored
// safely, so an older server cannot misinterpret a newer capability claim.
func newPlaybackFormats(tokens []string) playbackFormats {
	if tokens == nil {
		return playbackFormats{legacy: true}
	}
	allowed := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		token = strings.ToLower(strings.TrimSpace(token))
		if knownPlaybackFormats[token] {
			allowed[token] = true
		}
	}
	return playbackFormats{allowed: allowed}
}

func (f playbackFormats) allows(source catalog.MediaSource) bool {
	if f.legacy {
		return catalog.DirectPlayable(source)
	}
	if len(f.allowed) == 0 || !strings.HasPrefix(strings.ToLower(source.ContentType), "audio/") {
		return false
	}
	codec := strings.ToLower(strings.TrimSpace(source.Codec))
	switch {
	case f.allowed["mp3"] && catalog.ContainerMatches(source.Container, "mp3") && codec == "mp3":
		return true
	case f.allowed["aac-adts"] && catalog.ContainerMatches(source.Container, "aac", "adts") && codec == "aac":
		return true
	case f.allowed["aac-mp4"] && catalog.ContainerMatches(source.Container,
		"m4a", "m4b", "mp4", "mov", "3gp", "3g2", "mj2") && codec == "aac":
		return true
	case f.allowed["alac-mp4"] && catalog.ContainerMatches(source.Container,
		"m4a", "m4b", "mp4", "mov", "3gp", "3g2", "mj2") && codec == "alac":
		return true
	case f.allowed["flac"] && catalog.ContainerMatches(source.Container, "flac") && codec == "flac":
		return true
	case f.allowed["opus-ogg"] && catalog.ContainerMatches(source.Container, "ogg", "oga", "opus") && codec == "opus":
		return true
	case f.allowed["vorbis-ogg"] && catalog.ContainerMatches(source.Container, "ogg", "oga", "vorbis") && codec == "vorbis":
		return true
	case f.allowed["opus-webm"] && catalog.ContainerMatches(source.Container, "webm") && codec == "opus":
		return true
	case f.allowed["pcm-wav"] && catalog.ContainerMatches(source.Container, "wav", "wave", "pcm") && strings.HasPrefix(codec, "pcm"):
		return true
	}
	return false
}

func (f playbackFormats) directPlayFormats() []jellyfin.DirectPlayFormat {
	if f.legacy {
		return nil
	}
	out := make([]jellyfin.DirectPlayFormat, 0, 24)
	add := func(container, codec string) {
		out = append(out, jellyfin.DirectPlayFormat{Container: container, Codec: codec})
	}
	addFamily := func(codec string) {
		for _, container := range []string{"m4a", "m4b", "mp4", "mov", "3gp", "3g2", "mj2"} {
			add(container, codec)
		}
	}
	if f.allowed["mp3"] {
		add("mp3", "mp3")
	}
	if f.allowed["aac-adts"] {
		add("aac", "aac")
		add("adts", "aac")
	}
	if f.allowed["aac-mp4"] {
		addFamily("aac")
	}
	if f.allowed["alac-mp4"] {
		addFamily("alac")
	}
	if f.allowed["flac"] {
		add("flac", "flac")
	}
	if f.allowed["opus-ogg"] {
		add("ogg", "opus")
		add("oga", "opus")
		add("opus", "opus")
	}
	if f.allowed["vorbis-ogg"] {
		add("ogg", "vorbis")
		add("oga", "vorbis")
		add("vorbis", "vorbis")
	}
	if f.allowed["opus-webm"] {
		add("webm", "opus")
	}
	if f.allowed["pcm-wav"] {
		for _, codec := range []string{"pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_f32le", "pcm_u8"} {
			add("wav", codec)
			add("wave", codec)
		}
	}
	return out
}

// playbackSelectionKey is stored in the opaque timebase ID so an idempotent
// retry can distinguish the same negotiated path from a changed request that
// now wants native playback. Older sessions without a key fall back to the
// previous compatibility checks.
func playbackSelectionKey(formats playbackFormats, preferCompatible bool) string {
	if preferCompatible {
		return "compatible"
	}
	if formats.legacy {
		return "legacy"
	}
	if len(formats.allowed) == 0 {
		return "none"
	}
	tokens := make([]string, 0, len(formats.allowed))
	for token := range formats.allowed {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	return strings.Join(tokens, ",")
}

func playbackStoredSelection(timebaseID string) (string, bool) {
	if !strings.HasPrefix(timebaseID, "tb_") {
		return "", false
	}
	index := strings.Index(timebaseID, ".")
	if index < 0 || index == len(timebaseID)-1 {
		return "", false
	}
	return timebaseID[index+1:], true
}

func playbackTicks(positionMs int64) int64 {
	if positionMs <= 0 {
		return 0
	}
	if positionMs > maxPlaybackPositionMs {
		positionMs = maxPlaybackPositionMs
	}
	return positionMs * 10_000
}

// effectiveProgressivePosition mirrors Jellyfin's near-end transcode clamp.
// Universal MP3 starts at least five seconds before runtime, so the reported
// timebase and startTimeTicks must describe that effective stream offset.
func effectiveProgressivePosition(durationMs, positionMs int64) int64 {
	if durationMs <= 0 || positionMs <= 0 {
		return positionMs
	}
	limit := durationMs - transcodeTailMs
	if limit < 0 {
		limit = 0
	}
	if positionMs > limit {
		return limit
	}
	return positionMs
}

func (s *Server) playbackStart(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getFreshProjection(w, r, auth)
	if !ok {
		return
	}
	var body playbackStartBody
	if !readJSON(w, r, &body) {
		return
	}
	if !catalog.ValidID(body.TrackID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid track.", 0, "trackId")
		return
	}
	if body.PositionMs < 0 || body.PositionMs > maxPlaybackPositionMs {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Position is out of range.", 0, "positionMs")
		return
	}
	if len(body.RequestID) > 128 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Request ID is too long.", 0, "requestId")
		return
	}
	track := projection.Tracks[body.TrackID]
	if track == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	position := body.PositionMs
	if position > track.DurationMs {
		position = track.DurationMs
	}
	formats := newPlaybackFormats(body.AudioFormats)
	selectionKey := playbackSelectionKey(formats, body.PreferCompatible)

	release, ok := s.lockPlaybackCommand(w, r, auth)
	if !ok {
		return
	}
	defer release()
	active, err := s.store.ActivePlaySession(r.Context(), auth.Session.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not check active playback.", 0, "")
		return
	}
	requestPosition := position
	if active != nil && playbackMethod(active.AppMediaSourceID) == "Transcode" {
		requestPosition = effectiveProgressivePosition(track.DurationMs, position)
	}
	if active != nil && body.RequestID != "" && active.RequestID == body.RequestID &&
		active.TrackID == track.ID && playbackMatchesRequest(track, active, formats, body.PreferCompatible, requestPosition, selectionKey) {
		writeJSON(w, http.StatusOK, s.playbackResponse(projection, active, false))
		return
	}

	info, err := s.jellyfin.PlaybackInfo(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, track.SourceID, formats.directPlayFormats())
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	source, direct := playbackSource(track, info, formats, body.PreferCompatible)
	if !direct && source.SourceID == "" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media", "Jellyfin couldn't play or convert this track.", 0, "")
		return
	}
	if !direct {
		position = effectiveProgressivePosition(track.DurationMs, position)
	}
	upstreamPlaySession := info.PlaySessionID

	playID := "ps_" + randomToken(18)
	timebaseID := "tb_" + randomToken(12) + "." + selectionKey
	now := s.now().UTC()
	session := store.PlayInput{
		ID:                    playID,
		AppSessionID:          auth.Session.ID,
		UserID:                auth.Session.UserID,
		TrackID:               track.ID,
		UpstreamTrackID:       track.SourceID,
		UpstreamMediaSourceID: source.SourceID,
		AppMediaSourceID:      source.ID,
		UpstreamPlaySessionID: upstreamPlaySession,
		TimebaseID:            timebaseID,
		RequestID:             body.RequestID,
		StartedAt:             now,
		BasePositionMs:        position,
	}
	old, err := s.store.SwapPlaySession(r.Context(), session)
	if errors.Is(err, store.ErrNotFound) {
		s.clearSessionCookie(w)
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to continue.", 0, "")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start playback.", 0, "")
		return
	}
	for _, previous := range old {
		s.cancelPlayStreams(previous.ID)
		_ = s.jellyfin.Stopped(r.Context(), auth.Session.Token, auth.Session.DeviceID, jellyfin.PlaybackReport{
			ItemID: previous.UpstreamTrackID, MediaSourceID: previous.UpstreamMediaSourceID,
			PlaySessionID: previous.UpstreamPlaySessionID, PositionTicks: previous.PositionMs * 10_000,
			PlayMethod: playbackMethod(previous.AppMediaSourceID), CanSeek: true,
		})
	}
	report := jellyfin.PlaybackReport{
		ItemID: track.SourceID, MediaSourceID: source.SourceID, PlaySessionID: upstreamPlaySession,
		PositionTicks: position * 10_000, PlayMethod: playbackMethod(source.ID), CanSeek: true,
	}
	if err := s.jellyfin.Playing(r.Context(), auth.Session.Token, auth.Session.DeviceID, report); err != nil {
		// A canceled browser request can fail the upstream report after the
		// row is committed. Retire it before another start can reuse it.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), playbackCleanupTimeout)
		_, _, _ = s.store.StopPlaySession(cleanup, auth.Session.UserID, auth.Session.ID, playID, 0, position, false, s.now())
		cancel()
		s.handleUpstreamError(w, auth, err)
		return
	}
	stored, err := s.store.GetPlaySession(r.Context(), playID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start playback.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.playbackResponse(projection, stored, len(old) > 0))
}

func (s *Server) lockPlaybackCommand(w http.ResponseWriter, r *http.Request, auth *sessionAuth) (func(), bool) {
	release, err := s.store.LockPlaybackCommands(r.Context(), auth.Session.ID)
	if err != nil {
		return nil, false
	}
	// The app session may have been revoked while this command was queued.
	if _, ok := s.getSessionAuth(w, r); !ok {
		release()
		return nil, false
	}
	return release, true
}

// playbackSource selects a fresh source from PlaybackInfo. Direct playback is
// restricted to a source that belongs to the visible track and matches one of
// the browser's declared safe formats (or the legacy MP3/AAC allowlist).
// Otherwise the first projected source Jellyfin can transcode is used for the
// immediate universal-MP3 fallback. No transcode URL is exposed.
func playbackSource(track *catalog.Track, info *jellyfin.PlaybackInfo, formats playbackFormats, preferCompatible bool) (catalog.MediaSource, bool) {
	if !preferCompatible {
		for _, projected := range track.MediaSources {
			for _, candidate := range info.MediaSources {
				if candidate.ID != projected.SourceID || !candidate.SupportsDirectPlay {
					continue
				}
				fresh := mediaSourceFromPlaybackInfo(candidate)
				fresh.ID = projected.ID
				if formats.allows(fresh) {
					return fresh, true
				}
			}
		}
	}
	for _, projected := range track.MediaSources {
		for _, candidate := range info.MediaSources {
			if candidate.ID != projected.SourceID || !candidate.SupportsTranscoding {
				continue
			}
			fresh := mediaSourceFromPlaybackInfo(candidate)
			fresh.ID = playbackStreamID
			return fresh, false
		}
	}
	return catalog.MediaSource{}, false
}

func playbackMatchesRequest(track *catalog.Track, session *store.PlaySession, formats playbackFormats, preferCompatible bool, position int64, selectionKey string) bool {
	if session.BasePositionMs != position {
		return false
	}
	if stored, ok := playbackStoredSelection(session.TimebaseID); ok && stored != selectionKey {
		return false
	}
	if preferCompatible {
		return playbackMethod(session.AppMediaSourceID) == "Transcode"
	}
	if playbackMethod(session.AppMediaSourceID) == "Transcode" || formats.legacy {
		return true
	}
	for _, source := range track.MediaSources {
		if source.ID == session.AppMediaSourceID {
			return formats.allows(source)
		}
	}
	return false
}

func mediaSourceFromPlaybackInfo(candidate jellyfin.MediaSource) catalog.MediaSource {
	source := catalog.MediaSource{
		SourceID:            candidate.ID,
		Container:           candidate.Container,
		Size:                candidate.Size,
		Bitrate:             candidate.Bitrate,
		SupportsDirectPlay:  candidate.SupportsDirectPlay,
		SupportsTranscoding: candidate.SupportsTranscoding,
		ETag:                candidate.ETag,
		TranscodingURL:      candidate.TranscodingURL,
	}
	for _, stream := range candidate.MediaStreams {
		if !strings.EqualFold(stream.Type, "Audio") {
			continue
		}
		source.Codec = stream.Codec
		if stream.Container != "" {
			source.Container = stream.Container
		}
		break
	}
	source.ContentType = catalog.ContentType(source.Container, source.Codec)
	return source
}

func playbackMethod(sourceID string) string {
	if sourceID == playbackStreamID || strings.HasPrefix(sourceID, "rnd_") {
		return "Transcode"
	}
	return "DirectPlay"
}

func (s *Server) playbackResponse(p *catalog.Projection, session *store.PlaySession, replaced bool) playbackStartResponse {
	duration := int64(0)
	if track := p.Tracks[session.TrackID]; track != nil {
		duration = track.DurationMs
	}
	return playbackStartResponse{
		TrackID:        session.TrackID,
		PlaySessionID:  session.ID,
		MediaSourceID:  session.AppMediaSourceID,
		StreamURL:      "/api/v1/tracks/" + session.TrackID + "/stream?ps=" + session.ID,
		DurationMs:     duration,
		PlayMethod:     playbackMethod(session.AppMediaSourceID),
		RangeSupported: playbackMethod(session.AppMediaSourceID) == "DirectPlay",
		ServerTimeMs:   s.now().UTC().UnixMilli(),
		Timebase:       timebaseDTO{ID: session.TimebaseID, StartedAt: session.StartedAt.UTC(), BasePositionMs: session.BasePositionMs},
		Replaced:       replaced,
	}
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	playID := strings.TrimSpace(r.URL.Query().Get("ps"))
	if playID == "" {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session is required.", 0, "")
		return
	}
	streamCtx, streamCancel := context.WithCancel(r.Context())
	streamID := s.registerStream(playID, auth.Session.ID, streamCancel)
	defer func() {
		streamCancel()
		s.unregisterStream(playID, streamID)
	}()
	// Register before rechecking the app session, so a concurrent revocation
	// either invalidates this check or sees this stream when it cancels.
	if _, ok := s.getSessionAuth(w, r); !ok {
		return
	}
	session, err := s.store.GetPlaySession(r.Context(), playID)
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session is required.", 0, "")
		return
	}
	if session.AppSessionID != auth.Session.ID || session.UserID != auth.Session.UserID {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
		return
	}
	if session.Replaced {
		writeAPIError(w, http.StatusConflict, "playback_replaced", "Playback was replaced.", 0, "")
		return
	}
	if session.Stopped {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback has stopped.", 0, "")
		return
	}
	if session.TrackID != r.PathValue("trackID") {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
		return
	}
	if !s.cachedTrackVisible(auth, session.TrackID) {
		writeAPIError(w, http.StatusGone, "track_unavailable", "This track is no longer available.", 0, "")
		return
	}
	transcode := playbackMethod(session.AppMediaSourceID) == "Transcode"
	sem := s.directSem
	if transcode {
		sem = s.progressiveSem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-streamCtx.Done():
		return
	default:
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Too many active streams.", 1, "")
		return
	}
	if transcode {
		s.streamProgressive(w, r, streamCtx, auth, session)
		return
	}
	upstream, err := s.jellyfin.Stream(streamCtx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID,
		session.UpstreamTrackID, session.UpstreamMediaSourceID, session.UpstreamPlaySessionID,
		r.Header.Get("Range"), r.Header.Get("If-Range"), r.Method == http.MethodHead)
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			writeAPIError(w, http.StatusGone, "track_unavailable", "This track is no longer available.", 0, "")
			return
		}
		s.handleUpstreamError(w, auth, err)
		return
	}
	defer upstream.Body.Close()
	if !writeDirectStreamHeaders(w, upstream) || r.Method == http.MethodHead {
		return
	}
	buffer := make([]byte, playbackStreamBufferBytes)
	copyDirectStream(w, upstream.Body, buffer)
}

// copyDirectStream forwards a direct upstream body with a rolling write
// deadline. A stalled client must not pin one of the few direct-stream slots;
// http.ResponseWriter implementations that do not support deadlines simply
// ignore the call, preserving the previous behavior.
func copyDirectStream(w http.ResponseWriter, src io.Reader, buffer []byte) {
	controller := http.NewResponseController(w)
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	for {
		n, err := src.Read(buffer)
		if n > 0 {
			_ = controller.SetWriteDeadline(time.Now().Add(directWriteTimeout))
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// writeDirectStreamHeaders forwards only the direct-audio response headers.
// It reports whether the response has an audio body to copy.
func writeDirectStreamHeaders(w http.ResponseWriter, upstream *http.Response) bool {
	if upstream.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		if contentRange := upstream.Header.Get("Content-Range"); contentRange != "" {
			w.Header().Set("Content-Range", contentRange)
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return false
	}
	contentType := upstream.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(contentType), "audio/") {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned unusable audio.", 0, "")
		return false
	}
	if strings.EqualFold(upstream.Header.Get("Accept-Ranges"), "none") {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server did not provide a direct stream.", 0, "")
		return false
	}
	for _, header := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if value := upstream.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	if w.Header().Get("Accept-Ranges") == "" {
		w.Header().Set("Accept-Ranges", "bytes")
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(upstream.StatusCode)
	return true
}

// cachedTrackVisible is a cheap visibility recheck for stream requests. It
// never waits for a catalog scan: when no projection is ready, the upstream
// stream remains the authority and Jellyfin still enforces item access. A
// ready or stale projection that omits the track means a stale play session
// must not keep serving bytes.
func (s *Server) cachedTrackVisible(auth *sessionAuth, trackID string) bool {
	projection, _, err := s.projections.GetCached(s.catalogUser(auth))
	if err != nil || projection == nil {
		return true
	}
	return projection.Tracks[trackID] != nil
}

// streamProgressive starts one immediate upstream MP3 transcode at the play
// session's absolute base position. Universal MP3 is not seekable, so this
// response deliberately has no byte-range contract: incoming Range/If-Range is
// ignored and the frontend must start a new play session to seek or reconnect.
func (s *Server) streamProgressive(w http.ResponseWriter, r *http.Request, parent context.Context, auth *sessionAuth, session *store.PlaySession) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if r.Method == http.MethodHead {
		// A probe must not create a Jellyfin encoding job. Revalidate the token
		// with /Users/Me and report the progressive contract from headers only.
		if _, err := s.jellyfin.Me(ctx, auth.Session.Token, auth.Session.DeviceID); err != nil {
			s.handleUpstreamError(w, auth, err)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		return
	}
	startTimeTicks := playbackTicks(session.BasePositionMs)
	upstream, err := s.jellyfin.UniversalMP3(ctx, auth.Session.Token, auth.Session.DeviceID,
		auth.Session.UserID, session.UpstreamTrackID, session.UpstreamMediaSourceID, startTimeTicks)
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			writeAPIError(w, http.StatusGone, "track_unavailable", "This track is no longer available.", 0, "")
			return
		}
		s.handleUpstreamError(w, auth, err)
		return
	}
	defer upstream.Body.Close()
	contentType, _, parseErr := mime.ParseMediaType(upstream.Header.Get("Content-Type"))
	if parseErr != nil || !isMP3ContentType(contentType) {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned unusable audio.", 0, "")
		return
	}
	controller := http.NewResponseController(w)
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	_ = controller.SetWriteDeadline(time.Now().Add(progressiveWriteTimeout))
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if length := upstream.Header.Get("Content-Length"); length != "" {
		w.Header().Set("Content-Length", length)
	}
	w.WriteHeader(http.StatusOK)
	idle := time.AfterFunc(progressiveIdleTimeout, cancel)
	defer idle.Stop()
	buffer := make([]byte, playbackStreamBufferBytes)
	copyProgressive(w, upstream.Body, buffer, idle, controller)
}

func copyProgressive(w http.ResponseWriter, src io.Reader, buffer []byte, idle *time.Timer, controller *http.ResponseController) {
	flusher, _ := w.(http.Flusher)
	for {
		n, err := src.Read(buffer)
		if n > 0 {
			idle.Reset(progressiveIdleTimeout)
			_ = controller.SetWriteDeadline(time.Now().Add(progressiveWriteTimeout))
			if _, writeErr := w.Write(buffer[:n]); writeErr != nil {
				return
			}
			idle.Reset(progressiveIdleTimeout)
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func isMP3ContentType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "audio/mpeg", "audio/mp3", "audio/x-mpeg":
		return true
	default:
		return false
	}
}

func (s *Server) playbackProgress(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body progressBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Sequence < 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid playback progress.", 0, "")
		return
	}
	if body.PositionMs < 0 || body.PositionMs > maxPlaybackPositionMs {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Position is out of range.", 0, "positionMs")
		return
	}
	release, ok := s.lockPlaybackCommand(w, r, auth)
	if !ok {
		return
	}
	defer release()
	// Cached only: a cold projection build must not hold the per-session
	// command lock. The position is clamped when the track is known.
	if projection, _, projectionErr := s.projections.GetCached(s.catalogUser(auth)); projectionErr == nil {
		if session, sessionErr := s.store.GetPlaySession(r.Context(), body.PlaySessionID); sessionErr == nil {
			if track := projection.Tracks[session.TrackID]; track != nil && track.DurationMs > 0 && body.PositionMs > track.DurationMs {
				body.PositionMs = track.DurationMs
			}
		}
	}
	result, session, err := s.store.AcceptProgress(r.Context(), auth.Session.UserID, auth.Session.ID, body.PlaySessionID, body.Sequence, body.PositionMs, body.IsPaused, s.now().UTC())
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
		return
	}
	switch result {
	case store.ProgressAccepted:
		if s.handleBestEffortUpstream(w, auth, s.recordProgress(r, auth, session, body.PositionMs, body.IsPaused)) {
			return
		}
		writeNoContent(w)
	case store.ProgressIdempotent:
		writeNoContent(w)
	case store.ProgressReplaced:
		writeAPIError(w, http.StatusConflict, "playback_replaced", "Playback was replaced.", 0, "")
	case store.ProgressConflict:
		writeAPIError(w, http.StatusConflict, "conflict", "Playback sequence is stale.", 0, "")
	default:
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
	}
}

func (s *Server) recordProgress(r *http.Request, auth *sessionAuth, session *store.PlaySession, position int64, paused bool) error {
	duration := int64(0)
	albumID := ""
	if projection, _, err := s.projections.GetCached(s.catalogUser(auth)); err == nil {
		if track := projection.Tracks[session.TrackID]; track != nil {
			duration = track.DurationMs
			albumID = track.AlbumID
			if position > duration {
				position = duration
			}
		}
	}
	if duration > 0 {
		_ = s.store.UpsertResume(r.Context(), auth.Session.UserID, session.TrackID, albumID, position, duration, s.now().UTC())
	}
	report := jellyfin.PlaybackReport{
		ItemID: session.UpstreamTrackID, MediaSourceID: session.UpstreamMediaSourceID,
		PlaySessionID: session.UpstreamPlaySessionID, PositionTicks: position * 10_000,
		IsPaused: paused, PlayMethod: playbackMethod(session.AppMediaSourceID), CanSeek: true,
	}
	return s.jellyfin.Progress(r.Context(), auth.Session.Token, auth.Session.DeviceID, report)
}

func (s *Server) playbackStop(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body stopBody
	if !readJSON(w, r, &body) {
		return
	}
	release, ok := s.lockPlaybackCommand(w, r, auth)
	if !ok {
		return
	}
	defer release()
	session, err := s.store.GetPlaySession(r.Context(), body.PlaySessionID)
	if err != nil || session.AppSessionID != auth.Session.ID || session.UserID != auth.Session.UserID {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
		return
	}
	if session.Replaced {
		writeNoContent(w)
		return
	}
	if session.Stopped {
		writeNoContent(w)
		return
	}
	if body.PositionMs < 0 || body.PositionMs > maxPlaybackPositionMs {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Position is out of range.", 0, "positionMs")
		return
	}
	position := body.PositionMs
	if body.Sequence > 0 && body.Sequence < session.Sequence {
		// The stop still ends the session, but its older checkpoint must not
		// undo progress already accepted for the same playback.
		position = session.PositionMs
	}
	var track *catalog.Track
	if projection, _, err := s.projections.GetCached(s.catalogUser(auth)); err == nil {
		track = projection.Tracks[session.TrackID]
	}
	duration := int64(0)
	if track != nil {
		duration = track.DurationMs
		if position > duration {
			position = duration
		}
	}
	completed := body.Completed && (duration == 0 || position >= duration-5000)
	result, final, err := s.store.StopPlaySession(r.Context(), auth.Session.UserID, auth.Session.ID, body.PlaySessionID, body.Sequence, position, completed, s.now().UTC())
	if err != nil {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
		return
	}
	switch result {
	case store.ProgressAccepted:
		s.cancelPlayStreams(session.ID)
		if completed || position <= 5000 {
			if resume, resumeErr := s.store.GetResume(r.Context(), auth.Session.UserID); resumeErr == nil && resume.TrackID == session.TrackID {
				_ = s.store.DeleteResume(r.Context(), auth.Session.UserID)
			}
		} else if duration > 0 {
			albumID := ""
			if track != nil {
				albumID = track.AlbumID
			}
			_ = s.store.UpsertResume(r.Context(), auth.Session.UserID, session.TrackID, albumID, position, duration, s.now().UTC())
		}
		if s.handleBestEffortUpstream(w, auth, s.jellyfin.Stopped(r.Context(), auth.Session.Token, auth.Session.DeviceID, jellyfin.PlaybackReport{
			ItemID: final.UpstreamTrackID, MediaSourceID: final.UpstreamMediaSourceID,
			PlaySessionID: final.UpstreamPlaySessionID, PositionTicks: position * 10_000,
			PlayMethod: playbackMethod(session.AppMediaSourceID), CanSeek: true,
		})) {
			return
		}
		writeNoContent(w)
	case store.ProgressReplaced, store.ProgressIdempotent:
		writeNoContent(w)
	default:
		writeAPIError(w, http.StatusForbidden, "forbidden", "Playback session does not match.", 0, "")
	}
}
