package oidc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	oidclib "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	FlowLifetime = 10 * time.Minute
	httpTimeout  = 10 * time.Second
)

// Flow is the encrypted OIDC browser state carried in __Host-music_oidc.
type Flow struct {
	Mode      string `json:"mode"`
	Issuer    string `json:"issuer"`
	State     string `json:"state"`
	Nonce     string `json:"nonce"`
	Verifier  string `json:"verifier"`
	Redirect  string `json:"redirect,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	ExpiresAt int64  `json:"expiresAt"`
}

// Service owns OIDC discovery, authorization URL construction, and token
// verification. It caches provider metadata per issuer and is concurrency-safe.
type Service struct {
	httpClient   *http.Client
	mu           sync.Mutex
	cachedIssuer string
	cachedSpec   *oidclib.Provider
}

// NewService creates a bounded OIDC relying-party service. Discovery and token
// requests never follow redirects.
func NewService() *Service {
	return &Service{
		httpClient: &http.Client{
			Timeout: httpTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Invalidate drops cached discovery metadata after settings change.
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.cachedIssuer = ""
	s.cachedSpec = nil
	s.mu.Unlock()
}

// Discovery loads and caches metadata from the issuer's well-known document.
func (s *Service) Discovery(ctx context.Context, issuer string) (*oidclib.Provider, error) {
	if issuer == "" {
		return nil, errors.New("issuer URL is not configured")
	}
	s.mu.Lock()
	if s.cachedSpec != nil && s.cachedIssuer == issuer {
		p := s.cachedSpec
		s.mu.Unlock()
		return p, nil
	}
	s.mu.Unlock()
	fetchCtx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	provider, err := oidclib.NewProvider(oidclib.ClientContext(fetchCtx, s.httpClient), issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery failed: %w", err)
	}
	s.mu.Lock()
	s.cachedIssuer = issuer
	s.cachedSpec = provider
	s.mu.Unlock()
	return provider, nil
}

// NewFlow generates fresh state, nonce, and PKCE verifier values.
func NewFlow(mode, issuer, redirect, sessionID string) (*Flow, error) {
	state, err := randomToken()
	if err != nil {
		return nil, err
	}
	nonce, err := randomToken()
	if err != nil {
		return nil, err
	}
	return &Flow{
		Mode:      mode,
		Issuer:    issuer,
		State:     state,
		Nonce:     nonce,
		Verifier:  oauth2.GenerateVerifier(),
		Redirect:  SanitizeRedirect(redirect),
		SessionID: sessionID,
		ExpiresAt: time.Now().Add(FlowLifetime).Unix(),
	}, nil
}

func (s *Service) oauthConfig(provider *oidclib.Provider, settings Settings, redirectURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     settings.ClientID,
		ClientSecret: settings.ClientSecret,
		RedirectURL:  redirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       strings.Fields(settings.Scopes),
	}
}

// AuthURL builds the issuer authorization redirect for a flow.
func (s *Service) AuthURL(ctx context.Context, settings Settings, redirectURL string, flow *Flow) (string, error) {
	if !settings.Enabled || settings.IssuerURL == "" || settings.ClientID == "" {
		return "", errors.New("single sign-on is not configured")
	}
	if flow == nil || flow.Issuer != settings.IssuerURL || flow.State == "" || flow.Nonce == "" || flow.Verifier == "" {
		return "", errors.New("invalid OIDC flow")
	}
	provider, err := s.Discovery(ctx, settings.IssuerURL)
	if err != nil {
		return "", err
	}
	return s.oauthConfig(provider, settings, redirectURL).AuthCodeURL(
		flow.State,
		oauth2.S256ChallengeOption(flow.Verifier),
		oidclib.Nonce(flow.Nonce),
	), nil
}

// ExchangeAndVerify exchanges the authorization code and validates the ID token
// signature, issuer, audience, expiry, and nonce. Missing claims are filled from
// the userinfo endpoint.
func (s *Service) ExchangeAndVerify(ctx context.Context, settings Settings, redirectURL, code string, flow *Flow) (*Claims, error) {
	if !settings.Enabled || settings.IssuerURL == "" || settings.ClientID == "" {
		return nil, errors.New("single sign-on is not configured")
	}
	if flow == nil || flow.Issuer != settings.IssuerURL || flow.State == "" || flow.Nonce == "" || flow.Verifier == "" {
		return nil, errors.New("invalid OIDC flow")
	}
	if flow.ExpiresAt <= time.Now().Unix() {
		return nil, errors.New("OIDC flow expired")
	}
	provider, err := s.Discovery(ctx, settings.IssuerURL)
	if err != nil {
		return nil, err
	}
	exchangeCtx, cancel := context.WithTimeout(oidclib.ClientContext(ctx, s.httpClient), httpTimeout)
	defer cancel()
	token, err := s.oauthConfig(provider, settings, redirectURL).Exchange(
		exchangeCtx, code, oauth2.VerifierOption(flow.Verifier),
	)
	if err != nil {
		return nil, fmt.Errorf("OIDC token exchange failed: %w", err)
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	if rawIDToken == "" {
		return nil, errors.New("OIDC token response did not include an ID token")
	}
	idToken, err := provider.Verifier(&oidclib.Config{ClientID: settings.ClientID}).Verify(exchangeCtx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("OIDC ID token verification failed: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(flow.Nonce)) != 1 {
		return nil, errors.New("OIDC nonce did not match")
	}
	if strings.TrimSpace(idToken.Subject) == "" {
		return nil, errors.New("OIDC ID token did not contain a subject")
	}
	claimsMap := map[string]any{}
	if err := idToken.Claims(&claimsMap); err != nil {
		return nil, fmt.Errorf("decode OIDC ID token claims: %w", err)
	}
	if userinfo, err := provider.UserInfo(exchangeCtx, oauth2.StaticTokenSource(token)); err == nil {
		if userinfo.Subject == idToken.Subject {
			infoMap := map[string]any{}
			if err := userinfo.Claims(&infoMap); err == nil {
				mergeMissingClaims(claimsMap, infoMap)
			}
		}
	}
	claims := claimsFromMap(claimsMap, idToken.Subject)
	if claims.Subject == "" {
		return nil, errors.New("OIDC subject is empty")
	}
	return claims, nil
}

func mergeMissingClaims(dst, src map[string]any) {
	for key, value := range src {
		if existing, ok := dst[key]; !ok || isEmptyClaim(existing) {
			dst[key] = value
		}
	}
}

func isEmptyClaim(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	case []string:
		return len(v) == 0
	default:
		return false
	}
}

func claimsFromMap(m map[string]any, fallbackSubject string) *Claims {
	claims := &Claims{
		Subject:           claimString(m, "sub"),
		Email:             claimString(m, "email"),
		PreferredUsername: claimString(m, "preferred_username"),
		Name:              claimString(m, "name"),
		Groups:            claimStrings(m["groups"]),
	}
	if claims.Subject == "" {
		claims.Subject = fallbackSubject
	}
	if raw, ok := m["email_verified"]; ok {
		switch v := raw.(type) {
		case bool:
			value := v
			claims.EmailVerified = &value
		case string:
			if strings.EqualFold(v, "true") {
				value := true
				claims.EmailVerified = &value
			} else if strings.EqualFold(v, "false") {
				value := false
				claims.EmailVerified = &value
			}
		}
	}
	return claims
}

func claimString(m map[string]any, key string) string {
	if value, ok := m[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func claimStrings(raw any) []string {
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		out := make([]string, 0, len(v))
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case string:
		if strings.TrimSpace(v) != "" {
			return []string{strings.TrimSpace(v)}
		}
	}
	return nil
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// EncodeFlow marshals flow state for the encrypting store.
func EncodeFlow(flow *Flow) ([]byte, error) {
	if flow == nil {
		return nil, errors.New("nil OIDC flow")
	}
	return json.Marshal(flow)
}

// DecodeFlow parses and validates flow state read from the flow cookie.
func DecodeFlow(payload []byte) (*Flow, error) {
	var flow Flow
	if err := json.Unmarshal(payload, &flow); err != nil {
		return nil, errors.New("invalid OIDC flow")
	}
	if flow.State == "" || flow.Nonce == "" || flow.Verifier == "" || flow.Issuer == "" || flow.ExpiresAt <= time.Now().Unix() {
		return nil, errors.New("OIDC flow expired or invalid")
	}
	return &flow, nil
}

// SanitizeRedirect accepts only a relative in-app path and otherwise returns "/".
func SanitizeRedirect(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsAny(raw, "\\\r\n\x00") || len(raw) > 512 || strings.HasPrefix(raw, "/api/") ||
		strings.HasPrefix(raw, "/radio/live") || raw == "/healthz" || raw == "/readyz" {
		return "/"
	}
	return raw
}
