package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

type guestRoomCreatedDTO struct {
	Room        partySnapshot `json:"room"`
	Invite      string        `json:"invite"`
	GuestInvite string        `json:"guestInvite"`
}

type guestJoinedDTO struct {
	Room  partySnapshot `json:"room"`
	Guest struct {
		MemberID  string `json:"memberId"`
		Name      string `json:"name"`
		CSRFToken string `json:"csrfToken"`
	} `json:"guest"`
}

// setupGuestAudioHTTP builds a public room with phone listening on, two
// entries queued and the first playing, plus a guest browser holding only the
// guest cookie.
func setupGuestAudioHTTP(t *testing.T, host *harness) (*harness, string, partySnapshot, string) {
	t.Helper()
	created := partyRequest[guestRoomCreatedDTO](host, http.MethodPost, partyRoomsPath, map[string]any{
		"visibility": "public", "guestAcknowledgement": true,
	}, 201, "")
	path := partyRoomsPath + "/" + created.Room.ID
	guest := otherPartyBrowser(host)
	joined := partyRequest[guestJoinedDTO](guest, http.MethodPost, path+"/guest/join", map[string]string{
		"invite": created.GuestInvite, "name": "Sam",
	}, 200, "")
	room := joined.Room
	for _, upstreamID := range []string{"jf-track-101", "jf-track-102"} {
		trackID := catalog.TrackID(catalog.LibraryID("jf-lib-music"), upstreamID)
		room = partyRequest[partySnapshot](host, http.MethodPost, path+"/queue", map[string]any{
			"trackId": trackID, "revision": room.Revision,
		}, 200, "")
	}
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/settings", map[string]any{
		"revision": room.Revision, "guestAudio": true,
	}, 200, "")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback", map[string]any{
		"entryId": room.Entries[0].ID, "playing": true, "positionMs": 0, "revision": room.Revision,
		"audioFormats": []string{"mp3"},
	}, 200, "")
	return guest, path, room, joined.Guest.MemberID
}

func guestAudioHTTPPath(path, entryID, suffix string) string {
	return path + "/guest/entries/" + entryID + "/" + suffix
}

func TestGuestAudioDirectHTTPContract(t *testing.T) {
	fixture := newHarness(t)
	host := newPartyAudioHarness(t, fixture.app.FixtureHandler)
	host.login("Demo A", "fixture-usr-a", "guest-audio-host")
	guest, path, room, _ := setupGuestAudioHTTP(t, host)
	current := room.Entries[0].ID

	plan := partyRequest[partyAudioPlanDTO](guest, http.MethodGet,
		guestAudioHTTPPath(path, current, "audio")+"?formats=mp3&positionMs=0", nil, 200, "")
	if plan.Mode != "direct" || plan.ContentType != "audio/mpeg" ||
		!strings.Contains(plan.StreamURL, "/guest/entries/"+current+"/stream?") {
		t.Fatalf("guest plan = %+v", plan)
	}
	next := partyRequest[partyAudioPlanDTO](guest, http.MethodGet,
		guestAudioHTTPPath(path, room.Entries[1].ID, "audio")+"?formats=mp3&positionMs=0", nil, 200, "")
	if next.EntryID != room.Entries[1].ID {
		t.Fatalf("guest next plan = %+v", next)
	}

	streamPath := guestAudioHTTPPath(path, current, "stream") + "?formats=mp3&positionMs=0"
	resp := requestPartyAudio(t, guest, http.MethodGet, streamPath, "", "")
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || len(body) <= 32 || resp.Header.Get("Content-Type") != "audio/mpeg" ||
		resp.Header.Get("Accept-Ranges") != "bytes" || resp.Header.Get("Cache-Control") != "private, no-store" ||
		resp.Header.Get("ETag") != "" || resp.Header.Get("X-Party-Playback-Mode") != "direct" {
		t.Fatalf("guest stream = %d, %d bytes, headers %v", resp.StatusCode, len(body), resp.Header)
	}
	length := resp.Header.Get("Content-Length")

	head := requestPartyAudio(t, guest, http.MethodHead, streamPath, "", "")
	headBody, _ := io.ReadAll(head.Body)
	head.Body.Close()
	if head.StatusCode != 200 || head.Header.Get("Content-Length") != length || len(headBody) != 0 {
		t.Fatalf("guest HEAD = %d, headers %v", head.StatusCode, head.Header)
	}

	ranged := requestPartyAudio(t, guest, http.MethodGet, streamPath, "bytes=10-31", `"anything"`)
	rangedBody, _ := io.ReadAll(ranged.Body)
	ranged.Body.Close()
	if ranged.StatusCode != 206 || ranged.Header.Get("Content-Range") != "bytes 10-31/"+length ||
		ranged.Header.Get("ETag") != "" || !bytes.Equal(rangedBody, body[10:32]) {
		t.Fatalf("guest Range = %d, headers %v", ranged.StatusCode, ranged.Header)
	}
	for _, byteRange := range []string{"bytes=" + length + "-", "bytes=0-1,4-5", "wrong"} {
		invalid := requestPartyAudio(t, guest, http.MethodGet, streamPath, byteRange, "")
		invalidBody, _ := io.ReadAll(invalid.Body)
		invalid.Body.Close()
		if invalid.StatusCode != 416 || invalid.Header.Get("Content-Range") != "bytes */"+length || len(invalidBody) != 0 {
			t.Fatalf("guest invalid Range %q = %d, headers %v", byteRange, invalid.StatusCode, invalid.Header)
		}
	}

	// An explicit empty format list is the guest's progressive MP3 path.
	progressive := partyRequest[partyAudioPlanDTO](guest, http.MethodGet,
		guestAudioHTTPPath(path, current, "audio")+"?formats=&positionMs=0", nil, 200, "")
	if progressive.Mode != "progressive" || progressive.ContentType != "audio/mpeg" {
		t.Fatalf("guest progressive plan = %+v", progressive)
	}
	pHead := requestPartyAudio(t, guest, http.MethodHead, guestAudioHTTPPath(path, current, "stream")+"?formats=&positionMs=0", "", "")
	pBody, _ := io.ReadAll(pHead.Body)
	pHead.Body.Close()
	if pHead.StatusCode != 200 || pHead.Header.Get("Accept-Ranges") != "none" || len(pBody) != 0 {
		t.Fatalf("guest progressive HEAD = %d, headers %v", pHead.StatusCode, pHead.Header)
	}
	pGet := requestPartyAudio(t, guest, http.MethodGet, guestAudioHTTPPath(path, current, "stream")+"?formats=&positionMs=0", "", "")
	pGetBody, _ := io.ReadAll(pGet.Body)
	pGet.Body.Close()
	if pGet.StatusCode != 200 || pGet.Header.Get("Accept-Ranges") != "none" || len(pGetBody) == 0 {
		t.Fatalf("guest progressive GET = %d, %d bytes", pGet.StatusCode, len(pGetBody))
	}
	if reports := fixture.app.FixtureHandler.Reports(); len(reports) != 0 {
		t.Fatalf("guest audio sent %d personal reports", len(reports))
	}
}

// A kick closes in-flight guest streams at once, and the per-guest cap
// refuses a third concurrent stream while two are admitted.
func TestGuestAudioInFlightRevocationAndCap(t *testing.T) {
	fixture := newHarness(t)
	var blocking atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blocking.Load() && strings.HasPrefix(r.URL.Path, "/Audio/") && r.Header.Get("Range") != partyTestProbe {
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.Itoa(1<<20))
			w.WriteHeader(http.StatusOK)
			// One full copy buffer, so the response flushes before blocking:
			// a short write would sit in the server's buffer until return.
			_, _ = w.Write(bytes.Repeat([]byte("a"), 64*1024))
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			return
		}
		fixture.app.FixtureHandler.ServeHTTP(w, r)
	})
	host := newPartyAudioHarness(t, handler)
	host.login("Demo A", "fixture-usr-a", "guest-audio-inflight-host")
	guest, path, room, guestMemberID := setupGuestAudioHTTP(t, host)
	current := room.Entries[0].ID
	blocking.Store(true)

	client := &http.Client{Transport: guest.client.Transport, Jar: guest.client.Jar}
	type readOut struct {
		total int
		err   error
	}
	open := func() (*http.Response, chan readOut) {
		reqCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet,
			guest.server.URL+guestAudioHTTPPath(path, current, "stream")+"?formats=mp3&positionMs=0", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan readOut, 1)
		go func() {
			total := 0
			buf := make([]byte, 8192)
			for {
				n, readErr := resp.Body.Read(buf)
				total += n
				if readErr != nil {
					resp.Body.Close()
					done <- readOut{total: total, err: readErr}
					return
				}
			}
		}()
		return resp, done
	}

	resp1, done1 := open()
	if resp1.StatusCode != 200 {
		t.Fatalf("first guest stream = %d", resp1.StatusCode)
	}
	resp2, done2 := open()
	if resp2.StatusCode != 200 {
		t.Fatalf("second guest stream = %d", resp2.StatusCode)
	}
	third := requestPartyAudio(t, guest, http.MethodGet,
		guestAudioHTTPPath(path, current, "stream")+"?formats=mp3&positionMs=0", "", "")
	thirdBody, _ := io.ReadAll(third.Body)
	third.Body.Close()
	if third.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("third concurrent guest stream = %d: %s", third.StatusCode, thirdBody)
	}

	// Kicking the guest closes both admitted streams immediately.
	partyRequest[any](host, http.MethodDelete, path+"/members/"+guestMemberID, map[string]any{}, 204, "")
	for i, done := range []chan readOut{done1, done2} {
		select {
		case out := <-done:
			if out.total >= 1<<20 {
				t.Fatalf("stream %d delivered the whole body after kick: %d bytes", i+1, out.total)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("stream %d stayed open after the guest was kicked", i+1)
		}
	}
	partyRequest[any](guest, http.MethodGet,
		guestAudioHTTPPath(path, current, "audio")+"?formats=mp3&positionMs=0", nil, 401, "guest_removed")
}
