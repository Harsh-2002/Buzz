// Package auth implements invite redemption, browser sessions, and CSRF
// derivation.
//
// Clear invite and session tokens are generated with 256 bits of entropy and
// returned to the client once. SQLite stores only SHA-256 hashes. The CSRF
// token is rederived from the session token with domain-separated HMAC-SHA-256
// keyed by a persistent data-directory secret.
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	// SessionCookieName is the browser cookie. The __Host- prefix requires
	// Secure, Path=/, and no Domain attribute.
	SessionCookieName = "__Host-radio"
	// MusicSessionCookieName keeps account-bound station sessions separate
	// from the anonymous station session of the same browser.
	MusicSessionCookieName = "__Host-radio-music"
	// CSRFHeader is the mutation header expected by the frontend.
	CSRFHeader = "X-CSRF-Token"

	SessionAbsoluteTTL = 30 * 24 * time.Hour
	SessionIdleTTL     = 7 * 24 * time.Hour
	SessionTouchEvery  = 5 * time.Minute
	InviteTTL          = 24 * time.Hour
	MaxInviteAttempts  = 5

	csrfDomain = "radio/csrf/v1"
)

var (
	// ErrInvalidInvite covers unknown, expired, redeemed, revoked, and
	// otherwise unusable invitation codes.
	ErrInvalidInvite = errors.New("auth: invalid invite")
	// ErrInviteLocked means the invite reached its failed-attempt cap.
	ErrInviteLocked = errors.New("auth: invite locked")
	// ErrUnauthenticated covers missing, unknown, expired, and idle sessions.
	ErrUnauthenticated = errors.New("auth: unauthenticated")
	// ErrUserBanned means the member is banned.
	ErrUserBanned = errors.New("auth: user banned")
	// ErrInvalidName means a display or device label is not acceptable.
	ErrInvalidName = errors.New("auth: invalid name")
)

// Service owns invite and session behavior.
type Service struct {
	store *store.Store
	key   []byte
	now   func() time.Time
}

// Identity is an authenticated member and session.
type Identity struct {
	User      store.User
	Session   store.Session
	CSRFToken string
}

// RedeemResult is returned once after a successful invite redemption.
type RedeemResult struct {
	User         store.User
	Session      store.Session
	SessionToken string
	CSRFToken    string
	ExpiresAtMS  int64
}

// InviteOptions describes a new member or device invitation.
type InviteOptions struct {
	Kind        string
	Role        string
	BoundUserID string
	CreatedBy   string
	DisplayName string
}

// RedeemOptions describes one redemption attempt.
type RedeemOptions struct {
	Code        string
	DeviceLabel string
	DisplayName string
}

// New builds a service. The key must be at least 32 bytes and should come from
// LoadOrCreateKey.
func New(st *store.Store, key []byte) (*Service, error) {
	if st == nil {
		return nil, errors.New("auth: store is required")
	}
	if len(key) < 32 {
		return nil, errors.New("auth: CSRF key must be at least 32 bytes")
	}
	return &Service{
		store: st,
		key:   append([]byte(nil), key...),
		now:   time.Now,
	}, nil
}

// IssueInvite creates a one-use code and stores only its hash. The clear code
// is returned once and must be shown to the operator at that time.
func (s *Service) IssueInvite(ctx context.Context, options InviteOptions) (string, store.Invite, error) {
	kind := options.Kind
	if kind == "" {
		kind = "member"
	}
	if kind != "member" && kind != "device" {
		return "", store.Invite{}, fmt.Errorf("auth: invalid invite kind %q", kind)
	}
	role := options.Role
	if role == "" {
		role = "listener"
	}
	if !validRole(role) {
		return "", store.Invite{}, fmt.Errorf("auth: invalid invite role %q", role)
	}
	if kind == "device" && options.BoundUserID == "" {
		return "", store.Invite{}, errors.New("auth: device invite requires a bound user")
	}
	if kind == "member" && options.BoundUserID != "" {
		return "", store.Invite{}, errors.New("auth: member invite cannot be bound")
	}
	displayName := ""
	if options.DisplayName != "" {
		cleaned, err := cleanDisplayName(options.DisplayName)
		if err != nil {
			return "", store.Invite{}, err
		}
		displayName = cleaned
	} else if kind == "device" {
		displayName = ""
	}

	code, err := randomToken()
	if err != nil {
		return "", store.Invite{}, fmt.Errorf("auth: generate invite: %w", err)
	}
	hash := hashToken(code)
	now := s.now().UTC()
	invite, err := s.store.CreateInvite(ctx, store.CreateInviteParams{
		ID:          randomID("inv"),
		TokenHash:   hash[:],
		Kind:        kind,
		Role:        role,
		DisplayName: displayName,
		CreatedBy:   options.CreatedBy,
		BoundUserID: options.BoundUserID,
		CreatedAtMS: now.UnixMilli(),
		ExpiresAtMS: now.Add(InviteTTL).UnixMilli(),
	})
	if err != nil {
		return "", store.Invite{}, err
	}
	return code, invite, nil
}

// CreateGuest creates a public-mode guest listener and a normal session in one
// transaction. The guest session uses the existing invite auth source so no
// schema migration is required.
func (s *Service) CreateGuest(ctx context.Context) (*RedeemResult, error) {
	principal, err := guestPrincipal()
	if err != nil {
		return nil, err
	}
	return s.createListenerSession(ctx, principal, "Guest")
}

// CreateMusicListener reuses the station listener for this Music account,
// while issuing a separate station session and CSRF token for this browser.
func (s *Service) CreateMusicListener(ctx context.Context, principal string) (*RedeemResult, error) {
	if !strings.HasPrefix(principal, "music:") {
		return nil, ErrUnauthenticated
	}
	return s.createListenerSession(ctx, principal, "Buzz")
}

func (s *Service) createListenerSession(ctx context.Context, principal, deviceLabel string) (*RedeemResult, error) {
	now := s.now().UTC()
	nowMS := now.UnixMilli()
	var result RedeemResult
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		user, err := s.store.UserByPrincipalTx(ctx, tx, principal)
		if errors.Is(err, sql.ErrNoRows) {
			user, err = s.store.CreateUserTx(ctx, tx, store.CreateUserParams{
				ID:          randomID("usr"),
				Principal:   principal,
				DisplayName: "Listener",
				Role:        "listener",
				CreatedAtMS: nowMS,
			})
		}
		if err != nil {
			return err
		}
		if user.Banned() {
			return ErrUserBanned
		}
		sessionToken, err := randomToken()
		if err != nil {
			return fmt.Errorf("auth: generate guest session token: %w", err)
		}
		csrfToken := s.csrfFor(sessionToken)
		csrfHash := hashToken(csrfToken)
		tokenHash := hashToken(sessionToken)
		session, err := s.store.CreateSessionTx(ctx, tx, store.CreateSessionParams{
			ID:          randomID("ses"),
			TokenHash:   tokenHash[:],
			UserID:      user.ID,
			CSRFHash:    csrfHash[:],
			DeviceLabel: deviceLabel,
			AuthSource:  "invite",
			ExpiresAtMS: now.Add(SessionAbsoluteTTL).UnixMilli(),
			LastSeenMS:  nowMS,
		})
		if err != nil {
			return err
		}
		result = RedeemResult{
			User:         user,
			Session:      session,
			SessionToken: sessionToken,
			CSRFToken:    csrfToken,
			ExpiresAtMS:  session.ExpiresAtMS,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// Redeem consumes an invite and creates a member or device session.
func (s *Service) Redeem(ctx context.Context, options RedeemOptions) (*RedeemResult, error) {
	code := strings.TrimSpace(options.Code)
	if code == "" {
		return nil, ErrInvalidInvite
	}
	hash := hashToken(code)
	now := s.now().UTC()
	nowMS := now.UnixMilli()

	var result RedeemResult
	var failedInviteID string
	err := s.store.WithTx(ctx, func(tx *sql.Tx) error {
		invite, err := s.store.InviteByTokenHashTx(ctx, tx, hash[:])
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidInvite
		}
		if err != nil {
			return err
		}
		if invite.RedeemedAtMS.Valid || invite.RevokedAtMS.Valid || invite.ExpiresAtMS <= nowMS {
			failedInviteID = invite.ID
			return ErrInvalidInvite
		}

		var user store.User
		switch invite.Kind {
		case "member":
			displayName := options.DisplayName
			if strings.TrimSpace(displayName) == "" && invite.DisplayName.Valid {
				displayName = invite.DisplayName.String
			}
			displayName, err := cleanDisplayName(displayName)
			if err != nil {
				return err
			}
			user, err = s.store.CreateUserTx(ctx, tx, store.CreateUserParams{
				ID:          randomID("usr"),
				Principal:   "invite:" + invite.ID,
				DisplayName: displayName,
				Role:        invite.Role,
				CreatedAtMS: nowMS,
			})
			if err != nil {
				return err
			}
		case "device":
			if !invite.BoundUserID.Valid {
				return ErrInvalidInvite
			}
			user, err = s.store.UserByIDTx(ctx, tx, invite.BoundUserID.String)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrInvalidInvite
			}
			if err != nil {
				return err
			}
			if user.Banned() {
				return ErrUserBanned
			}
		default:
			return ErrInvalidInvite
		}

		claimed, err := s.store.MarkInviteRedeemedTx(ctx, tx, invite.ID, user.ID, nowMS)
		if err != nil {
			return err
		}
		if !claimed {
			failedInviteID = invite.ID
			return ErrInvalidInvite
		}

		sessionToken, err := randomToken()
		if err != nil {
			return fmt.Errorf("auth: generate session token: %w", err)
		}
		csrfToken := s.csrfFor(sessionToken)
		csrfHash := hashToken(csrfToken)
		tokenHash := hashToken(sessionToken)
		authSource := "invite"
		if invite.Kind == "device" {
			authSource = "device"
		}
		session, err := s.store.CreateSessionTx(ctx, tx, store.CreateSessionParams{
			ID:          randomID("ses"),
			TokenHash:   tokenHash[:],
			UserID:      user.ID,
			InviteID:    invite.ID,
			CSRFHash:    csrfHash[:],
			DeviceLabel: cleanLabel(options.DeviceLabel),
			AuthSource:  authSource,
			ExpiresAtMS: now.Add(SessionAbsoluteTTL).UnixMilli(),
			LastSeenMS:  nowMS,
		})
		if err != nil {
			return err
		}
		result = RedeemResult{
			User:         user,
			Session:      session,
			SessionToken: sessionToken,
			CSRFToken:    csrfToken,
			ExpiresAtMS:  session.ExpiresAtMS,
		}
		return nil
	})
	if err != nil {
		if failedInviteID != "" {
			attempts, revoked, recordErr := s.store.RecordInviteFailure(ctx, failedInviteID, MaxInviteAttempts, nowMS)
			if recordErr != nil {
				return nil, fmt.Errorf("auth: record invite failure: %w", recordErr)
			}
			if revoked || attempts >= MaxInviteAttempts {
				return nil, ErrInviteLocked
			}
		}
		return nil, err
	}
	return &result, nil
}

// Authenticate validates a session token and refreshes last_seen at most once
// per five minutes.
func (s *Service) Authenticate(ctx context.Context, sessionToken string) (*Identity, error) {
	if sessionToken == "" {
		return nil, ErrUnauthenticated
	}
	hash := hashToken(sessionToken)
	joined, err := s.store.SessionByTokenHash(ctx, hash[:])
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	nowMS := now.UnixMilli()
	if nowMS >= joined.Session.ExpiresAtMS ||
		nowMS-joined.Session.LastSeenMS > SessionIdleTTL.Milliseconds() {
		if err := s.store.DeleteSessionByTokenHash(ctx, hash[:]); err != nil {
			return nil, err
		}
		return nil, ErrUnauthenticated
	}
	if joined.User.Banned() {
		return nil, ErrUserBanned
	}
	if nowMS-joined.Session.LastSeenMS >= SessionTouchEvery.Milliseconds() {
		if err := s.store.TouchSession(ctx, joined.Session.ID, joined.Session.LastSeenMS, nowMS); err != nil {
			return nil, err
		}
		joined.Session.LastSeenMS = nowMS
	}
	return &Identity{
		User:      joined.User,
		Session:   joined.Session,
		CSRFToken: s.csrfFor(sessionToken),
	}, nil
}

// Logout revokes a session. It is idempotent.
func (s *Service) Logout(ctx context.Context, sessionToken string) error {
	if sessionToken == "" {
		return nil
	}
	hash := hashToken(sessionToken)
	return s.store.DeleteSessionByTokenHash(ctx, hash[:])
}

// ValidateCSRF compares a presented token with the token derived from the
// session token in constant time.
func (s *Service) ValidateCSRF(sessionToken, presented string) bool {
	if sessionToken == "" || presented == "" {
		return false
	}
	expected := s.csrfFor(sessionToken)
	return hmac.Equal([]byte(expected), []byte(presented))
}

func (s *Service) csrfFor(sessionToken string) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(csrfDomain))
	mac.Write([]byte{0})
	mac.Write([]byte(sessionToken))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func hashToken(token string) [32]byte {
	return sha256.Sum256([]byte(token))
}

func randomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func guestPrincipal() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("auth: generate guest principal: %w", err)
	}
	return "guest:" + hex.EncodeToString(raw[:]), nil
}

func randomID(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand failure is unrecoverable for security-sensitive IDs.
		panic("auth: crypto/rand failed: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(raw[:])
}

func cleanDisplayName(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "Listener", nil
	}
	if utf8.RuneCountInString(value) > 64 {
		return "", ErrInvalidName
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", ErrInvalidName
		}
	}
	return value, nil
}

func cleanLabel(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "Device"
	}
	if utf8.RuneCountInString(value) > 64 {
		return string([]rune(value)[:64])
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value)
	if value == "" {
		return "Device"
	}
	return value
}

func validRole(role string) bool {
	switch role {
	case "listener", "moderator", "admin":
		return true
	default:
		return false
	}
}
