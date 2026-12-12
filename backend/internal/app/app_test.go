package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/config"
)

func seedPath(t *testing.T) string {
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

func TestWithoutUpstreamDegrades(t *testing.T) {
	service, err := New(config.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if service.FixtureActive() {
		t.Fatal("fixture upstream started without explicit config")
	}
	server := httptest.NewServer(service.Handler)
	defer server.Close()

	resp, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}
	resp, err = http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d, want 503", resp.StatusCode)
	}
	var body struct {
		Status string `json:"status"`
		Checks struct {
			Database string `json:"database"`
			Jellyfin string `json:"jellyfin"`
		} `json:"checks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "degraded" || body.Checks.Database != "ok" || body.Checks.Jellyfin != "unreachable" {
		t.Fatalf("ready body = %+v", body)
	}
}

func TestExplicitFixtureModeIsReady(t *testing.T) {
	service, err := New(config.Config{
		DataDir:     t.TempDir(),
		Fixtures:    true,
		FixtureSeed: seedPath(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if !service.FixtureActive() {
		t.Fatal("fixture upstream was not started")
	}
	server := httptest.NewServer(service.Handler)
	defer server.Close()

	resp, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readyz = %d, want 200", resp.StatusCode)
	}
}

func TestFixtureModeWithMissingSeedFails(t *testing.T) {
	if _, err := New(config.Config{
		DataDir:     t.TempDir(),
		Fixtures:    true,
		FixtureSeed: filepath.Join(t.TempDir(), "missing.json"),
	}); err == nil {
		t.Fatal("fixture mode accepted a missing seed")
	}
}

func TestNoFixturePathIsReadWithoutExplicitMode(t *testing.T) {
	// A seed-looking path in config is ignored only when fixtures are off. The
	// config package rejects this combination earlier, but app.New remains
	// safe if called directly.
	service, err := New(config.Config{DataDir: t.TempDir(), FixtureSeed: seedPath(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if service.FixtureActive() {
		t.Fatal("fixture upstream started without Fixtures=true")
	}
	server := httptest.NewServer(service.Handler)
	defer server.Close()
	resp, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz = %d, want 503", resp.StatusCode)
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatal("readiness returned HTML")
	}
}
