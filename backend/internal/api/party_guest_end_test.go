package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Guest session end reasons. A guest that is removed, idles out, sees the room
// go private or sees it end gets a final `event: end`; a later request with the
// same cookie gets the generic code plus the exact reason. A cookie the server
// never issued learns nothing.

type guestEndEnvelope struct {
	Error struct {
		Code      string  `json:"code"`
		Message   string  `json:"message"`
		Retryable bool    `json:"retryable"`
		Reason    *string `json:"reason"`
	} `json:"error"`
}

func decodeGuestEnd(t *testing.T, data []byte) guestEndEnvelope {
	t.Helper()
	var out guestEndEnvelope
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode guest error: %v: %s", err, data)
	}
	return out
}

// expectGuestEnd asserts the stable code and the exact reason (which may be
// empty, meaning the field must be absent).
func (e *guestEnv) expectGuestEnd(a actor, path, code, reason string) (*http.Response, []byte) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodGet, path, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		e.t.Fatalf("GET %s: status %d, want 401: %s", path, resp.StatusCode, data)
	}
	body := decodeGuestEnd(e.t, data)
	// The envelope carries nothing but the documented fields: no room, seat,
	// token or identity field can ride along on a reason.
	var envelope map[string]any
	if json.Unmarshal(data, &envelope) != nil || len(envelope) != 1 {
		e.t.Fatalf("GET %s: envelope shape: %s", path, data)
	}
	errorFields, _ := envelope["error"].(map[string]any)
	for key := range errorFields {
		switch key {
		case "code", "message", "retryable", "reason":
		default:
			e.t.Fatalf("GET %s: unexpected error field %q: %s", path, key, data)
		}
	}
	if body.Error.Code != code {
		e.t.Fatalf("GET %s: code %q, want %q: %s", path, body.Error.Code, code, data)
	}
	if reason == "" {
		if body.Error.Reason != nil {
			e.t.Fatalf("GET %s: reason %q, want none: %s", path, *body.Error.Reason, data)
		}
	} else if body.Error.Reason == nil || *body.Error.Reason != reason {
		e.t.Fatalf("GET %s: reason %v, want %q: %s", path, body.Error.Reason, reason, data)
	}
	return resp, data
}

// The final guest SSE frame is exactly `event: end` plus a data object
// holding the reason and nothing else.
func TestGuestEndEventCarriesOnlyTheReason(t *testing.T) {
	for _, reason := range []string{guestEndPrivate, guestEndEnded, guestEndIdle, guestEndRemoved, guestEndRestartOrUnknown} {
		want := fmt.Sprintf("event: end\ndata: {\"reason\":%q}\n\n", reason)
		if got := guestEndEvent(reason); got != want {
			t.Fatalf("guestEndEvent(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestGuestEndReasons(t *testing.T) {
	t.Run("private switch", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
		stream := e.openSSE(guest, roomPath+"/guest/events")
		stream.waitRevision(1)

		e.expect(host, http.MethodDelete, roomPath+"/guest", nil, 204, "")
		if reason := stream.waitEnd(); reason != guestEndPrivate {
			t.Fatalf("private end event = %q", reason)
		}
		stream.waitClosed()
		resp, data := e.expectGuestEnd(guest, roomPath+"/guest", "guest_session_expired", guestEndPrivate)
		if !clearsCookie(resp) {
			t.Fatal("private switch did not clear the guest cookie")
		}
		for _, secret := range []string{guest.guest, created.Room.ID, joined.Guest.MemberID} {
			if strings.Contains(string(data), secret) {
				t.Fatalf("reason body leaks %q: %s", secret, data)
			}
		}
		e.withParties(func(p *partyRooms) {
			for key := range p.guestEnds {
				if key.room == created.Room.ID || key.token == guest.guest {
					t.Fatalf("ring keeps a raw ID or cookie: %+v", key)
				}
			}
		})
	})

	t.Run("ended room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		guestStream := e.openSSE(guest, roomPath+"/guest/events")
		guestStream.waitRevision(1)
		memberStream := e.openSSE(host, roomPath+"/events")
		memberStream.waitRevision(1)

		e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
		if reason := guestStream.waitEnd(); reason != guestEndEnded {
			t.Fatalf("ended end event = %q", reason)
		}
		guestStream.waitClosed()
		memberStream.waitClosed()
		select {
		case reason := <-memberStream.end:
			t.Fatalf("member stream got an end event %q", reason)
		default:
		}
		e.expectGuestEnd(guest, roomPath+"/guest", "guest_session_expired", guestEndEnded)
	})

	t.Run("idle sweep", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		stream := e.openSSE(guest, roomPath+"/guest/events")
		stream.waitRevision(1)

		e.clock.Advance(guestIdleTTL + time.Second)
		// Any room access runs the lazy sweep and closes the idle seat.
		e.expect(host, http.MethodGet, roomPath, nil, 200, "")
		if reason := stream.waitEnd(); reason != guestEndIdle {
			t.Fatalf("idle end event = %q", reason)
		}
		stream.waitClosed()
		resp, _ := e.expectGuestEnd(guest, roomPath+"/guest", "guest_session_expired", guestEndIdle)
		if !clearsCookie(resp) {
			t.Fatal("idle end did not clear the guest cookie")
		}
	})

	t.Run("removed", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
		stream := e.openSSE(guest, roomPath+"/guest/events")
		stream.waitRevision(1)

		e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, map[string]any{}, 204, "")
		if reason := stream.waitEnd(); reason != guestEndRemoved {
			t.Fatalf("removed end event = %q", reason)
		}
		stream.waitClosed()
		resp, _ := e.expectGuestEnd(guest, roomPath+"/guest", "guest_removed", guestEndRemoved)
		if clearsCookie(resp) {
			t.Fatal("a removal must keep the room cookie")
		}
	})

	t.Run("graceful stop", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		stream := e.openSSE(guest, roomPath+"/guest/events")
		stream.waitRevision(1)

		e.srv.StopPartyRooms()
		if reason := stream.waitEnd(); reason != guestEndRestartOrUnknown {
			t.Fatalf("stop end event = %q", reason)
		}
		stream.waitClosed()
		e.expectGuestEnd(guest, roomPath+"/guest", "guest_session_expired", guestEndRestartOrUnknown)
	})
}

func TestGuestEndReasonsAreNotAnOracle(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")

	// No cookie: the generic answer, no reason and no clear-cookie header.
	resp, _ := e.expectGuestEnd(actor{}, roomPath+"/guest", "guest_session_expired", "")
	if clearsCookie(resp) {
		t.Fatal("a missing cookie was cleared")
	}
	// A well-formed but never issued cookie also learns nothing.
	e.expectGuestEnd(actor{guest: randomToken(32)}, roomPath+"/guest", "guest_session_expired", "")
	// A live cookie from another room is not a reason oracle either.
	otherRoomData := e.expect(host, http.MethodPost, guestRoomsPath, guestRoomBody(nil), http.StatusCreated, "")
	otherRoom := decodeInto[guestCreated](t, otherRoomData)
	resp, data := e.do(guest, http.MethodGet, guestRoomsPath+"/"+otherRoom.Room.ID+"/guest", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong-room guest: %d %s", resp.StatusCode, data)
	}
	body := decodeGuestEnd(t, data)
	if body.Error.Code != "not_found" || body.Error.Reason != nil {
		t.Fatalf("wrong-room body = %+v", body.Error)
	}
	// A guest of this room can still recover its own snapshot.
	e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	if joined.Guest.MemberID == "" {
		t.Fatal("join returned no member ID")
	}

	// Once the room ends, an unrelated cookie still gets no reason: the ring
	// only knows tokens the server actually issued.
	e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
	e.expectGuestEnd(actor{guest: randomToken(32)}, roomPath+"/guest", "guest_session_expired", "")
}

// Lifting a ban must lift it everywhere the ban was recorded: the joined
// record's barred marker, the identity key and the room-cookie keys, and the
// guest-end ring entry that would otherwise keep telling this browser it was
// "removed" on a fresh landing. The same browser — the same identity cookie
// and the same original room cookie, nothing cleared by hand — is refused
// with the generic 404 while banned (whatever name it offers), and rejoins
// with one tap once the host lets it back in.
func TestGuestUnbanLetsTheSameBrowserBackIn(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.60.0.1"))
	if ann.identity == "" || ann.guest == "" {
		t.Fatal("the joining browser holds no identity or room cookie")
	}
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, nil, 204, "")

	// While banned, this browser's own session reads as a removal and the
	// room cookie is kept, so the ban sticks to the jar.
	resp, _ := e.expectGuestEnd(ann, roomPath+"/guest/session", "guest_removed", guestEndRemoved)
	if clearsCookie(resp) {
		t.Fatal("a removal must keep the room cookie while the ban stands")
	}
	// Joining while banned — with the remembered name or another one — is the
	// generic dead-link answer, byte for byte the wrong-invite answer.
	wrong, wrongData := e.joinWith(actor{}, roomPath, map[string]string{"invite": "pg_nope", "name": "Zed"}, withIP("10.60.1.1"))
	if wrong.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong invite = %d, want 404", wrong.StatusCode)
	}
	for _, body := range []map[string]string{
		{"invite": created.GuestInvite},
		{"invite": created.GuestInvite, "name": "Ann"},
		{"invite": created.GuestInvite, "name": "Someone Else"},
	} {
		resp, data := e.do(ann, http.MethodPost, roomPath+"/guest/join", body, withIP("10.60.1.2"))
		if resp.StatusCode != http.StatusNotFound || string(data) != string(wrongData) {
			t.Fatalf("banned join %v = %d %s, want the generic 404", body, resp.StatusCode, data)
		}
	}
	// The ring still names this cookie's end while the ban stands.
	e.withParties(func(p *partyRooms) {
		if reason, ok := p.guestEndReasonLocked(created.Room.ID, hashToken(ann.guest)); !ok || reason != guestEndRemoved {
			t.Fatalf("ring for the removed cookie = %q, %v, want %q", reason, ok, guestEndRemoved)
		}
	})

	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	var annRecord string
	for _, person := range list.Joined {
		if person.Name == "Ann" {
			annRecord = person.ID
		}
	}
	if annRecord == "" {
		t.Fatalf("no joined record for Ann: %+v", list.Joined)
	}
	e.expect(host, http.MethodDelete, roomPath+"/joined/jn_unknown/ban", nil, 404, "not_found")
	e.expect(host, http.MethodDelete, roomPath+"/joined/"+annRecord+"/ban", nil, 204, "")

	// Every ban key for this person is gone: the record is not barred, no
	// room-cookie hash is held against it, and the ring entry that named the
	// removal is deleted.
	e.withParties(func(p *partyRooms) {
		rec := p.rooms[created.Room.ID].joinedByID(annRecord)
		if rec == nil || rec.banned || len(rec.cookieHashes) != 0 {
			t.Fatalf("after unban: record = %+v", rec)
		}
		if reason, ok := p.guestEndReasonLocked(created.Room.ID, hashToken(ann.guest)); ok {
			t.Fatalf("ring still holds %q for the unbanned cookie", reason)
		}
	})
	// A fresh landing from this jar (the session probe a guest page makes
	// first) now gets the generic answer with no reason, exactly like a
	// cookie the server never issued — not "removed" again.
	resp, _ = e.expectGuestEnd(ann, roomPath+"/guest/session", "guest_session_expired", "")
	if !clearsCookie(resp) {
		t.Fatal("an unbanned stale cookie must be cleared like any ended session")
	}
	// The name the banned record still carries in the joined list is not a
	// reservation: the same identity rejoins under it, presenting the same
	// original room cookie, with no name sent (one tap).
	resp, data := e.do(ann, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite}, withIP("10.60.2.1"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("join after unban from the same jar = %d: %s", resp.StatusCode, data)
	}
	joined := decodeInto[guestJoined](t, data)
	if joined.Guest.Name != "Ann" || !joined.Guest.Remembered {
		t.Fatalf("join after unban = %+v", joined.Guest)
	}
	list = decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	count := 0
	for _, person := range list.Joined {
		if person.Name == "Ann" {
			count++
			if person.Removed || !person.Present {
				t.Fatalf("rejoined record = %+v", person)
			}
		}
	}
	if count != 1 {
		t.Fatalf("the unbanned identity produced %d joined records, want 1", count)
	}
}

// A ban lives on the room's joined record, which lives only in memory: ending
// the rooms (a server stop) takes the ban with the room. The remembered
// identity row is the one thing that survives, by design, and it still says
// nothing about any room or ban.
func TestGuestBanEndsWithTheRoom(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.61.0.1"))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, nil, 204, "")
	e.expect(ann, http.MethodGet, guestIdentityPath, nil, 200, "")

	e.srv.StopPartyRooms()
	e.withParties(func(p *partyRooms) {
		if len(p.rooms) != 0 || len(p.guests) != 0 || len(p.guestByID) != 0 {
			t.Fatalf("rooms/sessions survived the stop: %d rooms, %d guests", len(p.rooms), len(p.guests))
		}
	})
	// The room is gone for the host too, but the identity is still remembered.
	e.expect(host, http.MethodGet, roomPath, nil, 404, "not_found")
	e.expect(ann, http.MethodGet, guestIdentityPath, nil, 200, "")
}

func TestGuestEndRingBoundsAndExpires(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	token := func(index int) string { return fmt.Sprintf("token_%d", index) }

	e.withParties(func(p *partyRooms) {
		for index := range maxGuestEnds + 32 {
			p.recordGuestEndLocked("room_ring", token(index), guestEndIdle)
		}
		if len(p.guestEnds) != maxGuestEnds {
			t.Fatalf("ring holds %d entries, want %d", len(p.guestEnds), maxGuestEnds)
		}
		if _, ok := p.guestEndReasonLocked("room_ring", token(0)); ok {
			t.Fatal("oldest entry survived the cap")
		}
		reason, ok := p.guestEndReasonLocked("room_ring", token(maxGuestEnds+31))
		if !ok || reason != guestEndIdle {
			t.Fatalf("newest entry = %q, %v", reason, ok)
		}
		for key := range p.guestEnds {
			if key.room == "room_ring" || key.token == token(0) {
				t.Fatalf("ring keeps raw input: %+v", key)
			}
		}
	})

	e.clock.Advance(guestEndTTL + time.Second)
	e.withParties(func(p *partyRooms) {
		if reason, ok := p.guestEndReasonLocked("room_ring", token(maxGuestEnds+31)); ok {
			t.Fatalf("expired entry still reads %q", reason)
		}
		// A new record prunes everything aged out, so the ring stays tiny.
		p.recordGuestEndLocked("room_ring", "fresh", guestEndEnded)
		if len(p.guestEnds) != 1 {
			t.Fatalf("ring holds %d entries after pruning, want 1", len(p.guestEnds))
		}
	})
}
