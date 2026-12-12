package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/app"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

// newMultiLibraryHarness fronts the fake Jellyfin and rewrites /UserViews to the
// given music views. "jf-lib-music" is the real library (it holds the fixture
// tracks); any other ID is an empty library, as the fake treats an unknown parent.
func newMultiLibraryHarness(t *testing.T, views []map[string]any) *harness {
	t.Helper()
	fixture := newHarness(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/UserViews" {
			fixture.app.FixtureHandler.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		fixture.app.FixtureHandler.ServeHTTP(recorder, r)
		if recorder.Code != http.StatusOK {
			w.WriteHeader(recorder.Code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Items": views, "TotalRecordCount": len(views), "StartIndex": 0,
		})
	}))
	t.Cleanup(upstream.Close)
	service, err := app.New(config.Config{
		DataDir: t.TempDir(), JellyfinURL: upstream.URL, PublicOrigin: testOrigin,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	server := httptest.NewTLSServer(service.Handler)
	t.Cleanup(server.Close)
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	return &harness{t: t, app: service, server: server, client: client, origin: testOrigin}
}

func musicView(id, name string) map[string]any {
	return map[string]any{"Id": id, "Name": name, "CollectionType": "music", "Type": "CollectionFolder", "IsFolder": true}
}

type libraryInfo struct {
	Library *struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		TrackCount int    `json:"trackCount"`
	} `json:"library"`
}

func (h *harness) libraryInfo() libraryInfo {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/library", "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("library = %d: %s", resp.StatusCode, data)
	}
	var info libraryInfo
	if err := json.Unmarshal(data, &info); err != nil {
		h.t.Fatal(err)
	}
	return info
}

// An account that sees several Music libraries gets one catalog, chosen by a
// fixed rule, instead of 409 multiple_music_libraries.
func TestSeveralMusicLibrariesAreChosenAutomatically(t *testing.T) {
	for _, tc := range []struct {
		name     string
		views    []map[string]any
		wantName string
	}{
		{"one library", []map[string]any{musicView("jf-lib-music", "Music")}, "Music"},
		{"the one named Music wins, in any case and any position", []map[string]any{
			musicView("jf-empty-1", "Archive"), musicView("jf-lib-music", "music"), musicView("jf-empty-2", "Live"),
		}, "music"},
		{"none named Music: the first in Jellyfin's order", []map[string]any{
			musicView("jf-lib-music", "Studio"), musicView("jf-empty-1", "Archive"),
		}, "Studio"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newMultiLibraryHarness(t, tc.views)
			h.login("Demo A", "fixture-usr-a", "device-a")
			info := h.libraryInfo()
			if info.Library == nil || info.Library.Name != tc.wantName || info.Library.TrackCount == 0 {
				t.Fatalf("library = %+v, want %q with tracks", info.Library, tc.wantName)
			}
			if state := h.authState(); state.Library == nil || state.Library.Name != tc.wantName {
				t.Fatalf("auth state library = %+v, want %q", state.Library, tc.wantName)
			}
			if resp, data := h.do(http.MethodGet, "/api/v1/albums?limit=5", "", nil); resp.StatusCode != http.StatusOK {
				t.Fatalf("albums = %d: %s", resp.StatusCode, data)
			}
		})
	}
}
