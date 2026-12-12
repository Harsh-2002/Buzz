package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

const (
	partyRangeProbe = "bytes=0-0"
	// Progressive room audio is bounded separately from direct room audio so
	// one expensive fallback cannot consume the seekable stream allowance.
	maxPartyProgressiveStreams   = 8
	maxPartyProgressivePerMember = 1
	// Negotiation (the /audio route and the pre-admission phase of /stream)
	// runs several upstream checks before a stream slot exists. Bound that
	// work separately so a member cannot flood concurrent negotiations or
	// leave admitted streams holding a work slot.
	maxPartyAudioWork          = 32
	maxPartyAudioWorkPerMember = 3
	// One member's repeated negotiation for the same entry and formats is
	// reused briefly. Plans are held per room, keyed by the requesting app
	// session, and invalidated by any room or membership change.
	partyNegotiationTTL      = 12 * time.Second
	partyNegotiationsPerRoom = 64
)

type partyAudioStream struct {
	sessionID   string
	cancel      context.CancelFunc
	progressive bool
	admitted    bool
}

// partyAudioWorkSlot counts one in-flight negotiation. It is separate from an
// admitted audio stream: the slot is released as soon as the stream is
// admitted, so long playback never consumes negotiation capacity.
type partyAudioWorkSlot struct {
	sessionID string
	held      bool
}

type partyNegotiationKey struct {
	sessionID string
	entryID   string
	formats   string
}

type partyNegotiationEntry struct {
	plan     partyAudioPlan
	revision uint64
	expires  time.Time
	stored   time.Time
}

// partyAudioPlan is the per-member result of room audio negotiation. Direct
// plans keep the original source and its byte-range contract; progressive
// plans are Jellyfin's single MP3 encoder starting at BasePositionMs.
type partyAudioPlan struct {
	Direct         bool
	Source         catalog.MediaSource
	ContentType    string
	DurationMs     int64
	BasePositionMs int64
}

type partyAudioNegotiation struct {
	EntryID        string `json:"entryId"`
	Mode           string `json:"mode"`
	ContentType    string `json:"contentType"`
	BasePositionMs int64  `json:"basePositionMs"`
	DurationMs     int64  `json:"durationMs"`
	StreamURL      string `json:"streamUrl"`
}

func (s *Server) partyAudio(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), auth.Session.ExpiresAt)
	defer cancel()
	stream := &partyAudioStream{sessionID: auth.Session.ID, cancel: cancel}
	room, entry, status := s.openPartyAudioSlot(r.PathValue("roomID"), r.PathValue("entryID"), stream)
	if room == nil {
		partyError(w, status)
		return
	}
	defer s.releasePartyAudio(room, stream)
	work := &partyAudioWorkSlot{sessionID: auth.Session.ID}
	if admitted, status := s.beginPartyAudioWork(room, work); !admitted {
		partyAudioWorkError(w, status)
		return
	}
	defer s.releasePartyAudioWork(work)
	formats, tokens, explicitFormats := partyAudioFormatsFromRequest(r)
	position, ok := partyAudioPositionFromRequest(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid audio position.", 0, "positionMs")
		return
	}

	check, stopCheck := context.WithTimeout(ctx, partyCheckTimeout)
	defer stopCheck()
	// Register first so concurrent logout or replacement can cancel every
	// phase of this request, including the upstream authorization check.
	sessionExists := s.partySessionExists(check, auth)
	if !partyAudioAlive(w, ctx) {
		return
	}
	if !sessionExists {
		partyError(w, http.StatusUnauthorized)
		return
	}
	err := s.checkPartyAuth(check, auth)
	if !partyAudioAlive(w, ctx) {
		return
	}
	if errors.Is(err, jellyfin.ErrForbidden) {
		s.parties.removeSession(auth.Session.ID)
	}
	if s.handleUpstreamError(w, auth, err) {
		return
	}
	tracks, err := s.partyVisibleTracks(check, auth, []partyEntry{entry})
	track := tracks[entry.trackID]
	if err == nil && track.dto == nil {
		// A live visibility denial overrides any cached negotiation for this
		// room. The cache is member-specific, but hiding the entry affects
		// every member.
		s.invalidatePartyAudioPlans(room)
	}
	if !partyAudioAlive(w, ctx) || !s.requirePartyTrack(w, auth, track, err) {
		return
	}
	stopCheck()
	key := partyNegotiationKeyFor(auth.Session.ID, entry.id, tokens, explicitFormats)
	plan, cached := s.cachedPartyAudioPlan(room, key)
	if !cached || !partyPlanSourceCurrent(track, plan) {
		resolve, stopResolve := context.WithTimeout(ctx, partyCheckTimeout)
		plan, err = s.resolvePartyAudio(resolve, auth, track, formats, position)
		stopResolve()
		if !partyAudioAlive(w, ctx) || s.handleUpstreamError(w, auth, err) {
			return
		}
		if plan.Source.SourceID == "" {
			partyUnsupportedMedia(w)
			return
		}
		s.storePartyAudioPlan(room, key, plan)
	}
	plan = partyAudioPlanAt(plan, position)
	if admitted, status := s.partyAdmitAudio(room, stream, !plan.Direct); !admitted {
		partyError(w, status)
		return
	}
	// Admission consumes the audio cap; the stream is no longer negotiation
	// work and must not hold one of the bounded work slots.
	s.releasePartyAudioWork(work)
	if plan.Direct {
		s.servePartyDirect(w, r, ctx, cancel, auth, track, plan, room, entry, stream)
		return
	}
	s.servePartyProgressive(w, r, ctx, cancel, auth, track, plan, room, entry, stream)
}

// partyAudioNegotiate resolves one member's playback mode without creating an
// encode or a stream slot. The client uses it to learn whether the source is
// directly seekable or must restart the progressive MP3 at an offset.
func (s *Server) partyAudioNegotiate(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	roomID, entryID := r.PathValue("roomID"), r.PathValue("entryID")
	room, entry, status := s.partyAudioTarget(roomID, entryID, auth.Session.ID)
	if room == nil {
		partyError(w, status)
		return
	}
	formats, tokens, explicitFormats := partyAudioFormatsFromRequest(r)
	position, ok := partyAudioPositionFromRequest(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid audio position.", 0, "positionMs")
		return
	}
	work := &partyAudioWorkSlot{sessionID: auth.Session.ID}
	if admitted, status := s.beginPartyAudioWork(room, work); !admitted {
		partyAudioWorkError(w, status)
		return
	}
	defer s.releasePartyAudioWork(work)
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.partySessionExists(ctx, auth) {
		partyError(w, http.StatusUnauthorized)
		return
	}
	err := s.checkPartyAuth(ctx, auth)
	if errors.Is(err, jellyfin.ErrForbidden) {
		s.parties.removeSession(auth.Session.ID)
	}
	if s.handleUpstreamError(w, auth, err) {
		return
	}
	key := partyNegotiationKeyFor(auth.Session.ID, entry.id, tokens, explicitFormats)
	plan, cached := s.cachedPartyAudioPlan(room, key)
	if !cached {
		tracks, err := s.partyVisibleTracks(ctx, auth, []partyEntry{entry})
		track := tracks[entry.trackID]
		if !s.requirePartyTrack(w, auth, track, err) {
			return
		}
		plan, err = s.resolvePartyAudio(ctx, auth, track, formats, position)
		if s.handleUpstreamError(w, auth, err) {
			return
		}
		if plan.Source.SourceID == "" {
			partyUnsupportedMedia(w)
			return
		}
		s.storePartyAudioPlan(room, key, plan)
	}
	if !s.partyAudioCurrent(room, auth.Session.ID, entryID) {
		partyError(w, http.StatusNotFound)
		return
	}
	plan = partyAudioPlanAt(plan, position)
	mode := "direct"
	base := int64(0)
	if !plan.Direct {
		mode = "progressive"
		base = plan.BasePositionMs
	}
	writeJSON(w, http.StatusOK, partyAudioNegotiation{
		EntryID: entryID, Mode: mode, ContentType: plan.ContentType,
		BasePositionMs: base, DurationMs: plan.DurationMs,
		StreamURL: partyAudioStreamURL(roomID, entryID, tokens, explicitFormats, base),
	})
}

// resolvePartyAudio uses the member's own Jellyfin session and declared audio
// formats. A direct source is accepted only after a tiny range request proves
// it is seekable audio. Otherwise Jellyfin's existing MP3 encoder is used at an
// absolute offset. No personal play session or report is created.
func (s *Server) resolvePartyAudio(ctx context.Context, auth *sessionAuth, track partyTrack,
	formats playbackFormats, positionMs int64) (partyAudioPlan, error) {
	if track.track == nil {
		return partyAudioPlan{}, nil
	}
	duration := track.durationMs
	if duration <= 0 {
		duration = track.track.DurationMs
	}
	position := positionMs
	if position < 0 {
		position = 0
	}
	if duration > 0 {
		position = min(position, duration)
	}
	info, err := s.jellyfin.PlaybackInfo(ctx, auth.Session.Token, auth.Session.DeviceID,
		auth.Session.UserID, track.track.SourceID, formats.directPlayFormats())
	if err != nil {
		return partyAudioPlan{}, err
	}
	direct, isDirect := playbackSource(track.track, info, formats, false)
	if isDirect && direct.SourceID != "" {
		probe, err := s.openPartyAudio(ctx, auth, track, direct.SourceID, partyRangeProbe, "", false)
		if err != nil {
			return partyAudioPlan{}, err
		}
		seekable := partyDirectProbe(probe)
		probe.Body.Close()
		if seekable {
			contentType := direct.ContentType
			if mediaType, _, err := mime.ParseMediaType(probe.Header.Get("Content-Type")); err == nil {
				contentType = mediaType
			}
			return partyAudioPlan{
				Direct: true, Source: direct, ContentType: contentType, DurationMs: duration,
			}, nil
		}
	}
	// The empty format list with preferCompatible asks playbackSource for the
	// member's first Jellyfin-transcodable source only. It never selects direct.
	transcode, _ := playbackSource(track.track, info, newPlaybackFormats([]string{}), true)
	if transcode.SourceID == "" {
		return partyAudioPlan{}, nil
	}
	return partyAudioPlan{
		Source: transcode, ContentType: "audio/mpeg", DurationMs: duration,
		BasePositionMs: effectiveProgressivePosition(duration, position),
	}, nil
}

func (s *Server) servePartyDirect(w http.ResponseWriter, r *http.Request, ctx context.Context, cancel context.CancelFunc,
	auth *sessionAuth, track partyTrack, plan partyAudioPlan, room *partyRoom, entry partyEntry, stream *partyAudioStream) {
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	ifRange := r.Header.Get("If-Range")
	_, _, validRange := parseByteRange(rangeHeader, math.MaxInt64)
	invalidRange := len(r.Header.Values("Range")) > 1 || (rangeHeader != "" && !validRange)
	if invalidRange {
		// Never forward malformed or multipart ranges. Drop If-Range as well:
		// a stale validator on a bad range must still produce 416, not a full
		// 200 that hides the invalid request.
		rangeHeader = partyRangeProbe
		ifRange = ""
	}
	upstream, err := s.openPartyAudio(ctx, auth, track, plan.Source.SourceID, rangeHeader, ifRange, r.Method == http.MethodHead)
	if upstream != nil {
		defer upstream.Body.Close()
	}
	if !partyAudioAlive(w, ctx) {
		return
	}
	if errors.Is(err, jellyfin.ErrNotFound) {
		partyError(w, http.StatusNotFound)
		return
	}
	if s.handleUpstreamError(w, auth, err) {
		return
	}
	if upstream.StatusCode != http.StatusRequestedRangeNotSatisfiable && !partyDirectResponse(upstream, rangeHeader) {
		partyUnsupportedMedia(w)
		return
	}
	switch upstream.StatusCode {
	case http.StatusPartialContent:
		total := partyRangeTotal(upstream, rangeHeader)
		if total == 0 {
			writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned an invalid audio range.", 0, "")
			return
		}
		if invalidRange {
			upstream.StatusCode = http.StatusRequestedRangeNotSatisfiable
			upstream.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		}
	case http.StatusOK:
		if invalidRange && upstream.ContentLength > 0 {
			// The client asked for an invalid range and the probe upstream
			// ignored Range, returning the full file. The documented answer is
			// still 416, not a misleading unsupported-media denial.
			upstream.StatusCode = http.StatusRequestedRangeNotSatisfiable
			upstream.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", upstream.ContentLength))
			break
		}
		if upstream.ContentLength <= 0 || (rangeHeader != "" && ifRange == "") ||
			!strings.EqualFold(upstream.Header.Get("Accept-Ranges"), "bytes") {
			partyUnsupportedMedia(w)
			return
		}
	}
	if !partyAudioAlive(w, ctx) {
		return
	}
	// The entry can be replaced or the member removed while the upstream
	// request is in flight. The slot's cancellation usually wins, but this
	// held-lock recheck closes the remaining race before response headers.
	if !s.partyAudioCurrent(room, stream.sessionID, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	w.Header().Set("X-Party-Playback-Mode", "direct")
	w.Header().Set("X-Party-Base-Position-Ms", "0")
	if !writeDirectStreamHeaders(w, upstream) || r.Method == http.MethodHead {
		return
	}
	stopWatch := s.watchPartyStream(ctx, cancel, auth, room, entry)
	defer stopWatch()
	copyPartyAudio(w, upstream.Body, ctx, nil)
}

func (s *Server) servePartyProgressive(w http.ResponseWriter, r *http.Request, ctx context.Context, cancel context.CancelFunc,
	auth *sessionAuth, track partyTrack, plan partyAudioPlan, room *partyRoom, entry partyEntry, stream *partyAudioStream) {
	if !s.partyAudioCurrent(room, stream.sessionID, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	if r.Method == http.MethodHead {
		// A probe must not create a Jellyfin encoding job. PlaybackInfo and
		// the app session already authorized this member; report the
		// progressive contract from headers only.
		if _, err := s.jellyfin.Me(ctx, auth.Session.Token, auth.Session.DeviceID); err != nil {
			s.handleUpstreamError(w, auth, err)
			return
		}
		writePartyProgressiveHeaders(w, plan.BasePositionMs)
		w.WriteHeader(http.StatusOK)
		return
	}
	if !partyAudioAlive(w, ctx) {
		return
	}
	// The entry can be replaced while the slot is being authorized. Do not
	// start an encoder for a stale entry.
	if !s.partyAudioCurrent(room, stream.sessionID, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	upstream, err := s.jellyfin.UniversalMP3(ctx, auth.Session.Token, auth.Session.DeviceID,
		auth.Session.UserID, track.track.SourceID, plan.Source.SourceID, playbackTicks(plan.BasePositionMs))
	if upstream != nil {
		defer upstream.Body.Close()
	}
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			partyError(w, http.StatusNotFound)
			return
		}
		s.handleUpstreamError(w, auth, err)
		return
	}
	contentType, _, parseErr := mime.ParseMediaType(upstream.Header.Get("Content-Type"))
	if parseErr != nil || !isMP3ContentType(contentType) {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned unusable audio.", 0, "")
		return
	}
	if !partyAudioAlive(w, ctx) {
		return
	}
	writePartyProgressiveHeaders(w, plan.BasePositionMs)
	if length := upstream.Header.Get("Content-Length"); length != "" {
		w.Header().Set("Content-Length", length)
	}
	w.WriteHeader(http.StatusOK)
	stopWatch := s.watchPartyStream(ctx, cancel, auth, room, entry)
	defer stopWatch()
	idle := time.AfterFunc(progressiveIdleTimeout, cancel)
	defer idle.Stop()
	copyPartyAudio(w, upstream.Body, ctx, idle)
}

// watchPartyStream keeps the current entry visible to this member and cancels
// the room stream on revocation or a live visibility denial. The returned stop
// function waits for the watcher to exit.
func (s *Server) watchPartyStream(ctx context.Context, cancel context.CancelFunc,
	auth *sessionAuth, room *partyRoom, entry partyEntry) func() {
	watch, stopWatch := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.watchPartyAudio(watch, cancel, auth, room, entry)
	}()
	return func() {
		stopWatch()
		<-done
	}
}

func writePartyProgressiveHeaders(w http.ResponseWriter, basePositionMs int64) {
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Party-Playback-Mode", "progressive")
	w.Header().Set("X-Party-Base-Position-Ms", strconv.FormatInt(basePositionMs, 10))
}

func (s *Server) partyAudioTarget(roomID, entryID, sessionID string) (*partyRoom, partyEntry, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	return s.partyAudioTargetLocked(roomID, entryID, sessionID)
}

func (s *Server) partyAudioTargetLocked(roomID, entryID, sessionID string) (*partyRoom, partyEntry, int) {
	room, status := s.partyAccess(roomID, sessionID, false, nil)
	if room == nil {
		return nil, partyEntry{}, status
	}
	if room.source != partySourceQueue || room.playback.EntryID == nil || *room.playback.EntryID != entryID {
		return nil, partyEntry{}, http.StatusNotFound
	}
	index := slices.IndexFunc(room.entries, func(entry partyEntry) bool { return entry.id == entryID })
	if index == -1 {
		return nil, partyEntry{}, http.StatusNotFound
	}
	return room, room.entries[index], http.StatusOK
}

func (s *Server) openPartyAudioSlot(roomID, entryID string, stream *partyAudioStream) (*partyRoom, partyEntry, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room, entry, status := s.partyAudioTargetLocked(roomID, entryID, stream.sessionID)
	if room == nil {
		return nil, partyEntry{}, status
	}
	if room.audio == nil {
		room.audio = make(map[*partyAudioStream]struct{})
	}
	room.audio[stream] = struct{}{}
	return room, entry, http.StatusOK
}

// partyAdmitAudio claims the direct or progressive allowance. The slot exists
// in room.audio before negotiation so room cancellation can reach it; only an
// admitted stream consumes a cap.
func (s *Server) partyAdmitAudio(room *partyRoom, stream *partyAudioStream, progressive bool) (bool, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room || room.source != partySourceQueue || room.memberBySession(stream.sessionID) == nil {
		return false, http.StatusNotFound
	}
	if stream.admitted {
		if stream.progressive == progressive {
			return true, http.StatusOK
		}
		p.releaseAudioCount(stream)
	}
	total, perMember, memberLimit, totalLimit := p.audioCount, p.countMemberAudio(stream.sessionID, false), maxPartyAudioPerMember, maxPartyAudioStreams
	if progressive {
		total, perMember, memberLimit, totalLimit = p.progressiveCount, p.countMemberAudio(stream.sessionID, true),
			maxPartyProgressivePerMember, maxPartyProgressiveStreams
	}
	if total >= totalLimit || perMember >= memberLimit {
		return false, http.StatusServiceUnavailable
	}
	stream.progressive = progressive
	stream.admitted = true
	if progressive {
		p.progressiveCount++
	} else {
		p.audioCount++
	}
	return true, http.StatusOK
}

// beginPartyAudioWork claims one bounded negotiation slot for a member. It is
// called after the room and entry are resolved but before any upstream work.
// The room pointer and membership are rechecked so a concurrent removal cannot
// leave a slot owned by a departed member.
func (s *Server) beginPartyAudioWork(room *partyRoom, work *partyAudioWorkSlot) (bool, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room || room.source != partySourceQueue || room.memberBySession(work.sessionID) == nil {
		return false, http.StatusNotFound
	}
	if work.held {
		return true, http.StatusOK
	}
	if p.audioWork >= maxPartyAudioWork ||
		p.audioWorkByMember[work.sessionID] >= maxPartyAudioWorkPerMember {
		return false, http.StatusTooManyRequests
	}
	p.audioWork++
	if p.audioWorkByMember == nil {
		p.audioWorkByMember = make(map[string]int)
	}
	p.audioWorkByMember[work.sessionID]++
	work.held = true
	return true, http.StatusOK
}

func (s *Server) releasePartyAudioWork(work *partyAudioWorkSlot) {
	if work == nil || work.sessionID == "" {
		return
	}
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if !work.held {
		return
	}
	work.held = false
	if p.audioWork > 0 {
		p.audioWork--
	}
	if count := p.audioWorkByMember[work.sessionID]; count > 1 {
		p.audioWorkByMember[work.sessionID] = count - 1
	} else {
		delete(p.audioWorkByMember, work.sessionID)
	}
}

func partyAudioWorkError(w http.ResponseWriter, status int) {
	if status == http.StatusTooManyRequests {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited",
			"Too many audio requests. Try again in a moment.", 1, "")
		return
	}
	partyError(w, status)
}

func partyNegotiationKeyFor(sessionID, entryID string, tokens []string, explicit bool) partyNegotiationKey {
	formats := "legacy"
	if explicit {
		unique := append([]string(nil), tokens...)
		slices.Sort(unique)
		unique = slices.Compact(unique)
		formats = "explicit:" + strings.Join(unique, ",")
	}
	return partyNegotiationKey{sessionID: sessionID, entryID: entryID, formats: formats}
}

// cachedPartyAudioPlan returns a recently resolved plan for this member only.
// The room revision covers entry, queue, settings, join, and removal changes,
// so any room mutation invalidates the entry without a separate version.
func (s *Server) cachedPartyAudioPlan(room *partyRoom, key partyNegotiationKey) (partyAudioPlan, bool) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room || room.source != partySourceQueue || room.memberBySession(key.sessionID) == nil {
		return partyAudioPlan{}, false
	}
	entry, ok := room.negotiations[key]
	if !ok {
		return partyAudioPlan{}, false
	}
	now := s.now()
	if !now.Before(entry.expires) || entry.revision != room.revision ||
		room.playback.EntryID == nil || *room.playback.EntryID != key.entryID {
		delete(room.negotiations, key)
		return partyAudioPlan{}, false
	}
	plan := entry.plan
	plan.BasePositionMs = 0
	return plan, true
}

// storePartyAudioPlan caches only a successful plan. Errors, unsupported
// formats, and hidden entries are re-resolved because their cause may be
// transient or member-specific.
func (s *Server) storePartyAudioPlan(room *partyRoom, key partyNegotiationKey, plan partyAudioPlan) {
	if plan.Source.SourceID == "" {
		return
	}
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room || room.source != partySourceQueue || room.memberBySession(key.sessionID) == nil ||
		room.playback.EntryID == nil || *room.playback.EntryID != key.entryID {
		return
	}
	if room.negotiations == nil {
		room.negotiations = make(map[partyNegotiationKey]partyNegotiationEntry)
	}
	now := s.now()
	for existing, entry := range room.negotiations {
		if !now.Before(entry.expires) {
			delete(room.negotiations, existing)
		}
	}
	if len(room.negotiations) >= partyNegotiationsPerRoom {
		var oldestKey partyNegotiationKey
		var oldest time.Time
		for existing, entry := range room.negotiations {
			if oldest.IsZero() || entry.stored.Before(oldest) {
				oldestKey, oldest = existing, entry.stored
			}
		}
		delete(room.negotiations, oldestKey)
	}
	plan.BasePositionMs = 0
	room.negotiations[key] = partyNegotiationEntry{
		plan: plan, revision: room.revision, expires: now.Add(partyNegotiationTTL), stored: now,
	}
}

// forgetNegotiations drops one member's cached plans, or the whole room's when
// sessionID is empty. It is called under the room lock.
func (r *partyRoom) forgetNegotiations(sessionID string) {
	for key := range r.negotiations {
		if sessionID == "" || key.sessionID == sessionID {
			delete(r.negotiations, key)
		}
	}
}

// invalidatePartyAudioPlans clears a room's cached negotiations after a live
// check proves the entry is no longer visible. The plan cache is a short TTL
// optimization, never an authorization source.
func (s *Server) invalidatePartyAudioPlans(room *partyRoom) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] == room {
		room.forgetNegotiations("")
	}
}

// partyAudioPlanAt re-applies the request position to a cached plan. Only the
// direct/progressive decision and source are cached; the progressive base is
// cheap and position-dependent.
func partyAudioPlanAt(plan partyAudioPlan, positionMs int64) partyAudioPlan {
	if plan.Direct {
		plan.BasePositionMs = 0
		return plan
	}
	position := max(0, positionMs)
	if plan.DurationMs > 0 {
		position = min(position, plan.DurationMs)
	}
	plan.BasePositionMs = effectiveProgressivePosition(plan.DurationMs, position)
	return plan
}

// partyPlanSourceCurrent rejects a cached plan whose selected source is no
// longer present on the freshly authorized track. A short TTL is not a
// substitute for checking the current media source list.
func partyPlanSourceCurrent(track partyTrack, plan partyAudioPlan) bool {
	if track.track == nil || plan.Source.SourceID == "" {
		return false
	}
	for _, source := range track.track.MediaSources {
		if source.SourceID == plan.Source.SourceID {
			return true
		}
	}
	return false
}

func (p *partyRooms) countMemberAudio(sessionID string, progressive bool) int {
	count := 0
	for _, room := range p.rooms {
		for stream := range room.audio {
			if stream.admitted && stream.sessionID == sessionID && stream.progressive == progressive {
				count++
			}
		}
	}
	return count
}

func (p *partyRooms) releaseAudioCount(stream *partyAudioStream) {
	if !stream.admitted {
		return
	}
	if stream.progressive {
		if p.progressiveCount > 0 {
			p.progressiveCount--
		}
	} else if p.audioCount > 0 {
		p.audioCount--
	}
	stream.admitted = false
}

func partyAudioFormatsFromRequest(r *http.Request) (playbackFormats, []string, bool) {
	raw, ok := r.URL.Query()["formats"]
	if !ok {
		return newPlaybackFormats(nil), nil, false
	}
	tokens := make([]string, 0, len(raw)*4)
	for _, value := range raw {
		for _, token := range strings.Split(value, ",") {
			token = strings.ToLower(strings.TrimSpace(token))
			if token != "" && knownPlaybackFormats[token] && len(tokens) < len(knownPlaybackFormats) {
				tokens = append(tokens, token)
			}
		}
	}
	return newPlaybackFormats(tokens), tokens, true
}

func partyAudioPositionFromRequest(r *http.Request) (int64, bool) {
	raw, ok := r.URL.Query()["positionMs"]
	if !ok {
		return 0, true
	}
	if len(raw) != 1 {
		return 0, false
	}
	position, err := strconv.ParseInt(strings.TrimSpace(raw[0]), 10, 64)
	if err != nil || position < 0 || position > maxPlaybackPositionMs {
		return 0, false
	}
	return position, true
}

func partyAudioStreamURL(roomID, entryID string, tokens []string, explicitFormats bool, positionMs int64) string {
	query := url.Values{}
	if explicitFormats {
		query.Set("formats", strings.Join(tokens, ","))
	}
	query.Set("positionMs", strconv.FormatInt(positionMs, 10))
	return "/api/v1/party/rooms/" + url.PathEscape(roomID) + "/entries/" +
		url.PathEscape(entryID) + "/stream?" + query.Encode()
}

func (s *Server) openPartyAudio(ctx context.Context, auth *sessionAuth, track partyTrack, source, rangeHeader, ifRange string, head bool) (*http.Response, error) {
	// The static route serves the original source. Do not pass a Jellyfin
	// play-session ID or invoke any of the personal playback handlers.
	return s.jellyfin.Stream(ctx, auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID,
		track.track.SourceID, source, "", rangeHeader, ifRange, head)
}

func partyAudioAlive(w http.ResponseWriter, ctx context.Context) bool {
	if ctx.Err() == nil {
		return true
	}
	partyError(w, http.StatusNotFound)
	return false
}

// partyAudioCurrent rechecks the room pointer, membership, and selected entry
// under the room lock. It never performs network I/O.
func (s *Server) partyAudioCurrent(room *partyRoom, sessionID, entryID string) bool {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	if s.parties.rooms[room.id] != room || room.source != partySourceQueue ||
		room.playback.EntryID == nil || *room.playback.EntryID != entryID {
		return false
	}
	return room.memberBySession(sessionID) != nil
}

func partyUnsupportedMedia(w http.ResponseWriter) {
	writeAPIError(w, http.StatusUnsupportedMediaType, "unsupported_media", "This song can't play on this device.", 0, "")
}

// partyDirectProbe accepts only a real seekable audio range. It never treats
// a full 200 or a non-audio content type as a direct source.
func partyDirectProbe(response *http.Response) bool {
	if response.StatusCode != http.StatusPartialContent {
		return false
	}
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(strings.ToLower(contentType), "audio/") ||
		strings.EqualFold(response.Header.Get("Accept-Ranges"), "none") {
		return false
	}
	return partyRangeTotal(response, partyRangeProbe) > 0
}

func partyDirectResponse(response *http.Response, rangeHeader string) bool {
	contentType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(strings.ToLower(contentType), "audio/") ||
		strings.EqualFold(response.Header.Get("Accept-Ranges"), "none") {
		return false
	}
	if response.StatusCode == http.StatusPartialContent {
		return partyRangeTotal(response, rangeHeader) > 0
	}
	return response.StatusCode == http.StatusOK
}

func partyRangeTotal(response *http.Response, rangeHeader string) int64 {
	if response.StatusCode != http.StatusPartialContent {
		return 0
	}
	span, totalRaw, _ := strings.Cut(response.Header.Get("Content-Range"), "/")
	total, err := strconv.ParseInt(totalRaw, 10, 64)
	if err != nil {
		return 0
	}
	start, end, ok := parseByteRange(rangeHeader, total)
	if !ok || span != fmt.Sprintf("bytes %d-%d", start, end) || response.ContentLength != end-start+1 {
		return 0
	}
	return total
}

func (s *Server) watchPartyAudio(ctx context.Context, cancel context.CancelFunc, auth *sessionAuth, room *partyRoom, entry partyEntry) {
	ticker := time.NewTicker(partyHeartbeat)
	defer ticker.Stop()
	transient := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			switch s.recheckPartyStream(ctx, auth, true) {
			case partyCheckRevoked:
				cancel()
				return
			case partyCheckTransient:
				transient++
				if transient >= partyCheckRetries {
					cancel()
					return
				}
				continue
			}
			check, stop := context.WithTimeout(ctx, partyCheckTimeout)
			tracks, err := s.partyVisibleTracks(check, auth, []partyEntry{entry})
			stop()
			if errors.Is(err, jellyfin.ErrUnauthorized) {
				s.projections.Invalidate(auth.Session.UserID)
				if deleteErr := s.deleteAppSession(context.Background(), auth.Session.ID); deleteErr != nil && s.logger != nil {
					s.logger.Warn("app session invalidation failed")
				}
			}
			if err == nil && tracks[entry.trackID].dto == nil {
				s.invalidatePartyAudioPlans(room)
			}
			switch partyTrackCheck(err, tracks[entry.trackID]) {
			case partyCheckRevoked:
				cancel()
				return
			case partyCheckTransient:
				transient++
				if transient >= partyCheckRetries {
					cancel()
					return
				}
			default:
				transient = 0
			}
		}
	}
}

// partyTrackCheck separates a definitive loss of visibility from a transient
// catalog or upstream failure. A missing track with no error means the item is
// no longer visible to this member and must stop the stream immediately.
func partyTrackCheck(err error, track partyTrack) partyCheck {
	if err == nil {
		if track.track == nil {
			return partyCheckRevoked
		}
		return partyCheckOK
	}
	if errors.Is(err, jellyfin.ErrUnauthorized) || errors.Is(err, jellyfin.ErrForbidden) ||
		errors.Is(err, jellyfin.ErrNotFound) || errors.Is(err, catalog.ErrNoMusicLibrary) ||
		errors.Is(err, catalog.ErrLibraryNotVisible) {
		return partyCheckRevoked
	}
	return partyCheckTransient
}

func copyPartyAudio(w http.ResponseWriter, body io.Reader, ctx context.Context, idle *time.Timer) {
	controller := http.NewResponseController(w)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		// Canceling the upstream context unblocks reads. Interrupt a blocked
		// client write too, including on a slow or disconnected listener.
		_ = controller.SetWriteDeadline(time.Now())
		close(interrupted)
	})
	defer func() {
		if !stop() {
			<-interrupted
		}
	}()
	buffer := make([]byte, playbackStreamBufferBytes)
	for ctx.Err() == nil {
		n, err := body.Read(buffer)
		if n > 0 {
			if idle != nil {
				idle.Reset(progressiveIdleTimeout)
			}
			_ = controller.SetWriteDeadline(time.Now().Add(progressiveWriteTimeout))
			if ctx.Err() != nil {
				return
			}
			if _, err := w.Write(buffer[:n]); err != nil {
				return
			}
			if idle != nil {
				idle.Reset(progressiveIdleTimeout)
				if flusher, ok := w.(http.Flusher); ok {
					flusher.Flush()
				}
			}
		}
		if err != nil {
			return
		}
	}
}
