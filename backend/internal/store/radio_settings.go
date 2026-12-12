package store

import "context"

// InitRadioPublic applies the startup default only until a setting exists.
func (s *Store) InitRadioPublic(ctx context.Context, initial bool) (bool, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO radio_settings(id, public) VALUES (1, ?)`, initial); err != nil {
		return false, err
	}
	var public bool
	err := s.db.QueryRowContext(ctx, `SELECT public FROM radio_settings WHERE id = 1`).Scan(&public)
	return public, err
}

func (s *Store) SetRadioPublic(ctx context.Context, public bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE radio_settings SET public = ? WHERE id = 1`, public)
	return err
}
