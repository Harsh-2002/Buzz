package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// Party room persistence. Rooms live in memory exactly as before (the
// room lock and every handler are unchanged); this file adds a
// write-through snapshot layer so a graceful restart — a deploy taking
// seconds — is invisible to a running party.
//
// Design:
//   - Every committed room change (a revision bump) marks the room
//     dirty. A single writer goroutine snapshots dirty rooms under the
//     lock (a deep copy), then writes each room's whole snapshot to
//     SQLite outside the lock in one transaction. A burst coalesces:
//     the writer waits a short debounce, so many bumps become one
//     transaction per room. Room ends are urgent deletes.
//   - A graceful shutdown (SIGTERM) flushes synchronously: StopPartyRooms
//     snapshots every live room with down_at set, stops the writer,
//     then writes. Nothing accepted before the stop is lost.
//   - SIGKILL can only lose the unflushed tail: writes still inside the
//     debounce window (partyPersistDebounce) plus at most one in-flight
//     transaction (which is atomic — the previous snapshot stands).
//     An end inside that window may resurrect on the next start; the
//     window is the stated bound. Security writes (creation, bans and
//     lifts, link mint/rotate/withdraw, invite rotation, host transfer)
//     bypass the debounce and flush urgently, narrowing their loss
//     window to one writer latency.
//   - Restore runs synchronously in New, before the HTTP server serves,
//     so no party route can observe a half-restored map: member routes
//     answer 503 until restored=true. Expired rooms, expired/idle guest
//     sessions and seats whose app session is gone are dropped (a room
//     whose host seat is gone ends and its rows are deleted).
//   - Every restored room's revision is bumped by one, so a client
//     holding the pre-restart revision refetches instead of trusting a
//     stale snapshot. Presence starts offline: seats are offline until
//     an SSE stream reconnects, exactly like a fresh join.
//   - Playback downtime rule: the outage is measured to the graceful
//     down_at (or, after a crash, to the last saved_at — the janitor
//     touches playing rooms every sweep, bounding that error to one
//     sweep interval). A short outage (<= 2 minutes) continues as if
//     nothing happened: the anchor is projected to now, catching up
//     through entries that ended meanwhile. A longer outage restores
//     paused at the position projected at down_at: a party must not
//     play into the void while nobody was there.
//   - Only hashes persist, exactly as in memory: invite hashes, guest
//     link hash, identity/cookie hashes, guest cookie-token hashes and
//     app session IDs (identifiers, not secrets — the sessions table
//     already stores them). Search tokens and the guest-end ring are
//     runtime only and are dropped across a restart.

const (
	partyPersistDebounce    = 250 * time.Millisecond
	partyPersistWritePeriod = 10 * time.Second
	// partyRestoreShortOutage bounds the seamless catch-up: at most two
	// minutes of downtime are played through; longer restores paused.
	partyRestoreShortOutage = 2 * time.Minute
)

func partyContextJSON(ctx *deviceContext) string {
	if ctx == nil {
		return ""
	}
	data, err := json.Marshal(ctx)
	if err != nil {
		return ""
	}
	return string(data)
}

func partyContextFromJSON(raw string) *deviceContext {
	if raw == "" {
		return nil
	}
	var ctx deviceContext
	if err := json.Unmarshal([]byte(raw), &ctx); err != nil {
		return nil
	}
	return sanitizeDeviceContext(&ctx)
}

// snapshotPartyRoomLocked deep-copies a room into its persisted form.
// The caller holds the party lock.
func (p *partyRooms) snapshotPartyRoomLocked(room *partyRoom, savedAt, downAt time.Time) store.PartyRoomRecord {
	rec := store.PartyRoomRecord{
		ID: room.id, Name: room.name, HostID: room.host, Revision: room.revision,
		Presence: room.presence, CreatedAt: room.createdAt, ExpiresAt: room.expiresAt,
		MembersCanAdd: room.settings.MembersCanAdd, MembersCanControl: room.settings.MembersCanControl,
		GuestAudio: room.settings.GuestAudio, RadioSource: room.source == partySourceRadio,
		ContextJSON:     partyContextJSON(room.context),
		PlaybackPlaying: room.playback.Playing, PlaybackPositionMs: room.playback.PositionMs,
		PlaybackAnchoredAt: room.playback.AnchoredAt, InviteHash: room.inviteHash,
		Public: room.public, AutoName: room.autoName, HostLabel: room.hostLabel,
		GuestHash: room.guestHash, GuestExpiresAt: room.guestExpiresAt, GuestMintedAt: room.guestMintedAt,
		GuestMax: room.guestMax, SavedAt: savedAt, DownAt: downAt,
	}
	if room.playback.EntryID != nil {
		rec.PlaybackEntryID = *room.playback.EntryID
	}
	for _, member := range room.members {
		rec.Members = append(rec.Members, store.PartyMemberRecord{
			MemberID: member.id, SessionID: member.sessionID, UserID: member.userID,
			Name: member.name, Guest: member.guest, JoinedID: member.joinedID, Profile: member.profile,
		})
	}
	for _, entry := range room.entries {
		rec.Entries = append(rec.Entries, store.PartyEntryRecord{
			EntryID: entry.id, TrackID: entry.trackID, AddedBy: entry.addedBy,
			AddedByName: entry.addedByName, Title: entry.title, Artist: entry.artist,
			DurationMs: entry.durationMs,
		})
	}
	for _, joined := range room.joined {
		rec.Joined = append(rec.Joined, store.PartyJoinedRecord{
			JoinedID: joined.id, Guest: joined.guest, Name: joined.name, UserID: joined.userID,
			IdentityHash: joined.identityHash, CookieHashes: slices.Clone(joined.cookieHashes),
			First: joined.first, Last: joined.last, Banned: joined.banned, BanSeq: joined.banSeq,
		})
	}
	for tokenHash, gs := range p.guests {
		if gs.roomID != room.id {
			continue
		}
		rec.GuestSessions = append(rec.GuestSessions, store.PartyGuestSessionRecord{
			TokenHash: tokenHash, SessionID: gs.id, MemberID: gs.memberID,
			ExpiresAt: gs.expiresAt, IdleExpiresAt: gs.idleExpiresAt,
		})
	}
	slices.SortFunc(rec.GuestSessions, func(a, b store.PartyGuestSessionRecord) int {
		return strings.Compare(a.SessionID, b.SessionID)
	})
	// Zero times stay zero through millisOrZero in the store.
	if room.createdAt.IsZero() {
		rec.CreatedAt = room.expiresAt.Add(-partyRoomTTL)
	}
	return rec
}

// schedulePersistLocked marks a room for the debounced writer. The
// caller holds the party lock; this never does I/O.
func (p *partyRooms) schedulePersistLocked(roomID string) {
	if !p.persistEnabled || p.store == nil || p.stopped {
		return
	}
	if p.persistDirty == nil {
		p.persistDirty = make(map[string]struct{})
	}
	p.persistDirty[roomID] = struct{}{}
	delete(p.persistDeleted, roomID)
	if p.persistTimer == nil {
		p.persistTimer = time.AfterFunc(partyPersistDebounce, func() { p.wakePersist() })
	}
}

// schedulePersistUrgentLocked marks a room and wakes the writer now,
// without the debounce wait. Used at creation so a room exists in
// SQLite from birth (burst coalescing still applies to later edits).
func (p *partyRooms) schedulePersistUrgentLocked(roomID string) {
	if !p.persistEnabled || p.store == nil || p.stopped {
		return
	}
	if p.persistDirty == nil {
		p.persistDirty = make(map[string]struct{})
	}
	p.persistDirty[roomID] = struct{}{}
	delete(p.persistDeleted, roomID)
	p.wakePersist()
}

// schedulePartyDeleteLocked queues an urgent delete for an ended room.
// The caller holds the party lock.
func (p *partyRooms) schedulePartyDeleteLocked(roomID string) {
	if !p.persistEnabled || p.store == nil || p.stopped {
		return
	}
	if p.persistDeleted == nil {
		p.persistDeleted = make(map[string]struct{})
	}
	p.persistDeleted[roomID] = struct{}{}
	delete(p.persistDirty, roomID)
	p.wakePersist()
}

func (p *partyRooms) wakePersist() {
	if p.persistWake == nil {
		return
	}
	select {
	case p.persistWake <- struct{}{}:
	default:
	}
}

func (p *partyRooms) startPartyPersistWriter() {
	if !p.persistEnabled || p.store == nil {
		return
	}
	p.persistWake = make(chan struct{}, 1)
	p.persistStop = make(chan struct{})
	p.persistWG.Add(1)
	go p.persistWriterLoop()
}

func (p *partyRooms) persistWriterLoop() {
	defer p.persistWG.Done()
	for {
		select {
		case <-p.persistStop:
			return
		case <-p.persistWake:
			p.drainPartyPersist()
		}
	}
}

// drainPartyPersist snapshots every dirty room under the lock, then
// writes outside it. A write failure requeues the room (bounded by the
// same debounce) so a transient SQLite error does not lose a room.
func (p *partyRooms) drainPartyPersist() {
	p.mu.Lock()
	if p.persistTimer != nil {
		p.persistTimer.Stop()
		p.persistTimer = nil
	}
	now := p.nowTime().UTC()
	var snapshots []store.PartyRoomRecord
	var dirtyIDs []string
	for id := range p.persistDirty {
		dirtyIDs = append(dirtyIDs, id)
	}
	clear(p.persistDirty)
	var deletedIDs []string
	for id := range p.persistDeleted {
		deletedIDs = append(deletedIDs, id)
	}
	clear(p.persistDeleted)
	for _, id := range dirtyIDs {
		if room := p.rooms[id]; room != nil {
			snapshots = append(snapshots, p.snapshotPartyRoomLocked(room, now, time.Time{}))
		}
	}
	p.mu.Unlock()

	if len(snapshots) == 0 && len(deletedIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), partyPersistWritePeriod)
	defer cancel()
	failed := make(map[string]struct{})
	for _, rec := range snapshots {
		if err := p.store.SavePartyRoom(ctx, rec); err != nil {
			failed[rec.ID] = struct{}{}
			p.logPersistError("save", rec.ID, err)
		}
	}
	for _, id := range deletedIDs {
		if err := p.store.DeletePartyRoom(ctx, id); err != nil {
			failed[id] = struct{}{}
			p.logPersistError("delete", id, err)
		}
	}
	if len(failed) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	for id := range failed {
		if _, deleted := p.persistDeleted[id]; deleted {
			continue
		}
		if p.persistDirty == nil {
			p.persistDirty = make(map[string]struct{})
		}
		p.persistDirty[id] = struct{}{}
	}
	if p.persistTimer == nil {
		p.persistTimer = time.AfterFunc(time.Second, func() { p.wakePersist() })
	}
}

func (p *partyRooms) logPersistError(op, roomID string, err error) {
	if p.logger != nil {
		p.logger.Warn("party persist "+op+" failed", "room_id", roomID, "error", err.Error())
	}
}

// shutdownPartyRooms is the graceful-stop path: streams close exactly
// as StopPartyRooms always closed them (guests get the final
// restart_or_unknown frame), but live rooms are flushed — down_at set —
// instead of ended, and queued deletes are honoured. It runs before
// the store is closed, synchronously.
func (s *Server) shutdownPartyRooms() {
	p := &s.parties
	p.mu.Lock()
	if p.shutdownDone {
		p.mu.Unlock()
		return
	}
	p.shutdownDone = true
	p.stopped = true
	if p.janitor != nil {
		p.janitor.Stop()
	}
	now := p.nowTime().UTC()
	var snapshots []store.PartyRoomRecord
	var deletedIDs []string
	if p.persistEnabled && p.store != nil {
		for id := range p.persistDeleted {
			deletedIDs = append(deletedIDs, id)
		}
		clear(p.persistDeleted)
		clear(p.persistDirty)
		if p.persistTimer != nil {
			p.persistTimer.Stop()
			p.persistTimer = nil
		}
		for _, room := range p.rooms {
			snapshots = append(snapshots, p.snapshotPartyRoomLocked(room, now, now))
		}
	}
	for _, room := range p.rooms {
		p.shutdownRoomLocked(room)
	}
	clear(p.rooms)
	clear(p.guests)
	clear(p.guestByID)
	if p.persistStop != nil && !p.persistStopped {
		p.persistStopped = true
		close(p.persistStop)
	}
	p.mu.Unlock()

	// The writer finishes any in-flight write before our flush, so a
	// stale snapshot can never land after a newer one.
	p.persistWG.Wait()

	if p.persistEnabled && p.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), partyPersistWritePeriod)
		defer cancel()
		for _, rec := range snapshots {
			if err := p.store.SavePartyRoom(ctx, rec); err != nil {
				p.logPersistError("flush", rec.ID, err)
			}
		}
		for _, id := range deletedIDs {
			if err := p.store.DeletePartyRoom(ctx, id); err != nil {
				p.logPersistError("flush-delete", id, err)
			}
		}
	}
}

// shutdownRoomLocked closes one room's streams and timers for a
// graceful stop without ending the room. The caller holds the lock.
func (p *partyRooms) shutdownRoomLocked(room *partyRoom) {
	if room.timer != nil {
		room.timer.Stop()
	}
	if room.advanceTimer != nil {
		room.advanceTimer.Stop()
		room.advanceTimer = nil
	}
	for _, member := range room.members {
		if member.guest {
			p.recordGuestEndForSessionLocked(room.id, member.sessionID, guestEndRestartOrUnknown)
			p.dropGuestSession(member.sessionID)
		}
	}
	for stream := range room.streams {
		p.forgetStream(room, stream)
		if stream.guest {
			p.endGuestStreamLocked(stream, guestEndRestartOrUnknown)
			continue
		}
		stream.cancel()
	}
	for stream := range room.audio {
		delete(room.audio, stream)
		p.releaseAudioCount(stream)
		stream.cancel()
	}
	for stream := range room.guestAudioStreams {
		delete(room.guestAudioStreams, stream)
		p.releaseGuestAudioCount(stream)
		stream.cancel()
	}
	room.forgetNegotiations("")
}

// --- restore -----------------------------------------------------------------

// restorePartyRooms loads persisted rooms into memory. It runs inside
// New, before the handler is served, so restore never races a request.
// A load failure logs and starts empty (the service must still come
// up); restored is set either way so routes never wedge at 503.
func (s *Server) restorePartyRooms() {
	p := &s.parties
	if s.store == nil {
		p.restored = true
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), partyPersistWritePeriod)
	defer cancel()
	records, err := s.store.LoadPartyRooms(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("party restore failed; starting with no rooms", "error", err.Error())
		}
		p.mu.Lock()
		p.restored = true
		p.mu.Unlock()
		return
	}
	now := s.now().UTC()

	// Validate member app sessions before taking the lock (SQLite I/O).
	sessionOK := make(map[string]bool)
	for _, rec := range records {
		for _, member := range rec.Members {
			if member.Guest {
				continue
			}
			if _, seen := sessionOK[member.SessionID]; seen {
				continue
			}
			_, sessErr := s.store.GetSessionByID(ctx, member.SessionID)
			sessionOK[member.SessionID] = sessErr == nil
		}
	}

	var snapshots []store.PartyRoomRecord
	var droppedRooms []string
	restoredCount := 0

	p.mu.Lock()
	if p.rooms == nil {
		p.rooms = make(map[string]*partyRoom)
	}
	if p.guests == nil {
		p.guests = make(map[string]*guestSession)
		p.guestByID = make(map[string]string)
	}
	for _, rec := range records {
		if !now.Before(rec.ExpiresAt) {
			droppedRooms = append(droppedRooms, rec.ID)
			continue
		}
		room, keep := p.roomFromRecordLocked(rec, now, sessionOK)
		if !keep {
			droppedRooms = append(droppedRooms, rec.ID)
			continue
		}
		// One revision bump: clients holding the pre-restart revision
		// must refetch the restored room.
		room.revision++
		applyRestorePlayback(room, rec, now)
		p.rooms[room.id] = room
		if remaining := time.Until(rec.ExpiresAt); remaining > 0 {
			roomID := room.id
			room.timer = time.AfterFunc(remaining, func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				if p.rooms[roomID] == room {
					p.end(room)
				}
			})
		}
		p.rearmPartyAdvanceLocked(room)
		snapshots = append(snapshots, p.snapshotPartyRoomLocked(room, now, time.Time{}))
		restoredCount++
	}
	p.restored = true
	p.mu.Unlock()

	// Persist the restored (bumped, down_at cleared) snapshots and
	// delete dropped rooms before serving, so a second crash cannot
	// resurrect a room restore already judged dead.
	for _, id := range droppedRooms {
		if err := s.store.DeletePartyRoom(ctx, id); err != nil {
			p.logPersistError("restore-delete", id, err)
		}
	}
	for _, rec := range snapshots {
		if err := s.store.SavePartyRoom(ctx, rec); err != nil {
			p.logPersistError("restore-save", rec.ID, err)
		}
	}
	if s.logger != nil && restoredCount > 0 {
		s.logger.Info("party rooms restored", "rooms", restoredCount, "dropped", len(droppedRooms))
	}
}

// roomFromRecordLocked rebuilds one room from its record, dropping
// seats whose credentials died while the server was down. keep=false
// means the room itself must go (host seat gone). The caller holds
// the lock.
func (p *partyRooms) roomFromRecordLocked(rec store.PartyRoomRecord, now time.Time, sessionOK map[string]bool) (*partyRoom, bool) {
	room := &partyRoom{
		id: rec.ID, name: rec.Name, host: rec.HostID, revision: rec.Revision,
		presence: rec.Presence, createdAt: rec.CreatedAt, expiresAt: rec.ExpiresAt,
		settings: partySettings{
			MembersCanAdd: rec.MembersCanAdd, MembersCanControl: rec.MembersCanControl,
			GuestAudio: rec.GuestAudio,
		},
		context:    partyContextFromJSON(rec.ContextJSON),
		inviteHash: rec.InviteHash, parties: p,
		public: rec.Public, autoName: rec.AutoName, hostLabel: rec.HostLabel,
		guestHash: rec.GuestHash, guestExpiresAt: rec.GuestExpiresAt, guestMintedAt: rec.GuestMintedAt,
		guestMax: rec.GuestMax,
		streams:  make(map[*partyStream]string), audio: make(map[*partyAudioStream]struct{}),
		guestAudioStreams: make(map[*guestAudioStream]struct{}),
	}
	if rec.GuestMax <= 0 {
		room.guestMax = partyMaxGuests
	}
	// Playback anchor first; validated against entries below.
	room.playback = partyPlayback{
		Playing: rec.PlaybackPlaying, PositionMs: rec.PlaybackPositionMs,
		AnchoredAt: rec.PlaybackAnchoredAt,
	}
	if rec.RadioSource {
		room.source = partySourceRadio
		room.playback.Playing = false
	}
	if rec.PlaybackEntryID != "" {
		entryID := rec.PlaybackEntryID
		room.playback.EntryID = &entryID
	}

	joinedByID := make(map[string]*partyJoined, len(rec.Joined))
	for _, jr := range rec.Joined {
		record := &partyJoined{
			id: jr.JoinedID, guest: jr.Guest, name: jr.Name, userID: jr.UserID,
			identityHash: jr.IdentityHash, cookieHashes: slices.Clone(jr.CookieHashes),
			first: jr.First, last: jr.Last, banned: jr.Banned, banSeq: jr.BanSeq,
		}
		room.joined = append(room.joined, record)
		joinedByID[record.id] = record
		if record.banSeq > p.banSeq {
			p.banSeq = record.banSeq
		}
	}

	liveGuestSession := make(map[string]bool) // sessionID -> survives
	for _, gs := range rec.GuestSessions {
		if now.Before(gs.ExpiresAt) && now.Before(gs.IdleExpiresAt) {
			liveGuestSession[gs.SessionID] = true
		}
	}

	droppedMembers := make(map[string]struct{})
	for _, mr := range rec.Members {
		if mr.Guest {
			if !liveGuestSession[mr.SessionID] {
				droppedMembers[mr.MemberID] = struct{}{}
				continue
			}
		} else if !sessionOK[mr.SessionID] {
			droppedMembers[mr.MemberID] = struct{}{}
			continue
		}
		room.members = append(room.members, partyMember{
			id: mr.MemberID, sessionID: mr.SessionID, userID: mr.UserID, name: mr.Name,
			guest: mr.Guest, joinedID: mr.JoinedID, profile: mr.Profile,
		})
	}
	// A room without its host seat ends; a guest host cannot exist.
	hostAlive := false
	for _, member := range room.members {
		if member.id == room.host && !member.guest {
			hostAlive = true
			break
		}
	}
	if !hostAlive {
		return nil, false
	}
	// Defensive caps (the DB was written under the same caps).
	if len(room.members) > maxPartyMembers {
		kept := room.members[:0]
		for _, member := range room.members {
			if len(kept) < maxPartyMembers || member.id == room.host {
				kept = append(kept, member)
			} else {
				droppedMembers[member.id] = struct{}{}
			}
		}
		room.members = kept
	}
	for _, er := range rec.Entries {
		addedBy := er.AddedBy
		if _, dropped := droppedMembers[addedBy]; dropped {
			addedBy = ""
		}
		room.entries = append(room.entries, partyEntry{
			id: er.EntryID, trackID: er.TrackID, addedBy: addedBy, addedByName: er.AddedByName,
			title: er.Title, artist: er.Artist, durationMs: er.DurationMs,
		})
	}
	if len(room.entries) > maxPartyEntries {
		room.entries = room.entries[:maxPartyEntries]
	}
	if len(room.joined) > maxPartyJoined {
		seated := make(map[string]bool)
		for _, member := range room.members {
			seated[member.joinedID] = true
		}
		for len(room.joined) > maxPartyJoined {
			victim := -1
			for index, record := range room.joined {
				if !seated[record.id] && !record.banned {
					victim = index
					break
				}
			}
			if victim < 0 {
				break
			}
			room.joined = slices.Delete(room.joined, victim, victim+1)
		}
	}
	// The playback anchor must name a surviving entry.
	if room.playback.EntryID != nil {
		found := false
		for _, entry := range room.entries {
			if entry.id == *room.playback.EntryID {
				found = true
				break
			}
		}
		if !found {
			room.playback = partyPlayback{AnchoredAt: now}
		}
	}
	// Register surviving guest sessions whose seat survived.
	seatedGuests := make(map[string]bool)
	for _, member := range room.members {
		if member.guest {
			seatedGuests[member.sessionID] = true
		}
	}
	for _, gs := range rec.GuestSessions {
		if !liveGuestSession[gs.SessionID] || !seatedGuests[gs.SessionID] {
			continue
		}
		if len(p.guests) >= maxGuestSessions {
			continue
		}
		if _, exists := p.guests[gs.TokenHash]; exists {
			continue
		}
		session := &guestSession{
			id: gs.SessionID, roomID: rec.ID, memberID: gs.MemberID,
			expiresAt: gs.ExpiresAt, idleExpiresAt: gs.IdleExpiresAt,
		}
		p.guests[gs.TokenHash] = session
		p.guestByID[gs.SessionID] = gs.TokenHash
	}
	return room, true
}

// applyRestorePlayback implements the downtime rule for one restored
// room. Paused rooms restore untouched (position clamped to its entry).
func applyRestorePlayback(room *partyRoom, rec store.PartyRoomRecord, now time.Time) {
	if room.playback.EntryID == nil {
		room.playback = partyPlayback{AnchoredAt: now}
		return
	}
	if !room.playback.Playing {
		if index := slices.IndexFunc(room.entries, func(e partyEntry) bool { return e.id == *room.playback.EntryID }); index >= 0 {
			room.playback.PositionMs = min(max(room.playback.PositionMs, 0), partyEntryDurationMs(room.entries[index]))
		}
		return
	}
	downStart := rec.DownAt
	if downStart.IsZero() {
		downStart = rec.SavedAt
	}
	if !downStart.IsZero() && now.Sub(downStart) > partyRestoreShortOutage {
		// Long outage: catch up only to down_at, then pause there. The
		// room must not pretend it played while the server was down.
		catchUpPartyPlayback(room, downStart)
		if room.playback.EntryID != nil && room.playback.Playing {
			position := partyProjectedPositionMs(room.playback, downStart)
			if index := slices.IndexFunc(room.entries, func(e partyEntry) bool { return e.id == *room.playback.EntryID }); index >= 0 {
				position = min(max(position, 0), partyEntryDurationMs(room.entries[index]))
			}
			entryID := *room.playback.EntryID
			room.playback = partyPlayback{EntryID: &entryID, Playing: false, PositionMs: position, AnchoredAt: now}
		}
		return
	}
	// Short outage (or unknown downtime after a crash with no saved
	// snapshot time): continue exactly as if nothing happened.
	catchUpPartyPlayback(room, now)
}

// catchUpPartyPlayback advances a playing room through every entry
// that ended by refNow, chaining anchors so overshoot carries into
// the next entry. At the end of the queue the last entry stays
// current, paused at its duration. The caller holds the party lock
// (or is in restore, before the room is shared).
func catchUpPartyPlayback(room *partyRoom, refNow time.Time) {
	for room.playback.Playing && room.playback.EntryID != nil {
		index := slices.IndexFunc(room.entries, func(e partyEntry) bool { return e.id == *room.playback.EntryID })
		if index < 0 {
			room.playback = partyPlayback{AnchoredAt: refNow}
			return
		}
		duration := partyEntryDurationMs(room.entries[index])
		if partyProjectedPositionMs(room.playback, refNow) < duration {
			return
		}
		endTime := room.playback.AnchoredAt
		if endTime.IsZero() {
			endTime = refNow
		} else {
			endTime = endTime.Add(time.Duration(duration-room.playback.PositionMs) * time.Millisecond)
		}
		if index+1 < len(room.entries) {
			next := room.entries[index+1].id
			room.playback = partyPlayback{EntryID: &next, Playing: true, PositionMs: 0, AnchoredAt: endTime}
			continue
		}
		current := room.entries[index].id
		room.playback = partyPlayback{EntryID: &current, Playing: false, PositionMs: duration, AnchoredAt: endTime}
		return
	}
}
