// Package fixture loads the canonical synthetic seed for explicit local
// development only. It never provides production identities.
package fixture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const maxSeedBytes = 16 << 20

// Fixture is the app-side alias and local-state view of the shared seed.
type Fixture struct {
	Path         string
	Library      Library
	Users        []User
	UserByApp    map[string]*User
	UserBySource map[string]*User

	AlbumBySource       map[string]string
	TrackBySource       map[string]string
	TrackAlbum          map[string]string
	MediaSourceBySource map[string]string
	ArtistByNormalized  map[string]string
	GenreByNormalized   map[string]string
	GenreNameByApp      map[string]string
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
	Favorites  []string
	History    []HistoryEvent
	Continue   *Continue
}

type HistoryEvent struct {
	EventID    string
	TrackID    string
	Event      string
	PositionMs int64
	At         time.Time
}

type Continue struct {
	TrackID    string
	PositionMs int64
	DurationMs int64
}

// Load reads the canonical seed and builds aliases and fixture-only state.
func Load(path string) (*Fixture, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open fixture seed: %w", err)
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxSeedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxSeedBytes {
		return nil, errors.New("fixture seed exceeds size limit")
	}
	return decode(path, body)
}

func decode(path string, body []byte) (*Fixture, error) {
	var doc seedDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if doc.Version != "1" {
		return nil, fmt.Errorf("unsupported fixture seed version %q", doc.Version)
	}
	if doc.Library.ID == "" || doc.Library.Name == "" || doc.Fake.Library == "" {
		return nil, errors.New("fixture seed has no library mapping")
	}
	f := &Fixture{
		Path:                path,
		Library:             Library{AppID: doc.Library.ID, UpstreamID: doc.Fake.Library, Name: doc.Library.Name},
		UserByApp:           make(map[string]*User, len(doc.Users)),
		UserBySource:        make(map[string]*User, len(doc.Users)),
		AlbumBySource:       make(map[string]string, len(doc.Albums)),
		TrackBySource:       make(map[string]string, len(doc.Tracks)),
		TrackAlbum:          make(map[string]string, len(doc.Tracks)),
		MediaSourceBySource: make(map[string]string, len(doc.Tracks)),
		ArtistByNormalized:  make(map[string]string, len(doc.Artists)),
		GenreByNormalized:   make(map[string]string, len(doc.Genres)),
		GenreNameByApp:      make(map[string]string, len(doc.Genres)),
	}
	for _, artist := range doc.Artists {
		if artist.NormalizedName != "" && artist.ID != "" {
			f.ArtistByNormalized[artist.NormalizedName] = artist.ID
		}
	}
	for _, genre := range doc.Genres {
		if genre.NormalizedName != "" && genre.ID != "" {
			f.GenreByNormalized[genre.NormalizedName] = genre.ID
		}
		if genre.ID != "" && genre.Name != "" {
			f.GenreNameByApp[genre.ID] = genre.Name
		}
	}
	for _, album := range doc.Albums {
		mapped := doc.Fake.Albums[album.ID]
		if mapped.ItemID != "" {
			f.AlbumBySource[mapped.ItemID] = album.ID
		}
	}
	for _, track := range doc.Tracks {
		mapped := doc.Fake.Tracks[track.ID]
		if mapped.ItemID == "" {
			continue
		}
		f.TrackBySource[mapped.ItemID] = track.ID
		f.TrackAlbum[track.ID] = track.AlbumID
		if mapped.MediaSourceID != "" {
			f.MediaSourceBySource[mapped.MediaSourceID] = appSourceAlias(track.ID)
		}
	}
	// The positive Home scenario is the only fixture-provided resume state.
	var positiveContinue *Continue
	if doc.Scenarios.Home.Positive.Continue != nil {
		positiveContinue = &Continue{
			TrackID:    doc.Scenarios.Home.Positive.Continue.TrackID,
			PositionMs: doc.Scenarios.Home.Positive.Continue.PositionMs,
			DurationMs: doc.Scenarios.Home.Positive.Continue.DurationMs,
		}
	}
	for _, raw := range doc.Users {
		upstream := doc.Fake.Users[raw.ID]
		if upstream == "" {
			return nil, fmt.Errorf("fixture user %q has no upstream mapping", raw.ID)
		}
		user := &User{
			AppID:      raw.ID,
			UpstreamID: upstream,
			Name:       raw.Name,
			Favorites:  append([]string(nil), raw.Favorites...),
		}
		for _, event := range raw.History {
			user.History = append(user.History, HistoryEvent{
				EventID:    event.EventID,
				TrackID:    event.TrackID,
				Event:      event.Event,
				PositionMs: event.PositionMs,
				At:         event.At,
			})
		}
		if positiveContinue != nil && doc.Scenarios.Home.Positive.UserID == raw.ID {
			user.Continue = positiveContinue
		}
		f.Users = append(f.Users, *user)
	}
	for i := range f.Users {
		user := &f.Users[i]
		f.UserByApp[user.AppID] = user
		f.UserBySource[user.UpstreamID] = user
	}
	return f, nil
}

func appSourceAlias(trackID string) string {
	suffix := strings.TrimPrefix(trackID, "trk-")
	if suffix == "" {
		suffix = trackID
	}
	return "src-" + suffix
}

func (f *Fixture) AlbumID(sourceID string) string {
	if f == nil {
		return ""
	}
	return f.AlbumBySource[sourceID]
}

func (f *Fixture) TrackID(sourceID string) string {
	if f == nil {
		return ""
	}
	return f.TrackBySource[sourceID]
}

func (f *Fixture) MediaSourceID(sourceID string) string {
	if f == nil {
		return ""
	}
	return f.MediaSourceBySource[sourceID]
}

func (f *Fixture) ArtistID(normalizedName string) string {
	if f == nil {
		return ""
	}
	return f.ArtistByNormalized[normalizedName]
}

func (f *Fixture) GenreID(normalizedName string) string {
	if f == nil {
		return ""
	}
	return f.GenreByNormalized[normalizedName]
}

func (f *Fixture) GenreName(appID string) string {
	if f == nil {
		return ""
	}
	return f.GenreNameByApp[appID]
}

func (f *Fixture) UserByUpstreamID(sourceID string) *User {
	if f == nil {
		return nil
	}
	return f.UserBySource[sourceID]
}

type seedDocument struct {
	Version     string       `json:"version"`
	GeneratedAt time.Time    `json:"generatedAt"`
	Library     rawLibrary   `json:"library"`
	Users       []rawUser    `json:"users"`
	Artists     []rawArtist  `json:"artists"`
	Genres      []rawGenre   `json:"genres"`
	Albums      []rawAlbum   `json:"albums"`
	Tracks      []rawTrack   `json:"tracks"`
	Fake        rawFake      `json:"fakeUpstream"`
	Scenarios   rawScenarios `json:"scenarios"`
}

type rawLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type rawUser struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Favorites []string          `json:"favorites"`
	History   []rawHistoryEvent `json:"history"`
}

type rawHistoryEvent struct {
	EventID    string    `json:"eventId"`
	TrackID    string    `json:"trackId"`
	Event      string    `json:"event"`
	PositionMs int64     `json:"positionMs"`
	At         time.Time `json:"at"`
}

type rawArtist struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	NormalizedName string `json:"normalizedName"`
}

type rawGenre struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	NormalizedName string `json:"normalizedName"`
}

type rawAlbum struct {
	ID string `json:"id"`
}

type rawTrack struct {
	ID      string `json:"id"`
	AlbumID string `json:"albumId"`
}

type rawFake struct {
	Library string                  `json:"library"`
	Users   map[string]string       `json:"users"`
	Albums  map[string]rawFakeAlbum `json:"albums"`
	Tracks  map[string]rawFakeTrack `json:"tracks"`
}

type rawFakeAlbum struct {
	ItemID string `json:"itemId"`
}

type rawFakeTrack struct {
	ItemID        string `json:"itemId"`
	MediaSourceID string `json:"mediaSourceId"`
}

type rawScenarios struct {
	Home struct {
		Positive struct {
			UserID   string `json:"userId"`
			Continue *struct {
				TrackID    string `json:"trackId"`
				PositionMs int64  `json:"positionMs"`
				DurationMs int64  `json:"durationMs"`
			} `json:"continue"`
		} `json:"positive"`
	} `json:"home"`
}
