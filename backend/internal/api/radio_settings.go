package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// RadioVisibility holds one cancellable context per public listening period.
// Changing the saved setting fences requests admitted under an earlier period.
type RadioVisibility struct {
	mu     sync.Mutex
	guest  context.Context
	cancel context.CancelFunc
}

func NewRadioVisibility(ctx context.Context, st *store.Store, initial bool) (*RadioVisibility, error) {
	public, err := st.InitRadioPublic(ctx, initial)
	if err != nil {
		return nil, err
	}
	v := &RadioVisibility{}
	if public {
		v.guest, v.cancel = context.WithCancel(context.Background())
	}
	return v, nil
}

func (v *RadioVisibility) guestContext() context.Context {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.guest
}

func (v *RadioVisibility) Public() bool { return v.guestContext() != nil }

func (v *RadioVisibility) update(ctx context.Context, st *store.Store, public bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if public == (v.guest != nil) {
		return nil
	}
	if err := st.SetRadioPublic(ctx, public); err != nil {
		return err
	}
	if public {
		v.guest, v.cancel = context.WithCancel(context.Background())
	} else {
		v.cancel()
		v.guest, v.cancel = nil, nil
	}
	return nil
}

func (s *Server) radioSettings(w http.ResponseWriter, r *http.Request, visibility *RadioVisibility) {
	w.Header().Set("Cache-Control", "private, no-store")
	var auth *sessionAuth
	var ok bool
	if r.Method == http.MethodPut {
		auth, ok = s.requireMutation(w, r)
	} else {
		auth, ok = s.getSessionAuth(w, r)
	}
	if !ok {
		return
	}
	me, err := s.jellyfin.Me(r.Context(), auth.Session.Token, auth.Session.DeviceID)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	if me.ID != auth.Session.UserID || me.Policy.IsDisabled || !me.Policy.IsAdministrator {
		writeAPIError(w, http.StatusForbidden, "forbidden", "Only Jellyfin administrators can change Radio access.", 0, "")
		return
	}
	if r.Method == http.MethodPut {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			writeJSONReadError(w, err)
			return
		}
		var fields map[string]json.RawMessage
		var public *bool
		if json.Unmarshal(body, &fields) != nil || len(fields) != 1 ||
			json.Unmarshal(fields["public"], &public) != nil || public == nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Send public as true or false.", 0, "public")
			return
		}
		if err := visibility.update(r.Context(), s.store, *public); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save Radio access.", 0, "")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"public": visibility.Public()})
}
