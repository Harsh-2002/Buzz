package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// refreshNowInterval is the shortest gap between two "Refresh now" requests
// from one account.
const refreshNowInterval = 30 * time.Second

// libraryPreferences is the library refresh state Settings shows. The
// interval and revision are the saved preference; the timestamps come from the
// cached projection, never from a Jellyfin request.
type libraryPreferences struct {
	RefreshMinutes  int        `json:"refreshMinutes"`
	Revision        int64      `json:"revision"`
	LastRefreshedAt *time.Time `json:"lastRefreshedAt"`
	NextRefreshAt   *time.Time `json:"nextRefreshAt"`
	Refreshing      bool       `json:"refreshing"`
}

func (s *Server) libraryPreferencesView(auth *sessionAuth, prefs store.LibraryPreferences) libraryPreferences {
	out := libraryPreferences{RefreshMinutes: prefs.RefreshMinutes, Revision: prefs.Revision}
	status := s.projections.Status(s.catalogUser(auth))
	if !status.BuiltAt.IsZero() {
		built := status.BuiltAt.UTC()
		out.LastRefreshedAt = &built
	}
	if !status.NextAt.IsZero() {
		next := status.NextAt.UTC()
		out.NextRefreshAt = &next
	}
	out.Refreshing = status.Refreshing
	return out
}

func (s *Server) getLibraryPreferences(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	prefs, err := s.store.GetLibraryPreferences(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read library preferences.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, s.libraryPreferencesView(auth, prefs))
}

func (s *Server) putLibraryPreferences(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSONReadError(w, err)
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		writeJSONReadError(w, err)
		return
	}
	raw, present := fields["refreshMinutes"]
	if !present {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Send refreshMinutes.", 0, "refreshMinutes")
		return
	}
	var expected *int64
	for field, value := range fields {
		switch field {
		case "refreshMinutes":
		case "revision":
			var revision int64
			if err := json.Unmarshal(value, &revision); err != nil || revision < 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "revision must be a non-negative integer.", 0, "revision")
				return
			}
			expected = &revision
		default:
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Use refreshMinutes and an optional revision.", 0, "")
			return
		}
	}
	var minutes int64
	if err := json.Unmarshal(raw, &minutes); err != nil || bytes.ContainsAny(raw, ".eE") ||
		minutes < store.MinLibraryRefreshMinutes || minutes > store.MaxLibraryRefreshMinutes {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Use a whole number of minutes from 1 to 1440.", 0, "refreshMinutes")
		return
	}
	prefs, err := s.store.UpdateLibraryPreferences(r.Context(), auth.Session.ServerID, auth.Session.UserID, int(minutes), expected)
	if errors.Is(err, store.ErrConflict) {
		writeAPIError(w, http.StatusConflict, "conflict", "Your library settings changed on another device.", 0, "")
		return
	}
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save library preferences.", 0, "")
		return
	}
	s.projections.SetRefreshInterval(auth.Session.ServerID, auth.Session.UserID, time.Duration(prefs.RefreshMinutes)*time.Minute)
	writeJSON(w, http.StatusOK, s.libraryPreferencesView(auth, prefs))
}

// refreshLibrary starts an immediate refresh of the caller's projection. It
// answers from the cache: the response is the state right now (refreshing:true),
// and the new build time shows in the next read.
func (s *Server) refreshLibrary(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	key := "library-refresh:" + auth.Session.ServerID + "\x00" + auth.Session.UserID
	if !s.rateLimit(key, 1, refreshNowInterval) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Refreshed a moment ago. Try again shortly.", int(refreshNowInterval/time.Second), "")
		return
	}
	prefs, err := s.store.GetLibraryPreferences(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not start a refresh.", 0, "")
		return
	}
	s.projections.RefreshNow(s.catalogUser(auth))
	writeJSON(w, http.StatusAccepted, s.libraryPreferencesView(auth, prefs))
}
