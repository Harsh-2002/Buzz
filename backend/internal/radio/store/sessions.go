package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const sessionSelect = `
	SELECT s.id, s.token_hash, s.user_id, s.invite_id, s.csrf_hash,
	       s.device_label, s.auth_source, s.expires_at_ms, s.last_seen_ms,
	       u.id, u.principal, u.display_name, u.role,
	       u.banned_at_ms, u.muted_until_ms, u.created_at_ms
	FROM sessions s
	JOIN users u ON u.id = s.user_id`

// CreateSession stores a session in its own short transaction.
func (s *Store) CreateSession(ctx context.Context, params CreateSessionParams) (Session, error) {
	var session Session
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		created, err := s.CreateSessionTx(ctx, tx, params)
		if err != nil {
			return err
		}
		session = created
		return nil
	})
	return session, err
}

// CreateSessionTx stores a session inside an existing transaction.
func (s *Store) CreateSessionTx(ctx context.Context, tx *sql.Tx, params CreateSessionParams) (Session, error) {
	if tx == nil {
		return Session{}, errors.New("store: create session: nil transaction")
	}
	if params.ID == "" || params.UserID == "" {
		return Session{}, errors.New("store: create session: id and user are required")
	}
	if len(params.TokenHash) != 32 {
		return Session{}, errors.New("store: create session: token hash must be 32 bytes")
	}
	if len(params.CSRFHash) != 32 {
		return Session{}, errors.New("store: create session: CSRF hash must be 32 bytes")
	}
	switch params.AuthSource {
	case "invite", "device", "proxy":
	default:
		return Session{}, fmt.Errorf("store: create session: invalid auth source %q", params.AuthSource)
	}
	if params.ExpiresAtMS <= params.LastSeenMS || params.LastSeenMS <= 0 {
		return Session{}, errors.New("store: create session: invalid expiry window")
	}
	session := Session{
		ID:          params.ID,
		TokenHash:   append([]byte(nil), params.TokenHash...),
		UserID:      params.UserID,
		CSRFHash:    append([]byte(nil), params.CSRFHash...),
		AuthSource:  params.AuthSource,
		ExpiresAtMS: params.ExpiresAtMS,
		LastSeenMS:  params.LastSeenMS,
	}
	if params.InviteID != "" {
		session.InviteID = sql.NullString{String: params.InviteID, Valid: true}
	}
	if params.DeviceLabel != "" {
		session.DeviceLabel = sql.NullString{String: params.DeviceLabel, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions(
			id, token_hash, user_id, invite_id, csrf_hash, device_label,
			auth_source, expires_at_ms, last_seen_ms
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.TokenHash, session.UserID, session.InviteID,
		session.CSRFHash, session.DeviceLabel, session.AuthSource,
		session.ExpiresAtMS, session.LastSeenMS); err != nil {
		return Session{}, fmt.Errorf("store: create session: %w", err)
	}
	return session, nil
}

// SessionByTokenHash loads a session and its member by token hash.
func (s *Store) SessionByTokenHash(ctx context.Context, hash []byte) (SessionUser, error) {
	return scanSessionUser(s.read.QueryRowContext(ctx, sessionSelect+" WHERE s.token_hash = ?", hash))
}

// SessionByTokenHashTx loads a session and member inside an existing
// transaction.
func (s *Store) SessionByTokenHashTx(ctx context.Context, tx *sql.Tx, hash []byte) (SessionUser, error) {
	if tx == nil {
		return SessionUser{}, errors.New("store: session by token: nil transaction")
	}
	return scanSessionUser(tx.QueryRowContext(ctx, sessionSelect+" WHERE s.token_hash = ?", hash))
}

func scanSessionUser(row scanner) (SessionUser, error) {
	var joined SessionUser
	var session Session
	var user User
	if err := row.Scan(
		&session.ID,
		&session.TokenHash,
		&session.UserID,
		&session.InviteID,
		&session.CSRFHash,
		&session.DeviceLabel,
		&session.AuthSource,
		&session.ExpiresAtMS,
		&session.LastSeenMS,
		&user.ID,
		&user.Principal,
		&user.DisplayName,
		&user.Role,
		&user.BannedAtMS,
		&user.MutedUntilMS,
		&user.CreatedAtMS,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SessionUser{}, sql.ErrNoRows
		}
		return SessionUser{}, fmt.Errorf("store: scan session: %w", err)
	}
	joined.Session = session
	joined.User = user
	return joined, nil
}

// TouchSession records activity unless another request already refreshed it.
func (s *Store) TouchSession(ctx context.Context, sessionID string, lastSeenMS, nowMS int64) error {
	if _, err := s.db.ExecContext(ctx,
		"UPDATE sessions SET last_seen_ms = ? WHERE id = ? AND last_seen_ms = ?", nowMS, sessionID, lastSeenMS); err != nil {
		return fmt.Errorf("store: touch session: %w", err)
	}
	return nil
}

// DeleteSessionByTokenHash revokes one session by token hash.
func (s *Store) DeleteSessionByTokenHash(ctx context.Context, hash []byte) error {
	if _, err := s.db.ExecContext(ctx,
		"DELETE FROM sessions WHERE token_hash = ?", hash); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

// DeleteSessionByID revokes one session by database ID.
func (s *Store) DeleteSessionByID(ctx context.Context, sessionID string) error {
	if _, err := s.db.ExecContext(ctx,
		"DELETE FROM sessions WHERE id = ?", sessionID); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

// RevokeUserSessions revokes all sessions for a member and returns the count.
func (s *Store) RevokeUserSessions(ctx context.Context, userID string) (int64, error) {
	result, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
	if err != nil {
		return 0, fmt.Errorf("store: revoke user sessions: %w", err)
	}
	return result.RowsAffected()
}

// CountSessions returns the number of stored sessions.
func (s *Store) CountSessions(ctx context.Context) (int64, error) {
	var count int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count sessions: %w", err)
	}
	return count, nil
}
