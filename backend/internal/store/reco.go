package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// recWriteVars caps bound parameters per INSERT. Each chunk is its own short
// transaction, so the single SQLite connection is yielded between chunks and a
// request never waits for a whole multi-thousand-row rebuild.
const recWriteVars = 1800

// RecProfileRow is the persisted taste profile. Data is little-endian-free
// JSON owned by the recs package; it is opaque to the store.
type RecProfileRow struct {
	UserID    string
	Version   int64
	Dim       int
	Data      []byte
	Session   []byte
	UpdatedAt time.Time
}

// RecItemStat is a derived per-track aggregate.
type RecItemStat struct {
	TrackID         string
	Starts          int
	Completes       int
	Skips           int
	LastStartedAt   time.Time
	LastCompletedAt time.Time
	LastSkippedAt   time.Time
	Affinity        float64
}

// RecArtistStat is a derived per-artist aggregate.
type RecArtistStat struct {
	ArtistID  string
	Starts    int
	Completes int
	Skips     int
	Affinity  float64
}

// RecGenreStat is a derived per-genre aggregate.
type RecGenreStat struct {
	GenreID   string
	Starts    int
	Completes int
	Skips     int
	Affinity  float64
}

// RecCooccur is one sparse, undirected co-listening edge.
type RecCooccur struct {
	Scope    string
	A        string
	B        string
	Count    int
	Weight   float64
	LastSeen time.Time
}

// RecDecision is one logged impression and its later outcome.
type RecDecision struct {
	ID           int64
	UserID       string
	Surface      string
	ItemID       string
	ModelVersion int64
	Score        float64
	Signals      string
	CreatedAt    time.Time
	Outcome      string
	OutcomeAt    time.Time
}

// RecModel is one model/profile build marker.
type RecModel struct {
	Version   int64
	Kind      string
	TrainedAt time.Time
	Params    string
	Metrics   string
	Status    string
}

// SaveRecProfile upserts the current profile. It is the commit marker: the
// manager writes derived tables first and calls this last, so a failed rebuild
// never leaves a newer profile pointing at older evidence.
func (s *Store) SaveRecProfile(ctx context.Context, row RecProfileRow) error {
	if len(row.Session) == 0 {
		row.Session = []byte{}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO rec_profile
		(user_id, version, dim, long_vec, session_vec, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET version=excluded.version, dim=excluded.dim,
		long_vec=excluded.long_vec, session_vec=excluded.session_vec, updated_at=excluded.updated_at`,
		row.UserID, row.Version, row.Dim, row.Data, row.Session, nowMillis(row.UpdatedAt))
	return err
}

// LoadRecProfile returns ErrNotFound when the user has no stored profile.
func (s *Store) LoadRecProfile(ctx context.Context, userID string) (*RecProfileRow, error) {
	var row RecProfileRow
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, version, dim, long_vec, session_vec, updated_at
		FROM rec_profile WHERE user_id = ?`, userID).
		Scan(&row.UserID, &row.Version, &row.Dim, &row.Data, &row.Session, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	row.UpdatedAt = fromMillis(updated)
	return &row, nil
}

// ReplaceRecStats rewrites one user's derived item/artist/genre aggregates in
// bounded chunks. A deleted-then-partial table is harmless: these rows are
// rebuildable and the profile row is only written after this succeeds.
func (s *Store) ReplaceRecStats(ctx context.Context, userID string, items []RecItemStat, artists []RecArtistStat, genres []RecGenreStat) error {
	if err := s.execRecStatement(ctx, func(tx *sql.Tx) error {
		for _, statement := range []string{
			`DELETE FROM rec_item_stat WHERE user_id = ?`,
			`DELETE FROM rec_artist_stat WHERE user_id = ?`,
			`DELETE FROM rec_genre_stat WHERE user_id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, statement, userID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	now := nowMillis(time.Now().UTC())
	if err := s.insertRecRows(ctx, "rec_item_stat",
		"user_id, track_id, starts, completes, skips, last_started_at, last_completed_at, last_skipped_at, affinity, updated_at",
		10, len(items), func(i int) []any {
			item := items[i]
			return []any{userID, item.TrackID, item.Starts, item.Completes, item.Skips,
				nowMillis(item.LastStartedAt), nowMillis(item.LastCompletedAt), nowMillis(item.LastSkippedAt),
				item.Affinity, now}
		}); err != nil {
		return err
	}
	if err := s.insertRecRows(ctx, "rec_artist_stat",
		"user_id, artist_id, starts, completes, skips, affinity, updated_at",
		7, len(artists), func(i int) []any {
			artist := artists[i]
			return []any{userID, artist.ArtistID, artist.Starts, artist.Completes, artist.Skips, artist.Affinity, now}
		}); err != nil {
		return err
	}
	return s.insertRecRows(ctx, "rec_genre_stat",
		"user_id, genre_id, starts, completes, skips, affinity, updated_at",
		7, len(genres), func(i int) []any {
			genre := genres[i]
			return []any{userID, genre.GenreID, genre.Starts, genre.Completes, genre.Skips, genre.Affinity, now}
		})
}

// ReplaceRecCooccur rewrites one scope's sparse top edges in bounded chunks.
func (s *Store) ReplaceRecCooccur(ctx context.Context, scope string, edges []RecCooccur) error {
	if err := s.execRecStatement(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM rec_cooccur WHERE scope = ?`, scope)
		return err
	}); err != nil {
		return err
	}
	// Canonicalize, drop invalid/self edges, and keep the last duplicate. The
	// old row-at-a-time path used INSERT OR REPLACE, which tolerated these.
	valid := make([]RecCooccur, 0, len(edges))
	index := make(map[cooccurRow]int, len(edges))
	for _, edge := range edges {
		a, b := edge.A, edge.B
		if a > b {
			a, b = b, a
		}
		if a == "" || b == "" || a == b {
			continue
		}
		edge.A, edge.B = a, b
		key := cooccurRow{a: a, b: b}
		if position, ok := index[key]; ok {
			valid[position] = edge
			continue
		}
		index[key] = len(valid)
		valid = append(valid, edge)
	}
	return s.insertRecRows(ctx, "rec_cooccur", "scope, track_a, track_b, count, weight, last_seen",
		6, len(valid), func(i int) []any {
			edge := valid[i]
			return []any{scope, edge.A, edge.B, edge.Count, edge.Weight, nowMillis(edge.LastSeen)}
		})
}

type cooccurRow struct {
	a string
	b string
}

func (s *Store) execRecStatement(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) insertRecRows(ctx context.Context, table, columns string, width, total int, value func(int) []any) error {
	if total == 0 {
		return nil
	}
	perStatement := recWriteVars / width
	if perStatement < 1 {
		perStatement = 1
	}
	if perStatement > 250 {
		perStatement = 250
	}
	row := "(" + strings.TrimSuffix(strings.Repeat("?,", width), ",") + ")"
	prefix := "INSERT INTO " + table + " (" + columns + ") VALUES "
	for start := 0; start < total; start += perStatement {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := perStatement
		if remaining := total - start; count > remaining {
			count = remaining
		}
		var b strings.Builder
		b.WriteString(prefix)
		args := make([]any, 0, count*width)
		for i := 0; i < count; i++ {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(row)
			args = append(args, value(start+i)...)
		}
		if err := s.execRecStatement(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, b.String(), args...)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// LoadRecCooccur returns the stored edges for one scope.
func (s *Store) LoadRecCooccur(ctx context.Context, scope string) ([]RecCooccur, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT scope, track_a, track_b, count, weight, last_seen
		FROM rec_cooccur WHERE scope = ? ORDER BY weight DESC`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecCooccur
	for rows.Next() {
		var edge RecCooccur
		var last int64
		if err := rows.Scan(&edge.Scope, &edge.A, &edge.B, &edge.Count, &edge.Weight, &last); err != nil {
			return nil, err
		}
		edge.LastSeen = fromMillis(last)
		out = append(out, edge)
	}
	return out, rows.Err()
}

// InsertRecDecisions appends a bounded batch of impressions.
func (s *Store) InsertRecDecisions(ctx context.Context, decisions []RecDecision) error {
	if len(decisions) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range decisions {
		if d.UserID == "" || d.ItemID == "" || d.Surface == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rec_decision
			(user_id, surface, item_id, model_version, score, signals, created_at, outcome, outcome_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			d.UserID, d.Surface, d.ItemID, d.ModelVersion, d.Score, d.Signals,
			nowMillis(d.CreatedAt), d.Outcome, nowMillis(d.OutcomeAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecentRecDecisions returns the newest decision rows for debugging and the
// Phase 2 learned-weight dataset. It is never exposed to the browser.
func (s *Store) RecentRecDecisions(ctx context.Context, userID string, limit int) ([]RecDecision, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, surface, item_id, model_version,
		score, signals, created_at, outcome, outcome_at FROM rec_decision
		WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RecDecision
	for rows.Next() {
		var d RecDecision
		var created, outcomeAt int64
		if err := rows.Scan(&d.ID, &d.UserID, &d.Surface, &d.ItemID, &d.ModelVersion,
			&d.Score, &d.Signals, &created, &d.Outcome, &outcomeAt); err != nil {
			return nil, err
		}
		d.CreatedAt = fromMillis(created)
		d.OutcomeAt = fromMillis(outcomeAt)
		out = append(out, d)
	}
	return out, rows.Err()
}

// MarkRecDecisionOutcome attaches a play/skip outcome to recent impressions of
// one item. An existing outcome is never overwritten, so a later skip cannot
// erase an earlier complete.
func (s *Store) MarkRecDecisionOutcome(ctx context.Context, userID, itemID, outcome string, at time.Time, window time.Duration) error {
	if window <= 0 {
		window = 10 * time.Minute
	}
	cutoff := nowMillis(at.Add(-window))
	_, err := s.db.ExecContext(ctx, `UPDATE rec_decision SET outcome = ?, outcome_at = ?
		WHERE user_id = ? AND item_id = ? AND created_at >= ?
		AND (outcome = '' OR outcome = 'started')`,
		outcome, nowMillis(at), userID, itemID, cutoff)
	return err
}

// PurgeRecDecisions enforces local retention (default 90 days in the manager).
func (s *Store) PurgeRecDecisions(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM rec_decision WHERE created_at < ?`, nowMillis(before))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// PurgeFeedback removes expired recommendation feedback. Active feedback is
// already filtered on read; deleting old rows keeps the table bounded without
// changing the user-visible 30-day window.
func (s *Store) PurgeFeedback(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM feedback WHERE expires_at <= ?`, nowMillis(before))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// RecordRecModel records one profile/model build.
func (s *Store) RecordRecModel(ctx context.Context, model RecModel) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO rec_model
		(version, kind, trained_at, params, metrics, status) VALUES (?, ?, ?, ?, ?, ?)`,
		model.Version, model.Kind, nowMillis(model.TrainedAt), model.Params, model.Metrics, model.Status)
	return err
}

// ClearRecommendationData removes every derived recommendation row for one
// account. It is an explicit account-deletion/clear-history action; ordinary
// sign-out deliberately keeps another device's data.
func (s *Store) ClearRecommendationData(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`DELETE FROM rec_item_stat WHERE user_id = ?`,
		`DELETE FROM rec_artist_stat WHERE user_id = ?`,
		`DELETE FROM rec_genre_stat WHERE user_id = ?`,
		`DELETE FROM rec_profile WHERE user_id = ?`,
		`DELETE FROM rec_decision WHERE user_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, statement, userID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM rec_cooccur WHERE scope = ?`, "user:"+userID); err != nil {
		return err
	}
	return tx.Commit()
}
