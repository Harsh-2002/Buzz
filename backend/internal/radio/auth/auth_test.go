package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

func testKey() []byte {
	return bytes.Repeat([]byte{0x5a}, 32)
}

func newTestService(t *testing.T) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service, err := New(st, testKey())
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	return service, st
}

func issueMember(t *testing.T, service *Service) (string, store.Invite) {
	t.Helper()
	code, invite, err := service.IssueInvite(context.Background(), InviteOptions{
		Kind: "member",
		Role: "listener",
	})
	if err != nil {
		t.Fatalf("IssueInvite: %v", err)
	}
	return code, invite
}

func TestMemberRedeemAndLogout(t *testing.T) {
	service, st := newTestService(t)
	ctx := context.Background()
	code, invite := issueMember(t, service)

	result, err := service.Redeem(ctx, RedeemOptions{Code: code, DisplayName: "Alice", DeviceLabel: "Firefox"})
	if err != nil {
		t.Fatalf("Redeem: %v", err)
	}
	if result.User.DisplayName != "Alice" || result.User.Role != "listener" {
		t.Errorf("user = %+v", result.User)
	}
	if result.SessionToken == "" || result.CSRFToken == "" {
		t.Fatal("missing token")
	}
	if result.Session.AuthSource != "invite" {
		t.Errorf("auth source = %q", result.Session.AuthSource)
	}
	if count, _ := st.CountUsers(ctx); count != 1 {
		t.Errorf("users = %d", count)
	}

	var tokenHash, csrfHash []byte
	if err := st.SQL().QueryRowContext(ctx,
		"SELECT token_hash, csrf_hash FROM sessions WHERE id = ?", result.Session.ID,
	).Scan(&tokenHash, &csrfHash); err != nil {
		t.Fatalf("select session hashes: %v", err)
	}
	wantTokenHash := sha256.Sum256([]byte(result.SessionToken))
	wantCSRFHash := sha256.Sum256([]byte(result.CSRFToken))
	if !bytes.Equal(tokenHash, wantTokenHash[:]) {
		t.Error("stored session hash does not match")
	}
	if !bytes.Equal(csrfHash, wantCSRFHash[:]) {
		t.Error("stored CSRF hash does not match")
	}
	if bytes.Contains(tokenHash, []byte(result.SessionToken)) {
		t.Error("plaintext session token is stored")
	}

	storedInvite, err := st.InviteByID(ctx, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !storedInvite.RedeemedAtMS.Valid || storedInvite.RedeemedBy.String != result.User.ID {
		t.Errorf("invite not consumed: %+v", storedInvite)
	}

	identity, err := service.Authenticate(ctx, result.SessionToken)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if identity.User.ID != result.User.ID || identity.CSRFToken != result.CSRFToken {
		t.Errorf("identity = %+v", identity)
	}
	if !service.ValidateCSRF(result.SessionToken, result.CSRFToken) {
		t.Error("valid CSRF rejected")
	}
	if service.ValidateCSRF(result.SessionToken, "wrong") {
		t.Error("invalid CSRF accepted")
	}

	if err := service.Logout(ctx, result.SessionToken); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := service.Authenticate(ctx, result.SessionToken); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("after logout error = %v", err)
	}
	if count, _ := st.CountSessions(ctx); count != 0 {
		t.Errorf("sessions after logout = %d", count)
	}
}

func TestDeviceInviteUsesBoundUserAndCurrentRole(t *testing.T) {
	service, st := newTestService(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		ID:          "usr_device",
		Principal:   "local:device",
		DisplayName: "Bound User",
		Role:        "listener",
		CreatedAtMS: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	code, invite, err := service.IssueInvite(ctx, InviteOptions{
		Kind:        "device",
		Role:        "listener",
		BoundUserID: user.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SQL().ExecContext(ctx,
		"UPDATE users SET role = 'moderator' WHERE id = ?", user.ID); err != nil {
		t.Fatal(err)
	}
	result, err := service.Redeem(ctx, RedeemOptions{Code: code, DeviceLabel: "Kitchen tablet"})
	if err != nil {
		t.Fatalf("Redeem: %v", err)
	}
	if result.User.ID != user.ID || result.User.Role != "moderator" {
		t.Errorf("device user = %+v", result.User)
	}
	if result.Session.AuthSource != "device" {
		t.Errorf("auth source = %q", result.Session.AuthSource)
	}
	if result.Session.DeviceLabel.String != "Kitchen tablet" {
		t.Errorf("device label = %q", result.Session.DeviceLabel.String)
	}
	if count, _ := st.CountUsers(ctx); count != 1 {
		t.Errorf("device redeem created a user: count = %d", count)
	}
	stored, err := st.InviteByID(ctx, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RedeemedBy.String != user.ID {
		t.Errorf("redeemed_by = %q", stored.RedeemedBy.String)
	}
}

func TestInviteAttemptCapRevokes(t *testing.T) {
	service, st := newTestService(t)
	ctx := context.Background()
	code, invite := issueMember(t, service)
	if _, err := service.Redeem(ctx, RedeemOptions{Code: code}); err != nil {
		t.Fatalf("first redeem: %v", err)
	}

	for attempt := 1; attempt < MaxInviteAttempts; attempt++ {
		if _, err := service.Redeem(ctx, RedeemOptions{Code: code}); !errors.Is(err, ErrInvalidInvite) {
			t.Fatalf("attempt %d error = %v, want invalid invite", attempt, err)
		}
	}
	if _, err := service.Redeem(ctx, RedeemOptions{Code: code}); !errors.Is(err, ErrInviteLocked) {
		t.Fatalf("cap error = %v, want locked", err)
	}

	stored, err := st.InviteByID(ctx, invite.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Attempts != MaxInviteAttempts {
		t.Errorf("attempts = %d", stored.Attempts)
	}
	if !stored.RevokedAtMS.Valid {
		t.Error("invite was not revoked at the cap")
	}
}

func TestExpiredAndIdleSessions(t *testing.T) {
	service, st := newTestService(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		ID:          "usr_session",
		Principal:   "local:session",
		DisplayName: "Session User",
		Role:        "listener",
		CreatedAtMS: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}

	expired := createDirectSession(t, st, user.ID, "expired-token", time.Now().Add(-time.Hour).UnixMilli(), time.Now().Add(-2*time.Hour).UnixMilli())
	if _, err := service.Authenticate(ctx, "expired-token"); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("expired session error = %v", err)
	}
	var count int
	if err := st.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE id = ?", expired.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("expired session was not deleted")
	}

	idle := createDirectSession(t, st, user.ID, "idle-token", time.Now().Add(time.Hour).UnixMilli(), time.Now().Add(-8*24*time.Hour).UnixMilli())
	if _, err := service.Authenticate(ctx, "idle-token"); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("idle session error = %v", err)
	}
	if err := st.SQL().QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE id = ?", idle.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Error("idle session was not deleted")
	}
}

func TestBannedUserIsRejected(t *testing.T) {
	service, st := newTestService(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		ID:          "usr_banned",
		Principal:   "local:banned",
		DisplayName: "Banned User",
		Role:        "listener",
		CreatedAtMS: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	createDirectSession(t, st, user.ID, "banned-token", time.Now().Add(time.Hour).UnixMilli(), time.Now().UnixMilli())
	if _, err := st.SQL().ExecContext(ctx,
		"UPDATE users SET banned_at_ms = ? WHERE id = ?", time.Now().UnixMilli(), user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Authenticate(ctx, "banned-token"); !errors.Is(err, ErrUserBanned) {
		t.Errorf("banned error = %v", err)
	}
}

func TestLoadOrCreateKey(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateKey(dir)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := LoadOrCreateKey(dir)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if len(first) != 32 || !bytes.Equal(first, second) {
		t.Fatal("key is not a stable 32-byte value")
	}
	info, err := os.Stat(filepath.Join(dir, KeyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Errorf("key permissions = %o", info.Mode().Perm())
	}
	other, err := LoadOrCreateKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, other) {
		t.Error("independent data directories reused a key")
	}
}

func createDirectSession(t *testing.T, st *store.Store, userID, token string, expiresAt, lastSeen int64) store.Session {
	t.Helper()
	tokenHash := sha256.Sum256([]byte(token))
	csrfHash := sha256.Sum256([]byte("csrf-" + token))
	session, err := st.CreateSession(context.Background(), store.CreateSessionParams{
		ID:          randomID("ses"),
		TokenHash:   tokenHash[:],
		UserID:      userID,
		CSRFHash:    csrfHash[:],
		AuthSource:  "invite",
		ExpiresAtMS: expiresAt,
		LastSeenMS:  lastSeen,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return session
}
