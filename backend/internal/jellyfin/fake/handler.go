package fake

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Option customizes the fake handler without changing the shared seed.
type Option func(*handlerOptions)

type handlerOptions struct {
	now                 func() time.Time
	quickConnectEnabled bool
}

// WithClock fixes the fake server's clock for expiry tests.
func WithClock(now func() time.Time) Option {
	return func(o *handlerOptions) {
		if now != nil {
			o.now = now
		}
	}
}

// WithQuickConnectEnabled controls the upstream Quick Connect toggle.
func WithQuickConnectEnabled(enabled bool) Option {
	return func(o *handlerOptions) {
		o.quickConnectEnabled = enabled
	}
}

// SetQuickConnectEnabled changes the fixture upstream toggle after setup.
func (h *Handler) SetQuickConnectEnabled(enabled bool) {
	h.mu.Lock()
	h.quickConnectEnabled = enabled
	h.mu.Unlock()
}

// Handler is an httptest-ready fake Jellyfin HTTP server. It is intentionally
// allowlisted: unknown and legacy routes return 404, and it never serves a
// generic proxy.
type Handler struct {
	seed Seed
	mux  *http.ServeMux

	mu                  sync.Mutex
	now                 func() time.Time
	quickConnectEnabled bool
	transcodingEnabled  bool
	transcodeDelay      time.Duration
	tokens              map[string]tokenState
	radioToken          string
	favorites           map[string]map[string]bool // upstream user -> upstream item
	playedItems         map[string]map[string]bool // upstream user -> upstream item
	playCounts          map[string]map[string]int  // upstream user -> upstream item
	flows               map[string]*quickFlow
	flowsByCode         map[string]*quickFlow
	reports             []PlaybackReport
	requests            []RequestRecord

	usersByUpstream map[string]*User
	artistsByApp    map[string]*Artist
	artistByItemID  map[string]*Artist
	artistByPerson  map[string]*Artist
	genresByApp     map[string]*Genre
	albumsByApp     map[string]*Album
	albumByUpstream map[string]*Album
	tracksByApp     map[string]*Track
	trackByUpstream map[string]*Track
	tracksByAlbum   map[string][]*Track
	albumsByArtist  map[string][]*Album
	hidden          map[string]map[string]bool // upstream user -> hidden upstream item
	artBytes        map[string]requestBytes
	audioBytes      map[string]requestBytes
	playlists       *playlistStore
}

type tokenState struct {
	UserID   string
	DeviceID string
	Client   clientInfo
	Created  time.Time
}

type quickFlow struct {
	Secret           string
	Code             string
	DeviceID         string
	DeviceName       string
	AppName          string
	AppVersion       string
	Created          time.Time
	AuthorizedUserID string
}

type requestBytes struct {
	Data []byte
	ETag string
}

// NewHandler validates seed and builds the fake. It never starts a listener;
// callers use httptest.NewServer or their own listener.
func NewHandler(seed Seed, opts ...Option) (*Handler, error) {
	options := handlerOptions{now: time.Now, quickConnectEnabled: true}
	for _, opt := range opts {
		opt(&options)
	}
	if err := seed.validate(); err != nil {
		return nil, err
	}
	h := &Handler{
		seed:                seed,
		now:                 options.now,
		quickConnectEnabled: options.quickConnectEnabled,
		transcodingEnabled:  true,
		tokens:              make(map[string]tokenState),
		favorites:           make(map[string]map[string]bool),
		playedItems:         make(map[string]map[string]bool),
		playCounts:          make(map[string]map[string]int),
		flows:               make(map[string]*quickFlow),
		flowsByCode:         make(map[string]*quickFlow),
		usersByUpstream:     make(map[string]*User, len(seed.Users)),
		artistsByApp:        make(map[string]*Artist, len(seed.Artists)),
		artistByItemID:      make(map[string]*Artist, len(seed.Artists)),
		artistByPerson:      make(map[string]*Artist, len(seed.Artists)),
		genresByApp:         make(map[string]*Genre, len(seed.Genres)),
		albumsByApp:         make(map[string]*Album, len(seed.Albums)),
		albumByUpstream:     make(map[string]*Album, len(seed.Albums)),
		tracksByApp:         make(map[string]*Track, len(seed.Tracks)),
		trackByUpstream:     make(map[string]*Track, len(seed.Tracks)),
		tracksByAlbum:       make(map[string][]*Track, len(seed.Albums)),
		albumsByArtist:      make(map[string][]*Album, len(seed.Artists)),
		hidden:              make(map[string]map[string]bool, len(seed.Users)),
		artBytes:            make(map[string]requestBytes),
		audioBytes:          make(map[string]requestBytes),
		playlists:           newPlaylistStore(),
	}
	for i := range seed.Users {
		u := &seed.Users[i]
		h.usersByUpstream[u.UpstreamID] = u
		fav := make(map[string]bool, len(u.Favorites))
		for _, itemID := range u.Favorites {
			fav[itemID] = true
		}
		h.favorites[u.UpstreamID] = fav
		h.playedItems[u.UpstreamID] = make(map[string]bool)
		h.playCounts[u.UpstreamID] = make(map[string]int)
		h.hidden[u.UpstreamID] = make(map[string]bool)
		for itemID := range u.Hidden {
			h.hidden[u.UpstreamID][itemID] = true
		}
	}
	for i := range seed.Genres {
		g := &seed.Genres[i]
		h.genresByApp[g.AppID] = g
	}
	for i := range seed.Artists {
		a := &seed.Artists[i]
		h.artistsByApp[a.AppID] = a
		h.artistByItemID[a.ArtistItemID] = a
		h.artistByPerson[a.PersonID] = a
	}
	for i := range seed.Albums {
		a := &seed.Albums[i]
		h.albumsByApp[a.AppID] = a
		h.albumByUpstream[a.UpstreamID] = a
		h.albumsByArtist[a.ArtistAppID] = append(h.albumsByArtist[a.ArtistAppID], a)
		for _, userID := range a.HiddenFor {
			h.markHidden(userID, a.UpstreamID)
		}
	}
	for i := range seed.Tracks {
		t := &seed.Tracks[i]
		h.tracksByApp[t.AppID] = t
		h.trackByUpstream[t.UpstreamID] = t
		h.tracksByAlbum[t.AlbumAppID] = append(h.tracksByAlbum[t.AlbumAppID], t)
		for _, userID := range t.HiddenFor {
			h.markHidden(userID, t.UpstreamID)
		}
	}
	for albumID := range h.tracksByAlbum {
		sort.SliceStable(h.tracksByAlbum[albumID], func(i, j int) bool {
			a, b := h.tracksByAlbum[albumID][i], h.tracksByAlbum[albumID][j]
			return albumTrackLess(a, b)
		})
	}
	// An album hidden from a user hides its tracks too. Build this after the
	// track index so the inheritance is explicit, whether the album came from
	// item-level hiddenFor or the fakeUpstream.hidden map.
	for i := range seed.Albums {
		a := &seed.Albums[i]
		for _, userID := range a.HiddenFor {
			for _, t := range h.tracksByAlbum[a.AppID] {
				h.markHidden(userID, t.UpstreamID)
			}
		}
	}
	for _, items := range h.hidden {
		var albums []*Album
		for itemID := range items {
			if album := h.albumByUpstream[itemID]; album != nil {
				albums = append(albums, album)
			}
		}
		for _, album := range albums {
			for _, track := range h.tracksByAlbum[album.AppID] {
				items[track.UpstreamID] = true
			}
		}
	}
	for appID := range h.albumsByArtist {
		sort.SliceStable(h.albumsByArtist[appID], func(i, j int) bool {
			a, b := h.albumsByArtist[appID][i], h.albumsByArtist[appID][j]
			if !a.AddedAt.Equal(b.AddedAt) {
				return a.AddedAt.After(b.AddedAt)
			}
			if a.Title != b.Title {
				return a.Title < b.Title
			}
			return a.UpstreamID < b.UpstreamID
		})
	}
	h.mux = h.routes()
	return h, nil
}

func (h *Handler) markHidden(userID, itemID string) {
	if h.hidden[userID] == nil {
		h.hidden[userID] = make(map[string]bool)
	}
	h.hidden[userID][itemID] = true
}

func albumTrackLess(a, b *Track) bool {
	if a.Disc != b.Disc {
		return a.Disc < b.Disc
	}
	if a.No != b.No {
		return a.No < b.No
	}
	if a.Title != b.Title {
		return a.Title < b.Title
	}
	return a.UpstreamID < b.UpstreamID
}

func (h *Handler) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /System/Info/Public", h.publicSystemInfo)
	mux.HandleFunc("POST /Users/AuthenticateByName", h.authenticateByName)
	mux.HandleFunc("POST /Users/AuthenticateWithQuickConnect", h.authenticateWithQuickConnect)
	mux.HandleFunc("GET /Users/Me", h.usersMe)
	mux.HandleFunc("POST /Sessions/Logout", h.logout)
	mux.HandleFunc("GET /QuickConnect/Enabled", h.quickConnectEnabledHandler)
	mux.HandleFunc("POST /QuickConnect/Initiate", h.quickConnectInitiate)
	mux.HandleFunc("GET /QuickConnect/Connect", h.quickConnectConnect)
	mux.HandleFunc("POST /QuickConnect/Authorize", h.quickConnectAuthorize)
	mux.HandleFunc("GET /UserViews", h.userViews)
	mux.HandleFunc("GET /Items", h.itemsWithPlaylists)
	mux.HandleFunc("GET /Items/{itemID}", h.itemWithPlaylists)
	mux.HandleFunc("DELETE /Items/{itemID}", h.deleteItem)
	mux.HandleFunc("GET /Items/{itemID}/Images/{imageType}", h.image)
	mux.HandleFunc("GET /Playlists/{playlistID}", h.playlist)
	mux.HandleFunc("POST /Playlists", h.createPlaylist)
	mux.HandleFunc("POST /Playlists/{playlistID}", h.updatePlaylist)
	mux.HandleFunc("GET /Playlists/{playlistID}/Items", h.playlistEntries)
	mux.HandleFunc("POST /Playlists/{playlistID}/Items", h.addPlaylistItems)
	mux.HandleFunc("DELETE /Playlists/{playlistID}/Items", h.removePlaylistItems)
	mux.HandleFunc("POST /Playlists/{playlistID}/Items/{entryID}/Move/{index}", h.movePlaylistItem)
	mux.HandleFunc("GET /Persons", h.persons)
	mux.HandleFunc("GET /Persons/{personID}", h.person)
	mux.HandleFunc("GET /Persons/{personID}/Images/{imageType}", h.image)
	mux.HandleFunc("GET /Search/Hints", h.searchHints)
	mux.HandleFunc("POST /Items/{itemID}/PlaybackInfo", h.playbackInfo)
	mux.HandleFunc("GET /Items/{itemID}/PlaybackInfo", h.playbackInfo)
	mux.HandleFunc("GET /Audio/{itemID}/stream", h.audio)
	mux.HandleFunc("GET /Audio/{itemID}/universal", h.audioUniversal)
	mux.HandleFunc("POST /UserFavoriteItems/{itemID}", h.favorite)
	mux.HandleFunc("DELETE /UserFavoriteItems/{itemID}", h.favorite)
	mux.HandleFunc("GET /UserItems/{itemID}/UserData", h.userData)
	mux.HandleFunc("POST /UserPlayedItems/{itemID}", h.played)
	mux.HandleFunc("DELETE /UserPlayedItems/{itemID}", h.played)
	mux.HandleFunc("POST /Sessions/Playing", h.playbackReport("start"))
	mux.HandleFunc("POST /Sessions/Playing/Progress", h.playbackReport("progress"))
	mux.HandleFunc("POST /Sessions/Playing/Stopped", h.playbackReport("stop"))
	return mux
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &statusRecorder{ResponseWriter: w}
	h.mux.ServeHTTP(rec, r)
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	info, _ := parseClientInfo(r.Header.Get("Authorization"))
	h.mu.Lock()
	if len(h.requests) < 4096 {
		h.requests = append(h.requests, RequestRecord{
			Method:   r.Method,
			Path:     r.URL.Path,
			Query:    redactQuery(r.URL.Query()),
			Status:   status,
			Client:   info.Client,
			Device:   info.Device,
			DeviceID: info.DeviceID,
			Version:  info.Version,
			HasToken: info.Token != "",
			At:       h.now(),
		})
	}
	h.mu.Unlock()
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

type clientInfo struct {
	Client   string
	Device   string
	DeviceID string
	Version  string
	Token    string
}

func parseClientInfo(header string) (clientInfo, bool) {
	header = strings.TrimSpace(header)
	if header == "" {
		return clientInfo{}, false
	}
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "MediaBrowser") {
		return clientInfo{}, false
	}
	parts := splitHeaderParams(rest)
	if len(parts) == 0 {
		return clientInfo{}, false
	}
	values := make(map[string]string, len(parts))
	for _, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	return clientInfo{
		Client:   values["client"],
		Device:   values["device"],
		DeviceID: values["deviceid"],
		Version:  values["version"],
		Token:    values["token"],
	}, values["client"] != "" || values["deviceid"] != "" || values["token"] != ""
}

func splitHeaderParams(s string) []string {
	var out []string
	start := 0
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			quoted = !quoted
		case ',':
			if !quoted {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(s[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

func requireClientInfo(r *http.Request) (clientInfo, bool) {
	info, ok := parseClientInfo(r.Header.Get("Authorization"))
	if !ok || info.Client == "" || info.Device == "" || info.DeviceID == "" || info.Version == "" {
		return clientInfo{}, false
	}
	return info, true
}

func (h *Handler) authenticate(r *http.Request) (*User, string, bool) {
	info, ok := parseClientInfo(r.Header.Get("Authorization"))
	if !ok || info.Token == "" {
		return nil, "", false
	}
	h.mu.Lock()
	session, ok := h.tokens[info.Token]
	h.mu.Unlock()
	if !ok {
		return nil, "", false
	}
	user := h.usersByUpstream[session.UserID]
	if user == nil {
		return nil, "", false
	}
	return user, info.Token, true
}

func (h *Handler) requireUser(w http.ResponseWriter, r *http.Request) (*User, bool) {
	user, _, ok := h.authenticate(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return nil, false
	}
	return user, true
}

// newToken models Jellyfin's device registry: a user signing in again from a
// device ID that already has a token gets that same token back, so signing
// out from one client revokes it for every client sharing the (user, device)
// pair. Real Jellyfin behaves this way; a fake that always minted a new token
// hid the cross-session revocation the app must avoid.
func (h *Handler) newToken(user *User, info clientInfo) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for token, state := range h.tokens {
		if state.UserID == user.UpstreamID && state.DeviceID == info.DeviceID {
			return token
		}
	}
	token := randomToken(32)
	h.tokens[token] = tokenState{
		UserID:   user.UpstreamID,
		DeviceID: info.DeviceID,
		Client:   info,
		Created:  h.now(),
	}
	return token
}

func (h *Handler) tokenCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.tokens)
}

// ActiveTokens reports how many fake upstream tokens are live. Tests use it to
// prove Quick Connect retries do not mint duplicates.
func (h *Handler) ActiveTokens() int {
	return h.tokenCount()
}

// Requests returns a copy of the redacted request log.
func (h *Handler) Requests() []RequestRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]RequestRecord, len(h.requests))
	for i, r := range h.requests {
		out[i] = r
		out[i].Query = cloneValues(r.Query)
	}
	return out
}

// SetTranscodingEnabled models a Jellyfin server with or without a working
// audio encoder. When disabled, PlaybackInfo stops advertising transcoding and
// /Audio/{id}/universal refuses a transcode request instead of pretending.
func (h *Handler) SetTranscodingEnabled(enabled bool) {
	h.mu.Lock()
	h.transcodingEnabled = enabled
	h.mu.Unlock()
}

// SetTranscodeDelay slows progressive transcode responses so a test can
// observe the app's bounded preparation state without racing a fast fixture.
func (h *Handler) SetTranscodeDelay(delay time.Duration) {
	h.mu.Lock()
	h.transcodeDelay = delay
	h.mu.Unlock()
}

func (h *Handler) transcodePolicy() (enabled bool, delay time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.transcodingEnabled, h.transcodeDelay
}

// Reports returns a copy of playback reports received from the app.
func (h *Handler) Reports() []PlaybackReport {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]PlaybackReport(nil), h.reports...)
}

// RequestRecord is one observed upstream request with credentials and secrets
// removed.
type RequestRecord struct {
	Method   string
	Path     string
	Query    url.Values
	Status   int
	Client   string
	Device   string
	DeviceID string
	Version  string
	HasToken bool
	At       time.Time
}

// PlaybackReport is a fake upstream playback notification.
type PlaybackReport struct {
	Kind          string
	UserID        string
	ItemID        string
	MediaSourceID string
	PlaySessionID string
	PositionTicks *int64
	IsPaused      *bool
	PlayMethod    string
	At            time.Time
}

func redactQuery(q url.Values) url.Values {
	out := cloneValues(q)
	for key := range out {
		switch strings.ToLower(key) {
		case "secret", "token", "apikey", "api_key", "password", "pw":
			out[key] = []string{"[redacted]"}
		}
	}
	return out
}

func cloneValues(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for key, values := range q {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func randomCode() string {
	// A 6-digit numeric code matches Jellyfin Quick Connect.
	max := 1_000_000
	buf := make([]byte, 4)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable")
	}
	n := (int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])) % max
	return fmt.Sprintf("%06d", n)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeNoContent(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNoContent)
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(body).Decode(dst); err != nil {
		return false
	}
	return true
}

func queryInt(r *http.Request, key string, def int) (int, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

func queryBool(r *http.Request, key string) bool {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return false
	}
	v, err := strconv.ParseBool(raw)
	return err == nil && v
}

func queryList(r *http.Request, key string) []string {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func ioDiscard(r io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 1<<20))
}
