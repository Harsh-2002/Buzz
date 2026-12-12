package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

// The Jam model: one shared queue and playback anchor for the whole room.
// Any seat — signed-in member or guest — may add songs (subject to the
// host's membersCanAdd switch), remove songs it added, and write the
// playback anchor. The server, not any client, advances the queue when the
// current entry ends: a per-room timer re-armed on every room change fires
// at the projected end and moves to the next entry under the room lock. A
// listener that reaches the end of its stream first may send an "ended"
// hint on the playback write as a correction. The wire contract is in
// docs/API.md (Party rooms, Public rooms and guests).

const (
	// partyUnknownDurationMs is the auto-advance horizon for an entry whose
	// duration was never captured. It is deliberately generous: a wrong
	// early advance is worse than a late one, and a listener's ended hint
	// corrects it.
	partyUnknownDurationMs = 30 * 60 * 1000

	// Guest search tokens are opaque, room-scoped random ids. At most this
	// many live per room; minting past the cap evicts expired tokens first,
	// then the oldest. Tokens expire with the room.
	maxGuestSearchTokensPerRoom = 200
	guestSearchTokenPrefix      = "gt_"

	// Guest search is bounded per guest session and per room. Validation runs
	// before any upstream work, and over-limit answers carry Retry-After.
	guestSearchPerSessionMinute = 30
	guestSearchPerRoomMinute    = 120
	guestSearchMaxQueryRunes    = 80
	guestSearchMinQueryRunes    = 2
	guestSearchMaxLimit         = 20

	// Guest queue/playback writes share one per-session budget, separate
	// from the read budget, so a scripting guest cannot write without bound.
	guestWritePerSessionMinute = 60
)

// guestSearchToken is one minted search result. It keeps only the app track
// ID server-side; the raw token is hashed before storage and the track ID
// never reaches a guest.
type guestSearchToken struct {
	trackID   string
	expiresAt time.Time
	seq       uint64
}

// partyEntryDurationMs is the length auto-advance waits for one entry: the
// duration captured when it was added, or the generous fallback.
func partyEntryDurationMs(entry partyEntry) int64 {
	if entry.durationMs > 0 {
		return entry.durationMs
	}
	return partyUnknownDurationMs
}

// partyProjectedPositionMs reports where the room anchor says playback is
// at `now`: the anchor position plus elapsed time while playing.
func partyProjectedPositionMs(playback partyPlayback, now time.Time) int64 {
	position := playback.PositionMs
	if playback.Playing && !playback.AnchoredAt.IsZero() {
		if elapsed := now.Sub(playback.AnchoredAt).Milliseconds(); elapsed > 0 {
			position += elapsed
		}
	}
	if position < 0 {
		return 0
	}
	return position
}

// partyAdvanceDelayLocked computes how long until the current entry ends.
// armed is false when nothing is playing or the current entry is gone, in
// which case no timer runs. A zero or negative delay means "due now".
func partyAdvanceDelayLocked(room *partyRoom, now time.Time) (time.Duration, bool) {
	if room.source != partySourceQueue || !room.playback.Playing || room.playback.EntryID == nil {
		return 0, false
	}
	index := slices.IndexFunc(room.entries, func(entry partyEntry) bool {
		return entry.id == *room.playback.EntryID
	})
	if index == -1 {
		return 0, false
	}
	remaining := partyEntryDurationMs(room.entries[index]) -
		partyProjectedPositionMs(room.playback, now)
	return time.Duration(remaining) * time.Millisecond, true
}

// rearmPartyAdvanceLocked stops any pending auto-advance timer and arms a
// new one for the current anchor. The caller holds the party lock.
func (p *partyRooms) rearmPartyAdvanceLocked(room *partyRoom) {
	if room.advanceTimer != nil {
		room.advanceTimer.Stop()
		room.advanceTimer = nil
	}
	if p.stopped || p.rooms[room.id] != room {
		return
	}
	delay, armed := partyAdvanceDelayLocked(room, p.nowTime())
	if !armed {
		return
	}
	if delay < 0 {
		delay = 0
	}
	schedule := p.afterFunc
	if schedule == nil {
		schedule = time.AfterFunc
	}
	room.advanceTimer = schedule(delay, func() { p.firePartyAdvance(room) })
}

// advancePartyDueLocked performs one auto-advance if the current entry has
// reached its end at the injected clock: the next entry becomes current at
// position 0, still playing; at the end of the queue the last entry stays
// current, paused, at its end position. It reports whether the room changed.
// The caller holds the party lock.
func (p *partyRooms) advancePartyDueLocked(room *partyRoom) bool {
	if room.source != partySourceQueue || !room.playback.Playing || room.playback.EntryID == nil {
		return false
	}
	index := slices.IndexFunc(room.entries, func(entry partyEntry) bool {
		return entry.id == *room.playback.EntryID
	})
	if index == -1 {
		return false
	}
	now := p.nowTime().UTC()
	duration := partyEntryDurationMs(room.entries[index])
	if partyProjectedPositionMs(room.playback, now) < duration {
		return false
	}
	// The old entry's audio streams must not outlive it.
	room.cancelAudio("")
	if index+1 < len(room.entries) {
		next := room.entries[index+1].id
		room.playback = partyPlayback{EntryID: &next, Playing: true, PositionMs: 0, AnchoredAt: now}
	} else {
		current := room.entries[index].id
		room.playback = partyPlayback{EntryID: &current, Playing: false, PositionMs: duration, AnchoredAt: now}
	}
	return true
}

// firePartyAdvance is the timer callback. It races freely with writes: under
// the lock it rechecks the anchor against the clock, advances when due, and
// otherwise re-arms (clock adjustments and early fires are harmless).
func (p *partyRooms) firePartyAdvance(room *partyRoom) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rooms[room.id] != room {
		return
	}
	if p.advancePartyDueLocked(room) {
		// bump publishes the revision event and re-arms for the new entry.
		room.bump()
		return
	}
	p.rearmPartyAdvanceLocked(room)
}

// applyPartyPlaybackLocked writes the shared playback anchor. With ended
// set, entryID must name the room's current entry (else 409 conflict): the
// entry finished, so the room advances exactly as the timer would. Any
// other write sets entry, playing and position verbatim. The caller holds
// the party lock and has already validated the entry and clamped the
// position. Status 200 means applied.
func (p *partyRooms) applyPartyPlaybackLocked(room *partyRoom, entryID *string, playing bool, positionMs int64, ended bool) int {
	if room.source != partySourceQueue {
		return http.StatusConflict
	}
	now := p.nowTime().UTC()
	if ended {
		if entryID == nil {
			return http.StatusBadRequest
		}
		current := room.playback.EntryID
		if current == nil || *current != *entryID {
			return http.StatusConflict
		}
		index := slices.IndexFunc(room.entries, func(entry partyEntry) bool {
			return entry.id == *entryID
		})
		if index == -1 {
			return http.StatusConflict
		}
		// Advancing must not land in a waiting region that already holds
		// two copies of one song.
		if index+1 < len(room.entries) {
			next := room.entries[index+1].id
			if partyWaitingDuplicate(room.entries, &next) {
				return http.StatusConflict
			}
		}
		room.cancelAudio("")
		if index+1 < len(room.entries) {
			next := room.entries[index+1].id
			room.playback = partyPlayback{EntryID: &next, Playing: true, PositionMs: 0, AnchoredAt: now}
		} else {
			finished := room.entries[index].id
			room.playback = partyPlayback{
				EntryID: &finished, Playing: false,
				PositionMs: partyEntryDurationMs(room.entries[index]), AnchoredAt: now,
			}
		}
		return http.StatusOK
	}
	// Picking an entry must not create a duplicate at or after the new
	// current entry (a played copy plus a waiting copy of one song).
	// Clearing the anchor (entryID nil) is always allowed.
	if entryID != nil && partyWaitingDuplicate(room.entries, entryID) {
		return http.StatusConflict
	}
	if !samePartyEntry(room.playback.EntryID, entryID) {
		room.cancelAudio("")
	}
	room.playback = partyPlayback{EntryID: entryID, Playing: playing, PositionMs: positionMs, AnchoredAt: now}
	return http.StatusOK
}

// --- guest search tokens ---------------------------------------------------

// mintGuestSearchTokens stores one token per track (in result order) under
// the lock and returns the raw tokens. It fails when the room is gone or the
// guest seat no longer holds.
func (s *Server) mintGuestSearchTokens(gp guestPrincipal, trackIDs []string) ([]string, bool) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, s.now())
	if room == nil || !room.guestSeat(gp) {
		return nil, false
	}
	now := s.now()
	if room.guestTokens == nil {
		room.guestTokens = make(map[string]guestSearchToken)
	}
	for key, token := range room.guestTokens {
		if !now.Before(token.expiresAt) {
			delete(room.guestTokens, key)
		}
	}
	tokens := make([]string, 0, len(trackIDs))
	for _, trackID := range trackIDs {
		for len(room.guestTokens) >= maxGuestSearchTokensPerRoom {
			var oldestKey string
			var oldestSeq uint64
			for key, token := range room.guestTokens {
				if oldestKey == "" || token.seq < oldestSeq {
					oldestKey, oldestSeq = key, token.seq
				}
			}
			if oldestKey == "" {
				break
			}
			delete(room.guestTokens, oldestKey)
		}
		raw := guestSearchTokenPrefix + randomToken(32)
		room.guestTokenSeq++
		room.guestTokens[hashToken(raw)] = guestSearchToken{
			trackID: trackID, expiresAt: room.expiresAt, seq: room.guestTokenSeq,
		}
		tokens = append(tokens, raw)
	}
	return tokens, true
}

// guestTokenTrack resolves a token to its track ID in this room only. An
// unknown, expired or foreign-room token resolves to nothing (404).
func (s *Server) guestTokenTrack(gp guestPrincipal, raw string) (string, bool) {
	if raw == "" || !strings.HasPrefix(raw, guestSearchTokenPrefix) {
		return "", false
	}
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, s.now())
	if room == nil || !room.guestSeat(gp) {
		return "", false
	}
	token, ok := room.guestTokens[hashToken(raw)]
	if !ok {
		return "", false
	}
	if !s.now().Before(token.expiresAt) {
		delete(room.guestTokens, hashToken(raw))
		return "", false
	}
	return token.trackID, true
}

// --- guest room state helpers ----------------------------------------------

// guestRoomState captures the room's queue, settings and source for a
// seated guest whose revision matches. Status follows partyError mapping.
func (s *Server) guestRoomState(gp guestPrincipal, revision uint64) ([]partyEntry, partySettings, partySource, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, s.now())
	if room == nil || !room.guestSeat(gp) {
		return nil, partySettings{}, partySourceQueue, http.StatusNotFound
	}
	if room.revision != revision {
		return nil, partySettings{}, partySourceQueue, http.StatusConflict
	}
	return slices.Clone(room.entries), room.settings, room.source, http.StatusOK
}

// guestRoomPtr returns the live room for a seated guest, for the host-seat
// resolution the guest audio routes already use.
func (s *Server) guestRoomPtr(gp guestPrincipal) (*partyRoom, bool) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, s.now())
	if room == nil || !room.guestSeat(gp) {
		return nil, false
	}
	return room, true
}

func (s *Server) guestWriteAllowed(w http.ResponseWriter, gp guestPrincipal) bool {
	if s.rateLimit("guest-write:"+gp.sessionID, guestWritePerSessionMinute, time.Minute) {
		return true
	}
	writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again in a moment.", 10, "")
	return false
}

// guestCommitEdit runs one guest edit under the lock: seat and revision are
// rechecked, the edit runs, and a successful edit bumps the room (which
// publishes the revision event and re-arms auto-advance) and returns the
// guest snapshot. A status other than 200 is left for the caller to render.
func (s *Server) guestCommitEdit(gp guestPrincipal, revision uint64, edit func(*partyRoom) int) (guestSnapshot, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, s.now())
	if room == nil || !room.guestSeat(gp) {
		return guestSnapshot{}, http.StatusNotFound
	}
	if room.revision != revision {
		return guestSnapshot{}, http.StatusConflict
	}
	if status := edit(room); status != http.StatusOK {
		return guestSnapshot{}, status
	}
	room.bump()
	return room.guestView(gp.memberID, s.now()), http.StatusOK
}

// writeGuestEditResult renders a guestCommitEdit outcome. The already-queued
// conflict names the guest's token field, never a track id.
func writeGuestEditResult(w http.ResponseWriter, snapshot guestSnapshot, status int) {
	switch status {
	case http.StatusOK:
		writeJSON(w, http.StatusOK, snapshot)
	case partyStatusAlreadyQueued:
		writeAPIError(w, http.StatusConflict, "already_queued", "That song is already in the queue.", 0, "token")
	case http.StatusForbidden:
		writeAPIError(w, http.StatusForbidden, "forbidden", "You can only change songs you added.", 0, "")
	default:
		partyError(w, status)
	}
}

// guestHostVisibleTrack resolves one track against the host seat's
// visibility, writing the generic guest error on failure. ok is false when
// the caller must stop (the response is already written).
func (s *Server) guestHostVisibleTrack(w http.ResponseWriter, ctx context.Context, gp guestPrincipal, trackID string) (partyTrack, *sessionAuth, bool) {
	room, found := s.guestRoomPtr(gp)
	if !found {
		partyError(w, http.StatusNotFound)
		return partyTrack{}, nil, false
	}
	hostAuth, found := s.partyHostAuth(ctx, room)
	if !found {
		partyError(w, http.StatusServiceUnavailable)
		return partyTrack{}, nil, false
	}
	check, stop := context.WithTimeout(ctx, partyCheckTimeout)
	err := s.checkPartyAuth(check, hostAuth)
	stop()
	if guestUpstreamError(w, err) {
		return partyTrack{}, nil, false
	}
	tracks, err := s.partyVisibleTracks(ctx, hostAuth, []partyEntry{{trackID: trackID}})
	if guestUpstreamError(w, err) {
		return partyTrack{}, nil, false
	}
	track := tracks[trackID]
	if track.dto == nil {
		partyError(w, http.StatusNotFound)
		return partyTrack{}, nil, false
	}
	return track, hostAuth, true
}

// --- guest search ------------------------------------------------------------

type guestSearchItem struct {
	Token      string  `json:"token"`
	Title      string  `json:"title"`
	Artist     *string `json:"artist"`
	Album      *string `json:"album"`
	DurationMs int64   `json:"durationMs"`
}

// partyGuestSearch is GET .../guest/search?q=..&limit=... The guest cookie
// alone authorises (a safe read, like the guest snapshot); the search runs
// with the host seat's upstream session and visibility, and every result is
// named only by an opaque room-scoped token. No library or track identifier
// ever appears in the response.
func (s *Server) partyGuestSearch(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, false)
	if !ok {
		return
	}
	if !s.rateLimit("guest-search:"+gp.sessionID, guestSearchPerSessionMinute, time.Minute) ||
		!s.rateLimit("guest-search-room:"+gp.roomID, guestSearchPerRoomMinute, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many searches. Try again in a moment.", 10, "")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if runes := utf8.RuneCountInString(query); runes < guestSearchMinQueryRunes || runes > guestSearchMaxQueryRunes {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Search needs 2–80 characters.", 0, "q")
		return
	}
	limit, err := intQuery(r, "limit", guestSearchMaxLimit)
	if err != nil || limit < 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid search limit.", 0, "limit")
		return
	}
	if limit > guestSearchMaxLimit {
		limit = guestSearchMaxLimit
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	room, found := s.guestRoomPtr(gp)
	if !found {
		partyError(w, http.StatusNotFound)
		return
	}
	hostAuth, found := s.partyHostAuth(ctx, room)
	if !found {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if err := s.checkPartyAuth(ctx, hostAuth); guestUpstreamError(w, err) {
		return
	}
	projection, _, err := s.projections.GetCached(s.catalogUser(hostAuth))
	if guestUpstreamError(w, err) {
		return
	}
	scored := newSearchQuery(query)
	type hit struct {
		score int
		track *catalog.Track
	}
	var hits []hit
	for _, track := range projection.Tracks {
		if score := scored.score(trackSearchFields(projection, track)...); score != noSearchMatch {
			hits = append(hits, hit{score: score, track: track})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		return hits[i].track.ID < hits[j].track.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	trackIDs := make([]string, 0, len(hits))
	for _, hit := range hits {
		trackIDs = append(trackIDs, hit.track.ID)
	}
	tokens, minted := s.mintGuestSearchTokens(gp, trackIDs)
	if !minted {
		partyError(w, http.StatusNotFound)
		return
	}
	items := make([]guestSearchItem, 0, len(hits))
	for index, hit := range hits {
		dto := s.trackItem(projection, hit.track)
		title, artist, durationMs := guestEntryStrings(&dto)
		item := guestSearchItem{Token: tokens[index], Title: title, DurationMs: durationMs}
		if artist != "" {
			item.Artist = ptr(artist)
		}
		if dto.Album != nil {
			if album := cleanGuestDisplay(dto.Album.Title, maxGuestDisplayRunes); album != "" {
				item.Album = ptr(album)
			}
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, struct {
		Items []guestSearchItem `json:"items"`
	}{Items: items})
}

// --- guest queue -------------------------------------------------------------

// partyGuestQueueAdd is POST .../guest/queue {token, revision}. The token
// names a search result in this room; the entry captures the display strings
// from the host's view of the track at add time, exactly as a member add.
func (s *Server) partyGuestQueueAdd(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, true)
	if !ok {
		return
	}
	var body struct {
		Token    string  `json:"token"`
		Revision *uint64 `json:"revision"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	if body.Token == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "token")
		return
	}
	if !s.guestWriteAllowed(w, gp) {
		return
	}
	entries, settings, _, status := s.guestRoomState(gp, *body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	if !settings.MembersCanAdd {
		writeAPIError(w, http.StatusForbidden, "forbidden", "The host has turned off song requests.", 0, "")
		return
	}
	if len(entries) >= maxPartyEntries {
		partyError(w, http.StatusConflict)
		return
	}
	trackID, found := s.guestTokenTrack(gp, body.Token)
	if !found {
		partyError(w, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	track, _, visible := s.guestHostVisibleTrack(w, ctx, gp, trackID)
	if !visible {
		return
	}
	title, artist, durationMs := guestEntryStrings(track.dto)
	snapshot, status := s.guestCommitEdit(gp, *body.Revision, func(room *partyRoom) int {
		if !room.settings.MembersCanAdd {
			return http.StatusForbidden
		}
		if len(room.entries) >= maxPartyEntries {
			return http.StatusConflict
		}
		// The token is re-resolved under the lock: expiry or a room change
		// since the pre-check must not admit the song.
		tokenTrack, tokenFound := room.guestTokens[hashToken(body.Token)]
		if !tokenFound || tokenTrack.trackID != trackID || !s.now().Before(tokenTrack.expiresAt) {
			return http.StatusNotFound
		}
		if partyTrackQueued(room.entries, room.playback.EntryID, trackID) {
			return partyStatusAlreadyQueued
		}
		room.entries = append(room.entries, partyEntry{
			id: "entry_" + randomToken(16), trackID: trackID,
			addedBy: gp.memberID, addedByName: gp.name,
			title: title, artist: artist, durationMs: durationMs,
		})
		return http.StatusOK
	})
	writeGuestEditResult(w, snapshot, status)
}

// partyGuestQueueDelete is DELETE .../guest/queue/{entryID} {revision}. A
// guest removes only entries it added, and never the current entry.
func (s *Server) partyGuestQueueDelete(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, true)
	if !ok {
		return
	}
	var body struct {
		Revision *uint64 `json:"revision"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	if !s.guestWriteAllowed(w, gp) {
		return
	}
	entryID := r.PathValue("entryID")
	snapshot, status := s.guestCommitEdit(gp, *body.Revision, func(room *partyRoom) int {
		index := slices.IndexFunc(room.entries, func(entry partyEntry) bool { return entry.id == entryID })
		if index == -1 {
			return http.StatusNotFound
		}
		if room.entries[index].addedBy != gp.memberID {
			return http.StatusForbidden
		}
		if room.playback.EntryID != nil && *room.playback.EntryID == entryID {
			return http.StatusForbidden
		}
		room.entries = slices.Delete(room.entries, index, index+1)
		return http.StatusOK
	})
	writeGuestEditResult(w, snapshot, status)
}

// --- guest playback ------------------------------------------------------------

// partyGuestPlayback is PUT .../guest/playback, with the member route's
// semantics: the same anchor validation, revision rule, playable check (run
// with the host seat's session) and optional ended hint.
func (s *Server) partyGuestPlayback(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, true)
	if !ok {
		return
	}
	var body struct {
		EntryID      json.RawMessage `json:"entryId"`
		Playing      *bool           `json:"playing"`
		PositionMs   *int64          `json:"positionMs"`
		Revision     *uint64         `json:"revision"`
		AudioFormats []string        `json:"audioFormats"`
		Ended        *bool           `json:"ended"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	var entryID *string
	if body.Revision == nil || body.Playing == nil || body.PositionMs == nil || json.Unmarshal(body.EntryID, &entryID) != nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	ended := body.Ended != nil && *body.Ended
	if ended && entryID == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "ended")
		return
	}
	position := *body.PositionMs
	if position < 0 || position > maxPlaybackPositionMs || (entryID == nil && (*body.Playing || position != 0)) {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "positionMs")
		return
	}
	if !s.guestWriteAllowed(w, gp) {
		return
	}
	entries, _, source, status := s.guestRoomState(gp, *body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	if source != partySourceQueue {
		partyError(w, http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if entryID != nil {
		index := slices.IndexFunc(entries, func(entry partyEntry) bool { return entry.id == *entryID })
		if index == -1 {
			partyError(w, http.StatusNotFound)
			return
		}
		track, hostAuth, visible := s.guestHostVisibleTrack(w, ctx, gp, entries[index].trackID)
		if !visible {
			return
		}
		plan, err := s.resolvePartyAudio(ctx, hostAuth, track, newPlaybackFormats(body.AudioFormats), 0)
		if guestUpstreamError(w, err) {
			return
		}
		if plan.Source.SourceID == "" {
			partyUnsupportedMedia(w)
			return
		}
		position = min(position, track.durationMs)
	}
	snapshot, status := s.guestCommitEdit(gp, *body.Revision, func(room *partyRoom) int {
		return s.parties.applyPartyPlaybackLocked(room, entryID, *body.Playing, position, ended)
	})
	writeGuestEditResult(w, snapshot, status)
}
