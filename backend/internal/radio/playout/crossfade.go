package playout

import (
	"context"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
)

type crossfadeJob struct {
	outgoing *program
	incoming *program
	result   chan crossfadeResult
	cancel   context.CancelFunc
	prepared *crossfadeResult
}

type crossfadeResult struct {
	mixed audio.Segment
	mp3   []audio.Frame
	rest  []audio.Segment
	err   error
}

// prepareCrossfade runs on the station loop. Only a successful slot
// transition may publish its prepared audio.
func (e *Engine) prepareCrossfade(ctx context.Context, current, next *program, live int64) *crossfadeResult {
	if e.crossfader == nil {
		return nil
	}
	if e.fade != nil && (e.fade.outgoing != current || e.fade.incoming != next) {
		e.fade.cancel()
		e.fade = nil
	}
	if next == nil || next.SlotID != e.lockedNextID || next.StartSample != current.EndSample ||
		next.TrackID == current.TrackID || len(next.Segments) < 2 || current.Published >= len(current.Segments) {
		return nil
	}
	lastIndex := len(current.Segments) - 1
	last := current.Segments[lastIndex]
	if (last.StartSample-current.StartSample)%audio.MP3FrameSamples != 0 ||
		last.SampleCount < audio.CrossfadeSamples || next.Segments[0].SampleCount < audio.CrossfadeSamples {
		return nil
	}
	// The delayed public edge leaves room to publish at the real transition.
	// Keep the last segment mutable until then so late moderation still wins.
	commitAt := current.EndSample
	if e.fade == nil && live < commitAt {
		jobCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		job := &crossfadeJob{outgoing: current, incoming: next, result: make(chan crossfadeResult, 1), cancel: cancel}
		e.fade = job
		incoming := next.Segments
		go func() {
			defer cancel()
			mixed, err := e.crossfader.Mix(jobCtx, last, incoming[0])
			if err != nil {
				job.result <- crossfadeResult{err: err}
				return
			}
			mp3, err := e.crossfader.EncodeMP3(jobCtx, []audio.Segment{mixed})
			if err != nil {
				job.result <- crossfadeResult{err: err}
				return
			}
			rest := make([]audio.Segment, 0, len(incoming))
			if incoming[0].SampleCount > audio.CrossfadeSamples {
				head, err := audio.TrimAACHead(incoming[0], audio.CrossfadeSamples)
				if err != nil {
					job.result <- crossfadeResult{err: err}
					return
				}
				rest = append(rest, head)
			}
			for _, segment := range incoming[1:] {
				if err := jobCtx.Err(); err != nil {
					job.result <- crossfadeResult{err: err}
					return
				}
				retimed, err := audio.RetimeAAC(segment, segment.StartSample-audio.CrossfadeSamples)
				if err != nil {
					job.result <- crossfadeResult{err: err}
					return
				}
				rest = append(rest, retimed)
			}
			job.result <- crossfadeResult{mixed: mixed, mp3: mp3, rest: rest}
		}()
	}
	job := e.fade
	if job == nil {
		return nil
	}
	if job.prepared == nil {
		select {
		case result := <-job.result:
			job.prepared = &result
		default:
		}
	}
	if live < commitAt {
		return nil
	}
	e.fade = nil
	job.cancel()
	// A late mixer must never hold up publication.
	if job.prepared == nil {
		return nil
	}
	if job.prepared.err != nil {
		e.logger.Warn("AAC crossfade skipped", "error", job.prepared.err)
		return nil
	}
	return job.prepared
}

func (e *Engine) warmTransitionMP3(ctx context.Context, next *program) {
	if next == nil || next.SlotID != e.lockedNextID || next.SlotID == e.mp3WarmedNextID {
		return
	}
	if e.crossfader != nil {
		if e.fade == nil || e.fade.incoming != next || e.fade.prepared == nil || e.fade.prepared.err != nil {
			return // The final rendition is not yet known.
		}
		next = programAfterCrossfade(next, e.fade.prepared)
	}
	if e.warmMP3(ctx, next) {
		e.mp3WarmedNextID = next.SlotID
	}
}

func programAfterCrossfade(next *program, mix *crossfadeResult) *program {
	shifted := *next
	shifted.EndSample -= audio.CrossfadeSamples
	shifted.Segments = mix.rest
	return &shifted
}
