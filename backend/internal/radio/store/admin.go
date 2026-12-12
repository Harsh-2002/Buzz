package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	// ErrLastAdmin prevents removing or banning the last active administrator.
	ErrLastAdmin = errors.New("store: cannot remove the last admin")
	// ErrNotFound is returned by admin mutations for unknown targets.
	ErrNotFound = errors.New("store: not found")
	// ErrInvalidAdminChange is returned for invalid admin updates.
	ErrInvalidAdminChange = errors.New("store: invalid admin change")
)

// AdminUser is a member row with session count.
type AdminUser struct {
	User
	SessionCount int
}

// AuditEntry is one append-only audit row.
type AuditEntry struct {
	ID         int64
	ActorID    sql.NullString
	Action     string
	Target     sql.NullString
	AtMS       int64
	DetailJSON []byte
}

// ListUsers returns a bounded user page.
func (s *Store) ListUsers(ctx context.Context, limit, offset int) ([]AdminUser, error) {
	if err := validatePage(limit, offset); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, principal, display_name, role, banned_at_ms, muted_until_ms, created_at_ms,
		       (SELECT COUNT(*) FROM sessions se WHERE se.user_id = users.id)
		FROM users
		ORDER BY created_at_ms ASC, id ASC
		LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: list users: %w", err)
	}
	defer rows.Close()
	out := make([]AdminUser, 0)
	for rows.Next() {
		var user AdminUser
		if err := rows.Scan(
			&user.ID, &user.Principal, &user.DisplayName, &user.Role,
			&user.BannedAtMS, &user.MutedUntilMS, &user.CreatedAtMS, &user.SessionCount,
		); err != nil {
			return nil, fmt.Errorf("store: scan user: %w", err)
		}
		out = append(out, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list users: %w", err)
	}
	return out, nil
}

// ListInvites returns a bounded invite page.
func (s *Store) ListInvites(ctx context.Context, limit, offset int) ([]Invite, error) {
	if err := validatePage(limit, offset); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, inviteSelect+`
		ORDER BY created_at_ms DESC, id ASC
		LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}
	defer rows.Close()
	out := make([]Invite, 0)
	for rows.Next() {
		invite, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, invite)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list invites: %w", err)
	}
	return out, nil
}

// ListAudit returns a bounded append-only audit page, newest first.
func (s *Store) ListAudit(ctx context.Context, limit, offset int) ([]AuditEntry, error) {
	if err := validatePage(limit, offset); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, actor_id, action, target, at_ms, detail_json
		FROM audit ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var entry AuditEntry
		var detail string
		if err := rows.Scan(&entry.ID, &entry.ActorID, &entry.Action, &entry.Target, &entry.AtMS, &detail); err != nil {
			return nil, fmt.Errorf("store: scan audit: %w", err)
		}
		entry.DetailJSON = []byte(detail)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list audit: %w", err)
	}
	return out, nil
}

func validatePage(limit, offset int) error {
	if limit < 1 || limit > 500 {
		return ErrInvalidAdminChange
	}
	if offset < 0 {
		return ErrInvalidAdminChange
	}
	return nil
}

// UpdateUserParams mutates a member. Nil fields are unchanged.
type UpdateUserParams struct {
	ActorID      string
	UserID       string
	Role         *string
	MutedUntilMS *int64
	Banned       *bool
	NowMS        int64
}

// UpdateUser applies an audited member update and protects the last admin.
func (s *Store) UpdateUser(ctx context.Context, params UpdateUserParams) (AdminUser, error) {
	var updated AdminUser
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var targetRole string
		var targetBanned sql.NullInt64
		if err := tx.QueryRowContext(ctx,
			"SELECT role, banned_at_ms FROM users WHERE id = ?", params.UserID).
			Scan(&targetRole, &targetBanned); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("store: load user: %w", err)
		}
		newRole := targetRole
		if params.Role != nil {
			if !validRole(*params.Role) {
				return ErrInvalidAdminChange
			}
			newRole = *params.Role
		}
		banned := targetBanned.Valid
		if params.Banned != nil {
			banned = *params.Banned
		}
		if targetRole == "admin" && !targetBanned.Valid && (newRole != "admin" || banned) {
			count, err := activeAdmins(ctx, tx)
			if err != nil {
				return err
			}
			if count <= 1 {
				return ErrLastAdmin
			}
		}

		sets := make([]string, 0, 3)
		args := make([]any, 0, 4)
		detail := make(map[string]any)
		if params.Role != nil {
			sets = append(sets, "role = ?")
			args = append(args, *params.Role)
			detail["role"] = *params.Role
		}
		if params.MutedUntilMS != nil {
			if *params.MutedUntilMS <= 0 {
				sets = append(sets, "muted_until_ms = NULL")
				detail["mutedUntilMs"] = nil
			} else {
				sets = append(sets, "muted_until_ms = ?")
				args = append(args, *params.MutedUntilMS)
				detail["mutedUntilMs"] = *params.MutedUntilMS
			}
		}
		if params.Banned != nil {
			if *params.Banned {
				sets = append(sets, "banned_at_ms = ?")
				args = append(args, params.NowMS)
				detail["banned"] = true
			} else {
				sets = append(sets, "banned_at_ms = NULL")
				detail["banned"] = false
			}
		}
		if len(sets) == 0 {
			return ErrInvalidAdminChange
		}
		args = append(args, params.UserID)
		if _, err := tx.ExecContext(ctx,
			"UPDATE users SET "+joinSets(sets)+" WHERE id = ?", args...); err != nil {
			return fmt.Errorf("store: update user: %w", err)
		}
		if params.Banned != nil && *params.Banned {
			if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", params.UserID); err != nil {
				return fmt.Errorf("store: revoke banned sessions: %w", err)
			}
		}
		if err := addAuditTx(ctx, tx, params.ActorID, "admin.user.update", params.UserID, params.NowMS, detail); err != nil {
			return err
		}
		user, err := adminUserTx(ctx, tx, params.UserID)
		if err != nil {
			return err
		}
		updated = user
		return nil
	})
	return updated, err
}

func activeAdmins(ctx context.Context, tx *sql.Tx) (int, error) {
	var count int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM users WHERE role = 'admin' AND banned_at_ms IS NULL").Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count admins: %w", err)
	}
	return count, nil
}

func adminUserTx(ctx context.Context, tx *sql.Tx, userID string) (AdminUser, error) {
	var user AdminUser
	if err := tx.QueryRowContext(ctx, `
		SELECT id, principal, display_name, role, banned_at_ms, muted_until_ms, created_at_ms,
		       (SELECT COUNT(*) FROM sessions se WHERE se.user_id = users.id)
		FROM users WHERE id = ?`, userID).Scan(
		&user.ID, &user.Principal, &user.DisplayName, &user.Role,
		&user.BannedAtMS, &user.MutedUntilMS, &user.CreatedAtMS, &user.SessionCount,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AdminUser{}, ErrNotFound
		}
		return AdminUser{}, fmt.Errorf("store: read user: %w", err)
	}
	return user, nil
}

// RevokeUserSessionsAdmin revokes all sessions for a member and audits it.
func (s *Store) RevokeUserSessionsAdmin(ctx context.Context, actorID, userID string, nowMS int64) (int64, error) {
	var count int64
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM users WHERE id = ?", userID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID)
		if err != nil {
			return fmt.Errorf("store: revoke sessions: %w", err)
		}
		count, err = result.RowsAffected()
		if err != nil {
			return err
		}
		return addAuditTx(ctx, tx, actorID, "admin.user.sessions.revoke", userID, nowMS,
			map[string]any{"revoked": count})
	})
	return count, err
}

// SetTrackSuppressed suppresses or restores a track and audits it.
func (s *Store) SetTrackSuppressed(ctx context.Context, actorID, trackID string, suppressed bool, nowMS int64) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM tracks WHERE id = ?", trackID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if suppressed {
			if _, err := tx.ExecContext(ctx,
				"UPDATE tracks SET suppressed_at_ms = ? WHERE id = ?", nowMS, trackID); err != nil {
				return fmt.Errorf("store: suppress track: %w", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				"UPDATE tracks SET suppressed_at_ms = NULL WHERE id = ?", trackID); err != nil {
				return fmt.Errorf("store: restore track: %w", err)
			}
		}
		return addAuditTx(ctx, tx, actorID, "admin.track.suppress", trackID, nowMS,
			map[string]any{"suppressed": suppressed})
	})
}

// HideReaction hides a reaction and audits it.
func (s *Store) HideReaction(ctx context.Context, actorID, slotID, userID, kind string, nowMS int64) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `
			UPDATE reactions SET hidden_at_ms = ?
			WHERE slot_id = ? AND user_id = ? AND kind = ?`,
			nowMS, slotID, userID, kind)
		if err != nil {
			return fmt.Errorf("store: hide reaction: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return addAuditTx(ctx, tx, actorID, "admin.reaction.hide", slotID, nowMS,
			map[string]any{"userId": userID, "kind": kind})
	})
}

// RevokeInviteAdmin revokes an invite and device sessions it created, and
// audits the action.
func (s *Store) RevokeInviteAdmin(ctx context.Context, actorID, inviteID string, nowMS int64) (int64, error) {
	var revoked int64
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM invites WHERE id = ?", inviteID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE invites SET revoked_at_ms = COALESCE(revoked_at_ms, ?) WHERE id = ?", nowMS, inviteID); err != nil {
			return fmt.Errorf("store: revoke invite: %w", err)
		}
		result, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE invite_id = ?", inviteID)
		if err != nil {
			return fmt.Errorf("store: revoke invite sessions: %w", err)
		}
		revoked, err = result.RowsAffected()
		if err != nil {
			return err
		}
		return addAuditTx(ctx, tx, actorID, "admin.invite.revoke", inviteID, nowMS,
			map[string]any{"sessionsRevoked": revoked})
	})
	return revoked, err
}

// RecordAudit appends one audit row outside another transaction.
func (s *Store) RecordAudit(ctx context.Context, actorID, action, target string, nowMS int64, detail any) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return addAuditTx(ctx, tx, actorID, action, target, nowMS, detail)
	})
}

func addAuditTx(ctx context.Context, tx *sql.Tx, actorID, action, target string, nowMS int64, detail any) error {
	body, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("store: encode audit: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO audit(actor_id, action, target, at_ms, detail_json)
		VALUES(?, ?, ?, ?, ?)`,
		nullString(actorID), action, nullString(target), nowMS, string(body)); err != nil {
		return fmt.Errorf("store: insert audit: %w", err)
	}
	return nil
}

func joinSets(sets []string) string {
	out := ""
	for i, set := range sets {
		if i > 0 {
			out += ", "
		}
		out += set
	}
	return out
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
