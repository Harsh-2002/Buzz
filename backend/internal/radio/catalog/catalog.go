// Package catalog synchronizes the Jellyfin music catalog into SQLite.
//
// The sync stages complete scans in memory, validates pagination, and publishes
// them in one transaction. A partial, inconsistent, or unauthorized scan never
// ages or deactivates tracks. Missing items become inactive only after two
// consecutive complete scans.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	DefaultInterval = 15 * time.Minute
	DefaultPageSize = 200
	MaxPageSize     = 500
	maxItems        = 200_000
	maxPages        = 10_000
)

// Status is the catalog sync state exposed through readiness and /state.
type Status struct {
	State           string `json:"state"`
	LastAttemptAtMs int64  `json:"lastAttemptAtMs"`
	LastSuccessAtMs int64  `json:"lastSuccessAtMs"`
	Tracks          int    `json:"tracks"`
	LastError       string `json:"lastError,omitempty"`
}

// Ready reports whether at least one complete scan found active tracks.
func (s Status) Ready() bool {
	return s.LastSuccessAtMs > 0 && s.Tracks > 0
}

// Lister is the bounded Jellyfin pagination surface used by the syncer.
type Lister interface {
	ListItems(ctx context.Context, options jellyfin.ListItemsOptions) (*jellyfin.ItemsPage, error)
}

// Options configures a Service.
type Options struct {
	PageSize int
	Interval time.Duration
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service runs catalog synchronization.
type Service struct {
	store    *store.Store
	client   Lister
	pageSize int
	interval time.Duration
	logger   *slog.Logger
	now      func() time.Time

	mu     sync.RWMutex
	status Status
	syncMu sync.Mutex
}

// New builds a catalog service. It performs no network I/O.
func New(st *store.Store, client Lister, options Options) (*Service, error) {
	if st == nil {
		return nil, errors.New("catalog: store is required")
	}
	if client == nil {
		return nil, errors.New("catalog: Jellyfin lister is required")
	}
	pageSize := options.PageSize
	if pageSize == 0 {
		pageSize = DefaultPageSize
	}
	if pageSize < 1 || pageSize > MaxPageSize {
		return nil, fmt.Errorf("catalog: page size must be between 1 and %d", MaxPageSize)
	}
	interval := options.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store:    st,
		client:   client,
		pageSize: pageSize,
		interval: interval,
		logger:   logger,
		now:      now,
		status:   Status{State: "warming"},
	}, nil
}

// Status returns a copy of the current sync state.
func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

// Run performs an immediate sync and then repeats every interval until ctx is
// canceled. It is intended to run in its own goroutine.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = s.interval
	}
	_ = s.Sync(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.Sync(ctx)
		}
	}
}

// Sync performs one complete scan and publishes it. It returns an error for
// incomplete scans without touching stored catalog rows.
func (s *Service) Sync(ctx context.Context) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	started := s.now().UTC()
	s.mu.Lock()
	s.status.State = "syncing"
	s.status.LastAttemptAtMs = started.UnixMilli()
	s.status.LastError = ""
	s.mu.Unlock()

	items, err := s.fetchAll(ctx)
	if err != nil {
		s.fail(err)
		s.logger.Warn("catalog sync failed", "error", err)
		return err
	}
	tracks, err := s.publish(ctx, items, started.UnixMilli())
	if err != nil {
		s.fail(err)
		s.logger.Error("catalog publish failed", "error", err)
		return err
	}

	finished := s.now().UTC()
	s.mu.Lock()
	s.status.LastSuccessAtMs = finished.UnixMilli()
	s.status.Tracks = tracks
	s.status.LastError = ""
	if tracks > 0 {
		s.status.State = "ready"
	} else {
		s.status.State = "no_catalog"
	}
	s.mu.Unlock()
	s.logger.Info("catalog sync complete", "tracks", tracks, "items", len(items))
	return nil
}

func (s *Service) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.LastError = "jellyfin_sync_failed"
	if s.status.LastSuccessAtMs > 0 {
		s.status.State = "degraded"
	} else {
		s.status.State = "error"
	}
}

func (s *Service) fetchAll(ctx context.Context) ([]jellyfin.Item, error) {
	items := make([]jellyfin.Item, 0, s.pageSize)
	seen := make(map[string]bool)
	total := -1
	start := 0
	for pageNumber := 0; pageNumber < maxPages; pageNumber++ {
		page, err := s.client.ListItems(ctx, jellyfin.ListItemsOptions{
			StartIndex: start,
			Limit:      s.pageSize,
		})
		if err != nil {
			return nil, err
		}
		if page.TotalRecordCount < 0 {
			return nil, errors.New("catalog: negative total record count")
		}
		if total < 0 {
			total = page.TotalRecordCount
		} else if page.TotalRecordCount != total {
			return nil, fmt.Errorf("catalog: total changed during scan: %d then %d", total, page.TotalRecordCount)
		}
		if len(page.Items) == 0 {
			if total > 0 && len(items) < total {
				return nil, errors.New("catalog: scan ended before the reported total")
			}
			break
		}
		newItems := 0
		for _, item := range page.Items {
			if item.ID == "" {
				continue
			}
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			items = append(items, item)
			newItems++
		}
		if newItems == 0 {
			return nil, errors.New("catalog: repeated page returned no new items")
		}
		if len(items) > maxItems {
			return nil, fmt.Errorf("catalog: scan exceeds %d items", maxItems)
		}
		start += len(page.Items)
		if total >= 0 && start >= total {
			break
		}
	}
	if total < 0 {
		total = len(items)
	}
	if len(items) < total {
		return nil, fmt.Errorf("catalog: incomplete scan: collected %d of %d", len(items), total)
	}
	return items, nil
}
