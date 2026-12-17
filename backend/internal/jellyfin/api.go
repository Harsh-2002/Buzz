package jellyfin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	ClientName    = "Music"
	ClientVersion = "0.1.0-phase1"
	DeviceName    = "Music Web"
	maxJSONBytes  = 8 << 20
	maxImageBytes = 8 << 20
)

var (
	ErrUnauthorized   = errors.New("jellyfin unauthorized")
	ErrForbidden      = errors.New("jellyfin forbidden")
	ErrNotFound       = errors.New("jellyfin not found")
	ErrConflict       = errors.New("jellyfin conflict")
	ErrRateLimited    = errors.New("jellyfin rate limited")
	ErrServerStarting = errors.New("jellyfin starting")
	ErrTimeout        = errors.New("jellyfin timeout")
)

type ItemsParams struct {
	UserID           string
	ParentID         string
	Recursive        bool
	IncludeItemTypes string
	SortBy           string
	SortOrder        string
	StartIndex       int
	Limit            int
	SearchTerm       string
	Fields           string
	ItemIDs          []string
}

func authHeader(token, deviceID string) string {
	header := fmt.Sprintf(`MediaBrowser Client="%s", Device="%s", DeviceId="%s", Version="%s"`,
		ClientName, DeviceName, deviceID, ClientVersion)
	if token != "" {
		header += fmt.Sprintf(`, Token="%s"`, token)
	}
	return header
}

func (c *Client) doJSON(ctx context.Context, method, path string, query url.Values, token, deviceID string, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint(path), reader)
	if err != nil {
		return ErrBadResponse
	}
	if query != nil {
		req.URL.RawQuery = query.Encode()
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Authorization", authHeader(token, deviceID))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return classifyNetworkError(err)
	}
	defer resp.Body.Close()
	if err := statusError(resp.StatusCode); err != nil {
		return err
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes+1))
	if err != nil {
		return ErrBadResponse
	}
	if len(data) > maxJSONBytes {
		return ErrBadResponse
	}
	if err := json.Unmarshal(data, out); err != nil {
		return ErrBadResponse
	}
	return nil
}

func classifyNetworkError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimeout
	}
	return ErrUnreachable
}

func statusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		return ErrUnauthorized
	case status == http.StatusForbidden:
		return ErrForbidden
	case status == http.StatusNotFound:
		return ErrNotFound
	case status == http.StatusConflict:
		return ErrConflict
	case status == http.StatusTooManyRequests:
		return ErrRateLimited
	case status == http.StatusServiceUnavailable:
		return ErrServerStarting
	case status >= 500:
		return ErrBadResponse
	default:
		return ErrBadResponse
	}
}

func (c *Client) PublicSystemInfo(ctx context.Context) (*SystemInfo, error) {
	var info SystemInfo
	if err := c.doJSON(ctx, http.MethodGet, "/System/Info/Public", nil, "", "", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (c *Client) AuthenticateByName(ctx context.Context, username, password, deviceID string) (*AuthResult, error) {
	var result AuthResult
	err := c.doJSON(ctx, http.MethodPost, "/Users/AuthenticateByName", nil, "", deviceID,
		map[string]string{"Username": username, "Pw": password}, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) QuickConnectEnabled(ctx context.Context) (bool, error) {
	var enabled bool
	if err := c.doJSON(ctx, http.MethodGet, "/QuickConnect/Enabled", nil, "", "", nil, &enabled); err != nil {
		return false, err
	}
	return enabled, nil
}

func (c *Client) QuickConnectInitiate(ctx context.Context, deviceID string) (*QuickConnectResult, error) {
	var result QuickConnectResult
	if err := c.doJSON(ctx, http.MethodPost, "/QuickConnect/Initiate", nil, "", deviceID, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) QuickConnectConnect(ctx context.Context, secret string) (*QuickConnectResult, error) {
	q := url.Values{"secret": {secret}}
	var result QuickConnectResult
	if err := c.doJSON(ctx, http.MethodGet, "/QuickConnect/Connect", q, "", "", nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// QuickConnectAuthorize approves a pending Quick Connect flow as the user
// identified by the supplied access token. It is how a linked OIDC credential
// authorizes a fresh per-session Jellyfin device without a password.
func (c *Client) QuickConnectAuthorize(ctx context.Context, token, deviceID, code, userID string) error {
	q := url.Values{"code": {code}, "userId": {userID}}
	return c.doJSON(ctx, http.MethodPost, "/QuickConnect/Authorize", q, token, deviceID, nil, nil)
}

func (c *Client) AuthenticateWithQuickConnect(ctx context.Context, secret, deviceID string) (*AuthResult, error) {
	var result AuthResult
	if err := c.doJSON(ctx, http.MethodPost, "/Users/AuthenticateWithQuickConnect", nil, "", deviceID,
		map[string]string{"Secret": secret}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) Me(ctx context.Context, token, deviceID string) (*User, error) {
	var user User
	if err := c.doJSON(ctx, http.MethodGet, "/Users/Me", nil, token, deviceID, nil, &user); err != nil {
		return nil, err
	}
	return &user, nil
}

func (c *Client) Logout(ctx context.Context, token, deviceID string) error {
	return c.doJSON(ctx, http.MethodPost, "/Sessions/Logout", nil, token, deviceID, nil, nil)
}

func (c *Client) UserViews(ctx context.Context, token, deviceID, userID string) ([]BaseItem, error) {
	q := url.Values{"userId": {userID}}
	var page ItemsPage
	if err := c.doJSON(ctx, http.MethodGet, "/UserViews", q, token, deviceID, nil, &page); err != nil {
		return nil, err
	}
	return page.Items, nil
}

// Item re-reads one item as the signed-in user. It is used before serving a
// locally cached download, where Jellyfin no longer sits in the byte path.
func (c *Client) Item(ctx context.Context, token, deviceID, userID, itemID string) (*BaseItem, error) {
	q := url.Values{"userId": {userID}}
	var item BaseItem
	if err := c.doJSON(ctx, http.MethodGet, "/Items/"+url.PathEscape(itemID), q, token, deviceID, nil, &item); err != nil {
		return nil, err
	}
	return &item, nil
}

func (c *Client) Items(ctx context.Context, token, deviceID string, params ItemsParams) (*ItemsPage, error) {
	q := url.Values{}
	q.Set("userId", params.UserID)
	if params.ParentID != "" {
		q.Set("parentId", params.ParentID)
	}
	q.Set("recursive", strconv.FormatBool(params.Recursive))
	if params.IncludeItemTypes != "" {
		q.Set("includeItemTypes", params.IncludeItemTypes)
	}
	if params.SortBy != "" {
		q.Set("sortBy", params.SortBy)
	}
	if params.SortOrder != "" {
		q.Set("sortOrder", params.SortOrder)
	}
	q.Set("startIndex", strconv.Itoa(params.StartIndex))
	q.Set("limit", strconv.Itoa(params.Limit))
	if params.SearchTerm != "" {
		q.Set("searchTerm", params.SearchTerm)
	}
	if params.Fields != "" {
		q.Set("fields", params.Fields)
	}
	if len(params.ItemIDs) != 0 {
		q.Set("ids", strings.Join(params.ItemIDs, ","))
	}
	q.Set("enableUserData", "true")
	q.Set("enableImages", "true")
	q.Set("imageTypeLimit", "1")
	var page ItemsPage
	if err := c.doJSON(ctx, http.MethodGet, "/Items", q, token, deviceID, nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

func (c *Client) Favorite(ctx context.Context, token, deviceID, userID, itemID string, favorite bool) error {
	method := http.MethodPost
	if !favorite {
		method = http.MethodDelete
	}
	q := url.Values{"userId": {userID}}
	return c.doJSON(ctx, method, "/UserFavoriteItems/"+url.PathEscape(itemID), q, token, deviceID, nil, nil)
}

type deviceProfile struct {
	Name                string               `json:"Name"`
	MaxStreamingBitrate int                  `json:"MaxStreamingBitrate"`
	DirectPlayProfiles  []directPlayProfile  `json:"DirectPlayProfiles"`
	TranscodingProfiles []transcodingProfile `json:"TranscodingProfiles"`
}

type DirectPlayFormat struct {
	Container string
	Codec     string
}

type transcodingProfile struct {
	Container  string `json:"Container"`
	Type       string `json:"Type"`
	AudioCodec string `json:"AudioCodec"`
	Protocol   string `json:"Protocol"`
	Context    string `json:"Context"`
}

type directPlayProfile struct {
	Container  string `json:"Container"`
	Type       string `json:"Type"`
	AudioCodec string `json:"AudioCodec"`
}

func (c *Client) PlaybackInfo(ctx context.Context, token, deviceID, userID, trackID string, directFormats []DirectPlayFormat) (*PlaybackInfo, error) {
	return c.playbackInfo(ctx, token, deviceID, userID, trackID, directFormats, false)
}

func (c *Client) DirectPlaybackInfo(ctx context.Context, token, deviceID, userID, trackID string, directFormats []DirectPlayFormat) (*PlaybackInfo, error) {
	return c.playbackInfo(ctx, token, deviceID, userID, trackID, directFormats, true)
}

func (c *Client) playbackInfo(ctx context.Context, token, deviceID, userID, trackID string, directFormats []DirectPlayFormat, directOnly bool) (*PlaybackInfo, error) {
	maxBitrate := 320000
	directPlayProfiles := []directPlayProfile{
		{Container: "mp3", Type: "Audio", AudioCodec: "mp3"},
		{Container: "m4a", Type: "Audio", AudioCodec: "aac"},
		{Container: "aac", Type: "Audio", AudioCodec: "aac"},
	}
	if directFormats != nil {
		maxBitrate = 100_000_000
		directPlayProfiles = make([]directPlayProfile, 0, len(directFormats))
		for _, format := range directFormats {
			if format.Container == "" || format.Codec == "" {
				continue
			}
			directPlayProfiles = append(directPlayProfiles, directPlayProfile{
				Container: format.Container, Type: "Audio", AudioCodec: format.Codec,
			})
		}
	}
	profile := deviceProfile{
		Name:                DeviceName,
		MaxStreamingBitrate: maxBitrate,
		DirectPlayProfiles:  directPlayProfiles,
		TranscodingProfiles: []transcodingProfile{
			{Container: "mp3", Type: "Audio", AudioCodec: "mp3", Protocol: "http", Context: "Streaming"},
		},
	}
	body := map[string]any{"UserId": userID}
	if directOnly {
		profile.TranscodingProfiles = []transcodingProfile{}
		body["EnableDirectStream"] = false
		body["EnableTranscoding"] = false
		body["AutoOpenLiveStream"] = false
	}
	body["DeviceProfile"] = profile
	q := url.Values{"userId": {userID}}
	var info PlaybackInfo
	if err := c.doJSON(ctx, http.MethodPost, "/Items/"+url.PathEscape(trackID)+"/PlaybackInfo", q, token, deviceID, body, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// CompatibleMP3 asks Jellyfin to encode the selected local source for
// playback. Verified on Jellyfin 12.4: /Audio/{id}/universal returns
// audio/mpeg with Accept-Ranges: none. The explicit /Audio/{id}/stream.mp3
// route also works, but the universal route is kept because it is the
// documented one.
func (c *Client) CompatibleMP3(ctx context.Context, token, deviceID, userID, trackID, sourceID string) (*http.Response, error) {
	return c.universalMP3(ctx, token, deviceID, userID, trackID, sourceID, 0)
}

// UniversalMP3 starts one progressive, authenticated MP3 stream at an absolute
// position. The app never exposes this URL or its token; startTimeTicks is only
// sent upstream for a non-zero seek/resume. The response is a live transcode
// with no byte-range contract.
func (c *Client) UniversalMP3(ctx context.Context, token, deviceID, userID, trackID, sourceID string, startTimeTicks int64) (*http.Response, error) {
	return c.universalMP3(ctx, token, deviceID, userID, trackID, sourceID, startTimeTicks)
}

func (c *Client) universalMP3(ctx context.Context, token, deviceID, userID, trackID, sourceID string, startTimeTicks int64) (*http.Response, error) {
	q := url.Values{
		"userId": {userID}, "deviceId": {deviceID}, "mediaSourceId": {sourceID},
		"audioCodec": {"mp3"}, "audioBitRate": {"160000"}, "maxStreamingBitrate": {"160000"},
		"maxAudioChannels": {"2"}, "transcodingAudioChannels": {"2"}, "maxAudioSampleRate": {"44100"},
		"transcodingContainer": {"mp3"}, "transcodingProtocol": {"http"},
		"enableRemoteMedia": {"false"}, "enableRedirection": {"false"}, "enableAudioVbrEncoding": {"false"},
	}
	if startTimeTicks > 0 {
		q.Set("startTimeTicks", strconv.FormatInt(startTimeTicks, 10))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint("/Audio/"+url.PathEscape(trackID)+"/universal"), nil)
	if err != nil {
		return nil, ErrBadResponse
	}
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Authorization", authHeader(token, deviceID))
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.stream.Do(req)
	if err != nil {
		return nil, classifyNetworkError(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp, nil
}

func (c *Client) Stream(ctx context.Context, token, deviceID, userID, trackID, sourceID, playSessionID string, rangeHeader, ifRange string, head bool) (*http.Response, error) {
	q := url.Values{}
	q.Set("static", "true")
	if sourceID != "" {
		q.Set("mediaSourceId", sourceID)
	}
	q.Set("deviceId", deviceID)
	q.Set("userId", userID)
	if playSessionID != "" {
		q.Set("playSessionId", playSessionID)
	}
	method := http.MethodGet
	if head {
		method = http.MethodHead
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint("/Audio/"+url.PathEscape(trackID)+"/stream"), nil)
	if err != nil {
		return nil, ErrBadResponse
	}
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Authorization", authHeader(token, deviceID))
	req.Header.Set("User-Agent", UserAgent)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	if ifRange != "" {
		req.Header.Set("If-Range", ifRange)
	}
	resp, err := c.stream.Do(req)
	if err != nil {
		return nil, classifyNetworkError(err)
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		return resp, nil
	default:
		defer resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
}

func (c *Client) Image(ctx context.Context, token, deviceID, itemID, tag string, width int) ([]byte, string, error) {
	path := "/Items/" + url.PathEscape(itemID) + "/Images/Primary"
	q := url.Values{}
	q.Set("maxWidth", strconv.Itoa(width))
	q.Set("maxHeight", strconv.Itoa(width))
	q.Set("quality", "90")
	q.Set("format", "Jpg")
	if tag != "" {
		q.Set("tag", tag)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Endpoint(path), nil)
	if err != nil {
		return nil, "", ErrBadResponse
	}
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Authorization", authHeader(token, deviceID))
	req.Header.Set("User-Agent", UserAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", classifyNetworkError(err)
	}
	defer resp.Body.Close()
	if err := statusError(resp.StatusCode); err != nil {
		return nil, "", err
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "image/") {
		return nil, "", ErrBadResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", ErrBadResponse
	}
	if len(data) > maxImageBytes {
		return nil, "", ErrBadResponse
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (c *Client) Playing(ctx context.Context, token, deviceID string, report PlaybackReport) error {
	return c.doJSON(ctx, http.MethodPost, "/Sessions/Playing", nil, token, deviceID, report, nil)
}

func (c *Client) Progress(ctx context.Context, token, deviceID string, report PlaybackReport) error {
	return c.doJSON(ctx, http.MethodPost, "/Sessions/Playing/Progress", nil, token, deviceID, report, nil)
}

func (c *Client) Stopped(ctx context.Context, token, deviceID string, report PlaybackReport) error {
	return c.doJSON(ctx, http.MethodPost, "/Sessions/Playing/Stopped", nil, token, deviceID, report, nil)
}
