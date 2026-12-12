package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/fixture"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin/fake"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

type devClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *devClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *devClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type devEnv struct {
	t     *testing.T
	srv   *Server
	ts    *httptest.Server
	store *store.Store
	jf    *jellyfin.Client
	proj  *catalog.Manager
	fake  *fake.Handler
	clock *devClock
	dir   string
}

type devActor struct {
	rawCookie string
	csrf      string
	sessionID string
	userID    string
}

func newDevEnv(t *testing.T) *devEnv {
	t.Helper()
	e := &devEnv{t: t, clock: &devClock{t: time.Now().UTC().Truncate(time.Second)}, dir: t.TempDir()}
	e.build(t)
	return e
}

func (e *devEnv) build(t *testing.T) {
	t.Helper()
	seed, err := fake.LoadSeed(internalSeedPath(t))
	if err != nil {
		t.Fatal(err)
	}
	e.fake, err = fake.NewHandler(seed)
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(e.fake)
	t.Cleanup(upstream.Close)
	if e.jf == nil {
		e.jf, err = jellyfin.New(upstream.URL)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		// Restart reuses the same store and projection; a fresh upstream is
		// not needed for persisted-state assertions.
	}
	if e.store == nil {
		e.store, err = store.Open(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.store.Close() })
	}
	if e.proj == nil {
		fx, fxErr := fixture.Load(internalSeedPath(t))
		if fxErr != nil {
			t.Fatal(fxErr)
		}
		e.proj = catalog.NewManager(e.jf, fx, time.Minute)
		t.Cleanup(e.proj.Close)
	}
	downloads, err := download.NewManager(e.store, e.jf, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(downloads.Close)
	fx, _ := fixture.Load(internalSeedPath(t))
	e.srv, err = New(Options{
		Store: e.store, Jellyfin: e.jf, Projections: e.proj, Downloads: downloads, Fixtures: fx,
		PublicOrigin: "https://music.test",
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)), Now: e.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.ts = httptest.NewServer(e.srv.Handler())
	t.Cleanup(e.ts.Close)
}

func (e *devEnv) restart(t *testing.T) {
	t.Helper()
	e.ts.Close()
	e.build(t)
}

func (e *devEnv) member(username, password, device string) devActor {
	e.t.Helper()
	ctx := context.Background()
	result, err := e.jf.AuthenticateByName(ctx, username, password, device)
	if err != nil {
		e.t.Fatal(err)
	}
	raw, id, err := e.store.CreateSession(ctx, store.SessionInput{
		UserID: result.User.ID, UserName: result.User.Name, ServerID: result.ServerID,
		ServerName: "Jellyfin", ServerVersion: "12.4.0", DeviceID: device, Token: result.AccessToken,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	a := devActor{rawCookie: sessionCookie + "=" + raw, csrf: e.store.CSRF(raw), sessionID: id, userID: result.User.ID}
	for attempt := 0; attempt < 400; attempt++ {
		resp, data := e.do(a, http.MethodGet, "/api/v1/tracks?limit=1", nil, true)
		if resp.StatusCode == http.StatusOK && strings.Contains(string(data), `"total":`) && !strings.Contains(string(data), `"total":0`) {
			return a
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("projection did not become ready")
	return a
}

func (e *devEnv) do(a devActor, method, path string, body any, csrf bool) (*http.Response, []byte) {
	return e.doOrigin(a, method, path, body, csrf, "https://music.test", true)
}

func (e *devEnv) doOrigin(a devActor, method, path string, body any, csrf bool, origin string, cookie bool) (*http.Response, []byte) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequest(method, e.ts.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Origin", origin)
	}
	if csrf && a.csrf != "" {
		req.Header.Set("X-CSRF-Token", a.csrf)
	}
	if cookie && a.rawCookie != "" {
		req.Header.Set("Cookie", a.rawCookie)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, data
}

func (e *devEnv) call(a devActor, method, path string, body any, csrf bool) (int, []byte) {
	resp, data := e.do(a, method, path, body, csrf)
	return resp.StatusCode, data
}

func (e *devEnv) callOrigin(a devActor, method, path string, body any, csrf bool, origin string) (int, []byte) {
	resp, data := e.doOrigin(a, method, path, body, csrf, origin, true)
	return resp.StatusCode, data
}

type devRegResp struct {
	DeviceID string `json:"deviceId"`
	ClientID string `json:"clientId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Epoch    int64  `json:"epoch"`
	Revision int64  `json:"revision"`
}

func (e *devEnv) register(a devActor, browserKey, clientID, name, kind string, caps map[string]any) devRegResp {
	e.t.Helper()
	body := map[string]any{"browserKey": browserKey, "clientId": clientID, "name": name, "kind": kind, "standalone": false}
	if caps != nil {
		body["capabilities"] = caps
	}
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/register", body, true)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("register: status %d (%s)", resp.StatusCode, data)
	}
	var out devRegResp
	if err := json.Unmarshal(data, &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *devEnv) heartbeat(a devActor, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/me/heartbeat", body, true)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

type devSnapshot struct {
	Revision       int64  `json:"revision"`
	Epoch          int64  `json:"epoch"`
	ServerTime     string `json:"serverTime"`
	ActiveDeviceID string `json:"activeDeviceId"`
	ActiveClientID string `json:"activeClientId"`
	Devices        []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		Online       bool   `json:"online"`
		Away         bool   `json:"away"`
		IsActive     bool   `json:"isActivePlayer"`
		Mode         string `json:"mode"`
		Volume0to100 *int   `json:"volume0to100"`
		Capabilities struct {
			SupportsVolume *bool `json:"supportsVolume"`
		} `json:"capabilities"`
	} `json:"devices"`
	Playback *struct {
		EntryID          *string `json:"entryId"`
		Playing          bool    `json:"playing"`
		PositionMs       int64   `json:"positionMs"`
		AnchoredAt       string  `json:"anchoredAt"`
		ServerTime       string  `json:"serverTime"`
		Shuffle          bool    `json:"shuffle"`
		Repeat           string  `json:"repeat"`
		HistorySegmentID *string `json:"historySegmentId"`
		Queue            []struct {
			EntryID string `json:"entryId"`
			TrackID string `json:"trackId"`
		} `json:"queue"`
	} `json:"playback"`
	PendingTransfer *struct {
		CommandID      string `json:"commandId"`
		TargetDeviceID string `json:"targetDeviceId"`
		PendingEpoch   int64  `json:"pendingEpoch"`
		Blocked        bool   `json:"blocked"`
	} `json:"pendingTransfer"`
}

func (e *devEnv) snapshot(a devActor) (devSnapshot, int) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodGet, "/api/v1/devices", nil, false)
	var out devSnapshot
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(data, &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out, resp.StatusCode
}

func (e *devEnv) claim(a devActor, clientID string, body map[string]any) (int, []byte) {
	e.t.Helper()
	body["clientId"] = clientID
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/me/claim", body, true)
	return resp.StatusCode, data
}

func queueEntries(pairs ...string) []map[string]any {
	var out []map[string]any
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, map[string]any{"entryId": pairs[i], "trackId": pairs[i+1]})
	}
	return out
}

func (e *devEnv) seedClaim(a devActor, clientID string) devSnapshot {
	e.t.Helper()
	status, data := e.claim(a, clientID, map[string]any{
		"mode": "replace", "playing": true, "positionMs": 1000,
		"queue":          queueEntries("ent_a1", "trk-101", "ent_a2", "trk-102"),
		"currentEntryId": "ent_a1",
	})
	if status != http.StatusOK {
		e.t.Fatalf("claim: status %d (%s)", status, data)
	}
	snap, _ := e.snapshot(a)
	return snap
}

func (e *devEnv) poll(a devActor, commandID string) (map[string]any, int) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodGet, "/api/v1/devices/commands/"+commandID, nil, false)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, resp.StatusCode
}

func TestDevicesNamingOrdinalsAndValidation(t *testing.T) {
	e := newDevEnv(t)
	a1 := e.member("Demo A", "fixture-usr-a", "dev-naming-a1")
	a2 := e.member("Demo A", "fixture-usr-a", "dev-naming-a2")
	a3 := e.member("Demo A", "fixture-usr-a", "dev-naming-a3")

	r1 := e.register(a1, "browser-key-1", "cli_n1", "This iPhone", "phone", nil)
	if r1.Name != "This iPhone" {
		t.Fatalf("first name = %+v", r1)
	}
	r2 := e.register(a2, "browser-key-2", "cli_n2", "This iPhone", "phone", nil)
	if r2.Name != "This iPhone (2)" {
		t.Fatalf("second name = %q, want ordinal (2)", r2.Name)
	}
	r3 := e.register(a3, "browser-key-3", "cli_n3", "This iPhone", "phone", nil)
	if r3.Name != "This iPhone (3)" {
		t.Fatalf("third name = %q, want ordinal (3)", r3.Name)
	}
	// There is no rename route: PUT on a device is refused and the derived
	// name is untouched. A later registration with a refined label updates
	// the same row in place (label drift never creates a duplicate).
	resp, data := e.do(a1, http.MethodPut, "/api/v1/devices/"+r1.DeviceID, map[string]string{"name": "Kitchen iPhone"}, true)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("rename route status = %d (%s), want 405", resp.StatusCode, data)
	}
	r1b := e.register(a1, "browser-key-1", "cli_n1", "Music on iPhone", "phone", nil)
	if r1b.DeviceID != r1.DeviceID || r1b.Name != "Music on iPhone" {
		t.Fatalf("label drift must update in place: %+v (was %s)", r1b, r1.DeviceID)
	}
	// Second device adopts the new base label; it collides with the first
	// row's base, so numbering is recomputed with an ordinal.
	r2b := e.register(a2, "browser-key-2", "cli_n2", "Music on iPhone", "phone", nil)
	if r2b.DeviceID != r2.DeviceID || r2b.Name != "Music on iPhone (2)" {
		t.Fatalf("base refresh = %+v", r2b)
	}
	// Removal then re-registration reuses the lowest unused ordinal (2) for a
	// fresh row with that base.
	// Forgotten by a1's session: a2 owns r2's client, so a2 itself would
	// be refused (a device never forgets itself).
	resp, data = e.do(a1, http.MethodDelete, "/api/v1/devices/"+r2.DeviceID, nil, true)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("forget: %d (%s)", resp.StatusCode, data)
	}
	r4 := e.register(a3, "browser-key-4", "cli_n4", "Music on iPhone", "phone", nil)
	if r4.Name != "Music on iPhone (2)" {
		t.Fatalf("re-registration ordinal = %q", r4.Name)
	}
	// Cross-account isolation: another account's same base gets no suffix.
	b1 := e.member("Demo B", "fixture-usr-b", "dev-naming-b1")
	rb := e.register(b1, "browser-key-9", "cli_nb", "Kitchen iPhone", "phone", nil)
	if rb.Name != "Kitchen iPhone" {
		t.Fatalf("cross-account name = %q", rb.Name)
	}
	// Invalid kind and name rejected (a UA-like long string fails name rules).
	st, data2 := e.call(a1, http.MethodPost, "/api/v1/devices/register", map[string]any{
		"browserKey": "browser-key-x", "name": "This iPhone", "kind": "smarttv"}, true)
	if st != http.StatusBadRequest || !strings.Contains(string(data2), `"field":"kind"`) {
		t.Fatalf("invalid kind: %d (%s)", st, data2)
	}
	uaLike := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	st, data2 = e.call(a1, http.MethodPost, "/api/v1/devices/register", map[string]any{
		"browserKey": "browser-key-y", "name": uaLike, "kind": "phone"}, true)
	if st != http.StatusBadRequest || !strings.Contains(string(data2), "invalid_name") {
		t.Fatalf("UA-like name: %d (%s)", st, data2)
	}
	// No rename route exists for any account.
	st, _ = e.call(b1, http.MethodPut, "/api/v1/devices/"+r1.DeviceID, map[string]string{"name": "Nope"}, true)
	if st != http.StatusMethodNotAllowed {
		t.Fatalf("rename route status = %d, want 405", st)
	}
}

// Label drift (a Brave feature-detect landing after first registration, an
// Android model arriving late, a PWA install sharing storage) updates the
// existing row in place: same deviceId, no duplicate row.
func TestDevicesLabelDriftUpdatesInPlace(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-drift-a")
	r1 := e.register(a, "browser-drift-1", "cli_drift", "Chrome on Mac", "computer", nil)
	r2 := e.register(a, "browser-drift-1", "cli_drift", "Brave on Mac", "computer", nil)
	if r2.DeviceID != r1.DeviceID || r2.Name != "Brave on Mac" {
		t.Fatalf("drift = %+v want same id %s named Brave on Mac", r2, r1.DeviceID)
	}
	snap, _ := e.snapshot(a)
	if len(snap.Devices) != 1 {
		t.Fatalf("drift created a duplicate row: %+v", snap.Devices)
	}
	// Installed-PWA label on the same storage: still the same row.
	r3 := e.register(a, "browser-drift-1", "cli_drift", "Music on Mac", "computer", nil)
	if r3.DeviceID != r1.DeviceID || r3.Name != "Music on Mac" {
		t.Fatalf("standalone drift = %+v", r3)
	}
	snap, _ = e.snapshot(a)
	if len(snap.Devices) != 1 {
		t.Fatalf("standalone drift duplicated the row: %+v", snap.Devices)
	}
}

// A new registration forgets an away duplicate of the same label+kind unseen
// for at least deviceGhostAge (cleared storage recreating the device), but
// never a recently seen row (two genuine profiles keep both rows).
func TestDevicesGhostCollapse(t *testing.T) {
	e := newDevEnv(t)
	a1 := e.member("Demo A", "fixture-usr-a", "dev-ghost-a1")
	a2 := e.member("Demo A", "fixture-usr-a", "dev-ghost-a2")
	r1 := e.register(a1, "browser-ghost-1", "cli_g1", "Chrome on Mac", "computer", nil)
	// One hour later a second profile registers: both rows survive.
	e.clock.Advance(time.Hour)
	r2 := e.register(a2, "browser-ghost-2", "cli_g2", "Chrome on Mac", "computer", nil)
	if r2.Name != "Chrome on Mac (2)" {
		t.Fatalf("recent second profile = %q, want ordinal (2)", r2.Name)
	}
	snap, _ := e.snapshot(a1)
	if len(snap.Devices) != 2 {
		t.Fatalf("recent rows = %d, want 2", len(snap.Devices))
	}
	// 25h after the first row was last seen, a fresh registration with the
	// same label forgets the ghost and takes the plain name.
	e.clock.Advance(24 * time.Hour)
	a3 := e.member("Demo A", "fixture-usr-a", "dev-ghost-a3")
	r3 := e.register(a3, "browser-ghost-3", "cli_g3", "Chrome on Mac", "computer", nil)
	if r3.Name != "Chrome on Mac" {
		t.Fatalf("ghost-collapsed name = %q, want plain label", r3.Name)
	}
	snap, _ = e.snapshot(a1)
	foundOld, foundNew := false, false
	for _, d := range snap.Devices {
		if d.ID == r1.DeviceID {
			foundOld = true
		}
		if d.ID == r3.DeviceID {
			foundNew = true
		}
	}
	if foundOld || !foundNew {
		t.Fatalf("ghost row %s survived (present=%v), new present=%v; devices=%+v", r1.DeviceID, foundOld, foundNew, snap.Devices)
	}
}

// Concurrent registrations of distinct browserKeys with the same label must
// mint unique ordinals (the hub lock serialises ListDevices+Insert).
func TestDevicesConcurrentRegistrationUniqueOrdinals(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-conc-a")
	const n = 8
	type result struct {
		name string
		code int
	}
	results := make(chan result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := map[string]any{
				"browserKey": fmt.Sprintf("browser-conc-%d", i), "clientId": fmt.Sprintf("cli_conc_%d", i),
				"name": "Chrome on Mac", "kind": "computer", "standalone": false,
			}
			data, _ := json.Marshal(body)
			req, err := http.NewRequest(http.MethodPost, e.ts.URL+"/api/v1/devices/register", strings.NewReader(string(data)))
			if err != nil {
				results <- result{code: -1}
				return
			}
			req.Header.Set("Origin", "https://music.test")
			req.Header.Set("X-CSRF-Token", a.csrf)
			req.Header.Set("Cookie", a.rawCookie)
			req.Header.Set("Content-Type", "application/json")
			resp, err := e.ts.Client().Do(req)
			if err != nil {
				results <- result{code: -1}
				return
			}
			defer resp.Body.Close()
			out, _ := io.ReadAll(resp.Body)
			var reg devRegResp
			_ = json.Unmarshal(out, &reg)
			results <- result{name: reg.Name, code: resp.StatusCode}
		}(i)
	}
	wg.Wait()
	close(results)
	seen := make(map[string]bool)
	for r := range results {
		if r.code != http.StatusOK {
			t.Fatalf("concurrent register status = %d", r.code)
		}
		if seen[r.name] {
			t.Fatalf("duplicate device name %q under concurrent registration", r.name)
		}
		seen[r.name] = true
	}
	for i := 1; i <= n; i++ {
		want := "Chrome on Mac"
		if i > 1 {
			want = fmt.Sprintf("Chrome on Mac (%d)", i)
		}
		if !seen[want] {
			t.Fatalf("missing %q; got %v", want, seen)
		}
	}
}

func TestDevicesClaimTakeoverAndFencing(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-claim-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-claim-b")
	ra := e.register(a, "browser-claim-a", "cli_ca", "Laptop", "computer", nil)
	rb := e.register(b, "browser-claim-b", "cli_cb", "Phone", "phone", nil)
	// Merely opening/registering never takes over.
	snap, _ := e.snapshot(a)
	if snap.Epoch != 0 || snap.Playback != nil {
		t.Fatalf("register alone claimed: %+v", snap)
	}
	snap = e.seedClaim(a, ra.ClientID)
	if snap.Epoch != 1 || snap.ActiveDeviceID != ra.DeviceID || snap.Playback.EntryID == nil || *snap.Playback.EntryID != "ent_a1" {
		t.Fatalf("after A claim: %+v playback=%+v", snap, snap.Playback)
	}
	// B registers/heartbeats: still no takeover.
	e.heartbeat(b, map[string]any{"clientId": rb.ClientID})
	snapB, _ := e.snapshot(b)
	if snapB.ActiveDeviceID != ra.DeviceID || snapB.Epoch != 1 {
		t.Fatalf("B opening took over: %+v", snapB)
	}
	// B explicitly plays different content: claim, epoch bumps, A fenced.
	status, data := e.claim(b, rb.ClientID, map[string]any{
		"mode": "replace", "playing": true,
		"queue": queueEntries("ent_b1", "trk-105"), "currentEntryId": "ent_b1",
	})
	if status != http.StatusOK {
		t.Fatalf("B claim: %d (%s)", status, data)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 2 || snap.ActiveDeviceID != rb.DeviceID {
		t.Fatalf("after takeover: %+v", snap)
	}
	// A's stale state report is rejected; its heartbeat reports fenced.
	st, why := e.stateReport(a, map[string]any{"clientId": ra.ClientID, "epoch": 1, "playing": false})
	if st != http.StatusConflict || !strings.Contains(fmt.Sprint(why), "stale_epoch") {
		t.Fatalf("stale report: %d (%v)", st, why)
	}
	_, hb := e.heartbeat(a, map[string]any{"clientId": ra.ClientID, "epoch": 1})
	if hb["fenced"] != true {
		t.Fatalf("A heartbeat fenced = %v, want true", hb["fenced"])
	}
}

func (e *devEnv) state(a devActor, body map[string]any) (int, []byte) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/me/state", body, true)
	return resp.StatusCode, data
}

func (e *devEnv) stateReport(a devActor, body map[string]any) (int, string) {
	e.t.Helper()
	st, data := e.state(a, body)
	return st, string(data)
}

func (e *devEnv) dispatch(a devActor, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/commands", body, true)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	if resp.StatusCode >= 400 {
		out["_body"] = string(data)
	}
	return resp.StatusCode, out
}

func (e *devEnv) commandResult(a devActor, body map[string]any) (int, map[string]any) {
	e.t.Helper()
	resp, data := e.do(a, http.MethodPost, "/api/v1/devices/me/command-result", body, true)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func TestDevicesCommandAckTimeoutReplayAndStale(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-cmd-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-cmd-b")
	ra := e.register(a, "browser-cmd-a", "cli_ka", "Laptop", "computer", nil)
	rb := e.register(b, "browser-cmd-b", "cli_kb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)

	// Pause via controller; player acks with a state report.
	st, out := e.dispatch(b, map[string]any{
		"commandId": "cmd_pause1", "kind": "pause", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision, "payload": map[string]any{},
	})
	if st != http.StatusAccepted || out["status"] != "pending" {
		t.Fatalf("dispatch pause: %d (%v)", st, out)
	}
	st, why := e.stateReport(a, map[string]any{
		"clientId": ra.ClientID, "epoch": snap.Epoch, "appliedCommandId": "cmd_pause1", "playing": false, "positionMs": 1500,
	})
	if st != http.StatusOK {
		t.Fatalf("pause ack report: %d (%s)", st, why)
	}
	polled, _ := e.poll(b, "cmd_pause1")
	if polled["status"] != "applied" {
		t.Fatalf("pause poll = %v", polled)
	}
	// Idempotent replay: same outcome, no re-dispatch (revision unchanged).
	before, _ := e.snapshot(b)
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_pause1", "kind": "pause", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision, "payload": map[string]any{},
	})
	if st != http.StatusOK || out["replayed"] != true || out["status"] != "applied" {
		t.Fatalf("replay: %d (%v)", st, out)
	}
	after, _ := e.snapshot(b)
	if after.Revision != before.Revision {
		t.Fatalf("replay changed revision %d -> %d", before.Revision, after.Revision)
	}
	// Ack timeout: dispatch seek, advance past 5s, poll expires; a late ack
	// settles nothing.
	snapNow, _ := e.snapshot(b)
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_seek1", "kind": "seek", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snapNow.Epoch, "baseRevision": snapNow.Revision,
		"payload": map[string]any{"positionMs": 5000},
	})
	if st != http.StatusAccepted {
		t.Fatalf("dispatch seek: %d (%v)", st, out)
	}
	e.clock.Advance(6 * time.Second)
	polled, _ = e.poll(b, "cmd_seek1")
	if polled["status"] != "expired" {
		t.Fatalf("seek poll after timeout = %v, want expired", polled)
	}
	st, out = e.commandResult(a, map[string]any{
		"clientId": ra.ClientID, "commandId": "cmd_seek1", "status": "applied", "epoch": snapNow.Epoch,
	})
	if st != http.StatusOK || out["status"] != "expired" {
		t.Fatalf("late ack: %d (%v)", st, out)
	}
	// Stale epoch dispatch rejected.
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_stale1", "kind": "play", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snapNow.Epoch - 1, "baseRevision": snapNow.Revision, "payload": map[string]any{},
	})
	if st != http.StatusConflict || !strings.Contains(fmt.Sprint(out["_body"]), "stale_epoch") {
		t.Fatalf("stale dispatch: %d (%v)", st, out)
	}
	// Away device: A goes silent past the online window.
	e.clock.Advance(2 * time.Minute)
	snapNow, _ = e.snapshot(b)
	if snapNow.Devices[0].Online {
		t.Fatalf("A should be away after silence: %+v", snapNow.Devices)
	}
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_away1", "kind": "pause", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snapNow.Epoch, "baseRevision": snapNow.Revision, "payload": map[string]any{},
	})
	if st != http.StatusConflict || !strings.Contains(fmt.Sprint(out["_body"]), "device_away") {
		t.Fatalf("away dispatch: %d (%v)", st, out)
	}
	_ = rb
}

func TestDevicesServerQueueEditsStrictRevision(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-q-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-q-b")
	ra := e.register(a, "browser-q-a", "cli_qa", "Laptop", "computer", nil)
	e.register(b, "browser-q-b", "cli_qb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)

	// Controller adds next-up with the current revision: server applies.
	st, out := e.dispatch(b, map[string]any{
		"commandId": "cmd_q1", "kind": "queue_add",
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
		"payload": map[string]any{"trackId": "trk-103", "at": "next"},
	})
	if st != http.StatusAccepted {
		t.Fatalf("queue_add: %d (%v)", st, out)
	}
	snap, _ = e.snapshot(b)
	if len(snap.Playback.Queue) != 3 || snap.Playback.Queue[0].EntryID != "ent_a1" || snap.Playback.Queue[2].EntryID != "ent_a2" {
		t.Fatalf("queue after add-next: %+v", snap.Playback.Queue)
	}
	addedEntry := snap.Playback.Queue[1].EntryID
	// Stale revision queue edit conflicts.
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_q2", "kind": "queue_remove",
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision - 1,
		"payload": map[string]any{"entryId": addedEntry},
	})
	if st != http.StatusConflict || !strings.Contains(fmt.Sprint(out["_body"]), "conflict") {
		t.Fatalf("stale queue_remove: %d (%v)", st, out)
	}
	// Player acks the server-applied add by revision.
	st, why := e.stateReport(a, map[string]any{
		"clientId": ra.ClientID, "epoch": snap.Epoch, "revisionApplied": int64(outRevisionFor(t, e, b, "cmd_q1")),
		"playing": true, "entryId": "ent_a1",
	})
	if st != http.StatusOK {
		t.Fatalf("player ack: %d (%s)", st, why)
	}
	polled, _ := e.poll(b, "cmd_q1")
	if polled["status"] != "applied" {
		t.Fatalf("queue_add poll = %v", polled)
	}
	// Remove the current entry: next upcoming becomes current.
	snap, _ = e.snapshot(b)
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_q3", "kind": "queue_remove",
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
		"payload": map[string]any{"entryId": "ent_a1"},
	})
	if st != http.StatusAccepted {
		t.Fatalf("queue_remove current: %d (%v)", st, out)
	}
	snap, _ = e.snapshot(b)
	if snap.Playback.EntryID == nil || *snap.Playback.EntryID != addedEntry {
		t.Fatalf("current after remove = %v, want %s", snap.Playback.EntryID, addedEntry)
	}
	// Shuffle is account state, epoch-strict but revision-loose.
	st, _ = e.dispatch(b, map[string]any{
		"commandId": "cmd_q4", "kind": "set_shuffle",
		"baseEpoch": snap.Epoch, "baseRevision": 0,
		"payload": map[string]any{"value": true},
	})
	if st != http.StatusAccepted {
		t.Fatalf("set_shuffle: %d", st)
	}
	snap, _ = e.snapshot(b)
	if !snap.Playback.Shuffle {
		t.Fatalf("shuffle not account state: %+v", snap.Playback)
	}
	// Hidden track cannot be queued (usr-b cannot see trk-121).
	bb := e.member("Demo B", "fixture-usr-b", "dev-q-bb")
	rb2 := e.register(bb, "browser-q-bb", "cli_qbb", "Phone", "phone", nil)
	stB, dataB := e.claim(bb, rb2.ClientID, map[string]any{
		"mode": "replace", "playing": false,
		"queue": queueEntries("ent_bb1", "trk-109"), "currentEntryId": "ent_bb1",
	})
	if stB != http.StatusOK {
		t.Fatalf("usr-b claim: %d (%s)", stB, dataB)
	}
	snapB, _ := e.snapshot(bb)
	st, out = e.dispatch(bb, map[string]any{
		"commandId": "cmd_q5", "kind": "queue_add",
		"baseEpoch": snapB.Epoch, "baseRevision": snapB.Revision,
		"payload": map[string]any{"trackId": "trk-121", "at": "end"},
	})
	if st != http.StatusNotFound {
		t.Fatalf("hidden queue_add: %d (%v)", st, out)
	}
}

func outRevisionFor(t *testing.T, e *devEnv, a devActor, commandID string) int64 {
	t.Helper()
	polled, _ := e.poll(a, commandID)
	if rev, ok := polled["revision"].(float64); ok {
		return int64(rev)
	}
	t.Fatalf("poll %s = %v", commandID, polled)
	return 0
}

func TestDevicesTransferProofFenceBlockedCancel(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-t-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-t-b")
	c := e.member("Demo A", "fixture-usr-a", "dev-t-c")
	ra := e.register(a, "browser-t-a", "cli_ta", "Laptop", "computer", nil)
	rb := e.register(b, "browser-t-b", "cli_tb", "Phone", "phone", nil)
	rc := e.register(c, "browser-t-c", "cli_tc", "Tablet", "tablet", nil)
	snap := e.seedClaim(a, ra.ClientID)
	segment := ""
	if snap.Playback.HistorySegmentID != nil {
		segment = *snap.Playback.HistorySegmentID
	}
	if segment == "" {
		t.Fatal("no history segment after claim")
	}
	// Failed target: B reports failure, A keeps playing under epoch 1.
	st, data := e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_tr1", "targetDeviceId": rb.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer1: %d (%s)", st, data)
	}
	st2, _ := e.commandResult(b, map[string]any{
		"clientId": rb.ClientID, "commandId": "cmd_tr1", "status": "failed", "epoch": 2, "reason": "unsupported_media",
	})
	if st2 != http.StatusOK {
		t.Fatalf("transfer failed result: %d", st2)
	}
	polled, _ := e.poll(a, "cmd_tr1")
	if polled["status"] != "failed" {
		t.Fatalf("transfer1 poll = %v", polled)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 1 || snap.ActiveDeviceID != ra.DeviceID || snap.PendingTransfer != nil {
		t.Fatalf("after failed transfer: %+v", snap)
	}
	// Proof-before-fence: C proves audible playback, then epoch commits and
	// the segment is kept.
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_tr2", "targetDeviceId": rc.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer2: %d (%s)", st, data)
	}
	st, why := e.stateReport(c, map[string]any{
		"clientId": rc.ClientID, "epoch": 2, "appliedCommandId": "cmd_tr2",
		"audible": true, "playing": true, "positionMs": 3000, "origin": "remote",
	})
	if st != http.StatusOK {
		t.Fatalf("transfer proof: %d (%s)", st, why)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 2 || snap.ActiveDeviceID != rc.DeviceID {
		t.Fatalf("after proof: %+v", snap)
	}
	if snap.Playback.HistorySegmentID == nil || *snap.Playback.HistorySegmentID != segment {
		t.Fatalf("segment changed across transfer: %v want %s", snap.Playback.HistorySegmentID, segment)
	}
	// Blocked target keeps the transfer pending; the old player keeps epoch.
	st, data = e.call(a, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_tr3", "targetDeviceId": rb.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer3: %d (%s)", st, data)
	}
	st, why = e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": 3, "appliedCommandId": "cmd_tr3", "blocked": true, "playing": false,
	})
	if st != http.StatusOK {
		t.Fatalf("blocked report: %d (%s)", st, why)
	}
	snap, _ = e.snapshot(c)
	if snap.ActiveDeviceID != rc.DeviceID || snap.PendingTransfer == nil || !snap.PendingTransfer.Blocked {
		t.Fatalf("blocked transfer state: %+v pending=%+v", snap, snap.PendingTransfer)
	}
	// Tap on B completes it.
	st, why = e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": 3, "appliedCommandId": "cmd_tr3",
		"audible": true, "playing": true, "positionMs": 4000, "origin": "local",
	})
	if st != http.StatusOK {
		t.Fatalf("blocked completion: %d (%s)", st, why)
	}
	snap, _ = e.snapshot(b)
	if snap.Epoch != 3 || snap.ActiveDeviceID != rb.DeviceID {
		t.Fatalf("after blocked completion: %+v", snap)
	}
	// Cancel a pending transfer; the old player is untouched.
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_tr4", "targetDeviceId": rc.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer4: %d (%s)", st, data)
	}
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/commands/cmd_tr4/cancel", map[string]any{}, true)
	if st != http.StatusOK || !strings.Contains(string(data), `"cancelled"`) {
		t.Fatalf("cancel: %d (%s)", st, data)
	}
	snap, _ = e.snapshot(b)
	if snap.ActiveDeviceID != rb.DeviceID || snap.PendingTransfer != nil {
		t.Fatalf("after cancel: %+v", snap)
	}
}

func TestDevicesVolumeCapabilityAndPartyRefusal(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-v-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-v-b")
	ra := e.register(a, "browser-v-a", "cli_va", "Phone", "phone", map[string]any{"supportsVolume": false})
	rb := e.register(b, "browser-v-b", "cli_vb", "Laptop", "computer", nil)
	snap := e.seedClaim(a, ra.ClientID)
	// Known-unsupported volume: 422, logged unsupported.
	st, out := e.dispatch(b, map[string]any{
		"commandId": "cmd_vol1", "kind": "set_volume", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
		"payload": map[string]any{"value": 40},
	})
	if st != http.StatusUnprocessableEntity || !strings.Contains(fmt.Sprint(out["_body"]), "unsupported_on_device") {
		t.Fatalf("volume unsupported: %d (%v)", st, out)
	}
	polled, _ := e.poll(b, "cmd_vol1")
	if polled["status"] != "unsupported" {
		t.Fatalf("volume poll = %v", polled)
	}
	// Device learns it supports volume; command applies and reports back.
	e.heartbeat(a, map[string]any{"clientId": ra.ClientID, "capabilities": map[string]any{"supportsVolume": true}})
	snap, _ = e.snapshot(b)
	st, out = e.dispatch(b, map[string]any{
		"commandId": "cmd_vol2", "kind": "set_volume", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
		"payload": map[string]any{"value": 55},
	})
	if st != http.StatusAccepted {
		t.Fatalf("volume dispatch: %d (%v)", st, out)
	}
	st, _ = e.commandResult(a, map[string]any{
		"clientId": ra.ClientID, "commandId": "cmd_vol2", "status": "applied", "epoch": snap.Epoch, "volume0to100": 55,
	})
	if st != http.StatusOK {
		t.Fatalf("volume ack: %d", st)
	}
	snap, _ = e.snapshot(b)
	found := false
	for _, d := range snap.Devices {
		if d.ID == ra.DeviceID && d.Volume0to100 != nil && *d.Volume0to100 == 55 {
			found = true
		}
	}
	if !found {
		t.Fatalf("reported volume not in snapshot: %+v", snap.Devices)
	}
	// Party mode: B joins a room (reported), transfers/claims refused.
	e.heartbeat(b, map[string]any{"clientId": rb.ClientID, "mode": "party"})
	st, data := e.call(a, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_trp", "targetDeviceId": rb.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusConflict || !strings.Contains(string(data), "device_in_party") {
		t.Fatalf("party transfer: %d (%s)", st, data)
	}
	st, data = e.claim(b, rb.ClientID, map[string]any{"mode": "adopt", "playing": true})
	if st != http.StatusConflict || !strings.Contains(string(data), "device_in_party") {
		t.Fatalf("party claim: %d (%s)", st, data)
	}
}

func TestDevicesPresenceTTLAndActiveAway(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-p-a")
	ra := e.register(a, "browser-p-a", "cli_pa", "Laptop", "computer", nil)
	snap := e.seedClaim(a, ra.ClientID)
	if snap.Epoch != 1 {
		t.Fatalf("epoch = %d", snap.Epoch)
	}
	// Fresh: online. After 46s silent: away, but playing is not rewritten.
	e.clock.Advance(46 * time.Second)
	snap, _ = e.snapshot(a)
	if len(snap.Devices) != 1 || snap.Devices[0].Online || !snap.Devices[0].Away {
		t.Fatalf("presence after 46s: %+v", snap.Devices)
	}
	if snap.Playback == nil || !snap.Playback.Playing {
		t.Fatalf("away rewrote playing: %+v", snap.Playback)
	}
	// After 7 days unseen the row is swept from the snapshot.
	e.clock.Advance(8 * 24 * time.Hour)
	snap, _ = e.snapshot(a)
	if len(snap.Devices) != 0 {
		t.Fatalf("7-day retention: %+v", snap.Devices)
	}
}

func TestDevicesRestartRestore(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-r-a")
	ra := e.register(a, "browser-r-a", "cli_ra", "Laptop", "computer", nil)
	snap := e.seedClaim(a, ra.ClientID)
	epoch, revision := snap.Epoch, snap.Revision
	e.restart(t)
	// The session row survives in the same store; the cookie still works.
	snap2, st := e.snapshot(a)
	if st != http.StatusOK {
		t.Fatalf("snapshot after restart: %d", st)
	}
	if snap2.Epoch != epoch || snap2.Revision != revision {
		t.Fatalf("epoch/revision after restart: %d/%d want %d/%d", snap2.Epoch, snap2.Revision, epoch, revision)
	}
	if snap2.Playback == nil || len(snap2.Playback.Queue) != 2 || snap2.Playback.EntryID == nil || *snap2.Playback.EntryID != "ent_a1" {
		t.Fatalf("playback after restart: %+v", snap2.Playback)
	}
	if len(snap2.Devices) != 1 || snap2.Devices[0].ID != ra.DeviceID {
		t.Fatalf("devices after restart: %+v", snap2.Devices)
	}
}

func TestDevicesAuthAndCrossAccount(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-auth-a")
	ra := e.register(a, "browser-auth-a", "cli_aa", "Laptop", "computer", nil)
	e.seedClaim(a, ra.ClientID)
	// No session: 401.
	anon := devActor{}
	st, _ := e.call(anon, http.MethodGet, "/api/v1/devices", nil, false)
	if st != http.StatusUnauthorized {
		t.Fatalf("anon snapshot: %d", st)
	}
	// A guest-shaped cookie authorises nothing here.
	guest := devActor{rawCookie: "__Host-music_guest=whatever"}
	st, _ = e.call(guest, http.MethodGet, "/api/v1/devices", nil, false)
	if st != http.StatusUnauthorized {
		t.Fatalf("guest snapshot: %d", st)
	}
	// Missing CSRF on a mutation: 403. Wrong origin: 403.
	st, _ = e.call(a, http.MethodPost, "/api/v1/devices/register", map[string]any{"browserKey": "browser-auth-x"}, false)
	if st != http.StatusForbidden {
		t.Fatalf("no-csrf register: %d", st)
	}
	st, _ = e.callOrigin(a, http.MethodPost, "/api/v1/devices/register", map[string]any{"browserKey": "browser-auth-x"}, true, "https://evil.test")
	if st != http.StatusForbidden {
		t.Fatalf("bad-origin register: %d", st)
	}
	// Cross-account: usr-b sees none of usr-a's devices/playback, and a
	// command targeted at usr-a's device is indistinguishable from unknown.
	b := e.member("Demo B", "fixture-usr-b", "dev-auth-b")
	snapB, _ := e.snapshot(b)
	if len(snapB.Devices) != 0 || snapB.Playback != nil {
		t.Fatalf("cross-account snapshot leak: %+v", snapB)
	}
	rb := e.register(b, "browser-auth-b", "cli_ab", "Phone", "phone", nil)
	st, data := e.call(b, http.MethodPost, "/api/v1/devices/commands", map[string]any{
		"commandId": "cmd_x1", "kind": "pause", "targetDeviceId": ra.DeviceID,
		"baseEpoch": 1, "baseRevision": 1, "payload": map[string]any{},
	}, true)
	if st != http.StatusNotFound {
		t.Fatalf("cross-account command: %d (%s)", st, data)
	}
	_ = rb
}

func TestDevicesHistorySingleCountAcrossTransfer(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-h-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-h-b")
	ra := e.register(a, "browser-h-a", "cli_ha", "Laptop", "computer", nil)
	rb := e.register(b, "browser-h-b", "cli_hb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)
	segment := *snap.Playback.HistorySegmentID
	post := func(actor devActor, eventID, event string) int {
		st, data := e.call(actor, http.MethodPost, "/api/v1/history/events", map[string]any{
			"events": []map[string]any{{
				"eventId": eventID, "trackId": "trk-101", "event": event, "positionMs": 100,
				"source": "queue", "historySegmentId": segment,
			}},
		}, true)
		if st != http.StatusNoContent {
			t.Fatalf("history %s: %d (%s)", eventID, st, data)
		}
		return st
	}
	post(a, "hist_start_1", "start")
	// Transfer with proof; segment survives.
	st, data := e.call(a, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_th1", "targetDeviceId": rb.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer: %d (%s)", st, data)
	}
	st, why := e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": snap.Epoch + 1, "appliedCommandId": "cmd_th1",
		"audible": true, "playing": true, "positionMs": 2000,
	})
	if st != http.StatusOK {
		t.Fatalf("proof: %d (%s)", st, why)
	}
	snap, _ = e.snapshot(b)
	if snap.Playback.HistorySegmentID == nil || *snap.Playback.HistorySegmentID != segment {
		t.Fatalf("segment after transfer = %v", snap.Playback.HistorySegmentID)
	}
	post(b, "hist_complete_1", "complete")
	// A replayed start (same eventId) does not double-count.
	post(b, "hist_start_1", "start")
	events, err := e.store.RecentHistory(context.Background(), a.userID, 10)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.SegmentID == segment {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("segment events = %d, want 2 (one start, one complete): %+v", count, events)
	}
}

func TestDevicesConcurrentClaimsSingleEpochHolder(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-cc-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-cc-b")
	ra := e.register(a, "browser-cc-a", "cli_cca", "Laptop", "computer", nil)
	rb := e.register(b, "browser-cc-b", "cli_ccb", "Phone", "phone", nil)
	var wg sync.WaitGroup
	var successes int64
	var mu sync.Mutex
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			actor, clientID := a, ra.ClientID
			if i%2 == 1 {
				actor, clientID = b, rb.ClientID
			}
			st, _ := e.claim(actor, clientID, map[string]any{
				"mode": "adopt", "playing": i%2 == 0,
			})
			if st == http.StatusOK {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	snap, _ := e.snapshot(a)
	if snap.Epoch != successes {
		t.Fatalf("epoch = %d, successful claims = %d (epoch must bump once per claim)", snap.Epoch, successes)
	}
	if (snap.ActiveDeviceID != ra.DeviceID && snap.ActiveDeviceID != rb.DeviceID) || snap.ActiveClientID == "" {
		t.Fatalf("exactly one active holder expected: %+v", snap)
	}
	// The non-active client's heartbeat (it once claimed) reports fenced.
	loser, loserClient := a, ra.ClientID
	if snap.ActiveDeviceID == ra.DeviceID {
		loser, loserClient = b, rb.ClientID
	}
	_, hb := e.heartbeat(loser, map[string]any{"clientId": loserClient})
	if hb["fenced"] != true {
		t.Fatalf("loser fenced = %v", hb["fenced"])
	}
}

type sseFrame struct {
	Event string
	Data  string
}

type sseLines struct {
	lines chan string
	errs  chan error
}

func startSSELines(reader *bufio.Reader) *sseLines {
	src := &sseLines{lines: make(chan string, 64), errs: make(chan error, 1)}
	go func() {
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				src.lines <- line
			}
			if err != nil {
				src.errs <- err
				return
			}
		}
	}()
	return src
}

func readSSEFrame(t *testing.T, src *sseLines, timeout time.Duration) sseFrame {
	t.Helper()
	deadline := time.After(timeout)
	var frame sseFrame
	var data []string
	for {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for SSE frame (event=%q data=%v)", frame.Event, data)
		case err := <-src.errs:
			t.Fatalf("SSE read: %v (event=%q)", err, frame.Event)
		case line := <-src.lines:
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if frame.Event == "" && len(data) == 0 {
					continue // keepalive comment frame
				}
				frame.Data = strings.Join(data, "\n")
				return frame
			}
			if strings.HasPrefix(line, "event:") {
				frame.Event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
	}
}

func (e *devEnv) openEvents(a devActor, clientID string) (*http.Response, *sseLines) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.ts.URL+"/api/v1/devices/me/events?clientId="+clientID, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Cookie", a.rawCookie)
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		e.t.Fatalf("events: status %d (%s)", resp.StatusCode, body)
	}
	return resp, startSSELines(bufio.NewReader(resp.Body))
}

func TestDevicesSSEReconnectSnapshotAndFenceFrame(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-sse-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-sse-b")
	ra := e.register(a, "browser-sse-a", "cli_sea", "Laptop", "computer", nil)
	rb := e.register(b, "browser-sse-b", "cli_seb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)

	resp, reader := e.openEvents(a, ra.ClientID)
	defer resp.Body.Close()
	frame := readSSEFrame(t, reader, 3*time.Second)
	if frame.Event != "snapshot" {
		t.Fatalf("first frame = %+v, want snapshot", frame)
	}
	var first devSnapshot
	if err := json.Unmarshal([]byte(frame.Data), &first); err != nil {
		t.Fatal(err)
	}
	if first.Epoch != snap.Epoch || first.Revision != snap.Revision {
		t.Fatalf("snapshot frame epoch/revision = %d/%d", first.Epoch, first.Revision)
	}
	// Takeover: A should receive a fence command frame (recordHistory:false).
	status, data := e.claim(b, rb.ClientID, map[string]any{
		"mode": "replace", "playing": true,
		"queue": queueEntries("ent_s1", "trk-105"), "currentEntryId": "ent_s1",
	})
	if status != http.StatusOK {
		t.Fatalf("takeover claim: %d (%s)", status, data)
	}
	for attempts := 0; attempts < 6; attempts++ {
		frame = readSSEFrame(t, reader, 3*time.Second)
		if frame.Event == "command" {
			var env struct {
				Kind    string `json:"kind"`
				Payload struct {
					Reason        string `json:"reason"`
					RecordHistory bool   `json:"recordHistory"`
					NewEpoch      int64  `json:"newEpoch"`
				} `json:"payload"`
			}
			if err := json.Unmarshal([]byte(frame.Data), &env); err != nil {
				t.Fatal(err)
			}
			if env.Kind != "fence" || env.Payload.RecordHistory || env.Payload.NewEpoch != 2 {
				t.Fatalf("fence frame = %+v", env)
			}
			break
		}
		if attempts == 5 {
			t.Fatalf("never saw fence frame; last = %+v", frame)
		}
	}
	// Reconnect: closing and reopening yields a fresh snapshot at the new
	// revision (snapshot-on-connect recovery).
	resp.Body.Close()
	resp2, reader2 := e.openEvents(a, ra.ClientID)
	defer resp2.Body.Close()
	frame = readSSEFrame(t, reader2, 3*time.Second)
	if frame.Event != "snapshot" {
		t.Fatalf("reconnect first frame = %+v", frame)
	}
	var second devSnapshot
	if err := json.Unmarshal([]byte(frame.Data), &second); err != nil {
		t.Fatal(err)
	}
	if second.Epoch != 2 || second.ActiveDeviceID != rb.DeviceID {
		t.Fatalf("reconnect snapshot = %+v", second)
	}
}

func TestDevicesClaimAbortsPendingTransferProof(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-tc-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-tc-b")
	c := e.member("Demo A", "fixture-usr-a", "dev-tc-c")
	ra := e.register(a, "browser-tc-a", "cli_tca", "Laptop", "computer", nil)
	rb := e.register(b, "browser-tc-b", "cli_tcb", "Phone", "phone", nil)
	rc := e.register(c, "browser-tc-c", "cli_tcc", "Tablet", "tablet", nil)
	snap := e.seedClaim(a, ra.ClientID)
	// Transfer to B mints pending epoch 2.
	st, data := e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_tc1", "targetDeviceId": rb.DeviceID, "baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer: %d (%s)", st, data)
	}
	// C claims in between: epoch moves to 2 under C, transfer must abort.
	st, why := e.claim(c, rc.ClientID, map[string]any{
		"mode": "replace", "playing": true,
		"queue": queueEntries("ent_tc1", "trk-105"), "currentEntryId": "ent_tc1",
	})
	if st != http.StatusOK {
		t.Fatalf("intervening claim: %d (%s)", st, why)
	}
	polled, _ := e.poll(a, "cmd_tc1")
	if polled["status"] != "failed" {
		t.Fatalf("transfer after intervening claim = %v, want failed", polled)
	}
	// B's late proof (pending epoch 2, now current under C) is refused and
	// must not regress the epoch or steal playback.
	st, why2 := e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": 2, "appliedCommandId": "cmd_tc1",
		"audible": true, "playing": true, "positionMs": 10,
	})
	if st != http.StatusConflict {
		t.Fatalf("late proof: %d (%s), want stale_epoch conflict", st, why2)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 2 || snap.ActiveDeviceID != rc.DeviceID {
		t.Fatalf("epoch holder after late proof: %+v", snap)
	}
}

func TestDevicesCommandResultAndCancelReturnSettledPoll(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-settled-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-settled-b")
	ra := e.register(a, "browser-settled-a", "cli_sa", "Laptop", "computer", nil)
	rb := e.register(b, "browser-settled-b", "cli_sb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)

	settled := func(m map[string]any) bool {
		v, ok := m["settledAt"]
		return ok && v != nil && v != ""
	}
	// A plain command-result answers with the settled poll DTO.
	st, data := e.call(b, http.MethodPost, "/api/v1/devices/commands", map[string]any{
		"commandId": "cmd_settle1", "kind": "pause", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision, "payload": map[string]any{},
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("dispatch pause: %d (%s)", st, data)
	}
	st, data = e.call(a, http.MethodPost, "/api/v1/devices/me/command-result", map[string]any{
		"clientId": ra.ClientID, "commandId": "cmd_settle1", "status": "applied", "epoch": snap.Epoch,
	}, true)
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if st != http.StatusOK || result["status"] != "applied" || !settled(result) {
		t.Fatalf("command-result pause: %d (%s)", st, data)
	}

	// A transfer proof answers with the settled poll DTO.
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_settle_tr", "targetDeviceId": rb.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision, "play": true,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer: %d (%s)", st, data)
	}
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/me/command-result", map[string]any{
		"clientId": rb.ClientID, "commandId": "cmd_settle_tr", "status": "applied",
		"epoch": snap.Epoch + 1, "audible": true,
	}, true)
	result = nil
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if st != http.StatusOK || result["status"] != "applied" || !settled(result) {
		t.Fatalf("command-result transfer: %d (%s)", st, data)
	}

	// Cancelling a pending transfer answers with the settled poll DTO: the
	// cancelled reason, a settledAt, and the original expiry.
	snapNow, _ := e.snapshot(b)
	st, data = e.call(a, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_settle_tr2", "targetDeviceId": ra.DeviceID,
		"baseEpoch": snapNow.Epoch, "baseRevision": snapNow.Revision, "play": true,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer2: %d (%s)", st, data)
	}
	st, data = e.call(b, http.MethodPost, "/api/v1/devices/commands/cmd_settle_tr2/cancel", map[string]any{}, true)
	result = nil
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if st != http.StatusOK || result["status"] != "cancelled" || result["reason"] != "cancelled" || !settled(result) {
		t.Fatalf("cancel: %d (%s)", st, data)
	}
	polled, pst := e.poll(b, "cmd_settle_tr2")
	if pst != http.StatusOK || polled["status"] != "cancelled" ||
		polled["expiresAt"] != result["expiresAt"] || polled["settledAt"] != result["settledAt"] {
		t.Fatalf("cancel poll mismatch: resp=%v poll=%v (%s)", result, polled, data)
	}
}

// The playback record is the anchor contract: positionMs is measured at
// anchoredAt (never pre-advanced) and serverTime says when the record was
// built, so a controller can project the position with its own elapsed time.
// A record without serverTime made controllers show NaN as 0:00.
func TestDevicesPlaybackRecordIsRawAnchorWithServerTime(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-anchor")
	ra := e.register(a, "bk-anchor", "cl-anchor", "Anchor", "computer", nil)
	snap := e.seedClaim(a, ra.ClientID)
	if snap.Playback == nil {
		t.Fatal("no playback record after claim")
	}
	if snap.Playback.PositionMs != 1000 {
		t.Fatalf("positionMs = %d, want the raw anchored 1000 (not advanced)", snap.Playback.PositionMs)
	}
	anchored, err := time.Parse(time.RFC3339Nano, snap.Playback.AnchoredAt)
	if err != nil {
		t.Fatalf("anchoredAt %q: %v", snap.Playback.AnchoredAt, err)
	}
	server, err := time.Parse(time.RFC3339Nano, snap.Playback.ServerTime)
	if err != nil {
		t.Fatalf("playback.serverTime %q is missing or invalid: %v", snap.Playback.ServerTime, err)
	}
	if server.Before(anchored) {
		t.Fatalf("serverTime %v is before anchoredAt %v", server, anchored)
	}
	top, err := time.Parse(time.RFC3339Nano, snap.ServerTime)
	if err != nil || top.Sub(server).Abs() > time.Second {
		t.Fatalf("snapshot serverTime %q and playback.serverTime %q disagree", snap.ServerTime, snap.Playback.ServerTime)
	}
}

// A like, a playlist change, the profile name, the appearance and the library
// settings made on one device reach every other live device of the account as
// `account` frames, and never another account's devices.
func TestDevicesAccountEventsReachOtherDevices(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-acct-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-acct-b")
	other := e.member("Demo B", "fixture-usr-b", "dev-acct-o")
	e.register(a, "browser-acct-a", "cli_aa", "Laptop", "computer", nil)
	rb := e.register(b, "browser-acct-b", "cli_ab", "Phone", "phone", nil)
	ro := e.register(other, "browser-acct-o", "cli_ao", "Other", "computer", nil)

	resp, reader := e.openEvents(b, rb.ClientID)
	defer resp.Body.Close()
	if first := readSSEFrame(t, reader, 3*time.Second); first.Event != "snapshot" {
		t.Fatalf("first frame = %+v, want snapshot", first)
	}
	respO, readerO := e.openEvents(other, ro.ClientID)
	defer respO.Body.Close()
	if first := readSSEFrame(t, readerO, 3*time.Second); first.Event != "snapshot" {
		t.Fatalf("other account first frame = %+v", first)
	}

	next := func(want string) map[string]any {
		t.Helper()
		for i := 0; i < 8; i++ {
			frame := readSSEFrame(t, reader, 3*time.Second)
			if frame.Event != "account" {
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(frame.Data), &payload); err != nil {
				t.Fatal(err)
			}
			if payload["kind"] == want {
				return payload
			}
		}
		t.Fatalf("no account frame of kind %q", want)
		return nil
	}

	if st, data := e.call(a, http.MethodPut, "/api/v1/tracks/trk-101/favorite", nil, true); st != http.StatusOK {
		t.Fatalf("like: %d (%s)", st, data)
	}
	p := next("favorite-track")
	if p["trackId"] != "trk-101" || p["favorite"] != true {
		t.Fatalf("favorite-track payload = %v", p)
	}
	if st, data := e.call(a, http.MethodDelete, "/api/v1/tracks/trk-101/favorite", nil, true); st != http.StatusOK {
		t.Fatalf("unlike: %d (%s)", st, data)
	}
	if p = next("favorite-track"); p["favorite"] != false {
		t.Fatalf("unlike payload = %v", p)
	}
	if st, data := e.call(a, http.MethodPut, "/api/v1/preferences/profile", map[string]any{"displayName": "Live Name"}, true); st != http.StatusOK {
		t.Fatalf("profile: %d (%s)", st, data)
	}
	next("profile")
	if st, data := e.call(a, http.MethodPut, "/api/v1/preferences/appearance", map[string]any{"mode": "light"}, true); st != http.StatusOK {
		t.Fatalf("appearance: %d (%s)", st, data)
	}
	next("appearance")
	if st, data := e.call(a, http.MethodPost, "/api/v1/playlists", map[string]any{"name": "Live list"}, true); st != http.StatusCreated && st != http.StatusOK {
		t.Fatalf("playlist create: %d (%s)", st, data)
	}
	next("playlists")
	// A failed change announces nothing: a missing track is a 404.
	if st, _ := e.call(a, http.MethodPut, "/api/v1/tracks/trk-does-not-exist/favorite", nil, true); st == http.StatusOK {
		t.Fatalf("unknown track unexpectedly liked")
	}
	// The other account's stream saw none of it.
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case line := <-readerO.lines:
			if strings.Contains(line, "account") {
				t.Fatalf("another account received %q", line)
			}
		case <-deadline:
			return
		}
	}
}
