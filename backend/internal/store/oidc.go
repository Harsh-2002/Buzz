package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	oidcSettingsDefaultProvider = "SSO"
	oidcSettingsDefaultScopes   = "openid profile email groups"
	oidcFlowCookieMaxEncoded    = 8192
)

// ErrOIDCLinkConflict means the OIDC subject is already linked to a different
// Jellyfin account on this server.
var ErrOIDCLinkConflict = errors.New("OIDC identity is already linked to another account")

// OIDCSettings is the single server-side OIDC configuration. ClientSecret is
// decrypted only in process memory and is never serialized to JSON.
type OIDCSettings struct {
	Enabled       bool
	ProviderName  string
	IssuerURL     string
	ClientID      string
	ClientSecret  string
	Scopes        string
	AllowedEmails []string
	AllowedGroups []string
	UpdatedAt     time.Time
}

// OIDCLink maps one verified OIDC identity to a Jellyfin account. LinkToken is
// a dedicated Jellyfin device token used to authorize fresh Quick Connect
// devices for future OIDC sign-ins.
type OIDCLink struct {
	Issuer       string
	Subject      string
	ServerID     string
	UserID       string
	UserName     string
	Email        string
	LinkDeviceID string
	LinkToken    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func oidcSettingsAAD() []byte { return []byte("oidc-settings:v1\x00client-secret") }

func oidcLinkAAD(issuer, serverID, userID, deviceID string) []byte {
	return []byte("oidc-link:v1\x00" + issuer + "\x00" + serverID + "\x00" + userID + "\x00" + deviceID)
}

func oidcFlowAAD() []byte { return []byte("oidc-flow:v1") }

func defaultOIDCSettings() *OIDCSettings {
	return &OIDCSettings{
		ProviderName:  oidcSettingsDefaultProvider,
		Scopes:        oidcSettingsDefaultScopes,
		AllowedEmails: []string{},
		AllowedGroups: []string{},
	}
}

// GetOIDCSettings returns the saved OIDC configuration or safe disabled
// defaults. The client secret is decrypted into memory only.
func (s *Store) GetOIDCSettings(ctx context.Context) (*OIDCSettings, error) {
	var (
		enabled                        int
		providerName, issuer, clientID string
		scopes, emailsJSON, groupsJSON string
		secretBlob                     []byte
		updatedUnix                    int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT enabled, provider_name, issuer_url, client_id, client_secret_blob,
		scopes, allowed_emails, allowed_groups, updated_at FROM oidc_settings WHERE id = 1`).
		Scan(&enabled, &providerName, &issuer, &clientID, &secretBlob, &scopes, &emailsJSON, &groupsJSON, &updatedUnix)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultOIDCSettings(), nil
	}
	if err != nil {
		return nil, err
	}
	out := &OIDCSettings{
		Enabled:      enabled != 0,
		ProviderName: providerName,
		IssuerURL:    issuer,
		ClientID:     clientID,
		Scopes:       scopes,
		UpdatedAt:    fromMillis(updatedUnix),
	}
	if providerName == "" {
		out.ProviderName = oidcSettingsDefaultProvider
	}
	if scopes == "" {
		out.Scopes = oidcSettingsDefaultScopes
	}
	if len(secretBlob) > 0 {
		plain, err := s.decrypt(secretBlob, oidcSettingsAAD())
		if err != nil {
			return nil, fmt.Errorf("decrypt OIDC client secret: %w", err)
		}
		out.ClientSecret = string(plain)
	}
	if emailsJSON != "" {
		if err := json.Unmarshal([]byte(emailsJSON), &out.AllowedEmails); err != nil {
			return nil, fmt.Errorf("decode OIDC allowed emails: %w", err)
		}
	}
	if groupsJSON != "" {
		if err := json.Unmarshal([]byte(groupsJSON), &out.AllowedGroups); err != nil {
			return nil, fmt.Errorf("decode OIDC allowed groups: %w", err)
		}
	}
	if out.AllowedEmails == nil {
		out.AllowedEmails = []string{}
	}
	if out.AllowedGroups == nil {
		out.AllowedGroups = []string{}
	}
	return out, nil
}

// SaveOIDCSettings replaces the single OIDC settings row. A non-empty
// ClientSecret is encrypted with the store token key before it reaches SQLite.
func (s *Store) SaveOIDCSettings(ctx context.Context, in *OIDCSettings) error {
	if in == nil {
		return errors.New("nil OIDC settings")
	}
	var secretBlob []byte
	if in.ClientSecret != "" {
		blob, err := s.encrypt([]byte(in.ClientSecret), oidcSettingsAAD())
		if err != nil {
			return err
		}
		secretBlob = blob
	}
	emails, err := json.Marshal(nonNilStrings(in.AllowedEmails))
	if err != nil {
		return err
	}
	groups, err := json.Marshal(nonNilStrings(in.AllowedGroups))
	if err != nil {
		return err
	}
	enabled := 0
	if in.Enabled {
		enabled = 1
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO oidc_settings (
			id, enabled, provider_name, issuer_url, client_id, client_secret_blob,
			scopes, allowed_emails, allowed_groups, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			provider_name = excluded.provider_name,
			issuer_url = excluded.issuer_url,
			client_id = excluded.client_id,
			client_secret_blob = excluded.client_secret_blob,
			scopes = excluded.scopes,
			allowed_emails = excluded.allowed_emails,
			allowed_groups = excluded.allowed_groups,
			updated_at = excluded.updated_at`,
		enabled, in.ProviderName, in.IssuerURL, in.ClientID, secretBlob,
		in.Scopes, string(emails), string(groups), nowMillis(time.Now().UTC()))
	return err
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (s *Store) queryOIDCLink(ctx context.Context, tx *sql.Tx, where string, args ...any) (*OIDCLink, error) {
	row := tx.QueryRowContext(ctx, `SELECT issuer, subject, server_id, user_id, user_name, email,
		link_device_id, link_token_blob, created_at, updated_at FROM oidc_links WHERE `+where+` LIMIT 1`, args...)
	var link OIDCLink
	var blob []byte
	var created, updated int64
	err := row.Scan(&link.Issuer, &link.Subject, &link.ServerID, &link.UserID, &link.UserName,
		&link.Email, &link.LinkDeviceID, &blob, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	token, err := s.decrypt(blob, oidcLinkAAD(link.Issuer, link.ServerID, link.UserID, link.LinkDeviceID))
	if err != nil {
		return nil, fmt.Errorf("decrypt OIDC link credential: %w", err)
	}
	link.LinkToken = string(token)
	link.CreatedAt = fromMillis(created)
	link.UpdatedAt = fromMillis(updated)
	return &link, nil
}

// GetOIDCLink resolves an issuer + subject to its linked Jellyfin account.
func (s *Store) GetOIDCLink(ctx context.Context, issuer, subject string) (*OIDCLink, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return s.queryOIDCLink(ctx, tx, "issuer = ? AND subject = ?", issuer, subject)
}

// GetOIDCLinkForUser returns the link for one Jellyfin account under one issuer.
func (s *Store) GetOIDCLinkForUser(ctx context.Context, issuer, serverID, userID string) (*OIDCLink, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return s.queryOIDCLink(ctx, tx, "issuer = ? AND server_id = ? AND user_id = ?", issuer, serverID, userID)
}

// SaveOIDCLink stores a new link credential. It returns any previous link
// credential that was replaced so the caller can revoke its Jellyfin device.
// A subject already bound to another Jellyfin account is refused.
func (s *Store) SaveOIDCLink(ctx context.Context, in *OIDCLink) (*OIDCLink, error) {
	if in == nil {
		return nil, errors.New("nil OIDC link")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	bySubject, err := s.queryOIDCLink(ctx, tx, "issuer = ? AND subject = ?", in.Issuer, in.Subject)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if bySubject != nil && (bySubject.ServerID != in.ServerID || bySubject.UserID != in.UserID) {
		return nil, ErrOIDCLinkConflict
	}
	byUser, err := s.queryOIDCLink(ctx, tx, "issuer = ? AND server_id = ? AND user_id = ?", in.Issuer, in.ServerID, in.UserID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	blob, err := s.encrypt([]byte(in.LinkToken), oidcLinkAAD(in.Issuer, in.ServerID, in.UserID, in.LinkDeviceID))
	if err != nil {
		return nil, err
	}
	now := nowMillis(time.Now().UTC())
	var replaced *OIDCLink
	switch {
	case bySubject != nil:
		replaced = bySubject
		_, err = tx.ExecContext(ctx, `UPDATE oidc_links SET user_name = ?, email = ?, link_device_id = ?,
			link_token_blob = ?, updated_at = ? WHERE issuer = ? AND subject = ?`,
			in.UserName, in.Email, in.LinkDeviceID, blob, now, in.Issuer, in.Subject)
	case byUser != nil:
		replaced = byUser
		if _, err = tx.ExecContext(ctx, `DELETE FROM oidc_links WHERE issuer = ? AND subject = ?`,
			byUser.Issuer, byUser.Subject); err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO oidc_links (issuer, subject, server_id, user_id, user_name,
				email, link_device_id, link_token_blob, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				in.Issuer, in.Subject, in.ServerID, in.UserID, in.UserName, in.Email, in.LinkDeviceID, blob, now, now)
		}
	default:
		_, err = tx.ExecContext(ctx, `INSERT INTO oidc_links (issuer, subject, server_id, user_id, user_name,
			email, link_device_id, link_token_blob, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			in.Issuer, in.Subject, in.ServerID, in.UserID, in.UserName, in.Email, in.LinkDeviceID, blob, now, now)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return replaced, nil
}

// DeleteOIDCLinkForUser removes one issuer link for a Jellyfin account and
// returns it so the caller can revoke its upstream device. Nil means absent.
func (s *Store) DeleteOIDCLinkForUser(ctx context.Context, issuer, serverID, userID string) (*OIDCLink, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	link, err := s.queryOIDCLink(ctx, tx, "issuer = ? AND server_id = ? AND user_id = ?", issuer, serverID, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM oidc_links WHERE issuer = ? AND subject = ?`, link.Issuer, link.Subject); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return link, nil
}

// DeleteOIDCLinksForUser removes every OIDC link for one Jellyfin account across
// issuers and returns them for device revocation.
func (s *Store) DeleteOIDCLinksForUser(ctx context.Context, serverID, userID string) ([]*OIDCLink, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT issuer, subject, server_id, user_id, user_name, email,
		link_device_id, link_token_blob, created_at, updated_at FROM oidc_links
		WHERE server_id = ? AND user_id = ?`, serverID, userID)
	if err != nil {
		return nil, err
	}
	var links []*OIDCLink
	for rows.Next() {
		var link OIDCLink
		var blob []byte
		var created, updated int64
		if err := rows.Scan(&link.Issuer, &link.Subject, &link.ServerID, &link.UserID, &link.UserName,
			&link.Email, &link.LinkDeviceID, &blob, &created, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		token, err := s.decrypt(blob, oidcLinkAAD(link.Issuer, link.ServerID, link.UserID, link.LinkDeviceID))
		if err != nil {
			rows.Close()
			return nil, err
		}
		link.LinkToken = string(token)
		link.CreatedAt = fromMillis(created)
		link.UpdatedAt = fromMillis(updated)
		links = append(links, &link)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM oidc_links WHERE server_id = ? AND user_id = ?`, serverID, userID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return links, nil
}

// SealOIDCFlow encrypts short-lived login/link state for the OIDC flow cookie.
func (s *Store) SealOIDCFlow(payload []byte) (string, error) {
	blob, err := s.encrypt(payload, oidcFlowAAD())
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(blob), nil
}

// OpenOIDCFlow decrypts a sealed OIDC flow cookie value.
func (s *Store) OpenOIDCFlow(raw string) ([]byte, error) {
	if raw == "" || len(raw) > oidcFlowCookieMaxEncoded {
		return nil, errors.New("invalid OIDC flow cookie")
	}
	blob, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, errors.New("invalid OIDC flow cookie")
	}
	payload, err := s.decrypt(blob, oidcFlowAAD())
	if err != nil {
		return nil, errors.New("invalid OIDC flow cookie")
	}
	return payload, nil
}
