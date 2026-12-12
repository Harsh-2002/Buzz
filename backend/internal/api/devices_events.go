package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	deviceHeartbeatInterval = 15 * time.Second
	deviceWriteDeadline     = 3 * time.Second
	deviceCheckRetries      = 3
)

func writeDeviceEvent(w http.ResponseWriter, controller *http.ResponseController, message string) bool {
	if err := controller.SetWriteDeadline(time.Now().Add(deviceWriteDeadline)); err != nil {
		return false
	}
	if _, err := io.WriteString(w, message); err != nil || controller.Flush() != nil {
		return false
	}
	return controller.SetWriteDeadline(time.Time{}) == nil
}

// deviceEvents is the per-account SSE hub, modelled on the Party member
// stream: 15 s keepalive, 3 s write deadline, local session recheck on every
// wakeup, and a full snapshot first so a reconnect converges by revision.
func (s *Server) deviceEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.", 0, "")
		return
	}
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("clientId"))
	serverID, userID := auth.Session.ServerID, auth.Session.UserID
	now := s.now().UTC()
	if !s.rateLimit("connect-events:"+serverID+":"+clientID+"@"+auth.Session.ID, deviceEventsPerMin, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many connections. Wait a moment.", 60, "")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream := &deviceStream{ch: make(chan string, deviceStreamBuffer), cancel: cancel}

	s.devices.mu.Lock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	var client *deviceClient
	if clientID != "" {
		var found bool
		client, found = acct.clients[clientID]
		if !found || (client.SupportsStation && client.SessionID != auth.Session.ID) {
			s.devices.mu.Unlock()
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "clientId")
			return
		}
		stream.clientID = clientID
		stream.deviceID = client.DeviceID
	} else {
		stream.deviceID = acct.callerDeviceID(auth.Session.ID)
	}
	if s.devices.totalStreams >= deviceMaxStreamsProc || len(acct.streams) >= deviceMaxStreamsAcct {
		s.devices.mu.Unlock()
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Device streams are temporarily unavailable.", 2, "")
		return
	}
	acct.streams[stream] = struct{}{}
	s.devices.totalStreams++
	if client != nil {
		client.streams++
		// Connecting is itself liveness proof at this instant; heartbeats
		// maintain it afterwards.
		client.LastBeat = now
		client.SessionID = auth.Session.ID
	}
	var you *deviceYouDTO
	if client != nil {
		you = &deviceYouDTO{DeviceID: client.DeviceID, ClientID: client.ID}
	}
	snapshot := s.buildSnapshotLocked(r.Context(), acct, you, now)
	if tr := acct.transfer; tr != nil && tr.Station != nil && tr.TargetClientID == stream.clientID {
		if cmd := acct.pending[tr.CommandID]; cmd != nil {
			stream.ch <- deviceCommandFrame(cmd, stationTransferPayload(tr))
		}
	}
	s.refreshPresenceLocked(acct, now)
	s.devices.mu.Unlock()

	defer func() {
		s.devices.mu.Lock()
		if _, ok := acct.streams[stream]; ok {
			delete(acct.streams, stream)
			s.devices.totalStreams--
			if client != nil {
				client.streams--
			}
		}
		s.devices.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	data, _ := json.Marshal(snapshot)
	if !writeDeviceEvent(w, controller, "event: snapshot\ndata: "+string(data)+"\n\n") {
		return
	}
	heartbeat := time.NewTicker(deviceHeartbeatInterval)
	defer heartbeat.Stop()
	transient := 0
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-stream.ch:
			if check := s.recheckDeviceStream(ctx, auth); check != partyCheckOK {
				if check == partyCheckTransient {
					transient++
					if transient >= deviceCheckRetries {
						return
					}
					continue
				}
				return
			}
			transient = 0
			if !writeDeviceEvent(w, controller, frame) {
				return
			}
		case <-heartbeat.C:
			switch s.recheckDeviceStream(ctx, auth) {
			case partyCheckRevoked:
				return
			case partyCheckTransient:
				transient++
				if transient >= deviceCheckRetries {
					return
				}
				continue
			}
			transient = 0
			s.devices.mu.Lock()
			s.sweepLocked(r.Context(), acct, s.now().UTC())
			s.devices.mu.Unlock()
			if !writeDeviceEvent(w, controller, ": keepalive\n\n") {
				return
			}
		}
	}
}

// recheckDeviceStream revalidates the local session on every wakeup. The
// upstream /Users/Me check is deliberately not done here: heartbeats and
// ordinary authenticated routes already prove upstream validity, and an
// upstream flap must not tear down every device stream at once.
func (s *Server) recheckDeviceStream(ctx context.Context, auth *sessionAuth) partyCheck {
	check, cancel := context.WithTimeout(ctx, partyCheckTimeout)
	defer cancel()
	session, err := s.store.GetSession(check, auth.RawToken)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSessionExpired) {
			s.devicesForgetSession(auth.Session.ID)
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
	return partyCheckOK
}
