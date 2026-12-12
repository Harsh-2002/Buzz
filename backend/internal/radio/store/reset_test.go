package store

import (
	"context"
	"testing"
)

func TestContinueEpochPreservesProgramAndBallot(t *testing.T) {
	st, _ := openTestStore(t)
	db := st.SQL()
	ctx := context.Background()
	insertBaseCatalog(t, st)
	insertRound(t, st, "r1", 1000, 5000, 9216)
	mustExec(t, db, `INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('e1', 'r1', 't1', 1, 0.5, 0, '{}')`)
	mustExec(t, db, `INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES('e1', 'u1', 1000, 4000)`)
	mustExec(t, db, `INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, state, decision_json)
		VALUES('playing', 'epoch-1', 0, 9216, 1000, 't1', 'e1', 'playing', '{}')`)
	mustExec(t, db, `INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, entry_id, state, decision_json)
		VALUES('planned', 'epoch-1', 9216, 18432, 2000, 't1', 'e1', 'planned', '{}')`)

	if err := st.SavePlayoutCheckpoint(ctx, "playing", 4410); err != nil {
		t.Fatal(err)
	}
	if err := st.ContinueEpoch(ctx, "epoch-2"); err != nil {
		t.Fatal(err)
	}
	if got := queryInt(t, db, "SELECT COUNT(*) FROM rounds WHERE epoch = 'epoch-2' AND closed_at_ms IS NULL"); got != 1 {
		t.Errorf("open rounds in new epoch = %d", got)
	}
	if got := queryInt(t, db, "SELECT COUNT(*) FROM votes WHERE invalidated_at_ms IS NULL"); got != 1 {
		t.Errorf("preserved votes = %d", got)
	}
	if got := queryInt(t, db, "SELECT COUNT(*) FROM slots WHERE epoch = 'epoch-2' AND state IN ('playing', 'planned')"); got != 2 {
		t.Errorf("preserved slots = %d", got)
	}
	if got := queryInt(t, db, "SELECT sample FROM playout_checkpoint WHERE slot_id = 'playing'"); got != 4410 {
		t.Errorf("preserved checkpoint = %d", got)
	}
}
