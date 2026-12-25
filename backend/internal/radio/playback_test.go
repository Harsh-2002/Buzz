package radio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	authpkg "github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/playout"
)

type playbackFetcher struct {
	mu      sync.Mutex
	aac     []byte
	mp3     []byte
	nextMP3 []byte
	counts  map[audio.Profile]int
}

func (f *playbackFetcher) Fetch(_ context.Context, profile audio.Profile, item string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counts[profile]++
	if profile == audio.ProfileAAC {
		return f.aac, nil
	}
	if item == "jf_next" && f.nextMP3 != nil {
		return f.nextMP3, nil
	}
	return f.mp3, nil
}

func (f *playbackFetcher) count(profile audio.Profile) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[profile]
}

func syntheticAAC(segments int) []byte {
	frames := segments * audio.SegmentFrames
	out := make([]byte, 0, frames*16)
	for i := 0; i < frames; i++ {
		frameLen := 15
		frame := make([]byte, frameLen)
		frame[0] = 0xFF
		frame[1] = 0xF1
		frame[2] = 1<<6 | 4<<2
		frame[3] = 2 << 6
		frame[4] = byte((frameLen >> 3) & 0xFF)
		frame[5] = byte((frameLen&7)<<5) | 0x1F
		frame[6] = 0xFC
		out = append(out, frame...)
	}
	return out
}

func syntheticMP3(frames int) []byte {
	out := make([]byte, 0, frames*417)
	for i := 0; i < frames; i++ {
		frameLen := 144 * 128 * 1000 / 44100
		frame := make([]byte, frameLen)
		frame[0] = 0xFF
		frame[1] = 0xFB
		frame[2] = 9 << 4
		// main_data_begin = 0
		out = append(out, frame...)
	}
	return out
}

func startPlayback(t *testing.T, env *testEnv) (*playout.Engine, *playbackFetcher) {
	t.Helper()
	return startPlaybackFixture(t, env, false)
}

func startPlaybackFixture(t *testing.T, env *testEnv, withNext bool) (*playout.Engine, *playbackFetcher) {
	t.Helper()
	ctxDB := context.Background()
	now := time.Now().UTC().UnixMilli()
	if _, err := env.store.SQL().ExecContext(ctxDB, `
		INSERT INTO tracks(
			id, jellyfin_id, catalog_revision, media_revision, title, album_name,
			artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
		) VALUES('trk_play', 'jf_play', 'cat', 'media', 'Stream Track', 'Album',
			'["Artist"]', '["pop"]', 240000, 1, ?)`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.SQL().ExecContext(ctxDB, `
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('round_play', ?, ?, ?, 9216, 1, '{}')`, env.epoch, now, now+120000); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.SQL().ExecContext(ctxDB, `
		INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('entry_play', 'round_play', 'trk_play', 1, 0.5, 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.SQL().ExecContext(ctxDB, `
		INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json)
		VALUES('slot_play', ?, 0, 960000, ?, 'trk_play', 'entry_play', 'media', 'planned', '{}')`,
		env.epoch, now); err != nil {
		t.Fatal(err)
	}
	fetcher := &playbackFetcher{
		aac:    syntheticAAC(30),
		mp3:    syntheticMP3(3000),
		counts: make(map[audio.Profile]int),
	}
	options := playout.Options{
		InitialSegments: 18,
		Delay:           9500 * time.Millisecond,
		FetchTimeout:    2 * time.Second,
	}
	if withNext {
		if _, err := env.store.SQL().ExecContext(ctxDB, `
			INSERT INTO tracks(id, jellyfin_id, catalog_revision, media_revision, title, artists_json,
			                   genres_json, runtime_ms, catalog_active, last_seen_ms)
			VALUES('trk_next', 'jf_next', 'cat', 'next-media', 'Second Track', '["Other Artist"]', '["pop"]', 240000, 1, ?);
			INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
			VALUES('entry_next', 'round_play', 'trk_next', 2, 0.4, 0, '{}')`, now); err != nil {
			t.Fatal(err)
		}
		fetcher.aac = syntheticAAC(2)
		// Use different frame payloads so continuity requires opening the second rendition.
		fetcher.nextMP3 = syntheticMP3(3000)
		for i := 416; i < len(fetcher.nextMP3); i += 417 {
			fetcher.nextMP3[i] = 0x42
		}
		options.InitialSegments = 1
		options.Delay = 800 * time.Millisecond
	}
	engine, err := playout.New(env.store, fetcher, env.epoch, options)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if engine.PlaybackInfo().Ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !engine.PlaybackInfo().Ready {
		t.Fatalf("playback did not become ready: %s", engine.Status())
	}
	env.api.playout = engine
	env.handler = newHandler(env.api)
	return engine, fetcher
}

func TestMP3ResponseContinuesAcrossCommittedTrackBoundary(t *testing.T) {
	env := newTestEnv(t)
	_, fetcher := startPlaybackFixture(t, env, true)
	token, csrf, _ := env.login(t, "Continuity Listener")
	negotiation := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf, []byte(`{"transports":["mp3"]}`))
	if negotiation.Code != http.StatusOK {
		t.Fatalf("negotiate = %d %s", negotiation.Code, negotiation.Body.String())
	}
	var session playbackResponse
	if err := json.Unmarshal(negotiation.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(env.handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+session.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: authpkg.SessionCookieName, Value: token})
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	firstTrackFrames := 2 * audio.SegmentSamples / audio.MP3FrameSamples
	data := make([]byte, (firstTrackFrames+1)*417)
	if _, err := io.ReadFull(resp.Body, data); err != nil {
		t.Fatal(err)
	}
	if data[416] != 0 || data[len(data)-1] != 0x42 {
		t.Fatal("the same MP3 response did not contain both tracks")
	}
	if got := fetcher.count(audio.ProfileMP3); got != 2 {
		t.Errorf("MP3 fetch count = %d, want one per track", got)
	}
}

func TestFiftyListenersCanFetchAACWhileWriterIsBusy(t *testing.T) {
	env := newTestEnv(t)
	_, fetcher := startPlayback(t, env)
	type listener struct{ token, playlist string }
	listeners := make([]listener, 50)
	for i := range listeners {
		token, csrf, _ := env.login(t, fmt.Sprintf("Listener %d", i))
		response := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf, []byte(`{"transports":["aac-mse"]}`))
		var playback playbackResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &playback) != nil {
			t.Fatalf("playback negotiation returned %d", response.Code)
		}
		listeners[i] = listener{token, playback.URL}
	}

	writer, err := env.store.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.Exec("UPDATE tracks SET title = 'Uncommitted' WHERE id = 'trk_play'"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(env.handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	results := make(chan error, len(listeners))
	for _, listener := range listeners {
		go func() {
			fetch := func(path string) ([]byte, error) {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path, nil)
				if err != nil {
					return nil, err
				}
				req.AddCookie(&http.Cookie{Name: authpkg.SessionCookieName, Value: listener.token})
				response, err := server.Client().Do(req)
				if err != nil {
					return nil, err
				}
				defer response.Body.Close()
				if response.StatusCode != http.StatusOK {
					return nil, fmt.Errorf("unexpected status %d", response.StatusCode)
				}
				return io.ReadAll(response.Body)
			}
			playlist, err := fetch(listener.playlist)
			if err == nil {
				err = fmt.Errorf("playlist did not contain a segment")
				for _, line := range strings.Split(string(playlist), "\n") {
					if strings.HasPrefix(line, "/radio/live/") {
						var audio []byte
						audio, err = fetch(line)
						if err == nil && !bytes.HasPrefix(audio, []byte("ID3")) {
							err = fmt.Errorf("segment did not contain packed AAC")
						}
						break
					}
				}
			}
			results <- err
		}()
	}
	for range listeners {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if got := fetcher.count(audio.ProfileAAC); got != 1 {
		t.Errorf("AAC fetches = %d, want one shared rendition", got)
	}
}

func TestPlaybackNegotiatesAACAndServesHLS(t *testing.T) {
	env := newTestEnv(t)
	engine, fetcher := startPlayback(t, env)
	token, csrf, _ := env.login(t, "Listener")

	body := []byte(`{"transports":["aac-native","aac-mse","mp3"]}`)
	recorder := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("negotiate = %d %s", recorder.Code, recorder.Body.String())
	}
	var session playbackResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.Handle == "" {
		t.Fatal("AAC playback must issue a feedback handle")
	}
	if session.Transport != "aac-native" || !strings.HasPrefix(session.URL, "/radio/live/"+env.epoch+"/aac.m3u8?lease=") {
		t.Errorf("session = %+v", session)
	}
	leaseQuery := session.URL[strings.Index(session.URL, "=")+1:]
	if session.StartSample <= 0 || session.PrimingSamples != 0 || session.TargetDelayMs != 13500 {
		t.Errorf("anchors = %+v", session)
	}
	if got := fetcher.count(audio.ProfileAAC); got != 1 {
		t.Errorf("AAC fetches = %d", got)
	}

	playlist := request(t, env.handler, http.MethodGet, session.URL, nil, nil, token)
	if playlist.Code != http.StatusOK {
		t.Fatalf("playlist = %d %s", playlist.Code, playlist.Body.String())
	}
	if got := playlist.Header().Get("Content-Type"); got != "application/vnd.apple.mpegurl" {
		t.Errorf("content type = %q", got)
	}
	text := playlist.Body.String()
	for _, want := range []string{
		"#EXTM3U", "#EXT-X-VERSION:3", "#EXT-X-TARGETDURATION:3",
		"#EXT-X-MEDIA-SEQUENCE:", "#EXT-X-PROGRAM-DATE-TIME:",
		"#EXTINF:2.089796", "/radio/live/" + env.epoch + "/aac/",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("playlist missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "#EXT-X-ENDLIST") {
		t.Error("playlist contains ENDLIST")
	}
	var segmentPath string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "/radio/live/") {
			segmentPath = line
			break
		}
	}
	if segmentPath == "" {
		t.Fatal("no segment URL")
	}
	segment := request(t, env.handler, http.MethodGet, segmentPath, nil, nil, token)
	if segment.Code != http.StatusOK {
		t.Fatalf("segment = %d", segment.Code)
	}
	if got := segment.Header().Get("Content-Type"); got != "audio/aac" {
		t.Errorf("segment content type = %q", got)
	}
	if !bytes.HasPrefix(segment.Body.Bytes(), []byte("ID3")) {
		t.Error("segment does not start with ID3 timestamp")
	}
	probe := request(t, env.handler, http.MethodGet, segmentPath, nil,
		map[string]string{"Range": "bytes=0-1"}, token)
	if probe.Code != http.StatusPartialContent || probe.Body.String() != "ID" ||
		!strings.HasPrefix(probe.Header().Get("Content-Range"), "bytes 0-1/") {
		t.Errorf("segment range probe = %d %q %q", probe.Code, probe.Body.String(), probe.Header().Get("Content-Range"))
	}

	stateRecorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, token)
	var state stateResponse
	if err := json.Unmarshal(stateRecorder.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Clock.LiveSample <= 0 || state.Station.Status != "on_air" || state.Station.Listeners < 1 {
		t.Errorf("state = clock %+v station %+v", state.Clock, state.Station)
	}
	if got := engine.Listeners(); got < 1 {
		t.Errorf("listeners = %d", got)
	}

	gone := request(t, env.handler, http.MethodGet, "/radio/live/old-epoch/aac.m3u8", nil, nil, token)
	if gone.Code != http.StatusGone {
		t.Errorf("old epoch = %d", gone.Code)
	}
	missing := request(t, env.handler, http.MethodGet,
		"/radio/live/"+env.epoch+"/aac/999999.aac?lease="+leaseQuery, nil, nil, token)
	if missing.Code != http.StatusNotFound {
		t.Errorf("missing segment = %d", missing.Code)
	}
	noAuth := request(t, env.handler, http.MethodGet, session.URL, nil, nil, "")
	if noAuth.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated playlist = %d", noAuth.Code)
	}
}

func TestPlaybackRejectsMissingCSRFAndUnsupportedTransport(t *testing.T) {
	env := newTestEnv(t)
	startPlayback(t, env)
	token, csrf, _ := env.login(t, "Listener")

	noCSRF := request(t, env.handler, http.MethodPost, "/api/v1/radio/playback",
		[]byte(`{"transports":["aac-native"]}`), map[string]string{"Origin": testOrigin}, token)
	if noCSRF.Code != http.StatusForbidden {
		t.Errorf("no CSRF = %d", noCSRF.Code)
	}
	unsupported := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf,
		[]byte(`{"transports":["opus"]}`))
	if unsupported.Code != http.StatusNotAcceptable || decodeError(t, unsupported).Error.Code != "no_transport" {
		t.Errorf("unsupported = %d %s", unsupported.Code, unsupported.Body.String())
	}
}

func TestPlaybackMP3HandleAndStream(t *testing.T) {
	env := newTestEnv(t)
	_, fetcher := startPlayback(t, env)
	token, csrf, _ := env.login(t, "MP3 Listener")

	recorder := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf,
		[]byte(`{"transports":["mp3"],"prefer":"mp3"}`))
	if recorder.Code != http.StatusOK {
		t.Fatalf("mp3 negotiate = %d %s", recorder.Code, recorder.Body.String())
	}
	var session playbackResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if session.Transport != "mp3" || session.Handle == "" || !strings.Contains(session.URL, "/mp3/") {
		t.Fatalf("session = %+v", session)
	}

	statusRecorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/playback/"+session.Handle, nil, nil, token)
	if statusRecorder.Code != http.StatusOK {
		t.Fatalf("handle status = %d %s", statusRecorder.Code, statusRecorder.Body.String())
	}
	var status playout.MP3HandleStatus
	if err := json.Unmarshal(statusRecorder.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Handle != session.Handle || status.Transport != "mp3" {
		t.Errorf("status = %+v", status)
	}

	server := httptest.NewServer(env.handler)
	defer server.Close()
	req, _ := http.NewRequest(http.MethodGet, server.URL+session.URL, nil)
	req.AddCookie(&http.Cookie{Name: "__Host-radio", Value: token})
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("mp3 stream = %d %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "audio/mpeg" {
		t.Errorf("mp3 content type = %q", got)
	}
	buf := make([]byte, 4096)
	n, err := io.ReadFull(resp.Body, buf)
	if err != nil {
		t.Fatalf("read mp3: %v after %d", err, n)
	}
	if n < 1024 || !bytes.HasPrefix(buf, []byte{0xFF, 0xFB}) {
		t.Errorf("mp3 bytes = %d prefix=%x", n, buf[:4])
	}
	if got := fetcher.count(audio.ProfileMP3); got != 1 {
		t.Errorf("MP3 fetches = %d", got)
	}
	if got := fetcher.count(audio.ProfileAAC); got != 1 {
		t.Errorf("AAC fetches = %d", got)
	}
}

func TestPlaybackHLSReconnectReclaimsSessionLease(t *testing.T) {
	env := newTestEnv(t)
	engine, _ := startPlayback(t, env)
	token, csrf, _ := env.login(t, "Lease Listener")
	body := []byte(`{"transports":["aac-native"]}`)
	for i := 0; i < playout.HLSMaxPerSession; i++ {
		recorder := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf, body)
		if recorder.Code != http.StatusOK {
			t.Fatalf("lease %d = %d %s", i+1, recorder.Code, recorder.Body.String())
		}
	}
	// A tab reload, fallback or quick reconnect negotiates again before the
	// old lease idles out; the oldest session lease is reclaimed, not a 429.
	third := mutate(t, env, http.MethodPost, "/api/v1/radio/playback", token, csrf, body)
	if third.Code != http.StatusOK {
		t.Fatalf("reconnect lease = %d %s", third.Code, third.Body.String())
	}
	if got := engine.HLSLeaseCount(); got != playout.HLSMaxPerSession {
		t.Errorf("HLS leases after reconnect = %d, want %d", got, playout.HLSMaxPerSession)
	}
}
