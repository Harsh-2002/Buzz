package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Restart persistence: a graceful stop flushes rooms to SQLite and the
// next Server over the same store restores them — members, guests,
// entries, playback, bans, links and guest cookies included. These
// tests share one store and one fake clock across the restart and move
// the clock to simulate downtime lengths.

func restartGuestEnv(t *testing.T, e *guestEnv) *guestEnv {
	t.Helper()
	e.srv.StopPartyRooms()
	return newGuestEnv(t, guestEnvOptions{fixture: e.f, clock: e.clock})
}

func persistedRoom(t *testing.T, e *guestEnv, roomID string) bool {
	t.Helper()
	rooms, err := e.f.store.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, room := range rooms {
		if room.ID == roomID {
			return true
		}
	}
	return false
}

func waitPersistedRoom(t *testing.T, e *guestEnv, roomID string) {
	t.Helper()
	waitFor(t, "room persisted by the debounced writer", func() bool {
		return persistedRoom(t, e, roomID)
	})
}

func TestPartyPersistRoundTripRichRoom(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-member")
	tracks := jamCommonTracks(t, e1, host, member, 3)

	// Room 1 (private): host + member, two entries, paused playback.
	created1 := decodeInto[guestCreated](t, e1.expect(host, http.MethodPost, guestRoomsPath, nil, http.StatusCreated, ""))
	path1 := guestRoomsPath + "/" + created1.Room.ID
	e1.expect(member, http.MethodPost, path1+"/join", map[string]string{"invite": created1.Invite}, http.StatusOK, "")
	room1 := e1.hostView(host, path1)
	room1 = e1.addTrack(host, path1, room1, tracks[0])
	room1 = e1.addTrack(member, path1, e1.hostView(host, path1), tracks[1])
	pausedEntry := room1.Entries[1].ID
	room1 = decodeInto[partySnapshot](t, e1.expect(host, http.MethodPut, path1+"/playback", map[string]any{
		"entryId": pausedEntry, "playing": false, "positionMs": 1234, "revision": room1.Revision,
	}, http.StatusOK, ""))

	// Room 2 (public): a guest seat, one entry, playing playback.
	created2, path2 := e1.createGuestRoom(host, nil)
	guest, guestJoined := e1.join(path2, created2.GuestInvite, "Sam")
	room2 := e1.hostView(host, path2)
	room2 = e1.addTrack(host, path2, room2, tracks[2])
	playingEntry := room2.Entries[0].ID
	room2 = decodeInto[partySnapshot](t, e1.expect(host, http.MethodPut, path2+"/playback", map[string]any{
		"entryId": playingEntry, "playing": true, "positionMs": 0, "revision": room2.Revision,
	}, http.StatusOK, ""))
	_ = guestJoined

	// The debounced writer persists without any shutdown flush. Wait
	// for the guest session specifically: the urgent creation snapshot
	// legitimately lands before the guest joins.
	waitPersistedRoom(t, e1, created1.Room.ID)
	waitFor(t, "guest session persisted", func() bool {
		rooms, err := e1.f.store.LoadPartyRooms(context.Background())
		if err != nil {
			return false
		}
		for _, rec := range rooms {
			if rec.ID == created2.Room.ID {
				return len(rec.GuestSessions) == 1
			}
		}
		return false
	})
	records, err := e1.f.store.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var rec2Found bool
	for _, rec := range records {
		if rec.ID == created2.Room.ID {
			rec2Found = true
			if rec.InviteHash != hashToken(created2.Invite) || rec.InviteHash == created2.Invite {
				t.Fatalf("member invite persisted as %q, want its hash", rec.InviteHash)
			}
			if rec.GuestHash != hashToken(created2.GuestInvite) || rec.GuestHash == created2.GuestInvite {
				t.Fatalf("guest link persisted as %q, want its hash", rec.GuestHash)
			}
			if len(rec.GuestSessions) != 1 || rec.GuestSessions[0].TokenHash != hashToken(guest.guest) {
				t.Fatalf("guest sessions = %+v, want the cookie hash only", rec.GuestSessions)
			}
		}
		if rec.ID == created1.Room.ID && rec.Public {
			t.Fatal("private room persisted as public")
		}
	}
	if !rec2Found {
		t.Fatal("public room missing from store")
	}

	rev1, rev2 := room1.Revision, room2.Revision
	members1 := append([]partyMemberDTO(nil), room1.Members...)
	entries1 := jamEntryIDs(room1.Entries)

	// Graceful restart over the same store and clock.
	e2 := restartGuestEnv(t, e1)

	restored1 := e2.hostView(host, path1)
	if restored1.Revision != rev1+1 {
		t.Fatalf("room1 revision = %d, want restored bump %d", restored1.Revision, rev1+1)
	}
	if len(restored1.Members) != len(members1) {
		t.Fatalf("room1 members = %+v, want %d", restored1.Members, len(members1))
	}
	for i, memberDTO := range restored1.Members {
		if memberDTO.ID != members1[i].ID || memberDTO.Name != members1[i].Name || memberDTO.Host != members1[i].Host {
			t.Fatalf("room1 member %d = %+v, want %+v", i, memberDTO, members1[i])
		}
	}
	if got := jamEntryIDs(restored1.Entries); len(got) != len(entries1) || got[0] != entries1[0] || got[1] != entries1[1] {
		t.Fatalf("room1 entries = %v, want %v", got, entries1)
	}
	if restored1.Playback.EntryID == nil || *restored1.Playback.EntryID != pausedEntry ||
		restored1.Playback.Playing || restored1.Playback.PositionMs != 1234 {
		t.Fatalf("room1 playback = %+v, want paused %s at 1234", restored1.Playback, pausedEntry)
	}

	restored2 := e2.hostView(host, path2)
	if restored2.Revision != rev2+1 {
		t.Fatalf("room2 revision = %d, want %d", restored2.Revision, rev2+1)
	}
	if restored2.Playback.EntryID == nil || *restored2.Playback.EntryID != playingEntry || !restored2.Playback.Playing {
		t.Fatalf("room2 playback = %+v, want playing %s", restored2.Playback, playingEntry)
	}
	// The guest cookie and CSRF survived: snapshot and session work.
	guestView := e2.guestView(guest, path2)
	if guestView.You != guestJoined.Guest.MemberID {
		t.Fatalf("guest you = %q, want %q", guestView.You, guestJoined.Guest.MemberID)
	}
	e2.expect(guest, http.MethodGet, path2+"/guest/session", nil, http.StatusOK, "")
	// Members are offline until they reconnect (presence is rebuilt).
	for _, m := range restored1.Members {
		if m.Online {
			t.Fatalf("restored member %s online before reconnecting", m.ID)
		}
	}

	// The member invite still admits a new sign-in after the restart.
	newbie := e2.member("Demo A", "fixture-usr-a", "persist-newbie")
	joined := decodeInto[partySnapshot](t, e2.expect(newbie, http.MethodPost, path1+"/join",
		map[string]string{"invite": created1.Invite}, http.StatusOK, ""))
	if joined.Host || len(joined.Members) != 3 {
		t.Fatalf("new member join after restore = %+v", joined)
	}
	// And the public link still admits a new guest.
	e2.join(path2, created2.GuestInvite, "Pat")
}

func TestPartyPersistShortOutageCatchesUp(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-short-member")
	created, roomPath := e1.createGuestRoom(host, nil)
	roomID := created.Room.ID
	e1.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, http.StatusOK, "")
	guest, _ := e1.join(roomPath, created.GuestInvite, "Sam")
	room := e1.hostView(host, roomPath)
	for _, trackID := range jamCommonTracks(t, e1, host, member, 3) {
		room = e1.addTrack(host, roomPath, room, trackID)
	}
	setJamEntryDurations(e1, roomID, 10_000, 10_000, 10_000)
	entries := jamEntryIDs(room.Entries)
	room = decodeInto[partySnapshot](t, e1.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, http.StatusOK, ""))
	revBefore := room.Revision

	e1.clock.Advance(4 * time.Second)
	e1.srv.StopPartyRooms()
	// 21s of downtime: short. The room plays through e0 and e1.
	e1.clock.Advance(21 * time.Second)
	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})

	view := e2.hostView(host, roomPath)
	if view.Revision != revBefore+1 {
		t.Fatalf("revision = %d, want %d (one restore bump, catch-up adds none)", view.Revision, revBefore+1)
	}
	if view.Playback.EntryID == nil || *view.Playback.EntryID != entries[2] || !view.Playback.Playing {
		t.Fatalf("short-outage catch-up = %+v, want playing %s", view.Playback, entries[2])
	}
	if jamAdvanceTimer(e2, roomID) == nil {
		t.Fatal("auto-advance timer was not re-armed after restore")
	}
	// The re-armed room still advances at the real end of e2.
	e2.clock.Advance(6 * time.Second)
	fireJamAdvance(e2, roomID)
	if got := e2.guestView(guest, roomPath); got.Playback.EntryID == nil || *got.Playback.EntryID != entries[2] ||
		got.Playback.Playing || got.Playback.PositionMs != 10_000 {
		t.Fatalf("advance after restore = %+v, want end-of-queue paused at duration", got.Playback)
	}
}

func TestPartyPersistLongOutagePauses(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-long-member")
	created, roomPath := e1.createGuestRoom(host, nil)
	roomID := created.Room.ID
	e1.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, http.StatusOK, "")
	room := e1.hostView(host, roomPath)
	for _, trackID := range jamCommonTracks(t, e1, host, member, 2) {
		room = e1.addTrack(host, roomPath, room, trackID)
	}
	setJamEntryDurations(e1, roomID, 10_000, 10_000)
	entries := jamEntryIDs(room.Entries)
	e1.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, http.StatusOK, "")

	// 15s pass with nobody firing the timer (the server then stops):
	// at down_at the room belongs in entry 2 at 5s.
	e1.clock.Advance(15 * time.Second)
	e1.srv.StopPartyRooms()
	// Ten minutes down: long. Restore paused where down_at left it.
	e1.clock.Advance(10 * time.Minute)
	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})

	view := e2.hostView(host, roomPath)
	if view.Playback.EntryID == nil || *view.Playback.EntryID != entries[1] ||
		view.Playback.Playing || view.Playback.PositionMs != 5_000 {
		t.Fatalf("long-outage restore = %+v, want paused %s at 5000", view.Playback, entries[1])
	}
	e2.clock.Advance(time.Minute)
	fireJamAdvance(e2, roomID)
	if got := e2.hostView(host, roomPath); got.Playback.Playing || got.Playback.PositionMs != 5_000 {
		t.Fatalf("paused restored room advanced: %+v", got.Playback)
	}
}

func TestPartyPersistExpiredRoomDropped(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	created := decodeInto[guestCreated](t, e1.expect(host, http.MethodPost, guestRoomsPath, nil, http.StatusCreated, ""))
	roomPath := guestRoomsPath + "/" + created.Room.ID
	room := e1.hostView(host, roomPath)
	e1.addTrack(host, roomPath, room, e1.trackID(host, 0))
	e1.srv.StopPartyRooms()

	e1.clock.Advance(5 * time.Hour)
	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})
	e2.expect(host, http.MethodGet, roomPath, nil, http.StatusNotFound, "not_found")
	rooms, err := e2.f.store.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 0 {
		t.Fatalf("expired room rows survived restore: %+v", rooms)
	}
}

func TestPartyPersistExpiredLinkAndIdleGuestDropped(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	created, roomPath := e1.createGuestRoom(host, map[string]any{"guestLinkMinutes": 15})
	guest, _ := e1.join(roomPath, created.GuestInvite, "Sam")
	e1.guestView(guest, roomPath)
	e1.clock.Advance(time.Minute)
	e1.srv.StopPartyRooms()

	// 20 minutes down: the 15-minute link and the 10-minute idle guest
	// are both dead; the room itself (4h) lives on for its host.
	e1.clock.Advance(20 * time.Minute)
	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})
	view := e2.hostView(host, roomPath)
	if len(view.Members) != 1 || view.Members[0].ID != view.You {
		t.Fatalf("members after idle expiry = %+v, want host only", view.Members)
	}
	e2.expect(guest, http.MethodGet, roomPath+"/guest", nil, http.StatusUnauthorized, "guest_session_expired")
	e2.expect(actor{}, http.MethodPost, roomPath+"/guest/join",
		map[string]string{"invite": created.GuestInvite, "name": "Late"}, http.StatusNotFound, "not_found")
}

type joinedListBody struct {
	Revision uint64 `json:"revision"`
	Joined   []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
		Present bool   `json:"present"`
	} `json:"joined"`
}

func TestPartyPersistBansSurviveRestart(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-ban-member")
	created, roomPath := e1.createGuestRoom(host, nil)
	joinedMember := decodeInto[partySnapshot](t, e1.expect(member, http.MethodPost, roomPath+"/join",
		map[string]string{"invite": created.Invite}, http.StatusOK, ""))
	sam, samJoined := e1.join(roomPath, created.GuestInvite, "Sam")
	pat, _ := e1.join(roomPath, created.GuestInvite, "Pat")
	room := e1.hostView(host, roomPath)
	room = e1.addTrack(host, roomPath, room, e1.trackID(host, 0))

	e1.expect(host, http.MethodDelete, roomPath+"/members/"+joinedMember.You, map[string]any{}, http.StatusNoContent, "")
	e1.expect(host, http.MethodDelete, roomPath+"/members/"+samJoined.Guest.MemberID, map[string]any{}, http.StatusNoContent, "")
	_ = room

	e2 := restartGuestEnv(t, e1)

	view := e2.hostView(host, roomPath)
	if len(view.Members) != 2 {
		t.Fatalf("members after restore = %+v, want host + Pat", view.Members)
	}
	joined := decodeInto[joinedListBody](t, e2.expect(host, http.MethodGet, roomPath+"/joined", nil, http.StatusOK, ""))
	var samRecordID string
	for _, rec := range joined.Joined {
		switch rec.Name {
		case "Demo B":
			if rec.Kind != "member" || !rec.Removed || rec.Present {
				t.Fatalf("banned member record = %+v", rec)
			}
		case "Sam":
			samRecordID = rec.ID
			if rec.Kind != "guest" || !rec.Removed || rec.Present {
				t.Fatalf("banned guest record = %+v", rec)
			}
		}
	}
	if samRecordID == "" {
		t.Fatal("Sam missing from joined list after restore")
	}
	// Sam's old cookie stays dead, and the same identity cannot rejoin.
	e2.expect(sam, http.MethodGet, roomPath+"/guest", nil, http.StatusUnauthorized, "guest_removed")
	e2.expect(actor{identity: sam.identity}, http.MethodPost, roomPath+"/guest/join",
		map[string]string{"invite": created.GuestInvite, "name": "Sam"}, http.StatusNotFound, "not_found")
	// Pat is untouched.
	e2.guestView(pat, roomPath)
	// Demo B on a fresh sign-in is still barred by account.
	bannedAgain := e2.member("Demo B", "fixture-usr-b", "persist-ban-again")
	e2.expect(bannedAgain, http.MethodPost, roomPath+"/join",
		map[string]string{"invite": created.Invite}, http.StatusNotFound, "not_found")
	// Lifting the ban after restore reads the persisted record.
	e2.expect(host, http.MethodDelete, roomPath+"/joined/"+samRecordID+"/ban", nil, http.StatusNoContent, "")
	e2.expect(actor{identity: sam.identity}, http.MethodPost, roomPath+"/guest/join",
		map[string]string{"invite": created.GuestInvite, "name": "Sam"}, http.StatusOK, "")
}

func TestPartyPersistEndedRoomLeavesNoRows(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	created := decodeInto[guestCreated](t, e1.expect(host, http.MethodPost, guestRoomsPath, nil, http.StatusCreated, ""))
	roomPath := guestRoomsPath + "/" + created.Room.ID
	room := e1.hostView(host, roomPath)
	room = e1.addTrack(host, roomPath, room, e1.trackID(host, 0))
	_ = room
	e1.expect(host, http.MethodDelete, roomPath, nil, http.StatusNoContent, "")
	// The urgent delete lands without any shutdown flush.
	waitFor(t, "ended room rows deleted", func() bool { return !persistedRoom(t, e1, created.Room.ID) })

	e2 := restartGuestEnv(t, e1)
	e2.expect(host, http.MethodGet, roomPath, nil, http.StatusNotFound, "not_found")
	e2.expect(host, http.MethodPost, roomPath+"/join",
		map[string]string{"invite": created.Invite}, http.StatusNotFound, "not_found")
	rooms, err := e2.f.store.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 0 {
		t.Fatalf("ended room resurrected: %+v", rooms)
	}
}

func TestPartyPersistConcurrentWritesDuringShutdown(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-race-member")
	created, roomPath := e1.createGuestRoom(host, nil)
	e1.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, http.StatusOK, "")
	guest, _ := e1.join(roomPath, created.GuestInvite, "Sam")
	tracks := jamCommonTracks(t, e1, host, member, 4)
	room := e1.hostView(host, roomPath)
	for _, trackID := range tracks[:2] {
		room = e1.addTrack(host, roomPath, room, trackID)
	}

	stop := make(chan struct{})
	var accepted atomic.Int64
	var wg sync.WaitGroup
	writeLoop := func(actorOf func() actor, guestSeat bool, offset int) {
		defer wg.Done()
		getView := func() (uint64, string, bool) {
			var path string
			var who actor
			if guestSeat {
				who, path = actorOf(), roomPath+"/guest"
			} else {
				who, path = actorOf(), roomPath
			}
			resp, data := e1.do(who, http.MethodGet, path, nil)
			if resp.StatusCode != http.StatusOK {
				return 0, "", false
			}
			var snap struct {
				Revision uint64 `json:"revision"`
				Playback struct {
					EntryID *string `json:"entryId"`
				} `json:"playback"`
			}
			if err := json.Unmarshal(data, &snap); err != nil {
				return 0, "", false
			}
			entryID := ""
			if snap.Playback.EntryID != nil {
				entryID = *snap.Playback.EntryID
			}
			return snap.Revision, entryID, true
		}
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			rev, entryID, ok := getView()
			if !ok {
				return
			}
			var resp *http.Response
			if guestSeat {
				resp, _ = e1.do(actorOf(), http.MethodPut, roomPath+"/guest/playback", map[string]any{
					"entryId": entryID, "playing": i%2 == 0, "positionMs": 0, "revision": rev,
				})
			} else if i%3 == 0 {
				resp, _ = e1.do(actorOf(), http.MethodPost, roomPath+"/queue", map[string]any{
					"trackId": tracks[(i+offset)%len(tracks)], "revision": rev,
				})
			} else {
				resp, _ = e1.do(actorOf(), http.MethodPut, roomPath+"/playback", map[string]any{
					"entryId": entryID, "playing": i%2 == 0, "positionMs": 0, "revision": rev,
				})
			}
			if resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
				accepted.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	wg.Add(3)
	go writeLoop(func() actor { return host }, false, 0)
	go writeLoop(func() actor { return member }, false, 1)
	go writeLoop(func() actor { return guest }, true, 2)

	time.Sleep(120 * time.Millisecond)
	e1.srv.StopPartyRooms()
	close(stop)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("writers did not stop")
	}

	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})
	view := e2.hostView(host, roomPath)
	// The waiting region carries no duplicate track.
	start := 0
	if view.Playback.EntryID != nil {
		for i, entry := range view.Entries {
			if entry.ID == *view.Playback.EntryID {
				start = i
			}
		}
	}
	seen := make(map[string]bool)
	for _, entry := range view.Entries[start:] {
		if entry.Track == nil {
			continue
		}
		if seen[entry.Track.ID] {
			t.Fatalf("duplicate waiting track %s after concurrent shutdown", entry.Track.ID)
		}
		seen[entry.Track.ID] = true
	}
	records, err := e2.f.store.LoadPartyRooms(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Revision != view.Revision {
		t.Fatalf("persisted records = %+v, view revision %d", records, view.Revision)
	}
}

func TestPartyPersistRestoreGuard(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	p := &e.srv.parties
	p.mu.Lock()
	p.restored = false
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.restored = true
		p.mu.Unlock()
	}()
	if _, status := e.srv.partyRead(created.Room.ID, host.member.Session.ID, false, nil); status != http.StatusServiceUnavailable {
		t.Fatalf("partyRead before restore = %d, want 503", status)
	}
	_ = roomPath
}
