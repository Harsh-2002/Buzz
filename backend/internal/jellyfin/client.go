// Package jellyfin contains the small, allowlisted upstream client used by
// Phase 0 readiness checks. Catalog and authentication clients arrive in Phase
// 1 behind the same base URL and no-redirect policy.
package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// MaxJSONBody bounds a public metadata response. Catalog responses use a
	// larger bound in Phase 1, but readiness never needs one.
	MaxJSONBody = 1 << 20
	// UserAgent identifies this client without revealing deployment details.
	UserAgent = "Music/0.1"
)

var (
	ErrNotConfigured = errors.New("jellyfin is not configured")
	ErrUnreachable   = errors.New("jellyfin is unreachable")
	ErrBadResponse   = errors.New("jellyfin returned an unusable response")
)

// Client is a read-only Jellyfin HTTP client with a fixed base URL. It refuses
// redirects and never logs a request URL, token, or body.
type Client struct {
	baseURL *url.URL
	http    *http.Client
	stream  *http.Client
}

// New validates rawURL and returns a client. The base URL is deployment
// configuration; callers must not accept it from a browser request.
func New(rawURL string) (*Client, error) {
	base, err := ParseBaseURL(rawURL)
	if err != nil {
		return nil, err
	}
	baseTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		baseTransport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	}
	transport := baseTransport.Clone()
	transport.ResponseHeaderTimeout = 5 * time.Second
	transport.MaxResponseHeaderBytes = 64 << 10
	streamTransport := transport.Clone()
	streamTransport.ResponseHeaderTimeout = 15 * time.Second
	return &Client{
		baseURL: base,
		http: &http.Client{
			Transport: transport,
			Timeout:   8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		stream: &http.Client{
			Transport: streamTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// ParseBaseURL accepts an absolute HTTP(S) base URL with no credentials,
// query, or fragment.
func ParseBaseURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("invalid Jellyfin URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("Jellyfin URL must use http or https")
	}
	if u.Host == "" {
		return nil, errors.New("Jellyfin URL must include a host")
	}
	if u.User != nil {
		return nil, errors.New("Jellyfin URL must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("Jellyfin URL must not contain a query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// Endpoint resolves one fixed, allowlisted path below the configured base.
func (c *Client) Endpoint(path string) string {
	if c == nil || c.baseURL == nil {
		return ""
	}
	return c.baseURL.JoinPath(strings.TrimPrefix(path, "/")).String()
}

type publicSystemInfo struct {
	ID      string `json:"Id"`
	Name    string `json:"ServerName"`
	Version string `json:"Version"`
}

// Ping verifies that the configured Jellyfin server answers its public system
// endpoint. It deliberately returns only a sentinel error: readiness must not
// expose upstream text, version detail, or a URL.
func (c *Client) Ping(ctx context.Context) error {
	if c == nil || c.baseURL == nil {
		return ErrNotConfigured
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint("/System/Info/Public"), nil)
	if err != nil {
		return ErrBadResponse
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrUnreachable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrBadResponse
	}
	limited := io.LimitReader(resp.Body, MaxJSONBody+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return ErrBadResponse
	}
	if len(body) > MaxJSONBody {
		return ErrBadResponse
	}
	var info publicSystemInfo
	if err := json.Unmarshal(body, &info); err != nil || info.ID == "" {
		return ErrBadResponse
	}
	return nil
}
