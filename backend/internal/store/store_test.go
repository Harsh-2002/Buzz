package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestSessionLifecycleAndCSRF(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	raw, id, err := st.CreateSession(ctx, SessionInput{
		UserID: "jf-user-a", UserName: "Demo A", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12.4.0", DeviceID: "device-a", Token: "upstream-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.GetSession(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID != id || session.Token != "upstream-token" || session.UserID != "jf-user-a" {
		t.Fatalf("session = %+v", session)
	}
	csrf := st.CSRF(raw)
	if csrf == "" || !st.VerifyCSRF(raw, csrf) || st.VerifyCSRF(raw, "wrong") {
		t.Fatal("CSRF verification is broken")
	}
	if AccountKey("srv", "jf-user-a") == "" || AccountKey("srv", "jf-user-a") == AccountKey("srv", "jf-user-b") {
		t.Fatal("account keys are not distinct")
	}
	if err := st.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSession(ctx, raw); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted session error = %v", err)
	}
}

func TestHistoryFeedbackAndResume(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	events := []HistoryEvent{
		{EventID: "evt-1", TrackID: "trk-101", Event: "start", PositionMs: 0, Source: "album", At: now.Add(-2 * time.Hour)},
		{EventID: "evt-1", TrackID: "trk-101", Event: "start", PositionMs: 1, Source: "album", At: now},
		{EventID: "evt-2", TrackID: "trk-101", Event: "complete", PositionMs: 214000, Source: "album", At: now.Add(-time.Hour)},
	}
	if err := st.InsertHistory(ctx, "jf-user-a", events); err != nil {
		t.Fatal(err)
	}
	recent, err := st.RecentHistory(ctx, "jf-user-a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 2 {
		t.Fatalf("history rows = %d, want 2 after dedupe", len(recent))
	}
	stats, err := st.HistoryStats(ctx, "jf-user-a")
	if err != nil {
		t.Fatal(err)
	}
	if stats["trk-101"].Starts != 1 || stats["trk-101"].Completes != 1 {
		t.Fatalf("stats = %+v", stats["trk-101"])
	}
	if err := st.InsertFeedback(ctx, "jf-user-a", Feedback{
		FeedbackID: "fb-1", ShelfID: "shelf", ItemID: "alb-1", Action: "less_like_this",
		CreatedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertFeedback(ctx, "jf-user-a", Feedback{
		FeedbackID: "fb-1", ShelfID: "shelf", ItemID: "alb-1", Action: "less_like_this",
		CreatedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	active, err := st.ActiveFeedback(ctx, "jf-user-a", now)
	if err != nil || len(active) != 1 {
		t.Fatalf("feedback = %d %v", len(active), err)
	}
	if err := st.SeedResumeIfMissing(ctx, "jf-user-a", "trk-103", "alb-1", 96000, 246000, now); err != nil {
		t.Fatal(err)
	}
	resume, err := st.GetResume(ctx, "jf-user-a")
	if err != nil || resume.PositionMs != 96000 || resume.TrackID != "trk-103" {
		t.Fatalf("resume = %+v %v", resume, err)
	}
}

func TestQuickFlowCompletionIsAtomic(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	flow := QuickFlowInput{
		ID: "qc-test", QCCookieHash: "hash", Code: "482913", DeviceID: "device-qc",
		Secret: "upstream-secret", ExpiresAt: time.Now().UTC().Add(10 * time.Minute),
	}
	if err := st.CreateQuickFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	raw, sessionID, err := st.CompleteQuickFlow(ctx, "qc-test", SessionInput{
		UserID: "jf-user-a", UserName: "Demo A", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12.4.0", DeviceID: "device-qc", Token: "upstream-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := st.GetQuickFlow(ctx, "qc-test")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.CompletedAt == nil || loaded.CompletedSessionID != sessionID || loaded.CompletedSessionRaw != raw {
		t.Fatalf("completed flow = %+v", loaded)
	}
	if _, err := st.GetSession(ctx, raw); err != nil {
		t.Fatalf("completed session: %v", err)
	}
	if _, _, err := st.CompleteQuickFlow(ctx, "qc-test", SessionInput{
		UserID: "jf-user-a", UserName: "Demo A", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12.4.0", DeviceID: "device-qc", Token: "upstream-token-2",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second completion error = %v, want ErrConflict", err)
	}
}

func TestPlaySessionSequenceAndReplacement(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	input := PlayInput{
		ID: "ps-1", AppSessionID: "ses-1", UserID: "jf-user-a", TrackID: "trk-101",
		UpstreamTrackID: "jf-track-101", UpstreamMediaSourceID: "jf-source-101", AppMediaSourceID: "src-101",
		UpstreamPlaySessionID: "upstream-ps", TimebaseID: "tb-1", RequestID: "req-1", StartedAt: now,
	}
	if err := st.CreatePlaySession(ctx, input); err != nil {
		t.Fatal(err)
	}
	result, _, err := st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 1, 1000, false, now)
	if err != nil || result != ProgressAccepted {
		t.Fatalf("first progress = %v %v", result, err)
	}
	result, _, err = st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 2, 5000, false, now)
	if err != nil || result != ProgressAccepted {
		t.Fatalf("second progress = %v %v", result, err)
	}
	result, _, err = st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 3, 2000, false, now)
	if err != nil || result != ProgressAccepted {
		t.Fatalf("backward seek = %v %v", result, err)
	}
	result, _, err = st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 3, 2000, false, now)
	if err != nil || result != ProgressIdempotent {
		t.Fatalf("duplicate progress = %v %v", result, err)
	}
	result, _, err = st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 2, 3000, false, now)
	if err != nil || result != ProgressConflict {
		t.Fatalf("older progress = %v %v", result, err)
	}
	if err := st.CreatePlaySession(ctx, PlayInput{
		ID: "ps-2", AppSessionID: "ses-1", UserID: "jf-user-a", TrackID: "trk-102",
		UpstreamTrackID: "jf-track-102", UpstreamMediaSourceID: "jf-source-102", AppMediaSourceID: "src-102",
		TimebaseID: "tb-2", StartedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	old, err := st.ReplaceActivePlaySessions(ctx, "ses-1")
	if err != nil || len(old) != 2 {
		t.Fatalf("replaced sessions = %d %v", len(old), err)
	}
	result, _, err = st.AcceptProgress(ctx, "jf-user-a", "ses-1", "ps-1", 4, 3000, false, now)
	if err != nil || result != ProgressReplaced {
		t.Fatalf("replaced progress = %v %v", result, err)
	}
	result, _, err = st.StopPlaySession(ctx, "jf-user-a", "ses-1", "ps-1", 5, 3000, false, now)
	if err != nil || result != ProgressReplaced {
		t.Fatalf("replaced stop = %v %v", result, err)
	}
}

func TestPurgeQuickFlowsKeepsUnexpiredAndCompletedUntilExpiry(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	create := func(id string, expires time.Time) {
		t.Helper()
		if err := st.CreateQuickFlow(ctx, QuickFlowInput{
			ID: id, QCCookieHash: "hash-" + id, Code: "123456", DeviceID: "device",
			Secret: "secret-" + id, ExpiresAt: expires,
		}); err != nil {
			t.Fatal(err)
		}
	}
	create("qc-expired", now.Add(-time.Minute))
	create("qc-live", now.Add(time.Minute))
	create("qc-completed", now.Add(time.Minute))
	if err := st.SetQuickCompleted(ctx, "qc-completed", "ses-1", "raw-session", now); err != nil {
		t.Fatal(err)
	}
	purged, err := st.PurgeQuickFlows(ctx, now)
	if err != nil || purged != 1 {
		t.Fatalf("purged = %d %v", purged, err)
	}
	if _, err := st.GetQuickFlow(ctx, "qc-expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired flow = %v, want not found", err)
	}
	if _, err := st.GetQuickFlow(ctx, "qc-live"); err != nil {
		t.Fatalf("live flow = %v", err)
	}
	completed, err := st.GetQuickFlow(ctx, "qc-completed")
	if err != nil || completed.CompletedSessionRaw != "raw-session" {
		t.Fatalf("completed flow = %+v %v", completed, err)
	}
}

func TestGetSessionByIDDoesNotRefreshIdleTTL(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	raw, id, err := st.CreateSession(ctx, SessionInput{
		UserID: "jf-user-a", UserName: "Demo A", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12.4.0", DeviceID: "device-a", Token: "upstream-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Backdate last_seen so the cookie-based read would touch it.
	old := time.Now().UTC().Add(-time.Hour)
	if _, err := st.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ?, idle_expires_at = ? WHERE id = ?`,
		nowMillis(old), nowMillis(old.Add(SessionIdleTTL)), id); err != nil {
		t.Fatal(err)
	}
	before, err := st.GetSessionByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if want := fromMillis(nowMillis(old)); !before.LastSeenAt.Equal(want) {
		t.Fatalf("by-id read changed last_seen: %v, want %v", before.LastSeenAt, want)
	}
	if after, err := st.GetSession(ctx, raw); err != nil || !after.LastSeenAt.After(before.LastSeenAt) {
		t.Fatalf("cookie read did not refresh idle TTL: %v %v", after.LastSeenAt, err)
	}
}
