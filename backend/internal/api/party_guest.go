package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// Public rooms and guests. A guest is an anonymous, room-scoped principal with
// its own cookie. It holds no Jellyfin session and reaches only the guest
// routes in this file; every member route authenticates the member cookie only.
// A remembered-device identity (a second, long-lived cookie) lets a returning
// guest skip the name prompt; only the identity routes and guest join read it.
// The contract is in docs/API.md (Room visibility, Public rooms and guests).

const (
	guestCookie = "__Host-music_guest"
	// guestIdentityCookie is the remembered-device identity: 256 random bits
	// minted by the server only, stored hashed, never read by any other route.
	guestIdentityCookie = "__Host-music_guest_id"
	guestIdentityLen    = 43 // base64url of 32 bytes
	// The invite prefix is a client routing hint only. The server never trusts
	// it: only the hash comparison admits anyone.
	guestInvitePrefix = "pg_"

	guestIdleTTL       = 10 * time.Minute
	guestSweepInterval = 30 * time.Second

	// A guest that loses its seat can still learn why for a short while. The
	// ring keeps hashes only, is bounded, and expires; an unknown cookie never
	// matches an entry and gets the generic 401 without a reason.
	guestEndTTL  = 10 * time.Minute
	maxGuestEnds = 128

	// Guest session end reasons. They are the only distinctions a guest may
	// learn about a room it was already admitted to; the generic 401 has none.
	guestEndPrivate          = "private"
	guestEndEnded            = "ended"
	guestEndIdle             = "idle"
	guestEndRemoved          = "removed"
	guestEndRestartOrUnknown = "restart_or_unknown"

	maxPartyPublicRooms   = 8
	partyMaxGuests        = 6
	maxGuestSessions      = 64
	maxGuestEventStreams  = 32
	maxGuestEventPerGuest = 2

	partyGuestLinkMinMinutes     = 15
	partyGuestLinkMaxMinutes     = 240
	partyGuestLinkDefaultMinutes = 120

	maxGuestNameRunes    = 24
	maxGuestDisplayRunes = 200
	maxGuestInviteBytes  = 256
	maxGuestCookieBytes  = 128

	// Join limits. Failed attempts (a wrong, expired or missing invite, an
	// unknown or private room, a malformed body or name) and valid-invite
	// attempts are counted apart, so an anonymous caller who guesses cannot use
	// up what a guest holding a real link needs. Failures are charged per source
	// and per room+source; a source past its failure budget is refused for the
	// window. The global failure ceiling gates only failing requests, so no
	// flood can refuse a valid invite. Valid-invite attempts (a new seat, or a
	// refusal for a full room or a taken name) are bounded per source as well.
	guestJoinFailIPMinute = 10
	guestJoinFailRoomIP   = 6
	guestJoinFailGlobal   = 300
	guestJoinIPMinute     = 20
	guestJoinIPHour       = 60
	guestReadLimit        = 60

	// Event connects are limited per guest session and per source, so a
	// reconnect loop cannot churn presence or the member snapshot refetches.
	guestEventsSessionMinute = 12
	guestEventsIPMinute      = 60

	// Remembered identities: how often they may be minted and how often the
	// identity routes may be called per source.
	guestIdentityMintIPHour  = 5
	guestIdentityMintAllHour = 200
	guestIdentityGetMinute   = 30
	guestIdentityWriteMinute = 20
	guestIdentityPurgeEvery  = time.Hour

	defaultGuestRoomName = "Listening room"
)

// Internal statuses that partyError renders with a specific code. They sit
// outside the HTTP range so they cannot be mistaken for a real status.
const (
	partyStatusInPersonOnly = 1001
	// partyStatusAlreadyQueued: the song is already the current or a waiting entry.
	partyStatusAlreadyQueued = 1002
)

// dummyGuestHash is compared against when no live link exists, keeping the
// join path's work the same. It is the hash of no invite anyone can present.
var dummyGuestHash = hashToken("no-such-guest-invite\x00" + randomToken(16))

// guestSession is keyed by the SHA-256 of the cookie token, in memory
// and (hash only) in SQLite so the cookie survives a restart. The raw
// token is never stored anywhere.
type guestSession struct {
	id            string
	roomID        string
	memberID      string
	expiresAt     time.Time // the room's expiry
	idleExpiresAt time.Time
}

type guestPrincipal struct {
	roomID    string
	sessionID string
	memberID  string
	name      string
	tokenHash string
	raw       string
	expiresAt time.Time
}

type guestLookupResult int

const (
	guestFound guestLookupResult = iota
	guestExpired
	guestRemoved
	guestWrongRoom
)

// guestEndKey identifies one ended guest session without keeping the room ID
// or the cookie token: both parts are SHA-256 hashes.
type guestEndKey struct {
	room  string
	token string
}

type guestEndEntry struct {
	reason    string
	expiresAt time.Time
	seq       uint64
}

// partyCreateBody is the create request. Access and Audio are the removed
// fields of the first guest design: they are kept only to refuse them loudly.
type partyCreateBody struct {
	Name                 *string         `json:"name"`
	Visibility           *string         `json:"visibility"`
	GuestLinkMinutes     *int            `json:"guestLinkMinutes"`
	GuestAcknowledgement *bool           `json:"guestAcknowledgement"`
	Source               json.RawMessage `json:"source"`
	Queue                json.RawMessage `json:"queue"`
	Access               json.RawMessage `json:"access"`
	Audio                json.RawMessage `json:"audio"`
}

func (s *Server) registerPartyGuestRoutes(mux *http.ServeMux) {
	const room = "/api/v1/party/rooms/{roomID}"
	mux.HandleFunc("GET /api/v1/party/capabilities", s.partyCapabilities)
	mux.HandleFunc("GET /api/v1/party/guest/identity", s.partyIdentityGet)
	mux.HandleFunc("PUT /api/v1/party/guest/identity", s.partyIdentityPut)
	mux.HandleFunc("DELETE /api/v1/party/guest/identity", s.partyIdentityDelete)
	mux.HandleFunc("POST "+room+"/guest", s.partyGuestEnable)
	mux.HandleFunc("POST "+room+"/guest/invite", s.partyGuestRotate)
	mux.HandleFunc("DELETE "+room+"/guest", s.partyGuestDisable)
	mux.HandleFunc("GET "+room+"/joined", s.partyJoinedList)
	mux.HandleFunc("DELETE "+room+"/joined/{joinedID}/ban", s.partyLiftBan)
	mux.HandleFunc("POST "+room+"/guest/join", s.partyGuestJoin)
	mux.HandleFunc("GET "+room+"/guest/session", s.partyGuestSession)
	mux.HandleFunc("GET "+room+"/guest", s.partyGuestSnapshot)
	mux.HandleFunc("GET "+room+"/guest/events", s.partyGuestEvents)
	mux.HandleFunc("DELETE "+room+"/guest/session", s.partyGuestLeave)
	mux.HandleFunc("GET "+room+"/guest/entries/{entryID}/audio", s.partyGuestAudioNegotiate)
	mux.HandleFunc("GET "+room+"/guest/entries/{entryID}/stream", s.partyGuestAudioStream)
	// Jam parity: a guest seat is a full participant. Search runs with the
	// host seat's visibility behind opaque tokens; queue and playback
	// writes carry the same Origin/CSRF, revision and rate rules as leave.
	mux.HandleFunc("GET "+room+"/guest/search", s.partyGuestSearch)
	mux.HandleFunc("POST "+room+"/guest/queue", s.partyGuestQueueAdd)
	mux.HandleFunc("DELETE "+room+"/guest/queue/{entryID}", s.partyGuestQueueDelete)
	mux.HandleFunc("PUT "+room+"/guest/playback", s.partyGuestPlayback)
}

// startGuestJanitor purges idle remembered identities once at start and then
// schedules the periodic sweep.
func (s *Server) startGuestJanitor() {
	s.purgeGuestIdentities()
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	p.janitor = time.AfterFunc(guestSweepInterval, s.guestJanitor)
}

func (s *Server) purgeGuestIdentities() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if n, err := s.store.PurgeGuestIdentities(ctx, s.now()); err != nil {
		if s.logger != nil {
			s.logger.Warn("party.guest.identity_purge_failed")
		}
	} else if n > 0 && s.logger != nil {
		s.logger.Info("party.guest.identity_purged", "rows", n)
	}
}

// guestJanitor is hygiene: every request path also enforces expiry. It ends
// expired rooms, drops idle guests, discards sessions of vanished rooms and,
// hourly, purges remembered identities idle past their lifetime.
func (s *Server) guestJanitor() {
	p := &s.parties
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	now := s.now()
	for id := range p.rooms {
		p.lookup(id, now)
	}
	// Touch playing rooms so a crash's saved_at stays within one sweep
	// of the truth (the restore downtime reference). Paused rooms need
	// no touch: their anchor does not move while down.
	for _, room := range p.rooms {
		if room.playback.Playing {
			p.schedulePersistLocked(room.id)
		}
	}
	for _, gs := range p.guests {
		if p.rooms[gs.roomID] == nil {
			p.dropGuestSession(gs.id)
		}
	}
	purge := now.Sub(p.lastIdentityPurge) >= guestIdentityPurgeEvery
	if purge {
		p.lastIdentityPurge = now
	}
	p.janitor.Reset(guestSweepInterval)
	p.mu.Unlock()
	if purge {
		s.purgeGuestIdentities()
	}
}

// --- capability ----------------------------------------------------------

func (s *Server) partyCapabilities(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"guestRooms": true, "guestAudio": map[string]bool{"host": true, "room": true, "service": false},
		"maxGuests": partyMaxGuests, "maxEntries": maxPartyEntries,
		"minGuestLinkMinutes": partyGuestLinkMinMinutes, "guestLinkMinutes": partyGuestLinkDefaultMinutes,
		"maxGuestLinkMinutes": partyGuestLinkMaxMinutes,
	})
}

// --- room creation and visibility helpers --------------------------------

func partyVisibilityName(public bool) string {
	if public {
		return "public"
	}
	return "private"
}

// parseVisibility maps the wire value to a flag. ok is false for anything but
// "private" and "public".
func parseVisibility(raw string) (public, ok bool) {
	switch raw {
	case "private":
		return false, true
	case "public":
		return true, true
	}
	return false, false
}

// validGuestMinutes checks an optional link lifetime; the zero request is the
// default.
func validGuestMinutes(w http.ResponseWriter, minutes *int) (int, bool) {
	if minutes == nil {
		return partyGuestLinkDefaultMinutes, true
	}
	if *minutes < partyGuestLinkMinMinutes || *minutes > partyGuestLinkMaxMinutes {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Use a link lifetime between 15 and 240 minutes.", 0, "guestLinkMinutes")
		return 0, false
	}
	return *minutes, true
}

func requireGuestAck(w http.ResponseWriter, ack *bool) bool {
	if ack != nil && *ack {
		return true
	}
	writeAPIError(w, http.StatusBadRequest, "guest_ack_required",
		"Confirm this is a private gathering before sharing a public link.", 0, "guestAcknowledgement")
	return false
}

// setGuestInvite mints a public-link invite for the room and returns it once.
// The room keeps only its hash. It runs under the lock.
func (s *Server) setGuestInvite(room *partyRoom, minutes int, now time.Time) string {
	invite := guestInvitePrefix + randomToken(32)
	room.guestHash = hashToken(invite)
	room.guestMintedAt = now.UTC()
	room.guestExpiresAt = now.Add(time.Duration(minutes) * time.Minute)
	if room.guestExpiresAt.After(room.expiresAt) {
		room.guestExpiresAt = room.expiresAt
	}
	// Link creation/rotation is a security write: flush it now, not at
	// the debounce, so a hard kill cannot resurrect a rotated-out link.
	if room.parties != nil {
		room.parties.schedulePersistUrgentLocked(room.id)
	}
	return invite
}

// makePublic turns a private room public and returns the raw public invite. The
// caller has checked the room cap and the acknowledgement.
func (s *Server) makePublic(room *partyRoom, minutes int, now time.Time) string {
	room.public = true
	// Phone listening defaults ON for every new public period: a guest link
	// means "listen together", and the host turns it off in settings to
	// keep the room on the host's speaker instead.
	room.settings.GuestAudio = true
	if room.autoName {
		room.name = defaultGuestRoomName
	}
	return s.setGuestInvite(room, minutes, now)
}

// makePrivate ends every guest session and withdraws the public link. Members
// stay, including those who joined through it; bans are kept. It runs under the
// lock and the caller bumps the room.
func (p *partyRooms) makePrivate(room *partyRoom) {
	room.public = false
	room.settings.GuestAudio = false
	room.guestHash, room.guestExpiresAt, room.guestMintedAt = "", time.Time{}, time.Time{}
	for _, member := range slices.Clone(room.members) {
		if member.guest {
			p.removeMemberWithReason(room, member, false, guestEndPrivate)
		}
	}
	if room.autoName {
		room.name = partyDefaultRoomName(room.hostLabel)
	}
	// Withdrawing the link and ending every guest session must survive
	// even a hard kill: flush urgently.
	p.schedulePersistUrgentLocked(room.id)
}

func (s *Server) guestURL(roomID, invite string) string {
	return s.origin + "/party?room=" + url.QueryEscape(roomID) + "&guest=1#" + invite
}

func (p *partyRooms) countPublicRooms() int {
	count := 0
	for _, room := range p.rooms {
		if room.public {
			count++
		}
	}
	return count
}

// guestEntryStrings captures what guests see of a queued track: plain,
// bounded strings and a duration. No track, album, artist or genre IDs.
func guestEntryStrings(dto *trackDTO) (title, artist string, durationMs int64) {
	title = cleanGuestDisplay(dto.Title, maxGuestDisplayRunes)
	if title == "" {
		title = "Untitled"
	}
	if dto.Artist != nil {
		artist = cleanGuestDisplay(dto.Artist.Name, maxGuestDisplayRunes)
	}
	return title, artist, max(0, dto.DurationMs)
}

func cleanGuestDisplay(raw string, limit int) string {
	var builder strings.Builder
	count := 0
	for _, char := range strings.TrimSpace(raw) {
		if unicode.IsSpace(char) {
			char = ' '
		} else if !partyNameRuneAllowed(char) {
			continue
		}
		if count >= limit {
			break
		}
		builder.WriteRune(char)
		count++
	}
	return strings.Join(strings.Fields(builder.String()), " ")
}

// --- session bookkeeping (call with the party lock held) -----------------

func (p *partyRooms) addGuestSession(raw string, gs *guestSession) {
	if p.guests == nil {
		p.guests = make(map[string]*guestSession)
		p.guestByID = make(map[string]string)
	}
	hash := hashToken(raw)
	p.guests[hash] = gs
	p.guestByID[gs.id] = hash
}

func (p *partyRooms) dropGuestSession(sessionID string) {
	hash, ok := p.guestByID[sessionID]
	if !ok {
		return
	}
	delete(p.guestByID, sessionID)
	delete(p.guests, hash)
}

func (p *partyRooms) guestSessionByID(sessionID string) *guestSession {
	hash, ok := p.guestByID[sessionID]
	if !ok {
		return nil
	}
	return p.guests[hash]
}

// recordGuestEndLocked remembers why one guest session ended. The ring is tiny
// on purpose: hashes only, a ten-minute TTL and a hard entry cap. Recording the
// same key again refreshes its reason and TTL; when full, the oldest insertion
// is evicted first. It runs under the party lock.
func (p *partyRooms) recordGuestEndLocked(roomID, tokenHash, reason string) {
	if tokenHash == "" || reason == "" {
		return
	}
	now := p.nowTime()
	if p.guestEnds == nil {
		p.guestEnds = make(map[guestEndKey]guestEndEntry)
	}
	key := guestEndKey{room: hashToken(roomID), token: tokenHash}
	if entry, ok := p.guestEnds[key]; ok && now.Before(entry.expiresAt) {
		entry.reason = reason
		entry.expiresAt = now.Add(guestEndTTL)
		p.guestEnds[key] = entry
		return
	}
	for other, entry := range p.guestEnds {
		if !now.Before(entry.expiresAt) {
			delete(p.guestEnds, other)
		}
	}
	if len(p.guestEnds) >= maxGuestEnds {
		var oldest guestEndKey
		var oldestSeq uint64
		found := false
		for other, entry := range p.guestEnds {
			if !found || entry.seq < oldestSeq {
				oldest, oldestSeq, found = other, entry.seq, true
			}
		}
		if found {
			delete(p.guestEnds, oldest)
		}
	}
	p.guestEndSeq++
	p.guestEnds[key] = guestEndEntry{reason: reason, expiresAt: now.Add(guestEndTTL), seq: p.guestEndSeq}
}

// recordGuestEndForSessionLocked records a reason for a session that is still
// in the maps. It is called before the session is dropped.
func (p *partyRooms) recordGuestEndForSessionLocked(roomID, sessionID, reason string) {
	hash, ok := p.guestByID[sessionID]
	if !ok {
		return
	}
	p.recordGuestEndLocked(roomID, hash, reason)
}

// forgetGuestEndsLocked deletes the ring entries for the given room-cookie
// hashes in one room. Lifting a guest ban calls it for every cookie hash the
// ban was recorded under, so a browser let back in is not told "removed"
// again by its stale cookie on the next landing. It runs under the party lock.
func (p *partyRooms) forgetGuestEndsLocked(roomID string, tokenHashes []string) {
	if len(tokenHashes) == 0 || len(p.guestEnds) == 0 {
		return
	}
	roomHash := hashToken(roomID)
	for _, tokenHash := range tokenHashes {
		delete(p.guestEnds, guestEndKey{room: roomHash, token: tokenHash})
	}
}

// guestEndReasonLocked returns a remembered reason, expiring the entry lazily.
func (p *partyRooms) guestEndReasonLocked(roomID, tokenHash string) (string, bool) {
	if tokenHash == "" {
		return "", false
	}
	key := guestEndKey{room: hashToken(roomID), token: tokenHash}
	entry, ok := p.guestEnds[key]
	if !ok {
		return "", false
	}
	if !p.nowTime().Before(entry.expiresAt) {
		delete(p.guestEnds, key)
		return "", false
	}
	return entry.reason, true
}

// banGuestToken adds the removed guest's room-cookie hash to its joined
// record, so that browser stays out even with a fresh identity. The list is
// bounded; the newest hashes are kept.
func (p *partyRooms) banGuestToken(rec *partyJoined, sessionID string) {
	hash, ok := p.guestByID[sessionID]
	if !ok || rec == nil {
		return
	}
	if !slices.Contains(rec.cookieHashes, hash) {
		if len(rec.cookieHashes) >= maxJoinedCookieKeys {
			rec.cookieHashes = rec.cookieHashes[1:]
		}
		rec.cookieHashes = append(rec.cookieHashes, hash)
	}
}

// forgetStream detaches an event stream and releases its counter. Member and
// guest streams are counted apart.
func (p *partyRooms) forgetStream(room *partyRoom, stream *partyStream) {
	if _, ok := room.streams[stream]; !ok {
		return
	}
	delete(room.streams, stream)
	if stream.guest {
		if p.guestEvents > 0 {
			p.guestEvents--
		}
	} else if p.eventCount > 0 {
		p.eventCount--
	}
}

// sweepGuests removes guests whose session expired or idled out.
func (p *partyRooms) sweepGuests(room *partyRoom, now time.Time) {
	type staleGuest struct {
		member partyMember
		reason string
	}
	var stale []staleGuest
	for _, member := range room.members {
		if !member.guest {
			continue
		}
		gs := p.guestSessionByID(member.sessionID)
		if gs == nil {
			// The session is already gone; a reason recorded when it went
			// stays in the ring for a guest that polls later.
			stale = append(stale, staleGuest{member: member})
			continue
		}
		switch {
		case !now.Before(gs.expiresAt):
			stale = append(stale, staleGuest{member: member, reason: guestEndEnded})
		case !now.Before(gs.idleExpiresAt):
			stale = append(stale, staleGuest{member: member, reason: guestEndIdle})
		}
	}
	for _, guest := range stale {
		p.removeMemberWithReason(room, guest.member, false, guest.reason)
	}
	if len(stale) > 0 {
		room.bump()
	}
}

// revokeGuestSession removes a guest's seat and session wherever it is.
func (p *partyRooms) revokeGuestSession(gs *guestSession) {
	p.revokeGuestSessionBecause(gs, "")
}

// revokeGuestSessionBecause records why the guest lost its seat and closes the
// seat the same way. A join replacing a session passes no reason: the browser
// is about to receive a new cookie, not lose access.
func (p *partyRooms) revokeGuestSessionBecause(gs *guestSession, reason string) {
	if reason != "" {
		p.recordGuestEndForSessionLocked(gs.roomID, gs.id, reason)
	}
	if room := p.rooms[gs.roomID]; room != nil {
		if member := room.memberByID(gs.memberID); member != nil && member.guest {
			p.removeMemberWithReason(room, *member, false, reason)
			room.bump()
		}
	}
	p.dropGuestSession(gs.id)
}

// memberOnline reports whether a seat has an open event stream or an admitted
// audio stream.
func (r *partyRoom) memberOnline(sessionID string) bool {
	for _, id := range r.streams {
		if id == sessionID {
			return true
		}
	}
	for stream := range r.audio {
		if stream.admitted && stream.sessionID == sessionID {
			return true
		}
	}
	for stream := range r.guestAudioStreams {
		if stream.admitted && stream.sessionID == sessionID {
			return true
		}
	}
	return false
}

// --- authentication ------------------------------------------------------

func (s *Server) guestCSRF(raw string) string { return s.store.Derive("guest-csrf", raw) }

func (s *Server) verifyGuestCSRF(raw, token string) bool {
	return subtle.ConstantTimeCompare([]byte(s.guestCSRF(raw)), []byte(token)) == 1
}

func (s *Server) setGuestCookie(w http.ResponseWriter, raw string, expires time.Time) {
	maxAge := int(expires.Sub(s.now()).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name: guestCookie, Value: raw, Path: "/", Expires: expires.UTC(), MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearGuestCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: guestCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func guestCookieValue(r *http.Request) string {
	cookie, err := r.Cookie(guestCookie)
	if err != nil || len(cookie.Value) > maxGuestCookieBytes {
		return ""
	}
	return cookie.Value
}

// guestEndError is the 401 envelope for a guest session that has ended. The
// code stays stable for older clients; reason is the exact cause, present only
// when this cookie's own session ended for a known reason.
type guestEndErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Reason    string `json:"reason,omitempty"`
}

type guestEndErrorEnvelope struct {
	Error guestEndErrorBody `json:"error"`
}

func writeGuestEnd(w http.ResponseWriter, code, message, reason string, clear func(http.ResponseWriter)) {
	if clear != nil {
		clear(w)
	}
	writeJSON(w, http.StatusUnauthorized, guestEndErrorEnvelope{Error: guestEndErrorBody{
		Code: code, Message: message, Reason: reason,
	}})
}

func guestSessionExpired(w http.ResponseWriter, clear func(http.ResponseWriter), reason string) {
	writeGuestEnd(w, "guest_session_expired", "This guest session has ended.", reason, clear)
}

func guestSessionRemoved(w http.ResponseWriter) {
	writeGuestEnd(w, "guest_removed", "The host removed you from this room.", guestEndRemoved, nil)
}

// guestLookup resolves a cookie token against the room in the path. An expired
// session is dropped here as well, so a stale seat cannot linger. The returned
// reason is set only for this cookie's own ended session: an absent, malformed
// or never-issued token gets none. The caller must not hold the party lock.
func (s *Server) guestLookup(raw, roomID string, touch bool) (guestPrincipal, guestLookupResult, string) {
	p := &s.parties
	now := s.now()
	hash := hashToken(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	gs := p.guests[hash]
	if gs == nil {
		if room := p.rooms[roomID]; room != nil && room.guestBarred("", hash) {
			return guestPrincipal{}, guestRemoved, guestEndRemoved
		}
		reason, _ := p.guestEndReasonLocked(roomID, hash)
		return guestPrincipal{}, guestExpired, reason
	}
	if !now.Before(gs.expiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndEnded)
		return guestPrincipal{}, guestExpired, guestEndEnded
	}
	if !now.Before(gs.idleExpiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndIdle)
		return guestPrincipal{}, guestExpired, guestEndIdle
	}
	if gs.roomID != roomID {
		return guestPrincipal{}, guestWrongRoom, ""
	}
	room := p.lookup(roomID, now)
	if room == nil || p.guests[hash] != gs {
		if room == nil {
			p.recordGuestEndForSessionLocked(roomID, gs.id, guestEndEnded)
			p.dropGuestSession(gs.id)
			return guestPrincipal{}, guestExpired, guestEndEnded
		}
		p.dropGuestSession(gs.id)
		reason, _ := p.guestEndReasonLocked(roomID, hash)
		return guestPrincipal{}, guestExpired, reason
	}
	member := room.memberByID(gs.memberID)
	if member == nil || !member.guest || member.sessionID != gs.id {
		reason := ""
		if room.guestBarred("", hash) {
			reason = guestEndRemoved
		} else {
			reason, _ = p.guestEndReasonLocked(roomID, hash)
		}
		p.dropGuestSession(gs.id)
		return guestPrincipal{}, guestExpired, reason
	}
	if touch {
		gs.idleExpiresAt = now.Add(guestIdleTTL)
		// The idle deadline is part of the persisted guest session;
		// the debounced writer coalesces these touches.
		p.schedulePersistLocked(gs.roomID)
	}
	return guestPrincipal{
		roomID: roomID, sessionID: gs.id, memberID: gs.memberID, name: member.name,
		tokenHash: hash, raw: raw, expiresAt: gs.expiresAt,
	}, guestFound, ""
}

// guestPrelude is the common entry of every authenticated guest route: exact
// Origin for unsafe methods, the guest cookie (never the member cookie), the
// room binding and, for unsafe methods, the guest CSRF.
func (s *Server) guestPrelude(w http.ResponseWriter, r *http.Request, unsafe bool) (guestPrincipal, bool) {
	if unsafe && !s.requireOrigin(w, r) {
		return guestPrincipal{}, false
	}
	raw := guestCookieValue(r)
	if raw == "" {
		guestSessionExpired(w, nil, "")
		return guestPrincipal{}, false
	}
	gp, result, reason := s.guestLookup(raw, r.PathValue("roomID"), true)
	switch result {
	case guestExpired:
		guestSessionExpired(w, s.clearGuestCookie, reason)
		return guestPrincipal{}, false
	case guestRemoved:
		guestSessionRemoved(w)
		return guestPrincipal{}, false
	case guestWrongRoom:
		partyError(w, http.StatusNotFound)
		return guestPrincipal{}, false
	}
	if unsafe && !s.verifyGuestCSRF(raw, r.Header.Get("X-CSRF-Token")) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Missing or invalid CSRF token.", 0, "")
		return guestPrincipal{}, false
	}
	return gp, true
}

func (s *Server) guestReadAllowed(w http.ResponseWriter, gp guestPrincipal) bool {
	if s.rateLimit("guest-read:"+gp.sessionID, guestReadLimit, time.Minute) {
		return true
	}
	writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again in a moment.", 10, "")
	return false
}

// --- logging -------------------------------------------------------------

// logGuest writes a structured moderation/audit line. It never includes names,
// invites, tokens, cookies or bodies; the client address appears only as a
// keyed hash.
func (s *Server) logGuest(action, roomID, memberID string, r *http.Request) {
	if s.logger == nil {
		return
	}
	attrs := []any{"room_id", roomID}
	if memberID != "" {
		attrs = append(attrs, "member_id", memberID)
	}
	if r != nil {
		attrs = append(attrs, "ip_hash", s.store.Derive("audit-ip", s.clientKey(r)))
	}
	s.logger.Info("party.guest."+action, attrs...)
}

// --- snapshot DTO --------------------------------------------------------

type guestMemberDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Host   bool   `json:"host"`
	Online bool   `json:"online"`
}

type guestLimitsDTO struct {
	Members int `json:"members"`
	Guests  int `json:"guests"`
	Entries int `json:"entries"`
}

type guestPermissionsDTO struct {
	Add             bool `json:"add"`
	ControlPlayback bool `json:"controlPlayback"`
}

type guestEntryDTO struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	Artist     *string `json:"artist"`
	DurationMs int64   `json:"durationMs"`
	// By (AddedByName) is the adder's display name (the same name the People list
	// shows); Mine says this guest added it, so it can remove it after a reload.
	AddedByName string `json:"by"`
	Mine        bool   `json:"mine"`
}

type guestAudioDTO struct {
	// Enabled is the host's phone-listening opt-in for this room. Mode keeps
	// the older vocabulary: "host" plays on the host's speaker, "room"
	// streams through this service to the guest's own device.
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	Message string `json:"message"`
}

// guestSnapshot is a separate type, built from room state alone. It is never a
// filtered member snapshot, so a new member field cannot leak to a guest.
type guestSnapshot struct {
	Source                string              `json:"source"`
	RadioListeningAllowed bool                `json:"radioListeningAllowed"`
	ID                    string              `json:"id"`
	Name                  string              `json:"name"`
	Visibility            string              `json:"visibility"`
	Revision              uint64              `json:"revision"`
	You                   string              `json:"you"`
	Members               []guestMemberDTO    `json:"members"`
	Limits                guestLimitsDTO      `json:"limits"`
	Permissions           guestPermissionsDTO `json:"permissions"`
	Entries               []guestEntryDTO     `json:"entries"`
	Playback              partyPlayback       `json:"playback"`
	GuestAudio            guestAudioDTO       `json:"guestAudio"`
}

type guestSessionDTO struct {
	MemberID  string    `json:"memberId"`
	Name      string    `json:"name"`
	CSRFToken string    `json:"csrfToken"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Remembered is whether the browser holds a live identity after this join.
	Remembered bool `json:"remembered"`
}

// guestView captures the guest snapshot under the lock.
func (r *partyRoom) guestView(memberID string, now time.Time) guestSnapshot {
	out := guestSnapshot{
		Source: r.source.name(),
		ID:     r.id, Name: r.name, Visibility: r.visibility(), Revision: r.revision, You: memberID,
		Members: make([]guestMemberDTO, 0, len(r.members)),
		Limits:  guestLimitsDTO{Members: maxPartyMembers, Guests: r.guestMax, Entries: maxPartyEntries},
		Permissions: guestPermissionsDTO{
			Add: r.settings.MembersCanAdd, ControlPlayback: r.settings.MembersCanControl,
		},
		Entries:  make([]guestEntryDTO, 0, len(r.entries)),
		Playback: r.playback,
		GuestAudio: guestAudioDTO{
			Enabled: r.settings.GuestAudio && r.source == partySourceQueue,
			Mode:    "host", Message: "Playing on the host's speaker.",
		},
	}
	if r.source == partySourceRadio {
		out.GuestAudio.Message = "Live Radio is unavailable to Party guests."
	} else if out.GuestAudio.Enabled {
		out.GuestAudio.Mode = "room"
		out.GuestAudio.Message = "You can listen on this phone."
	}
	out.Playback.ServerTime = now.UTC()
	for _, member := range r.members {
		kind := "member"
		if member.guest {
			kind = "guest"
		}
		out.Members = append(out.Members, guestMemberDTO{
			ID: member.id, Name: member.guestVisibleName(), Kind: kind, Host: member.id == r.host,
			Online: r.memberOnline(member.sessionID),
		})
	}
	// The adder is shown under the name the People list shows (a member with a
	// profile name, else "Listener"), never the Jellyfin name captured on the
	// entry; a person who has left is simply not named.
	visibleName := make(map[string]string, len(r.members))
	for _, member := range r.members {
		visibleName[member.id] = member.guestVisibleName()
	}
	for _, entry := range r.entries {
		dto := guestEntryDTO{
			ID: entry.id, Title: entry.title, DurationMs: entry.durationMs,
			AddedByName: visibleName[entry.addedBy], Mine: entry.addedBy != "" && entry.addedBy == memberID,
		}
		if entry.artist != "" {
			dto.Artist = ptr(entry.artist)
		}
		out.Entries = append(out.Entries, dto)
	}
	return out
}

// guestSnapshotFor renders the caller's snapshot, or reports that the seat is
// gone along with the reason its own cookie carries.
func (s *Server) guestSnapshotFor(gp guestPrincipal) (guestSnapshot, bool, string) {
	p := &s.parties
	now := s.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	room := p.lookup(gp.roomID, now)
	if room == nil {
		reason, _ := p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		return guestSnapshot{}, false, reason
	}
	if !room.guestSeat(gp) {
		reason := ""
		if room.guestBarred("", gp.tokenHash) {
			reason = guestEndRemoved
		} else {
			reason, _ = p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		}
		return guestSnapshot{}, false, reason
	}
	return room.guestView(gp.memberID, now), true, ""
}

func (r *partyRoom) guestSeat(gp guestPrincipal) bool {
	member := r.memberByID(gp.memberID)
	return member != nil && member.guest && member.sessionID == gp.sessionID
}

// --- guest routes --------------------------------------------------------

// --- remembered identity -------------------------------------------------

func validGuestIdentityValue(value string) bool {
	if len(value) != guestIdentityLen {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		if !(char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' || char == '_') {
			return false
		}
	}
	return true
}

// guestIdentityState is what the identity cookie resolves to. A cookie that
// does not have the shape of a value this server minted is no identity and
// costs no database read.
type guestIdentityState struct {
	present bool // a cookie of any kind was sent
	raw     string
	hash    string // of a well-formed value, live or not
	live    bool
	name    string
	err     error
}

func (s *Server) guestIdentity(ctx context.Context, r *http.Request) guestIdentityState {
	cookie, err := r.Cookie(guestIdentityCookie)
	if err != nil {
		return guestIdentityState{}
	}
	state := guestIdentityState{present: true}
	if !validGuestIdentityValue(cookie.Value) {
		return state
	}
	state.raw, state.hash = cookie.Value, hashToken(cookie.Value)
	identity, _, err := s.store.GetGuestIdentity(ctx, state.hash, s.now())
	switch {
	case err == nil:
		state.live, state.name = true, identity.Name
	case errors.Is(err, store.ErrNotFound):
	default:
		state.err = err
	}
	return state
}

func (s *Server) setGuestIdentityCookie(w http.ResponseWriter, raw string) {
	http.SetCookie(w, &http.Cookie{
		Name: guestIdentityCookie, Value: raw, Path: "/",
		MaxAge: int(store.GuestIdentityTTL / time.Second), Expires: s.now().Add(store.GuestIdentityTTL).UTC(),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearGuestIdentityCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: guestIdentityCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

// identityMintAllowed charges the per-source and process-wide mint budgets. It
// is called only when a join has succeeded and no live identity exists.
func (s *Server) identityMintAllowed(r *http.Request) bool {
	return s.rateLimit("guest-id-mint:"+s.clientKey(r), guestIdentityMintIPHour, time.Hour) &&
		s.rateLimit("guest-id-mint-all", guestIdentityMintAllHour, time.Hour)
}

func guestIdentityLimited(w http.ResponseWriter) {
	writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again in a moment.", 60, "")
}

// applyIdentityName renames this identity's record in every live room. With
// strict set a collision (or a reserved name) anywhere refuses the whole change
// and nothing moves; otherwise colliding rooms are skipped.
func (s *Server) applyIdentityName(idHash, name string, strict bool) bool {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	reserved := guestNameReserved(name)
	if strict && reserved {
		return false
	}
	type target struct {
		room *partyRoom
		rec  *partyJoined
	}
	var targets []target
	for _, room := range p.rooms {
		rec := room.guestRecord(idHash)
		if rec == nil || rec.name == name {
			continue
		}
		if room.guestNameTaken(name, rec) {
			if strict {
				return false
			}
			continue
		}
		targets = append(targets, target{room, rec})
	}
	for _, t := range targets {
		t.rec.name = name
		if seat := t.room.seatOf(t.rec); seat != nil && seat.guest {
			seat.name = name
		}
		t.room.bump()
	}
	return true
}

// closeIdentitySeats removes this identity's seats in every live room. The
// rooms keep their joined records; bans are untouched.
func (s *Server) closeIdentitySeats(idHash string) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, room := range p.rooms {
		rec := room.guestRecord(idHash)
		if seat := room.seatOf(rec); seat != nil {
			p.removeMember(room, *seat, false)
			room.bump()
		}
	}
}

func (s *Server) partyIdentityGet(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimit("guest-id-get:"+s.clientKey(r), guestIdentityGetMinute, time.Minute) {
		guestIdentityLimited(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	ident := s.guestIdentity(ctx, r)
	if ident.err != nil {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if !ident.live {
		// One answer for a missing, malformed, unknown or expired cookie.
		if ident.present {
			s.clearGuestIdentityCookie(w)
		}
		partyError(w, http.StatusNotFound)
		return
	}
	s.setGuestIdentityCookie(w, ident.raw)
	writeJSON(w, http.StatusOK, map[string]string{"name": ident.name})
}

func (s *Server) partyIdentityPut(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	if !s.rateLimit("guest-id-write:"+s.clientKey(r), guestIdentityWriteMinute, time.Minute) {
		guestIdentityLimited(w)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	name, ok := cleanGuestName(body.Name)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_name", "Use 1 to 24 plain characters for your name.", 0, "name")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	ident := s.guestIdentity(ctx, r)
	if ident.err != nil {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if !ident.live {
		if ident.present {
			s.clearGuestIdentityCookie(w)
		}
		partyError(w, http.StatusNotFound)
		return
	}
	if !s.applyIdentityName(ident.hash, name, true) {
		writeAPIError(w, http.StatusConflict, "name_taken", "That name is taken in a party you are in.", 0, "name")
		return
	}
	switch err := s.store.RenameGuestIdentity(ctx, ident.hash, name, s.now()); {
	case errors.Is(err, store.ErrNotFound):
		s.clearGuestIdentityCookie(w)
		partyError(w, http.StatusNotFound)
		return
	case err != nil:
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	s.setGuestIdentityCookie(w, ident.raw)
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

// partyIdentityDelete is "forget me". It is idempotent and says nothing about
// whether an identity existed.
func (s *Server) partyIdentityDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	if !s.rateLimit("guest-id-write:"+s.clientKey(r), guestIdentityWriteMinute, time.Minute) {
		guestIdentityLimited(w)
		return
	}
	if cookie, err := r.Cookie(guestIdentityCookie); err == nil && validGuestIdentityValue(cookie.Value) {
		hash := hashToken(cookie.Value)
		ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
		defer cancel()
		if err := s.store.DeleteGuestIdentity(ctx, hash); err != nil {
			partyError(w, http.StatusServiceUnavailable)
			return
		}
		s.closeIdentitySeats(hash)
	}
	s.clearGuestIdentityCookie(w)
	writeNoContent(w)
}

// --- join ----------------------------------------------------------------

// guestJoinLimited is the one answer to every limited join, so a refusal says
// nothing about the room or the invite.
func guestJoinLimited(w http.ResponseWriter) {
	writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again soon.", 60, "")
}

// guestJoinFailures is the failure accounting of one join request. A request
// that is not a valid invite (a wrong, expired or missing invite, an unknown
// or private room, a barred identity or browser, a malformed body or name) is
// a failed attempt. It is charged to the source, to the source+room pair and
// to a global ceiling that gates only other failing requests. The room key is
// a hash of the room ID as written, never of the room's existence, so a real
// and an unknown room are limited identically.
type guestJoinFailures struct {
	s       *Server
	ipKey   string
	roomKey string
}

func (s *Server) guestJoinFailures(r *http.Request, roomID string) guestJoinFailures {
	ip := s.clientKey(r)
	return guestJoinFailures{s: s, ipKey: "guest-join-fail-ip:" + ip, roomKey: "guest-join-fail-room:" + ip + "|" + hashToken(roomID)}
}

// exhausted reports whether the source has already used its failure budget.
func (f guestJoinFailures) exhausted() bool {
	return f.s.rateExceeded(f.ipKey, guestJoinFailIPMinute) || f.s.rateExceeded(f.roomKey, guestJoinFailRoomIP)
}

// charge records one failed attempt and reports whether it may be answered
// with its natural status. Over a limit it is a 429 instead.
func (f guestJoinFailures) charge() bool {
	return f.s.rateLimit(f.ipKey, guestJoinFailIPMinute, time.Minute) &&
		f.s.rateLimit(f.roomKey, guestJoinFailRoomIP, time.Minute) &&
		f.s.rateLimit("guest-join-fail-all", guestJoinFailGlobal, time.Minute)
}

// refuse charges a failed attempt and answers it: with write, or with a 429
// when a failure bucket is full.
func (f guestJoinFailures) refuse(w http.ResponseWriter, write func()) {
	if !f.charge() {
		guestJoinLimited(w)
		return
	}
	write()
}

func guestInvalidName(w http.ResponseWriter) {
	writeAPIError(w, http.StatusBadRequest, "invalid_name", "Use 1 to 24 plain characters for your name.", 0, "name")
}

func (s *Server) partyGuestJoin(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	roomID := r.PathValue("roomID")
	failures := s.guestJoinFailures(r, roomID)
	// A source that used its failure budget is refused before any work, valid
	// invite or not: this is what bounds guessing, per source. It cannot be
	// spent by another source, and valid attempts do not draw on it.
	if failures.exhausted() {
		guestJoinLimited(w)
		return
	}
	var body struct {
		Invite string `json:"invite"`
		Name   string `json:"name"`
	}
	if err := decodePartyJSONErr(w, r, &body, false); err != nil {
		failures.refuse(w, func() { writeJSONReadError(w, err) })
		return
	}
	if body.Invite == "" || len(body.Invite) > maxGuestInviteBytes {
		failures.refuse(w, func() { partyError(w, http.StatusBadRequest) })
		return
	}
	// The name is judged before the invite so a bad name is a 400 whatever the
	// invite: the status never reveals whether the invite is valid. An omitted
	// name is the remembered one.
	name := ""
	if body.Name != "" {
		cleaned, ok := cleanGuestName(body.Name)
		if !ok {
			failures.refuse(w, func() { guestInvalidName(w) })
			return
		}
		name = cleaned
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	ident := s.guestIdentity(ctx, r)
	if ident.err != nil {
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if name == "" {
		if !ident.live {
			failures.refuse(w, func() { guestInvalidName(w) })
			return
		}
		name = ident.name
	}
	inviteHash := hashToken(body.Invite)
	cookieRaw := guestCookieValue(r)
	now := s.now()

	p := &s.parties
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	room := p.lookup(roomID, now)
	var old *guestSession
	cookieHash := ""
	if cookieRaw != "" {
		cookieHash = hashToken(cookieRaw)
		if gs := p.guests[cookieHash]; gs != nil && now.Before(gs.expiresAt) && now.Before(gs.idleExpiresAt) {
			if gs.roomID == roomID && room != nil && room.guestSeat(guestPrincipal{memberID: gs.memberID, sessionID: gs.id}) {
				// Idempotent: this browser already holds a seat here.
				gs.idleExpiresAt = now.Add(guestIdleTTL)
				p.schedulePersistLocked(room.id)
				member := room.memberByID(gs.memberID)
				rec := room.joinedByID(member.joinedID)
				gp := guestPrincipal{memberID: gs.memberID, name: member.name, raw: cookieRaw, expiresAt: gs.expiresAt}
				snapshot := room.guestView(gs.memberID, now)
				sessionID := gs.id
				remembered := rec != nil && rec.identityHash != ""
				p.mu.Unlock()
				if !s.rateLimit("guest-read:"+sessionID, guestReadLimit, time.Minute) {
					writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again in a moment.", 10, "")
					return
				}
				if ident.live && remembered {
					s.setGuestIdentityCookie(w, ident.raw)
				}
				s.writeGuestJoin(w, snapshot, gp, remembered)
				return
			}
			old = gs
		}
	}
	if room != nil && room.guestBarred(ident.hash, cookieHash) {
		p.mu.Unlock()
		failures.refuse(w, func() { partyError(w, http.StatusNotFound) })
		return
	}
	// One comparison path whether or not the room exists or is public, so
	// timing does not separate a missing room, a private room or an expired
	// link from a wrong invite. Only the public link admits a guest.
	expected, live := dummyGuestHash, false
	if room != nil && room.public && now.Before(room.guestExpiresAt) {
		expected, live = room.guestHash, true
	}
	matches := subtle.ConstantTimeCompare([]byte(expected), []byte(inviteHash)) == 1
	if !live || !matches {
		p.mu.Unlock()
		failures.refuse(w, func() { partyError(w, http.StatusNotFound) })
		return
	}
	// A valid invite: only the holder of a real link is here, so these
	// attempts (a new seat, a full room, a taken name) are bounded per source
	// apart from the failure budget.
	ip := s.clientKey(r)
	if !s.rateLimit("guest-join-ip-min:"+ip, guestJoinIPMinute, time.Minute) ||
		!s.rateLimit("guest-join-ip-hour:"+ip, guestJoinIPHour, time.Hour) {
		p.mu.Unlock()
		guestJoinLimited(w)
		return
	}
	// An identity holds at most one seat in a room; its earlier record (and
	// seat) is the one that is reused.
	var rec *partyJoined
	if ident.live {
		rec = room.guestRecord(ident.hash)
	}
	freed := 0
	if (old != nil && old.roomID == roomID) || (room.seatOf(rec) != nil) {
		freed = 1 // this person is replacing a seat in this room
	}
	if len(room.members)-freed >= maxPartyMembers || room.guestCount()-freed >= room.guestMax {
		p.mu.Unlock()
		writeAPIError(w, http.StatusConflict, "room_full", "This party is full. Ask the host for a new link.", 0, "")
		return
	}
	occupied := len(p.guests)
	if old != nil {
		occupied--
	}
	if occupied >= maxGuestSessions {
		p.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	if guestNameReserved(name) || room.guestNameTaken(name, rec) {
		p.mu.Unlock()
		writeAPIError(w, http.StatusConflict, "name_taken", "That name is taken. Pick another.", 0, "name")
		return
	}
	if old != nil {
		// One seat per browser: joining here replaces the old one.
		p.revokeGuestSession(old)
	}
	if seat := room.seatOf(rec); seat != nil {
		if gs := p.guestSessionByID(seat.sessionID); gs != nil {
			p.revokeGuestSession(gs)
		}
	}
	token := randomToken(32)
	gs := &guestSession{
		id: "gst_" + randomToken(16), roomID: room.id, memberID: "mem_" + randomToken(16),
		expiresAt: room.expiresAt, idleExpiresAt: now.Add(guestIdleTTL),
	}
	p.addGuestSession(token, gs)
	identityHash := ""
	if ident.live {
		identityHash = ident.hash
	}
	joined := room.seatGuestRecord(identityHash, name, now)
	room.members = append(room.members, partyMember{
		id: gs.memberID, sessionID: gs.id, name: name, guest: true, joinedID: joined.id,
	})
	room.bump()
	snapshot := room.guestView(gs.memberID, now)
	joinedID := joined.id
	p.mu.Unlock()

	remembered := false
	switch {
	case ident.live:
		remembered = true
		s.setGuestIdentityCookie(w, ident.raw)
		if name != ident.name {
			// "Not you? Change name": the remembered name follows.
			s.applyIdentityName(ident.hash, name, false)
			_ = s.store.RenameGuestIdentity(ctx, ident.hash, name, now)
		}
	case s.identityMintAllowed(r):
		raw := randomToken(32)
		hash := hashToken(raw)
		if err := s.store.CreateGuestIdentity(ctx, hash, name, now); err == nil {
			p.mu.Lock()
			if live := p.rooms[roomID]; live != nil {
				if rec := live.joinedByID(joinedID); rec != nil && rec.identityHash == "" {
					rec.identityHash = hash
					p.schedulePersistLocked(roomID)
				}
			}
			p.mu.Unlock()
			remembered = true
			s.setGuestIdentityCookie(w, raw)
		}
	}
	s.setGuestCookie(w, token, gs.expiresAt)
	s.logGuest("join", roomID, gs.memberID, r)
	s.writeGuestJoin(w, snapshot, guestPrincipal{memberID: gs.memberID, name: name, raw: token, expiresAt: gs.expiresAt}, remembered)
}

func (s *Server) writeGuestJoin(w http.ResponseWriter, snapshot guestSnapshot, gp guestPrincipal, remembered bool) {
	writeJSON(w, http.StatusOK, struct {
		Room  guestSnapshot   `json:"room"`
		Guest guestSessionDTO `json:"guest"`
	}{Room: snapshot, Guest: guestSessionDTO{
		MemberID: gp.memberID, Name: gp.name, CSRFToken: s.guestCSRF(gp.raw), ExpiresAt: gp.expiresAt.UTC(),
		Remembered: remembered,
	}})
}

func (s *Server) partyGuestSession(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, false)
	if !ok || !s.guestReadAllowed(w, gp) {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		RoomID    string    `json:"roomId"`
		MemberID  string    `json:"memberId"`
		Name      string    `json:"name"`
		CSRFToken string    `json:"csrfToken"`
		ExpiresAt time.Time `json:"expiresAt"`
	}{gp.roomID, gp.memberID, gp.name, s.guestCSRF(gp.raw), gp.expiresAt.UTC()})
}

func (s *Server) partyGuestSnapshot(w http.ResponseWriter, r *http.Request) {
	gp, ok := s.guestPrelude(w, r, false)
	if !ok || !s.guestReadAllowed(w, gp) {
		return
	}
	snapshot, found, reason := s.guestSnapshotFor(gp)
	if !found {
		guestSessionExpired(w, s.clearGuestCookie, reason)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) partyGuestLeave(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	raw := guestCookieValue(r)
	if raw == "" {
		s.clearGuestCookie(w)
		writeNoContent(w)
		return
	}
	gp, result, _ := s.guestLookup(raw, r.PathValue("roomID"), false)
	switch result {
	case guestExpired:
		s.clearGuestCookie(w)
		writeNoContent(w)
		return
	case guestRemoved:
		writeNoContent(w)
		return
	case guestWrongRoom:
		partyError(w, http.StatusNotFound)
		return
	}
	if !s.verifyGuestCSRF(raw, r.Header.Get("X-CSRF-Token")) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Missing or invalid CSRF token.", 0, "")
		return
	}
	p := &s.parties
	p.mu.Lock()
	if gs := p.guests[gp.tokenHash]; gs != nil && gs.id == gp.sessionID {
		p.revokeGuestSession(gs)
	}
	p.mu.Unlock()
	s.clearGuestCookie(w)
	s.logGuest("leave", gp.roomID, gp.memberID, r)
	writeNoContent(w)
}

// --- guest events --------------------------------------------------------

func (s *Server) partyGuestEvents(w http.ResponseWriter, r *http.Request) {
	// The member route is GET-only. HEAD would otherwise open a stream, hold a
	// slot and keep the guest's idle timer alive.
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.", 0, "")
		return
	}
	gp, ok := s.guestPrelude(w, r, false)
	if !ok {
		return
	}
	// A reconnect loop must not churn the room: connects are limited per guest
	// session and per source. The source bucket is charged only by a connect
	// the session limit allowed, so a looping guest spends its own allowance
	// and, behind a shared address, at most its session's share of the source's.
	if !s.rateLimit("guest-events:"+gp.sessionID, guestEventsSessionMinute, time.Minute) ||
		!s.rateLimit("guest-events-ip:"+s.clientKey(r), guestEventsIPMinute, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Reconnecting too often. Try again soon.", 60, "")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := newPartyStream(cancel, true)
	room, status, reason := s.subscribeGuest(gp, stream)
	if room == nil {
		if status == http.StatusUnauthorized {
			guestSessionExpired(w, s.clearGuestCookie, reason)
		} else {
			partyError(w, status)
		}
		return
	}
	defer s.releasePartyStream(room, stream)

	revision, alive, reason := s.guestRevision(gp)
	if !alive {
		guestSessionExpired(w, s.clearGuestCookie, reason)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	if !writePartyEvent(w, controller, fmt.Sprintf("event: revision\ndata: %d\n\n", revision)) {
		return
	}
	heartbeat := time.NewTicker(partyHeartbeat)
	defer heartbeat.Stop()
	var gate presenceGate
	defer gate.stop()
	for {
		var keepalive, sendPresence bool
		select {
		case <-ctx.Done():
			return
		case endReason := <-stream.end:
			if endReason != "" {
				writePartyEvent(w, controller, guestEndEvent(endReason))
			}
			return
		case <-stream.changed:
		case <-stream.presence:
			if sendPresence = gate.note(time.Now()); !sendPresence {
				continue
			}
		case <-gate.due:
			if sendPresence = gate.fire(time.Now()); !sendPresence {
				continue
			}
		case <-heartbeat.C:
			keepalive = true
		}
		if sendPresence {
			if presence, alive := s.roomPresence(gp.roomID); alive &&
				!writePartyEvent(w, controller, presenceEvent(presence)) {
				return
			}
			continue
		}
		if keepalive {
			// Guests keep a room's host honest: a revoked host ends the room
			// within a minute even if no member stream is open.
			s.recheckPartyHost(ctx, gp.roomID)
		}
		latest, alive, endReason := s.guestRevision(gp)
		if !alive {
			if endReason != "" {
				writePartyEvent(w, controller, guestEndEvent(endReason))
			}
			return
		}
		switch {
		case latest != revision:
			if !writePartyEvent(w, controller, fmt.Sprintf("event: revision\ndata: %d\n\n", latest)) {
				return
			}
			revision = latest
		case keepalive:
			if !writePartyEvent(w, controller, ": keepalive\n\n") {
				return
			}
		}
	}
}

// guestRevision revalidates the guest's session and seat on every wake-up and
// refreshes its idle timer: an open event stream is an active guest. When the
// seat is gone it returns the reason its own cookie carries, if any.
func (s *Server) guestRevision(gp guestPrincipal) (uint64, bool, string) {
	p := &s.parties
	now := s.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	gs := p.guests[gp.tokenHash]
	if gs == nil || gs.id != gp.sessionID {
		reason, _ := p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		return 0, false, reason
	}
	if !now.Before(gs.expiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndEnded)
		return 0, false, guestEndEnded
	}
	if !now.Before(gs.idleExpiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndIdle)
		return 0, false, guestEndIdle
	}
	room := p.lookup(gp.roomID, now)
	if room == nil {
		p.recordGuestEndForSessionLocked(gp.roomID, gs.id, guestEndEnded)
		p.dropGuestSession(gs.id)
		return 0, false, guestEndEnded
	}
	if p.guests[gp.tokenHash] != gs || !room.guestSeat(gp) {
		reason := ""
		if room.guestBarred("", gp.tokenHash) {
			reason = guestEndRemoved
		} else {
			reason, _ = p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		}
		p.dropGuestSession(gs.id)
		return 0, false, reason
	}
	gs.idleExpiresAt = now.Add(guestIdleTTL)
	p.schedulePersistLocked(gs.roomID)
	return room.revision, true, ""
}

func (s *Server) subscribeGuest(gp guestPrincipal, stream *partyStream) (*partyRoom, int, string) {
	p := &s.parties
	now := s.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	gs := p.guests[gp.tokenHash]
	if gs == nil || gs.id != gp.sessionID {
		reason, _ := p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		return nil, http.StatusUnauthorized, reason
	}
	if !now.Before(gs.expiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndEnded)
		return nil, http.StatusUnauthorized, guestEndEnded
	}
	if !now.Before(gs.idleExpiresAt) {
		p.revokeGuestSessionBecause(gs, guestEndIdle)
		return nil, http.StatusUnauthorized, guestEndIdle
	}
	room := p.lookup(gp.roomID, now)
	if room == nil {
		p.recordGuestEndForSessionLocked(gp.roomID, gs.id, guestEndEnded)
		p.dropGuestSession(gs.id)
		return nil, http.StatusUnauthorized, guestEndEnded
	}
	if p.guests[gp.tokenHash] != gs || !room.guestSeat(gp) {
		reason := ""
		if room.guestBarred("", gp.tokenHash) {
			reason = guestEndRemoved
		} else {
			reason, _ = p.guestEndReasonLocked(gp.roomID, gp.tokenHash)
		}
		p.dropGuestSession(gs.id)
		return nil, http.StatusUnauthorized, reason
	}
	count := 0
	for _, sessionID := range room.streams {
		if sessionID == gp.sessionID {
			count++
		}
	}
	if p.guestEvents >= maxGuestEventStreams || count >= maxGuestEventPerGuest {
		return nil, http.StatusServiceUnavailable, ""
	}
	p.guestEvents++
	if room.streams == nil {
		room.streams = make(map[*partyStream]string)
	}
	room.streams[stream] = gp.sessionID
	if count == 0 {
		// Presence is not room content: it never moves the revision. Register
		// the stream first so this guest's own stream is told as well.
		room.presenceChanged()
	}
	return room, http.StatusOK, ""
}

// --- host guest-link routes ----------------------------------------------

func (s *Server) partyGuestEnable(w http.ResponseWriter, r *http.Request) {
	s.partyGuestLink(w, r, "enable")
}

func (s *Server) partyGuestRotate(w http.ResponseWriter, r *http.Request) {
	s.partyGuestLink(w, r, "rotate")
}

func (s *Server) partyGuestDisable(w http.ResponseWriter, r *http.Request) {
	s.partyGuestLink(w, r, "disable")
}

// partyGuestLink implements make-public, rotate and make-private. All need the
// host seat, exact Origin and CSRF.
func (s *Server) partyGuestLink(w http.ResponseWriter, r *http.Request, op string) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	// Visibility changes are not optimistic edits. They are conflict-checked by
	// link state (public on a public room, private on a private one, rotate on
	// a private room are 409), so a stale or missing revision never blocks the
	// host. A `revision` is accepted, and ignored, for older clients.
	var body struct {
		Revision             *uint64 `json:"revision"`
		GuestLinkMinutes     *int    `json:"guestLinkMinutes"`
		GuestAcknowledgement *bool   `json:"guestAcknowledgement"`
	}
	if !readOptionalPartyJSON(w, r, &body) {
		return
	}
	minutes := partyGuestLinkDefaultMinutes
	switch op {
	case "disable":
		if body.GuestLinkMinutes != nil || body.GuestAcknowledgement != nil {
			partyError(w, http.StatusBadRequest)
			return
		}
	case "enable":
		if !requireGuestAck(w, body.GuestAcknowledgement) {
			return
		}
		fallthrough
	default:
		if minutes, ok = validGuestMinutes(w, body.GuestLinkMinutes); !ok {
			return
		}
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
	p := &s.parties
	now := s.now()
	p.mu.Lock()
	room, status := s.partyAccess(roomID, sessionID, true, nil)
	if room == nil {
		p.mu.Unlock()
		partyError(w, status)
		return
	}
	if ctx.Err() != nil {
		p.mu.Unlock()
		partyError(w, http.StatusServiceUnavailable)
		return
	}
	invite := ""
	switch op {
	case "enable":
		if room.public {
			p.mu.Unlock()
			partyError(w, http.StatusConflict)
			return
		}
		if p.countPublicRooms() >= maxPartyPublicRooms {
			p.mu.Unlock()
			partyError(w, http.StatusServiceUnavailable)
			return
		}
		invite = s.makePublic(room, minutes, now)
	case "rotate":
		if !room.public {
			p.mu.Unlock()
			partyError(w, http.StatusConflict)
			return
		}
		invite = s.setGuestInvite(room, minutes, now)
	case "disable":
		if !room.public {
			p.mu.Unlock()
			partyError(w, http.StatusConflict)
			return
		}
		p.makePrivate(room)
	}
	room.bump()
	revision, expires := room.revision, room.guestExpiresAt
	p.mu.Unlock()
	if op == "disable" {
		s.logGuest("made_private", roomID, "", r)
		writeNoContent(w)
		return
	}
	s.logGuest(map[string]string{"enable": "made_public", "rotate": "link_rotated"}[op], roomID, "", r)
	code := http.StatusOK
	if op == "enable" {
		code = http.StatusCreated
	}
	writeJSON(w, code, struct {
		GuestInvite    string    `json:"guestInvite"`
		GuestURL       string    `json:"guestUrl"`
		GuestExpiresAt time.Time `json:"guestExpiresAt"`
		Revision       uint64    `json:"revision"`
	}{invite, s.guestURL(roomID, invite), expires.UTC(), revision})
}
