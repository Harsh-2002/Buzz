package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestPartyRadioSuspendsQueue(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	now := time.Now().UTC()
	room, _ := s.parties.create("host", "user", "Alex", now, partyRoomTTL)
	const current = "current"
	const next = "next"
	audioCtx, cancelAudio := context.WithCancel(context.Background())
	defer cancelAudio()
	guestCtx, cancelGuest := context.WithCancel(context.Background())
	defer cancelGuest()
	events := &partyStream{changed: make(chan struct{}, 1), cancel: func() {}}
	guestAudio := &guestAudioStream{sessionID: "guest", entryID: next, cancel: cancelGuest}
	audio := &partyAudioStream{sessionID: "host", cancel: cancelAudio}

	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room.public = true
	room.settings.GuestAudio = true
	room.members = append(room.members, partyMember{id: "guest", sessionID: "guest", guest: true})
	room.entries = []partyEntry{
		{id: current, trackID: "trk-101", durationMs: 60_000},
		{id: next, trackID: "trk-102", durationMs: 60_000},
	}
	room.playback = partyPlayback{
		EntryID: ptr(current), Playing: true, PositionMs: 3_000, AnchoredAt: now.Add(-2 * time.Second),
	}
	room.audio = map[*partyAudioStream]struct{}{audio: {}}
	room.guestAudioStreams = map[*guestAudioStream]struct{}{guestAudio: {}}
	room.streams = map[*partyStream]string{events: "host"}
	s.parties.rearmPartyAdvanceLocked(room)
	if room.advanceTimer == nil || !guestSeekableEntryLocked(room, next) {
		t.Fatal("queue was not active before source switched")
	}
	revision := room.revision

	room.setPartySourceLocked(partySourceRadio, now)
	room.bump()
	if room.revision != revision+1 || len(events.changed) != 1 {
		t.Fatal("source change did not publish the normal revision")
	}
	if room.playback.Playing || room.playback.PositionMs != 5_000 || *room.playback.EntryID != current ||
		len(room.entries) != 2 || room.entries[1].id != next {
		t.Fatalf("queue was not retained at its paused position: %+v, %v", room.playback, room.entries)
	}
	if audioCtx.Err() == nil || guestCtx.Err() == nil || room.advanceTimer != nil {
		t.Fatal("queue streams or timer survived selection of Radio")
	}
	if _, _, status := s.partyAudioTargetLocked(room.id, current, "host"); status != http.StatusNotFound {
		t.Fatalf("member queue audio still addressable: %d", status)
	}
	if guestSeekableEntryLocked(room, current) || guestSeekableEntryLocked(room, next) {
		t.Fatal("guest queue audio still addressable")
	}
	for _, ended := range []bool{false, true} {
		if status := s.parties.applyPartyPlaybackLocked(room, ptr(current), true, 0, ended); status != http.StatusConflict {
			t.Fatalf("queue playback write while Radio selected: %d", status)
		}
	}

	room.setPartySourceLocked(partySourceQueue, now.Add(time.Hour))
	room.bump()
	if room.playback.Playing || room.playback.PositionMs != 5_000 || room.advanceTimer != nil {
		t.Fatal("returning to queue resumed or moved playback")
	}
	if status := s.parties.applyPartyPlaybackLocked(room, ptr(current), true, 5_000, false); status != http.StatusOK {
		t.Fatalf("queue did not accept explicit resume: %d", status)
	}
}

func TestPartyRadioSourceHTTPAndRestart(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{radioEnabled: true})
	host := e.host()
	member := e.member("Demo B", "fixture-usr-b", "party-radio-member")
	created, path := e.createGuestRoom(host, nil)
	e.expect(member, http.MethodPost, path+"/join", map[string]string{"invite": created.Invite}, http.StatusOK, "")
	guest, _ := e.join(path, created.GuestInvite, "Sam")
	room := e.hostView(host, path)
	if room.Source != "queue" || !room.RadioListeningAllowed {
		t.Fatalf("initial member source = %q, radio allowed = %t", room.Source, room.RadioListeningAllowed)
	}
	room = e.addTrack(host, path, room, e.trackID(host, 0))
	entryID := room.Entries[0].ID
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, path+"/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 1000, "revision": room.Revision,
	}, http.StatusOK, ""))

	e.expect(member, http.MethodPut, path+"/settings", map[string]any{
		"source": "radio", "revision": room.Revision,
	}, http.StatusForbidden, "forbidden")
	e.expect(host, http.MethodPut, path+"/settings", map[string]any{
		"source": "radio", "revision": room.Revision - 1,
	}, http.StatusConflict, "conflict")
	e.expect(host, http.MethodPut, path+"/settings", map[string]any{
		"source": nil, "revision": room.Revision,
	}, http.StatusBadRequest, "invalid_request")
	e.clock.Advance(2 * time.Second)
	radioRoom := decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, path+"/settings", map[string]any{
		"source": "radio", "revision": room.Revision,
	}, http.StatusOK, ""))
	if radioRoom.Source != "radio" || radioRoom.Playback.PositionMs != 3000 || radioRoom.Playback.Playing ||
		!radioRoom.RadioListeningAllowed || radioRoom.Revision != room.Revision+1 {
		t.Fatalf("switch to radio = %+v", radioRoom)
	}
	if got := e.hostView(member, path); got.Source != "radio" || !got.RadioListeningAllowed || got.Host {
		t.Fatalf("member view after switch = %+v", got)
	}
	if got := e.guestView(guest, path); got.Source != "radio" || got.RadioListeningAllowed || got.GuestAudio.Enabled {
		t.Fatalf("guest view after switch = %+v", got)
	}
	play := map[string]any{"entryId": entryID, "playing": true, "positionMs": 0, "revision": radioRoom.Revision}
	e.expect(member, http.MethodPut, path+"/playback", play, http.StatusConflict, "conflict")
	e.expect(guest, http.MethodPut, path+"/guest/playback", play, http.StatusConflict, "conflict")
	e.expect(host, http.MethodGet, path+"/entries/"+entryID+"/audio", nil, http.StatusNotFound, "not_found")
	e.expect(guest, http.MethodGet, path+"/guest/entries/"+entryID+"/audio", nil, http.StatusNotFound, "not_found")
	e.srv.StopPartyRooms()

	// This boot has Radio disabled. The selected source is retained, but
	// no member can tune in, and the host can still return to Queue.
	e2 := newGuestEnv(t, guestEnvOptions{fixture: e.f, clock: e.clock})
	restored := e2.hostView(host, path)
	if restored.Source != "radio" || restored.RadioListeningAllowed || restored.Playback.Playing ||
		restored.Playback.PositionMs != 3000 || len(restored.Entries) != 1 || restored.Entries[0].ID != entryID {
		t.Fatalf("restored radio room = %+v", restored)
	}
	e2.expect(host, http.MethodPut, path+"/settings", map[string]any{
		"source": "radio", "revision": restored.Revision,
	}, http.StatusServiceUnavailable, "unavailable")
	queue := decodeInto[partySnapshot](t, e2.expect(host, http.MethodPut, path+"/settings", map[string]any{
		"source": "queue", "revision": restored.Revision,
	}, http.StatusOK, ""))
	if queue.Source != "queue" || queue.Playback.PositionMs != 3000 || queue.Playback.Playing {
		t.Fatalf("switch to queue = %+v", queue)
	}
	if got := e2.guestView(guest, path); got.Source != "queue" || !got.GuestAudio.Enabled || got.RadioListeningAllowed {
		t.Fatalf("guest queue access not restored = %+v", got)
	}
}
