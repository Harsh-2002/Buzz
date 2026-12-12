package store

import (
	"context"
	"database/sql"
	"errors"
)

// Bounds and default for how often a projection may be refreshed from
// Jellyfin, in minutes. The API enforces them; the table CHECK repeats them.
const (
	DefaultLibraryRefreshMinutes = 15
	MinLibraryRefreshMinutes     = 1
	MaxLibraryRefreshMinutes     = 1440
)

// LibraryPreferences is the per-Jellyfin-account library refresh preference.
// An account that never saved one reads the default at revision 0; the
// revision increases on every committed write.
type LibraryPreferences struct {
	RefreshMinutes int
	Revision       int64
}

// GetLibraryPreferences returns the saved preferences or the defaults.
func (s *Store) GetLibraryPreferences(ctx context.Context, serverID, userID string) (LibraryPreferences, error) {
	prefs := LibraryPreferences{RefreshMinutes: DefaultLibraryRefreshMinutes}
	err := s.db.QueryRowContext(ctx, `
		SELECT refresh_minutes, revision FROM library_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&prefs.RefreshMinutes, &prefs.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryPreferences{RefreshMinutes: DefaultLibraryRefreshMinutes}, nil
	}
	return prefs, err
}

// LibraryRefreshMinutes returns the account's saved interval for the catalog
// scheduler; ok is false when nothing was saved.
func (s *Store) LibraryRefreshMinutes(ctx context.Context, serverID, userID string) (int, bool) {
	var minutes int
	err := s.db.QueryRowContext(ctx, `
		SELECT refresh_minutes FROM library_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&minutes)
	if err != nil || minutes < MinLibraryRefreshMinutes || minutes > MaxLibraryRefreshMinutes {
		return 0, false
	}
	return minutes, true
}

// UpdateLibraryPreferences saves the refresh interval. When expectedRevision
// is not nil it must equal the saved revision or ErrConflict is returned and
// nothing changes. Read and write share one transaction.
func (s *Store) UpdateLibraryPreferences(ctx context.Context, serverID, userID string, refreshMinutes int, expectedRevision *int64) (LibraryPreferences, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LibraryPreferences{}, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `
		SELECT revision FROM library_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LibraryPreferences{}, err
	}
	if expectedRevision != nil && *expectedRevision != current {
		return LibraryPreferences{}, ErrConflict
	}
	prefs := LibraryPreferences{RefreshMinutes: refreshMinutes, Revision: current + 1}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO library_preferences (server_id, user_id, refresh_minutes, revision)
		VALUES (?1, ?2, ?3, ?4)
		ON CONFLICT (server_id, user_id) DO UPDATE SET
			refresh_minutes = excluded.refresh_minutes,
			revision = excluded.revision`,
		serverID, userID, prefs.RefreshMinutes, prefs.Revision); err != nil {
		return LibraryPreferences{}, err
	}
	if err := tx.Commit(); err != nil {
		return LibraryPreferences{}, err
	}
	return prefs, nil
}
