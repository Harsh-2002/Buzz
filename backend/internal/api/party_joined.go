package api

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// The joined list. A room keeps one record for everyone who ever sat in it,
// member or guest, for the life of the room. It is the host's history of the
// room, and it is where bans live, so a ban follows the person and not the
// session or cookie they happened to use:
//
//   - a member is identified by their Jellyfin account, so a fresh login does
//     not help a removed member;
//   - a guest is identified by their remembered-device identity (and the room
//     cookie whose seat was removed), so a fresh room cookie does not help.
//
// The list persists with the room (party_persist.go) so bans survive a
// restart; it dies only when the room ends. Records hold no invite,
// token or cookie value, only hashes and opaque IDs.

const (
	maxPartyJoined      = 64
	maxJoinedCookieKeys = 4
)

type partyJoined struct {
	id    string
	guest bool
	name  string
	// userID is the Jellyfin account of a member (memory only, never sent).
	userID string
	// identityHash is the SHA-256 of a guest's identity cookie value;
	// cookieHashes are the room-cookie hashes whose seat was removed.
	identityHash string
	cookieHashes []string
	first, last  time.Time
	banned       bool
	banSeq       uint64
}

func (p *partyRooms) nowTime() time.Time {
	if p.clock != nil {
		return p.clock()
	}
	return time.Now()
}

// seatOf is the person's current seat, or nil when they are not in the room.
// Seats point at their record (joinedID), never the other way, so a second
// session of one account cannot hide the first. The host's seat wins.
func (r *partyRoom) seatOf(rec *partyJoined) *partyMember {
	if rec == nil {
		return nil
	}
	var found *partyMember
	for index := range r.members {
		member := &r.members[index]
		if member.joinedID != rec.id {
			continue
		}
		if member.id == r.host {
			return member
		}
		if found == nil {
			found = member
		}
	}
	return found
}

func (r *partyRoom) joinedByID(id string) *partyJoined {
	if id == "" {
		return nil
	}
	for _, rec := range r.joined {
		if rec.id == id {
			return rec
		}
	}
	return nil
}

func (r *partyRoom) memberRecord(userID string) *partyJoined {
	if userID == "" {
		return nil
	}
	for _, rec := range r.joined {
		if !rec.guest && rec.userID == userID {
			return rec
		}
	}
	return nil
}

func (r *partyRoom) guestRecord(identityHash string) *partyJoined {
	if identityHash == "" {
		return nil
	}
	for _, rec := range r.joined {
		if rec.guest && rec.identityHash == identityHash {
			return rec
		}
	}
	return nil
}

// memberBarred reports whether the host removed this Jellyfin account.
func (r *partyRoom) memberBarred(userID string) bool {
	rec := r.memberRecord(userID)
	return rec != nil && rec.banned
}

// guestBarred reports whether the host removed this guest identity or the
// browser holding this room cookie.
func (r *partyRoom) guestBarred(identityHash, cookieHash string) bool {
	for _, rec := range r.joined {
		if !rec.guest || !rec.banned {
			continue
		}
		if identityHash != "" && rec.identityHash == identityHash {
			return true
		}
		if cookieHash != "" && slices.Contains(rec.cookieHashes, cookieHash) {
			return true
		}
	}
	return false
}

// addJoined appends a record, dropping the oldest person who is neither seated
// nor barred when the list is full, and the oldest barred person only if no
// one else can go.
func (r *partyRoom) addJoined(rec *partyJoined) {
	if len(r.joined) >= maxPartyJoined {
		victim := -1
		for index, other := range r.joined {
			if r.seatOf(other) == nil && !other.banned {
				victim = index
				break
			}
		}
		if victim < 0 {
			for index, other := range r.joined {
				if r.seatOf(other) == nil && (victim < 0 || other.banSeq < r.joined[victim].banSeq) {
					victim = index
				}
			}
		}
		if victim < 0 {
			victim = 0
		}
		r.joined = slices.Delete(r.joined, victim, victim+1)
	}
	r.joined = append(r.joined, rec)
}

// seatMemberRecord finds or creates the record of a Jellyfin member. The caller
// has already checked the ban and gives the seat the record's ID.
func (r *partyRoom) seatMemberRecord(userID, name string, now time.Time) *partyJoined {
	rec := r.memberRecord(userID)
	if rec == nil {
		rec = &partyJoined{id: "jn_" + randomToken(12), userID: userID, first: now}
		r.addJoined(rec)
	}
	rec.name, rec.last = name, now
	return rec
}

// seatGuestRecord finds or creates the record of a guest identity.
func (r *partyRoom) seatGuestRecord(identityHash, name string, now time.Time) *partyJoined {
	rec := r.guestRecord(identityHash)
	if rec == nil {
		rec = &partyJoined{id: "jn_" + randomToken(12), guest: true, identityHash: identityHash, first: now}
		r.addJoined(rec)
	}
	rec.name, rec.last = name, now
	return rec
}

// guestNameTaken reports whether another guest **currently in the room** has
// the same name skeleton. A guest who left, idled out, was forgotten or was
// removed no longer holds their name (a bar stays on the person's identity and
// room cookie, never on a name). It deliberately ignores member names, so a
// guest can never confirm who is signed in.
func (r *partyRoom) guestNameTaken(name string, except *partyJoined) bool {
	skeleton := guestNameSkeleton(name)
	for _, rec := range r.joined {
		if rec.guest && rec != except && r.seatOf(rec) != nil && guestNameSkeleton(rec.name) == skeleton {
			return true
		}
	}
	return false
}

// --- host routes --------------------------------------------------------

type partyJoinedDTO struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	Host          bool      `json:"host"`
	Present       bool      `json:"present"`
	Online        bool      `json:"online"`
	MemberID      *string   `json:"memberId"`
	FirstJoinedAt time.Time `json:"firstJoinedAt"`
	LastSeenAt    time.Time `json:"lastSeenAt"`
	Removed       bool      `json:"removed"`
}

func (r *partyRoom) joinedView(now time.Time) []partyJoinedDTO {
	out := make([]partyJoinedDTO, 0, len(r.joined))
	for _, rec := range r.joined {
		dto := partyJoinedDTO{
			ID: rec.id, Kind: "member", Name: rec.name,
			FirstJoinedAt: rec.first.UTC(), LastSeenAt: rec.last.UTC(), Removed: rec.banned,
		}
		if rec.guest {
			dto.Kind = "guest"
		}
		if seat := r.seatOf(rec); seat != nil {
			dto.Present, dto.MemberID, dto.Host = true, ptr(seat.id), seat.id == r.host
			if dto.Online = r.memberOnline(seat.sessionID); dto.Online {
				dto.LastSeenAt = now.UTC()
			}
		}
		out = append(out, dto)
	}
	return out
}

func (s *Server) partyJoinedList(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	s.parties.mu.Lock()
	room, status := s.partyAccess(roomID, sessionID, true, nil)
	if room == nil {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	body := struct {
		Revision uint64           `json:"revision"`
		Joined   []partyJoinedDTO `json:"joined"`
	}{room.revision, room.joinedView(s.now())}
	s.parties.mu.Unlock()
	writeJSON(w, http.StatusOK, body)
}

// partyLiftBan lifts the ban on one joined person. It is moderation, so it needs
// no revision.
func (s *Server) partyLiftBan(w http.ResponseWriter, r *http.Request) {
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
	if room == nil {
		s.parties.mu.Unlock()
		partyError(w, status)
		return
	}
	rec := room.joinedByID(r.PathValue("joinedID"))
	switch {
	case rec == nil:
		s.parties.mu.Unlock()
		partyError(w, http.StatusNotFound)
		return
	case !rec.banned:
		s.parties.mu.Unlock()
		partyError(w, http.StatusConflict)
		return
	}
	if rec.guest {
		// Lifting a guest ban clears every key it was held under: the barred
		// marker below, the recorded room-cookie hashes, and their
		// guest-end ring entries — otherwise the stale cookie would keep
		// answering "removed" on a fresh landing and the invite would be
		// spent before the person could ever retry the join. The identity
		// hash stays on the record as the person's key; with the ban gone
		// it bars nothing.
		s.parties.forgetGuestEndsLocked(roomID, rec.cookieHashes)
	}
	rec.banned, rec.cookieHashes = false, nil
	room.bump()
	s.parties.schedulePersistUrgentLocked(room.id)
	kind := "member_unbanned"
	if rec.guest {
		kind = "guest_unbanned"
	}
	s.parties.mu.Unlock()
	s.logGuest(kind, roomID, "", r)
	writeNoContent(w)
}

// seatedHost reports whether the record is the current host's. It is for tests.
func (rec *partyJoined) seatedHost(room *partyRoom) bool {
	seat := room.seatOf(rec)
	return seat != nil && seat.id == room.host
}
