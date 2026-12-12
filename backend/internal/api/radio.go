package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Harsh-2002/Buzz/backend/internal/radio"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// RadioClientAddress shares Music's trusted-proxy boundary with the station.
func (s *Server) RadioClientAddress(r *http.Request) (netip.Addr, bool) {
	return s.clientAddr(r)
}

// RadioAccess applies Music's session boundary before the station handles any
// request. Radio then enforces its own listener identity, origin and CSRF.
func (s *Server) RadioAccess(next http.Handler, public bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		var account *sessionAuth
		if public {
			var err error
			account, err = s.optionalSession(r)
			if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrSessionExpired) {
				writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Can't reach the station right now.", 0, "")
				return
			}
		} else {
			var ok bool
			account, ok = s.getSessionAuth(w, r)
			if !ok {
				return
			}
		}
		if account != nil {
			session := account.Session
			// HLS is authorized afresh per response. Music logout and
			// session replacement must also terminate existing SSE and MP3.
			if r.URL.Path == "/api/v1/radio/events" ||
				(strings.HasPrefix(r.URL.Path, "/radio/live/") && strings.Contains(r.URL.Path, "/mp3/")) {
				expiry := session.ExpiresAt
				if session.IdleExpiresAt.Before(expiry) {
					expiry = session.IdleExpiresAt
				}
				ctx, cancel := context.WithDeadline(r.Context(), expiry)
				defer cancel()
				id := s.registerStream("radio", session.ID, cancel)
				defer s.unregisterStream("radio", id)
				// Close the race between initial validation and registration.
				if _, err := s.store.GetSessionByID(ctx, session.ID); err != nil {
					writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to continue.", 0, "")
					return
				}
				r = r.WithContext(ctx)
			}
			r = radio.WithMusicAccount(r, session.ServerID, session.UserID)
		}
		next.ServeHTTP(w, r)
	})
}
