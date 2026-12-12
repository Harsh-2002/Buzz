package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const (
	// TargetBitrate is the shared AAC/MP3 normalization bitrate.
	TargetBitrate = 160000
	// TargetSampleRate is the station's sample rate.
	TargetSampleRate = 44100
	// TargetChannels is the shared stereo channel count.
	TargetChannels = 2
)

// Profile is a normalized rendition requested from Jellyfin.
type Profile string

const (
	// ProfileAAC is the default AAC-LC rendition.
	ProfileAAC Profile = "aac"
	// ProfileMP3 is the compatibility rendition.
	ProfileMP3 Profile = "mp3"
)

// MIME returns the expected response content type for the profile.
func (p Profile) MIME() (string, error) {
	switch p {
	case ProfileAAC:
		return "audio/aac", nil
	case ProfileMP3:
		return "audio/mpeg", nil
	default:
		return "", fmt.Errorf("jellyfin: unsupported audio profile %q", p)
	}
}

func (p Profile) valid() bool {
	_, err := p.MIME()
	return err == nil
}

// UniversalURL builds the normalization URL for /Audio/{id}/universal. It does
// not execute the request and never places the credential in the URL.
func (c *Client) UniversalURL(profile Profile, itemID string) (string, error) {
	if !profile.valid() {
		return "", fmt.Errorf("jellyfin: unsupported audio profile %q", profile)
	}
	if !idPattern.MatchString(itemID) {
		return "", errors.New("jellyfin: item ID is invalid")
	}

	query := url.Values{}
	query.Set("deviceId", "radio-"+c.installationID+"-"+string(profile))
	query.Set("audioCodec", string(profile))
	query.Set("audioBitRate", fmt.Sprintf("%d", TargetBitrate))
	query.Set("maxStreamingBitrate", fmt.Sprintf("%d", TargetBitrate))
	query.Set("maxAudioChannels", fmt.Sprintf("%d", TargetChannels))
	query.Set("transcodingAudioChannels", fmt.Sprintf("%d", TargetChannels))
	query.Set("maxAudioSampleRate", fmt.Sprintf("%d", TargetSampleRate))
	query.Set("transcodingContainer", string(profile))
	query.Set("transcodingProtocol", "http")
	query.Set("enableAudioVbrEncoding", "false")
	query.Set("enableRemoteMedia", "false")
	query.Set("enableRedirection", "false")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}

	u := c.endpoint("Audio", itemID, "universal")
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// UniversalRequest builds the authenticated GET request for a normalized
// rendition. The caller owns the response body and must stream and validate it
// with the codec-specific pipeline.
func (c *Client) UniversalRequest(ctx context.Context, profile Profile, itemID string) (*http.Request, error) {
	rawURL, err := c.UniversalURL(profile, itemID)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("jellyfin: parse universal URL: %w", unwrapRequestError(err))
	}
	mime, err := profile.MIME()
	if err != nil {
		return nil, err
	}
	return c.newRequest(ctx, u, mime)
}

// UniversalResponse performs the normalization GET with the streaming client
// (longer total deadline, no redirects). The caller must close the body.
func (c *Client) UniversalResponse(ctx context.Context, profile Profile, itemID string) (*http.Response, error) {
	req, err := c.UniversalRequest(ctx, profile, itemID)
	if err != nil {
		return nil, err
	}
	resp, err := c.streamHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jellyfin: universal stream: %w", unwrapRequestError(err))
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		resp.Body.Close()
		return nil, &StatusError{Operation: "universal", StatusCode: resp.StatusCode}
	}
	return resp, nil
}
