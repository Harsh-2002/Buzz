// Package jellyfin is a deliberately small, read-only Jellyfin client.
//
// It sends GET requests only, keeps the credential in the Authorization
// header, refuses redirects, bounds response sizes, and never exposes the
// token through its API. Callers resolve radio IDs to catalog-approved
// Jellyfin IDs before building item requests.
package jellyfin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
)

const (
	// DefaultTimeout is used when Options does not supply an HTTP client or a
	// timeout.
	DefaultTimeout = 15 * time.Second
	// DefaultPageSize is the catalog page size used when zero is requested.
	DefaultPageSize = 200
	// MaxPageSize bounds a single catalog response.
	MaxPageSize = 500

	maxJSONBody = 8 << 20
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Options configures a Client. A library ID or AllAudio must be selected, but
// not both.
type Options struct {
	BaseURL        string
	APIKey         secret.Value
	InstallationID string
	UserID         string
	LibraryID      string
	AllAudio       bool
	ClientName     string
	DeviceName     string
	Version        string
	AllowHTTP      bool
	Timeout        time.Duration
	// HTTPClient is optional. When supplied it is copied; redirects remain
	// disabled regardless of its CheckRedirect policy.
	HTTPClient *http.Client
}

// Client is a read-only Jellyfin API client.
type Client struct {
	base           *url.URL
	apiKey         secret.Value
	installationID string
	userID         string
	libraryID      string
	allAudio       bool
	clientName     string
	deviceName     string
	version        string
	http           *http.Client
	streamHTTP     *http.Client
}

// New validates options and builds a client. It performs no network I/O.
func New(options Options) (*Client, error) {
	base, err := parseBaseURL(options.BaseURL, options.AllowHTTP)
	if err != nil {
		return nil, err
	}
	if options.APIKey.IsZero() {
		return nil, errors.New("jellyfin: API credential is required")
	}
	if err := validateHeaderValue("credential", options.APIKey.Reveal()); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(options.InstallationID) {
		return nil, errors.New("jellyfin: installation ID is invalid")
	}
	if options.UserID != "" && !idPattern.MatchString(options.UserID) {
		return nil, errors.New("jellyfin: user ID is invalid")
	}
	if options.LibraryID != "" && !idPattern.MatchString(options.LibraryID) {
		return nil, errors.New("jellyfin: library ID is invalid")
	}
	if options.AllAudio && options.LibraryID != "" {
		return nil, errors.New("jellyfin: all-audio mode and a library ID are mutually exclusive")
	}
	if !options.AllAudio && options.LibraryID == "" {
		return nil, errors.New("jellyfin: a library ID or all-audio mode is required")
	}

	clientName := defaultString(options.ClientName, "Radio")
	deviceName := defaultString(options.DeviceName, "Station")
	version := defaultString(options.Version, "dev")
	for name, value := range map[string]string{
		"client name": clientName,
		"device name": deviceName,
		"version":     version,
	} {
		if err := validateHeaderValue(name, value); err != nil {
			return nil, err
		}
	}

	timeout := options.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	httpClient := buildHTTPClient(options.HTTPClient, timeout)
	streamClient := buildHTTPClient(nil, 90*time.Second)

	return &Client{
		base:           base,
		apiKey:         options.APIKey,
		installationID: options.InstallationID,
		userID:         options.UserID,
		libraryID:      options.LibraryID,
		allAudio:       options.AllAudio,
		clientName:     clientName,
		deviceName:     deviceName,
		version:        version,
		http:           httpClient,
		streamHTTP:     streamClient,
	}, nil
}

func parseBaseURL(value string, allowHTTP bool) (*url.URL, error) {
	if strings.TrimSpace(value) == "" {
		return nil, errors.New("jellyfin: base URL is required")
	}
	base, err := url.Parse(value)
	if err != nil {
		return nil, errors.New("jellyfin: invalid base URL")
	}
	if base.User != nil {
		return nil, errors.New("jellyfin: base URL must not contain user information")
	}
	if base.Host == "" || base.Hostname() == "" {
		return nil, errors.New("jellyfin: base URL must include a host")
	}
	if base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("jellyfin: base URL must not contain a query or fragment")
	}
	switch strings.ToLower(base.Scheme) {
	case "https":
	case "http":
		if !allowHTTP {
			return nil, errors.New("jellyfin: plaintext HTTP requires explicit opt-in")
		}
	default:
		return nil, fmt.Errorf("jellyfin: unsupported URL scheme %q", base.Scheme)
	}
	base.Path = strings.TrimRight(base.Path, "/")
	base.RawPath = ""
	return base, nil
}

func buildHTTPClient(supplied *http.Client, timeout time.Duration) *http.Client {
	if supplied != nil {
		copied := *supplied
		copied.CheckRedirect = noRedirects
		if copied.Timeout == 0 {
			copied.Timeout = timeout
		}
		return &copied
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Do not inherit ambient proxy settings; the upstream is a fixed origin.
	transport.Proxy = nil
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: noRedirects,
	}
}

func noRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// net/http includes the full upstream URL in transport errors. Preserve
// cancellation and timeout checks without logging request URLs.
func unwrapRequestError(err error) error {
	var transport *url.Error
	if errors.As(err, &transport) {
		return transport.Err
	}
	return err
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func validateHeaderValue(name, value string) error {
	if value == "" {
		return fmt.Errorf("jellyfin: %s is empty", name)
	}
	for _, r := range value {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return fmt.Errorf("jellyfin: %s contains characters unsafe for the authorization header", name)
		}
	}
	return nil
}

func (c *Client) endpoint(parts ...string) *url.URL {
	u := *c.base
	path := strings.TrimRight(u.Path, "/")
	for _, part := range parts {
		path += "/" + part
	}
	u.Path = path
	u.RawPath = ""
	return &u
}

func (c *Client) authorization() string {
	return fmt.Sprintf(
		`MediaBrowser Client="%s", Device="%s", DeviceId="radio-%s", Version="%s", Token="%s"`,
		c.clientName,
		c.deviceName,
		c.installationID,
		c.version,
		c.apiKey.Reveal(),
	)
}

func (c *Client) newRequest(ctx context.Context, u *url.URL, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("jellyfin: build request: %w", unwrapRequestError(err))
	}
	req.Header.Set("Authorization", c.authorization())
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "Radio/"+c.version)
	return req, nil
}

// PublicSystemInfo is the unauthenticated diagnostic payload.
type PublicSystemInfo struct {
	ID                     string `json:"Id"`
	ServerName             string `json:"ServerName"`
	Version                string `json:"Version"`
	OperatingSystem        string `json:"OperatingSystem"`
	ProductName            string `json:"ProductName"`
	StartupWizardCompleted bool   `json:"StartupWizardCompleted"`
}

// SystemInfoPublic fetches GET /System/Info/Public.
func (c *Client) SystemInfoPublic(ctx context.Context) (*PublicSystemInfo, error) {
	u := c.endpoint("System", "Info", "Public")
	var info PublicSystemInfo
	if err := c.getJSON(ctx, "system info", u, "application/json", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// ListItemsOptions selects a catalog page. Zero Limit uses DefaultPageSize.
type ListItemsOptions struct {
	StartIndex int
	Limit      int
}

// ItemsPage is a page of Jellyfin audio items.
type ItemsPage struct {
	Items            []Item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
	StartIndex       int    `json:"StartIndex"`
}

// Item is the bounded subset of Jellyfin's BaseItemDto used by catalog sync.
type Item struct {
	ID                   string            `json:"Id"`
	Name                 string            `json:"Name"`
	SortName             string            `json:"SortName"`
	AlbumID              string            `json:"AlbumId"`
	Album                string            `json:"Album"`
	AlbumArtist          string            `json:"AlbumArtist"`
	AlbumArtists         []NameID          `json:"AlbumArtists"`
	ArtistItems          []NameID          `json:"ArtistItems"`
	Artists              []string          `json:"Artists"`
	Genres               []string          `json:"Genres"`
	ImageTags            map[string]string `json:"ImageTags"`
	AlbumPrimaryImageTag string            `json:"AlbumPrimaryImageTag"`
	RunTimeTicks         int64             `json:"RunTimeTicks"`
	Etag                 string            `json:"Etag"`
	DateLastSaved        string            `json:"DateLastSaved"`
	MediaSources         []MediaSource     `json:"MediaSources"`
}

// NameID is a Jellyfin name/ID pair.
type NameID struct {
	Name string `json:"Name"`
	ID   string `json:"Id"`
}

// MediaSource is the subset of a Jellyfin media source used for revisions.
type MediaSource struct {
	ID           string `json:"Id"`
	Container    string `json:"Container"`
	Size         int64  `json:"Size"`
	RunTimeTicks int64  `json:"RunTimeTicks"`
	ETag         string `json:"ETag"`
}

// ListItems fetches one page from GET /Items using the fixed audio catalog
// query. It does not accept caller-supplied Jellyfin filters.
func (c *Client) ListItems(ctx context.Context, options ListItemsOptions) (*ItemsPage, error) {
	if options.StartIndex < 0 {
		return nil, errors.New("jellyfin: start index must not be negative")
	}
	limit := options.Limit
	if limit == 0 {
		limit = DefaultPageSize
	}
	if limit < 1 || limit > MaxPageSize {
		return nil, fmt.Errorf("jellyfin: page limit must be between 1 and %d", MaxPageSize)
	}

	query := url.Values{}
	if !c.allAudio {
		query.Set("parentId", c.libraryID)
	}
	query.Set("recursive", "true")
	query.Set("includeItemTypes", "Audio")
	query.Set("fields", "Genres,DateLastSaved,MediaSources,ArtistItems,AlbumArtists,ImageTags,AlbumPrimaryImageTag")
	query.Set("sortBy", "SortName")
	query.Set("sortOrder", "Ascending")
	query.Set("startIndex", fmt.Sprintf("%d", options.StartIndex))
	query.Set("limit", fmt.Sprintf("%d", limit))
	query.Set("enableImages", "true")
	query.Set("enableUserData", "false")
	query.Set("enableTotalRecordCount", "true")
	if c.userID != "" {
		query.Set("userId", c.userID)
	}

	u := c.endpoint("Items")
	u.RawQuery = query.Encode()
	var page ItemsPage
	if err := c.getJSON(ctx, "list items", u, "application/json", &page); err != nil {
		return nil, err
	}
	if page.TotalRecordCount < 0 {
		return nil, errors.New("jellyfin: list items returned a negative total")
	}
	if len(page.Items) > limit {
		return nil, fmt.Errorf("jellyfin: list items returned %d items for limit %d", len(page.Items), limit)
	}
	return &page, nil
}

func (c *Client) getJSON(ctx context.Context, operation string, u *url.URL, accept string, out any) error {
	req, err := c.newRequest(ctx, u, accept)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("jellyfin: %s: %w", operation, unwrapRequestError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		return &StatusError{Operation: operation, StatusCode: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err != nil {
		return fmt.Errorf("jellyfin: %s: read response: %w", operation, err)
	}
	if len(body) > maxJSONBody {
		return fmt.Errorf("jellyfin: %s: response exceeds %d bytes", operation, maxJSONBody)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("jellyfin: %s: decode response: %w", operation, err)
	}
	return nil
}

// StatusError describes a non-2xx Jellyfin response without retaining its
// body, which can contain library details.
type StatusError struct {
	Operation  string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("jellyfin: %s: unexpected status %d", e.Operation, e.StatusCode)
}

// Unauthorized reports credential rejection.
func (e *StatusError) Unauthorized() bool {
	return e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden
}

// Retryable reports transient upstream or rate-limit statuses.
func (e *StatusError) Retryable() bool {
	return e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= http.StatusInternalServerError
}
