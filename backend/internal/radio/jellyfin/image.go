package jellyfin

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg" // register DecodeConfig decoder
	_ "image/png"  // register DecodeConfig decoder
	"io"
	"net/http"
	"strconv"
)

const (
	maxImageBytes  = 8 << 20
	maxImageSide   = 4096
	maxImagePixels = 16_000_000
)

// GetImage fetches one primary JPEG/PNG image from Jellyfin and validates its
// dimensions. Returned MIME is derived from the decoded bytes, not upstream
// headers.
func (c *Client) GetImage(ctx context.Context, itemID, tag string, maxWidth, maxHeight int) ([]byte, string, error) {
	if !idPattern.MatchString(itemID) {
		return nil, "", fmt.Errorf("jellyfin: invalid image item")
	}
	if maxWidth <= 0 || maxHeight <= 0 {
		return nil, "", fmt.Errorf("jellyfin: invalid image dimensions")
	}
	u := c.endpoint("Items", itemID, "Images", "Primary")
	query := u.Query()
	if tag != "" {
		query.Set("tag", tag)
	}
	query.Set("maxWidth", strconv.Itoa(maxWidth))
	query.Set("maxHeight", strconv.Itoa(maxHeight))
	query.Set("format", "Jpg")
	query.Set("quality", "85")
	u.RawQuery = query.Encode()

	req, err := c.newRequest(ctx, u, "image/jpeg, image/png")
	if err != nil {
		return nil, "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("jellyfin: image fetch failed: %w", unwrapRequestError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		return nil, "", &StatusError{Operation: "image", StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("jellyfin: image read failed: %w", err)
	}
	if len(body) > maxImageBytes {
		return nil, "", fmt.Errorf("jellyfin: image exceeds %d bytes", maxImageBytes)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("jellyfin: image decode failed")
	}
	if config.Width <= 0 || config.Height <= 0 {
		return nil, "", fmt.Errorf("jellyfin: image has invalid dimensions")
	}
	if config.Width > maxImageSide || config.Height > maxImageSide ||
		int64(config.Width)*int64(config.Height) > maxImagePixels {
		return nil, "", fmt.Errorf("jellyfin: image dimensions rejected")
	}
	switch format {
	case "jpeg":
		return body, "image/jpeg", nil
	case "png":
		return body, "image/png", nil
	default:
		return nil, "", fmt.Errorf("jellyfin: unsupported image format")
	}
}
