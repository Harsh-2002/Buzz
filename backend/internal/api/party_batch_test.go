package api

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPartyCreateSeedAndContext(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{radioEnabled: true})
	host := e.host()
	member := e.member("Demo B", "fixture-usr-b", "seed-member")
	tracks := jamCommonTracks(t, e, host, member, 2)

	created, roomPath := e.createGuestRoom(host, map[string]any{
		"queue": map[string]any{
			"trackIds":     []string{tracks[0], tracks[1], tracks[0]},
			"currentIndex": 1,
			"positionMs":   1200,
			"playing":      true,
			"context": map[string]any{
				"kind": "playlist", "id": "pl-123", "title": "Road mix", "href": "/playlist/pl-123",
			},
		},
	})
	room := created.Room
	if len(room.Entries) != 3 {
		t.Fatalf("seeded entries = %d, want 3", len(room.Entries))
	}
	if room.Entries[0].ID == room.Entries[1].ID || room.Entries[1].ID == room.Entries[2].ID {
		t.Fatalf("seed entries are not separate identities: %+v", room.Entries)
	}
	for index, entry := range room.Entries {
		if entry.Track == nil || entry.Track.ID != tracks[index%2] {
			t.Fatalf("seed entry %d track = %+v, want %s", index, entry.Track, tracks[index%2])
		}
		if entry.AddedBy == nil || *entry.AddedBy != room.You || entry.AddedByName != "Demo A" {
			t.Fatalf("seed attribution %d = %+v", index, entry)
		}
	}
	if room.Settings.MembersCanControl != true || room.Limits.Entries != 500 {
		t.Fatalf("seed settings/limits = %+v / %+v", room.Settings, room.Limits)
	}
	if room.Context == nil || room.Context.Kind != "playlist" || room.Context.ID != "pl-123" ||
		room.Context.Title != "Road mix" || room.Context.Href != "/playlist/pl-123" {
		t.Fatalf("seed context = %+v", room.Context)
	}
	if room.Playback.EntryID == nil || *room.Playback.EntryID != room.Entries[1].ID ||
		!room.Playback.Playing || room.Playback.PositionMs != 1200 {
		t.Fatalf("seed playback = %+v", room.Playback)
	}
	if jamAdvanceTimer(e, room.ID) == nil {
		t.Fatal("playing seed did not arm auto-advance")
	}

	// Guests see permissions but never the member-only context.
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	guestBody := e.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	if strings.Contains(string(guestBody), `"context"`) {
		t.Fatalf("guest snapshot leaked context: %s", guestBody)
	}
	view := decodeInto[guestSnapshot](t, guestBody)
	if !view.Permissions.Add || !view.Permissions.ControlPlayback {
		t.Fatalf("guest permissions = %+v", view.Permissions)
	}

	// A radio room keeps a seeded queue paused and never arms auto-advance.
	radioCreated, radioPath := e.createGuestRoom(host, map[string]any{
		"source": "radio",
		"queue": map[string]any{
			"trackIds": []string{tracks[0]}, "currentIndex": 0, "playing": true, "positionMs": 2500,
			"context": map[string]any{"kind": "shelf", "title": "Home", "href": "https://evil.example/"},
		},
	})
	radio := radioCreated.Room
	if radio.Source != "radio" || radio.Playback.Playing || radio.Playback.EntryID == nil ||
		*radio.Playback.EntryID != radio.Entries[0].ID || radio.Playback.PositionMs != 2500 {
		t.Fatalf("radio seed playback = %+v / source %s", radio.Playback, radio.Source)
	}
	if len(radio.Entries) != 1 || radio.Entries[0].Track == nil {
		t.Fatalf("radio seed entries = %+v", radio.Entries)
	}
	if radio.Context == nil || radio.Context.Kind != "shelf" || radio.Context.Href != "" {
		t.Fatalf("radio context sanitization = %+v", radio.Context)
	}
	if jamAdvanceTimer(e, radio.ID) != nil {
		t.Fatal("radio seed armed queue auto-advance")
	}
	radioGuest, _ := e.join(radioPath, radioCreated.GuestInvite, "Kim")
	if got := e.guestView(radioGuest, radioPath); got.Source != "radio" || got.RadioListeningAllowed || got.GuestAudio.Enabled {
		t.Fatalf("radio guest view = %+v", got)
	}

	// Invalid seeds never create a room (or consume a host slot / cap).
	countRooms := func() int {
		n := 0
		e.withParties(func(p *partyRooms) { n = len(p.rooms) })
		return n
	}
	before := countRooms()
	badSeeds := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"unknown track", map[string]any{"queue": map[string]any{"trackIds": []string{"trk_does_not_exist"}}}, 404, "not_found"},
		{"invalid track id", map[string]any{"queue": map[string]any{"trackIds": []string{"bad id!"}}}, 400, "invalid_id"},
		{"missing trackIds", map[string]any{"queue": map[string]any{"currentIndex": 0}}, 400, "invalid_request"},
		{"currentIndex out of range", map[string]any{"queue": map[string]any{"trackIds": []string{tracks[0]}, "currentIndex": 1}}, 400, "invalid_range"},
		{"negative position", map[string]any{"queue": map[string]any{"trackIds": []string{tracks[0]}, "positionMs": -1}}, 400, "invalid_range"},
		{"playing with null current", map[string]any{"queue": map[string]any{"trackIds": []string{tracks[0]}, "currentIndex": nil, "playing": true}}, 400, "invalid_request"},
		{"null current with position", map[string]any{"queue": map[string]any{"trackIds": []string{tracks[0]}, "currentIndex": nil, "positionMs": 10}}, 400, "invalid_request"},
		{"bad context type", map[string]any{"queue": map[string]any{"trackIds": []string{tracks[0]}, "context": map[string]any{"kind": 7}}}, 400, "invalid_request"},
		{"bad source", map[string]any{"source": "cassette"}, 400, "invalid_request"},
	}
	for _, tc := range badSeeds {
		// Use the host actor directly; createGuestRoom adds public fields.
		resp := e.expect(host, http.MethodPost, guestRoomsPath, tc.body, tc.status, tc.code)
		_ = resp
		if after := countRooms(); after != before {
			t.Fatalf("%s created a room: %d -> %d", tc.name, before, after)
		}
	}
	// Over the 500 cap is rejected up front.
	tooMany := make([]string, maxPartyEntries+1)
	for index := range tooMany {
		tooMany[index] = tracks[0]
	}
	e.expect(host, http.MethodPost, guestRoomsPath, map[string]any{
		"queue": map[string]any{"trackIds": tooMany},
	}, 400, "invalid_request")
	if after := countRooms(); after != before {
		t.Fatalf("oversized seed created a room: %d -> %d", before, after)
	}
	// A radio seed on a server without Radio enabled is unavailable and creates nothing.
	plain := newGuestEnv(t, guestEnvOptions{})
	plainHost := plain.host()
	plain.expect(plainHost, http.MethodPost, guestRoomsPath, map[string]any{
		"source": "radio", "queue": map[string]any{"trackIds": []string{tracks[0]}},
	}, 503, "unavailable")
	plain.withParties(func(p *partyRooms) {
		if len(p.rooms) != 0 {
			t.Fatalf("unavailable radio seed created %d rooms", len(p.rooms))
		}
	})
}

func TestPartyBatchModesPermissionsAndAtomicity(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{radioEnabled: true})
	host := e.host()
	member := e.member("Demo B", "fixture-usr-b", "batch-member")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(member, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	tracks := jamCommonTracks(t, e, host, member, 3)
	room := e.hostView(host, roomPath)
	initialRevision := room.Revision

	batch := func(who actor, body map[string]any, status int, code string) partySnapshot {
		t.Helper()
		if _, ok := body["revision"]; !ok {
			body["revision"] = room.Revision
		}
		data := e.expect(who, http.MethodPost, roomPath+"/queue/batch", body, status, code)
		if status == 200 {
			room = decodeInto[partySnapshot](t, data)
		}
		return room
	}

	// Host replace seeds the queue and context in one revision bump.
	room = batch(host, map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0], tracks[1]},
		"currentIndex": 0, "playing": true, "positionMs": 400,
		"context": map[string]any{"kind": "album", "id": "alb-1", "title": "Album", "href": "/album/alb-1"},
	}, 200, "")
	if len(room.Entries) != 2 || room.Revision != initialRevision+1 {
		t.Fatalf("replace = %d entries, rev %d", len(room.Entries), room.Revision)
	}
	if room.Playback.EntryID == nil || *room.Playback.EntryID != room.Entries[0].ID || !room.Playback.Playing ||
		room.Playback.PositionMs != 400 {
		t.Fatalf("replace playback = %+v", room.Playback)
	}
	if room.Context == nil || room.Context.Kind != "album" || room.Context.Href != "/album/alb-1" {
		t.Fatalf("replace context = %+v", room.Context)
	}
	if jamAdvanceTimer(e, createdRoomID(roomPath)) == nil {
		t.Fatal("replace playing did not arm advance timer")
	}

	// Member append adds at the end and keeps the context when omitted.
	beforeEntries := jamEntryIDs(room.Entries)
	room = batch(member, map[string]any{"mode": "append", "trackIds": []string{tracks[2]}}, 200, "")
	if len(room.Entries) != 3 || room.Entries[2].Track == nil || room.Entries[2].Track.ID != tracks[2] {
		t.Fatalf("append entries = %+v", room.Entries)
	}
	if room.Entries[2].AddedBy == nil || *room.Entries[2].AddedBy != room.Members[1].ID ||
		room.Entries[2].AddedByName != "Demo B" {
		t.Fatalf("append attribution = %+v", room.Entries[2])
	}
	if room.Context == nil || room.Context.Kind != "album" {
		t.Fatalf("append lost context: %+v", room.Context)
	}
	if room.Playback.EntryID == nil || *room.Playback.EntryID != beforeEntries[0] {
		t.Fatalf("append moved playback: %+v", room.Playback)
	}

	// Next inserts immediately after the current entry and preserves duplicates.
	room = batch(member, map[string]any{
		"mode": "next", "trackIds": []string{tracks[0]},
		"context": map[string]any{"kind": "queue", "title": "Queue", "href": "/queue"},
	}, 200, "")
	if len(room.Entries) != 4 || room.Entries[1].Track == nil || room.Entries[1].Track.ID != tracks[0] ||
		room.Entries[0].Track.ID != tracks[0] {
		t.Fatalf("next entries = %+v", room.Entries)
	}
	if room.Context == nil || room.Context.Kind != "queue" || room.Context.Href != "/queue" {
		t.Fatalf("next context = %+v", room.Context)
	}

	// All-or-nothing: one unknown track leaves entries, anchor, context and
	// revision untouched.
	saved := room
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{tracks[2], "trk_missing"}, "revision": room.Revision,
	}, 404, "not_found")
	afterFailure := e.hostView(host, roomPath)
	if afterFailure.Revision != saved.Revision || len(afterFailure.Entries) != len(saved.Entries) {
		t.Fatalf("failed batch changed the room: %+v", afterFailure)
	}

	// membersCanControl off blocks non-host playback (including ended) and
	// replace before entry/visibility/audio checks; host stays allowed.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "membersCanControl": false,
	}, 200, ""))
	if room.Settings.MembersCanControl {
		t.Fatal("membersCanControl did not persist in snapshot")
	}
	if got := e.guestView(guest, roomPath); got.Permissions.ControlPlayback {
		t.Fatalf("guest permissions after toggle = %+v", got.Permissions)
	}
	e.expect(member, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": "entry_missing", "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 403, "forbidden")
	e.expect(member, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": room.Entries[0].ID, "playing": true, "positionMs": 0, "ended": true, "revision": room.Revision,
	}, 403, "forbidden")
	guestView := e.guestView(guest, roomPath)
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": "entry_missing", "playing": true, "positionMs": 0, "revision": guestView.Revision,
	}, 403, "forbidden")
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": room.Entries[0].ID, "playing": true, "positionMs": 0, "ended": true, "revision": guestView.Revision,
	}, 403, "forbidden")
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0]}, "revision": room.Revision,
	}, 403, "forbidden")
	// append/next only need membersCanAdd, so they still work for the member.
	room = batch(member, map[string]any{"mode": "append", "trackIds": []string{tracks[1]}}, 200, "")
	// The host can always control playback and replace.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": room.Entries[0].ID, "playing": true, "positionMs": 125, "revision": room.Revision,
	}, 200, ""))
	if room.Playback.EntryID == nil || *room.Playback.EntryID != room.Entries[0].ID || room.Playback.PositionMs != 125 {
		t.Fatalf("host playback with member control off = %+v", room.Playback)
	}
	room = batch(host, map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0], tracks[1]}, "currentIndex": 0,
		"playing": false, "positionMs": 0,
	}, 200, "")
	if len(room.Entries) != 2 || room.Context != nil {
		t.Fatalf("host replace with context omitted = %+v / %+v", room.Entries, room.Context)
	}

	// Turning membersCanAdd off blocks member append/next; host still allowed.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "membersCanAdd": false,
	}, 200, ""))
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{tracks[2]}, "revision": room.Revision,
	}, 403, "forbidden")
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "next", "trackIds": []string{tracks[2]}, "revision": room.Revision,
	}, 403, "forbidden")
	room = batch(host, map[string]any{"mode": "append", "trackIds": []string{tracks[2]}}, 200, "")
	// Restore settings and test empty replace clearing queue/playback/context.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "membersCanAdd": true, "membersCanControl": true,
	}, 200, ""))
	room = batch(host, map[string]any{
		"mode": "replace", "trackIds": []string{}, "context": map[string]any{"kind": "queue", "title": "Ignored"},
	}, 200, "")
	if len(room.Entries) != 0 || room.Playback.EntryID != nil || room.Playback.Playing ||
		room.Playback.PositionMs != 0 || room.Context != nil {
		t.Fatalf("empty replace = %+v / %+v", room.Playback, room.Context)
	}

	// Radio source rules: non-host batch conflicts; host replace with
	// source:"queue" atomically switches source and applies the new queue.
	room = batch(host, map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0]}, "currentIndex": 0, "playing": true, "positionMs": 0,
	}, 200, "")
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "source": "radio",
	}, 200, ""))
	if room.Source != "radio" {
		t.Fatalf("source = %s, want radio", room.Source)
	}
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{tracks[1]}, "revision": room.Revision,
	}, 409, "conflict")
	e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[1]}, "revision": room.Revision,
	}, 409, "conflict")
	room = batch(host, map[string]any{
		"mode": "replace", "trackIds": []string{tracks[1], tracks[2]}, "currentIndex": 1,
		"playing": true, "positionMs": 0, "source": "queue",
	}, 200, "")
	if room.Source != "queue" || len(room.Entries) != 2 || room.Playback.EntryID == nil ||
		*room.Playback.EntryID != room.Entries[1].ID || !room.Playback.Playing {
		t.Fatalf("host radio switch replace = %+v / %s", room.Playback, room.Source)
	}
	// Source is host-only when the room is already on queue.
	e.expect(member, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0]}, "revision": room.Revision, "source": "queue",
	}, 403, "forbidden")
	// Batch validation errors.
	e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "bogus", "trackIds": []string{tracks[0]}, "revision": room.Revision,
	}, 400, "invalid_request")
	e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{}, "revision": room.Revision,
	}, 400, "invalid_request")
	e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0]}, "revision": room.Revision, "source": "radio",
	}, 400, "invalid_request")
	e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0]}, "revision": room.Revision - 1,
	}, 409, "conflict")
	// Guests cannot reach the member batch route.
	e.expect(guest, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{tracks[0]}, "revision": room.Revision,
	}, 401, "unauthenticated")
}

// The guestEnv test helper has no generic room list; record room paths on the
// env so these tests can reuse one public room across helpers.
func createdRoomID(roomPath string) string {
	const prefix = "/api/v1/party/rooms/"
	if strings.HasPrefix(roomPath, prefix) {
		return strings.TrimPrefix(roomPath, prefix)
	}
	return roomPath
}

func TestPartyContextAndPermissionPersistRestart(t *testing.T) {
	e1 := newGuestEnv(t, guestEnvOptions{})
	host := e1.host()
	member := e1.member("Demo B", "fixture-usr-b", "persist-context-member")
	tracks := jamCommonTracks(t, e1, host, member, 2)
	created, roomPath := e1.createGuestRoom(host, map[string]any{
		"queue": map[string]any{
			"trackIds": []string{tracks[0], tracks[1]}, "currentIndex": 0, "playing": false, "positionMs": 321,
			"context": map[string]any{"kind": "playlist", "id": "pl-9", "title": "Saved", "href": "/playlist/pl-9"},
		},
	})
	guest, _ := e1.join(roomPath, created.GuestInvite, "Sam")
	room := e1.hostView(host, roomPath)
	room = decodeInto[partySnapshot](t, e1.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": room.Revision, "membersCanControl": false,
	}, 200, ""))
	beforeRevision := room.Revision
	e1.srv.StopPartyRooms()

	e2 := newGuestEnv(t, guestEnvOptions{fixture: e1.f, clock: e1.clock})
	restored := e2.hostView(host, roomPath)
	if restored.Revision != beforeRevision+1 {
		t.Fatalf("restored revision = %d, want %d", restored.Revision, beforeRevision+1)
	}
	if restored.Context == nil || restored.Context.Kind != "playlist" || restored.Context.ID != "pl-9" ||
		restored.Context.Title != "Saved" || restored.Context.Href != "/playlist/pl-9" {
		t.Fatalf("restored context = %+v", restored.Context)
	}
	if restored.Settings.MembersCanControl {
		t.Fatalf("restored membersCanControl = true")
	}
	if restored.Playback.EntryID == nil || *restored.Playback.EntryID != restored.Entries[0].ID ||
		restored.Playback.PositionMs != 321 || restored.Playback.Playing {
		t.Fatalf("restored playback = %+v", restored.Playback)
	}
	guestView := e2.guestView(guest, roomPath)
	if guestView.Permissions.ControlPlayback || !guestView.Permissions.Add {
		t.Fatalf("restored guest permissions = %+v", guestView.Permissions)
	}
	// The guest still never sees context after restart.
	guestBody := e2.expect(guest, http.MethodGet, roomPath+"/guest", nil, 200, "")
	if strings.Contains(string(guestBody), `"context"`) {
		t.Fatalf("restored guest snapshot leaked context: %s", guestBody)
	}
}

func TestPartyBatchReplacePrunesAudioAndNegotiations(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	member := e.member("Demo B", "fixture-usr-b", "prune-member")
	tracks := jamCommonTracks(t, e, host, member, 2)
	created, roomPath := e.createGuestRoom(host, nil)
	roomID := created.Room.ID
	room := e.hostView(host, roomPath)
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[0], tracks[1]}, "currentIndex": 0,
		"playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	entryID := room.Entries[0].ID
	// Negotiating populates the room's short-lived plan cache.
	e.expect(host, http.MethodGet, roomPath+"/entries/"+entryID+"/audio?formats=mp3&positionMs=0", nil, 200, "")

	var memberCanceled, guestCanceled atomic.Bool
	e.withParties(func(p *partyRooms) {
		room := p.rooms[roomID]
		if room == nil {
			return
		}
		if len(room.negotiations) == 0 {
			t.Error("negotiation cache did not populate")
		}
		room.audio = map[*partyAudioStream]struct{}{}
		room.audio[&partyAudioStream{
			sessionID: host.member.Session.ID,
			cancel:    func() { memberCanceled.Store(true) },
		}] = struct{}{}
		room.guestAudioStreams = map[*guestAudioStream]struct{}{}
		room.guestAudioStreams[&guestAudioStream{
			sessionID: "guest-stream", entryID: entryID,
			cancel: func() { guestCanceled.Store(true) },
		}] = struct{}{}
	})

	// Replacement cancels the old-entry streams and clears cached plans in
	// one committed revision bump.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{tracks[1]}, "currentIndex": 0,
		"playing": false, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	e.withParties(func(p *partyRooms) {
		room := p.rooms[roomID]
		if room == nil {
			t.Fatal("room disappeared")
		}
		if len(room.negotiations) != 0 {
			t.Fatalf("replace kept %d cached negotiations", len(room.negotiations))
		}
	})
	if !memberCanceled.Load() {
		t.Fatal("replace did not cancel an active member audio stream")
	}
	if !guestCanceled.Load() {
		t.Fatal("replace did not prune an old-entry guest audio stream")
	}
}
