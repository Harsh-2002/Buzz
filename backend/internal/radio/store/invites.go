package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const inviteSelect = `
	SELECT id, token_hash, kind, role, display_name, created_by, bound_user_id,
	       created_at_ms, expires_at_ms, redeemed_at_ms, redeemed_by,
	       revoked_at_ms, attempts
	FROM invites`

// CreateInvite stores a new one-use invite in its own transaction.
func (s *Store) CreateInvite(ctx context.Context, params CreateInviteParams) (Invite, error) {
	var invite Invite
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		created, err := s.CreateInviteTx(ctx, tx, params)
		if err != nil {
			return err
		}
		invite = created
		return nil
	})
	return invite, err
}

// CreateInviteTx stores a new invite inside an existing transaction.
func (s *Store) CreateInviteTx(ctx context.Context, tx *sql.Tx, params CreateInviteParams) (Invite, error) {
	if tx == nil {
		return Invite{}, errors.New("store: create invite: nil transaction")
	}
	if params.ID == "" {
		return Invite{}, errors.New("store: create invite: id is required")
	}
	if len(params.TokenHash) != 32 {
		return Invite{}, errors.New("store: create invite: token hash must be 32 bytes")
	}
	if params.Kind != "member" && params.Kind != "device" {
		return Invite{}, fmt.Errorf("store: create invite: invalid kind %q", params.Kind)
	}
	if !validRole(params.Role) {
		return Invite{}, fmt.Errorf("store: create invite: invalid role %q", params.Role)
	}
	if params.Kind == "device" && params.BoundUserID == "" {
		return Invite{}, errors.New("store: create invite: device invite requires a bound user")
	}
	if params.Kind == "member" && params.BoundUserID != "" {
		return Invite{}, errors.New("store: create invite: member invite cannot be bound")
	}
	if params.Kind == "device" && params.DisplayName != "" {
		return Invite{}, errors.New("store: create invite: device invite cannot carry a display name")
	}
	if params.CreatedAtMS <= 0 || params.ExpiresAtMS <= params.CreatedAtMS {
		return Invite{}, errors.New("store: create invite: invalid validity window")
	}
	invite := Invite{
		ID:          params.ID,
		TokenHash:   append([]byte(nil), params.TokenHash...),
		Kind:        params.Kind,
		Role:        params.Role,
		CreatedAtMS: params.CreatedAtMS,
		ExpiresAtMS: params.ExpiresAtMS,
	}
	if params.DisplayName != "" {
		invite.DisplayName = sql.NullString{String: params.DisplayName, Valid: true}
	}
	if params.CreatedBy != "" {
		invite.CreatedBy = sql.NullString{String: params.CreatedBy, Valid: true}
	}
	if params.BoundUserID != "" {
		invite.BoundUserID = sql.NullString{String: params.BoundUserID, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO invites(
			id, token_hash, kind, role, display_name, created_by, bound_user_id,
			created_at_ms, expires_at_ms, attempts
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		invite.ID, invite.TokenHash, invite.Kind, invite.Role, invite.DisplayName,
		invite.CreatedBy, invite.BoundUserID, invite.CreatedAtMS, invite.ExpiresAtMS); err != nil {
		return Invite{}, fmt.Errorf("store: create invite: %w", err)
	}
	return invite, nil
}

// InviteByTokenHash looks up an invite by the SHA-256 hash of its clear code.
func (s *Store) InviteByTokenHash(ctx context.Context, hash []byte) (Invite, error) {
	return scanInvite(s.db.QueryRowContext(ctx, inviteSelect+" WHERE token_hash = ?", hash))
}

// InviteByTokenHashTx looks up an invite inside an existing transaction.
func (s *Store) InviteByTokenHashTx(ctx context.Context, tx *sql.Tx, hash []byte) (Invite, error) {
	if tx == nil {
		return Invite{}, errors.New("store: invite by token: nil transaction")
	}
	return scanInvite(tx.QueryRowContext(ctx, inviteSelect+" WHERE token_hash = ?", hash))
}

// InviteByID loads an invite by radio ID.
func (s *Store) InviteByID(ctx context.Context, id string) (Invite, error) {
	return scanInvite(s.db.QueryRowContext(ctx, inviteSelect+" WHERE id = ?", id))
}

func scanInvite(row scanner) (Invite, error) {
	var invite Invite
	if err := row.Scan(
		&invite.ID,
		&invite.TokenHash,
		&invite.Kind,
		&invite.Role,
		&invite.DisplayName,
		&invite.CreatedBy,
		&invite.BoundUserID,
		&invite.CreatedAtMS,
		&invite.ExpiresAtMS,
		&invite.RedeemedAtMS,
		&invite.RedeemedBy,
		&invite.RevokedAtMS,
		&invite.Attempts,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Invite{}, sql.ErrNoRows
		}
		return Invite{}, fmt.Errorf("store: scan invite: %w", err)
	}
	return invite, nil
}

// MarkInviteRedeemedTx atomically consumes an open invite. It returns false
// when the invite was already redeemed, revoked, or expired.
func (s *Store) MarkInviteRedeemedTx(ctx context.Context, tx *sql.Tx, inviteID, userID string, nowMS int64) (bool, error) {
	if tx == nil {
		return false, errors.New("store: redeem invite: nil transaction")
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE invites
		SET redeemed_at_ms = ?, redeemed_by = ?
		WHERE id = ? AND redeemed_at_ms IS NULL AND revoked_at_ms IS NULL
		  AND expires_at_ms > ?`,
		nowMS, userID, inviteID, nowMS)
	if err != nil {
		return false, fmt.Errorf("store: redeem invite: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: redeem invite: %w", err)
	}
	return affected == 1, nil
}

// RecordInviteFailure increments the attempt counter in its own short
// transaction and revokes the invite at maxAttempts. It returns the new count
// and whether the invite is now revoked.
func (s *Store) RecordInviteFailure(ctx context.Context, inviteID string, maxAttempts int, nowMS int64) (int64, bool, error) {
	if maxAttempts < 1 {
		return 0, false, errors.New("store: record invite failure: max attempts must be positive")
	}
	var attempts int64
	var revoked bool
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var current int64
		var revokedAt sql.NullInt64
		if err := tx.QueryRowContext(ctx,
			"SELECT attempts, revoked_at_ms FROM invites WHERE id = ?", inviteID,
		).Scan(&current, &revokedAt); err != nil {
			return fmt.Errorf("store: record invite failure: %w", err)
		}
		current++
		if !revokedAt.Valid && current >= int64(maxAttempts) {
			revokedAt = sql.NullInt64{Int64: nowMS, Valid: true}
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE invites SET attempts = ?, revoked_at_ms = ? WHERE id = ?",
			current, revokedAt, inviteID,
		); err != nil {
			return fmt.Errorf("store: record invite failure: %w", err)
		}
		attempts = current
		revoked = revokedAt.Valid
		return nil
	})
	return attempts, revoked, err
}

// RevokeInvite revokes an unredeemed invite.
func (s *Store) RevokeInvite(ctx context.Context, inviteID string, nowMS int64) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE invites SET revoked_at_ms = COALESCE(revoked_at_ms, ?) WHERE id = ?",
			nowMS, inviteID); err != nil {
			return fmt.Errorf("store: revoke invite: %w", err)
		}
		return nil
	})
}
