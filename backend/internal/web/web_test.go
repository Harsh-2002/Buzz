package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func testDist() fstest.MapFS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("INDEX-SHELL")},
		"200.html":   &fstest.MapFile{Data: []byte("SPA-FALLBACK")},
		"_app/immutable/app.js": &fstest.MapFile{
			Data: []byte("console.log('music')"),
		},
		"_app/immutable/app.css": &fstest.MapFile{
			Data: []byte("body{color:#fff}"),
		},
		"manifest.webmanifest": &fstest.MapFile{
			Data: []byte(`{"name":"Music"}`),
		},
		"icons/icon.png": &fstest.MapFile{Data: []byte("PNG")},
	}
}

func serve(t *testing.T, handler http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func TestRootAndClientFallback(t *testing.T) {
	handler := newHandler(testDist())
	root := serve(t, handler, http.MethodGet, "/")
	if root.Code != http.StatusOK || root.Body.String() != "INDEX-SHELL" {
		t.Fatalf("root status/body = %d %q", root.Code, root.Body.String())
	}
	if got := root.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("root content type = %q", got)
	}
	if got := root.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("root cache control = %q", got)
	}
	if csp := root.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") ||
		!strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("root CSP = %q", csp)
	}

	for _, target := range []string{"/library/albums", "/album/alb-1", "/listen"} {
		recorder := serve(t, handler, http.MethodGet, target)
		if recorder.Code != http.StatusOK || recorder.Body.String() != "SPA-FALLBACK" {
			t.Fatalf("%s status/body = %d %q", target, recorder.Code, recorder.Body.String())
		}
	}
}

func TestFallbackFallsBackToIndexWithout200(t *testing.T) {
	handler := newHandler(fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("INDEX-SHELL")},
	})
	recorder := serve(t, handler, http.MethodGet, "/library/liked")
	if recorder.Code != http.StatusOK || recorder.Body.String() != "INDEX-SHELL" {
		t.Fatalf("status/body = %d %q", recorder.Code, recorder.Body.String())
	}
}

func TestAssetsUseProperMIMEAndNeverUseShell(t *testing.T) {
	handler := newHandler(testDist())
	cases := []struct {
		target string
		want   string
	}{
		{"/_app/immutable/app.js", "text/javascript; charset=utf-8"},
		{"/_app/immutable/app.css", "text/css; charset=utf-8"},
		{"/manifest.webmanifest", "application/manifest+json"},
		{"/icons/icon.png", "image/png"},
	}
	for _, tc := range cases {
		recorder := serve(t, handler, http.MethodGet, tc.target)
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.target, recorder.Code)
		}
		if got := recorder.Header().Get("Content-Type"); got != tc.want {
			t.Fatalf("%s content type = %q, want %q", tc.target, got, tc.want)
		}
	}
	immutable := serve(t, handler, http.MethodGet, "/_app/immutable/app.js")
	if got := immutable.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("immutable cache control = %q", got)
	}
	for _, target := range []string{"/_app/immutable/missing.js", "/icons/missing.png", "/favicon.ico"} {
		recorder := serve(t, handler, http.MethodGet, target)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", target, recorder.Code)
		}
		if strings.Contains(recorder.Body.String(), "SPA-FALLBACK") {
			t.Fatalf("%s served the SPA shell", target)
		}
	}
}

func TestCompressesCompressibleAssetsWhenAccepted(t *testing.T) {
	handler := newHandler(testDist())
	cases := []struct {
		target string
		want   string
	}{
		{"/", "INDEX-SHELL"},
		{"/library/albums", "SPA-FALLBACK"},
		{"/_app/immutable/app.js", "console.log('music')"},
		{"/_app/immutable/app.css", "body{color:#fff}"},
		{"/manifest.webmanifest", `{"name":"Music"}`},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)

		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.target, recorder.Code)
		}
		if got := recorder.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("%s content encoding = %q, want gzip", tc.target, got)
		}
		if got := recorder.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("%s Vary = %q", tc.target, got)
		}
		if got := recorder.Header().Get("Content-Length"); got != "" {
			t.Fatalf("%s content length = %q, want empty for compressed response", tc.target, got)
		}
		reader, err := gzip.NewReader(recorder.Body)
		if err != nil {
			t.Fatalf("%s gzip reader: %v", tc.target, err)
		}
		body, err := io.ReadAll(reader)
		if err != nil {
			t.Fatalf("%s gzip read: %v", tc.target, err)
		}
		if err := reader.Close(); err != nil {
			t.Fatalf("%s gzip close: %v", tc.target, err)
		}
		if string(body) != tc.want {
			t.Fatalf("%s body = %q, want %q", tc.target, string(body), tc.want)
		}
	}

	// A non-compressible asset stays uncompressed even when gzip is accepted.
	req := httptest.NewRequest(http.MethodGet, "/icons/icon.png", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if got := recorder.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("icon content encoding = %q, want uncompressed", got)
	}

	// Clients that do not accept gzip keep the existing identity response.
	recorder = serve(t, handler, http.MethodGet, "/")
	if got := recorder.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("identity content encoding = %q", got)
	}
	if recorder.Body.String() != "INDEX-SHELL" {
		t.Fatalf("identity body = %q", recorder.Body.String())
	}
	if got := recorder.Header().Get("Vary"); got != "Accept-Encoding" {
		t.Fatalf("identity Vary = %q", got)
	}
}

func TestServesIdentityForRangeAndDeclinedGzip(t *testing.T) {
	handler := newHandler(testDist())
	for _, tc := range []struct {
		encoding  string
		byteRange string
		status    int
	}{
		{encoding: "*;q=1, gzip; q=0.000", status: http.StatusOK},
		{encoding: "gzip", byteRange: "bytes=0-3", status: http.StatusPartialContent},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Accept-Encoding", tc.encoding)
		req.Header.Set("Range", tc.byteRange)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != tc.status || recorder.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%q with range %q: status %d, encoding %q", tc.encoding, tc.byteRange, recorder.Code, recorder.Header().Get("Content-Encoding"))
		}
	}
}

func TestReservedPathsNeverServeHTML(t *testing.T) {
	handler := newHandler(testDist())
	for _, target := range []string{
		"/api", "/api/", "/api/v1/state", "/api/v1/tracks/trk-101/stream",
		"/healthz", "/healthz/", "/healthz/anything",
		"/readyz", "/readyz/", "/readyz/anything",
	} {
		recorder := serve(t, handler, http.MethodGet, target)
		if recorder.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", target, recorder.Code)
		}
		if strings.Contains(recorder.Body.String(), "INDEX-SHELL") || strings.Contains(recorder.Body.String(), "SPA-FALLBACK") {
			t.Fatalf("%s served HTML", target)
		}
	}
}

func TestMethodsAndHiddenFiles(t *testing.T) {
	handler := newHandler(testDist())
	recorder := serve(t, handler, http.MethodPost, "/library")
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", recorder.Code)
	}
	hidden := fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte("INDEX-SHELL")},
		".gitkeep":   &fstest.MapFile{Data: []byte("x")},
	}
	recorder = serve(t, newHandler(hidden), http.MethodGet, "/.gitkeep")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("hidden status = %d, want 404", recorder.Code)
	}
}

func TestMarkerOnlyBuildIsNotBuilt(t *testing.T) {
	dist := fstest.MapFS{".gitkeep": &fstest.MapFile{Data: []byte("placeholder")}}
	if built(dist) {
		t.Fatal("marker-only dist reported built")
	}
	handler := newHandler(dist)
	for _, target := range []string{"/", "/library", "/_app/immutable/app.js"} {
		recorder := serve(t, handler, http.MethodGet, target)
		if recorder.Code != http.StatusServiceUnavailable && recorder.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 503 or 404", target, recorder.Code)
		}
	}
}

func TestBuiltShells(t *testing.T) {
	if !built(fstest.MapFS{"200.html": &fstest.MapFile{}}) {
		t.Fatal("fallback-only dist did not report built")
	}
	if !built(fstest.MapFS{"index.html": &fstest.MapFile{}}) {
		t.Fatal("index-only dist did not report built")
	}
	handler := newHandler(fstest.MapFS{
		"200.html": &fstest.MapFile{Data: []byte("SPA-FALLBACK")},
	})
	recorder := serve(t, handler, http.MethodGet, "/")
	if recorder.Code != http.StatusOK || recorder.Body.String() != "SPA-FALLBACK" {
		t.Fatalf("fallback-only root = %d %q", recorder.Code, recorder.Body.String())
	}
}
