// Package oidc implements external OpenID Connect sign-in for Buzz. Jellyfin
// remains the source of identity and media tokens; this package only verifies
// the external identity assertion before the API maps it to a linked Jellyfin
// account.
package oidc

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DefaultProviderName = "SSO"
	DefaultScopes       = "openid profile email groups"
)

// Settings is the stored relying-party configuration. ClientSecret is
// plaintext in process memory only; storage encrypts it at rest.
type Settings struct {
	Enabled       bool
	ProviderName  string
	IssuerURL     string
	ClientID      string
	ClientSecret  string
	Scopes        string
	AllowedEmails []string
	AllowedGroups []string
}

// PublicSettings is the admin API view. It never includes the client secret.
type PublicSettings struct {
	Enabled             bool     `json:"enabled"`
	ProviderName        string   `json:"providerName"`
	IssuerURL           string   `json:"issuerUrl"`
	ClientID            string   `json:"clientId"`
	ClientSecretSet     bool     `json:"clientSecretSet"`
	Scopes              string   `json:"scopes"`
	AllowedEmails       []string `json:"allowedEmails"`
	AllowedGroups       []string `json:"allowedGroups"`
	RedirectURL         string   `json:"redirectUrl"`
	QuickConnectEnabled bool     `json:"quickConnectEnabled"`
}

// UpdateRequest is the admin PUT body. An omitted or empty ClientSecret keeps
// the stored secret; ClearClientSecret removes it.
type UpdateRequest struct {
	Enabled           bool     `json:"enabled"`
	ProviderName      string   `json:"providerName"`
	IssuerURL         string   `json:"issuerUrl"`
	ClientID          string   `json:"clientId"`
	ClientSecret      string   `json:"clientSecret,omitempty"`
	ClearClientSecret bool     `json:"clearClientSecret,omitempty"`
	Scopes            string   `json:"scopes"`
	AllowedEmails     []string `json:"allowedEmails"`
	AllowedGroups     []string `json:"allowedGroups"`
}

// Claims are verified OIDC claims used for allowlist authorization.
type Claims struct {
	Subject           string
	Email             string
	EmailVerified     *bool
	PreferredUsername string
	Name              string
	Groups            []string
}

var (
	scopePattern = regexp.MustCompile(`^[A-Za-z0-9._:/-]+$`)
	emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// Public returns the safe API view of the settings.
func (s Settings) Public(redirectURL string, quickConnect bool) PublicSettings {
	provider := s.ProviderName
	if provider == "" {
		provider = DefaultProviderName
	}
	scopes := s.Scopes
	if scopes == "" {
		scopes = DefaultScopes
	}
	emails := append([]string{}, s.AllowedEmails...)
	groups := append([]string{}, s.AllowedGroups...)
	return PublicSettings{
		Enabled:             s.Enabled,
		ProviderName:        provider,
		IssuerURL:           s.IssuerURL,
		ClientID:            s.ClientID,
		ClientSecretSet:     s.ClientSecret != "",
		Scopes:              scopes,
		AllowedEmails:       emails,
		AllowedGroups:       groups,
		RedirectURL:         redirectURL,
		QuickConnectEnabled: quickConnect,
	}
}

// Normalize validates and canonicalizes settings.
func Normalize(s Settings) (Settings, error) {
	s.ProviderName = strings.TrimSpace(s.ProviderName)
	if s.ProviderName == "" {
		s.ProviderName = DefaultProviderName
	}
	if !validText(s.ProviderName, 80) {
		return Settings{}, errors.New("provider name must be at most 80 printable characters")
	}
	issuer, err := normalizeIssuer(s.IssuerURL)
	if err != nil {
		return Settings{}, err
	}
	s.IssuerURL = issuer
	s.ClientID = strings.TrimSpace(s.ClientID)
	if !validText(s.ClientID, 512) {
		return Settings{}, errors.New("client ID must be at most 512 printable characters")
	}
	if len(s.ClientSecret) > 4096 || strings.ContainsAny(s.ClientSecret, "\r\n\x00") {
		return Settings{}, errors.New("client secret is too long or contains invalid characters")
	}
	scopes, err := normalizeScopes(s.Scopes)
	if err != nil {
		return Settings{}, err
	}
	s.Scopes = scopes
	emails, err := normalizeList(s.AllowedEmails, true)
	if err != nil {
		return Settings{}, err
	}
	groups, err := normalizeList(s.AllowedGroups, false)
	if err != nil {
		return Settings{}, err
	}
	for _, email := range emails {
		if !emailPattern.MatchString(email) {
			return Settings{}, fmt.Errorf("invalid allowed email %q", email)
		}
	}
	s.AllowedEmails = emails
	s.AllowedGroups = groups
	if len(groups) > 0 && !hasScope(scopes, "groups") {
		return Settings{}, errors.New("scopes must include groups when allowed groups are configured")
	}
	if s.Enabled {
		if s.IssuerURL == "" {
			return Settings{}, errors.New("issuer URL is required when single sign-on is enabled")
		}
		if s.ClientID == "" {
			return Settings{}, errors.New("client ID is required when single sign-on is enabled")
		}
		if len(emails) == 0 && len(groups) == 0 {
			return Settings{}, errors.New("add at least one allowed email or group before enabling single sign-on")
		}
	}
	return s, nil
}

func validText(value string, max int) bool {
	if utf8.RuneCountInString(value) > max {
		return false
	}
	for _, r := range value {
		if r == '\r' || r == '\n' || r == '\x00' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func normalizeIssuer(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !validText(raw, 2048) {
		return "", errors.New("issuer URL must be at most 2048 printable characters")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("issuer URL must be an absolute URL without credentials, query, or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return "", errors.New("issuer URL must use HTTPS (HTTP is allowed only for loopback development)")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func normalizeScopes(raw string) (string, error) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		fields = strings.Fields(DefaultScopes)
	}
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, scope := range fields {
		if len(scope) > 128 || !scopePattern.MatchString(scope) {
			return "", errors.New("scopes must be space-separated scope names")
		}
		if !seen[scope] {
			seen[scope] = true
			out = append(out, scope)
		}
	}
	if len(out) > 20 {
		return "", errors.New("at most 20 scopes are supported")
	}
	if !seen["openid"] {
		return "", errors.New("scopes must include openid")
	}
	return strings.Join(out, " "), nil
}

func hasScope(scopes, want string) bool {
	for _, scope := range strings.Fields(scopes) {
		if scope == want {
			return true
		}
	}
	return false
}

func normalizeList(values []string, lower bool) ([]string, error) {
	if len(values) > 100 {
		return nil, errors.New("allowlists are limited to 100 entries")
	}
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if !validText(value, 254) || strings.ContainsAny(value, " \t,") {
			return nil, fmt.Errorf("invalid allowlist entry %q", value)
		}
		if lower {
			value = strings.ToLower(value)
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out, nil
}

// Allows reports whether verified claims satisfy the configured allowlist.
// Groups authorize directly; email allowlist matches require email_verified true.
func (s Settings) Allows(claims Claims) bool {
	for _, allowed := range s.AllowedGroups {
		for _, group := range claims.Groups {
			if strings.EqualFold(strings.TrimSpace(group), allowed) {
				return true
			}
		}
	}
	if claims.Email == "" || claims.EmailVerified == nil || !*claims.EmailVerified {
		return false
	}
	for _, allowed := range s.AllowedEmails {
		if strings.EqualFold(claims.Email, allowed) {
			return true
		}
	}
	return false
}
