package api

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	maxPartyRooms   = 16
	maxPartyMembers = 8
	maxPartyEntries = 50
	// One account may host only a few live rooms, so a single session cannot
	// reserve the global room map.
	maxPartyRoomsPerHost = 2
	// Members may keep several tabs or devices open; a single tab can overlap
	// a reconnect with its previous stream. The per-member cap is global across
	// rooms, like the room audio cap.
	maxPartyEventStreams   = 64
	maxPartyEventPerMember = 4
	// Room direct audio has its own limit, separate from personal direct
	// streams and from the progressive room allowance.
	maxPartyAudioStreams   = 16
	maxPartyAudioPerMember = 2 // A media element can overlap a seek with its old request.
	partyMaxNameRunes      = 40
	partyRoomTTL           = 4 * time.Hour
	partyHostCheckInterval = 60 * time.Second
)

// partyRooms owns all room state. mu protects the maps and stream counters;
// network calls and stream writes never hold it.
type partyRooms struct {
	radioEnabled     bool
	mu               sync.Mutex
	rooms            map[string]*partyRoom
	eventCount       int
	audioCount       int
	progressiveCount int
	// Guest sessions live only here. guests is keyed by the SHA-256 of the
	// cookie token; guestByID maps a session ID to that key. Both are touched
	// only under mu. guestEvents counts guest event streams, separately from
	// eventCount, so a guest flood cannot starve member streams.
	guests      map[string]*guestSession
	guestByID   map[string]string
	guestEvents int
	// guestAudioCount counts admitted guest audio streams process-wide,
	// apart from member room audio, so guests cannot starve members.
	guestAudioCount int
	// guestEnds remembers why a guest session ended for a short while, so a
	// guest that polls after its seat is gone can still name the cause. Keys
	// hold only hashes; nothing here can be used to re-enter a room.
	guestEnds   map[guestEndKey]guestEndEntry
	guestEndSeq uint64
	janitor     *time.Timer
	// audioWork bounds negotiations and the pre-admission phase of streams.
	audioWork         int
	audioWorkByMember map[string]int
	stopped           bool
	// revoked remembers recently logged-out app sessions so a create or join
	// that raced its session-existence check cannot leave an orphan behind.
	revoked map[string]time.Time
	// banSeq orders bans across rooms so the oldest is dropped first.
	banSeq uint64
	// clock is the server clock, for record timestamps.
	clock func() time.Time
	// afterFunc schedules the per-room auto-advance timer. Nil means
	// time.AfterFunc; tests may inject a capturing scheduler.
	afterFunc func(time.Duration, func()) *time.Timer
	// lastIdentityPurge is when the janitor last purged idle remembered
	// identities.
	lastIdentityPurge time.Time
	// Persistence (see party_persist.go). persistEnabled is set only by
	// New after a successful restore wiring; servers built as struct
	// literals in tests stay in-memory only. All fields below are
	// guarded by mu, except the channels' contents.
	store          *store.Store
	logger         *slog.Logger
	persistEnabled bool
	restored       bool
	shutdownDone   bool
	persistDirty   map[string]struct{}
	persistDeleted map[string]struct{}
	persistTimer   *time.Timer
	persistWake    chan struct{}
	persistStop    chan struct{}
	persistStopped bool
	persistWG      sync.WaitGroup
}

type partyRoom struct {
	id         string
	name       string
	host       string // member ID of the current host
	revision   uint64
	members    []partyMember
	settings   partySettings
	source     partySource
	entries    []partyEntry
	playback   partyPlayback
	inviteHash string
	expiresAt  time.Time
	timer      *time.Timer
	// advanceTimer fires when the playing entry reaches its end; the server
	// advances the queue itself, so no client's device has to report "ended"
	// for the room to keep moving. It is cancelled and re-armed on every
	// room change (see bump) and stopped when the room ends.
	advanceTimer *time.Timer
	// parties is the owning collection, for the clock and the timer
	// scheduler bump needs. Set once at creation.
	parties *partyRooms
	// guestTokens maps SHA-256(token) to a guest search result for this room.
	// A token is opaque: the track it names never leaves the server.
	guestTokens   map[string]guestSearchToken
	guestTokenSeq uint64
	streams       map[*partyStream]string
	audio         map[*partyAudioStream]struct{}
	negotiations  map[partyNegotiationKey]partyNegotiationEntry
	hostCheckedAt time.Time // bounded host revalidation for idle rooms

	// Visibility. A public room has a public link: guestHash is the SHA-256 of
	// its invite (the invite itself is never stored) and guestExpiresAt when it
	// stops admitting new people. Both are empty while the room is private.
	// autoName marks a name the server chose, which follows a visibility change.
	public         bool
	autoName       bool
	hostLabel      string // the creator's display name, for the default room name
	guestHash      string
	guestExpiresAt time.Time
	guestMintedAt  time.Time
	createdAt      time.Time
	guestMax       int // per-room guest cap
	// settings.GuestAudio is the host's per-room phone-listening opt-in:
	// guests in a public room may listen on their own devices through this
	// service, using the host's upstream session. It defaults to ON whenever
	// a guest link is created (makePublic) and to off while the room is
	// private; the host switches it off in settings to keep guests on the
	// host's speaker.
	guestAudioStreams map[*guestAudioStream]struct{}
	// joined is everyone who ever sat in the room, members and guests, for
	// the life of the room. Bans live on these records: a barred member is
	// barred by Jellyfin account and a barred guest by identity and room
	// cookie, so a fresh session or cookie does not get back in.
	joined []*partyJoined
	// presence counts guest presence changes (a guest's first event stream
	// opening or its last one closing). Presence is visible state but not room
	// content: it never moves revision, so a guest that reconnects cannot make
	// the host's revision-checked edits fail or force every client to refetch.
	// Streams are told through a coalesced presence event instead.
	presence uint64
}

type partyMember struct {
	id        string
	sessionID string
	userID    string
	name      string
	// guest marks an anonymous, room-scoped guest seat. Its sessionID is a
	// guest session ID, never an app session ID, and userID is empty.
	guest bool
	// joinedID is the room's record of this person.
	joinedID string
	// profile marks a member whose name is a profile name rather than the
	// Jellyfin name. Guests are only ever shown profile names.
	profile bool
}

type partySettings struct {
	MembersCanAdd bool `json:"membersCanAdd"`
	// GuestAudio is the host's phone-listening opt-in for guests. It is
	// always present: false in a private room, true from the moment a guest
	// link is created until the host turns it off.
	GuestAudio bool `json:"guestAudio"`
}

type partyLimits struct {
	Members int `json:"members"`
	Entries int `json:"entries"`
}

type partyEntry struct {
	id          string
	trackID     string
	addedBy     string // member ID; empty after that member left
	addedByName string
	// Display strings captured from the adding member's view. They are what
	// guests see; a track ID or any other identifier never reaches a guest.
	title      string
	artist     string
	durationMs int64
}

type partyPlayback struct {
	EntryID    *string   `json:"entryId"`
	Playing    bool      `json:"playing"`
	PositionMs int64     `json:"positionMs"`
	AnchoredAt time.Time `json:"anchoredAt"`
	ServerTime time.Time `json:"serverTime"`
}

// partyView is an immutable capture of the room made under the lock. Rendering
// it after network I/O never reads mutable room state.
type partyView struct {
	source                partySource
	radioListeningAllowed bool
	id                    string
	name                  string
	host                  string
	revision              uint64
	you                   string
	members               []partyMemberDTO
	settings              partySettings
	entries               []partyEntry
	playback              partyPlayback
	public                bool
	guestMeta             *partyGuestMeta
}

type partySnapshot struct {
	Source                string           `json:"source"`
	RadioListeningAllowed bool             `json:"radioListeningAllowed"`
	ID                    string           `json:"id"`
	Name                  string           `json:"name"`
	Visibility            string           `json:"visibility"`
	Revision              uint64           `json:"revision"`
	Host                  bool             `json:"host"`
	You                   string           `json:"you"`
	Members               []partyMemberDTO `json:"members"`
	Settings              partySettings    `json:"settings"`
	Limits                partyLimits      `json:"limits"`
	Entries               []partyEntryDTO  `json:"entries"`
	Playback              partyPlayback    `json:"playback"`
	// Guest is present only for the host of a public room, and never carries
	// the invite.
	Guest *partyGuestMeta `json:"guest,omitempty"`
}

type partyMemberDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   bool   `json:"host"`
	Online bool   `json:"online"`
	// Kind is "member" or "guest".
	Kind string `json:"kind"`
}

type partyGuestMeta struct {
	ExpiresAt *time.Time `json:"expiresAt"`
	Joined    int        `json:"joined"`
	Max       int        `json:"max"`
}

type partyEntryDTO struct {
	ID          string    `json:"id"`
	AddedBy     *string   `json:"addedBy"`
	AddedByName string    `json:"addedByName"`
	Track       *trackDTO `json:"track"`
}

func (r *partyRoom) view(sessionID string) partyView {
	online := make(map[string]bool, len(r.members))
	for _, session := range r.streams {
		online[session] = true
	}
	view := partyView{
		id: r.id, name: r.name, host: r.host, revision: r.revision,
		source:   r.source,
		settings: r.settings, entries: slices.Clone(r.entries), playback: r.playback,
		members: make([]partyMemberDTO, 0, len(r.members)),
	}
	view.public = r.public
	for _, member := range r.members {
		if member.sessionID == sessionID {
			view.you = member.id
			view.radioListeningAllowed = !member.guest && r.parties != nil && r.parties.radioEnabled
		}
		dto := partyMemberDTO{
			ID: member.id, Name: member.name, Host: member.id == r.host, Online: online[member.sessionID],
			Kind: "member",
		}
		if member.guest {
			dto.Kind = "guest"
		}
		view.members = append(view.members, dto)
	}
	if r.public && view.you != "" && view.you == r.host {
		view.guestMeta = r.guestMeta()
	}
	return view
}

// guestMeta describes the public link to the host. It never includes the invite.
func (r *partyRoom) guestMeta() *partyGuestMeta {
	expires := r.guestExpiresAt.UTC()
	return &partyGuestMeta{ExpiresAt: &expires, Joined: r.guestCount(), Max: r.guestMax}
}

func (r *partyRoom) visibility() string {
	if r.public {
		return "public"
	}
	return "private"
}

func (r *partyRoom) guestCount() int {
	count := 0
	for _, member := range r.members {
		if member.guest {
			count++
		}
	}
	return count
}

// partyWaitingDuplicate reports whether two entries at or after the current
// entry carry the same track. Adds prevent this, but a reorder or a
// playback pick can move a played copy back into the waiting region and
// create it, so those writes check it too. With no current entry the whole
// queue is the slice.
func partyWaitingDuplicate(entries []partyEntry, current *string) bool {
	start := 0
	if current != nil {
		if i := slices.IndexFunc(entries, func(e partyEntry) bool { return e.id == *current }); i >= 0 {
			start = i
		}
	}
	seen := make(map[string]struct{}, len(entries)-start)
	for _, entry := range entries[start:] {
		if _, dup := seen[entry.trackID]; dup {
			return true
		}
		seen[entry.trackID] = struct{}{}
	}
	return false
}

// partyTrackQueued reports whether the track is already the current song or
// still waiting. A song that has played and sits behind the current entry may
// be added again; two copies ahead of the room's position may not.
func partyTrackQueued(entries []partyEntry, current *string, trackID string) bool {
	start := 0
	if current != nil {
		if i := slices.IndexFunc(entries, func(e partyEntry) bool { return e.id == *current }); i >= 0 {
			start = i
		}
	}
	for _, entry := range entries[start:] {
		if entry.trackID == trackID {
			return true
		}
	}
	return false
}

func (v partyView) callerIsHost() bool {
	return v.you != "" && v.you == v.host
}

func (v partyView) snapshot(tracks map[string]partyTrack, now time.Time) partySnapshot {
	out := partySnapshot{
		Source: v.source.name(), RadioListeningAllowed: v.radioListeningAllowed,
		ID: v.id, Name: v.name, Visibility: partyVisibilityName(v.public),
		Revision: v.revision, Host: v.callerIsHost(), You: v.you, Guest: v.guestMeta,
		Members: slices.Clone(v.members), Settings: v.settings,
		Limits:  partyLimits{Members: maxPartyMembers, Entries: maxPartyEntries},
		Entries: make([]partyEntryDTO, 0, len(v.entries)), Playback: v.playback,
	}
	out.Playback.ServerTime = now.UTC()
	for _, entry := range v.entries {
		dto := partyEntryDTO{ID: entry.id, AddedByName: entry.addedByName}
		if entry.addedBy != "" {
			dto.AddedBy = ptr(entry.addedBy)
		}
		dto.Track = tracks[entry.trackID].dto
		out.Entries = append(out.Entries, dto)
	}
	return out
}

func (r *partyRoom) memberBySession(sessionID string) *partyMember {
	for index := range r.members {
		if r.members[index].sessionID == sessionID {
			return &r.members[index]
		}
	}
	return nil
}

func (r *partyRoom) memberByID(memberID string) *partyMember {
	for index := range r.members {
		if r.members[index].id == memberID {
			return &r.members[index]
		}
	}
	return nil
}

func (r *partyRoom) bump() {
	r.revision++
	// Every room change is a chance for a guest audio stream to go stale
	// (entry replaced, next changed, audio turned off, room made private):
	// cancel the ones that are no longer for the current or next entry.
	r.pruneGuestAudioLocked()
	// And a chance for the playback anchor to have moved or the queue to
	// have changed: re-arm the server-side auto-advance timer. The caller
	// holds the party lock.
	if r.parties != nil {
		r.parties.rearmPartyAdvanceLocked(r)
		// A revision bump is a committed room change: persist it
		// (debounced, off this lock) so the room survives a restart.
		r.parties.schedulePersistLocked(r.id)
	}
	for stream := range r.streams {
		select {
		case stream.changed <- struct{}{}:
		default:
		}
	}
}

// presenceChanged records a guest presence change and wakes every stream's
// presence gate. It does not touch revision.
func (r *partyRoom) presenceChanged() {
	r.presence++
	if r.parties != nil {
		r.parties.schedulePersistLocked(r.id)
	}
	for stream := range r.streams {
		select {
		case stream.presence <- struct{}{}:
		default:
		}
	}
}

func (p *partyRooms) lookup(roomID string, now time.Time) *partyRoom {
	room := p.rooms[roomID]
	if room != nil && !now.Before(room.expiresAt) {
		p.end(room)
		return nil
	}
	if room != nil {
		p.sweepGuests(room, now)
	}
	return room
}

func (p *partyRooms) end(room *partyRoom) {
	p.endWithReason(room, guestEndEnded)
}

// endWithReason closes a room. Member streams keep their old behaviour: they
// are cancelled with no final event. Guest streams get a final `end` event
// carrying the reason, because a guest has no other way to tell an ended room
// from a private switch or an idle timeout.
func (p *partyRooms) endWithReason(room *partyRoom, reason string) {
	delete(p.rooms, room.id)
	// Ending a room deletes its persisted rows (urgent, undebounced).
	p.schedulePartyDeleteLocked(room.id)
	if room.timer != nil {
		room.timer.Stop()
	}
	if room.advanceTimer != nil {
		room.advanceTimer.Stop()
		room.advanceTimer = nil
	}
	for _, member := range room.members {
		if member.guest {
			p.recordGuestEndForSessionLocked(room.id, member.sessionID, reason)
			p.dropGuestSession(member.sessionID)
		}
	}
	for stream := range room.streams {
		p.forgetStream(room, stream)
		if stream.guest {
			p.endGuestStreamLocked(stream, reason)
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

// releaseEventStream is called under the room lock by the event handler when
// it stops. Removing a member or ending the room already released its slots,
// so a missing stream is a no-op.
func (p *partyRooms) releaseEventStream(room *partyRoom, stream *partyStream) {
	sessionID, ok := room.streams[stream]
	if !ok {
		return
	}
	p.forgetStream(room, stream)
	member := room.memberBySession(sessionID)
	if p.rooms[room.id] != room || member == nil {
		return
	}
	for _, other := range room.streams {
		if other == sessionID {
			return
		}
	}
	// The last stream closing is the person's last sighting.
	if rec := room.joinedByID(member.joinedID); rec != nil {
		rec.last = p.nowTime()
	}
	if stream.guest {
		room.presenceChanged()
		return
	}
	room.bump()
}

func (p *partyRooms) releaseAudioStream(room *partyRoom, stream *partyAudioStream) {
	if _, ok := room.audio[stream]; !ok {
		return
	}
	delete(room.audio, stream)
	p.releaseAudioCount(stream)
}

// removeMember takes the member seat, its queued-entry attribution, and its
// open event and audio streams. ban bars the person (a Jellyfin account, or a
// guest identity and room cookie) from rejoining until the host lifts it.
func (p *partyRooms) removeMember(room *partyRoom, member partyMember, ban bool) {
	p.removeMemberWithReason(room, member, ban, "")
}

// removeMemberWithReason is removeMember for a guest transition whose cause a
// guest should see: private, idle, removed. It records the reason in the small
// guestEnds ring before the session is dropped, and the guest's streams receive
// a final `end` event with it.
func (p *partyRooms) removeMemberWithReason(room *partyRoom, member partyMember, ban bool, reason string) {
	if ban && !member.guest {
		// Removing the host's own second session (another device of the same
		// account) must not bar the host.
		if host := room.memberByID(room.host); host != nil && host.userID != "" && host.userID == member.userID {
			ban = false
		}
	}
	for index := range room.members {
		if room.members[index].id == member.id {
			room.members = slices.Delete(room.members, index, index+1)
			break
		}
	}
	rec := room.joinedByID(member.joinedID)
	if member.guest {
		// A guest's seat is its session: dropping the session revokes the
		// cookie. Banning records the cookie hash and bars the identity, so
		// neither a fresh room cookie nor a rejoin gets back in.
		if reason != "" {
			p.recordGuestEndForSessionLocked(room.id, member.sessionID, reason)
		}
		if ban {
			p.banGuestToken(rec, member.sessionID)
		}
		p.dropGuestSession(member.sessionID)
	}
	var sameAccount []partyMember
	if rec != nil {
		rec.last = p.nowTime()
		if ban {
			p.banSeq++
			rec.banned, rec.banSeq = true, p.banSeq
			if !member.guest && member.userID != "" {
				// A removed account loses every seat it holds, not just this one.
				for _, other := range room.members {
					if !other.guest && other.userID == member.userID {
						sameAccount = append(sameAccount, other)
					}
				}
			}
		}
	}
	for index := range room.entries {
		if room.entries[index].addedBy == member.id {
			room.entries[index].addedBy = ""
		}
	}
	for stream, sessionID := range room.streams {
		if sessionID == member.sessionID {
			p.forgetStream(room, stream)
			if member.guest && reason != "" {
				p.endGuestStreamLocked(stream, reason)
				continue
			}
			stream.cancel()
		}
	}
	for stream := range room.audio {
		if stream.sessionID == member.sessionID {
			delete(room.audio, stream)
			p.releaseAudioCount(stream)
			stream.cancel()
		}
	}
	for stream := range room.guestAudioStreams {
		if stream.sessionID == member.sessionID {
			delete(room.guestAudioStreams, stream)
			p.releaseGuestAudioCount(stream)
			stream.cancel()
		}
	}
	room.forgetNegotiations(member.sessionID)
	if ban {
		// A ban is a security write: flush it ahead of the debounce so
		// a hard kill right after the removal cannot quietly unban.
		p.schedulePersistUrgentLocked(room.id)
	}
	for _, other := range sameAccount {
		p.removeMember(room, other, false)
	}
}

func (p *partyRooms) removeSession(sessionID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.markRevokedLocked(sessionID)
	for _, room := range p.rooms {
		member := room.memberBySession(sessionID)
		if member == nil {
			continue
		}
		if member.id == room.host {
			p.end(room)
			continue
		}
		// Not a ban: the session is gone and the revoked set stops a racing
		// join. The account may sign in again and rejoin.
		p.removeMember(room, *member, false)
		room.bump()
	}
}

// markRevoked records a session that must never own a room again. Entries
// older than a room's maximum lifetime cannot race a create or join and are
// pruned here, so the map stays small.
func (p *partyRooms) markRevokedLocked(sessionID string) {
	now := time.Now()
	if p.revoked == nil {
		p.revoked = make(map[string]time.Time)
	}
	p.revoked[sessionID] = now
	for id, at := range p.revoked {
		if now.Sub(at) > partyRoomTTL {
			delete(p.revoked, id)
		}
	}
}

func (p *partyRooms) isRevokedLocked(sessionID string) bool {
	now := time.Now()
	at, ok := p.revoked[sessionID]
	if !ok {
		return false
	}
	if now.Sub(at) > partyRoomTTL {
		delete(p.revoked, sessionID)
		return false
	}
	return true
}

// countHostRooms counts live rooms whose current host belongs to the account.
// A room survives host transfer, so the cap follows the host seat, not the
// creator.
func (p *partyRooms) countHostRooms(userID string) int {
	if userID == "" {
		return 0
	}
	count := 0
	for _, room := range p.rooms {
		if host := room.memberByID(room.host); host != nil && host.userID == userID {
			count++
		}
	}
	return count
}

// hostSessionID returns the app session that currently holds the host seat.
func (r *partyRoom) hostSessionID() string {
	if host := r.memberByID(r.host); host != nil {
		return host.sessionID
	}
	return ""
}

func (s *Server) releasePartyStream(room *partyRoom, stream *partyStream) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	s.parties.releaseEventStream(room, stream)
}

func (s *Server) releasePartyAudio(room *partyRoom, stream *partyAudioStream) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	s.parties.releaseAudioStream(room, stream)
}

// StopPartyRooms closes event streams for a graceful shutdown and
// flushes live rooms to SQLite (down_at set) instead of ending them, so
// the next start restores them. See party_persist.go. Idempotent.
func (s *Server) StopPartyRooms() {
	s.shutdownPartyRooms()
}

func (p *partyRooms) create(sessionID, userID, userName string, now time.Time, lifetime time.Duration) (*partyRoom, string) {
	id := "room_" + randomToken(16)
	invite := randomToken(32)
	hostID := "mem_" + randomToken(16)
	room := &partyRoom{
		id: id, name: partyDefaultRoomName(userName), host: hostID, revision: 1,
		settings:   partySettings{MembersCanAdd: true},
		playback:   partyPlayback{AnchoredAt: now.UTC()},
		inviteHash: hashToken(invite), expiresAt: now.Add(lifetime), createdAt: now.UTC(),
		streams: make(map[*partyStream]string), audio: make(map[*partyAudioStream]struct{}),
		members:  []partyMember{{id: hostID, sessionID: sessionID, name: partyMemberName(userName)}},
		guestMax: partyMaxGuests, autoName: true, hostLabel: userName,
	}
	room.parties = p
	if p.rooms == nil {
		p.rooms = make(map[string]*partyRoom)
	}
	p.rooms[id] = room
	hostRecord := room.seatMemberRecord(userID, room.members[0].name, now)
	room.members[0].userID, room.members[0].joinedID = userID, hostRecord.id
	room.timer = time.AfterFunc(lifetime, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.rooms[id] == room {
			p.end(room)
		}
	})
	p.schedulePersistUrgentLocked(room.id)
	return room, invite
}

// accepts reports whether invite admits a **member**: the room's member invite,
// or, while the room is public and its link unexpired, the public link's. Both
// comparisons always run, so timing does not reveal which one matched or
// whether the room is public.
func (r *partyRoom) accepts(invite string, now time.Time) bool {
	hash := hashToken(invite)
	member := subtle.ConstantTimeCompare([]byte(r.inviteHash), []byte(hash))
	expected := dummyGuestHash
	if r.public && now.Before(r.guestExpiresAt) {
		expected = r.guestHash
	}
	public := subtle.ConstantTimeCompare([]byte(expected), []byte(hash))
	return member|public == 1
}

// cancelAudio closes active room streams, optionally only one member's. The
// stream handlers release their counters when they unwind.
func (r *partyRoom) cancelAudio(sessionID string) {
	for stream := range r.audio {
		if sessionID == "" || stream.sessionID == sessionID {
			stream.cancel()
		}
	}
}

// partyAccess is called under the room lock, before upstream work and again
// immediately before a write. Unknown room IDs and non-members look alike.
func (s *Server) partyAccess(roomID, sessionID string, hostOnly bool, revision *uint64) (*partyRoom, int) {
	// Restore runs synchronously in New before serving; this guard keeps
	// a future reordering from ever answering with a half-loaded map.
	if s.parties.persistEnabled && !s.parties.restored {
		return nil, http.StatusServiceUnavailable
	}
	room := s.parties.lookup(roomID, s.now())
	if room == nil {
		return nil, http.StatusNotFound
	}
	member := room.memberBySession(sessionID)
	// A guest seat is never reachable through a member route, even if a guest
	// session ID somehow reached one: member authorization answers as if the
	// caller were not in the room.
	if member == nil || member.guest {
		return nil, http.StatusNotFound
	}
	if hostOnly && member.id != room.host {
		return nil, http.StatusForbidden
	}
	if revision != nil && *revision != room.revision {
		return nil, http.StatusConflict
	}
	return room, http.StatusOK
}

func (s *Server) partyRead(roomID, sessionID string, hostOnly bool, revision *uint64) (partyView, int) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room, status := s.partyAccess(roomID, sessionID, hostOnly, revision)
	if room == nil {
		return partyView{}, status
	}
	return room.view(sessionID), status
}

// Joining and creating may introduce a session ID to the room map. Recheck
// it under the lock shared with removeSession so a concurrent logout cannot
// leave a room or seat owned by a session that is already gone.
func (s *Server) partySessionExists(ctx context.Context, auth *sessionAuth) bool {
	session, err := s.store.GetSession(ctx, auth.RawToken)
	return err == nil && session.ID == auth.Session.ID
}

// guestVisibleName is the name a guest is shown for a seat: a guest's own
// name, a member's profile name, and "Listener" for a member who has none, so
// a Jellyfin username (often an email address) never reaches a guest.
func (m partyMember) guestVisibleName() string {
	if m.guest || m.profile {
		return m.name
	}
	return "Listener"
}

func partyMemberName(userName string) string {
	name := partyCleanDisplayName(userName)
	if name == "" {
		return "Listener"
	}
	return name
}

func partyDefaultRoomName(userName string) string {
	name := partyCleanDisplayName(userName)
	if name == "" {
		name = "Party"
	}
	const suffix = "'s room"
	limit := partyMaxNameRunes - utf8.RuneCountInString(suffix)
	if runes := []rune(name); len(runes) > limit {
		name = string(runes[:limit])
	}
	return name + suffix
}

func partyCleanDisplayName(raw string) string {
	var builder strings.Builder
	for _, char := range strings.TrimSpace(raw) {
		if partyNameRuneAllowed(char) {
			builder.WriteRune(char)
		}
	}
	return strings.TrimSpace(builder.String())
}

// partyNameRuneAllowed excludes control and Unicode format characters. The
// latter include bidirectional overrides and zero-width separators that can
// disguise one display name as another.
func partyNameRuneAllowed(char rune) bool {
	return !unicode.IsControl(char) && !unicode.Is(unicode.Cf, char)
}

func partyValidRoomName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > partyMaxNameRunes {
		return "", false
	}
	for _, char := range name {
		if !partyNameRuneAllowed(char) {
			return "", false
		}
	}
	return name, true
}
