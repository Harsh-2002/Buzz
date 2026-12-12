package fake

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fixture struct {
	handler *Handler
	server  *httptest.Server
	seed    Seed
}

func newFixture(t *testing.T, opts ...Option) *fixture {
	t.Helper()
	seed := testSeed()
	handler, err := NewHandler(seed, opts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	server := newServerForHandler(t, handler)
	return &fixture{handler: handler, server: server, seed: seed}
}

func newServerForHandler(t *testing.T, handler *Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func testSeed() Seed {
	added := func(day int) time.Time {
		return time.Date(2026, 1, day, 12, 0, 0, 0, time.UTC)
	}
	return Seed{
		Server:  Server{ID: "srv-test", Name: "Jellyfin", Version: "12.4.0"},
		Library: Library{AppID: "lib-test", UpstreamID: "jf-lib", Name: "Music"},
		Users: []User{
			{
				AppID:      "usr-1",
				UpstreamID: "jf-user-1",
				Name:       "Test One",
				Password:   "fixture-usr-1",
				Favorites:  []string{"jf-track-a1"},
				Hidden:     map[string]bool{},
			},
			{
				AppID:      "usr-2",
				UpstreamID: "jf-user-2",
				Name:       "Test Two",
				Password:   "fixture-usr-2",
				Favorites:  []string{"jf-track-b1"},
				Hidden:     map[string]bool{},
			},
		},
		Genres: []Genre{
			{AppID: "gen-a", Name: "Ambient Pop", SourceNames: []string{"Ambient Pop", "ambient pop"}},
			{AppID: "gen-b", Name: "Indie Folk", SourceNames: []string{"Indie Folk"}},
		},
		Artists: []Artist{
			{AppID: "art-a", PersonID: "person-a", ArtistItemID: "artist-a", Name: "Artist A", GenreIDs: []string{"gen-a"}, ArtAlbumAppID: "alb-a"},
			{AppID: "art-b", PersonID: "person-b", ArtistItemID: "artist-b", Name: "Artist B", GenreIDs: []string{"gen-b"}, ArtAlbumAppID: "alb-b"},
			{AppID: "art-h", PersonID: "person-h", ArtistItemID: "artist-h", Name: "Hidden Artist", GenreIDs: []string{"gen-a"}, ArtAlbumAppID: "alb-h"},
		},
		Albums: []Album{
			{AppID: "alb-a", UpstreamID: "jf-alb-a", Title: "Album A", ArtistAppID: "art-a", AlbumArtistID: "jf-albumartist-a", Year: 2024, GenreIDs: []string{"gen-a"}, DiscCount: 1, ArtTag: "tag-a", AddedAt: added(1)},
			{AppID: "alb-b", UpstreamID: "jf-alb-b", Title: "Album B", ArtistAppID: "art-b", AlbumArtistID: "jf-albumartist-b", Year: 2025, GenreIDs: []string{"gen-b"}, DiscCount: 1, ArtTag: "", AddedAt: added(2)},
			{AppID: "alb-h", UpstreamID: "jf-alb-h", Title: "Hidden Album", ArtistAppID: "art-h", AlbumArtistID: "jf-albumartist-h", Year: 2023, GenreIDs: []string{"gen-a"}, DiscCount: 1, ArtTag: "tag-h", AddedAt: added(3), HiddenFor: []string{"jf-user-2"}},
		},
		Tracks: []Track{
			{AppID: "trk-a1", UpstreamID: "jf-track-a1", AlbumAppID: "alb-a", ArtistAppID: "art-a", Title: "Track A1", Disc: 1, No: 1, DurationMs: 1000, GenreIDs: []string{"gen-a"}, Playback: Playback{Container: "mp3", Codec: "mp3", BitrateKbps: 192, SampleRateHz: 44100, Channels: 2, Supported: true, ContentType: "audio/mpeg"}, MediaSourceID: "jf-source-a1"},
			{AppID: "trk-a2", UpstreamID: "jf-track-a2", AlbumAppID: "alb-a", ArtistAppID: "art-a", Title: "Track A2", Disc: 1, No: 2, DurationMs: 2000, GenreIDs: []string{"gen-a"}, Playback: Playback{Container: "mp3", Codec: "mp3", BitrateKbps: 192, SampleRateHz: 44100, Channels: 2, Supported: true, ContentType: "audio/mpeg"}, MediaSourceID: "jf-source-a2"},
			{AppID: "trk-b1", UpstreamID: "jf-track-b1", AlbumAppID: "alb-b", ArtistAppID: "art-b", Title: "Track B1", Disc: 1, No: 1, DurationMs: 1500, GenreIDs: []string{"gen-b"}, Playback: Playback{Container: "mp3", Codec: "mp3", BitrateKbps: 192, SampleRateHz: 44100, Channels: 2, Supported: true, ContentType: "audio/mpeg"}, MediaSourceID: "jf-source-b1"},
			{AppID: "trk-b2", UpstreamID: "jf-track-b2", AlbumAppID: "alb-b", ArtistAppID: "art-b", Title: "Track B2", Disc: 1, No: 2, DurationMs: 1600, GenreIDs: []string{"gen-b"}, Playback: Playback{Container: "m4a", Codec: "alac", BitrateKbps: 900, SampleRateHz: 48000, Channels: 2, Supported: false, ContentType: "audio/mp4"}, MediaSourceID: "jf-source-b2"},
			{AppID: "trk-h1", UpstreamID: "jf-track-h1", AlbumAppID: "alb-h", ArtistAppID: "art-h", Title: "Hidden Track", Disc: 1, No: 1, DurationMs: 1200, GenreIDs: []string{"gen-a"}, Playback: Playback{Container: "mp3", Codec: "mp3", BitrateKbps: 192, SampleRateHz: 44100, Channels: 2, Supported: true, ContentType: "audio/mpeg"}, MediaSourceID: "jf-source-h1"},
		},
	}
}

func (f *fixture) login(t *testing.T, username, password string) (token, userID string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"Username": username, "Pw": password})
	req, err := http.NewRequest(http.MethodPost, f.server.URL+"/Users/AuthenticateByName", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", clientHeader(""))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, want 200", resp.StatusCode)
	}
	var result authResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.AccessToken == "" || result.User.ID == "" {
		t.Fatalf("login result missing token or user: %+v", result)
	}
	return result.AccessToken, result.User.ID
}

func clientHeader(token string) string {
	header := `MediaBrowser Client="Music", Device="test-device", DeviceId="device-1", Version="0.1"`
	if token != "" {
		header += `, Token="` + token + `"`
	}
	return header
}

func do(t *testing.T, method, url, token string, body []byte) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", clientHeader(token))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %s: %v", string(data), err)
	}
	return out
}

func canonicalSeedPath(t *testing.T) string {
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
			if os.Getenv("MUSIC_REQUIRE_FIXTURE_SEED") == "1" {
				t.Fatal("MUSIC_REQUIRE_FIXTURE_SEED=1 but the shared fixture seed is missing")
			}
			t.Skip("shared fixture seed is not present")
		}
		dir = parent
	}
}
