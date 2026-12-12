package jellyfin

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
)

func testJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.Set(0, 0, color.RGBA{R: 180, G: 60, B: 40, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestGetImageValidatesAndRequestsPrimary(t *testing.T) {
	imageBytes := testJPEG(t, 8, 8)
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/Items/item-1/Images/Primary" {
			t.Errorf("path = %q", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("tag") != "tag-1" || query.Get("maxWidth") != "768" ||
			query.Get("maxHeight") != "512" || query.Get("format") != "Jpg" ||
			query.Get("quality") != "85" {
			t.Errorf("query = %v", query)
		}
		if r.Header.Get("Authorization") != expectedAuthorization() {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBytes)
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, nil)
	body, mime, err := client.GetImage(context.Background(), "item-1", "tag-1", 768, 512)
	if err != nil {
		t.Fatalf("GetImage: %v", err)
	}
	if mime != "image/jpeg" || !bytes.Equal(body, imageBytes) {
		t.Errorf("mime=%q bytes=%d", mime, len(body))
	}
	if requests != 1 {
		t.Errorf("requests = %d", requests)
	}
}

func TestGetImageRejectsInvalidAndOversized(t *testing.T) {
	oversized := testPNG(t, 4097, 1)
	cases := []struct {
		name string
		body []byte
	}{
		{name: "invalid", body: []byte("not an image")},
		{name: "oversized", body: oversized},
		{name: "gif", body: []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(tt.body)
			}))
			defer server.Close()
			client, err := New(Options{
				BaseURL: server.URL, APIKey: secret.New("token"), InstallationID: "image-test",
				LibraryID: "library", AllowHTTP: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := client.GetImage(context.Background(), "item-1", "", 768, 768); err == nil {
				t.Fatal("invalid image was accepted")
			}
		})
	}
}

func TestGetImagePNG(t *testing.T) {
	body := testPNG(t, 10, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer server.Close()
	client, err := New(Options{
		BaseURL: server.URL, APIKey: secret.New("token"), InstallationID: "image-test",
		LibraryID: "library", AllowHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, mime, err := client.GetImage(context.Background(), "item-1", "", 768, 768)
	if err != nil {
		t.Fatal(err)
	}
	if mime != "image/png" || !bytes.Equal(got, body) {
		t.Errorf("mime=%q", mime)
	}
}
