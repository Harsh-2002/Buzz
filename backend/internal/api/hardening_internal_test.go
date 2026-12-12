package api

import (
	"fmt"
	"testing"
	"time"
)

func TestPartyAudioWorkGlobalLimit(t *testing.T) {
	server := &Server{}
	room := &partyRoom{id: "room-global-limit", members: make([]partyMember, 0, 12)}
	server.parties.rooms = map[string]*partyRoom{room.id: room}
	for i := 0; i < 12; i++ {
		room.members = append(room.members, partyMember{
			id: fmt.Sprintf("mem-%d", i), sessionID: fmt.Sprintf("session-%d", i),
		})
	}
	held := make([]*partyAudioWorkSlot, 0, maxPartyAudioWork)
	for i := 0; len(held) < maxPartyAudioWork; i++ {
		for j := 0; j < maxPartyAudioWorkPerMember && len(held) < maxPartyAudioWork; j++ {
			work := &partyAudioWorkSlot{sessionID: room.members[i].sessionID}
			ok, status := server.beginPartyAudioWork(room, work)
			if !ok {
				t.Fatalf("slot %d rejected with %d", len(held), status)
			}
			held = append(held, work)
		}
	}
	extra := &partyAudioWorkSlot{sessionID: room.members[len(room.members)-1].sessionID}
	if ok, status := server.beginPartyAudioWork(room, extra); ok || status != 429 {
		t.Fatalf("global overflow = %v %d, want false 429", ok, status)
	}
	for _, work := range held {
		server.releasePartyAudioWork(work)
	}
	if ok, status := server.beginPartyAudioWork(room, extra); !ok {
		t.Fatalf("released capacity still rejected: %d", status)
	}
	server.releasePartyAudioWork(extra)
}

func TestDownloadAuthCacheScopeAndExpiry(t *testing.T) {
	var cache downloadAuthCache
	now := time.Unix(1_700_000_000, 0)
	a := downloadAuthKey{sessionID: "session-a", trackID: "trk-1", sourceID: "src-1", validator: "v1"}
	b := downloadAuthKey{sessionID: "session-b", trackID: "trk-1", sourceID: "src-1", validator: "v1"}
	cache.remember(a, now)
	if !cache.allow(a, now.Add(downloadAuthTTL-time.Second)) {
		t.Fatal("fresh entry was rejected")
	}
	if cache.allow(a, now.Add(downloadAuthTTL)) {
		t.Fatal("expired entry was accepted")
	}
	cache.remember(a, now)
	cache.remember(b, now)
	cache.forget("session-a")
	if cache.allow(a, now) {
		t.Fatal("logout left a reusable entry")
	}
	if !cache.allow(b, now) {
		t.Fatal("forget removed another session's entry")
	}
}
