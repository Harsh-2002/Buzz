// Package playout owns the shared station clock and live audio production.
//
// It consumes the scheduler's planned slot, validates and segments the AAC
// rendition once, and publishes immutable segments into a bounded ring/hub.
// Listeners only read the shared output; no work scales with listener count.
package playout

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/promotion"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	DefaultDelay           = 9500 * time.Millisecond
	listenerBuffer         = 4 * time.Second
	DefaultInitialSegments = 18
	DefaultRingCapacity    = 96
	DefaultLookahead       = 2 * time.Second
	DefaultFetchTimeout    = 45 * time.Second
	cutoffLeadSamples      = 15 * 44100
)

// RoundSource creates the next scheduler round after a transition.
type RoundSource interface {
	Generate(ctx context.Context, epoch string) error
}

// Options configures the engine.
type Options struct {
	Now             func() time.Time
	Logger          *slog.Logger
	Delay           time.Duration
	InitialSegments int
	RingCapacity    int
	Lookahead       time.Duration
	FetchTimeout    time.Duration
	Rounds          RoundSource
	Crossfader      *audio.Crossfader
}

// PlaybackInfo is the current join anchor for negotiation.
type PlaybackInfo struct {
	LiveSample  int64
	TargetDelay time.Duration
	StartSample int64
	Ready       bool
}

// Engine produces the shared live stream.
type Engine struct {
	store   *store.Store
	fetcher audio.Fetcher
	epoch   string
	ring    *audio.SegmentRing
	hub     *audio.Hub
	now     func() time.Time
	logger  *slog.Logger

	delay           time.Duration
	initialSegments int
	lookahead       int64
	fetchTimeout    time.Duration
	rounds          RoundSource
	crossfader      *audio.Crossfader
	fade            *crossfadeJob
	lockedNextID    string
	mp3WarmedNextID string
	pendingNext     *nextPreparation

	mu             sync.RWMutex
	current        *program
	previous       *program
	programChanged chan struct{}
	next           *program
	status         string
	epochStartMS   int64
	started        bool
	nextRetryAt    int64
	currentRetryAt int64
	noNext         bool
	promotedFor    string

	leaseMu        sync.Mutex
	leases         map[string]*hlsLease
	sessionLeases  map[string]map[string]struct{}
	leaseCleanupMS int64

	stationMu      sync.Mutex
	stationChanged chan struct{}

	mp3Mu       sync.Mutex
	mp3FetchMu  sync.Mutex
	mp3Programs []*mp3Program
	mp3Handles  map[string]*mp3Handle
}

type program struct {
	SlotID        string
	EntryID       string
	TrackID       string
	JellyfinID    string
	RoundID       string
	Rank          int
	MediaRevision string
	Title         string
	Album         *string
	Artists       []string
	Genres        []string
	DurationMS    int64
	StartSample   int64
	EndSample     int64
	Segments      []audio.Segment
	Published     int
	mixedMP3Tail  []audio.Frame
}

// New builds an engine. It performs no network I/O.
func New(st *store.Store, fetcher audio.Fetcher, epoch string, options Options) (*Engine, error) {
	if st == nil {
		return nil, errors.New("playout: store is required")
	}
	if fetcher == nil {
		return nil, errors.New("playout: audio fetcher is required")
	}
	if epoch == "" {
		return nil, errors.New("playout: epoch is required")
	}
	delay := options.Delay
	if delay <= 0 {
		delay = DefaultDelay
	}
	initial := options.InitialSegments
	if initial < 1 {
		initial = DefaultInitialSegments
	}
	capacity := options.RingCapacity
	if capacity < 1 {
		capacity = DefaultRingCapacity
	}
	lookahead := options.Lookahead
	if lookahead <= 0 {
		lookahead = DefaultLookahead
	}
	fetchTimeout := options.FetchTimeout
	if fetchTimeout <= 0 {
		fetchTimeout = DefaultFetchTimeout
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	ring, err := audio.NewSegmentRing(capacity)
	if err != nil {
		return nil, err
	}
	return &Engine{
		store:           st,
		fetcher:         fetcher,
		epoch:           epoch,
		ring:            ring,
		hub:             audio.NewHub(8),
		now:             now,
		logger:          logger,
		delay:           delay,
		initialSegments: initial,
		lookahead:       lookahead.Milliseconds() * 44100 / 1000,
		fetchTimeout:    fetchTimeout,
		rounds:          options.Rounds,
		crossfader:      options.Crossfader,
		status:          "warming",
		leases:          make(map[string]*hlsLease),
		sessionLeases:   make(map[string]map[string]struct{}),
		mp3Handles:      make(map[string]*mp3Handle),
		programChanged:  make(chan struct{}),
		stationChanged:  make(chan struct{}),
	}, nil
}

// Run advances the station independently of listeners.
func (e *Engine) Run(ctx context.Context) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	checkpoint := time.NewTicker(3 * time.Second)
	defer checkpoint.Stop()
	defer func() {
		saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		e.saveCheckpoint(saveCtx)
	}()
	for {
		select {
		case <-ctx.Done():
			e.setStatus("degraded")
			return
		default:
			e.tick(ctx)
			select {
			case <-ctx.Done():
				e.setStatus("degraded")
				return
			case <-ticker.C:
			case <-checkpoint.C:
				e.saveCheckpoint(ctx)
			}
		}
	}
}

func (e *Engine) saveCheckpoint(ctx context.Context) {
	e.mu.RLock()
	current, live := e.current, e.liveSampleLocked()
	e.mu.RUnlock()
	if current == nil {
		return
	}
	// Save the shared listener target rather than the producer's lead.
	sample := live - int64(e.TargetDelayMS())*audio.StationSampleRate/1000
	sample = max(current.StartSample, min(sample, current.EndSample-1))
	if err := e.store.SavePlayoutCheckpoint(ctx, current.SlotID, sample); err != nil && ctx.Err() == nil {
		e.logger.Warn("could not save playback position", "error", err)
	}
}

func (e *Engine) tick(ctx context.Context) {
	e.mu.RLock()
	current, started := e.current, e.started
	e.mu.RUnlock()

	if current == nil {
		nowMS := e.now().UTC().UnixMilli()
		e.mu.RLock()
		retryAt := e.currentRetryAt
		e.mu.RUnlock()
		if nowMS < retryAt {
			return
		}
		if err := e.acquire(ctx); err != nil {
			if errors.Is(err, errNoProgram) {
				e.setStatus("warming")
			} else {
				e.logger.Warn("playout cannot start slot", "error", err)
				e.mu.Lock()
				e.currentRetryAt = nowMS + 5000
				e.mu.Unlock()
				e.setStatus("degraded")
			}
		} else {
			e.mu.Lock()
			e.currentRetryAt = 0
			e.mu.Unlock()
		}
		return
	}

	e.collectNext(ctx, current)
	e.mu.RLock()
	next := e.next
	e.mu.RUnlock()
	live := e.LiveSample()
	mixedNext := next
	mix := e.prepareCrossfade(ctx, current, next, live)
	e.publishProgram(current, live, e.crossfader != nil && (live < current.EndSample || mix != nil))
	if mix != nil {
		// A rejected or failed transition still releases the original tail.
		defer e.publishProgram(current, live, false)
	}
	nowMS := e.now().UTC().UnixMilli()
	cutoffSample := current.EndSample - promotion.CutoffLeadSamples
	if cutoffSample <= current.StartSample {
		cutoffSample = current.StartSample + (current.EndSample-current.StartSample)/2
	}
	e.mu.RLock()
	promotedFor := e.promotedFor
	e.mu.RUnlock()
	if live >= cutoffSample && promotedFor != current.SlotID {
		promoted, err := promotion.Promote(ctx, e.store, e.epoch, nowMS)
		switch {
		case err == nil:
			e.logger.Info("Next track locked", "votes", promoted.VoteCount, "decision", promoted.TieBreak)
			e.lockedNextID = promoted.PlannedSlotID
			e.mu.Lock()
			e.promotedFor = current.SlotID
			loaded := e.next
			e.mu.Unlock()
			if loaded == nil || loaded.SlotID != promoted.PlannedSlotID || loaded.EntryID != promoted.WinnerEntryID {
				e.cancelNext()
				e.mp3WarmedNextID = ""
				e.mu.Lock()
				e.next = nil
				e.nextRetryAt = 0
				e.noNext = false
				e.mu.Unlock()
			}
		case errors.Is(err, promotion.ErrNoEligible), errors.Is(err, promotion.ErrNoRound):
			e.mu.Lock()
			e.promotedFor = current.SlotID
			e.mu.Unlock()
		default:
			e.logger.Warn("playout promotion failed", "error", err)
		}
	}
	e.mu.RLock()
	next = e.next
	e.mu.RUnlock()
	if next == nil && e.shouldPrefetch(live, current) {
		e.requestNext(ctx, current)
	}
	if live < current.EndSample {
		e.warmTransitionMP3(ctx, next)
	}
	if live >= current.EndSample {
		if next != nil {
			eligible, err := e.programEligible(ctx, next)
			if err != nil {
				e.logger.Error("playout eligibility check failed", "error", err)
				e.setStatus("degraded")
				return
			}
			if !eligible {
				mix = nil
				e.publishProgram(current, live, false)
				if _, err := promotion.Fallback(ctx, e.store, e.epoch, next.SlotID, nowMS); errors.Is(err, promotion.ErrNoEligible) {
					if err := e.closeOpenRounds(ctx, nowMS); err != nil {
						e.logger.Error("playout close rounds failed", "error", err)
						return
					}
					if err := e.finish(ctx, current); err != nil {
						e.logger.Error("playout finish failed", "error", err)
					}
					return
				} else if err != nil {
					e.logger.Error("playout fallback failed", "error", err)
					e.setStatus("degraded")
					return
				}
				e.mu.Lock()
				e.next = nil
				e.nextRetryAt = 0
				e.noNext = false
				e.mu.Unlock()
				e.mp3WarmedNextID = ""
				e.requestNext(ctx, current)
				e.setStatus("degraded")
				return
			}
			if next != mixedNext {
				mix = nil
				e.publishProgram(current, live, false)
			}
			if err := e.transition(ctx, current, next, mix); err != nil {
				e.logger.Error("playout transition failed", "error", err)
				e.setStatus("degraded")
				return
			}
			e.mu.RLock()
			current = e.current
			e.mu.RUnlock()
			if current != nil {
				e.requestNext(ctx, current)
			}
		} else {
			e.mu.RLock()
			noNext := e.noNext
			e.mu.RUnlock()
			if !noNext {
				e.setStatus("degraded")
				return
			}
			if err := e.closeOpenRounds(ctx, nowMS); err != nil {
				e.logger.Error("playout close rounds failed", "error", err)
			}
			if err := e.finish(ctx, current); err != nil {
				e.logger.Error("playout finish failed", "error", err)
			}
			return
		}
	}
	if started {
		e.setStatus("on_air")
	}
}

var errNoProgram = errors.New("playout: no planned program")

func (e *Engine) acquire(ctx context.Context) error {
	row, err := e.activeSlot(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		row, err = e.plannedSlot(ctx)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return errNoProgram
	}
	if err != nil {
		return err
	}
	e.mu.RLock()
	started, live := e.started, e.liveSampleLocked()
	e.mu.RUnlock()
	startSample := row.StartSample
	if started && live > startSample {
		startSample = live
	}
	input := e.programInputFromSlot(ctx, row)
	input.StartSample = startSample
	prog, err := e.fetchProgram(ctx, input)
	if err != nil {
		if isMissingTrack(err) {
			if err := e.recoverMissingStartupSlot(ctx, row); err != nil {
				return err
			}
			e.logger.Warn("Track is no longer available; continuing with the queue")
			return errNoProgram
		}
		if isUnusableProgram(err) {
			if err := e.recoverUnusableStartupSlot(ctx, row); err != nil {
				return err
			}
			e.logger.Warn("Track cannot be prepared; continuing with the queue", "track", row.TrackID)
			return errNoProgram
		}
		return err
	}

	nowMS := e.now().UTC().UnixMilli()
	first := 0
	if row.Playing && row.ResumeSample.Valid {
		for first+1 < len(prog.Segments) && prog.Segments[first+1].StartSample <= row.ResumeSample.Int64 {
			first++
		}
	}
	prefill := first + e.initialSegments
	if prefill > len(prog.Segments) {
		prefill = len(prog.Segments)
	}
	if e.crossfader != nil && prefill > first+1 && prefill == len(prog.Segments) {
		prefill--
	}
	if prefill <= first {
		return errors.New("playout: program has no segments")
	}
	lastSeed := prog.Segments[prefill-1]
	seedLive := lastSeed.StartSample + int64(lastSeed.SampleCount)
	if row.Playing {
		segment := prog.Segments[first]
		seedLive = segment.StartSample + int64(e.TargetDelayMS())*audio.StationSampleRate/1000
	}
	e.mu.Lock()
	epochStart := e.epochStartMS
	if !started {
		epochStart = nowMS - seedLive*1000/audio.StationSampleRate
	}
	e.mu.Unlock()

	if err := e.startTransaction(ctx, prog, epochStart, nowMS, row.Playing); err != nil {
		return err
	}

	e.mu.Lock()
	if !started {
		e.epochStartMS = epochStart
		e.started = true
	}
	e.current = prog
	e.next = nil
	e.noNext = prog.RoundID == ""
	e.promotedFor = ""
	e.lockedNextID = row.LockedNextID
	if e.lockedNextID != "" {
		e.promotedFor = prog.SlotID
	}
	close(e.programChanged)
	e.programChanged = make(chan struct{})
	e.mu.Unlock()

	for i := first; i < prefill; i++ {
		e.appendSegment(prog.Segments[i])
	}
	prog.Published = prefill
	e.setStatus("on_air")
	e.requestNext(ctx, prog)
	return nil
}

func (e *Engine) publishProgram(current *program, live int64, holdTail bool) {
	target := live + e.lookahead
	for current.Published < len(current.Segments) {
		if holdTail && current.Published == len(current.Segments)-1 {
			break
		}
		segment := current.Segments[current.Published]
		if segment.StartSample > target {
			break
		}
		e.appendSegment(segment)
		current.Published++
	}
}

func (e *Engine) appendSegment(segment audio.Segment) {
	live, err := e.ring.Append(segment.StartSample, segment.SampleCount, segment.Bytes)
	if err != nil {
		e.logger.Error("playout append segment failed", "error", err)
		return
	}
	e.hub.Publish(live)
}

func (e *Engine) shouldPrefetch(live int64, current *program) bool {
	remaining := current.EndSample - live
	if remaining > 45*44100 {
		return false
	}
	e.mu.RLock()
	retry := e.nextRetryAt
	noNext := e.noNext
	e.mu.RUnlock()
	return !noNext && e.now().UTC().UnixMilli() >= retry
}

func (e *Engine) nextInput(ctx context.Context, current *program) (programInput, error) {
	if row, err := e.plannedSlot(ctx); err == nil {
		return e.programInputFromSlot(ctx, row), nil
	} else if err != sql.ErrNoRows {
		return programInput{}, err
	}
	if current.RoundID != "" {
		var closed sql.NullInt64
		if err := e.store.SQL().QueryRowContext(ctx,
			"SELECT closed_at_ms FROM rounds WHERE id = ?", current.RoundID).Scan(&closed); err == nil && closed.Valid {
			return programInput{}, errNoProgram
		}
	}
	entry, err := e.nextEntry(ctx, current.RoundID, current.Rank)
	if errors.Is(err, sql.ErrNoRows) {
		return programInput{}, errNoProgram
	}
	if err != nil {
		return programInput{}, err
	}
	input := programInputFromEntry(entry)
	input.RoundID = current.RoundID
	input.StartSample = current.EndSample
	return input, nil
}

func (e *Engine) transition(ctx context.Context, current, next *program, mix *crossfadeResult) error {
	nowMS := e.now().UTC().UnixMilli()
	live := e.LiveSample()
	audibleDelay := e.audibleDelaySamples()
	if live-next.StartSample > audibleDelay {
		// The old public buffer has drained at the audible listener playhead
		// (not merely at the producer delay). Start the recovered track from
		// its beginning at the audible target instead of pushing its intro
		// into the future by another listener buffer.
		shifted := *next
		delta := (live - audibleDelay) - next.StartSample
		shifted.StartSample += delta
		shifted.EndSample += delta
		shifted.Segments = make([]audio.Segment, 0, len(next.Segments))
		for _, segment := range next.Segments {
			retimed, err := audio.RetimeAAC(segment, segment.StartSample+delta)
			if err != nil {
				return err
			}
			shifted.Segments = append(shifted.Segments, retimed)
		}
		next = &shifted
		mix = nil
	}
	// Keep the old rendition intact until SQLite confirms the next slot.
	if mix != nil {
		next = programAfterCrossfade(next, mix)
	}
	if err := e.transitionTransaction(ctx, current, next, nowMS); err != nil {
		return err
	}
	e.mu.Lock()
	if mix != nil {
		segments := append([]audio.Segment(nil), current.Segments...)
		segments[len(segments)-1] = mix.mixed
		current.Segments = segments
		current.mixedMP3Tail = mix.mp3
	}
	e.previous = current
	e.current = next
	e.next = nil
	e.noNext = false
	e.promotedFor = ""
	e.status = "on_air"
	close(e.programChanged)
	e.programChanged = make(chan struct{})
	e.mu.Unlock()
	e.publishProgram(current, e.LiveSample(), false)
	if mix != nil {
		e.logger.Info("playout crossfade committed", "outgoing", current.SlotID, "incoming", next.SlotID,
			"overlap_samples", audio.CrossfadeSamples)
	}
	e.warmMP3(ctx, next)
	if e.rounds != nil {
		if err := e.rounds.Generate(ctx, e.epoch); err != nil {
			e.logger.Warn("playout next-round generation failed", "error", err)
		}
	}
	e.publishProgram(next, e.LiveSample(), e.crossfader != nil)
	e.logger.Info("Now playing", "title", next.Title, "duration_seconds", (next.EndSample-next.StartSample)/audio.StationSampleRate)
	return nil
}

func (e *Engine) closeOpenRounds(ctx context.Context, nowMS int64) error {
	return e.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE rounds SET closed_at_ms = COALESCE(closed_at_ms, ?) WHERE epoch = ? AND closed_at_ms IS NULL",
			nowMS, e.epoch); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE votes SET invalidated_at_ms = ?
			WHERE invalidated_at_ms IS NULL AND entry_id IN (
				SELECT e.id FROM entries e JOIN rounds r ON r.id = e.round_id
				WHERE r.epoch = ? AND r.closed_at_ms IS NOT NULL
			)`, nowMS, e.epoch); err != nil {
			return err
		}
		return nil
	})
}

func (e *Engine) finish(ctx context.Context, current *program) error {
	nowMS := e.now().UTC().UnixMilli()
	if err := e.finishTransaction(ctx, current, nowMS); err != nil {
		return err
	}
	e.mu.Lock()
	e.previous = current
	e.current = nil
	e.next = nil
	e.noNext = false
	e.promotedFor = ""
	e.status = "degraded"
	close(e.programChanged)
	e.programChanged = make(chan struct{})
	e.mu.Unlock()
	return nil
}

// LiveSample returns the station sample at the current time.
func (e *Engine) LiveSample() int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.liveSampleLocked()
}

func (e *Engine) liveSampleLocked() int64 {
	if !e.started {
		return 0
	}
	elapsed := e.now().UTC().UnixMilli() - e.epochStartMS
	if elapsed < 0 {
		return 0
	}
	return elapsed * audio.StationSampleRate / 1000
}

// EpochStartMS returns the wall-clock anchor for sample zero.
func (e *Engine) EpochStartMS() int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.epochStartMS
}

// Status returns warming, on_air, or degraded.
func (e *Engine) Status() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.status
}

func (e *Engine) setStatus(status string) {
	e.mu.Lock()
	changed := e.status != status
	e.status = status
	e.mu.Unlock()
	if changed {
		e.signalStationChange()
		e.logger.Info("playout status", "status", status)
	}
}

// Listeners estimates active listeners by unique playback session, using
// recent audio requests for HLS and open audio responses for MP3.
func (e *Engine) Listeners() int {
	sessions := make(map[string]struct{})
	now := e.now().UnixMilli()
	e.leaseMu.Lock()
	for _, lease := range e.leases {
		if lease.listening(now) {
			sessions[lease.SessionID] = struct{}{}
		}
	}
	e.leaseMu.Unlock()
	e.mp3Mu.Lock()
	for _, handle := range e.mp3Handles {
		if handle.listening() {
			sessions[handle.SessionID] = struct{}{}
		}
	}
	e.mp3Mu.Unlock()
	return len(sessions)
}

func (e *Engine) audibleDelaySamples() int64 {
	return int64(e.TargetDelayMS()) * audio.StationSampleRate / 1000
}

// PlaybackInfo returns the join anchor and delayed window.
func (e *Engine) PlaybackInfo() PlaybackInfo {
	live := e.LiveSample()
	segments := e.DelayedSegments(12)
	info := PlaybackInfo{
		LiveSample:  live,
		TargetDelay: time.Duration(e.TargetDelayMS()) * time.Millisecond,
	}
	if len(segments) > 0 {
		info.StartSample = segments[len(segments)-1].StartSample
		info.Ready = true
	}
	return info
}

// DelayedSegments returns the current advertised AAC window. A window whose
// newest segment ends at or before the audible listener playhead is stale
// (the station has a preparation gap): return nothing so players treat it as
// warming instead of replaying a frozen tail.
func (e *Engine) DelayedSegments(max int) []audio.Segment {
	live := e.LiveSample()
	delaySamples := e.delay.Milliseconds() * audio.StationSampleRate / 1000
	segments := e.ring.Delayed(live, delaySamples, max)
	if len(segments) == 0 {
		return nil
	}
	audible := live - e.audibleDelaySamples()
	newest := segments[len(segments)-1]
	if int64(newest.StartSample)+int64(newest.SampleCount) <= audible {
		return nil
	}
	return segments
}

// Segment returns a retained segment by sequence.
func (e *Engine) Segment(sequence int64) (audio.Segment, bool) {
	return e.ring.Get(sequence)
}

// Epoch returns the playback epoch.
func (e *Engine) Epoch() string {
	return e.epoch
}

// TargetDelayMS returns the shared playhead delay in milliseconds.
func (e *Engine) TargetDelayMS() int {
	return int((e.delay + listenerBuffer) / time.Millisecond)
}

func (e *Engine) sampleToWall(sample int64) int64 {
	e.mu.RLock()
	start := e.epochStartMS
	started := e.started
	e.mu.RUnlock()
	if !started {
		return e.now().UTC().UnixMilli()
	}
	return start + sample*1000/audio.StationSampleRate
}
