package api

import (
	"encoding/json"
	"io"
	"net/http"
)

type appearancePreferences struct {
	Day     string `json:"day"`
	Night   string `json:"night"`
	Mode    string `json:"mode"`
	ModeSet bool   `json:"modeSet"`
}

func (s *Server) getAppearance(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	prefs, err := s.store.GetAppearance(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not read appearance preferences.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, appearancePreferences(prefs))
}

func (s *Server) putAppearance(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeJSONReadError(w, err)
		return
	}
	var fields map[string]string
	if err := json.Unmarshal(body, &fields); err != nil {
		writeJSONReadError(w, err)
		return
	}
	if len(fields) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose a palette or theme mode.", 0, "")
		return
	}
	var day, night, mode *string
	for field, value := range fields {
		switch field {
		case "day":
			day = &value
		case "night":
			night = &value
		case "mode":
			mode = &value
		default:
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Use day, night, or mode to set appearance.", 0, "")
			return
		}
		switch field {
		case "mode":
			switch value {
			case "system", "light", "dark":
			default:
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose a valid theme mode.", 0, field)
				return
			}
		default:
			switch value {
			case "classic", "mono", "ocean", "lilac":
			default:
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose a valid palette.", 0, field)
				return
			}
		}
	}
	prefs, err := s.store.UpdateAppearance(r.Context(), auth.Session.ServerID, auth.Session.UserID, day, night, mode)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save appearance preferences.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, appearancePreferences(prefs))
}
