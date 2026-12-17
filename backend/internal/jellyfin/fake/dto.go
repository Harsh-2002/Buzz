package fake

import (
	"net/http"
	"net/url"
	"strings"
	"time"
)

type nameID struct {
	Name string `json:"Name"`
	ID   string `json:"Id"`
}

type userItemData struct {
	PlaybackPositionTicks int64   `json:"PlaybackPositionTicks"`
	PlayCount             int     `json:"PlayCount"`
	IsFavorite            bool    `json:"IsFavorite"`
	Played                bool    `json:"Played"`
	LastPlayedDate        *string `json:"LastPlayedDate"`
	PlayedPercentage      float64 `json:"PlayedPercentage"`
}

type imageTags map[string]string

type mediaStream struct {
	Type         string `json:"Type"`
	Codec        string `json:"Codec"`
	Container    string `json:"Container,omitempty"`
	Index        int    `json:"Index"`
	IsDefault    bool   `json:"IsDefault"`
	DisplayTitle string `json:"DisplayTitle,omitempty"`
	BitRate      int    `json:"BitRate,omitempty"`
	Channels     int    `json:"Channels,omitempty"`
	SampleRate   int    `json:"SampleRate,omitempty"`
}

type mediaSource struct {
	ID                   string        `json:"Id"`
	Name                 string        `json:"Name"`
	Container            string        `json:"Container,omitempty"`
	Size                 int           `json:"Size,omitempty"`
	Bitrate              int           `json:"Bitrate,omitempty"`
	SupportsDirectPlay   bool          `json:"SupportsDirectPlay"`
	SupportsDirectStream bool          `json:"SupportsDirectStream"`
	SupportsTranscoding  bool          `json:"SupportsTranscoding"`
	RunTimeTicks         int64         `json:"RunTimeTicks,omitempty"`
	ETag                 string        `json:"ETag,omitempty"`
	MediaStreams         []mediaStream `json:"MediaStreams,omitempty"`
	TranscodingURL       string        `json:"TranscodingUrl,omitempty"`
}

type itemDTO struct {
	ID                   string        `json:"Id"`
	Name                 string        `json:"Name"`
	SortName             string        `json:"SortName,omitempty"`
	Type                 string        `json:"Type"`
	MediaType            string        `json:"MediaType,omitempty"`
	CollectionType       string        `json:"CollectionType,omitempty"`
	IsFolder             bool          `json:"IsFolder,omitempty"`
	ParentID             string        `json:"ParentId,omitempty"`
	Album                string        `json:"Album,omitempty"`
	AlbumID              string        `json:"AlbumId,omitempty"`
	AlbumArtist          string        `json:"AlbumArtist,omitempty"`
	AlbumArtists         []nameID      `json:"AlbumArtists,omitempty"`
	Artists              []string      `json:"Artists,omitempty"`
	ArtistItems          []nameID      `json:"ArtistItems,omitempty"`
	Genres               []string      `json:"Genres,omitempty"`
	ProductionYear       int           `json:"ProductionYear,omitempty"`
	RunTimeTicks         int64         `json:"RunTimeTicks,omitempty"`
	IndexNumber          int           `json:"IndexNumber,omitempty"`
	ParentIndexNumber    int           `json:"ParentIndexNumber,omitempty"`
	ChildCount           int           `json:"ChildCount,omitempty"`
	RecursiveItemCount   int           `json:"RecursiveItemCount,omitempty"`
	DateCreated          string        `json:"DateCreated,omitempty"`
	ImageTags            imageTags     `json:"ImageTags,omitempty"`
	AlbumPrimaryImageTag string        `json:"AlbumPrimaryImageTag,omitempty"`
	UserData             *userItemData `json:"UserData,omitempty"`
	MediaSources         []mediaSource `json:"MediaSources,omitempty"`
	Container            string        `json:"Container,omitempty"`
	Etag                 string        `json:"Etag,omitempty"`
}

type itemsResult struct {
	Items            []itemDTO `json:"Items"`
	TotalRecordCount int       `json:"TotalRecordCount"`
	StartIndex       int       `json:"StartIndex"`
}

type searchHint struct {
	ItemID            string   `json:"ItemId"`
	ID                string   `json:"Id"`
	Name              string   `json:"Name"`
	Type              string   `json:"Type"`
	MediaType         string   `json:"MediaType,omitempty"`
	Album             string   `json:"Album,omitempty"`
	AlbumID           string   `json:"AlbumId,omitempty"`
	AlbumArtist       string   `json:"AlbumArtist,omitempty"`
	Artists           []string `json:"Artists,omitempty"`
	RunTimeTicks      int64    `json:"RunTimeTicks,omitempty"`
	PrimaryImageTag   string   `json:"PrimaryImageTag,omitempty"`
	ProductionYear    int      `json:"ProductionYear,omitempty"`
	IndexNumber       int      `json:"IndexNumber,omitempty"`
	ParentIndexNumber int      `json:"ParentIndexNumber,omitempty"`
}

type searchHintResult struct {
	SearchHints      []searchHint `json:"SearchHints"`
	TotalRecordCount int          `json:"TotalRecordCount"`
}

type authResult struct {
	User        userDTO     `json:"User"`
	SessionInfo sessionInfo `json:"SessionInfo"`
	AccessToken string      `json:"AccessToken"`
	ServerID    string      `json:"ServerId"`
}

type sessionInfo struct {
	ID                 string `json:"Id"`
	UserID             string `json:"UserId"`
	UserName           string `json:"UserName"`
	DeviceID           string `json:"DeviceId"`
	DeviceName         string `json:"DeviceName"`
	Client             string `json:"Client"`
	ApplicationVersion string `json:"ApplicationVersion"`
	ServerID           string `json:"ServerId"`
}

type userPolicyDTO struct {
	IsAdministrator       bool `json:"IsAdministrator"`
	IsDisabled            bool `json:"IsDisabled"`
	EnableMediaPlayback   bool `json:"EnableMediaPlayback"`
	EnableRemoteAccess    bool `json:"EnableRemoteAccess"`
	EnableContentDeletion bool `json:"EnableContentDeletion"`
}

type userDTO struct {
	ID       string        `json:"Id"`
	Name     string        `json:"Name"`
	ServerID string        `json:"ServerId,omitempty"`
	Policy   userPolicyDTO `json:"Policy"`
}

func (h *Handler) userDTO(u *User) userDTO {
	// Fixture mode treats the first synthetic account as the Jellyfin
	// administrator so admin-only settings (Radio, OIDC) are testable without
	// enabling an unrelated subsystem. Real Jellyfin policies are untouched.
	isAdmin := len(h.seed.Users) > 0 && u.UpstreamID == h.seed.Users[0].UpstreamID
	return userDTO{
		ID:       u.UpstreamID,
		Name:     u.Name,
		ServerID: h.seed.Server.ID,
		Policy: userPolicyDTO{
			IsAdministrator:       isAdmin,
			IsDisabled:            false,
			EnableMediaPlayback:   true,
			EnableRemoteAccess:    true,
			EnableContentDeletion: false,
		},
	}
}

func (h *Handler) userDataFor(user *User, itemID string) *userItemData {
	if user == nil {
		return nil
	}
	h.mu.Lock()
	favorite := h.favorites[user.UpstreamID][itemID]
	played := h.playedItems[user.UpstreamID][itemID]
	count := h.playCounts[user.UpstreamID][itemID]
	h.mu.Unlock()
	return &userItemData{
		IsFavorite: favorite,
		Played:     played,
		PlayCount:  count,
	}
}

func (h *Handler) albumByID(id string) *Album {
	return h.albumByUpstream[id]
}

func (h *Handler) trackByID(id string) *Track {
	return h.trackByUpstream[id]
}

func (h *Handler) albumByAppID(id string) *Album {
	return h.albumsByApp[id]
}

func (h *Handler) artistNameForAlbum(album *Album) string {
	if album == nil {
		return ""
	}
	if a := h.artistsByApp[album.ArtistAppID]; a != nil {
		return a.Name
	}
	return ""
}

func (h *Handler) artistItemIDForAlbum(album *Album) string {
	if album == nil {
		return ""
	}
	return album.AlbumArtistID
}

func (h *Handler) effectiveTrackArtist(album *Album, track *Track) *Artist {
	if track != nil && track.ArtistAppID != "" {
		return h.artistsByApp[track.ArtistAppID]
	}
	if album != nil {
		return h.artistsByApp[album.ArtistAppID]
	}
	return nil
}

func (h *Handler) trackArtistItemID(album *Album, track *Track) string {
	if track != nil && track.ArtistAppID != "" {
		if a := h.artistsByApp[track.ArtistAppID]; a != nil {
			return a.ArtistItemID
		}
	}
	if album != nil {
		return album.AlbumArtistID
	}
	return ""
}

func (h *Handler) trackArtistName(album *Album, track *Track) string {
	if a := h.effectiveTrackArtist(album, track); a != nil {
		return a.Name
	}
	return ""
}

func (h *Handler) genreNames(ids []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		g := h.genresByApp[id]
		if g == nil {
			continue
		}
		for _, name := range g.SourceNames {
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (h *Handler) albumImageTag(album *Album) string {
	if album == nil {
		return ""
	}
	return album.ArtTag
}

func (h *Handler) trackImageTag(album *Album) string {
	return h.albumImageTag(album)
}

func (h *Handler) artistImageTag(user *User, artist *Artist) string {
	if artist == nil {
		return ""
	}
	if album := h.artAlbumForArtist(user, artist); album != nil {
		return album.ArtTag
	}
	return ""
}

func (h *Handler) artAlbumForArtist(user *User, artist *Artist) *Album {
	if artist == nil {
		return nil
	}
	if artist.ArtAlbumAppID != "" {
		if album := h.albumsByApp[artist.ArtAlbumAppID]; album != nil && h.visibleAlbum(user, album) && album.ArtTag != "" {
			return album
		}
	}
	for _, album := range h.albumsByArtist[artist.AppID] {
		if h.visibleAlbum(user, album) && album.ArtTag != "" {
			return album
		}
	}
	return nil
}

func (h *Handler) visibleAlbum(user *User, album *Album) bool {
	if user == nil || album == nil {
		return false
	}
	return !h.hidden[user.UpstreamID][album.UpstreamID]
}

func (h *Handler) visibleTrack(user *User, track *Track) bool {
	if user == nil || track == nil {
		return false
	}
	if h.hidden[user.UpstreamID][track.UpstreamID] {
		return false
	}
	album := h.albumsByApp[track.AlbumAppID]
	return h.visibleAlbum(user, album)
}

func (h *Handler) visibleArtist(user *User, artist *Artist) bool {
	if user == nil || artist == nil {
		return false
	}
	for _, album := range h.albumsByArtist[artist.AppID] {
		if h.visibleAlbum(user, album) {
			return true
		}
	}
	for _, track := range h.seed.Tracks {
		if h.effectiveTrackArtist(h.albumsByApp[track.AlbumAppID], &track).AppID == artist.AppID && h.visibleTrack(user, &track) {
			return true
		}
	}
	return false
}

func (h *Handler) albumDTO(user *User, album *Album) itemDTO {
	artist := h.artistsByApp[album.ArtistAppID]
	name := ""
	if artist != nil {
		name = artist.Name
	}
	tracks := h.visibleTracksForAlbum(user, album)
	var duration int64
	for _, track := range tracks {
		duration += int64(track.DurationMs) * 10_000
	}
	dto := itemDTO{
		ID:                 album.UpstreamID,
		Name:               album.Title,
		SortName:           album.Title,
		Type:               "MusicAlbum",
		MediaType:          "Audio",
		IsFolder:           true,
		ParentID:           h.seed.Library.UpstreamID,
		AlbumArtist:        name,
		Genres:             h.genreNames(album.GenreIDs),
		ProductionYear:     album.Year,
		RunTimeTicks:       duration,
		ChildCount:         len(tracks),
		RecursiveItemCount: len(tracks),
		DateCreated:        formatTime(album.AddedAt),
		UserData:           h.userDataFor(user, album.UpstreamID),
		Etag:               album.ArtTag,
	}
	if artist != nil {
		dto.AlbumArtists = []nameID{{Name: artist.Name, ID: album.AlbumArtistID}}
		dto.Artists = []string{artist.Name}
	}
	if album.ArtTag != "" {
		dto.ImageTags = imageTags{"Primary": album.ArtTag}
		dto.AlbumPrimaryImageTag = album.ArtTag
	}
	return dto
}

func (h *Handler) visibleTracksForAlbum(user *User, album *Album) []*Track {
	tracks := h.tracksByAlbum[album.AppID]
	out := make([]*Track, 0, len(tracks))
	for _, track := range tracks {
		if h.visibleTrack(user, track) {
			out = append(out, track)
		}
	}
	return out
}

func (h *Handler) trackDTO(user *User, track *Track) itemDTO {
	album := h.albumsByApp[track.AlbumAppID]
	artist := h.effectiveTrackArtist(album, track)
	albumArtist := h.artistsByApp[album.ArtistAppID]
	dto := itemDTO{
		ID:                track.UpstreamID,
		Name:              track.Title,
		SortName:          track.Title,
		Type:              "Audio",
		MediaType:         "Audio",
		ParentID:          album.UpstreamID,
		Album:             album.Title,
		AlbumID:           album.UpstreamID,
		Genres:            h.genreNames(track.GenreIDs),
		ProductionYear:    album.Year,
		RunTimeTicks:      int64(track.DurationMs) * 10_000,
		IndexNumber:       track.No,
		ParentIndexNumber: track.Disc,
		DateCreated:       formatTime(album.AddedAt),
		Container:         track.Playback.Container,
		UserData:          h.userDataFor(user, track.UpstreamID),
		MediaSources:      []mediaSource{h.trackMediaSource(track)},
		Etag:              h.audioETag(track),
	}
	if artist != nil {
		dto.Artists = []string{artist.Name}
		dto.ArtistItems = []nameID{{Name: artist.Name, ID: h.trackArtistItemID(album, track)}}
	}
	if albumArtist != nil {
		dto.AlbumArtist = albumArtist.Name
		dto.AlbumArtists = []nameID{{Name: albumArtist.Name, ID: album.AlbumArtistID}}
	}
	if tag := h.trackImageTag(album); tag != "" {
		dto.ImageTags = imageTags{"Primary": tag}
		dto.AlbumPrimaryImageTag = tag
	}
	return dto
}

func (h *Handler) trackMediaSource(track *Track) mediaSource {
	etag := h.audioETag(track)
	transcoding, _ := h.transcodePolicy()
	src := mediaSource{
		ID:                   trackMediaSourceID(track),
		Name:                 "Original",
		Container:            track.Playback.Container,
		Bitrate:              track.Playback.BitrateKbps * 1000,
		SupportsDirectPlay:   track.Playback.Supported,
		SupportsDirectStream: track.Playback.Supported,
		SupportsTranscoding:  transcoding,
		RunTimeTicks:         int64(track.DurationMs) * 10_000,
		ETag:                 etag,
		MediaStreams: []mediaStream{{
			Type:         "Audio",
			Codec:        track.Playback.Codec,
			Container:    track.Playback.Container,
			Index:        0,
			IsDefault:    true,
			DisplayTitle: track.Playback.Codec,
			BitRate:      track.Playback.BitrateKbps * 1000,
			Channels:     track.Playback.Channels,
			SampleRate:   track.Playback.SampleRateHz,
		}},
	}
	if transcoding {
		query := url.Values{}
		query.Set("static", "false")
		query.Set("mediaSourceId", trackMediaSourceID(track))
		query.Set("deviceId", "fixture-device")
		query.Set("ApiKey", "fixture-placeholder")
		src.TranscodingURL = "/Audio/" + url.PathEscape(track.UpstreamID) + "/universal?" + query.Encode()
	}
	return src
}

func trackMediaSourceID(track *Track) string {
	// The canonical seed provides a mediaSourceId per track; it is stored in the
	// handler's track index from the fakeUpstream map.
	return track.MediaSourceID
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (h *Handler) libraryDTO(user *User) itemDTO {
	albums := 0
	tracks := 0
	for i := range h.seed.Albums {
		if h.visibleAlbum(user, &h.seed.Albums[i]) {
			albums++
		}
	}
	for i := range h.seed.Tracks {
		if h.visibleTrack(user, &h.seed.Tracks[i]) {
			tracks++
		}
	}
	return itemDTO{
		ID:                 h.seed.Library.UpstreamID,
		Name:               h.seed.Library.Name,
		SortName:           h.seed.Library.Name,
		Type:               "CollectionFolder",
		CollectionType:     "music",
		IsFolder:           true,
		ChildCount:         albums,
		RecursiveItemCount: tracks,
	}
}

func (h *Handler) personDTO(user *User, artist *Artist) itemDTO {
	dto := itemDTO{
		ID:       artist.PersonID,
		Name:     artist.Name,
		SortName: artist.Name,
		Type:     "MusicArtist",
		IsFolder: true,
		Genres:   h.genreNames(artist.GenreIDs),
	}
	if tag := h.artistImageTag(user, artist); tag != "" {
		dto.ImageTags = imageTags{"Primary": tag}
	}
	return dto
}

func (h *Handler) artistItemDTO(user *User, artist *Artist) itemDTO {
	dto := h.personDTO(user, artist)
	dto.ID = artist.ArtistItemID
	return dto
}

func searchRank(name, query string) int {
	name = strings.ToLower(name)
	query = strings.ToLower(query)
	switch {
	case name == query:
		return 0
	case strings.HasPrefix(name, query):
		return 1
	case strings.Contains(name, query):
		return 2
	default:
		return 3
	}
}

// requestedFields reads the `fields` query the way Jellyfin does: a
// comma-separated list of ItemFields names, matched case-insensitively.
func requestedFields(r *http.Request) map[string]bool {
	fields := make(map[string]bool)
	for _, value := range queryList(r, "fields") {
		fields[strings.ToLower(strings.TrimSpace(value))] = true
	}
	return fields
}

// applyFields drops the optional DTO members that real Jellyfin only sends
// when the caller names them in `fields` (DtoService.cs gates each behind
// ContainsField). Always-present members (ProductionYear, RunTimeTicks,
// IndexNumber, ParentIndexNumber, Album, AlbumId, Artists, ArtistItems,
// AlbumArtists, ImageTags and UserData) are untouched. Without this a client
// that forgot to request DateCreated passed every fixture test and then
// received no dates from a real server.
func applyFields(dto itemDTO, fields map[string]bool) itemDTO {
	if !fields["datecreated"] {
		dto.DateCreated = ""
	}
	if !fields["genres"] {
		dto.Genres = nil
	}
	if !fields["mediasources"] {
		dto.MediaSources = nil
	}
	if !fields["parentid"] {
		dto.ParentID = ""
	}
	if !fields["sortname"] {
		dto.SortName = ""
	}
	if !fields["childcount"] {
		dto.ChildCount = 0
	}
	if !fields["recursiveitemcount"] {
		dto.RecursiveItemCount = 0
	}
	if !fields["etag"] {
		dto.Etag = ""
	}
	return dto
}
