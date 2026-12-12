package store

import (
	"context"
	"strings"
)

// renditionBatchSize stays well below SQLite's default variable limit. One
// query per batch replaces one query per artifact in the download lifecycle
// scan, which is the hot path for a large album manifest.
const renditionBatchSize = 400

// GetRenditions reads many rendition rows in batches. Unknown IDs are absent
// from the result. The shape matches GetRendition so callers can use the same
// artifact conversion.
func (s *Store) GetRenditions(ctx context.Context, ids []string) (map[string]*Rendition, error) {
	out := make(map[string]*Rendition, len(ids))
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	for start := 0; start < len(unique); start += renditionBatchSize {
		end := min(start+renditionBatchSize, len(unique))
		chunk := unique[start:end]
		query := `SELECT id, track_id, source_id, source_validator, profile, state,
			content_type, bytes, sha256, etag, path, attempts, error, created_at, updated_at
			FROM download_renditions WHERE id IN (` +
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",") + `)`
		args := make([]any, len(chunk))
		for index, id := range chunk {
			args[index] = id
		}
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var r Rendition
			var created, updated int64
			if err := rows.Scan(&r.ID, &r.TrackID, &r.SourceID, &r.SourceValidator, &r.Profile,
				&r.State, &r.ContentType, &r.Bytes, &r.SHA256, &r.ETag, &r.Path,
				&r.Attempts, &r.Error, &created, &updated); err != nil {
				rows.Close()
				return nil, err
			}
			r.CreatedAt = fromMillis(created)
			r.UpdatedAt = fromMillis(updated)
			row := r
			out[r.ID] = &row
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}
