package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type scanner interface {
	Scan(dest ...any) error
}

// CreateUser creates a member in its own short transaction.
func (s *Store) CreateUser(ctx context.Context, params CreateUserParams) (User, error) {
	var user User
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		created, err := s.CreateUserTx(ctx, tx, params)
		if err != nil {
			return err
		}
		user = created
		return nil
	})
	return user, err
}

// CreateUserTx creates a member inside an existing transaction.
func (s *Store) CreateUserTx(ctx context.Context, tx *sql.Tx, params CreateUserParams) (User, error) {
	if tx == nil {
		return User{}, errors.New("store: create user: nil transaction")
	}
	if params.ID == "" || params.Principal == "" || params.DisplayName == "" {
		return User{}, errors.New("store: create user: id, principal, and display name are required")
	}
	if !validRole(params.Role) {
		return User{}, fmt.Errorf("store: create user: invalid role %q", params.Role)
	}
	if params.CreatedAtMS <= 0 {
		return User{}, errors.New("store: create user: created_at_ms must be positive")
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO users(id, principal, display_name, role, created_at_ms)
		VALUES(?, ?, ?, ?, ?)`,
		params.ID, params.Principal, params.DisplayName, params.Role, params.CreatedAtMS); err != nil {
		return User{}, fmt.Errorf("store: create user: %w", err)
	}
	return User{
		ID:          params.ID,
		Principal:   params.Principal,
		DisplayName: params.DisplayName,
		Role:        params.Role,
		CreatedAtMS: params.CreatedAtMS,
	}, nil
}

// UserByID loads a member by radio ID.
func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+" WHERE id = ?", id))
}

// UserByIDTx loads a member inside an existing transaction.
func (s *Store) UserByIDTx(ctx context.Context, tx *sql.Tx, id string) (User, error) {
	if tx == nil {
		return User{}, errors.New("store: user by id: nil transaction")
	}
	return scanUser(tx.QueryRowContext(ctx, userSelect+" WHERE id = ?", id))
}

// UserByPrincipal loads a member by namespace-qualified principal.
func (s *Store) UserByPrincipal(ctx context.Context, principal string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, userSelect+" WHERE principal = ?", principal))
}

// UserByPrincipalTx resolves a principal within a listener-session transaction.
func (s *Store) UserByPrincipalTx(ctx context.Context, tx *sql.Tx, principal string) (User, error) {
	return scanUser(tx.QueryRowContext(ctx, userSelect+" WHERE principal = ?", principal))
}

const userSelect = `
	SELECT id, principal, display_name, role, banned_at_ms, muted_until_ms, created_at_ms
	FROM users`

func scanUser(row scanner) (User, error) {
	var user User
	if err := row.Scan(
		&user.ID,
		&user.Principal,
		&user.DisplayName,
		&user.Role,
		&user.BannedAtMS,
		&user.MutedUntilMS,
		&user.CreatedAtMS,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, sql.ErrNoRows
		}
		return User{}, fmt.Errorf("store: scan user: %w", err)
	}
	return user, nil
}

// CountUsers returns the number of members.
func (s *Store) CountUsers(ctx context.Context) (int64, error) {
	var count int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count users: %w", err)
	}
	return count, nil
}

func validRole(role string) bool {
	switch role {
	case "listener", "moderator", "admin":
		return true
	default:
		return false
	}
}
