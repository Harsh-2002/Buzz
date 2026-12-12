package playout

import (
	"strings"
	"time"
)

// Presence stays with the bounded media lease or handle. Sequence numbers
// prevent a delayed play notification from undoing a newer pause.
type listenerPresence struct {
	enabled  bool
	sequence int64
	playing  bool
}

// EnableHLSPresence associates the playback handle with its media lease.
func (e *Engine) EnableHLSPresence(sessionID, leaseID, handle string) {
	e.leaseMu.Lock()
	defer e.leaseMu.Unlock()
	if lease := e.leases[leaseID]; lease != nil && lease.SessionID == sessionID {
		lease.presenceHandle = handle
		lease.presence.enabled = true
	}
}

// EnableMP3Presence opts a progressive stream into player lifecycle reports.
func (e *Engine) EnableMP3Presence(sessionID, handle string) {
	e.withListenerPresence(sessionID, handle, func(p *listenerPresence) {
		p.enabled = true
	})
}

// SetListenerPlaying updates a stream owned by the reporting session.
func (e *Engine) SetListenerPlaying(sessionID, handle string, sequence int64, playing bool) {
	e.withListenerPresence(sessionID, handle, func(p *listenerPresence) {
		if !p.enabled || sequence <= p.sequence {
			return
		}
		changed := p.playing != playing
		p.sequence, p.playing = sequence, playing
		if changed {
			e.signalStationChange()
		}
	})
}

// StationChanges closes on any change that could affect a station snapshot.
// Callers capture it before reading the snapshot to avoid missing a change.
func (e *Engine) StationChanges() <-chan struct{} {
	e.stationMu.Lock()
	defer e.stationMu.Unlock()
	return e.stationChanged
}

func (e *Engine) signalStationChange() {
	e.stationMu.Lock()
	defer e.stationMu.Unlock()
	close(e.stationChanged)
	e.stationChanged = make(chan struct{})
}

func (lease *hlsLease) audioTimeoutMS() int64 {
	if lease.presence.enabled {
		return 10_000
	}
	return 20_000
}

func (lease *hlsLease) listening(nowMS int64) bool {
	return lease.HasAudio && nowMS-lease.LastAudioMS < lease.audioTimeoutMS() &&
		(!lease.presence.enabled || lease.presence.playing)
}

func (handle *mp3Handle) listening() bool {
	return handle.Active && handle.Opened && (!handle.presence.enabled || handle.presence.playing)
}

// One inactivity deadline per lease, refreshed by segment arrivals.
func (e *Engine) scheduleAudioExpiry(lease *hlsLease) {
	timeout := time.Duration(lease.audioTimeoutMS()) * time.Millisecond
	if lease.audioExpiry != nil && lease.audioExpiry.Stop() {
		lease.audioExpiry.Reset(timeout)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(timeout, func() {
		e.leaseMu.Lock()
		defer e.leaseMu.Unlock()
		if e.leases[lease.ID] != lease || lease.audioExpiry != timer {
			return
		}
		lease.audioExpiry = nil
		if !lease.presence.enabled || lease.presence.playing {
			e.signalStationChange()
		}
	})
	lease.audioExpiry = timer
}

func (e *Engine) withListenerPresence(sessionID, handle string, apply func(*listenerPresence)) {
	if strings.HasPrefix(handle, "aac_") {
		e.leaseMu.Lock()
		defer e.leaseMu.Unlock()
		for id := range e.sessionLeases[sessionID] {
			if lease := e.leases[id]; lease != nil && lease.presenceHandle == handle {
				apply(&lease.presence)
				return
			}
		}
		return
	}
	e.mp3Mu.Lock()
	defer e.mp3Mu.Unlock()
	if stream := e.mp3Handles[handle]; stream != nil && stream.SessionID == sessionID {
		apply(&stream.presence)
	}
}
