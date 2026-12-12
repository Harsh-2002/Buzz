package radio

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/affinity"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/artwork"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/playout"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	maxWriteBody = 16 << 10
	voteCap      = 3
	sampleRate   = 44100
)

type api struct {
	playbackMetrics playbackMetrics
	store           *store.Store
	auth            *auth.Service
	epoch           string
	publicOrigin    string
	clientAddress   func(*http.Request) (netip.Addr, bool)
	catalogStatus   func() catalog.Status
	playout         *playout.Engine
	affinity        *affinity.Service
	artwork         *artwork.Service
	public          func() bool
	logger          *slog.Logger
	admission       admission
}

type stateResponse struct {
	Epoch        string             `json:"epoch"`
	ServerTimeMs int64              `json:"serverTimeMs"`
	Clock        clockState         `json:"clock"`
	Current      *programSlotState  `json:"current"`
	Next         *programSlotState  `json:"next"`
	Recent       []programSlotState `json:"recent"`
	Round        *roundState        `json:"round"`
	Me           sessionIdentity    `json:"me"`
	Reactions    map[string]int64   `json:"reactions"`
	Station      stationInfo        `json:"station"`
	CSRFToken    string             `json:"csrfToken"`
	EventCursor  string             `json:"eventCursor"`
	Catalog      catalog.Status     `json:"catalog"`
}

type clockState struct {
	Status        string `json:"status"`
	LiveSample    int64  `json:"liveSample"`
	TargetDelayMs *int64 `json:"targetDelayMs,omitempty"`
}

type programSlotState struct {
	ID          string     `json:"id"`
	TrackID     string     `json:"trackId"`
	Track       trackState `json:"track"`
	State       string     `json:"state"`
	StartSample int64      `json:"startSample"`
	EndSample   int64      `json:"endSample"`
	StartAtMs   int64      `json:"startAtMs"`
	EndAtMs     int64      `json:"endAtMs"`
	EntryID     *string    `json:"entryId"`
	Decision    *string    `json:"decision"`
}

type trackState struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Artist     string   `json:"artist"`
	Artists    []string `json:"artists,omitempty"`
	Album      *string  `json:"album"`
	DurationMs int64    `json:"durationMs"`
	Genres     []string `json:"genres,omitempty"`
	ArtURL     *string  `json:"artUrl,omitempty"`
}

type roundState struct {
	ID               string       `json:"id"`
	CutoffAtMs       int64        `json:"cutoffAtMs"`
	CutoffSample     int64        `json:"cutoffSample"`
	Entries          []queueEntry `json:"entries"`
	AlgorithmVersion int64        `json:"algorithmVersion,omitempty"`
}

type queueEntry struct {
	ID        string     `json:"id"`
	TrackID   string     `json:"trackId"`
	Track     trackState `json:"track"`
	Rank      int        `json:"rank"`
	Score     float64    `json:"score"`
	Reason    *string    `json:"reason"`
	VoteCount int64      `json:"voteCount"`
	VotedByMe bool       `json:"votedByMe"`
	Locked    bool       `json:"locked"`
	Revision  int64      `json:"revision"`
}

type sessionIdentity struct {
	ID          string   `json:"id"`
	DisplayName string   `json:"displayName"`
	VoteCap     int      `json:"voteCap"`
	Votes       []string `json:"votes"`
	Likes       []string `json:"likes"`
	Reactions   []string `json:"reactions"`
}

type stationInfo struct {
	Status      string `json:"status"`
	ShowLabel   string `json:"showLabel"`
	Listeners   int    `json:"listeners"`
	Codec       string `json:"codec"`
	BitrateKbps int    `json:"bitrateKbps"`
}

type timeResponse struct {
	ServerTimeMs int64  `json:"serverTimeMs"`
	Epoch        string `json:"epoch"`
	LiveSample   int64  `json:"liveSample"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func newHandler(a *api) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/radio/logout", a.logout)
	mux.HandleFunc("GET /api/v1/radio/state", a.state)
	mux.HandleFunc("GET /api/v1/radio/time", a.time)
	mux.HandleFunc("GET /api/v1/radio/events", a.events)
	mux.HandleFunc("PUT /api/v1/radio/entries/{entryID}/vote", a.vote)
	mux.HandleFunc("DELETE /api/v1/radio/entries/{entryID}/vote", a.vote)
	mux.HandleFunc("PUT /api/v1/radio/tracks/{trackID}/like", a.like)
	mux.HandleFunc("DELETE /api/v1/radio/tracks/{trackID}/like", a.like)
	mux.HandleFunc("POST /api/v1/radio/slots/{slotID}/reactions", a.react)
	mux.HandleFunc("POST /api/v1/radio/slots/{slotID}/feedback", a.feedback)
	mux.HandleFunc("GET /api/v1/radio/tracks/{trackID}/art", a.trackArt)
	mux.HandleFunc("POST /api/v1/radio/playback", a.negotiatePlayback)
	mux.HandleFunc("POST /api/v1/radio/playback/metrics", a.recordPlaybackMetric)
	mux.HandleFunc("PUT /api/v1/radio/playback/{handle}/presence", a.playbackPresence)
	mux.HandleFunc("GET /api/v1/radio/playback/{handle}", a.playbackHandle)
	mux.HandleFunc("GET /radio/live/{epoch}/aac.m3u8", a.aacPlaylist)
	mux.HandleFunc("GET /radio/live/{epoch}/aac/{segment}", a.aacSegment)
	mux.HandleFunc("GET /radio/live/{epoch}/mp3/{handle}", a.mp3Stream)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "not found")
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("Cache-Control", "private, no-store")
		switch r.Header.Get("Sec-Fetch-Site") {
		case "same-site", "cross-site":
			writeError(w, http.StatusForbidden, "cross_origin", "only the Radio origin is allowed")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *api) logout(w http.ResponseWriter, r *http.Request) {
	_, token, ok := a.requireIdentity(w, r)
	if !ok {
		return
	}
	if !a.checkOrigin(w, r) {
		return
	}
	if !a.checkCSRF(w, r, token) {
		return
	}
	if err := a.auth.Logout(r.Context(), token); err != nil {
		a.logger.Error("logout failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "session store unavailable")
		return
	}
	clearSessionCookie(w, r)
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) state(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.identityForState(w, r)
	if !ok {
		return
	}
	nowMS := time.Now().UTC().UnixMilli()
	snapshot, err := a.store.LoadState(r.Context(), a.epoch, identity.User.ID, nowMS)
	if err != nil {
		a.logger.Error("load state failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "state unavailable")
		return
	}
	catalogStatus := catalog.Status{State: "warming"}
	if a.catalogStatus != nil {
		catalogStatus = a.catalogStatus()
	}
	state := buildState(a.epoch, nowMS, identity, snapshot, catalogStatus)
	a.applyPlayoutState(&state)
	writeJSON(w, http.StatusOK, state)
}

func (a *api) time(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.requireIdentity(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, timeResponse{
		ServerTimeMs: time.Now().UTC().UnixMilli(),
		Epoch:        a.epoch,
		LiveSample:   a.liveSample(),
	})
}

func (a *api) identityForState(w http.ResponseWriter, r *http.Request) (*auth.Identity, string, bool) {
	cookie, err := r.Cookie(stationCookie(r))
	if err == nil && cookie.Value != "" {
		identity, authErr := a.authenticate(r, cookie.Value)
		if authErr == nil {
			return identity, cookie.Value, true
		}
		if errors.Is(authErr, auth.ErrUserBanned) {
			writeError(w, http.StatusForbidden, "forbidden", "access denied")
			return nil, "", false
		}
		if !errors.Is(authErr, auth.ErrUnauthenticated) {
			a.logger.Error("authentication failed", "error", authErr)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "session store unavailable")
			return nil, "", false
		}
	}
	principal := musicPrincipal(r)
	if principal == "" && (a.public == nil || !a.public()) {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return nil, "", false
	}
	var result *auth.RedeemResult
	if principal != "" {
		result, err = a.auth.CreateMusicListener(r.Context(), principal)
	} else {
		network, ok := a.clientNetwork(r)
		if !ok {
			writeError(w, http.StatusForbidden, "client_address", "client address could not be verified")
			return nil, "", false
		}
		if retry := a.admission.guest(time.Now(), network); retry > 0 {
			rejectCapacity(w, "guest_capacity", "too many new listeners; try again shortly", retry)
			return nil, "", false
		}
		result, err = a.auth.CreateGuest(r.Context())
	}
	if errors.Is(err, auth.ErrUserBanned) {
		writeError(w, http.StatusForbidden, "forbidden", "access denied")
		return nil, "", false
	}
	if err != nil {
		a.logger.Error("guest session creation failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "guest session unavailable")
		return nil, "", false
	}
	setSessionCookie(w, r, result.SessionToken)
	return &auth.Identity{
		User:      result.User,
		Session:   result.Session,
		CSRFToken: result.CSRFToken,
	}, result.SessionToken, true
}

func (a *api) requireIdentity(w http.ResponseWriter, r *http.Request) (*auth.Identity, string, bool) {
	cookie, err := r.Cookie(stationCookie(r))
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return nil, "", false
	}
	identity, err := a.authenticate(r, cookie.Value)
	if err != nil {
		if errors.Is(err, auth.ErrUserBanned) {
			writeError(w, http.StatusForbidden, "forbidden", "access denied")
			return nil, "", false
		}
		if errors.Is(err, auth.ErrUnauthenticated) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
			return nil, "", false
		}
		a.logger.Error("authentication failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "session store unavailable")
		return nil, "", false
	}
	return identity, cookie.Value, true
}

func (a *api) authenticate(r *http.Request, token string) (*auth.Identity, error) {
	identity, err := a.auth.Authenticate(r.Context(), token)
	if err != nil {
		return nil, err
	}
	if principal := musicPrincipal(r); principal != "" {
		if identity.User.Principal != principal {
			return nil, auth.ErrUnauthenticated
		}
	} else if !strings.HasPrefix(identity.User.Principal, "guest:") {
		return nil, auth.ErrUnauthenticated
	}
	return identity, nil
}

func (a *api) checkOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	switch {
	case origin == "":
		writeError(w, http.StatusForbidden, "origin_required", "exact Origin is required")
		return false
	case origin != a.publicOrigin:
		writeError(w, http.StatusForbidden, "origin_mismatch", "Origin does not match this station")
		return false
	default:
		return true
	}
}

func (a *api) checkCSRF(w http.ResponseWriter, r *http.Request, sessionToken string) bool {
	if !a.auth.ValidateCSRF(sessionToken, r.Header.Get(auth.CSRFHeader)) {
		writeError(w, http.StatusForbidden, "csrf_invalid", "CSRF token missing or invalid")
		return false
	}
	return true
}

func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxWriteBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "request body is too large")
			return false
		}
		writeError(w, http.StatusUnprocessableEntity, "invalid_payload", "invalid JSON body")
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusUnprocessableEntity, "invalid_payload", "invalid JSON body")
		return false
	}
	return true
}

func buildState(epoch string, nowMS int64, identity *auth.Identity, snapshot *store.StateSnapshot, catalogStatus catalog.Status) stateResponse {
	state := stateResponse{
		Epoch:        epoch,
		ServerTimeMs: nowMS,
		Clock: clockState{
			Status:     "degraded",
			LiveSample: 0,
		},
		Recent: make([]programSlotState, 0, len(snapshot.Recent)),
		Me: sessionIdentity{
			ID:          identity.User.ID,
			DisplayName: identity.User.DisplayName,
			VoteCap:     voteCap,
			Votes:       snapshot.Votes,
			Likes:       snapshot.Likes,
			Reactions:   snapshot.MyReactions,
		},
		Reactions: map[string]int64{
			"fire":  snapshot.ReactionCounts["fire"],
			"heart": snapshot.ReactionCounts["heart"],
			"dance": snapshot.ReactionCounts["dance"],
			"wow":   snapshot.ReactionCounts["wow"],
		},
		Station: stationInfo{
			Status:      "warming",
			ShowLabel:   "",
			Listeners:   0,
			Codec:       "aac",
			BitrateKbps: 160,
		},
		CSRFToken:   identity.CSRFToken,
		EventCursor: fmt.Sprintf("%s:%d", epoch, snapshot.EventSeq),
		Catalog:     catalogStatus,
	}
	if snapshot.Current != nil {
		slot := buildSlot(*snapshot.Current)
		state.Current = &slot
	}
	if snapshot.Planned != nil {
		slot := buildSlot(*snapshot.Planned)
		state.Next = &slot
	}
	for _, slot := range snapshot.Recent {
		state.Recent = append(state.Recent, buildSlot(slot))
	}
	if snapshot.Round != nil {
		round := &roundState{
			ID:               snapshot.Round.ID,
			CutoffAtMs:       snapshot.Round.CutoffAtMS,
			CutoffSample:     snapshot.Round.CutoffSample,
			Entries:          make([]queueEntry, 0, len(snapshot.Round.Entries)),
			AlgorithmVersion: snapshot.Round.AlgorithmVersion,
		}
		for _, entry := range snapshot.Round.Entries {
			round.Entries = append(round.Entries, queueEntry{
				ID:        entry.ID,
				TrackID:   entry.TrackID,
				Track:     buildTrack(&entry.Track),
				Rank:      entry.Rank,
				Score:     entry.Score,
				Reason:    reasonText(entry.ReasonJSON),
				VoteCount: entry.VoteCount,
				VotedByMe: entry.VotedByMe,
				Locked:    snapshot.Planned != nil && snapshot.Planned.EntryID.Valid && snapshot.Planned.EntryID.String == entry.ID,
				Revision:  entry.Revision,
			})
		}
		state.Round = round
	}
	return state
}

func buildSlot(slot store.SlotSnapshot) programSlotState {
	track := buildSlotTrack(slot)
	out := programSlotState{
		ID:          slot.ID,
		TrackID:     slot.TrackID,
		Track:       track,
		State:       slot.State,
		StartSample: slot.StartSample,
		EndSample:   slot.EndSample,
		StartAtMs:   slot.StartAtMS,
		EndAtMs:     slot.StartAtMS + (slot.EndSample-slot.StartSample)*1000/sampleRate,
		Decision:    reasonText(slot.DecisionJSON),
	}
	if slot.EntryID.Valid {
		entryID := slot.EntryID.String
		out.EntryID = &entryID
	}
	return out
}

func buildSlotTrack(slot store.SlotSnapshot) trackState {
	if slot.Track != nil {
		return buildTrack(slot.Track)
	}
	return trackState{
		ID:         "bed",
		Title:      "Station bed",
		Artist:     "Radio",
		DurationMs: (slot.EndSample - slot.StartSample) * 1000 / sampleRate,
	}
}

func buildTrack(track *store.TrackSnapshot) trackState {
	if track == nil {
		return trackState{}
	}
	artists := parseStringArray(track.ArtistsJSON)
	genres := parseStringArray(track.GenresJSON)
	out := trackState{
		ID:         track.ID,
		Title:      track.Title,
		Artist:     "",
		Artists:    artists,
		DurationMs: track.RuntimeMS,
		Genres:     genres,
	}
	if len(artists) > 0 {
		out.Artist = artists[0]
	}
	if track.AlbumName.Valid {
		album := track.AlbumName.String
		out.Album = &album
	}
	if track.ImageJSON.Valid && track.ImageJSON.String != "" {
		artURL := "/api/v1/radio/tracks/" + url.PathEscape(track.ID) + "/art"
		out.ArtURL = &artURL
	}
	return out
}

func parseStringArray(raw string) []string {
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil
	}
	return values
}

func reasonText(raw string) *string {
	if raw == "" {
		return nil
	}
	var object struct {
		Reason string `json:"reason"`
		Label  string `json:"label"`
	}
	if err := json.Unmarshal([]byte(raw), &object); err == nil {
		for _, value := range []string{object.Reason, object.Label} {
			if value != "" {
				return &value
			}
		}
	}
	var text string
	if err := json.Unmarshal([]byte(raw), &text); err == nil && text != "" {
		return &text
	}
	return nil
}

func stationCookie(r *http.Request) string {
	if musicPrincipal(r) != "" {
		return auth.MusicSessionCookieName
	}
	return auth.SessionCookieName
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     stationCookie(r),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     stationCookie(r),
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(1, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/json; charset=utf-8")
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{Code: code, Message: message}})
}

func (a *api) liveSample() int64 {
	if a.playout == nil {
		return 0
	}
	return a.playout.LiveSample()
}

func (a *api) applyPlayoutState(state *stateResponse) {
	if a.playout == nil {
		return
	}
	status := a.playout.Status()
	state.Clock.LiveSample = a.playout.LiveSample()
	delayMs := int64(a.playout.TargetDelayMS())
	state.Clock.TargetDelayMs = &delayMs
	if status == "on_air" {
		state.Clock.Status = "ok"
	} else {
		state.Clock.Status = "degraded"
	}
	state.Station.Status = status
	state.Station.Listeners = a.playout.Listeners()
}

func (a *api) kickAffinity() {
	if a.affinity != nil {
		a.affinity.Kick()
	}
}
