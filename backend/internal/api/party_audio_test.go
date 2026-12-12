package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin/fake"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	partyTestProbe   = "bytes=0-0"
	partyOpusTrackID = "jf-track-opus"
	partyOpusSource  = "jf-source-opus"
)

type partyInviteResponse struct {
	Invite   string `json:"invite"`
	Revision uint64 `json:"revision"`
}

type partyAudioPlanDTO struct {
	EntryID        string `json:"entryId"`
	Mode           string `json:"mode"`
	ContentType    string `json:"contentType"`
	BasePositionMs int64  `json:"basePositionMs"`
	DurationMs     int64  `json:"durationMs"`
	StreamURL      string `json:"streamUrl"`
}

func TestPartyDirectAudioContract(t *testing.T) {
	fixture := newHarness(t)
	var hidden, unseekable, malformed, forbidden atomic.Bool
	host := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/Items" && hidden.Load() && r.URL.Query().Get("ids") != "":
			recorder := httptest.NewRecorder()
			fixture.app.FixtureHandler.ServeHTTP(recorder, r)
			var page jellyfin.ItemsPage
			if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &page) != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			page.Items = slices.DeleteFunc(page.Items, func(item jellyfin.BaseItem) bool {
				return item.ID == "jf-track-101"
			})
			page.TotalRecordCount = len(page.Items)
			_ = json.NewEncoder(w).Encode(page)
			return
		case strings.HasPrefix(path, "/Audio/") && strings.HasSuffix(path, "/stream"):
			query := r.URL.Query()
			if query.Get("static") != "true" || query.Get("mediaSourceId") == "" || query.Has("playSessionId") {
				malformed.Store(true)
			}
			if forbidden.Load() && r.Header.Get("Range") != "bytes=0-0" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if unseekable.Load() {
				w.Header().Set("Content-Type", "audio/mpeg")
				w.Header().Set("Accept-Ranges", "none")
				w.WriteHeader(http.StatusOK)
				return
			}
		}
		fixture.app.FixtureHandler.ServeHTTP(w, r)
	}))
	host.login("Demo A", "fixture-usr-a", "audio-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "audio-member")
	nonmember := otherPartyBrowser(host)
	nonmember.login("Demo A", "fixture-usr-a", "other-device")
	room, path := setupPartyAudio(host, member, "jf-track-101", "jf-track-102", "jf-track-124")
	current := partyAudioPath(path, room.Entries[0].ID)
	other := partyAudioPath(path, room.Entries[1].ID)
	negotiate := func(h *harness, target string, formats []string, positionMs int64) string {
		return target[:strings.LastIndex(target, "/stream")] + "/audio" + partyAudioQuery(formats, positionMs)
	}

	anonymous := otherPartyBrowser(host)
	if resp := requestPartyAudio(t, anonymous, http.MethodHead, current, "", ""); resp.StatusCode != 401 {
		resp.Body.Close()
		t.Fatalf("anonymous HEAD = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp, data := anonymous.do(http.MethodGet, negotiate(anonymous, current, []string{"mp3"}, 0), "", nil); resp.StatusCode != 401 {
		t.Fatalf("anonymous negotiate = %d: %s", resp.StatusCode, data)
	}
	partyRequest[any](nonmember, http.MethodGet, negotiate(nonmember, current, []string{"mp3"}, 0), nil, 404, "not_found")
	partyRequest[any](member, http.MethodGet, negotiate(member, current, []string{"mp3"}, 0), nil, 404, "not_found")
	partyRequest[any](member, http.MethodGet, negotiate(member, other, []string{"mp3"}, 0), nil, 404, "not_found")
	partyRequest[any](member, http.MethodGet, partyAudioPath(path, "wrong"), nil, 404, "not_found")

	// A host with MP3 support selects an MP3 entry directly.
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, false, []string{"mp3"}), 200, "")
	if room.Playback.Playing || room.Playback.PositionMs != 123 || room.Playback.EntryID == nil {
		t.Fatalf("unexpected paused selection: %+v", room.Playback)
	}
	plan := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate(member, current, []string{"mp3"}, 0), nil, 200, "")
	if plan.Mode != "direct" || plan.ContentType != "audio/mpeg" || plan.BasePositionMs != 0 ||
		plan.DurationMs != 214000 || !strings.Contains(plan.StreamURL, "/entries/"+room.Entries[0].ID+"/stream?") ||
		!strings.Contains(plan.StreamURL, "formats=mp3") {
		t.Fatalf("direct negotiation = %+v", plan)
	}

	// A non-MP3 source is still selectable when Jellyfin can convert it.
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 2, true, []string{"mp3"}), 200, "")
	converted := partyRequest[partyAudioPlanDTO](member, http.MethodGet,
		negotiate(member, partyAudioPath(path, room.Entries[2].ID), []string{"mp3"}, 123), nil, 200, "")
	if converted.Mode != "progressive" || converted.ContentType != "audio/mpeg" || converted.BasePositionMs != 123 {
		t.Fatalf("converted negotiation = %+v", converted)
	}
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")

	// An unseekable direct source falls back to the MP3 encoder for this
	// member instead of failing the room.
	unseekable.Store(true)
	fallback := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate(member, current, []string{"mp3"}, 0), nil, 200, "")
	if fallback.Mode != "progressive" {
		t.Fatalf("unseekable source did not fall back: %+v", fallback)
	}
	// With no working encoder, the same member gets 415 while an MP3-capable
	// peer is unaffected below. A settings write bumps the room revision and
	// invalidates the member's short-lived negotiation plan cache.
	fixture.app.FixtureHandler.SetTranscodingEnabled(false)
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/settings", map[string]any{
		"revision": room.Revision, "membersCanAdd": true,
	}, 200, "")
	partyRequest[any](member, http.MethodGet, negotiate(member, current, []string{"mp3"}, 0), nil, 415, "unsupported_media")
	partyRequest[any](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 2, true, []string{"mp3"}), 415, "unsupported_media")
	unseekable.Store(false)
	fixture.app.FixtureHandler.SetTranscodingEnabled(true)
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, false, []string{"mp3"}), 200, "")
	if room.Playback.Playing {
		t.Fatalf("selection after transcode denial = %+v", room.Playback)
	}

	partyRequest[any](member, http.MethodGet, other, nil, 404, "not_found")
	open := func(method, byteRange, ifRange string) (*http.Response, []byte) {
		resp := requestPartyAudio(t, member, method, current+partyAudioQuery([]string{"mp3"}, 0)+"&ps=ignored", byteRange, ifRange)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, body
	}
	full, data := open(http.MethodGet, "", "")
	length, etag := full.Header.Get("Content-Length"), full.Header.Get("ETag")
	if full.StatusCode != 200 || length != strconv.Itoa(len(data)) || etag == "" || len(data) <= 32 ||
		full.Header.Get("Content-Type") != "audio/mpeg" || full.Header.Get("Accept-Ranges") != "bytes" ||
		full.Header.Get("Cache-Control") != "private, no-store" || full.Header.Get("X-Content-Type-Options") != "nosniff" ||
		full.Header.Get("X-Party-Playback-Mode") != "direct" {
		t.Fatalf("GET returned %d, %d bytes, headers %v", full.StatusCode, len(data), full.Header)
	}
	head, body := open(http.MethodHead, "", "")
	if head.StatusCode != 200 || head.Header.Get("Content-Length") != length || head.Header.Get("ETag") != etag || len(body) != 0 {
		t.Fatalf("HEAD returned %d, %d bytes, headers %v", head.StatusCode, len(body), head.Header)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		resp, body := open(method, "bytes=10-31", etag)
		var want []byte
		if method == http.MethodGet {
			want = data[10:32]
		}
		if resp.StatusCode != 206 || resp.Header.Get("Content-Range") != "bytes 10-31/"+length ||
			resp.Header.Get("Content-Length") != "22" || resp.Header.Get("ETag") != etag || !bytes.Equal(body, want) {
			t.Fatalf("%s Range returned %d, %d bytes, headers %v", method, resp.StatusCode, len(body), resp.Header)
		}
	}
	for _, byteRange := range []string{"bytes=" + length + "-", "bytes=0-1,4-5", "wrong"} {
		resp, body := open(http.MethodGet, byteRange, "")
		if resp.StatusCode != 416 || resp.Header.Get("Content-Range") != "bytes */"+length || len(body) != 0 {
			t.Fatalf("invalid Range returned %d, %d bytes, headers %v", resp.StatusCode, len(body), resp.Header)
		}
	}
	resp, body := open(http.MethodGet, "bytes=10-31", `"old"`)
	if resp.StatusCode != 200 || !bytes.Equal(body, data) {
		t.Fatalf("If-Range mismatch returned %d, %d bytes", resp.StatusCode, len(body))
	}
	// An invalid range is 416 even when a stale validator would otherwise
	// let the upstream answer with a full 200.
	resp, body = open(http.MethodGet, "wrong", `"old"`)
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable || resp.Header.Get("Content-Range") != "bytes */"+length || len(body) != 0 {
		t.Fatalf("invalid Range with If-Range returned %d, %d bytes, headers %v", resp.StatusCode, len(body), resp.Header)
	}
	// An upstream denial after a successful probe is item_forbidden, not a
	// misleading 404 that suggests the entry vanished from the room.
	forbidden.Store(true)
	resp, body = open(http.MethodGet, "", "")
	if resp.StatusCode != http.StatusForbidden || errorCode(t, body) != "item_forbidden" {
		t.Fatalf("denied direct stream = %d: %s", resp.StatusCode, body)
	}
	forbidden.Store(false)
	hidden.Store(true)
	if resp := requestPartyAudio(t, member, http.MethodHead, current, "", ""); resp.StatusCode != 404 {
		resp.Body.Close()
		t.Fatalf("hidden HEAD = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	partyRequest[any](member, http.MethodGet, negotiate(member, current, []string{"mp3"}, 0), nil, 404, "not_found")
	partyRequest[any](member, http.MethodGet, current, nil, 404, "not_found")
	hidden.Store(false)
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 1, true, []string{"mp3"}), 200, "")
	if resp := requestPartyAudio(t, member, http.MethodHead, current, "", ""); resp.StatusCode != 404 {
		resp.Body.Close()
		t.Fatalf("stale HEAD = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	partyRequest[any](member, http.MethodGet, current, nil, 404, "not_found")
	if malformed.Load() {
		t.Fatal("party audio made a malformed upstream request")
	}
	if reports := fixture.app.FixtureHandler.Reports(); len(reports) != 0 {
		t.Fatalf("Party sent %d personal reports", len(reports))
	}
	for _, browser := range []*harness{host, member} {
		session := browser.currentSession(t)
		if _, err := host.app.Store.ActivePlaySession(context.Background(), session.ID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("active personal session lookup = %v", err)
		}
		if history, err := host.app.Store.RecentHistory(context.Background(), session.UserID, 10); err != nil || len(history) != 0 {
			t.Fatalf("personal history length = %d, error = %v", len(history), err)
		}
	}
}

func TestPartyDirectOpusAndPerMemberFallback(t *testing.T) {
	host, upstream := newPartySeedHarness(t)
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "opus-member")
	room, path := setupPartyAudio(host, member, partyOpusTrackID)
	entryID := room.Entries[0].ID
	negotiate := func(h *harness, formats []string, positionMs int64) string {
		return path + "/entries/" + entryID + "/audio" + partyAudioQuery(formats, positionMs)
	}
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"opus-ogg", "mp3"}), 200, "")

	direct := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate(member, []string{"opus-ogg"}, 0), nil, 200, "")
	if direct.Mode != "direct" || direct.ContentType != "audio/ogg" || direct.BasePositionMs != 0 || direct.DurationMs != 180000 {
		t.Fatalf("opus negotiation = %+v", direct)
	}
	head := requestPartyAudio(t, member, http.MethodHead, direct.StreamURL, "", "")
	defer head.Body.Close()
	if head.StatusCode != 200 || head.Header.Get("Content-Type") != "audio/ogg" ||
		head.Header.Get("Accept-Ranges") != "bytes" || head.Header.Get("X-Party-Playback-Mode") != "direct" {
		t.Fatalf("opus HEAD = %d, headers %v", head.StatusCode, head.Header)
	}
	rangeResp := requestPartyAudio(t, member, http.MethodGet, direct.StreamURL, "bytes=10-31", "")
	defer rangeResp.Body.Close()
	rangeBody, _ := io.ReadAll(rangeResp.Body)
	if rangeResp.StatusCode != 206 || len(rangeBody) != 22 ||
		rangeResp.Header.Get("Content-Type") != "audio/ogg" ||
		!strings.HasPrefix(rangeResp.Header.Get("Content-Range"), "bytes 10-31/") {
		t.Fatalf("opus Range = %d, %d bytes, headers %v", rangeResp.StatusCode, len(rangeBody), rangeResp.Header)
	}

	// The same track converts for a member whose device does not claim Opus.
	converted := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate(member, []string{"mp3"}, 30000), nil, 200, "")
	if converted.Mode != "progressive" || converted.ContentType != "audio/mpeg" || converted.BasePositionMs != 30000 ||
		!strings.Contains(converted.StreamURL, "positionMs=30000") {
		t.Fatalf("mp3 member negotiation = %+v", converted)
	}

	// A host without Opus support can select the entry because Jellyfin can
	// convert it.
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")

	upstream.SetTranscodingEnabled(false)
	// The Opus member still plays directly.
	stillDirect := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate(member, []string{"opus-ogg"}, 0), nil, 200, "")
	if stillDirect.Mode != "direct" {
		t.Fatalf("opus member lost direct playback: %+v", stillDirect)
	}
	partyRequest[any](member, http.MethodGet, negotiate(member, []string{"mp3"}, 0), nil, 415, "unsupported_media")
	partyRequest[any](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 415, "unsupported_media")
	partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"opus-ogg"}), 200, "")

	if reports := upstream.Reports(); len(reports) != 0 {
		t.Fatalf("Party sent %d personal reports", len(reports))
	}
}

func TestPartyProgressiveOffsetAndHead(t *testing.T) {
	host, upstream := newPartySeedHarness(t)
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "progressive-member")
	room, path := setupPartyAudio(host, member, partyOpusTrackID)
	entryID := room.Entries[0].ID
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")
	negotiate := path + "/entries/" + entryID + "/audio" + partyAudioQuery([]string{"mp3"}, 30000)

	plan := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate, nil, 200, "")
	if plan.Mode != "progressive" || plan.BasePositionMs != 30000 || plan.ContentType != "audio/mpeg" {
		t.Fatalf("progressive negotiation = %+v", plan)
	}
	universal := func() []fake.RequestRecord {
		var out []fake.RequestRecord
		for _, record := range upstream.Requests() {
			if strings.HasSuffix(record.Path, "/universal") {
				out = append(out, record)
			}
		}
		return out
	}
	if got := len(universal()); got != 0 {
		t.Fatalf("negotiation started %d encodes", got)
	}

	head := requestPartyAudio(t, member, http.MethodHead, plan.StreamURL, "", "")
	defer head.Body.Close()
	headBody, _ := io.ReadAll(head.Body)
	if head.StatusCode != 200 || len(headBody) != 0 || head.Header.Get("Content-Type") != "audio/mpeg" ||
		head.Header.Get("Accept-Ranges") != "none" ||
		head.Header.Get("X-Party-Playback-Mode") != "progressive" ||
		head.Header.Get("X-Party-Base-Position-Ms") != "30000" {
		t.Fatalf("progressive HEAD = %d, %d bytes, headers %v", head.StatusCode, len(headBody), head.Header)
	}
	if got := len(universal()); got != 0 {
		t.Fatalf("HEAD started %d encodes", got)
	}

	stream := requestPartyAudio(t, member, http.MethodGet, plan.StreamURL, "", "")
	defer stream.Body.Close()
	if stream.StatusCode != 200 || stream.Header.Get("Content-Type") != "audio/mpeg" ||
		stream.Header.Get("Accept-Ranges") != "none" ||
		stream.Header.Get("X-Party-Playback-Mode") != "progressive" ||
		stream.Header.Get("X-Party-Base-Position-Ms") != "30000" {
		t.Fatalf("progressive GET = %d, headers %v", stream.StatusCode, stream.Header)
	}
	body, err := io.ReadAll(stream.Body)
	if err != nil || len(body) < 4 || body[0] != 0xFF || body[1] != 0xFB {
		t.Fatalf("progressive body = %d bytes, error %v", len(body), err)
	}
	requests := universal()
	if len(requests) != 1 {
		t.Fatalf("progressive encodes = %d", len(requests))
	}
	if got := requests[0].Query.Get("startTimeTicks"); got != strconv.FormatInt(30000*10_000, 10) {
		t.Fatalf("startTimeTicks = %q", got)
	}
	if got := requests[0].Query.Get("mediaSourceId"); got != partyOpusSource {
		t.Fatalf("transcode media source = %q", got)
	}
	if requests[0].Query.Has("playSessionId") {
		t.Fatal("progressive room stream reused a personal play session")
	}

	// Range is deliberately ignored on a non-seekable progressive response.
	ignored := requestPartyAudio(t, member, http.MethodGet, plan.StreamURL, "bytes=0-10", "")
	defer ignored.Body.Close()
	if ignored.StatusCode != 200 || ignored.Header.Get("Accept-Ranges") != "none" {
		t.Fatalf("progressive Range = %d, header %q", ignored.StatusCode, ignored.Header.Get("Accept-Ranges"))
	}

	late := partyRequest[partyAudioPlanDTO](member, http.MethodGet,
		path+"/entries/"+entryID+"/audio"+partyAudioQuery([]string{"mp3"}, 179000), nil, 200, "")
	if late.BasePositionMs != 175000 {
		t.Fatalf("near-end progressive base = %d", late.BasePositionMs)
	}
}

func TestPartySelectionRequiresAPlayableMode(t *testing.T) {
	host, upstream := newPartySeedHarness(t)
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "selection-member")
	room, path := setupPartyAudio(host, member, partyOpusTrackID)
	upstream.SetTranscodingEnabled(false)
	partyRequest[any](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 415, "unsupported_media")
	partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"opus-ogg"}), 200, "")
}

func TestPartyCancelsActiveAudio(t *testing.T) {
	for _, reason := range []string{"replace", "clear", "end", "member logout", "member revoke", "member removed", "entry removed", "host logout", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			fixture := newHarness(t)
			stopped := make(chan struct{}, 3)
			host := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/Audio/jf-track-101/stream" || r.Header.Get("Range") == partyTestProbe {
					fixture.app.FixtureHandler.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", "audio/mpeg")
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Length", "65536")
				_, _ = w.Write(make([]byte, 4096))
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				stopped <- struct{}{}
			}))
			host.login("Demo A", "fixture-usr-a", "audio-host")
			member := otherPartyBrowser(host)
			member.login("Demo B", "fixture-usr-b", "audio-member")
			room, path := setupPartyAudio(host, member, "jf-track-101", "jf-track-102")
			room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
				partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")
			current := partyAudioPath(path, room.Entries[0].ID)
			response := requestPartyAudio(t, member, http.MethodGet, current+partyAudioQuery([]string{"mp3"}, 0), "", "")
			defer response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatalf("open stream = %d", response.StatusCode)
			}
			switch reason {
			case "replace":
				// A pause/seek on the same entry leaves the existing response alive.
				room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
					partyAudioCommandFormats(room, 0, false, []string{"mp3"}), 200, "")
				select {
				case <-stopped:
					t.Fatal("pause closed the current audio")
				default:
				}
				partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
					partyAudioCommandFormats(room, 1, true, []string{"mp3"}), 200, "")
			case "clear":
				partyRequest[partySnapshot](host, http.MethodPut, path+"/playback", map[string]any{
					"entryId": nil, "playing": false, "positionMs": 0, "revision": room.Revision,
				}, 200, "")
			case "end":
				partyRequest[any](host, http.MethodDelete, path, nil, 204, "")
			case "member logout":
				partyRequest[any](member, http.MethodPost, "/api/v1/auth/logout", nil, 204, "")
			case "member revoke":
				member.revokeUpstream(t)
				partyRequest[any](member, http.MethodGet, path, nil, 401, "session_revoked")
			case "member removed":
				memberView := partyRequest[partySnapshot](member, http.MethodGet, path, nil, 200, "")
				partyRequest[any](host, http.MethodDelete, path+"/members/"+memberView.You, map[string]any{
					"revision": room.Revision,
				}, 204, "")
			case "entry removed":
				partyRequest[partySnapshot](host, http.MethodDelete, path+"/queue/"+room.Entries[0].ID, map[string]any{
					"revision": room.Revision,
				}, 200, "")
			case "host logout":
				partyRequest[any](host, http.MethodPost, "/api/v1/auth/logout", nil, 204, "")
			case "shutdown":
				host.app.StopPartyRooms()
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("active upstream request was not canceled")
			}
			if _, err := io.ReadAll(response.Body); err == nil {
				t.Fatal("interrupted body appeared to complete")
			}
			if reason != "member logout" && reason != "member revoke" {
				partyRequest[any](member, http.MethodGet, current, nil, 404, "not_found")
			}
		})
	}
}

func TestPartyCancelsProgressiveAudio(t *testing.T) {
	fixture := newHarness(t)
	started := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	host := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/Audio/jf-track-124/universal" {
			fixture.app.FixtureHandler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Content-Length", "65536")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 4096))
		w.(http.Flusher).Flush()
		started <- struct{}{}
		<-r.Context().Done()
		stopped <- struct{}{}
	}))
	host.login("Demo A", "fixture-usr-a", "progressive-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "progressive-member")
	room, path := setupPartyAudio(host, member, "jf-track-124")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")
	current := partyAudioPath(path, room.Entries[0].ID)
	response := requestPartyAudio(t, member, http.MethodGet, current+partyAudioQuery([]string{"mp3"}, 0), "", "")
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("open progressive stream = %d", response.StatusCode)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("progressive encode did not start")
	}
	partyRequest[any](host, http.MethodDelete, path, nil, 204, "")
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("room end did not cancel the progressive encode")
	}
	if _, err := io.ReadAll(response.Body); err == nil {
		t.Fatal("interrupted progressive body appeared to complete")
	}
}

func TestPartyAudioNegotiationFloodIsBounded(t *testing.T) {
	// Mirrors maxPartyAudioWorkPerMember in party_audio.go; the test asserts
	// the bounded behavior, not only the constant.
	const memberAllowance = 3
	fixture := newHarness(t)
	var block atomic.Bool
	started := make(chan struct{}, memberAllowance*2)
	release := make(chan struct{})
	host := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if block.Load() && strings.HasSuffix(r.URL.Path, "/PlaybackInfo") {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fixture.app.FixtureHandler.ServeHTTP(w, r)
	}))
	host.login("Demo A", "fixture-usr-a", "flood-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "flood-member")
	room, path := setupPartyAudio(host, member, "jf-track-101")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")

	block.Store(true)
	defer block.Store(false)
	target := path + "/entries/" + room.Entries[0].ID + "/audio" + partyAudioQuery([]string{"mp3"}, 0)
	type result struct {
		status int
		retry  string
	}
	results := make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func() {
			resp, err := member.client.Get(member.server.URL + target)
			if err != nil {
				results <- result{status: -1}
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			results <- result{status: resp.StatusCode, retry: resp.Header.Get("Retry-After")}
		}()
	}
	// Exactly the per-member allowance may reach the upstream check.
	var limited, admitted int
	deadline := time.After(2 * time.Second)
	for limited < 8-memberAllowance {
		select {
		case got := <-results:
			if got.status != http.StatusTooManyRequests {
				t.Fatalf("flood status = %d, want 429", got.status)
			}
			if got.retry == "" {
				t.Fatal("429 did not include Retry-After")
			}
			limited++
		case <-deadline:
			t.Fatalf("only %d flood requests were rejected", limited)
		}
	}
	close(release)
	for i := 0; i < memberAllowance; i++ {
		select {
		case got := <-results:
			if got.status != http.StatusOK {
				t.Fatalf("admitted negotiation status = %d, want 200", got.status)
			}
			admitted++
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d admitted negotiations completed", admitted)
		}
	}
	if admitted != memberAllowance {
		t.Fatalf("admitted = %d", admitted)
	}
}

func TestPartyAudioNegotiationCacheScope(t *testing.T) {
	host, upstream := newPartySeedHarness(t)
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "cache-member")
	peer := otherPartyBrowser(host)
	peer.login("Demo B", "fixture-usr-b", "cache-peer")
	room, path := setupPartyAudio(host, member, "jf-track-101", "jf-track-102")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")
	// The peer joins the same room after it exists.
	invite := partyRequest[partyInviteResponse](host, http.MethodPost, path+"/invite", map[string]any{}, 200, "")
	partyRequest[partySnapshot](peer, http.MethodPost, path+"/join", map[string]string{"invite": invite.Invite}, 200, "")
	room = partyRequest[partySnapshot](host, http.MethodGet, path, nil, 200, "")
	playbackInfo := func() int {
		count := 0
		for _, record := range upstream.Requests() {
			if strings.HasSuffix(record.Path, "/PlaybackInfo") {
				count++
			}
		}
		return count
	}
	entry := room.Entries[0].ID
	current := partyAudioPath(path, entry) + partyAudioQuery([]string{"mp3"}, 0)
	negotiate := path + "/entries/" + entry + "/audio" + partyAudioQuery([]string{"mp3"}, 0)

	before := playbackInfo()
	first := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate, nil, 200, "")
	afterFirst := playbackInfo()
	if afterFirst-before != 1 {
		t.Fatalf("first negotiation PlaybackInfo calls = %d, want 1", afterFirst-before)
	}
	second := partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate, nil, 200, "")
	if playbackInfo() != afterFirst {
		t.Fatalf("cached negotiation repeated PlaybackInfo (%d -> %d)", afterFirst, playbackInfo())
	}
	if first.Mode != second.Mode || first.ContentType != second.ContentType {
		t.Fatalf("cached plan changed: %+v -> %+v", first, second)
	}

	// The stream path keeps its live visibility and session checks but may
	// reuse the plan, so a HEAD does not start another PlaybackInfo request.
	head := requestPartyAudio(t, member, http.MethodHead, current, "", "")
	head.Body.Close()
	if head.StatusCode != 200 {
		t.Fatalf("cached stream HEAD = %d", head.StatusCode)
	}
	if playbackInfo() != afterFirst {
		t.Fatalf("cached stream HEAD repeated PlaybackInfo")
	}

	// Plans are never shared across members.
	beforePeer := playbackInfo()
	partyRequest[partyAudioPlanDTO](peer, http.MethodGet, negotiate, nil, 200, "")
	if playbackInfo()-beforePeer != 1 {
		t.Fatalf("peer negotiation reused another member's plan")
	}

	// A room change (playback re-selection) invalidates the cache.
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 1, true, []string{"mp3"}), 200, "")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		map[string]any{
			"entryId": room.Entries[0].ID, "playing": true, "positionMs": 0,
			"revision": room.Revision, "audioFormats": []string{"mp3"},
		}, 200, "")
	beforeRoom := playbackInfo()
	partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate, nil, 200, "")
	if playbackInfo()-beforeRoom != 1 {
		t.Fatalf("room change did not invalidate the cached plan")
	}

	// A membership change invalidates it too: leave and rejoin with the same
	// session, then negotiate again.
	memberView := partyRequest[partySnapshot](member, http.MethodGet, path, nil, 200, "")
	partyRequest[any](member, http.MethodDelete, path+"/members/me", map[string]any{
		"revision": memberView.Revision,
	}, 204, "")
	invite = partyRequest[partyInviteResponse](host, http.MethodPost, path+"/invite", map[string]any{}, 200, "")
	partyRequest[partySnapshot](member, http.MethodPost, path+"/join", map[string]string{"invite": invite.Invite}, 200, "")
	beforeJoin := playbackInfo()
	partyRequest[partyAudioPlanDTO](member, http.MethodGet, negotiate, nil, 200, "")
	if playbackInfo()-beforeJoin != 1 {
		t.Fatalf("membership change did not invalidate the cached plan")
	}
}

func TestPartyInvalidRangeReturns416(t *testing.T) {
	fixture := newHarness(t)
	var probes atomic.Int32
	var ignoreProbe atomic.Bool
	host := newPartyAudioHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ignoreProbe.Load() && strings.HasPrefix(r.URL.Path, "/Audio/") &&
			strings.HasSuffix(r.URL.Path, "/stream") &&
			r.Header.Get("Range") == partyTestProbe && probes.Add(1) > 1 {
			// The negotiation probe succeeded, then the upstream ignores the
			// range on the serving request and returns the whole file.
			w.Header().Set("Content-Type", "audio/mpeg")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", "4096")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(make([]byte, 4096))
			return
		}
		fixture.app.FixtureHandler.ServeHTTP(w, r)
	}))
	host.login("Demo A", "fixture-usr-a", "range-host")
	member := otherPartyBrowser(host)
	member.login("Demo B", "fixture-usr-b", "range-member")
	room, path := setupPartyAudio(host, member, "jf-track-101")
	room = partyRequest[partySnapshot](host, http.MethodPut, path+"/playback",
		partyAudioCommandFormats(room, 0, true, []string{"mp3"}), 200, "")
	current := partyAudioPath(path, room.Entries[0].ID) + partyAudioQuery([]string{"mp3"}, 0)
	// The host's selection already probed the source. Count only this
	// member's negotiation probe, then make the serving probe return 200.
	probes.Store(0)
	ignoreProbe.Store(true)
	defer ignoreProbe.Store(false)

	resp := requestPartyAudio(t, member, http.MethodGet, current, "wrong", "")
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("invalid range status = %d, want 416: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Range"); got != "bytes */4096" {
		t.Fatalf("416 Content-Range = %q", got)
	}
	if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("416 Accept-Ranges = %q", got)
	}
	if len(body) != 0 {
		t.Fatalf("416 body = %d bytes", len(body))
	}
}

func partyAudioQuery(formats []string, positionMs int64) string {
	query := url.Values{}
	if formats != nil {
		query.Set("formats", strings.Join(formats, ","))
	}
	query.Set("positionMs", strconv.FormatInt(positionMs, 10))
	return "?" + query.Encode()
}

func newPartyAudioHarness(t *testing.T, handler http.Handler) *harness {
	t.Helper()
	upstream := httptest.NewServer(handler)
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
	client.Timeout = 5 * time.Second
	return &harness{t: t, app: service, server: server, client: client, origin: testOrigin, fixtureURL: upstream.URL}
}

// newPartySeedHarness builds the app over the fake Jellyfin with one extra
// Opus track. The shared seed stays untouched; only this test's in-memory copy
// gains the source needed to prove direct Opus and per-member conversion.
func newPartySeedHarness(t *testing.T) (*harness, *fake.Handler) {
	t.Helper()
	seed, err := fake.LoadSeed(seedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	seed.Tracks = append(seed.Tracks, fake.Track{
		AppID: "trk-opus", UpstreamID: partyOpusTrackID, AlbumAppID: "alb-1", ArtistAppID: "art-1",
		Title: "Opus Room Test", Disc: 1, No: 7, DurationMs: 180000, GenreIDs: []string{"gen-1"},
		Playback: fake.Playback{
			Container: "ogg", Codec: "opus", BitrateKbps: 160, SampleRateHz: 48000,
			Channels: 2, Supported: true, ContentType: "audio/ogg",
		},
		MediaSourceID: partyOpusSource,
	})
	handler, err := fake.NewHandler(seed)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(handler)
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
	client.Timeout = 5 * time.Second
	h := &harness{t: t, app: service, server: server, client: client, origin: testOrigin, fixtureURL: upstream.URL}
	h.login("Demo A", "fixture-usr-a", "opus-host")
	return h, handler
}

func setupPartyAudio(host, member *harness, trackIDs ...string) (partySnapshot, string) {
	created := partyRequest[partyCreated](host, http.MethodPost, partyRoomsPath, nil, 201, "")
	path := partyRoomsPath + "/" + created.Room.ID
	room := partyRequest[partySnapshot](member, http.MethodPost, path+"/join", map[string]string{"invite": created.Invite}, 200, "")
	for _, upstreamID := range trackIDs {
		trackID := catalog.TrackID(catalog.LibraryID("jf-lib-music"), upstreamID)
		room = partyRequest[partySnapshot](host, http.MethodPost, path+"/queue", map[string]any{
			"trackId": trackID, "revision": room.Revision,
		}, 200, "")
	}
	return room, path
}

func partyAudioCommandFormats(room partySnapshot, index int, playing bool, formats []string) map[string]any {
	return map[string]any{
		"entryId": room.Entries[index].ID, "playing": playing, "positionMs": 123,
		"revision": room.Revision, "audioFormats": formats,
	}
}

func partyAudioPath(room, entry string) string {
	return room + "/entries/" + entry + "/stream"
}

func requestPartyAudio(t *testing.T, h *harness, method, path, byteRange, ifRange string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, h.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
		req.Header.Set("If-Range", ifRange)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
