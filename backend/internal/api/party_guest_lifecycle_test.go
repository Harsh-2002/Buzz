package api

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type guestLink struct {
	GuestInvite    string    `json:"guestInvite"`
	GuestURL       string    `json:"guestUrl"`
	GuestExpiresAt time.Time `json:"guestExpiresAt"`
	Revision       uint64    `json:"revision"`
}

func clearsCookie(resp *http.Response) bool {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == guestCookie && cookie.MaxAge < 0 && cookie.Value == "" {
			return true
		}
	}
	return false
}

func TestGuestLifecycleRotateKickLeaveDisable(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-other")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.0.0.1"))

	// Rotate: host only, not revision-gated; current guests stay, the old link dies.
	revision := e.hostView(host, roomPath).Revision
	e.expect(other, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 403, "forbidden")
	rotated := decodeInto[guestLink](t, e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{"revision": revision}, 200, ""))
	if rotated.GuestInvite == created.GuestInvite || !strings.HasPrefix(rotated.GuestInvite, "pg_") ||
		!strings.HasSuffix(rotated.GuestURL, "#"+rotated.GuestInvite) || rotated.Revision <= revision {
		t.Fatalf("rotated = %+v", rotated)
	}
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Late"}, 404, "not_found", withIP("10.0.0.2"))
	e.guestView(ann, roomPath)
	bob, bobJoined := e.join(roomPath, rotated.GuestInvite, "Bob", withIP("10.0.0.3"))

	// Kick: the seat, streams and cookie die; the browser cannot rejoin.
	stream := e.openSSE(ann, roomPath+"/guest/events")
	stream.waitRevision(1)
	revision = e.hostView(host, roomPath).Revision
	e.expect(other, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, map[string]any{"revision": revision}, 403, "forbidden")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, map[string]any{"revision": revision}, 204, "")
	stream.waitClosed()
	for _, path := range []string{roomPath + "/guest", roomPath + "/guest/session"} {
		resp, data := e.do(ann, http.MethodGet, path, nil)
		if resp.StatusCode != 401 || !strings.Contains(string(data), `"guest_removed"`) || len(resp.Cookies()) != 0 {
			t.Fatalf("removed guest on %s = %d %v: %s", path, resp.StatusCode, resp.Header["Set-Cookie"], data)
		}
	}
	e.expect(ann, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Ann"}, 404, "not_found", withIP("10.0.0.4"))
	// Even a leave from the removed browser keeps the cookie, so the ban holds.
	resp, _ := e.do(ann, http.MethodDelete, roomPath+"/guest/session", nil)
	if resp.StatusCode != 204 || clearsCookie(resp) {
		t.Fatalf("leave by a removed guest = %d %v", resp.StatusCode, resp.Header["Set-Cookie"])
	}
	e.expect(ann, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Ann"}, 404, "not_found", withIP("10.0.0.4"))
	// A browser without that cookie can still use a valid link (rotation is the real control).
	// A removed guest releases their name: a later Ann is someone else, and the bar
	// stays on the removed person's identity and cookie, not on the name.
	e.expect(actor{identity: ann.identity}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Someone Else"}, 404, "not_found", withIP("10.0.0.4"))
	e.expect(actor{guest: ann.guest}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Ann2"}, 404, "not_found", withIP("10.0.0.4"))
	reborn, bornJoined := e.join(roomPath, rotated.GuestInvite, "Ann", withIP("10.0.0.5"))
	if bornJoined.Guest.MemberID == annJoined.Guest.MemberID {
		t.Fatal("member ID reused")
	}
	e.withParties(func(p *partyRooms) {
		banned := 0
		for _, rec := range p.rooms[created.Room.ID].joined {
			if rec.banned {
				banned++
			}
		}
		if banned != 1 {
			t.Fatalf("banned people = %d, want 1", banned)
		}
	})

	// Leave: needs CSRF, frees the seat, clears the cookie; repeating is a no-op 204.
	resp, _ = e.do(bob, http.MethodDelete, roomPath+"/guest/session", nil)
	if resp.StatusCode != 204 || !clearsCookie(resp) {
		t.Fatalf("leave = %d %v", resp.StatusCode, resp.Header["Set-Cookie"])
	}
	e.expect(bob, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	resp, _ = e.do(bob, http.MethodDelete, roomPath+"/guest/session", nil)
	if resp.StatusCode != 204 || !clearsCookie(resp) {
		t.Fatalf("repeat leave = %d", resp.StatusCode)
	}
	resp, _ = e.do(actor{}, http.MethodDelete, roomPath+"/guest/session", nil)
	if resp.StatusCode != 204 {
		t.Fatalf("anonymous leave = %d", resp.StatusCode)
	}
	if view := e.hostView(host, roomPath); view.Guest.Joined != 1 {
		t.Fatalf("joined after leave = %d", view.Guest.Joined)
	}
	_ = bobJoined

	// Make private: every guest goes, streams close, the link dies, the room stays.
	other2, _ := e.join(roomPath, rotated.GuestInvite, "Cat", withIP("10.0.0.6"))
	stream = e.openSSE(reborn, roomPath+"/guest/events")
	stream.waitRevision(1)
	revision = e.hostView(host, roomPath).Revision
	e.expect(other, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": revision}, 403, "forbidden")
	e.expect(host, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": revision}, 204, "")
	stream.waitClosed()
	e.expect(reborn, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(other2, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Dan"}, 404, "not_found", withIP("10.0.0.7"))
	view := e.hostView(host, roomPath)
	if view.Guest != nil || view.Visibility != "private" || len(view.Members) != 2 {
		t.Fatalf("private view = %+v %+v %s", view.Guest, view.Members, view.Visibility)
	}
	e.expect(host, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": view.Revision}, 409, "conflict")
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 409, "conflict")
	if got := e.guestCount(); got != 0 {
		t.Fatalf("guest sessions left after disable = %d", got)
	}

	// Enable again: a fresh link, the old one stays dead; enabling twice conflicts.
	e.expect(other, http.MethodPost, roomPath+"/guest", map[string]any{"revision": view.Revision, "guestAcknowledgement": true}, 403, "forbidden")
	e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestLinkMinutes": 30}, 400, "guest_ack_required")
	e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestAcknowledgement": true, "guestLinkMinutes": 14}, 400, "invalid_request")
	enabled := decodeInto[guestLink](t, e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestAcknowledgement": true, "guestLinkMinutes": 30}, 201, ""))
	if want := e.clock.Now().Add(30 * time.Minute); enabled.GuestExpiresAt.Sub(want).Abs() > 5*time.Second || enabled.GuestInvite == rotated.GuestInvite {
		t.Fatalf("enabled = %+v", enabled)
	}
	e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestAcknowledgement": true}, 409, "conflict")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": rotated.GuestInvite, "name": "Dan"}, 404, "not_found", withIP("10.0.0.8"))
	back, _ := e.join(roomPath, enabled.GuestInvite, "Dan", withIP("10.0.0.9"))

	// A private room has no public link to rotate or withdraw; making it public
	// is the one link route that works, and it needs the acknowledgement.
	e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, "")
	var memberRoom string
	for _, v := range e.listHostRooms(host) {
		if v != created.Room.ID {
			memberRoom = guestRoomsPath + "/" + v
		}
	}
	e.expect(host, http.MethodPost, memberRoom+"/guest/invite", map[string]any{}, 409, "conflict")
	e.expect(host, http.MethodDelete, memberRoom+"/guest", nil, 409, "conflict")
	e.expect(host, http.MethodPost, memberRoom+"/guest", map[string]any{}, 400, "guest_ack_required")

	// Ending the room closes guest streams and kills the session.
	stream = e.openSSE(back, roomPath+"/guest/events")
	stream.waitRevision(1)
	e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
	stream.waitClosed()
	e.expect(back, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": enabled.GuestInvite, "name": "Eve"}, 404, "not_found", withIP("10.0.0.10"))
	if got := e.guestCount(); got != 0 {
		t.Fatalf("guest sessions after room end = %d", got)
	}
}

// listHostRooms returns the IDs of every live room.
func (e *guestEnv) listHostRooms(_ actor) []string {
	var ids []string
	e.withParties(func(p *partyRooms) {
		for id := range p.rooms {
			ids = append(ids, id)
		}
	})
	return ids
}

func TestGuestRoomEndsWithHostSession(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	stream := e.openSSE(guest, roomPath+"/guest/events")
	stream.waitRevision(1)
	if err := e.srv.deleteAppSession(context.Background(), host.member.Session.ID); err != nil {
		t.Fatal(err)
	}
	stream.waitClosed()
	e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	if e.guestCount() != 0 {
		t.Fatal("guest sessions survived the host logout")
	}
}

func TestGuestEventStream(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")

	first := e.openSSE(guest, roomPath+"/guest/events")
	if first.status != 200 {
		t.Fatalf("stream status = %d", first.status)
	}
	initial := first.waitRevision(1)
	// Presence is visible room state: the guest is online while streaming.
	waitFor(t, "guest online", func() bool {
		for _, member := range e.guestView(guest, roomPath).Members {
			if member.ID == joined.Guest.MemberID {
				return member.Online
			}
		}
		return false
	})
	second := e.openSSE(guest, roomPath+"/guest/events")
	second.waitRevision(1)
	third := e.openSSE(guest, roomPath+"/guest/events")
	if third.status != 503 || !strings.Contains(string(third.body), `"unavailable"`) {
		t.Fatalf("third guest stream = %d %s", third.status, third.body)
	}
	// A room change reaches the guest as a revision.
	trackID := e.trackID(host, 0)
	e.addTrack(host, roomPath, e.hostView(host, roomPath), trackID)
	if got := first.waitRevision(initial + 1); got <= initial {
		t.Fatalf("revision %d did not advance past %d", got, initial)
	}
	second.cancel()
	waitFor(t, "second stream released", func() bool {
		count := 0
		e.withParties(func(p *partyRooms) { count = p.guestEvents })
		return count == 1
	})
	first.cancel()
	first.waitClosed()
	waitFor(t, "guest offline", func() bool {
		return !e.guestView(guest, roomPath).Members[0].Online
	})
	e.withParties(func(p *partyRooms) {
		if p.guestEvents != 0 || p.eventCount != 0 || len(p.rooms[created.Room.ID].streams) != 0 {
			t.Fatalf("stream counters = %d/%d/%d", p.guestEvents, p.eventCount, len(p.rooms[created.Room.ID].streams))
		}
	})

	// The process-wide guest stream cap is separate from the member cap.
	e.withParties(func(p *partyRooms) { p.guestEvents = maxGuestEventStreams })
	capped := e.openSSE(guest, roomPath+"/guest/events")
	e.withParties(func(p *partyRooms) { p.guestEvents = 0 })
	if capped.status != 503 {
		t.Fatalf("stream over the global cap = %d", capped.status)
	}
	// Member streams are unaffected by a full guest budget.
	e.withParties(func(p *partyRooms) { p.guestEvents = maxGuestEventStreams })
	memberStream := e.openSSE(host, roomPath+"/events")
	e.withParties(func(p *partyRooms) { p.guestEvents = 0 })
	if memberStream.status != 200 {
		t.Fatalf("member stream with a full guest budget = %d", memberStream.status)
	}
	memberStream.cancel()
	_ = joined
}

func TestGuestCaps(t *testing.T) {
	t.Run("per room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		if created.Room.Guest.Max != partyMaxGuests {
			t.Fatalf("guest max = %d", created.Room.Guest.Max)
		}
		var seats []actor
		for i := range partyMaxGuests {
			g, _ := e.join(roomPath, created.GuestInvite, fmt.Sprintf("G%d", i), withIP(fmt.Sprintf("10.0.1.%d", i)))
			seats = append(seats, g)
		}
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "G9"}, 409, "room_full", withIP("10.0.1.9"))
		if view := e.guestView(seats[0], roomPath); view.Limits.Guests != partyMaxGuests {
			t.Fatalf("limits = %+v", view.Limits)
		}
		e.expect(seats[1], http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
		e.join(roomPath, created.GuestInvite, "G9", withIP("10.0.1.9"))
	})
	t.Run("members cap counts guests", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		for i, device := range []string{"b1", "b2", "a2"} {
			user, pass := "Demo B", "fixture-usr-b"
			if device == "a2" {
				user, pass = "Demo A", "fixture-usr-a"
			}
			member := e.member(user, pass, "cap-"+device)
			e.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
			_ = i
		}
		for i := range 4 {
			e.join(roomPath, created.GuestInvite, fmt.Sprintf("G%d", i), withIP(fmt.Sprintf("10.0.2.%d", i)))
		}
		// Eight seats are taken, though only four of six guest seats are used.
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "G9"}, 409, "room_full", withIP("10.0.2.9"))
		late := e.member("Demo B", "fixture-usr-b", "cap-late")
		e.expect(late, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 409, "conflict")
	})
	t.Run("global sessions and rooms", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		e.withParties(func(p *partyRooms) {
			for i := range maxGuestSessions {
				p.addGuestSession(fmt.Sprintf("dummy-%d", i), &guestSession{
					id: fmt.Sprintf("gst_dummy%d", i), roomID: "room_elsewhere", memberID: "mem_x",
					expiresAt: e.clock.Now().Add(time.Hour), idleExpiresAt: e.clock.Now().Add(time.Hour),
				})
			}
		})
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Sam"}, 503, "unavailable", withIP("10.0.3.1"))
		e.withParties(func(p *partyRooms) {
			for i := range maxGuestSessions {
				p.dropGuestSession(fmt.Sprintf("gst_dummy%d", i))
			}
		})
		e.join(roomPath, created.GuestInvite, "Sam", withIP("10.0.3.1"))

		// Public rooms are capped separately from private rooms.
		e.withParties(func(p *partyRooms) {
			now := e.clock.Now()
			for i := p.countPublicRooms(); i < maxPartyPublicRooms; i++ {
				room, _ := p.create(fmt.Sprintf("sess-%d", i), "", "Filler", now, time.Hour)
				room.public = true
			}
		})
		other := e.member("Demo B", "fixture-usr-b", "guest-room-cap")
		e.expect(other, http.MethodPost, guestRoomsPath, guestRoomBody(nil), 503, "unavailable")
		// Going public by a settings change is capped the same way.
		private := decodeInto[guestCreated](t, e.expect(other, http.MethodPost, guestRoomsPath, nil, 201, ""))
		e.expect(other, http.MethodPost, guestRoomsPath+"/"+private.Room.ID+"/guest",
			map[string]any{"guestAcknowledgement": true}, 503, "unavailable")
	})
}

func TestGuestRateLimits(t *testing.T) {
	t.Run("reads", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		for i := range guestReadLimit {
			if i%2 == 0 {
				e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
			} else {
				e.expect(guest, http.MethodGet, roomPath+"/guest/session", nil, 200, "")
			}
		}
		resp, _ := e.do(guest, http.MethodGet, roomPath+"/guest", nil)
		if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
			t.Fatalf("read over the limit = %d", resp.StatusCode)
		}
		e.clock.Advance(61 * time.Second)
		e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	})
}

func TestGuestExpiry(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		before := e.hostView(host, roomPath)
		e.clock.Advance(guestIdleTTL + time.Second)
		resp, data := e.do(guest, http.MethodGet, roomPath+"/guest", nil)
		if resp.StatusCode != 401 || !strings.Contains(string(data), "guest_session_expired") || !clearsCookie(resp) {
			t.Fatalf("idle guest = %d %s", resp.StatusCode, data)
		}
		after := e.hostView(host, roomPath)
		if after.Guest.Joined != 0 || len(after.Members) != 1 || after.Revision <= before.Revision || e.guestCount() != 0 {
			t.Fatalf("seat not freed: %+v", after)
		}
	})
	t.Run("activity extends", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		for range 3 {
			e.clock.Advance(9 * time.Minute)
			e.expect(guest, http.MethodGet, roomPath+"/guest/session", nil, 200, "")
		}
		e.clock.Advance(guestIdleTTL + time.Second)
		e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	})
	t.Run("absolute is the room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, map[string]any{"guestLinkMinutes": 240})
		guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
		if joined.Guest.ExpiresAt.After(e.clock.Now().Add(partyRoomTTL + time.Second)) {
			t.Fatalf("session outlives the room: %v", joined.Guest.ExpiresAt)
		}
		for range 24 { // keep the session active across the room lifetime
			e.clock.Advance(9 * time.Minute)
			if e.clock.Now().After(created.Room.Playback.AnchoredAt.Add(partyRoomTTL - 10*time.Minute)) {
				break
			}
			e.expect(guest, http.MethodGet, roomPath+"/guest/session", nil, 200, "")
		}
		e.clock.Advance(partyRoomTTL)
		e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
		e.expect(host, http.MethodGet, roomPath, nil, 404, "not_found")
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Late"}, 404, "not_found")
	})
	t.Run("link expiry only blocks new joins", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, map[string]any{"guestLinkMinutes": 15})
		guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
		e.clock.Advance(9 * time.Minute)
		e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
		e.clock.Advance(7 * time.Minute)
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Late"}, 404, "not_found", withIP("10.0.0.1"))
		e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
		view := e.hostView(host, roomPath)
		if view.Guest == nil || view.Guest.ExpiresAt == nil || !view.Guest.ExpiresAt.Before(e.clock.Now()) {
			t.Fatalf("expired link meta = %+v", view.Guest)
		}
		// Rotating issues a fresh, joinable link.
		link := decodeInto[guestLink](t, e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 200, ""))
		e.join(roomPath, link.GuestInvite, "Late", withIP("10.0.0.2"))
	})
	t.Run("janitor", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		e.join(roomPath, created.GuestInvite, "Sam")
		e.withParties(func(p *partyRooms) {
			p.addGuestSession("orphan", &guestSession{id: "gst_orphan", roomID: "room_gone", memberID: "m",
				expiresAt: e.clock.Now().Add(time.Hour), idleExpiresAt: e.clock.Now().Add(time.Hour)})
		})
		e.clock.Advance(guestIdleTTL + time.Second)
		e.srv.guestJanitor()
		view := e.hostView(host, roomPath)
		if view.Guest.Joined != 0 || e.guestCount() != 0 {
			t.Fatalf("janitor left %d seats, %d sessions", view.Guest.Joined, e.guestCount())
		}
		e.clock.Advance(partyRoomTTL)
		e.srv.guestJanitor()
		if e.roomByID(created.Room.ID) != nil {
			t.Fatal("janitor kept an expired room")
		}
	})
}

func TestGuestAudioAndMemberRules(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-audio-other")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
	trackID := e.trackID(host, 0)
	room := e.addTrack(host, roomPath, e.hostView(host, roomPath), trackID)
	entryID := room.Entries[0].ID

	// Guest audio defaults on, but only the current and next entries resolve:
	// nothing is current yet, so every path is the generic 404.
	for _, path := range []string{
		roomPath + "/guest/entries/" + entryID + "/audio", roomPath + "/guest/entries/" + entryID + "/stream",
		roomPath + "/guest/entries/entry_nope/audio", roomPath + "/guest/entries/" + trackID + "/stream",
	} {
		e.expect(guest, http.MethodGet, path, nil, 404, "not_found")
		if resp, _ := e.do(guest, http.MethodHead, path, nil); resp.StatusCode != 404 {
			t.Fatalf("HEAD %s = %d", path, resp.StatusCode)
		}
	}
	e.expect(actor{guest: "bad"}, http.MethodGet, roomPath+"/guest/entries/"+entryID+"/audio", nil, 401, "guest_session_expired")

	// Members of a public room use their own Jellyfin session exactly like
	// members of a private room: guests alone have no audio.
	playing := e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 0, "revision": room.Revision,
		"audioFormats": []string{"mp3", "flac", "aac-mp4", "aac-adts", "opus-ogg", "vorbis-ogg", "alac-mp4", "pcm-wav", "opus-webm"},
	}, 200, "")
	room = decodeInto[partySnapshot](t, playing)
	audioPath := roomPath + "/entries/" + entryID
	for _, who := range []actor{host, other} {
		if resp, data := e.do(who, http.MethodGet, audioPath+"/audio", nil); resp.StatusCode != 200 {
			t.Fatalf("member negotiation = %d: %s", resp.StatusCode, data)
		}
	}
	e.expect(guest, http.MethodGet, audioPath+"/audio", nil, 401, "")
	// The guest hears the current entry on its own device by default.
	e.expect(guest, http.MethodGet, roomPath+"/guest/entries/"+entryID+"/audio", nil, 200, "")
	// The guest snapshot shows the host as online once its audio is admitted or it streams.
	stream := e.openSSE(host, roomPath+"/events")
	stream.waitRevision(1)
	waitFor(t, "host online", func() bool { return guestHostOnline(e.guestView(guest, roomPath)) })
	view := e.guestView(guest, roomPath)
	if view.Playback.EntryID == nil || *view.Playback.EntryID != entryID || !view.Playback.Playing {
		t.Fatalf("guest playback = %+v", view.Playback)
	}

	// Guests are listen-only and cannot hold the host seat; members of a public
	// room keep every member right, including adding songs.
	hostView := e.hostView(host, roomPath)
	e.expect(other, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": e.trackID(other, 1), "revision": hostView.Revision}, 200, "")
	hostView = e.hostView(host, roomPath)
	e.expect(host, http.MethodPut, roomPath+"/host", map[string]any{"revision": hostView.Revision, "memberId": joined.Guest.MemberID}, 400, "invalid_request")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"revision": hostView.Revision, "membersCanAdd": false, "name": "Patio"}, 200, "")
	e.expect(other, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": trackID, "revision": e.hostView(host, roomPath).Revision}, 403, "forbidden")
	if got := e.hostView(host, roomPath); got.Name != "Patio" || got.Settings.MembersCanAdd {
		t.Fatalf("settings = %+v", got)
	}
	if got := e.guestView(guest, roomPath); got.Name != "Patio" {
		t.Fatalf("guest sees room name %q", got.Name)
	}

	// Transferring the host seat to a Jellyfin member moves the speaker and the link controls.
	revision := e.hostView(host, roomPath).Revision
	e.expect(host, http.MethodPut, roomPath+"/host", map[string]any{"revision": revision, "memberId": e.hostView(other, roomPath).You}, 200, "")
	if got := e.hostView(other, roomPath); got.Guest == nil || !got.Host {
		t.Fatalf("new host view = %+v", got)
	}
	if got := e.hostView(host, roomPath); got.Guest != nil || got.Host {
		t.Fatalf("old host still has link controls: %+v", got.Guest)
	}
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 403, "forbidden")
	e.expect(other, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 200, "")
	stream.cancel()

	// A private room has no public link and no guest fields.
	memberRoom, _ := e.createMemberRoomBy(other)
	if memberRoom.Visibility != "private" || memberRoom.Guest != nil {
		t.Fatalf("private room has guest fields: %+v", memberRoom)
	}
}

func guestHostOnline(view guestSnapshot) bool {
	for _, member := range view.Members {
		if member.Host {
			return member.Online
		}
	}
	return false
}

func (e *guestEnv) createMemberRoomBy(host actor) (partySnapshot, string) {
	e.t.Helper()
	data := e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, "")
	created := decodeInto[guestCreated](e.t, data)
	return created.Room, guestRoomsPath + "/" + created.Room.ID
}

func TestGuestSecretsNeverLeak(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	secrets := []string{created.GuestInvite, created.Invite, host.csrf}

	cookieResp, data := e.do(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Sneaky Pete"}, withIP("10.9.9.9"))
	if cookieResp.StatusCode != 200 {
		t.Fatalf("join = %d %s", cookieResp.StatusCode, data)
	}
	joined := decodeInto[guestJoined](t, data)
	token := ""
	for _, c := range cookieResp.Cookies() {
		token = c.Value
	}
	guest := actor{guest: token, csrf: joined.Guest.CSRFToken}
	secrets = append(secrets, token, joined.Guest.CSRFToken)
	// Failures that carry the invite in the body must not echo it.
	for _, probe := range []struct {
		path string
		body any
	}{
		{roomPath + "/guest/join", map[string]string{"invite": created.GuestInvite, "name": "<b>"}},
		{roomPath + "/guest/join", map[string]string{"invite": "pg_" + created.GuestInvite[3:] + "x", "name": "Zed"}},
		{guestRoomsPath + "/room_other/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Zed"}},
	} {
		resp, body := e.do(actor{}, http.MethodPost, probe.path, probe.body, withIP("10.9.9.8"))
		mustNotContain(t, "error body", body, created.GuestInvite, created.GuestInvite[3:])
		mustNotContain(t, "error headers", []byte(fmt.Sprint(resp.Header)), created.GuestInvite[3:], token)
	}
	// Guest-facing responses never contain a host secret, and only the join sets a cookie.
	for _, path := range []string{roomPath + "/guest", roomPath + "/guest/session"} {
		resp, body := e.do(guest, http.MethodGet, path, nil)
		mustNotContain(t, path, body, created.GuestInvite, created.Invite, host.csrf, host.member.RawToken)
		if resp.Header.Get("Set-Cookie") != "" {
			t.Fatalf("%s sets a cookie", path)
		}
	}
	rotated := decodeInto[guestLink](t, e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 200, ""))
	secrets = append(secrets, rotated.GuestInvite)
	revision := e.hostView(host, roomPath).Revision
	e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, map[string]any{"revision": revision}, 204, "")
	again, againJoined := e.join(roomPath, rotated.GuestInvite, "Zed", withIP("10.9.9.7"))
	secrets = append(secrets, again.guest, againJoined.Guest.CSRFToken)
	e.expect(again, http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
	e.expect(host, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": e.hostView(host, roomPath).Revision}, 204, "")

	logs := e.logs.String()
	for _, action := range []string{"party.guest.join", "party.guest.made_public", "party.guest.link_rotated", "party.guest.removed", "party.guest.leave", "party.guest.made_private"} {
		if !strings.Contains(logs, action) {
			t.Fatalf("log is missing %s:\n%s", action, logs)
		}
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("log leaks a secret %q:\n%s", secret[:8], logs)
		}
	}
	mustNotContain(t, "log", []byte(logs), "Sneaky Pete", "Zed", "10.9.9.9", "10.9.9.7", "__Host-music", "pg_", "invite")
	if !strings.Contains(logs, "ip_hash=") || !strings.Contains(logs, "room_id="+created.Room.ID) {
		t.Fatalf("log lacks its identifiers:\n%s", logs)
	}

	// State holds only hashes: no raw token or invite sits in any room or session map.
	e.srv.parties.mu.Lock()
	defer e.srv.parties.mu.Unlock()
	room := e.srv.parties.rooms[created.Room.ID]
	dump := fmt.Sprintf("%+v %+v %+v", *room, e.srv.parties.guests, e.srv.parties.guestByID)
	for _, secret := range []string{created.GuestInvite, created.Invite, rotated.GuestInvite, token, again.guest, joined.Guest.CSRFToken} {
		if strings.Contains(dump, secret) {
			t.Fatalf("party state holds a raw secret %q", secret[:8])
		}
	}
	e.srv.parties.guests["x"] = nil
	delete(e.srv.parties.guests, "x")
}

func TestGuestStateIsReleasedAfterChurn(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	runtime.GC()
	before := runtime.NumGoroutine()
	for i := range 12 {
		ip := fmt.Sprintf("10.8.0.%d", i)
		g, joined := e.join(roomPath, created.GuestInvite, fmt.Sprintf("G%d", i), withIP(ip))
		stream := e.openSSE(g, roomPath+"/guest/events")
		stream.waitRevision(1)
		switch i % 3 {
		case 0:
			e.expect(g, http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
		case 1:
			revision := e.hostView(host, roomPath).Revision
			e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, map[string]any{"revision": revision}, 204, "")
		default:
			stream.cancel()
			e.clock.Advance(guestIdleTTL + time.Second)
			e.expect(g, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
		}
		stream.waitClosed()
		e.clock.Advance(61 * time.Second)
	}
	waitFor(t, "state released", func() bool {
		clean := false
		e.withParties(func(p *partyRooms) {
			room := p.rooms[created.Room.ID]
			clean = len(p.guests) == 0 && len(p.guestByID) == 0 && p.guestEvents == 0 && p.eventCount == 0 &&
				len(room.streams) == 0 && room.guestCount() == 0 && len(room.members) == 1
		})
		return clean
	})
	http.DefaultClient.CloseIdleConnections()
	waitFor(t, "goroutines settled", func() bool {
		http.DefaultClient.CloseIdleConnections()
		return runtime.NumGoroutine() <= before+4
	})
}

func TestGuestConcurrentJoinsRespectCaps(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	var wg sync.WaitGroup
	var ok, full, other atomic.Int32
	for i := range 18 { // stays under the per-room join limit
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := e.do(actor{}, http.MethodPost, roomPath+"/guest/join",
				map[string]string{"invite": created.GuestInvite, "name": fmt.Sprintf("G%d", i)}, withIP(fmt.Sprintf("10.7.0.%d", i)))
			switch resp.StatusCode {
			case 200:
				ok.Add(1)
			case 409:
				full.Add(1)
			default:
				other.Add(1)
			}
		}()
	}
	// Churn alongside the joins: rotate and read the host view.
	for range 3 {
		e.do(host, http.MethodGet, roomPath, nil)
	}
	wg.Wait()
	if ok.Load() != partyMaxGuests || full.Load() != 18-partyMaxGuests || other.Load() != 0 {
		t.Fatalf("concurrent joins: ok=%d full=%d other=%d, want %d/%d/0", ok.Load(), full.Load(), other.Load(), partyMaxGuests, 18-partyMaxGuests)
	}
	e.withParties(func(p *partyRooms) {
		if room := p.rooms[created.Room.ID]; room.guestCount() != partyMaxGuests || len(p.guests) != partyMaxGuests || len(p.guestByID) != partyMaxGuests {
			t.Fatalf("seats %d, sessions %d/%d", room.guestCount(), len(p.guests), len(p.guestByID))
		}
	})
}

func TestGuestConcurrentModerationKeepsStateConsistent(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	var guests []actor
	var ids []string
	for i := range 5 {
		g, joined := e.join(roomPath, created.GuestInvite, fmt.Sprintf("G%d", i), withIP(fmt.Sprintf("10.6.0.%d", i)))
		guests = append(guests, g)
		ids = append(ids, joined.Guest.MemberID)
	}
	var wg sync.WaitGroup
	for i, g := range guests {
		wg.Add(3)
		go func() { defer wg.Done(); e.do(g, http.MethodGet, roomPath+"/guest", nil) }()
		go func() { defer wg.Done(); e.do(g, http.MethodDelete, roomPath+"/guest/session", nil) }()
		go func() {
			defer wg.Done()
			e.do(host, http.MethodDelete, roomPath+"/members/"+ids[i], map[string]any{"revision": e.hostView(host, roomPath).Revision})
		}()
	}
	wg.Wait()
	e.do(host, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": e.hostView(host, roomPath).Revision})
	e.withParties(func(p *partyRooms) {
		room := p.rooms[created.Room.ID]
		if room.guestCount() != 0 || len(p.guests) != 0 || len(p.guestByID) != 0 {
			t.Fatalf("seats %d, sessions %d/%d after moderation churn", room.guestCount(), len(p.guests), len(p.guestByID))
		}
	})
}

func TestGuestStopPartyRoomsDropsEverything(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	stream := e.openSSE(guest, roomPath+"/guest/events")
	stream.waitRevision(1)
	e.srv.StopPartyRooms()
	stream.waitClosed()
	e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Late"}, 503, "unavailable")
	e.srv.guestJanitor() // a stopped server's janitor is a no-op
	if e.guestCount() != 0 {
		t.Fatal("guest sessions survived a stop")
	}
}

// A guest seat must never answer to a member route, even if a guest session ID
// somehow equalled a real app session ID. The seat is forced to collide here.
func TestMemberRoutesRefuseGuestSeats(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-collision")
	created, roomPath := e.createGuestRoom(host, nil)
	e.withParties(func(p *partyRooms) {
		room := p.rooms[created.Room.ID]
		room.members = append(room.members, partyMember{
			id: "mem_collide", sessionID: other.member.Session.ID, name: "Collider", guest: true,
		})
		// A live guest session keeps the seat from being swept as orphaned.
		p.addGuestSession("collide-token", &guestSession{
			id: other.member.Session.ID, roomID: created.Room.ID, memberID: "mem_collide",
			expiresAt: e.clock.Now().Add(time.Hour), idleExpiresAt: e.clock.Now().Add(time.Hour),
		})
	})
	e.expect(other, http.MethodGet, roomPath, nil, 404, "not_found")
	e.expect(other, http.MethodGet, roomPath+"/events", nil, 404, "not_found")
	e.expect(other, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": e.trackID(other, 0), "revision": 1}, 404, "not_found")
	e.expect(other, http.MethodDelete, roomPath+"/members/me", map[string]any{"revision": 1}, 404, "not_found")
	e.expect(other, http.MethodGet, roomPath+"/entries/x/audio", nil, 404, "not_found")
	// Such a seat can never be handed the host seat either.
	view := e.hostView(host, roomPath)
	e.expect(host, http.MethodPut, roomPath+"/host", map[string]any{"revision": view.Revision, "memberId": "mem_collide"}, 400, "invalid_request")
}
