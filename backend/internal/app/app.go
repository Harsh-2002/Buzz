package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/api"
	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/config"
	"github.com/Harsh-2002/Buzz/backend/internal/download"
	"github.com/Harsh-2002/Buzz/backend/internal/fixture"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin/fake"
	"github.com/Harsh-2002/Buzz/backend/internal/radio"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/server"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
	"github.com/Harsh-2002/Buzz/backend/internal/web"
)

// App is a runnable service composition.
type App struct {
	Handler        http.Handler
	Store          *store.Store
	Projections    *catalog.Manager
	Downloads      *download.Manager
	Recs           *recs.Manager
	Fixture        *fixture.Fixture
	FixtureHandler *fake.Handler
	FixtureURL     string
	UIBuilt        bool

	fixtureServer *httptest.Server
	apiServer     *api.Server
	station       *radio.Service
}

// New resolves the upstream and builds the root handler. Fixture mode is
// explicit: without config.Fixtures, no seed is read and no fake listener is
// started.
func New(cfg config.Config) (*App, error) {
	// Recommendation tuning is fixed: the hybrid scorer with its reviewed
	// defaults. None of it is deployment configuration.
	return NewWithRecs(cfg, recs.Config{Mode: recs.ModeHybrid, Exploration: 0.05, HalfLife: 90})
}

// NewWithRecs is New with explicit recommendation settings. Production uses
// New; tests use it to exercise the other modes.
func NewWithRecs(cfg config.Config, recsCfg recs.Config) (*App, error) {
	var fx *fixture.Fixture
	var fakeHandler *fake.Handler
	var fixtureServer *httptest.Server
	upstreamURL := cfg.JellyfinURL
	if cfg.Fixtures {
		if cfg.FixtureSeed == "" {
			return nil, errors.New("fixture mode requires a seed path")
		}
		loaded, err := fixture.Load(cfg.FixtureSeed)
		if err != nil {
			return nil, fmt.Errorf("load fixture aliases: %w", err)
		}
		seed, err := fake.LoadSeed(cfg.FixtureSeed)
		if err != nil {
			return nil, fmt.Errorf("load fake Jellyfin seed: %w", err)
		}
		handler, err := fake.NewHandler(seed)
		if err != nil {
			return nil, fmt.Errorf("build fake Jellyfin: %w", err)
		}
		fixtureServer = httptest.NewServer(handler)
		fx = loaded
		fakeHandler = handler
		upstreamURL = fixtureServer.URL
	}

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		if fixtureServer != nil {
			fixtureServer.Close()
		}
		return nil, err
	}
	// downloads and projections are declared here so cleanup can stop
	// preparation workers and in-flight scans before the store and fake
	// upstream they depend on are closed.
	var downloads *download.Manager
	var projections *catalog.Manager
	var reco *recs.Manager
	var station *radio.Service
	cleanup := func() {
		if station != nil {
			_ = station.Close()
		}
		if reco != nil {
			reco.Close()
			reco = nil
		}
		if downloads != nil {
			downloads.Close()
			downloads = nil
		}
		if projections != nil {
			projections.Close()
			projections = nil
		}
		_ = st.Close()
		if fixtureServer != nil {
			fixtureServer.Close()
			fixtureServer = nil
		}
	}
	if fx != nil {
		if err := seedFixture(context.Background(), st, fx); err != nil {
			cleanup()
			return nil, fmt.Errorf("seed fixture state: %w", err)
		}
	}

	var jf *jellyfin.Client
	var apiHandler http.Handler
	var apiServer *api.Server
	origin := cfg.PublicOrigin
	if origin == "" {
		origin = "http://127.0.0.1:8090"
	}
	if upstreamURL != "" {
		jf, err = jellyfin.New(upstreamURL)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("configure Jellyfin client: %w", err)
		}
		projections = catalog.NewManager(jf, fx, catalog.DefaultRefreshInterval,
			catalog.WithSnapshotStore(st),
			catalog.WithRefreshIntervals(func(ctx context.Context, serverID, userID string) (time.Duration, bool) {
				minutes, ok := st.LibraryRefreshMinutes(ctx, serverID, userID)
				return time.Duration(minutes) * time.Minute, ok
			}),
			// A scan that hits one dead session token retries with another
			// live session of the same account instead of dropping the cache.
			catalog.WithSessionFallback(func(ctx context.Context, serverID, userID, excludeToken string) []catalog.User {
				sessions, err := st.LiveSessions(ctx, serverID, userID)
				if err != nil {
					return nil
				}
				others := make([]catalog.User, 0, len(sessions))
				for _, session := range sessions {
					if session.Token == excludeToken {
						continue
					}
					others = append(others, catalog.User{
						ID: session.UserID, ServerID: session.ServerID, Name: session.UserName,
						Token: session.Token, DeviceID: session.DeviceID,
					})
				}
				return others
			}))
		reco = recs.NewManager(recs.Options{Store: st, Config: recsCfg})
		downloads, err = download.NewManager(st, jf, cfg.DataDir, nil)
		if err != nil {
			cleanup()
			return nil, err
		}
		apiServer, err = api.New(api.Options{
			Store: st, Jellyfin: jf, Projections: projections, Downloads: downloads, Recs: reco, Fixtures: fx,
			PublicOrigin: origin, JellyfinWebURL: cfg.JellyfinWebURL, TrustedProxies: cfg.TrustedProxies,
			PartyRadioEnabled: cfg.Radio.Enabled,
		})
		if err != nil {
			cleanup()
			return nil, err
		}
		apiHandler = apiServer
	}

	var radioHandler http.Handler
	if cfg.Radio.Enabled {
		if apiServer == nil {
			cleanup()
			return nil, errors.New("MUSIC_RADIO_ENABLED requires a Jellyfin upstream")
		}
		visibility, err := api.NewRadioVisibility(context.Background(), st)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("load Radio access: %w", err)
		}
		libraryID := cfg.Radio.LibraryID
		allAudio := libraryID == "all"
		if allAudio {
			libraryID = ""
		}
		stationOpts := radio.Options{
			DataDir: filepath.Join(cfg.DataDir, "radio"), JellyfinURL: upstreamURL,
			APIKeyFile: cfg.Radio.APIKeyFile, UserID: cfg.Radio.UserID, LibraryID: libraryID,
			AllAudio: allAudio, AllowHTTP: strings.HasPrefix(upstreamURL, "http://"), CrossfadePath: cfg.Radio.CrossfadePath,
			PublicOrigin: origin, Public: visibility.Public, ClientAddress: apiServer.RadioClientAddress,
		}
		if fakeHandler != nil {
			stationOpts.FixtureAPIKey, stationOpts.UserID, stationOpts.LibraryID, err = fakeHandler.EnableRadio()
			if err != nil {
				cleanup()
				return nil, err
			}
			stationOpts.AllAudio = false
		}
		station, err = radio.New(stationOpts)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("configure Radio station: %w", err)
		}
		radioHandler = apiServer.RadioAccess(station, visibility)
		apiServer.EnableStationDevices()
	}

	var uiHandler http.Handler
	uiBuilt := web.Built()
	if uiBuilt {
		uiHandler = web.Handler()
	}
	root, err := server.New(server.Options{
		DataDir: cfg.DataDir, Upstream: jf, Database: st, APIHandler: apiHandler, UIHandler: uiHandler,
		RadioHandler: radioHandler,
	})
	if err != nil {
		cleanup()
		return nil, err
	}
	fixtureURL := ""
	if fixtureServer != nil {
		fixtureURL = fixtureServer.URL
	}
	return &App{
		Handler: root.Handler(), Store: st, Projections: projections, Downloads: downloads, Recs: reco,
		Fixture: fx, FixtureHandler: fakeHandler, FixtureURL: fixtureURL, UIBuilt: uiBuilt,
		fixtureServer: fixtureServer, apiServer: apiServer, station: station,
	}, nil
}

func seedFixture(ctx context.Context, st *store.Store, fx *fixture.Fixture) error {
	now := time.Now().UTC()
	for _, user := range fx.Users {
		events := make([]store.HistoryEvent, 0, len(user.History))
		for _, event := range user.History {
			events = append(events, store.HistoryEvent{
				EventID: event.EventID, TrackID: event.TrackID, Event: event.Event,
				PositionMs: event.PositionMs, Source: "album", At: event.At,
			})
		}
		if len(events) > 0 {
			if err := st.InsertHistory(ctx, user.UpstreamID, events); err != nil {
				return err
			}
		}
		if user.Continue != nil {
			albumID := fx.TrackAlbum[user.Continue.TrackID]
			if err := st.SeedResumeIfMissing(ctx, user.UpstreamID, user.Continue.TrackID, albumID,
				user.Continue.PositionMs, user.Continue.DurationMs, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// StopPartyRooms ends room event streams before graceful HTTP shutdown.
func (a *App) StopPartyRooms() {
	if a.apiServer != nil {
		a.apiServer.StopPartyRooms()
	}
}

// StopRadio cancels station streaming and begins the shutdown checkpoint.
func (a *App) StopRadio() {
	if a.station != nil {
		a.station.Stop()
	}
}

// Close stops station, room, download preparation and projection work before
// releasing the in-process fixture listener and database handles they depend
// on.
func (a *App) Close() error {
	if a == nil {
		return nil
	}
	a.StopPartyRooms()
	var stationErr error
	if a.station != nil {
		stationErr = a.station.Close()
		a.station = nil
	}
	if a.Recs != nil {
		a.Recs.Close()
		a.Recs = nil
	}
	if a.Downloads != nil {
		a.Downloads.Close()
		a.Downloads = nil
	}
	if a.Projections != nil {
		a.Projections.Close()
		a.Projections = nil
	}
	if a.fixtureServer != nil {
		a.fixtureServer.Close()
		a.fixtureServer = nil
	}
	if a.Store != nil {
		if err := a.Store.Close(); err != nil {
			return errors.Join(stationErr, err)
		}
		a.Store = nil
	}
	return stationErr
}

// FixtureActive reports whether an in-process fake upstream is running.
func (a *App) FixtureActive() bool {
	return a != nil && a.fixtureServer != nil
}
