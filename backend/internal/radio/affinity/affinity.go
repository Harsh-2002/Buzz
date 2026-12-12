// Package affinity derives bounded track and genre preference signals from
// recent listening feedback, likes and reactions.
package affinity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	DefaultInterval = 5 * time.Minute
	Window          = 60 * 24 * time.Hour
	HalfLife        = 14 * 24 * time.Hour
	PriorStrength   = 10.0
)

// Service recomputes the affinity table periodically and on demand.
type Service struct {
	store    *store.Store
	logger   *slog.Logger
	now      func() time.Time
	interval time.Duration
	kick     chan struct{}
	mu       sync.Mutex
}

// Options configures a Service.
type Options struct {
	Now      func() time.Time
	Logger   *slog.Logger
	Interval time.Duration
}

// New builds the affinity service.
func New(st *store.Store, options Options) (*Service, error) {
	if st == nil {
		return nil, errors.New("affinity: store is required")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	interval := options.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	return &Service{
		store:    st,
		logger:   logger,
		now:      now,
		interval: interval,
		kick:     make(chan struct{}, 1),
	}, nil
}

// Run recomputes immediately, every interval, and whenever Kick is called.
func (s *Service) Run(ctx context.Context) {
	if err := s.Recompute(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.logger.Warn("affinity initial recompute failed", "error", err)
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Recompute(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.logger.Warn("affinity recompute failed", "error", err)
			}
		case <-s.kick:
			if err := s.Recompute(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.logger.Warn("affinity kick failed", "error", err)
			}
		}
	}
}

// Kick requests a coalesced recompute.
func (s *Service) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

type accumulator struct {
	sum    float64
	weight float64
}

// Recompute rebuilds the affinity table in one transaction.
func (s *Service) Recompute(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()
	cutoff := now.Add(-Window).UnixMilli()
	trackAcc := make(map[string]*accumulator)
	genreAcc := make(map[string]*accumulator)
	genresByTrack, err := s.genres(ctx)
	if err != nil {
		return err
	}
	if err := s.collectFeedback(ctx, cutoff, now, genresByTrack, trackAcc, genreAcc); err != nil {
		return err
	}
	if err := s.collectLikes(ctx, cutoff, now, genresByTrack, trackAcc, genreAcc); err != nil {
		return err
	}
	if err := s.collectReactions(ctx, cutoff, now, genresByTrack, trackAcc, genreAcc); err != nil {
		return err
	}

	type row struct {
		kind   string
		key    string
		value  float64
		weight float64
	}
	rows := make([]row, 0, len(trackAcc)+len(genreAcc))
	appendRows := func(kind string, acc map[string]*accumulator) {
		for key, value := range acc {
			affinity := value.sum / (PriorStrength + value.weight)
			if affinity > 1 {
				affinity = 1
			}
			if affinity < -1 {
				affinity = -1
			}
			rows = append(rows, row{kind: kind, key: key, value: affinity, weight: value.weight})
		}
	}
	appendRows("track", trackAcc)
	appendRows("genre", genreAcc)
	calculatedAt := now.UnixMilli()

	return s.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM affinity"); err != nil {
			return fmt.Errorf("affinity: clear table: %w", err)
		}
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO affinity(kind, key, value, effective_n, calculated_at_ms)
			VALUES(?, ?, ?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("affinity: prepare insert: %w", err)
		}
		defer stmt.Close()
		for _, row := range rows {
			if _, err := stmt.ExecContext(ctx, row.kind, row.key, row.value, row.weight, calculatedAt); err != nil {
				return fmt.Errorf("affinity: insert %s %s: %w", row.kind, row.key, err)
			}
		}
		return nil
	})
}

func (s *Service) genres(ctx context.Context) (map[string][]string, error) {
	rows, err := s.store.SQL().QueryContext(ctx, "SELECT track_id, genre_key FROM track_genres")
	if err != nil {
		return nil, fmt.Errorf("affinity: load genres: %w", err)
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var trackID, genre string
		if err := rows.Scan(&trackID, &genre); err != nil {
			return nil, fmt.Errorf("affinity: scan genre: %w", err)
		}
		out[trackID] = append(out[trackID], genre)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("affinity: load genres: %w", err)
	}
	return out, nil
}

func (s *Service) collectFeedback(ctx context.Context, cutoff int64, now time.Time, genresByTrack map[string][]string, trackAcc, genreAcc map[string]*accumulator) error {
	rows, err := s.store.SQL().QueryContext(ctx, `
		SELECT f.heard_ms, f.completed, f.skipped, f.joined_early,
		       s.track_id, s.start_at_ms,
		       (s.end_sample - s.start_sample) * 1000 / 44100 AS duration_ms
		FROM feedback f
		JOIN slots s ON s.id = f.slot_id
		WHERE s.start_at_ms >= ? AND s.track_id IS NOT NULL`, cutoff)
	if err != nil {
		return fmt.Errorf("affinity: load feedback: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var heardMS, startAtMS, durationMS int64
		var completed, skipped, joinedEarly int
		var trackID string
		if err := rows.Scan(&heardMS, &completed, &skipped, &joinedEarly, &trackID, &startAtMS, &durationMS); err != nil {
			return fmt.Errorf("affinity: scan feedback: %w", err)
		}
		completion := completed == 1 ||
			(joinedEarly == 1 && durationMS > 0 && heardMS*10 >= durationMS*8)
		signal := 0.0
		if completion {
			signal += 0.20
		}
		if skipped == 1 {
			signal -= 0.35
		}
		if signal == 0 {
			continue
		}
		addSignal(trackAcc, genreAcc, genresByTrack, trackID, signal, weightAt(now, startAtMS))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("affinity: load feedback: %w", err)
	}
	return nil
}

func (s *Service) collectLikes(ctx context.Context, cutoff int64, now time.Time, genresByTrack map[string][]string, trackAcc, genreAcc map[string]*accumulator) error {
	rows, err := s.store.SQL().QueryContext(ctx, `
		SELECT track_id, first_credited_at_ms
		FROM likes
		WHERE withdrawn_at_ms IS NULL AND first_credited_at_ms IS NOT NULL
		  AND first_credited_at_ms >= ?`, cutoff)
	if err != nil {
		return fmt.Errorf("affinity: load likes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var trackID string
		var atMS int64
		if err := rows.Scan(&trackID, &atMS); err != nil {
			return fmt.Errorf("affinity: scan like: %w", err)
		}
		addSignal(trackAcc, genreAcc, genresByTrack, trackID, 0.55, weightAt(now, atMS))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("affinity: load likes: %w", err)
	}
	return nil
}

func (s *Service) collectReactions(ctx context.Context, cutoff int64, now time.Time, genresByTrack map[string][]string, trackAcc, genreAcc map[string]*accumulator) error {
	rows, err := s.store.SQL().QueryContext(ctx, `
		SELECT DISTINCT r.slot_id, r.user_id, s.track_id, s.start_at_ms
		FROM reactions r
		JOIN slots s ON s.id = r.slot_id
		WHERE r.hidden_at_ms IS NULL AND s.start_at_ms >= ? AND s.track_id IS NOT NULL`, cutoff)
	if err != nil {
		return fmt.Errorf("affinity: load reactions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var slotID, userID, trackID string
		var atMS int64
		if err := rows.Scan(&slotID, &userID, &trackID, &atMS); err != nil {
			return fmt.Errorf("affinity: scan reaction: %w", err)
		}
		addSignal(trackAcc, genreAcc, genresByTrack, trackID, 0.20, weightAt(now, atMS))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("affinity: load reactions: %w", err)
	}
	return nil
}

func addSignal(trackAcc, genreAcc map[string]*accumulator, genresByTrack map[string][]string, trackID string, signal, weight float64) {
	if trackID == "" || weight <= 0 {
		return
	}
	track := trackAcc[trackID]
	if track == nil {
		track = &accumulator{}
		trackAcc[trackID] = track
	}
	track.sum += weight * signal
	track.weight += weight

	genres := genresByTrack[trackID]
	if len(genres) == 0 {
		return
	}
	share := signal / float64(len(genres))
	for _, genre := range genres {
		if genre == "" {
			continue
		}
		value := genreAcc[genre]
		if value == nil {
			value = &accumulator{}
			genreAcc[genre] = value
		}
		value.sum += weight * share
		value.weight += weight
	}
}

func weightAt(now time.Time, eventMS int64) float64 {
	age := now.UnixMilli() - eventMS
	if age < 0 {
		return 1
	}
	days := float64(age) / float64((24 * time.Hour).Milliseconds())
	return math.Exp2(-days / 14)
}
