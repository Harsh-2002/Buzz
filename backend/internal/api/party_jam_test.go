package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Jam behaviour: the server advances the queue itself, every seat may write
// playback, and a guest seat can search, queue and control playback behind
// opaque tokens. These tests drive the injected clock (guestClock) and call
// the timer callback directly; the scheduling itself is asserted through
// advanceTimer.

// setJamEntryDurations rewrites the captured durations the auto-advance
// timer reads, so a test can move the room clock by seconds, not minutes.
func setJamEntryDurations(e *guestEnv, roomID string, durations ...int64) {
	e.withParties(func(p *partyRooms) {
		room := p.rooms[roomID]
		if room == nil {
			return
		}
		for index, duration := range durations {
			if index < len(room.entries) {
				room.entries[index].durationMs = duration
			}
		}
	})
}

func fireJamAdvance(e *guestEnv, roomID string) {
	room := e.roomByID(roomID)
	if room == nil {
		return
	}
	e.srv.parties.firePartyAdvance(room)
}

func jamAdvanceTimer(e *guestEnv, roomID string) *time.Timer {
	room := e.roomByID(roomID)
	if room == nil {
		return nil
	}
	e.withParties(func(p *partyRooms) {})
	e.srv.parties.mu.Lock()
	defer e.srv.parties.mu.Unlock()
	return room.advanceTimer
}

// jamCommonTracks returns track IDs visible to both actors, so member
// writes by either seat pass the caller's visibility check.
func jamCommonTracks(t *testing.T, e *guestEnv, a, b actor, n int) []string {
	t.Helper()
	list := func(who actor) []string {
		data := e.expect(who, http.MethodGet, "/api/v1/tracks?limit=20", nil, 200, "")
		var page struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatalf("track list: %v: %s", err, data)
		}
		ids := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	bSet := make(map[string]bool)
	for _, id := range list(b) {
		bSet[id] = true
	}
	var common []string
	for _, id := range list(a) {
		if bSet[id] {
			common = append(common, id)
			if len(common) == n {
				break
			}
		}
	}
	if len(common) < n {
		t.Fatalf("only %d tracks visible to both actors", len(common))
	}
	return common
}

func jamEntryIDs(entries []partyEntryDTO) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

func TestJamServerAutoAdvance(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "jam-other")
	created, roomPath := e.createGuestRoom(host, nil)
	roomID := created.Room.ID
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
	_ = joined

	room := e.hostView(host, roomPath)
	for _, trackID := range jamCommonTracks(t, e, host, other, 3) {
		room = e.addTrack(host, roomPath, room, trackID)
	}
	setJamEntryDurations(e, roomID, 10_000, 10_000, 10_000)
	entries := jamEntryIDs(room.Entries)

	// Play the first entry; the timer arms.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	if jamAdvanceTimer(e, roomID) == nil {
		t.Fatal("auto-advance timer was not armed while playing")
	}

	// Not yet due: firing early changes nothing.
	e.clock.Advance(5 * time.Second)
	fireJamAdvance(e, roomID)
	if view := e.guestView(guest, roomPath); view.Playback.EntryID == nil || *view.Playback.EntryID != entries[0] || !view.Playback.Playing {
		t.Fatalf("early fire advanced the room: %+v", view.Playback)
	}

	// Due: advance to the next entry at 0, still playing, one revision bump.
	before := e.guestView(guest, roomPath).Revision
	e.clock.Advance(6 * time.Second)
	fireJamAdvance(e, roomID)
	view := e.guestView(guest, roomPath)
	if view.Playback.EntryID == nil || *view.Playback.EntryID != entries[1] || !view.Playback.Playing || view.Playback.PositionMs != 0 {
		t.Fatalf("auto-advance = %+v", view.Playback)
	}
	if view.Revision != before+1 {
		t.Fatalf("auto-advance revision %d, want %d", view.Revision, before+1)
	}

	// Paused rooms never advance — not even paused exactly at the end —
	// and the timer disarms.
	guestPaused := e.guestView(guest, roomPath)
	decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[1], "playing": false, "positionMs": 10_000, "revision": guestPaused.Revision,
	}, 200, ""))
	if jamAdvanceTimer(e, roomID) != nil {
		t.Fatal("auto-advance timer stayed armed while paused")
	}
	e.clock.Advance(time.Minute)
	fireJamAdvance(e, roomID)
	if view := e.guestView(guest, roomPath); view.Playback.Playing || view.Playback.EntryID == nil || *view.Playback.EntryID != entries[1] {
		t.Fatalf("paused room advanced: %+v", view.Playback)
	}

	// Seek near the end by a non-host member, then cross only the remainder.
	view = e.guestView(guest, roomPath)
	decodeInto[partySnapshot](t, e.expect(other, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[1], "playing": true, "positionMs": 9_000, "revision": view.Revision,
	}, 200, ""))
	e.clock.Advance(500 * time.Millisecond)
	fireJamAdvance(e, roomID)
	if got := e.guestView(guest, roomPath); got.Playback.EntryID == nil || *got.Playback.EntryID != entries[1] {
		t.Fatalf("seek remainder let the room advance early: %+v", got.Playback)
	}
	e.clock.Advance(time.Second)
	fireJamAdvance(e, roomID)
	if got := e.guestView(guest, roomPath); got.Playback.EntryID == nil || *got.Playback.EntryID != entries[2] || !got.Playback.Playing {
		t.Fatalf("room did not advance after seek remainder: %+v", got.Playback)
	}

	// End of the queue: the last entry stays current, paused, at its end.
	e.clock.Advance(11 * time.Second)
	fireJamAdvance(e, roomID)
	got := e.guestView(guest, roomPath)
	if got.Playback.EntryID == nil || *got.Playback.EntryID != entries[2] || got.Playback.Playing || got.Playback.PositionMs != 10_000 {
		t.Fatalf("end of queue = %+v", got.Playback)
	}

	// A listener's ended hint: a stale entry is a conflict, the current one
	// advances immediately, whoever sends it.
	room = e.hostView(host, roomPath)
	decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	room = e.hostView(host, roomPath)
	e.expect(other, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[1], "playing": true, "positionMs": 10_000, "ended": true, "revision": room.Revision,
	}, 409, "conflict")
	view = e.guestView(guest, roomPath)
	decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 10_000, "ended": true, "revision": view.Revision,
	}, 200, ""))
	if got := e.guestView(guest, roomPath); got.Playback.EntryID == nil || *got.Playback.EntryID != entries[1] || !got.Playback.Playing || got.Playback.PositionMs != 0 {
		t.Fatalf("ended hint did not advance: %+v", got.Playback)
	}
	// ended without an entry is malformed.
	view = e.guestView(guest, roomPath)
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": nil, "playing": false, "positionMs": 0, "ended": true, "revision": view.Revision,
	}, 400, "invalid_request")

	// Removing the current entry clears playback; the timer has nothing to do.
	room = e.hostView(host, roomPath)
	decodeInto[partySnapshot](t, e.expect(host, http.MethodDelete, roomPath+"/queue/"+entries[1], map[string]any{
		"revision": room.Revision,
	}, 200, ""))
	before = e.guestView(guest, roomPath).Revision
	e.clock.Advance(time.Minute)
	fireJamAdvance(e, roomID)
	after := e.guestView(guest, roomPath)
	if after.Playback.EntryID != nil || after.Playback.Playing || after.Revision != before {
		t.Fatalf("fire after removing current changed the room: %+v rev %d -> %d", after.Playback, before, after.Revision)
	}

	// Reorder decides what "next" means: entries are now [e0, e2]; play e0,
	// move e2 ahead of it, and the advance reaches the end of the queue.
	room = e.hostView(host, roomPath)
	decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	room = e.hostView(host, roomPath)
	decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/queue/"+entries[2]+"/position", map[string]any{
		"revision": room.Revision, "index": 0,
	}, 200, ""))
	e.clock.Advance(11 * time.Second)
	fireJamAdvance(e, roomID)
	got = e.guestView(guest, roomPath)
	if got.Playback.EntryID == nil || *got.Playback.EntryID != entries[0] || got.Playback.Playing {
		t.Fatalf("advance after reorder = %+v, want end-of-queue at e0", got.Playback)
	}

	// Unknown duration: the generous fallback applies, so a room anchored
	// half an hour in the past still advances.
	// Room order is [e2, e0]: e0 (last) gets the unknown duration.
	setJamEntryDurations(e, roomID, 10_000, 0)
	e.withParties(func(p *partyRooms) {
		room := p.rooms[roomID]
		room.playback.EntryID = &entries[0]
		room.playback.Playing = true
		room.playback.PositionMs = 0
		room.playback.AnchoredAt = e.clock.Now().Add(-31 * time.Minute)
	})
	fireJamAdvance(e, roomID)
	if got := e.guestView(guest, roomPath); got.Playback.EntryID == nil || *got.Playback.EntryID != entries[0] || got.Playback.Playing {
		t.Fatalf("unknown-duration fallback did not advance to end of queue: %+v", got.Playback)
	}

	// Ending the room disarms the timer; a late fire is a no-op.
	stale := e.roomByID(roomID)
	room = e.hostView(host, roomPath)
	decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
	if e.roomByID(roomID) != nil {
		t.Fatal("ended room still live")
	}
	e.srv.parties.mu.Lock()
	armed := stale.advanceTimer
	e.srv.parties.mu.Unlock()
	if armed != nil {
		t.Fatal("ended room kept an armed advance timer")
	}
	e.srv.parties.firePartyAdvance(stale) // must not panic or resurrect
}

func TestJamMemberPlaybackControl(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "jam-control-other")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")

	room := e.hostView(host, roomPath)
	for _, trackID := range jamCommonTracks(t, e, host, other, 3) {
		room = e.addTrack(host, roomPath, room, trackID)
	}
	entries := jamEntryIDs(room.Entries)

	// A non-host member starts, seeks, skips and pauses the shared anchor.
	play := func(body map[string]any) partySnapshot {
		return decodeInto[partySnapshot](t, e.expect(other, http.MethodPut, roomPath+"/playback", body, 200, ""))
	}
	room = play(map[string]any{"entryId": entries[0], "playing": true, "positionMs": 250, "revision": room.Revision})
	if room.Playback.EntryID == nil || *room.Playback.EntryID != entries[0] || !room.Playback.Playing || room.Playback.PositionMs != 250 {
		t.Fatalf("member play = %+v", room.Playback)
	}
	room = play(map[string]any{"entryId": entries[1], "playing": true, "positionMs": 0, "revision": room.Revision})
	if room.Playback.EntryID == nil || *room.Playback.EntryID != entries[1] {
		t.Fatalf("member skip = %+v", room.Playback)
	}
	room = play(map[string]any{"entryId": entries[1], "playing": false, "positionMs": 500, "revision": room.Revision})
	// Clearing the anchor is still a member write.
	room = play(map[string]any{"entryId": nil, "playing": false, "positionMs": 0, "revision": room.Revision})
	if room.Playback.EntryID != nil || room.Playback.Playing {
		t.Fatalf("member clear = %+v", room.Playback)
	}
	// Stale revisions and unknown entries behave as before.
	e.expect(other, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision - 1,
	}, 409, "conflict")
	e.expect(other, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": "entry_nope", "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 404, "not_found")

	// Host-only controls stay host-only for members, and a guest seat still
	// cannot reach member routes at all.
	e.expect(other, http.MethodPut, roomPath+"/settings", map[string]any{"revision": room.Revision, "name": "Nope"}, 403, "forbidden")
	e.expect(other, http.MethodPost, roomPath+"/invite", map[string]any{}, 403, "forbidden")
	e.expect(other, http.MethodPut, roomPath+"/queue/"+entries[0]+"/position", map[string]any{
		"revision": room.Revision, "index": 1,
	}, 403, "forbidden")
	e.expect(guest, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": e.trackID(host, 2), "revision": room.Revision}, 401, "unauthenticated")
	e.expect(guest, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 401, "unauthenticated")
}

// Duplicates are preserved as separate entries once they are in the queue.
// Only the one-click single add refuses a current-or-waiting duplicate; a
// reorder, a playback pick, an ended advance, a seed and a batch never fail
// because two entries share a track.
func TestJamDuplicateWaitingPreserved(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")

	room := e.hostView(host, roomPath)
	trackA, trackB := e.trackID(host, 0), e.trackID(host, 1)
	room = e.addTrack(host, roomPath, room, trackA)
	room = e.addTrack(host, roomPath, room, trackB)
	entryA, entryB := room.Entries[0].ID, room.Entries[1].ID
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entryA, "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))

	// Move the current song behind the next one, then queue that next song
	// again: it sits behind the current entry, so the single add is legal.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/queue/"+entryA+"/position", map[string]any{
		"revision": room.Revision, "index": 1,
	}, 200, ""))
	room = e.addTrack(host, roomPath, room, trackB)
	secondB := room.Entries[2].ID
	if len(room.Entries) != 3 {
		t.Fatalf("entries = %+v", room.Entries)
	}

	// Reordering the first B next to its twin succeeds and preserves both.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/queue/"+entryB+"/position", map[string]any{
		"revision": room.Revision, "index": 1,
	}, 200, ""))
	if len(room.Entries) != 3 || room.Entries[1].ID != entryB {
		t.Fatalf("reorder with duplicate = %+v", room.Entries)
	}

	// Picking the first B as current succeeds despite B also waiting behind A.
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entryB, "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	if room.Playback.EntryID == nil || *room.Playback.EntryID != entryB {
		t.Fatalf("pick with duplicate = %+v", room.Playback)
	}
	// Guests may pick and advance duplicates too.
	guestView := e.guestView(guest, roomPath)
	guestView = decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entryB, "playing": true, "positionMs": 0, "revision": guestView.Revision,
	}, 200, ""))
	if guestView.Playback.EntryID == nil || *guestView.Playback.EntryID != entryB {
		t.Fatalf("guest pick with duplicate = %+v", guestView.Playback)
	}
	advanced := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entryB, "playing": true, "positionMs": 0, "ended": true, "revision": guestView.Revision,
	}, 200, ""))
	if advanced.Playback.EntryID == nil || *advanced.Playback.EntryID != secondB || !advanced.Playback.Playing {
		t.Fatalf("ended advance with duplicate = %+v", advanced.Playback)
	}

	// A batch replace accepts duplicate track IDs as separate entries too.
	replaced := decodeInto[partySnapshot](t, e.expect(host, http.MethodPost, roomPath+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": []string{trackA, trackA}, "revision": advanced.Revision,
		"currentIndex": 0, "playing": true, "positionMs": 0,
	}, 200, ""))
	if len(replaced.Entries) != 2 || replaced.Entries[0].Track == nil || replaced.Entries[1].Track == nil ||
		replaced.Entries[0].ID == replaced.Entries[1].ID {
		t.Fatalf("batch duplicate entries = %+v", replaced.Entries)
	}
}

func jamSearchWord(t *testing.T, e *guestEnv, who actor, index int) string {
	t.Helper()
	data := e.expect(who, http.MethodGet, "/api/v1/tracks?limit=20", nil, 200, "")
	var list struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &list); err != nil || len(list.Items) <= index {
		t.Fatalf("tracks for search word: %v: %s", err, data)
	}
	for _, word := range strings.Fields(list.Items[index].Title) {
		if len([]rune(word)) >= 4 {
			return word
		}
	}
	t.Fatalf("no search word in %q", list.Items[index].Title)
	return ""
}

type jamSearchResult struct {
	Items []struct {
		Token      string  `json:"token"`
		Title      string  `json:"title"`
		Artist     *string `json:"artist"`
		Album      *string `json:"album"`
		DurationMs int64   `json:"durationMs"`
	} `json:"items"`
}

func jamGuestSearch(t *testing.T, e *guestEnv, guest actor, roomPath, word string) ([]byte, jamSearchResult) {
	t.Helper()
	data := e.expect(guest, http.MethodGet, roomPath+"/guest/search?q="+word+"&limit=20", nil, 200, "")
	return data, decodeInto[jamSearchResult](t, data)
}

func TestGuestSearchQueuePlaybackParity(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "jam-parity-other")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")

	// --- search validation ---
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q=a", nil, 400, "invalid_request")
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q="+strings.Repeat("x", 81), nil, 400, "invalid_request")
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q=glass&limit=0", nil, 400, "invalid_request")
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q=glass&limit=abc", nil, 400, "invalid_request")
	e.expect(actor{}, http.MethodGet, roomPath+"/guest/search?q=glass", nil, 401, "guest_session_expired")
	e.expect(host, http.MethodGet, roomPath+"/guest/search?q=glass", nil, 401, "guest_session_expired")

	// --- search results are opaque ---
	word := jamSearchWord(t, e, host, 0)
	raw, results := jamGuestSearch(t, e, guest, roomPath, word)
	if len(results.Items) == 0 {
		t.Fatalf("search for %q returned no items", word)
	}
	for index, item := range results.Items {
		if !strings.HasPrefix(item.Token, guestSearchTokenPrefix) || item.Title == "" {
			t.Fatalf("search item %d = %+v", index, item)
		}
		var obj map[string]json.RawMessage
		var page struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(raw, &page)
		_ = json.Unmarshal(page.Items[index], &obj)
		if got := jsonKeys(t, page.Items[index]); !slicesEqualStrings(got, []string{"album", "artist", "durationMs", "title", "token"}) {
			t.Fatalf("search item keys = %v", got)
		}
	}
	// No app track id, upstream id, or id field of any kind reaches a guest.
	needles := []string{"jf-", `"trackId"`, `"track_id"`, `"albumId"`, `"artistId"`, host.member.RawToken}
	for index := 0; index < 4; index++ {
		needles = append(needles, e.trackID(host, index))
	}
	mustNotContain(t, "guest search", raw, needles...)
	// limit is clamped at 20, never an error.
	_, clamped := jamGuestSearch(t, e, guest, roomPath, word)
	if len(clamped.Items) > guestSearchMaxLimit {
		t.Fatalf("limit clamp gave %d items", len(clamped.Items))
	}
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q="+word+"&limit=100", nil, 200, "")

	token := results.Items[0].Token

	// --- queue add: CSRF and Origin first ---
	view := e.guestView(guest, roomPath)
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision,
	}, 403, "forbidden", withNoCSRF)
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision,
	}, 403, "forbidden", withOrigin("https://evil.test"))

	// Unknown and foreign tokens are the generic 404.
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": "gt_nope", "revision": view.Revision,
	}, 404, "not_found")
	otherCreated, otherPath := e.createGuestRoom(host, nil)
	guest2, _ := e.join(otherPath, otherCreated.GuestInvite, "Pat")
	_, foreign := jamGuestSearch(t, e, guest2, otherPath, jamSearchWord(t, e, host, 1))
	if len(foreign.Items) > 0 {
		e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
			"token": foreign.Items[0].Token, "revision": view.Revision,
		}, 404, "not_found")
	}

	// Stale revision is a conflict before anything is queued.
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision - 1,
	}, 409, "conflict")

	// A good add returns the guest snapshot with the captured strings.
	view = e.guestView(guest, roomPath)
	snapshot := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision,
	}, 200, ""))
	if len(snapshot.Entries) != 1 || snapshot.Entries[0].Title != results.Items[0].Title {
		t.Fatalf("guest queue add entries = %+v after %+v", snapshot.Entries, results.Items[0])
	}
	hostView := e.hostView(host, roomPath)
	if len(hostView.Entries) != 1 || hostView.Entries[0].AddedBy == nil || *hostView.Entries[0].AddedBy != joined.Guest.MemberID ||
		hostView.Entries[0].AddedByName != "Sam" {
		t.Fatalf("host view of guest add = %+v", hostView.Entries)
	}
	guestEntry := hostView.Entries[0].ID
	// The adder's name is shown, and only the adder sees the entry as theirs
	// (so they can remove it again after a reload).
	if snapshot.Entries[0].AddedByName != "Sam" || !snapshot.Entries[0].Mine {
		t.Fatalf("adder's own view = %+v", snapshot.Entries[0])
	}
	otherGuest, _ := e.join(roomPath, created.GuestInvite, "Kim")
	if seen := e.guestView(otherGuest, roomPath).Entries; len(seen) != 1 || seen[0].Mine || seen[0].AddedByName != "Sam" {
		t.Fatalf("another guest's view = %+v", seen)
	}

	// The duplicate rule applies to guests exactly as to members.
	view = e.guestView(guest, roomPath)
	data := e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision,
	}, 409, "already_queued")
	if !strings.Contains(string(data), `"field":"token"`) {
		t.Fatalf("duplicate guest add field = %s", data)
	}

	// membersCanAdd=false blocks guests too (and the host can still add).
	hostRoom := e.hostView(host, roomPath)
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": hostRoom.Revision, "membersCanAdd": false,
	}, 200, "")
	view = e.guestView(guest, roomPath)
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": token, "revision": view.Revision,
	}, 403, "forbidden")
	e.expect(host, http.MethodPut, roomPath+"/settings", map[string]any{
		"revision": e.hostView(host, roomPath).Revision, "membersCanAdd": true,
	}, 200, "")

	// --- queue delete: own only, never the current entry ---
	hostRoom = e.hostView(host, roomPath)
	hostEntryRoom := e.addTrack(host, roomPath, hostRoom, e.trackID(host, 3))
	view = e.guestView(guest, roomPath)
	e.expect(guest, http.MethodDelete, roomPath+"/guest/queue/"+hostEntryRoom.Entries[1].ID, map[string]any{
		"revision": view.Revision,
	}, 403, "forbidden")
	e.expect(guest, http.MethodDelete, roomPath+"/guest/queue/entry_nope", map[string]any{
		"revision": view.Revision,
	}, 404, "not_found")
	deleted := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodDelete, roomPath+"/guest/queue/"+guestEntry, map[string]any{
		"revision": view.Revision,
	}, 200, ""))
	if len(deleted.Entries) != 1 || deleted.Entries[0].ID == guestEntry {
		t.Fatalf("guest delete own = %+v", deleted.Entries)
	}

	// --- playback parity ---
	e.addTrack(host, roomPath, e.hostView(host, roomPath), e.trackID(host, 4))
	entries := jamEntryIDs(e.hostView(host, roomPath).Entries)
	guestView := e.guestView(guest, roomPath)
	played := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 100, "revision": guestView.Revision,
	}, 200, ""))
	if played.Playback.EntryID == nil || *played.Playback.EntryID != entries[0] || !played.Playback.Playing {
		t.Fatalf("guest play = %+v", played.Playback)
	}
	pausedByGuest := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": false, "positionMs": 2_000, "revision": played.Revision,
	}, 200, ""))
	// The guest's own current entry cannot be deleted by the guest.
	e.expect(guest, http.MethodDelete, roomPath+"/guest/queue/"+entries[0], map[string]any{
		"revision": pausedByGuest.Revision,
	}, 403, "forbidden")
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": pausedByGuest.Revision - 1,
	}, 409, "conflict")
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": "entry_nope", "playing": true, "positionMs": 0, "revision": pausedByGuest.Revision,
	}, 404, "not_found")
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": nil, "playing": true, "positionMs": 0, "revision": pausedByGuest.Revision,
	}, 400, "invalid_range")
	// Ended on the current entry advances; on any other entry it conflicts.
	advanced := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "ended": true, "revision": pausedByGuest.Revision,
	}, 200, ""))
	if advanced.Playback.EntryID == nil || *advanced.Playback.EntryID != entries[1] {
		t.Fatalf("guest ended advance = %+v", advanced.Playback)
	}
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "ended": true, "revision": advanced.Revision,
	}, 409, "conflict")
	// CSRF and Origin apply to playback too.
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[1], "playing": false, "positionMs": 0, "revision": advanced.Revision,
	}, 403, "forbidden", withNoCSRF)
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entries[1], "playing": false, "positionMs": 0, "revision": advanced.Revision,
	}, 403, "forbidden", withOrigin("https://evil.test"))
}

func slicesEqualStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}

func TestGuestSearchRateLimit(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	for attempt := 0; attempt < guestSearchPerSessionMinute; attempt++ {
		e.expect(guest, http.MethodGet, roomPath+"/guest/search?q=glass", nil, 200, "")
	}
	resp, data := e.do(guest, http.MethodGet, roomPath+"/guest/search?q=glass", nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" ||
		!strings.Contains(string(data), `"code":"rate_limited"`) {
		t.Fatalf("search over limit = %d retry=%q: %s", resp.StatusCode, resp.Header.Get("Retry-After"), data)
	}
}

func TestGuestWriteRateLimitBanAndExpiry(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	created, roomPath := e.createGuestRoom(host, nil)
	guest, joined := e.join(roomPath, created.GuestInvite, "Sam")
	room := e.hostView(host, roomPath)
	room = e.addTrack(host, roomPath, room, e.trackID(host, 0))
	entryID := room.Entries[0].ID
	setJamEntryDurations(e, created.Room.ID, time.Hour.Milliseconds())

	// Guest playback writes are bounded per session. Revisions are tracked
	// from each response so the read budget is not spent on views.
	revision := e.guestView(guest, roomPath).Revision
	for attempt := 0; attempt < guestWritePerSessionMinute; attempt++ {
		snapshot := decodeInto[guestSnapshot](t, e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
			"entryId": entryID, "playing": attempt%2 == 0, "positionMs": 0, "revision": revision,
		}, 200, ""))
		revision = snapshot.Revision
	}
	resp, data := e.do(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 0, "revision": revision,
	})
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("guest write over limit = %d: %s", resp.StatusCode, data)
	}

	// A banned guest is refused everywhere with guest_removed.
	e.expect(host, http.MethodDelete, roomPath+"/members/"+joined.Guest.MemberID, map[string]any{}, 204, "")
	e.expect(guest, http.MethodGet, roomPath+"/guest/search?q=glass", nil, 401, "guest_removed")
	e.expect(guest, http.MethodPost, roomPath+"/guest/queue", map[string]any{
		"token": "gt_nope", "revision": 1,
	}, 401, "guest_removed")
	e.expect(guest, http.MethodPut, roomPath+"/guest/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 0, "revision": 1,
	}, 401, "guest_removed")

	// An idle-expired guest session answers the generic expired 401. End the
	// first room first: one account hosts at most two live rooms.
	e.expect(host, http.MethodDelete, roomPath, nil, 204, "")
	created2, roomPath2 := e.createGuestRoom(host, nil)
	e2guest, _ := e.join(roomPath2, created2.GuestInvite, "Ida")
	e.clock.Advance(guestIdleTTL + time.Second)
	e.expect(e2guest, http.MethodGet, roomPath2+"/guest/search?q=glass", nil, 401, "guest_session_expired")
	e.expect(e2guest, http.MethodPost, roomPath2+"/guest/queue", map[string]any{
		"token": "gt_nope", "revision": 1,
	}, 401, "guest_session_expired")
}

func TestJamConcurrentWriters(t *testing.T) {
	e := newGuestEnv(t, guestEnvOptions{})
	host := e.host()
	other := e.member("Demo B", "fixture-usr-b", "jam-race-other")
	created, roomPath := e.createGuestRoom(host, nil)
	e.expect(other, http.MethodPost, roomPath+"/join", map[string]string{"invite": created.Invite}, 200, "")
	guest, _ := e.join(roomPath, created.GuestInvite, "Sam")
	room := e.hostView(host, roomPath)
	for index := 0; index < 3; index++ {
		room = e.addTrack(host, roomPath, room, e.trackID(host, index))
	}
	setJamEntryDurations(e, created.Room.ID, 1_000, 1_000, 1_000)
	entries := jamEntryIDs(room.Entries)
	room = decodeInto[partySnapshot](t, e.expect(host, http.MethodPut, roomPath+"/playback", map[string]any{
		"entryId": entries[0], "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, ""))
	_ = room

	// Workers use e.do (never the Fatalf helpers) and tolerate conflicts:
	// last writer wins by revision, and the race detector judges the rest.
	readRevision := func(who actor, path string) uint64 {
		resp, data := e.do(who, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK {
			return 0
		}
		var body struct {
			Revision uint64 `json:"revision"`
		}
		_ = json.Unmarshal(data, &body)
		return body.Revision
	}
	var wg sync.WaitGroup
	for worker := 0; worker < 6; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			actor := host
			path := roomPath + "/playback"
			readPath := roomPath
			switch worker % 3 {
			case 1:
				actor = other
			case 2:
				actor = guest
				path = roomPath + "/guest/playback"
				readPath = roomPath + "/guest"
			}
			for attempt := 0; attempt < 8; attempt++ {
				revision := readRevision(actor, readPath)
				if revision == 0 {
					continue
				}
				_, _ = e.do(actor, http.MethodPut, path, map[string]any{
					"entryId": entries[attempt%len(entries)], "playing": attempt%2 == 0,
					"positionMs": 0, "revision": revision,
				})
				if attempt%4 == 3 {
					e.clock.Advance(2 * time.Second)
					fireJamAdvance(e, created.Room.ID)
				}
			}
		}(worker)
	}
	wg.Wait()
	// The room is still coherent: a snapshot renders and the revision moved.
	view := e.hostView(host, roomPath)
	if view.Revision == 0 || len(view.Entries) != 3 {
		t.Fatalf("room after concurrent writers = %+v", view)
	}
	if view.Playback.EntryID != nil && !strings.HasPrefix(*view.Playback.EntryID, "entry_") {
		t.Fatalf("playback entry after race = %+v", view.Playback)
	}
}
