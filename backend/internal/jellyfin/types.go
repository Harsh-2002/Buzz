package jellyfin

import "time"

type AuthResult struct {
	User        User        `json:"User"`
	SessionInfo SessionInfo `json:"SessionInfo"`
	AccessToken string      `json:"AccessToken"`
	ServerID    string      `json:"ServerId"`
}

type SessionInfo struct {
	ID                 string `json:"Id"`
	UserID             string `json:"UserId"`
	UserName           string `json:"UserName"`
	DeviceID           string `json:"DeviceId"`
	DeviceName         string `json:"DeviceName"`
	Client             string `json:"Client"`
	ApplicationVersion string `json:"ApplicationVersion"`
	ServerID           string `json:"ServerId"`
}

type User struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Policy Policy `json:"Policy"`
}

type Policy struct {
	IsAdministrator       bool `json:"IsAdministrator"`
	IsDisabled            bool `json:"IsDisabled"`
	EnableMediaPlayback   bool `json:"EnableMediaPlayback"`
	EnableContentDeletion bool `json:"EnableContentDeletion"`

	// Jellyfin 12.4's UserPolicy defaults both permissions to true, and its
	// OpenAPI schema marks them optional. A missing field therefore means the
	// default, not a denial; only an explicit false disables access.
	EnableRemoteAccess       *bool `json:"EnableRemoteAccess"`
	EnableContentDownloading *bool `json:"EnableContentDownloading"`
}

// AllowsRemoteAccess reports the effective remote-access policy.
func (p Policy) AllowsRemoteAccess() bool {
	return p.EnableRemoteAccess == nil || *p.EnableRemoteAccess
}

// AllowsContentDownloading reports the effective download policy.
func (p Policy) AllowsContentDownloading() bool {
	return p.EnableContentDownloading == nil || *p.EnableContentDownloading
}

type SystemInfo struct {
	ID         string `json:"Id"`
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
}

type Library struct {
	ID             string `json:"Id"`
	Name           string `json:"Name"`
	CollectionType string `json:"CollectionType"`
}

type NameID struct {
	Name string `json:"Name"`
	ID   string `json:"Id"`
}

type UserData struct {
	PlaybackPositionTicks int64      `json:"PlaybackPositionTicks"`
	PlayCount             int        `json:"PlayCount"`
	IsFavorite            bool       `json:"IsFavorite"`
	Played                bool       `json:"Played"`
	LastPlayedDate        *time.Time `json:"LastPlayedDate"`
	PlayedPercentage      float64    `json:"PlayedPercentage"`
}

type MediaStream struct {
	Type         string `json:"Type"`
	Codec        string `json:"Codec"`
	Container    string `json:"Container"`
	DisplayTitle string `json:"DisplayTitle"`
	BitRate      int    `json:"BitRate"`
	Channels     int    `json:"Channels"`
	SampleRate   int    `json:"SampleRate"`
	IsDefault    bool   `json:"IsDefault"`
}

type MediaSource struct {
	ID                   string        `json:"Id"`
	Name                 string        `json:"Name"`
	Container            string        `json:"Container"`
	Size                 int64         `json:"Size"`
	Bitrate              int           `json:"Bitrate"`
	SupportsDirectPlay   bool          `json:"SupportsDirectPlay"`
	SupportsDirectStream bool          `json:"SupportsDirectStream"`
	SupportsTranscoding  bool          `json:"SupportsTranscoding"`
	RunTimeTicks         int64         `json:"RunTimeTicks"`
	ETag                 string        `json:"ETag"`
	MediaStreams         []MediaStream `json:"MediaStreams"`
	TranscodingURL       string        `json:"TranscodingUrl"`
}

type BaseItem struct {
	ID                   string            `json:"Id"`
	Name                 string            `json:"Name"`
	SortName             string            `json:"SortName"`
	Type                 string            `json:"Type"`
	MediaType            string            `json:"MediaType"`
	CollectionType       string            `json:"CollectionType"`
	IsFolder             bool              `json:"IsFolder"`
	ParentID             string            `json:"ParentId"`
	Album                string            `json:"Album"`
	AlbumID              string            `json:"AlbumId"`
	AlbumArtist          string            `json:"AlbumArtist"`
	AlbumArtists         []NameID          `json:"AlbumArtists"`
	Artists              []string          `json:"Artists"`
	ArtistItems          []NameID          `json:"ArtistItems"`
	Genres               []string          `json:"Genres"`
	ProductionYear       int               `json:"ProductionYear"`
	RunTimeTicks         int64             `json:"RunTimeTicks"`
	IndexNumber          int               `json:"IndexNumber"`
	ParentIndexNumber    int               `json:"ParentIndexNumber"`
	ChildCount           int               `json:"ChildCount"`
	RecursiveItemCount   int               `json:"RecursiveItemCount"`
	DateCreated          string            `json:"DateCreated"`
	ImageTags            map[string]string `json:"ImageTags"`
	AlbumPrimaryImageTag string            `json:"AlbumPrimaryImageTag"`
	UserData             *UserData         `json:"UserData"`
	MediaSources         []MediaSource     `json:"MediaSources"`
	Container            string            `json:"Container"`
	Etag                 string            `json:"Etag"`
}

type ItemsPage struct {
	Items            []BaseItem `json:"Items"`
	TotalRecordCount int        `json:"TotalRecordCount"`
	StartIndex       int        `json:"StartIndex"`
}

type PlaybackInfo struct {
	MediaSources  []MediaSource `json:"MediaSources"`
	PlaySessionID string        `json:"PlaySessionId"`
}

type QuickConnectResult struct {
	Authenticated bool   `json:"Authenticated"`
	Secret        string `json:"Secret"`
	Code          string `json:"Code"`
	DeviceID      string `json:"DeviceId"`
	DeviceName    string `json:"DeviceName"`
	AppName       string `json:"AppName"`
	AppVersion    string `json:"AppVersion"`
	DateAdded     string `json:"DateAdded"`
}

type PlaybackReport struct {
	ItemID        string `json:"ItemId"`
	MediaSourceID string `json:"MediaSourceId"`
	PlaySessionID string `json:"PlaySessionId"`
	PositionTicks int64  `json:"PositionTicks"`
	IsPaused      bool   `json:"IsPaused"`
	PlayMethod    string `json:"PlayMethod"`
	CanSeek       bool   `json:"CanSeek"`
}
