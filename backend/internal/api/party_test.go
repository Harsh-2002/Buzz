package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

const partyRoomsPath = "/api/v1/party/rooms"

type partyMemberDTO struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   bool   `json:"host"`
	Online bool   `json:"online"`
}

type partySnapshot struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Revision uint64           `json:"revision"`
	Host     bool             `json:"host"`
	You      string           `json:"you"`
	Members  []partyMemberDTO `json:"members"`
	Settings struct {
		MembersCanAdd     bool `json:"membersCanAdd"`
		MembersCanControl bool `json:"membersCanControl"`
	} `json:"settings"`
	Context *partyContextDTO `json:"context"`
	Limits  struct {
		Members int `json:"members"`
		Entries int `json:"entries"`
	} `json:"limits"`
	Entries []struct {
		ID          string  `json:"id"`
		AddedBy     *string `json:"addedBy"`
		AddedByName string  `json:"addedByName"`
		Track       *struct {
			ID       string `json:"id"`
			Favorite bool   `json:"favorite"`
		} `json:"track"`
	} `json:"entries"`
	Playback struct {
		EntryID    *string   `json:"entryId"`
		Playing    bool      `json:"playing"`
		PositionMs int64     `json:"positionMs"`
		AnchoredAt time.Time `json:"anchoredAt"`
		ServerTime time.Time `json:"serverTime"`
	} `json:"playback"`
}

type partyContextDTO struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Href  string `json:"href"`
}

type partyCreated struct {
	Room   partySnapshot `json:"room"`
	Invite string        `json:"invite"`
}

func partyRequest[T any](h *harness, method, path string, body any, status int, code string) T {
	h.t.Helper()
	resp, data := h.do(method, path, h.csrf, body)
	var result T
	if resp.StatusCode != status {
		h.t.Fatalf("%s %s: status %d, want %d (%s)", method, path, resp.StatusCode, status, data)
	}
	if code != "" {
		if got := errorCode(h.t, data); got != code {
			h.t.Fatalf("%s %s: code %q, want %q", method, path, got, code)
		}
	} else if status != http.StatusNoContent {
		if err := json.Unmarshal(data, &result); err != nil {
			h.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return result
}

func otherPartyBrowser(h *harness) *harness {
	h.t.Helper()
	browser := *h
	client := *h.client
	client.Jar, _ = cookiejar.New(nil)
	browser.client = &client
	browser.csrf = ""
	return &browser
}

func partyMemberByID(snapshot partySnapshot, id string) *partyMemberDTO {
	for index := range snapshot.Members {
		if snapshot.Members[index].ID == id {
			return &snapshot.Members[index]
		}
	}
	return nil
}

func partyEntryID(snapshot partySnapshot, index int) string {
	return snapshot.Entries[index].ID
}

func createPartyRoom(t *testing.T, host *harness) (partySnapshot, string, string) {
	t.Helper()
	created := partyRequest[partyCreated](host, "POST", partyRoomsPath, nil, 201, "")
	return created.Room, partyRoomsPath + "/" + created.Room.ID, created.Invite
}

func joinPartyRoom(t *testing.T, h *harness, path, invite string) partySnapshot {
	t.Helper()
	return partyRequest[partySnapshot](h, "POST", path+"/join", map[string]string{"invite": invite}, 200, "")
}

func addPartyTrack(t *testing.T, h *harness, path string, room partySnapshot, trackID string) partySnapshot {
	t.Helper()
	return partyRequest[partySnapshot](h, "POST", path+"/queue", map[string]any{
		"trackId": trackID, "revision": room.Revision,
	}, 200, "")
}

func TestPartyCreateJoinSnapshotAndVisibility(t *testing.T) {
	host := newHarness(t)
	anonymous := otherPartyBrowser(host)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	sameAccount := otherPartyBrowser(host)
	sameAccount.login("Demo A", "fixture-usr-a", "party-same-user")

	partyRequest[any](anonymous, "POST", partyRoomsPath, nil, 401, "unauthenticated")
	resp, data := host.do("POST", partyRoomsPath, "", nil)
	if resp.StatusCode != 403 || errorCode(t, data) != "forbidden" {
		t.Fatalf("create without CSRF = %d: %s", resp.StatusCode, data)
	}
	room, path, invite := createPartyRoom(t, host)
	if invite == "" || room.ID == "" || room.Revision == 0 || !room.Host || room.You == "" ||
		room.Name != "Demo A's room" || len(room.Members) != 1 ||
		room.Members[0].Name != "Demo A" || !room.Members[0].Host || room.Members[0].Online ||
		!room.Settings.MembersCanAdd || !room.Settings.MembersCanControl || room.Limits.Members != 8 || room.Limits.Entries != 500 ||
		room.Context != nil || room.Entries == nil || len(room.Entries) != 0 || room.Playback.EntryID != nil || room.Playback.Playing ||
		room.Playback.PositionMs != 0 || room.Playback.AnchoredAt.IsZero() || room.Playback.ServerTime.Before(room.Playback.AnchoredAt) {
		t.Fatalf("create did not return the contract snapshot: %+v", room)
	}
	hostMemberID := room.You

	named := partyRequest[partyCreated](host, "POST", partyRoomsPath, map[string]any{"name": "  Road trip  "}, 201, "")
	if named.Room.Name != "Road trip" || named.Room.Host != true {
		t.Fatalf("named create = %+v", named.Room)
	}
	for _, name := range []string{"", "   ", strings.Repeat("x", 41), "line\nbreak", "tab\tname"} {
		partyRequest[any](host, "POST", partyRoomsPath, map[string]any{"name": name}, 400, "invalid_request")
	}
	partyRequest[any](host, "DELETE", partyRoomsPath+"/"+named.Room.ID, nil, 204, "")
	partyRequest[partyCreated](host, "POST", partyRoomsPath, map[string]any{"name": nil}, 201, "")

	partyRequest[any](anonymous, "GET", path, nil, 401, "unauthenticated")
	partyRequest[any](member, "GET", path, nil, 404, "not_found")
	partyRequest[any](sameAccount, "GET", path, nil, 404, "not_found")
	partyRequest[any](member, "GET", path+"/events", nil, 404, "not_found")
	partyRequest[any](member, "POST", path+"/join?invite="+invite, map[string]string{}, 404, "not_found")
	partyRequest[any](member, "POST", path+"/join", map[string]string{"invite": "invalid"}, 404, "not_found")

	joined := joinPartyRoom(t, member, path, invite)
	retry := joinPartyRoom(t, member, path, invite)
	if joined.Host || joined.Revision <= room.Revision || len(joined.Members) != 2 ||
		joined.Members[0].ID != hostMemberID || !joined.Members[0].Host ||
		joined.Members[1].Name != "Demo B" || joined.Members[1].Host ||
		retry.Revision != joined.Revision || retry.You != joined.You {
		t.Fatalf("join snapshot = %+v, retry = %+v", joined, retry)
	}
	memberID := joined.You
	if resp, _ := member.do("GET", path, "", nil); resp.StatusCode != 200 {
		t.Fatalf("member GET after join = %d", resp.StatusCode)
	}
	third := joinPartyRoom(t, sameAccount, path, invite)
	if third.Host || len(third.Members) != 3 || third.Members[2].Name != "Demo A" {
		t.Fatalf("same account session inherited host: %+v", third)
	}
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if room.Revision != third.Revision || len(room.Members) != 3 {
		t.Fatalf("host view after joins = %+v", room)
	}
	resp, data = member.do("GET", path, "", nil)
	if resp.StatusCode != 200 || strings.Contains(string(data), invite) {
		t.Fatalf("snapshot leaked the invite or failed: %d", resp.StatusCode)
	}
	var redacted partySnapshot
	if err := json.Unmarshal(data, &redacted); err != nil || redacted.You != memberID || redacted.Host {
		t.Fatalf("member snapshot identity = %+v", redacted)
	}
	partyRequest[any](member, "DELETE", path, nil, 403, "forbidden")
	partyRequest[any](host, "DELETE", path, nil, 204, "")
	partyRequest[any](member, "GET", path, nil, 404, "not_found")
	partyRequest[any](member, "POST", path+"/join", map[string]string{"invite": invite}, 404, "not_found")
}

func TestPartyEventPresenceAndRevision(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)
	if room.Members[0].Online || room.Members[1].Online {
		t.Fatal("members were online before opening streams")
	}

	hostStream := openPartyStream(t, host, path)
	hostStream.waitRevision(t, room.Revision+1)
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if room.Revision != hostStream.lastRevision || !room.Members[0].Online || room.Members[1].Online {
		t.Fatalf("host presence = %+v (revision %d)", room.Members, room.Revision)
	}
	first := openPartyStream(t, member, path)
	first.waitRevision(t, room.Revision)
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if !room.Members[1].Online || room.Revision != first.lastRevision || room.Revision != hostStream.lastRevision+1 {
		t.Fatalf("member presence did not bump exactly once: %+v", room)
	}
	hostStream.waitRevision(t, room.Revision)
	memberStreams := []*partyStreamClient{first}
	for range partyEventStreamsPerMember - 1 {
		stream := openPartyStream(t, member, path)
		stream.waitRevision(t, room.Revision)
		memberStreams = append(memberStreams, stream)
	}
	partyRequest[any](member, "GET", path+"/events", nil, 503, "unavailable")

	for _, stream := range memberStreams {
		stream.cancel()
	}
	var offline uint64
	eventuallyParty(t, 2*time.Second, func() bool {
		view := partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
		if view.Revision > room.Revision && !view.Members[1].Online && view.Members[0].Online {
			offline = view.Revision
			return true
		}
		return false
	})
	hostStream.waitRevision(t, offline)

	partyRequest[any](host, "DELETE", path, nil, 204, "")
	hostStream.waitClosed(t)

	logout := otherPartyBrowser(host)
	logout.login("Demo B", "fixture-usr-b", "party-logout")
	logoutRoom, logoutPath, _ := createPartyRoom(t, logout)
	stream := openPartyStream(t, logout, logoutPath)
	stream.waitRevision(t, logoutRoom.Revision+1)
	partyRequest[any](logout, "POST", "/api/v1/auth/logout", nil, 204, "")
	stream.waitClosed(t)
	partyRequest[any](member, "GET", logoutPath, nil, 404, "not_found")

	other := otherPartyBrowser(host)
	other.login("Demo A", "fixture-usr-a", "party-shutdown")
	shutdownRoom, shutdownPath, _ := createPartyRoom(t, other)
	shutdown := openPartyStream(t, other, shutdownPath)
	shutdown.waitRevision(t, shutdownRoom.Revision+1)
	host.app.StopPartyRooms()
	shutdown.waitClosed(t)
	partyRequest[any](other, "POST", partyRoomsPath, nil, 503, "unavailable")
}

func TestPartySettingsNameAndMemberQueue(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)
	base := room.Revision

	partyRequest[any](member, "PUT", path+"/settings", map[string]any{"revision": room.Revision, "name": "Nope"}, 403, "forbidden")
	partyRequest[any](host, "PUT", path+"/settings", map[string]any{"name": "No revision"}, 400, "invalid_request")
	partyRequest[any](host, "PUT", path+"/settings", map[string]any{"revision": room.Revision}, 400, "invalid_request")
	for _, name := range []string{"", "   ", strings.Repeat("x", 41), "line\nbreak", "tab\tname"} {
		partyRequest[any](host, "PUT", path+"/settings", map[string]any{"revision": room.Revision, "name": name}, 400, "invalid_request")
	}
	room = partyRequest[partySnapshot](host, "PUT", path+"/settings", map[string]any{
		"revision": room.Revision, "name": "  Road trip  ",
	}, 200, "")
	if room.Name != "Road trip" || room.Revision != base+1 {
		t.Fatalf("rename = %+v", room)
	}
	if view := partyRequest[partySnapshot](member, "GET", path, nil, 200, ""); view.Name != "Road trip" {
		t.Fatalf("member name = %q", view.Name)
	}

	room = partyRequest[partySnapshot](host, "PUT", path+"/settings", map[string]any{
		"revision": room.Revision, "membersCanAdd": false,
	}, 200, "")
	if room.Settings.MembersCanAdd {
		t.Fatal("membersCanAdd was not disabled")
	}
	resp, data := member.do("POST", path+"/queue", member.csrf, map[string]any{"trackId": "trk-101", "revision": room.Revision})
	if resp.StatusCode != http.StatusForbidden || errorCode(t, data) != "forbidden" {
		t.Fatalf("member queue while disabled = %d: %s", resp.StatusCode, data)
	}
	if !strings.Contains(string(data), "turned off") {
		t.Fatalf("member queue message is not about the setting: %s", data)
	}
	room = addPartyTrack(t, host, path, room, "trk-121")
	if room.Entries[0].AddedByName != "Demo A" || room.Entries[0].AddedBy == nil || *room.Entries[0].AddedBy != room.You {
		t.Fatalf("host attribution = %+v", room.Entries[0])
	}
	room = partyRequest[partySnapshot](host, "PUT", path+"/settings", map[string]any{
		"revision": room.Revision, "membersCanAdd": true,
	}, 200, "")
	room = addPartyTrack(t, member, path, room, "trk-122")
	if len(room.Entries) != 2 || room.Entries[1].AddedByName != "Demo B" {
		t.Fatalf("member add after enabling = %+v", room.Entries)
	}
	partyRequest[any](host, "PUT", path+"/settings", map[string]any{"revision": base, "name": "Stale"}, 409, "conflict")
}

func TestPartyInviteRotation(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	outsider := otherPartyBrowser(host)
	outsider.login("Demo B", "fixture-usr-b", "party-outsider")
	room, path, firstInvite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, firstInvite)

	partyRequest[any](member, "POST", path+"/invite", nil, 403, "forbidden")
	var rotated struct {
		Invite string `json:"invite"`
	}
	resp, data := host.do("POST", path+"/invite", host.csrf, nil)
	if resp.StatusCode != 200 || json.Unmarshal(data, &rotated) != nil ||
		rotated.Invite == "" || rotated.Invite == firstInvite {
		t.Fatalf("rotate invite = %d: %s", resp.StatusCode, data)
	}
	if view := partyRequest[partySnapshot](member, "GET", path, nil, 200, ""); view.Revision != room.Revision+1 {
		t.Fatal("rotating the invite did not bump the room revision")
	}
	partyRequest[any](outsider, "POST", path+"/join", map[string]string{"invite": firstInvite}, 404, "not_found")
	outsiderRoom := joinPartyRoom(t, outsider, path, rotated.Invite)
	if len(outsiderRoom.Members) != 3 {
		t.Fatalf("new invite admitted %d members", len(outsiderRoom.Members))
	}
	retry := joinPartyRoom(t, member, path, firstInvite)
	if retry.You != room.You {
		t.Fatal("existing member lost their seat with the old invite")
	}
	partyRequest[any](host, "POST", path+"/invite", map[string]any{"revision": room.Revision - 1}, 409, "conflict")
}

// fillPartyQueue grows the queue to n entries. A song may be queued again once
// it is behind the room's position, so each round moves the position to the
// newest entry and re-adds the other songs.
func fillPartyQueue(t *testing.T, h *harness, path string, room partySnapshot, n int) partySnapshot {
	t.Helper()
	for _, track := range []string{"trk-101", "trk-121", "trk-122", "trk-123"} {
		if len(room.Entries) >= n {
			return room
		}
		room = addPartyTrack(t, h, path, room, track)
	}
	for len(room.Entries) < n {
		last := room.Entries[len(room.Entries)-1]
		room = partyRequest[partySnapshot](h, "PUT", path+"/playback", map[string]any{
			"entryId": last.ID, "playing": false, "positionMs": 0, "revision": room.Revision,
		}, 200, "")
		// Distinct songs other than the current one; those are all behind it.
		var behind []string
		seen := map[string]bool{last.Track.ID: true}
		for _, entry := range room.Entries[:len(room.Entries)-1] {
			if !seen[entry.Track.ID] {
				seen[entry.Track.ID] = true
				behind = append(behind, entry.Track.ID)
			}
		}
		for _, trackID := range behind {
			if len(room.Entries) >= n {
				break
			}
			room = addPartyTrack(t, h, path, room, trackID)
		}
	}
	return room
}

func TestPartyQueueRefusesASongAlreadyWaiting(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)

	room = addPartyTrack(t, host, path, room, "trk-101")
	// The same song again, by the host or by a member, is one queue entry.
	partyRequest[any](host, "POST", path+"/queue", map[string]any{"trackId": "trk-101", "revision": room.Revision}, 409, "already_queued")
	partyRequest[any](member, "POST", path+"/queue", map[string]any{"trackId": "trk-101", "revision": room.Revision}, 409, "already_queued")
	view := partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if len(view.Entries) != 1 {
		t.Fatalf("entries after duplicate adds = %d", len(view.Entries))
	}

	// Another song is fine; then the first becomes the current one and is still refused.
	room = addPartyTrack(t, member, path, view, "trk-122")
	first := partyEntryID(room, 0)
	room = partyRequest[partySnapshot](host, "PUT", path+"/playback", map[string]any{
		"entryId": first, "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, "")
	partyRequest[any](host, "POST", path+"/queue", map[string]any{"trackId": "trk-101", "revision": room.Revision}, 409, "already_queued")

	// Once the room has moved past it, the song can be queued again.
	second := partyEntryID(room, 1)
	room = partyRequest[partySnapshot](host, "PUT", path+"/playback", map[string]any{
		"entryId": second, "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 200, "")
	room = addPartyTrack(t, host, path, room, "trk-101")
	if len(room.Entries) != 3 {
		t.Fatalf("entries after re-adding a played song = %d", len(room.Entries))
	}
}

func TestPartyQueueDeleteAndPosition(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)
	memberID := room.Members[1].ID

	room = addPartyTrack(t, host, path, room, "trk-101")
	hostEntry := partyEntryID(room, 0)
	room = addPartyTrack(t, member, path, room, "trk-122")
	memberEntry := partyEntryID(room, 1)
	if room.Entries[1].AddedBy == nil || *room.Entries[1].AddedBy != memberID {
		t.Fatalf("member attribution = %+v", room.Entries[1])
	}
	partyRequest[any](member, "DELETE", path+"/queue/"+hostEntry, map[string]any{"revision": room.Revision}, 403, "forbidden")
	partyRequest[any](member, "DELETE", path+"/queue/missing", map[string]any{"revision": room.Revision}, 404, "not_found")
	partyRequest[any](member, "DELETE", path+"/queue/"+memberEntry, map[string]any{"revision": room.Revision - 1}, 409, "conflict")
	room = partyRequest[partySnapshot](member, "DELETE", path+"/queue/"+memberEntry, map[string]any{"revision": room.Revision}, 200, "")
	if len(room.Entries) != 1 || room.Entries[0].ID != hostEntry {
		t.Fatalf("own entry delete = %+v", room.Entries)
	}
	room = addPartyTrack(t, member, path, room, "trk-122")
	memberEntry = partyEntryID(room, 1)

	command := map[string]any{"entryId": memberEntry, "playing": true, "positionMs": 321, "revision": room.Revision}
	room = partyRequest[partySnapshot](host, "PUT", path+"/playback", command, 200, "")
	partyRequest[any](member, "DELETE", path+"/queue/"+memberEntry, map[string]any{"revision": room.Revision}, 403, "forbidden")
	room = partyRequest[partySnapshot](host, "DELETE", path+"/queue/"+memberEntry, map[string]any{"revision": room.Revision}, 200, "")
	if room.Playback.EntryID != nil || room.Playback.Playing || room.Playback.PositionMs != 0 {
		t.Fatalf("removing the current entry = %+v", room.Playback)
	}
	room = partyRequest[partySnapshot](host, "DELETE", path+"/queue/"+hostEntry, map[string]any{"revision": room.Revision}, 200, "")
	if len(room.Entries) != 0 {
		t.Fatalf("queue after deletes = %+v", room.Entries)
	}

	for _, track := range []string{"trk-101", "trk-121", "trk-122"} {
		room = addPartyTrack(t, host, path, room, track)
	}
	before := []string{room.Entries[0].ID, room.Entries[1].ID, room.Entries[2].ID}
	partyRequest[any](member, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{"revision": room.Revision, "index": 2}, 403, "forbidden")
	partyRequest[any](host, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{"revision": room.Revision, "index": 3}, 400, "invalid_range")
	partyRequest[any](host, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{"revision": room.Revision, "index": -1}, 400, "invalid_range")
	partyRequest[any](host, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{"revision": room.Revision}, 400, "invalid_request")
	partyRequest[any](host, "PUT", path+"/queue/missing/position", map[string]any{"revision": room.Revision, "index": 0}, 404, "not_found")
	room = partyRequest[partySnapshot](host, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{
		"revision": room.Revision, "index": 2,
	}, 200, "")
	order := []string{room.Entries[0].ID, room.Entries[1].ID, room.Entries[2].ID}
	if !slices.Equal(order, []string{before[1], before[2], before[0]}) {
		t.Fatalf("move order = %v, want %v", order, []string{before[1], before[2], before[0]})
	}
	partyRequest[any](host, "PUT", path+"/queue/"+before[0]+"/position", map[string]any{"revision": room.Revision - 1, "index": 0}, 409, "conflict")

	room = addPartyTrack(t, host, path, room, "trk-123")
	partyRequest[any](member, "DELETE", path+"/queue/"+partyEntryID(room, 3), map[string]any{"revision": room.Revision}, 403, "forbidden")
}

func TestPartyMembersLeaveRemoveAndHostExit(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	hostID := room.You
	room = joinPartyRoom(t, member, path, invite)
	memberID := room.Members[1].ID

	partyRequest[any](member, "DELETE", path+"/members/"+hostID, map[string]any{"revision": room.Revision}, 403, "forbidden")
	partyRequest[any](host, "DELETE", path+"/members/"+hostID, map[string]any{"revision": room.Revision}, 400, "invalid_request")
	partyRequest[any](host, "DELETE", path+"/members/mem_missing", map[string]any{"revision": room.Revision}, 404, "not_found")

	// A member leaves of their own accord: not a ban, entries stay attributed
	// by name, and the same account may join again from a new session.
	view := partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	entry := addPartyTrack(t, member, path, view, "trk-122")
	if len(entry.Entries) != 1 || entry.Entries[0].AddedByName != "Demo B" {
		t.Fatalf("member entry = %+v", entry.Entries)
	}
	partyRequest[any](member, "DELETE", path+"/members/me", map[string]any{"revision": entry.Revision}, 204, "")
	view = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if partyMemberByID(view, memberID) != nil || len(view.Members) != 1 ||
		view.Entries[0].AddedBy != nil || view.Entries[0].AddedByName != "Demo B" {
		t.Fatalf("member leave = %+v / %+v", view.Members, view.Entries)
	}
	partyRequest[any](member, "GET", path, nil, 404, "not_found")
	member = otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member-rejoin")
	rejoined := joinPartyRoom(t, member, path, invite)
	if len(rejoined.Members) != 2 {
		t.Fatalf("voluntary leave refused rejoin: %+v", rejoined.Members)
	}

	// The host removes and bars a member. The bar is on the Jellyfin account,
	// so neither the old session nor a fresh sign-in of the same account gets
	// back in, and every stream of that account closes.
	stream := openPartyStream(t, member, path)
	view = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	stream.waitRevision(t, view.Revision)
	removedID := rejoined.You
	partyRequest[any](host, "DELETE", path+"/members/"+removedID, map[string]any{"revision": view.Revision}, 204, "")
	stream.waitClosed(t)
	partyRequest[any](member, "GET", path, nil, 404, "not_found")
	partyRequest[any](member, "POST", path+"/join", map[string]string{"invite": invite}, 404, "not_found")
	fresh := otherPartyBrowser(host)
	fresh.login("Demo B", "fixture-usr-b", "party-member-fresh-login")
	partyRequest[any](fresh, "POST", path+"/join", map[string]string{"invite": invite}, 404, "not_found")
	partyRequest[partyCreated](member, "POST", partyRoomsPath, nil, 201, "")
	view = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if partyMemberByID(view, removedID) != nil || len(view.Members) != 1 {
		t.Fatalf("removed member still listed: %+v", view.Members)
	}
	// The host lifts the bar and the account may join again.
	joined := partyRequest[partyJoinedList](host, "GET", path+"/joined", nil, 200, "")
	var barredID string
	for _, person := range joined.Joined {
		if person.Removed {
			barredID = person.ID
		}
	}
	if barredID == "" {
		t.Fatalf("joined list has no removed person: %+v", joined)
	}
	partyRequest[any](host, "DELETE", path+"/joined/"+barredID+"/ban", nil, 204, "")
	if again := joinPartyRoom(t, fresh, path, invite); len(again.Members) != 2 {
		t.Fatalf("lifted ban refused rejoin: %+v", again.Members)
	}

	view = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	partyRequest[any](host, "DELETE", path+"/members/me", map[string]any{"revision": view.Revision}, 204, "")
	partyRequest[any](fresh, "GET", path, nil, 404, "not_found")
}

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

func TestPartyHostTransfer(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)
	memberID := room.You
	room = addPartyTrack(t, host, path, room, "trk-101")
	entryID := partyEntryID(room, 0)
	room = partyRequest[partySnapshot](host, "PUT", path+"/playback", map[string]any{
		"entryId": entryID, "playing": true, "positionMs": 4321, "revision": room.Revision,
	}, 200, "")
	anchor := room.Playback

	partyRequest[any](host, "PUT", path+"/playback", map[string]any{
		"entryId": entryID, "playing": false, "positionMs": 0, "revision": room.Revision - 1,
	}, 409, "conflict")
	partyRequest[any](member, "PUT", path+"/host", map[string]any{"revision": room.Revision, "memberId": room.You}, 403, "forbidden")
	partyRequest[any](host, "PUT", path+"/host", map[string]any{"revision": room.Revision, "memberId": "mem_missing"}, 404, "not_found")
	partyRequest[any](host, "PUT", path+"/host", map[string]any{"revision": room.Revision, "memberId": room.You}, 400, "invalid_request")
	room = partyRequest[partySnapshot](host, "PUT", path+"/host", map[string]any{"revision": room.Revision, "memberId": memberID}, 200, "")
	if room.Host || room.You == memberID || room.Playback.EntryID == nil || *room.Playback.EntryID != entryID ||
		!room.Playback.Playing || room.Playback.PositionMs != anchor.PositionMs || !room.Playback.AnchoredAt.Equal(anchor.AnchoredAt) {
		t.Fatalf("transfer snapshot = %+v", room)
	}
	memberView := partyRequest[partySnapshot](member, "GET", path, nil, 200, "")
	if !memberView.Host || memberView.You != memberID ||
		partyMemberByID(memberView, memberID) == nil || !partyMemberByID(memberView, memberID).Host ||
		partyMemberByID(memberView, room.You) == nil || partyMemberByID(memberView, room.You).Host {
		t.Fatalf("member host view = %+v", memberView)
	}
	// Jam: playback is no longer host-only, so the former host may still
	// pause the room; settings and host transfer stay host-only.
	paused := partyRequest[partySnapshot](host, "PUT", path+"/playback", map[string]any{
		"entryId": entryID, "playing": false, "positionMs": 0, "revision": memberView.Revision,
	}, 200, "")
	if paused.Playback.Playing || paused.Host {
		t.Fatalf("former host pause = %+v", paused)
	}
	memberView = partyRequest[partySnapshot](member, "GET", path, nil, 200, "")
	partyRequest[any](host, "PUT", path+"/settings", map[string]any{"revision": memberView.Revision, "name": "Old host"}, 403, "forbidden")
	memberView = partyRequest[partySnapshot](member, "PUT", path+"/playback", map[string]any{
		"entryId": entryID, "playing": false, "positionMs": 0, "revision": memberView.Revision,
	}, 200, "")
	partyRequest[any](host, "PUT", path+"/host", map[string]any{"revision": memberView.Revision, "memberId": room.You}, 403, "forbidden")
	partyRequest[any](member, "PUT", path+"/host", map[string]any{"revision": memberView.Revision - 1, "memberId": room.You}, 409, "conflict")
}

func TestPartyHostSessionRevokedEndsRoom(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	_, path, invite := createPartyRoom(t, host)
	joinPartyRoom(t, member, path, invite)
	host.revokeUpstream(t)
	partyRequest[any](host, "GET", path, nil, 401, "session_revoked")
	partyRequest[any](member, "GET", path, nil, 404, "not_found")
}

func TestPartyCaps(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	room, path, invite := createPartyRoom(t, host)
	browsers := []*harness{host}
	for index := 1; index < 8; index++ {
		browser := otherPartyBrowser(host)
		browser.login("Demo B", "fixture-usr-b", fmt.Sprintf("party-cap-%d", index))
		browsers = append(browsers, browser)
		room = joinPartyRoom(t, browser, path, invite)
	}
	if len(room.Members) != 8 {
		t.Fatalf("room members = %d", len(room.Members))
	}
	extra := otherPartyBrowser(host)
	extra.login("Demo B", "fixture-usr-b", "party-cap-extra")
	partyRequest[any](extra, "POST", path+"/join", map[string]string{"invite": invite}, 409, "conflict")
	if view := partyRequest[partySnapshot](host, "GET", path, nil, 200, ""); len(view.Members) != 8 {
		t.Fatalf("full room members = %d", len(view.Members))
	}

	// The queue cap is 500 entries; a full queue refuses another single add.
	seedIDs := make([]string, 500)
	for index := range seedIDs {
		seedIDs[index] = "trk-101"
	}
	room = partyRequest[partySnapshot](host, "POST", path+"/queue/batch", map[string]any{
		"mode": "replace", "trackIds": seedIDs, "revision": room.Revision,
		"currentIndex": 0, "playing": false, "positionMs": 0,
	}, 200, "")
	if len(room.Entries) != 500 {
		t.Fatalf("seeded queue = %d entries, want %d", len(room.Entries), 500)
	}
	partyRequest[any](host, "POST", path+"/queue/batch", map[string]any{
		"mode": "append", "trackIds": []string{"trk-101"}, "revision": room.Revision,
	}, 409, "conflict")
	partyRequest[any](host, "POST", path+"/queue", map[string]any{"trackId": "trk-101", "revision": room.Revision}, 409, "conflict")

	// A single account may host only a bounded number of live rooms; another
	// account has its own allowance.
	partyRequest[partyCreated](host, "POST", partyRoomsPath, nil, 201, "")
	partyRequest[any](host, "POST", partyRoomsPath, nil, 409, "conflict")
	otherHost := otherPartyBrowser(host)
	otherHost.login("Demo B", "fixture-usr-b", "party-other-host")
	partyRequest[partyCreated](otherHost, "POST", partyRoomsPath, nil, 201, "")
	partyRequest[partyCreated](otherHost, "POST", partyRoomsPath, nil, 201, "")
	partyRequest[any](otherHost, "POST", partyRoomsPath, nil, 409, "conflict")
	partyRequest[any](host, "DELETE", path, nil, 204, "")
	partyRequest[partyCreated](host, "POST", partyRoomsPath, nil, 201, "")
}

const maxPartyRooms = 16
const partyEventStreamsPerMember = 4

func TestPartyConcurrentEdits(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-host")
	room, path, _ := createPartyRoom(t, host)
	body := map[string]any{"trackId": "trk-101", "revision": room.Revision}
	var statuses [2]int
	var calls sync.WaitGroup
	for index := range statuses {
		calls.Go(func() {
			resp, _ := host.do("POST", path+"/queue", host.csrf, body)
			statuses[index] = resp.StatusCode
		})
	}
	calls.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{200, 409} {
		t.Fatalf("simultaneous queue writes returned %v", statuses)
	}
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if len(room.Entries) != 1 {
		t.Fatalf("concurrent write committed %d entries", len(room.Entries))
	}
	for _, track := range []string{"trk-121", "trk-122"} {
		room = addPartyTrack(t, host, path, room, track)
	}
	first := partyEntryID(room, 0)
	statuses = [2]int{}
	for index := range statuses {
		calls.Go(func() {
			resp, _ := host.do("PUT", path+"/queue/"+first+"/position", host.csrf, map[string]any{
				"revision": room.Revision, "index": 2,
			})
			statuses[index] = resp.StatusCode
		})
	}
	calls.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{200, 409} {
		t.Fatalf("simultaneous moves returned %v", statuses)
	}
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	statuses = [2]int{}
	for index := range statuses {
		calls.Go(func() {
			resp, _ := host.do("PUT", path+"/settings", host.csrf, map[string]any{
				"revision": room.Revision, "name": "Concurrent",
			})
			statuses[index] = resp.StatusCode
		})
	}
	calls.Wait()
	slices.Sort(statuses[:])
	if statuses != [2]int{200, 409} {
		t.Fatalf("simultaneous settings writes returned %v", statuses)
	}
	final := partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	if len(final.Entries) != 3 || final.Name != "Concurrent" {
		t.Fatalf("final room state = %+v", final)
	}
}

func TestPartyChecksLiveVisibilityAndRevokedEventSession(t *testing.T) {
	fixture := newHarness(t)
	var hidden, revoked atomic.Bool
	var liveChecks atomic.Int32
	// Each sign-in gets its own random upstream device ID, so the member is
	// recognised by the ID its session actually uses.
	var memberDevice atomic.Value
	memberDevice.Store("not-signed-in-yet")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Users/Me" && revoked.Load() &&
			strings.Contains(r.Header.Get("Authorization"), `DeviceId="`+memberDevice.Load().(string)+`"`) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		ids := r.URL.Query().Get("ids")
		if r.URL.Path != "/Items" || ids == "" || !hidden.Load() {
			fixture.app.FixtureHandler.ServeHTTP(w, r)
			return
		}
		if r.URL.Query().Get("parentId") == "jf-lib-music" && r.URL.Query().Get("recursive") == "true" {
			liveChecks.Add(1)
		}
		recorder := httptest.NewRecorder()
		fixture.app.FixtureHandler.ServeHTTP(recorder, r)
		var page jellyfin.ItemsPage
		if err := json.Unmarshal(recorder.Body.Bytes(), &page); err != nil || recorder.Code != 200 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		page.Items = slices.DeleteFunc(page.Items, func(item jellyfin.BaseItem) bool {
			return item.ID == "jf-track-101"
		})
		page.TotalRecordCount = len(page.Items)
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(upstream.Close)
	service, err := app.New(config.Config{
		DataDir: t.TempDir(), JellyfinURL: upstream.URL, PublicOrigin: testOrigin,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { service.Close() })
	server := httptest.NewTLSServer(service.Handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	host := &harness{t: t, app: service, server: server, client: client, origin: testOrigin}
	host.login("Demo A", "fixture-usr-a", "party-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "party-member")
	memberDevice.Store(member.currentSession(t).DeviceID)
	room, path, invite := createPartyRoom(t, host)
	room = joinPartyRoom(t, member, path, invite)
	track := catalog.TrackID(catalog.LibraryID("jf-lib-music"), "jf-track-101")
	room = partyRequest[partySnapshot](host, "POST", path+"/queue", map[string]any{"trackId": track, "revision": room.Revision}, 200, "")
	visible := partyRequest[partySnapshot](member, "GET", path, nil, 200, "")
	if visible.Entries[0].Track == nil {
		t.Fatal("fixture track was redacted before revocation")
	}
	hidden.Store(true)
	redacted := partyRequest[partySnapshot](member, "GET", path, nil, 200, "")
	if redacted.Revision != room.Revision || len(redacted.Entries) != 1 ||
		redacted.Entries[0].Track != nil || liveChecks.Load() == 0 {
		t.Fatalf("cached track survived live visibility denial: %+v", redacted)
	}
	partyRequest[any](host, "PUT", path+"/playback", map[string]any{
		"entryId": room.Entries[0].ID, "playing": true, "positionMs": 0, "revision": room.Revision,
	}, 404, "not_found")
	partyRequest[any](member, "POST", path+"/queue", map[string]any{"trackId": track, "revision": room.Revision}, 404, "not_found")

	stream := openPartyStream(t, member, path)
	room = partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
	stream.waitRevision(t, room.Revision)
	revoked.Store(true)
	partyRequest[partySnapshot](host, "PUT", path+"/playback", map[string]any{
		"entryId": nil, "playing": false, "positionMs": 0, "revision": room.Revision,
	}, 200, "")
	stream.waitClosed(t)
	partyRequest[any](member, "GET", path, nil, 401, "unauthenticated")
	partyRequest[partySnapshot](host, "GET", path, nil, 200, "")
}

func TestPartySnapshotRaceWithMembershipChurn(t *testing.T) {
	host := newHarness(t)
	host.login("Demo A", "fixture-usr-a", "party-race-host")
	churn := otherPartyBrowser(host)
	churn.login("Demo B", "fixture-usr-b", "party-race-churn")
	target := otherPartyBrowser(host)
	target.login("Demo B", "fixture-usr-b", "party-race-target")

	// A snapshot reads the caller's member pointer under the room lock and the
	// member ID after unlocking. Removing a member ahead of it in the slice
	// shifts and zeroes that element. Keep each round fresh so every removal
	// writes the element the snapshots just read, and overlap the snapshots
	// with the kick to exercise the unlocked read.
	for range 20 {
		room, path, invite := createPartyRoom(t, host)
		_ = joinPartyRoom(t, churn, path, invite)
		room = joinPartyRoom(t, target, path, invite)
		churnID := churnMemberID(t, room, churn)
		start := make(chan struct{})
		statuses := make(chan int, 4)
		var snapshots sync.WaitGroup
		for range 4 {
			snapshots.Add(1)
			go func() {
				defer snapshots.Done()
				<-start
				request, err := http.NewRequest(http.MethodGet, target.server.URL+path, nil)
				if err != nil {
					statuses <- -1
					return
				}
				response, err := target.client.Do(request)
				if err != nil {
					statuses <- -1
					return
				}
				_, _ = io.Copy(io.Discard, response.Body)
				response.Body.Close()
				statuses <- response.StatusCode
			}()
		}
		close(start)
		// The churn member leaves itself: a host removal would bar the whole
		// account, and the target browser signs in as the same account.
		_ = churnID
		partyRequest[any](churn, "DELETE", path+"/members/me", map[string]any{
			"revision": room.Revision,
		}, 204, "")
		snapshots.Wait()
		close(statuses)
		for status := range statuses {
			if status != http.StatusOK {
				t.Fatalf("snapshot during member kick = %d", status)
			}
		}
		partyRequest[any](host, "DELETE", path, nil, 204, "")
	}
}

// churnMemberID returns the member ID belonging to the churn browser.
func churnMemberID(t *testing.T, room partySnapshot, churn *harness) string {
	t.Helper()
	for _, member := range room.Members {
		if member.Name == "Demo B" && member.ID != room.You {
			return member.ID
		}
	}
	t.Fatal("churn member not found")
	return ""
}

func TestPartySnapshotReportsCatalogFailure(t *testing.T) {
	fixture := newHarness(t)
	var failItems atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failItems.Load() && r.URL.Path == "/Items" && r.URL.Query().Get("ids") != "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		fixture.app.FixtureHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(upstream.Close)
	service, err := app.New(config.Config{DataDir: t.TempDir(), JellyfinURL: upstream.URL, PublicOrigin: testOrigin})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	server := httptest.NewTLSServer(service.Handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	browser := &harness{t: t, app: service, server: server, client: client, origin: testOrigin, fixtureURL: upstream.URL}
	browser.login("Demo A", "fixture-usr-a", "snapshot-failure-host")
	member := otherPartyBrowser(browser)
	member.login("Demo B", "fixture-usr-b", "snapshot-failure-member")
	room, path, invite := createPartyRoom(t, browser)
	room = joinPartyRoom(t, member, path, invite)
	room = addPartyTrack(t, browser, path, room, catalog.TrackID(catalog.LibraryID("jf-lib-music"), "jf-track-101"))
	if view := partyRequest[partySnapshot](member, "GET", path, nil, 200, ""); view.Entries[0].Track == nil {
		t.Fatal("snapshot was redacted before the failure")
	}
	failItems.Store(true)
	partyRequest[any](member, "GET", path, nil, http.StatusBadGateway, "server_bad_response")
	partyRequest[any](browser, "GET", path, nil, http.StatusBadGateway, "server_bad_response")
}

type partyStreamClient struct {
	reader       *bufio.Reader
	cancel       context.CancelFunc
	lastRevision uint64
}

func openPartyStream(t *testing.T, h *harness, path string) *partyStreamClient {
	t.Helper()
	// Upstream revocation is detected on the SSE heartbeat, so allow more than
	// one heartbeat plus the request timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", h.server.URL+path+"/events", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") ||
		resp.Header.Get("Cache-Control") != "private, no-store" {
		cancel()
		t.Fatalf("SSE status/headers = %d %v", resp.StatusCode, resp.Header)
	}
	return &partyStreamClient{reader: bufio.NewReader(resp.Body), cancel: cancel}
}

func (s *partyStreamClient) waitRevision(t *testing.T, want uint64) uint64 {
	t.Helper()
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE read revision %d: %v", want, err)
		}
		value, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		got, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		if err != nil {
			t.Fatalf("SSE revision %q: %v", value, err)
		}
		if got < want {
			continue
		}
		s.lastRevision = got
		return got
	}
}

func (s *partyStreamClient) waitClosed(t *testing.T) {
	t.Helper()
	for {
		_, err := s.reader.ReadString('\n')
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatalf("SSE did not close: %v", err)
		}
	}
}

func eventuallyParty(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition was not met")
}
