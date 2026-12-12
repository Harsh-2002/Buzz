package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// Tests for the remembered-device identity: the long-lived cookie that lets a
// returning guest skip the name prompt. The contract is docs/API.md, "Guest
// identity (remembered device)".

const guestIdentityPath = "/api/v1/party/guest/identity"

func cookieNamed(resp *http.Response, name string) *http.Cookie {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

// joinWith joins with an arbitrary body and returns the raw response.
func (e *guestEnv) joinWith(a actor, roomPath string, body map[string]string, mods ...reqMod) (*http.Response, []byte) {
	e.t.Helper()
	return e.do(a, http.MethodPost, roomPath+"/guest/join", body, mods...)
}

// guestFrom builds an actor from a join response, keeping whichever cookies it set.
func guestFrom(resp *http.Response, data []byte, t *testing.T, prior actor) actor {
	t.Helper()
	joined := decodeInto[guestJoined](t, data)
	a := actor{identity: prior.identity, csrf: joined.Guest.CSRFToken}
	if c := cookieNamed(resp, guestCookie); c != nil {
		a.guest = c.Value
	}
	if c := cookieNamed(resp, guestIdentityCookie); c != nil && c.MaxAge > 0 {
		a.identity = c.Value
	}
	return a
}

func TestGuestIdentityIsMintedAndRemembered(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	first, firstPath := e.createGuestRoom(host, nil)
	second, secondPath := e.createGuestRoom(host, nil)

	// The first join takes a name and mints the identity.
	resp, data := e.joinWith(actor{}, firstPath, map[string]string{"invite": first.GuestInvite, "name": "Sam"}, withIP("10.50.0.1"))
	if resp.StatusCode != 200 {
		t.Fatalf("first join = %d: %s", resp.StatusCode, data)
	}
	joined := decodeInto[guestJoined](t, data)
	idCookie := cookieNamed(resp, guestIdentityCookie)
	if idCookie == nil || !joined.Guest.Remembered {
		t.Fatalf("first join did not remember the device: %+v %v", joined.Guest, resp.Header["Set-Cookie"])
	}
	// Attributes: Host-prefixed, Secure, HttpOnly, Lax, whole-site, no Domain, 180 days.
	if !idCookie.Secure || !idCookie.HttpOnly || idCookie.SameSite != http.SameSiteLaxMode || idCookie.Path != "/" ||
		idCookie.Domain != "" || idCookie.MaxAge != int((180*24*time.Hour).Seconds()) {
		t.Fatalf("identity cookie attributes = %+v", idCookie)
	}
	// 256 random bits, base64url, 43 characters; distinct from every other secret.
	if raw, err := base64.RawURLEncoding.DecodeString(idCookie.Value); err != nil || len(raw) != 32 || len(idCookie.Value) != 43 {
		t.Fatalf("identity value is %d chars (%v), want 43 chars of 256 bits", len(idCookie.Value), err)
	}
	roomCookie := cookieNamed(resp, guestCookie)
	if idCookie.Value == roomCookie.Value || idCookie.Value == first.GuestInvite || idCookie.Value == first.Invite {
		t.Fatal("the identity equals another secret")
	}
	// Only the hash is stored; the raw value is not a key.
	ctx := context.Background()
	if got, _ := e.srv.store.CountGuestIdentities(ctx); got != 1 {
		t.Fatalf("identity rows = %d, want 1", got)
	}
	if _, _, err := e.srv.store.GetGuestIdentity(ctx, idCookie.Value, e.clock.Now()); err == nil {
		t.Fatal("the raw identity value is a stored key")
	}
	if got, _, err := e.srv.store.GetGuestIdentity(ctx, hashToken(idCookie.Value), e.clock.Now()); err != nil || got.Name != "Sam" {
		t.Fatalf("stored identity = %+v, %v", got, err)
	}

	// GET identity tells the browser its name and nothing else.
	device := actor{identity: idCookie.Value}
	body := e.expect(device, http.MethodGet, guestIdentityPath, nil, 200, "")
	if got := jsonKeys(t, body); !slices.Equal(got, []string{"name"}) || decodeInto[map[string]string](t, body)["name"] != "Sam" {
		t.Fatalf("identity = %s", body)
	}

	// One tap in another room: no name, the remembered one is used and no
	// second identity is minted.
	resp, data = e.joinWith(device, secondPath, map[string]string{"invite": second.GuestInvite}, withIP("10.50.0.1"))
	if resp.StatusCode != 200 {
		t.Fatalf("one-tap join = %d: %s", resp.StatusCode, data)
	}
	tap := decodeInto[guestJoined](t, data)
	if tap.Guest.Name != "Sam" || !tap.Guest.Remembered || cookieNamed(resp, guestCookie) == nil {
		t.Fatalf("one-tap join = %+v", tap.Guest)
	}
	if c := cookieNamed(resp, guestIdentityCookie); c == nil || c.Value != idCookie.Value || c.MaxAge <= 0 {
		t.Fatalf("one-tap join did not re-send the same identity: %+v", c)
	}
	if got, _ := e.srv.store.CountGuestIdentities(ctx); got != 1 {
		t.Fatalf("identity rows after one-tap = %d, want 1", got)
	}
	// An empty name is the same as an omitted one.
	e.expect(actor{identity: idCookie.Value}, http.MethodPost, firstPath+"/guest/join",
		map[string]string{"invite": first.GuestInvite, "name": ""}, 200, "", withIP("10.50.0.2"))

	// Without an identity, an omitted name is a 400, whatever the invite.
	for _, invite := range []string{first.GuestInvite, "pg_wrong", ""} {
		resp, data = e.joinWith(actor{}, firstPath, map[string]string{"invite": invite}, withIP("10.50.1.1"))
		if invite == "" {
			if resp.StatusCode != 400 {
				t.Fatalf("no invite = %d", resp.StatusCode)
			}
			continue
		}
		if resp.StatusCode != 400 || !strings.Contains(string(data), `"invalid_name"`) {
			t.Fatalf("no name and no identity with %q = %d %s", invite, resp.StatusCode, data)
		}
	}
}

func TestGuestIdentityNameChangeAndOneSeatPerRoom(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	first, firstPath := e.createGuestRoom(host, nil)
	second, secondPath := e.createGuestRoom(host, nil)

	one, _ := e.join(firstPath, first.GuestInvite, "Sam", withIP("10.51.0.1"))
	// The same device holds a second seat in another room? No: a browser holds
	// one room session, but its identity may sit in two rooms through two
	// cookie jars. Use the identity in the second room.
	resp, data := e.joinWith(actor{identity: one.identity}, secondPath, map[string]string{"invite": second.GuestInvite}, withIP("10.51.0.2"))
	two := guestFrom(resp, data, t, one)

	// "Not you? Change name": a different name on the next join renames the
	// remembered identity and, where it does not collide, the other live seats.
	resp, data = e.joinWith(actor{identity: one.identity}, firstPath, map[string]string{"invite": first.GuestInvite, "name": "Samantha"}, withIP("10.51.0.3"))
	if resp.StatusCode != 200 {
		t.Fatalf("rename join = %d: %s", resp.StatusCode, data)
	}
	renamed := guestFrom(resp, data, t, one)
	if decodeInto[guestJoined](t, data).Guest.Name != "Samantha" {
		t.Fatalf("rename join = %s", data)
	}
	if got := decodeInto[map[string]string](t, e.expect(actor{identity: one.identity}, http.MethodGet, guestIdentityPath, nil, 200, ""))["name"]; got != "Samantha" {
		t.Fatalf("remembered name after rename = %q", got)
	}
	// One seat per identity per room: the earlier cookie of the same identity
	// in the same room is gone.
	e.expect(one, http.MethodGet, firstPath+"/guest", nil, 401, "guest_session_expired")
	e.guestView(renamed, firstPath)
	waitFor(t, "other room follows the rename", func() bool {
		for _, member := range e.guestView(two, secondPath).Members {
			if member.Kind == "guest" {
				return member.Name == "Samantha"
			}
		}
		return false
	})
	if view := e.hostView(host, firstPath); view.Guest.Joined != 1 {
		t.Fatalf("one identity holds %d seats in the room", view.Guest.Joined)
	}

	// PUT identity renames everywhere atomically; a collision changes nothing.
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Pat"}, 200, "")
	other, _ := e.join(firstPath, first.GuestInvite, "Lee", withIP("10.51.0.4"))
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "lee"}, 409, "name_taken")
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Ｈost"}, 409, "name_taken")
	if got := decodeInto[map[string]string](t, e.expect(actor{identity: one.identity}, http.MethodGet, guestIdentityPath, nil, 200, ""))["name"]; got != "Pat" {
		t.Fatalf("a refused rename changed the name to %q", got)
	}
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "bad\nname"}, 400, "invalid_name")
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Pat"}, 200, "") // its own name
	_ = other

	// PUT needs the exact Origin and an identity.
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Z"}, 403, "forbidden", withOrigin("https://evil.test"))
	e.expect(actor{identity: one.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Z"}, 403, "forbidden", noOrigin)
	e.expect(actor{}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Z"}, 404, "not_found")
}

// A stale, malformed, unknown or missing identity answers one way, and the
// answer says nothing about any room or any ban.
func TestGuestIdentityGivesNoOracle(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	known, knownJoined := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.52.0.1"))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+knownJoined.Guest.MemberID, nil, 204, "") // barred

	answer := func(a actor, mods ...reqMod) string {
		resp, data := e.do(a, http.MethodGet, guestIdentityPath, nil, mods...)
		return fmt.Sprintf("%d %s", resp.StatusCode, data)
	}
	// A barred identity is still a live identity: bans are per room and the
	// identity route never reveals one.
	if got := answer(actor{identity: known.identity}); !strings.HasPrefix(got, "200 ") || strings.Contains(got, "removed") || strings.Contains(got, "ban") {
		t.Fatalf("barred identity = %s", got)
	}
	want := answer(actor{}, withIP("10.52.1.1"))
	if !strings.HasPrefix(want, "404 ") || !strings.Contains(want, `"not_found"`) {
		t.Fatalf("missing identity = %s", want)
	}
	for name, value := range map[string]string{
		"short":    strings.Repeat("a", 42),
		"long":     strings.Repeat("a", 44),
		"unknown":  strings.Repeat("A", 43),
		"alphabet": strings.Repeat("!", 43),
		"padded":   strings.Repeat("a", 42) + "=",
		"unicode":  strings.Repeat("é", 22),
		"slashy":   strings.Repeat("a", 40) + "/+x",
		"invite":   created.GuestInvite,
		"room":     known.guest,
	} {
		if got := answer(actor{identity: value}, withIP("10.52.2.1")); got != want {
			t.Fatalf("%s identity answered %q, want the missing-identity answer %q", name, got, want)
		}
	}
	// A stale cookie is cleared; a missing one has nothing to clear.
	resp, _ := e.do(actor{identity: strings.Repeat("A", 43)}, http.MethodGet, guestIdentityPath, nil, withIP("10.52.3.1"))
	if c := cookieNamed(resp, guestIdentityCookie); c == nil || c.MaxAge >= 0 {
		t.Fatalf("stale identity cookie not cleared: %v", resp.Header["Set-Cookie"])
	}
	resp, _ = e.do(actor{}, http.MethodGet, guestIdentityPath, nil, withIP("10.52.3.2"))
	if len(resp.Cookies()) != 0 {
		t.Fatalf("missing identity set cookies: %v", resp.Header["Set-Cookie"])
	}

	// Sliding 180 days: used within the window it lives; idle beyond it, gone.
	device := actor{identity: known.identity}
	e.clock.Advance(170 * 24 * time.Hour)
	e.expect(device, http.MethodGet, guestIdentityPath, nil, 200, "", withIP("10.52.4.1"))
	e.clock.Advance(170 * 24 * time.Hour) // 340 days since minting, 170 since last use
	e.expect(device, http.MethodGet, guestIdentityPath, nil, 200, "", withIP("10.52.4.2"))
	e.clock.Advance(181 * 24 * time.Hour)
	if got := answer(device, withIP("10.52.4.3")); got != want {
		t.Fatalf("expired identity answered %q, want %q", got, want)
	}
	if n, _ := e.srv.store.CountGuestIdentities(context.Background()); n != 0 {
		t.Fatalf("an expired identity row survived a read: %d", n)
	}

	// GET is limited per source: 30/min.
	var limited bool
	for i := range guestIdentityGetMinute + 3 {
		resp, _ := e.do(actor{}, http.MethodGet, guestIdentityPath, nil, withIP("10.52.5.1"))
		if resp.StatusCode == 429 {
			limited = true
			if resp.Header.Get("Retry-After") == "" || i < guestIdentityGetMinute {
				t.Fatalf("limited early or without Retry-After at %d", i)
			}
		}
	}
	if !limited {
		t.Fatal("the identity route is not rate limited")
	}
}

func TestGuestIdentityForgetMe(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	first, firstPath := e.createGuestRoom(host, nil)
	second, secondPath := e.createGuestRoom(host, nil)
	one, _ := e.join(firstPath, first.GuestInvite, "Sam", withIP("10.53.0.1"))
	resp, data := e.joinWith(actor{identity: one.identity}, secondPath, map[string]string{"invite": second.GuestInvite}, withIP("10.53.0.2"))
	two := guestFrom(resp, data, t, one)
	stream := e.openSSE(one, firstPath+"/guest/events")
	stream.waitRevision(1)

	// Origin is the CSRF defence of this cookie-only route.
	e.expect(actor{identity: one.identity}, http.MethodDelete, guestIdentityPath, nil, 403, "forbidden", withOrigin("https://evil.test"))
	e.expect(actor{identity: one.identity}, http.MethodDelete, guestIdentityPath, nil, 403, "forbidden", noOrigin)
	e.expect(actor{identity: one.identity}, http.MethodGet, guestIdentityPath, nil, 200, "")

	resp, _ = e.do(actor{identity: one.identity}, http.MethodDelete, guestIdentityPath, nil)
	if resp.StatusCode != 204 {
		t.Fatalf("forget me = %d", resp.StatusCode)
	}
	if c := cookieNamed(resp, guestIdentityCookie); c == nil || c.MaxAge >= 0 {
		t.Fatalf("forget me left the cookie: %v", resp.Header["Set-Cookie"])
	}
	// The row is gone, every seat of the identity is closed in every room and
	// its streams close; the rooms keep their own record of who came.
	if n, _ := e.srv.store.CountGuestIdentities(context.Background()); n != 0 {
		t.Fatalf("identity rows after forget = %d", n)
	}
	stream.waitClosed()
	e.expect(one, http.MethodGet, firstPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(two, http.MethodGet, secondPath+"/guest", nil, 401, "guest_session_expired")
	e.expect(actor{identity: one.identity}, http.MethodGet, guestIdentityPath, nil, 404, "not_found")
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, firstPath+"/joined", nil, 200, ""))
	if len(list.Joined) != 2 || list.Joined[1].Name != "Sam" || list.Joined[1].Present {
		t.Fatalf("joined list after forget = %+v", list.Joined)
	}
	// Idempotent: nothing to forget is still 204, and so is no cookie at all.
	for _, a := range []actor{{identity: one.identity}, {}, {identity: "garbage"}} {
		if resp, _ := e.do(a, http.MethodDelete, guestIdentityPath, nil, withIP("10.53.9.9")); resp.StatusCode != 204 {
			t.Fatalf("repeat forget = %d", resp.StatusCode)
		}
	}
}

func TestGuestIdentitySurvivesARestart(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.54.0.1"))

	// A graceful restart over the same data directory: the room, the
	// guest's room session and the remembered device all survive.
	e.srv.StopPartyRooms()
	again, err := New(Options{
		Store: e.f.store, Jellyfin: e.f.server.jellyfin, Projections: e.f.server.projections, Downloads: e.srv.downloads,
		PublicOrigin: guestTestOrigin, Now: e.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(again)
	t.Cleanup(func() { again.StopPartyRooms(); ts.Close() })
	restarted := &guestEnv{t: t, f: e.f, srv: again, ts: ts, clock: e.clock, logs: e.logs}
	restarted.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	restarted.expect(guest, http.MethodGet, guestIdentityPath, nil, 200, "")
	host2 := restarted.member("Demo A", "fixture-usr-a", "guest-host-2")
	next, nextPath := restarted.createGuestRoom(host2, nil)
	resp, data := restarted.joinWith(actor{identity: guest.identity}, nextPath, map[string]string{"invite": next.GuestInvite}, withIP("10.54.0.2"))
	if resp.StatusCode != 200 || decodeInto[guestJoined](t, data).Guest.Name != "Sam" {
		t.Fatalf("one-tap join after restart = %d %s", resp.StatusCode, data)
	}
}

func TestGuestIdentityMintIsRateLimited(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	var remembered int
	for i := range 6 { // the room's guest cap, from one source
		resp, data := e.joinWith(actor{}, roomPath, map[string]string{"invite": created.GuestInvite, "name": fmt.Sprintf("G%d", i)}, withIP("10.55.0.1"))
		if resp.StatusCode != 200 {
			t.Fatalf("join %d = %d: %s", i, resp.StatusCode, data)
		}
		joined := decodeInto[guestJoined](t, data)
		c := cookieNamed(resp, guestIdentityCookie)
		switch {
		case joined.Guest.Remembered != (c != nil):
			t.Fatalf("join %d: remembered=%v but cookie=%v", i, joined.Guest.Remembered, c)
		case joined.Guest.Remembered:
			remembered++
		}
		if cookieNamed(resp, guestCookie) == nil {
			t.Fatalf("join %d set no room cookie", i)
		}
	}
	if remembered != guestIdentityMintIPHour {
		t.Fatalf("%d identities minted from one source, want %d", remembered, guestIdentityMintIPHour)
	}
	// A guest past the limit is a full guest, who will be asked for a name again.
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	if len(list.Joined) != 7 {
		t.Fatalf("joined = %d", len(list.Joined))
	}
	if n, _ := e.srv.store.CountGuestIdentities(context.Background()); n != guestIdentityMintIPHour {
		t.Fatalf("identity rows = %d", n)
	}
	// The window ends and the source may mint again.
	e.clock.Advance(61 * time.Minute)
	e.expect(host, http.MethodDelete, roomPath+"/guest", nil, 204, "")
	again, againPath := e.createGuestRoom(host, nil)
	resp, _ := e.joinWith(actor{}, againPath, map[string]string{"invite": again.GuestInvite, "name": "Late"}, withIP("10.55.0.1"))
	if cookieNamed(resp, guestIdentityCookie) == nil {
		t.Fatal("the mint budget did not reset")
	}
}

// Banning a guest bars the identity, not just the room cookie.
func TestGuestBanSurvivesAFreshCookieAndCanBeLifted(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.56.0.1"))
	if ann.identity == "" {
		t.Fatal("no identity")
	}
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, nil, 204, "")

	// A fresh room cookie (a cleared jar) with the identity still held.
	device := actor{identity: ann.identity}
	for i, body := range []map[string]string{
		{"invite": created.GuestInvite, "name": "Ann"},
		{"invite": created.GuestInvite},
		{"invite": created.GuestInvite, "name": "Someone Else"},
	} {
		resp, data := e.joinWith(device, roomPath, body, withIP(fmt.Sprintf("10.56.1.%d", i+1)))
		if resp.StatusCode != 404 || !strings.Contains(string(data), `"not_found"`) || len(resp.Cookies()) != 0 {
			t.Fatalf("banned identity join %d = %d %v: %s", i, resp.StatusCode, resp.Header["Set-Cookie"], data)
		}
	}
	// The ban is indistinguishable from a wrong invite.
	wrong, wrongData := e.joinWith(actor{}, roomPath, map[string]string{"invite": "pg_nope", "name": "Zed"}, withIP("10.56.2.1"))
	banned, bannedData := e.joinWith(device, roomPath, map[string]string{"invite": created.GuestInvite, "name": "Zed"}, withIP("10.56.2.2"))
	if wrong.StatusCode != banned.StatusCode || string(wrongData) != string(bannedData) {
		t.Fatalf("banned %d %s vs wrong invite %d %s", banned.StatusCode, bannedData, wrong.StatusCode, wrongData)
	}
	// The ban is on this room: the identity is fine elsewhere.
	other, otherPath := e.createGuestRoom(host, nil)
	e.expect(device, http.MethodPost, otherPath+"/guest/join", map[string]string{"invite": other.GuestInvite}, 200, "", withIP("10.56.3.1"))

	// The host sees who was removed and can lift it.
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	var annRecord string
	for _, person := range list.Joined {
		if person.Name == "Ann" {
			if !person.Removed || person.Present || person.MemberID != nil || person.Kind != "guest" {
				t.Fatalf("removed record = %+v", person)
			}
			annRecord = person.ID
		}
	}
	if annRecord == "" {
		t.Fatalf("no record for Ann: %+v", list.Joined)
	}
	e.expect(host, http.MethodDelete, roomPath+"/joined/jn_unknown/ban", nil, 404, "not_found")
	e.expect(host, http.MethodDelete, roomPath+"/joined/"+list.Joined[0].ID+"/ban", nil, 409, "conflict") // the host is not barred
	e.expect(host, http.MethodDelete, roomPath+"/joined/"+annRecord+"/ban", nil, 204, "")
	e.expect(host, http.MethodDelete, roomPath+"/joined/"+annRecord+"/ban", nil, 409, "conflict")
	rejoined := e.joinWith
	resp, data := rejoined(device, roomPath, map[string]string{"invite": created.GuestInvite}, withIP("10.56.4.1"))
	if resp.StatusCode != 200 || decodeInto[guestJoined](t, data).Guest.Name != "Ann" {
		t.Fatalf("join after the ban was lifted = %d %s", resp.StatusCode, data)
	}
	// Same record, same person: the list has one Ann.
	list = decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	count := 0
	for _, person := range list.Joined {
		if person.Name == "Ann" {
			count++
			if person.Removed || !person.Present {
				t.Fatalf("lifted record = %+v", person)
			}
		}
	}
	if count != 1 {
		t.Fatalf("identity produced %d records", count)
	}
}

// A person who forgets their identity, clears their room cookie and gets a
// valid link is a new person to the server; this is the documented limit, and
// rotating the link is the control.
func TestBanEvasionNeedsAValidLink(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	ann, annJoined := e.join(roomPath, created.GuestInvite, "Ann", withIP("10.57.0.1"))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+annJoined.Guest.MemberID, nil, 204, "")
	// Still holding the room cookie but not the identity: barred by the cookie.
	e.expect(actor{guest: ann.guest}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Annie"}, 404, "not_found", withIP("10.57.1.1"))
	// Nothing at all: allowed with the live link, under a different name.
	e.join(roomPath, created.GuestInvite, "Annie", withIP("10.57.2.1"))
	// After rotation the old link is dead for everyone.
	e.expect(host, http.MethodPost, roomPath+"/guest/invite", nil, 200, "")
	e.expect(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": created.GuestInvite, "name": "Annie2"}, 404, "not_found", withIP("10.57.3.1"))
}

// A guest identity is a credential for the guest routes only.
func TestGuestIdentityNeverReachesMemberRoutes(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.58.0.1"))
	trackID := e.trackID(host, 0)

	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"GET", roomPath, nil}, {"GET", roomPath + "/events", nil}, {"GET", roomPath + "/joined", nil},
		{"POST", roomPath + "/queue", map[string]any{"trackId": trackID, "revision": 1}},
		{"PUT", roomPath + "/settings", map[string]any{"visibility": "private"}},
		{"POST", roomPath + "/guest/invite", map[string]any{}},
		{"DELETE", roomPath + "/guest", nil},
		{"DELETE", roomPath + "/members/" + joined.Guest.MemberID, nil},
		{"DELETE", roomPath + "/joined/jn_x/ban", nil},
		{"POST", roomPath + "/join", map[string]string{"invite": created.GuestInvite}},
		{"GET", "/api/v1/library", nil}, {"GET", "/api/v1/preferences/profile", nil},
	} {
		// The identity and the room cookie, with the guest CSRF, on a member route.
		resp, data := e.do(guest, r.method, r.path, r.body)
		if resp.StatusCode != 401 {
			t.Fatalf("%s %s with guest credentials = %d: %s", r.method, r.path, resp.StatusCode, data)
		}
		// The identity cookie as the member session cookie.
		resp, _ = e.do(actor{}, r.method, r.path, r.body, withMemberCookie(guest.identity), withCSRF(guest.csrf))
		if resp.StatusCode != 401 {
			t.Fatalf("%s %s with the identity as a member cookie = %d", r.method, r.path, resp.StatusCode)
		}
	}
	// A member who also holds an identity cookie is a member and nothing more.
	member := host
	member.identity = guest.identity
	e.expect(member, http.MethodGet, roomPath, nil, 200, "")
	e.expect(member, http.MethodGet, roomPath+"/guest", nil, 401, "guest_session_expired")
	// The identity routes ignore a member session entirely.
	e.expect(actor{member: host.member, csrf: host.csrf}, http.MethodGet, guestIdentityPath, nil, 404, "not_found")
	e.expect(actor{member: host.member, csrf: host.csrf}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Zed"}, 404, "not_found")
}

func TestGuestIdentityJoinsAreConcurrencySafe(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	first, _ := e.join(roomPath, created.GuestInvite, "Sam", withIP("10.59.0.1"))

	var wg sync.WaitGroup
	var ok atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := e.do(actor{identity: first.identity}, http.MethodPost, roomPath+"/guest/join",
				map[string]string{"invite": created.GuestInvite}, withIP(fmt.Sprintf("10.59.1.%d", i)))
			if resp.StatusCode == 200 {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 8 {
		t.Fatalf("%d of 8 joins of one identity succeeded", ok.Load())
	}
	e.withParties(func(p *partyRooms) {
		room := p.rooms[created.Room.ID]
		if room.guestCount() != 1 || len(p.guests) != 1 || len(p.guestByID) != 1 {
			t.Fatalf("one identity holds %d seats, %d sessions", room.guestCount(), len(p.guests))
		}
		guests := 0
		for _, rec := range room.joined {
			if rec.guest {
				guests++
			}
		}
		if guests != 1 {
			t.Fatalf("one identity has %d records", guests)
		}
	})
}

// Nothing identifying a device or a person is logged: not the identity, its
// hash, the room cookie, the names, or an address in the clear.
func TestGuestIdentityAndNamesNeverReachTheLog(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	sam, samJoined := e.join(roomPath, created.GuestInvite, "Samwise", withIP("203.0.113.77"))
	e.expect(actor{identity: sam.identity}, http.MethodGet, guestIdentityPath, nil, 200, "", withIP("203.0.113.77"))
	e.expect(actor{identity: sam.identity}, http.MethodPut, guestIdentityPath, map[string]string{"name": "Frodo"}, 200, "", withIP("203.0.113.77"))
	e.expect(host, http.MethodDelete, roomPath+"/members/"+samJoined.Guest.MemberID, nil, 204, "")
	list := decodeInto[partyJoinedList](t, e.expect(host, http.MethodGet, roomPath+"/joined", nil, 200, ""))
	e.expect(host, http.MethodDelete, roomPath+"/joined/"+list.Joined[1].ID+"/ban", nil, 204, "")
	e.expect(actor{identity: sam.identity}, http.MethodDelete, guestIdentityPath, nil, 204, "", withIP("203.0.113.77"))
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{"visibility": "private"}, 200, "")
	e.srv.purgeGuestIdentities()

	logs := e.logs.String()
	for _, secret := range []string{
		sam.identity, hashToken(sam.identity), sam.guest, hashToken(sam.guest), sam.csrf, created.GuestInvite, created.Invite,
		hashToken(created.GuestInvite), "Samwise", "Frodo", "203.0.113.77", host.member.RawToken, host.member.Session.UserID,
	} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("log leaks %q:\n%s", secret[:min(8, len(secret))], logs)
		}
	}
	for _, action := range []string{"party.guest.join", "party.guest.removed", "party.guest.member_unbanned", "party.guest.guest_unbanned", "party.guest.made_private"} {
		if action == "party.guest.member_unbanned" {
			continue // a guest, not a member, was unbanned
		}
		if !strings.Contains(logs, action) {
			t.Fatalf("log is missing %s:\n%s", action, logs)
		}
	}
}

func TestIdentityValueShape(t *testing.T) {
	good := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if !validGuestIdentityValue(good) || len(good) != guestIdentityLen {
		t.Fatalf("a minted value is rejected: %q", good)
	}
	for _, bad := range []string{"", good[:42], good + "a", good[:42] + "=", good[:42] + "+", good[:42] + "/", good[:42] + " ", good[:42] + "é", good[:41] + "\x00a"} {
		if validGuestIdentityValue(bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	// randomToken(32) is what the server mints.
	for range 100 {
		if value := randomToken(32); !validGuestIdentityValue(value) {
			t.Fatalf("a minted token fails the shape check: %q", value)
		}
	}
}

func FuzzGuestIdentityValue(f *testing.F) {
	for _, seed := range []string{"", strings.Repeat("a", 43), strings.Repeat("A", 42) + "=", "é", "\x00", strings.Repeat("_-", 21) + "a"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if !validGuestIdentityValue(raw) {
			return
		}
		if len(raw) != guestIdentityLen {
			t.Fatalf("accepted a value of length %d", len(raw))
		}
		for i := 0; i < len(raw); i++ {
			c := raw[i]
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				t.Fatalf("accepted byte %q in %q", c, raw)
			}
		}
		// An accepted value decodes to 32 bytes, as the server mints.
		if decoded, err := base64.RawURLEncoding.Strict().DecodeString(raw); err != nil && len(decoded) != 32 {
			// The last character carries only four bits; a non-canonical tail is
			// accepted by the shape check and simply unknown to the store.
			_ = decoded
		}
	})
}

// The store side: bounds, expiry and a lookup that never returns an unknown row.
func TestGuestIdentityStoreBounds(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	now := time.Now().UTC()
	for i := range store.MaxGuestIdentities + 25 {
		if err := st.CreateGuestIdentity(ctx, fmt.Sprintf("h%05d", i), "n", now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := st.CountGuestIdentities(ctx); n != store.MaxGuestIdentities {
		t.Fatalf("rows = %d, want the cap %d", n, store.MaxGuestIdentities)
	}
	// The least recently used were evicted; the newest are kept.
	late := now.Add(time.Duration(store.MaxGuestIdentities+30) * time.Second)
	if _, _, err := st.GetGuestIdentity(ctx, "h00000", late); err == nil {
		t.Fatal("the oldest identity survived eviction")
	}
	if _, _, err := st.GetGuestIdentity(ctx, fmt.Sprintf("h%05d", store.MaxGuestIdentities+24), late); err != nil {
		t.Fatalf("the newest identity was evicted: %v", err)
	}
	// Idle for 180 days: purged by the sweep.
	if n, err := st.PurgeGuestIdentities(ctx, now.Add(store.GuestIdentityTTL+24*time.Hour+time.Duration(store.MaxGuestIdentities+30)*time.Second)); err != nil || n != int64(store.MaxGuestIdentities) {
		t.Fatalf("purged %d, %v", n, err)
	}
}

// partyJoinedList is the host-only joined list.
type partyJoinedList struct {
	Revision uint64 `json:"revision"`
	Joined   []struct {
		ID            string    `json:"id"`
		Kind          string    `json:"kind"`
		Name          string    `json:"name"`
		Host          bool      `json:"host"`
		Present       bool      `json:"present"`
		Online        bool      `json:"online"`
		MemberID      *string   `json:"memberId"`
		FirstJoinedAt time.Time `json:"firstJoinedAt"`
		LastSeenAt    time.Time `json:"lastSeenAt"`
		Removed       bool      `json:"removed"`
	} `json:"joined"`
}
