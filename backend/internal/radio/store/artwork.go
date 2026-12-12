package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// ArtworkTrack is the eligibility/image metadata for an artwork request.
type ArtworkTrack struct {
	ID        string
	ImageJSON string
	Eligible  bool
}

// AiredTrackSourceID resolves played station tracks for the private library bridge.
func (s *Store) AiredTrackSourceID(ctx context.Context, trackID, epoch string, nowMS int64) (string, error) {
	var sourceID string
	err := s.read.QueryRowContext(ctx, `
		SELECT t.jellyfin_id
		FROM tracks t
		WHERE t.id = ? AND t.catalog_active = 1 AND t.suppressed_at_ms IS NULL
		  AND EXISTS (SELECT 1 FROM slots s WHERE s.track_id = t.id
		    AND ((s.epoch = ? AND s.state = 'playing') OR
		         (s.state = 'ended' AND s.start_at_ms >= ?)))`,
		trackID, epoch, nowMS-(24*time.Hour).Milliseconds(),
	).Scan(&sourceID)
	return sourceID, err
}

// ArtworkTrack exposes images only for entries visible in the station's
// program or voting round. The underlying Jellyfin catalog is not browsable.
func (s *Store) ArtworkTrack(ctx context.Context, trackID, epoch string, nowMS int64) (ArtworkTrack, error) {
	var imageJSON sql.NullString
	var suppressed sql.NullInt64
	var visible int
	err := s.read.QueryRowContext(ctx, `
		SELECT t.image_json, t.suppressed_at_ms,
		       EXISTS(
		         SELECT 1 FROM slots s
		         WHERE s.track_id = t.id AND (
		           (s.epoch = ? AND (s.state = 'playing' OR
		             (s.state = 'planned' AND json_extract(s.decision_json, '$.winnerReason') IS NOT NULL)))
		           OR (s.state = 'ended' AND s.start_at_ms >= ?)
		         )
		       ) OR EXISTS(
		         SELECT 1 FROM entries e JOIN rounds r ON r.id = e.round_id
		         WHERE e.track_id = t.id AND e.invalidated_at_ms IS NULL
		           AND r.epoch = ? AND r.closed_at_ms IS NULL
		       )
		FROM tracks t WHERE t.id = ?`,
		epoch, nowMS-int64((24*time.Hour)/time.Millisecond), epoch, trackID,
	).Scan(&imageJSON, &suppressed, &visible)
	if err != nil {
		if err == sql.ErrNoRows {
			return ArtworkTrack{}, sql.ErrNoRows
		}
		return ArtworkTrack{}, fmt.Errorf("store: artwork track: %w", err)
	}
	return ArtworkTrack{
		ID:        trackID,
		ImageJSON: imageJSON.String,
		Eligible:  imageJSON.Valid && imageJSON.String != "" && !suppressed.Valid && visible == 1,
	}, nil
}
