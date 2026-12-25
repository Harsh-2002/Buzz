package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func newPartyTestServer() *Server {
	return &Server{now: time.Now, directSem: make(chan struct{}, maxDirectStreams)}
}

func addPartyTestMember(room *partyRoom, sessionID, name string) partyMember {
	member := partyMember{id: "mem_" + sessionID, sessionID: sessionID, userID: "user_" + sessionID, name: name}
	member.joinedID = room.seatMemberRecord(member.userID, name, time.Now()).id
	room.members = append(room.members, member)
	return member
}

func setPartyTestCurrent(room *partyRoom, entryID, trackID string) {
	entry := partyEntry{id: entryID, trackID: trackID}
	room.entries = []partyEntry{entry}
	room.playback.EntryID = &room.entries[0].id
}

func openPartyTestAudio(s *Server, room *partyRoom, sessionID string, progressive bool) (*partyAudioStream, int) {
	stream := &partyAudioStream{sessionID: sessionID, cancel: func() {}}
	if _, _, status := s.openPartyAudioSlot(room.id, "entry", stream); status != http.StatusOK {
		return nil, status
	}
	admitted, status := s.partyAdmitAudio(room, stream, progressive)
	if !admitted {
		s.releasePartyAudio(room, stream)
		return nil, status
	}
	return stream, http.StatusOK
}

func TestPartyExpiryPresenceAndCoalescedSignal(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	now := s.now()
	room, invite := s.parties.create("host", "", "Demo A", now, partyRoomTTL)
	if room.name != "Demo A's room" || !room.settings.MembersCanAdd || !room.settings.MembersCanControl {
		t.Fatalf("new room = %+v", room)
	}
	if invite == room.inviteHash || !room.accepts(invite, s.now()) || room.accepts("bogus", s.now()) {
		t.Fatal("room did not store a working invite hash")
	}
	host := room.members[0]
	if view := room.view("host"); view.you != host.id || !view.callerIsHost() || len(view.members) != 1 {
		t.Fatalf("host view = %+v", view)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := &partyStream{cancel: cancel, changed: make(chan struct{}, 1)}
	if _, status := s.subscribeParty(room.id, "host", stream); status != http.StatusOK {
		t.Fatalf("subscribe status = %d", status)
	}
	if !room.view("host").members[0].Online {
		t.Fatal("host did not become online")
	}
	s.parties.mu.Lock()
	for range 20 {
		room.bump()
	}
	s.parties.mu.Unlock()
	if len(stream.changed) != 1 {
		t.Fatalf("queued update signals = %d", len(stream.changed))
	}
	latest, ok := s.partyRevision(ctx, room.id, "host")
	if !ok || latest != room.revision || latest <= 20 {
		t.Fatalf("latest revision = %d (%t), room = %d", latest, ok, room.revision)
	}

	audioCtx, cancelAudio := context.WithCancel(context.Background())
	defer cancelAudio()
	audio := &partyAudioStream{sessionID: "host", cancel: cancelAudio}
	setPartyTestCurrent(room, "entry", "track")
	if _, got, status := s.openPartyAudioSlot(room.id, "entry", audio); status != http.StatusOK || got.id != "entry" {
		t.Fatalf("open audio slot = %+v (%d)", got, status)
	}
	if admitted, status := s.partyAdmitAudio(room, audio, false); !admitted {
		t.Fatalf("admit audio slot = %d", status)
	}
	s.parties.mu.Lock()
	expired := s.parties.lookup(room.id, now.Add(partyRoomTTL))
	events, audioCount := s.parties.eventCount, s.parties.audioCount
	s.parties.mu.Unlock()
	if expired != nil || ctx.Err() == nil || audioCtx.Err() == nil || events != 0 || audioCount != 0 {
		t.Fatalf("expiry: room=%v event=%v audio=%v counts=%d/%d", expired, ctx.Err(), audioCtx.Err(), events, audioCount)
	}
}

func TestPartyPresenceFlipsOnFirstAndLastStream(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	room, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	member := addPartyTestMember(room, "member", "Demo B")
	s.parties.mu.Lock()
	room.bump()
	s.parties.mu.Unlock()
	base := room.revision

	_, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	stream := &partyStream{cancel: cancelFirst, changed: make(chan struct{}, 1)}
	if _, status := s.subscribeParty(room.id, member.sessionID, stream); status != http.StatusOK {
		t.Fatalf("subscribe status = %d", status)
	}
	if room.revision != base+1 {
		t.Fatalf("online revision = %d, want %d", room.revision, base+1)
	}
	_, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	second := &partyStream{cancel: cancelSecond, changed: make(chan struct{}, 1)}
	if _, status := s.subscribeParty(room.id, member.sessionID, second); status != http.StatusOK {
		t.Fatalf("second subscribe status = %d", status)
	}
	if room.revision != base+1 {
		t.Fatal("a second stream changed presence")
	}

	s.parties.mu.Lock()
	s.parties.releaseEventStream(room, stream)
	s.parties.mu.Unlock()
	if room.revision != base+1 {
		t.Fatal("closing one of two streams changed presence")
	}
	s.parties.mu.Lock()
	s.parties.releaseEventStream(room, second)
	s.parties.mu.Unlock()
	if room.revision != base+2 {
		t.Fatalf("offline revision = %d, want %d", room.revision, base+2)
	}
}

func TestPartyRemoveMemberReleasesSlotsAndAttribution(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	room, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	member := addPartyTestMember(room, "member", "Demo B")
	setPartyTestCurrent(room, "entry", "track")
	room.entries[0].addedBy = member.id
	room.entries[0].addedByName = member.name
	eventCtx, cancelEvent := context.WithCancel(context.Background())
	defer cancelEvent()
	event := &partyStream{cancel: cancelEvent, changed: make(chan struct{}, 1)}
	audioCtx, cancelAudio := context.WithCancel(context.Background())
	defer cancelAudio()
	audio := &partyAudioStream{sessionID: member.sessionID, cancel: cancelAudio}
	if _, status := s.subscribeParty(room.id, member.sessionID, event); status != http.StatusOK {
		t.Fatalf("subscribe status = %d", status)
	}
	if _, _, status := s.openPartyAudioSlot(room.id, "entry", audio); status != http.StatusOK {
		t.Fatalf("audio status = %d", status)
	}
	if admitted, status := s.partyAdmitAudio(room, audio, true); !admitted {
		t.Fatalf("admit audio status = %d", status)
	}
	s.parties.mu.Lock()
	s.parties.removeMember(room, member, true)
	room.bump()
	events, audioCount, progressive := s.parties.eventCount, s.parties.audioCount, s.parties.progressiveCount
	s.parties.mu.Unlock()
	if eventCtx.Err() == nil || audioCtx.Err() == nil || events != 0 || audioCount != 0 || progressive != 0 {
		t.Fatalf("removed member streams: event=%v audio=%v counts=%d/%d/%d", eventCtx.Err(), audioCtx.Err(), events, audioCount, progressive)
	}
	if room.memberBySession(member.sessionID) != nil || room.entries[0].addedBy != "" ||
		room.entries[0].addedByName != member.name {
		t.Fatalf("member removal left state: %+v %+v", room.members, room.entries)
	}
	if !room.memberBarred(member.userID) {
		t.Fatal("host removal did not bar the account")
	}
}

func TestPartyRemoveSessionEndsHostRoom(t *testing.T) {
	s := newPartyTestServer()
	snow := s.now()
	room, _ := s.parties.create("host", "", "Demo A", snow, partyRoomTTL)
	other, _ := s.parties.create("other-host", "", "Demo B", snow, partyRoomTTL)
	s.parties.removeSession("host")
	if s.parties.rooms[room.id] != nil || s.parties.rooms[other.id] == nil {
		t.Fatal("host removal did not end only the host's room")
	}
	if room.timer != nil && room.timer.Stop() {
		t.Fatal("ended room timer was still armed")
	}
}

func TestPartyAudioLimitIndependentFromPersonalStreams(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	room, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	members := []partyMember{room.members[0]}
	for index := 1; index < maxPartyMembers; index++ {
		members = append(members, addPartyTestMember(room, "member-"+string(rune('a'+index)), "Listener"))
	}
	setPartyTestCurrent(room, "entry", "track")

	// Personal direct playback can occupy every personal slot without
	// blocking room audio.
	for range maxDirectStreams {
		s.directSem <- struct{}{}
	}
	opened := make([]*partyAudioStream, 0, maxPartyAudioStreams)
	open := func(member partyMember) (*partyAudioStream, int) {
		stream, status := openPartyTestAudio(s, room, member.sessionID, false)
		if status == http.StatusOK {
			opened = append(opened, stream)
		}
		return stream, status
	}
	for index := range 2 {
		if _, status := open(members[0]); status != http.StatusOK {
			t.Fatalf("host stream %d blocked by personal streams: %d", index, status)
		}
	}
	if _, status := open(members[0]); status != http.StatusServiceUnavailable {
		t.Fatalf("third stream for one member = %d", status)
	}
	for _, member := range members[1:] {
		if _, status := open(member); status != http.StatusOK {
			t.Fatalf("first stream for %s = %d", member.sessionID, status)
		}
	}
	for _, member := range members[1:] {
		if _, status := open(member); status != http.StatusOK {
			t.Fatalf("second stream for %s = %d", member.sessionID, status)
		}
	}
	if len(opened) != maxPartyAudioStreams {
		t.Fatalf("open room streams = %d", len(opened))
	}
	extra := addPartyTestMember(room, "extra", "Extra")
	if _, status := open(extra); status != http.StatusServiceUnavailable {
		t.Fatalf("room audio ignored its own total limit: %d", status)
	}
	if len(s.directSem) != maxDirectStreams {
		t.Fatalf("room audio consumed personal slots: %d", len(s.directSem))
	}

	for _, stream := range opened {
		s.releasePartyAudio(room, stream)
	}
	s.parties.mu.Lock()
	if s.parties.audioCount != 0 || len(room.audio) != 0 {
		s.parties.mu.Unlock()
		t.Fatalf("released room streams = %d/%d", s.parties.audioCount, len(room.audio))
	}
	s.parties.mu.Unlock()
	for range maxDirectStreams {
		<-s.directSem
	}
	// Room audio does not consume the personal semaphore at all.
	stream, status := openPartyTestAudio(s, room, "host", false)
	if status != http.StatusOK {
		t.Fatalf("room audio after personal drain = %d", status)
	}
	if len(s.directSem) != 0 {
		t.Fatal("room audio acquired a personal direct slot")
	}
	s.releasePartyAudio(room, stream)
}

func TestPartyProgressiveAudioHasItsOwnLimit(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	room, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	members := []partyMember{room.members[0]}
	for index := 1; index < maxPartyMembers; index++ {
		members = append(members, addPartyTestMember(room, "prog-"+string(rune('a'+index)), "Listener"))
	}
	setPartyTestCurrent(room, "entry", "track")

	opened := make([]*partyAudioStream, 0, maxPartyProgressiveStreams)
	for _, member := range members {
		stream, status := openPartyTestAudio(s, room, member.sessionID, true)
		if status != http.StatusOK {
			t.Fatalf("first progressive stream for %s = %d", member.sessionID, status)
		}
		opened = append(opened, stream)
		if _, status := openPartyTestAudio(s, room, member.sessionID, true); status != http.StatusServiceUnavailable {
			t.Fatalf("second progressive stream for %s = %d", member.sessionID, status)
		}
	}
	if len(opened) != maxPartyProgressiveStreams {
		t.Fatalf("open progressive streams = %d", len(opened))
	}
	s.parties.mu.Lock()
	if s.parties.progressiveCount != maxPartyProgressiveStreams || s.parties.audioCount != 0 {
		s.parties.mu.Unlock()
		t.Fatalf("progressive/direct counts = %d/%d", s.parties.progressiveCount, s.parties.audioCount)
	}
	s.parties.mu.Unlock()
	for _, stream := range opened {
		s.releasePartyAudio(room, stream)
	}
	s.parties.mu.Lock()
	if s.parties.progressiveCount != 0 || len(room.audio) != 0 {
		s.parties.mu.Unlock()
		t.Fatalf("released progressive streams = %d/%d", s.parties.progressiveCount, len(room.audio))
	}
	s.parties.mu.Unlock()

	// Direct room streams are still available after the progressive cap is
	// released, and they do not consume the progressive count.
	direct, status := openPartyTestAudio(s, room, members[0].sessionID, false)
	if status != http.StatusOK {
		t.Fatalf("direct stream after progressive release = %d", status)
	}
	s.parties.mu.Lock()
	if s.parties.audioCount != 1 || s.parties.progressiveCount != 0 {
		s.parties.mu.Unlock()
		t.Fatalf("mixed counts = %d/%d", s.parties.audioCount, s.parties.progressiveCount)
	}
	s.parties.mu.Unlock()
	s.releasePartyAudio(room, direct)
}

func TestPartyAudioPerMemberAcrossRooms(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	first, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	second, _ := s.parties.create("other", "", "Demo B", s.now(), partyRoomTTL)
	second.members = append(second.members, partyMember{id: "mem_shared", sessionID: "host", name: "Demo A"})
	setPartyTestCurrent(first, "entry", "track")
	setPartyTestCurrent(second, "entry", "track")
	streams := make([]*partyAudioStream, 0, 2)
	for index := range 2 {
		stream, status := openPartyTestAudio(s, first, "host", false)
		if status != http.StatusOK {
			t.Fatalf("stream %d = %d", index, status)
		}
		streams = append(streams, stream)
	}
	if _, status := openPartyTestAudio(s, second, "host", false); status != http.StatusServiceUnavailable {
		t.Fatalf("third direct stream across rooms = %d", status)
	}
	if _, status := openPartyTestAudio(s, second, "host", true); status != http.StatusOK {
		t.Fatalf("progressive stream is independent of the direct member cap: %d", status)
	}
	for _, stream := range streams {
		s.releasePartyAudio(first, stream)
	}
}

func TestPartyEventStreamCapIsGlobalPerSession(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	first, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	second, _ := s.parties.create("other", "", "Demo B", s.now(), partyRoomTTL)
	second.members = append(second.members, partyMember{id: "mem_shared", sessionID: "host", name: "Demo A"})
	type subscribed struct {
		room   *partyRoom
		stream *partyStream
	}
	var opened []subscribed
	for index := 0; index < maxPartyEventPerMember; index++ {
		room := first
		if index%2 == 1 {
			room = second
		}
		stream := &partyStream{cancel: func() {}, changed: make(chan struct{}, 1)}
		if _, status := s.subscribeParty(room.id, "host", stream); status != http.StatusOK {
			t.Fatalf("stream %d across rooms = %d", index, status)
		}
		opened = append(opened, subscribed{room: room, stream: stream})
	}
	extra := &partyStream{cancel: func() {}, changed: make(chan struct{}, 1)}
	if _, status := s.subscribeParty(second.id, "host", extra); status != http.StatusServiceUnavailable {
		t.Fatalf("fifth stream across rooms = %d", status)
	}
	s.parties.mu.Lock()
	for _, entry := range opened {
		s.parties.releaseEventStream(entry.room, entry.stream)
	}
	events := s.parties.eventCount
	s.parties.mu.Unlock()
	if events != 0 {
		t.Fatalf("released event streams = %d", events)
	}
}

func TestPartyHostRoomCountFollowsTransfer(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	now := s.now()
	first, _ := s.parties.create("host-a", "", "Demo A", now, partyRoomTTL)
	first.members[0].userID = "user-a"
	second, _ := s.parties.create("host-b", "", "Demo A", now, partyRoomTTL)
	second.members[0].userID = "user-a"
	second.members = append(second.members, partyMember{id: "mem_b", sessionID: "host-b-2", userID: "user-b", name: "Demo B"})
	if got := s.parties.countHostRooms("user-a"); got != 2 {
		t.Fatalf("user A host rooms = %d", got)
	}
	second.host = "mem_b"
	if got := s.parties.countHostRooms("user-a"); got != 1 {
		t.Fatalf("user A host rooms after transfer = %d", got)
	}
	if got := s.parties.countHostRooms("user-b"); got != 1 {
		t.Fatalf("user B host rooms after transfer = %d", got)
	}
}

func TestPartySessionRevocationIsRemembered(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	now := s.now()
	room, _ := s.parties.create("host", "", "Demo A", now, partyRoomTTL)
	room.members[0].userID = "user-a"
	s.parties.removeSession("host")
	s.parties.mu.Lock()
	revoked := s.parties.isRevokedLocked("host")
	s.parties.mu.Unlock()
	if !revoked {
		t.Fatal("logged-out session was not remembered as revoked")
	}
}

func TestPartyNamesAndLimits(t *testing.T) {
	s := newPartyTestServer()
	t.Cleanup(s.StopPartyRooms)
	room, _ := s.parties.create("host", "", "Demo A", s.now(), partyRoomTTL)
	snapshot := room.view("host").snapshot(nil, s.now())
	if snapshot.Name != "Demo A's room" || snapshot.Limits.Members != maxPartyMembers ||
		snapshot.Limits.Entries != maxPartyEntries || !snapshot.Settings.MembersCanAdd || !snapshot.Settings.MembersCanControl || snapshot.Context != nil {
		t.Fatalf("snapshot defaults = %+v", snapshot)
	}
	if snapshot.Members[0].Name != "Demo A" || snapshot.You != snapshot.Members[0].ID || !snapshot.Host {
		t.Fatalf("snapshot identity = %+v", snapshot)
	}
	for _, test := range []struct {
		name  string
		valid bool
	}{
		{"  Road trip  ", true},
		{"", false},
		{"   ", false},
		{strings.Repeat("a", partyMaxNameRunes), true},
		{strings.Repeat("🎵", partyMaxNameRunes), true},
		{strings.Repeat("a", partyMaxNameRunes+1), false},
		{"line\nbreak", false},
		{"tab\tname", false},
		{"right\u202Eleft", false}, // bidi override
		{"zero\u200Bwidth", false}, // zero-width space
	} {
		got, ok := partyValidRoomName(test.name)
		if ok != test.valid {
			t.Fatalf("valid name %q = %t", test.name, ok)
		}
		if ok && (got != strings.TrimSpace(test.name) || utf8.RuneCountInString(got) > partyMaxNameRunes) {
			t.Fatalf("stored name %q", got)
		}
	}
	if name := partyCleanDisplayName("A\u202EB\u200BC"); name != "ABC" {
		t.Fatalf("display name kept a format control: %q", name)
	}
	if name := partyMemberName("\u200B\u202E"); name != "Listener" {
		t.Fatalf("empty display name = %q", name)
	}
	if name := partyDefaultRoomName(""); name != "Party's room" {
		t.Fatalf("empty user name = %q", name)
	}
	long := partyDefaultRoomName(strings.Repeat("a", 60))
	if utf8.RuneCountInString(long) > partyMaxNameRunes || !strings.HasSuffix(long, "'s room") {
		t.Fatalf("long default name = %q", long)
	}
}
