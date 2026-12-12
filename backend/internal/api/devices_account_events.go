package api

import (
	"encoding/json"
	"net/http"
)

// Account events tell every live device of one account that something it
// shows changed on another device: a like, a playlist, the profile name, the
// appearance or the library settings. They ride the per-account device stream
// as `event: account` frames with a small payload (a kind plus, for likes, the
// item and its new state). The receiving client patches its own store in
// place, so nothing reloads or flickers; the device that made the change gets
// the same frame and applies it idempotently.

// statusRecorder remembers the status a handler wrote so announce can publish
// only after a successful change.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wrote {
		r.status = code
		r.wrote = true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status = http.StatusOK
		r.wrote = true
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// announce wraps a mutating handler: after a 2xx response it publishes an
// account event of the given kind to the caller's account. fields may add
// request-derived data (for example which track was liked).
func (s *Server) announce(kind string, fields func(*http.Request) map[string]any, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)
		if rec.status < 200 || rec.status >= 300 {
			return
		}
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			return
		}
		session, err := s.store.GetSession(r.Context(), cookie.Value)
		if err != nil {
			return
		}
		extra := map[string]any{}
		if fields != nil {
			for k, v := range fields(r) {
				extra[k] = v
			}
		}
		// The tab that made the change names itself so it can skip the echo.
		if id := r.Header.Get("X-Music-Client"); deviceIDRe.MatchString(id) {
			extra["origin"] = id
		}
		s.publishAccountEvent(session.ServerID, session.UserID, kind, extra)
	}
}

// publishAccountEvent enqueues an account frame for every open device stream
// of the account. It never blocks: a stuck stream is cancelled and reconnects
// through a fresh snapshot, like every other frame.
func (s *Server) publishAccountEvent(serverID, userID, kind string, fields map[string]any) {
	payload := map[string]any{"kind": kind}
	for k, v := range fields {
		payload[k] = v
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.devices.accounts[deviceAccountKey(serverID, userID)]
	if acct == nil || len(acct.streams) == 0 {
		return
	}
	s.enqueueLocked(acct, "event: account\ndata: "+string(data)+"\n\n", "")
}

func favoriteTrackFields(r *http.Request) map[string]any {
	return map[string]any{"trackId": r.PathValue("trackID"), "favorite": r.Method == http.MethodPut}
}

func favoriteAlbumFields(r *http.Request) map[string]any {
	return map[string]any{"albumId": r.PathValue("albumID"), "favorite": r.Method == http.MethodPut}
}
