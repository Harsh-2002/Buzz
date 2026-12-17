package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/fixture"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	oidcauth "github.com/Harsh-2002/Buzz/backend/internal/oidc"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	sessionCookie         = "__Host-music_session"
	qcCookie              = "__Host-music_qc"
	maxBodyBytes          = 16 << 10
	maxDirectStreams      = 4
	maxProgressiveStreams = 4
	maxForwardedHops      = 16
)

type Options struct {
	Store          *store.Store
	Jellyfin       *jellyfin.Client
	Projections    *catalog.Manager
	Downloads      *download.Manager
	Recs           *recs.Manager
	Fixtures       *fixture.Fixture
	PublicOrigin   string
	JellyfinWebURL string
	TrustedProxies []netip.Prefix
	Logger         *slog.Logger
	Now            func() time.Time

	// Whether a station is mounted for signed-in Party members.
	PartyRadioEnabled bool
}

type Server struct {
	store          *store.Store
	jellyfin       *jellyfin.Client
	oidc           *oidcauth.Service
	projections    *catalog.Manager
	downloads      *download.Manager
	recs           *recs.Manager
	fixtures       *fixture.Fixture
	origin         string
	jellyfinWebURL string
	trustedProxies []netip.Prefix
	logger         *slog.Logger
	now            func() time.Time
	handler        http.Handler

	directSem      chan struct{}
	progressiveSem chan struct{}
	streamMu       sync.Mutex
	streamNext     uint64
	streamCancels  map[string]map[uint64]activeStream
	rateMu         sync.Mutex
	rates          map[string]rateState
	downloadAuth   downloadAuthCache
	qcMu           sync.Mutex
	qcLocks        map[string]*quickFlowLock
	parties        partyRooms
	playlists      playlistState
	devices        deviceHub
}

type activeStream struct {
	appSessionID string
	cancel       context.CancelFunc
}

// quickFlowLock serializes completion for one Quick Connect flow. refs tracks
// holders and waiters so the map entry is removed as soon as it is unused.
type quickFlowLock struct {
	mu   sync.Mutex
	refs int
}

type rateState struct {
	Count int
	Reset time.Time
}

type sessionAuth struct {
	Session   *store.Session
	RawToken  string
	CSRFToken string
	AppUserID string
}

func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("api: store is required")
	}
	if opts.Jellyfin == nil {
		return nil, errors.New("api: Jellyfin client is required")
	}
	if opts.Projections == nil {
		return nil, errors.New("api: projection manager is required")
	}
	if opts.Downloads == nil {
		return nil, errors.New("api: download manager is required")
	}
	if strings.TrimSpace(opts.PublicOrigin) == "" {
		return nil, errors.New("api: public origin is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	trustedProxies := make([]netip.Prefix, 0, len(opts.TrustedProxies))
	for _, prefix := range opts.TrustedProxies {
		if !prefix.IsValid() {
			return nil, errors.New("api: trusted proxy prefix is invalid")
		}
		trustedProxies = append(trustedProxies, prefix.Masked())
	}
	s := &Server{
		store:          opts.Store,
		jellyfin:       opts.Jellyfin,
		oidc:           oidcauth.NewService(),
		projections:    opts.Projections,
		downloads:      opts.Downloads,
		recs:           opts.Recs,
		fixtures:       opts.Fixtures,
		origin:         strings.TrimRight(opts.PublicOrigin, "/"),
		jellyfinWebURL: opts.JellyfinWebURL,
		trustedProxies: trustedProxies,
		logger:         opts.Logger,
		now:            opts.Now,
		directSem:      make(chan struct{}, maxDirectStreams),
		progressiveSem: make(chan struct{}, maxProgressiveStreams),
		streamCancels:  make(map[string]map[uint64]activeStream),
		rates:          make(map[string]rateState),
		qcLocks:        make(map[string]*quickFlowLock),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/auth/state", s.authState)
	mux.HandleFunc("POST /api/v1/auth/password", s.passwordLogin)
	mux.HandleFunc("POST /api/v1/auth/quick-connect/start", s.quickConnectStart)
	mux.HandleFunc("GET /api/v1/auth/quick-connect/{flowID}", s.quickConnectStatus)
	mux.HandleFunc("POST /api/v1/auth/quick-connect/{flowID}/complete", s.quickConnectComplete)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("GET /api/v1/auth/oidc/start", s.oidcStart)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.oidcCallback)
	mux.HandleFunc("GET /api/v1/auth/oidc/link", s.oidcLinkStatus)
	mux.HandleFunc("POST /api/v1/auth/oidc/link/start", s.oidcLinkStart)
	mux.HandleFunc("DELETE /api/v1/auth/oidc/link", s.oidcUnlink)
	mux.HandleFunc("GET /api/v1/auth/oidc/settings", s.oidcSettings)
	mux.HandleFunc("PUT /api/v1/auth/oidc/settings", s.oidcSettingsUpdate)

	mux.HandleFunc("GET /api/v1/preferences/appearance", s.getAppearance)
	mux.HandleFunc("PUT /api/v1/preferences/appearance", s.announce("appearance", nil, s.putAppearance))
	mux.HandleFunc("GET /api/v1/preferences/profile", s.getProfile)
	mux.HandleFunc("PUT /api/v1/preferences/profile", s.announce("profile", nil, s.putProfile))
	mux.HandleFunc("GET /api/v1/preferences/library", s.getLibraryPreferences)
	mux.HandleFunc("PUT /api/v1/preferences/library", s.announce("library", nil, s.putLibraryPreferences))
	mux.HandleFunc("POST /api/v1/library/refresh", s.refreshLibrary)

	mux.HandleFunc("GET /api/v1/library", s.library)
	mux.HandleFunc("GET /api/v1/albums", s.albums)
	mux.HandleFunc("GET /api/v1/albums/{albumID}", s.album)
	mux.HandleFunc("GET /api/v1/artists", s.artists)
	mux.HandleFunc("GET /api/v1/artists/{artistID}", s.artist)
	mux.HandleFunc("GET /api/v1/genres", s.genres)
	mux.HandleFunc("GET /api/v1/genres/{genreID}", s.genre)
	mux.HandleFunc("GET /api/v1/tracks", s.tracks)
	mux.HandleFunc("GET /api/v1/tracks/{trackID}", s.track)
	mux.HandleFunc("GET /api/v1/search", s.search)
	mux.HandleFunc("GET /api/v1/art/{itemID}", s.art)

	mux.HandleFunc("PUT /api/v1/tracks/{trackID}/favorite", s.announce("favorite-track", favoriteTrackFields, s.trackFavorite))
	mux.HandleFunc("DELETE /api/v1/tracks/{trackID}/favorite", s.announce("favorite-track", favoriteTrackFields, s.trackFavorite))
	mux.HandleFunc("PUT /api/v1/albums/{albumID}/favorite", s.announce("favorite-album", favoriteAlbumFields, s.albumFavorite))
	mux.HandleFunc("DELETE /api/v1/albums/{albumID}/favorite", s.announce("favorite-album", favoriteAlbumFields, s.albumFavorite))

	mux.HandleFunc("GET /api/v1/playlists", s.playlistsList)
	mux.HandleFunc("POST /api/v1/playlists", s.announce("playlists", nil, s.playlistCreate))
	mux.HandleFunc("GET /api/v1/playlists/{playlistID}", s.playlistDetail)
	mux.HandleFunc("PUT /api/v1/playlists/{playlistID}", s.announce("playlists", nil, s.playlistUpdate))
	mux.HandleFunc("DELETE /api/v1/playlists/{playlistID}", s.announce("playlists", nil, s.playlistDelete))
	mux.HandleFunc("POST /api/v1/playlists/{playlistID}/tracks", s.announce("playlists", nil, s.playlistAddTracks))
	mux.HandleFunc("DELETE /api/v1/playlists/{playlistID}/tracks/{entryID}", s.announce("playlists", nil, s.playlistRemoveTrack))
	mux.HandleFunc("PUT /api/v1/playlists/{playlistID}/tracks/{entryID}/position", s.announce("playlists", nil, s.playlistMoveTrack))
	mux.HandleFunc("GET /api/v1/playlists/{playlistID}/suggestions", s.playlistSuggestions)

	mux.HandleFunc("POST /api/v1/playback/start", s.playbackStart)
	mux.HandleFunc("GET /api/v1/tracks/{trackID}/stream", s.stream)
	mux.HandleFunc("POST /api/v1/playback/progress", s.playbackProgress)
	mux.HandleFunc("POST /api/v1/playback/stop", s.playbackStop)
	s.registerPartyRoutes(mux)
	s.registerDeviceRoutes(mux)

	mux.HandleFunc("GET /api/v1/downloads/tracks/{trackID}", s.downloadTrack)
	mux.HandleFunc("GET /api/v1/downloads/albums/{albumID}", s.downloadAlbum)
	mux.HandleFunc("GET /api/v1/downloads/renditions/{renditionID}/file", s.downloadFile)

	mux.HandleFunc("GET /api/v1/home", s.home)
	mux.HandleFunc("GET /api/v1/recommendations/similar", s.similar)
	mux.HandleFunc("GET /api/v1/recommendations/next", s.next)
	mux.HandleFunc("POST /api/v1/recommendations/feedback", s.feedback)
	mux.HandleFunc("POST /api/v1/history/events", s.historyEvents)

	// An expired session's row is the only copy of its upstream token; release
	// that sign-in's Jellyfin device when the row is found expired.
	s.store.SetSessionReleaser(s.releaseUpstreamToken)
	s.parties.clock = s.now
	s.parties.radioEnabled = opts.PartyRadioEnabled
	s.parties.store = opts.Store
	s.parties.logger = s.logger
	s.parties.persistEnabled = true
	// Restore persisted Party rooms before the handler can serve, so a
	// restart is invisible to a running party and no party route ever
	// races the load. The writer then keeps rooms persisted on change.
	s.restorePartyRooms()
	s.parties.startPartyPersistWriter()
	s.devices.accounts = make(map[string]*deviceAccount)
	s.startGuestJanitor()
	s.startDeviceJanitor()
	s.handler = s.middleware(mux)
	return s, nil
}

func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) catalogUser(auth *sessionAuth) catalog.User {
	return catalog.User{
		ID:       auth.Session.UserID,
		ServerID: auth.Session.ServerID,
		Name:     auth.Session.UserName,
		Token:    auth.Session.Token,
		DeviceID: auth.Session.DeviceID,
	}
}

func (s *Server) appUserID(upstreamID string) string {
	if s.fixtures != nil {
		if user := s.fixtures.UserByUpstreamID(upstreamID); user != nil {
			return user.AppID
		}
	}
	return catalog.UserID(upstreamID)
}

// clientAddr returns the client address this process is allowed to believe.
// It starts from the TCP peer. X-Forwarded-For is used only when that peer is
// one of the explicitly configured trusted proxies. The chain is walked from
// right to left so only trusted proxy hops are skipped; the first untrusted
// address is the client. A malformed chain fails closed.
func (s *Server) clientAddr(r *http.Request) (netip.Addr, bool) {
	peer, ok := parsePeerAddr(r.RemoteAddr)
	if !ok || peer.Zone() != "" {
		return netip.Addr{}, false
	}
	peer = peer.Unmap()
	if !s.trustsProxy(peer) {
		return peer, true
	}
	header := strings.TrimSpace(strings.Join(r.Header.Values("X-Forwarded-For"), ","))
	if header == "" {
		return peer, true
	}
	hops, ok := parseForwardedChain(header)
	if !ok {
		return netip.Addr{}, false
	}
	current := peer
	for index := len(hops) - 1; index >= 0; index-- {
		if !s.trustsProxy(current) {
			break
		}
		current = hops[index]
	}
	return current, true
}

func (s *Server) trustsProxy(addr netip.Addr) bool {
	for _, prefix := range s.trustedProxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// clientKey is the rate-limit identity of the caller. An IPv4 address is its
// own key. An IPv6 address is reduced to its /64: one subscriber normally
// owns a whole /64, so keying on the full address would hand an attacker 2^64
// buckets. The key is used for every per-client limiter (sign-in, Quick
// Connect, guest join and events).
func (s *Server) clientKey(r *http.Request) string {
	if addr, ok := s.clientAddr(r); ok {
		return limiterKey(addr)
	}
	return "unknown"
}

func limiterKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func (s *Server) clientIsLocal(r *http.Request) bool {
	addr, ok := s.clientAddr(r)
	return ok && (addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast())
}

func parsePeerAddr(raw string) (netip.Addr, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Addr{}, false
	}
	if addrPort, err := netip.ParseAddrPort(raw); err == nil {
		return addrPort.Addr(), true
	}
	addr, err := netip.ParseAddr(strings.Trim(raw, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr, true
}

func parseForwardedChain(raw string) ([]netip.Addr, bool) {
	parts := strings.Split(raw, ",")
	if len(parts) == 0 || len(parts) > maxForwardedHops {
		return nil, false
	}
	hops := make([]netip.Addr, 0, len(parts))
	for _, part := range parts {
		addr, err := netip.ParseAddr(strings.TrimSpace(part))
		if err != nil {
			return nil, false
		}
		addr = addr.Unmap()
		if !validForwardedAddr(addr) {
			return nil, false
		}
		hops = append(hops, addr)
	}
	return hops, true
}

func validForwardedAddr(addr netip.Addr) bool {
	return addr.IsValid() && addr.Zone() == "" && !addr.IsUnspecified() && !addr.IsMulticast()
}

// maxRateEntries bounds the limiter map. When a new key would exceed it, the
// buckets that expire soonest are evicted first (after dropping every expired
// one), so a flood of distinct sources cannot grow memory and the long-lived
// buckets that matter most (hour windows) are the last to go.
const maxRateEntries = 4096

// rateLimit charges one request to the bucket and reports whether it fits.
func (s *Server) rateLimit(key string, limit int, window time.Duration) bool {
	now := s.now()
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	state, found := s.rates[key]
	if !found || state.Reset.IsZero() || now.After(state.Reset) {
		if !found && len(s.rates) >= maxRateEntries {
			s.evictRatesLocked(now)
		}
		s.rates[key] = rateState{Count: 1, Reset: now.Add(window)}
		return true
	}
	if state.Count >= limit {
		return false
	}
	state.Count++
	s.rates[key] = state
	return true
}

// rateExceeded reports whether the bucket is already full, without charging
// it. It lets a caller refuse a source that has used its failure budget while
// charging only the attempts that fail.
func (s *Server) rateExceeded(key string, limit int) bool {
	now := s.now()
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	state, found := s.rates[key]
	return found && !state.Reset.IsZero() && !now.After(state.Reset) && state.Count >= limit
}

// evictRatesLocked makes room for a new key. It drops expired buckets and, if
// the map is still near the cap, a further quarter of it, soonest-to-expire
// first, so the work is amortised over many insertions.
func (s *Server) evictRatesLocked(now time.Time) {
	for key, state := range s.rates {
		if now.After(state.Reset) {
			delete(s.rates, key)
		}
	}
	if len(s.rates) < maxRateEntries {
		return
	}
	type expiring struct {
		key   string
		reset time.Time
	}
	all := make([]expiring, 0, len(s.rates))
	for key, state := range s.rates {
		all = append(all, expiring{key, state.Reset})
	}
	slices.SortFunc(all, func(a, b expiring) int { return a.reset.Compare(b.reset) })
	for _, victim := range all[:len(all)-maxRateEntries*3/4] {
		delete(s.rates, victim.key)
	}
}

func (s *Server) getSessionAuth(w http.ResponseWriter, r *http.Request) (*sessionAuth, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to continue.", 0, "")
		return nil, false
	}
	session, err := s.store.GetSession(r.Context(), cookie.Value)
	if err != nil {
		s.clearSessionCookie(w)
		if errors.Is(err, store.ErrSessionExpired) || errors.Is(err, store.ErrNotFound) {
			writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to continue.", 0, "")
			return nil, false
		}
		writeAPIError(w, http.StatusUnauthorized, "session_revoked", "Sign in again.", 0, "")
		return nil, false
	}
	return &sessionAuth{
		Session:   session,
		RawToken:  cookie.Value,
		CSRFToken: s.store.CSRF(cookie.Value),
		AppUserID: s.appUserID(session.UserID),
	}, true
}

func (s *Server) requireOrigin(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	if strings.TrimSpace(r.Header.Get("Origin")) != s.origin {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Request origin is not allowed.", 0, "")
		return false
	}
	return true
}

func (s *Server) requireCSRF(w http.ResponseWriter, r *http.Request, auth *sessionAuth) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	if auth == nil || !s.store.VerifyCSRF(auth.RawToken, r.Header.Get("X-CSRF-Token")) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Missing or invalid CSRF token.", 0, "")
		return false
	}
	return true
}

func (s *Server) requireMutation(w http.ResponseWriter, r *http.Request) (*sessionAuth, bool) {
	if !s.requireOrigin(w, r) {
		return nil, false
	}
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return nil, false
	}
	if !s.requireCSRF(w, r, auth) {
		return nil, false
	}
	return auth, true
}

func (s *Server) sessionRevoked(w http.ResponseWriter, auth *sessionAuth) {
	if auth != nil {
		// A rejected token belongs to this one session. Revoke only it; the
		// account's shared catalog stays for its other sessions, and is purged
		// only once no session remains.
		if err := s.deleteAppSession(context.Background(), auth.Session.ID); err != nil && s.logger != nil {
			s.logger.Warn("app session invalidation failed")
		}
		if !s.accountHasLiveSession(auth.Session.ServerID, auth.Session.UserID) {
			s.projections.Invalidate(auth.Session.UserID)
		}
	}
	s.clearSessionCookie(w)
	writeAPIError(w, http.StatusUnauthorized, "session_revoked", "Sign in again.", 0, "")
}

const sessionDeleteTimeout = 3 * time.Second

// deleteAppSession invalidates one local session. It uses an independent,
// bounded context with one retry so a canceled or timed-out request cannot
// report a successful logout while the session row stays usable.
func (s *Server) deleteAppSession(ctx context.Context, id string) error {
	// Release the session's own upstream device first, best effort: the row
	// holds the only copy of its token, and each sign-in owns a Jellyfin device
	// that would otherwise stay registered after the session is gone.
	if session, lookupErr := s.store.GetSessionByID(ctx, id); lookupErr == nil {
		s.releaseUpstreamToken(session.Token, session.DeviceID)
	}
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionDeleteTimeout)
		err = s.store.DeleteSession(cleanup, id)
		cancel()
		if err == nil {
			break
		}
	}
	s.cancelAppStreams(id)
	s.parties.removeSession(id)
	s.devicesForgetSession(id)
	s.downloadAuth.forget(id)
	return err
}

func (s *Server) registerStream(playID, appSessionID string, cancel context.CancelFunc) uint64 {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	s.streamNext++
	if s.streamNext == 0 {
		s.streamNext = 1
	}
	id := s.streamNext
	if s.streamCancels == nil {
		s.streamCancels = make(map[string]map[uint64]activeStream)
	}
	if s.streamCancels[playID] == nil {
		s.streamCancels[playID] = make(map[uint64]activeStream)
	}
	s.streamCancels[playID][id] = activeStream{appSessionID: appSessionID, cancel: cancel}
	return id
}

func (s *Server) unregisterStream(playID string, id uint64) {
	s.streamMu.Lock()
	defer s.streamMu.Unlock()
	if streams := s.streamCancels[playID]; streams != nil {
		delete(streams, id)
		if len(streams) == 0 {
			delete(s.streamCancels, playID)
		}
	}
}

func (s *Server) cancelPlayStreams(playID string) {
	s.streamMu.Lock()
	streams := s.streamCancels[playID]
	delete(s.streamCancels, playID)
	s.streamMu.Unlock()
	for _, stream := range streams {
		stream.cancel()
	}
}

func (s *Server) cancelAppStreams(appSessionID string) {
	var cancels []context.CancelFunc
	s.streamMu.Lock()
	for playID, streams := range s.streamCancels {
		for id, stream := range streams {
			if stream.appSessionID != appSessionID {
				continue
			}
			cancels = append(cancels, stream.cancel)
			delete(streams, id)
		}
		if len(streams) == 0 {
			delete(s.streamCancels, playID)
		}
	}
	s.streamMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// handleBestEffortUpstream handles reports that must not fail normal playback
// when the upstream is merely unavailable. An unauthorized response is
// different: the stored Jellyfin token is dead, so the app session is revoked
// and the client receives one session_revoked response instead of a success.
func (s *Server) handleBestEffortUpstream(w http.ResponseWriter, auth *sessionAuth, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, jellyfin.ErrUnauthorized) {
		s.sessionRevoked(w, auth)
		return true
	}
	s.logger.Debug("upstream playback report failed")
	return false
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearQCCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: qcCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, raw string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: raw, Path: "/", Expires: expires,
		MaxAge: int(time.Until(expires).Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) setQCCookie(w http.ResponseWriter, raw string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: qcCookie, Value: raw, Path: "/", Expires: expires,
		MaxAge: int(time.Until(expires).Seconds()), HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) handleUpstreamError(w http.ResponseWriter, auth *sessionAuth, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, jellyfin.ErrUnauthorized):
		s.sessionRevoked(w, auth)
	case errors.Is(err, jellyfin.ErrForbidden):
		writeAPIError(w, http.StatusForbidden, "item_forbidden", "Not available to this account.", 0, "")
	case errors.Is(err, jellyfin.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
	case errors.Is(err, jellyfin.ErrConflict):
		writeAPIError(w, http.StatusConflict, "conflict", "The request conflicted with current state.", 0, "")
	case errors.Is(err, jellyfin.ErrRateLimited):
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Try again in a moment.", 2, "")
	case errors.Is(err, jellyfin.ErrTimeout):
		writeAPIError(w, http.StatusGatewayTimeout, "server_timeout", "The music server timed out.", 0, "")
	case errors.Is(err, jellyfin.ErrServerStarting):
		writeAPIError(w, http.StatusServiceUnavailable, "server_starting", "The music server is starting.", 2, "")
	case errors.Is(err, jellyfin.ErrUnreachable):
		writeAPIError(w, http.StatusBadGateway, "server_unreachable", "Can’t reach your server.", 0, "")
	default:
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned an unusable response.", 0, "")
	}
	return true
}

func (s *Server) handleCatalogError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, catalog.ErrNoMusicLibrary):
		writeJSON(w, http.StatusOK, map[string]any{
			"library": nil, "projection": nil, "reason": "no_music_library",
		})
	case errors.Is(err, catalog.ErrLibraryNotVisible):
		writeAPIError(w, http.StatusForbidden, "forbidden", "The selected library is not available.", 0, "")
	case errors.Is(err, catalog.ErrBuilding):
		writeAPIError(w, http.StatusServiceUnavailable, "projection_building", "Preparing your music…", 1, "")
	default:
		return s.handleUpstreamError(w, nil, err)
	}
	return true
}

func (s *Server) getProjection(w http.ResponseWriter, r *http.Request, auth *sessionAuth) (*catalog.Projection, string, bool) {
	projection, state, err := s.projections.GetCached(s.catalogUser(auth))
	if err != nil {
		s.handleCatalogError(w, err)
		return nil, "", false
	}
	return projection, state, true
}

// getFreshProjection is the stale-visibility gate for mutations and media
// starts. Cached browsing is allowed to be stale, but an operation that can
// change upstream state or start playback/download first rechecks the live
// account policy and library visibility against Jellyfin.
func (s *Server) getFreshProjection(w http.ResponseWriter, r *http.Request, auth *sessionAuth) (*catalog.Projection, string, bool) {
	return s.freshProjection(w, r, auth, true)
}

// getLibraryProjection rechecks library visibility only. Download routes use
// it after their own live download-policy check, avoiding a second /Users/Me
// call on every manifest poll.
func (s *Server) getLibraryProjection(w http.ResponseWriter, r *http.Request, auth *sessionAuth) (*catalog.Projection, string, bool) {
	return s.freshProjection(w, r, auth, false)
}

func (s *Server) freshProjection(w http.ResponseWriter, r *http.Request, auth *sessionAuth, checkPolicy bool) (*catalog.Projection, string, bool) {
	projection, state, err := s.projections.GetCached(s.catalogUser(auth))
	if err != nil {
		// A mutation cannot report "no library" as a successful read.
		if errors.Is(err, catalog.ErrNoMusicLibrary) {
			err = catalog.ErrLibraryNotVisible
		}
		s.handleCatalogError(w, err)
		return nil, "", false
	}
	var authErr error
	if checkPolicy {
		authErr = s.projections.Authorize(r.Context(), s.catalogUser(auth), projection.Library.SourceID)
	} else {
		authErr = s.projections.AuthorizeLibrary(r.Context(), s.catalogUser(auth), projection.Library.SourceID)
	}
	if authErr != nil {
		s.handleCatalogError(w, authErr)
		return nil, "", false
	}
	return projection, state, true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeNoContent(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusNoContent)
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string  `json:"code"`
	Message   string  `json:"message"`
	Retryable bool    `json:"retryable"`
	Field     *string `json:"field,omitempty"`
}

func writeAPIError(w http.ResponseWriter, status int, code, message string, retryAfterSeconds int, field string) {
	if retryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	}
	body := errorBody{Code: code, Message: message, Retryable: status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout}
	if field != "" {
		body.Field = &field
	}
	writeJSON(w, status, errorEnvelope{Error: body})
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	reader := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(reader).Decode(dst); err != nil {
		writeJSONReadError(w, err)
		return false
	}
	return true
}

func writeJSONReadError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.", 0, "")
	} else {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "")
	}
}

type listParams struct {
	Offset int
	Limit  int
}

func parseListParams(r *http.Request) (listParams, bool) {
	offset, err := intQuery(r, "offset", 0)
	if err != nil || offset < 0 || offset > 10000 {
		return listParams{}, false
	}
	limit, err := intQuery(r, "limit", 60)
	if err != nil || limit < 1 {
		return listParams{}, false
	}
	if limit > 100 {
		limit = 100
	}
	return listParams{Offset: offset, Limit: limit}, true
}

func intQuery(r *http.Request, key string, def int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def, nil
	}
	return strconv.Atoi(raw)
}

func boolQuery(r *http.Request, key string) bool {
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get(key)), "true")
}

// strictBoolQuery reads an optional boolean parameter. Absent or empty is
// false; "true" and "false" (any case) are accepted; anything else is invalid.
func strictBoolQuery(r *http.Request, key string) (value, ok bool) {
	values := r.URL.Query()[key]
	if len(values) > 1 {
		return false, false
	}
	if len(values) == 0 {
		return false, true
	}
	switch strings.ToLower(strings.TrimSpace(values[0])) {
	case "", "false":
		return false, true
	case "true":
		return true, true
	}
	return false, false
}

func stringQuery(r *http.Request, key string) string {
	return strings.TrimSpace(r.URL.Query().Get(key))
}

func pageSlice[T any](items []T, params listParams) ([]T, int, bool) {
	total := len(items)
	if params.Offset >= total {
		return []T{}, total, false
	}
	page := items[params.Offset:]
	if len(page) > params.Limit {
		page = page[:params.Limit]
	}
	return page, total, params.Offset+len(page) < total
}
