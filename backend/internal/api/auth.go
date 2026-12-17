package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

const (
	loginIPLimit   = 20
	loginUserLimit = 10
	loginWindow    = 5 * time.Minute

	qcStartIPLimit     = 10
	qcStartDeviceLimit = 10
	qcStatusIPLimit    = 120
	qcCompleteIPLimit  = 20
	qcWindow           = time.Minute
)

type passwordLoginBody struct {
	Username string `json:"username"`
	Password string `json:"password"`
	DeviceID string `json:"deviceId"`
}

type quickConnectStartBody struct {
	DeviceID string `json:"deviceId"`
}

type quickConnectStartResponse struct {
	FlowID    string    `json:"flowId"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type quickConnectStatusResponse struct {
	State     string    `json:"state"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (s *Server) oidcAuthState(r *http.Request) authOIDC {
	state := authOIDC{ProviderName: "SSO"}
	settings, err := s.store.GetOIDCSettings(r.Context())
	if err != nil {
		return state
	}
	if settings.ProviderName != "" {
		state.ProviderName = settings.ProviderName
	}
	state.Enabled = settings.Enabled && settings.IssuerURL != "" && settings.ClientID != ""
	return state
}

func (s *Server) authState(w http.ResponseWriter, r *http.Request) {
	auth, sessionErr := s.optionalSession(r)
	if sessionErr != nil {
		s.clearSessionCookie(w)
	}
	oidcState := s.oidcAuthState(r)
	if auth == nil {
		var server *authServer
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		if info, err := s.jellyfin.PublicSystemInfo(ctx); err == nil {
			server = &authServer{ID: info.ID, Name: info.ServerName, Version: info.Version}
		}
		enabled := false
		if value, err := s.jellyfin.QuickConnectEnabled(ctx); err == nil {
			enabled = value
		}
		cancel()
		writeJSON(w, http.StatusOK, authStateDTO{
			Authenticated:       false,
			CSRFToken:           nil,
			AccountKey:          nil,
			ExpiresAt:           nil,
			User:                nil,
			Server:              server,
			Library:             nil,
			QuickConnectEnabled: enabled,
			OIDC:                oidcState,
			JellyfinWebURL:      s.jellyfinWebURL,
		})
		return
	}
	state := authStateDTO{
		Authenticated:  true,
		JellyfinWebURL: s.jellyfinWebURL,
		CSRFToken:      ptr(auth.CSRFToken),
		AccountKey:     ptr(store.AccountKey(auth.Session.ServerID, auth.Session.UserID)),
		ExpiresAt:      ptrTime(auth.Session.ExpiresAt),
		User:           &authUser{ID: auth.AppUserID, Name: auth.Session.UserName},
		OIDC:           oidcState,
		Server: &authServer{
			ID:      auth.Session.ServerID,
			Name:    auth.Session.ServerName,
			Version: auth.Session.ServerVersion,
		},
	}
	projection, _, err := s.projections.GetCached(s.catalogUser(auth))
	if err == nil && projection != nil {
		state.Library = &authLibrary{
			ID:         projection.Library.ID,
			Name:       projection.Library.Name,
			TrackCount: len(projection.Tracks),
			AlbumCount: len(projection.Albums),
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	state.OIDC = oidcState
	if enabled, err := s.jellyfin.QuickConnectEnabled(ctx); err == nil {
		state.QuickConnectEnabled = enabled
	}
	cancel()
	writeJSON(w, http.StatusOK, state)
}

// optionalSession returns nil, nil when no session cookie is present. It never
// writes an error response.
func (s *Server) optionalSession(r *http.Request) (*sessionAuth, error) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, nil
	}
	session, err := s.store.GetSession(r.Context(), cookie.Value)
	if err != nil {
		return nil, err
	}
	return &sessionAuth{
		Session:   session,
		RawToken:  cookie.Value,
		CSRFToken: s.store.CSRF(cookie.Value),
		AppUserID: s.appUserID(session.UserID),
	}, nil
}

func (s *Server) passwordLogin(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	var body passwordLoginBody
	if !readJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || body.Password == "" || !deviceIDPattern.MatchString(body.DeviceID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "deviceId")
		return
	}
	if !s.rateLimit("login-ip:"+s.clientKey(r), loginIPLimit, loginWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 60, "")
		return
	}
	if !s.rateLimit("login-user:"+hashToken(strings.ToLower(body.Username)), loginUserLimit, loginWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 60, "")
		return
	}
	// Each sign-in owns a fresh upstream device, so sessions never share a
	// Jellyfin token (see newUpstreamDeviceID).
	deviceID := newUpstreamDeviceID()
	result, err := s.jellyfin.AuthenticateByName(r.Context(), body.Username, body.Password, deviceID)
	if err != nil {
		if errors.Is(err, jellyfin.ErrUnauthorized) {
			writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "Check your username and password.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	if err := s.validateAccount(r.Context(), result.AccessToken, deviceID, result.User.ID, s.clientIsLocal(r)); err != nil {
		s.releaseUpstreamToken(result.AccessToken, deviceID)
		if errors.Is(err, errAccountDenied) || errors.Is(err, jellyfin.ErrUnauthorized) {
			writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "Check your username and password.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	info, err := s.jellyfin.PublicSystemInfo(r.Context())
	if err != nil {
		s.releaseUpstreamToken(result.AccessToken, deviceID)
		s.handleUpstreamError(w, nil, err)
		return
	}
	serverName := info.ServerName
	if serverName == "" {
		serverName = "Jellyfin"
	}
	raw, _, err := s.store.CreateSession(r.Context(), store.SessionInput{
		UserID:        result.User.ID,
		UserName:      result.User.Name,
		ServerID:      firstNonEmpty(result.ServerID, info.ID),
		ServerName:    serverName,
		ServerVersion: info.Version,
		DeviceID:      deviceID,
		Token:         result.AccessToken,
	})
	if err != nil {
		s.releaseUpstreamToken(result.AccessToken, deviceID)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not create a session.", 0, "")
		return
	}
	if old, _ := s.optionalSession(r); old != nil {
		if err := s.deleteAppSession(r.Context(), old.Session.ID); err != nil && s.logger != nil {
			s.logger.Warn("previous app session invalidation failed")
		}
	}
	s.setSessionCookie(w, raw, s.now().UTC().Add(store.SessionAbsoluteTTL))
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

var errAccountDenied = errors.New("account denied")

func (s *Server) validateAccount(ctx context.Context, token, deviceID, userID string, local bool) error {
	me, err := s.jellyfin.Me(ctx, token, deviceID)
	if err != nil {
		return err
	}
	if me.Policy.IsDisabled || !me.Policy.EnableMediaPlayback {
		return errAccountDenied
	}
	if !local && !me.Policy.AllowsRemoteAccess() {
		return errAccountDenied
	}
	views, err := s.jellyfin.UserViews(ctx, token, deviceID, userID)
	if err != nil {
		return err
	}
	// Any Music view is enough: the catalog picks the library itself.
	for _, view := range views {
		if strings.EqualFold(view.CollectionType, "music") {
			return nil
		}
	}
	return errAccountDenied
}

func (s *Server) quickConnectStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	var body quickConnectStartBody
	if !readJSON(w, r, &body) {
		return
	}
	if !deviceIDPattern.MatchString(body.DeviceID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "deviceId")
		return
	}
	if !s.rateLimit("qc-start-ip:"+s.clientKey(r), qcStartIPLimit, qcWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 30, "")
		return
	}
	if !s.rateLimit("qc-start-device:"+body.DeviceID, qcStartDeviceLimit, qcWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 30, "")
		return
	}
	s.purgeQuickFlows(r.Context())
	enabled, err := s.jellyfin.QuickConnectEnabled(r.Context())
	if err != nil {
		s.handleUpstreamError(w, nil, err)
		return
	}
	if !enabled {
		writeAPIError(w, http.StatusConflict, "quick_connect_disabled", "Quick Connect is disabled.", 0, "")
		return
	}
	// The flow's Jellyfin device is private to this sign-in; the browser's own
	// deviceId only feeds the rate limit above.
	deviceID := newUpstreamDeviceID()
	result, err := s.jellyfin.QuickConnectInitiate(r.Context(), deviceID)
	if err != nil {
		if errors.Is(err, jellyfin.ErrUnauthorized) {
			writeAPIError(w, http.StatusConflict, "quick_connect_disabled", "Quick Connect is disabled.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	if result.Code == "" || result.Secret == "" {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned an unusable response.", 0, "")
		return
	}
	flowID := "qc_" + randomToken(18)
	qcRaw := randomToken(32)
	expires := s.now().UTC().Add(store.QuickFlowTTL)
	if err := s.store.CreateQuickFlow(r.Context(), store.QuickFlowInput{
		ID:           flowID,
		QCCookieHash: hashToken(qcRaw),
		Code:         result.Code,
		DeviceID:     deviceID,
		Secret:       result.Secret,
		ExpiresAt:    expires,
	}); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start Quick Connect.", 0, "")
		return
	}
	s.setQCCookie(w, qcRaw, expires)
	writeJSON(w, http.StatusCreated, quickConnectStartResponse{FlowID: flowID, Code: result.Code, ExpiresAt: expires})
}

func (s *Server) qcFlow(w http.ResponseWriter, r *http.Request, flowID string) (*store.QuickFlow, bool) {
	cookie, err := r.Cookie(qcCookie)
	if err != nil || cookie.Value == "" {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Missing Quick Connect cookie.", 0, "")
		return nil, false
	}
	flow, err := s.store.GetQuickFlow(r.Context(), flowID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		} else {
			writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read Quick Connect state.", 0, "")
		}
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(flow.QCCookieHash), []byte(hashToken(cookie.Value))) != 1 {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Quick Connect cookie does not match.", 0, "")
		return nil, false
	}
	return flow, true
}

func (s *Server) quickConnectStatus(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimit("qc-status-ip:"+s.clientKey(r), qcStatusIPLimit, qcWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 2, "")
		return
	}
	flow, ok := s.qcFlow(w, r, r.PathValue("flowID"))
	if !ok {
		return
	}
	if s.now().After(flow.ExpiresAt) {
		writeJSON(w, http.StatusOK, quickConnectStatusResponse{State: "expired", ExpiresAt: flow.ExpiresAt})
		return
	}
	if flow.CompletedAt != nil {
		writeJSON(w, http.StatusOK, quickConnectStatusResponse{State: "authorized", ExpiresAt: flow.ExpiresAt})
		return
	}
	status, err := s.jellyfin.QuickConnectConnect(r.Context(), flow.Secret)
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			writeJSON(w, http.StatusOK, quickConnectStatusResponse{State: "expired", ExpiresAt: flow.ExpiresAt})
			return
		}
		if errors.Is(err, jellyfin.ErrUnauthorized) {
			writeJSON(w, http.StatusOK, quickConnectStatusResponse{State: "disabled", ExpiresAt: flow.ExpiresAt})
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	state := "pending"
	if status.Authenticated {
		state = "authorized"
		_ = s.store.SetQuickAuthorized(r.Context(), flow.ID, s.now().UTC())
	}
	writeJSON(w, http.StatusOK, quickConnectStatusResponse{State: state, ExpiresAt: flow.ExpiresAt})
}

func (s *Server) quickConnectComplete(w http.ResponseWriter, r *http.Request) {
	if !s.requireOrigin(w, r) {
		return
	}
	if !s.rateLimit("qc-complete-ip:"+s.clientKey(r), qcCompleteIPLimit, qcWindow) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again later.", 30, "")
		return
	}
	flowID := r.PathValue("flowID")
	// Verify the qc cookie before taking or creating a per-flow lock: an
	// unknown flow ID must not grow the lock map.
	if _, ok := s.qcFlow(w, r, flowID); !ok {
		return
	}
	release := s.lockQuickFlow(flowID)
	defer release()
	flow, ok := s.qcFlow(w, r, flowID)
	if !ok {
		return
	}
	// Purge after the flow is loaded so an existing but expired flow still
	// reports 410 instead of becoming indistinguishable from an unknown one.
	s.purgeQuickFlows(r.Context())
	if !s.now().UTC().Before(flow.ExpiresAt) {
		s.clearQCCookie(w)
		writeAPIError(w, http.StatusGone, "expired", "Quick Connect expired.", 0, "")
		return
	}
	if flow.CompletedAt != nil {
		// Expiry above wins over a stored result: the flow is no longer a
		// credential once its ten-minute lifetime has elapsed.
		s.resumeQuickFlow(w, r, flow)
		return
	}
	status, err := s.jellyfin.QuickConnectConnect(r.Context(), flow.Secret)
	if err != nil {
		if errors.Is(err, jellyfin.ErrNotFound) {
			writeAPIError(w, http.StatusGone, "expired", "Quick Connect expired.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	if !status.Authenticated {
		writeAPIError(w, http.StatusConflict, "conflict", "Quick Connect is not authorized yet.", 0, "")
		return
	}
	result, err := s.jellyfin.AuthenticateWithQuickConnect(r.Context(), flow.Secret, flow.DeviceID)
	if err != nil {
		if errors.Is(err, jellyfin.ErrUnauthorized) {
			writeAPIError(w, http.StatusConflict, "conflict", "Quick Connect is not authorized yet.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	if err := s.validateAccount(r.Context(), result.AccessToken, flow.DeviceID, result.User.ID, s.clientIsLocal(r)); err != nil {
		s.releaseUpstreamToken(result.AccessToken, flow.DeviceID)
		if errors.Is(err, errAccountDenied) || errors.Is(err, jellyfin.ErrUnauthorized) {
			writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "Could not sign in.", 0, "")
			return
		}
		s.handleUpstreamError(w, nil, err)
		return
	}
	info, err := s.jellyfin.PublicSystemInfo(r.Context())
	if err != nil {
		s.releaseUpstreamToken(result.AccessToken, flow.DeviceID)
		s.handleUpstreamError(w, nil, err)
		return
	}
	serverName := info.ServerName
	if serverName == "" {
		serverName = "Jellyfin"
	}
	raw, sessionID, err := s.store.CompleteQuickFlow(r.Context(), flow.ID, store.SessionInput{
		UserID:        result.User.ID,
		UserName:      result.User.Name,
		ServerID:      firstNonEmpty(result.ServerID, info.ID),
		ServerName:    serverName,
		ServerVersion: info.Version,
		DeviceID:      flow.DeviceID,
		Token:         result.AccessToken,
	})
	if errors.Is(err, store.ErrConflict) {
		// Another completion won the transaction. Its session is the stored
		// result; this request's freshly minted upstream token is unused.
		s.releaseUpstreamToken(result.AccessToken, flow.DeviceID)
		if completed, loadErr := s.store.GetQuickFlow(r.Context(), flow.ID); loadErr == nil {
			s.resumeQuickFlow(w, r, completed)
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not complete Quick Connect.", 0, "")
		return
	}
	if err != nil {
		s.releaseUpstreamToken(result.AccessToken, flow.DeviceID)
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not complete Quick Connect.", 0, "")
		return
	}
	// A Quick Connect completion replaces any other signed-in session, just
	// like a password login.
	s.adoptQuickSession(r, sessionID)
	s.setSessionCookie(w, raw, s.now().UTC().Add(store.SessionAbsoluteTTL))
	s.clearQCCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

// resumeQuickFlow returns the session stored by an earlier completion. It is
// usable only while the flow is unexpired and the app session still exists.
func (s *Server) resumeQuickFlow(w http.ResponseWriter, r *http.Request, flow *store.QuickFlow) {
	if flow == nil || flow.CompletedSessionID == "" || flow.CompletedSessionRaw == "" {
		s.clearQCCookie(w)
		writeAPIError(w, http.StatusGone, "expired", "Quick Connect expired.", 0, "")
		return
	}
	if _, err := s.store.GetSessionByID(r.Context(), flow.CompletedSessionID); err != nil {
		s.clearQCCookie(w)
		writeAPIError(w, http.StatusGone, "expired", "Quick Connect expired.", 0, "")
		return
	}
	s.adoptQuickSession(r, flow.CompletedSessionID)
	s.setSessionCookie(w, flow.CompletedSessionRaw, s.now().UTC().Add(store.SessionAbsoluteTTL))
	s.clearQCCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

// adoptQuickSession deletes the browser's previous session when it belongs to
// a different app session, so an account switch cannot leave the old session
// usable. The Quick Connect session itself is never deleted.
func (s *Server) adoptQuickSession(r *http.Request, sessionID string) {
	old, err := s.optionalSession(r)
	if err != nil || old == nil || old.Session.ID == sessionID {
		return
	}
	if err := s.deleteAppSession(r.Context(), old.Session.ID); err != nil && s.logger != nil {
		s.logger.Warn("previous app session invalidation failed")
	}
}

const (
	quickFlowPurgeTimeout  = 2 * time.Second
	upstreamCleanupTimeout = 2 * time.Second
)

func (s *Server) purgeQuickFlows(ctx context.Context) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), quickFlowPurgeTimeout)
	defer cancel()
	_, _ = s.store.PurgeQuickFlows(cleanup, s.now().UTC())
}

// releaseUpstreamToken best-effort logs out a Jellyfin token that could not be
// stored in an app session, so a failed login or completion does not leave an
// orphan token behind.
func (s *Server) releaseUpstreamToken(token, deviceID string) {
	cleanup, cancel := context.WithTimeout(context.Background(), upstreamCleanupTimeout)
	defer cancel()
	if err := s.jellyfin.Logout(cleanup, token, deviceID); err != nil && s.logger != nil {
		s.logger.Debug("upstream token cleanup failed")
	}
}

func (s *Server) flowLock(id string) *quickFlowLock {
	s.qcMu.Lock()
	defer s.qcMu.Unlock()
	lock := s.qcLocks[id]
	if lock == nil {
		lock = &quickFlowLock{}
		s.qcLocks[id] = lock
	}
	lock.refs++
	return lock
}

// lockQuickFlow serializes completion for one flow and returns a release that
// drops the map entry once no goroutine holds or waits for it. Unknown flow
// IDs no longer leave a permanent mutex behind.
func (s *Server) lockQuickFlow(id string) func() {
	lock := s.flowLock(id)
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.qcMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.qcLocks, id)
		}
		s.qcMu.Unlock()
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	// Delete only this browser session; deleting it also releases its own
	// upstream device. History, feedback, resume, and play
	// sessions belong to the Jellyfin account, not to the device that signed
	// out; erasing them would wipe recommendations another device still sees.
	if err := s.deleteAppSession(r.Context(), auth.Session.ID); err != nil {
		// Keep the cookie so the client can retry: the session row is still
		// usable, even though the upstream token was revoked best-effort.
		s.logger.Warn("app session invalidation failed")
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not sign out.", 0, "")
		return
	}
	s.clearSessionCookie(w)
	s.clearQCCookie(w)
	writeNoContent(w)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func ptr(value string) *string           { return &value }
func ptrTime(value time.Time) *time.Time { return &value }

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}
