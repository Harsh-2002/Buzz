package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/download"
)

// Test harness for guest links. It builds a real Server (routes, middleware,
// limiter) around the fake Jellyfin so tests exercise the HTTP contract, with a
// fake clock, a captured log and direct access to room state.

type guestClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *guestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *guestClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const guestTestOrigin = "https://music.test"

type guestEnv struct {
	t     *testing.T
	f     *internalPartyFixture
	srv   *Server
	ts    *httptest.Server
	clock *guestClock
	logs  *syncBuffer
}

type guestEnvOptions struct {
	// fixture and clock may be shared so a test can build a second
	// Server over the same store (a simulated restart).
	fixture      *internalPartyFixture
	clock        *guestClock
	radioEnabled bool
}

func newGuestEnv(t *testing.T, opts guestEnvOptions) *guestEnv {
	t.Helper()
	f := opts.fixture
	if f == nil {
		f = newInternalPartyFixture(t)
	}
	downloads, err := download.NewManager(f.store, f.server.jellyfin, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(downloads.Close)
	clock := opts.clock
	if clock == nil {
		clock = &guestClock{t: time.Now().UTC()}
	}
	logs := &syncBuffer{}
	srv, err := New(Options{
		Store: f.store, Jellyfin: f.server.jellyfin, Projections: f.server.projections, Downloads: downloads,
		PublicOrigin: guestTestOrigin, Logger: slog.New(slog.NewTextHandler(logs, nil)), Now: clock.Now,
		TrustedProxies:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		PartyRadioEnabled: opts.radioEnabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	e := &guestEnv{t: t, f: f, srv: srv, ts: ts, clock: clock, logs: logs}
	t.Cleanup(func() {
		srv.StopPartyRooms()
		ts.CloseClientConnections()
		ts.Close()
	})
	return e
}

// actor is one browser: an optional member session, an optional guest cookie,
// the CSRF token it will send and the client address it presents.
type actor struct {
	member *sessionAuth
	guest  string
	// identity is the remembered-device cookie value, when the browser has one.
	identity string
	csrf     string
	ip       string
}

func (e *guestEnv) member(username, password, device string) actor {
	e.t.Helper()
	auth, _ := e.f.login(e.t, username, password, device)
	a := actor{member: auth, csrf: auth.CSRFToken}
	for attempt := 0; attempt < 400; attempt++ {
		resp, _ := e.do(a, http.MethodGet, "/api/v1/library", nil)
		if resp.StatusCode == http.StatusOK {
			return a
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("projection did not become ready")
	return a
}

func (e *guestEnv) host() actor { return e.member("Demo A", "fixture-usr-a", "guest-host") }

type reqMod func(*http.Request)

func noOrigin(r *http.Request)   { r.Header.Del("Origin") }
func withOrigin(o string) reqMod { return func(r *http.Request) { r.Header.Set("Origin", o) } }
func withCSRF(token string) reqMod {
	return func(r *http.Request) { r.Header.Set("X-CSRF-Token", token) }
}
func withNoCSRF(r *http.Request)       { r.Header.Del("X-CSRF-Token") }
func withIP(ip string) reqMod          { return func(r *http.Request) { r.Header.Set("X-Forwarded-For", ip) } }
func withCookie(c *http.Cookie) reqMod { return func(r *http.Request) { r.AddCookie(c) } }
func withMemberCookie(raw string) reqMod {
	return withCookie(&http.Cookie{Name: sessionCookie, Value: raw})
}

func (e *guestEnv) newRequest(a actor, method, path string, body any, mods ...reqMod) *http.Request {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.ts.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", guestTestOrigin)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.member != nil {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: a.member.RawToken})
	}
	if a.guest != "" {
		req.AddCookie(&http.Cookie{Name: guestCookie, Value: a.guest})
	}
	if a.identity != "" {
		req.AddCookie(&http.Cookie{Name: guestIdentityCookie, Value: a.identity})
	}
	if a.csrf != "" {
		req.Header.Set("X-CSRF-Token", a.csrf)
	}
	if a.ip != "" {
		req.Header.Set("X-Forwarded-For", a.ip)
	}
	for _, mod := range mods {
		mod(req)
	}
	return req
}

func (e *guestEnv) do(a actor, method, path string, body any, mods ...reqMod) (*http.Response, []byte) {
	e.t.Helper()
	req := e.newRequest(a, method, path, body, mods...)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, data
}

func (e *guestEnv) expect(a actor, method, path string, body any, status int, code string, mods ...reqMod) []byte {
	e.t.Helper()
	resp, data := e.do(a, method, path, body, mods...)
	if resp.StatusCode != status {
		e.t.Fatalf("%s %s: status %d, want %d (%s)", method, path, resp.StatusCode, status, data)
	}
	if code != "" {
		var envelope struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil || envelope.Error.Code != code {
			e.t.Fatalf("%s %s: code %q (%v), want %q: %s", method, path, envelope.Error.Code, err, code, data)
		}
	}
	return data
}

func decodeInto[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %T: %v: %s", out, err, data)
	}
	return out
}

type guestCreated struct {
	Room           partySnapshot `json:"room"`
	Invite         string        `json:"invite"`
	GuestInvite    string        `json:"guestInvite"`
	GuestURL       string        `json:"guestUrl"`
	GuestExpiresAt time.Time     `json:"guestExpiresAt"`
}

type guestJoined struct {
	Room  guestSnapshot `json:"room"`
	Guest struct {
		MemberID   string    `json:"memberId"`
		Name       string    `json:"name"`
		CSRFToken  string    `json:"csrfToken"`
		ExpiresAt  time.Time `json:"expiresAt"`
		Remembered bool      `json:"remembered"`
	} `json:"guest"`
}

const guestRoomsPath = "/api/v1/party/rooms"

func guestRoomBody(extra map[string]any) map[string]any {
	body := map[string]any{"visibility": "public", "guestAcknowledgement": true}
	for key, value := range extra {
		body[key] = value
	}
	return body
}

func (e *guestEnv) createGuestRoom(host actor, extra map[string]any) (guestCreated, string) {
	e.t.Helper()
	data := e.expect(host, http.MethodPost, guestRoomsPath, guestRoomBody(extra), http.StatusCreated, "")
	created := decodeInto[guestCreated](e.t, data)
	return created, guestRoomsPath + "/" + created.Room.ID
}

// join returns a guest actor holding the cookie the server set.
func (e *guestEnv) join(roomPath, invite, name string, mods ...reqMod) (actor, guestJoined) {
	e.t.Helper()
	resp, data := e.do(actor{}, http.MethodPost, roomPath+"/guest/join", map[string]string{"invite": invite, "name": name}, mods...)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("join %q: status %d: %s", name, resp.StatusCode, data)
	}
	joined := decodeInto[guestJoined](e.t, data)
	raw, identity := "", ""
	for _, cookie := range resp.Cookies() {
		switch cookie.Name {
		case guestCookie:
			raw = cookie.Value
		case guestIdentityCookie:
			identity = cookie.Value
		}
	}
	if raw == "" {
		e.t.Fatalf("join set no guest cookie: %v", resp.Header["Set-Cookie"])
	}
	return actor{guest: raw, identity: identity, csrf: joined.Guest.CSRFToken}, joined
}

func (e *guestEnv) addTrack(host actor, roomPath string, room partySnapshot, trackID string) partySnapshot {
	e.t.Helper()
	data := e.expect(host, http.MethodPost, roomPath+"/queue", map[string]any{"trackId": trackID, "revision": room.Revision}, 200, "")
	return decodeInto[partySnapshot](e.t, data)
}

func (e *guestEnv) hostView(host actor, roomPath string) partySnapshot {
	e.t.Helper()
	return decodeInto[partySnapshot](e.t, e.expect(host, http.MethodGet, roomPath, nil, 200, ""))
}

func (e *guestEnv) guestView(g actor, roomPath string) guestSnapshot {
	e.t.Helper()
	return decodeInto[guestSnapshot](e.t, e.expect(g, http.MethodGet, roomPath+"/guest", nil, 200, ""))
}

func (e *guestEnv) roomByID(id string) *partyRoom {
	e.srv.parties.mu.Lock()
	defer e.srv.parties.mu.Unlock()
	return e.srv.parties.rooms[id]
}

// withParties runs fn under the party lock for state assertions.
func (e *guestEnv) withParties(fn func(p *partyRooms)) {
	e.srv.parties.mu.Lock()
	defer e.srv.parties.mu.Unlock()
	fn(&e.srv.parties)
}

func (e *guestEnv) guestCount() int {
	count := 0
	e.withParties(func(p *partyRooms) { count = len(p.guests) })
	return count
}

// sseClient reads one event stream.
type sseClient struct {
	t        *testing.T
	status   int
	header   http.Header
	body     []byte
	revision chan uint64
	presence chan uint64
	end      chan string
	closed   chan struct{}
	cancel   context.CancelFunc
}

func (e *guestEnv) openSSE(a actor, path string, mods ...reqMod) *sseClient {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req := e.newRequest(a, http.MethodGet, path, nil, mods...).WithContext(ctx)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		e.t.Fatal(err)
	}
	client := &sseClient{
		t: e.t, status: resp.StatusCode, header: resp.Header, revision: make(chan uint64, 64),
		presence: make(chan uint64, 256), end: make(chan string, 4), closed: make(chan struct{}), cancel: cancel,
	}
	e.t.Cleanup(cancel)
	if resp.StatusCode != http.StatusOK {
		client.body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		close(client.closed)
		return client
	}
	go func() {
		defer close(client.closed)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		event := ""
		for scanner.Scan() {
			line := scanner.Text()
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				event = name
				continue
			}
			if line == "" {
				event = ""
				continue
			}
			value, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			if event == "end" {
				var payload struct {
					Reason string `json:"reason"`
				}
				if json.Unmarshal([]byte(value), &payload) == nil {
					select {
					case client.end <- payload.Reason:
					default:
					}
				}
				continue
			}
			n, err := strconv.ParseUint(value, 10, 64)
			if err != nil {
				continue
			}
			switch event {
			case "presence":
				select {
				case client.presence <- n:
				default:
				}
			default:
				client.revision <- n
			}
		}
	}()
	return client
}

// drainPresence returns every presence value received so far.
func (c *sseClient) drainPresence() []uint64 {
	var out []uint64
	for {
		select {
		case n := <-c.presence:
			out = append(out, n)
		default:
			return out
		}
	}
}

// drainRevisions returns every revision value received so far.
func (c *sseClient) drainRevisions() []uint64 {
	var out []uint64
	for {
		select {
		case n := <-c.revision:
			out = append(out, n)
		default:
			return out
		}
	}
}

func (c *sseClient) waitRevision(atLeast uint64) uint64 {
	c.t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case n := <-c.revision:
			if n >= atLeast {
				return n
			}
		case <-deadline:
			c.t.Fatalf("no revision >= %d", atLeast)
		}
	}
}

// waitEnd returns the reason of the stream's final `end` event.
func (c *sseClient) waitEnd() string {
	c.t.Helper()
	select {
	case reason := <-c.end:
		return reason
	case <-time.After(3 * time.Second):
		c.t.Fatal("no end event")
		return ""
	}
}

func (c *sseClient) waitClosed() {
	c.t.Helper()
	select {
	case <-c.closed:
	case <-time.After(3 * time.Second):
		c.t.Fatal("stream did not close")
	}
}

func (c *sseClient) stillOpen() bool {
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// trackID returns a visible track ID for the actor. Without the fixture alias
// table the IDs are deterministic hashes, not trk-101.
func (e *guestEnv) trackID(a actor, index int) string {
	e.t.Helper()
	data := e.expect(a, http.MethodGet, "/api/v1/tracks?limit=20", nil, 200, "")
	var list struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &list); err != nil || len(list.Items) <= index {
		e.t.Fatalf("tracks list: %v: %s", err, data)
	}
	return list.Items[index].ID
}
