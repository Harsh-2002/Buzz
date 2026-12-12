package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestCanceledPlaybackReportDoesNotLeaveReusableSession(t *testing.T) {
	base := newHarness(t)
	var reports atomic.Int32
	firstReport := make(chan struct{})
	upstream := &progressiveUpstream{
		base: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/Sessions/Playing" && reports.Add(1) == 1 {
				_, _ = io.Copy(io.Discard, r.Body)
				close(firstReport)
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
					w.WriteHeader(http.StatusGatewayTimeout)
				}
				return
			}
			base.app.FixtureHandler.ServeHTTP(w, r)
		}),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstream)
	h.login("Demo A", "fixture-usr-a", "device-a")
	trackID := projectedTrackID(t, h, "Glass Meridian")
	body := map[string]any{"trackId": trackID, "requestId": "cancel-and-retry"}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.server.URL+"/api/v1/playback/start", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", h.origin)
	req.Header.Set("X-CSRF-Token", h.csrf)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if response, err := h.client.Do(req); err == nil {
			response.Body.Close()
		}
	}()
	select {
	case <-firstReport:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("start did not reach the Jellyfin playing report")
	}
	<-done
	h.startPlaybackRequest(t, body)
	if got := reports.Load(); got != 2 {
		t.Fatalf("playing reports = %d, want canceled report and fresh retry", got)
	}
}

const testMaxProgressiveStreams = 4

type progressiveUpstream struct {
	base        http.Handler
	first       []byte
	rest        []byte
	started     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

func (p *progressiveUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/Audio/jf-track-124/universal" {
		p.base.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Accept-Ranges", "none")
	w.WriteHeader(http.StatusOK)
	if len(p.first) > 0 {
		_, _ = w.Write(p.first)
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	if p.started != nil {
		p.started <- struct{}{}
	}
	<-p.release
	if len(p.rest) > 0 {
		_, _ = w.Write(p.rest)
	}
}

func (p *progressiveUpstream) unblock() {
	p.releaseOnce.Do(func() { close(p.release) })
}

func projectedTrackID(t *testing.T, h *harness, title string) string {
	t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/tracks?limit=100", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tracks = %d: %s", resp.StatusCode, string(data))
	}
	var tracks struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &tracks); err != nil {
		t.Fatal(err)
	}
	for _, item := range tracks.Items {
		if item.Title == title {
			return item.ID
		}
	}
	t.Fatalf("track %q was not projected", title)
	return ""
}

func newProgressiveHarness(t *testing.T, base *harness, upstreamHandler *progressiveUpstream) *harness {
	t.Helper()
	upstream := httptest.NewServer(upstreamHandler)
	service, err := app.New(config.Config{
		DataDir:      t.TempDir(),
		JellyfinURL:  upstream.URL,
		PublicOrigin: testOrigin,
	})
	if err != nil {
		upstream.Close()
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(service.Handler)
	jar, _ := cookiejar.New(nil)
	client := server.Client()
	client.Jar = jar
	client.Timeout = 10 * time.Second
	h := &harness{t: t, app: service, server: server, client: client, origin: testOrigin, fixtureURL: upstream.URL}
	t.Cleanup(func() {
		upstreamHandler.unblock()
		server.Close()
		_ = service.Close()
		upstream.Close()
	})
	return h
}

func TestPlaybackProgressiveFallbackStreamsMP3(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	h.app.FixtureHandler.SetTranscodeDelay(20 * time.Millisecond)

	start := h.startPlayback(t, "trk-124")
	if start.PlayMethod != "Transcode" || start.MediaSourceID != "stream-mp3" || start.RangeSupported {
		t.Fatalf("progressive start = %+v", start)
	}
	if start.Timebase.BasePositionMs != 0 || start.DurationMs != 205000 {
		t.Fatalf("progressive timebase = %+v duration=%d", start.Timebase, start.DurationMs)
	}
	streamURL := h.server.URL + start.StreamURL
	readStream := func(method, rangeHeader string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, streamURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return resp, body
	}

	resp, body := readStream(http.MethodGet, "")
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("progressive stream status=%d bytes=%d", resp.StatusCode, len(body))
	}
	if contentType := resp.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "audio/mpeg") {
		t.Fatalf("progressive content type = %q", contentType)
	}
	if resp.Header.Get("Accept-Ranges") != "none" || resp.Header.Get("Content-Range") != "" {
		t.Fatalf("progressive range headers = %+v", resp.Header)
	}

	// Universal MP3 is not byte-seekable. A Range request must not be answered
	// with a fake 206 or a Content-Range.
	rangeResp, rangeBody := readStream(http.MethodGet, "bytes=0-99")
	if rangeResp.StatusCode != http.StatusOK || len(rangeBody) != len(body) ||
		rangeResp.Header.Get("Content-Range") != "" || rangeResp.Header.Get("Accept-Ranges") != "none" {
		t.Fatalf("progressive Range status=%d bytes=%d headers=%+v",
			rangeResp.StatusCode, len(rangeBody), rangeResp.Header)
	}

	headResp, headBody := readStream(http.MethodHead, "")
	if headResp.StatusCode != http.StatusOK || len(headBody) != 0 ||
		!strings.HasPrefix(headResp.Header.Get("Content-Type"), "audio/mpeg") ||
		headResp.Header.Get("Accept-Ranges") != "none" {
		t.Fatalf("progressive HEAD status=%d bytes=%d headers=%+v",
			headResp.StatusCode, len(headBody), headResp.Header)
	}
	universalCount := func() int {
		count := 0
		for _, request := range h.app.FixtureHandler.Requests() {
			if request.Path == "/Audio/jf-track-124/universal" {
				count++
			}
		}
		return count
	}
	if count := universalCount(); count != 2 {
		t.Fatalf("HEAD started an encoding job: universal requests = %d, want 2", count)
	}

	universal := false
	audioCodec, container, sourceID, startTicks := "", "", "", ""
	for _, request := range h.app.FixtureHandler.Requests() {
		if request.Path != "/Audio/jf-track-124/universal" {
			continue
		}
		universal = true
		audioCodec = request.Query.Get("audioCodec")
		container = request.Query.Get("transcodingContainer")
		sourceID = request.Query.Get("mediaSourceId")
		startTicks = request.Query.Get("startTimeTicks")
	}
	if !universal || audioCodec != "mp3" || container != "mp3" ||
		sourceID != "jf-source-124" || startTicks != "" {
		t.Fatalf("universal request = found:%v codec:%q container:%q source:%q start:%q",
			universal, audioCodec, container, sourceID, startTicks)
	}

	reported := false
	for _, report := range h.app.FixtureHandler.Reports() {
		if report.Kind == "start" && report.ItemID == "jf-track-124" &&
			report.MediaSourceID == "jf-source-124" && report.PlayMethod == "Transcode" {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("progressive playback was not reported: %+v", h.app.FixtureHandler.Reports())
	}

	// Another account cannot reuse the stream URL.
	jar, _ := cookiejar.New(nil)
	bClient := &http.Client{Transport: h.client.Transport, Jar: jar}
	b := &harness{t: t, app: h.app, server: h.server, client: bClient, origin: h.origin}
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, _ = b.do(http.MethodGet, start.StreamURL, "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign progressive stream = %d, want 403", resp.StatusCode)
	}

	// Falling back for playback does not make a non-MP3 source downloadable.
	resp, _ = h.do(http.MethodGet, "/api/v1/downloads/tracks/trk-124", "", nil)
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("non-MP3 download status = %d, want 415", resp.StatusCode)
	}
}

func TestPlaybackProgressiveSeekUsesAbsoluteTime(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	const requestID = "req-progressive-seek"

	first := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-124", "positionMs": 120000, "requestId": requestID,
	})
	if first.PlayMethod != "Transcode" || first.RangeSupported || first.Timebase.BasePositionMs != 120000 {
		t.Fatalf("first seek start = %+v", first)
	}
	queryFor := func(start playbackStart) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, h.server.URL+start.StreamURL, nil)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("seek stream = %d, want 200", resp.StatusCode)
		}
		startTicks := ""
		for _, request := range h.app.FixtureHandler.Requests() {
			if request.Path == "/Audio/jf-track-124/universal" {
				startTicks = request.Query.Get("startTimeTicks")
			}
		}
		return startTicks
	}
	if got := queryFor(first); got != "1200000000" {
		t.Fatalf("first startTimeTicks = %q, want 1200000000", got)
	}
	if got := queryFor(first); got != "1200000000" {
		t.Fatalf("reconnect startTimeTicks = %q, want 1200000000", got)
	}

	// An identical retry is idempotent and does not mint a second session.
	again := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-124", "positionMs": 120000, "requestId": requestID,
	})
	if again.PlaySessionID != first.PlaySessionID || again.Replaced {
		t.Fatalf("idempotent progressive start = %+v", again)
	}

	// A seek is a new absolute-position start with the same request identity.
	second := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-124", "positionMs": 130000, "requestId": requestID,
	})
	if second.PlaySessionID == first.PlaySessionID || !second.Replaced || second.Timebase.BasePositionMs != 130000 {
		t.Fatalf("seek start = %+v", second)
	}
	if got := queryFor(second); got != "1300000000" {
		t.Fatalf("second startTimeTicks = %q, want 1300000000", got)
	}
	resp, _ := h.do(http.MethodGet, first.StreamURL, "", nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("replaced progressive stream = %d, want 409", resp.StatusCode)
	}

	playbackInfo := 0
	for _, request := range h.app.FixtureHandler.Requests() {
		if request.Path == "/Items/jf-track-124/PlaybackInfo" {
			playbackInfo++
		}
	}
	if playbackInfo != 2 {
		t.Fatalf("PlaybackInfo count = %d, want 2", playbackInfo)
	}
	starts := 0
	for _, report := range h.app.FixtureHandler.Reports() {
		if report.Kind == "start" && report.ItemID == "jf-track-124" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("upstream start reports = %d, want 2", starts)
	}

	resp, data := h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{
		"trackId": "trk-124", "positionMs": -1,
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_range" {
		t.Fatalf("negative position = %d %s", resp.StatusCode, string(data))
	}
	resp, data = h.do(http.MethodPost, "/api/v1/playback/start", h.csrf, map[string]any{
		"trackId": "trk-124", "positionMs": int64(1) << 62,
	})
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, data) != "invalid_range" {
		t.Fatalf("oversized position = %d %s", resp.StatusCode, string(data))
	}
}

func TestPlaybackCompatibleRetryReplacesClaimedNative(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	const requestID = "req-compatible-retry"

	direct := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "audioFormats": []string{"mp3"},
	})
	if direct.PlayMethod != "DirectPlay" || !direct.RangeSupported {
		t.Fatalf("native start = %+v", direct)
	}

	// Repeating the same declared format is idempotent.
	same := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "audioFormats": []string{"mp3"},
	})
	if same.PlaySessionID != direct.PlaySessionID || same.Replaced {
		t.Fatalf("same-format retry = %+v", same)
	}

	// One downgrade request must replace the rejected native session even when
	// the request identity and position are unchanged.
	downgrade := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "preferCompatible": true,
	})
	if downgrade.PlaySessionID == direct.PlaySessionID || !downgrade.Replaced ||
		downgrade.PlayMethod != "Transcode" || downgrade.RangeSupported || downgrade.MediaSourceID != "stream-mp3" {
		t.Fatalf("compatible retry = %+v", downgrade)
	}
}

func TestPlaybackProgressiveStreamsFirstBytesBeforeCompletion(t *testing.T) {
	base := newHarness(t)
	upstreamHandler := &progressiveUpstream{
		base:    base.app.FixtureHandler,
		first:   []byte("FIRST"),
		rest:    []byte("SECOND"),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstreamHandler)
	h.login("Demo A", "fixture-usr-a", "device-stream")
	trackID := projectedTrackID(t, h, "Signal Moss")
	start := h.startPlaybackRequest(t, map[string]any{"trackId": trackID})
	if start.PlayMethod != "Transcode" {
		t.Fatalf("start = %+v", start)
	}
	streamResp, err := h.client.Get(h.server.URL + start.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	defer streamResp.Body.Close()
	first := make([]byte, len(upstreamHandler.first))
	firstRead := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(streamResp.Body, first)
		firstRead <- err
	}()
	select {
	case err := <-firstRead:
		if err != nil {
			t.Fatalf("first bytes: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not flush its first bytes before upstream completion")
	}
	if string(first) != "FIRST" {
		t.Fatalf("first bytes = %q", string(first))
	}
	upstreamHandler.unblock()
	rest, err := io.ReadAll(streamResp.Body)
	if err != nil {
		t.Fatalf("rest: %v", err)
	}
	if string(rest) != "SECOND" {
		t.Fatalf("rest = %q", string(rest))
	}
}

func TestPlaybackStopCancelsProgressiveStream(t *testing.T) {
	base := newHarness(t)
	upstreamHandler := &progressiveUpstream{
		base:    base.app.FixtureHandler,
		first:   []byte("FIRST"),
		rest:    []byte("SECOND"),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstreamHandler)
	h.login("Demo A", "fixture-usr-a", "device-cancel")
	trackID := projectedTrackID(t, h, "Signal Moss")
	start := h.startPlaybackRequest(t, map[string]any{"trackId": trackID})
	if start.PlayMethod != "Transcode" {
		t.Fatalf("start = %+v", start)
	}
	streamResp, err := h.client.Get(h.server.URL + start.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	first := make([]byte, 1)
	if _, err := io.ReadFull(streamResp.Body, first); err != nil {
		streamResp.Body.Close()
		t.Fatalf("first byte: %v", err)
	}
	resp, data := h.do(http.MethodPost, "/api/v1/playback/stop", h.csrf, map[string]any{
		"playSessionId": start.PlaySessionID, "sequence": 1, "positionMs": 0, "completed": false,
	})
	if resp.StatusCode != http.StatusNoContent {
		streamResp.Body.Close()
		t.Fatalf("stop = %d: %s", resp.StatusCode, string(data))
	}
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, streamResp.Body)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("progressive stream survived its stop")
	}
	streamResp.Body.Close()
}

func TestPlaybackReplacementCancelsProgressiveStream(t *testing.T) {
	base := newHarness(t)
	upstreamHandler := &progressiveUpstream{
		base:    base.app.FixtureHandler,
		first:   []byte("FIRST"),
		rest:    []byte("SECOND"),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstreamHandler)
	h.login("Demo A", "fixture-usr-a", "device-replace")
	alacID := projectedTrackID(t, h, "Signal Moss")
	mp3ID := projectedTrackID(t, h, "Glass Meridian")
	start := h.startPlaybackRequest(t, map[string]any{"trackId": alacID})
	streamResp, err := h.client.Get(h.server.URL + start.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(streamResp.Body, make([]byte, 1)); err != nil {
		streamResp.Body.Close()
		t.Fatalf("first byte: %v", err)
	}
	next := h.startPlaybackRequest(t, map[string]any{"trackId": mp3ID, "requestId": "req-replace"})
	if next.PlayMethod != "DirectPlay" {
		streamResp.Body.Close()
		t.Fatalf("replacement start = %+v", next)
	}
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, streamResp.Body)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("progressive stream survived replacement")
	}
	streamResp.Body.Close()
}

func TestLogoutCancelsProgressiveStream(t *testing.T) {
	base := newHarness(t)
	upstreamHandler := &progressiveUpstream{
		base:    base.app.FixtureHandler,
		first:   []byte("FIRST"),
		rest:    []byte("SECOND"),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstreamHandler)
	h.login("Demo A", "fixture-usr-a", "device-revoke")
	alacID := projectedTrackID(t, h, "Signal Moss")
	start := h.startPlaybackRequest(t, map[string]any{"trackId": alacID})
	streamResp, err := h.client.Get(h.server.URL + start.StreamURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(streamResp.Body, make([]byte, 1)); err != nil {
		streamResp.Body.Close()
		t.Fatalf("first byte: %v", err)
	}
	resp, data := h.do(http.MethodPost, "/api/v1/auth/logout", h.csrf, nil)
	if resp.StatusCode != http.StatusNoContent {
		streamResp.Body.Close()
		t.Fatalf("logout = %d: %s", resp.StatusCode, string(data))
	}
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, streamResp.Body)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("progressive stream survived logout")
	}
	streamResp.Body.Close()
}

func TestProgressiveCapacityDoesNotStarveDirectPlayback(t *testing.T) {
	base := newHarness(t)
	upstreamHandler := &progressiveUpstream{
		base:    base.app.FixtureHandler,
		first:   []byte("FIRST"),
		rest:    []byte("SECOND"),
		started: make(chan struct{}, testMaxProgressiveStreams),
		release: make(chan struct{}),
	}
	h := newProgressiveHarness(t, base, upstreamHandler)
	h.login("Demo A", "fixture-usr-a", "device-capacity")
	alacID := projectedTrackID(t, h, "Signal Moss")
	mp3ID := projectedTrackID(t, h, "Glass Meridian")
	session := h.currentSession(t)
	now := time.Now().UTC()

	var parked []*http.Response
	t.Cleanup(func() {
		for _, resp := range parked {
			resp.Body.Close()
		}
	})
	for index := 0; index < testMaxProgressiveStreams; index++ {
		playID := fmt.Sprintf("ps_park_%d", index)
		err := h.app.Store.CreatePlaySession(context.Background(), store.PlayInput{
			ID:                    playID,
			AppSessionID:          session.ID,
			UserID:                session.UserID,
			TrackID:               alacID,
			UpstreamTrackID:       "jf-track-124",
			UpstreamMediaSourceID: "jf-source-124",
			AppMediaSourceID:      "stream-mp3",
			UpstreamPlaySessionID: fmt.Sprintf("sess-park-%d", index),
			TimebaseID:            fmt.Sprintf("tb_park_%d", index),
			RequestID:             fmt.Sprintf("req_park_%d", index),
			StartedAt:             now,
		})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := h.client.Get(h.server.URL + "/api/v1/tracks/" + alacID + "/stream?ps=" + playID)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("parked progressive %d = %d", index, resp.StatusCode)
		}
		parked = append(parked, resp)
	}
	for index := 0; index < testMaxProgressiveStreams; index++ {
		select {
		case <-upstreamHandler.started:
		case <-time.After(2 * time.Second):
			t.Fatalf("progressive stream %d did not start", index)
		}
	}

	direct := "ps_direct_capacity"
	err := h.app.Store.CreatePlaySession(context.Background(), store.PlayInput{
		ID:                    direct,
		AppSessionID:          session.ID,
		UserID:                session.UserID,
		TrackID:               mp3ID,
		UpstreamTrackID:       "jf-track-101",
		UpstreamMediaSourceID: "jf-source-101",
		AppMediaSourceID:      "src-101",
		UpstreamPlaySessionID: "sess-direct",
		TimebaseID:            "tb_direct",
		RequestID:             "req_direct",
		StartedAt:             now,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.client.Get(h.server.URL + "/api/v1/tracks/" + mp3ID + "/stream?ps=" + direct)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("direct stream with parked progressives = %d, %d bytes", resp.StatusCode, len(body))
	}
	upstreamHandler.unblock()
}

func TestPlaybackProgressiveNearEndClampsBase(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	const requestID = "req-progressive-end"

	start := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-124", "positionMs": 204000, "requestId": requestID,
	})
	if start.PlayMethod != "Transcode" || start.RangeSupported || start.Timebase.BasePositionMs != 200000 {
		t.Fatalf("near-end progressive start = %+v", start)
	}
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+start.StreamURL, nil)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	startTicks := ""
	for _, request := range h.app.FixtureHandler.Requests() {
		if request.Path == "/Audio/jf-track-124/universal" {
			startTicks = request.Query.Get("startTimeTicks")
		}
	}
	if startTicks != "2000000000" {
		t.Fatalf("near-end startTimeTicks = %q, want 2000000000", startTicks)
	}

	again := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-124", "positionMs": 204000, "requestId": requestID,
	})
	if again.PlaySessionID != start.PlaySessionID || again.Replaced {
		t.Fatalf("near-end retry = %+v", again)
	}

	direct := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "positionMs": 213999, "requestId": "req-direct-end",
	})
	if direct.PlayMethod != "DirectPlay" || !direct.RangeSupported || direct.Timebase.BasePositionMs != 213999 {
		t.Fatalf("near-end direct start = %+v", direct)
	}
}

func TestPlaybackCompatibleToNativeSameRequestReplaces(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	const requestID = "req-compatible-native"

	forced := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "preferCompatible": true,
	})
	if forced.PlayMethod != "Transcode" || forced.RangeSupported {
		t.Fatalf("forced compatible start = %+v", forced)
	}
	again := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "preferCompatible": true,
	})
	if again.PlaySessionID != forced.PlaySessionID || again.Replaced {
		t.Fatalf("forced compatible retry = %+v", again)
	}

	native := h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "audioFormats": []string{"mp3"},
	})
	if native.PlaySessionID == forced.PlaySessionID || !native.Replaced ||
		native.PlayMethod != "DirectPlay" || !native.RangeSupported ||
		native.MediaSourceID != "src-101" {
		t.Fatalf("native retry = %+v", native)
	}
	again = h.startPlaybackRequest(t, map[string]any{
		"trackId": "trk-101", "requestId": requestID, "audioFormats": []string{"mp3"},
	})
	if again.PlaySessionID != native.PlaySessionID || again.Replaced {
		t.Fatalf("native idempotent retry = %+v", again)
	}
}

func TestPlaybackAudioFormatsNegotiation(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	cases := []struct {
		name           string
		body           map[string]any
		method         string
		rangeSupported bool
	}{
		{"legacy default", map[string]any{"trackId": "trk-101"}, "DirectPlay", true},
		{"mp3", map[string]any{"trackId": "trk-101", "audioFormats": []string{"mp3"}}, "DirectPlay", true},
		{"empty declarations", map[string]any{"trackId": "trk-101", "audioFormats": []string{}}, "Transcode", false},
		{"unsupported native", map[string]any{"trackId": "trk-101", "audioFormats": []string{"flac"}}, "Transcode", false},
		{"unknown token", map[string]any{"trackId": "trk-101", "audioFormats": []string{"bogus"}}, "Transcode", false},
		{"prefer compatible", map[string]any{
			"trackId": "trk-101", "audioFormats": []string{"mp3"}, "preferCompatible": true,
		}, "Transcode", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := h.startPlaybackRequest(t, tc.body)
			if start.PlayMethod != tc.method || start.RangeSupported != tc.rangeSupported {
				t.Fatalf("start = %+v, want method=%s range=%v", start, tc.method, tc.rangeSupported)
			}
			if tc.method == "DirectPlay" && !strings.HasPrefix(start.MediaSourceID, "src-") {
				t.Fatalf("direct media source = %q", start.MediaSourceID)
			}
			if tc.method == "Transcode" && start.MediaSourceID != "stream-mp3" {
				t.Fatalf("transcode media source = %q", start.MediaSourceID)
			}
		})
	}
}
