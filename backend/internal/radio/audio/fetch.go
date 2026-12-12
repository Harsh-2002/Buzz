package audio

import (
	"context"
	"fmt"
	"io"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
)

const maxRenditionBytes = 32 << 20

// UniversalFetcher reads a normalized rendition from Jellyfin /universal.
type UniversalFetcher struct {
	client *jellyfin.Client
}

// NewUniversalFetcher wraps the existing Jellyfin client.
func NewUniversalFetcher(client *jellyfin.Client) (*UniversalFetcher, error) {
	if client == nil {
		return nil, fmt.Errorf("audio: Jellyfin client is required")
	}
	return &UniversalFetcher{client: client}, nil
}

// Fetch retrieves one complete rendition. The caller parses and caches it; it
// must not issue one fetch per listener.
func (f *UniversalFetcher) Fetch(ctx context.Context, profile Profile, itemID string) ([]byte, error) {
	resp, err := f.client.UniversalResponse(ctx, jellyfin.Profile(profile), itemID)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRenditionBytes+1))
	if err != nil {
		return nil, fmt.Errorf("audio: read rendition: %w", err)
	}
	if len(body) > maxRenditionBytes {
		return nil, fmt.Errorf("audio: rendition exceeds %d bytes", maxRenditionBytes)
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("audio: empty rendition")
	}
	return body, nil
}
