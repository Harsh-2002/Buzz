package store

import (
	"context"
	"database/sql"
	"fmt"
)

// TrackSnapshot is the catalog subset needed to render program and queue
// entries.
type TrackSnapshot struct {
	ID              string
	Title           string
	AlbumName       sql.NullString
	ArtistsJSON     string
	GenresJSON      string
	ImageJSON       sql.NullString
	RuntimeMS       int64
	CatalogRevision string
	MediaRevision   string
}

// SlotSnapshot is one planned, playing, or ended program slot.
type SlotSnapshot struct {
	ID            string
	Epoch         string
	StartSample   int64
	EndSample     int64
	StartAtMS     int64
	TrackID       string
	EntryID       sql.NullString
	MediaRevision sql.NullString
	State         string
	DecisionJSON  string
	Track         *TrackSnapshot
}

// EntrySnapshot is one open-round candidate with public vote totals and the
// caller's ballot.
type EntrySnapshot struct {
	ID         string
	TrackID    string
	Rank       int
	Score      float64
	Revision   int64
	ReasonJSON string
	VoteCount  int64
	VotedByMe  bool
	Track      TrackSnapshot
}

// RoundSnapshot is the open voting round.
type RoundSnapshot struct {
	ID               string
	CutoffAtMS       int64
	CutoffSample     int64
	AlgorithmVersion int64
	Entries          []EntrySnapshot
}

// StateSnapshot is a consistent read of the UI-facing station state. The event
// cursor is read in the same transaction as the program and voting data.
type StateSnapshot struct {
	Current        *SlotSnapshot
	Planned        *SlotSnapshot
	Recent         []SlotSnapshot
	Round          *RoundSnapshot
	Votes          []string
	Likes          []string
	ReactionCounts map[string]int64
	MyReactions    []string
	EventSeq       int64
}

// LoadState reads the station state for one member at nowMS.
func (s *Store) LoadState(ctx context.Context, epoch, userID string, nowMS int64) (*StateSnapshot, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store: load state: database is not open")
	}
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("store: load state: begin: %w", err)
	}
	defer tx.Rollback()

	state := &StateSnapshot{
		Recent:         make([]SlotSnapshot, 0),
		Votes:          make([]string, 0),
		Likes:          make([]string, 0),
		ReactionCounts: make(map[string]int64),
		MyReactions:    make([]string, 0),
	}

	current, err := querySlots(ctx, tx, slotSelect+`
		WHERE s.epoch = ? AND s.state = 'playing'
		ORDER BY s.start_at_ms DESC
		LIMIT 1`, epoch)
	if err != nil {
		return nil, err
	}
	if len(current) == 1 {
		state.Current = &current[0]
	}

	planned, err := querySlots(ctx, tx, slotSelect+`
		WHERE s.epoch = ? AND s.state = 'planned'
		  AND json_extract(s.decision_json, '$.winnerReason') IS NOT NULL
		ORDER BY s.start_at_ms DESC
		LIMIT 1`, epoch)
	if err != nil {
		return nil, err
	}
	if len(planned) == 1 {
		state.Planned = &planned[0]
	}

	recent, err := querySlots(ctx, tx, slotSelect+`
		WHERE s.state = 'ended' AND s.epoch = ?
		ORDER BY s.start_at_ms DESC
		LIMIT 5`, epoch)
	if err != nil {
		return nil, err
	}
	state.Recent = recent

	round, err := s.loadRoundTx(ctx, tx, epoch, userID, nowMS)
	if err != nil {
		return nil, err
	}
	state.Round = round

	if round != nil {
		rows, err := tx.QueryContext(ctx, `
			SELECT v.entry_id
			FROM votes v
			JOIN entries e ON e.id = v.entry_id
			WHERE v.user_id = ? AND e.round_id = ?
			  AND v.invalidated_at_ms IS NULL AND v.withdrawn_at_ms IS NULL
			  AND v.expires_at_ms > ?
			ORDER BY v.first_cast_ms ASC`, userID, round.ID, nowMS)
		if err != nil {
			return nil, fmt.Errorf("store: load state: caller votes: %w", err)
		}
		for rows.Next() {
			var entryID string
			if err := rows.Scan(&entryID); err != nil {
				rows.Close()
				return nil, fmt.Errorf("store: load state: caller vote: %w", err)
			}
			state.Votes = append(state.Votes, entryID)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: load state: caller votes: %w", err)
		}
		rows.Close()
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT track_id FROM likes
		WHERE user_id = ? AND withdrawn_at_ms IS NULL
		ORDER BY created_at_ms ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("store: load state: likes: %w", err)
	}
	for rows.Next() {
		var trackID string
		if err := rows.Scan(&trackID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: load state: like: %w", err)
		}
		state.Likes = append(state.Likes, trackID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("store: load state: likes: %w", err)
	}
	rows.Close()

	if state.Current != nil {
		rows, err := tx.QueryContext(ctx, `
			SELECT kind, COUNT(*) FROM reactions
			WHERE slot_id = ? AND hidden_at_ms IS NULL
			GROUP BY kind`, state.Current.ID)
		if err != nil {
			return nil, fmt.Errorf("store: load state: reactions: %w", err)
		}
		for rows.Next() {
			var kind string
			var count int64
			if err := rows.Scan(&kind, &count); err != nil {
				rows.Close()
				return nil, fmt.Errorf("store: load state: reaction: %w", err)
			}
			state.ReactionCounts[kind] = count
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: load state: reactions: %w", err)
		}
		rows.Close()

		rows, err = tx.QueryContext(ctx, `
			SELECT kind FROM reactions
			WHERE slot_id = ? AND user_id = ? AND hidden_at_ms IS NULL
			ORDER BY at_ms ASC`, state.Current.ID, userID)
		if err != nil {
			return nil, fmt.Errorf("store: load state: own reactions: %w", err)
		}
		for rows.Next() {
			var kind string
			if err := rows.Scan(&kind); err != nil {
				rows.Close()
				return nil, fmt.Errorf("store: load state: own reaction: %w", err)
			}
			state.MyReactions = append(state.MyReactions, kind)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: load state: own reactions: %w", err)
		}
		rows.Close()
	}

	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq), 0) FROM events WHERE epoch = ?", epoch,
	).Scan(&state.EventSeq); err != nil {
		return nil, fmt.Errorf("store: load state: event cursor: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: load state: commit: %w", err)
	}
	return state, nil
}

func (s *Store) loadRoundTx(ctx context.Context, tx *sql.Tx, epoch, userID string, nowMS int64) (*RoundSnapshot, error) {
	var round RoundSnapshot
	err := tx.QueryRowContext(ctx, `
		SELECT id, cutoff_at_ms, cutoff_sample, algorithm_version
		FROM rounds
		WHERE epoch = ? AND closed_at_ms IS NULL`, epoch,
	).Scan(&round.ID, &round.CutoffAtMS, &round.CutoffSample, &round.AlgorithmVersion)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: load state: round: %w", err)
	}
	round.Entries = make([]EntrySnapshot, 0)

	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.track_id, e.rank, e.score, e.revision, e.reason_json,
		       t.id, t.title, t.album_name, t.artists_json, t.genres_json,
		       t.image_json, t.runtime_ms, t.catalog_revision, t.media_revision,
		       (SELECT COUNT(*) FROM votes v
		         WHERE v.entry_id = e.id AND v.invalidated_at_ms IS NULL
		           AND v.withdrawn_at_ms IS NULL AND v.expires_at_ms > ?) AS vote_count,
		       EXISTS(SELECT 1 FROM votes v
		         WHERE v.entry_id = e.id AND v.user_id = ? AND v.invalidated_at_ms IS NULL
		           AND v.withdrawn_at_ms IS NULL AND v.expires_at_ms > ?) AS voted_by_me
		FROM entries e
		JOIN tracks t ON t.id = e.track_id
		WHERE e.round_id = ? AND e.invalidated_at_ms IS NULL
		ORDER BY e.rank ASC`, nowMS, userID, nowMS, round.ID)
	if err != nil {
		return nil, fmt.Errorf("store: load state: entries: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var entry EntrySnapshot
		var track TrackSnapshot
		var votedByMe int
		if err := rows.Scan(
			&entry.ID, &entry.TrackID, &entry.Rank, &entry.Score, &entry.Revision, &entry.ReasonJSON,
			&track.ID, &track.Title, &track.AlbumName, &track.ArtistsJSON, &track.GenresJSON,
			&track.ImageJSON, &track.RuntimeMS, &track.CatalogRevision, &track.MediaRevision,
			&entry.VoteCount, &votedByMe,
		); err != nil {
			return nil, fmt.Errorf("store: load state: entry: %w", err)
		}
		entry.VotedByMe = votedByMe == 1
		entry.Track = track
		round.Entries = append(round.Entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load state: entries: %w", err)
	}
	return &round, nil
}

const slotSelect = `
	SELECT s.id, s.epoch, s.start_sample, s.end_sample, s.start_at_ms,
	       s.state, s.entry_id, s.media_revision, s.decision_json,
	       s.track_id,
	       t.id, t.title, t.album_name, t.artists_json, t.genres_json,
	       t.image_json, t.runtime_ms, t.catalog_revision, t.media_revision
	FROM slots s
	LEFT JOIN tracks t ON t.id = s.track_id`

func querySlots(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]SlotSnapshot, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: load state: slots: %w", err)
	}
	defer rows.Close()
	out := make([]SlotSnapshot, 0)
	for rows.Next() {
		var slot SlotSnapshot
		var slotTrackID sql.NullString
		var trackID, title, artistsJSON, genresJSON, catalogRevision, mediaRevision sql.NullString
		var albumName, imageJSON sql.NullString
		var runtimeMS sql.NullInt64
		if err := rows.Scan(
			&slot.ID, &slot.Epoch, &slot.StartSample, &slot.EndSample, &slot.StartAtMS,
			&slot.State, &slot.EntryID, &slot.MediaRevision, &slot.DecisionJSON,
			&slotTrackID,
			&trackID, &title, &albumName, &artistsJSON, &genresJSON,
			&imageJSON, &runtimeMS, &catalogRevision, &mediaRevision,
		); err != nil {
			return nil, fmt.Errorf("store: load state: slot: %w", err)
		}
		slot.TrackID = slotTrackID.String
		if trackID.Valid {
			slot.Track = &TrackSnapshot{
				ID:              trackID.String,
				Title:           title.String,
				AlbumName:       albumName,
				ArtistsJSON:     artistsJSON.String,
				GenresJSON:      genresJSON.String,
				ImageJSON:       imageJSON,
				RuntimeMS:       runtimeMS.Int64,
				CatalogRevision: catalogRevision.String,
				MediaRevision:   mediaRevision.String,
			}
		}
		out = append(out, slot)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load state: slots: %w", err)
	}
	return out, nil
}
