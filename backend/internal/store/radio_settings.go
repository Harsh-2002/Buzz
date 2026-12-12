package store

import "context"

// InitRadioPublic preserves the saved setting and initializes new stations as private.
func (s *Store) InitRadioPublic(ctx context.Context) (bool, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO radio_settings(id, public) VALUES (1, 0)`); err != nil {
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
