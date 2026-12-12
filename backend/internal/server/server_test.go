package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type pingFunc func(context.Context) error

func (f pingFunc) Ping(ctx context.Context) error { return f(ctx) }

func newServer(t *testing.T, upstream Upstream) *httptest.Server {
	t.Helper()
	s, err := New(Options{DataDir: t.TempDir(), Upstream: upstream})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler())
	t.Cleanup(server.Close)
	return server
}

func TestHealthzIsLivenessOnly(t *testing.T) {
	server := newServer(t, nil)
	resp, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" || len(body) != 1 {
		t.Fatalf("body = %#v", body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff = %q", got)
	}
}

func TestReadyzOK(t *testing.T) {
	server := newServer(t, pingFunc(func(context.Context) error { return nil }))
	resp, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var body readyResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "ok" || body.Checks.Database != "ok" || body.Checks.Jellyfin != "ok" {
		t.Fatalf("body = %+v", body)
	}
}

func TestReadyzDegradedAndNoLeak(t *testing.T) {
	server := newServer(t, pingFunc(func(context.Context) error {
		return errors.New("secret upstream http://10.0.0.5/ApiKey=leak")
	}))
	resp, err := http.Get(server.URL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "10.0.0.5") || strings.Contains(text, "ApiKey") || strings.Contains(text, "secret") {
		t.Fatalf("readiness leaked upstream detail: %s", text)
	}
	var body readyResponse
	if err := json.Unmarshal([]byte(text), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "degraded" || body.Checks.Jellyfin != "unreachable" {
		t.Fatalf("body = %+v", body)
	}
}

func TestHealthRoutesAreRootOnly(t *testing.T) {
	server := newServer(t, nil)
	for _, path := range []string{"/api/v1/healthz", "/api/v1/readyz", "/healthz/"} {
		resp, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, resp.StatusCode)
		}
	}
	resp, err := http.Post(server.URL+"/healthz", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz status = %d, want 405", resp.StatusCode)
	}
}

func TestUIHandlerNeverReceivesAPIOrHealthPaths(t *testing.T) {
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("UI-SHELL"))
	})
	s, err := New(Options{DataDir: t.TempDir(), UIHandler: ui})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler())
	defer server.Close()

	resp, data := get(t, server.URL+"/library/albums")
	if resp.StatusCode != http.StatusOK || string(data) != "UI-SHELL" {
		t.Fatalf("UI fallback status/body = %d %q", resp.StatusCode, string(data))
	}
	for _, target := range []string{"/api", "/api/unknown", "/api/v1/unknown", "/healthz/", "/readyz/anything"} {
		resp, data = get(t, server.URL+target)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", target, resp.StatusCode)
		}
		if strings.Contains(string(data), "UI-SHELL") {
			t.Fatalf("%s reached the UI", target)
		}
	}
	resp, data = get(t, server.URL+"/healthz")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), `"status":"ok"`) {
		t.Fatalf("health status/body = %d %q", resp.StatusCode, string(data))
	}
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/healthz", nil)
	post, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	post.Body.Close()
	if post.StatusCode != http.StatusMethodNotAllowed && post.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /healthz status = %d", post.StatusCode)
	}
}

func get(t *testing.T, target string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(target)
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

func TestNewRejectsUnusableDataDirectory(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/file"
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{DataDir: file}); err == nil {
		t.Fatal("accepted a regular file as the data directory")
	}
}
