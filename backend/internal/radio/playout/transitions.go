package playout

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type wireTrack struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artist     string   `json:"artist"`
	Artists    []string `json:"artists,omitempty"`
	Album      *string  `json:"album"`
	DurationMs int64    `json:"durationMs"`
	Genres     []string `json:"genres,omitempty"`
}

type wireSlot struct {
	ID          string    `json:"id"`
	TrackID     string    `json:"trackId"`
	Track       wireTrack `json:"track"`
	State       string    `json:"state"`
	StartSample int64     `json:"startSample"`
	EndSample   int64     `json:"endSample"`
	StartAtMs   int64     `json:"startAtMs"`
	EndAtMs     int64     `json:"endAtMs"`
	EntryID     *string   `json:"entryId"`
	Decision    *string   `json:"decision"`
}

func (e *Engine) startTransaction(ctx context.Context, prog *program, epochStart, nowMS int64, resumed bool) error {
	startAt := epochStart + prog.StartSample*1000/audio.StationSampleRate
	endAt := epochStart + prog.EndSample*1000/audio.StationSampleRate
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		state := "planned"
		if resumed {
			state = "playing"
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE slots
			SET state = 'playing', start_sample = ?, end_sample = ?, start_at_ms = ?, media_revision = ?
			WHERE id = ? AND state = ?`,
			prog.StartSample, prog.EndSample, startAt, nullString(prog.MediaRevision), prog.SlotID, state)
		if err != nil {
			return fmt.Errorf("playout: start slot: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil || affected != 1 {
			return fmt.Errorf("playout: planned slot %s was not available", prog.SlotID)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE entries SET invalidated_at_ms = ? WHERE id = ? AND invalidated_at_ms IS NULL`,
			nowMS, prog.EntryID); err != nil {
			return fmt.Errorf("playout: remove playing entry from queue: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE votes SET invalidated_at_ms = ? WHERE entry_id = ? AND invalidated_at_ms IS NULL`,
			nowMS, prog.EntryID); err != nil {
			return fmt.Errorf("playout: consume votes for playing entry: %w", err)
		}
		if err := updateRoundCutoffTx(ctx, tx, prog, e.epoch, epochStart, nowMS, resumed); err != nil {
			return err
		}
		if resumed {
			if _, err := tx.ExecContext(ctx, `
				UPDATE slots SET start_at_ms = ?
				WHERE epoch = ? AND state = 'planned'`, endAt, e.epoch); err != nil {
				return err
			}
		}
		if err := insertProgramEvent(ctx, e.store, tx, e.epoch, prog, startAt, endAt, nowMS, resumed); err != nil {
			return err
		}
		return insertQueueEventTx(ctx, e.store, tx, e.epoch, nowMS)
	})
}

func (e *Engine) transitionTransaction(ctx context.Context, current, next *program, nowMS int64) error {
	epochStart := e.EpochStartMS()
	startAt := epochStart + next.StartSample*1000/audio.StationSampleRate
	endAt := epochStart + next.EndSample*1000/audio.StationSampleRate
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'ended' WHERE id = ? AND state = 'playing'", current.SlotID); err != nil {
			return fmt.Errorf("playout: end slot: %w", err)
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE slots
			SET state = 'playing', start_sample = ?, end_sample = ?, start_at_ms = ?, media_revision = ?
			WHERE id = ? AND state = 'planned'`,
			next.StartSample, next.EndSample, startAt, nullString(next.MediaRevision), next.SlotID)
		if err != nil {
			return fmt.Errorf("playout: advance slot: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil || affected != 1 {
			return fmt.Errorf("playout: planned slot %s was not available", next.SlotID)
		}
		if next.RoundID != "" {
			if _, err := tx.ExecContext(ctx,
				"UPDATE rounds SET closed_at_ms = COALESCE(closed_at_ms, ?) WHERE id = ?", nowMS, next.RoundID); err != nil {
				return fmt.Errorf("playout: close promoted round: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE votes SET invalidated_at_ms = ?
				WHERE invalidated_at_ms IS NULL AND entry_id = ?`, nowMS, next.EntryID); err != nil {
				return fmt.Errorf("playout: invalidate promoted votes: %w", err)
			}
		}
		if err := insertProgramEvent(ctx, e.store, tx, e.epoch, next, startAt, endAt, nowMS, false); err != nil {
			return err
		}
		return insertQueueEventTx(ctx, e.store, tx, e.epoch, nowMS)
	})
}

func (e *Engine) finishTransaction(ctx context.Context, current *program, nowMS int64) error {
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'ended' WHERE id = ? AND state = 'playing'", current.SlotID); err != nil {
			return fmt.Errorf("playout: finish slot: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'aborted' WHERE epoch = ? AND state = 'planned'", e.epoch); err != nil {
			return fmt.Errorf("playout: discard unavailable next slot: %w", err)
		}
		data, _ := json.Marshal(map[string]any{"current": nil, "next": nil})
		_, err := e.store.InsertEventTx(ctx, tx, e.epoch, "program.changed", data, nowMS)
		return err
	})
}

func (e *Engine) clearNext(ctx context.Context, current *program, slotID string, nowMS int64) error {
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE slots SET state = 'aborted' WHERE id = ? AND state = 'planned'", slotID); err != nil {
			return err
		}
		startAt, endAt := e.sampleToWall(current.StartSample), e.sampleToWall(current.EndSample)
		return insertProgramEvent(ctx, e.store, tx, e.epoch, current, startAt, endAt, nowMS, false)
	})
}

func updateRoundCutoffTx(ctx context.Context, tx *sql.Tx, prog *program, epoch string, epochStart, nowMS int64, resumed bool) error {
	if prog.RoundID == "" && !resumed {
		return nil
	}
	cutoffSample := prog.EndSample - cutoffLeadSamples
	if cutoffSample <= prog.StartSample {
		cutoffSample = prog.StartSample + (prog.EndSample-prog.StartSample)/2
	}
	cutoffAt := epochStart + cutoffSample*1000/audio.StationSampleRate
	if cutoffAt <= nowMS {
		cutoffAt = nowMS + 1000
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE rounds SET cutoff_sample = ?, cutoff_at_ms = MAX(?, opened_at_ms + 1)
		WHERE (id = ? OR (? AND epoch = ?)) AND closed_at_ms IS NULL
		  AND json_extract(details_json, '$.promotion.winner') IS NULL`,
		cutoffSample, cutoffAt, prog.RoundID, resumed, epoch); err != nil {
		return fmt.Errorf("playout: update round cutoff: %w", err)
	}
	return nil
}

func insertProgramEvent(ctx context.Context, st *store.Store, tx *sql.Tx, epoch string, prog *program, startAt, endAt, nowMS int64, resumed bool) error {
	artist := ""
	if len(prog.Artists) > 0 {
		artist = prog.Artists[0]
	}
	var entryID *string
	if prog.EntryID != "" {
		value := prog.EntryID
		entryID = &value
	}
	slot := wireSlot{
		ID:      prog.SlotID,
		TrackID: prog.TrackID,
		Track: wireTrack{
			ID:         prog.TrackID,
			Title:      prog.Title,
			Artist:     artist,
			Artists:    prog.Artists,
			Album:      prog.Album,
			DurationMs: prog.DurationMS,
			Genres:     prog.Genres,
		},
		State:       "playing",
		StartSample: prog.StartSample,
		EndSample:   prog.EndSample,
		StartAtMs:   startAt,
		EndAtMs:     endAt,
		EntryID:     entryID,
	}
	payload := map[string]any{"current": slot}
	if !resumed {
		payload["next"] = nil
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("playout: encode program event: %w", err)
	}
	if _, err := st.InsertEventTx(ctx, tx, epoch, "program.changed", data, nowMS); err != nil {
		return err
	}
	return nil
}

type queueEntryWire struct {
	ID        string    `json:"id"`
	TrackID   string    `json:"trackId"`
	Track     wireTrack `json:"track"`
	Rank      int       `json:"rank"`
	Score     float64   `json:"score"`
	Reason    *string   `json:"reason"`
	VoteCount int64     `json:"voteCount"`
	VotedByMe bool      `json:"votedByMe"`
	Locked    bool      `json:"locked"`
	Revision  int64     `json:"revision"`
}

type queueRoundWire struct {
	ID               string           `json:"id"`
	CutoffAtMs       int64            `json:"cutoffAtMs"`
	CutoffSample     int64            `json:"cutoffSample"`
	Entries          []queueEntryWire `json:"entries"`
	AlgorithmVersion int64            `json:"algorithmVersion"`
}

func insertQueueEventTx(ctx context.Context, st *store.Store, tx *sql.Tx, epoch string, nowMS int64) error {
	var round queueRoundWire
	err := tx.QueryRowContext(ctx, `
		SELECT id, cutoff_at_ms, cutoff_sample, algorithm_version
		FROM rounds WHERE epoch = ? AND closed_at_ms IS NULL`, epoch).
		Scan(&round.ID, &round.CutoffAtMs, &round.CutoffSample, &round.AlgorithmVersion)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("playout: read queue round: %w", err)
	}
	var payload any
	if err == sql.ErrNoRows {
		payload = map[string]any{"round": nil}
	} else {
		round.Entries = make([]queueEntryWire, 0)
		rows, err := tx.QueryContext(ctx, `
			SELECT e.id, e.track_id, e.rank, e.score, e.revision, e.reason_json,
			       t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms,
			       (SELECT COUNT(*) FROM votes v
			         WHERE v.entry_id = e.id AND v.invalidated_at_ms IS NULL
			           AND v.withdrawn_at_ms IS NULL AND v.expires_at_ms > ?)
			FROM entries e JOIN tracks t ON t.id = e.track_id
			WHERE e.round_id = ? AND e.invalidated_at_ms IS NULL
			ORDER BY e.rank ASC`, nowMS, round.ID)
		if err != nil {
			return fmt.Errorf("playout: read queue entries: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var entry queueEntryWire
			var album sql.NullString
			var artistsJSON, genresJSON, reasonJSON string
			var durationMS int64
			if err := rows.Scan(
				&entry.ID, &entry.TrackID, &entry.Rank, &entry.Score, &entry.Revision, &reasonJSON,
				&entry.Track.Title, &album, &artistsJSON, &genresJSON, &durationMS, &entry.VoteCount,
			); err != nil {
				return fmt.Errorf("playout: scan queue entry: %w", err)
			}
			entry.Track.ID = entry.TrackID
			entry.Track.DurationMs = durationMS
			entry.Track.Artists = parseStrings(artistsJSON)
			entry.Track.Genres = parseStrings(genresJSON)
			if len(entry.Track.Artists) > 0 {
				entry.Track.Artist = entry.Track.Artists[0]
			}
			if album.Valid {
				value := album.String
				entry.Track.Album = &value
			}
			entry.Reason = reasonFromJSON(reasonJSON)
			round.Entries = append(round.Entries, entry)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("playout: read queue entries: %w", err)
		}
		payload = map[string]any{"round": round}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("playout: encode queue event: %w", err)
	}
	if _, err := st.InsertEventTx(ctx, tx, epoch, "queue.changed", data, nowMS); err != nil {
		return err
	}
	return nil
}

func reasonFromJSON(raw string) *string {
	var object struct {
		Reason string `json:"reason"`
		Label  string `json:"label"`
	}
	if err := json.Unmarshal([]byte(raw), &object); err == nil {
		for _, value := range []string{object.Reason, object.Label} {
			if value != "" {
				return &value
			}
		}
	}
	var text string
	if err := json.Unmarshal([]byte(raw), &text); err == nil && text != "" {
		return &text
	}
	return nil
}
