package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// GuestIdentity is a remembered Party guest device: the name its owner chose.
// Rows are keyed by the SHA-256 of a 256-bit cookie value the server minted;
// the value itself is never stored.
type GuestIdentity struct {
	Name      string
	CreatedAt time.Time
	LastSeen  time.Time
}

const (
	// GuestIdentityTTL is the sliding idle lifetime of a remembered device.
	GuestIdentityTTL = 180 * 24 * time.Hour
	// MaxGuestIdentities bounds the table. When it is full the least recently
	// used identity is evicted to admit a new one.
	MaxGuestIdentities = 5000
	// A hit renews last_seen at most this often, so a busy guest does not turn
	// every request into a write.
	guestIdentityRenewEvery = time.Hour
)

// GetGuestIdentity returns the live identity for a hashed cookie value. A
// missing or idle-expired row is ErrNotFound (an expired row is deleted). It
// renews the sliding expiry when the stored time is older than an hour; renewed
// reports whether it did, so the caller re-sends the cookie.
func (s *Store) GetGuestIdentity(ctx context.Context, idHash string, now time.Time) (identity GuestIdentity, renewed bool, err error) {
	var created, seen int64
	err = s.db.QueryRowContext(ctx,
		`SELECT name, created_at, last_seen FROM party_guest_identity WHERE id_hash = ?`, idHash).
		Scan(&identity.Name, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return GuestIdentity{}, false, ErrNotFound
	}
	if err != nil {
		return GuestIdentity{}, false, err
	}
	identity.CreatedAt, identity.LastSeen = fromMillis(created), fromMillis(seen)
	if now.Sub(identity.LastSeen) >= GuestIdentityTTL {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM party_guest_identity WHERE id_hash = ? AND last_seen = ?`, idHash, seen)
		return GuestIdentity{}, false, ErrNotFound
	}
	if now.Sub(identity.LastSeen) >= guestIdentityRenewEvery {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE party_guest_identity SET last_seen = ? WHERE id_hash = ?`, nowMillis(now), idHash); err != nil {
			return GuestIdentity{}, false, err
		}
		identity.LastSeen, renewed = now, true
	}
	return identity, renewed, nil
}

// CreateGuestIdentity stores a new identity, evicting the least recently used
// rows so the table never exceeds MaxGuestIdentities. Creating an existing hash
// is a conflict.
func (s *Store) CreateGuestIdentity(ctx context.Context, idHash, name string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM party_guest_identity WHERE last_seen < ?`, nowMillis(now.Add(-GuestIdentityTTL))); err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM party_guest_identity`).Scan(&count); err != nil {
		return err
	}
	if over := count - MaxGuestIdentities + 1; over > 0 {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM party_guest_identity WHERE id_hash IN (
				SELECT id_hash FROM party_guest_identity ORDER BY last_seen ASC LIMIT ?)`, over); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO party_guest_identity (id_hash, name, created_at, last_seen) VALUES (?, ?, ?, ?)
		ON CONFLICT (id_hash) DO NOTHING`, idHash, name, nowMillis(now), nowMillis(now))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return tx.Commit()
}

// RenameGuestIdentity changes a live identity's name and renews it. A missing
// identity is ErrNotFound.
func (s *Store) RenameGuestIdentity(ctx context.Context, idHash, name string, now time.Time) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE party_guest_identity SET name = ?, last_seen = ? WHERE id_hash = ? AND last_seen >= ?`,
		name, nowMillis(now), idHash, nowMillis(now.Add(-GuestIdentityTTL)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGuestIdentity forgets a device. It is idempotent.
func (s *Store) DeleteGuestIdentity(ctx context.Context, idHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM party_guest_identity WHERE id_hash = ?`, idHash)
	return err
}

// PurgeGuestIdentities deletes identities idle for longer than the TTL and
// returns how many it removed.
func (s *Store) PurgeGuestIdentities(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM party_guest_identity WHERE last_seen < ?`, nowMillis(now.Add(-GuestIdentityTTL)))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountGuestIdentities is for tests and diagnostics.
func (s *Store) CountGuestIdentities(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM party_guest_identity`).Scan(&count)
	return count, err
}
