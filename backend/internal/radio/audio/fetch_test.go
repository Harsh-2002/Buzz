package audio

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
)

func TestUniversalFetcherReturnsAACFixture(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/Audio/item-1/universal" {
			t.Errorf("path = %q", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("audioCodec") != "aac" ||
			query.Get("transcodingContainer") != "aac" ||
			query.Get("maxStreamingBitrate") != "160000" ||
			query.Get("maxAudioChannels") != "2" ||
			query.Get("maxAudioSampleRate") != "44100" {
			t.Errorf("query = %v", query)
		}
		w.Header().Set("Content-Type", "audio/aac")
		_, _ = w.Write(adtsStream(90, false))
	}))
	defer server.Close()

	client, err := jellyfin.New(jellyfin.Options{
		BaseURL:        server.URL,
		APIKey:         secret.New("token"),
		InstallationID: "audio-test",
		LibraryID:      "library",
		AllowHTTP:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	fetcher, err := NewUniversalFetcher(client)
	if err != nil {
		t.Fatal(err)
	}
	body, err := fetcher.Fetch(context.Background(), ProfileAAC, "item-1")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, err := ParseAAC(body, Limits{}); err != nil {
		t.Fatalf("fixture did not parse: %v", err)
	}
	if requests != 1 {
		t.Errorf("requests = %d", requests)
	}
}
