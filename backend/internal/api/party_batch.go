package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

// Party queue batch edits and atomic room seeding. A batch is one write:
// validated, resolved, and applied under one room lock so it produces one
// revision bump, one event, and one persisted snapshot.

type partyContextField struct {
	present bool
	value   *deviceContext
}

// parsePartyContextField distinguishes an omitted context (keep) from an
// explicit null (clear) and from a sanitized play context.
func parsePartyContextField(raw json.RawMessage) (partyContextField, bool) {
	if len(raw) == 0 {
		return partyContextField{}, true
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return partyContextField{present: true, value: nil}, true
	}
	var in deviceContext
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return partyContextField{}, false
	}
	return partyContextField{present: true, value: sanitizeDeviceContext(&in)}, true
}

func parsePartyTrackIDs(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, false
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, false
	}
	return ids, true
}

func validatePartyTrackList(w http.ResponseWriter, raw json.RawMessage) ([]string, bool) {
	ids, ok := parsePartyTrackIDs(raw)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "trackIds")
		return nil, false
	}
	if len(ids) > maxPartyEntries {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "A party queue holds at most 500 songs.", 0, "trackIds")
		return nil, false
	}
	for _, id := range ids {
		if !catalog.ValidID(id) {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid track.", 0, "trackIds")
			return nil, false
		}
	}
	return ids, true
}

func parsePartyCurrentIndex(raw json.RawMessage) (present, isNull bool, value int64, ok bool) {
	if len(raw) == 0 {
		return false, false, 0, true
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return true, true, 0, true
	}
	var index int64
	if err := json.Unmarshal(trimmed, &index); err != nil {
		return false, false, 0, false
	}
	return true, false, index, true
}

func validatePartyPosition(w http.ResponseWriter, position *int64) (int64, bool) {
	if position == nil {
		return 0, true
	}
	if *position < 0 || *position > maxPlaybackPositionMs {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "positionMs")
		return 0, false
	}
	return *position, true
}

type partyQueueAnchor struct {
	currentIndex *int
	positionMs   int64
	playing      bool
}

// resolvePartyQueueAnchor validates the optional queue seed/replace anchor:
// currentIndex defaults to 0 for a non-empty queue, may be null for a paused
// queue with no current entry, and must be in bounds otherwise. playing:true
// requires a current entry; no current entry requires paused at position 0.
func resolvePartyQueueAnchor(w http.ResponseWriter, trackCount int, currentRaw json.RawMessage,
	position *int64, playing *bool) (partyQueueAnchor, bool) {
	positionMs, ok := validatePartyPosition(w, position)
	if !ok {
		return partyQueueAnchor{}, false
	}
	play := playing != nil && *playing
	present, isNull, value, valid := parsePartyCurrentIndex(currentRaw)
	if !valid {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "currentIndex")
		return partyQueueAnchor{}, false
	}
	var current *int
	switch {
	case present && isNull:
		current = nil
	case !present:
		if trackCount > 0 {
			zero := 0
			current = &zero
		}
	default:
		if value < 0 || value >= int64(trackCount) {
			writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "currentIndex")
			return partyQueueAnchor{}, false
		}
		index := int(value)
		current = &index
	}
	if current == nil {
		if play {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Playback needs a current song.", 0, "playing")
			return partyQueueAnchor{}, false
		}
		if positionMs != 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Playback without a current song must be at 0.", 0, "positionMs")
			return partyQueueAnchor{}, false
		}
	}
	return partyQueueAnchor{currentIndex: current, positionMs: positionMs, playing: play}, true
}

type partyQueueSeed struct {
	trackIDs     []string
	context      *deviceContext
	currentIndex *int
	positionMs   int64
	playing      bool
}

func parsePartyQueueSeed(w http.ResponseWriter, raw json.RawMessage) (*partyQueueSeed, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true
	}
	var body struct {
		TrackIDs     json.RawMessage `json:"trackIds"`
		CurrentIndex json.RawMessage `json:"currentIndex"`
		PositionMs   *int64          `json:"positionMs"`
		Playing      *bool           `json:"playing"`
		Context      json.RawMessage `json:"context"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "queue")
		return nil, false
	}
	ids, ok := validatePartyTrackList(w, body.TrackIDs)
	if !ok {
		return nil, false
	}
	anchor, ok := resolvePartyQueueAnchor(w, len(ids), body.CurrentIndex, body.PositionMs, body.Playing)
	if !ok {
		return nil, false
	}
	contextField, ok := parsePartyContextField(body.Context)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the play context.", 0, "context")
		return nil, false
	}
	return &partyQueueSeed{
		trackIDs: ids, context: contextField.value,
		currentIndex: anchor.currentIndex, positionMs: anchor.positionMs, playing: anchor.playing,
	}, true
}

func parsePartyCreateSource(w http.ResponseWriter, raw json.RawMessage) (partySource, bool) {
	if len(raw) == 0 {
		return partySourceQueue, true
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil || (name != "queue" && name != "radio") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose Queue or Live Radio.", 0, "source")
		return partySourceQueue, false
	}
	if name == "radio" {
		return partySourceRadio, true
	}
	return partySourceQueue, true
}

func newPartyQueueEntry(trackID, addedBy, addedByName string, dto *trackDTO) partyEntry {
	entry := partyEntry{
		id: "entry_" + randomToken(16), trackID: trackID,
		addedBy: addedBy, addedByName: addedByName,
	}
	title, artist, durationMs := guestEntryStrings(dto)
	entry.title, entry.artist, entry.durationMs = title, artist, durationMs
	return entry
}

// partyQueueBatch is POST /party/rooms/{roomId}/queue/batch. It replaces,
// appends, or inserts next a list of visible tracks atomically.
func (s *Server) partyQueueBatch(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		Revision     *uint64         `json:"revision"`
		Mode         *string         `json:"mode"`
		TrackIDs     json.RawMessage `json:"trackIds"`
		CurrentIndex json.RawMessage `json:"currentIndex"`
		PositionMs   *int64          `json:"positionMs"`
		Playing      *bool           `json:"playing"`
		Context      json.RawMessage `json:"context"`
		AudioFormats []string        `json:"audioFormats"`
		Source       json.RawMessage `json:"source"`
	}
	if !readPartyJSON(w, r, &body) {
		return
	}
	if body.Revision == nil || body.Mode == nil {
		partyError(w, http.StatusBadRequest)
		return
	}
	mode := *body.Mode
	if mode != "replace" && mode != "append" && mode != "next" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose a queue change.", 0, "mode")
		return
	}
	ids, ok := validatePartyTrackList(w, body.TrackIDs)
	if !ok {
		return
	}
	if mode != "replace" && len(ids) == 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose songs to add.", 0, "trackIds")
		return
	}
	wantsQueueSource := false
	if len(body.Source) != 0 {
		var name string
		if err := json.Unmarshal(body.Source, &name); err != nil || name != "queue" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose Queue.", 0, "source")
			return
		}
		wantsQueueSource = true
	}
	contextField, ok := parsePartyContextField(body.Context)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the play context.", 0, "context")
		return
	}
	var anchor partyQueueAnchor
	if mode == "replace" {
		anchor, ok = resolvePartyQueueAnchor(w, len(ids), body.CurrentIndex, body.PositionMs, body.Playing)
		if !ok {
			return
		}
	} else {
		if _, ok = validatePartyPosition(w, body.PositionMs); !ok {
			return
		}
		if _, _, _, valid := parsePartyCurrentIndex(body.CurrentIndex); !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_range", "Invalid playback anchor.", 0, "currentIndex")
			return
		}
	}

	roomID, sessionID := r.PathValue("roomID"), auth.Session.ID
	view, status := s.partyRead(roomID, sessionID, false, body.Revision)
	if status != http.StatusOK {
		partyError(w, status)
		return
	}
	isHost := view.callerIsHost()
	if view.source != partySourceQueue {
		if !(isHost && mode == "replace" && wantsQueueSource) {
			partyError(w, http.StatusConflict)
			return
		}
	} else if wantsQueueSource && !isHost {
		partyError(w, http.StatusForbidden)
		return
	}
	if !isHost {
		if mode == "replace" {
			if !view.settings.MembersCanAdd || !view.settings.MembersCanControl {
				writeAPIError(w, http.StatusForbidden, "forbidden", "The host has turned off changes to the queue.", 0, "")
				return
			}
		} else if !view.settings.MembersCanAdd {
			writeAPIError(w, http.StatusForbidden, "forbidden", "The host has turned off member queue changes.", 0, "")
			return
		}
	}
	if mode != "replace" && len(view.entries)+len(ids) > maxPartyEntries {
		partyError(w, http.StatusConflict)
		return
	}
	entriesForResolve := make([]partyEntry, 0, len(view.entries)+len(ids))
	entriesForResolve = append(entriesForResolve, view.entries...)
	for _, id := range ids {
		entriesForResolve = append(entriesForResolve, partyEntry{trackID: id})
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	if !s.authorizeParty(w, ctx, auth) {
		return
	}
	tracks, err := s.partyVisibleTracks(ctx, auth, entriesForResolve)
	if err != nil {
		s.handlePartyTracksError(w, auth, err)
		return
	}
	for _, id := range ids {
		if tracks[id].dto == nil {
			partyError(w, http.StatusNotFound)
			return
		}
	}
	if mode == "replace" && anchor.currentIndex != nil {
		selected := tracks[ids[*anchor.currentIndex]]
		if !s.partyPlayable(w, ctx, auth, selected, newPlaybackFormats(body.AudioFormats)) {
			return
		}
	}
	s.commitPartyEdit(w, ctx, auth, roomID, false, body.Revision, tracks, func(room *partyRoom) int {
		member := room.memberBySession(sessionID)
		if member == nil {
			return http.StatusNotFound
		}
		host := member.id == room.host
		if room.source != partySourceQueue {
			if !(host && mode == "replace" && wantsQueueSource) {
				return http.StatusConflict
			}
		} else if wantsQueueSource && !host {
			return http.StatusForbidden
		}
		if !host {
			if mode == "replace" {
				if !room.settings.MembersCanAdd || !room.settings.MembersCanControl {
					return http.StatusForbidden
				}
			} else if !room.settings.MembersCanAdd {
				return http.StatusForbidden
			}
		}
		if mode != "replace" && len(room.entries)+len(ids) > maxPartyEntries {
			return http.StatusConflict
		}
		now := s.now().UTC()
		if wantsQueueSource && host && room.source == partySourceRadio {
			room.setPartySourceLocked(partySourceQueue, now)
		}
		if mode == "replace" {
			entries := make([]partyEntry, 0, len(ids))
			for _, id := range ids {
				entries = append(entries, newPartyQueueEntry(id, member.id, member.name, tracks[id].dto))
			}
			room.entries = entries
			room.cancelAudio("")
			room.forgetNegotiations("")
			if len(entries) == 0 || !contextField.present {
				room.context = nil
			} else {
				room.context = clonePartyContext(contextField.value)
			}
			if anchor.currentIndex != nil {
				selected := entries[*anchor.currentIndex]
				track := tracks[ids[*anchor.currentIndex]]
				position := min(anchor.positionMs, track.durationMs)
				entryID := selected.id
				room.playback = partyPlayback{
					EntryID: &entryID, Playing: anchor.playing,
					PositionMs: position, AnchoredAt: now,
				}
			} else {
				room.playback = partyPlayback{AnchoredAt: now}
			}
			return http.StatusOK
		}
		entries := make([]partyEntry, 0, len(ids))
		for _, id := range ids {
			entries = append(entries, newPartyQueueEntry(id, member.id, member.name, tracks[id].dto))
		}
		if mode == "append" {
			room.entries = append(room.entries, entries...)
		} else {
			at := 0
			if room.playback.EntryID != nil {
				if index := slices.IndexFunc(room.entries, func(entry partyEntry) bool {
					return entry.id == *room.playback.EntryID
				}); index >= 0 {
					at = index + 1
				}
			}
			room.entries = slices.Insert(room.entries, at, entries...)
		}
		if contextField.present {
			room.context = clonePartyContext(contextField.value)
		}
		return http.StatusOK
	})
}
