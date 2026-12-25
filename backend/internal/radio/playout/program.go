package playout

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/eligibility"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/promotion"
)

type slotRow struct {
	SlotID        string
	EntryID       sql.NullString
	TrackID       string
	MediaRevision sql.NullString
	StartSample   int64
	EndSample     int64
	JellyfinID    string
	Title         string
	AlbumName     sql.NullString
	ArtistsJSON   string
	GenresJSON    string
	RuntimeMS     int64
	ResumeSample  sql.NullInt64
	Playing       bool
	LockedNextID  string
	Confirmed     bool
}

type entryRow struct {
	EntryID       string
	TrackID       string
	Rank          int
	JellyfinID    string
	Title         string
	AlbumName     sql.NullString
	ArtistsJSON   string
	GenresJSON    string
	RuntimeMS     int64
	MediaRevision sql.NullString
}

type programInput struct {
	SlotID        string
	EntryID       string
	TrackID       string
	RoundID       string
	Rank          int
	MediaRevision string
	JellyfinID    string
	Title         string
	AlbumName     string
	ArtistsJSON   string
	GenresJSON    string
	RuntimeMS     int64
	StartSample   int64
}

func (e *Engine) plannedSlot(ctx context.Context) (*slotRow, error) {
	var row slotRow
	err := e.store.SQL().QueryRowContext(ctx, `
		SELECT s.id, s.entry_id, s.track_id, s.media_revision, s.start_sample, s.end_sample,
		       t.jellyfin_id, t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms,
		       json_extract(s.decision_json, '$.winnerReason') IS NOT NULL
		FROM slots s
		JOIN tracks t ON t.id = s.track_id
		WHERE s.epoch = ? AND s.state = 'planned'
		ORDER BY s.start_at_ms ASC, s.id ASC
		LIMIT 1`, e.epoch).Scan(
		&row.SlotID, &row.EntryID, &row.TrackID, &row.MediaRevision,
		&row.StartSample, &row.EndSample, &row.JellyfinID, &row.Title,
		&row.AlbumName, &row.ArtistsJSON, &row.GenresJSON, &row.RuntimeMS, &row.Confirmed,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (e *Engine) activeSlot(ctx context.Context) (*slotRow, error) {
	var row slotRow
	err := e.store.SQL().QueryRowContext(ctx, `
		SELECT s.id, s.entry_id, s.track_id, s.media_revision, s.start_sample, s.end_sample,
		       t.jellyfin_id, t.title, t.album_name, t.artists_json, t.genres_json, t.runtime_ms,
		       c.sample, COALESCE((SELECT planned.id FROM slots planned
		           WHERE planned.epoch = s.epoch AND planned.state = 'planned'
		             AND json_extract(planned.decision_json, '$.winnerReason') IS NOT NULL), '')
		FROM slots s JOIN tracks t ON t.id = s.track_id
		LEFT JOIN playout_checkpoint c ON c.slot_id = s.id
		WHERE s.epoch = ? AND s.state = 'playing'`, e.epoch).Scan(
		&row.SlotID, &row.EntryID, &row.TrackID, &row.MediaRevision,
		&row.StartSample, &row.EndSample, &row.JellyfinID, &row.Title,
		&row.AlbumName, &row.ArtistsJSON, &row.GenresJSON, &row.RuntimeMS, &row.ResumeSample, &row.LockedNextID,
	)
	row.Playing = true
	return &row, err
}

// errUnusableProgram marks a rendition that retrying the same slot can never
// fix (invalid encoding, over-limit size, empty stream). The caller suppresses
// that track and lets the queue continue instead of stalling the station.
var errUnusableProgram = errors.New("playout: program cannot be prepared")

func isUnusableProgram(err error) bool {
	return errors.Is(err, errUnusableProgram)
}

func isMissingTrack(err error) bool {
	var upstream *jellyfin.StatusError
	return errors.As(err, &upstream) && (upstream.StatusCode == http.StatusNotFound || upstream.StatusCode == http.StatusGone)
}

func (e *Engine) recoverMissingStartupSlot(ctx context.Context, row *slotRow) error {
	return e.recoverStartupSlot(ctx, row, func(ctx context.Context, now int64) error {
		return e.markMissingTrack(ctx, row.TrackID, row.EntryID.String, now)
	})
}

func (e *Engine) recoverUnusableStartupSlot(ctx context.Context, row *slotRow) error {
	return e.recoverStartupSlot(ctx, row, func(ctx context.Context, now int64) error {
		return e.markUnusableTrack(ctx, row.TrackID, row.EntryID.String, now)
	})
}

func (e *Engine) recoverStartupSlot(
	ctx context.Context,
	row *slotRow,
	mark func(context.Context, int64) error,
) error {
	now := e.now().UnixMilli()
	if err := mark(ctx, now); err != nil {
		return err
	}
	if row.Confirmed {
		if _, err := promotion.Fallback(ctx, e.store, e.epoch, row.SlotID, now); !errors.Is(err, promotion.ErrNoEligible) {
			return err
		}
	}
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'aborted' WHERE id = ? AND state IN ('playing', 'planned')", row.SlotID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE rounds SET closed_at_ms = MAX(?, opened_at_ms)
			WHERE epoch = ? AND closed_at_ms IS NULL
			  AND NOT EXISTS (SELECT 1 FROM slots WHERE epoch = ? AND state = 'planned')`,
			now, e.epoch, e.epoch)
		return err
	})
}

// markUnusableTrack suppresses a rendition the station cannot prepare without
// deleting it from the library, and invalidates its round entry so fallback
// and future rounds move on.
func (e *Engine) markUnusableTrack(ctx context.Context, trackID, entryID string, now int64) error {
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			UPDATE tracks SET suppressed_at_ms = COALESCE(suppressed_at_ms, ?) WHERE id = ?`,
			now, trackID); err != nil {
			return err
		}
		if entryID == "" {
			return nil
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE entries SET invalidated_at_ms = ?
			WHERE id = ? AND invalidated_at_ms IS NULL`, now, entryID)
		return err
	})
}

func (e *Engine) markMissingTrack(ctx context.Context, trackID, entryID string, now int64) error {
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE tracks SET catalog_active = 0 WHERE id = ?", trackID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE entries SET invalidated_at_ms = ?
			WHERE id = ? AND invalidated_at_ms IS NULL`, now, entryID)
		return err
	})
}

func (e *Engine) programInputFromSlot(ctx context.Context, row *slotRow) programInput {
	input := programInput{
		SlotID:        row.SlotID,
		TrackID:       row.TrackID,
		JellyfinID:    row.JellyfinID,
		Title:         row.Title,
		AlbumName:     row.AlbumName.String,
		ArtistsJSON:   row.ArtistsJSON,
		GenresJSON:    row.GenresJSON,
		RuntimeMS:     row.RuntimeMS,
		StartSample:   row.StartSample,
		MediaRevision: row.MediaRevision.String,
	}
	if row.EntryID.Valid {
		input.EntryID = row.EntryID.String
		_ = e.store.SQL().QueryRowContext(ctx,
			"SELECT round_id, rank FROM entries WHERE id = ?", row.EntryID.String).
			Scan(&input.RoundID, &input.Rank)
	}
	return input
}

func programInputFromEntry(row *entryRow) programInput {
	return programInput{
		EntryID:       row.EntryID,
		TrackID:       row.TrackID,
		Rank:          row.Rank,
		MediaRevision: row.MediaRevision.String,
		JellyfinID:    row.JellyfinID,
		Title:         row.Title,
		AlbumName:     row.AlbumName.String,
		ArtistsJSON:   row.ArtistsJSON,
		GenresJSON:    row.GenresJSON,
		RuntimeMS:     row.RuntimeMS,
	}
}

func (e *Engine) nextEntry(ctx context.Context, roundID string, rank int) (*entryRow, error) {
	var row entryRow
	err := e.store.SQL().QueryRowContext(ctx, `
		SELECT e.id, e.track_id, e.rank, t.jellyfin_id, t.title, t.album_name,
		       t.artists_json, t.genres_json, t.runtime_ms, t.media_revision
		FROM entries e
		JOIN tracks t ON t.id = e.track_id
		WHERE e.round_id = ? AND e.rank > ? AND e.invalidated_at_ms IS NULL
		ORDER BY e.rank ASC
		LIMIT 1`, roundID, rank).Scan(
		&row.EntryID, &row.TrackID, &row.Rank, &row.JellyfinID, &row.Title,
		&row.AlbumName, &row.ArtistsJSON, &row.GenresJSON, &row.RuntimeMS, &row.MediaRevision,
	)
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (e *Engine) fetchProgram(ctx context.Context, input programInput) (*program, error) {
	if !eligibility.Playable(input.RuntimeMS) {
		return nil, fmt.Errorf("%w: runtime %d ms is outside the station limit", errUnusableProgram, input.RuntimeMS)
	}
	fetchCtx, cancel := context.WithTimeout(ctx, e.fetchTimeout)
	defer cancel()
	body, err := e.fetcher.Fetch(fetchCtx, audio.ProfileAAC, input.JellyfinID)
	if err != nil {
		if errors.Is(err, audio.ErrRenditionTooLarge) {
			return nil, fmt.Errorf("%w: %v", errUnusableProgram, err)
		}
		return nil, fmt.Errorf("playout: fetch AAC: %w", err)
	}
	stream, err := audio.ParseAAC(body, audio.Limits{MaxBytes: audio.MaxRenditionBytes})
	if err != nil {
		return nil, fmt.Errorf("%w: parse AAC: %v", errUnusableProgram, err)
	}
	segments, err := audio.SegmentAAC(stream, input.StartSample)
	if err != nil {
		return nil, fmt.Errorf("%w: segment AAC: %v", errUnusableProgram, err)
	}
	artists := parseStrings(input.ArtistsJSON)
	genres := parseStrings(input.GenresJSON)
	var album *string
	if strings.TrimSpace(input.AlbumName) != "" {
		value := input.AlbumName
		album = &value
	}
	endSample := input.StartSample + stream.Info.SampleCount
	if endSample <= input.StartSample {
		return nil, fmt.Errorf("%w: empty program", errUnusableProgram)
	}
	return &program{
		SlotID:        input.SlotID,
		EntryID:       input.EntryID,
		TrackID:       input.TrackID,
		JellyfinID:    input.JellyfinID,
		RoundID:       input.RoundID,
		Rank:          input.Rank,
		MediaRevision: input.MediaRevision,
		Title:         input.Title,
		Album:         album,
		Artists:       artists,
		Genres:        genres,
		DurationMS:    input.RuntimeMS,
		StartSample:   input.StartSample,
		EndSample:     endSample,
		Segments:      segments,
	}, nil
}

func (e *Engine) insertPlanned(ctx context.Context, prog *program, startSample int64) (string, error) {
	slotID := randomID("slt")
	startAt := e.sampleToWall(startSample)
	decision, _ := json.Marshal(map[string]any{"reason": "Prefetched next"})
	err := e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'aborted' WHERE epoch = ? AND state = 'planned'", e.epoch); err != nil {
			return fmt.Errorf("playout: clear planned slot: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO slots(
				id, epoch, start_sample, end_sample, start_at_ms, track_id,
				entry_id, media_revision, state, decision_json
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'planned', ?)`,
			slotID, e.epoch, startSample, prog.EndSample, startAt, prog.TrackID,
			nullString(prog.EntryID), nullString(prog.MediaRevision), string(decision)); err != nil {
			return fmt.Errorf("playout: insert planned slot: %w", err)
		}
		return nil
	})
	return slotID, err
}

func parseStrings(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func randomID(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("playout: crypto/rand failed: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(raw[:])
}

func (e *Engine) programEligible(ctx context.Context, prog *program) (bool, error) {
	if prog == nil || prog.EntryID == "" {
		return false, nil
	}
	var active int
	var suppressed sql.NullInt64
	var invalidated sql.NullInt64
	var runtimeMS int64
	err := e.store.SQL().QueryRowContext(ctx, `
		SELECT t.catalog_active, t.suppressed_at_ms, e.invalidated_at_ms, t.runtime_ms
		FROM entries e JOIN tracks t ON t.id = e.track_id
		WHERE e.id = ?`, prog.EntryID).Scan(&active, &suppressed, &invalidated, &runtimeMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return active == 1 && !suppressed.Valid && !invalidated.Valid && eligibility.Playable(runtimeMS), nil
}
