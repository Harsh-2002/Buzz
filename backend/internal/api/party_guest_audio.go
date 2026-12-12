package api

import (
	"context"
	"errors"
	"fmt"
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

// Guest phone listening. A guest holds no Jellyfin session, so the room's
// host lends its server-side upstream session to stream at most the current
// and next queue entries to that guest, authorised only by the guest's
// room-session cookie. The guest browser never learns a Jellyfin token, user,
// library, track, album or artist identifier: entry IDs are the opaque room
// entry IDs the guest snapshot already carries, and the track is resolved
// server-side. The host opt-in (settings.GuestAudio, on from the moment a
// guest link is created) gates every route here; while the host has it off
// the answer is the older 409 in_person_only.

const (
	maxGuestAudioPerGuest = 2
	// One room may hold at most six guests; twelve admitted streams leaves
	// room for a seek overlapping the stream it replaces.
	maxGuestAudioPerRoom = 12
	// Process-wide admitted guest audio, apart from member room audio.
	maxGuestAudioStreams = 32
	// Negotiations are bounded per guest session separately from admitted
	// streams, like member room audio work.
	guestAudioNegotiateMinute = 20
)

// guestAudioStream is one in-flight guest audio request, registered on the
// room before any upstream work so kick, leave, private switch, room end,
// toggle-off and entry replacement can cancel it immediately.
type guestAudioStream struct {
	sessionID   string
	entryID     string
	cancel      context.CancelFunc
	progressive bool
	admitted    bool
}

// guestSeekableEntryLocked reports whether entryID is the room's current
// entry or the one after it. Only those two may ever be streamed to a guest.
// The caller holds the party lock.
func guestSeekableEntryLocked(room *partyRoom, entryID string) bool {
	if room.source != partySourceQueue || room.playback.EntryID == nil {
		return false
	}
	index := slices.IndexFunc(room.entries, func(entry partyEntry) bool {
		return entry.id == *room.playback.EntryID
	})
	if index == -1 {
		return false
	}
	if room.entries[index].id == entryID {
		return true
	}
	return index+1 < len(room.entries) && room.entries[index+1].id == entryID
}

// pruneGuestAudioLocked cancels guest streams that are no longer licensed:
// the room is private, phone listening is off, the seat is gone, or the entry
// is neither current nor next. The caller holds the party lock (bump calls
// it on every room change).
func (r *partyRoom) pruneGuestAudioLocked() {
	for stream := range r.guestAudioStreams {
		member := r.memberBySession(stream.sessionID)
		if !r.public || !r.settings.GuestAudio || member == nil || !member.guest ||
			!guestSeekableEntryLocked(r, stream.entryID) {
			stream.cancel()
		}
	}
}

func (p *partyRooms) releaseGuestAudioCount(stream *guestAudioStream) {
	if stream.admitted {
		stream.admitted = false
		if p.guestAudioCount > 0 {
			p.guestAudioCount--
		}
	}
}

func (s *Server) releaseGuestAudio(room *partyRoom, stream *guestAudioStream) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := room.guestAudioStreams[stream]; ok {
		delete(room.guestAudioStreams, stream)
		p.releaseGuestAudioCount(stream)
	}
}

// guestAudioTargetLocked resolves an entry a guest may stream.
// partyStatusInPersonOnly wins over entry checks while the host opt-in is
// off, exactly as the former stub answered every entry.
func (s *Server) guestAudioTargetLocked(roomID, entryID string, gp guestPrincipal) (*partyRoom, partyEntry, int) {
	room := s.parties.lookup(roomID, s.now())
	if room == nil {
		return nil, partyEntry{}, http.StatusNotFound
	}
	if !room.public || !room.settings.GuestAudio {
		return nil, partyEntry{}, partyStatusInPersonOnly
	}
	if !room.guestSeat(gp) || !guestSeekableEntryLocked(room, entryID) {
		return nil, partyEntry{}, http.StatusNotFound
	}
	index := slices.IndexFunc(room.entries, func(entry partyEntry) bool { return entry.id == entryID })
	if index == -1 {
		return nil, partyEntry{}, http.StatusNotFound
	}
	return room, room.entries[index], http.StatusOK
}

func (s *Server) openGuestAudioSlot(roomID, entryID string, gp guestPrincipal, stream *guestAudioStream) (*partyRoom, partyEntry, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room, entry, status := s.guestAudioTargetLocked(roomID, entryID, gp)
	if room == nil {
		return nil, partyEntry{}, status
	}
	if room.guestAudioStreams == nil {
		room.guestAudioStreams = make(map[*guestAudioStream]struct{})
	}
	room.guestAudioStreams[stream] = struct{}{}
	return room, entry, http.StatusOK
}

// guestAudioStillCurrent rechecks, under the lock and with no network I/O,
// that this guest may still hear this entry right now.
func (s *Server) guestAudioStillCurrent(room *partyRoom, gp guestPrincipal, entryID string) bool {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rooms[room.id] == room && room.public && room.settings.GuestAudio &&
		room.guestSeat(gp) && guestSeekableEntryLocked(room, entryID)
}

func (s *Server) admitGuestAudio(room *partyRoom, gp guestPrincipal, stream *guestAudioStream, progressive bool) (bool, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room || !room.public || !room.settings.GuestAudio {
		return false, partyStatusInPersonOnly
	}
	if !room.guestSeat(gp) || !guestSeekableEntryLocked(room, stream.entryID) {
		return false, http.StatusNotFound
	}
	if stream.admitted {
		if stream.progressive == progressive {
			return true, http.StatusOK
		}
		p.releaseGuestAudioCount(stream)
	}
	perGuest, perRoom := 0, 0
	for _, other := range p.rooms {
		for existing := range other.guestAudioStreams {
			if !existing.admitted {
				continue
			}
			if existing.sessionID == gp.sessionID {
				perGuest++
			}
			if other == room {
				perRoom++
			}
		}
	}
	if perGuest >= maxGuestAudioPerGuest || perRoom >= maxGuestAudioPerRoom ||
		p.guestAudioCount >= maxGuestAudioStreams {
		return false, http.StatusServiceUnavailable
	}
	stream.progressive = progressive
	stream.admitted = true
	p.guestAudioCount++
	return true, http.StatusOK
}

// partyHostAuth is the host seat's app session, rebuilt server-side for the
// upstream calls a guest stream needs. Nothing about it reaches the guest.
func (s *Server) partyHostAuth(ctx context.Context, room *partyRoom) (*sessionAuth, bool) {
	p := &s.parties
	p.mu.Lock()
	hostSessionID := room.hostSessionID()
	p.mu.Unlock()
	if hostSessionID == "" {
		return nil, false
	}
	session, err := s.store.GetSessionByID(ctx, hostSessionID)
	if err != nil {
		return nil, false
	}
	now := s.now()
	if !now.Before(session.ExpiresAt) || !now.Before(session.IdleExpiresAt) {
		return nil, false
	}
	return &sessionAuth{Session: session, AppUserID: s.appUserID(session.UserID)}, true
}

// guestUpstreamError maps a host-session or catalog failure onto the guest
// contract: denials and invisibility are the one generic 404, anything else
// is a plain 503. Upstream text never reaches the guest.
func guestUpstreamError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, jellyfin.ErrUnauthorized), errors.Is(err, jellyfin.ErrForbidden),
		errors.Is(err, jellyfin.ErrNotFound), errors.Is(err, catalog.ErrNoMusicLibrary),
		errors.Is(err, catalog.ErrLibraryNotVisible):
		partyError(w, http.StatusNotFound)
	default:
		partyError(w, http.StatusServiceUnavailable)
	}
	return true
}

func guestAudioStreamURL(roomID, entryID string, tokens []string, explicitFormats bool, positionMs int64) string {
	query := url.Values{}
	if explicitFormats {
		query.Set("formats", strings.Join(tokens, ","))
	}
	query.Set("positionMs", strconv.FormatInt(positionMs, 10))
	return "/api/v1/party/rooms/" + url.PathEscape(roomID) + "/guest/entries/" +
		url.PathEscape(entryID) + "/stream?" + query.Encode()
}

// resolveGuestTrack authorises one entry against the host's visibility and
// resolves the host's playback plan, reusing the member negotiation cache
// (keyed by the host session, so guests never share a member's plan). A nil
// error with an empty track DTO means the entry is not visible to the host;
// a non-nil error is an upstream failure the caller maps generically.
func (s *Server) resolveGuestTrack(ctx context.Context, room *partyRoom, entry partyEntry,
	hostAuth *sessionAuth, formats playbackFormats, tokens []string, explicit bool,
	positionMs int64) (partyTrack, partyAudioPlan, error) {
	tracks, err := s.partyVisibleTracks(ctx, hostAuth, []partyEntry{entry})
	if err != nil {
		return partyTrack{}, partyAudioPlan{}, err
	}
	track := tracks[entry.trackID]
	if track.dto == nil {
		return track, partyAudioPlan{}, nil
	}
	key := partyNegotiationKeyFor(hostAuth.Session.ID, entry.id, tokens, explicit)
	plan, cached := s.cachedPartyAudioPlan(room, key)
	if cached && partyPlanSourceCurrent(track, plan) {
		return track, partyAudioPlanAt(plan, positionMs), nil
	}
	plan, err = s.resolvePartyAudio(ctx, hostAuth, track, formats, positionMs)
	if err != nil {
		return track, partyAudioPlan{}, err
	}
	if plan.Source.SourceID == "" {
		return track, plan, nil
	}
	s.storePartyAudioPlan(room, key, plan)
	return track, partyAudioPlanAt(plan, positionMs), nil
}

// guestAudioDisabledLocked reports whether the room exists and phone
// listening is off (or the room is private). The caller holds the lock.
func (s *Server) guestAudioDisabledLocked(roomID string) bool {
	room := s.parties.lookup(roomID, s.now())
	return room != nil && (!room.public || !room.settings.GuestAudio)
}

func (s *Server) partyGuestAudioNegotiate(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, false)
	if !ok {
		return
	}
	if !s.rateLimit("guest-audio:"+gp.sessionID, guestAudioNegotiateMinute, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many audio requests. Try again in a moment.", 10, "")
		return
	}
	roomID, entryID := r.PathValue("roomID"), r.PathValue("entryID")
	ctx, cancel := context.WithDeadline(r.Context(), gp.expiresAt)
	defer cancel()
	stream := &guestAudioStream{sessionID: gp.sessionID, entryID: entryID, cancel: cancel}
	room, entry, status := s.openGuestAudioSlot(roomID, entryID, gp, stream)
	if room == nil {
		partyError(w, status)
		return
	}
	defer s.releaseGuestAudio(room, stream)
	formats, tokens, explicitFormats := partyAudioFormatsFromRequest(r)
	position, ok := partyAudioPositionFromRequest(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid audio position.", 0, "positionMs")
		return
	}
	hostAuth, found := s.partyHostAuth(ctx, room)
	if !found {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	check, stopCheck := context.WithTimeout(ctx, partyCheckTimeout)
	err := s.checkPartyAuth(check, hostAuth)
	stopCheck()
	if guestUpstreamError(w, err) {
		return
	}
	track, plan, err := s.resolveGuestTrack(ctx, room, entry, hostAuth, formats, tokens, explicitFormats, position)
	if guestUpstreamError(w, err) {
		return
	}
	if track.dto == nil {
		partyError(w, http.StatusNotFound)
		return
	}
	if plan.Source.SourceID == "" {
		partyUnsupportedMedia(w)
		return
	}
	if !s.guestAudioStillCurrent(room, gp, entryID) {
		p := &s.parties
		p.mu.Lock()
		disabled := s.guestAudioDisabledLocked(roomID)
		p.mu.Unlock()
		if disabled {
			partyError(w, partyStatusInPersonOnly)
			return
		}
		partyError(w, http.StatusNotFound)
		return
	}
	mode := "direct"
	base := int64(0)
	if !plan.Direct {
		mode = "progressive"
		base = plan.BasePositionMs
	}
	writeJSON(w, http.StatusOK, partyAudioNegotiation{
		EntryID: entryID, Mode: mode, ContentType: plan.ContentType,
		BasePositionMs: base, DurationMs: plan.DurationMs,
		StreamURL: guestAudioStreamURL(roomID, entryID, tokens, explicitFormats, base),
	})
}

func (s *Server) partyGuestAudioStream(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, false)
	if !ok {
		return
	}
	roomID, entryID := r.PathValue("roomID"), r.PathValue("entryID")
	ctx, cancel := context.WithDeadline(r.Context(), gp.expiresAt)
	defer cancel()
	stream := &guestAudioStream{sessionID: gp.sessionID, entryID: entryID, cancel: cancel}
	room, entry, status := s.openGuestAudioSlot(roomID, entryID, gp, stream)
	if room == nil {
		partyError(w, status)
		return
	}
	defer s.releaseGuestAudio(room, stream)
	formats, tokens, explicitFormats := partyAudioFormatsFromRequest(r)
	position, ok := partyAudioPositionFromRequest(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid audio position.", 0, "positionMs")
		return
	}
	hostAuth, found := s.partyHostAuth(ctx, room)
	if !found {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	check, stopCheck := context.WithTimeout(ctx, partyCheckTimeout)
	err := s.checkPartyAuth(check, hostAuth)
	stopCheck()
	if guestUpstreamError(w, err) {
		return
	}
	track, plan, err := s.resolveGuestTrack(ctx, room, entry, hostAuth, formats, tokens, explicitFormats, position)
	if guestUpstreamError(w, err) {
		return
	}
	if track.dto == nil {
		partyError(w, http.StatusNotFound)
		return
	}
	if plan.Source.SourceID == "" {
		partyUnsupportedMedia(w)
		return
	}
	if admitted, status := s.admitGuestAudio(room, gp, stream, !plan.Direct); !admitted {
		partyError(w, status)
		return
	}
	if plan.Direct {
		s.serveGuestDirect(w, r, ctx, cancel, gp, hostAuth, track, plan, room, entry)
		return
	}
	s.serveGuestProgressive(w, r, ctx, cancel, gp, hostAuth, track, plan, room, entry)
}

func (s *Server) serveGuestDirect(w http.ResponseWriter, r *http.Request, ctx context.Context, cancel context.CancelFunc,
	gp guestPrincipal, hostAuth *sessionAuth, track partyTrack, plan partyAudioPlan, room *partyRoom, entry partyEntry) {
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	// If-Range is never forwarded and no upstream validator is echoed: a
	// guest range is judged on its own, so no Jellyfin identifier can ride
	// a stream header back to the guest.
	_, _, validRange := parseByteRange(rangeHeader, math.MaxInt64)
	invalidRange := len(r.Header.Values("Range")) > 1 || (rangeHeader != "" && !validRange)
	if invalidRange {
		rangeHeader = partyRangeProbe
	}
	upstream, err := s.openPartyAudio(ctx, hostAuth, track, plan.Source.SourceID, rangeHeader, "", r.Method == http.MethodHead)
	if upstream != nil {
		defer upstream.Body.Close()
	}
	if ctx.Err() != nil {
		return
	}
	if errors.Is(err, jellyfin.ErrNotFound) {
		partyError(w, http.StatusNotFound)
		return
	}
	if guestUpstreamError(w, err) {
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
			upstream.StatusCode = http.StatusRequestedRangeNotSatisfiable
			upstream.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", upstream.ContentLength))
			break
		}
		if upstream.ContentLength <= 0 || !strings.EqualFold(upstream.Header.Get("Accept-Ranges"), "bytes") {
			partyUnsupportedMedia(w)
			return
		}
	}
	if !s.guestAudioStillCurrent(room, gp, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	w.Header().Set("X-Party-Playback-Mode", "direct")
	w.Header().Set("X-Party-Base-Position-Ms", "0")
	if !writeGuestDirectStreamHeaders(w, upstream) || r.Method == http.MethodHead {
		return
	}
	stopWatch := s.watchGuestAudioStream(ctx, cancel, gp, hostAuth, room, entry)
	defer stopWatch()
	copyPartyAudio(w, upstream.Body, ctx, nil)
}

// writeGuestDirectStreamHeaders is writeDirectStreamHeaders without ETag or
// Last-Modified: only the range contract a guest player needs.
func writeGuestDirectStreamHeaders(w http.ResponseWriter, upstream *http.Response) bool {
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
	for _, header := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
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

func (s *Server) serveGuestProgressive(w http.ResponseWriter, r *http.Request, ctx context.Context, cancel context.CancelFunc,
	gp guestPrincipal, hostAuth *sessionAuth, track partyTrack, plan partyAudioPlan, room *partyRoom, entry partyEntry) {
	if !s.guestAudioStillCurrent(room, gp, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	if r.Method == http.MethodHead {
		// A probe must not create a Jellyfin encoding job.
		if _, err := s.jellyfin.Me(ctx, hostAuth.Session.Token, hostAuth.Session.DeviceID); err != nil {
			guestUpstreamError(w, err)
			return
		}
		writePartyProgressiveHeaders(w, plan.BasePositionMs)
		w.WriteHeader(http.StatusOK)
		return
	}
	if ctx.Err() != nil {
		return
	}
	if !s.guestAudioStillCurrent(room, gp, entry.id) {
		partyError(w, http.StatusNotFound)
		return
	}
	upstream, err := s.jellyfin.UniversalMP3(ctx, hostAuth.Session.Token, hostAuth.Session.DeviceID,
		hostAuth.Session.UserID, track.track.SourceID, plan.Source.SourceID, playbackTicks(plan.BasePositionMs))
	if upstream != nil {
		defer upstream.Body.Close()
	}
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			partyError(w, http.StatusNotFound)
			return
		}
		guestUpstreamError(w, err)
		return
	}
	contentType, _, parseErr := mime.ParseMediaType(upstream.Header.Get("Content-Type"))
	if parseErr != nil || !isMP3ContentType(contentType) {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned unusable audio.", 0, "")
		return
	}
	if ctx.Err() != nil {
		return
	}
	writePartyProgressiveHeaders(w, plan.BasePositionMs)
	if length := upstream.Header.Get("Content-Length"); length != "" {
		w.Header().Set("Content-Length", length)
	}
	w.WriteHeader(http.StatusOK)
	stopWatch := s.watchGuestAudioStream(ctx, cancel, gp, hostAuth, room, entry)
	defer stopWatch()
	idle := time.AfterFunc(progressiveIdleTimeout, cancel)
	defer idle.Stop()
	copyPartyAudio(w, upstream.Body, ctx, idle)
}

// watchGuestAudioStream is the backstop behind the revocation hooks: on each
// heartbeat it rechecks the guest's seat, the host opt-in, the entry's
// current/next standing, the host's upstream session and the host's
// visibility of the track, cancelling the stream on a definitive loss.
func (s *Server) watchGuestAudioStream(ctx context.Context, cancel context.CancelFunc,
	gp guestPrincipal, hostAuth *sessionAuth, room *partyRoom, entry partyEntry) func() {
	watch, stopWatch := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(partyHeartbeat)
		defer ticker.Stop()
		transient := 0
		for {
			select {
			case <-watch.Done():
				return
			case <-ticker.C:
			}
			if !s.guestAudioStillCurrent(room, gp, entry.id) {
				cancel()
				return
			}
			check, stop := context.WithTimeout(watch, partyCheckTimeout)
			err := s.checkPartyAuth(check, hostAuth)
			stop()
			if errors.Is(err, jellyfin.ErrUnauthorized) || errors.Is(err, jellyfin.ErrForbidden) {
				cancel()
				return
			}
			if err != nil {
				transient++
				if transient >= partyCheckRetries {
					cancel()
					return
				}
				continue
			}
			check, stop = context.WithTimeout(watch, partyCheckTimeout)
			tracks, err := s.partyVisibleTracks(check, hostAuth, []partyEntry{entry})
			stop()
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
	}()
	return func() {
		stopWatch()
		<-done
	}
}
