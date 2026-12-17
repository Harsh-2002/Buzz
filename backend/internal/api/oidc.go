package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	oidcauth "github.com/Harsh-2002/Buzz/backend/internal/oidc"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	oidcCookie          = "__Host-music_oidc"
	oidcStartIPLimit    = 20
	oidcCallbackIPLimit = 60
	oidcFlowWindow      = 5 * time.Minute
)

type oidcLinkDTO struct {
	Enabled      bool       `json:"enabled"`
	ProviderName string     `json:"providerName"`
	Linked       bool       `json:"linked"`
	Email        string     `json:"email"`
	LinkedAt     *time.Time `json:"linkedAt"`
}

func settingsFromStore(in *store.OIDCSettings) oidcauth.Settings {
	return oidcauth.Settings{
		Enabled:       in.Enabled,
		ProviderName:  in.ProviderName,
		IssuerURL:     in.IssuerURL,
		ClientID:      in.ClientID,
		ClientSecret:  in.ClientSecret,
		Scopes:        in.Scopes,
		AllowedEmails: in.AllowedEmails,
		AllowedGroups: in.AllowedGroups,
	}
}

func storeSettingsFromOIDC(in oidcauth.Settings) *store.OIDCSettings {
	return &store.OIDCSettings{
		Enabled:       in.Enabled,
		ProviderName:  in.ProviderName,
		IssuerURL:     in.IssuerURL,
		ClientID:      in.ClientID,
		ClientSecret:  in.ClientSecret,
		Scopes:        in.Scopes,
		AllowedEmails: in.AllowedEmails,
		AllowedGroups: in.AllowedGroups,
	}
}

func (s *Server) oidcRedirectURL() string {
	return s.origin + "/api/v1/auth/oidc/callback"
}

func (s *Server) setOIDCFlowCookie(w http.ResponseWriter, value string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: oidcCookie, Value: value, Path: "/", Expires: expires,
		MaxAge: int(time.Until(expires).Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearOIDCFlowCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: oidcCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) redirectOIDCError(w http.ResponseWriter, r *http.Request, mode, code string) {
	path := "/setup"
	fragment := ""
	if mode == "link" {
		path = "/settings"
		fragment = "#sign-in"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, path+"?oidc_error="+url.QueryEscape(code)+fragment, http.StatusFound)
}

func (s *Server) redirectOIDCSuccess(w http.ResponseWriter, r *http.Request, redirect string) {
	target := oidcauth.SanitizeRedirect(redirect)
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) quickConnectEnabled(ctx context.Context) (bool, error) {
	return s.jellyfin.QuickConnectEnabled(ctx)
}

func (s *Server) requireOIDCAdmin(w http.ResponseWriter, r *http.Request, mutation bool) (*sessionAuth, bool) {
	var auth *sessionAuth
	var ok bool
	if mutation {
		auth, ok = s.requireMutation(w, r)
	} else {
		auth, ok = s.getSessionAuth(w, r)
	}
	if !ok {
		return nil, false
	}
	me, err := s.jellyfin.Me(r.Context(), auth.Session.Token, auth.Session.DeviceID)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return nil, false
	}
	if me.ID != auth.Session.UserID || me.Policy.IsDisabled || !me.Policy.IsAdministrator {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Only Jellyfin administrators can manage single sign-on.", 0, "")
		return nil, false
	}
	return auth, true
}

func (s *Server) oidcSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireOIDCAdmin(w, r, false); !ok {
		return
	}
	saved, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not load single sign-on settings.", 0, "")
		return
	}
	quickConnect, _ := s.quickConnectEnabled(r.Context())
	writeJSON(w, http.StatusOK, settingsFromStore(saved).Public(s.oidcRedirectURL(), quickConnect))
}

func (s *Server) oidcSettingsUpdate(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireOIDCAdmin(w, r, true); !ok {
		return
	}
	var req oidcauth.UpdateRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "")
		return
	}
	current, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not load single sign-on settings.", 0, "")
		return
	}
	updated := settingsFromStore(current)
	updated.Enabled = req.Enabled
	updated.ProviderName = req.ProviderName
	updated.IssuerURL = req.IssuerURL
	updated.ClientID = req.ClientID
	updated.Scopes = req.Scopes
	updated.AllowedEmails = req.AllowedEmails
	updated.AllowedGroups = req.AllowedGroups
	if req.ClearClientSecret && req.ClientSecret != "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Cannot set and clear the client secret at the same time.", 0, "clientSecret")
		return
	}
	if req.ClearClientSecret {
		updated.ClientSecret = ""
	} else if req.ClientSecret != "" {
		updated.ClientSecret = req.ClientSecret
	}
	normalized, err := oidcauth.Normalize(updated)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", err.Error(), 0, "")
		return
	}
	if normalized.Enabled {
		if _, err := s.oidc.Discovery(r.Context(), normalized.IssuerURL); err != nil {
			s.logger.Warn("OIDC discovery validation failed", "error", err)
			writeAPIError(w, http.StatusBadRequest, "invalid_request",
				"Could not load the OIDC issuer discovery document. Check the issuer URL and try again.", 0, "issuerUrl")
			return
		}
	}
	if err := s.store.SaveOIDCSettings(r.Context(), storeSettingsFromOIDC(normalized)); err != nil {
		s.logger.Error("save OIDC settings failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save single sign-on settings.", 0, "")
		return
	}
	s.oidc.Invalidate()
	quickConnect, _ := s.quickConnectEnabled(r.Context())
	writeJSON(w, http.StatusOK, normalized.Public(s.oidcRedirectURL(), quickConnect))
}

func (s *Server) oidcLinkStatus(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	saved, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not load single sign-on settings.", 0, "")
		return
	}
	settings := settingsFromStore(saved)
	out := oidcLinkDTO{
		Enabled:      settings.Enabled && settings.IssuerURL != "" && settings.ClientID != "",
		ProviderName: settings.ProviderName,
	}
	if out.ProviderName == "" {
		out.ProviderName = oidcauth.DefaultProviderName
	}
	if settings.IssuerURL != "" {
		if link, err := s.store.GetOIDCLinkForUser(r.Context(), settings.IssuerURL, auth.Session.ServerID, auth.Session.UserID); err == nil {
			out.Linked = true
			out.Email = link.Email
			at := link.CreatedAt
			out.LinkedAt = &at
		} else if !errors.Is(err, store.ErrNotFound) {
			s.logger.Error("load OIDC link failed", "error", err)
			writeAPIError(w, http.StatusInternalServerError, "internal", "Could not load single sign-on link.", 0, "")
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) oidcLinkStart(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	if !s.rateLimit("oidc-link-start-ip:"+s.clientKey(r), oidcStartIPLimit, oidcFlowWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 60, "")
		return
	}
	saved, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not load single sign-on settings.", 0, "")
		return
	}
	settings := settingsFromStore(saved)
	if !settings.Enabled || settings.IssuerURL == "" || settings.ClientID == "" {
		writeAPIError(w, http.StatusConflict, "oidc_unavailable", "Single sign-on is not configured.", 0, "")
		return
	}
	enabled, err := s.quickConnectEnabled(r.Context())
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	if !enabled {
		writeAPIError(w, http.StatusConflict, "quick_connect_disabled",
			"Enable Quick Connect in Jellyfin to link single sign-on.", 0, "")
		return
	}
	flow, err := oidcauth.NewFlow("link", settings.IssuerURL, "/", auth.Session.ID)
	if err != nil {
		s.logger.Error("create OIDC flow failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start single sign-on linking.", 0, "")
		return
	}
	authURL, err := s.oidc.AuthURL(r.Context(), settings, s.oidcRedirectURL(), flow)
	if err != nil {
		s.logger.Warn("start OIDC link failed", "error", err)
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "Could not reach the identity provider.", 0, "")
		return
	}
	payload, err := oidcauth.EncodeFlow(flow)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start single sign-on linking.", 0, "")
		return
	}
	sealed, err := s.store.SealOIDCFlow(payload)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start single sign-on linking.", 0, "")
		return
	}
	expires := s.now().UTC().Add(oidcauth.FlowLifetime)
	s.setOIDCFlowCookie(w, sealed, expires)
	writeJSON(w, http.StatusOK, map[string]string{"url": authURL})
}

func (s *Server) oidcUnlink(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	links, err := s.store.DeleteOIDCLinksForUser(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	if err != nil {
		s.logger.Error("remove OIDC links failed", "error", err)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not unlink single sign-on.", 0, "")
		return
	}
	for _, link := range links {
		s.releaseUpstreamToken(link.LinkToken, link.LinkDeviceID)
	}
	writeNoContent(w)
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimit("oidc-start-ip:"+s.clientKey(r), oidcStartIPLimit, oidcFlowWindow) {
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	saved, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_unavailable")
		return
	}
	settings := settingsFromStore(saved)
	if !settings.Enabled || settings.IssuerURL == "" || settings.ClientID == "" {
		s.redirectOIDCError(w, r, "login", "oidc_unavailable")
		return
	}
	flow, err := oidcauth.NewFlow("login", settings.IssuerURL, r.URL.Query().Get("redirect"), "")
	if err != nil {
		s.logger.Error("create OIDC flow failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	authURL, err := s.oidc.AuthURL(r.Context(), settings, s.oidcRedirectURL(), flow)
	if err != nil {
		s.logger.Warn("start OIDC login failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_unavailable")
		return
	}
	payload, err := oidcauth.EncodeFlow(flow)
	if err != nil {
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	sealed, err := s.store.SealOIDCFlow(payload)
	if err != nil {
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	expires := s.now().UTC().Add(oidcauth.FlowLifetime)
	s.setOIDCFlowCookie(w, sealed, expires)
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	s.clearOIDCFlowCookie(w)
	if !s.rateLimit("oidc-callback-ip:"+s.clientKey(r), oidcCallbackIPLimit, oidcFlowWindow) {
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	cookie, err := r.Cookie(oidcCookie)
	if err != nil || cookie.Value == "" {
		s.redirectOIDCError(w, r, "login", "oidc_state")
		return
	}
	payload, err := s.store.OpenOIDCFlow(cookie.Value)
	if err != nil {
		s.redirectOIDCError(w, r, "login", "oidc_state")
		return
	}
	flow, err := oidcauth.DecodeFlow(payload)
	if err != nil {
		s.redirectOIDCError(w, r, "login", "oidc_state")
		return
	}
	mode := "login"
	if flow.Mode == "link" {
		mode = "link"
	}
	saved, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		s.logger.Error("load OIDC settings failed", "error", err)
		s.redirectOIDCError(w, r, mode, "oidc_failed")
		return
	}
	settings := settingsFromStore(saved)
	if !settings.Enabled || settings.IssuerURL == "" || settings.ClientID == "" || flow.Issuer != settings.IssuerURL {
		s.redirectOIDCError(w, r, mode, "oidc_unavailable")
		return
	}
	query := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(flow.State)) != 1 {
		s.redirectOIDCError(w, r, mode, "oidc_state")
		return
	}
	if providerError := query.Get("error"); providerError != "" {
		if providerError == "access_denied" {
			s.redirectOIDCError(w, r, mode, "oidc_cancelled")
		} else {
			s.logger.Warn("OIDC provider returned an authorization error", "code", providerError)
			s.redirectOIDCError(w, r, mode, "oidc_failed")
		}
		return
	}
	code := query.Get("code")
	if code == "" {
		s.redirectOIDCError(w, r, mode, "oidc_failed")
		return
	}
	claims, err := s.oidc.ExchangeAndVerify(r.Context(), settings, s.oidcRedirectURL(), code, flow)
	if err != nil {
		s.logger.Warn("OIDC callback verification failed", "error", err)
		s.redirectOIDCError(w, r, mode, "oidc_failed")
		return
	}
	if !settings.Allows(*claims) {
		s.logger.Warn("OIDC sign-in denied by allowlist")
		s.redirectOIDCError(w, r, mode, "oidc_denied")
		return
	}
	if mode == "link" {
		s.completeOIDCLink(w, r, flow, settings, claims)
		return
	}
	s.completeOIDCLogin(w, r, flow, settings, claims)
}

// quickConnectAs uses an already authenticated Jellyfin credential to approve
// a fresh Quick Connect device for the same Jellyfin user. The resulting token
// is independent of the approving device, so logout from one session never
// revokes another session or the stored OIDC link credential.
func (s *Server) quickConnectAs(ctx context.Context, authToken, authDeviceID, userID string) (*jellyfin.AuthResult, string, error) {
	deviceID := newUpstreamDeviceID()
	flow, err := s.jellyfin.QuickConnectInitiate(ctx, deviceID)
	if err != nil {
		return nil, deviceID, err
	}
	if flow.Code == "" || flow.Secret == "" {
		return nil, deviceID, jellyfin.ErrBadResponse
	}
	if err := s.jellyfin.QuickConnectAuthorize(ctx, authToken, authDeviceID, flow.Code, userID); err != nil {
		return nil, deviceID, err
	}
	result, err := s.jellyfin.AuthenticateWithQuickConnect(ctx, flow.Secret, deviceID)
	if err != nil {
		return nil, deviceID, err
	}
	if result.AccessToken == "" {
		return nil, deviceID, jellyfin.ErrBadResponse
	}
	if result.User.ID != userID {
		s.releaseUpstreamToken(result.AccessToken, deviceID)
		return nil, deviceID, errAccountDenied
	}
	return result, deviceID, nil
}

func (s *Server) completeOIDCLink(w http.ResponseWriter, r *http.Request, flow *oidcauth.Flow, settings oidcauth.Settings, claims *oidcauth.Claims) {
	auth, err := s.optionalSession(r)
	if err != nil || auth == nil || auth.Session.ID != flow.SessionID {
		s.redirectOIDCError(w, r, "link", "oidc_state")
		return
	}
	enabled, err := s.quickConnectEnabled(r.Context())
	if err != nil {
		s.logger.Warn("OIDC link: Quick Connect check failed", "error", err)
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	if !enabled {
		s.redirectOIDCError(w, r, "link", "oidc_quick_connect_disabled")
		return
	}
	result, deviceID, err := s.quickConnectAs(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID)
	if err != nil {
		s.logger.Warn("OIDC link: could not mint linked credential", "error", err)
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			s.releaseUpstreamToken(result.AccessToken, deviceID)
		}
	}
	info, err := s.jellyfin.PublicSystemInfo(r.Context())
	if err != nil {
		release()
		s.logger.Warn("OIDC link: public system info failed", "error", err)
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	if firstNonEmpty(result.ServerID, info.ID) != auth.Session.ServerID {
		release()
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	if err := s.validateAccount(r.Context(), result.AccessToken, deviceID, auth.Session.UserID, s.clientIsLocal(r)); err != nil {
		release()
		s.logger.Warn("OIDC link: account validation failed", "error", err)
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	link := &store.OIDCLink{
		Issuer:       settings.IssuerURL,
		Subject:      claims.Subject,
		ServerID:     auth.Session.ServerID,
		UserID:       auth.Session.UserID,
		UserName:     auth.Session.UserName,
		Email:        claims.Email,
		LinkDeviceID: deviceID,
		LinkToken:    result.AccessToken,
	}
	replaced, err := s.store.SaveOIDCLink(r.Context(), link)
	if err != nil {
		release()
		if errors.Is(err, store.ErrOIDCLinkConflict) {
			s.redirectOIDCError(w, r, "link", "oidc_link_conflict")
			return
		}
		s.logger.Warn("OIDC link: save failed", "error", err)
		s.redirectOIDCError(w, r, "link", "oidc_failed")
		return
	}
	released = true
	if replaced != nil {
		s.releaseUpstreamToken(replaced.LinkToken, replaced.LinkDeviceID)
	}
	s.logger.Info("OIDC account linked")
	w.Header().Set("Cache-Control", "private, no-store")
	http.Redirect(w, r, "/settings?oidc=linked#sign-in", http.StatusFound)
}

func (s *Server) completeOIDCLogin(w http.ResponseWriter, r *http.Request, flow *oidcauth.Flow, settings oidcauth.Settings, claims *oidcauth.Claims) {
	link, err := s.store.GetOIDCLink(r.Context(), settings.IssuerURL, claims.Subject)
	if errors.Is(err, store.ErrNotFound) {
		s.redirectOIDCError(w, r, "login", "oidc_not_linked")
		return
	}
	if err != nil {
		s.logger.Warn("OIDC login: link lookup failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	enabled, err := s.quickConnectEnabled(r.Context())
	if err != nil {
		s.logger.Warn("OIDC login: Quick Connect check failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	if !enabled {
		s.redirectOIDCError(w, r, "login", "oidc_quick_connect_disabled")
		return
	}
	result, deviceID, err := s.quickConnectAs(r.Context(), link.LinkToken, link.LinkDeviceID, link.UserID)
	if err != nil {
		if errors.Is(err, jellyfin.ErrUnauthorized) || errors.Is(err, jellyfin.ErrForbidden) {
			_, _ = s.store.DeleteOIDCLinkForUser(r.Context(), settings.IssuerURL, link.ServerID, link.UserID)
			s.logger.Warn("OIDC login: linked Jellyfin credential was rejected; link removed")
			s.redirectOIDCError(w, r, "login", "oidc_relink")
			return
		}
		s.logger.Warn("OIDC login: Quick Connect credential mint failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	released := false
	release := func() {
		if !released {
			released = true
			s.releaseUpstreamToken(result.AccessToken, deviceID)
		}
	}
	info, err := s.jellyfin.PublicSystemInfo(r.Context())
	if err != nil {
		release()
		s.logger.Warn("OIDC login: public system info failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	serverID := firstNonEmpty(result.ServerID, info.ID)
	if serverID != link.ServerID {
		release()
		s.redirectOIDCError(w, r, "login", "oidc_relink")
		return
	}
	if err := s.validateAccount(r.Context(), result.AccessToken, deviceID, link.UserID, s.clientIsLocal(r)); err != nil {
		release()
		s.logger.Warn("OIDC login: account validation failed", "error", err)
		if errors.Is(err, errAccountDenied) || errors.Is(err, jellyfin.ErrUnauthorized) {
			s.redirectOIDCError(w, r, "login", "oidc_denied")
		} else {
			s.redirectOIDCError(w, r, "login", "oidc_failed")
		}
		return
	}
	serverName := info.ServerName
	if serverName == "" {
		serverName = "Jellyfin"
	}
	raw, sessionID, err := s.store.CreateSession(r.Context(), store.SessionInput{
		UserID: link.UserID, UserName: link.UserName, ServerID: serverID,
		ServerName: serverName, ServerVersion: info.Version, DeviceID: deviceID, Token: result.AccessToken,
	})
	if err != nil {
		release()
		s.logger.Warn("OIDC login: session creation failed", "error", err)
		s.redirectOIDCError(w, r, "login", "oidc_failed")
		return
	}
	released = true
	if old, err := s.optionalSession(r); err == nil && old != nil && old.Session.ID != sessionID {
		if err := s.deleteAppSession(r.Context(), old.Session.ID); err != nil {
			s.logger.Warn("OIDC login: previous session invalidation failed")
		}
	}
	s.setSessionCookie(w, raw, s.now().UTC().Add(store.SessionAbsoluteTTL))
	s.logger.Info("OIDC login completed")
	s.redirectOIDCSuccess(w, r, flow.Redirect)
}
