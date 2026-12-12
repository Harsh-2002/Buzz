package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

const maxSeedBytes = 16 << 20

// Seed is the fake Jellyfin's resolved view of the shared fixture seed.
//
// App IDs are fixture aliases (for example art-1, alb-1, trk-101). Upstream
// IDs come only from fakeUpstream and deliberately do not match the aliases.
// The handler never derives an app ID from a name and never hashes one.
type Seed struct {
	Server  Server
	Library Library
	Users   []User
	Artists []Artist
	Genres  []Genre
	Albums  []Album
	Tracks  []Track
}

type Server struct {
	ID      string
	Name    string
	Version string
}

type Library struct {
	AppID      string
	UpstreamID string
	Name       string
}

type User struct {
	AppID      string
	UpstreamID string
	Name       string
	Password   string          // synthetic fixture credential, never a real secret
	Favorites  []string        // upstream album/track IDs
	Hidden     map[string]bool // upstream album/track IDs
}

type Artist struct {
	AppID          string
	PersonID       string // /Persons ID
	ArtistItemID   string // /Items artist item ID
	Name           string
	NormalizedName string
	GenreIDs       []string
	ArtAlbumAppID  string
}

type Genre struct {
	AppID          string
	Name           string
	NormalizedName string
	SourceNames    []string
}

type Album struct {
	AppID         string
	UpstreamID    string
	Title         string
	ArtistAppID   string
	AlbumArtistID string // upstream ID used in AlbumArtists[].Id
	Year          int
	GenreIDs      []string
	DiscCount     int
	ArtTag        string // empty means no artwork
	AddedAt       time.Time
	HiddenFor     []string // upstream user IDs
}

type Track struct {
	AppID         string
	UpstreamID    string
	AlbumAppID    string
	ArtistAppID   string // empty means null in the seed
	Title         string
	Disc          int
	No            int
	DurationMs    int
	GenreIDs      []string
	Playback      Playback
	MediaSourceID string
	HiddenFor     []string // upstream user IDs
}

type Playback struct {
	Container    string
	Codec        string
	BitrateKbps  int
	SampleRateHz int
	Channels     int
	Supported    bool
	ContentType  string
}

// LoadSeed reads the canonical shared seed. The fake only reads this file; it
// never writes shared fixtures.
func LoadSeed(path string) (Seed, error) {
	f, err := os.Open(path)
	if err != nil {
		return Seed{}, fmt.Errorf("open fixture seed: %w", err)
	}
	defer f.Close()
	seed, err := DecodeSeed(io.LimitReader(f, maxSeedBytes+1))
	if err != nil {
		return Seed{}, fmt.Errorf("decode fixture seed: %w", err)
	}
	return seed, nil
}

// DecodeSeed parses one canonical fixture seed document.
func DecodeSeed(r io.Reader) (Seed, error) {
	limited := io.LimitReader(r, maxSeedBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return Seed{}, err
	}
	if len(body) > maxSeedBytes {
		return Seed{}, errors.New("fixture seed exceeds size limit")
	}
	var doc seedDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return Seed{}, err
	}
	return doc.resolve()
}

type seedDocument struct {
	Version     string          `json:"version"`
	GeneratedAt time.Time       `json:"generatedAt"`
	Library     rawLibrary      `json:"library"`
	Users       []rawUser       `json:"users"`
	Artists     []rawArtist     `json:"artists"`
	Genres      []rawGenre      `json:"genres"`
	Albums      []rawAlbum      `json:"albums"`
	Tracks      []rawTrack      `json:"tracks"`
	Fake        rawFakeUpstream `json:"fakeUpstream"`
}

type rawLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type rawUser struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Favorites []string          `json:"favorites"`
	History   []json.RawMessage `json:"history"`
}

type rawArtist struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	NormalizedName string   `json:"normalizedName"`
	Genres         []string `json:"genres"`
	ArtAlbumID     string   `json:"artAlbumId"`
}

type rawGenre struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	NormalizedName string   `json:"normalizedName"`
	SourceNames    []string `json:"sourceNames"`
}

type rawAlbum struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ArtistID  string    `json:"artistId"`
	Year      int       `json:"year"`
	Genres    []string  `json:"genres"`
	DiscCount int       `json:"discCount"`
	ArtTag    *string   `json:"artTag"`
	AddedAt   time.Time `json:"addedAt"`
	HiddenFor []string  `json:"hiddenFor"`
}

type rawPlayback struct {
	Container    string `json:"container"`
	Codec        string `json:"codec"`
	BitrateKbps  int    `json:"bitrateKbps"`
	SampleRateHz int    `json:"sampleRateHz"`
	Channels     int    `json:"channels"`
	Supported    bool   `json:"supported"`
}

type rawTrack struct {
	ID         string      `json:"id"`
	AlbumID    string      `json:"albumId"`
	ArtistID   *string     `json:"artistId"`
	Title      string      `json:"title"`
	Disc       int         `json:"disc"`
	No         int         `json:"no"`
	DurationMs int         `json:"durationMs"`
	Genres     []string    `json:"genres"`
	Playback   rawPlayback `json:"playback"`
	HiddenFor  []string    `json:"hiddenFor"`
}

type rawFakeUpstream struct {
	Library string                   `json:"library"`
	Users   map[string]string        `json:"users"`
	Artists map[string]rawFakeArtist `json:"artists"`
	Genres  map[string][]string      `json:"genres"`
	Albums  map[string]rawFakeAlbum  `json:"albums"`
	Tracks  map[string]rawFakeTrack  `json:"tracks"`
	Hidden  map[string]rawFakeHidden `json:"hidden"`
}

type rawFakeArtist struct {
	PersonID     string `json:"personId"`
	ArtistItemID string `json:"artistItemId"`
}

type rawFakeAlbum struct {
	ItemID        string `json:"itemId"`
	AlbumArtistID string `json:"albumArtistId"`
}

type rawFakeTrack struct {
	ItemID        string `json:"itemId"`
	MediaSourceID string `json:"mediaSourceId"`
}

type rawFakeHidden struct {
	Albums []string `json:"albums"`
	Tracks []string `json:"tracks"`
}

func (d seedDocument) resolve() (Seed, error) {
	if d.Version != "1" {
		return Seed{}, fmt.Errorf("unsupported fixture seed version %q", d.Version)
	}
	if d.Library.ID == "" || d.Library.Name == "" {
		return Seed{}, errors.New("seed has no library")
	}
	if len(d.Users) == 0 {
		return Seed{}, errors.New("seed has no users")
	}
	if len(d.Artists) == 0 {
		return Seed{}, errors.New("seed has no artists")
	}
	if len(d.Genres) == 0 {
		return Seed{}, errors.New("seed has no genres")
	}
	if len(d.Albums) == 0 {
		return Seed{}, errors.New("seed has no albums")
	}
	if len(d.Tracks) == 0 {
		return Seed{}, errors.New("seed has no tracks")
	}
	if d.Fake.Library == "" {
		return Seed{}, errors.New("seed has no fakeUpstream.library")
	}
	if d.Fake.Library == d.Library.ID {
		return Seed{}, errors.New("fakeUpstream.library must differ from the app library ID")
	}
	if !validID(d.Fake.Library) {
		return Seed{}, fmt.Errorf("invalid fakeUpstream.library %q", d.Fake.Library)
	}

	seed := Seed{
		Server: Server{
			ID:      "srv-jellyfin-fixture",
			Name:    "Jellyfin",
			Version: "12.4.0",
		},
		Library: Library{
			AppID:      d.Library.ID,
			UpstreamID: d.Fake.Library,
			Name:       d.Library.Name,
		},
	}

	albumsByApp := make(map[string]rawAlbum, len(d.Albums))
	for _, a := range d.Albums {
		if _, dup := albumsByApp[a.ID]; dup {
			return Seed{}, fmt.Errorf("duplicate album ID %q", a.ID)
		}
		albumsByApp[a.ID] = a
	}
	tracksByApp := make(map[string]rawTrack, len(d.Tracks))
	for _, t := range d.Tracks {
		if _, dup := tracksByApp[t.ID]; dup {
			return Seed{}, fmt.Errorf("duplicate track ID %q", t.ID)
		}
		tracksByApp[t.ID] = t
	}
	artistsByApp := make(map[string]rawArtist, len(d.Artists))
	for _, a := range d.Artists {
		if _, dup := artistsByApp[a.ID]; dup {
			return Seed{}, fmt.Errorf("duplicate artist ID %q", a.ID)
		}
		artistsByApp[a.ID] = a
	}
	genresByApp := make(map[string]rawGenre, len(d.Genres))
	for _, g := range d.Genres {
		if _, dup := genresByApp[g.ID]; dup {
			return Seed{}, fmt.Errorf("duplicate genre ID %q", g.ID)
		}
		genresByApp[g.ID] = g
	}
	seenUsers := make(map[string]bool, len(d.Users))
	for _, u := range d.Users {
		if seenUsers[u.ID] {
			return Seed{}, fmt.Errorf("duplicate user ID %q", u.ID)
		}
		seenUsers[u.ID] = true
	}

	upstreamItems := map[string]string{d.Fake.Library: "library"}
	for _, a := range d.Artists {
		if a.ArtAlbumID != "" {
			if _, ok := albumsByApp[a.ArtAlbumID]; !ok {
				return Seed{}, fmt.Errorf("artist %q references unknown art album %q", a.ID, a.ArtAlbumID)
			}
		}
	}
	upstreamPeople := make(map[string]string, len(d.Artists))
	for appID := range artistsByApp {
		f, ok := d.Fake.Artists[appID]
		if !ok {
			return Seed{}, fmt.Errorf("fakeUpstream.artists is missing %q", appID)
		}
		if f.PersonID == "" || f.ArtistItemID == "" {
			return Seed{}, fmt.Errorf("fakeUpstream artist %q needs personId and artistItemId", appID)
		}
		if !validID(f.PersonID) || !validID(f.ArtistItemID) {
			return Seed{}, fmt.Errorf("fakeUpstream artist %q has an invalid upstream ID", appID)
		}
		if f.PersonID == appID || f.ArtistItemID == appID {
			return Seed{}, fmt.Errorf("fakeUpstream artist %q must not reuse the app alias", appID)
		}
		if prev, dup := upstreamItems[f.ArtistItemID]; dup {
			return Seed{}, fmt.Errorf("upstream item ID %q collides with %s", f.ArtistItemID, prev)
		}
		upstreamItems[f.ArtistItemID] = "artist item " + appID
		if prev, dup := upstreamPeople[f.PersonID]; dup {
			return Seed{}, fmt.Errorf("upstream person ID %q collides with %s", f.PersonID, prev)
		}
		upstreamPeople[f.PersonID] = "person " + appID
	}

	// Resolve every album's upstream item and album-artist ID first so tracks
	// and favorites can refer to either app aliases or resolved upstream IDs.
	type resolvedAlbum struct {
		upstreamID    string
		albumArtistID string
	}
	albumIDs := make(map[string]resolvedAlbum, len(d.Albums))
	for appID, a := range albumsByApp {
		f, ok := d.Fake.Albums[appID]
		if !ok {
			return Seed{}, fmt.Errorf("fakeUpstream.albums is missing %q", appID)
		}
		if f.ItemID == "" || f.AlbumArtistID == "" {
			return Seed{}, fmt.Errorf("fakeUpstream album %q needs itemId and albumArtistId", appID)
		}
		if !validID(f.ItemID) || !validID(f.AlbumArtistID) {
			return Seed{}, fmt.Errorf("fakeUpstream album %q has an invalid upstream ID", appID)
		}
		if f.ItemID == appID || f.AlbumArtistID == appID {
			return Seed{}, fmt.Errorf("fakeUpstream album %q must not reuse the app alias", appID)
		}
		if prev, dup := upstreamItems[f.ItemID]; dup {
			return Seed{}, fmt.Errorf("upstream item ID %q collides with %s", f.ItemID, prev)
		}
		upstreamItems[f.ItemID] = "album " + appID
		if _, ok := artistsByApp[a.ArtistID]; !ok {
			return Seed{}, fmt.Errorf("album %q references unknown artist %q", appID, a.ArtistID)
		}
		albumIDs[appID] = resolvedAlbum{upstreamID: f.ItemID, albumArtistID: f.AlbumArtistID}
	}

	upstreamTracks := make(map[string]string, len(d.Tracks))
	for appID, t := range tracksByApp {
		f, ok := d.Fake.Tracks[appID]
		if !ok {
			return Seed{}, fmt.Errorf("fakeUpstream.tracks is missing %q", appID)
		}
		if f.ItemID == "" || f.MediaSourceID == "" {
			return Seed{}, fmt.Errorf("fakeUpstream track %q needs itemId and mediaSourceId", appID)
		}
		if !validID(f.ItemID) || !validID(f.MediaSourceID) {
			return Seed{}, fmt.Errorf("fakeUpstream track %q has an invalid upstream ID", appID)
		}
		if f.ItemID == appID {
			return Seed{}, fmt.Errorf("fakeUpstream track %q must not reuse the app alias", appID)
		}
		if prev, dup := upstreamItems[f.ItemID]; dup {
			return Seed{}, fmt.Errorf("upstream item ID %q collides with %s", f.ItemID, prev)
		}
		upstreamItems[f.ItemID] = "track " + appID
		if _, ok := albumsByApp[t.AlbumID]; !ok {
			return Seed{}, fmt.Errorf("track %q references unknown album %q", appID, t.AlbumID)
		}
		if t.ArtistID != nil {
			if _, ok := artistsByApp[*t.ArtistID]; !ok {
				return Seed{}, fmt.Errorf("track %q references unknown artist %q", appID, *t.ArtistID)
			}
		}
		upstreamTracks[appID] = f.ItemID
	}

	// Users, favorites, and both visibility sources.
	for _, u := range d.Users {
		upstreamUser, ok := d.Fake.Users[u.ID]
		if !ok || upstreamUser == "" {
			return Seed{}, fmt.Errorf("fakeUpstream.users is missing %q", u.ID)
		}
		if !validID(upstreamUser) || upstreamUser == u.ID {
			return Seed{}, fmt.Errorf("fakeUpstream user %q must have a distinct valid ID", u.ID)
		}
		user := User{
			AppID:      u.ID,
			UpstreamID: upstreamUser,
			Name:       u.Name,
			// FIXTURES.md documents fixture-<appUserID> as the fake
			// Jellyfin's synthetic credential. It is not a real secret.
			Password: "fixture-" + u.ID,
			Hidden:   make(map[string]bool),
		}
		for _, favorite := range u.Favorites {
			itemID, ok := albumIDs[favorite]
			if !ok {
				trackID, trackOK := upstreamTracks[favorite]
				if !trackOK {
					return Seed{}, fmt.Errorf("user %q favorites unknown item %q", u.ID, favorite)
				}
				user.Favorites = append(user.Favorites, trackID)
				continue
			}
			user.Favorites = append(user.Favorites, itemID.upstreamID)
		}
		if h, ok := d.Fake.Hidden[u.ID]; ok {
			for _, albumID := range h.Albums {
				resolved, ok := albumIDs[albumID]
				if !ok {
					return Seed{}, fmt.Errorf("hidden album %q for %q is unknown", albumID, u.ID)
				}
				user.Hidden[resolved.upstreamID] = true
			}
			for _, trackID := range h.Tracks {
				resolved, ok := upstreamTracks[trackID]
				if !ok {
					return Seed{}, fmt.Errorf("hidden track %q for %q is unknown", trackID, u.ID)
				}
				user.Hidden[resolved] = true
			}
		}
		seed.Users = append(seed.Users, user)
	}

	for _, a := range d.Artists {
		f := d.Fake.Artists[a.ID]
		artist := Artist{
			AppID:          a.ID,
			PersonID:       f.PersonID,
			ArtistItemID:   f.ArtistItemID,
			Name:           a.Name,
			NormalizedName: a.NormalizedName,
			GenreIDs:       append([]string(nil), a.Genres...),
			ArtAlbumAppID:  a.ArtAlbumID,
		}
		for _, genreID := range artist.GenreIDs {
			if _, ok := genresByApp[genreID]; !ok {
				return Seed{}, fmt.Errorf("artist %q references unknown genre %q", a.ID, genreID)
			}
		}
		seed.Artists = append(seed.Artists, artist)
	}

	for _, g := range d.Genres {
		sourceNames := d.Fake.Genres[g.ID]
		if len(sourceNames) == 0 {
			sourceNames = []string{g.Name}
		}
		seed.Genres = append(seed.Genres, Genre{
			AppID:          g.ID,
			Name:           g.Name,
			NormalizedName: g.NormalizedName,
			SourceNames:    append([]string(nil), sourceNames...),
		})
	}

	for _, a := range d.Albums {
		resolved := albumIDs[a.ID]
		album := Album{
			AppID:         a.ID,
			UpstreamID:    resolved.upstreamID,
			Title:         a.Title,
			ArtistAppID:   a.ArtistID,
			AlbumArtistID: resolved.albumArtistID,
			Year:          a.Year,
			GenreIDs:      append([]string(nil), a.Genres...),
			DiscCount:     a.DiscCount,
			AddedAt:       a.AddedAt,
		}
		if a.ArtTag != nil {
			if *a.ArtTag == "" {
				return Seed{}, fmt.Errorf("album %q has an empty artTag", a.ID)
			}
			album.ArtTag = *a.ArtTag
		}
		for _, genreID := range album.GenreIDs {
			if _, ok := genresByApp[genreID]; !ok {
				return Seed{}, fmt.Errorf("album %q references unknown genre %q", a.ID, genreID)
			}
		}
		hiddenFor, err := resolveHiddenUsers(a.HiddenFor, d.Users, d.Fake.Users)
		if err != nil {
			return Seed{}, err
		}
		album.HiddenFor = hiddenFor
		seed.Albums = append(seed.Albums, album)
	}

	for _, t := range d.Tracks {
		item := d.Fake.Tracks[t.ID]
		track := Track{
			AppID:         t.ID,
			UpstreamID:    item.ItemID,
			AlbumAppID:    t.AlbumID,
			Title:         t.Title,
			Disc:          t.Disc,
			No:            t.No,
			DurationMs:    t.DurationMs,
			GenreIDs:      append([]string(nil), t.Genres...),
			Playback:      playbackFrom(t.Playback),
			MediaSourceID: item.MediaSourceID,
		}
		if t.ArtistID != nil {
			track.ArtistAppID = *t.ArtistID
		}
		for _, genreID := range track.GenreIDs {
			if _, ok := genresByApp[genreID]; !ok {
				return Seed{}, fmt.Errorf("track %q references unknown genre %q", t.ID, genreID)
			}
		}
		hiddenFor, err := resolveHiddenUsers(t.HiddenFor, d.Users, d.Fake.Users)
		if err != nil {
			return Seed{}, err
		}
		track.HiddenFor = hiddenFor
		seed.Tracks = append(seed.Tracks, track)
	}

	if err := seed.validate(); err != nil {
		return Seed{}, err
	}
	return seed, nil
}

func resolveHiddenUsers(appIDs []string, users []rawUser, mapping map[string]string) ([]string, error) {
	if len(appIDs) == 0 {
		return nil, nil
	}
	known := make(map[string]bool, len(users))
	for _, u := range users {
		known[u.ID] = true
	}
	seen := make(map[string]bool, len(appIDs))
	out := make([]string, 0, len(appIDs))
	for _, appID := range appIDs {
		if !known[appID] {
			return nil, fmt.Errorf("hiddenFor references unknown user %q", appID)
		}
		upstream := mapping[appID]
		if upstream == "" {
			return nil, fmt.Errorf("hiddenFor user %q has no upstream ID", appID)
		}
		if !seen[upstream] {
			seen[upstream] = true
			out = append(out, upstream)
		}
	}
	return out, nil
}

func playbackFrom(p rawPlayback) Playback {
	return Playback{
		Container:    p.Container,
		Codec:        p.Codec,
		BitrateKbps:  p.BitrateKbps,
		SampleRateHz: p.SampleRateHz,
		Channels:     p.Channels,
		Supported:    p.Supported,
		ContentType:  contentTypeFor(p.Container, p.Codec),
	}
}

func contentTypeFor(container, codec string) string {
	switch strings.ToLower(container) {
	case "mp3":
		return "audio/mpeg"
	case "m4a", "mp4":
		return "audio/mp4"
	case "aac":
		return "audio/aac"
	case "flac":
		return "audio/flac"
	case "ogg", "oga":
		return "audio/ogg"
	case "opus":
		return "audio/opus"
	case "wav":
		return "audio/wav"
	}
	switch strings.ToLower(codec) {
	case "mp3":
		return "audio/mpeg"
	case "aac", "alac":
		return "audio/mp4"
	case "flac":
		return "audio/flac"
	case "opus":
		return "audio/opus"
	}
	return "application/octet-stream"
}

func (s Seed) validate() error {
	if !validID(s.Server.ID) || s.Server.Version == "" {
		return errors.New("seed has an invalid server identity")
	}
	if !validID(s.Library.AppID) || !validID(s.Library.UpstreamID) || s.Library.UpstreamID == s.Library.AppID {
		return errors.New("seed has an invalid library identity")
	}
	if len(s.Users) == 0 || len(s.Artists) == 0 || len(s.Genres) == 0 || len(s.Albums) == 0 || len(s.Tracks) == 0 {
		return errors.New("seed has an empty catalog or account set")
	}

	userIDs := map[string]bool{}
	for _, u := range s.Users {
		if !validID(u.AppID) || !validID(u.UpstreamID) || u.UpstreamID == u.AppID {
			return fmt.Errorf("user %q has an invalid identity", u.AppID)
		}
		if userIDs[u.UpstreamID] {
			return fmt.Errorf("duplicate upstream user ID %q", u.UpstreamID)
		}
		userIDs[u.UpstreamID] = true
	}

	albumByApp := map[string]Album{}
	trackByApp := map[string]Track{}
	playableIDs := map[string]bool{}
	upstreamItems := map[string]bool{s.Library.UpstreamID: true}
	for _, a := range s.Albums {
		if !validID(a.AppID) || !validID(a.UpstreamID) || a.UpstreamID == a.AppID {
			return fmt.Errorf("album %q has an invalid identity", a.AppID)
		}
		if upstreamItems[a.UpstreamID] {
			return fmt.Errorf("duplicate upstream item ID %q", a.UpstreamID)
		}
		if albumByApp[a.AppID].AppID != "" {
			return fmt.Errorf("duplicate album ID %q", a.AppID)
		}
		upstreamItems[a.UpstreamID] = true
		playableIDs[a.UpstreamID] = true
		if !validID(a.AlbumArtistID) {
			return fmt.Errorf("album %q has an invalid album artist ID", a.AppID)
		}
		albumByApp[a.AppID] = a
	}
	for _, t := range s.Tracks {
		if !validID(t.AppID) || !validID(t.UpstreamID) || t.UpstreamID == t.AppID {
			return fmt.Errorf("track %q has an invalid identity", t.AppID)
		}
		if upstreamItems[t.UpstreamID] {
			return fmt.Errorf("duplicate upstream item ID %q", t.UpstreamID)
		}
		if trackByApp[t.AppID].AppID != "" {
			return fmt.Errorf("duplicate track ID %q", t.AppID)
		}
		upstreamItems[t.UpstreamID] = true
		playableIDs[t.UpstreamID] = true
		if t.DurationMs < 0 {
			return fmt.Errorf("track %q has a negative duration", t.AppID)
		}
		if !validID(t.MediaSourceID) {
			return fmt.Errorf("track %q has an invalid media source ID", t.AppID)
		}
		if _, ok := albumByApp[t.AlbumAppID]; !ok {
			return fmt.Errorf("track %q references unknown album %q", t.AppID, t.AlbumAppID)
		}
		trackByApp[t.AppID] = t
	}

	artistByApp := map[string]bool{}
	seenPersons := map[string]bool{}
	seenArtistItems := map[string]bool{}
	for _, a := range s.Artists {
		if !validID(a.AppID) || artistByApp[a.AppID] {
			return fmt.Errorf("artist %q has an invalid or duplicate app ID", a.AppID)
		}
		if !validID(a.PersonID) || !validID(a.ArtistItemID) {
			return fmt.Errorf("artist %q has an invalid upstream identity", a.AppID)
		}
		if a.PersonID == a.AppID || a.ArtistItemID == a.AppID || a.PersonID == a.ArtistItemID {
			return fmt.Errorf("artist %q reuses an app alias or upstream identity", a.AppID)
		}
		if upstreamItems[a.PersonID] || upstreamItems[a.ArtistItemID] {
			return fmt.Errorf("artist %q upstream identity collides with an item", a.AppID)
		}
		if seenPersons[a.PersonID] {
			return fmt.Errorf("duplicate person ID %q", a.PersonID)
		}
		if seenArtistItems[a.ArtistItemID] {
			return fmt.Errorf("duplicate artist item ID %q", a.ArtistItemID)
		}
		if a.ArtAlbumAppID != "" {
			if _, ok := albumByApp[a.ArtAlbumAppID]; !ok {
				return fmt.Errorf("artist %q references unknown art album %q", a.AppID, a.ArtAlbumAppID)
			}
		}
		seenPersons[a.PersonID] = true
		seenArtistItems[a.ArtistItemID] = true
		artistByApp[a.AppID] = true
	}

	genreByApp := map[string]bool{}
	for _, g := range s.Genres {
		if !validID(g.AppID) || genreByApp[g.AppID] {
			return fmt.Errorf("genre %q has an invalid or duplicate app ID", g.AppID)
		}
		genreByApp[g.AppID] = true
	}
	for _, a := range s.Artists {
		for _, genreID := range a.GenreIDs {
			if !genreByApp[genreID] {
				return fmt.Errorf("artist %q references unknown genre %q", a.AppID, genreID)
			}
		}
	}
	for _, a := range s.Albums {
		if !artistByApp[a.ArtistAppID] {
			return fmt.Errorf("album %q references unknown artist %q", a.AppID, a.ArtistAppID)
		}
		for _, genreID := range a.GenreIDs {
			if !genreByApp[genreID] {
				return fmt.Errorf("album %q references unknown genre %q", a.AppID, genreID)
			}
		}
		for _, userID := range a.HiddenFor {
			if !userIDs[userID] {
				return fmt.Errorf("album %q is hidden for unknown user %q", a.AppID, userID)
			}
		}
	}
	for _, t := range s.Tracks {
		if t.ArtistAppID != "" && !artistByApp[t.ArtistAppID] {
			return fmt.Errorf("track %q references unknown artist %q", t.AppID, t.ArtistAppID)
		}
		for _, genreID := range t.GenreIDs {
			if !genreByApp[genreID] {
				return fmt.Errorf("track %q references unknown genre %q", t.AppID, genreID)
			}
		}
		for _, userID := range t.HiddenFor {
			if !userIDs[userID] {
				return fmt.Errorf("track %q is hidden for unknown user %q", t.AppID, userID)
			}
		}
	}
	for _, u := range s.Users {
		for _, itemID := range u.Favorites {
			if !playableIDs[itemID] {
				return fmt.Errorf("user %q favorites unknown item %q", u.AppID, itemID)
			}
		}
		for itemID := range u.Hidden {
			if !playableIDs[itemID] {
				return fmt.Errorf("user %q hides unknown item %q", u.AppID, itemID)
			}
		}
	}
	return nil
}

var upstreamIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func validID(id string) bool {
	return upstreamIDPattern.MatchString(id)
}
