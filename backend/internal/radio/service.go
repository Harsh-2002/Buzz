// Package radio runs the shared station inside Music's HTTP service.
package radio

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/affinity"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/artwork"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/installid"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/playout"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/scheduler"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/secret"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

// Options configures the station's durable store and read-only upstream.
type Options struct {
	DataDir       string
	JellyfinURL   string
	APIKeyFile    string
	FixtureAPIKey string // Set only by Music's in-process fake Jellyfin.
	UserID        string
	LibraryID     string
	AllAudio      bool
	AllowHTTP     bool
	CrossfadePath string
	PublicOrigin  string
	Public        func() bool
	ClientAddress func(*http.Request) (netip.Addr, bool)
}

// Service owns the station's workers, HTTP requests, and database. Music
// mounts it on the existing listener after applying its own session gate.
type Service struct {
	store   *store.Store
	epoch   string
	handler http.Handler
	ctx     context.Context
	cancel  context.CancelFunc
	mu      sync.Mutex
	active  sync.WaitGroup
	close   sync.Once
	err     error
}

// New opens radio.db, restores the station's epoch, and starts shared playout.
func New(opts Options) (_ *Service, resultErr error) {
	var key secret.Value
	if opts.FixtureAPIKey != "" {
		key = secret.New(opts.FixtureAPIKey)
	} else {
		var err error
		key, err = readCredentialFile(opts.APIKeyFile)
		if err != nil {
			return nil, err
		}
	}
	installationID, err := installid.LoadOrCreate(opts.DataDir)
	if err != nil {
		return nil, err
	}
	jf, err := jellyfin.New(jellyfin.Options{
		BaseURL:        opts.JellyfinURL,
		APIKey:         key,
		InstallationID: installationID,
		UserID:         opts.UserID,
		LibraryID:      opts.LibraryID,
		AllAudio:       opts.AllAudio,
		AllowHTTP:      opts.AllowHTTP,
	})
	if err != nil {
		return nil, err
	}
	var crossfader *audio.Crossfader
	if opts.CrossfadePath != "" {
		crossfader, err = audio.NewCrossfader(opts.CrossfadePath)
		if err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		if resultErr != nil {
			cancel()
		}
	}()
	st, err := store.Open(ctx, opts.DataDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			_ = st.Close()
		}
	}()
	authKey, err := auth.LoadOrCreateKey(opts.DataDir)
	if err != nil {
		return nil, err
	}
	authService, err := auth.New(st, authKey)
	if err != nil {
		return nil, err
	}
	logger := slog.Default().With("component", "radio")
	catalogService, err := catalog.New(st, jf, catalog.Options{Logger: logger})
	if err != nil {
		return nil, err
	}
	schedulerService, err := scheduler.New(st, scheduler.Options{Logger: logger})
	if err != nil {
		return nil, err
	}
	fetcher, err := audio.NewUniversalFetcher(jf)
	if err != nil {
		return nil, err
	}
	epoch, err := newEpoch()
	if err != nil {
		return nil, fmt.Errorf("generate station epoch: %w", err)
	}
	engine, err := playout.New(st, fetcher, epoch, playout.Options{
		Logger: logger, Rounds: schedulerService, Crossfader: crossfader,
	})
	if err != nil {
		return nil, err
	}
	affinityService, err := affinity.New(st, affinity.Options{Logger: logger})
	if err != nil {
		return nil, err
	}
	artworkService, err := artwork.New(jf, artwork.Options{})
	if err != nil {
		return nil, err
	}
	if err := st.ContinueEpoch(ctx, epoch); err != nil {
		return nil, err
	}
	s := &Service{
		store: st, epoch: epoch, ctx: ctx, cancel: cancel,
		handler: newHandler(&api{
			store: st, auth: authService, epoch: epoch, publicOrigin: opts.PublicOrigin,
			clientAddress: opts.ClientAddress, catalogStatus: catalogService.Status, playout: engine,
			affinity: affinityService, artwork: artworkService, public: opts.Public, logger: logger,
		}),
	}
	s.active.Go(func() { catalogService.Run(ctx, catalog.DefaultInterval) })
	s.active.Go(func() { schedulerService.Run(ctx, epoch, scheduler.DefaultInterval) })
	s.active.Go(func() { engine.Run(ctx) })
	s.active.Go(func() { affinityService.Run(ctx) })
	return s, nil
}

func newEpoch() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (s *Service) AiredTrackSourceID(ctx context.Context, trackID string) (string, error) {
	return s.store.AiredTrackSourceID(ctx, trackID, s.epoch, time.Now().UnixMilli())
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "unavailable", "station is stopping")
		return
	}
	s.active.Add(1)
	s.mu.Unlock()
	defer s.active.Done()
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	s.handler.ServeHTTP(w, r.WithContext(ctx))
}

// Stop cancels long-lived requests and asks playout to checkpoint. It is safe
// to call before Music drains the shared HTTP server.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel()
}

// Close waits for the last checkpoint and request before closing radio.db.
func (s *Service) Close() error {
	s.close.Do(func() {
		s.Stop()
		s.active.Wait()
		s.err = s.store.Close()
	})
	return s.err
}

type musicPrincipalKey struct{}

// WithMusicAccount binds this station request to an account that Music has
// already authenticated. The station uses this scoped principal; Music
// retains the upstream credentials.
func WithMusicAccount(r *http.Request, serverID, userID string) *http.Request {
	hash := sha256.Sum256([]byte(serverID + "\x00" + userID))
	principal := "music:" + hex.EncodeToString(hash[:])
	return r.WithContext(context.WithValue(r.Context(), musicPrincipalKey{}, principal))
}

func musicPrincipal(r *http.Request) string {
	principal, _ := r.Context().Value(musicPrincipalKey{}).(string)
	return principal
}
