// Package scheduler chooses the next program candidates from the catalog.
//
// A round is up to ten eligible tracks for the current Asia/Kolkata time block.
// Cooldowns are applied in a fixed relaxation order so small catalogs remain
// usable. A new round, its entries, a planned first slot and the queue.changed
// outbox event commit in one transaction.
package scheduler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/eligibility"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	DefaultTimeZone   = "Asia/Kolkata"
	AlgorithmVersion  = 2
	DefaultInterval   = 5 * time.Second
	maxCandidates     = 10
	sampleRate        = 44100
	cutoffLeadSamples = 15 * sampleRate
)

var ErrNoCatalog = errors.New("scheduler: no eligible catalog tracks")

// Options configures the scheduler.
type Options struct {
	Location *time.Location
	Now      func() time.Time
	Logger   *slog.Logger
}

// Entry is one selected queue candidate.
type Entry struct {
	ID       string
	TrackID  string
	Rank     int
	Score    float64
	Revision int64
	Reason   string
}

// Result describes the round that now exists.
type Result struct {
	Created      bool
	RoundID      string
	SlotID       string
	Block        string
	Relaxation   string
	CutoffAtMS   int64
	CutoffSample int64
	Entries      []Entry
}

// Service schedules rounds.
type Service struct {
	store    *store.Store
	location *time.Location
	now      func() time.Time
	logger   *slog.Logger

	mu sync.Mutex
}

// New builds a scheduler with the default Asia/Kolkata time zone.
func New(st *store.Store, options Options) (*Service, error) {
	if st == nil {
		return nil, errors.New("scheduler: store is required")
	}
	location := options.Location
	if location == nil {
		loaded, err := time.LoadLocation(DefaultTimeZone)
		if err != nil {
			return nil, fmt.Errorf("scheduler: load time zone: %w", err)
		}
		location = loaded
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
		location: location,
		now:      now,
		logger:   logger,
	}, nil
}

// Run ensures a round immediately and then periodically until ctx is canceled.
func (s *Service) Run(ctx context.Context, epoch string, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	if _, err := s.Ensure(ctx, epoch); err != nil && !errors.Is(err, ErrNoCatalog) {
		s.logger.Warn("scheduler startup failed", "error", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			result, err := s.Ensure(ctx, epoch)
			if err != nil {
				if !errors.Is(err, ErrNoCatalog) {
					s.logger.Warn("scheduler failed", "error", err)
				}
				continue
			}
			if result.Created {
				s.logger.Info("scheduled round", "round", result.RoundID, "entries", len(result.Entries), "block", result.Block)
			}
		}
	}
}

// Ensure creates a round when none is open or the open round has expired.
func (s *Service) Ensure(ctx context.Context, epoch string) (*Result, error) {
	if epoch == "" {
		return nil, errors.New("scheduler: epoch is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().In(s.location)
	nowMS := now.UnixMilli()
	var playing int
	if err := s.store.SQL().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM slots WHERE epoch = ? AND state = 'playing'", epoch).Scan(&playing); err != nil {
		return nil, fmt.Errorf("scheduler: read playing slot: %w", err)
	}
	openID, openCutoff, hasOpen, err := s.openRound(ctx, epoch)
	if err != nil {
		return nil, err
	}
	// While a slot is playing, only create a fresh round when there is no open
	// round at all. Otherwise promotion owns the current round.
	if playing > 0 && hasOpen {
		return &Result{Created: false, RoundID: openID}, nil
	}
	if playing == 0 && hasOpen && openCutoff > nowMS {
		return &Result{Created: false, RoundID: openID}, nil
	}

	tracks, excluded, artistLast, albumLast, err := s.loadCandidates(ctx, epoch)
	if err != nil {
		return nil, err
	}
	roundNumber, err := s.nextRoundNumber(ctx, epoch)
	if err != nil {
		return nil, err
	}
	selected := selectCandidates(tracks, excluded, artistLast, albumLast, nowMS, now, roundNumber)
	block := blockAt(now)
	carryRound, carried, err := s.waitingPicks(ctx, epoch, nowMS, block, tracks, excluded)
	if err != nil {
		return nil, err
	}
	waitingTracks := len(carried)
	if len(carried) > 0 {
		seen := make(map[string]bool, len(carried))
		for _, track := range carried {
			seen[track.ID] = true
		}
		for _, track := range selected {
			if len(carried) == maxCandidates {
				break
			}
			if !seen[track.ID] {
				carried = append(carried, track)
			}
		}
		selected = carried
	}
	if len(selected) == 0 {
		if hasOpen && openCutoff <= nowMS {
			if err := s.closeRound(ctx, openID, nowMS); err != nil {
				return nil, err
			}
		}
		return nil, ErrNoCatalog
	}

	plan, err := buildPlan(epoch, nowMS, block, selected)
	if err != nil {
		return nil, err
	}
	if err := s.persistPlan(ctx, plan, nowMS, carryRound); err != nil {
		return nil, err
	}
	s.logger.Info("Voting opened", "candidates", len(plan.entries), "tracks_with_carried_votes", waitingTracks)
	return plan.result, nil
}

// Only the round which produced the playing slot may supply waiting ballots.
// Its first_cast timestamps and user identities are copied, rather than tallies.
func (s *Service) waitingPicks(ctx context.Context, epoch string, nowMS int64, block block, tracks []candidate, excluded map[string]bool) (string, []candidate, error) {
	var roundID string
	err := s.store.SQL().QueryRowContext(ctx, `
		SELECT e.round_id FROM slots s JOIN entries e ON e.id = s.entry_id
		WHERE s.epoch = ? AND s.state = 'playing'`, epoch).Scan(&roundID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("scheduler: find prior ballot: %w", err)
	}
	available := make(map[string]candidate, len(tracks))
	for _, track := range tracks {
		if track.Active && !track.Suppressed && eligibility.Playable(track.RuntimeMS) && track.MediaRevision != "" && !excluded[track.ID] {
			available[track.ID] = track
		}
	}
	rows, err := s.store.SQL().QueryContext(ctx, `
		SELECT e.track_id FROM entries e JOIN rounds r ON r.id = e.round_id
		WHERE e.round_id = ? AND e.invalidated_at_ms IS NULL
		  AND EXISTS (
			SELECT 1 FROM votes v WHERE v.entry_id = e.id AND v.invalidated_at_ms IS NULL
			  AND v.withdrawn_at_ms IS NULL AND v.expires_at_ms > MIN(r.cutoff_at_ms, ?)
		  )
		ORDER BY e.rank`, roundID, nowMS)
	if err != nil {
		return "", nil, fmt.Errorf("scheduler: read waiting picks: %w", err)
	}
	defer rows.Close()
	var carried []candidate
	for rows.Next() {
		var trackID string
		if err := rows.Scan(&trackID); err != nil {
			return "", nil, fmt.Errorf("scheduler: scan waiting pick: %w", err)
		}
		if track, ok := available[trackID]; ok {
			track.Components = scoreTrack(track, block, nowMS)
			track.Score = track.Components.Total
			carried = append(carried, track)
		}
	}
	return roundID, carried, rows.Err()
}

func (s *Service) nextRoundNumber(ctx context.Context, epoch string) (int, error) {
	var count int
	if err := s.store.SQL().QueryRowContext(ctx,
		"SELECT COUNT(*) FROM rounds WHERE epoch = ?", epoch).Scan(&count); err != nil {
		return 0, fmt.Errorf("scheduler: read round number: %w", err)
	}
	return count + 1, nil
}

// Generate ensures a round exists for the next slot without exposing the
// scheduler result type to playout.
func (s *Service) Generate(ctx context.Context, epoch string) error {
	_, err := s.Ensure(ctx, epoch)
	return err
}

func (s *Service) openRound(ctx context.Context, epoch string) (string, int64, bool, error) {
	var id string
	var cutoff int64
	err := s.store.SQL().QueryRowContext(ctx, `
		SELECT id, cutoff_at_ms FROM rounds
		WHERE epoch = ? AND closed_at_ms IS NULL`, epoch).Scan(&id, &cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, fmt.Errorf("scheduler: read open round: %w", err)
	}
	return id, cutoff, true, nil
}

func (s *Service) closeRound(ctx context.Context, roundID string, nowMS int64) error {
	return s.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE rounds SET closed_at_ms = ? WHERE id = ? AND closed_at_ms IS NULL", nowMS, roundID); err != nil {
			return fmt.Errorf("scheduler: close round: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE votes SET invalidated_at_ms = ?
			WHERE invalidated_at_ms IS NULL
			  AND entry_id IN (SELECT id FROM entries WHERE round_id = ?)`, nowMS, roundID); err != nil {
			return fmt.Errorf("scheduler: invalidate votes: %w", err)
		}
		return nil
	})
}

type scoreComponents struct {
	BlockFit      float64
	GenreAffinity float64
	TrackAffinity float64
	Recency       float64
	Explore       float64
	Total         float64
}

type candidate struct {
	ID             string
	Title          string
	AlbumKey       string
	AlbumName      string
	MediaRevision  string
	RuntimeMS      int64
	LastStartMS    int64
	PlayCount      int
	Artists        []string
	PrimaryArtists []string
	Genres         []string
	TrackAffinity  float64
	GenreAffinity  float64
	Active         bool
	Suppressed     bool
	Tier           int
	Score          float64
	Explore        bool
	Components     scoreComponents
}

func (s *Service) loadCandidates(ctx context.Context, epoch string) ([]candidate, map[string]bool, map[string]int64, map[string]int64, error) {
	rows, err := s.store.SQL().QueryContext(ctx, `
		SELECT t.id, t.title, t.album_key, t.album_name, t.media_revision,
		       t.runtime_ms, t.catalog_active, t.suppressed_at_ms,
		       t.artists_json, t.genres_json,
		       COALESCE(MAX(CASE WHEN s.state IN ('playing', 'ended') THEN s.start_at_ms END), 0),
		       COUNT(CASE WHEN s.state IN ('playing', 'ended') THEN 1 END)
		FROM tracks t
		LEFT JOIN slots s ON s.track_id = t.id
		GROUP BY t.id`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load tracks: %w", err)
	}
	defer rows.Close()

	tracks := make([]candidate, 0)
	for rows.Next() {
		var c candidate
		var albumKey, albumName sql.NullString
		var suppressed sql.NullInt64
		var active int
		var artistsJSON, genresJSON string
		if err := rows.Scan(
			&c.ID, &c.Title, &albumKey, &albumName, &c.MediaRevision,
			&c.RuntimeMS, &active, &suppressed, &artistsJSON, &genresJSON, &c.LastStartMS, &c.PlayCount,
		); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scheduler: scan track: %w", err)
		}
		c.AlbumKey = albumKey.String
		c.AlbumName = albumName.String
		c.Active = active == 1
		c.Suppressed = suppressed.Valid
		c.Artists = parseStrings(artistsJSON)
		c.Genres = normalizeStrings(parseStrings(genresJSON))
		tracks = append(tracks, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load tracks: %w", err)
	}
	rows.Close()

	artistLast := make(map[string]int64)
	artistRows, err := s.store.SQL().QueryContext(ctx, `
		SELECT track_id, artist_key FROM track_artists WHERE role = 'primary'`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load artists: %w", err)
	}
	defer artistRows.Close()
	primaryByTrack := make(map[string][]string)
	for artistRows.Next() {
		var trackID, key string
		if err := artistRows.Scan(&trackID, &key); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scheduler: scan artist: %w", err)
		}
		primaryByTrack[trackID] = append(primaryByTrack[trackID], key)
	}
	if err := artistRows.Err(); err != nil {
		artistRows.Close()
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load artists: %w", err)
	}
	artistRows.Close()

	genreByTrack := make(map[string][]string)
	genreRows, err := s.store.SQL().QueryContext(ctx, `SELECT track_id, genre_key FROM track_genres`)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load genres: %w", err)
	}
	defer genreRows.Close()
	for genreRows.Next() {
		var trackID, key string
		if err := genreRows.Scan(&trackID, &key); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scheduler: scan genre: %w", err)
		}
		genreByTrack[trackID] = append(genreByTrack[trackID], key)
	}
	if err := genreRows.Err(); err != nil {
		genreRows.Close()
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load genres: %w", err)
	}
	genreRows.Close()

	trackAffinity := make(map[string]float64)
	genreAffinity := make(map[string]float64)
	affinityRows, err := s.store.SQL().QueryContext(ctx, "SELECT kind, key, value FROM affinity")
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load affinity: %w", err)
	}
	for affinityRows.Next() {
		var kind, key string
		var value float64
		if err := affinityRows.Scan(&kind, &key, &value); err != nil {
			affinityRows.Close()
			return nil, nil, nil, nil, fmt.Errorf("scheduler: scan affinity: %w", err)
		}
		switch kind {
		case "track":
			trackAffinity[key] = value
		case "genre":
			genreAffinity[key] = value
		}
	}
	if err := affinityRows.Err(); err != nil {
		affinityRows.Close()
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load affinity: %w", err)
	}
	affinityRows.Close()

	albumLast := make(map[string]int64)
	for i := range tracks {
		c := &tracks[i]
		c.PrimaryArtists = primaryByTrack[c.ID]
		if len(c.PrimaryArtists) == 0 {
			for _, artist := range c.Artists {
				c.PrimaryArtists = append(c.PrimaryArtists, "name:"+strings.ToLower(artist))
			}
		}
		if genres := genreByTrack[c.ID]; len(genres) > 0 {
			c.Genres = genres
		}
		c.TrackAffinity = trackAffinity[c.ID]
		if len(c.Genres) > 0 {
			sum := 0.0
			for _, genre := range c.Genres {
				sum += genreAffinity[genre]
			}
			c.GenreAffinity = sum / float64(len(c.Genres))
		}
		if c.LastStartMS > 0 {
			for _, artist := range c.PrimaryArtists {
				if c.LastStartMS > artistLast[artist] {
					artistLast[artist] = c.LastStartMS
				}
			}
			if c.AlbumKey != "" && c.LastStartMS > albumLast[c.AlbumKey] {
				albumLast[c.AlbumKey] = c.LastStartMS
			}
		}
	}
	excluded := make(map[string]bool)
	excludedRows, err := s.store.SQL().QueryContext(ctx, `
		SELECT DISTINCT track_id FROM slots
		WHERE epoch = ? AND state IN ('playing', 'planned') AND track_id IS NOT NULL`, epoch)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load current slots: %w", err)
	}
	defer excludedRows.Close()
	for excludedRows.Next() {
		var trackID string
		if err := excludedRows.Scan(&trackID); err != nil {
			return nil, nil, nil, nil, fmt.Errorf("scheduler: scan current slot: %w", err)
		}
		excluded[trackID] = true
	}
	if err := excludedRows.Err(); err != nil {
		excludedRows.Close()
		return nil, nil, nil, nil, fmt.Errorf("scheduler: load current slots: %w", err)
	}
	excludedRows.Close()
	return tracks, excluded, artistLast, albumLast, nil
}

func parseStrings(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}

func normalizeStrings(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]bool)
	for _, value := range values {
		key := strings.ToLower(strings.TrimSpace(value))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

type cooldownProfile struct {
	track  time.Duration
	artist time.Duration
	album  time.Duration
	label  string
}

var cooldownProfiles = []cooldownProfile{
	{track: 4 * time.Hour, artist: 45 * time.Minute, album: 30 * time.Minute},
	{track: 4 * time.Hour, artist: 45 * time.Minute, album: 10 * time.Minute, label: "album_10m"},
	{track: 4 * time.Hour, artist: 15 * time.Minute, album: 10 * time.Minute, label: "artist_15m"},
	{track: 10 * time.Minute, artist: 15 * time.Minute, album: 10 * time.Minute, label: "track_10m"},
	{track: 0, artist: 0, album: 0, label: "no_cooldown"},
}

func selectCandidates(tracks []candidate, excluded map[string]bool, artistLast, albumLast map[string]int64, nowMS int64, now time.Time, roundNumber int) []candidate {
	block := blockAt(now)
	all := make([]candidate, 0, len(tracks))
	for _, track := range tracks {
		if !track.Active || track.Suppressed || !eligibility.Playable(track.RuntimeMS) || excluded[track.ID] {
			continue
		}
		track.Tier = cooldownTier(track, artistLast, albumLast, nowMS)
		track.Components = scoreTrack(track, block, nowMS)
		track.Score = track.Components.Total
		all = append(all, track)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Tier != all[j].Tier {
			return all[i].Tier < all[j].Tier
		}
		if all[i].Score != all[j].Score {
			return all[i].Score > all[j].Score
		}
		if all[i].LastStartMS != all[j].LastStartMS {
			return all[i].LastStartMS < all[j].LastStartMS
		}
		return all[i].ID < all[j].ID
	})
	selected := all
	if len(selected) > maxCandidates {
		selected = selected[:maxCandidates]
	}
	if len(selected) == 0 {
		// A one-track (or fully excluded) library may still use its sole
		// playable track after the previous round expired.
		for _, track := range tracks {
			if !track.Active || track.Suppressed || !eligibility.Playable(track.RuntimeMS) || !excluded[track.ID] {
				continue
			}
			track.Tier = len(cooldownProfiles)
			track.Components = scoreTrack(track, block, nowMS)
			track.Score = track.Components.Total
			selected = append(selected, track)
		}
		sort.SliceStable(selected, func(i, j int) bool {
			if selected[i].Score != selected[j].Score {
				return selected[i].Score > selected[j].Score
			}
			return selected[i].ID < selected[j].ID
		})
		if len(selected) > maxCandidates {
			selected = selected[:maxCandidates]
		}
		return selected
	}

	if roundNumber > 0 && roundNumber%5 == 0 {
		exploration := make([]candidate, 0)
		for _, track := range all {
			if track.PlayCount <= 1 && track.Components.BlockFit > 0.2 {
				exploration = append(exploration, track)
			}
		}
		if len(exploration) > 0 {
			sort.SliceStable(exploration, func(i, j int) bool {
				if exploration[i].PlayCount != exploration[j].PlayCount {
					return exploration[i].PlayCount < exploration[j].PlayCount
				}
				if exploration[i].Score != exploration[j].Score {
					return exploration[i].Score > exploration[j].Score
				}
				return exploration[i].ID < exploration[j].ID
			})
			pick := exploration[0]
			index := -1
			for i := range selected {
				if selected[i].ID == pick.ID {
					index = i
					break
				}
			}
			if index < 0 {
				if len(selected) >= maxCandidates {
					selected[len(selected)-1] = pick
				} else {
					selected = append(selected, pick)
				}
				index = len(selected) - 1
			}
			selected[index].Explore = true
			selected[index].Components.Explore = 1
			selected[index].Components.Total = clampScore(
				0.45*selected[index].Components.BlockFit +
					0.20*selected[index].Components.GenreAffinity +
					0.15*selected[index].Components.TrackAffinity +
					0.15*selected[index].Components.Recency +
					0.05*selected[index].Components.Explore)
			selected[index].Score = selected[index].Components.Total
			sort.SliceStable(selected, func(i, j int) bool {
				if selected[i].Tier != selected[j].Tier {
					return selected[i].Tier < selected[j].Tier
				}
				if selected[i].Score != selected[j].Score {
					return selected[i].Score > selected[j].Score
				}
				return selected[i].ID < selected[j].ID
			})
		}
	}
	return selected
}

func cooldownTier(track candidate, artistLast, albumLast map[string]int64, nowMS int64) int {
	for tier, profile := range cooldownProfiles {
		if !olderThan(track.LastStartMS, nowMS, profile.track) {
			continue
		}
		artistOK := true
		for _, artist := range track.PrimaryArtists {
			if !olderThan(artistLast[artist], nowMS, profile.artist) {
				artistOK = false
				break
			}
		}
		if !artistOK {
			continue
		}
		if track.AlbumKey != "" && !olderThan(albumLast[track.AlbumKey], nowMS, profile.album) {
			continue
		}
		return tier
	}
	return len(cooldownProfiles) - 1
}

func relaxationLabel(tier int) string {
	if tier <= 0 {
		return "none"
	}
	if tier >= len(cooldownProfiles) {
		return "sole_track"
	}
	return cooldownProfiles[tier].label
}

func olderThan(last, now int64, cooldown time.Duration) bool {
	if last == 0 {
		return true
	}
	return now-last >= cooldown.Milliseconds()
}

type block struct {
	ID      string
	Label   string
	Weights map[string]float64
}

func blockAt(local time.Time) block {
	switch hour := local.Hour(); {
	case hour >= 6 && hour < 11:
		return block{ID: "mellow", Label: "Morning rotation", Weights: map[string]float64{"acoustic": 0.5, "indie": 0.3, "ambient": 0.2}}
	case hour >= 11 && hour < 18:
		return block{ID: "mixed", Label: "Daytime rotation", Weights: map[string]float64{"any": 1}}
	case hour >= 18 && hour < 23:
		return block{ID: "upbeat", Label: "Evening rotation", Weights: map[string]float64{"pop": 0.4, "rock": 0.3, "dance": 0.3}}
	default:
		return block{ID: "chill", Label: "Late-night rotation", Weights: map[string]float64{"ambient": 0.45, "jazz": 0.35, "acoustic": 0.2}}
	}
}

func scoreTrack(track candidate, block block, nowMS int64) scoreComponents {
	fit := 0.2
	if _, any := block.Weights["any"]; any {
		fit = 1
	} else {
		sum := 0.0
		for _, genre := range track.Genres {
			sum += block.Weights[genre]
		}
		if sum > 0 {
			fit = sum
		}
	}
	if fit > 1 {
		fit = 1
	}
	recency := 1.0
	if track.LastStartMS > 0 {
		age := nowMS - track.LastStartMS
		if age < 0 {
			age = 0
		}
		recency = float64(age) / float64((7 * 24 * time.Hour).Milliseconds())
		if recency > 1 {
			recency = 1
		}
	}
	components := scoreComponents{
		BlockFit:      fit,
		GenreAffinity: (track.GenreAffinity + 1) / 2,
		TrackAffinity: (track.TrackAffinity + 1) / 2,
		Recency:       recency,
	}
	components.Total = clampScore(
		0.45*components.BlockFit +
			0.20*components.GenreAffinity +
			0.15*components.TrackAffinity +
			0.15*components.Recency)
	return components
}

func clampScore(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 1 {
		return 1
	}
	return value
}

type plan struct {
	epoch        string
	nowMS        int64
	block        block
	roundID      string
	openedAtMS   int64
	cutoffAtMS   int64
	cutoffSample int64
	detailsJSON  string
	entries      []Entry
	slotID       string
	startSample  int64
	startAtMS    int64
	endSample    int64
	trackID      string
	mediaRev     string
	decisionJSON string
	selected     []candidate
	result       *Result
}

func buildPlan(epoch string, nowMS int64, block block, selected []candidate) (*plan, error) {
	first := selected[0]
	durationSamples := first.RuntimeMS * sampleRate / 1000
	if durationSamples <= 0 {
		return nil, fmt.Errorf("scheduler: first track has no duration")
	}
	cutoffLead := int64(cutoffLeadSamples)
	if cutoffLead >= durationSamples {
		cutoffLead = durationSamples / 2
	}
	cutoffOffset := durationSamples - cutoffLead
	cutoffAt := nowMS + cutoffOffset*1000/sampleRate
	if cutoffAt <= nowMS {
		cutoffAt = nowMS + 1000
	}
	relaxation := relaxationLabel(first.Tier)
	exploration := false
	for _, track := range selected {
		if track.Explore {
			exploration = true
			break
		}
	}
	details := map[string]any{
		"block":             block.ID,
		"label":             block.Label,
		"relaxation":        relaxation,
		"algorithm_version": AlgorithmVersion,
		"entries":           len(selected),
		"exploration":       exploration,
		"score_weights": map[string]float64{
			"blockFit": 0.45, "genreAffinity": 0.20, "trackAffinity": 0.15,
			"recency": 0.15, "explore": 0.05,
		},
	}
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(selected))
	for i, track := range selected {
		reason := map[string]any{
			"reason": block.Label,
			"block":  block.ID,
			"components": map[string]float64{
				"blockFit":      track.Components.BlockFit,
				"genreAffinity": track.Components.GenreAffinity,
				"trackAffinity": track.Components.TrackAffinity,
				"recency":       track.Components.Recency,
				"explore":       track.Components.Explore,
			},
		}
		if track.Tier > 0 {
			reason["relaxation"] = relaxationLabel(track.Tier)
		}
		if track.Explore {
			reason["exploration"] = true
		}
		reasonJSON, err := json.Marshal(reason)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{
			ID:       randomID("ent"),
			TrackID:  track.ID,
			Rank:     i + 1,
			Score:    track.Score,
			Revision: 0,
			Reason:   string(reasonJSON),
		})
	}

	roundID := randomID("rnd")
	slotID := randomID("slt")
	startSample := int64(0) // replaced inside the write transaction
	endSample := startSample + durationSamples
	cutoffSample := endSample - cutoffLead
	decisionJSON, err := json.Marshal(map[string]any{
		"reason":   "Scheduled next",
		"block":    block.ID,
		"round_id": roundID,
	})
	if err != nil {
		return nil, err
	}

	result := &Result{
		Created:      true,
		RoundID:      roundID,
		SlotID:       slotID,
		Block:        block.ID,
		Relaxation:   relaxation,
		CutoffAtMS:   cutoffAt,
		CutoffSample: cutoffSample,
		Entries:      entries,
	}
	return &plan{
		epoch:        epoch,
		nowMS:        nowMS,
		block:        block,
		roundID:      roundID,
		openedAtMS:   nowMS,
		cutoffAtMS:   cutoffAt,
		cutoffSample: cutoffSample,
		detailsJSON:  string(detailsJSON),
		entries:      entries,
		slotID:       slotID,
		startSample:  startSample,
		startAtMS:    nowMS,
		endSample:    endSample,
		trackID:      first.ID,
		mediaRev:     first.MediaRevision,
		decisionJSON: string(decisionJSON),
		selected:     selected,
		result:       result,
	}, nil
}

func (s *Service) persistPlan(ctx context.Context, p *plan, nowMS int64, carryRound string) error {
	return s.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE rounds SET closed_at_ms = ? WHERE closed_at_ms IS NULL", nowMS); err != nil {
			return fmt.Errorf("scheduler: close previous round: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE slots SET state = 'aborted' WHERE state = 'planned'"); err != nil {
			return fmt.Errorf("scheduler: abort previous planned slot: %w", err)
		}
		var startSample int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(
				MAX(CASE WHEN state IN ('playing', 'ended') THEN end_sample END),
				MAX(end_sample),
				0
			) FROM slots WHERE epoch = ?`, p.epoch).Scan(&startSample); err != nil {
			return fmt.Errorf("scheduler: read slot position: %w", err)
		}
		endSample := startSample + (p.endSample - p.startSample)
		cutoffSample := endSample - cutoffLeadSamples
		if cutoffSample <= startSample {
			cutoffSample = startSample + (endSample-startSample)/2
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rounds(
				id, epoch, opened_at_ms, cutoff_sample, cutoff_at_ms,
				closed_at_ms, algorithm_version, details_json
			) VALUES(?, ?, ?, ?, ?, NULL, ?, ?)`,
			p.roundID, p.epoch, p.openedAtMS, cutoffSample, p.cutoffAtMS, AlgorithmVersion, p.detailsJSON); err != nil {
			return fmt.Errorf("scheduler: insert round: %w", err)
		}
		for _, entry := range p.entries {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO entries(id, round_id, track_id, rank, score, revision, reason_json)
				VALUES(?, ?, ?, ?, ?, ?, ?)`,
				entry.ID, p.roundID, entry.TrackID, entry.Rank, entry.Score, entry.Revision, entry.Reason); err != nil {
				return fmt.Errorf("scheduler: insert entry: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO slots(
				id, epoch, start_sample, end_sample, start_at_ms, track_id,
				entry_id, media_revision, state, decision_json
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'planned', ?)`,
			p.slotID, p.epoch, startSample, endSample, p.startAtMS,
			p.trackID, p.entries[0].ID, nullString(p.mediaRev), p.decisionJSON); err != nil {
			return fmt.Errorf("scheduler: insert planned slot: %w", err)
		}
		eventRound := buildEventRound(p.roundID, p.cutoffAtMS, cutoffSample, p.block, AlgorithmVersion, p.selected, p.entries)
		if carryRound != "" {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO votes(entry_id, user_id, first_cast_ms, expires_at_ms)
				SELECT fresh.id, v.user_id, v.first_cast_ms, 9223372036854775807
				FROM votes v JOIN entries old ON old.id = v.entry_id
				JOIN rounds r ON r.id = old.round_id
				JOIN entries fresh ON fresh.round_id = ? AND fresh.track_id = old.track_id
				JOIN tracks t ON t.id = fresh.track_id
				WHERE old.round_id = ? AND old.invalidated_at_ms IS NULL
				  AND t.catalog_active = 1 AND t.suppressed_at_ms IS NULL
				  AND v.invalidated_at_ms IS NULL AND v.withdrawn_at_ms IS NULL
				  AND v.expires_at_ms > MIN(r.cutoff_at_ms, ?)`, p.roundID, carryRound, nowMS); err != nil {
				return fmt.Errorf("scheduler: carry waiting ballots: %w", err)
			}
			for i := range eventRound.Entries {
				entry := &eventRound.Entries[i]
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM votes WHERE entry_id = ?`, entry.ID).
					Scan(&entry.VoteCount); err != nil {
					return fmt.Errorf("scheduler: count carried ballots: %w", err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE votes SET invalidated_at_ms = ?
			WHERE invalidated_at_ms IS NULL
			  AND entry_id IN (SELECT id FROM entries WHERE round_id <> ?)`, nowMS, p.roundID); err != nil {
			return fmt.Errorf("scheduler: retire previous ballots: %w", err)
		}
		eventData, err := json.Marshal(map[string]any{"round": eventRound})
		if err != nil {
			return fmt.Errorf("scheduler: encode queue event: %w", err)
		}
		if _, err := s.store.InsertEventTx(ctx, tx, p.epoch, "queue.changed", eventData, nowMS); err != nil {
			return err
		}
		p.result.CutoffSample = cutoffSample
		return nil
	})
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

type eventTrack struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artist     string   `json:"artist"`
	Artists    []string `json:"artists,omitempty"`
	Album      *string  `json:"album"`
	DurationMs int64    `json:"durationMs"`
	Genres     []string `json:"genres,omitempty"`
}

type eventEntry struct {
	ID        string     `json:"id"`
	TrackID   string     `json:"trackId"`
	Track     eventTrack `json:"track"`
	Rank      int        `json:"rank"`
	Score     float64    `json:"score"`
	Reason    string     `json:"reason"`
	VoteCount int        `json:"voteCount"`
	VotedByMe bool       `json:"votedByMe"`
	Locked    bool       `json:"locked"`
	Revision  int64      `json:"revision"`
}

type eventRound struct {
	ID               string       `json:"id"`
	CutoffAtMs       int64        `json:"cutoffAtMs"`
	CutoffSample     int64        `json:"cutoffSample"`
	Entries          []eventEntry `json:"entries"`
	AlgorithmVersion int          `json:"algorithmVersion"`
}

func buildEventRound(roundID string, cutoffAt, cutoffSample int64, block block, version int, selected []candidate, entries []Entry) eventRound {
	out := eventRound{
		ID:               roundID,
		CutoffAtMs:       cutoffAt,
		CutoffSample:     cutoffSample,
		Entries:          make([]eventEntry, 0, len(entries)),
		AlgorithmVersion: version,
	}
	for i, entry := range entries {
		track := selected[i]
		artist := ""
		if len(track.Artists) > 0 {
			artist = track.Artists[0]
		}
		var album *string
		if track.AlbumName != "" {
			value := track.AlbumName
			album = &value
		}
		out.Entries = append(out.Entries, eventEntry{
			ID:      entry.ID,
			TrackID: entry.TrackID,
			Track: eventTrack{
				ID:         track.ID,
				Title:      track.Title,
				Artist:     artist,
				Artists:    track.Artists,
				Album:      album,
				DurationMs: track.RuntimeMS,
				Genres:     track.Genres,
			},
			Rank:      entry.Rank,
			Score:     entry.Score,
			Reason:    block.Label,
			VoteCount: 0,
			VotedByMe: false,
			Locked:    false,
			Revision:  entry.Revision,
		})
	}
	return out
}

func randomID(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("scheduler: crypto/rand failed: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(raw[:])
}
