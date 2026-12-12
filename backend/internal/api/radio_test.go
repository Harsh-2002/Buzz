package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

type stationState struct {
	Epoch     string
	CSRFToken string
	Station   struct{ Status string }
	Current   *struct {
		TrackID string
		Track   struct{ ArtURL string }
	}
	Me struct {
		ID    string
		Likes []string
		Votes []string
	}
	Round *struct {
		Entries []struct{ ID string }
	}
}

func startStation(t *testing.T, cfg config.Config) *harness {
	t.Helper()
	service, err := app.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(service.Handler)
	client := server.Client()
	client.Timeout = 5 * time.Second
	client.Jar, _ = cookiejar.New(nil)
	t.Cleanup(func() {
		service.StopRadio()
		server.Close()
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	return &harness{t: t, app: service, server: server, client: client, origin: cfg.PublicOrigin}
}

func (h *harness) stationState() stationState {
	h.t.Helper()
	resp, body := h.do(http.MethodGet, "/api/v1/radio/state", "", nil)
	var out stationState
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("station state status = %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func waitForStation(h *harness) stationState {
	h.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		state := h.stationState()
		if state.Station.Status == "on_air" && state.Current != nil && state.Round != nil && len(state.Round.Entries) > 0 {
			return state
		}
		time.Sleep(25 * time.Millisecond)
	}
	h.t.Fatal("fixture station did not start")
	return stationState{}
}

func expectAvailability(t *testing.T, h *harness, wantEnabled, wantPublic bool) {
	t.Helper()
	resp, body := h.do(http.MethodGet, "/api/v1/radio/availability", "", nil)
	var result map[string]bool
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") || len(resp.Cookies()) != 0 ||
		json.Unmarshal(body, &result) != nil || len(result) != 2 ||
		result["enabled"] != wantEnabled || result["public"] != wantPublic {
		t.Fatalf("availability = %d %s, headers %v", resp.StatusCode, body, resp.Header)
	}
}

func TestRadioDisabled(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), PublicOrigin: testOrigin}
	h := startStation(t, cfg)
	expectAvailability(t, h, false, false)
	for _, path := range []string{"/api/v1/radio/state", "/radio/live/epoch/aac.m3u8", "/radio/live/epoch/mp3/key"} {
		resp, _ := h.do(http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s returned %d; want disabled station 404", path, resp.StatusCode)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "radio", "radio.db")); !os.IsNotExist(err) {
		t.Fatal("disabled station created a database")
	}
}

func TestRadioPublicSetting(t *testing.T) {
	cfg := config.Config{
		DataDir: t.TempDir(), Fixtures: true, FixtureSeed: seedPath(t),
		PublicOrigin: testOrigin, Radio: config.RadioConfig{Enabled: true},
	}
	h := startStation(t, cfg)
	const path = "/api/v1/radio/settings"
	guest := *h
	guestClient := *h.client
	guestClient.Jar, _ = cookiejar.New(nil)
	guest.client = &guestClient
	expectAvailability(t, &guest, true, false)
	if resp, _ := guest.do("GET", path, "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("guest could read administrative settings")
	}
	h.login("Demo B", "fixture-usr-b", "radio-settings-member")
	if resp, _ := h.do("PUT", path, h.csrf, map[string]bool{"public": true}); resp.StatusCode != http.StatusForbidden {
		t.Fatal("non-administrator could change public access")
	}
	h.login("Demo A", "fixture-usr-a", "radio-settings-owner")
	if resp, _ := h.do("PUT", path, "", map[string]bool{"public": true}); resp.StatusCode != http.StatusForbidden {
		t.Fatal("administrator changed access without CSRF")
	}
	if resp, body := h.do("PUT", path, h.csrf, map[string]bool{"public": true}); resp.StatusCode != http.StatusOK {
		t.Fatalf("administrator could not open access: %d %s", resp.StatusCode, body)
	}
	guest.stationState()
	stream, err := guest.client.Get(h.server.URL + "/api/v1/radio/events")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("guest stream status = %d", stream.StatusCode)
	}
	if resp, body := h.do("PUT", path, h.csrf, map[string]bool{"public": false}); resp.StatusCode != http.StatusOK {
		t.Fatalf("administrator could not close access: %d %s", resp.StatusCode, body)
	}
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		t.Fatalf("guest event stream did not close cleanly: %v", err)
	}
	expectAvailability(t, &guest, true, false)
	if resp, _ := guest.do("GET", "/api/v1/radio/state", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("guest retained private station access")
	}
	h.stationState()

	h.app.StopRadio()
	h.server.Close()
	if err := h.app.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := startStation(t, cfg)
	expectAvailability(t, restarted, true, false)
}

func TestRadioPrivateBoundaryAndLogout(t *testing.T) {
	cfg := config.Config{
		DataDir: t.TempDir(), Fixtures: true, FixtureSeed: seedPath(t),
		PublicOrigin: testOrigin, Radio: config.RadioConfig{Enabled: true},
	}
	h := startStation(t, cfg)
	expectAvailability(t, h, true, false)
	anonymous := *h
	anonymousClient := *h.client
	anonymousClient.Jar = nil
	anonymous.client = &anonymousClient
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/v1/radio/state"}, {"GET", "/api/v1/radio/events"},
		{"POST", "/api/v1/radio/playback"}, {"GET", "/api/v1/radio/tracks/track/art"},
		{"GET", "/radio/live/epoch/aac.m3u8"}, {"GET", "/radio/live/epoch/aac/1.aac"},
		{"GET", "/radio/live/epoch/mp3/handle"}, {"PUT", "/api/v1/radio/entries/entry/vote"},
	} {
		resp, _ := anonymous.do(route.method, route.path, "", nil)
		if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
			t.Errorf("%s %s returned %d or set a cookie without Music auth", route.method, route.path, resp.StatusCode)
		}
	}
	h.login("Demo A", "fixture-usr-a", "radio-device-a")
	state := waitForStation(h)
	if state.CSRFToken == "" || state.CSRFToken == h.csrf || state.Me.ID == "" {
		t.Fatal("station authenticated without a separate listener identity")
	}
	resp, _ := h.do("POST", "/api/v1/radio/playback", h.csrf, map[string]any{"transports": []string{"aac-native"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatal("Music CSRF authorized a station mutation")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.server.URL+"/api/v1/radio/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("event stream status = %d", stream.StatusCode)
	}
	resp, _ = h.do("POST", "/api/v1/auth/logout", h.csrf, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("Music logout = %d", resp.StatusCode)
	}
	if _, err := io.Copy(io.Discard, stream.Body); err != nil {
		t.Fatalf("Music logout did not end the event stream: %v", err)
	}
	resp, _ = h.do("GET", "/api/v1/radio/state", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("station cookie survived as an authorization to private Radio")
	}
	h.login("Demo B", "fixture-usr-b", "radio-device-b")
	if h.stationState().Me.ID == state.Me.ID {
		t.Fatal("station listener identity leaked across Music accounts")
	}
}

func TestRadioSharedPublicProgramAndRestart(t *testing.T) {
	cfg := config.Config{
		DataDir: t.TempDir(), Fixtures: true, FixtureSeed: seedPath(t),
		PublicOrigin: testOrigin, Radio: config.RadioConfig{Enabled: true},
	}
	h := startStation(t, cfg)
	h.login("Demo A", "fixture-usr-a", "radio-member")
	if resp, body := h.do("PUT", "/api/v1/radio/settings", h.csrf, map[string]bool{"public": true}); resp.StatusCode != http.StatusOK {
		t.Fatalf("enable public access = %d %s", resp.StatusCode, body)
	}
	expectAvailability(t, h, true, true)
	guest := *h
	guestClient := *h.client
	guestClient.Jar, _ = cookiejar.New(nil)
	guest.client = &guestClient
	state := waitForStation(&guest)
	oldURL, _ := url.Parse(h.server.URL)
	guestCookies := guest.client.Jar.Cookies(oldURL)

	memberState := h.stationState()
	if memberState.Current == nil || memberState.Current.TrackID != state.Current.TrackID || memberState.Epoch != state.Epoch ||
		memberState.Me.ID == state.Me.ID {
		t.Fatal("Music account and guest did not get independent identities on the same station")
	}
	resp, _ := guest.do("GET", "/api/v1/radio/admin/users", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal("station admin route was exposed")
	}
	resp, _ = guest.do("GET", "/api/v1/tracks", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("station cookie authorized the Music catalog")
	}
	libraryPath := "/api/v1/radio/tracks/" + memberState.Current.TrackID + "/library-track"
	resp, _ = guest.do("GET", libraryPath, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("station cookie authorized the library lookup")
	}
	readLink := func() (string, bool) {
		t.Helper()
		resp, body := h.do("GET", libraryPath, "", nil)
		var link struct {
			ID       string
			Favorite bool
		}
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &link) != nil ||
			!strings.HasPrefix(link.ID, "trk-") || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			t.Fatalf("library track = %d %s", resp.StatusCode, body)
		}
		return link.ID, link.Favorite
	}
	id, original := readLink()
	for _, favorite := range []bool{!original, original} {
		method := "DELETE"
		if favorite {
			method = "PUT"
		}
		resp, body := h.do(method, "/api/v1/tracks/"+id+"/favorite", h.csrf, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("track favorite = %d %s", resp.StatusCode, body)
		}
		if _, got := readLink(); got != favorite {
			t.Fatal("Radio lookup did not reflect the library favorite")
		}
	}
	resp, _ = h.do("GET", "/api/v1/radio/tracks/unknown/library-track", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatal("unknown station track should not resolve")
	}
	resp, _ = h.do("POST", "/api/v1/auth/logout", memberState.CSRFToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatal("station CSRF authorized a Music mutation")
	}

	candidate := state.Round.Entries[0].ID
	resp, body := guest.do("PUT", "/api/v1/radio/entries/"+candidate+"/vote", state.CSRFToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("public vote = %d %s", resp.StatusCode, body)
	}
	for _, route := range []struct{ method, path string }{
		{"PUT", "/api/v1/radio/tracks/" + state.Current.TrackID + "/like"},
		{"POST", "/api/v1/radio/slots/unknown/reactions"},
	} {
		resp, _ := guest.do(route.method, route.path, state.CSRFToken, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("legacy station reaction %s = %d", route.path, resp.StatusCode)
		}
	}
	if trackArt := state.Current.Track.ArtURL; trackArt != "" {
		if !strings.HasPrefix(trackArt, "/api/v1/radio/") {
			t.Fatalf("artwork escaped the station namespace: %s", trackArt)
		}
		resp, _ := guest.do("GET", trackArt, "", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
			t.Fatalf("station artwork status/cache = %d %s", resp.StatusCode, resp.Header.Get("Cache-Control"))
		}
	}
	resp, body = guest.do("POST", "/api/v1/radio/playback", state.CSRFToken, map[string]any{"transports": []string{"aac-native"}})
	var playback struct{ URL string }
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &playback) != nil || !strings.HasPrefix(playback.URL, "/radio/live/") {
		t.Fatalf("playback negotiation = %d %s", resp.StatusCode, body)
	}
	resp, playlist := guest.do("GET", playback.URL, "", nil)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(playlist), "#EXTM3U") {
		t.Fatalf("playlist status = %d", resp.StatusCode)
	}
	segmentCount := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(playlist)), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		segmentCount++
		if !strings.HasPrefix(line, "/radio/live/") {
			t.Fatalf("playlist escaped the station namespace: %s", line)
		}
		resp, _ := h.do("GET", line, "", nil)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("guest lease worked for Music listener: %d", resp.StatusCode)
		}
		resp, segment := guest.do("GET", line, "", nil)
		if resp.StatusCode != http.StatusOK || len(segment) == 0 {
			t.Fatalf("guest segment = %d (%d bytes)", resp.StatusCode, len(segment))
		}
	}
	if segmentCount == 0 {
		t.Fatal("playlist had no segments")
	}
	resp, body = h.do("POST", "/api/v1/radio/playback", memberState.CSRFToken, map[string]any{"transports": []string{"mp3"}})
	var mp3 struct{ URL string }
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &mp3) != nil || !strings.HasPrefix(mp3.URL, "/radio/live/") {
		t.Fatalf("MP3 negotiation = %d %s", resp.StatusCode, body)
	}
	resp, _ = guest.do("GET", mp3.URL, "", nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Music MP3 handle worked for guest: %d", resp.StatusCode)
	}
	stream, err := h.client.Get(h.server.URL + mp3.URL)
	if err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 2)
	_, readErr := io.ReadFull(stream.Body, header)
	stream.Body.Close()
	if stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "audio/mpeg" ||
		readErr != nil || header[0] != 0xff || header[1] != 0xfb {
		t.Fatalf("MP3 delivery = %d %s, header %x, error %v", stream.StatusCode, stream.Header.Get("Content-Type"), header, readErr)
	}

	h.app.StopRadio()
	h.server.Close()
	if err := h.app.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := startStation(t, cfg)
	newURL, _ := url.Parse(restarted.server.URL)
	restarted.client.Jar.SetCookies(newURL, guestCookies)
	restored := waitForStation(restarted)
	if restored.Epoch == state.Epoch || restored.Current.TrackID != state.Current.TrackID ||
		restored.Me.ID != state.Me.ID || len(restored.Me.Votes) != 1 || restored.Me.Votes[0] != candidate {
		t.Fatal("restart did not restore the program and listener's ballot")
	}
}
