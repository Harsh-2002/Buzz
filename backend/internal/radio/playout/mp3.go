package playout

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
)

var (
	// ErrHandleGone means a handle expired or is no longer reclaimable.
	ErrHandleGone = errors.New("playout: handle gone")
	// ErrHandleForbidden means the handle belongs to another session.
	ErrHandleForbidden = errors.New("playout: handle belongs to another session")
	// ErrHandleBusy means another GET is active on the handle.
	ErrHandleBusy = errors.New("playout: handle is busy")
	// ErrMP3Unavailable means no current MP3 program is ready.
	ErrMP3Unavailable = errors.New("playout: mp3 unavailable")
)

// MP3HandleStatus is the owner-visible handle state.
type MP3HandleStatus struct {
	Handle             string `json:"handle"`
	Transport          string `json:"transport"`
	TargetSample       *int64 `json:"targetSample,omitempty"`
	FirstFrameSample   *int64 `json:"firstFrameSample,omitempty"`
	AudibleStartSample *int64 `json:"audibleStartSample,omitempty"`
	PrimingSamples     *int   `json:"primingSamples,omitempty"`
	FirstSample        *int64 `json:"firstSample"`
	StartedAtMs        *int64 `json:"startedAtMs"`
	ExpiresAtMs        *int64 `json:"expiresAtMs"`
}

// MP3Playback is one claimed progressive stream.
type MP3Playback struct {
	Frames             []audio.Frame
	FrameStarts        []int64
	FirstFrameSample   int64
	TargetSample       int64
	AudibleStartSample int64
	PrimingSamples     int
	EndSample          int64
	Release            func()
	tailStart          int64
	mixedTail          func() []audio.Frame
}

// Frame returns the committed mix for a tail frame when one exists.
func (s *MP3Playback) Frame(index int) audio.Frame {
	sample := s.FrameStarts[index]
	if s.mixedTail != nil && sample >= s.tailStart {
		tail := s.mixedTail()
		offset := int((sample - s.tailStart) / audio.MP3FrameSamples)
		if offset < len(tail) {
			return tail[offset]
		}
	}
	return s.Frames[index]
}

type mp3Handle struct {
	ID             string
	SessionID      string
	Epoch          string
	CreatedAtMS    int64
	ExpiresAtMS    int64
	ClaimedAtMS    int64
	LastActiveMS   int64
	Active         bool
	ActiveGen      int64
	Opened         bool
	presence       listenerPresence
	TargetSample   int64
	FirstFrame     int64
	AudibleStart   int64
	PrimingSamples int
}

type mp3Program struct {
	SlotID        string
	MediaRevision string
	StartSample   int64
	EndSample     int64
	TailStart     int64
	Frames        []audio.Frame
	FrameStarts   []int64
}

// NegotiateMP3 creates a session-bound progressive handle.
func (e *Engine) NegotiateMP3(sessionID string) (string, int64, error) {
	if sessionID == "" {
		return "", 0, ErrMP3Unavailable
	}
	e.mu.RLock()
	current := e.current
	e.mu.RUnlock()
	if current == nil {
		return "", 0, ErrMP3Unavailable
	}
	nowMS := e.now().UTC().UnixMilli()
	e.mp3Mu.Lock()
	defer e.mp3Mu.Unlock()
	e.cleanupMP3Locked(nowMS)
	if len(e.mp3Handles) >= HLSMaxLeasesGlobal {
		return "", 0, &LimitError{Reason: "global mp3 handle limit", RetryAfter: 15 * time.Second}
	}
	// A reconnect or transport fallback may negotiate again before the old
	// handle has expired. Reclaim the oldest handle for this session rather
	// than leaving the listener stuck behind a "limiting retries" error.
	var oldest string
	var oldestMS int64
	handles := 0
	for id, existing := range e.mp3Handles {
		if existing.SessionID != sessionID {
			continue
		}
		handles++
		if oldest == "" || existing.LastActiveMS < oldestMS || oldestMS == 0 {
			oldest = id
			oldestMS = existing.LastActiveMS
			if oldestMS == 0 {
				oldestMS = existing.CreatedAtMS
			}
		}
	}
	if handles >= HLSMaxPerSession && oldest != "" {
		delete(e.mp3Handles, oldest)
	} else if handles >= HLSMaxPerSession {
		return "", 0, &LimitError{Reason: "mp3 session handle limit", RetryAfter: 15 * time.Second}
	}
	handle := randomID("mph")
	e.mp3Handles[handle] = &mp3Handle{
		ID:          handle,
		SessionID:   sessionID,
		Epoch:       e.epoch,
		CreatedAtMS: nowMS,
		ExpiresAtMS: nowMS + 60_000,
	}
	return handle, nowMS + 60_000, nil
}

// MP3HandleStatus returns owner-only handle state.
func (e *Engine) MP3HandleStatus(sessionID, handle string) (*MP3HandleStatus, error) {
	nowMS := e.now().UTC().UnixMilli()
	e.mp3Mu.Lock()
	defer e.mp3Mu.Unlock()
	e.cleanupMP3Locked(nowMS)
	h, ok := e.mp3Handles[handle]
	if !ok {
		return nil, ErrHandleGone
	}
	if h.SessionID != sessionID {
		return nil, ErrHandleForbidden
	}
	status := &MP3HandleStatus{
		Handle:      h.ID,
		Transport:   "mp3",
		FirstSample: nil,
	}
	expires := h.ExpiresAtMS
	status.ExpiresAtMs = &expires
	if h.ClaimedAtMS > 0 {
		started := h.ClaimedAtMS
		status.StartedAtMs = &started
	}
	if h.TargetSample > 0 {
		value := h.TargetSample
		status.TargetSample = &value
	}
	if h.Opened {
		value := h.FirstFrame
		status.FirstFrameSample = &value
		audible := h.AudibleStart
		status.AudibleStartSample = &audible
		priming := h.PrimingSamples
		status.PrimingSamples = &priming
	}
	return status, nil
}

// OpenMP3 claims/reclaims a handle and returns paced frames from the delayed
// cursor. One active GET is allowed per handle.
func (e *Engine) OpenMP3(ctx context.Context, sessionID, handle string) (*MP3Playback, error) {
	nowMS := e.now().UTC().UnixMilli()
	e.mp3Mu.Lock()
	e.cleanupMP3Locked(nowMS)
	h, ok := e.mp3Handles[handle]
	if !ok {
		e.mp3Mu.Unlock()
		return nil, ErrHandleGone
	}
	if h.SessionID != sessionID {
		e.mp3Mu.Unlock()
		return nil, ErrHandleForbidden
	}
	if h.ClaimedAtMS == 0 {
		if nowMS > h.ExpiresAtMS {
			delete(e.mp3Handles, handle)
			e.mp3Mu.Unlock()
			return nil, ErrHandleGone
		}
		h.ClaimedAtMS = nowMS
		h.LastActiveMS = nowMS
	} else if nowMS > h.ExpiresAtMS || nowMS-h.LastActiveMS > 15_000 {
		delete(e.mp3Handles, handle)
		e.mp3Mu.Unlock()
		return nil, ErrHandleGone
	}
	// A reconnect may supersede an old response that is still unwinding after
	// the browser aborted it. Each generation owns only its own release, so
	// the stale handler cannot clear the new active stream.
	h.ActiveGen++
	gen := h.ActiveGen
	h.Active = true
	h.Opened = false
	h.LastActiveMS = nowMS
	e.mp3Mu.Unlock()

	release := func() {
		e.mp3Mu.Lock()
		if current, ok := e.mp3Handles[handle]; ok && current.ActiveGen == gen {
			wasListening := current.listening()
			current.Active = false
			current.LastActiveMS = e.now().UTC().UnixMilli()
			if wasListening {
				e.signalStationChange()
			}
		}
		e.mp3Mu.Unlock()
	}
	delay := int64(e.TargetDelayMS()) * audio.StationSampleRate / 1000
	target := e.LiveSample() - delay
	source := e.mp3SourceAt(target)
	program, err := e.loadMP3(ctx, source)
	if err != nil {
		release()
		return nil, err
	}
	// A cold rendition can take seconds to prepare. Join at today's shared
	// playhead, rather than replaying the audio from when the fetch started.
	target = e.LiveSample() - delay
	if target >= program.EndSample {
		source = e.mp3SourceAt(target)
		program, err = e.loadMP3(ctx, source)
		if err != nil {
			release()
			return nil, err
		}
		target = e.LiveSample() - delay
	}
	if target < program.StartSample {
		target = program.StartSample
	}
	if target >= program.EndSample {
		release()
		return nil, ErrMP3Unavailable
	}
	index := findMP3Frame(program.FrameStarts, program.Frames, target)
	if index < 0 {
		release()
		return nil, ErrMP3Unavailable
	}
	first := program.FrameStarts[index]
	priming := 0
	if first < target {
		priming = int(target - first)
	}
	e.mp3Mu.Lock()
	if current, ok := e.mp3Handles[handle]; ok {
		current.Opened = true
		current.TargetSample = target
		current.FirstFrame = first
		current.AudibleStart = first
		current.PrimingSamples = priming
		if current.listening() {
			e.signalStationChange()
		}
	}
	e.mp3Mu.Unlock()
	return &MP3Playback{
		Frames:             program.Frames[index:],
		FrameStarts:        program.FrameStarts[index:],
		FirstFrameSample:   first,
		TargetSample:       target,
		AudibleStartSample: first,
		PrimingSamples:     priming,
		EndSample:          program.EndSample,
		Release:            release,
		tailStart:          program.TailStart,
		mixedTail:          e.mp3Tail(source),
	}, nil
}

func (e *Engine) mp3SourceAt(target int64) *program {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.previous != nil && e.previous.StartSample <= target && target < e.previous.EndSample {
		return e.previous
	}
	if e.current != nil && target < e.current.EndSample {
		return e.current
	}
	return nil
}

// NextMP3 returns the committed rendition contiguous with the prior slot.
// The public delay gives the station time to prepare it before listeners arrive.
func (e *Engine) NextMP3(ctx context.Context, boundary int64) (*MP3Playback, error) {
	// A late transition may shift the next slot to the audible edge, so the
	// stream ends at the old boundary and the client reconnects at the new
	// target instead of replaying the previous tail.
	e.mu.RLock()
	current := e.current
	changed := e.programChanged
	waitForCommit := current != nil && current.EndSample == boundary
	e.mu.RUnlock()
	if waitForCommit {
		// A listener joining at cold start can reach the end of the buffered
		// frames just before the station commits the next slot.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(4 * time.Second):
			return nil, ErrMP3Unavailable
		case <-changed:
		}
		e.mu.RLock()
		current = e.current
		e.mu.RUnlock()
	}
	if current == nil || current.StartSample != boundary {
		return nil, ErrMP3Unavailable
	}
	program, err := e.loadMP3(ctx, current)
	if err != nil {
		return nil, err
	}
	return &MP3Playback{
		Frames: program.Frames, FrameStarts: program.FrameStarts, EndSample: program.EndSample,
		tailStart: program.TailStart, mixedTail: e.mp3Tail(current),
	}, nil
}

func (e *Engine) mp3Tail(source *program) func() []audio.Frame {
	if e.crossfader == nil {
		return nil
	}
	return func() []audio.Frame {
		e.mu.RLock()
		defer e.mu.RUnlock()
		return source.mixedMP3Tail
	}
}

func (e *Engine) warmMP3(ctx context.Context, current *program) bool {
	e.mp3Mu.Lock()
	defer e.mp3Mu.Unlock()
	for _, handle := range e.mp3Handles {
		if handle.Active {
			go func() { _, _ = e.loadMP3(ctx, current) }()
			return true
		}
	}
	return false
}

func (e *Engine) loadMP3(ctx context.Context, current *program) (*mp3Program, error) {
	if current == nil {
		return nil, ErrMP3Unavailable
	}
	e.mu.RLock()
	slot := programInput{SlotID: current.SlotID, JellyfinID: current.JellyfinID,
		MediaRevision: current.MediaRevision, StartSample: current.StartSample}
	endSample := current.EndSample
	segments := current.Segments
	e.mu.RUnlock()
	if cached := e.cachedMP3(slot, endSample); cached != nil {
		return cached, nil
	}
	e.mp3FetchMu.Lock()
	defer e.mp3FetchMu.Unlock()
	// Another listener may have prepared this rendition while we waited.
	if cached := e.cachedMP3(slot, endSample); cached != nil {
		return cached, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, e.fetchTimeout)
	defer cancel()
	frames, err := e.fetchMP3Frames(fetchCtx, slot.JellyfinID, segments)
	if err != nil {
		return nil, fmt.Errorf("playout: parse MP3: %w", err)
	}
	maxFrames := int((endSample - slot.StartSample) / audio.MP3FrameSamples)
	if maxFrames < 1 || (maxFrames-len(frames))*audio.MP3FrameSamples > audio.StationSampleRate/4 ||
		len(frames) == 0 || frames[0].MainDataBegin != 0 {
		return nil, ErrMP3Unavailable
	}
	frames = frames[:min(maxFrames, len(frames))]
	starts := make([]int64, len(frames))
	for i := range frames {
		starts[i] = slot.StartSample + int64(i)*audio.MP3FrameSamples
	}
	program := &mp3Program{
		SlotID:        slot.SlotID,
		MediaRevision: slot.MediaRevision,
		StartSample:   slot.StartSample,
		EndSample:     endSample,
		Frames:        frames,
		FrameStarts:   starts,
	}
	if e.crossfader != nil {
		program.TailStart = segments[len(segments)-1].StartSample
	}
	e.mp3Mu.Lock()
	if len(e.mp3Programs) == 3 {
		e.mp3Programs = append(e.mp3Programs[1:], program)
	} else {
		e.mp3Programs = append(e.mp3Programs, program)
	}
	e.mp3Mu.Unlock()
	return program, nil
}

func (e *Engine) cachedMP3(slot programInput, endSample int64) *mp3Program {
	e.mp3Mu.Lock()
	defer e.mp3Mu.Unlock()
	for _, cached := range e.mp3Programs {
		if cached.SlotID == slot.SlotID && cached.MediaRevision == slot.MediaRevision &&
			cached.StartSample == slot.StartSample && cached.EndSample == endSample {
			return cached
		}
	}
	return nil
}

func (e *Engine) fetchMP3Frames(ctx context.Context, jellyfinID string, segments []audio.Segment) ([]audio.Frame, error) {
	if e.crossfader != nil {
		return e.crossfader.EncodeMP3(ctx, segments)
	}
	body, err := e.fetcher.Fetch(ctx, audio.ProfileMP3, jellyfinID)
	if err != nil {
		return nil, fmt.Errorf("playout: fetch MP3: %w", err)
	}
	stream, err := audio.ParseMP3(body, audio.Limits{MaxBytes: audio.MaxRenditionBytes})
	if err != nil {
		return nil, fmt.Errorf("playout: parse MP3: %w", err)
	}
	return stream.Frames, nil
}

func findMP3Frame(starts []int64, frames []audio.Frame, target int64) int {
	if len(starts) == 0 {
		return -1
	}
	index := 0
	for index < len(starts) && starts[index] < target {
		index++
	}
	if index >= len(starts) {
		return len(starts) - 1
	}
	// Prefer an independent frame at/after the target; otherwise back up at
	// most 250 ms to the start of a valid reservoir chain.
	for i := index; i < len(starts); i++ {
		if frames[i].MainDataBegin == 0 {
			return i
		}
		if starts[i] > target+22050 {
			break
		}
	}
	searchStart := target - 11025
	for i := index - 1; i >= 0 && starts[i] >= searchStart; i-- {
		if frames[i].MainDataBegin == 0 {
			return i
		}
	}
	return index
}

func (e *Engine) cleanupMP3Locked(nowMS int64) {
	for id, h := range e.mp3Handles {
		if h.Active {
			continue
		}
		if h.ClaimedAtMS == 0 && nowMS > h.ExpiresAtMS {
			delete(e.mp3Handles, id)
		} else if h.ClaimedAtMS > 0 && (nowMS > h.ExpiresAtMS || nowMS-h.LastActiveMS > 15_000) {
			delete(e.mp3Handles, id)
		}
	}
}
