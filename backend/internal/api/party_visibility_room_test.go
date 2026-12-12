package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Room visibility: private (default) and public, the switch between them, the
// signed-in member who opens a public link, and who sees which name.

type settingsWithLink struct {
	partySnapshot
	GuestInvite    string    `json:"guestInvite"`
	GuestURL       string    `json:"guestUrl"`
	GuestExpiresAt time.Time `json:"guestExpiresAt"`
}

func TestVisibilitySwitchSemantics(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "vis-other")
	created := decodeInto[guestCreated](t, e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, ""))
	roomPath := guestRoomsPath + "/" + created.Room.ID
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	if created.Room.Visibility != "private" || created.Room.Name != "Demo A's room" {
		t.Fatalf("private room = %+v", created.Room)
	}

	// Going public needs the acknowledgement and a sane lifetime; only the host.
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "public"}, 400, "guest_ack_required")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "public", "guestAcknowledgement": false}, 400, "guest_ack_required")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "public", "guestAcknowledgement": true, "guestLinkMinutes": 14}, 400, "invalid_request")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "everyone"}, 400, "invalid_request")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": 1}, 400, "")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"guestLinkMinutes": 30}, 400, "invalid_request")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "private", "guestAcknowledgement": true}, 400, "invalid_request")
	e.expect(other, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "public", "guestAcknowledgement": true}, 403, "forbidden")
	if got := e.hostView(host, roomPath); got.Visibility != "private" {
		t.Fatal("a refused request changed the visibility")
	}

	// Visibility alone needs no revision, and a stale one is ignored.
	revision := e.hostView(host, roomPath).Revision
	body := e.expect(host, http.MethodPut, roomPath+"/settings",
		map[string]any{"visibility": "public", "guestAcknowledgement": true, "guestLinkMinutes": 30, "revision": 0}, 200, "")
	public := decodeInto[settingsWithLink](t, body)
	if public.Visibility != "public" || public.Name != "Listening room" || public.Revision <= revision ||
		public.Guest == nil || public.Guest.Joined != 0 || public.Guest.Max != 6 ||
		!strings.HasPrefix(public.GuestInvite, "pg_") || !strings.HasSuffix(public.GuestURL, "#"+public.GuestInvite) ||
		public.GuestExpiresAt.Sub(e.clock.Now().Add(30*time.Minute)).Abs() > 5*time.Second {
		t.Fatalf("public snapshot = %s", body)
	}
	// Only this response carries the link; every later read is without it.
	mustNotContain(t, "host snapshot", mustGet(e, host, roomPath), public.GuestInvite, public.GuestInvite[3:])
	mustNotContain(t, "other member snapshot", mustGet(e, other, roomPath), public.GuestInvite, public.GuestInvite[3:], `"guest":`)

	// Setting what it already is: a no-op 200, no new link, nothing moves.
	revision = e.hostView(host, roomPath).Revision
	noop := e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "public"}, 200, "")
	mustNotContain(t, "no-op", noop, `"guestInvite"`, `"guestUrl"`)
	if got := e.hostView(host, roomPath); got.Revision != revision {
		t.Fatalf("a no-op moved the revision %d -> %d", revision, got.Revision)
	}
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "private", "name": "X"}, 400, "invalid_request") // other fields need a revision
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "private", "name": "X", "revision": revision - 1}, 409, "conflict")

	// A guest joins through the link, and so does a signed-in member.
	ann, annJoined := e.join(roomPath, public.GuestInvite, "Ann", withIP("10.60.0.1"))
	stream := e.openSSE(ann, roomPath+"/guest/events")
	stream.waitRevision(1)
	joinedAsMember := decodeInto[partySnapshot](t, e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": public.GuestInvite}, 200, ""))
	if joinedAsMember.Visibility != "public" || partyMemberByName(joinedAsMember, "Demo B") == nil {
		t.Fatalf("member via the public link = %+v", joinedAsMember)
	}
	cara := e.member("Demo B", "fixture-usr-b", "vis-cara")
	// The same account through a second session joins as a member too.
	e.expect(cara, http.MethodPost, roomPath+"/join", map[string]string{"invite": public.GuestInvite}, 200, "")

	// Changing the name by hand stops the server renaming it for you.
	revision = e.hostView(host, roomPath).Revision
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"revision": revision, "name": "Garden", "visibility": "private"}, 200, "")
	if got := e.hostView(host, roomPath); got.Visibility != "private" || got.Name != "Garden" || got.Guest != nil {
		t.Fatalf("private room = %+v", got)
	}
	// Public -> private ended every guest session at once; members stayed.
	stream.waitClosed()
	e.expect(ann, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(ann, http.MethodGet, roomPath+"/guest/session", nil, 401, "guest_session_expired")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": public.GuestInvite, "name": "Bo"}, 404, "not_found", withIP("10.60.0.2"))
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": public.GuestInvite}, 200, "") // an idempotent retry by a member
	// The public link no longer admits a new member either; the member invite does.
	newcomer := e.member("Demo A", "fixture-usr-a", "vis-newcomer")
	e.expect(newcomer, http.MethodPost, roomPath+"/join", map[string]string{"invite": public.GuestInvite}, 404, "not_found")
	e.expect(newcomer, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	view := e.hostView(host, roomPath)
	if len(view.Members) != 4 || e.guestCount() != 0 {
		t.Fatalf("members after going private = %+v (guest sessions %d)", view.Members, e.guestCount())
	}
	_ = annJoined

	// A guest banned while public stays banned when the room goes public again.
	revision = e.hostView(host, roomPath).Revision
	again := decodeInto[settingsWithLink](t, e.expect(host, http.MethodPut, roomPath+"/settings",
		map[string]any{"visibility": "public", "guestAcknowledgement": true}, 200, ""))
	if again.GuestInvite == public.GuestInvite || again.Name != "Garden" {
		t.Fatalf("second public period: link reused or name overwritten: %+v", again.partySnapshot.Name)
	}
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": public.GuestInvite, "name": "Bo"}, 404, "not_found", withIP("10.60.0.3"))
	bo, boJoined := e.join(roomPath, again.GuestInvite, "Bo", withIP("10.60.0.4"))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+boJoined.Guest.MemberID, nil, 204, "")
	e.expect(host, http.MethodDelete, roomPath+"/guest", nil, 204, "")
	third := decodeInto[guestLink](t, e.expect(host, http.MethodPost, roomPath+"/guest", map[string]any{"guestAcknowledgement": true}, 201, ""))
	e.expect(actor{identity: bo.identity}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": third.GuestInvite}, 404, "not_found", withIP("10.60.0.5"))
	e.join(roomPath, third.GuestInvite, "Cy", withIP("10.60.0.6"))
	_ = revision
}

func mustGet(e *guestEnv, a actor, path string) []byte {
	e.t.Helper()
	return e.expect(a, http.MethodGet, path, nil, 200, "")
}

func partyMemberByName(snapshot partySnapshot, name string) *partyMemberDTO {
	for index := range snapshot.Members {
		if snapshot.Members[index].Name == name {
			return &snapshot.Members[index]
		}
	}
	return nil
}

// A signed-in Jellyfin user who opens a public link is a normal member: own
// audio, own rights. The member invite is not a guest credential, and the
// public link only works while the room is public and the link unexpired.
func TestSignedInUserOnAPublicLinkIsAMember(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "pub-member")
	created, roomPath := e.createGuestRoom(host, map[string]any{"guestLinkMinutes": 15})

	snap := decodeInto[partySnapshot](t, e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.GuestInvite}, 200, ""))
	if m := partyMemberByName(snap, "Demo B"); m == nil || m.Kind != "member" || m.Host {
		t.Fatalf("member via public link = %+v", snap.Members)
	}
	if snap.Guest != nil {
		t.Fatal("a non-host member sees the link metadata")
	}
	// Member rights: add a song, own audio negotiation, leave.
	trackID := e.trackID(other, 0)
	room := decodeInto[partySnapshot](t, e.expect(other, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": trackID, "revision": snap.Revision}, 200, ""))
	entryID := room.Entries[0].ID
	e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 0, "revision": e.hostView(host, roomPath).Revision,
		"audioFormats": []string{"mp3", "flac", "aac-mp4", "aac-adts"},
	}, 200, "")
	if resp, data := e.do(other, http.MethodGet, roomPath+"/entries/"+entryID+"/audio", nil); resp.StatusCode != 200 {
		t.Fatalf("member audio negotiation = %d: %s", resp.StatusCode, data)
	}
	// The host's snapshot lists no guests: that member is a member.
	if view := e.hostView(host, roomPath); view.Guest.Joined != 0 {
		t.Fatalf("host counts a signed-in member as a guest: %+v", view.Guest)
	}
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	if len(list.Joined) != 2 || list.Joined[1].Kind != "member" || list.Joined[1].Name != "Demo B" {
		t.Fatalf("joined = %+v", list.Joined)
	}

	// The member invite is no guest credential; a wrong public invite is nothing.
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.Invite, "name": "Sam"}, 404, "not_found", withIP("10.61.0.1"))
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite[:len(created.GuestInvite)-1] + "x", "name": "Sam"}, 404, "not_found", withIP("10.61.0.2"))
	// The member invite keeps working for members in a public room.
	third := e.member("Demo A", "fixture-usr-a", "pub-third")
	e.expect(third, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")

	// Link expiry blocks new people, member or guest, through the link only.
	e.clock.Advance(16 * time.Minute)
	late := e.member("Demo B", "fixture-usr-b", "pub-late")
	e.expect(late, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.GuestInvite}, 404, "not_found")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Sam"}, 404, "not_found", withIP("10.61.0.3"))
	e.expect(late, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "") // the member invite does not expire with the link
}

func TestMemberAndGuestNamesFollowTheProfileName(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "names-other")
	ctx := context.Background()
	if _, err := e.srv.store.UpdateProfile(ctx, host.member.Session.ServerID, host.member.Session.UserID, "Hostess", nil); err != nil {
		t.Fatal(err)
	}

	// The profile name replaces the Jellyfin name in the default room name, for
	// the member list everyone sees, and everywhere a guest looks.
	private := decodeInto[guestCreated](t, e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, ""))
	if private.Room.Name != "Hostess's room" || private.Room.Members[0].Name != "Hostess" {
		t.Fatalf("private room names = %+v", private.Room)
	}
	e.expect(host, http.MethodDelete, guestRoomsPath+"/"+private.Room.ID, nil, 204, "")

	created, roomPath := e.createGuestRoom(host, nil)
	if created.Room.Members[0].Name != "Hostess" {
		t.Fatalf("public room host name = %q", created.Room.Members[0].Name)
	}
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.GuestInvite}, 200, "")
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.62.0.1"))
	body := e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	snapshot := decodeInto[guestSnapshot](t, body)
	if snapshot.Members[0].Name != "Hostess" || snapshot.Members[1].Name != "Listener" || snapshot.Members[2].Name != "Sam" {
		t.Fatalf("guest sees %+v", snapshot.Members)
	}
	// The raw Jellyfin name is never shown while a profile name exists.
	mustNotContain(t, "guest snapshot", body, "Demo A")
	mustNotContain(t, "member snapshot", mustGet(e, other, roomPath), "Demo A")
	mustNotContain(t, "joined list", mustGet(e, host, roomPath+"/joined"), "Demo A")
	// A guest's remembered name and a member's profile name are different
	// namespaces: guests are compared only with guests, so a guest can be
	// called what a member is called but can never learn who is signed in.
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Hostess"}, 200, "", withIP("10.62.0.2"))
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Demo B"}, 200, "", withIP("10.62.0.3"))

	// A profile name set later is picked up when the member rejoins.
	if _, err := e.srv.store.UpdateProfile(ctx, other.member.Session.ServerID, other.member.Session.UserID, "Bee", nil); err != nil {
		t.Fatal(err)
	}
	third := e.member("Demo B", "fixture-usr-b", "names-bee")
	snap := decodeInto[partySnapshot](t, e.expect(third, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.GuestInvite}, 200, ""))
	if partyMemberByName(snap, "Bee") == nil {
		t.Fatalf("rejoin did not pick up the profile name: %+v", snap.Members)
	}
	// Clearing it falls back to the Jellyfin name.
	if _, err := e.srv.store.UpdateProfile(ctx, other.member.Session.ServerID, other.member.Session.UserID, "", nil); err != nil {
		t.Fatal(err)
	}
}

// Who may call which route: host, signed-in member, guest, nobody.
func TestVisibilityRoutesAuthorizationMatrix(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	member := e.member("Demo B", "fixture-usr-b", "matrix-member")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.63.0.1"))
	outsider := e.member("Demo A", "fixture-usr-a", "matrix-outsider")

	type route struct {
		name, method, path string
		body               any
		host, member       int
		guest, anon        int
		outsider           int
	}
	routes := []route{
		{"snapshot", "GET", roomPath, nil, 200, 200, 401, 401, 404},
		{"joined list", "GET", roomPath + "/joined", nil, 200, 403, 401, 401, 404},
		{"lift ban", "DELETE", roomPath + "/joined/jn_none/ban", nil, 404, 403, 401, 401, 404},
		{"rotate link", "POST", roomPath + "/guest/invite", map[string]any{}, 200, 403, 401, 401, 404},
		{"settings visibility", "PUT", roomPath + "/settings", map[string]any{"visibility": "public"}, 200, 403, 401, 401, 404},
		{"guest snapshot", "GET", roomPath + "/guest", nil, 401, 401, 200, 401, 401},
		{"guest session", "GET", roomPath + "/guest/session", nil, 401, 401, 200, 401, 401},
		{"identity read", "GET", guestIdentityPath, nil, 404, 404, 200, 404, 404},
	}
	for _, r := range routes {
		for who, want := range map[string]int{"host": r.host, "member": r.member, "guest": r.guest, "anon": r.anon, "outsider": r.outsider} {
			actors := map[string]actor{"host": host, "member": member, "guest": guest, "anon": {}, "outsider": outsider}
			a := actors[who]
			if r.name == "identity read" && who == "guest" {
				a = actor{identity: guest.identity}
			}
			resp, data := e.do(a, r.method, r.path, r.body, withIP("10.63.9.9"))
			if resp.StatusCode != want {
				t.Fatalf("%s as %s = %d, want %d: %s", r.name, who, resp.StatusCode, want, data)
			}
		}
	}
	// None of those calls disturbed the guest, and a member's or anonymous
	// "leave" does not touch the guest seat.
	e.guestView(guest, roomPath)
	for _, a := range []actor{host, member, {}} {
		e.expect(a, http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
	}
	e.guestView(guest, roomPath)
}

// Removing the host's own other session is a plain removal: the host is not
// barred from their own room and the session may join again.
func TestRemovingTheHostsOtherSessionDoesNotBarTheHost(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	second := e.member("Demo A", "fixture-usr-a", "host-second-device")
	snap := decodeInto[partySnapshot](t, e.expect(second, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, ""))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+snap.You, nil, 204, "")
	e.hostView(host, roomPath) // still the host, still in the room
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	if len(list.Joined) != 1 || list.Joined[0].Removed || !list.Joined[0].Present || !list.Joined[0].Host {
		t.Fatalf("the host record = %+v", list.Joined)
	}
	e.expect(second, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
}

func TestGuestVisibleNameNeverCarriesAJellyfinUsername(t *testing.T) {
	// The unit rule: a guest's own name, a member's profile name, else "Listener".
	for _, c := range []struct {
		member partyMember
		want   string
	}{
		{partyMember{name: "alice@example.com"}, "Listener"},
		{partyMember{name: "Alex", profile: true}, "Alex"},
		{partyMember{name: "Sam", guest: true}, "Sam"},
	} {
		if got := c.member.guestVisibleName(); got != c.want {
			t.Fatalf("%+v shows %q to a guest, want %q", c.member, got, c.want)
		}
	}
}

// rawSSE reads an event stream's bytes until stop is closed.
func (e *guestEnv) rawSSE(a actor, path string, stop <-chan struct{}) <-chan string {
	out := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	req := e.newRequest(a, http.MethodGet, path, nil).WithContext(ctx)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	go func() {
		var all strings.Builder
		buf := make([]byte, 512)
		done := make(chan struct{})
		go func() {
			<-stop
			cancel()
			close(done)
		}()
		for {
			n, err := resp.Body.Read(buf)
			all.Write(buf[:n])
			if err != nil {
				break
			}
		}
		resp.Body.Close()
		<-done
		out <- all.String()
	}()
	return out
}

// Everything a guest is shown: snapshot, join and session responses, the event
// stream, queue attribution. A member without a profile name is "Listener"; the
// Jellyfin name appears to signed-in members only, and a profile name to everyone.
func TestGuestsNeverSeeAMembersJellyfinName(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "listener-other")
	created, roomPath := e.createGuestRoom(host, nil)
	if created.Room.Members[0].Name != "Demo A" {
		t.Fatalf("a member's own view lost the Jellyfin name: %+v", created.Room.Members)
	}
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.GuestInvite}, 200, "")
	resp, data := e.joinWith(actor{}, roomPath, map[string]string{"invite": created.GuestInvite, "name": "Sam"}, withIP("10.70.0.1"))
	guest := guestFrom(resp, data, t, actor{})
	mustNotContain(t, "join response", data, "Demo A", "Demo B")

	stop := make(chan struct{})
	raw := e.rawSSE(guest, roomPath+"/guest/events", stop)
	// A member adds a song and then leaves, which moves the revision.
	room := e.addTrack(other, roomPath, e.hostView(host, roomPath), e.trackID(other, 0))
	if room.Entries[0].AddedByName != "Demo B" {
		t.Fatalf("members lost the attribution: %+v", room.Entries)
	}
	e.expect(other, http.MethodDelete, roomPath+"/members/me", nil, 204, "")
	waitFor(t, "member left", func() bool { return len(e.guestView(guest, roomPath).Members) == 2 })
	time.Sleep(50 * time.Millisecond)
	close(stop)
	stream := <-raw
	if !strings.Contains(stream, "event: revision") {
		t.Fatalf("no events were read: %q", stream)
	}

	body := e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	session := e.expect(guest, http.MethodGet, roomPath+"/guest/session", nil, 200, "")
	for what, payload := range map[string][]byte{"snapshot": body, "session": session, "events": []byte(stream)} {
		mustNotContain(t, what, payload, "Demo A", "Demo B", "addedBy", host.member.Session.UserID)
	}
	view := decodeInto[guestSnapshot](t, body)
	if view.Members[0].Name != "Listener" || !view.Members[0].Host {
		t.Fatalf("guest sees the host as %+v", view.Members[0])
	}
	// Signed-in members still see the Jellyfin name.
	if got := e.hostView(host, roomPath).Members[0].Name; got != "Demo A" {
		t.Fatalf("the host's own view = %q", got)
	}

	// A profile name is shown to everyone, and a member who sets one after
	// joining is shown under it from their next join.
	ctx := context.Background()
	if _, err := e.srv.store.UpdateProfile(ctx, host.member.Session.ServerID, host.member.Session.UserID, "Hostess", nil); err != nil {
		t.Fatal(err)
	}
	second, secondPath := e.createGuestRoom(host, nil)
	sam, _ := e.join(secondPath, second.GuestInvite, "Sam", withIP("10.70.0.2"))
	snap := e.guestView(sam, secondPath)
	if snap.Members[0].Name != "Hostess" {
		t.Fatalf("guest sees the host as %q, want the profile name", snap.Members[0].Name)
	}
	mustNotContain(t, "guest snapshot", mustGet(e, sam, secondPath+"/guest"), "Demo A")
}

// Names belong to people in the room. Leaving, being forgotten, idling out and
// being removed all release the name; a bar stays on the identity and room
// cookie, so choosing another name does not get a barred person back in.
func TestGuestNamesAreReleasedButBansStay(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	join := func(name string, ip string) (actor, guestJoined) {
		return e.join(roomPath, created.GuestInvite, name, withIP(ip))
	}
	taken := func(name, ip string) {
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": name}, 409, "name_taken", withIP(ip))
	}

	// A name in use is taken; leaving releases it.
	ann, _ := join("Ann", "10.71.0.1")
	taken("ANN", "10.71.0.2")
	e.expect(ann, http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
	join("Ann", "10.71.0.3")

	// Forget me releases it too.
	cy, _ := join("Cy", "10.71.0.5")
	taken("cy", "10.71.0.6")
	e.expect(actor{identity: cy.identity}, http.MethodDelete, guestIdentityPath, nil, 204, "")
	join("Cy", "10.71.0.7")

	// Idling out releases it.
	e.clock.Advance(guestIdleTTL + time.Second)
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Ann"}, 200, "", withIP("10.71.0.8"))

	// A removed (barred) guest frees the name for someone else, but the bar holds
	// whatever name the barred person picks, with or without the old cookies.
	dee, deeJoined := join("Dee", "10.71.1.1")
	taken("dee", "10.71.1.2")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+deeJoined.Guest.MemberID, nil, 204, "")
	join("Dee", "10.71.1.3") // a different person may now be Dee
	for i, name := range []string{"Dee", "Deedee", "Totally New"} {
		resp, data := e.joinWith(actor{identity: dee.identity}, roomPath, map[string]string{"invite": created.GuestInvite, "name": name}, withIP(fmt.Sprintf("10.71.2.%d", i)))
		if resp.StatusCode != 404 {
			t.Fatalf("barred identity as %q = %d %s", name, resp.StatusCode, data)
		}
		resp, data = e.joinWith(actor{guest: dee.guest}, roomPath, map[string]string{"invite": created.GuestInvite, "name": name}, withIP(fmt.Sprintf("10.71.3.%d", i)))
		if resp.StatusCode != 404 {
			t.Fatalf("barred room cookie as %q = %d %s", name, resp.StatusCode, data)
		}
	}
	// The host's list still holds both Dees; only the barred one is removed.
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	removed, present := 0, 0
	for _, person := range list.Joined {
		if person.Name == "Dee" && person.Removed {
			removed++
		}
		if person.Name == "Dee" && person.Present {
			present++
		}
	}
	if removed != 1 || present != 1 {
		t.Fatalf("Dee records: removed=%d present=%d, %+v", removed, present, list.Joined)
	}
	// A forgotten identity that was barred stays barred in that room by cookie.
	e.expect(actor{identity: dee.identity}, http.MethodDelete, guestIdentityPath, nil, 204, "")
	e.expect(actor{guest: dee.guest}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Fresh"}, 404, "not_found", withIP("10.71.4.1"))
}
