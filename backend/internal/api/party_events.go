package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	partyHeartbeat = 15 * time.Second
	partyWriteTime = 3 * time.Second
	// A stream announces guest presence at most this often, however many
	// guests come and go; the last change is always announced.
	partyPresenceInterval = 2 * time.Second
	// A revoked session ends the stream immediately; a transient local or
	// upstream failure is tolerated for a few consecutive checks.
	partyCheckRetries = 3
)

type partyCheck int

const (
	partyCheckOK partyCheck = iota
	partyCheckTransient
	partyCheckRevoked
)

type partyStream struct {
	cancel  context.CancelFunc
	changed chan struct{}
	// presence is signalled when guest presence changes. It is separate from
	// changed so presence never looks like a room revision.
	presence chan struct{}
	// end carries the final reason for a guest stream. A guest transition
	// removes the stream from its room and sends the reason here; the handler
	// writes `event: end` and returns, so the close is not mistaken for a
	// dropped connection. Member streams never receive one.
	end chan string
	// guest streams are counted apart from member streams.
	guest bool
}

func newPartyStream(cancel context.CancelFunc, guest bool) *partyStream {
	return &partyStream{
		cancel: cancel, guest: guest,
		changed: make(chan struct{}, 1), presence: make(chan struct{}, 1),
		end: make(chan string, 1),
	}
}

// endGuestStreamLocked queues a stream's final reason. The stream is already
// detached from its room and must not be cancelled: the handler needs to write
// the event before it returns. A second end for the same stream keeps the
// first reason.
func (p *partyRooms) endGuestStreamLocked(stream *partyStream, reason string) {
	if reason == "" {
		stream.cancel()
		return
	}
	select {
	case stream.end <- reason:
	default:
	}
}

// guestEndEvent is the last SSE frame of a guest stream. Its data holds the
// reason and nothing else.
func guestEndEvent(reason string) string {
	data, _ := json.Marshal(struct {
		Reason string `json:"reason"`
	}{reason})
	return fmt.Sprintf("event: end\ndata: %s\n\n", data)
}

// presenceGate coalesces presence notifications for one stream: the first
// change after a quiet period is sent at once, later ones are folded into a
// single event sent when the interval has passed. The event carries the
// room's latest presence counter, so the final state is always announced.
type presenceGate struct {
	last    time.Time
	pending bool
	timer   *time.Timer
	due     <-chan time.Time
}

// note records a change and reports whether to send now.
func (g *presenceGate) note(now time.Time) bool {
	if wait := partyPresenceInterval - now.Sub(g.last); wait > 0 {
		if !g.pending {
			g.pending = true
			if g.timer == nil {
				g.timer = time.NewTimer(wait)
			} else {
				g.timer.Reset(wait)
			}
			g.due = g.timer.C
		}
		return false
	}
	g.settle(now)
	return true
}

// fire is called when the timer elapses; it reports whether to send.
func (g *presenceGate) fire(now time.Time) bool {
	if !g.pending {
		return false
	}
	g.settle(now)
	return true
}

func (g *presenceGate) settle(now time.Time) {
	g.last, g.pending, g.due = now, false, nil
	if g.timer != nil {
		g.timer.Stop()
	}
}

func (g *presenceGate) stop() {
	if g.timer != nil {
		g.timer.Stop()
	}
}

// presenceEvent is the SSE frame announcing a presence change. Presence is
// not room content: a client that wants fresh online flags refetches the
// snapshot at its own pace, and one that ignores the event stays correct.
func presenceEvent(presence uint64) string {
	return fmt.Sprintf("event: presence\ndata: %d\n\n", presence)
}

func (s *Server) roomPresence(roomID string) (uint64, bool) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room := s.parties.rooms[roomID]
	if room == nil {
		return 0, false
	}
	return room.presence, true
}

func (s *Server) partyEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.", 0, "")
		return
	}
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := newPartyStream(cancel, false)
	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	room, status := s.subscribeParty(roomID, sessionID, stream)
	if room == nil {
		partyError(w, status)
		return
	}
	defer s.releasePartyStream(room, stream)

	initial, stop := context.WithTimeout(ctx, partyCheckTimeout)
	allowed := s.authorizeParty(w, initial, auth)
	stop()
	if !allowed {
		return
	}
	revision, ok := s.partyRevision(ctx, roomID, sessionID)
	if !ok {
		partyError(w, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	if !writePartyEvent(w, controller, fmt.Sprintf("event: revision\ndata: %d\n\n", revision)) {
		return
	}
	heartbeat := time.NewTicker(partyHeartbeat)
	defer heartbeat.Stop()
	var gate presenceGate
	defer gate.stop()
	transient := 0
	for {
		var keepalive bool
		sendPresence := false
		select {
		case <-ctx.Done():
			return
		case <-stream.changed:
		case <-stream.presence:
			sendPresence = gate.note(time.Now())
			if !sendPresence {
				continue
			}
		case <-gate.due:
			if sendPresence = gate.fire(time.Now()); !sendPresence {
				continue
			}
		case <-heartbeat.C:
			keepalive = true
		}
		if sendPresence {
			if presence, alive := s.roomPresence(roomID); alive &&
				!writePartyEvent(w, controller, presenceEvent(presence)) {
				return
			}
			continue
		}
		// Every wakeup rechecks the local session. The upstream /Users/Me
		// check is expensive and runs only on the heartbeat, so a bump storm
		// cannot amplify into one upstream request per stream.
		switch s.recheckPartyStream(ctx, auth, keepalive) {
		case partyCheckRevoked:
			return
		case partyCheckTransient:
			transient++
			if transient >= partyCheckRetries {
				return
			}
			continue
		}
		transient = 0
		if keepalive {
			s.recheckPartyHost(ctx, roomID)
		}
		latest, alive := s.partyRevision(ctx, roomID, sessionID)
		if !alive {
			return
		}
		switch {
		case latest != revision:
			if !writePartyEvent(w, controller, fmt.Sprintf("event: revision\ndata: %d\n\n", latest)) {
				return
			}
			revision = latest
		case keepalive:
			if !writePartyEvent(w, controller, ": keepalive\n\n") {
				return
			}
		}
	}
}

func (s *Server) subscribeParty(roomID, sessionID string, stream *partyStream) (*partyRoom, int) {
	p := &s.parties
	p.mu.Lock()
	defer p.mu.Unlock()
	room, status := s.partyAccess(roomID, sessionID, false, nil)
	if room == nil {
		return nil, status
	}
	count := 0
	for _, other := range p.rooms {
		for _, streamSession := range other.streams {
			if streamSession == sessionID {
				count++
			}
		}
	}
	if p.eventCount >= maxPartyEventStreams || count >= maxPartyEventPerMember {
		return nil, http.StatusServiceUnavailable
	}
	p.eventCount++
	if count == 0 {
		// Presence became online. Bump before registering this stream so every
		// other member refreshes; the new stream reads the same revision.
		room.bump()
	}
	if room.streams == nil {
		room.streams = make(map[*partyStream]string)
	}
	room.streams[stream] = sessionID
	return room, http.StatusOK
}

func (s *Server) partyRevision(ctx context.Context, roomID, sessionID string) (uint64, bool) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room, _ := s.partyAccess(roomID, sessionID, false, nil)
	if room == nil || ctx.Err() != nil {
		return 0, false
	}
	return room.revision, true
}

func (s *Server) recheckPartyStream(ctx context.Context, auth *sessionAuth, upstream bool) partyCheck {
	check, cancel := context.WithTimeout(ctx, partyCheckTimeout)
	defer cancel()
	session, err := s.store.GetSession(check, auth.RawToken)
	if err != nil {
		// A canceled stream must not revoke the room, but a missing session
		// does. Other local failures are transient.
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSessionExpired) {
			s.parties.removeSession(auth.Session.ID)
			return partyCheckRevoked
		}
		if ctx.Err() != nil {
			return partyCheckRevoked
		}
		return partyCheckTransient
	}
	if session.ID != auth.Session.ID {
		return partyCheckRevoked
	}
	if !upstream {
		return partyCheckOK
	}
	err = s.checkPartyAuth(check, auth)
	switch {
	case err == nil:
		return partyCheckOK
	case errors.Is(err, jellyfin.ErrUnauthorized):
		s.projections.Invalidate(auth.Session.UserID)
		if deleteErr := s.deleteAppSession(context.Background(), auth.Session.ID); deleteErr != nil && s.logger != nil {
			s.logger.Warn("app session invalidation failed")
		}
		return partyCheckRevoked
	case errors.Is(err, jellyfin.ErrForbidden):
		s.parties.removeSession(auth.Session.ID)
		return partyCheckRevoked
	default:
		return partyCheckTransient
	}
}

// recheckPartyHost revalidates an idle room's host at most once per minute. It
// runs from a member's event heartbeat, so a revoked host cannot leave the
// room alive for the full four-hour lifetime.
func (s *Server) recheckPartyHost(ctx context.Context, roomID string) {
	now := s.now()
	s.parties.mu.Lock()
	room := s.parties.rooms[roomID]
	if room == nil {
		s.parties.mu.Unlock()
		return
	}
	if !room.hostCheckedAt.IsZero() && now.Sub(room.hostCheckedAt) < partyHostCheckInterval {
		s.parties.mu.Unlock()
		return
	}
	hostSessionID := room.hostSessionID()
	room.hostCheckedAt = now
	s.parties.mu.Unlock()
	if hostSessionID == "" {
		return
	}

	check, cancel := context.WithTimeout(ctx, partyCheckTimeout)
	defer cancel()
	session, err := s.store.GetSessionByID(check, hostSessionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSessionExpired) {
			s.endPartyForHost(roomID, hostSessionID)
		}
		return
	}
	auth := &sessionAuth{Session: session, AppUserID: s.appUserID(session.UserID)}
	err = s.checkPartyAuth(check, auth)
	if errors.Is(err, jellyfin.ErrUnauthorized) || errors.Is(err, jellyfin.ErrForbidden) {
		s.endPartyForHost(roomID, hostSessionID)
	}
}

func (s *Server) endPartyForHost(roomID, hostSessionID string) {
	s.parties.mu.Lock()
	defer s.parties.mu.Unlock()
	room := s.parties.rooms[roomID]
	if room == nil || room.hostSessionID() != hostSessionID {
		return
	}
	s.parties.end(room)
}

func writePartyEvent(w http.ResponseWriter, controller *http.ResponseController, message string) bool {
	if err := controller.SetWriteDeadline(time.Now().Add(partyWriteTime)); err != nil {
		return false
	}
	_, err := io.WriteString(w, message)
	if err != nil || controller.Flush() != nil {
		return false
	}
	return controller.SetWriteDeadline(time.Time{}) == nil
}
