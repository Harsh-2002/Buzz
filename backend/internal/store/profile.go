package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ProfilePreferences is the per-Jellyfin-account display name preference.
// An empty DisplayName means "use the Jellyfin name". Revision starts at 0
// for an account that never saved one and increases on every committed write,
// including a clear.
type ProfilePreferences struct {
	DisplayName string
	Revision    int64
}

// GetProfile returns the saved profile preferences; an account with no row has
// no display name and revision 0.
func (s *Store) GetProfile(ctx context.Context, serverID, userID string) (ProfilePreferences, error) {
	var prefs ProfilePreferences
	err := s.db.QueryRowContext(ctx, `
		SELECT display_name, revision FROM profile_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&prefs.DisplayName, &prefs.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ProfilePreferences{}, nil
	}
	return prefs, err
}

// UpdateProfile saves displayName ("" clears it). When expectedRevision is not
// nil it must equal the saved revision or the write returns ErrConflict and
// changes nothing. The connection pool has one connection, and the read and
// write share one transaction, so two racing writers cannot both pass the check.
func (s *Store) UpdateProfile(ctx context.Context, serverID, userID, displayName string, expectedRevision *int64) (ProfilePreferences, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProfilePreferences{}, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `
		SELECT revision FROM profile_preferences WHERE server_id = ? AND user_id = ?`,
		serverID, userID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ProfilePreferences{}, err
	}
	if expectedRevision != nil && *expectedRevision != current {
		return ProfilePreferences{}, ErrConflict
	}
	prefs := ProfilePreferences{DisplayName: displayName, Revision: current + 1}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO profile_preferences (server_id, user_id, display_name, revision)
		VALUES (?1, ?2, ?3, ?4)
		ON CONFLICT (server_id, user_id) DO UPDATE SET
			display_name = excluded.display_name,
			revision = excluded.revision`,
		serverID, userID, prefs.DisplayName, prefs.Revision); err != nil {
		return ProfilePreferences{}, err
	}
	if err := tx.Commit(); err != nil {
		return ProfilePreferences{}, err
	}
	return prefs, nil
}

// DisplayName returns the profile name the Jellyfin account with this user ID
// chose, for Party to show other members and guests. ok is false when the
// account has none (or the lookup fails): the caller then uses the Jellyfin
// name. A Jellyfin user ID is unique to its server, and this deployment serves
// one Jellyfin server, so the server ID is not part of the lookup. The name was
// validated when saved; it is display text only and never an authorization input.
func (s *Store) DisplayName(userID string) (string, bool) {
	if userID == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var name string
	err := s.db.QueryRowContext(ctx, `
		SELECT display_name FROM profile_preferences
		WHERE user_id = ? AND display_name <> ''
		ORDER BY revision DESC LIMIT 1`, userID).Scan(&name)
	if err != nil || name == "" {
		return "", false
	}
	return name, true
}
