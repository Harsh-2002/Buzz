package store

import (
	"database/sql"
)

// User is a radio member.
type User struct {
	ID           string
	Principal    string
	DisplayName  string
	Role         string
	BannedAtMS   sql.NullInt64
	MutedUntilMS sql.NullInt64
	CreatedAtMS  int64
}

// Banned reports whether the account is banned.
func (u User) Banned() bool {
	return u.BannedAtMS.Valid
}

// Muted reports whether the account is muted at nowMS.
func (u User) Muted(nowMS int64) bool {
	return u.MutedUntilMS.Valid && u.MutedUntilMS.Int64 > nowMS
}

// Invite is a one-use member or device invitation. Only the token hash is
// stored; the clear code is returned once when the invite is issued.
type Invite struct {
	ID           string
	TokenHash    []byte
	Kind         string
	Role         string
	DisplayName  sql.NullString
	CreatedBy    sql.NullString
	BoundUserID  sql.NullString
	CreatedAtMS  int64
	ExpiresAtMS  int64
	RedeemedAtMS sql.NullInt64
	RedeemedBy   sql.NullString
	RevokedAtMS  sql.NullInt64
	Attempts     int64
}

// Session is an authenticated browser session. Only hashes of the session and
// CSRF tokens are stored.
type Session struct {
	ID          string
	TokenHash   []byte
	UserID      string
	InviteID    sql.NullString
	CSRFHash    []byte
	DeviceLabel sql.NullString
	AuthSource  string
	ExpiresAtMS int64
	LastSeenMS  int64
}

// SessionUser joins a session to its member.
type SessionUser struct {
	Session Session
	User    User
}

// Event is one durable SSE outbox row.
type Event struct {
	Seq      int64
	Epoch    string
	Type     string
	DataJSON []byte
	AtMS     int64
}

// CreateUserParams describes a new member.
type CreateUserParams struct {
	ID          string
	Principal   string
	DisplayName string
	Role        string
	CreatedAtMS int64
}

// CreateInviteParams describes a new one-use invitation.
type CreateInviteParams struct {
	ID          string
	TokenHash   []byte
	Kind        string
	Role        string
	DisplayName string
	CreatedBy   string
	BoundUserID string
	CreatedAtMS int64
	ExpiresAtMS int64
}

// CreateSessionParams describes a new authenticated session.
type CreateSessionParams struct {
	ID          string
	TokenHash   []byte
	UserID      string
	InviteID    string
	CSRFHash    []byte
	DeviceLabel string
	AuthSource  string
	ExpiresAtMS int64
	LastSeenMS  int64
}
