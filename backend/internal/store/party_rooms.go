package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Party rooms (Jam) survive a server restart in SQLite. Only hashes of
// secrets are stored — exactly what the in-memory implementation kept:
// the member-invite hash, the public-link hash, guest identity and
// room-cookie hashes. No plaintext invite, token or cookie ever reaches
// this package. Tables are additive (see migrate in store.go); an older
// binary ignores them.
//
// A room is persisted as one snapshot: SavePartyRoom rewrites the room
// row and all of its child rows (members, entries, joined records with
// their ban cookie keys, and live guest sessions) in a single
// transaction, so a reader only ever sees the whole room at one
// revision. Rooms are small (bounded by the API caps), so a rewrite is
// a handful of rows.

type PartyRoomRecord struct {
	ID        string
	Name      string
	HostID    string // member ID of the current host seat
	Revision  uint64
	Presence  uint64
	CreatedAt time.Time
	ExpiresAt time.Time

	MembersCanAdd     bool
	MembersCanControl bool
	GuestAudio        bool
	RadioSource       bool

	PlaybackEntryID    string // "" means no current entry
	PlaybackPlaying    bool
	PlaybackPositionMs int64
	PlaybackAnchoredAt time.Time

	ContextJSON string

	InviteHash string

	Public         bool
	AutoName       bool
	HostLabel      string
	GuestHash      string // SHA-256 of the public-link invite; "" while private
	GuestExpiresAt time.Time
	GuestMintedAt  time.Time
	GuestMax       int

	// SavedAt is when this snapshot was written. DownAt is set only by the
	// graceful-shutdown flush (the moment the server stopped); it stays
	// zero after a crash, where SavedAt is the downtime reference instead.
	SavedAt time.Time
	DownAt  time.Time

	Members       []PartyMemberRecord
	Entries       []PartyEntryRecord
	Joined        []PartyJoinedRecord
	GuestSessions []PartyGuestSessionRecord
}

type PartyMemberRecord struct {
	MemberID  string
	SessionID string // app session ID for members; guest session ID (gst_…) for guests
	UserID    string // Jellyfin account for members; "" for guests
	Name      string
	Guest     bool
	JoinedID  string
	Profile   bool
}

type PartyEntryRecord struct {
	EntryID     string
	TrackID     string
	AddedBy     string // member ID; "" after that member left
	AddedByName string
	Title       string
	Artist      string
	DurationMs  int64
}

type PartyJoinedRecord struct {
	JoinedID     string
	Guest        bool
	Name         string
	UserID       string // member: Jellyfin account
	IdentityHash string // guest: SHA-256 of the identity cookie
	CookieHashes []string
	First        time.Time
	Last         time.Time
	Banned       bool
	BanSeq       uint64
}

type PartyGuestSessionRecord struct {
	TokenHash     string // SHA-256 (hex) of the raw room-cookie token
	SessionID     string
	MemberID      string
	ExpiresAt     time.Time
	IdleExpiresAt time.Time
}

func millisOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return nowMillis(t)
}

func timeOrZero(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return fromMillis(ms)
}

const partyRoomColumns = `id, name, host_member_id, revision, presence, created_at, expires_at,
	members_can_add, members_can_control, guest_audio, playback_entry_id, playback_playing,
	playback_position_ms, playback_anchored_at, invite_hash, public, auto_name, host_label,
	guest_hash, guest_expires_at, guest_minted_at, guest_max, saved_at, down_at, radio_source,
	context_json`

func scanPartyRoomRow(scan func(...any) error) (*PartyRoomRecord, error) {
	var r PartyRoomRecord
	var revision, presence int64
	var created, expires, anchored, guestExp, guestMinted, saved, down int64
	var canAdd, canControl, guestAudio, pub, autoName, playing, radioSource int
	var guestMax int64
	err := scan(&r.ID, &r.Name, &r.HostID, &revision, &presence, &created, &expires,
		&canAdd, &canControl, &guestAudio, &r.PlaybackEntryID, &playing, &r.PlaybackPositionMs,
		&anchored, &r.InviteHash, &pub, &autoName, &r.HostLabel, &r.GuestHash,
		&guestExp, &guestMinted, &guestMax, &saved, &down, &radioSource, &r.ContextJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Revision = uint64(revision)
	r.Presence = uint64(presence)
	r.CreatedAt = timeOrZero(created)
	r.ExpiresAt = fromMillis(expires)
	r.MembersCanAdd = canAdd != 0
	r.MembersCanControl = canControl != 0
	r.GuestAudio = guestAudio != 0
	r.RadioSource = radioSource != 0
	r.PlaybackPlaying = playing != 0
	r.PlaybackAnchoredAt = timeOrZero(anchored)
	r.Public = pub != 0
	r.AutoName = autoName != 0
	r.GuestExpiresAt = timeOrZero(guestExp)
	r.GuestMintedAt = timeOrZero(guestMinted)
	r.GuestMax = int(guestMax)
	r.SavedAt = timeOrZero(saved)
	r.DownAt = timeOrZero(down)
	return &r, nil
}

// SavePartyRoom rewrites one room and all of its children atomically.
func (s *Store) SavePartyRoom(ctx context.Context, r PartyRoomRecord) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO party_rooms (`+partyRoomColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name = excluded.name, host_member_id = excluded.host_member_id,
		revision = excluded.revision, presence = excluded.presence, created_at = excluded.created_at,
		expires_at = excluded.expires_at, members_can_add = excluded.members_can_add,
		members_can_control = excluded.members_can_control,
		guest_audio = excluded.guest_audio, playback_entry_id = excluded.playback_entry_id,
		playback_playing = excluded.playback_playing, playback_position_ms = excluded.playback_position_ms,
		playback_anchored_at = excluded.playback_anchored_at, invite_hash = excluded.invite_hash,
		public = excluded.public, auto_name = excluded.auto_name, host_label = excluded.host_label,
		guest_hash = excluded.guest_hash, guest_expires_at = excluded.guest_expires_at,
		guest_minted_at = excluded.guest_minted_at, guest_max = excluded.guest_max,
		saved_at = excluded.saved_at, down_at = excluded.down_at, radio_source = excluded.radio_source,
		context_json = excluded.context_json`,
		r.ID, r.Name, r.HostID, int64(r.Revision), int64(r.Presence), millisOrZero(r.CreatedAt),
		nowMillis(r.ExpiresAt), boolInt(r.MembersCanAdd), boolInt(r.MembersCanControl), boolInt(r.GuestAudio),
		r.PlaybackEntryID, boolInt(r.PlaybackPlaying), r.PlaybackPositionMs, millisOrZero(r.PlaybackAnchoredAt),
		r.InviteHash, boolInt(r.Public), boolInt(r.AutoName), r.HostLabel, r.GuestHash,
		millisOrZero(r.GuestExpiresAt), millisOrZero(r.GuestMintedAt), int64(r.GuestMax),
		millisOrZero(r.SavedAt), millisOrZero(r.DownAt), boolInt(r.RadioSource), r.ContextJSON); err != nil {
		return err
	}
	for _, table := range []string{
		"party_room_members", "party_room_entries", "party_room_joined",
		"party_room_joined_cookies", "party_room_guest_sessions",
	} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE room_id = ?`, r.ID); err != nil {
			return err
		}
	}
	for seq, m := range r.Members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO party_room_members
			(room_id, seq, member_id, session_id, user_id, name, guest, joined_id, profile)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, seq, m.MemberID, m.SessionID, m.UserID, m.Name, boolInt(m.Guest), m.JoinedID, boolInt(m.Profile)); err != nil {
			return err
		}
	}
	for seq, e := range r.Entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO party_room_entries
			(room_id, seq, entry_id, track_id, added_by, added_by_name, title, artist, duration_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, seq, e.EntryID, e.TrackID, e.AddedBy, e.AddedByName, e.Title, e.Artist, e.DurationMs); err != nil {
			return err
		}
	}
	for seq, j := range r.Joined {
		if _, err := tx.ExecContext(ctx, `INSERT INTO party_room_joined
			(room_id, seq, joined_id, guest, name, user_id, identity_hash, first_at, last_at, banned, ban_seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.ID, seq, j.JoinedID, boolInt(j.Guest), j.Name, j.UserID, j.IdentityHash,
			nowMillis(j.First), nowMillis(j.Last), boolInt(j.Banned), int64(j.BanSeq)); err != nil {
			return err
		}
		for cseq, hash := range j.CookieHashes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO party_room_joined_cookies
				(room_id, joined_id, cookie_hash, seq) VALUES (?, ?, ?, ?)`,
				r.ID, j.JoinedID, hash, cseq); err != nil {
				return err
			}
		}
	}
	for _, gs := range r.GuestSessions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO party_room_guest_sessions
			(room_id, token_hash, session_id, member_id, expires_at, idle_expires_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			r.ID, gs.TokenHash, gs.SessionID, gs.MemberID, nowMillis(gs.ExpiresAt), nowMillis(gs.IdleExpiresAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Existing rooms keep queue mode. Older binaries ignore the additive column.
func (s *Store) addPartyRadioSourceColumn(ctx context.Context) error {
	return s.addPartyColumn(ctx, "radio_source",
		`ALTER TABLE party_rooms ADD COLUMN radio_source INTEGER NOT NULL DEFAULT 0 CHECK (radio_source IN (0, 1))`)
}

// Members keep playback control by default: an older database gets true for
// existing rooms, matching the in-memory default.
func (s *Store) addPartyMembersCanControlColumn(ctx context.Context) error {
	return s.addPartyColumn(ctx, "members_can_control",
		`ALTER TABLE party_rooms ADD COLUMN members_can_control INTEGER NOT NULL DEFAULT 1`)
}

// Context is a sanitized JSON object, empty when the room has none.
func (s *Store) addPartyContextColumn(ctx context.Context) error {
	return s.addPartyColumn(ctx, "context_json",
		`ALTER TABLE party_rooms ADD COLUMN context_json TEXT NOT NULL DEFAULT ''`)
}

func (s *Store) addPartyColumn(ctx context.Context, name, alter string) error {
	var present bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM pragma_table_info('party_rooms') WHERE name = ?)`, name,
	).Scan(&present); err != nil {
		return err
	}
	if present {
		return nil
	}
	_, err := s.db.ExecContext(ctx, alter)
	return err
}

// LoadPartyRooms returns every persisted room with its children, in
// creation order. Expired rooms are returned too; the caller drops them.
func (s *Store) LoadPartyRooms(ctx context.Context) ([]PartyRoomRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+partyRoomColumns+`
		FROM party_rooms ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	var rooms []PartyRoomRecord
	for rows.Next() {
		rec, err := scanPartyRoomRow(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		rooms = append(rooms, *rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range rooms {
		if err := s.loadPartyRoomChildren(ctx, &rooms[i]); err != nil {
			return nil, err
		}
	}
	return rooms, nil
}

func (s *Store) loadPartyRoomChildren(ctx context.Context, r *PartyRoomRecord) error {
	mrows, err := s.db.QueryContext(ctx, `SELECT member_id, session_id, user_id, name, guest, joined_id, profile
		FROM party_room_members WHERE room_id = ? ORDER BY seq ASC`, r.ID)
	if err != nil {
		return err
	}
	for mrows.Next() {
		var m PartyMemberRecord
		var guest, profile int
		if err := mrows.Scan(&m.MemberID, &m.SessionID, &m.UserID, &m.Name, &guest, &m.JoinedID, &profile); err != nil {
			mrows.Close()
			return err
		}
		m.Guest, m.Profile = guest != 0, profile != 0
		r.Members = append(r.Members, m)
	}
	if err := mrows.Err(); err != nil {
		mrows.Close()
		return err
	}
	mrows.Close()

	erows, err := s.db.QueryContext(ctx, `SELECT entry_id, track_id, added_by, added_by_name, title, artist, duration_ms
		FROM party_room_entries WHERE room_id = ? ORDER BY seq ASC`, r.ID)
	if err != nil {
		return err
	}
	for erows.Next() {
		var e PartyEntryRecord
		if err := erows.Scan(&e.EntryID, &e.TrackID, &e.AddedBy, &e.AddedByName, &e.Title, &e.Artist, &e.DurationMs); err != nil {
			erows.Close()
			return err
		}
		r.Entries = append(r.Entries, e)
	}
	if err := erows.Err(); err != nil {
		erows.Close()
		return err
	}
	erows.Close()

	jrows, err := s.db.QueryContext(ctx, `SELECT joined_id, guest, name, user_id, identity_hash, first_at, last_at, banned, ban_seq
		FROM party_room_joined WHERE room_id = ? ORDER BY seq ASC`, r.ID)
	if err != nil {
		return err
	}
	joinedIndex := make(map[string]int)
	for jrows.Next() {
		var j PartyJoinedRecord
		var guest, banned int
		var first, last, banSeq int64
		if err := jrows.Scan(&j.JoinedID, &guest, &j.Name, &j.UserID, &j.IdentityHash, &first, &last, &banned, &banSeq); err != nil {
			jrows.Close()
			return err
		}
		j.Guest, j.Banned = guest != 0, banned != 0
		j.First, j.Last, j.BanSeq = fromMillis(first), fromMillis(last), uint64(banSeq)
		joinedIndex[j.JoinedID] = len(r.Joined)
		r.Joined = append(r.Joined, j)
	}
	if err := jrows.Err(); err != nil {
		jrows.Close()
		return err
	}
	jrows.Close()

	crows, err := s.db.QueryContext(ctx, `SELECT joined_id, cookie_hash
		FROM party_room_joined_cookies WHERE room_id = ? ORDER BY joined_id ASC, seq ASC`, r.ID)
	if err != nil {
		return err
	}
	for crows.Next() {
		var joinedID, hash string
		if err := crows.Scan(&joinedID, &hash); err != nil {
			crows.Close()
			return err
		}
		if index, ok := joinedIndex[joinedID]; ok {
			r.Joined[index].CookieHashes = append(r.Joined[index].CookieHashes, hash)
		}
	}
	if err := crows.Err(); err != nil {
		crows.Close()
		return err
	}
	crows.Close()

	grows, err := s.db.QueryContext(ctx, `SELECT token_hash, session_id, member_id, expires_at, idle_expires_at
		FROM party_room_guest_sessions WHERE room_id = ?`, r.ID)
	if err != nil {
		return err
	}
	for grows.Next() {
		var gs PartyGuestSessionRecord
		var expires, idle int64
		if err := grows.Scan(&gs.TokenHash, &gs.SessionID, &gs.MemberID, &expires, &idle); err != nil {
			grows.Close()
			return err
		}
		gs.ExpiresAt, gs.IdleExpiresAt = fromMillis(expires), fromMillis(idle)
		r.GuestSessions = append(r.GuestSessions, gs)
	}
	return grows.Err()
}

// DeletePartyRoom removes a room and every child row. Ending a room is
// the only path that deletes persisted state outside restore/purge.
func (s *Store) DeletePartyRoom(ctx context.Context, roomID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, table := range []string{
		"party_room_members", "party_room_entries", "party_room_joined",
		"party_room_joined_cookies", "party_room_guest_sessions",
	} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE room_id = ?`, roomID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM party_rooms WHERE id = ?`, roomID); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeExpiredPartyRooms deletes persisted rooms past their expiry and
// returns how many it removed.
func (s *Store) PurgeExpiredPartyRooms(ctx context.Context, now time.Time) (int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM party_rooms WHERE expires_at <= ?`, nowMillis(now))
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, id := range ids {
		if err := s.DeletePartyRoom(ctx, id); err != nil {
			return int64(len(ids)), err
		}
	}
	return int64(len(ids)), nil
}
