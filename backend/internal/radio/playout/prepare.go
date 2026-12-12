package playout

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/promotion"
)

type nextPreparation struct {
	currentID string
	input     programInput
	cancel    context.CancelFunc
	discard   bool
	result    chan preparedProgram
}

type preparedProgram struct {
	program *program
	err     error
}

// Only the station loop selects and commits slots. The worker can spend its
// entire deadline waiting for Jellyfin without blocking AAC publication.
func (e *Engine) requestNext(ctx context.Context, current *program) {
	if e.pendingNext != nil || e.next != nil {
		return
	}
	input, err := e.nextInput(ctx, current)
	if errors.Is(err, errNoProgram) {
		e.mu.Lock()
		e.noNext = true
		e.mu.Unlock()
		return
	}
	if err != nil {
		e.retryNext(err)
		return
	}
	fetchCtx, cancel := context.WithCancel(ctx)
	job := &nextPreparation{
		currentID: current.SlotID, input: input, cancel: cancel, result: make(chan preparedProgram, 1),
	}
	e.pendingNext = job
	go func() {
		defer cancel()
		program, err := e.fetchProgram(fetchCtx, input)
		job.result <- preparedProgram{program: program, err: err}
	}()
}

func (e *Engine) cancelNext() {
	if job := e.pendingNext; job != nil {
		job.discard = true
		job.cancel()
	}
}

func (e *Engine) collectNext(ctx context.Context, current *program) {
	job := e.pendingNext
	if job == nil {
		return
	}
	var result preparedProgram
	select {
	case result = <-job.result:
		e.pendingNext = nil
	default:
		return
	}
	if job.discard || job.currentID != current.SlotID {
		return
	}
	if result.err != nil {
		if job.input.SlotID != "" && job.input.SlotID == e.lockedNextID && isMissingTrack(result.err) {
			e.replaceMissingNext(ctx, current, job.input)
			return
		}
		e.retryNext(result.err)
		return
	}
	prog := result.program
	planned, err := e.plannedSlot(ctx)
	switch {
	case err == nil && planned.SlotID != prog.SlotID:
		return // A different song was locked while this rendition was loading.
	case err == nil:
	case errors.Is(err, sql.ErrNoRows) && prog.SlotID == "":
		prog.SlotID, err = e.insertPlanned(ctx, prog, current.EndSample)
		if err != nil {
			e.retryNext(err)
			return
		}
	case errors.Is(err, sql.ErrNoRows):
		return
	default:
		e.retryNext(err)
		return
	}
	e.mu.Lock()
	e.next = prog
	e.nextRetryAt = 0
	e.noNext = false
	e.mu.Unlock()
}

func (e *Engine) replaceMissingNext(ctx context.Context, current *program, input programInput) {
	now := e.now().UnixMilli()
	if err := e.markMissingTrack(ctx, input.TrackID, input.EntryID, now); err != nil {
		e.retryNext(err)
		return
	}
	if _, err := promotion.Fallback(ctx, e.store, e.epoch, input.SlotID, now); errors.Is(err, promotion.ErrNoEligible) {
		if err := e.clearNext(ctx, current, input.SlotID, now); err != nil {
			e.retryNext(err)
			return
		}
		e.mu.Lock()
		e.noNext = true
		e.mu.Unlock()
	} else if err != nil {
		e.retryNext(err)
	} else {
		e.requestNext(ctx, current)
	}
}

func (e *Engine) retryNext(err error) {
	e.logger.Warn("Next track preparation failed; retrying in 5 seconds", "error", err)
	e.mu.Lock()
	e.nextRetryAt = e.now().UTC().UnixMilli() + 5000
	e.mu.Unlock()
}
