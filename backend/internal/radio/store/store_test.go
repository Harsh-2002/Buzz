package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return st, ctx
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func queryInt(t *testing.T, db *sql.DB, query string) int {
	t.Helper()
	var value int
	if err := db.QueryRow(query).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

func TestOpenMigratesAndReusesDatabase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := Open(ctx, dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if want := filepath.Join(dir, "radio.db"); st.Path() != want {
		t.Errorf("Path = %q, want %q", st.Path(), want)
	}
	db := st.SQL()

	if got := queryInt(t, db, "PRAGMA user_version"); got != 3 {
		t.Errorf("user_version = %d, want 3", got)
	}
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journal, "wal") {
		t.Errorf("journal_mode = %q", journal)
	}
	if got := queryInt(t, db, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d", got)
	}
	if got := queryInt(t, db, "PRAGMA busy_timeout"); got != 2000 {
		t.Errorf("busy_timeout = %d", got)
	}
	if got := queryInt(t, db, "PRAGMA synchronous"); got != 2 {
		t.Errorf("synchronous = %d, want FULL (2)", got)
	}

	wantTables := []string{
		"affinity", "analysis", "audit", "entries", "events", "feedback",
		"invites", "likes", "playout_checkpoint", "reactions", "renditions", "rounds",
		"schema_migrations", "sessions", "shows", "slots", "station",
		"track_artists", "track_genres", "tracks", "users", "votes",
	}
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	gotTables := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		gotTables[name] = true
	}
	rows.Close()
	for _, name := range wantTables {
		if !gotTables[name] {
			t.Errorf("missing table %q", name)
		}
	}
	if len(gotTables) != len(wantTables) {
		t.Errorf("tables = %v, want exactly %v", gotTables, wantTables)
	}

	if err := st.Check(ctx); err != nil {
		t.Errorf("Check: %v", err)
	}
	if err := st.Integrity(ctx); err != nil {
		t.Errorf("Integrity: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening must not reapply the migration or change the schema version.
	st, err = Open(ctx, dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st.Close()
	if got := queryInt(t, st.SQL(), "SELECT COUNT(*) FROM schema_migrations"); got != 3 {
		t.Errorf("schema_migrations count = %d, want 3", got)
	}
	if got := queryInt(t, st.SQL(), "PRAGMA user_version"); got != 3 {
		t.Errorf("user_version after reopen = %d", got)
	}
}

func TestSchemaContainsMilestoneColumns(t *testing.T) {
	st, _ := openTestStore(t)
	db := st.SQL()

	type column struct {
		typ     string
		notNull bool
	}
	columns := func(table string) map[string]column {
		t.Helper()
		rows, err := db.Query("PRAGMA table_info(" + table + ")")
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		defer rows.Close()
		out := make(map[string]column)
		for rows.Next() {
			var cid, notNull, pk int
			var name, typ string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
				t.Fatalf("scan table_info(%s): %v", table, err)
			}
			out[name] = column{typ: typ, notNull: notNull == 1}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}

	rounds := columns("rounds")
	if c, ok := rounds["cutoff_at_ms"]; !ok || c.typ != "INTEGER" || !c.notNull {
		t.Errorf("rounds.cutoff_at_ms = %+v, present=%v", c, ok)
	}
	if c, ok := rounds["cutoff_sample"]; !ok || c.typ != "INTEGER" || !c.notNull {
		t.Errorf("rounds.cutoff_sample = %+v, present=%v", c, ok)
	}
	users := columns("users")
	if c, ok := users["muted_until_ms"]; !ok || c.typ != "INTEGER" {
		t.Errorf("users.muted_until_ms = %+v, present=%v", c, ok)
	}
	invites := columns("invites")
	if c, ok := invites["display_name"]; !ok || c.typ != "TEXT" {
		t.Errorf("invites.display_name = %+v, present=%v", c, ok)
	}
	votes := columns("votes")
	if c, ok := votes["invalidated_at_ms"]; !ok || c.typ != "INTEGER" {
		t.Errorf("votes.invalidated_at_ms = %+v, present=%v", c, ok)
	}
	likes := columns("likes")
	for _, name := range []string{"withdrawn_at_ms", "first_credited_at_ms"} {
		if c, ok := likes[name]; !ok || c.typ != "INTEGER" {
			t.Errorf("likes.%s = %+v, present=%v", name, c, ok)
		}
	}
	tracks := columns("tracks")
	for _, name := range []string{"catalog_revision", "media_revision"} {
		if c, ok := tracks[name]; !ok || c.typ != "TEXT" || !c.notNull {
			t.Errorf("tracks.%s = %+v, present=%v", name, c, ok)
		}
	}
	slots := columns("slots")
	if c, ok := slots["media_revision"]; !ok || c.typ != "TEXT" {
		t.Errorf("slots.media_revision = %+v, present=%v", c, ok)
	}
	station := columns("station")
	if _, ok := station["next_event_seq"]; ok {
		t.Error("station.next_event_seq should be removed")
	}
	entries := columns("entries")
	if c, ok := entries["score"]; !ok || c.typ != "REAL" {
		t.Errorf("entries.score = %+v, present=%v", c, ok)
	}
	if c, ok := entries["revision"]; !ok || c.typ != "INTEGER" || !c.notNull {
		t.Errorf("entries.revision = %+v, present=%v", c, ok)
	}
	feedback := columns("feedback")
	for _, name := range []string{
		"handle_id", "last_seq", "last_position_ms", "last_heartbeat_at_ms",
		"heard_ms", "joined_early", "completed", "skipped", "signal", "finalized_at_ms",
	} {
		if _, ok := feedback[name]; !ok {
			t.Errorf("feedback is missing anti-cheat column %q", name)
		}
	}

	rows, err := db.Query(`SELECT name, sql FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ToUpper(ddl), "STRICT") {
			t.Errorf("table %s is not STRICT", name)
		}
	}
}

func insertBaseCatalog(t *testing.T, st *Store) {
	t.Helper()
	db := st.SQL()
	mustExec(t, db, `INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u1', 'principal-1', 'Listener One', 'listener', 1000)`)
	mustExec(t, db, `INSERT INTO tracks(id, jellyfin_id, catalog_revision, media_revision, title, artists_json, genres_json, runtime_ms, catalog_active, last_seen_ms)
		VALUES('t1', 'jf-1', 'cat-1', 'media-1', 'Track One', '[]', '["pop"]', 240000, 1, 1000)`)
}

func insertRound(t *testing.T, st *Store, id string, openedAt, cutoffAt, cutoffSample int64) {
	t.Helper()
	mustExec(t, st.SQL(), `INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES(?, 'epoch-1', ?, ?, ?, 1, '{}')`, id, openedAt, cutoffAt, cutoffSample)
}

func TestForeignKeysAndOpenRoundGuard(t *testing.T) {
	st, _ := openTestStore(t)
	db := st.SQL()
	insertBaseCatalog(t, st)

	insertRound(t, st, "r1", 1000, 5000, 9216)
	mustExec(t, db, `INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('e1', 'r1', 't1', 1, 0.75, 1, '{}')`)
	mustExec(t, db, `INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
		VALUES('e1', 'u1', 1000, 2000)`)

	if _, err := db.Exec(`INSERT INTO rounds(id, epoch, opened_at_ms, cutoff_at_ms, cutoff_sample, algorithm_version, details_json)
		VALUES('r2', 'epoch-1', 2000, 6000, 18432, 1, '{}')`); err == nil {
		t.Fatal("a second open round was accepted")
	}
	mustExec(t, db, `UPDATE rounds SET closed_at_ms = 3000 WHERE id = 'r1'`)
	insertRound(t, st, "r2", 3000, 7000, 18432)

	if _, err := db.Exec(`INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('orphan', 'missing-round', 't1', 2, 0.1, 0, '{}')`); err == nil {
		t.Fatal("entry with a missing round was accepted")
	}
	if _, err := db.Exec(`INSERT INTO likes(user_id, track_id, created_at_ms)
		VALUES('u1', 'missing-track', 1000)`); err == nil {
		t.Fatal("like with a missing track was accepted")
	}

	mustExec(t, db, `DELETE FROM rounds WHERE id = 'r1'`)
	if got := queryInt(t, db, "SELECT COUNT(*) FROM entries"); got != 0 {
		t.Errorf("entries after round cascade = %d, want 0", got)
	}
	if got := queryInt(t, db, "SELECT COUNT(*) FROM votes"); got != 0 {
		t.Errorf("votes after round cascade = %d, want 0", got)
	}
	if err := st.Integrity(context.Background()); err != nil {
		t.Errorf("Integrity: %v", err)
	}
}

func feedbackInsert(db *sql.DB, slotID, userID, handle string, lastSeq, lastPosition, heard int) error {
	_, err := db.Exec(`INSERT INTO feedback(
		slot_id, user_id, handle_id, heard_ms, joined_early,
		last_seq, last_position_ms, last_heartbeat_at_ms
	) VALUES(?, ?, ?, ?, 1, ?, ?, 2000)`,
		slotID, userID, handle, heard, lastSeq, lastPosition)
	return err
}

func TestFeedbackAntiCheatConstraints(t *testing.T) {
	st, _ := openTestStore(t)
	db := st.SQL()
	insertBaseCatalog(t, st)
	mustExec(t, db, `INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u2', 'principal-2', 'Listener Two', 'listener', 1000)`)
	mustExec(t, db, `INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u3', 'principal-3', 'Listener Three', 'listener', 1000)`)
	mustExec(t, db, `INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES('u4', 'principal-4', 'Listener Four', 'listener', 1000)`)
	mustExec(t, db, `INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s1', 'epoch-1', 0, 9216, 1000, 't1', 'ended', '{}')`)

	if err := feedbackInsert(db, "s1", "u1", "handle-1", 2, 15000, 15000); err != nil {
		t.Fatalf("valid feedback: %v", err)
	}
	if err := feedbackInsert(db, "s1", "u2", "handle-2", -1, 1000, 1000); err == nil {
		t.Fatal("negative sequence was accepted")
	}
	if err := feedbackInsert(db, "s1", "u3", "handle-3", 1, 2000, -1); err == nil {
		t.Fatal("negative heard_ms was accepted")
	}
	if err := feedbackInsert(db, "s1", "u4", "handle-4", 1, 2000, 1000); err != nil {
		t.Fatalf("valid feedback for u4: %v", err)
	}
	if _, err := db.Exec(`UPDATE feedback SET joined_early = 2 WHERE slot_id = 's1' AND user_id = 'u4'`); err == nil {
		t.Fatal("invalid joined_early was accepted")
	}
	if _, err := db.Exec(`UPDATE feedback SET signal = 1.5 WHERE slot_id = 's1' AND user_id = 'u4'`); err == nil {
		t.Fatal("out-of-range signal was accepted")
	}
}

func TestSlotGuards(t *testing.T) {
	st, _ := openTestStore(t)
	db := st.SQL()
	insertBaseCatalog(t, st)

	mustExec(t, db, `INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s1', 'epoch-1', 0, 9216, 1000, 't1', 'planned', '{}')`)
	if _, err := db.Exec(`INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s2', 'epoch-1', 9216, 18432, 2000, 't1', 'planned', '{}')`); err == nil {
		t.Fatal("a second planned slot was accepted")
	}
	mustExec(t, db, `UPDATE slots SET state = 'ended' WHERE id = 's1'`)
	mustExec(t, db, `INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s3', 'epoch-2', 0, 9216, 1000, 't1', 'playing', '{}')`)
	if _, err := db.Exec(`INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s4', 'epoch-2', 9216, 18432, 2000, 't1', 'playing', '{}')`); err == nil {
		t.Fatal("a second playing slot was accepted")
	}
	if _, err := db.Exec(`INSERT INTO slots(id, epoch, start_sample, end_sample, start_at_ms, track_id, state, decision_json)
		VALUES('s5', 'epoch-3', 0, 0, 3000, 't1', 'ended', '{}')`); err == nil {
		t.Fatal("a zero-length slot was accepted")
	}
}

func TestIntegrityDetectsForeignKeyViolation(t *testing.T) {
	st, ctx := openTestStore(t)
	db := st.SQL()
	insertBaseCatalog(t, st)

	// Simulate damage from a buggy writer that bypassed the enforced pragma.
	if _, err := db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
		VALUES('bad', 'missing-round', 't1', 1, 0.5, 0, '{}')`)
	if err := st.Integrity(ctx); err == nil {
		t.Fatal("Integrity did not report the foreign key violation")
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
}
