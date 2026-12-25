package playout

import (
	"errors"
	"fmt"
	"time"
)

const (
	HLSLeaseIdle       = 90 * time.Second
	HLSMaxPerSession   = 2
	HLSMaxLeasesGlobal = 100
)

// LimitError carries a retry delay for 429 responses.
type LimitError struct {
	Reason     string
	RetryAfter time.Duration
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("playout: %s", e.Reason)
}

// ErrLeaseInvalid means the lease is missing, idle, or owned by another
// session.
var ErrLeaseInvalid = errors.New("playout: invalid hls lease")

type hlsLease struct {
	ID             string
	SessionID      string
	LastSeenMS     int64
	LastAudioMS    int64
	HasAudio       bool
	presence       listenerPresence
	presenceHandle string
	audioExpiry    *time.Timer
	playlists      hlsBudget
	segments       hlsBudget
	waveform       hlsBudget
}

type HLSRequestKind int

const (
	HLSPlaylist HLSRequestKind = iota
	HLSSegment
	HLSWaveform
)

// Budgets allow native HLS byte-range probes and a startup burst, but
// return capacity continuously so a burst cannot lock out audio for a minute.
type hlsBudget struct {
	lastMS      int64
	credit      int64
	initialized bool
}

func (b *hlsBudget) allow(nowMS, burst, intervalMS int64) time.Duration {
	if !b.initialized {
		b.credit = burst * intervalMS
		b.initialized = true
	} else if nowMS > b.lastMS {
		b.credit = min(burst*intervalMS, b.credit+nowMS-b.lastMS)
	}
	b.lastMS = max(b.lastMS, nowMS)
	if b.credit < intervalMS {
		return time.Duration(intervalMS-b.credit) * time.Millisecond
	}
	b.credit -= intervalMS
	return 0
}

// ObserveHLSSegment records audio traffic separately from playlist polling.
func (e *Engine) ObserveHLSSegment(sessionID, leaseID string) {
	e.leaseMu.Lock()
	defer e.leaseMu.Unlock()
	if lease := e.leases[leaseID]; lease != nil && lease.SessionID == sessionID {
		now := e.now().UnixMilli()
		wasListening := lease.listening(now)
		lease.LastAudioMS = now
		lease.HasAudio = true
		e.scheduleAudioExpiry(lease)
		if !wasListening && lease.listening(now) {
			e.signalStationChange()
		}
	}
}

// AcquireHLSLease creates a lease for a session, enforcing per-session and
// global caps.
func (e *Engine) AcquireHLSLease(sessionID string) (string, error) {
	if sessionID == "" {
		return "", ErrLeaseInvalid
	}
	nowMS := e.now().UTC().UnixMilli()
	e.leaseMu.Lock()
	defer e.leaseMu.Unlock()
	e.cleanupLeasesLocked(nowMS)
	if len(e.sessionLeases[sessionID]) >= HLSMaxPerSession {
		// A reconnect, tab reload, or codec fallback negotiates again before
		// an old lease is idle. Reclaim this session's oldest lease instead of
		// locking the listener out with a "limiting retries" error.
		var oldest string
		var oldestSeen int64
		for id := range e.sessionLeases[sessionID] {
			lease := e.leases[id]
			if lease == nil {
				continue
			}
			if oldest == "" || lease.LastSeenMS < oldestSeen {
				oldest = id
				oldestSeen = lease.LastSeenMS
			}
		}
		if oldest != "" {
			e.removeLeaseLocked(oldest)
		}
	}
	if len(e.leases) >= HLSMaxLeasesGlobal {
		return "", &LimitError{Reason: "global hls lease limit", RetryAfter: e.leaseRetryAfter(nowMS, "")}
	}
	id := randomID("lease")
	e.leases[id] = &hlsLease{ID: id, SessionID: sessionID, LastSeenMS: nowMS}
	if e.sessionLeases[sessionID] == nil {
		e.sessionLeases[sessionID] = make(map[string]struct{})
	}
	e.sessionLeases[sessionID][id] = struct{}{}
	return id, nil
}

func (e *Engine) leaseRetryAfter(nowMS int64, sessionID string) time.Duration {
	wait := HLSLeaseIdle + time.Millisecond
	for _, lease := range e.leases {
		if sessionID == "" || lease.SessionID == sessionID {
			idle := time.Duration(nowMS-lease.LastSeenMS) * time.Millisecond
			wait = min(wait, HLSLeaseIdle-idle+time.Millisecond)
		}
	}
	return wait
}

// HLSRequest checks ownership and keeps media, manifest and optional analysis
// requests from starving each other. Idle leases expire on real media traffic.
func (e *Engine) HLSRequest(sessionID, leaseID string, kind HLSRequestKind) error {
	nowMS := e.now().UTC().UnixMilli()
	e.leaseMu.Lock()
	defer e.leaseMu.Unlock()
	if nowMS >= e.leaseCleanupMS {
		e.cleanupLeasesLocked(nowMS)
		e.leaseCleanupMS = nowMS + 1000
	}
	lease, ok := e.leases[leaseID]
	if !ok || lease.SessionID != sessionID || nowMS-lease.LastSeenMS > HLSLeaseIdle.Milliseconds() {
		return ErrLeaseInvalid
	}
	var retry time.Duration
	switch kind {
	case HLSPlaylist:
		retry = lease.playlists.allow(nowMS, 8, 1_000)
	case HLSWaveform:
		retry = lease.waveform.allow(nowMS, 6, 800)
	case HLSSegment:
		retry = lease.segments.allow(nowMS, 24, 250)
	default:
		return ErrLeaseInvalid
	}
	if retry > 0 {
		return &LimitError{Reason: "hls request budget", RetryAfter: retry}
	}
	if kind != HLSWaveform {
		lease.LastSeenMS = nowMS
	}
	return nil
}

// HLSLeaseCount returns non-idle leases.
func (e *Engine) HLSLeaseCount() int {
	nowMS := e.now().UTC().UnixMilli()
	e.leaseMu.Lock()
	defer e.leaseMu.Unlock()
	e.cleanupLeasesLocked(nowMS)
	return len(e.leases)
}

func (e *Engine) removeLeaseLocked(id string) {
	lease := e.leases[id]
	if lease == nil {
		return
	}
	if lease.audioExpiry != nil {
		lease.audioExpiry.Stop()
	}
	delete(e.leases, id)
	if sessions := e.sessionLeases[lease.SessionID]; sessions != nil {
		delete(sessions, id)
		if len(sessions) == 0 {
			delete(e.sessionLeases, lease.SessionID)
		}
	}
}

func (e *Engine) cleanupLeasesLocked(nowMS int64) {
	for id, lease := range e.leases {
		if nowMS-lease.LastSeenMS > int64(HLSLeaseIdle/time.Millisecond) {
			e.removeLeaseLocked(id)
		}
	}
}
