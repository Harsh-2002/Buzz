package radio

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type crowdFixture struct {
	RoundID  string
	SlotID   string
	TrackIDs []string
	EntryIDs []string
	NowMS    int64
}

func seedCrowd(t *testing.T, env *testEnv, user store.User) crowdFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().UnixMilli()
	fixture := crowdFixture{
		RoundID:  "round-crowd",
		SlotID:   "slot-playing",
		TrackIDs: []string{"trk1", "trk2", "trk3", "trk4"},
		EntryIDs: []string{"entry1", "entry2", "entry3", "entry4"},
		NowMS:    now,
	}
	for i, trackID := range fixture.TrackIDs {
		if _, err := env.store.SQL().ExecContext(ctx, `
			INSERT INTO tracks(
				id, jellyfin_id, catalog_revision, media_revision, title, album_key, album_name,
				artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms
			) VALUES(?, ?, 'cat', 'media', ?, ?, ?, '["Artist"]', '["pop"]', 100000, 1, ?)`,
			trackID, "jf-"+trackID, fmt.Sprintf("Track %d", i+1),
			fmt.Sprintf("album:%d", i), fmt.Sprintf("Album %d", i), now); err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.SQL().ExecContext(ctx, `
			INSERT INTO track_artists(track_id, artist_key, role) VALUES(?, 'id:Artist', 'primary')`, trackID); err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.SQL().ExecContext(ctx, `
			INSERT INTO track_genres(track_id, genre_key, weight) VALUES(?, 'pop', 1)`, trackID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.SQL().ExecContext(ctx, `
		INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES(?, ?, ?, ?, 9216, 1, '{}')`,
		fixture.RoundID, env.epoch, now-1000, now+10*60*1000); err != nil {
		t.Fatal(err)
	}
	for i, entryID := range fixture.EntryIDs {
		if _, err := env.store.SQL().ExecContext(ctx, `
			INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
			VALUES(?, ?, ?, ?, 0.5, 0, '{}')`,
			entryID, fixture.RoundID, fixture.TrackIDs[i], i+1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.SQL().ExecContext(ctx, `
		INSERT INTO slots(
			id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id,
			media_revision, state, decision_json
		) VALUES(?, ?, 0, 4410000, ?, 'trk1', 'entry1', 'media', 'playing', '{}')`,
		fixture.SlotID, env.epoch, now-10_000); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func mutate(t *testing.T, env *testEnv, method, target, token, csrf string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"Origin": testOrigin}
	if csrf != "" {
		headers["X-CSRF-Token"] = csrf
	}
	return request(t, env.handler, method, target, body, headers, token)
}

func TestVoteLifecycleCapExpiryAndEvents(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, user := env.login(t, "Voter")
	fixture := seedCrowd(t, env, user)
	ctx := context.Background()

	put := func(entryID string) *httptest.ResponseRecorder {
		return mutate(t, env, http.MethodPut, "/api/v1/radio/entries/"+entryID+"/vote", token, csrf, nil)
	}
	del := func(entryID string) *httptest.ResponseRecorder {
		return mutate(t, env, http.MethodDelete, "/api/v1/radio/entries/"+entryID+"/vote", token, csrf, nil)
	}

	first := put("entry1")
	if first.Code != http.StatusOK {
		t.Fatalf("first vote = %d %s", first.Code, first.Body.String())
	}
	var vote voteResponse
	if err := json.Unmarshal(first.Body.Bytes(), &vote); err != nil {
		t.Fatal(err)
	}
	if !vote.Active || vote.VoteCount != 1 || vote.Revision != 1 || vote.VotesUsed != 1 {
		t.Errorf("first vote = %+v", vote)
	}
	var firstCast, expires int64
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT first_cast_ms, expires_at_ms FROM votes WHERE entry_id = 'entry1' AND user_id = ?`, user.ID).
		Scan(&firstCast, &expires); err != nil {
		t.Fatal(err)
	}
	if expires <= firstCast {
		t.Errorf("vote expiry = %d first = %d", expires, firstCast)
	}
	var voteEvent string
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT data_json FROM events WHERE type = 'vote.changed' ORDER BY seq ASC LIMIT 1`).
		Scan(&voteEvent); err != nil {
		t.Fatal(err)
	}
	var voteData map[string]any
	if err := json.Unmarshal([]byte(voteEvent), &voteData); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"entryId", "voteCount", "revision"} {
		if _, ok := voteData[key]; !ok {
			t.Errorf("vote.changed missing %q", key)
		}
	}

	again := put("entry1")
	var againVote voteResponse
	_ = json.Unmarshal(again.Body.Bytes(), &againVote)
	if againVote.Revision != 1 || againVote.VotesUsed != 1 {
		t.Errorf("idempotent vote = %+v", againVote)
	}

	if put("entry2").Code != http.StatusOK || put("entry3").Code != http.StatusOK {
		t.Fatal("failed to fill vote cap")
	}
	var entry2First int64
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT first_cast_ms FROM votes WHERE entry_id = 'entry2' AND user_id = ?`, user.ID).
		Scan(&entry2First); err != nil {
		t.Fatal(err)
	}
	capped := put("entry4")
	if capped.Code != http.StatusConflict || decodeError(t, capped).Error.Code != "vote_cap" {
		t.Fatalf("cap response = %d %s", capped.Code, capped.Body.String())
	}

	withdraw := del("entry2")
	var withdrawn voteResponse
	_ = json.Unmarshal(withdraw.Body.Bytes(), &withdrawn)
	if withdraw.Code != http.StatusOK || withdrawn.Active || withdrawn.VotesUsed != 2 {
		t.Errorf("withdraw = %d %+v", withdraw.Code, withdrawn)
	}
	repeat := del("entry2")
	var repeated voteResponse
	_ = json.Unmarshal(repeat.Body.Bytes(), &repeated)
	if repeat.Code != http.StatusOK || repeated.Revision != withdrawn.Revision {
		t.Errorf("idempotent withdraw = %+v", repeated)
	}

	reactivated := put("entry2")
	var recast voteResponse
	_ = json.Unmarshal(reactivated.Body.Bytes(), &recast)
	if !recast.Active || recast.VotesUsed != 3 {
		t.Errorf("recast = %+v", recast)
	}
	var recastFirst int64
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT first_cast_ms FROM votes WHERE entry_id = 'entry2' AND user_id = ?`, user.ID).
		Scan(&recastFirst); err != nil {
		t.Fatal(err)
	}
	if recastFirst != entry2First {
		t.Errorf("recast first_cast = %d, want %d", recastFirst, entry2First)
	}

	if _, err := env.store.SQL().ExecContext(ctx,
		"UPDATE votes SET first_cast_ms = ?, expires_at_ms = ? WHERE entry_id = 'entry1' AND user_id = ?",
		time.Now().Add(-2*time.Minute).UnixMilli(), time.Now().Add(-time.Minute).UnixMilli(), user.ID); err != nil {
		t.Fatal(err)
	}
	expired := put("entry1")
	if expired.Code != http.StatusConflict || decodeError(t, expired).Error.Code != "vote_expired" {
		t.Fatalf("expired vote = %d %s", expired.Code, expired.Body.String())
	}

	noCSRF := request(t, env.handler, http.MethodPut, "/api/v1/radio/entries/entry1/vote", nil,
		map[string]string{"Origin": testOrigin}, token)
	if noCSRF.Code != http.StatusForbidden {
		t.Errorf("missing CSRF = %d", noCSRF.Code)
	}

	var events int
	if err := env.store.SQL().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM events WHERE type = 'vote.changed'").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events < 4 {
		t.Errorf("vote.changed events = %d", events)
	}

	if _, err := env.store.SQL().ExecContext(ctx,
		"UPDATE rounds SET cutoff_at_ms = ? WHERE id = ?", fixture.NowMS-500, fixture.RoundID); err != nil {
		t.Fatal(err)
	}
	closed := put("entry4")
	if closed.Code != http.StatusConflict || decodeError(t, closed).Error.Code != "round_closed" {
		t.Fatalf("closed round = %d %s", closed.Code, closed.Body.String())
	}
}

func TestLikePreservesCreditAndState(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, user := env.login(t, "Liker")
	seedCrowd(t, env, user)
	ctx := context.Background()

	first := mutate(t, env, http.MethodPut, "/api/v1/radio/tracks/trk1/like", token, csrf, nil)
	var liked likeResponse
	_ = json.Unmarshal(first.Body.Bytes(), &liked)
	if first.Code != http.StatusOK || !liked.Liked || liked.TrackID != "trk1" {
		t.Fatalf("like = %d %+v", first.Code, liked)
	}
	var credited int64
	if err := env.store.SQL().QueryRowContext(ctx,
		"SELECT first_credited_at_ms FROM likes WHERE user_id = ? AND track_id = 'trk1'", user.ID).
		Scan(&credited); err != nil {
		t.Fatal(err)
	}
	unlike := mutate(t, env, http.MethodDelete, "/api/v1/radio/tracks/trk1/like", token, csrf, nil)
	if unlike.Code != http.StatusOK {
		t.Fatalf("unlike = %d", unlike.Code)
	}
	relike := mutate(t, env, http.MethodPut, "/api/v1/radio/tracks/trk1/like", token, csrf, nil)
	if relike.Code != http.StatusOK {
		t.Fatalf("relike = %d", relike.Code)
	}
	var creditedAgain int64
	if err := env.store.SQL().QueryRowContext(ctx,
		"SELECT first_credited_at_ms FROM likes WHERE user_id = ? AND track_id = 'trk1'", user.ID).
		Scan(&creditedAgain); err != nil {
		t.Fatal(err)
	}
	if creditedAgain != credited {
		t.Errorf("credit changed on relike: %d -> %d", credited, creditedAgain)
	}
	unknown := mutate(t, env, http.MethodPut, "/api/v1/radio/tracks/missing/like", token, csrf, nil)
	if unknown.Code != http.StatusNotFound {
		t.Errorf("unknown track = %d", unknown.Code)
	}

	stateRecorder := request(t, env.handler, http.MethodGet, "/api/v1/radio/state", nil, nil, token)
	var state stateResponse
	if err := json.Unmarshal(stateRecorder.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Me.Likes) != 1 || state.Me.Likes[0] != "trk1" {
		t.Errorf("state likes = %v", state.Me.Likes)
	}
}

func TestReactionsAggregateAndEvent(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, user := env.login(t, "Reactor")
	fixture := seedCrowd(t, env, user)
	ctx := context.Background()

	body := []byte(`{"kind":"fire","cueSample":1000}`)
	first := mutate(t, env, http.MethodPost, "/api/v1/radio/slots/"+fixture.SlotID+"/reactions", token, csrf, body)
	if first.Code != http.StatusOK {
		t.Fatalf("reaction = %d %s", first.Code, first.Body.String())
	}
	var reaction reactionResponse
	if err := json.Unmarshal(first.Body.Bytes(), &reaction); err != nil {
		t.Fatal(err)
	}
	if reaction.Counts["fire"] != 1 || len(reaction.Mine) != 1 || reaction.Mine[0] != "fire" {
		t.Errorf("reaction = %+v", reaction)
	}
	var reactionEvent string
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT data_json FROM events WHERE type = 'reaction.batch' ORDER BY seq ASC LIMIT 1`).
		Scan(&reactionEvent); err != nil {
		t.Fatal(err)
	}
	var reactionData map[string]any
	if err := json.Unmarshal([]byte(reactionEvent), &reactionData); err != nil {
		t.Fatal(err)
	}
	if reactionData["slotId"] != fixture.SlotID {
		t.Errorf("reaction event = %v", reactionData)
	}
	if _, ok := reactionData["counts"]; !ok {
		t.Error("reaction event missing counts")
	}
	heart := mutate(t, env, http.MethodPost, "/api/v1/radio/slots/"+fixture.SlotID+"/reactions", token, csrf, []byte(`{"kind":"heart","cueSample":2000}`))
	if heart.Code != http.StatusOK {
		t.Fatalf("heart = %d", heart.Code)
	}
	if _, err := env.store.SQL().ExecContext(ctx, `
		UPDATE reactions SET hidden_at_ms = 1 WHERE slot_id = ? AND user_id = ? AND kind = 'fire'`,
		fixture.SlotID, user.ID); err != nil {
		t.Fatal(err)
	}
	hidden := mutate(t, env, http.MethodPost, "/api/v1/radio/slots/"+fixture.SlotID+"/reactions", token, csrf, body)
	if hidden.Code != http.StatusConflict || decodeError(t, hidden).Error.Code != "reaction_hidden" {
		t.Fatalf("hidden reaction = %d %s", hidden.Code, hidden.Body.String())
	}
	invalid := mutate(t, env, http.MethodPost, "/api/v1/radio/slots/"+fixture.SlotID+"/reactions", token, csrf, []byte(`{"kind":"clap","cueSample":1}`))
	if invalid.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid reaction = %d", invalid.Code)
	}
	var events int
	if err := env.store.SQL().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM events WHERE type = 'reaction.batch'").Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events < 2 {
		t.Errorf("reaction events = %d", events)
	}
}

func TestFeedbackValidation(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, user := env.login(t, "Feedback User")
	fixture := seedCrowd(t, env, user)
	ctx := context.Background()
	post := func(slotID string, body []byte) *httptest.ResponseRecorder {
		return mutate(t, env, http.MethodPost, "/api/v1/radio/slots/"+slotID+"/feedback", token, csrf, body)
	}

	if recorder := post(fixture.SlotID, []byte(`{"handle":"h1","sequence":0,"positionMs":5000}`)); recorder.Code != http.StatusNoContent {
		t.Fatalf("first feedback = %d %s", recorder.Code, recorder.Body.String())
	}
	if recorder := post(fixture.SlotID, []byte(`{"handle":"h1","sequence":1,"positionMs":10000}`)); recorder.Code != http.StatusNoContent {
		t.Fatalf("second feedback = %d %s", recorder.Code, recorder.Body.String())
	}
	var heard, lastSeq, lastPos int64
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT heard_ms, last_seq, last_position_ms FROM feedback
		WHERE slot_id = ? AND user_id = ?`, fixture.SlotID, user.ID).
		Scan(&heard, &lastSeq, &lastPos); err != nil {
		t.Fatal(err)
	}
	if heard != 10000 || lastSeq != 1 || lastPos != 10000 {
		t.Errorf("feedback = heard %d seq %d pos %d", heard, lastSeq, lastPos)
	}
	regress := post(fixture.SlotID, []byte(`{"handle":"h1","sequence":0,"positionMs":12000}`))
	if regress.Code != http.StatusConflict || decodeError(t, regress).Error.Code != "stale_feedback" {
		t.Fatalf("sequence regression = %d %s", regress.Code, regress.Body.String())
	}
	handle := post(fixture.SlotID, []byte(`{"handle":"h2","sequence":2,"positionMs":12000}`))
	var duplicate struct{ AlreadyTracked bool }
	if handle.Code != http.StatusOK || json.Unmarshal(handle.Body.Bytes(), &duplicate) != nil || !duplicate.AlreadyTracked {
		t.Fatalf("duplicate reporter = %d %s", handle.Code, handle.Body.String())
	}
	if err := env.store.SQL().QueryRowContext(ctx, `
		SELECT heard_ms FROM feedback WHERE slot_id = ? AND user_id = ?`,
		fixture.SlotID, user.ID).Scan(&heard); err != nil || heard != 10000 {
		t.Fatalf("duplicate reporter changed the aggregate: heard=%d err=%v", heard, err)
	}
	conflictingSkip := post(fixture.SlotID, []byte(`{"handle":"h2","sequence":2,"positionMs":12000,"skip":true}`))
	if conflictingSkip.Code != http.StatusConflict || decodeError(t, conflictingSkip).Error.Code != "handle_mismatch" {
		t.Fatalf("explicit conflicting skip = %d %s", conflictingSkip.Code, conflictingSkip.Body.String())
	}
	invalid := post(fixture.SlotID, []byte(`{"handle":"h1","sequence":2,"positionMs":999999}`))
	if invalid.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid position = %d", invalid.Code)
	}

	now := time.Now().UTC().UnixMilli()
	if _, err := env.store.SQL().ExecContext(ctx, `
		INSERT INTO slots(
			id, epoch, start_sample, end_sample, start_at_ms, track_id, media_revision, state, decision_json
		) VALUES('slot-ended', ?, 9000000, 13410000, ?, 'trk1', 'media', 'ended', '{}')`,
		env.epoch, now-180_000); err != nil {
		t.Fatal(err)
	}
	stale := post("slot-ended", []byte(`{"handle":"h1","sequence":0,"positionMs":5000}`))
	if stale.Code != http.StatusConflict || decodeError(t, stale).Error.Code != "stale_feedback" {
		t.Fatalf("stale feedback = %d %s", stale.Code, stale.Body.String())
	}
}

func TestMutedMemberCannotMutate(t *testing.T) {
	env := newTestEnv(t)
	token, csrf, user := env.login(t, "Muted User")
	fixture := seedCrowd(t, env, user)
	if _, err := env.store.SQL().Exec(
		"UPDATE users SET muted_until_ms = ? WHERE id = ?", time.Now().Add(time.Hour).UnixMilli(), user.ID); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPut, "/api/v1/radio/entries/" + fixture.EntryIDs[0] + "/vote", nil},
		{http.MethodPut, "/api/v1/radio/tracks/" + fixture.TrackIDs[0] + "/like", nil},
		{http.MethodPost, "/api/v1/radio/slots/" + fixture.SlotID + "/reactions", []byte(`{"kind":"fire","cueSample":1}`)},
		{http.MethodPost, "/api/v1/radio/slots/" + fixture.SlotID + "/feedback", []byte(`{"handle":"h1","sequence":0,"positionMs":1}`)},
	}
	for _, tt := range tests {
		recorder := mutate(t, env, tt.method, tt.path, token, csrf, tt.body)
		if recorder.Code != http.StatusForbidden || decodeError(t, recorder).Error.Code != "muted" {
			t.Errorf("%s %s = %d %s", tt.method, tt.path, recorder.Code, recorder.Body.String())
		}
	}
}
