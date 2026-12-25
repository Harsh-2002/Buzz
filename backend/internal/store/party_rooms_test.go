package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func testPartyRoom(id string, expires time.Time) PartyRoomRecord {
	return PartyRoomRecord{
		ID: id, Name: "Listening room", HostID: "mem_host", Revision: 7, Presence: 3,
		CreatedAt: expires.Add(-time.Hour), ExpiresAt: expires,
		MembersCanAdd: true, MembersCanControl: true, GuestAudio: true,
		ContextJSON:     `{"kind":"playlist","id":"pl-1","title":"Mix","href":"/playlist/pl-1"}`,
		PlaybackEntryID: "entry_a", PlaybackPlaying: true, PlaybackPositionMs: 1234,
		PlaybackAnchoredAt: expires.Add(-2 * time.Hour),
		InviteHash:         "invitehash",
		Public:             true, AutoName: true, HostLabel: "Demo A",
		GuestHash: "guesthash", GuestExpiresAt: expires.Add(-time.Hour),
		GuestMintedAt: expires.Add(-3 * time.Hour), GuestMax: 6,
		SavedAt: expires.Add(-time.Hour), DownAt: expires.Add(-time.Hour),
		Members: []PartyMemberRecord{
			{MemberID: "mem_host", SessionID: "ses_host", UserID: "usr-a", Name: "Demo A", JoinedID: "jn_host", Profile: true},
			{MemberID: "mem_guest", SessionID: "gst_guest", Name: "Sam", Guest: true, JoinedID: "jn_guest"},
		},
		Entries: []PartyEntryRecord{
			{EntryID: "entry_a", TrackID: "trk-101", AddedBy: "mem_host", AddedByName: "Demo A", Title: "One", Artist: "Artist", DurationMs: 200_000},
			{EntryID: "entry_b", TrackID: "trk-102", AddedBy: "mem_guest", AddedByName: "Sam", Title: "Two", DurationMs: 180_000},
		},
		Joined: []PartyJoinedRecord{
			{JoinedID: "jn_host", Name: "Demo A", UserID: "usr-a", First: expires.Add(-2 * time.Hour), Last: expires.Add(-time.Hour)},
			{JoinedID: "jn_guest", Guest: true, Name: "Sam", IdentityHash: "idhash", CookieHashes: []string{"cookiehash1", "cookiehash2"}, First: expires.Add(-90 * time.Minute), Last: expires.Add(-30 * time.Minute), Banned: true, BanSeq: 5},
		},
		GuestSessions: []PartyGuestSessionRecord{
			{TokenHash: "tokenhash-" + id, SessionID: "gst-" + id, MemberID: "mem_guest", ExpiresAt: expires, IdleExpiresAt: expires.Add(-time.Minute)},
		},
	}
}

func TestPartyRoomSaveLoadRoundTrip(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	expires := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Millisecond)
	want := testPartyRoom("room_roundtrip", expires)
	if err := st.SavePartyRoom(ctx, want); err != nil {
		t.Fatal(err)
	}
	// Rewriting the same room replaces children wholesale.
	want2 := want
	want2.Revision = 8
	want2.Members = want.Members[:1]
	want2.GuestSessions = nil
	if err := st.SavePartyRoom(ctx, want2); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadPartyRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("rooms = %d, want 1", len(got))
	}
	r := got[0]
	if r.ID != want.ID || r.Name != want.Name || r.HostID != want.HostID || r.Revision != 8 ||
		r.Presence != want.Presence || !r.CreatedAt.Equal(want.CreatedAt) || !r.ExpiresAt.Equal(expires) ||
		!r.MembersCanAdd || !r.MembersCanControl || !r.GuestAudio || r.ContextJSON != want.ContextJSON ||
		r.PlaybackEntryID != "entry_a" || !r.PlaybackPlaying ||
		r.PlaybackPositionMs != 1234 || !r.PlaybackAnchoredAt.Equal(want.PlaybackAnchoredAt) ||
		r.InviteHash != "invitehash" || !r.Public || !r.AutoName || r.HostLabel != "Demo A" ||
		r.GuestHash != "guesthash" || !r.GuestExpiresAt.Equal(want.GuestExpiresAt) ||
		!r.GuestMintedAt.Equal(want.GuestMintedAt) || r.GuestMax != 6 ||
		!r.SavedAt.Equal(want.SavedAt) || !r.DownAt.Equal(want.DownAt) {
		t.Fatalf("room header round-trip = %+v", r)
	}
	if len(r.Members) != 1 || r.Members[0].SessionID != "ses_host" || r.Members[0].UserID != "usr-a" || !r.Members[0].Profile {
		t.Fatalf("members = %+v", r.Members)
	}
	if len(r.Entries) != 2 || r.Entries[0].EntryID == r.Entries[1].EntryID || r.Entries[1].AddedBy != "mem_guest" ||
		r.Entries[1].Title != "Two" || r.Entries[1].DurationMs != 180_000 {
		t.Fatalf("entries = %+v", r.Entries)
	}
	if len(r.Joined) != 2 || !r.Joined[1].Banned || r.Joined[1].BanSeq != 5 ||
		r.Joined[1].IdentityHash != "idhash" || len(r.Joined[1].CookieHashes) != 2 ||
		r.Joined[1].CookieHashes[0] != "cookiehash1" || r.Joined[1].CookieHashes[1] != "cookiehash2" {
		t.Fatalf("joined = %+v", r.Joined)
	}
	if len(r.GuestSessions) != 0 {
		t.Fatalf("guest sessions after rewrite = %+v, want none", r.GuestSessions)
	}
}

func TestPartyRoomDeleteAndPurgeLeaveNoRows(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	live := testPartyRoom("room_live", now.Add(2*time.Hour))
	dead := testPartyRoom("room_dead", now.Add(-time.Hour))
	if err := st.SavePartyRoom(ctx, live); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePartyRoom(ctx, dead); err != nil {
		t.Fatal(err)
	}
	n, err := st.PurgeExpiredPartyRooms(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("purged = %d, want 1", n)
	}
	if err := st.DeletePartyRoom(ctx, live.ID); err != nil {
		t.Fatal(err)
	}
	rooms, err := st.LoadPartyRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 0 {
		t.Fatalf("rooms after delete = %d, want 0", len(rooms))
	}
	for _, table := range []string{
		"party_rooms", "party_room_members", "party_room_entries",
		"party_room_joined", "party_room_joined_cookies", "party_room_guest_sessions",
	} {
		var count int
		if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s rows = %d after delete/purge, want 0", table, count)
		}
	}
}

func TestPartyMigrationIsAdditiveOnOldDatabase(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "music.db")
	// A database from before Party persistence existed: some unrelated
	// table and a row the new migration must not touch.
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE legacy_marker (id TEXT PRIMARY KEY, note TEXT NOT NULL);
		INSERT INTO legacy_marker VALUES ('keep-me', 'old row')`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	rec := testPartyRoom("room_after_old_db", time.Now().UTC().Add(time.Hour))
	if err := st.SavePartyRoom(ctx, rec); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadPartyRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 || loaded[0].ID != rec.ID {
		t.Fatalf("loaded = %+v", loaded)
	}
	var note string
	if err := st.db.QueryRowContext(ctx, `SELECT note FROM legacy_marker WHERE id = 'keep-me'`).Scan(&note); err != nil {
		t.Fatal(err)
	}
	if note != "old row" {
		t.Fatalf("legacy row changed to %q", note)
	}
	// Reopening the migrated database is a no-op migration.
	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if rooms, err := st2.LoadPartyRooms(ctx); err != nil || len(rooms) != 1 {
		t.Fatalf("reopen rooms = %v, %v", len(rooms), err)
	}
}

func TestPartyMigrationAddsControlAndContextToExistingRooms(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "music.db")
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE party_rooms (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		host_member_id TEXT NOT NULL,
		revision INTEGER NOT NULL,
		presence INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER NOT NULL,
		members_can_add INTEGER NOT NULL DEFAULT 1,
		guest_audio INTEGER NOT NULL DEFAULT 0,
		playback_entry_id TEXT NOT NULL DEFAULT '',
		playback_playing INTEGER NOT NULL DEFAULT 0,
		playback_position_ms INTEGER NOT NULL DEFAULT 0,
		playback_anchored_at INTEGER NOT NULL DEFAULT 0,
		invite_hash TEXT NOT NULL DEFAULT '',
		public INTEGER NOT NULL DEFAULT 0,
		auto_name INTEGER NOT NULL DEFAULT 0,
		host_label TEXT NOT NULL DEFAULT '',
		guest_hash TEXT NOT NULL DEFAULT '',
		guest_expires_at INTEGER NOT NULL DEFAULT 0,
		guest_minted_at INTEGER NOT NULL DEFAULT 0,
		guest_max INTEGER NOT NULL DEFAULT 6,
		saved_at INTEGER NOT NULL DEFAULT 0,
		down_at INTEGER NOT NULL DEFAULT 0,
		radio_source INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO party_rooms (id, name, host_member_id, revision, expires_at, members_can_add)
	VALUES ('room_old', 'Old room', 'mem_host', 3, 9999999999999, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rooms, err := st.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 {
		t.Fatalf("rooms = %d, want 1", len(rooms))
	}
	if !rooms[0].MembersCanControl || rooms[0].ContextJSON != "" {
		t.Fatalf("migrated defaults = control %t, context %q", rooms[0].MembersCanControl, rooms[0].ContextJSON)
	}
}
