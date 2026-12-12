package radio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	authpkg "github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const testOrigin = "https://radio.test"

type testEnv struct {
	handler     http.Handler
	api         *api
	store       *store.Store
	authService *authpkg.Service
	epoch       string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := bytes.Repeat([]byte{0x33}, 32)
	service, err := authpkg.New(st, key)
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	env := &testEnv{
		store:       st,
		authService: service,
		epoch:       "epoch-test",
	}
	env.api = &api{
		store:        st,
		auth:         service,
		epoch:        env.epoch,
		publicOrigin: testOrigin,
		logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	env.handler = newHandler(env.api)
	return env
}

func (e *testEnv) login(t *testing.T, _ string) (string, string, store.User) {
	t.Helper()
	result, err := e.authService.CreateGuest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return result.SessionToken, result.CSRFToken, result.User
}

func request(t *testing.T, handler http.Handler, method, target string, body []byte, headers map[string]string, sessionToken string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if sessionToken != "" {
		req.AddCookie(&http.Cookie{Name: authpkg.SessionCookieName, Value: sessionToken})
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func decodeError(t *testing.T, recorder *httptest.ResponseRecorder) errorEnvelope {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
	}
	return envelope
}

func TestUnauthenticatedRoutes(t *testing.T) {
	env := newTestEnv(t)
	for _, target := range []string{"/api/v1/radio/state", "/api/v1/radio/time", "/api/v1/radio/events"} {
		recorder := request(t, env.handler, http.MethodGet, target, nil, nil, "")
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", target, recorder.Code)
		}
		if got := decodeError(t, recorder).Error.Code; got != "unauthenticated" {
			t.Errorf("%s error = %q", target, got)
		}
	}
	recorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/not-found", nil, nil, "")
	if recorder.Code != http.StatusNotFound {
		t.Errorf("unknown API status = %d", recorder.Code)
	}
}

func TestCSRFOriginAndLogout(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, _ := env.login(t, "CSRF User")
	origin := map[string]string{"Origin": testOrigin}

	noCSRF := request(t, env.handler, http.MethodPost, "/api/v1/radio/logout", nil, origin, token)
	if noCSRF.Code != http.StatusForbidden || decodeError(t, noCSRF).Error.Code != "csrf_invalid" {
		t.Fatalf("no CSRF = %d %s", noCSRF.Code, noCSRF.Body.String())
	}
	wrongCSRF := request(t, env.handler, http.MethodPost, "/api/v1/radio/logout", nil,
		map[string]string{"Origin": testOrigin, "X-CSRF-Token": "wrong"}, token)
	if wrongCSRF.Code != http.StatusForbidden {
		t.Fatalf("wrong CSRF = %d", wrongCSRF.Code)
	}
	noOrigin := request(t, env.handler, http.MethodPost, "/api/v1/radio/logout", nil,
		map[string]string{"X-CSRF-Token": csrf}, token)
	if noOrigin.Code != http.StatusForbidden || decodeError(t, noOrigin).Error.Code != "origin_required" {
		t.Fatalf("no origin = %d %s", noOrigin.Code, noOrigin.Body.String())
	}

	valid := request(t, env.handler, http.MethodPost, "/api/v1/radio/logout", nil,
		map[string]string{"Origin": testOrigin, "X-CSRF-Token": csrf}, token)
	if valid.Code != http.StatusNoContent {
		t.Fatalf("logout = %d %s", valid.Code, valid.Body.String())
	}
	cleared := valid.Result().Cookies()
	if len(cleared) != 1 || cleared[0].MaxAge >= 0 || cleared[0].Value != "" {
		t.Errorf("clear cookie = %+v", cleared)
	}
	after := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, token)
	if after.Code != http.StatusUnauthorized {
		t.Errorf("state after logout = %d", after.Code)
	}
}

func TestStateIncludesProgramRoundVotesLikesAndReactions(t *testing.T) {
	env := newTestEnv(t)
	token, _, user := env.login(t, "State User")
	db := env.store.SQL()
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()

	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	mustExec(`INSERT INTO tracks(
		id, jellyfin_id, catalog_revision, media_revision, title, album_name,
		artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
	) VALUES('trk1', 'jf1', 'cat1', 'media1', 'Test Song', 'Test Album',
		'["Artist One","Artist Two"]', '["pop","rock"]', 240000, 1, ?)`, now)
	mustExec(`INSERT INTO rounds(
		id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json
	) VALUES('round1', ?, ?, ?, 9216, 1, '{}')`, env.epoch, now-1000, now+5000)
	mustExec(`INSERT INTO entries(
		id, round_id, track_id, rank, score, revision, reason_json
	) VALUES('entry1', 'round1', 'trk1', 1, 0.5, 2, '{"reason":"Evening rotation"}')`)
	mustExec(`INSERT INTO slots(
		id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, media_revision, state, decision_json
	) VALUES('slot1', ?, 0, 4410000, ?, 'trk1', 'entry1', 'media1', 'playing', '{"reason":"Picked by 1 vote"}')`,
		env.epoch, now)
	mustExec(`INSERT INTO slots(
		id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json
	) VALUES('slot0', ?, 5000000, 9000000, ?, 'trk1', 'ended', '{}')`, env.epoch, now-300000)
	mustExec(`INSERT INTO slots(
		id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, state, decision_json
	) VALUES('slot-next', ?, 9000000, 13410000, ?, 'trk1', 'entry1', 'planned', '{"winnerReason":"votes"}')`, env.epoch, now+1000)
	mustExec(`INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES('entry1', ?, ?, ?)`, user.ID, now, now+60000)
	mustExec(`INSERT INTO likes(user_id, track_id, created_at_ms, first_credited_at_ms)
		VALUES(?, 'trk1', ?, ?)`, user.ID, now, now)
	mustExec(`INSERT INTO reactions(slot_id, user_id, kind, cue_sample, at_ms)
		VALUES('slot1', ?, 'fire', 1000, ?)`, user.ID, now)
	event, err := env.store.PublishEvent(ctx, env.epoch, "program.changed", map[string]any{"current": nil}, now)
	if err != nil {
		t.Fatalf("PublishEvent: %v", err)
	}

	recorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, token)
	if recorder.Code != http.StatusOK {
		t.Fatalf("state = %d %s", recorder.Code, recorder.Body.String())
	}
	var state stateResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Current == nil || state.Current.Track.Title != "Test Song" || state.Current.EntryID == nil || *state.Current.EntryID != "entry1" {
		t.Errorf("current = %+v", state.Current)
	}
	if state.Next == nil || state.Next.ID != "slot-next" || state.Next.State != "planned" {
		t.Errorf("next = %+v", state.Next)
	}
	if state.Current != nil && state.Current.EndAtMs <= state.Current.StartAtMs {
		t.Errorf("current endAtMs = %d", state.Current.EndAtMs)
	}
	if len(state.Recent) != 1 || state.Recent[0].ID != "slot0" {
		t.Errorf("recent = %+v", state.Recent)
	}
	if state.Round == nil || state.Round.CutoffSample != 9216 || len(state.Round.Entries) != 1 {
		t.Fatalf("round = %+v", state.Round)
	}
	entry := state.Round.Entries[0]
	if entry.Revision != 2 || entry.VoteCount != 1 || !entry.VotedByMe || entry.Score != 0.5 {
		t.Errorf("entry = %+v", entry)
	}
	if entry.Reason == nil || *entry.Reason != "Evening rotation" {
		t.Errorf("entry reason = %v", entry.Reason)
	}
	if len(state.Me.Votes) != 1 || state.Me.Votes[0] != "entry1" {
		t.Errorf("me.votes = %v", state.Me.Votes)
	}
	if len(state.Me.Likes) != 1 || state.Me.Likes[0] != "trk1" {
		t.Errorf("me.likes = %v", state.Me.Likes)
	}
	if state.Reactions["fire"] != 1 || len(state.Me.Reactions) != 1 || state.Me.Reactions[0] != "fire" {
		t.Errorf("reactions = %v / %v", state.Reactions, state.Me.Reactions)
	}
	if state.EventCursor != env.epoch+":"+strconv.FormatInt(event.Seq, 10) {
		t.Errorf("event cursor = %q, want seq %d", state.EventCursor, event.Seq)
	}
	if state.Clock.Status != "degraded" || state.Clock.LiveSample != 0 {
		t.Errorf("clock = %+v", state.Clock)
	}

	var wire map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"epoch", "serverTimeMs", "clock", "current", "next", "recent", "round",
		"me", "reactions", "station", "csrfToken", "eventCursor", "catalog",
	} {
		if _, ok := wire[key]; !ok {
			t.Errorf("state wire payload missing %q", key)
		}
	}
	var clockWire map[string]json.RawMessage
	if err := json.Unmarshal(wire["clock"], &clockWire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"status", "liveSample"} {
		if _, ok := clockWire[key]; !ok {
			t.Errorf("clock wire payload missing %q", key)
		}
	}
	var meWire map[string]json.RawMessage
	if err := json.Unmarshal(wire["me"], &meWire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "displayName", "voteCap", "votes", "likes", "reactions"} {
		if _, ok := meWire[key]; !ok {
			t.Errorf("me wire payload missing %q", key)
		}
	}
	var roundWire map[string]json.RawMessage
	if err := json.Unmarshal(wire["round"], &roundWire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "cutoffAtMs", "cutoffSample", "entries", "algorithmVersion"} {
		if _, ok := roundWire[key]; !ok {
			t.Errorf("round wire payload missing %q", key)
		}
	}
	var entriesWire []map[string]json.RawMessage
	if err := json.Unmarshal(roundWire["entries"], &entriesWire); err != nil {
		t.Fatal(err)
	}
	if len(entriesWire) != 1 {
		t.Fatalf("entries wire length = %d", len(entriesWire))
	}
	for _, key := range []string{
		"id", "trackId", "track", "rank", "score", "reason",
		"voteCount", "votedByMe", "locked", "revision",
	} {
		if _, ok := entriesWire[0][key]; !ok {
			t.Errorf("entry wire payload missing %q", key)
		}
	}
	var slotWire map[string]json.RawMessage
	if err := json.Unmarshal(wire["current"], &slotWire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"id", "trackId", "track", "state", "startSample", "endSample",
		"startAtMs", "endAtMs", "entryId", "decision",
	} {
		if _, ok := slotWire[key]; !ok {
			t.Errorf("slot wire payload missing %q", key)
		}
	}
	var trackWire map[string]json.RawMessage
	if err := json.Unmarshal(slotWire["track"], &trackWire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "title", "artist", "album", "durationMs", "genres"} {
		if _, ok := trackWire[key]; !ok {
			t.Errorf("track wire payload missing %q", key)
		}
	}
}

type sseFrame struct {
	ID    string
	Event string
	Data  string
}

func readSSEFrame(t *testing.T, reader *bufio.Reader) (sseFrame, error) {
	t.Helper()
	var frame sseFrame
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return frame, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if frame.Event != "" || frame.Data != "" {
				return frame, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			frame.ID = value
		case "event":
			frame.Event = value
		case "data":
			frame.Data = value
		}
	}
}

func TestSSEReplayAndReset(t *testing.T) {
	env := newTestEnv(t)
	token, _, _ := env.login(t, "SSE User")
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()
	first, err := env.store.PublishEvent(ctx, env.epoch, "program.changed", map[string]any{"current": nil}, now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := env.store.PublishEvent(ctx, env.epoch, "vote.changed", map[string]any{"entryId": "e1", "voteCount": 2, "revision": 4}, now+1)
	if err != nil {
		t.Fatal(err)
	}

	streamDone := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { streamDone <- struct{}{} }()
		env.handler.ServeHTTP(w, r)
	}))
	defer server.Close()

	stream := func(t *testing.T, after string, lastEventID string) (*http.Response, context.CancelFunc) {
		t.Helper()
		reqCtx, cancel := context.WithCancel(context.Background())
		target := server.URL + "/api/v1/radio/events"
		if after != "" {
			target += "?after=" + url.QueryEscape(after)
		}
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: authpkg.SessionCookieName, Value: token})
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("events request: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			cancel()
			t.Fatalf("events status = %d body=%s", resp.StatusCode, body)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
			t.Errorf("content type = %q", got)
		}
		return resp, func() {
			cancel()
			select {
			case <-streamDone:
			case <-time.After(time.Second):
				t.Error("event handler did not release the connection after cancellation")
			}
		}
	}

	t.Run("replay from cursor", func(t *testing.T) {
		resp, cancel := stream(t, env.epoch+":0", "")
		defer cancel()
		defer resp.Body.Close()
		reader := bufio.NewReader(resp.Body)

		one, err := readSSEFrame(t, reader)
		if err != nil {
			t.Fatalf("first frame: %v", err)
		}
		if one.ID != env.epoch+":"+strconv.FormatInt(first.Seq, 10) || one.Event != "program.changed" {
			t.Errorf("first frame = %+v", one)
		}
		var envelope struct {
			Epoch        string          `json:"epoch"`
			Seq          int64           `json:"seq"`
			ServerTimeMs int64           `json:"serverTimeMs"`
			Data         json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(one.Data), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Epoch != env.epoch || envelope.Seq != first.Seq || envelope.ServerTimeMs == 0 {
			t.Errorf("envelope = %+v", envelope)
		}

		two, err := readSSEFrame(t, reader)
		if err != nil {
			t.Fatalf("second frame: %v", err)
		}
		if two.ID != env.epoch+":"+strconv.FormatInt(second.Seq, 10) || two.Event != "vote.changed" {
			t.Errorf("second frame = %+v", two)
		}
		var voteEnvelope struct {
			Epoch        string          `json:"epoch"`
			Seq          int64           `json:"seq"`
			ServerTimeMs int64           `json:"serverTimeMs"`
			Data         json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal([]byte(two.Data), &voteEnvelope); err != nil {
			t.Fatal(err)
		}
		if voteEnvelope.Epoch != env.epoch || voteEnvelope.Seq != second.Seq || voteEnvelope.ServerTimeMs == 0 {
			t.Errorf("vote envelope = %+v", voteEnvelope)
		}
		var voteData map[string]json.RawMessage
		if err := json.Unmarshal(voteEnvelope.Data, &voteData); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"entryId", "voteCount", "revision"} {
			if _, ok := voteData[key]; !ok {
				t.Errorf("vote.changed data missing %q", key)
			}
		}
	})

	t.Run("last event id wins", func(t *testing.T) {
		resp, cancel := stream(t, env.epoch+":0", env.epoch+":"+strconv.FormatInt(first.Seq, 10))
		defer cancel()
		defer resp.Body.Close()
		frame, err := readSSEFrame(t, bufio.NewReader(resp.Body))
		if err != nil {
			t.Fatal(err)
		}
		if frame.ID != env.epoch+":"+strconv.FormatInt(second.Seq, 10) {
			t.Errorf("frame = %+v", frame)
		}
	})

	t.Run("epoch mismatch resets", func(t *testing.T) {
		resp, cancel := stream(t, "other-epoch:4", "")
		defer cancel()
		defer resp.Body.Close()
		frame, err := readSSEFrame(t, bufio.NewReader(resp.Body))
		if err != nil {
			t.Fatal(err)
		}
		if frame.Event != "reset" || frame.ID != "" {
			t.Errorf("frame = %+v", frame)
		}
		var envelope struct {
			Data struct {
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(frame.Data), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Data.Reason != "epoch_mismatch" {
			t.Errorf("reason = %q", envelope.Data.Reason)
		}
	})

	t.Run("future sequence resets", func(t *testing.T) {
		resp, cancel := stream(t, env.epoch+":9999", "")
		defer cancel()
		defer resp.Body.Close()
		frame, err := readSSEFrame(t, bufio.NewReader(resp.Body))
		if err != nil {
			t.Fatal(err)
		}
		if frame.Event != "reset" {
			t.Errorf("frame = %+v", frame)
		}
	})
}
