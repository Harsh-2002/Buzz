package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"
)

func TestEventOutboxPublishReplayAndBounds(t *testing.T) {
	st, ctx := openTestStore(t)
	now := time.Now().UTC().UnixMilli()

	first, err := st.PublishEvent(ctx, "epoch-a", "program.changed", map[string]any{"current": nil}, now)
	if err != nil {
		t.Fatalf("PublishEvent: %v", err)
	}
	second, err := st.PublishEvent(ctx, "epoch-a", "vote.changed", map[string]any{"entryId": "e1", "voteCount": 1}, now+1)
	if err != nil {
		t.Fatalf("PublishEvent: %v", err)
	}
	if second.Seq <= first.Seq {
		t.Fatalf("sequences did not increase: %d then %d", first.Seq, second.Seq)
	}

	events, err := st.EventsAfter(ctx, "epoch-a", first.Seq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Seq != second.Seq || events[0].Type != "vote.changed" {
		t.Errorf("events = %+v", events)
	}
	if !json.Valid(events[0].DataJSON) {
		t.Error("event payload is not valid JSON")
	}

	oldest, latest, count, err := st.EventBounds(ctx, "epoch-a")
	if err != nil {
		t.Fatal(err)
	}
	if oldest != first.Seq || latest != second.Seq || count != 2 {
		t.Errorf("bounds = %d %d %d", oldest, latest, count)
	}
	if got, _ := st.LatestEventSeq(ctx, "epoch-a"); got != second.Seq {
		t.Errorf("latest = %d", got)
	}
	if got, _ := st.LatestEventSeq(ctx, "other-epoch"); got != 0 {
		t.Errorf("other epoch latest = %d", got)
	}
}

func TestEventInsertCommitsWithDurableChange(t *testing.T) {
	st, ctx := openTestStore(t)
	now := time.Now().UTC().UnixMilli()
	err := st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := st.CreateUserTx(ctx, tx, CreateUserParams{
			ID:          "usr_tx",
			Principal:   "local:tx",
			DisplayName: "Tx User",
			Role:        "listener",
			CreatedAtMS: now,
		}); err != nil {
			return err
		}
		_, err := st.InsertEventTx(ctx, tx, "epoch-a", "station.status", json.RawMessage(`{"status":"warming"}`), now)
		return err
	})
	if err != nil {
		t.Fatalf("transaction: %v", err)
	}
	if _, err := st.UserByID(ctx, "usr_tx"); err != nil {
		t.Fatalf("user was not committed: %v", err)
	}
	if latest, _ := st.LatestEventSeq(ctx, "epoch-a"); latest == 0 {
		t.Error("event was not committed")
	}

	err = st.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := st.CreateUserTx(ctx, tx, CreateUserParams{
			ID:          "usr_rollback",
			Principal:   "local:rollback",
			DisplayName: "Rollback User",
			Role:        "listener",
			CreatedAtMS: now,
		}); err != nil {
			return err
		}
		if _, err := st.InsertEventTx(ctx, tx, "epoch-a", "station.status", json.RawMessage(`{}`), now); err != nil {
			return err
		}
		return context.Canceled
	})
	if err == nil {
		t.Fatal("expected rollback error")
	}
	if _, err := st.UserByID(ctx, "usr_rollback"); err == nil {
		t.Error("rolled-back user is present")
	}
	// The first transaction's event remains; the rolled-back event must not.
	if count, _ := st.LatestEventSeq(ctx, "epoch-a"); count != 1 {
		t.Errorf("latest event after rollback = %d", count)
	}
}

func TestEventValidationAndAutoincrement(t *testing.T) {
	st, ctx := openTestStore(t)
	now := time.Now().UTC().UnixMilli()

	if _, err := st.PublishEvent(ctx, "epoch-a", "Bad Type", map[string]any{}, now); err == nil {
		t.Error("invalid event type accepted")
	}
	if _, err := st.PublishEvent(ctx, "", "station.status", map[string]any{}, now); err == nil {
		t.Error("missing epoch accepted")
	}
	if _, err := st.PublishEvent(ctx, "epoch-a", "station.status", map[string]any{}, 0); err == nil {
		t.Error("invalid timestamp accepted")
	}
	if err := st.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := st.InsertEventTx(ctx, tx, "epoch-a", "station.status", json.RawMessage(`not json`), now)
		return err
	}); err == nil {
		t.Error("invalid JSON accepted")
	}
	if _, err := st.EventsAfter(ctx, "epoch-a", -1, 10); err == nil {
		t.Error("negative cursor accepted")
	}
	if _, err := st.EventsAfter(ctx, "epoch-a", 0, 0); err == nil {
		t.Error("zero limit accepted")
	}

	last, err := st.PublishEvent(ctx, "epoch-a", "station.status", map[string]any{"status": "warming"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().ExecContext(ctx, "DELETE FROM events"); err != nil {
		t.Fatal(err)
	}
	next, err := st.PublishEvent(ctx, "epoch-a", "station.status", map[string]any{"status": "on_air"}, now+1)
	if err != nil {
		t.Fatal(err)
	}
	if next.Seq <= last.Seq {
		t.Errorf("AUTOINCREMENT reused a sequence: %d then %d", last.Seq, next.Seq)
	}
}
