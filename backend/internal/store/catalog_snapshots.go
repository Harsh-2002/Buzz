package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const catalogSnapshotRetention = 30 * 24 * time.Hour

// MaxCatalogSnapshotBytes bounds one durable projection row. A snapshot above
// this limit is never written or loaded, so a single account cannot grow the
// catalog cache without bound.
const MaxCatalogSnapshotBytes = 64 << 20

// CatalogSnapshot is the durable, account-scoped catalog cache row. Data is
// the validated projection JSON; no token or credential is stored here.
type CatalogSnapshot struct {
	ServerID        string // upstream Jellyfin server ID
	UserID          string // upstream Jellyfin user ID
	LibraryKey      string // configured library ID, or "auto"
	LibraryID       string // app-facing library ID
	LibrarySourceID string // upstream Jellyfin library ID
	BuiltAt         time.Time
	SyncedAt        time.Time
	Data            []byte
}

func (s *Store) LoadCatalogSnapshot(ctx context.Context, serverID, userID, libraryKey string) (*CatalogSnapshot, error) {
	var snapshot CatalogSnapshot
	var builtAt, syncedAt int64
	var bytes int
	err := s.db.QueryRowContext(ctx, `SELECT server_id, user_id, library_key, library_id,
		library_source_id, built_at, synced_at, data, bytes
		FROM catalog_snapshots WHERE server_id = ? AND user_id = ? AND library_key = ?`,
		serverID, userID, libraryKey).
		Scan(&snapshot.ServerID, &snapshot.UserID, &snapshot.LibraryKey, &snapshot.LibraryID,
			&snapshot.LibrarySourceID, &builtAt, &syncedAt, &snapshot.Data, &bytes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if snapshot.Data == nil || len(snapshot.Data) == 0 || len(snapshot.Data) > MaxCatalogSnapshotBytes ||
		bytes != len(snapshot.Data) {
		return nil, errors.New("store: invalid catalog snapshot")
	}
	snapshot.BuiltAt = fromMillis(builtAt)
	snapshot.SyncedAt = fromMillis(syncedAt)
	return &snapshot, nil
}

func (s *Store) SaveCatalogSnapshot(ctx context.Context, snapshot CatalogSnapshot) error {
	if snapshot.ServerID == "" || snapshot.UserID == "" || snapshot.LibraryKey == "" ||
		snapshot.LibraryID == "" || snapshot.LibrarySourceID == "" ||
		len(snapshot.Data) == 0 || len(snapshot.Data) > MaxCatalogSnapshotBytes ||
		snapshot.BuiltAt.IsZero() || snapshot.SyncedAt.IsZero() {
		return errors.New("store: invalid catalog snapshot")
	}
	now := time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_snapshots
		(server_id, user_id, library_key, library_id, library_source_id, built_at, synced_at, data, bytes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(server_id, user_id, library_key) DO UPDATE SET
			library_id = excluded.library_id,
			library_source_id = excluded.library_source_id,
			built_at = excluded.built_at,
			synced_at = excluded.synced_at,
			data = excluded.data,
			bytes = excluded.bytes,
			updated_at = excluded.updated_at`,
		snapshot.ServerID, snapshot.UserID, snapshot.LibraryKey, snapshot.LibraryID,
		snapshot.LibrarySourceID, nowMillis(snapshot.BuiltAt), nowMillis(snapshot.SyncedAt),
		snapshot.Data, len(snapshot.Data), nowMillis(now)); err != nil {
		return err
	}
	// Bound old account snapshots even if those accounts never return.
	if _, err := tx.ExecContext(ctx, `DELETE FROM catalog_snapshots WHERE updated_at < ?`,
		nowMillis(now.Add(-catalogSnapshotRetention))); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteCatalogSnapshot(ctx context.Context, serverID, userID, libraryKey string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM catalog_snapshots
		WHERE server_id = ? AND user_id = ? AND library_key = ?`, serverID, userID, libraryKey)
	return err
}

// DeleteCatalogSnapshotsForUser removes every durable catalog row for one
// upstream account. This backs explicit invalidation across servers and
// libraries; normal expiry remains time- and size-bounded.
func (s *Store) DeleteCatalogSnapshotsForUser(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM catalog_snapshots WHERE user_id = ?`, userID)
	return err
}
