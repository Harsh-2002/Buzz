package api

import (
	"slices"
	"time"
)

type partySource uint8

const (
	partySourceQueue partySource = iota
	partySourceRadio
)

func (source partySource) name() string {
	if source == partySourceRadio {
		return "radio"
	}
	return "queue"
}

// setPartySourceLocked changes only Party state. The station runs independently
// of the room, so selecting it freezes the queue and clears its audio plans.
// The caller holds the room lock and publishes the revision with bump.
func (r *partyRoom) setPartySourceLocked(source partySource, now time.Time) {
	if r.source == source {
		return
	}
	r.source = source
	if source != partySourceRadio {
		return
	}
	if r.playback.Playing && r.playback.EntryID != nil {
		index := slices.IndexFunc(r.entries, func(entry partyEntry) bool {
			return entry.id == *r.playback.EntryID
		})
		if index >= 0 {
			r.playback.PositionMs = min(partyProjectedPositionMs(r.playback, now), partyEntryDurationMs(r.entries[index]))
		}
		r.playback.AnchoredAt = now.UTC()
	}
	r.playback.Playing = false
	r.cancelAudio("")
	clear(r.negotiations)
}
