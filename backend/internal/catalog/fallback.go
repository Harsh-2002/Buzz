package catalog

import (
	"context"
	"errors"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

// maxFallbackSessions bounds how many other sessions one failed scan tries.
const maxFallbackSessions = 3

// WithSessionFallback lets a scan survive one dead upstream token. A catalog is
// shared by every session of an account, but a scan runs with the token of the
// request that started it. When that token is rejected the token belongs to one
// signed-out or revoked session, not to the account, so the scan retries with
// the account's other live sessions instead of dropping the shared projection
// and snapshot. Only when no other session can scan does a 401 count as the
// account being denied. The function returns the account's other live sessions,
// excluding excludeToken.
func WithSessionFallback(others func(ctx context.Context, serverID, userID, excludeToken string) []User) Option {
	return func(m *Manager) { m.others = others }
}

// otherSessions lists the account's other live sessions, bounded.
func (m *Manager) otherSessions(ctx context.Context, user User) []User {
	if m.others == nil || user.ID == "" {
		return nil
	}
	list := m.others(ctx, user.ServerID, user.ID, user.Token)
	if len(list) > maxFallbackSessions {
		list = list[:maxFallbackSessions]
	}
	return list
}

// buildWithFallback scans with user's token and, if Jellyfin rejects it,
// retries with the account's other sessions.
func (m *Manager) buildWithFallback(ctx context.Context, user User) (*Projection, error) {
	projection, err := m.build(ctx, user)
	if err == nil || !errors.Is(err, jellyfin.ErrUnauthorized) {
		return projection, err
	}
	for _, other := range m.otherSessions(ctx, user) {
		if ctx.Err() != nil {
			break
		}
		if p, otherErr := m.build(ctx, other); otherErr == nil {
			return p, nil
		} else if !errors.Is(otherErr, jellyfin.ErrUnauthorized) {
			return nil, otherErr
		}
	}
	return nil, err
}

// tokenIsSessionScoped reports whether a rejected token is only this session's
// problem: the account has another live session that may still be valid.
func (m *Manager) tokenIsSessionScoped(ctx context.Context, user User, err error) bool {
	return errors.Is(err, jellyfin.ErrUnauthorized) && len(m.otherSessions(ctx, user)) > 0
}
