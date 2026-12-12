package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestConcurrentPlaybackStartsShareRetryAndLeaveOneActiveSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	type result struct {
		start playbackStart
		err   error
		code  int
	}
	runStarts := func(bodies ...string) []playbackStart {
		t.Helper()
		ready := make(chan struct{})
		results := make(chan result, len(bodies))
		for _, body := range bodies {
			req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/v1/playback/start", bytes.NewBufferString(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Origin", h.origin)
			req.Header.Set("X-CSRF-Token", h.csrf)
			req.Header.Set("Content-Type", "application/json")
			go func() {
				<-ready
				resp, err := h.client.Do(req)
				if err != nil {
					results <- result{err: err}
					return
				}
				defer resp.Body.Close()
				var start playbackStart
				err = json.NewDecoder(resp.Body).Decode(&start)
				results <- result{start: start, err: err, code: resp.StatusCode}
			}()
		}
		close(ready)

		var starts []playbackStart
		for range bodies {
			got := <-results
			if got.err != nil || got.code != http.StatusOK || got.start.PlaySessionID == "" {
				t.Fatalf("concurrent start = %+v", got)
			}
			starts = append(starts, got.start)
		}
		return starts
	}

	const retry = `{"trackId":"trk-101","requestId":"same-request"}`
	retries := runStarts(retry, retry, retry, retry)
	for _, start := range retries {
		if start.PlaySessionID != retries[0].PlaySessionID {
			t.Fatalf("identical requests returned different sessions: %+v", retries)
		}
	}
	changes := runStarts(
		`{"trackId":"trk-102","requestId":"new-102"}`,
		`{"trackId":"trk-103","requestId":"new-103"}`,
	)
	ctx := context.Background()
	active, err := h.app.Store.ActivePlaySession(ctx, h.currentSession(t).ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, start := range append(changes, retries[0]) {
		saved, err := h.app.Store.GetPlaySession(ctx, start.PlaySessionID)
		if err != nil {
			t.Fatal(err)
		}
		wantRetired := start.PlaySessionID != active.ID
		if saved.Replaced != wantRetired || saved.Stopped != wantRetired {
			t.Fatalf("session %s: active = %s, replaced = %t, stopped = %t",
				saved.ID, active.ID, saved.Replaced, saved.Stopped)
		}
	}
}

func TestDelayedPlaybackStopKeepsNewerProgress(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	start := h.startPlayback(t, "trk-101")
	progress, _ := h.do(http.MethodPost, "/api/v1/playback/progress", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 3, "positionMs": 42000, "isPaused": false,
	})
	if progress.StatusCode != http.StatusNoContent {
		t.Fatalf("progress = %d", progress.StatusCode)
	}
	stopped, _ := h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 2, "positionMs": 12000,
	})
	if stopped.StatusCode != http.StatusNoContent {
		t.Fatalf("stop = %d", stopped.StatusCode)
	}
	play, err := h.app.Store.GetPlaySession(context.Background(), start.PlaySessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !play.Stopped || play.PositionMs != 42000 || play.Sequence != 3 {
		t.Fatalf("stale stop overwrote newer progress: %+v", play)
	}
}

func TestPlaybackSwapFailureKeepsPreviousSessionActive(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	start := h.startPlayback(t, "trk-101")
	session := h.currentSession(t)
	ctx := context.Background()
	_, err := h.app.Store.SwapPlaySession(ctx, store.PlayInput{
		ID: start.PlaySessionID, AppSessionID: session.ID, UserID: session.UserID,
		TrackID: "trk-102", StartedAt: time.Now(),
	})
	if err == nil {
		t.Fatal("duplicate session ID should fail the replacement")
	}
	active, err := h.app.Store.ActivePlaySession(ctx, session.ID)
	if err != nil || active.ID != start.PlaySessionID {
		t.Fatalf("failed replacement lost previous playback: %+v, %v", active, err)
	}
}

type playbackStart struct {
	TrackID        string `json:"trackId"`
	PlaySessionID  string `json:"playSessionId"`
	MediaSourceID  string `json:"mediaSourceId"`
	StreamURL      string `json:"streamUrl"`
	DurationMs     int64  `json:"durationMs"`
	PlayMethod     string `json:"playMethod"`
	RangeSupported bool   `json:"rangeSupported"`
	Replaced       bool   `json:"replaced"`
	Timebase       struct {
		ID             string `json:"id"`
		StartedAt      string `json:"startedAt"`
		BasePositionMs int64  `json:"basePositionMs"`
	} `json:"timebase"`
}

func (h *harness) currentSession(t *testing.T) *store.Session {
	t.Helper()
	parsed, err := url.Parse(h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	for _, cookie := range h.client.Jar.Cookies(parsed) {
		if cookie.Name == "__Host-music_session" {
			raw = cookie.Value
		}
	}
	if raw == "" {
		t.Fatal("session cookie missing")
	}
	session, err := h.app.Store.GetSession(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func (h *harness) revokeUpstream(t *testing.T) {
	t.Helper()
	base := h.fixtureURL
	if base == "" {
		base = h.app.FixtureURL
	}
	session := h.currentSession(t)
	req, _ := http.NewRequest(http.MethodPost, base+"/Sessions/Logout", nil)
	req.Header.Set("Authorization", mediaHeader(session.Token, session.DeviceID))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("upstream logout = %d", resp.StatusCode)
	}
}

func (h *harness) startPlayback(t *testing.T, trackID string) playbackStart {
	t.Helper()
	return h.startPlaybackRequest(t, map[string]any{"trackId": trackID})
}

func (h *harness) startPlaybackRequest(t *testing.T, body map[string]any) playbackStart {
	t.Helper()
	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start %v = %d: %s", body["trackId"], resp.StatusCode, string(data))
	}
	var start playbackStart
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	if start.PlaySessionID == "" || start.StreamURL == "" {
		t.Fatalf("start %v = %+v", body["trackId"], start)
	}
	return start
}

func TestPlaybackStartStreamProgressAndStop(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{
		"trackId": "trk-101", "positionMs": 0, "requestId": "req-1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d: %s", resp.StatusCode, string(data))
	}
	var start playbackStart
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	if start.TrackID != "trk-101" || start.MediaSourceID != "src-101" || !start.RangeSupported || start.PlayMethod != "DirectPlay" {
		t.Fatalf("start = %+v", start)
	}
	if strings.Contains(start.MediaSourceID, "jf-") {
		t.Fatal("upstream media source ID leaked in the app response")
	}
	if start.DurationMs != 214000 || start.StreamURL == "" || start.Timebase.ID == "" {
		t.Fatalf("start = %+v", start)
	}
	streamURL := h.server.URL + start.StreamURL
	req, _ := http.NewRequest(http.MethodGet, streamURL, nil)
	req.Header.Set("Range", "bytes=0-99")
	streamResp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(streamResp.Body)
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusPartialContent || len(body) != 100 {
		t.Fatalf("stream status=%d bytes=%d", streamResp.StatusCode, len(body))
	}
	contentRange := streamResp.Header.Get("Content-Range")
	if !strings.HasPrefix(contentRange, "bytes 0-99/") {
		t.Fatalf("Content-Range = %q", contentRange)
	}
	total := strings.TrimPrefix(contentRange, "bytes 0-99/")
	if total == "" || total == "0" {
		t.Fatalf("Content-Range total = %q", total)
	}
	etag := streamResp.Header.Get("ETag")
	if etag == "" {
		t.Fatal("missing stream ETag")
	}

	// HEAD mirrors the bodyless status and headers.
	req, _ = http.NewRequest(http.MethodHead, streamURL, nil)
	headResp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || headResp.Header.Get("Content-Length") != total {
		t.Fatalf("HEAD status=%d length=%q, want %s", headResp.StatusCode, headResp.Header.Get("Content-Length"), total)
	}

	progress := func(sequence, position int64) int {
		resp, _ := h.do(http.MethodPost, "/api/v1/playback/progress", h.csrf, map[string]any{
			"playSessionId": start.PlaySessionID, "sequence": sequence, "positionMs": position, "isPaused": false,
		})
		return resp.StatusCode
	}
	if status := progress(1, 1000); status != http.StatusNoContent {
		t.Fatalf("progress 1 = %d", status)
	}
	if status := progress(2, 5000); status != http.StatusNoContent {
		t.Fatalf("progress 2 = %d", status)
	}
	if status := progress(3, 2000); status != http.StatusNoContent {
		t.Fatalf("backward progress = %d", status)
	}
	if status := progress(3, 2000); status != http.StatusNoContent {
		t.Fatalf("duplicate progress = %d", status)
	}
	if status := progress(2, 3000); status != http.StatusConflict {
		t.Fatalf("older progress = %d, want 409", status)
	}

	resp, _ = h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 4, "positionMs": 214000, "completed": true,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("stop = %d", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 4, "positionMs": 214000, "completed": true,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("repeated stop = %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodGet, streamURL, nil)
	streamResp, err = h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusForbidden {
		t.Fatalf("stream after stop = %d, want 403", streamResp.StatusCode)
	}
}

func TestPlaybackProgressRevocationRevokesSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	start := h.startPlayback(t, "trk-101")
	h.revokeUpstream(t)

	resp, data := h.do(http.MethodPost, "/api/v1/playback/progress", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 1, "positionMs": 1000, "isPaused": false,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked progress = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "session_revoked" {
		t.Fatalf("revoked progress code = %q, want session_revoked", code)
	}
	if state := h.authState(); state.Authenticated {
		t.Fatalf("session survived revoked progress: %+v", state)
	}
}

func TestPlaybackStopRevocationRevokesSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	start := h.startPlayback(t, "trk-101")
	h.revokeUpstream(t)

	resp, data := h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 2, "positionMs": 1000, "completed": false,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked stop = %d, want 401: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "session_revoked" {
		t.Fatalf("revoked stop code = %q, want session_revoked", code)
	}
	if state := h.authState(); state.Authenticated {
		t.Fatalf("session survived revoked stop: %+v", state)
	}
}

func TestDirectStreamRechecksCachedTrackVisibility(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	session := h.currentSession(t)

	const playID = "ps_visibility"
	err := h.app.Store.CreatePlaySession(context.Background(), store.PlayInput{
		ID:                    playID,
		AppSessionID:          session.ID,
		UserID:                session.UserID,
		TrackID:               "trk-999",
		UpstreamTrackID:       "jf-track-101",
		UpstreamMediaSourceID: "jf-source-101",
		AppMediaSourceID:      "src-101",
		UpstreamPlaySessionID: "sess-visibility",
		TimebaseID:            "tb_visibility",
		RequestID:             "req-visibility",
		StartedAt:             time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, data := h.do(http.MethodGet, "/api/v1/tracks/trk-999/stream?ps="+playID, "", nil)
	if resp.StatusCode != http.StatusGone {
		t.Fatalf("stale direct stream = %d, want 410: %s", resp.StatusCode, string(data))
	}
	if code := errorCode(t, data); code != "track_unavailable" {
		t.Fatalf("stale direct stream code = %q, want track_unavailable", code)
	}
}

func TestPlaybackUnsupportedWhenTranscodingIsUnavailable(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	// The fake still exposes an ALAC source, but no encoder. PlaybackInfo must
	// stop advertising a transcode the upstream cannot deliver.
	h.app.FixtureHandler.SetTranscodingEnabled(false)

	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{"trackId": "trk-124"})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported status = %d: %s", resp.StatusCode, string(data))
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &errBody); err != nil {
		t.Fatal(err)
	}
	if errBody.Error.Code != "unsupported_media" {
		t.Fatalf("unsupported code = %q", errBody.Error.Code)
	}
	if strings.Contains(string(data), "jf-") || strings.Contains(string(data), "ApiKey") {
		t.Fatalf("upstream detail leaked in the error: %s", string(data))
	}
}

func TestPlaybackReplacesDirectSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{"trackId": "trk-101"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first start = %d", resp.StatusCode)
	}
	var first playbackStart
	if err := json.Unmarshal(data, &first); err != nil {
		t.Fatal(err)
	}
	resp, data = h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{"trackId": "trk-102"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second start = %d: %s", resp.StatusCode, string(data))
	}
	var second playbackStart
	if err := json.Unmarshal(data, &second); err != nil {
		t.Fatal(err)
	}
	if !second.Replaced {
		t.Fatal("replacement was not reported")
	}
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+first.StreamURL, nil)
	oldStream, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	oldStream.Body.Close()
	if oldStream.StatusCode != http.StatusConflict {
		t.Fatalf("replaced stream = %d, want 409", oldStream.StatusCode)
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": first.PlaySessionID, "sequence": 1, "positionMs": 1000, "completed": false,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("replaced stop = %d, want 204", resp.StatusCode)
	}
}

func TestPlaybackReconnectCallsOneUpstreamStart(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{"trackId": "trk-101", "requestId": "req-reconnect"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start = %d", resp.StatusCode)
	}
	var start playbackStart
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		req, _ := http.NewRequest(http.MethodGet, h.server.URL+start.StreamURL, nil)
		streamResp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		streamResp.Body.Close()
		if streamResp.StatusCode != http.StatusOK {
			t.Fatalf("reconnect stream %d status = %d", i, streamResp.StatusCode)
		}
	}
	// A repeated start with the same request ID is idempotent and must not call
	// PlaybackInfo again.
	resp, data = h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{"trackId": "trk-101", "requestId": "req-reconnect"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent start = %d", resp.StatusCode)
	}
	var again playbackStart
	if err := json.Unmarshal(data, &again); err != nil {
		t.Fatal(err)
	}
	if again.PlaySessionID != start.PlaySessionID || again.Replaced {
		t.Fatalf("idempotent start changed session: %+v", again)
	}
	count := 0
	for _, request := range h.app.FixtureHandler.Requests() {
		if request.Path == "/Items/jf-track-101/PlaybackInfo" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("upstream PlaybackInfo count = %d, want 1", count)
	}
	if !strings.HasPrefix(start.MediaSourceID, "src-") {
		t.Fatalf("media source = %q, want app src-*", start.MediaSourceID)
	}
}

func TestPlaybackPositionUpperBounds(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-bounds")
	start := h.startPlayback(t, "trk-101")
	const tooLarge = int64(1<<63-1)/10_000 + 1
	for _, route := range []string{"/api/v1/playback/progress", "/api/v1/playback/stop"} {
		resp, data := h.do(http.MethodPost, route, h.csrf, map[string]any{
			"playSessionId": start.PlaySessionID, "sequence": 1, "positionMs": tooLarge,
		})
		if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_range" {
			t.Fatalf("%s out-of-range position = %d: %s", route, resp.StatusCode, data)
		}
	}
	// A rejected large value must not end or corrupt the play session.
	resp, _ := h.do(http.MethodPost, "/api/v1/playback/progress", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 1, "positionMs": 1000, "isPaused": false,
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("progress after rejected bound = %d", resp.StatusCode)
	}
}
