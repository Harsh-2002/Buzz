package radio

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/auth"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type voteResponse struct {
	EntryID   string `json:"entryId"`
	Active    bool   `json:"active"`
	VoteCount int64  `json:"voteCount"`
	Revision  int64  `json:"revision"`
	VotesUsed int64  `json:"votesUsed"`
}

type likeResponse struct {
	TrackID string `json:"trackId"`
	Liked   bool   `json:"liked"`
}

type reactionRequest struct {
	Kind      string `json:"kind"`
	CueSample int64  `json:"cueSample"`
}

type reactionResponse struct {
	SlotID string           `json:"slotId"`
	Counts map[string]int64 `json:"counts"`
	Mine   []string         `json:"mine"`
}

type feedbackRequest struct {
	Handle     string `json:"handle"`
	Sequence   int64  `json:"sequence"`
	PositionMS int64  `json:"positionMs"`
	Completed  bool   `json:"completed,omitempty"`
	Skip       bool   `json:"skip,omitempty"`
}

func (a *api) vote(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok {
		return
	}
	nowMS := time.Now().UTC().UnixMilli()
	if identity.User.Muted(nowMS) {
		writeError(w, http.StatusForbidden, "muted", "voting is disabled for this account")
		return
	}
	add := r.Method == http.MethodPut
	result, err := a.store.ApplyVote(r.Context(), store.VoteParams{
		EntryID: r.PathValue("entryID"),
		UserID:  identity.User.ID,
		Epoch:   a.epoch,
		Add:     add,
		NowMS:   nowMS,
	})
	if err != nil {
		a.writeCrowdError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, voteResponse{
		EntryID:   result.EntryID,
		Active:    result.Active,
		VoteCount: result.VoteCount,
		Revision:  result.Revision,
		VotesUsed: result.VotesUsed,
	})
}

func (a *api) like(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok {
		return
	}
	nowMS := time.Now().UTC().UnixMilli()
	if identity.User.Muted(nowMS) {
		writeError(w, http.StatusForbidden, "muted", "likes are disabled for this account")
		return
	}
	liked := r.Method == http.MethodPut
	result, err := a.store.SetLike(r.Context(), r.PathValue("trackID"), identity.User.ID, liked, nowMS)
	if err != nil {
		a.writeCrowdError(w, err)
		return
	}
	a.kickAffinity()
	writeJSON(w, http.StatusOK, likeResponse{TrackID: result.TrackID, Liked: result.Liked})
}

func (a *api) react(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok {
		return
	}
	if !requireJSON(w, r) {
		return
	}
	var request reactionRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	if !validReaction(request.Kind) || request.CueSample < 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_payload", "invalid reaction")
		return
	}
	nowMS := time.Now().UTC().UnixMilli()
	if identity.User.Muted(nowMS) {
		writeError(w, http.StatusForbidden, "muted", "reactions are disabled for this account")
		return
	}
	result, err := a.store.AddReaction(r.Context(), store.ReactionParams{
		SlotID:    r.PathValue("slotID"),
		UserID:    identity.User.ID,
		Epoch:     a.epoch,
		Kind:      request.Kind,
		CueSample: request.CueSample,
		NowMS:     nowMS,
	})
	if err != nil {
		a.writeCrowdError(w, err)
		return
	}
	counts := map[string]int64{"fire": 0, "heart": 0, "dance": 0, "wow": 0}
	for kind, count := range result.Counts {
		counts[kind] = count
	}
	mine := result.Mine
	if mine == nil {
		mine = []string{}
	}
	a.kickAffinity()
	writeJSON(w, http.StatusOK, reactionResponse{
		SlotID: result.SlotID,
		Counts: counts,
		Mine:   mine,
	})
}

func (a *api) feedback(w http.ResponseWriter, r *http.Request) {
	identity, _, ok := a.requireMutation(w, r)
	if !ok {
		return
	}
	if !requireJSON(w, r) {
		return
	}
	var request feedbackRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	if !validFeedback(request) {
		writeError(w, http.StatusUnprocessableEntity, "invalid_payload", "invalid feedback")
		return
	}
	nowMS := time.Now().UTC().UnixMilli()
	if identity.User.Muted(nowMS) {
		writeError(w, http.StatusForbidden, "muted", "feedback is disabled for this account")
		return
	}
	if err := a.store.RecordFeedback(r.Context(), store.FeedbackParams{
		SlotID:     r.PathValue("slotID"),
		UserID:     identity.User.ID,
		Epoch:      a.epoch,
		Handle:     strings.TrimSpace(request.Handle),
		Sequence:   request.Sequence,
		PositionMS: request.PositionMS,
		Completed:  request.Completed,
		Skipped:    request.Skip,
		NowMS:      nowMS,
	}); err != nil {
		if errors.Is(err, store.ErrFeedbackHandle) && !request.Skip {
			// One reporter per listener and slot. A second playback can keep
			// streaming without replacing or double-counting the first.
			w.Header().Set("Cache-Control", "private, no-store")
			writeJSON(w, http.StatusOK, map[string]bool{"alreadyTracked": true})
			return
		}
		a.writeCrowdError(w, err)
		return
	}
	a.kickAffinity()
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) requireMutation(w http.ResponseWriter, r *http.Request) (*auth.Identity, string, bool) {
	identity, token, ok := a.requireIdentity(w, r)
	if !ok {
		return nil, "", false
	}
	if !a.checkOrigin(w, r) {
		return nil, "", false
	}
	if !a.checkCSRF(w, r, token) {
		return nil, "", false
	}
	network, ok := a.clientNetwork(r)
	if !ok {
		writeError(w, http.StatusForbidden, "client_address", "client address could not be verified")
		return nil, "", false
	}
	if retry := a.admission.action(time.Now(), identity.User.ID, network); retry > 0 {
		rejectCapacity(w, "action_capacity", "too many requests; try again shortly", retry)
		return nil, "", false
	}
	return identity, token, true
}

func (a *api) writeCrowdError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrRoundClosed):
		writeError(w, http.StatusConflict, "round_closed", "voting is closed for this round")
	case errors.Is(err, store.ErrStaleEntry):
		writeError(w, http.StatusConflict, "stale_queue", "queue entry is no longer available")
	case errors.Is(err, store.ErrVoteCap):
		writeError(w, http.StatusConflict, "vote_cap", "vote cap reached")
	case errors.Is(err, store.ErrVoteExpired):
		writeError(w, http.StatusConflict, "vote_expired", "vote has expired")
	case errors.Is(err, store.ErrUnknownTrack):
		writeError(w, http.StatusNotFound, "unknown_track", "track is not available")
	case errors.Is(err, store.ErrReactionHidden):
		writeError(w, http.StatusConflict, "reaction_hidden", "reaction is hidden")
	case errors.Is(err, store.ErrSlotUnavailable):
		writeError(w, http.StatusConflict, "slot_unavailable", "slot is not available")
	case errors.Is(err, store.ErrFeedbackStale):
		writeError(w, http.StatusConflict, "stale_feedback", "feedback is stale")
	case errors.Is(err, store.ErrFeedbackHandle):
		writeError(w, http.StatusConflict, "handle_mismatch", "feedback handle does not match")
	case errors.Is(err, store.ErrFeedbackInvalid):
		writeError(w, http.StatusUnprocessableEntity, "invalid_feedback", "feedback is invalid")
	default:
		a.logger.Error("crowd action failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "store unavailable")
	}
}

func validReaction(kind string) bool {
	switch kind {
	case "fire", "heart", "dance", "wow":
		return true
	default:
		return false
	}
}

func validFeedback(request feedbackRequest) bool {
	if request.Sequence < 0 || request.PositionMS < 0 {
		return false
	}
	handle := strings.TrimSpace(request.Handle)
	if handle == "" || len(handle) > 128 {
		return false
	}
	for _, r := range handle {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
