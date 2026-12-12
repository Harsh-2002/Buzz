package api

import (
	"net/http"
	"strings"
	"testing"
)

const allAudioFormats = "mp3,flac,aac-mp4,aac-adts,opus-ogg,vorbis-ogg,alac-mp4,pcm-wav,opus-webm"

func guestAudioRoom(t *testing.T, e *guestEnv, host actor) (guestCreated, string, actor, guestJoined, partySnapshot, []string) {
	t.Helper()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
	room := e.hostView(host, roomPath)
	var trackIDs []string
	for index := 0; index < 3; index++ {
		trackID := e.trackID(host, index)
		trackIDs = append(trackIDs, trackID)
		room = e.addTrack(host, roomPath, room, trackID)
	}
	return created, roomPath, guest, joined, room, trackIDs
}

func enableGuestAudio(t *testing.T, e *guestEnv, host actor, roomPath string, room partySnapshot) partySnapshot {
	t.Helper()
	data := e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "guestAudio": true,
	}, 200, "")
	return decodeInto[partySnapshot](t, data)
}

func playGuestRoomEntry(t *testing.T, e *guestEnv, host actor, roomPath string, room partySnapshot, entryID string) partySnapshot {
	t.Helper()
	data := e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 0, "revision": room.Revision,
		"audioFormats": strings.Split(allAudioFormats, ","),
	}, 200, "")
	return decodeInto[partySnapshot](t, data)
}

func guestEntryPath(roomPath, entryID, suffix string) string {
	return roomPath + "/guest/entries/" + entryID + "/" + suffix
}

// The host opt-in gates everything: off is the former 409 for every entry,
// on admits only the current and next entries to a valid guest of this room,
// and no response carries an upstream identifier.
func TestGuestAudioMatrix(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	_, roomPath, guest, joined, room, trackIDs := guestAudioRoom(t, e, host)
	entries := room.Entries
	if len(entries) != 3 {
		t.Fatalf("entries = %d", len(entries))
	}
	room = playGuestRoomEntry(t, e, host, roomPath, room, entries[0].ID)

	// On by default from the moment the link was created: the snapshot says
	// so, and the host can still turn it off for this room.
	view := e.guestView(guest, roomPath)
	if !view.GuestAudio.Enabled || view.GuestAudio.Mode != "room" {
		t.Fatalf("guest audio by default = %+v", view.GuestAudio)
	}
	if !room.Settings.GuestAudio {
		t.Fatalf("host settings by default = %+v", room.Settings)
	}
	off := decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "guestAudio": false,
	}, 200, ""))
	room = off
	view = e.guestView(guest, roomPath)
	if view.GuestAudio.Enabled || view.GuestAudio.Mode != "host" {
		t.Fatalf("guest audio after host toggle off = %+v", view.GuestAudio)
	}
	for _, suffix := range []string{"audio", "stream"} {
		e.expect(guest, http.MethodGet, guestEntryPath(roomPath, entries[0].ID, suffix), nil, 409, "in_person_only")
	}
	// The host cannot turn it on in a private room (covered by the same
	// settings route on this public room reversed below).

	// Opt in.
	room = enableGuestAudio(t, e, host, roomPath, room)
	if !room.Settings.GuestAudio {
		t.Fatalf("host settings after opt-in = %+v", room.Settings)
	}
	view = e.guestView(guest, roomPath)
	if !view.GuestAudio.Enabled || view.GuestAudio.Mode != "room" {
		t.Fatalf("guest audio after opt-in = %+v", view.GuestAudio)
	}

	negotiate := guestEntryPath(roomPath, entries[0].ID, "audio") + "?formats=mp3&positionMs=0"
	data := e.expect(guest, http.MethodGet, negotiate, nil, 200, "")
	plan := decodeInto[partyAudioNegotiation](t, data)
	if plan.EntryID != entries[0].ID || plan.DurationMs <= 0 ||
		!strings.Contains(plan.StreamURL, "/guest/entries/"+entries[0].ID+"/stream?") {
		t.Fatalf("guest plan = %+v", plan)
	}
	if plan.Mode != "direct" && plan.Mode != "progressive" {
		t.Fatalf("guest plan mode = %q", plan.Mode)
	}
	// No Jellyfin user, library, track, album or token identifier anywhere.
	mustNotContain(t, "guest negotiation", data, "jf-", host.member.RawToken, guest.guest, trackIDs[0])
	_ = joined

	// The next entry is streamable for preload; the third is not, and no
	// track ID (app or upstream) names anything.
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, entries[1].ID, "audio")+"?formats=mp3&positionMs=0", nil, 200, "")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, entries[2].ID, "audio")+"?formats=mp3&positionMs=0", nil, 404, "not_found")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, entries[2].ID, "stream"), nil, 404, "not_found")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, trackIDs[0], "audio"), nil, 404, "not_found")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, trackIDs[0], "stream"), nil, 404, "not_found")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, "entry_nope", "stream"), nil, 404, "not_found")

	// Authentication: no cookie, a bogus cookie, a member cookie and another
	// room's guest cookie all fail without serving a byte.
	e.expect(actor{}, http.MethodGet, negotiate, nil, 401, "guest_session_expired")
	e.expect(actor{guest: "bogus-token"}, http.MethodGet, negotiate, nil, 401, "guest_session_expired")
	e.expect(host, http.MethodGet, negotiate, nil, 401, "guest_session_expired")
	e.expect(guest, http.MethodGet, roomPath+"/entries/"+entries[0].ID+"/audio", nil, 401, "")

	// The stream serves audio bytes with no-store and no upstream headers.
	resp, body := e.do(guest, http.MethodGet, guestEntryPath(roomPath, entries[0].ID, "stream")+"?formats=mp3&positionMs=0", nil)
	if resp.StatusCode != 200 || len(body) == 0 {
		t.Fatalf("guest stream = %d, %d bytes", resp.StatusCode, len(body))
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("guest stream Cache-Control = %q", got)
	}
	if got := resp.Header.Get("ETag"); got != "" {
		t.Fatalf("guest stream ETag = %q, want none forwarded", got)
	}
	for name, values := range resp.Header {
		for _, value := range values {
			if strings.Contains(value, "jf-") || strings.Contains(value, trackIDs[0]) ||
				strings.Contains(value, host.member.RawToken) {
				t.Fatalf("guest stream header %s=%q leaks an upstream identifier", name, value)
			}
		}
	}
	if resp, data := e.do(guest, http.MethodHead, guestEntryPath(roomPath, entries[0].ID, "stream")+"?formats=mp3&positionMs=0", nil); resp.StatusCode != 200 || len(data) != 0 {
		t.Fatalf("guest HEAD = %d, %d bytes", resp.StatusCode, len(data))
	}

	// A cookie presented to a room it was never issued for is a plain 404.
	otherGuestPath := guestRoomsPath + "/room_doesnotexist/guest/entries/" + entries[0].ID + "/audio"
	e.expect(guest, http.MethodGet, otherGuestPath, nil, 404, "not_found")
}

// Turning the opt-in off restores the stub answer; kicks, leaves and the
// private switch all end the guest's ability to hear anything.
func TestGuestAudioRevocationMatrix(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	_, roomPath, guest, joined, room, _ := guestAudioRoom(t, e, host)
	room = enableGuestAudio(t, e, host, roomPath, room)
	room = playGuestRoomEntry(t, e, host, roomPath, room, room.Entries[0].ID)
	audio := guestEntryPath(roomPath, room.Entries[0].ID, "audio") + "?formats=mp3&positionMs=0"
	e.expect(guest, http.MethodGet, audio, nil, 200, "")

	// Toggle off: the 409 stub is back, for audio and stream alike.
	room = e.hostView(host, roomPath)
	data := e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "guestAudio": false,
	}, 200, "")
	room = decodeInto[partySnapshot](t, data)
	e.expect(guest, http.MethodGet, audio, nil, 409, "in_person_only")
	e.expect(guest, http.MethodGet, guestEntryPath(roomPath, room.Entries[0].ID, "stream"), nil, 409, "in_person_only")
	if view := e.guestView(guest, roomPath); view.GuestAudio.Enabled {
		t.Fatalf("guest audio still enabled after toggle off: %+v", view.GuestAudio)
	}

	// Toggle on again works; then a kick bars the guest outright.
	room = enableGuestAudio(t, e, host, roomPath, room)
	e.expect(guest, http.MethodGet, audio, nil, 200, "")
	e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, map[string]any{}, 204, "")
	e.expect(guest, http.MethodGet, audio, nil, 401, "guest_removed")

	// A fresh room: leaving ends audio.
	_, roomPath2, guest2, _, room2, _ := guestAudioRoom(t, e, host)
	room2 = enableGuestAudio(t, e, host, roomPath2, room2)
	room2 = playGuestRoomEntry(t, e, host, roomPath2, room2, room2.Entries[0].ID)
	audio2 := guestEntryPath(roomPath2, room2.Entries[0].ID, "audio") + "?formats=mp3&positionMs=0"
	e.expect(guest2, http.MethodGet, audio2, nil, 200, "")
	e.expect(guest2, http.MethodDelete, roomPath2+"/guest/session", nil, 204, "")
	e.expect(guest2, http.MethodGet, audio2, nil, 401, "guest_session_expired")

	// Making the room private ends every guest session with its reason.
	// End the first room to stay under the two-rooms-per-host cap.
	e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
	_, roomPath3, guest3, _, room3, _ := guestAudioRoom(t, e, host)
	room3 = enableGuestAudio(t, e, host, roomPath3, room3)
	room3 = playGuestRoomEntry(t, e, host, roomPath3, room3, room3.Entries[0].ID)
	audio3 := guestEntryPath(roomPath3, room3.Entries[0].ID, "audio") + "?formats=mp3&positionMs=0"
	e.expect(guest3, http.MethodGet, audio3, nil, 200, "")
	e.expect(host, http.MethodDelete, roomPath3+"/guest", nil, 204, "")
	resp, body := e.do(guest3, http.MethodGet, audio3, nil)
	if resp.StatusCode != 401 || !strings.Contains(string(body), `"reason":"private"`) {
		t.Fatalf("guest audio after private switch = %d: %s", resp.StatusCode, body)
	}
}

// The opt-in cannot be switched on for a private room, and one guest cannot
// negotiate without bound.
func TestGuestAudioPrivateRoomAndLimiter(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	data := e.expect(host, http.MethodPost, guestRoomsPath, nil, 201, "")
	created := decodeInto[guestCreated](t, data)
	privatePath := guestRoomsPath + "/" + created.Room.ID
	e.expect(host, http.MethodPut, privatePath+"/settings", map[string]any{
		"revision": created.Room.Revision, "guestAudio": true,
	}, 400, "invalid_request")
	e.expect(host, http.MethodPut, privatePath+"/settings", map[string]any{
		"revision": created.Room.Revision, "guestAudio": false,
	}, 200, "")

	_, roomPath, guest, _, room, _ := guestAudioRoom(t, e, host)
	room = enableGuestAudio(t, e, host, roomPath, room)
	room = playGuestRoomEntry(t, e, host, roomPath, room, room.Entries[0].ID)
	audio := guestEntryPath(roomPath, room.Entries[0].ID, "audio") + "?formats=mp3&positionMs=0"
	statuses := make([]int, 0, guestAudioNegotiateMinute+2)
	for range guestAudioNegotiateMinute + 2 {
		resp, _ := e.do(guest, http.MethodGet, audio, nil)
		statuses = append(statuses, resp.StatusCode)
	}
	if statuses[guestAudioNegotiateMinute] != http.StatusTooManyRequests {
		t.Fatalf("negotiate statuses around limit = %v", statuses)
	}
}
