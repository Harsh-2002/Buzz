package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func jsonKeys(t *testing.T, data []byte) []string {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatalf("not an object: %v: %s", err, data)
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func mustNotContain(t *testing.T, what string, haystack []byte, needles ...string) {
	t.Helper()
	for _, needle := range needles {
		if needle != "" && strings.Contains(string(haystack), needle) {
			t.Fatalf("%s leaks %q: %s", what, needle, haystack)
		}
	}
}

// Private is the default and a private room has no guest surface at all: every
// guest route answers it exactly as it answers a room that does not exist.
func TestPrivateRoomRejectsGuestsLikeUnknownRooms(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()

	// A room created without a visibility is private and has no guest fields.
	data := e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, "")
	if got := jsonKeys(t, data); !slices.Equal(got, []string{"invite", "room"}) {
		t.Fatalf("private create keys = %v", got)
	}
	created := decodeInto[map[string]json.RawMessage](t, data)
	if got := jsonKeys(t, created["room"]); !slices.Equal(got, []string{
		"context", "entries", "host", "id", "limits", "members", "name", "playback", "radioListeningAllowed",
		"revision", "settings", "source", "visibility", "you",
	}) {
		t.Fatalf("private snapshot keys = %v", got)
	}
	mustNotContain(t, "private snapshot", created["room"], `"guest"`)
	room := decodeInto[struct {
		Room struct {
			ID         string `json:"id"`
			Visibility string `json:"visibility"`
		} `json:"room"`
		Invite string `json:"invite"`
	}](t, data)
	if room.Room.Visibility != "private" {
		t.Fatalf("visibility = %q", room.Room.Visibility)
	}
	roomPath := guestRoomsPath + "/" + room.Room.ID
	unknownPath := guestRoomsPath + "/room_doesnotexist"

	// Nothing about a guest join differs between a private room, the member
	// invite offered as a guest invite, and a room that never existed.
	for i, invite := range []string{room.Invite, "pg_" + room.Invite, "pg_wrong"} {
		var seen []string
		for _, path := range []string{roomPath, unknownPath} {
			resp, body := e.do(actor{}, http.MethodPost, path+"/guest/join",
				map[string]string{"invite": invite, "name": "Sam"}, withIP(fmt.Sprintf("10.9.%d.%d", i, len(seen)+1)))
			seen = append(seen, fmt.Sprintf("%d %s", resp.StatusCode, body))
		}
		if seen[0] != seen[1] || !strings.HasPrefix(seen[0], "404 ") {
			t.Fatalf("join with %q: private %q vs unknown %q", invite, seen[0], seen[1])
		}
	}
	// The other guest routes need a session and have none to give.
	cookie := actor{guest: "any-token-at-all", csrf: "x"}
	for _, path := range []string{"/guest/session", "/guest", "/guest/events", "/guest/entries/e/audio"} {
		e.expect(cookie, http.MethodGet, roomPath+path, nil, 401, "guest_session_expired")
	}
	if e.guestCount() != 0 {
		t.Fatal("a private room holds guest state")
	}
}

func TestGuestCapabilitiesAndCreateContract(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()

	capsRaw := e.expect(actor{}, http.MethodGet, "/api/v1/party/capabilities", nil, 200, "")
	caps := decodeInto[map[string]any](t, capsRaw)
	audio, _ := caps["guestAudio"].(map[string]any)
	if caps["guestRooms"] != true || caps["maxGuests"] != float64(6) || caps["guestLinkMinutes"] != float64(120) ||
		caps["minGuestLinkMinutes"] != float64(15) || caps["maxGuestLinkMinutes"] != float64(240) ||
		caps["maxEntries"] != float64(maxPartyEntries) || audio["host"] != true || audio["service"] != false {
		t.Fatalf("capabilities = %v", caps)
	}
	if got := jsonKeys(t, capsRaw); !slices.Equal(got, []string{"guestAudio", "guestLinkMinutes", "guestRooms", "maxEntries", "maxGuestLinkMinutes", "maxGuests", "minGuestLinkMinutes"}) {
		t.Fatalf("capability keys = %v", got)
	}

	for name, body := range map[string]map[string]any{
		"removed access field":     {"access": "guests"},
		"removed access (members)": {"access": "members"},
		"removed audio field":      {"audio": "host"},
		"unknown visibility":       {"visibility": "everyone"},
		"visibility not a string":  {"visibility": true},
		"private with minutes":     {"guestLinkMinutes": 30},
		"private with ack":         {"guestAcknowledgement": true},
		"explicit private + ack":   {"visibility": "private", "guestAcknowledgement": true},
		"link too short":           guestRoomBody(map[string]any{"guestLinkMinutes": 14}),
		"link too long":            guestRoomBody(map[string]any{"guestLinkMinutes": 241}),
		"link not a number":        guestRoomBody(map[string]any{"guestLinkMinutes": "soon"}),
		"bad name":                 {"name": "bad\nname"},
	} {
		resp, data := e.do(host, http.MethodPost, guestRoomsPath, body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d: %s", name, resp.StatusCode, data)
		}
	}
	// Removed fields fail loudly with their field name.
	e.expect(host, http.MethodPost, guestRoomsPath, map[string]any{"access": "guests", "audio": "host", "guestAcknowledgement": true}, 400, "invalid_request")
	if body := e.expect(host, http.MethodPost, guestRoomsPath, map[string]any{"audio": "host"}, 400, "invalid_request"); !strings.Contains(string(body), `"audio"`) {
		t.Fatalf("removed audio field is not named: %s", body)
	}
	if body := e.expect(host, http.MethodPost, guestRoomsPath, map[string]any{"visibility": "x"}, 400, "invalid_request"); !strings.Contains(string(body), `"visibility"`) {
		t.Fatalf("visibility field is not named: %s", body)
	}
	e.expect(host, http.MethodPost, guestRoomsPath, map[string]any{"visibility": "public"}, 400, "guest_ack_required")
	e.expect(host, http.MethodPost, guestRoomsPath, guestRoomBody(map[string]any{"guestAcknowledgement": false}), 400, "guest_ack_required")
	for _, minutes := range []any{14, 241, -1, 0, 1.5} {
		e.expect(host, http.MethodPost, guestRoomsPath, guestRoomBody(map[string]any{"guestLinkMinutes": minutes}), 400, "invalid_request")
	}

	created, roomPath := e.createGuestRoom(host, nil)
	room := created.Room
	if room.Name != "Listening room" || room.Visibility != "public" || !room.Host ||
		!room.Settings.MembersCanAdd || !room.Settings.MembersCanControl || len(room.Members) != 1 || room.Members[0].Kind != "member" || room.Members[0].Name != "Demo A" {
		t.Fatalf("public room snapshot = %+v", room)
	}
	if room.Guest == nil || room.Guest.Joined != 0 || room.Guest.Max != 6 || room.Guest.ExpiresAt == nil {
		t.Fatalf("host guest meta = %+v", room.Guest)
	}
	if !strings.HasPrefix(created.GuestInvite, "pg_") || created.Invite == "" || created.Invite == created.GuestInvite {
		t.Fatalf("invites = %q / %q", created.GuestInvite, created.Invite)
	}
	// The default lifetime is fixed by the server and the response agrees with
	// the snapshot.
	if want := e.clock.Now().Add(120 * time.Minute); created.GuestExpiresAt.Sub(want).Abs() > 5*time.Second ||
		!created.GuestExpiresAt.Equal(*room.Guest.ExpiresAt) {
		t.Fatalf("link expiry = %v, want about %v (snapshot %v)", created.GuestExpiresAt, want, room.Guest.ExpiresAt)
	}
	// The URL carries the invite in the fragment only.
	link, err := url.Parse(created.GuestURL)
	if err != nil || link.Scheme+"://"+link.Host != guestTestOrigin || link.Path != "/party" ||
		link.Fragment != created.GuestInvite || link.Query().Get("room") != room.ID || link.Query().Get("guest") != "1" ||
		strings.Contains(link.RawQuery, created.GuestInvite) || strings.Contains(link.Path, created.GuestInvite) {
		t.Fatalf("guest URL = %q (%v)", created.GuestURL, err)
	}

	// A custom name and lifetime are honored; the lifetime clamps to the room.
	named, _ := e.createGuestRoom(host, map[string]any{"name": " Garden party ", "guestLinkMinutes": 15})
	if named.Room.Name != "Garden party" || named.GuestExpiresAt.Sub(e.clock.Now()) > 16*time.Minute {
		t.Fatalf("named room = %+v", named)
	}
	// Two live rooms per host still applies.
	e.expect(host, http.MethodPost, guestRoomsPath, guestRoomBody(nil), 409, "conflict")

	// The invite never appears in any later host snapshot or member response.
	data := e.expect(host, http.MethodGet, roomPath, nil, 200, "")
	mustNotContain(t, "host snapshot", data, created.GuestInvite, created.Invite, created.GuestInvite[3:])
	if got := decodeInto[partySnapshot](t, data); got.Guest == nil || got.Guest.Max != 6 {
		t.Fatalf("host snapshot guest meta = %+v", got.Guest)
	}
}

func TestGuestJoinSnapshotAndPrivacy(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-member")
	created, roomPath := e.createGuestRoom(host, nil)
	trackID := e.trackID(host, 0)
	room := e.addTrack(host, roomPath, created.Room, trackID)
	hostView := e.hostView(host, roomPath)
	track := hostView.Entries[0].Track
	if track == nil || track.Title == "" {
		t.Fatalf("host cannot see the queued track: %+v", hostView.Entries)
	}
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")

	resp, data := e.do(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "  Sam  "})
	if resp.StatusCode != 200 {
		t.Fatalf("join = %d: %s", resp.StatusCode, data)
	}
	joined := decodeInto[guestJoined](t, data)
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == guestCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no guest cookie")
	}
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" ||
		cookie.Domain != "" || cookie.MaxAge < 1 || cookie.MaxAge > int((4*time.Hour).Seconds()) {
		t.Fatalf("guest cookie attributes = %+v", cookie)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(cookie.Value); err != nil || len(raw) != 32 {
		t.Fatalf("guest token is %d bytes (%v), want 256 bits", len(raw), err)
	}
	if cookie.Value == created.GuestInvite || cookie.Value == created.Invite {
		t.Fatal("the session token equals an invite")
	}
	guest := actor{guest: cookie.Value, csrf: joined.Guest.CSRFToken}
	if joined.Guest.Name != "Sam" || joined.Guest.MemberID == "" || joined.Room.You != joined.Guest.MemberID ||
		!joined.Guest.ExpiresAt.Equal(room.Guest.ExpiresAt.Add(0)) && joined.Guest.ExpiresAt.After(e.clock.Now().Add(4*time.Hour+time.Second)) {
		t.Fatalf("joined = %+v", joined)
	}
	// The guest CSRF is neither the member CSRF construction nor a member token.
	if joined.Guest.CSRFToken == e.srv.store.CSRF(cookie.Value) || joined.Guest.CSRFToken == host.csrf || joined.Guest.CSRFToken == "" {
		t.Fatal("guest CSRF is not domain separated")
	}

	// Snapshot privacy: exact key sets and no identity anywhere.
	body := e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	if got := jsonKeys(t, body); !slices.Equal(got, []string{
		"entries", "guestAudio", "id", "limits", "members", "name", "permissions", "playback", "radioListeningAllowed",
		"revision", "source", "visibility", "you",
	}) {
		t.Fatalf("guest snapshot keys = %v", got)
	}
	snapshot := decodeInto[guestSnapshot](t, body)
	if len(snapshot.Entries) != 1 {
		t.Fatalf("entries = %+v", snapshot.Entries)
	}
	var entryObject map[string]json.RawMessage
	var raw struct {
		Entries []json.RawMessage `json:"entries"`
		Members []json.RawMessage `json:"members"`
	}
	_ = json.Unmarshal(body, &raw)
	_ = json.Unmarshal(raw.Entries[0], &entryObject)
	if got := jsonKeys(t, raw.Entries[0]); !slices.Equal(got, []string{"artist", "by", "durationMs", "id", "mine", "title"}) {
		t.Fatalf("entry keys = %v", got)
	}
	if got := jsonKeys(t, raw.Members[0]); !slices.Equal(got, []string{"host", "id", "kind", "name", "online"}) {
		t.Fatalf("member keys = %v", got)
	}
	if snapshot.Entries[0].Title != track.Title || snapshot.Entries[0].DurationMs != track.DurationMs ||
		snapshot.Entries[0].ID != hostView.Entries[0].ID {
		t.Fatalf("guest entry = %+v, host track %+v", snapshot.Entries[0], track)
	}
	if track.Artist != nil && (snapshot.Entries[0].Artist == nil || *snapshot.Entries[0].Artist != track.Artist.Name) {
		t.Fatalf("guest artist = %v, host %v", snapshot.Entries[0].Artist, track.Artist)
	}
	if guestHostOnline(snapshot) || snapshot.Visibility != "public" ||
		!snapshot.GuestAudio.Enabled || snapshot.GuestAudio.Mode != "room" || snapshot.Limits.Guests != 6 || snapshot.Limits.Members != 8 || snapshot.Limits.Entries != 500 ||
		!snapshot.Permissions.Add || !snapshot.Permissions.ControlPlayback {
		t.Fatalf("guest snapshot = %+v", snapshot)
	}
	// The guest sees who is in the room, the host marked, itself included.
	if len(snapshot.Members) != 3 || !snapshot.Members[0].Host || snapshot.Members[0].Kind != "member" || snapshot.Members[0].Name != "Listener" ||
		snapshot.Members[1].Kind != "member" || snapshot.Members[1].Name != "Listener" ||
		snapshot.Members[2].Name != "Sam" || snapshot.Members[2].Kind != "guest" || snapshot.Members[2].ID != joined.Guest.MemberID {
		t.Fatalf("guest sees members %+v, want host, member, itself", snapshot.Members)
	}
	hostAuth := host.member.Session
	otherAuth := other.member.Session
	mustNotContain(t, "guest snapshot", body,
		"Demo A", "Demo B", hostAuth.UserID, otherAuth.UserID, hostAuth.ServerID, hostAuth.ID, otherAuth.ID,
		trackID, track.ID, "alb-", "art-", "gen-", `"favorite"`, `"played"`, `"addedBy"`, `"userId"`, `"accountKey"`,
		`"serverId"`, `"library`, `"artUrl"`, created.Invite, created.GuestInvite, cookie.Value, "fixture-usr")
	mustNotContain(t, "join response", data, "Demo A", "Demo B", hostAuth.UserID, trackID, created.Invite, created.GuestInvite, cookie.Value)
	if track.Album != nil {
		mustNotContain(t, "guest snapshot", body, track.Album.ID, track.Album.Title)
	}

	// Session bootstrap and idempotent rejoin with the cookie.
	session := decodeInto[struct {
		RoomID, MemberID, Name, CSRFToken string
		ExpiresAt                         time.Time
	}](t, e.expect(guest, http.MethodGet, roomPath+"/guest/session", nil, 200, ""))
	if session.RoomID != created.Room.ID || session.MemberID != joined.Guest.MemberID || session.Name != "Sam" ||
		session.CSRFToken != joined.Guest.CSRFToken || !session.ExpiresAt.Equal(joined.Guest.ExpiresAt) {
		t.Fatalf("session = %+v", session)
	}
	again := decodeInto[guestJoined](t, e.expect(guest, http.MethodPost, roomPath+"/guest/join",
		map[string]string{"invite": created.GuestInvite, "name": "Someone Else"}, 200, ""))
	if again.Guest.MemberID != joined.Guest.MemberID || again.Guest.Name != "Sam" || len(again.Room.Members) != 3 {
		t.Fatalf("idempotent join = %+v", again)
	}

	// Members see the guest, badged; the host's meta counts it; nobody sees an invite.
	for _, viewer := range []actor{host, other} {
		view := decodeInto[partySnapshot](t, e.expect(viewer, http.MethodGet, roomPath, nil, 200, ""))
		var found bool
		for _, member := range view.Members {
			if member.ID == joined.Guest.MemberID {
				found = member.Kind == "guest" && member.Name == "Sam" && !member.Host
			}
		}
		if !found || len(view.Members) != 3 {
			t.Fatalf("member view of guests = %+v", view.Members)
		}
		if viewer.member == host.member && (view.Guest == nil || view.Guest.Joined != 1) {
			t.Fatalf("host guest meta = %+v", view.Guest)
		}
		if viewer.member == other.member && view.Guest != nil {
			t.Fatal("a non-host member sees the guest-link metadata")
		}
	}

	// One seat per browser: joining another room replaces the old seat.
	second, secondPath := e.createGuestRoom(host, nil)
	moved, _ := e.join(secondPath, second.GuestInvite, "Sam", withCookie(&http.Cookie{Name: guestCookie, Value: guest.guest}))
	e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	if view := e.hostView(host, roomPath); view.Guest.Joined != 0 {
		t.Fatalf("old room still counts the moved guest: %+v", view.Guest)
	}
	if view := e.guestView(moved, secondPath); len(view.Members) != 2 {
		t.Fatalf("new room members = %+v", view.Members)
	}
	// Replacement works through the cookie the browser actually presents.
	third, _ := e.createGuestRoom(e.member("Demo B", "fixture-usr-b", "guest-host-b"), nil)
	_ = third
	switched, _ := e.join(guestRoomsPath+"/"+third.Room.ID, third.GuestInvite, "Sam", withCookie(&http.Cookie{Name: guestCookie, Value: moved.guest}))
	e.expect(moved, http.MethodGet, secondPath+"/guest", nil, 401, "guest_session_expired")
	if switched.guest == moved.guest {
		t.Fatal("a rejoin reused the previous token")
	}
	_ = room
}

func TestGuestJoinGivesNoOracle(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	join := func(path, invite, name string, mods ...reqMod) (int, string) {
		resp, data := e.do(actor{}, http.MethodPost, path+"/guest/join", map[string]string{"invite": invite, "name": name}, mods...)
		return resp.StatusCode, string(data)
	}

	// Every join failure that depends on the link is the same 404 body.
	wrongStatus, wrongBody := join(roomPath, "pg_"+strings.Repeat("A", 43), "Sam", withIP("10.0.0.1"))
	unknownStatus, unknownBody := join(guestRoomsPath+"/room_"+strings.Repeat("Z", 22), created.GuestInvite, "Sam", withIP("10.0.0.2"))
	shortStatus, shortBody := join(roomPath, "x", "Sam", withIP("10.0.0.3"))
	memberInviteStatus, memberInviteBody := join(roomPath, created.Invite, "Sam", withIP("10.0.0.4"))
	if wrongStatus != 404 || wrongStatus != unknownStatus || wrongBody != unknownBody || wrongBody != shortBody ||
		shortStatus != 404 || memberInviteStatus != 404 || memberInviteBody != wrongBody {
		t.Fatalf("join failures differ: %d %s | %d %s | %d %s", wrongStatus, wrongBody, unknownStatus, unknownBody, shortStatus, shortBody)
	}

	// Name problems are 400 whatever the invite, so they reveal nothing.
	for _, name := range []string{"", "   ", strings.Repeat("x", 25), "a<b", "a>b", "tab\tname", "line\nbreak", "zero\u200bwidth", "\u202eevil", "bell\x07"} {
		e.clock.Advance(61 * time.Second) // each pass stays inside the join limits
		goodStatus, goodBody := join(roomPath, created.GuestInvite, name, withIP("10.1.0.1"))
		badStatus, badBody := join(roomPath, "pg_wrong", name, withIP("10.1.0.2"))
		unknownStatus, unknownBody := join(guestRoomsPath+"/room_nope", "pg_wrong", name, withIP("10.1.0.3"))
		if goodStatus != 400 || badStatus != 400 || unknownStatus != 400 || goodBody != badBody || badBody != unknownBody ||
			!strings.Contains(goodBody, `"invalid_name"`) {
			t.Fatalf("name %q: %d %s | %d %s | %d %s", name, goodStatus, goodBody, badStatus, badBody, unknownStatus, unknownBody)
		}
	}
	// Body-shape errors are independent of the invite too.
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"name": "Sam"}, 400, "invalid_request")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]any{"invite": 5, "name": "Sam"}, 400, "invalid_request")
	// An invite in the query or path is never read.
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join?invite="+url.QueryEscape(created.GuestInvite), map[string]string{"name": "Sam"}, 400, "invalid_request")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join?invite="+url.QueryEscape(created.GuestInvite), map[string]string{"invite": "pg_wrong", "name": "Sam"}, 404, "not_found")

	// room_full and name_taken need a valid invite; with a bad one they are 404.
	e.clock.Advance(61 * time.Second)
	first, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.2.0.1"))
	_ = first
	for _, name := range []string{"Sam", "SAM", " sam ", "Host", "HOST", "System"} {
		status, body := join(roomPath, created.GuestInvite, name, withIP("10.2.0.2"))
		if status != 409 || !strings.Contains(body, `"name_taken"`) {
			t.Fatalf("name %q = %d %s", name, status, body)
		}
		status, body = join(roomPath, "pg_wrong", name, withIP("10.2.0.3"))
		if status != 404 || body != wrongBody {
			t.Fatalf("taken name with a bad invite = %d %s", status, body)
		}
	}
	e.clock.Advance(61 * time.Second)
	// A Jellyfin member's name is not reserved: a guest cannot probe the roster.
	if _, joined := e.join(roomPath, created.GuestInvite, "Demo A", withIP("10.2.0.4")); joined.Guest.Name != "Demo A" {
		t.Fatalf("name = %q", joined.Guest.Name)
	}
	// Normalization.
	if _, joined := e.join(roomPath, created.GuestInvite, "  Alex \u00a0 Lee ", withIP("10.2.0.5")); joined.Guest.Name != "Alex Lee" {
		t.Fatalf("normalized name = %q", joined.Guest.Name)
	}
	// An expired link looks like a wrong link.
	short, shortPath := e.createGuestRoom(e.member("Demo B", "fixture-usr-b", "guest-host-b"), map[string]any{"guestLinkMinutes": 15})
	e.clock.Advance(16 * time.Minute)
	status, body := join(shortPath, short.GuestInvite, "Sam", withIP("10.3.0.1"))
	if status != 404 || body != wrongBody {
		t.Fatalf("expired link = %d %s", status, body)
	}
}

func TestGuestAuthorizationMatrix(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "guest-other")
	created, roomPath := e.createGuestRoom(host, nil)
	trackID := e.trackID(host, 0)
	room := e.addTrack(host, roomPath, created.Room, trackID)
	entryID := room.Entries[0].ID
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
	otherRoom, otherPath := e.createGuestRoom(other, nil)
	stranger, _ := e.join(otherPath, otherRoom.GuestInvite, "Pat")

	// A guest's cookie opens no member, catalog, playback or Party member route.
	type route struct {
		method, path string
		body         any
	}
	memberRoutes := []route{
		{"GET", "/api/v1/library", nil}, {"GET", "/api/v1/albums", nil}, {"GET", "/api/v1/artists", nil},
		{"GET", "/api/v1/genres", nil}, {"GET", "/api/v1/tracks", nil}, {"GET", "/api/v1/tracks/" + trackID, nil},
		{"GET", "/api/v1/search?q=a", nil}, {"GET", "/api/v1/art/alb-1", nil}, {"GET", "/api/v1/playlists", nil},
		{"GET", "/api/v1/home", nil}, {"GET", "/api/v1/recommendations/similar?trackId=" + trackID, nil},
		{"GET", "/api/v1/preferences/appearance", nil}, {"GET", "/api/v1/downloads/tracks/" + trackID, nil},
		{"GET", "/api/v1/tracks/" + trackID + "/stream", nil},
		{"POST", "/api/v1/playback/start", map[string]any{"trackId": trackID}},
		{"POST", "/api/v1/history/events", map[string]any{"events": []any{}}},
		{"PUT", "/api/v1/tracks/" + trackID + "/favorite", nil}, {"POST", "/api/v1/playlists", map[string]any{"name": "x"}},
		{"POST", "/api/v1/auth/logout", nil},
		{"GET", roomPath, nil}, {"GET", roomPath + "/events", nil},
		{"GET", roomPath + "/entries/" + entryID + "/audio", nil}, {"GET", roomPath + "/entries/" + entryID + "/stream", nil},
		{"POST", roomPath + "/join", map[string]any{"invite": created.Invite}},
		{"POST", roomPath + "/queue", map[string]any{"trackId": trackID, "revision": 1}},
		{"PUT", roomPath + "/playback", map[string]any{"entryId": nil, "playing": false, "positionMs": 0, "revision": 1}},
		{"PUT", roomPath + "/settings", map[string]any{"revision": 1, "name": "x"}},
		{"POST", roomPath + "/invite", map[string]any{}},
		{"DELETE", roomPath + "/members/me", map[string]any{"revision": 1}},
		{"DELETE", roomPath + "/members/" + joined.Guest.MemberID, map[string]any{"revision": 1}},
		{"PUT", roomPath + "/host", map[string]any{"revision": 1, "memberId": joined.Guest.MemberID}},
		{"DELETE", roomPath + "/queue/" + entryID, map[string]any{"revision": 1}},
		{"DELETE", roomPath, nil},
		{"POST", roomPath + "/guest", map[string]any{"revision": 1}},
		{"POST", roomPath + "/guest/invite", map[string]any{}},
		{"DELETE", roomPath + "/guest", map[string]any{"revision": 1}},
		{"POST", guestRoomsPath, guestRoomBody(nil)},
	}
	for _, r := range memberRoutes {
		resp, data := e.do(guest, r.method, r.path, r.body)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), `"unauthenticated"`) {
			t.Fatalf("guest cookie on %s %s = %d: %s", r.method, r.path, resp.StatusCode, data)
		}
		// The same request with a member CSRF header and no member cookie is no better.
		resp, _ = e.do(actor{guest: guest.guest, csrf: host.csrf}, r.method, r.path, r.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("guest cookie plus member CSRF on %s %s = %d", r.method, r.path, resp.StatusCode)
		}
	}
	state := decodeInto[struct {
		Authenticated bool    `json:"authenticated"`
		CSRFToken     *string `json:"csrfToken"`
		User          any     `json:"user"`
	}](t, e.expect(guest, http.MethodGet, "/api/v1/auth/state", nil, 200, ""))
	if state.Authenticated || state.CSRFToken != nil || state.User != nil {
		t.Fatalf("a guest cookie authenticates /auth/state: %+v", state)
	}

	// A member's cookie opens no guest route, even for the host of the room.
	for _, r := range []route{
		{"GET", roomPath + "/guest/session", nil}, {"GET", roomPath + "/guest", nil}, {"GET", roomPath + "/guest/events", nil},
		{"DELETE", roomPath + "/guest/session", nil}, {"GET", roomPath + "/guest/entries/" + entryID + "/audio", nil},
	} {
		for _, viewer := range []actor{host, other} {
			resp, data := e.do(viewer, r.method, r.path, r.body)
			want := http.StatusUnauthorized
			if r.method == "DELETE" {
				want = http.StatusForbidden // CSRF is the member's, not the guest's
			}
			if r.method == "DELETE" {
				resp, data = e.do(actor{member: viewer.member, csrf: "x"}, r.method, r.path, r.body)
				want = http.StatusNoContent // no guest cookie: an idempotent leave that touches nothing
			}
			if resp.StatusCode != want {
				t.Fatalf("member cookie on %s %s = %d, want %d: %s", r.method, r.path, resp.StatusCode, want, data)
			}
		}
	}
	// Joining a guest room as a guest with only a member cookie still mints a guest.
	if _, again := e.join(roomPath, created.GuestInvite, "Via Member"); again.Guest.MemberID == "" {
		t.Fatal("no guest minted")
	}
	// A member session never becomes a guest seat.
	view := e.hostView(host, roomPath)
	for _, member := range view.Members {
		if member.Kind == "guest" && member.Name == "Demo A" {
			t.Fatal("the host appears as a guest")
		}
	}

	// A guest's cookie is bound to one room.
	for _, r := range []route{
		{"GET", otherPath + "/guest/session", nil}, {"GET", otherPath + "/guest", nil}, {"GET", otherPath + "/guest/events", nil},
		{"DELETE", otherPath + "/guest/session", nil}, {"GET", otherPath + "/guest/entries/e/audio", nil},
	} {
		e.expect(guest, r.method, r.path, r.body, 404, "not_found")
		e.expect(stranger, r.method, strings.Replace(r.path, otherPath, roomPath, 1), r.body, 404, "not_found")
	}
	e.expect(guest, http.MethodGet, guestRoomsPath+"/room_unknown/guest", nil, 404, "not_found")
	// The other room (its host and Pat) is untouched by the failed cross-room leave.
	if len(e.guestView(stranger, otherPath).Members) != 2 {
		t.Fatal("cross-room request changed the other room")
	}

	// Garbage, missing and truncated cookies.
	e.expect(actor{}, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{guest: "garbage"}, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{guest: strings.Repeat("a", 4096)}, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{guest: guest.guest[:len(guest.guest)-1]}, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	// A guest cannot present a member token as its cookie either.
	e.expect(actor{guest: host.member.RawToken}, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	// ... nor can a guest token work as a member cookie.
	e.expect(actor{}, http.MethodGet, roomPath, nil, 401, "unauthenticated", withMemberCookie(guest.guest))
	// A guest's session ID is not accepted as a member credential on any layer.
	e.srv.parties.mu.Lock()
	for hash, gs := range e.srv.parties.guests {
		if hash == gs.id || strings.HasPrefix(gs.id, "gst_") == false {
			t.Fatalf("guest session ID %q is not namespaced", gs.id)
		}
	}
	e.srv.parties.mu.Unlock()
}

func TestGuestCSRFAndOrigin(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")

	body := map[string]string{"invite": created.GuestInvite, "name": "Alex"}
	for name, mod := range map[string]reqMod{
		"no origin": noOrigin, "foreign origin": withOrigin("https://evil.example"), "null origin": withOrigin("null"),
		"origin with path": withOrigin(guestTestOrigin + "/"), "http origin": withOrigin("http://music.test"),
	} {
		e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", body, 403, "forbidden", mod)
		e.expect(guest, http.MethodDelete, roomPath+"/guest/session", nil, 403, "forbidden", mod)
		_ = name
	}
	// CSRF: missing, wrong, truncated, another family's, another guest's.
	other, _ := e.join(roomPath, created.GuestInvite, "Pat", withIP("10.0.0.9"))
	for name, token := range map[string]string{
		"missing": "", "wrong": "nope", "truncated": joined.Guest.CSRFToken[:10], "extended": joined.Guest.CSRFToken + "x",
		"member csrf": host.csrf, "member derivation": e.srv.store.CSRF(guest.guest), "other guest": other.csrf,
	} {
		mod := withCSRF(token)
		if token == "" {
			mod = withNoCSRF
		}
		resp, data := e.do(guest, http.MethodDelete, roomPath+"/guest/session", nil, mod)
		if resp.StatusCode != 403 || !strings.Contains(string(data), `"forbidden"`) {
			t.Fatalf("%s: leave = %d: %s", name, resp.StatusCode, data)
		}
	}
	// The failures freed nothing; reads need no CSRF.
	e.expect(actor{guest: guest.guest}, http.MethodGet, roomPath+"/guest", nil, 200, "")
	// The guest CSRF does not work on a member mutation, with the member cookie.
	e.expect(actor{member: host.member, csrf: joined.Guest.CSRFToken}, http.MethodPut, roomPath+"/settings",
		map[string]any{"revision": 1, "name": "x"}, 403, "forbidden")
	// The member CSRF does not work on a guest mutation, with the guest cookie.
	e.expect(actor{guest: guest.guest, csrf: host.csrf}, http.MethodDelete, roomPath+"/guest/session", nil, 403, "forbidden")
	e.expect(guest, http.MethodDelete, roomPath+"/guest/session", nil, 204, "")
}

func TestGuestHeadersAndCaching(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	resp, _ := e.do(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Sam"})
	guest := actor{}
	for _, c := range resp.Cookies() {
		guest.guest = c.Value
	}
	for _, path := range []string{roomPath + "/guest", roomPath + "/guest/session", roomPath + "/guest/entries/x/audio", "/api/v1/party/capabilities"} {
		resp, _ := e.do(guest, http.MethodGet, path, nil)
		h := resp.Header
		if h.Get("Cache-Control") != "private, no-store" || h.Get("Referrer-Policy") != "no-referrer" ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
			h.Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("%s headers = %v", path, h)
		}
	}
	resp, _ = e.do(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": "pg_x", "name": "Sam"})
	if resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("failed join headers = %v", resp.Header)
	}
}

func FuzzGuestName(f *testing.F) {
	for _, seed := range []string{
		"Sam", "  a  b ", "", "<b>", "x\u202e", "😀😀😀", strings.Repeat("é", 24), strings.Repeat("é", 25), "\x00", "a\u00a0b",
		"\u3164", "\u2800", "a\u034fb", "Z" + strings.Repeat("\u0345", 8), "Jose\u0301", "❤\ufe0f", "Ηοst", "ｈｏｓｔ", "\u0301a",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		name, ok := cleanGuestName(raw)
		if !ok {
			return
		}
		count := utf8.RuneCountInString(name)
		if name == "" || count > maxGuestNameRunes || name != strings.TrimSpace(name) || strings.Contains(name, "  ") ||
			strings.ContainsAny(name, "<>") || !utf8.ValidString(name) || !norm.NFC.IsNormalString(name) {
			t.Fatalf("accepted %q -> %q", raw, name)
		}
		marks, base := 0, rune(0)
		for _, char := range name {
			if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) || unicode.Is(unicode.Zl, char) || unicode.Is(unicode.Zp, char) ||
				!unicode.IsPrint(char) && char != ' ' && !unicode.IsSpace(char) {
				t.Fatalf("accepted a control, format or unprintable rune %U in %q", char, name)
			}
			if hasBlankGlyph(string(char)) && char != 0xfe0e && char != 0xfe0f {
				t.Fatalf("accepted a blank glyph %U in %q", char, name)
			}
			if unicode.Is(unicode.Variation_Selector, char) && char != 0xfe0e && char != 0xfe0f {
				t.Fatalf("accepted variation selector %U in %q", char, name)
			}
			if unicode.Is(unicode.M, char) {
				if base == 0 || base == ' ' {
					t.Fatalf("a mark without a base in %q", name)
				}
				if marks++; marks > maxGuestNameMarks {
					t.Fatalf("more than %d marks on one base in %q", maxGuestNameMarks, name)
				}
			} else {
				base, marks = char, 0
			}
		}
		if again, ok := cleanGuestName(name); !ok || again != name {
			t.Fatalf("not idempotent: %q -> %q", name, again)
		}
		// A reserved name is judged on the cleaned form and never panics.
		_ = guestNameReserved(name)
	})
}

func FuzzGuestDisplay(f *testing.F) {
	for _, seed := range []string{"Song", "a\nb", "\u202e", strings.Repeat("x", 500), ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		out := cleanGuestDisplay(raw, maxGuestDisplayRunes)
		if utf8.RuneCountInString(out) > maxGuestDisplayRunes || out != strings.TrimSpace(out) {
			t.Fatalf("display %q -> %q", raw, out)
		}
		for _, char := range out {
			if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
				t.Fatalf("control rune survived in %q", out)
			}
		}
	})
}
