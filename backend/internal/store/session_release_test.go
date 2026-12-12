package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// An expired session is deleted when it is next presented. Its token would
// vanish with the row, so the store hands it to the releaser first.
func TestExpiredSessionHandsItsUpstreamTokenToTheReleaser(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	got := make(chan [2]string, 1)
	st.SetSessionReleaser(func(token, deviceID string) { got <- [2]string{token, deviceID} })

	raw, id, err := st.CreateSession(ctx, SessionInput{
		UserID: "jf-user-a", UserName: "Demo A", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12.4.0", DeviceID: "music-device-a", Token: "upstream-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	// A live session releases nothing.
	if _, err := st.GetSession(ctx, raw); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-got:
		t.Fatalf("a live session was released: %v", v)
	case <-time.After(20 * time.Millisecond):
	}

	past := nowMillis(time.Now().UTC().Add(-time.Minute))
	if _, err := st.db.ExecContext(ctx, `UPDATE sessions SET idle_expires_at = ? WHERE id = ?`, past, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSession(ctx, raw); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expired session = %v", err)
	}
	select {
	case v := <-got:
		if v != [2]string{"upstream-token", "music-device-a"} {
			t.Fatalf("released %v", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the expired session's upstream device was not released")
	}
	if _, err := st.GetSession(ctx, raw); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired row still present: %v", err)
	}
}

func TestLiveSessionsListsOnlyUnexpiredSessionsOfOneAccount(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	create := func(user, server, token string) string {
		_, id, err := st.CreateSession(ctx, SessionInput{
			UserID: user, UserName: user, ServerID: server, ServerName: "J", ServerVersion: "12",
			DeviceID: "dev-" + token, Token: token,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	create("a", "srv", "tok-1")
	expired := create("a", "srv", "tok-2")
	create("a", "other-srv", "tok-3")
	create("b", "srv", "tok-4")
	past := nowMillis(time.Now().UTC().Add(-time.Minute))
	if _, err := st.db.ExecContext(ctx, `UPDATE sessions SET expires_at = ? WHERE id = ?`, past, expired); err != nil {
		t.Fatal(err)
	}
	sessions, err := st.LiveSessions(ctx, "srv", "a")
	if err != nil || len(sessions) != 1 || sessions[0].Token != "tok-1" || sessions[0].DeviceID != "dev-tok-1" {
		t.Fatalf("live sessions = %+v, %v", sessions, err)
	}
}
