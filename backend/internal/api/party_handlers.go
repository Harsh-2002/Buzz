package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

const partyCheckTimeout = 5 * time.Second

func (s *Server) registerPartyRoutes(mux *http.ServeMux) {
	const rooms = "/api/v1/party/rooms"
	const room = rooms + "/{roomID}"
	mux.HandleFunc("POST "+rooms, s.partyCreate)
	mux.HandleFunc("POST "+room+"/join", s.partyJoin)
	mux.HandleFunc("GET "+room, s.partyGet)
	mux.HandleFunc("GET "+room+"/events", s.partyEvents)
	mux.HandleFunc("GET "+room+"/entries/{entryID}/audio", s.partyAudioNegotiate)
	mux.HandleFunc("GET "+room+"/entries/{entryID}/stream", s.partyAudio)
	mux.HandleFunc("POST "+room+"/queue", s.partyQueue)
	mux.HandleFunc("POST "+room+"/queue/batch", s.partyQueueBatch)
	mux.HandleFunc("DELETE "+room+"/queue/{entryID}", s.partyQueueDelete)
	mux.HandleFunc("PUT "+room+"/queue/{entryID}/position", s.partyQueuePosition)
	mux.HandleFunc("PUT "+room+"/playback", s.partyPlayback)
	mux.HandleFunc("PUT "+room+"/settings", s.partySettings)
	mux.HandleFunc("POST "+room+"/invite", s.partyInvite)
	mux.HandleFunc("DELETE "+room+"/members/{memberID}", s.partyMemberDelete)
	mux.HandleFunc("PUT "+room+"/host", s.partyHostTransfer)
	mux.HandleFunc("DELETE "+room, s.partyEnd)
	s.registerPartyGuestRoutes(mux)
}

func (s *Server) checkPartyAuth(ctx context.Context, auth *sessionAuth) error {
	me, err := s.jellyfin.Me(ctx, auth.Session.Token, auth.Session.DeviceID)
	if err != nil {
		return err
	}
	if me.ID != auth.Session.UserID {
		return jellyfin.ErrUnauthorized
	}
	if me.Policy.IsDisabled || !me.Policy.EnableMediaPlayback {
		return jellyfin.ErrForbidden
	}
	return nil
}

func (s *Server) authorizeParty(w http.ResponseWriter, ctx context.Context, auth *sessionAuth) bool {
	err := s.checkPartyAuth(ctx, auth)
	if errors.Is(err, jellyfin.ErrForbidden) {
		s.parties.removeSession(auth.Session.ID)
	}
	return !s.handleUpstreamError(w, auth, err)
}

// partyDisplayName is the name other signed-in members see for a signed-in
// member: the profile name when there is one, and only then the Jellyfin name.
// profile reports whether it is a profile name: guests are shown only profile
// names (a member without one is "Listener" to them). A store failure falls
// back to the Jellyfin name.
func (s *Server) partyDisplayName(ctx context.Context, auth *sessionAuth) (name string, profile bool) {
	if prefs, err := s.store.GetProfile(ctx, auth.Session.ServerID, auth.Session.UserID); err == nil {
		if name := partyCleanDisplayName(prefs.DisplayName); name != "" {
			return name, true
		}
	}
	return auth.Session.UserName, false
}

func (s *Server) partyCreate(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body partyCreateBody
	if !readOptionalPartyJSON(w, r, &body) {
		return
	}
	// The first guest design's fields fail loudly: an older client must not
	// silently get a private room.
	if body.Access != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "access")
		return
	}
	if body.Audio != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "audio")
		return
	}
	name := ""
	if body.Name != nil {
		var valid bool
		if name, valid = partyValidRoomName(*body.Name); !valid {
			partyError(w, http.StatusBadRequest)
			return
		}
	}
	public := false
	if body.Visibility != nil {
		var valid bool
		if public, valid = parseVisibility(*body.Visibility); !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "visibility")
			return
		}
	}
	minutes := partyGuestLinkDefaultMinutes
	if public {
		if !requireGuestAck(w, body.GuestAcknowledgement) {
			return
		}
		if minutes, ok = validGuestMinutes(w, body.GuestLinkMinutes); !ok {
			return
		}
	} else if body.GuestLinkMinutes != nil || body.GuestAcknowledgement != nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	source, ok := parsePartyCreateSource(w, body.Source)
	if !ok {
		return
	}
	seed, ok := parsePartyQueueSeed(w, body.Queue)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	now := s.now()
	lifetime := min(partyRoomTTL, auth.Session.ExpiresAt.Sub(now), auth.Session.IdleExpiresAt.Sub(now))
	if lifetime <= 0 || !s.partySessionExists(ctx, auth) {
		partyError(w, http.StatusUnauthorized)
		return
	}
	if source == partySourceRadio && !s.parties.radioEnabled {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Live Radio is unavailable.", 0, "")
		return
	}
	displayName, hasProfile := s.partyDisplayName(ctx, auth)
	var seedTracks map[string]partyTrack
	if seed != nil && len(seed.trackIDs) > 0 {
		seedEntries := make([]partyEntry, len(seed.trackIDs))
		for index, trackID := range seed.trackIDs {
			seedEntries[index] = partyEntry{trackID: trackID}
		}
		var err error
		seedTracks, err = s.partyVisibleTracks(ctx, auth, seedEntries)
		if err != nil {
			s.handlePartyTracksError(w, auth, err)
			return
		}
		for _, trackID := range seed.trackIDs {
			if seedTracks[trackID].dto == nil {
				partyError(w, http.StatusNotFound)
				return
			}
		}
	}
	p := &s.parties
	p.mu.Lock()
	for id := range p.rooms {
		p.lookup(id, now)
	}
	if p.stopped || len(p.rooms) >= maxPartyRooms {
		p.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if p.isRevokedLocked(auth.Session.ID) {
		p.mu.Unlock()
		partyError(w, http.StatusUnauthorized)
		return
	}
	if p.countHostRooms(auth.Session.UserID) >= maxPartyRoomsPerHost {
		p.mu.Unlock()
		partyLimitError(w)
		return
	}
	if public && p.countPublicRooms() >= maxPartyPublicRooms {
		p.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	room, invite := p.create(auth.Session.ID, auth.Session.UserID, displayName, now, lifetime)
	room.members[0].profile = hasProfile
	if name != "" {
		room.name, room.autoName = name, false
	}
	if source == partySourceRadio {
		room.source = partySourceRadio
	}
	if seed != nil {
		room.entries = make([]partyEntry, 0, len(seed.trackIDs))
		hostMember := &room.members[0]
		for _, trackID := range seed.trackIDs {
			room.entries = append(room.entries, newPartyQueueEntry(trackID, hostMember.id, hostMember.name, seedTracks[trackID].dto))
		}
		room.context = clonePartyContext(seed.context)
		if seed.currentIndex != nil && len(room.entries) > 0 {
			selected := room.entries[*seed.currentIndex]
			track := seedTracks[seed.trackIDs[*seed.currentIndex]]
			position := min(seed.positionMs, track.durationMs)
			entryID := selected.id
			playing := seed.playing && source == partySourceQueue
			room.playback = partyPlayback{
				EntryID: &entryID, Playing: playing, PositionMs: position, AnchoredAt: now.UTC(),
			}
		} else {
			room.playback = partyPlayback{AnchoredAt: now.UTC()}
		}
	}
	p.rearmPartyAdvanceLocked(room)
	guestInvite := ""
	if public {
		guestInvite = s.makePublic(room, minutes, now)
		// Creation persisted the private shell; the public link is a
		// second committed change with no revision bump.
		p.schedulePersistLocked(room.id)
	}
	snapshot := room.view(auth.Session.ID).snapshot(seedTracks, now)
	expires := room.guestExpiresAt
	roomID := room.id
	p.mu.Unlock()
	if !public {
		writeJSON(w, http.StatusCreated, struct {
			Room   partySnapshot `json:"room"`
			Invite string        `json:"invite"`
		}{Room: snapshot, Invite: invite})
		return
	}
	s.logGuest("made_public", roomID, "", r)
	writeJSON(w, http.StatusCreated, struct {
		Room           partySnapshot `json:"room"`
		Invite         string        `json:"invite"`
		GuestInvite    string        `json:"guestInvite"`
		GuestURL       string        `json:"guestUrl"`
		GuestExpiresAt time.Time     `json:"guestExpiresAt"`
	}{Room: snapshot, Invite: invite, GuestInvite: guestInvite, GuestURL: s.guestURL(roomID, guestInvite),
		GuestExpiresAt: expires.UTC()})
}

func (s *Server) partyJoin(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Invite string `json:"invite"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	p := &s.parties
	needsSession := false
	p.mu.Lock()
	room := p.lookup(roomID, s.now())
	if room == nil {
		p.mu.Unlock()
		partyError(w, http.StatusNotFound)
		return
	}
	if room.memberBySession(sessionID) == nil {
		needsSession = true
		if !room.accepts(body.Invite, s.now()) || room.memberBarred(auth.Session.UserID) {
			p.mu.Unlock()
			partyError(w, http.StatusNotFound)
			return
		}
		if len(room.members) >= maxPartyMembers {
			p.mu.Unlock()
			partyError(w, http.StatusConflict)
			return
		}
	}
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	// Session existence is checked outside the room lock: store.GetSession is
	// SQLite I/O and the single connection must not wait behind room state.
	// An idempotent retry by an existing member skips it.
	if needsSession && !s.partySessionExists(ctx, auth) {
		partyError(w, http.StatusUnauthorized)
		return
	}
	shownName, hasProfile := s.partyDisplayName(ctx, auth)
	memberName := partyMemberName(shownName)
	p.mu.Lock()
	room = p.lookup(roomID, s.now())
	if room == nil {
		p.mu.Unlock()
		partyError(w, http.StatusNotFound)
		return
	}
	if p.isRevokedLocked(sessionID) {
		p.mu.Unlock()
		partyError(w, http.StatusUnauthorized)
		return
	}
	if room.memberBySession(sessionID) == nil {
		// The invite may have rotated, and the account been removed, while
		// authorization was in flight.
		if !room.accepts(body.Invite, s.now()) || room.memberBarred(auth.Session.UserID) {
			p.mu.Unlock()
			partyError(w, http.StatusNotFound)
			return
		}
		if len(room.members) >= maxPartyMembers {
			p.mu.Unlock()
			partyError(w, http.StatusConflict)
			return
		}
		member := partyMember{
			id: "mem_" + randomToken(16), sessionID: sessionID, userID: auth.Session.UserID, name: memberName, profile: hasProfile,
		}
		member.joinedID = room.seatMemberRecord(auth.Session.UserID, memberName, s.now()).id
		room.members = append(room.members, member)
		room.bump()
	}
	view := room.view(sessionID)
	p.mu.Unlock()
	s.writePartySnapshot(w, ctx, auth, view)
}

func (s *Server) partyGet(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	roomID := r.PathValue("roomID")
	view, status := s.partyRead(roomID, auth.Session.ID, false, nil)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if s.authorizeParty(w, ctx, auth) {
		s.writePartySnapshot(w, ctx, auth, view)
	}
}

func (s *Server) writePartySnapshot(w http.ResponseWriter, ctx context.Context, auth *sessionAuth, view partyView) {
	tracks, err := s.partyVisibleTracks(ctx, auth, view.entries)
	if err != nil {
		s.handlePartyTracksError(w, auth, err)
		return
	}
	// Recheck membership, but capture the member ID under the lock. The member
	// slice is mutated by concurrent join/remove, so the pointer must not
	// escape the critical section.
	s.parties.mu.Lock()
	room, status := s.partyAccess(view.id, auth.Session.ID, false, nil)
	memberID := ""
	if room != nil {
		if member := room.memberBySession(auth.Session.ID); member != nil {
			memberID = member.id
		}
	}
	s.parties.mu.Unlock()
	if room == nil {
		partyError(w, status)
		return
	}
	if memberID == "" || memberID != view.you {
		// The caller left or was removed while the snapshot was rendered.
		partyError(w, http.StatusConflict)
		return
	}
	// Use the captured queue with the same visibility check. A concurrent
	// append is delivered by the revision stream and a subsequent snapshot.
	writeJSON(w, http.StatusOK, view.snapshot(tracks, s.now()))
}

// handlePartyTracksError renders a queue-visibility failure. A snapshot with
// every track redacted would lie about the room when the catalog or upstream is
// merely unavailable, so build/upstream failures surface as errors instead.
func (s *Server) handlePartyTracksError(w http.ResponseWriter, auth *sessionAuth, err error) {
	switch {
	case errors.Is(err, jellyfin.ErrUnauthorized):
		s.sessionRevoked(w, auth)
	case errors.Is(err, catalog.ErrNoMusicLibrary), errors.Is(err, catalog.ErrLibraryNotVisible):
		partyError(w, http.StatusNotFound)
	default:
		s.handleCatalogError(w, err)
	}
}

// partyRenderableTracks resolves the caller's view of queue entries, reporting
// a catalog or upstream failure instead of returning an empty redacted map that
// would make the edit snapshot look like every track became invisible.
func (s *Server) partyRenderableTracks(w http.ResponseWriter, ctx context.Context, auth *sessionAuth, entries []partyEntry) (map[string]partyTrack, bool) {
	tracks, err := s.partyVisibleTracks(ctx, auth, entries)
	if err != nil {
		s.handlePartyTracksError(w, auth, err)
		return nil, false
	}
	return tracks, true
}

func (s *Server) partyQueue(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		TrackID  string  `json:"trackId"`
		Revision *uint64 `json:"revision"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	if !catalog.ValidID(body.TrackID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid track.", 0, "trackId")
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	view, status := s.partyRead(roomID, sessionID, false, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	if !view.callerIsHost() && !view.settings.MembersCanAdd {
		writeAPIError(w, http.StatusForbidden, "forbidden", "The host has turned off member queue changes.", 0, "")
		return
	}
	if len(view.entries) >= maxPartyEntries {
		partyError(w, http.StatusConflict)
		return
	}
	entry := partyEntry{id: "entry_" + randomToken(16), trackID: body.TrackID}
	entries := append(view.entries, entry)
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, err := s.partyVisibleTracks(ctx, auth, entries)
	if !s.requirePartyTrack(w, auth, tracks[body.TrackID], err) {
		return
	}
	s.commitPartyEdit(w, ctx, auth, roomID, false, body.Revision, tracks, func(room *partyRoom) int {
		member := room.memberBySession(sessionID)
		if member == nil {
			return http.StatusNotFound
		}
		if member.id != room.host && !room.settings.MembersCanAdd {
			return http.StatusForbidden
		}
		// Checked again under the lock: two people adding the same song at
		// once must not both land.
		if partyTrackQueued(room.entries, room.playback.EntryID, body.TrackID) {
			return partyStatusAlreadyQueued
		}
		entry.addedBy = member.id
		entry.addedByName = member.name
		// Guests (now or later) see only these captured strings, never the
		// track.
		if dto := tracks[body.TrackID].dto; dto != nil {
			entry.title, entry.artist, entry.durationMs = guestEntryStrings(dto)
		}
		room.entries = append(room.entries, entry)
		return http.StatusOK
	})
}

func (s *Server) partyPlayback(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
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
	formats := newPlaybackFormats(body.AudioFormats)
	position := *body.PositionMs
	if position < 0 || position > maxPlaybackPositionMs || (entryID == nil && (*body.Playing || position != 0)) {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "positionMs")
		return
	}
	// Any member may write the shared playback anchor (Jam): the selected
	// entry is checked against the caller's own visibility and formats,
	// exactly as a queue add is. Host-only controls stay host-only.
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	view, status := s.partyRead(roomID, sessionID, false, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	if !view.callerIsHost() && !view.settings.MembersCanControl {
		writeAPIError(w, http.StatusForbidden, "forbidden", "The host has turned off member playback control.", 0, "")
		return
	}
	var selected string
	if view.source != partySourceQueue {
		partyError(w, http.StatusConflict)
		return
	}
	if entryID != nil {
		index := slices.IndexFunc(view.entries, func(entry partyEntry) bool { return entry.id == *entryID })
		if index == -1 {
			partyError(w, http.StatusNotFound)
			return
		}
		selected = view.entries[index].trackID
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, err := s.partyVisibleTracks(ctx, auth, view.entries)
	if selected != "" {
		track := tracks[selected]
		if !s.requirePartyTrack(w, auth, track, err) || !s.partyPlayable(w, ctx, auth, track, formats) {
			return
		}
		position = min(position, track.durationMs)
	} else if errors.Is(err, jellyfin.ErrUnauthorized) {
		s.sessionRevoked(w, auth)
		return
	}
	s.commitPartyEdit(w, ctx, auth, roomID, false, body.Revision, tracks, func(room *partyRoom) int {
		member := room.memberBySession(sessionID)
		if member == nil {
			return http.StatusNotFound
		}
		if member.id != room.host && !room.settings.MembersCanControl {
			return http.StatusForbidden
		}
		return s.parties.applyPartyPlaybackLocked(room, entryID, *body.Playing, position, ended)
	})
}

func (s *Server) partySettings(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Source               json.RawMessage `json:"source"`
		Revision             *uint64         `json:"revision"`
		Name                 *string         `json:"name"`
		MembersCanAdd        *bool           `json:"membersCanAdd"`
		MembersCanControl    *bool           `json:"membersCanControl"`
		GuestAudio           *bool           `json:"guestAudio"`
		Visibility           *string         `json:"visibility"`
		GuestAcknowledgement *bool           `json:"guestAcknowledgement"`
		GuestLinkMinutes     *int            `json:"guestLinkMinutes"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	hasOther := body.Name != nil || body.MembersCanAdd != nil || body.MembersCanControl != nil ||
		body.GuestAudio != nil || body.Source != nil
	if (body.Visibility == nil && !hasOther) || (hasOther && body.Revision == nil) ||
		(body.Visibility == nil && (body.GuestAcknowledgement != nil || body.GuestLinkMinutes != nil)) {
		partyError(w, http.StatusBadRequest)
		return
	}
	var source partySource
	if body.Source != nil {
		var name string
		if err := json.Unmarshal(body.Source, &name); err != nil || (name != "queue" && name != "radio") {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose Queue or Live Radio.", 0, "source")
			return
		}
		if name == "radio" {
			source = partySourceRadio
		}
	}
	name := ""
	if body.Name != nil {
		var valid bool
		if name, valid = partyValidRoomName(*body.Name); !valid {
			partyError(w, http.StatusBadRequest)
			return
		}
	}
	wantPublic := false
	if body.Visibility != nil {
		var valid bool
		if wantPublic, valid = parseVisibility(*body.Visibility); !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "visibility")
			return
		}
	}
	// A visibility change alone is not an optimistic edit: it is checked
	// against the room's current visibility, never its revision.
	var revision *uint64
	if hasOther {
		revision = body.Revision
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	view, status := s.partyRead(roomID, sessionID, true, revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	goingPublic := body.Visibility != nil && wantPublic && !view.public
	goingPrivate := body.Visibility != nil && !wantPublic && view.public
	minutes := partyGuestLinkDefaultMinutes
	switch {
	case goingPublic:
		if !requireGuestAck(w, body.GuestAcknowledgement) {
			return
		}
		if minutes, ok = validGuestMinutes(w, body.GuestLinkMinutes); !ok {
			return
		}
	case body.Visibility != nil && (body.GuestAcknowledgement != nil || body.GuestLinkMinutes != nil):
		// Only going public takes an acknowledgement or a lifetime.
		partyError(w, http.StatusBadRequest)
		return
	}
	if body.GuestAudio != nil && *body.GuestAudio {
		// Phone listening exists only in a public room. Turning it off is
		// always allowed; turning it on needs the room to end up public.
		finalPublic := view.public
		switch {
		case goingPublic:
			finalPublic = true
		case goingPrivate:
			finalPublic = false
		}
		if !finalPublic {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Guest phone listening needs a public room.", 0, "guestAudio")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	if body.Source != nil && source == partySourceRadio && !s.parties.radioEnabled {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Live Radio is unavailable.", 0, "")
		return
	}
	if !hasOther && !goingPublic && !goingPrivate {
		// Setting the visibility the room already has.
		s.writePartySnapshot(w, ctx, auth, view)
		return
	}
	tracks, ok := s.partyRenderableTracks(w, ctx, auth, view.entries)
	if !ok {
		return
	}
	var link partyLink
	s.commitPartyEditWith(w, ctx, auth, roomID, true, revision, tracks, &link, func(room *partyRoom) int {
		if goingPublic && !room.public && s.parties.countPublicRooms() >= maxPartyPublicRooms {
			return http.StatusServiceUnavailable
		}
		if body.Name != nil {
			room.name, room.autoName = name, false
		}
		if body.MembersCanAdd != nil {
			room.settings.MembersCanAdd = *body.MembersCanAdd
		}
		if body.MembersCanControl != nil {
			room.settings.MembersCanControl = *body.MembersCanControl
		}
		if body.Source != nil {
			room.setPartySourceLocked(source, s.now())
		}
		switch {
		case goingPublic && !room.public:
			link.invite = s.makePublic(room, minutes, s.now())
			link.expires = room.guestExpiresAt
			link.roomID = room.id
		case goingPrivate && room.public:
			s.parties.makePrivate(room)
		}
		if body.GuestAudio != nil {
			// Applied after a visibility change (which resets it), so one
			// request can go public with phone listening already on. The
			// commit's bump prunes guest streams when this turns off.
			room.settings.GuestAudio = *body.GuestAudio
		}
		return http.StatusOK
	})
	if link.invite != "" {
		s.logGuest("made_public", roomID, "", r)
	} else if goingPrivate {
		s.logGuest("made_private", roomID, "", r)
	}
	if body.GuestAudio != nil && *body.GuestAudio != view.settings.GuestAudio {
		s.logGuest("audio_toggled", roomID, "", r)
	}
}

func (s *Server) partyInvite(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Revision *uint64 `json:"revision"`
	}
	if !readOptionalPartyJSON(w, r, &body) {
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	if _, status := s.partyRead(roomID, sessionID, true, body.Revision); status != http.StatusOK {
		partyError(w, status)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	invite := randomToken(32)
	s.parties.mu.Lock()
	room, status := s.partyAccess(roomID, sessionID, true, body.Revision)
	if room == nil {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	if ctx.Err() != nil {
		s.parties.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	room.inviteHash = hashToken(invite)
	// Rotation is a room change: bump so every open event stream refreshes and
	// a second host tab knows its displayed invite may be stale. The secret
	// itself never appears in a snapshot.
	room.bump()
	s.parties.schedulePersistUrgentLocked(room.id)
	revision := room.revision
	s.parties.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Invite   string `json:"invite"`
		Revision uint64 `json:"revision"`
	}{Invite: invite, Revision: revision})
}

func (s *Server) partyQueueDelete(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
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
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	entryID := r.PathValue("entryID")
	view, status := s.partyRead(roomID, sessionID, false, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	index := slices.IndexFunc(view.entries, func(entry partyEntry) bool { return entry.id == entryID })
	if index == -1 {
		partyError(w, http.StatusNotFound)
		return
	}
	if !view.callerIsHost() {
		if view.entries[index].addedBy != view.you {
			partyError(w, http.StatusForbidden)
			return
		}
		if view.playback.EntryID != nil && *view.playback.EntryID == entryID {
			partyError(w, http.StatusForbidden)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, ok := s.partyRenderableTracks(w, ctx, auth, view.entries)
	if !ok {
		return
	}
	s.commitPartyEdit(w, ctx, auth, roomID, false, body.Revision, tracks, func(room *partyRoom) int {
		index := slices.IndexFunc(room.entries, func(entry partyEntry) bool { return entry.id == entryID })
		if index == -1 {
			return http.StatusNotFound
		}
		member := room.memberBySession(sessionID)
		if member == nil {
			return http.StatusNotFound
		}
		isHost := member.id == room.host
		if !isHost && room.entries[index].addedBy != member.id {
			return http.StatusForbidden
		}
		current := room.playback.EntryID != nil && *room.playback.EntryID == entryID
		if current && !isHost {
			return http.StatusForbidden
		}
		room.entries = slices.Delete(room.entries, index, index+1)
		if current {
			room.cancelAudio("")
			room.playback = partyPlayback{AnchoredAt: s.now().UTC()}
		}
		return http.StatusOK
	})
}

func (s *Server) partyQueuePosition(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Revision *uint64 `json:"revision"`
		Index    *int    `json:"index"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil || body.Index == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	entryID := r.PathValue("entryID")
	view, status := s.partyRead(roomID, sessionID, true, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	index := slices.IndexFunc(view.entries, func(entry partyEntry) bool { return entry.id == entryID })
	if index == -1 {
		partyError(w, http.StatusNotFound)
		return
	}
	if *body.Index < 0 || *body.Index >= len(view.entries) {
		partyRangeError(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, ok := s.partyRenderableTracks(w, ctx, auth, view.entries)
	if !ok {
		return
	}
	s.commitPartyEdit(w, ctx, auth, roomID, true, body.Revision, tracks, func(room *partyRoom) int {
		from := slices.IndexFunc(room.entries, func(entry partyEntry) bool { return entry.id == entryID })
		if from == -1 {
			return http.StatusNotFound
		}
		if *body.Index >= len(room.entries) {
			return http.StatusBadRequest
		}
		entry := room.entries[from]
		moved := slices.Delete(slices.Clone(room.entries), from, from+1)
		moved = slices.Insert(moved, *body.Index, entry)
		room.entries = moved
		return http.StatusOK
	})
}

func (s *Server) partyMemberDelete(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Revision *uint64 `json:"revision"`
	}
	if !readOptionalPartyJSON(w, r, &body) {
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	memberID := r.PathValue("memberID")
	// Removing someone is moderation, not an optimistic edit. In a public room
	// it tolerates revision drift (the host's view may be stale for reasons
	// that do not matter here), so it neither requires nor checks a revision.
	// A private room keeps the strict contract.
	revision := body.Revision
	if s.partyToleratesDrift(roomID, sessionID) {
		revision = nil
	} else if revision == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	view, status := s.partyRead(roomID, sessionID, false, revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	isHost := view.callerIsHost()
	if !isHost && memberID != "me" {
		partyError(w, http.StatusForbidden)
		return
	}
	if isHost && memberID != "me" {
		if memberID == view.you {
			partyError(w, http.StatusBadRequest)
			return
		}
		if !slices.ContainsFunc(view.members, func(member partyMemberDTO) bool { return member.ID == memberID }) {
			partyError(w, http.StatusNotFound)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	removedGuest := ""
	s.parties.mu.Lock()
	room, status := s.partyAccess(roomID, sessionID, false, revision)
	if room == nil {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	if ctx.Err() != nil {
		s.parties.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	member := room.memberBySession(sessionID)
	if member == nil {
		s.parties.mu.Unlock()
		partyError(w, http.StatusNotFound)
		return
	}
	if member.id == room.host {
		if memberID == "me" {
			s.parties.end(room)
			s.parties.mu.Unlock()
			writeNoContent(w)
			return
		}
		target := room.memberByID(memberID)
		if target == nil {
			s.parties.mu.Unlock()
			partyError(w, http.StatusNotFound)
			return
		}
		if target.id == member.id {
			s.parties.mu.Unlock()
			partyError(w, http.StatusBadRequest)
			return
		}
		if target.guest {
			removedGuest = target.id
		}
		s.parties.removeMemberWithReason(room, *target, true, guestEndRemoved)
		room.bump()
	} else {
		if memberID != "me" {
			s.parties.mu.Unlock()
			partyError(w, http.StatusForbidden)
			return
		}
		s.parties.removeMember(room, *member, false)
		room.bump()
	}
	s.parties.mu.Unlock()
	if removedGuest != "" {
		s.logGuest("removed", roomID, removedGuest, r)
	}
	writeNoContent(w)
}

func (s *Server) partyHostTransfer(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Revision *uint64 `json:"revision"`
		MemberID string  `json:"memberId"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil || body.MemberID == "" {
		partyError(w, http.StatusBadRequest)
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	view, status := s.partyRead(roomID, sessionID, true, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	if body.MemberID == view.you {
		partyError(w, http.StatusBadRequest)
		return
	}
	if !slices.ContainsFunc(view.members, func(member partyMemberDTO) bool { return member.ID == body.MemberID }) {
		partyError(w, http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, ok := s.partyRenderableTracks(w, ctx, auth, view.entries)
	if !ok {
		return
	}
	s.commitPartyEdit(w, ctx, auth, roomID, true, body.Revision, tracks, func(room *partyRoom) int {
		target := room.memberByID(body.MemberID)
		if target == nil {
			return http.StatusNotFound
		}
		if target.id == room.host || target.guest {
			return http.StatusBadRequest
		}
		room.host = target.id
		s.parties.schedulePersistUrgentLocked(room.id)
		return http.StatusOK
	})
}

// partyToleratesDrift reports whether the caller is a member of a live public
// room, where moderation ignores the room revision. A switch of visibility
// between this check and the edit only makes the strict check apply or not for
// that one request; neither answer reveals anything.
func (s *Server) partyToleratesDrift(roomID, sessionID string) bool {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room := s.parties.lookup(roomID, s.now())
	if room == nil || !room.public {
		return false
	}
	member := room.memberBySession(sessionID)
	return member != nil && !member.guest
}

func samePartyEntry(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// partyLink carries a freshly minted public link out of an edit, so the
// response can hand it to the host once.
type partyLink struct {
	roomID  string
	invite  string
	expires time.Time
}

func (s *Server) commitPartyEdit(w http.ResponseWriter, ctx context.Context, auth *sessionAuth, roomID string,
	hostOnly bool, revision *uint64, tracks map[string]partyTrack, edit func(*partyRoom) int) {
	s.commitPartyEditWith(w, ctx, auth, roomID, hostOnly, revision, tracks, nil, edit)
}

func (s *Server) commitPartyEditWith(w http.ResponseWriter, ctx context.Context, auth *sessionAuth, roomID string,
	hostOnly bool, revision *uint64, tracks map[string]partyTrack, link *partyLink, edit func(*partyRoom) int) {
	s.parties.mu.Lock()
	room, status := s.partyAccess(roomID, auth.Session.ID, hostOnly, revision)
	if room == nil {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	if ctx.Err() != nil {
		s.parties.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if status := edit(room); status != http.StatusOK {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	room.bump()
	snapshot := room.view(auth.Session.ID).snapshot(tracks, s.now())
	s.parties.mu.Unlock()
	if link != nil && link.invite != "" {
		// The only settings response that carries the new public link.
		writeJSON(w, http.StatusOK, struct {
			partySnapshot
			GuestInvite    string    `json:"guestInvite"`
			GuestURL       string    `json:"guestUrl"`
			GuestExpiresAt time.Time `json:"guestExpiresAt"`
		}{snapshot, link.invite, s.guestURL(link.roomID, link.invite), link.expires.UTC()})
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) partyEnd(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	if _, status := s.partyRead(roomID, sessionID, true, nil); status != http.StatusOK {
		partyError(w, status)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	s.parties.mu.Lock()
	room, status := s.partyAccess(roomID, sessionID, true, nil)
	if room != nil {
		s.parties.end(room)
	}
	s.parties.mu.Unlock()
	if room == nil {
		partyError(w, status)
		return
	}
	writeNoContent(w)
}

func partyError(w http.ResponseWriter, status int) {
	switch status {
	case http.StatusBadRequest:
		writeAPIError(w, status, "invalid_request", "Check the request.", 0, "")
	case http.StatusUnauthorized:
		writeAPIError(w, status, "unauthenticated", "Sign in to continue.", 0, "")
	case http.StatusForbidden:
		writeAPIError(w, status, "forbidden", "Only the host can do that.", 0, "")
	case http.StatusConflict:
		writeAPIError(w, status, "conflict", "The room is full or has changed.", 0, "")
	case http.StatusServiceUnavailable:
		writeAPIError(w, status, "unavailable", "Party rooms are temporarily unavailable.", 2, "")
	case partyStatusInPersonOnly:
		writeAPIError(w, http.StatusConflict, "in_person_only", "This room plays on the host's speaker.", 0, "")
	case partyStatusAlreadyQueued:
		writeAPIError(w, http.StatusConflict, "already_queued", "That song is already in the queue.", 0, "trackId")
	default:
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
	}
}

func partyLimitError(w http.ResponseWriter) {
	writeAPIError(w, http.StatusConflict, "conflict",
		"You can host a limited number of rooms. End one before creating another.", 0, "")
}

func partyRangeError(w http.ResponseWriter) {
	writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid queue position.", 0, "index")
}

func readPartyJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodePartyJSON(w, r, dst, false)
}

func readOptionalPartyJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodePartyJSON(w, r, dst, true)
}

// partyBodyTimeoutDefault bounds how long a client may take to send one small
// party request body, so a stalled body cannot hold a connection and goroutine
// (the join route is unauthenticated). partyBodyTimeout overrides it in tests.
const partyBodyTimeoutDefault = 10 * time.Second

var partyBodyTimeout atomic.Int64

var errTrailingJSON = errors.New("unexpected data after the JSON value")

func decodePartyJSON(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	if err := decodePartyJSONErr(w, r, dst, optional); err != nil {
		writeJSONReadError(w, err)
		return false
	}
	return true
}

// decodePartyJSONErr decodes a bounded JSON body under a read deadline and
// returns the error instead of writing it, for callers that must account for a
// failed request before answering.
func decodePartyJSONErr(w http.ResponseWriter, r *http.Request, dst any, optional bool) error {
	timeout := time.Duration(partyBodyTimeout.Load())
	if timeout <= 0 {
		timeout = partyBodyTimeoutDefault
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(timeout))
	err := decodePartyBody(w, r, dst, optional)
	if err == nil {
		// The body is consumed: lift the deadline so it cannot fire during the
		// rest of the handler. On an error it stays, so that answering the
		// request cannot wait on a client that stopped sending: the server
		// discards the unread body under it and then closes the connection.
		_ = controller.SetReadDeadline(time.Time{})
	}
	return err
}

func decodePartyBody(w http.ResponseWriter, r *http.Request, dst any, optional bool) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	err := decoder.Decode(dst)
	if optional && errors.Is(err, io.EOF) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			err = errTrailingJSON
		}
		return err
	}
	return nil
}
