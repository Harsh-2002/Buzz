package api_test

import (
	"io"
	"net/http"
	"testing"
)

func TestArtworkVisibilityAndConditionalGET(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	resp, data := h.do(http.MethodGet, "/api/v1/art/alb-1?w=320&v=tag-alb-1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album art status = %d", resp.StatusCode)
	}
	if resp.Header.Get("Content-Type") != "image/png" || len(data) == 0 {
		t.Fatalf("album art type=%q bytes=%d", resp.Header.Get("Content-Type"), len(data))
	}
	etag := resp.Header.Get("ETag")
	if etag == "" || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("art headers = %v", resp.Header)
	}
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+"/api/v1/art/alb-1?w=320&v=tag-alb-1", nil)
	req.Header.Set("If-None-Match", etag)
	cond, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cond.Body.Close()
	if cond.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional art status = %d, want 304", cond.StatusCode)
	}
	resp, data = h.do(http.MethodHead, "/api/v1/art/alb-1?w=640", "", nil)
	if resp.StatusCode != http.StatusOK || len(data) != 0 {
		t.Fatalf("HEAD art status=%d bytes=%d", resp.StatusCode, len(data))
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/art/alb-4", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing art status = %d, want 404", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/art/art-1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("artist art status = %d", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/art/trk-101", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("track art status = %d", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodGet, "/api/v1/art/alb-1?w=999", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid width status = %d, want 400", resp.StatusCode)
	}

	b := newHarness(t)
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, _ = b.do(http.MethodGet, "/api/v1/art/alb-5", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden art status = %d, want 404", resp.StatusCode)
	}
}

func TestArtworkBodyIsBoundedAndReadable(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")
	req, _ := http.NewRequest(http.MethodGet, h.server.URL+"/api/v1/art/art-1?w=1024", nil)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || len(data) > 8<<20 {
		t.Fatalf("art status=%d bytes=%d", resp.StatusCode, len(data))
	}
}
