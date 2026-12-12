package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin/fake"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// internalSeedPath mirrors the external test helper without importing app
// (which imports this package).
func internalSeedPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, "fixtures", "seed", "library.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Skip("shared fixture seed is not present")
		}
		dir = parent
	}
}

type internalPartyFixture struct {
	server  *Server
	store   *store.Store
	handler *fake.Handler
	baseURL string
}

func newInternalPartyFixture(t *testing.T) *internalPartyFixture {
	t.Helper()
	seed, err := fake.LoadSeed(internalSeedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := fake.NewHandler(seed)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	jf, err := jellyfin.New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	projections := catalog.NewManager(jf, nil, time.Minute)
	t.Cleanup(projections.Close)
	server := &Server{
		store: st, jellyfin: jf, projections: projections,
		origin:    "https://music.test",
		now:       time.Now,
		directSem: make(chan struct{}, maxDirectStreams),
		rates:     make(map[string]rateState),
		qcLocks:   make(map[string]*quickFlowLock),
		logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return &internalPartyFixture{server: server, store: st, handler: handler, baseURL: upstream.URL}
}

// login creates a real app session backed by a valid fake upstream token.
func (f *internalPartyFixture) login(t *testing.T, username, password, device string) (*sessionAuth, *store.Session) {
	t.Helper()
	ctx := context.Background()
	result, err := f.server.jellyfin.AuthenticateByName(ctx, username, password, device)
	if err != nil {
		t.Fatal(err)
	}
	raw, id, err := f.store.CreateSession(ctx, store.SessionInput{
		UserID: result.User.ID, UserName: result.User.Name, ServerID: result.ServerID,
		ServerName: "Jellyfin", ServerVersion: "12.4.0", DeviceID: device, Token: result.AccessToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := f.store.GetSessionByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return &sessionAuth{Session: session, RawToken: raw, CSRFToken: f.store.CSRF(raw),
		AppUserID: f.server.appUserID(session.UserID)}, session
}

func (f *internalPartyFixture) countMeRequests() int {
	count := 0
	for _, request := range f.handler.Requests() {
		if request.Path == "/Users/Me" {
			count++
		}
	}
	return count
}

func TestPartyStreamRecheckChecksUpstreamOnlyOnHeartbeat(t *testing.T) {
	f := newInternalPartyFixture(t)
	auth, _ := f.login(t, "Demo A", "fixture-usr-a", "internal-heartbeat")
	ctx := context.Background()

	before := f.countMeRequests()
	if status := f.server.recheckPartyStream(ctx, auth, false); status != partyCheckOK {
		t.Fatalf("local recheck = %d", status)
	}
	if got := f.countMeRequests(); got != before {
		t.Fatalf("local recheck called upstream %d times", got-before)
	}
	if status := f.server.recheckPartyStream(ctx, auth, true); status != partyCheckOK {
		t.Fatalf("heartbeat recheck = %d", status)
	}
	if got := f.countMeRequests(); got != before+1 {
		t.Fatalf("heartbeat upstream calls = %d, want 1", got-before)
	}
}

func TestPartyStreamRecheckSeparatesTransientAndRevoked(t *testing.T) {
	f := newInternalPartyFixture(t)
	auth, session := f.login(t, "Demo A", "fixture-usr-a", "internal-transient")
	ctx := context.Background()

	var meStatus atomic.Int32
	wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Users/Me" && meStatus.Load() != 0 {
			w.WriteHeader(int(meStatus.Load()))
			return
		}
		f.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(wrapped.Close)
	jf, err := jellyfin.New(wrapped.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.server.jellyfin = jf

	meStatus.Store(http.StatusInternalServerError)
	if status := f.server.recheckPartyStream(ctx, auth, true); status != partyCheckTransient {
		t.Fatalf("500 recheck = %d, want transient", status)
	}
	if _, err := f.store.GetSessionByID(ctx, session.ID); err != nil {
		t.Fatalf("transient failure removed the session: %v", err)
	}

	meStatus.Store(http.StatusUnauthorized)
	if status := f.server.recheckPartyStream(ctx, auth, true); status != partyCheckRevoked {
		t.Fatalf("401 recheck = %d, want revoked", status)
	}
	if _, err := f.store.GetSessionByID(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked session row = %v, want not found", err)
	}
}

func TestPartyTrackCheckClassification(t *testing.T) {
	visible := partyTrack{track: &catalog.Track{}}
	for _, test := range []struct {
		name  string
		err   error
		track partyTrack
		want  partyCheck
	}{
		{"visible", nil, visible, partyCheckOK},
		{"hidden", nil, partyTrack{}, partyCheckRevoked},
		{"unauthorized", jellyfin.ErrUnauthorized, partyTrack{}, partyCheckRevoked},
		{"forbidden", jellyfin.ErrForbidden, partyTrack{}, partyCheckRevoked},
		{"not found", jellyfin.ErrNotFound, partyTrack{}, partyCheckRevoked},
		{"library hidden", catalog.ErrLibraryNotVisible, partyTrack{}, partyCheckRevoked},
		{"timeout", jellyfin.ErrTimeout, partyTrack{}, partyCheckTransient},
		{"unreachable", jellyfin.ErrUnreachable, partyTrack{}, partyCheckTransient},
		{"bad response", jellyfin.ErrBadResponse, partyTrack{}, partyCheckTransient},
	} {
		if got := partyTrackCheck(test.err, test.track); got != test.want {
			t.Fatalf("%s: %d, want %d", test.name, got, test.want)
		}
	}
}

func TestPartyHostRevocationEndsIdleRoom(t *testing.T) {
	f := newInternalPartyFixture(t)
	auth, session := f.login(t, "Demo A", "fixture-usr-a", "internal-host-check")
	ctx := context.Background()
	now := f.server.now()
	room, _ := f.server.parties.create(session.ID, session.UserID, session.UserName, now, partyRoomTTL)
	room.members[0].userID = session.UserID

	// A live host is checked once per interval, not once per call.
	before := f.countMeRequests()
	f.server.recheckPartyHost(ctx, room.id)
	f.server.recheckPartyHost(ctx, room.id)
	if got := f.countMeRequests(); got != before+1 {
		t.Fatalf("host checks = %d, want 1", got-before)
	}
	if f.server.parties.rooms[room.id] == nil {
		t.Fatal("live host ended the room")
	}

	if err := f.server.jellyfin.Logout(ctx, auth.Session.Token, auth.Session.DeviceID); err != nil {
		t.Fatal(err)
	}
	// Allow the bounded interval to elapse.
	f.server.parties.mu.Lock()
	room.hostCheckedAt = time.Time{}
	f.server.parties.mu.Unlock()
	f.server.recheckPartyHost(ctx, room.id)
	f.server.parties.mu.Lock()
	_, alive := f.server.parties.rooms[room.id]
	f.server.parties.mu.Unlock()
	if alive {
		t.Fatal("revoked host left the room alive")
	}
}

func TestDeleteAppSessionUsesIndependentContext(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, id, err := st.CreateSession(ctx, store.SessionInput{
		UserID: "user", UserName: "User", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12", DeviceID: "device", Token: "token",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{store: st}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := server.deleteAppSession(canceled, id); err != nil {
		t.Fatalf("delete with canceled request context = %v", err)
	}
	if _, err := st.GetSessionByID(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session survived deletion: %v", err)
	}

	// Closing the store makes the delete fail; the helper must report it so
	// logout can keep the cookie instead of claiming success.
	_, id, err = st.CreateSession(ctx, store.SessionInput{
		UserID: "user", UserName: "User", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12", DeviceID: "device", Token: "token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := server.deleteAppSession(ctx, id); err == nil {
		t.Fatal("delete against a closed store returned nil")
	}
}

func TestQuickFlowLockIsReleased(t *testing.T) {
	server := &Server{qcLocks: make(map[string]*quickFlowLock)}
	release := server.lockQuickFlow("qc_unknown")
	if len(server.qcLocks) != 1 {
		t.Fatalf("locks while held = %d", len(server.qcLocks))
	}
	release()
	if len(server.qcLocks) != 0 {
		t.Fatalf("locks after release = %d", len(server.qcLocks))
	}
	// A concurrent waiter keeps the entry alive until both holders leave.
	first := server.lockQuickFlow("qc_wait")
	acquired := make(chan func(), 1)
	go func() { acquired <- server.lockQuickFlow("qc_wait") }()
	first()
	var second func()
	select {
	case second = <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not acquire the flow lock")
	}
	if len(server.qcLocks) != 1 {
		t.Fatalf("waiter lost its lock: %d", len(server.qcLocks))
	}
	second()
	if len(server.qcLocks) != 0 {
		t.Fatalf("waiter release left %d locks", len(server.qcLocks))
	}
}

func TestQuickConnectUnknownFlowLeavesNoLock(t *testing.T) {
	f := newInternalPartyFixture(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/quick-connect/qc_missing/complete", nil)
	request.SetPathValue("flowID", "qc_missing")
	request.AddCookie(&http.Cookie{Name: qcCookie, Value: "cookie"})
	request.Header.Set("Origin", f.server.origin)
	recorder := httptest.NewRecorder()
	f.server.quickConnectComplete(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown flow = %d", recorder.Code)
	}
	f.server.qcMu.Lock()
	locks := len(f.server.qcLocks)
	f.server.qcMu.Unlock()
	if locks != 0 {
		t.Fatalf("unknown flow left %d locks", locks)
	}
}

func TestCompletedQuickConnectRespectsExpiryAndDeletedSession(t *testing.T) {
	f := newInternalPartyFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	qc := "flow-cookie"

	raw, sessionID, err := f.store.CreateSession(ctx, store.SessionInput{
		UserID: "user", UserName: "User", ServerID: "srv", ServerName: "Jellyfin",
		ServerVersion: "12", DeviceID: "device", Token: "token",
	})
	if err != nil {
		t.Fatal(err)
	}

	complete := func(flowID, cookie string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/quick-connect/"+flowID+"/complete", nil)
		request.SetPathValue("flowID", flowID)
		request.AddCookie(&http.Cookie{Name: qcCookie, Value: cookie})
		request.Header.Set("Origin", f.server.origin)
		recorder := httptest.NewRecorder()
		f.server.quickConnectComplete(recorder, request)
		return recorder
	}
	sessionCookieValue := func(recorder *httptest.ResponseRecorder) string {
		for _, cookie := range recorder.Result().Cookies() {
			if cookie.Name == sessionCookie && cookie.Value != "" {
				return cookie.Value
			}
		}
		return ""
	}

	// An expired completed flow is not a credential even though its stored
	// app session still exists.
	expiredID := "qc_expired"
	if err := f.store.CreateQuickFlow(ctx, store.QuickFlowInput{
		ID: expiredID, QCCookieHash: hashToken(qc), Code: "111111", DeviceID: "device",
		Secret: "secret", ExpiresAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetQuickCompleted(ctx, expiredID, sessionID, raw, now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if recorder := complete(expiredID, qc); recorder.Code != http.StatusGone || sessionCookieValue(recorder) != "" {
		t.Fatalf("expired completed flow = %d, cookie %q", recorder.Code, sessionCookieValue(recorder))
	}

	// A completed flow whose session row was deleted cannot restore it.
	deletedID := "qc_deleted_session"
	if err := f.store.CreateQuickFlow(ctx, store.QuickFlowInput{
		ID: deletedID, QCCookieHash: hashToken(qc), Code: "222222", DeviceID: "device",
		Secret: "secret2", ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetQuickCompleted(ctx, deletedID, "ses_missing", raw, now); err != nil {
		t.Fatal(err)
	}
	if recorder := complete(deletedID, qc); recorder.Code != http.StatusGone || sessionCookieValue(recorder) != "" {
		t.Fatalf("deleted completed session = %d, cookie %q", recorder.Code, sessionCookieValue(recorder))
	}

	// The positive control still restores the stored session.
	validID := "qc_valid"
	if err := f.store.CreateQuickFlow(ctx, store.QuickFlowInput{
		ID: validID, QCCookieHash: hashToken(qc), Code: "333333", DeviceID: "device",
		Secret: "secret3", ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetQuickCompleted(ctx, validID, sessionID, raw, now); err != nil {
		t.Fatal(err)
	}
	if recorder := complete(validID, qc); recorder.Code != http.StatusOK || sessionCookieValue(recorder) != raw {
		t.Fatalf("valid completed flow = %d, cookie %q", recorder.Code, sessionCookieValue(recorder))
	}
}

type chunkReader struct{ remaining int }

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	r.remaining--
	p[0] = 'x'
	return 1, nil
}

type deadlineWriter struct {
	mu       sync.Mutex
	deadline time.Time
	writes   int
}

func (w *deadlineWriter) Header() http.Header { return http.Header{} }
func (w *deadlineWriter) WriteHeader(int)     {}
func (w *deadlineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	if w.writes > 1 {
		if w.deadline.IsZero() {
			return 0, errors.New("write without a deadline")
		}
		// Model a response controller whose write deadline fired.
		return 0, os.ErrDeadlineExceeded
	}
	return len(p), nil
}

func (w *deadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.mu.Lock()
	w.deadline = deadline
	w.mu.Unlock()
	return nil
}

func TestDirectStreamArmsAWriteDeadlineAndReleasesItsSlot(t *testing.T) {
	writer := &deadlineWriter{}
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { <-slots }()
		copyDirectStream(writer, &chunkReader{remaining: 3}, make([]byte, 8))
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a stalled direct write never returned")
	}
	if len(slots) != 0 {
		t.Fatalf("direct slot was not released: %d", len(slots))
	}
	writer.mu.Lock()
	writes := writer.writes
	writer.mu.Unlock()
	if writes < 2 {
		t.Fatalf("direct copy wrote %d chunks", writes)
	}
}

type internalHTTPServer struct {
	api    *Server
	store  *store.Store
	dir    string
	server *httptest.Server
	client *http.Client
	origin string
	csrf   string
	cookie string
}

func newInternalHTTPServer(t *testing.T) *internalHTTPServer {
	t.Helper()
	dir := t.TempDir()
	seed, err := fake.LoadSeed(internalSeedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := fake.NewHandler(seed)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	jf, err := jellyfin.New(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	projections := catalog.NewManager(jf, nil, time.Minute)
	t.Cleanup(projections.Close)
	downloads, err := download.NewManager(st, jf, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(downloads.Close)
	server, err := New(Options{
		Store: st, Jellyfin: jf, Projections: projections, Downloads: downloads,
		PublicOrigin: "https://music.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return &internalHTTPServer{
		api: server, store: st, dir: dir, server: httpServer, client: httpServer.Client(), origin: "https://music.test",
	}
}

func (h *internalHTTPServer) do(method, path, csrf string, body any) (*http.Response, []byte) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			panic(err)
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, h.server.URL+path, reader)
	if err != nil {
		panic(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		request.Header.Set("Origin", h.origin)
	}
	if csrf != "" {
		request.Header.Set("X-CSRF-Token", csrf)
	}
	if h.cookie != "" {
		request.Header.Set("Cookie", sessionCookie+"="+h.cookie)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := h.client.Do(request)
	if err != nil {
		panic(err)
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		panic(err)
	}
	return response, data
}

func (h *internalHTTPServer) state() (authenticated bool, csrf string) {
	response, data := h.do(http.MethodGet, "/api/v1/auth/state", "", nil)
	if response.StatusCode != http.StatusOK {
		panic("auth state status")
	}
	var state struct {
		Authenticated bool    `json:"authenticated"`
		CSRFToken     *string `json:"csrfToken"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		panic(err)
	}
	if state.CSRFToken != nil {
		csrf = *state.CSRFToken
	}
	return state.Authenticated, csrf
}

func sessionCookieCleared(response *http.Response) bool {
	for _, setCookie := range response.Header.Values("Set-Cookie") {
		if strings.HasPrefix(setCookie, sessionCookie+"=;") {
			return true
		}
		if strings.HasPrefix(setCookie, sessionCookie+"=") && strings.Contains(setCookie, "Max-Age=0") {
			return true
		}
	}
	return false
}

func TestLogoutKeepsCookieWhenSessionDeleteFails(t *testing.T) {
	h := newInternalHTTPServer(t)
	response, data := h.do(http.MethodPost, "/api/v1/auth/password", "", map[string]string{
		"username": "Demo A", "password": "fixture-usr-a", "deviceId": "internal-http-device",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login = %d: %s", response.StatusCode, data)
	}
	for _, setCookie := range response.Header.Values("Set-Cookie") {
		for _, part := range strings.Split(setCookie, ";") {
			if name, value, ok := strings.Cut(strings.TrimSpace(part), "="); ok && name == sessionCookie {
				h.cookie = value
			}
		}
	}
	if h.cookie == "" {
		t.Fatal("login did not set the session cookie")
	}
	for attempt := 0; attempt < 300; attempt++ {
		response, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
		if response.StatusCode == http.StatusOK {
			break
		}
		if response.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("warm library = %d: %s", response.StatusCode, data)
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, csrf := h.state()

	triggerDB, err := sql.Open("sqlite", "file:"+filepath.Join(h.dir, "music.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = triggerDB.Close() })
	if _, err := triggerDB.Exec(`CREATE TRIGGER block_session_delete BEFORE DELETE ON sessions
		BEGIN SELECT RAISE(ABORT, 'blocked'); END`); err != nil {
		t.Fatal(err)
	}

	response, data = h.do(http.MethodPost, "/api/v1/auth/logout", csrf, nil)
	if response.StatusCode != http.StatusInternalServerError {
		t.Fatalf("logout with failing delete = %d: %s", response.StatusCode, data)
	}
	if sessionCookieCleared(response) {
		t.Fatal("failed logout sent a cookie-clearing header")
	}
	if authenticated, _ := h.state(); !authenticated {
		t.Fatal("failed logout invalidated the session row")
	}

	if _, err := triggerDB.Exec(`DROP TRIGGER block_session_delete`); err != nil {
		t.Fatal(err)
	}
	response, data = h.do(http.MethodPost, "/api/v1/auth/logout", csrf, nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("logout retry = %d: %s", response.StatusCode, data)
	}
	if authenticated, _ := h.state(); authenticated {
		t.Fatal("logout retry left the session authenticated")
	}
}

func (h *internalHTTPServer) login(t *testing.T) string {
	t.Helper()
	response, data := h.do(http.MethodPost, "/api/v1/auth/password", "", map[string]string{
		"username": "Demo A", "password": "fixture-usr-a", "deviceId": "internal-http-device",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login = %d: %s", response.StatusCode, data)
	}
	for _, setCookie := range response.Header.Values("Set-Cookie") {
		for _, part := range strings.Split(setCookie, ";") {
			if name, value, ok := strings.Cut(strings.TrimSpace(part), "="); ok && name == sessionCookie {
				h.cookie = value
			}
		}
	}
	if h.cookie == "" {
		t.Fatal("login did not set the session cookie")
	}
	for attempt := 0; attempt < 300; attempt++ {
		response, data = h.do(http.MethodGet, "/api/v1/library", "", nil)
		if response.StatusCode == http.StatusOK {
			break
		}
		if response.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("warm library = %d: %s", response.StatusCode, data)
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, csrf := h.state()
	h.csrf = csrf
	return csrf
}

func (h *internalHTTPServer) sessionCookie() string {
	return h.cookie
}

func TestStalledDirectReaderReleasesItsSlot(t *testing.T) {
	h := newInternalHTTPServer(t)
	csrf := h.login(t)
	trackID := catalog.TrackID(catalog.LibraryID("jf-lib-music"), "jf-track-109")
	response, data := h.do(http.MethodPost, "/api/v1/playback/start", csrf, map[string]any{
		"trackId": trackID, "positionMs": 0, "requestId": "stalled-reader",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("playback start = %d: %s", response.StatusCode, data)
	}
	var start struct {
		PlaySessionID string `json:"playSessionId"`
		StreamURL     string `json:"streamUrl"`
	}
	if err := json.Unmarshal(data, &start); err != nil || start.StreamURL == "" {
		t.Fatalf("playback start = %s", data)
	}
	previous := directWriteTimeout
	directWriteTimeout = 150 * time.Millisecond
	defer func() { directWriteTimeout = previous }()

	parsed, err := url.Parse(h.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	session := h.sessionCookie()
	var connections []net.Conn
	defer func() {
		for _, connection := range connections {
			connection.Close()
		}
	}()
	for index := 0; index < maxDirectStreams; index++ {
		raw, err := net.Dial("tcp", parsed.Host)
		if err != nil {
			t.Fatal(err)
		}
		if tcp, ok := raw.(*net.TCPConn); ok {
			_ = tcp.SetReadBuffer(4096)
		}
		request := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nCookie: %s=%s\r\nConnection: close\r\n\r\n",
			start.StreamURL, parsed.Host, sessionCookie, session)
		if _, err := io.WriteString(raw, request); err != nil {
			t.Fatal(err)
		}
		connections = append(connections, raw)
	}

	waitSlots := func(want int, timeout time.Duration) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if len(h.api.directSem) == want {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	if !waitSlots(maxDirectStreams, 5*time.Second) {
		t.Fatalf("stalled readers took %d of %d slots", len(h.api.directSem), maxDirectStreams)
	}
	if !waitSlots(0, 5*time.Second) {
		t.Fatalf("stalled readers held %d slots after the write deadline", len(h.api.directSem))
	}

	request, err := http.NewRequest(http.MethodGet, h.server.URL+start.StreamURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Range", "bytes=0-99")
	request.Header.Set("Cookie", sessionCookie+"="+h.sessionCookie())
	normal, err := h.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer normal.Body.Close()
	body, _ := io.ReadAll(normal.Body)
	if normal.StatusCode != http.StatusPartialContent || len(body) != 100 {
		t.Fatalf("stream after stalled readers = %d, %d bytes", normal.StatusCode, len(body))
	}
}
