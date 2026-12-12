package store

import (
	"context"
	"time"
)

// LiveSessions returns the account's unexpired app sessions on one server,
// newest first, with their decrypted upstream tokens. It does not touch idle
// TTLs. Callers use it to find another valid token for shared catalog work and
// to tell whether any session remains for an account.
func (s *Store) LiveSessions(ctx context.Context, serverID, userID string) ([]Session, error) {
	now := nowMillis(time.Now().UTC())
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM sessions
		WHERE server_id = ? AND user_id = ? AND expires_at > ? AND idle_expires_at > ?
		ORDER BY last_seen_at DESC, created_at DESC`, serverID, userID, now, now)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	out := make([]Session, 0, len(ids))
	for _, id := range ids {
		session, err := s.session(ctx, `WHERE id = ?`, id, false)
		if err != nil {
			continue // expired or removed between the two reads
		}
		out = append(out, *session)
	}
	return out, nil
}
