package jellyfin

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// maxPlaylistPage bounds one playlist entry read. A playlist larger than this
// is treated as truncated rather than allowed to grow an unbounded response.
const maxPlaylistPage = 2000

// PlaylistItem is the subset of a Jellyfin item used by playlist reads. The
// app resolves track metadata from its own projection, so the upstream item
// only has to carry identity, type, and entry ID.
type PlaylistItem struct {
	ID            string `json:"Id"`
	Name          string `json:"Name"`
	Type          string `json:"Type"`
	MediaType     string `json:"MediaType"`
	ChildCount    int    `json:"ChildCount"`
	CanDelete     bool   `json:"CanDelete"`
	DateCreated   string `json:"DateCreated"`
	DateLastSaved string `json:"DateLastSaved"`
	// PlaylistItemID is the per-entry ID used for remove and move. It is not
	// the track ID and must never be exposed to the browser.
	PlaylistItemID string `json:"PlaylistItemId"`
}

// PlaylistItemsPage is one page of Jellyfin playlist items or entries.
type PlaylistItemsPage struct {
	Items            []PlaylistItem `json:"Items"`
	TotalRecordCount int            `json:"TotalRecordCount"`
	StartIndex       int            `json:"StartIndex"`
}

// PlaylistShare is one Jellyfin playlist share entry.
type PlaylistShare struct {
	UserID  string `json:"UserId"`
	CanEdit bool   `json:"CanEdit"`
}

// Playlist is the Jellyfin playlist DTO. OpenAccess is the public flag and
// Shares lists explicit per-user access.
type Playlist struct {
	ID         string          `json:"Id"`
	Name       string          `json:"Name"`
	OpenAccess bool            `json:"OpenAccess"`
	Shares     []PlaylistShare `json:"Shares"`
	ItemIDs    []string        `json:"ItemIds"`
}

type playlistCreationResult struct {
	ID string `json:"Id"`
}

// PlaylistItems lists the playlists visible to the signed-in user. The caller
// is responsible for validating sort keys against the fixed allowlist.
func (c *Client) PlaylistItems(ctx context.Context, token, deviceID, userID string, start, limit int, sortBy, sortOrder string) (*PlaylistItemsPage, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > maxPlaylistPage {
		limit = maxPlaylistPage
	}
	q := url.Values{
		"userId":           {userID},
		"recursive":        {"true"},
		"includeItemTypes": {"Playlist"},
		"mediaTypes":       {"Audio"},
		"fields":           {"ChildCount,CanDelete,DateCreated,DateLastSaved"},
		"startIndex":       {strconv.Itoa(start)},
		"limit":            {strconv.Itoa(limit)},
	}
	if sortBy != "" {
		q.Set("sortBy", sortBy)
	}
	if sortOrder != "" {
		q.Set("sortOrder", sortOrder)
	}
	var page PlaylistItemsPage
	if err := c.doJSON(ctx, http.MethodGet, "/Items", q, token, deviceID, nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// PlaylistItemByID re-reads one playlist item. It is used after a mutation to
// get the current name, privacy, ChildCount, and dates.
func (c *Client) PlaylistItemByID(ctx context.Context, token, deviceID, userID, playlistID string) (*PlaylistItem, error) {
	q := url.Values{
		"userId": {userID},
		"fields": {"ChildCount,CanDelete,DateCreated,DateLastSaved"},
	}
	var item PlaylistItem
	if err := c.doJSON(ctx, http.MethodGet, "/Items/"+url.PathEscape(playlistID), q, token, deviceID, nil, &item); err != nil {
		return nil, err
	}
	return &item, nil
}

// Playlist reads one playlist's OpenAccess and share list.
func (c *Client) Playlist(ctx context.Context, token, deviceID, userID, playlistID string) (*Playlist, error) {
	q := url.Values{"userId": {userID}}
	var playlist Playlist
	if err := c.doJSON(ctx, http.MethodGet, "/Playlists/"+url.PathEscape(playlistID), q, token, deviceID, nil, &playlist); err != nil {
		return nil, err
	}
	return &playlist, nil
}

// PlaylistEntries reads the ordered entries of a playlist. Each item carries
// the PlaylistItemId used for remove and move.
func (c *Client) PlaylistEntries(ctx context.Context, token, deviceID, userID, playlistID string) (*PlaylistItemsPage, error) {
	return c.PlaylistEntriesPage(ctx, token, deviceID, userID, playlistID, 0, maxPlaylistPage)
}

// PlaylistEntriesPage reads one bounded page of playlist entries. Artwork
// enrichment only needs the first few items and must not read a whole
// playlist.
func (c *Client) PlaylistEntriesPage(ctx context.Context, token, deviceID, userID, playlistID string, start, limit int) (*PlaylistItemsPage, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > maxPlaylistPage {
		limit = maxPlaylistPage
	}
	q := url.Values{
		"userId":     {userID},
		"startIndex": {strconv.Itoa(start)},
		"limit":      {strconv.Itoa(limit)},
	}
	var page PlaylistItemsPage
	if err := c.doJSON(ctx, http.MethodGet, "/Playlists/"+url.PathEscape(playlistID)+"/Items", q, token, deviceID, nil, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

// CreatePlaylist creates a playlist. IsPublic is always sent explicitly:
// Jellyfin's CreatePlaylistDto defaults it to true, so omitting it would make
// a supposedly private playlist public.
func (c *Client) CreatePlaylist(ctx context.Context, token, deviceID, name string, ids []string, isPublic bool) (string, error) {
	body := struct {
		Name      string   `json:"Name"`
		Ids       []string `json:"Ids,omitempty"`
		MediaType string   `json:"MediaType"`
		IsPublic  bool     `json:"IsPublic"`
	}{Name: name, Ids: ids, MediaType: "Audio", IsPublic: isPublic}
	var result playlistCreationResult
	if err := c.doJSON(ctx, http.MethodPost, "/Playlists", nil, token, deviceID, body, &result); err != nil {
		return "", err
	}
	if strings.TrimSpace(result.ID) == "" {
		return "", ErrBadResponse
	}
	return result.ID, nil
}

// UpdatePlaylist changes a playlist's name and/or visibility. A nil field is
// omitted so Jellyfin preserves it, including the entry list.
func (c *Client) UpdatePlaylist(ctx context.Context, token, deviceID, playlistID string, name *string, isPublic *bool) error {
	body := map[string]any{}
	if name != nil {
		body["Name"] = *name
	}
	if isPublic != nil {
		body["IsPublic"] = *isPublic
	}
	return c.doJSON(ctx, http.MethodPost, "/Playlists/"+url.PathEscape(playlistID), nil, token, deviceID, body, nil)
}

// DeleteItem deletes one upstream item. Playlist deletion uses this route.
func (c *Client) DeleteItem(ctx context.Context, token, deviceID, itemID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/Items/"+url.PathEscape(itemID), nil, token, deviceID, nil, nil)
}

// AddPlaylistItems appends or inserts track IDs. position is over the full
// Jellyfin entry order and nil appends. The caller maps any visible position
// before calling.
func (c *Client) AddPlaylistItems(ctx context.Context, token, deviceID, playlistID string, ids []string, position *int) error {
	if len(ids) == 0 {
		return nil
	}
	q := url.Values{"ids": {strings.Join(ids, ",")}}
	if position != nil {
		q.Set("position", strconv.Itoa(*position))
	}
	return c.doJSON(ctx, http.MethodPost, "/Playlists/"+url.PathEscape(playlistID)+"/Items", q, token, deviceID, nil, nil)
}

// RemovePlaylistEntry removes one entry by PlaylistItemId. The caller resolves
// the app entry ID first.
func (c *Client) RemovePlaylistEntry(ctx context.Context, token, deviceID, playlistID, entryID string) error {
	q := url.Values{"entryIds": {entryID}}
	return c.doJSON(ctx, http.MethodDelete, "/Playlists/"+url.PathEscape(playlistID)+"/Items", q, token, deviceID, nil, nil)
}

// MovePlaylistEntry moves one entry to a caller-visible index. Jellyfin maps
// that index over the entries the caller can see onto the full linked list.
func (c *Client) MovePlaylistEntry(ctx context.Context, token, deviceID, playlistID, entryID string, index int) error {
	path := "/Playlists/" + url.PathEscape(playlistID) + "/Items/" + url.PathEscape(entryID) + "/Move/" + strconv.Itoa(index)
	return c.doJSON(ctx, http.MethodPost, path, nil, token, deviceID, nil, nil)
}
