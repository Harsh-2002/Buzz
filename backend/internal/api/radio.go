package api

import (
	"context"
	"database/sql"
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
func (s *Server) RadioAccess(station *radio.Service, visibility *RadioVisibility) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/radio/availability", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"enabled": true, "public": visibility.Public()})
	})
	settings := func(w http.ResponseWriter, r *http.Request) { s.radioSettings(w, r, visibility) }
	mux.HandleFunc("GET /api/v1/radio/settings", settings)
	mux.HandleFunc("PUT /api/v1/radio/settings", settings)
	mux.HandleFunc("GET /api/v1/radio/tracks/{trackID}/library-track", func(w http.ResponseWriter, r *http.Request) {
		s.radioLibraryTrack(w, r, station)
	})
	// Buzz exposes voting as the station interaction. Hearts use the
	// authenticated library favorite instead of a second station like list.
	removed := func(w http.ResponseWriter, _ *http.Request) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
	}
	mux.HandleFunc("/api/v1/radio/tracks/{trackID}/like", removed)
	mux.HandleFunc("/api/v1/radio/slots/{slotID}/reactions", removed)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		var account *sessionAuth
		guest := visibility.guestContext()
		if guest != nil {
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
		} else {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			stop := context.AfterFunc(guest, cancel)
			defer stop()
			if guest.Err() != nil {
				writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "Sign in to continue.", 0, "")
				return
			}
			r = r.WithContext(ctx)
		}
		station.ServeHTTP(w, r)
	})
	return mux
}

func (s *Server) radioLibraryTrack(w http.ResponseWriter, r *http.Request, station *radio.Service) {
	w.Header().Set("Cache-Control", "private, no-store")
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	sourceID, err := station.AiredTrackSourceID(r.Context(), r.PathValue("trackID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "unavailable", "Can't reach the station right now.", 0, "")
		return
	}
	projection, _, ok := s.getLibraryProjection(w, r, auth)
	if !ok {
		return
	}
	track := projection.TrackBySource[sourceID]
	if track == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID       string `json:"id"`
		Favorite bool   `json:"favorite"`
	}{ID: track.ID, Favorite: projection.StateForTrack(track).Favorite})
}
