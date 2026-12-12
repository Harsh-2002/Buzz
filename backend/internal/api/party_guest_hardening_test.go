package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Regression tests for the guest-link security review (findings 1-8): join
// limits that unauthenticated callers cannot exhaust, SSE churn that cannot
// defeat moderation, hard-to-spoof names, and bounded state.

// joinStatus posts a join and returns the status, body and Retry-After.
func (e *guestEnv) joinStatus(path, invite, name, ip string) (int, string, string) {
	e.t.Helper()
	resp, data := e.do(actor{}, http.MethodPost, path+"/guest/join", map[string]string{"invite": invite, "name": name}, withIP(ip))
	return resp.StatusCode, string(data), resp.Header.Get("Retry-After")
}

func TestGuestJoinFailuresCannotStarveOtherSources(t *testing.T) {
	t.Run("many addresses guessing an unknown room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		for a := range 6 {
			for range guestJoinFailIPMinute {
				if status, _, _ := e.joinStatus(guestRoomsPath+"/room_nonexistent", "pg_wrong", "Sam", fmt.Sprintf("10.20.0.%d", a)); status != 404 && status != 429 {
					t.Fatalf("bogus join = %d", status)
				}
			}
		}
		if _, joined := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.30.0.1")); joined.Guest.Name != "Sam" {
			t.Fatalf("legitimate join = %+v", joined.Guest)
		}
	})
	t.Run("two addresses guessing a real room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		for a := range 2 {
			for range guestJoinFailIPMinute {
				e.joinStatus(roomPath, "pg_wrong", "Sam", fmt.Sprintf("10.21.0.%d", a))
			}
		}
		e.join(roomPath, created.GuestInvite, "Sam", withIP("10.31.0.1"))
	})
	t.Run("a flood from many sources does not block a valid invite", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		// More processed failures than the global failure ceiling.
		for a := range guestJoinFailGlobal/guestJoinFailRoomIP + 10 {
			for range guestJoinFailRoomIP {
				e.joinStatus(roomPath, "pg_wrong", "Sam", fmt.Sprintf("10.22.%d.1", a))
			}
		}
		// A failing guess from a fresh source is now refused by the global
		// ceiling, but a valid invite still works.
		if status, _, _ := e.joinStatus(roomPath, "pg_wrong", "Sam", "10.22.250.1"); status != 429 {
			t.Fatalf("failed guess over the global ceiling = %d, want 429", status)
		}
		e.join(roomPath, created.GuestInvite, "Sam", withIP("10.32.0.1"))
	})
	t.Run("the limit is per source and per room", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		_, roomA := e.createGuestRoom(host, nil)
		other := e.member("Demo B", "fixture-usr-b", "guest-room-b")
		_, roomB := e.createGuestRoom(other, nil)
		for i := range guestJoinFailRoomIP {
			if status, _, _ := e.joinStatus(roomA, "pg_wrong", "Sam", "10.23.0.1"); status != 404 {
				t.Fatalf("attempt %d = %d", i, status)
			}
		}
		if status, _, retry := e.joinStatus(roomA, "pg_wrong", "Sam", "10.23.0.1"); status != 429 || retry != "60" {
			t.Fatalf("over the room+source limit = %d retry-after %q", status, retry)
		}
		// The same source against another room, and another source against
		// the same room, are untouched.
		if status, _, _ := e.joinStatus(roomB, "pg_wrong", "Sam", "10.23.0.1"); status != 404 {
			t.Fatalf("same source, other room = %d", status)
		}
		if status, _, _ := e.joinStatus(roomA, "pg_wrong", "Sam", "10.23.0.2"); status != 404 {
			t.Fatalf("other source, same room = %d", status)
		}
		// The per-source ceiling spans rooms.
		for i := range guestJoinFailIPMinute {
			e.joinStatus(guestRoomsPath+fmt.Sprintf("/room_x%d", i), "pg_wrong", "Sam", "10.23.0.3")
		}
		if status, _, _ := e.joinStatus(guestRoomsPath+"/room_other", "pg_wrong", "Sam", "10.23.0.3"); status != 429 {
			t.Fatalf("over the per-source limit = %d", status)
		}
		// The window lifts.
		e.clock.Advance(61 * time.Second)
		if status, _, _ := e.joinStatus(roomA, "pg_wrong", "Sam", "10.23.0.1"); status != 404 {
			t.Fatalf("after the window = %d", status)
		}
	})
	t.Run("a source over its budget is refused even with a valid invite", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		for range guestJoinFailRoomIP {
			e.joinStatus(roomPath, "pg_wrong", "Sam", "10.24.0.1")
		}
		if status, _, _ := e.joinStatus(roomPath, created.GuestInvite, "Sam", "10.24.0.1"); status != 429 {
			t.Fatalf("valid invite from an exhausted source = %d, want 429", status)
		}
		e.clock.Advance(61 * time.Second)
		e.join(roomPath, created.GuestInvite, "Sam", withIP("10.24.0.1"))
	})
	t.Run("IPv6 rotation inside one /64 shares a bucket", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		_, roomPath := e.createGuestRoom(host, nil)
		var last int
		for i := range guestJoinFailIPMinute + 1 {
			last, _, _ = e.joinStatus(guestRoomsPath+fmt.Sprintf("/room_v6_%d", i), "pg_wrong", "Sam", fmt.Sprintf("2001:db8:1:2::%x", 0x1000+i))
		}
		if last != 429 {
			t.Fatalf("rotating addresses in one /64 reached %d, want 429", last)
		}
		// A different /64 is a different source.
		if status, _, _ := e.joinStatus(roomPath, "pg_wrong", "Sam", "2001:db8:1:3::1"); status != 404 {
			t.Fatalf("another /64 = %d", status)
		}
		// An IPv4 source is not affected either.
		if status, _, _ := e.joinStatus(roomPath, "pg_wrong", "Sam", "10.25.0.1"); status != 404 {
			t.Fatalf("an IPv4 source = %d", status)
		}
	})
	t.Run("seat creation is bounded per source", func(t *testing.T) {
		e := newGuestEnv(t, guestEnvOptions{})
		host := e.host()
		created, roomPath := e.createGuestRoom(host, nil)
		// Fill and free seats from one source until its valid-attempt budget ends.
		var refused int
		for i := range guestJoinIPMinute + 4 {
			status, _, _ := e.joinStatus(roomPath, created.GuestInvite, fmt.Sprintf("Guest%02d", i), "10.26.0.1")
			if status == 429 {
				refused++
			}
			if i%5 == 4 {
				e.withParties(func(p *partyRooms) {
					room := p.rooms[created.Room.ID]
					for _, member := range append([]partyMember(nil), room.members...) {
						if member.guest {
							p.removeMember(room, member, false)
						}
					}
				})
			}
		}
		if refused == 0 {
			t.Fatal("a single source created seats without a per-source cap")
		}
	})
}

func TestGuestJoinLimitsGiveNoRoomOracle(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	_, roomPath := e.createGuestRoom(host, nil)
	unknown := guestRoomsPath + "/room_" + strings.Repeat("Q", 22)
	type outcome struct {
		status int
		body   string
		retry  string
	}
	run := func(path, ip string) []outcome {
		var out []outcome
		for range guestJoinFailRoomIP + 3 {
			status, body, retry := e.joinStatus(path, "pg_wrong", "Sam", ip)
			out = append(out, outcome{status, body, retry})
		}
		return out
	}
	real, fake := run(roomPath, "10.40.0.1"), run(unknown, "10.40.0.2")
	for i := range real {
		if real[i] != fake[i] {
			t.Fatalf("attempt %d differs between a real and an unknown room: %+v vs %+v", i, real[i], fake[i])
		}
	}
	if real[len(real)-1].status != 429 {
		t.Fatalf("limit never applied: %+v", real[len(real)-1])
	}
}

func TestGuestLimiterIsBounded(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	_, roomPath := e.createGuestRoom(host, nil)
	// 3000 distinct IPv4 sources, each leaving several limiter keys.
	for i := range 3000 {
		e.joinStatus(roomPath, "pg_wrong", "Sam", fmt.Sprintf("11.%d.%d.%d", i/65536, i/256%256, i%256))
	}
	e.srv.rateMu.Lock()
	size := len(e.srv.rates)
	e.srv.rateMu.Unlock()
	if size > maxRateEntries {
		t.Fatalf("limiter holds %d entries, cap is %d", size, maxRateEntries)
	}
	// 3000 addresses inside one /64 are a single source.
	e.srv.rateMu.Lock()
	clear(e.srv.rates)
	e.srv.rateMu.Unlock()
	for i := range 3000 {
		e.joinStatus(roomPath, "pg_wrong", "Sam", fmt.Sprintf("2001:db8:9:9::%x", 0x2000+i))
	}
	e.srv.rateMu.Lock()
	size = len(e.srv.rates)
	e.srv.rateMu.Unlock()
	if size > 8 {
		t.Fatalf("one /64 left %d limiter entries", size)
	}
	// After eviction the limiter still counts: a fresh source is limited.
	var last int
	for range guestJoinFailIPMinute + 1 {
		last, _, _ = e.joinStatus(roomPath, "pg_wrong", "Sam", "12.0.0.1")
	}
	if last != 429 {
		t.Fatalf("limiter stopped working after eviction: %d", last)
	}
}

func TestRateLimitEvictsSoonestToExpireAtTheCap(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	// A long-lived bucket must outlive many short ones when the cap is hit.
	if !e.srv.rateLimit("keep-me", 5, time.Hour) {
		t.Fatal("first request refused")
	}
	for i := range maxRateEntries * 2 {
		e.srv.rateLimit(fmt.Sprintf("noise-%d", i), 5, time.Minute)
	}
	e.srv.rateMu.Lock()
	size := len(e.srv.rates)
	_, kept := e.srv.rates["keep-me"]
	e.srv.rateMu.Unlock()
	if size > maxRateEntries || !kept {
		t.Fatalf("size = %d (cap %d), long-lived bucket kept = %v", size, maxRateEntries, kept)
	}
}

func TestClientKeyMasksIPv6ToA64(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	key := func(xff string) string {
		req, err := http.NewRequest(http.MethodGet, "http://x/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", xff)
		return e.srv.clientKey(req)
	}
	if a, b := key("2001:db8:1:2::1"), key("2001:db8:1:2:ffff:ffff:ffff:ffff"); a != b {
		t.Fatalf("same /64 gives different keys: %q %q", a, b)
	}
	if a, b := key("2001:db8:1:2::1"), key("2001:db8:1:3::1"); a == b {
		t.Fatalf("different /64 gives one key: %q", a)
	}
	if a, b := key("203.0.113.5"), key("203.0.113.6"); a == b {
		t.Fatalf("IPv4 addresses must stay distinct: %q", a)
	}
	// An IPv4-mapped IPv6 address is the IPv4 address.
	if a, b := key("::ffff:203.0.113.5"), key("203.0.113.5"); a != b {
		t.Fatalf("IPv4-mapped address differs: %q %q", a, b)
	}
}

func TestGuestJoinBodyHasAReadDeadline(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	_, roomPath := e.createGuestRoom(host, nil)
	partyBodyTimeout.Store(int64(300 * time.Millisecond))
	t.Cleanup(func() { partyBodyTimeout.Store(int64(partyBodyTimeoutDefault)) })

	conn, err := net.Dial("tcp", strings.TrimPrefix(e.ts.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST %s/guest/join HTTP/1.1\r\nHost: x\r\nOrigin: %s\r\nContent-Type: application/json\r\nContent-Length: 200\r\nX-Forwarded-For: 10.50.0.1\r\n\r\n{\"invite\":", roomPath, guestTestOrigin)
	// The server must give up on the stalled body well before our own timeout.
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	var netErr net.Error
	if elapsed := time.Since(start); elapsed > 2*time.Second || (errors.As(err, &netErr) && netErr.Timeout()) {
		t.Fatalf("stalled body held the connection for %v (read %d bytes, %v)", elapsed, n, err)
	}
	if n > 0 && !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 4") {
		t.Fatalf("stalled body answered %q", buf[:n])
	}
}

// --- finding 2: presence churn and moderation ----------------------------

func TestGuestPresenceNeverConsumesRevision(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, _ := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.60.0.1"))
	cat, _ := e.join(roomPath, created.GuestInvite, "Cat", withIP("10.60.0.2"))

	hostStream := e.openSSE(host, roomPath+"/events")
	hostStream.waitRevision(1)
	annStream := e.openSSE(ann, roomPath+"/guest/events")
	annStream.waitRevision(1)
	waitFor(t, "ann online", func() bool { return e.hostView(host, roomPath).Members[1].Online })
	hostStream.drainPresence()
	annStream.drainPresence()
	hostStream.drainRevisions()
	annStream.drainRevisions()
	before := e.hostView(host, roomPath).Revision

	for range 30 {
		stream := e.openSSE(cat, roomPath+"/guest/events")
		stream.cancel()
		e.waitGuestStreams(1) // only ann's
	}

	if after := e.hostView(host, roomPath).Revision; after != before {
		t.Fatalf("guest presence changed the room revision: %d -> %d", before, after)
	}
	for name, stream := range map[string]*sseClient{"host": hostStream, "guest": annStream} {
		if revisions := stream.drainRevisions(); len(revisions) != 0 {
			t.Fatalf("%s stream saw revision events from presence churn: %v", name, revisions)
		}
	}
	// Presence is announced, but coalesced: the cycles above are a leading
	// and a trailing event at most, never one per cycle.
	var final uint64
	e.withParties(func(p *partyRooms) { final = p.rooms[created.Room.ID].presence })
	if final < uint64(2*guestEventsSessionMinute) {
		t.Fatalf("presence counter = %d after the cycles", final)
	}
	var seen []uint64
	waitFor(t, "the final presence value", func() bool {
		seen = append(seen, hostStream.drainPresence()...)
		return len(seen) > 0 && seen[len(seen)-1] == final
	})
	time.Sleep(150 * time.Millisecond)
	seen = append(seen, hostStream.drainPresence()...)
	if len(seen) > 2 {
		t.Fatalf("host saw %d presence events for 30 cycles: %v", len(seen), seen)
	}
	if view := e.guestView(ann, roomPath); view.Revision != before {
		t.Fatalf("guest snapshot revision = %d, want %d", view.Revision, before)
	}
	// Presence is still visible state in a fresh snapshot.
	if view := e.hostView(host, roomPath); view.Members[2].Online {
		t.Fatal("cat is still shown online")
	}
}

// waitGuestStreams waits until exactly n guest event streams are registered.
func (e *guestEnv) waitGuestStreams(n int) {
	e.t.Helper()
	waitFor(e.t, "guest streams to settle", func() bool {
		count := -1
		e.withParties(func(p *partyRooms) { count = p.guestEvents })
		return count == n
	})
}
func TestGuestStreamChurnNeverBlocksModeration(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.61.0.1"))
	bob, _ := e.join(roomPath, created.GuestInvite, "Bob", withIP("10.61.0.2"))
	cat, _ := e.join(roomPath, created.GuestInvite, "Cat", withIP("10.61.0.3"))
	dan, danJoined := e.join(roomPath, created.GuestInvite, "Dan", withIP("10.61.0.4"))
	stale := e.hostView(host, roomPath).Revision
	// A content change moves the revision past what the host last read.
	e.addTrack(host, roomPath, e.hostView(host, roomPath), e.trackID(host, 0))

	bobStream := e.openSSE(bob, roomPath+"/guest/events")
	if bobStream.status != 200 {
		t.Fatalf("bob stream = %d", bobStream.status)
	}
	var limited int
	for i := range 30 {
		stream := e.openSSE(cat, roomPath+"/guest/events")
		switch stream.status {
		case 200:
		case 429:
			limited++
			if stream.header.Get("Retry-After") == "" {
				t.Fatal("429 on guest events without Retry-After")
			}
		default:
			t.Fatalf("cat stream %d = %d", i, stream.status)
		}
		stream.cancel()
		e.waitGuestStreams(1) // bob's
		// Other guests never feel it.
		e.expect(bob, http.MethodGet, roomPath+"/guest", nil, 200, "")
		switch i {
		case 10:
			// A stale revision does not block rotation or removal.
			e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{"revision": stale}, 200, "")
		case 20:
			e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, map[string]any{"revision": stale}, 204, "")
		case 25:
			e.expect(host, http.MethodDelete, roomPath+"/members/"+danJoined.Guest.MemberID, map[string]any{}, 204, "")
		}
	}
	if want := 30 - guestEventsSessionMinute; limited != want {
		t.Fatalf("the churning guest was limited %d times, want %d", limited, want)
	}
	e.expect(ann, http.MethodGet, roomPath+"/guest", nil, 401, "guest_removed")
	e.expect(dan, http.MethodGet, roomPath+"/guest", nil, 401, "guest_removed")
	// Bob's stream survived the churn and his own connects are not limited.
	if !bobStream.stillOpen() {
		t.Fatal("another guest's stream was closed")
	}
	second := e.openSSE(bob, roomPath+"/guest/events")
	if second.status != 200 {
		t.Fatalf("bob's second stream = %d", second.status)
	}
}
func TestGuestModerationIgnoresRevisionDrift(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-drift-member")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.62.0.1"))
	stale := e.hostView(host, roomPath).Revision
	e.addTrack(host, roomPath, e.hostView(host, roomPath), e.trackID(host, 0))
	var memberID string
	for _, m := range e.hostView(host, roomPath).Members {
		if m.Kind == "member" && !m.Host {
			memberID = m.ID
		}
	}

	// A non-host member is still refused.
	e.expect(other, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 403, "forbidden")
	// Rotate, disable and enable need no revision; a stale one is ignored.
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{"revision": stale}, 200, "")
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", nil, 200, "")
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{}, 200, "")
	// A kick of a guest, and of a member, in a public room ignores the revision.
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, map[string]any{"revision": stale}, 204, "")
	e.expect(ann, http.MethodGet, roomPath+"/guest", nil, 401, "guest_removed")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+memberID, nil, 204, "")
	// State, not the revision, decides link conflicts.
	e.expect(host, http.MethodDelete, roomPath+"/guest", nil, 204, "")
	e.expect(host, http.MethodDelete, roomPath+"/guest", map[string]any{"revision": stale}, 409, "conflict")
	e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"revision": stale, "guestAcknowledgement": true}, 201, "")
	e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestAcknowledgement": true}, 409, "conflict")
	// A malformed revision is still a 400.
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", map[string]any{"revision": "x"}, 400, "invalid_request")
}
func TestGuestKickRevisionRulesStayStrictInMemberRooms(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-other-member")
	var created partyCreateResponse
	created = decodeInto[partyCreateResponse](t, e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, ""))
	roomPath := guestRoomsPath + "/" + created.Room.ID
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	view := e.hostView(host, roomPath)
	var memberID string
	for _, m := range view.Members {
		if !m.Host {
			memberID = m.ID
		}
	}
	// Member rooms keep the optimistic-concurrency contract exactly.
	e.expect(host, http.MethodDelete, roomPath+"/members/"+memberID, map[string]any{}, 400, "invalid_request")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+memberID, map[string]any{"revision": view.Revision - 1}, 409, "conflict")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+memberID, map[string]any{"revision": view.Revision}, 204, "")
}

type partyCreateResponse struct {
	Room   partySnapshot `json:"room"`
	Invite string        `json:"invite"`
}

func TestGuestEventsRouteIsGetOnly(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	resp, _ := e.do(guest, http.MethodHead, roomPath+"/guest/events", nil)
	if resp.StatusCode != 405 || resp.Header.Get("Allow") != "GET" {
		t.Fatalf("HEAD guest events = %d allow %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
	e.withParties(func(p *partyRooms) {
		if p.guestEvents != 0 {
			t.Fatalf("a HEAD held %d stream slots", p.guestEvents)
		}
	})
	// Without a cookie the method is judged first, like the member route.
	resp, _ = e.do(actor{}, http.MethodHead, roomPath+"/guest/events", nil)
	if resp.StatusCode != 405 {
		t.Fatalf("anonymous HEAD = %d", resp.StatusCode)
	}
}
func TestGuestEventConnectsAreRateLimited(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.63.0.1"))
	var refused int
	for range guestEventsSessionMinute + 5 {
		stream := e.openSSE(guest, roomPath+"/guest/events")
		if stream.status == 429 {
			refused++
		}
		stream.cancel()
		e.waitGuestStreams(0)
	}
	if refused != 5 {
		t.Fatalf("refused %d connects, want 5", refused)
	}
	e.clock.Advance(61 * time.Second)
	if stream := e.openSSE(guest, roomPath+"/guest/events"); stream.status != 200 {
		t.Fatalf("after the window = %d", stream.status)
	}

	// The per-source bucket bounds many guests behind one address, whatever
	// each guest's own allowance.
	e2 := newGuestEnv(t, guestEnvOptions{})
	host2 := e2.host()
	c2, room2 := e2.createGuestRoom(host2, nil)
	var seats []actor
	for i := range 6 {
		seat, _ := e2.join(room2, c2.GuestInvite, fmt.Sprintf("G%d", i), withIP(fmt.Sprintf("10.64.0.%d", i)))
		seats = append(seats, seat)
	}
	perSeat := guestEventsIPMinute/len(seats) + 1
	if perSeat > guestEventsSessionMinute {
		t.Fatalf("test needs the per-source bound to bind first: %d > %d", perSeat, guestEventsSessionMinute)
	}
	var ipRefused int
	for range perSeat {
		for _, seat := range seats {
			stream := e2.openSSE(seat, room2+"/guest/events")
			if stream.status == 429 {
				ipRefused++
			}
			stream.cancel()
			e2.waitGuestStreams(0)
		}
	}
	if want := perSeat*len(seats) - guestEventsIPMinute; ipRefused != want {
		t.Fatalf("per-source refusals = %d, want %d", ipRefused, want)
	}
}

// --- finding 4: names ----------------------------------------------------

func TestGuestNameRules(t *testing.T) {
	rejected := map[string]string{
		"Hangul Choseong filler":     "ᅟ",
		"Hangul Jungseong filler":    "ᅠ",
		"Hangul filler":              "ㅤ",
		"halfwidth Hangul filler":    "ﾠ",
		"Braille blank":              "⠀",
		"Khmer inherent vowel":       "឴",
		"Khmer inherent vowel aa":    "឵",
		"combining grapheme joiner":  "a͏b",
		"blank in the middle":        "aㅤb",
		"only invisible":             "ㅤㅤ",
		"variation selector 1":       "a︀",
		"supplementary variation":    "a\U000e0100",
		"leading combining mark":     "́abc",
		"stacked marks":              "Z" + strings.Repeat("ͅ", 8),
		"three marks":                "Zͅͅͅ",
		"bidi isolate":               "⁦abc",
		"right-to-left override":     "‮abc",
		"zero width space":           "a​b",
		"tag character":              "a\U000e0041",
		"private use":                "a",
		"unassigned":                 "a\U000e0fff",
		"angle bracket":              "a<b",
		"too long after normalising": strings.Repeat("a", 25),
		"empty":                      "   ",
		"newline":                    "a\nb",
	}
	for label, raw := range rejected {
		if name, ok := cleanGuestName(raw); ok {
			t.Errorf("%s: %q was accepted as %q", label, raw, name)
		}
	}
	accepted := map[string]string{
		"Sam":                       "Sam",
		"  Alex   Lee ":             "Alex Lee",
		"decomposed é":              "José",
		"precomposed é":             "José",
		"two marks on a base":       "Zͅͅ",
		"Arabic":                    "أحمد",
		"Hebrew":                    "דוד",
		"Han":                       "田中太郎",
		"Thai":                      "สวัสดี",
		"Devanagari":                "नमस्ते",
		"emoji":                     "😀 Sam",
		"emoji with presentation":   "❤️ Ann",
		"digits and punctuation":    "DJ 3.0 !",
		"looks like Host but isn't": "Host DJ",
	}
	for label, raw := range accepted {
		name, ok := cleanGuestName(raw)
		if !ok {
			t.Errorf("%s: %q was rejected", label, raw)
			continue
		}
		if !norm.NFC.IsNormalString(name) {
			t.Errorf("%s: stored name %q is not NFC", label, name)
		}
	}
	if name, _ := cleanGuestName("José"); name != "José" {
		t.Errorf("NFC storage: %q", name)
	}
	if name, _ := cleanGuestName("  Alex   Lee "); name != "Alex Lee" {
		t.Errorf("whitespace: %q", name)
	}
}

func TestGuestReservedAndLookalikeNames(t *testing.T) {
	for _, raw := range []string{
		"host", "Host", "HOST", "ｈｏｓｔ", "Ｈost", "Ηοst", "Ηost", "Hоst", "Нost", "h0st", "H.o.s.t", "ho st", "H_o-s t", "Hos\u0422",
		"system", "SYSTEM", "Ѕystem", "ѕуstem", "Syѕtem",
		"you", "You", "Yοu", "уоu", "YOU",
		"admin", "ADMIN", "аdmin", "Аdmin", "admіn",
		"owner", "Owner", "Оwner", "οwner", "0wner",
	} {
		name, ok := cleanGuestName(raw)
		if !ok {
			t.Errorf("%q should be a valid name that is then reserved", raw)
			continue
		}
		if !guestNameReserved(name) {
			t.Errorf("%q (skeleton %q) is not reserved", raw, guestNameSkeleton(name))
		}
	}
	for _, raw := range []string{"Hosts", "Ghost", "Host DJ", "The Host", "Sam", "Systematic", "Youth", "Admin Al", "Ownership", "H", "😀"} {
		if guestNameReserved(raw) {
			t.Errorf("%q must not be reserved", raw)
		}
	}
	// Uniqueness uses the same skeleton, accent- and width-insensitively.
	room := seatedGuests("Sam", "José", "😀")
	// A member's name never counts, and a guest who left no longer holds theirs.
	room.joined = append(room.joined, &partyJoined{id: "jm", name: "Mia", guest: false},
		&partyJoined{id: "jl", name: "Gone", guest: true})
	for _, raw := range []string{"sam", "SAM", "Ｓａｍ", "Ѕam", "Sаm", "Jose", "JOSÉ", "José", "S.a.m"} {
		if !room.guestNameTaken(raw, nil) {
			t.Errorf("%q should collide with an existing guest", raw)
		}
	}
	for _, raw := range []string{"Samuel", "Sam2", "José B", "🎉", "Jon", "Mia", "gone", "G.o.n.e"} {
		if room.guestNameTaken(raw, nil) {
			t.Errorf("%q must not collide", raw)
		}
	}
}

func TestGuestNameRulesOverHTTP(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ip := 0
	next := func() string {
		ip++
		e.clock.Advance(61 * time.Second)
		return fmt.Sprintf("10.70.0.%d", ip)
	}
	// Blank-looking names are a 400 whatever the invite.
	for _, name := range []string{"ㅤ", "⠀", "ᅟ", "឵", "Z" + strings.Repeat("ͅ", 8)} {
		good, goodBody, _ := e.joinStatus(roomPath, created.GuestInvite, name, next())
		bad, badBody, _ := e.joinStatus(roomPath, "pg_wrong", name, next())
		if good != 400 || bad != 400 || goodBody != badBody || !strings.Contains(goodBody, `"invalid_name"`) {
			t.Fatalf("name %q: %d %s | %d %s", name, good, goodBody, bad, badBody)
		}
	}
	// Reserved look-alikes conflict only for a holder of the invite.
	for _, name := range []string{"Ηost", "ｈｏｓｔ", "Ѕystem", "Yοu", "аdmin", "Оwner"} {
		status, body, _ := e.joinStatus(roomPath, created.GuestInvite, name, next())
		if status != 409 || !strings.Contains(body, `"name_taken"`) {
			t.Fatalf("reserved look-alike %q = %d %s", name, status, body)
		}
		status, body, _ = e.joinStatus(roomPath, "pg_wrong", name, next())
		if status != 404 {
			t.Fatalf("reserved look-alike %q with a bad invite = %d %s", name, status, body)
		}
	}
	// A look-alike of an existing guest conflicts; the stored name is NFC.
	first, joined := e.join(roomPath, created.GuestInvite, "José", withIP(next()))
	_ = first
	if joined.Guest.Name != "José" {
		t.Fatalf("stored name = %q", joined.Guest.Name)
	}
	if status, _, _ := e.joinStatus(roomPath, created.GuestInvite, "Jose", next()); status != 409 {
		t.Fatalf("accent-only variant = %d", status)
	}
}

// The joined list is bounded. A person who is seated, and the newest bans,
// outlast everyone else.
func TestJoinedListIsBoundedAndKeepsTheNewestBans(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	var seats []actor
	for i := range maxPartyJoined + 6 {
		seat, joined := e.join(roomPath, created.GuestInvite, fmt.Sprintf("G%03d", i), withIP(fmt.Sprintf("10.80.%d.%d", i/200, i%200+1)))
		seats = append(seats, seat)
		e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, nil, 204, "")
	}
	e.withParties(func(p *partyRooms) {
		room := p.rooms[created.Room.ID]
		if got := len(room.joined); got != maxPartyJoined {
			t.Fatalf("joined list = %d, want %d", got, maxPartyJoined)
		}
		if !room.joined[0].seatedHost(room) {
			t.Fatal("the seated host was evicted")
		}
	})
	// The newest removals are still barred; the oldest were evicted.
	e.expect(seats[len(seats)-1], http.MethodGet, roomPath+"/guest", nil, 401, "guest_removed")
	e.expect(seats[0], http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
}

// --- fuzz ----------------------------------------------------------------

func FuzzGuestNameSkeleton(f *testing.F) {
	for _, seed := range []string{"host", "Ηοst", "ｈｏｓｔ", "José", "José", "😀", "H.o.s.t", "aͅͅ", "", "ㅤ"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		name, ok := cleanGuestName(raw)
		if !ok {
			if guestNameReserved(raw) && utf8.ValidString(raw) && len(raw) < 100 {
				// Reserved is judged on cleaned names only; it must not panic.
				_ = guestNameSkeleton(raw)
			}
			return
		}
		skeleton := guestNameSkeleton(name)
		if skeleton == "" {
			t.Fatalf("empty skeleton for accepted name %q", name)
		}
		if again := guestNameSkeleton(skeleton); again != skeleton {
			t.Fatalf("skeleton not idempotent: %q -> %q -> %q", name, skeleton, again)
		}
		// Case never matters for ASCII names (other scripts upper-case to
		// different letters: U+0345 becomes Greek capital iota).
		if isASCII(name) && guestNameSkeleton(strings.ToUpper(name)) != skeleton {
			t.Fatalf("case changes the skeleton of %q", name)
		}
		if guestNameSkeleton(norm.NFD.String(name)) != skeleton {
			t.Fatalf("decomposition changes the skeleton of %q", name)
		}
		room := seatedGuests(name)
		if !room.guestNameTaken(name, nil) {
			t.Fatalf("a name does not collide with itself: %q", name)
		}
	})
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func hasBlankGlyph(name string) bool {
	for _, char := range name {
		switch char {
		case 0x115f, 0x1160, 0x3164, 0xffa0, 0x2800, 0x17b4, 0x17b5, 0x034f:
			return true
		}
		if unicode.Is(unicode.Other_Default_Ignorable_Code_Point, char) {
			return true
		}
	}
	return false
}

func TestAcceptedNamesHaveNoBlankGlyph(t *testing.T) {
	for _, raw := range []string{"Sam", "José", "田中", "😀", "أحمد"} {
		if name, ok := cleanGuestName(raw); !ok || hasBlankGlyph(name) {
			t.Fatalf("%q -> %q %v", raw, name, ok)
		}
	}
}

// seatedGuests is a room with one seated guest per name.
func seatedGuests(names ...string) *partyRoom {
	room := &partyRoom{}
	for index, name := range names {
		rec := &partyJoined{id: fmt.Sprintf("j%d", index), name: name, guest: true}
		room.joined = append(room.joined, rec)
		room.members = append(room.members, partyMember{id: fmt.Sprintf("m%d", index), name: name, guest: true, joinedID: rec.id})
	}
	return room
}
