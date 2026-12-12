package api

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// ---- command envelopes, settlement, sweeping ----

type deviceCommandEnvelope struct {
	CommandID        string         `json:"commandId"`
	Kind             string         `json:"kind"`
	TargetDeviceID   string         `json:"targetDeviceId"`
	Epoch            int64          `json:"epoch"`
	IssuedByDeviceID *string        `json:"issuedByDeviceId"`
	BaseEpoch        int64          `json:"baseEpoch"`
	BaseRevision     int64          `json:"baseRevision"`
	ExpiresAt        time.Time      `json:"expiresAt"`
	Payload          map[string]any `json:"payload"`
}

type deviceCommandResultDTO struct {
	CommandID      string  `json:"commandId"`
	Kind           string  `json:"kind"`
	TargetDeviceID string  `json:"targetDeviceId"`
	Status         string  `json:"status"`
	Revision       int64   `json:"revision"`
	Epoch          int64   `json:"epoch"`
	Reason         *string `json:"reason"`
}

func issuerPtr(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

func (s *Server) dispatchCommandLocked(acct *deviceAccount, cmd *deviceCommand, payload map[string]any) {
	s.enqueueDeviceClientLocked(acct, deviceCommandFrame(cmd, payload), cmd.TargetDeviceID, cmd.TargetClientID)
}

func deviceCommandFrame(cmd *deviceCommand, payload map[string]any) string {
	env := deviceCommandEnvelope{
		CommandID: cmd.CommandID, Kind: cmd.Kind, TargetDeviceID: cmd.TargetDeviceID,
		Epoch: cmd.Epoch, IssuedByDeviceID: issuerPtr(cmd.IssuedBy),
		BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision, ExpiresAt: cmd.ExpiresAt, Payload: payload,
	}
	if payload == nil {
		env.Payload = map[string]any{}
	}
	data, _ := json.Marshal(env)
	return "event: command\ndata: " + string(data) + "\n\n"
}

// dispatchFenceLocked silences a fenced player. Fences are server-generated
// (never client-dispatchable) and carry recordHistory:false: the fenced
// device stops with the no-history stop, so a transfer counts one listen.
func (s *Server) dispatchFenceLocked(acct *deviceAccount, targetDeviceID string, newEpoch int64, reason, newDeviceID string) {
	s.dispatchClientFenceLocked(acct, targetDeviceID, "", newEpoch, reason, newDeviceID)
}

func (s *Server) dispatchClientFenceLocked(acct *deviceAccount, targetDeviceID, targetClientID string, newEpoch int64, reason, newDeviceID string) {
	cmd := &deviceCommand{
		CommandID: "cmd_" + randomToken(12), Kind: "fence", TargetDeviceID: targetDeviceID, TargetClientID: targetClientID,
		Epoch: newEpoch, BaseEpoch: acct.playback.Epoch, BaseRevision: acct.playback.Revision,
		ExpiresAt: s.now().UTC().Add(deviceAckTimeout),
	}
	s.dispatchCommandLocked(acct, cmd, map[string]any{
		"reason": reason, "newEpoch": newEpoch, "newDeviceId": newDeviceID, "recordHistory": false,
	})
	s.logConnect("fence", targetDeviceID, newEpoch, acct.playback.Revision, reason)
}

// settleCommandLocked removes a pending command, persists its outcome and
// broadcasts command_result. Settling is idempotent: an unknown or already
// settled command is a no-op returning false.
func (s *Server) settleCommandLocked(ctx context.Context, acct *deviceAccount, commandID, status, reason string, appliedRevision int64, now time.Time) bool {
	cmd, pending := acct.pending[commandID]
	if !pending {
		return false
	}
	delete(acct.pending, commandID)
	if cmd.Kind == "transfer" && acct.transfer != nil && acct.transfer.CommandID == commandID && status != "applied" {
		tr := acct.transfer
		acct.transfer = nil
		if tr.Station != nil {
			abort := &deviceCommand{
				CommandID: "cmd_" + randomToken(12), Kind: "transfer_abort",
				TargetDeviceID: tr.TargetDeviceID, TargetClientID: tr.TargetClientID,
				Epoch: tr.PendingEpoch, BaseEpoch: acct.playback.Epoch, BaseRevision: acct.playback.Revision,
				ExpiresAt: now.Add(deviceAckTimeout),
			}
			s.dispatchCommandLocked(acct, abort, map[string]any{
				"commandId": tr.CommandID, "pendingEpoch": tr.PendingEpoch, "reason": reason,
			})
		}
	}
	rev := appliedRevision
	if rev == 0 {
		rev = acct.playback.Revision
	}
	_ = s.store.UpdateCommandStatus(ctx, acct.serverID, acct.userID, commandID, status, reason, rev, now)
	var reasonPtr *string
	if reason != "" {
		reasonPtr = &reason
	}
	data, _ := json.Marshal(deviceCommandResultDTO{
		CommandID: commandID, Kind: cmd.Kind, TargetDeviceID: cmd.TargetDeviceID,
		Status: status, Revision: rev, Epoch: acct.playback.Epoch, Reason: reasonPtr,
	})
	s.enqueueLocked(acct, "event: command_result\ndata: "+string(data)+"\n\n", "")
	s.logConnect("command", cmd.TargetDeviceID, acct.playback.Epoch, rev, status)
	return true
}

// sweepLocked expires pending commands/transfers whose deadlines passed and
// refreshes derived presence. It runs at the top of every Devices operation
// and on the janitor tick, so expiry is lazy under an injected clock and
// prompt under the real one.
func (s *Server) sweepLocked(ctx context.Context, acct *deviceAccount, now time.Time) {
	s.reconcileStationDevicesLocked(ctx, acct, now)
	for id, cmd := range acct.pending {
		if acct.transfer != nil && acct.transfer.CommandID == id {
			tr := acct.transfer
			switch {
			case tr.Blocked && !now.Before(tr.ExpiresAt):
				s.settleCommandLocked(ctx, acct, id, "expired", "transfer_timeout", 0, now)
			case !tr.Blocked && !now.Before(tr.ProofDeadline):
				s.settleCommandLocked(ctx, acct, id, "expired", "proof_timeout", 0, now)
			}
			continue
		}
		if now.After(cmd.AckDeadline) {
			s.settleCommandLocked(ctx, acct, id, "expired", "ack_timeout", 0, now)
		}
	}
	s.refreshPresenceLocked(acct, now)
	if acct.lastPrune.IsZero() || now.Sub(acct.lastPrune) > time.Minute {
		acct.lastPrune = now
		_ = s.store.PruneCommands(ctx, acct.serverID, acct.userID, now.Add(-deviceLogMaxAge), deviceLogKeep)
	}
}

func (s *Server) startDeviceJanitor() {
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			now := s.now().UTC()
			s.devices.mu.Lock()
			for _, acct := range s.devices.accounts {
				s.sweepLocked(context.Background(), acct, now)
			}
			s.devices.mu.Unlock()
		}
	}()
}

// loggedCommandLocked returns the persisted outcome for a commandId, if any.
func (s *Server) loggedCommandLocked(ctx context.Context, acct *deviceAccount, commandID string) (*store.CommandLog, bool) {
	row, err := s.store.GetCommand(ctx, acct.serverID, acct.userID, commandID)
	if err != nil || row == nil {
		return nil, false
	}
	return row, true
}

func (s *Server) recordCommandLocked(ctx context.Context, acct *deviceAccount, cmd *deviceCommand, now time.Time) {
	_ = s.store.RecordCommand(ctx, store.CommandLog{
		ServerID: acct.serverID, UserID: acct.userID, CommandID: cmd.CommandID,
		TargetDeviceID: cmd.TargetDeviceID, Kind: cmd.Kind, Status: "pending",
		BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision,
		CreatedAt: now, ExpiresAt: cmd.ExpiresAt,
	})
}

// recordRejectedLocked logs an immediate dispatch rejection so a replay
// returns the same outcome without re-dispatching.
func (s *Server) recordRejectedLocked(ctx context.Context, acct *deviceAccount, commandID, kind,
	targetDeviceID, reason string, baseEpoch, baseRevision int64, now time.Time) {
	_ = s.store.RecordCommand(ctx, store.CommandLog{
		ServerID: acct.serverID, UserID: acct.userID, CommandID: commandID,
		TargetDeviceID: targetDeviceID, Kind: kind, Status: "rejected", Reason: reason,
		BaseEpoch: baseEpoch, BaseRevision: baseRevision, AppliedRevision: acct.playback.Revision,
		CreatedAt: now, ExpiresAt: now, SettledAt: now,
	})
}

type deviceCommandPollDTO struct {
	CommandID      string     `json:"commandId"`
	Kind           string     `json:"kind"`
	TargetDeviceID string     `json:"targetDeviceId"`
	Status         string     `json:"status"`
	Epoch          int64      `json:"epoch"`
	Revision       int64      `json:"revision"`
	BaseEpoch      int64      `json:"baseEpoch"`
	BaseRevision   int64      `json:"baseRevision"`
	PendingEpoch   *int64     `json:"pendingEpoch"`
	ExpiresAt      time.Time  `json:"expiresAt"`
	SettledAt      *time.Time `json:"settledAt"`
	Reason         *string    `json:"reason"`
}

func (s *Server) commandPollLocked(ctx context.Context, acct *deviceAccount, commandID string, now time.Time) (*deviceCommandPollDTO, bool) {
	if cmd, pending := acct.pending[commandID]; pending {
		rev := acct.playback.Revision
		if cmd.AppliedRevision > 0 {
			rev = cmd.AppliedRevision
		}
		dto := &deviceCommandPollDTO{
			CommandID: commandID, Kind: cmd.Kind, TargetDeviceID: cmd.TargetDeviceID, Status: "pending",
			Epoch: acct.playback.Epoch, Revision: rev, BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision,
			ExpiresAt: cmd.ExpiresAt,
		}
		if acct.transfer != nil && acct.transfer.CommandID == commandID {
			pe := acct.transfer.PendingEpoch
			dto.PendingEpoch = &pe
			if acct.transfer.Blocked {
				dto.Status = "blocked"
			}
		}
		return dto, true
	}
	row, found := s.loggedCommandLocked(ctx, acct, commandID)
	if !found {
		return nil, false
	}
	dto := &deviceCommandPollDTO{
		CommandID: row.CommandID, Kind: row.Kind, TargetDeviceID: row.TargetDeviceID, Status: row.Status,
		Epoch: acct.playback.Epoch, Revision: row.AppliedRevision,
		BaseEpoch: row.BaseEpoch, BaseRevision: row.BaseRevision, ExpiresAt: row.ExpiresAt,
	}
	if !row.SettledAt.IsZero() && row.SettledAt.UnixMilli() > 0 {
		at := row.SettledAt
		dto.SettledAt = &at
	}
	if row.Reason != "" {
		reason := row.Reason
		dto.Reason = &reason
	}
	return dto, true
}

// writeSettledPollLocked answers a settlement with the persisted poll DTO so
// the response carries the same settledAt/reason the poll route reports (the
// fixture does the same). The fallback is used only if the log row is missing.
func (s *Server) writeSettledPollLocked(w http.ResponseWriter, r *http.Request, acct *deviceAccount,
	commandID string, now time.Time, status int, fallback deviceCommandPollDTO) {
	if dto, found := s.commandPollLocked(r.Context(), acct, commandID, now); found {
		writeJSON(w, status, dto)
		return
	}
	writeJSON(w, status, fallback)
}

// ---- shared transfer commit ----

// commitTransferLocked promotes a proven transfer: the target becomes the
// active player under the pending epoch, the history segment is kept, and
// the old player is fenced. Caller holds the lock and has verified proof.
func (s *Server) commitTransferLocked(ctx context.Context, acct *deviceAccount, now time.Time, clientID string) bool {
	tr := acct.transfer
	if tr == nil {
		return false
	}
	// The pending epoch is only valid immediately after the epoch it was
	// minted from. A claim (or forget) since then moved the epoch on, and a
	// late proof must never regress it: abort instead, old player keeps its
	// (new) epoch.
	if acct.playback.Epoch != tr.PendingEpoch-1 {
		s.settleCommandLocked(ctx, acct, tr.CommandID, "failed", "stale_epoch", acct.playback.Revision, now)
		return false
	}
	projected := acct.projectedPosition(now)
	oldDevice, oldClientID := acct.playback.ActiveDevice, acct.playback.ActiveClient
	acct.playback.Epoch = tr.PendingEpoch
	acct.playback.Revision++
	acct.playback.ActiveDevice = tr.TargetDeviceID
	acct.playback.ActiveClient = clientID
	if c, ok := acct.clients[clientID]; ok {
		c.ClaimedEpoch = tr.PendingEpoch
		c.LastBeat = now
	}
	if tr.Station != nil {
		acct.station = tr.Station
	} else {
		acct.playback.Playing = tr.Play
		acct.playback.PositionMs = projected
		acct.playback.AnchoredAt = now
		acct.playback.Ended = false
	}
	acct.transfer = nil
	s.persistLocked(ctx, acct, now)
	s.settleCommandLocked(ctx, acct, tr.CommandID, "applied", "", acct.playback.Revision, now)
	if oldClientID != "" && oldClientID != clientID {
		if tr.Station != nil {
			s.dispatchClientFenceLocked(acct, oldDevice, oldClientID, acct.playback.Epoch, "transfer", tr.TargetDeviceID)
		} else {
			s.dispatchFenceLocked(acct, oldDevice, acct.playback.Epoch, "transfer", tr.TargetDeviceID)
		}
	}
	s.broadcastRevisionLocked(acct)
	s.logConnect("transfer", tr.TargetDeviceID, acct.playback.Epoch, acct.playback.Revision, "applied")
	return true
}

// extendTransferProofLocked pushes a pending transfer's proof deadline out
// by one proof window (capped at the 30 s transfer window) when the target
// shows liveness — a heartbeat or a non-audible state report naming the
// transfer — while it is still loading. A slow upstream (negotiation plus
// Jellyfin cold start) therefore does not expire a healthy target at the
// fixed 10 s deadline, while a dead target still fails on schedule.
func (s *Server) extendTransferProofLocked(acct *deviceAccount, now time.Time) {
	tr := acct.transfer
	if tr == nil || tr.Blocked {
		return
	}
	ext := now.Add(deviceProofTimeout)
	if ext.After(tr.ExpiresAt) {
		ext = tr.ExpiresAt
	}
	if ext.After(tr.ProofDeadline) {
		tr.ProofDeadline = ext
		if cmd, ok := acct.pending[tr.CommandID]; ok {
			cmd.AckDeadline = ext
		}
	}
}

// ---- state reports ----

type deviceStateBody struct {
	ClientID          string               `json:"clientId"`
	DeviceID          string               `json:"deviceId"`
	Epoch             *int64               `json:"epoch"`
	Origin            string               `json:"origin"`
	AppliedCommandID  string               `json:"appliedCommandId"`
	RevisionApplied   *int64               `json:"revisionApplied"`
	Audible           *bool                `json:"audible"`
	Blocked           *bool                `json:"blocked"`
	NewHistorySegment *bool                `json:"newHistorySegment"`
	EntryID           *string              `json:"entryId"`
	Playing           *bool                `json:"playing"`
	PositionMs        *int64               `json:"positionMs"`
	Shuffle           *bool                `json:"shuffle"`
	Repeat            *string              `json:"repeat"`
	Autoplay          *bool                `json:"autoplayContinuation"`
	Ended             *bool                `json:"ended"`
	Context           *deviceContext       `json:"context"`
	Queue             []deviceQueueEntryIn `json:"queue"`
	Correction        *bool                `json:"correction"`
	Station           *deviceStationIn     `json:"station"`
}

type deviceStateResponse struct {
	Revision         int64     `json:"revision"`
	Epoch            int64     `json:"epoch"`
	ServerTime       time.Time `json:"serverTime"`
	HistorySegmentID *string   `json:"historySegmentId"`
}

func deviceSegmentPtr(acct *deviceAccount) *string {
	if acct.playback.HistorySegID == "" {
		return nil
	}
	seg := acct.playback.HistorySegID
	return &seg
}

func (s *Server) deviceState(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceStateBody
	if !readJSON(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.ClientID) == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "clientId")
		return
	}
	if body.PositionMs != nil && *body.PositionMs < 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Check the request.", 0, "positionMs")
		return
	}
	if body.Repeat != nil && *body.Repeat != "off" && *body.Repeat != "all" && *body.Repeat != "one" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "repeat")
		return
	}
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID

	// Seed a server queue from a mirror report only while it is empty.
	var seeded []deviceQueueEntry
	if body.Queue != nil && body.Station == nil {
		s.devices.mu.Lock()
		peek := s.hubAccountLocked(r.Context(), serverID, userID)
		empty := len(peek.queue) == 0
		s.devices.mu.Unlock()
		if empty {
			if sanitized, valid := sanitizeQueueIn(body.Queue, 0); valid {
				if resolved, visible := s.resolveQueueVisibility(w, r, auth, sanitized, false); visible {
					seeded = resolved
				}
			}
		}
	}

	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	client, found := acct.clients[body.ClientID]
	if !found || (client.SupportsStation && client.SessionID != auth.Session.ID) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	if body.DeviceID != "" && body.DeviceID != client.DeviceID {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	client.LastBeat = now
	client.SessionID = auth.Session.ID
	if body.Station != nil {
		s.stationStateLocked(w, r, acct, client, &body, now)
		return
	}
	if acct.station != nil {
		writeAPIError(w, http.StatusConflict, "station_selected", "Live Radio is selected.", 0, "")
		return
	}
	if body.Audible != nil {
		client.AudiblePlaying = *body.Audible && acct.playback.Playing
	}

	// Transfer proof path: the target reports under the pending epoch.
	if acct.transfer != nil && client.DeviceID == acct.transfer.TargetDeviceID &&
		(body.AppliedCommandID == acct.transfer.CommandID ||
			(body.Epoch != nil && *body.Epoch == acct.transfer.PendingEpoch)) {
		if body.Epoch != nil && *body.Epoch != acct.transfer.PendingEpoch {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
			return
		}
		if body.Blocked != nil && *body.Blocked {
			acct.transfer.Blocked = true
			_ = s.store.UpdateCommandStatus(r.Context(), acct.serverID, acct.userID,
				acct.transfer.CommandID, "blocked", "needs_gesture", acct.playback.Revision, time.Time{})
			var blockedReason *string
			reason := "needs_gesture"
			blockedReason = &reason
			data, _ := json.Marshal(deviceCommandResultDTO{
				CommandID: acct.transfer.CommandID, Kind: "transfer", TargetDeviceID: acct.transfer.TargetDeviceID,
				Status: "blocked", Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, Reason: blockedReason,
			})
			s.enqueueLocked(acct, "event: command_result\ndata: "+string(data)+"\n\n", "")
			s.logConnect("transfer", acct.transfer.TargetDeviceID, acct.playback.Epoch, acct.playback.Revision, "blocked")
			writeJSON(w, http.StatusOK, deviceStateResponse{
				Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, ServerTime: now,
				HistorySegmentID: deviceSegmentPtr(acct),
			})
			return
		}
		// Playing transfers need audible proof; a paused transfer only needs
		// the loaded report. An unproven report settles nothing — but it is
		// liveness from a target still loading, so the proof deadline extends.
		if acct.transfer.Play && !(body.Audible != nil && *body.Audible) {
			s.extendTransferProofLocked(acct, now)
			writeJSON(w, http.StatusOK, deviceStateResponse{
				Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, ServerTime: now,
				HistorySegmentID: deviceSegmentPtr(acct),
			})
			return
		}
		targetClient := client.ID
		if !s.commitTransferLocked(r.Context(), acct, now, targetClient) {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
			return
		}
		// Apply any reported fields over the committed anchor.
		s.applyStateFieldsLocked(acct, &body, seeded, now, true)
		writeJSON(w, http.StatusOK, deviceStateResponse{
			Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, ServerTime: now,
			HistorySegmentID: deviceSegmentPtr(acct),
		})
		return
	}

	// Normal path: only the active client under the current epoch may report.
	if acct.playback.ActiveClient == "" || client.ID != acct.playback.ActiveClient {
		writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
		return
	}
	if body.Epoch == nil || *body.Epoch != acct.playback.Epoch {
		writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
		return
	}
	prevPlaying := acct.playback.Playing
	prevEntry := acct.playback.CurrentEntry
	changedEntry := s.applyStateFieldsLocked(acct, &body, seeded, now, false)
	if changedEntry && body.EntryID != nil && *body.EntryID != "" && deviceEntryIndex(acct.queue, *body.EntryID) < 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "entryId")
		return
	}
	correction := body.Correction != nil && *body.Correction && !changedEntry &&
		(body.Playing == nil || *body.Playing == prevPlaying)
	_ = prevEntry
	if correction {
		s.persistLocked(r.Context(), acct, now)
		posData, _ := json.Marshal(map[string]any{
			"positionMs": acct.playback.PositionMs, "anchoredAt": acct.playback.AnchoredAt,
			"serverTime": now, "epoch": acct.playback.Epoch, "revision": acct.playback.Revision,
		})
		s.enqueueLocked(acct, "event: position\ndata: "+string(posData)+"\n\n", "")
	} else {
		acct.playback.Revision++
		s.persistLocked(r.Context(), acct, now)
		s.broadcastRevisionLocked(acct)
	}
	// Settlement: named command, or any server-applied command whose revision
	// the player has now applied.
	if body.AppliedCommandID != "" {
		if cmd, pending := acct.pending[body.AppliedCommandID]; pending && cmd.TargetDeviceID == client.DeviceID {
			staleAck := cmd.AppliedRevision > 0 && body.RevisionApplied != nil && *body.RevisionApplied < cmd.AppliedRevision
			if !staleAck {
				status := "applied"
				reason := ""
				if body.Blocked != nil && *body.Blocked {
					status, reason = "blocked", "needs_gesture"
				}
				s.settleCommandLocked(r.Context(), acct, body.AppliedCommandID, status, reason, acct.playback.Revision, now)
			}
		}
	}
	if body.RevisionApplied != nil {
		for id, cmd := range acct.pending {
			if cmd.TargetDeviceID == client.DeviceID && cmd.AppliedRevision > 0 && *body.RevisionApplied >= cmd.AppliedRevision {
				s.settleCommandLocked(r.Context(), acct, id, "applied", "", acct.playback.Revision, now)
			}
		}
	}
	writeJSON(w, http.StatusOK, deviceStateResponse{
		Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, ServerTime: now,
		HistorySegmentID: deviceSegmentPtr(acct),
	})
}

// applyStateFieldsLocked applies a player report's fields. It returns whether
// the current entry changed. Queue seeding happens only into an empty server
// queue; otherwise the server queue wins.
func (s *Server) applyStateFieldsLocked(acct *deviceAccount, body *deviceStateBody,
	seeded []deviceQueueEntry, now time.Time, isTransfer bool) bool {
	if len(acct.queue) == 0 && seeded != nil {
		for i := range seeded {
			acct.seqNext++
			seeded[i].Seq = acct.seqNext
		}
		acct.queue = seeded
	}
	changed := false
	if body.EntryID != nil && *body.EntryID != acct.playback.CurrentEntry {
		changed = true
		acct.playback.CurrentEntry = *body.EntryID
	}
	if body.Playing != nil {
		acct.playback.Playing = *body.Playing
	}
	if body.PositionMs != nil {
		acct.playback.PositionMs = *body.PositionMs
	}
	if cur := deviceCurrentEntry(acct); cur != nil && cur.DurationMs > 0 && acct.playback.PositionMs > cur.DurationMs {
		acct.playback.PositionMs = cur.DurationMs
	}
	acct.playback.AnchoredAt = now
	if body.Shuffle != nil {
		acct.playback.Shuffle = *body.Shuffle
	}
	if body.Repeat != nil {
		acct.playback.RepeatMode = *body.Repeat
	}
	if body.Autoplay != nil {
		acct.playback.Autoplay = *body.Autoplay
	}
	if body.Ended != nil {
		acct.playback.Ended = *body.Ended
	}
	if body.Context != nil {
		acct.context = sanitizeDeviceContext(body.Context)
	}
	// A fresh audible listen (natural advance / repeat restart) mints a new
	// segment; a transfer keeps the existing one.
	mint := false
	if acct.playback.CurrentEntry != "" && acct.playback.Playing {
		if body.NewHistorySegment != nil && *body.NewHistorySegment {
			mint = true
		} else if changed && !isTransfer {
			mint = true
		} else if acct.playback.HistorySegID == "" {
			mint = true
		}
	}
	if mint {
		acct.playback.HistorySegID = "seg_" + randomToken(12)
	}
	return changed
}

// ---- command results ----

type deviceCommandResultBody struct {
	ClientID        string `json:"clientId"`
	CommandID       string `json:"commandId"`
	Status          string `json:"status"`
	Epoch           *int64 `json:"epoch"`
	RevisionApplied *int64 `json:"revisionApplied"`
	Audible         *bool  `json:"audible"`
	Volume0to100    *int   `json:"volume0to100"`
	Reason          string `json:"reason"`
}

func (s *Server) deviceCommandResult(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceCommandResultBody
	if !readJSON(w, r, &body) {
		return
	}
	switch body.Status {
	case "applied", "blocked", "failed", "rejected", "unsupported":
	default:
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "status")
		return
	}
	if body.Volume0to100 != nil && (*body.Volume0to100 < 0 || *body.Volume0to100 > 100) {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Check the request.", 0, "volume0to100")
		return
	}
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	client, found := acct.clients[body.ClientID]
	if !found || (client.SupportsStation && client.SessionID != auth.Session.ID) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	client.LastBeat = now
	client.SessionID = auth.Session.ID
	cmd, pending := acct.pending[body.CommandID]
	if !pending {
		if dto, found := s.commandPollLocked(r.Context(), acct, body.CommandID, now); found {
			writeJSON(w, http.StatusOK, dto)
			return
		}
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	if cmd.TargetDeviceID != client.DeviceID || (cmd.TargetClientID != "" && cmd.TargetClientID != client.ID) {
		writeAPIError(w, http.StatusForbidden, "forbidden", "That command is not for this device.", 0, "")
		return
	}
	if cmd.Kind == "transfer" {
		tr := acct.transfer
		if tr == nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
			return
		}
		if tr.Station != nil {
			if tr.TargetClientID != client.ID {
				writeAPIError(w, http.StatusForbidden, "forbidden", "That command is not for this tab.", 0, "")
				return
			}
			if body.Epoch == nil || *body.Epoch != tr.PendingEpoch {
				writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
				return
			}
			if body.Status == "applied" || (body.Status == "blocked" && !tr.Play) {
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "Report station proof as device state.", 0, "status")
				return
			}
		}
		if body.Epoch != nil && *body.Epoch != tr.PendingEpoch {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
			return
		}
		switch body.Status {
		case "blocked":
			tr.Blocked = true
			_ = s.store.UpdateCommandStatus(r.Context(), acct.serverID, acct.userID,
				body.CommandID, "blocked", "needs_gesture", acct.playback.Revision, time.Time{})
			var reasonPtr *string
			reason := "needs_gesture"
			reasonPtr = &reason
			data, _ := json.Marshal(deviceCommandResultDTO{
				CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: tr.TargetDeviceID,
				Status: "blocked", Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, Reason: reasonPtr,
			})
			s.enqueueLocked(acct, "event: command_result\ndata: "+string(data)+"\n\n", "")
			writeJSON(w, http.StatusOK, deviceCommandPollDTO{
				CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: tr.TargetDeviceID, Status: "blocked",
				Epoch: acct.playback.Epoch, Revision: acct.playback.Revision,
				BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision,
				PendingEpoch: &tr.PendingEpoch, ExpiresAt: cmd.ExpiresAt, Reason: reasonPtr,
			})
			return
		case "applied":
			if tr.Play && !(body.Audible != nil && *body.Audible) {
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "Audible proof is required.", 0, "audible")
				return
			}
			if !s.commitTransferLocked(r.Context(), acct, now, client.ID) {
				s.writeSettledPollLocked(w, r, acct, body.CommandID, now, http.StatusConflict, deviceCommandPollDTO{
					CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: cmd.TargetDeviceID, Status: "failed",
					Epoch: acct.playback.Epoch, Revision: acct.playback.Revision,
					BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision, ExpiresAt: cmd.ExpiresAt, SettledAt: &now,
				})
				return
			}
			s.writeSettledPollLocked(w, r, acct, body.CommandID, now, http.StatusOK, deviceCommandPollDTO{
				CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: tr.TargetDeviceID, Status: "applied",
				Epoch: acct.playback.Epoch, Revision: acct.playback.Revision,
				BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision,
				ExpiresAt: cmd.ExpiresAt, SettledAt: &now,
			})
			return
		default: // failed | rejected | unsupported abort the transfer
			s.settleCommandLocked(r.Context(), acct, body.CommandID, body.Status, body.Reason, acct.playback.Revision, now)
			s.writeSettledPollLocked(w, r, acct, body.CommandID, now, http.StatusOK, deviceCommandPollDTO{
				CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: cmd.TargetDeviceID, Status: body.Status,
				Epoch: acct.playback.Epoch, Revision: acct.playback.Revision,
				BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision, ExpiresAt: cmd.ExpiresAt, SettledAt: &now,
			})
			return
		}
	}
	// Normal commands: epoch must still be current.
	if body.Epoch != nil && *body.Epoch != acct.playback.Epoch {
		writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
		return
	}
	if body.Volume0to100 != nil && (body.Status == "applied" || cmd.Kind == "set_volume") {
		acct.volumes[client.DeviceID] = deviceVolume{Value: *body.Volume0to100, UpdatedAt: now}
	}
	appliedRev := acct.playback.Revision
	s.settleCommandLocked(r.Context(), acct, body.CommandID, body.Status, body.Reason, appliedRev, now)
	s.writeSettledPollLocked(w, r, acct, body.CommandID, now, http.StatusOK, deviceCommandPollDTO{
		CommandID: body.CommandID, Kind: cmd.Kind, TargetDeviceID: cmd.TargetDeviceID, Status: body.Status,
		Epoch: acct.playback.Epoch, Revision: appliedRev,
		BaseEpoch: cmd.BaseEpoch, BaseRevision: cmd.BaseRevision, ExpiresAt: cmd.ExpiresAt, SettledAt: &now,
	})
}

// ---- dispatch ----

type deviceCommandBody struct {
	CommandID        string          `json:"commandId"`
	Kind             string          `json:"kind"`
	TargetDeviceID   string          `json:"targetDeviceId"`
	IssuedByDeviceID string          `json:"issuedByDeviceId"`
	BaseEpoch        *int64          `json:"baseEpoch"`
	BaseRevision     *int64          `json:"baseRevision"`
	Payload          json.RawMessage `json:"payload"`
}

type devicePayload struct {
	PositionMs *int64          `json:"positionMs"`
	EntryID    *string         `json:"entryId"`
	TrackID    *string         `json:"trackId"`
	At         *string         `json:"at"`
	Index      *int64          `json:"index"`
	Value      json.RawMessage `json:"value"`
}

type deviceDispatchResponse struct {
	CommandID    string    `json:"commandId"`
	TransferID   string    `json:"transferId,omitempty"`
	Status       string    `json:"status"`
	Epoch        int64     `json:"epoch"`
	PendingEpoch *int64    `json:"pendingEpoch,omitempty"`
	Revision     int64     `json:"revision"`
	ExpiresAt    time.Time `json:"expiresAt"`
	Replayed     bool      `json:"replayed"`
}

var deviceCommandKinds = map[string]bool{
	"play": true, "pause": true, "next": true, "previous": true, "seek": true,
	"play_entry": true, "set_volume": true, "set_shuffle": true, "set_repeat": true,
	"set_autoplay": true, "queue_add": true, "queue_remove": true, "queue_move": true,
	"queue_clear_upcoming": true,
}

var deviceServerAppliedKinds = map[string]bool{
	"set_shuffle": true, "set_repeat": true, "set_autoplay": true,
	"queue_add": true, "queue_remove": true, "queue_move": true, "queue_clear_upcoming": true,
}

var deviceQueueEditKinds = map[string]bool{
	"queue_add": true, "queue_remove": true, "queue_move": true, "queue_clear_upcoming": true,
}

func replayResponse(acct *deviceAccount, dto *deviceCommandPollDTO) deviceDispatchResponse {
	return deviceDispatchResponse{
		CommandID: dto.CommandID, Status: dto.Status, Epoch: dto.Epoch,
		PendingEpoch: dto.PendingEpoch, Revision: dto.Revision, ExpiresAt: dto.ExpiresAt, Replayed: true,
	}
}

func (s *Server) deviceCommandDispatch(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceCommandBody
	if !readJSON(w, r, &body) {
		return
	}
	body.CommandID = strings.TrimSpace(body.CommandID)
	if body.CommandID == "" || !deviceIDRe.MatchString(body.CommandID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "commandId")
		return
	}
	if !deviceCommandKinds[body.Kind] {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown command.", 0, "kind")
		return
	}
	if body.BaseEpoch == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "baseEpoch")
		return
	}
	if deviceQueueEditKinds[body.Kind] && body.BaseRevision == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "baseRevision")
		return
	}
	var payload devicePayload
	if len(body.Payload) > 0 {
		if err := json.Unmarshal(body.Payload, &payload); err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "payload")
			return
		}
	}
	// Per-kind payload validation (before any state lookup).
	switch body.Kind {
	case "seek":
		if payload.PositionMs == nil || *payload.PositionMs < 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_range", "Check the request.", 0, "positionMs")
			return
		}
	case "play_entry", "queue_remove":
		if payload.EntryID == nil || strings.TrimSpace(*payload.EntryID) == "" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "entryId")
			return
		}
	case "queue_add":
		if payload.TrackID == nil || !catalog.ValidID(*payload.TrackID) {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Check the request.", 0, "trackId")
			return
		}
		if payload.At != nil && *payload.At != "end" && *payload.At != "next" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "at")
			return
		}
	case "queue_move":
		if payload.EntryID == nil || payload.Index == nil || *payload.Index < 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "index")
			return
		}
	case "set_volume":
		var v int64
		if len(payload.Value) == 0 || json.Unmarshal(payload.Value, &v) != nil || v < 0 || v > 100 {
			writeAPIError(w, http.StatusBadRequest, "invalid_range", "Check the request.", 0, "value")
			return
		}
	case "set_shuffle", "set_autoplay":
		var v bool
		if len(payload.Value) == 0 || json.Unmarshal(payload.Value, &v) != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "value")
			return
		}
	case "set_repeat":
		var v string
		if len(payload.Value) == 0 || json.Unmarshal(payload.Value, &v) != nil || (v != "off" && v != "all" && v != "one") {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "value")
			return
		}
	}
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID
	baseRevision := int64(0)
	if body.BaseRevision != nil {
		baseRevision = *body.BaseRevision
	}

	// queue_add resolves track visibility before hub state changes.
	var resolvedEntry *deviceQueueEntry
	if body.Kind == "queue_add" {
		sanitized, valid := sanitizeQueueIn([]deviceQueueEntryIn{{TrackID: *payload.TrackID}}, 0)
		if !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Check the request.", 0, "trackId")
			return
		}
		resolved, visible := s.resolveQueueVisibility(w, r, auth, sanitized, true)
		if !visible {
			return
		}
		if len(resolved) == 1 {
			e := resolved[0]
			resolvedEntry = &e
		}
	}

	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	if dto, found := s.commandPollLocked(r.Context(), acct, body.CommandID, now); found {
		writeJSON(w, http.StatusOK, replayResponse(acct, dto))
		return
	}
	// Rate limits (charged per new command).
	issuer := strings.TrimSpace(body.IssuedByDeviceID)
	if issuer == "" {
		issuer = acct.callerDeviceID(auth.Session.ID)
	}
	if !s.rateLimit("connect-cmd-acct:"+serverID+":"+userID, deviceCmdPerAcctMin, time.Minute) ||
		(issuer != "" && !s.rateLimit("connect-cmd-dev:"+serverID+":"+userID+":"+issuer, deviceCmdPerDeviceMin, time.Minute)) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many commands. Wait a moment.", 5, "")
		return
	}

	targetID := strings.TrimSpace(body.TargetDeviceID)
	isServerApplied := deviceServerAppliedKinds[body.Kind]
	if targetID == "" {
		targetID = acct.playback.ActiveDevice
	}
	reject := func(status int, code, message, reason string) {
		s.recordRejectedLocked(r.Context(), acct, body.CommandID, body.Kind, targetID, reason,
			*body.BaseEpoch, baseRevision, now)
		writeAPIError(w, status, code, message, 0, "")
	}
	// Target must belong to this account.
	row, rowErr := s.store.DeviceByID(r.Context(), serverID, userID, targetID)
	if targetID == "" || rowErr != nil || row == nil {
		reject(http.StatusNotFound, "not_found", "Not found.", "unknown_device")
		return
	}
	if !acct.deviceOnline(targetID, now) {
		reject(http.StatusConflict, "device_away", "That device is away.", "device_away")
		return
	}
	if acct.deviceParty(targetID, now) {
		reject(http.StatusConflict, "device_in_party", "That device is playing in a room.", "device_in_party")
		return
	}
	if *body.BaseEpoch != acct.playback.Epoch {
		reject(http.StatusConflict, "stale_epoch", "Playback moved to another device.", "stale_epoch")
		return
	}
	if acct.playback.ActiveDevice == "" || targetID != acct.playback.ActiveDevice {
		reject(http.StatusConflict, "device_not_active", "Playback is not on that device.", "device_not_active")
		return
	}
	if acct.station != nil && body.Kind != "set_volume" {
		reject(http.StatusConflict, "station_selected", "Live Radio is selected.", "station_selected")
		return
	}
	if deviceQueueEditKinds[body.Kind] && baseRevision != acct.playback.Revision {
		reject(http.StatusConflict, "conflict", "The queue has changed.", "conflict")
		return
	}
	if body.Kind == "play_entry" {
		if deviceEntryIndex(acct.queue, *payload.EntryID) < 0 {
			reject(http.StatusNotFound, "not_found", "Not found.", "unknown_entry")
			return
		}
	}
	if body.Kind == "set_volume" {
		supports := deviceSupportsVolume(acct, targetID, now)
		if supports != nil && !*supports {
			_ = s.store.RecordCommand(r.Context(), store.CommandLog{
				ServerID: serverID, UserID: userID, CommandID: body.CommandID, TargetDeviceID: targetID,
				Kind: body.Kind, Status: "unsupported", Reason: "unsupported_on_device",
				BaseEpoch: *body.BaseEpoch, BaseRevision: baseRevision, AppliedRevision: acct.playback.Revision,
				CreatedAt: now, ExpiresAt: now, SettledAt: now,
			})
			writeAPIError(w, http.StatusUnprocessableEntity, "unsupported_on_device", "Volume can't be changed on that device.", 0, "value")
			return
		}
	}

	expiresAt := now.Add(deviceAckTimeout)
	cmd := &deviceCommand{
		CommandID: body.CommandID, Kind: body.Kind, TargetDeviceID: targetID, IssuedBy: issuer,
		BaseEpoch: *body.BaseEpoch, BaseRevision: baseRevision, Epoch: acct.playback.Epoch,
		ExpiresAt: expiresAt, AckDeadline: expiresAt,
	}
	if acct.station != nil {
		cmd.TargetClientID = acct.playback.ActiveClient
	}
	// Supersede an older pending seek/volume to the same target.
	if body.Kind == "seek" || body.Kind == "set_volume" {
		for id, other := range acct.pending {
			if other.Kind == body.Kind && other.TargetDeviceID == targetID {
				s.settleCommandLocked(r.Context(), acct, id, "superseded", "superseded", acct.playback.Revision, now)
			}
		}
	}

	outPayload := map[string]any{}
	switch body.Kind {
	case "seek":
		pos := *payload.PositionMs
		if cur := deviceCurrentEntry(acct); cur != nil && cur.DurationMs > 0 && pos > cur.DurationMs {
			pos = cur.DurationMs
		}
		outPayload["positionMs"] = pos
	case "play_entry":
		outPayload["entryId"] = *payload.EntryID
	case "set_volume":
		var v int64
		_ = json.Unmarshal(payload.Value, &v)
		outPayload["value"] = v
	case "set_shuffle":
		var v bool
		_ = json.Unmarshal(payload.Value, &v)
		outPayload["value"] = v
	case "set_autoplay":
		var v bool
		_ = json.Unmarshal(payload.Value, &v)
		outPayload["value"] = v
	case "set_repeat":
		var v string
		_ = json.Unmarshal(payload.Value, &v)
		outPayload["value"] = v
	case "queue_add", "queue_remove", "queue_move", "queue_clear_upcoming":
		// Server-applied below; the dispatched payload echoes the edit.
		if payload.EntryID != nil {
			outPayload["entryId"] = *payload.EntryID
		}
		if payload.TrackID != nil {
			outPayload["trackId"] = *payload.TrackID
		}
		if payload.At != nil {
			outPayload["at"] = *payload.At
		}
		if payload.Index != nil {
			outPayload["index"] = *payload.Index
		}
	}

	if isServerApplied {
		applied := s.applyServerCommandLocked(acct, body.Kind, &payload, resolvedEntry, now)
		if !applied.ok {
			reject(applied.status, applied.code, applied.message, applied.reason)
			return
		}
		acct.playback.Revision++
		cmd.AppliedRevision = acct.playback.Revision
		s.persistLocked(r.Context(), acct, now)
		s.recordCommandLocked(r.Context(), acct, cmd, now)
		acct.pending[cmd.CommandID] = cmd
		outPayload["revision"] = acct.playback.Revision
		s.dispatchCommandLocked(acct, cmd, outPayload)
		s.broadcastRevisionLocked(acct)
	} else {
		s.recordCommandLocked(r.Context(), acct, cmd, now)
		acct.pending[cmd.CommandID] = cmd
		s.dispatchCommandLocked(acct, cmd, outPayload)
	}
	s.logConnect("command", targetID, acct.playback.Epoch, acct.playback.Revision, body.Kind)
	writeJSON(w, http.StatusAccepted, deviceDispatchResponse{
		CommandID: cmd.CommandID, Status: "pending", Epoch: acct.playback.Epoch,
		Revision: acct.playback.Revision, ExpiresAt: cmd.ExpiresAt, Replayed: false,
	})
}

func deviceSupportsVolume(acct *deviceAccount, deviceID string, now time.Time) *bool {
	// Active client first, then any online client, then any client.
	var anyVal *bool
	for _, c := range acct.deviceClients(deviceID) {
		if c.SupportsVolume == nil {
			continue
		}
		v := *c.SupportsVolume
		if c.ID == acct.playback.ActiveClient {
			return &v
		}
		if acct.clientOnline(c, now) && anyVal == nil {
			anyVal = &v
		}
		if anyVal == nil {
			vv := v
			anyVal = &vv
		}
	}
	return anyVal
}

type serverApplyResult struct {
	ok      bool
	status  int
	code    string
	message string
	reason  string
}

// applyServerCommandLocked mutates account state for server-applied kinds.
// The caller bumps revision and persists afterwards.
func (s *Server) applyServerCommandLocked(acct *deviceAccount, kind string, payload *devicePayload, resolved *deviceQueueEntry, now time.Time) serverApplyResult {
	fail := func(status int, code, msg, reason string) serverApplyResult {
		return serverApplyResult{status: status, code: code, message: msg, reason: reason}
	}
	switch kind {
	case "set_shuffle":
		var v bool
		_ = json.Unmarshal(payload.Value, &v)
		if v != acct.playback.Shuffle {
			acct.playback.Shuffle = v
			idx := deviceEntryIndex(acct.queue, acct.playback.CurrentEntry)
			upcoming := acct.queue
			prefix := 0
			if idx >= 0 {
				prefix = idx + 1
				upcoming = acct.queue[prefix:]
			}
			if v {
				rng := rand.New(rand.NewSource(now.UnixNano() + acct.playback.Revision))
				rng.Shuffle(len(upcoming), func(i, j int) { upcoming[i], upcoming[j] = upcoming[j], upcoming[i] })
				copy(acct.queue[prefix:], upcoming)
			} else {
				slices.SortFunc(upcoming, func(a, b deviceQueueEntry) int {
					if a.Seq != b.Seq {
						if a.Seq < b.Seq {
							return -1
						}
						return 1
					}
					return strings.Compare(a.EntryID, b.EntryID)
				})
				copy(acct.queue[prefix:], upcoming)
			}
		}
	case "set_repeat":
		var v string
		_ = json.Unmarshal(payload.Value, &v)
		acct.playback.RepeatMode = v
	case "set_autoplay":
		var v bool
		_ = json.Unmarshal(payload.Value, &v)
		acct.playback.Autoplay = v
	case "queue_add":
		if resolved == nil {
			return fail(http.StatusNotFound, "not_found", "Not found.", "unknown_track")
		}
		if len(acct.queue) >= deviceQueueMax {
			return fail(http.StatusConflict, "conflict", "The queue is full.", "queue_full")
		}
		acct.seqNext++
		entry := *resolved
		entry.Seq = acct.seqNext
		if entry.EntryID == "" {
			entry.EntryID = "ent_" + randomToken(12)
		}
		at := "end"
		if payload.At != nil {
			at = *payload.At
		}
		insertAt := len(acct.queue)
		if at == "next" {
			if idx := deviceEntryIndex(acct.queue, acct.playback.CurrentEntry); idx >= 0 {
				insertAt = idx + 1
			} else {
				insertAt = 0
			}
		}
		acct.queue = slices.Insert(acct.queue, insertAt, entry)
		if data, _ := json.Marshal(acct.queue); len(data) > deviceQueueMaxBytes {
			acct.queue = slices.Delete(acct.queue, insertAt, insertAt+1)
			return fail(http.StatusConflict, "conflict", "The queue is full.", "queue_full")
		}
	case "queue_remove":
		idx := deviceEntryIndex(acct.queue, *payload.EntryID)
		if idx < 0 {
			return fail(http.StatusNotFound, "not_found", "Not found.", "unknown_entry")
		}
		wasCurrent := acct.queue[idx].EntryID == acct.playback.CurrentEntry
		acct.queue = slices.Delete(acct.queue, idx, idx+1)
		if wasCurrent {
			if idx < len(acct.queue) {
				acct.playback.CurrentEntry = acct.queue[idx].EntryID
			} else {
				acct.playback.CurrentEntry = ""
			}
			acct.playback.Playing = acct.playback.CurrentEntry != "" && acct.playback.Playing
			acct.playback.PositionMs = 0
			acct.playback.AnchoredAt = now
			if acct.playback.CurrentEntry != "" && acct.playback.Playing {
				acct.playback.HistorySegID = "seg_" + randomToken(12)
			}
		}
	case "queue_move":
		idx := deviceEntryIndex(acct.queue, *payload.EntryID)
		if idx < 0 {
			return fail(http.StatusNotFound, "not_found", "Not found.", "unknown_entry")
		}
		if *payload.Index >= int64(len(acct.queue)) {
			return fail(http.StatusBadRequest, "invalid_range", "Check the request.", "invalid_index")
		}
		entry := acct.queue[idx]
		acct.queue = slices.Delete(acct.queue, idx, idx+1)
		acct.queue = slices.Insert(acct.queue, int(*payload.Index), entry)
	case "queue_clear_upcoming":
		idx := deviceEntryIndex(acct.queue, acct.playback.CurrentEntry)
		if idx >= 0 {
			acct.queue = acct.queue[:idx+1]
		} else {
			acct.queue = nil
		}
	}
	return serverApplyResult{ok: true}
}

func (s *Server) deviceCommandPoll(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	dto, found := s.commandPollLocked(r.Context(), acct, r.PathValue("commandID"), now)
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

// ---- transfer ----

type deviceTransferBody struct {
	CommandID        string `json:"commandId"`
	TargetDeviceID   string `json:"targetDeviceId"`
	IssuedByDeviceID string `json:"issuedByDeviceId"`
	BaseEpoch        *int64 `json:"baseEpoch"`
	BaseRevision     *int64 `json:"baseRevision"`
	Play             *bool  `json:"play"`
}

func (s *Server) deviceTransferCreate(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceTransferBody
	if !readJSON(w, r, &body) {
		return
	}
	body.CommandID = strings.TrimSpace(body.CommandID)
	if body.CommandID == "" || !deviceIDRe.MatchString(body.CommandID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "commandId")
		return
	}
	if strings.TrimSpace(body.TargetDeviceID) == "" || body.BaseEpoch == nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "targetDeviceId")
		return
	}
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID
	baseRevision := int64(0)
	if body.BaseRevision != nil {
		baseRevision = *body.BaseRevision
	}
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	if dto, found := s.commandPollLocked(r.Context(), acct, body.CommandID, now); found {
		resp := replayResponse(acct, dto)
		resp.TransferID = body.CommandID
		writeJSON(w, http.StatusOK, resp)
		return
	}
	issuer := strings.TrimSpace(body.IssuedByDeviceID)
	if issuer == "" {
		issuer = acct.callerDeviceID(auth.Session.ID)
	}
	if !s.rateLimit("connect-cmd-acct:"+serverID+":"+userID, deviceCmdPerAcctMin, time.Minute) {
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Too many commands. Wait a moment.", 5, "")
		return
	}
	targetID := strings.TrimSpace(body.TargetDeviceID)
	reject := func(status int, code, message, reason string) {
		s.recordRejectedLocked(r.Context(), acct, body.CommandID, "transfer", targetID, reason,
			*body.BaseEpoch, baseRevision, now)
		writeAPIError(w, status, code, message, 0, "")
	}
	row, rowErr := s.store.DeviceByID(r.Context(), serverID, userID, targetID)
	if rowErr != nil || row == nil {
		reject(http.StatusNotFound, "not_found", "Not found.", "unknown_device")
		return
	}
	if !acct.deviceOnline(targetID, now) {
		reject(http.StatusConflict, "device_away", "That device is away.", "device_away")
		return
	}
	if acct.deviceParty(targetID, now) {
		reject(http.StatusConflict, "device_in_party", "That device is playing in a room.", "device_in_party")
		return
	}
	if *body.BaseEpoch != acct.playback.Epoch {
		reject(http.StatusConflict, "stale_epoch", "Playback moved to another device.", "stale_epoch")
		return
	}
	if acct.transfer != nil {
		reject(http.StatusConflict, "conflict", "A transfer is already in progress.", "transfer_pending")
		return
	}
	if targetID == acct.playback.ActiveDevice {
		reject(http.StatusConflict, "conflict", "Playback is already there.", "already_active")
		return
	}
	if acct.station == nil && (acct.playback.CurrentEntry == "" || deviceCurrentEntry(acct) == nil) {
		reject(http.StatusConflict, "conflict", "Nothing is playing.", "no_current_entry")
		return
	}
	play := acct.playback.Playing
	if body.Play != nil {
		play = *body.Play
	}
	pendingEpoch := acct.playback.Epoch + 1
	expiresAt := now.Add(deviceTransferWindow)
	proofDeadline := now.Add(deviceProofTimeout)
	tr := &deviceTransfer{
		CommandID: body.CommandID, TargetDeviceID: targetID,
		OldDeviceID: acct.playback.ActiveDevice, OldClientID: acct.playback.ActiveClient,
		PendingEpoch: pendingEpoch, Play: play, PositionMs: acct.projectedPosition(now),
		ExpiresAt: expiresAt, ProofDeadline: proofDeadline,
	}
	if acct.station != nil {
		target := acct.stationTarget(targetID, now)
		if target == nil {
			reject(http.StatusConflict, "station_unavailable", "Live Radio is unavailable on that device.", "station_unavailable")
			return
		}
		tr.TargetClientID = target.ID
		tr.Station = acct.station
		tr.Play = acct.station.Playing
	}
	acct.transfer = tr
	cmd := &deviceCommand{
		CommandID: body.CommandID, Kind: "transfer", TargetDeviceID: targetID, TargetClientID: tr.TargetClientID, IssuedBy: issuer,
		BaseEpoch: *body.BaseEpoch, BaseRevision: baseRevision, Epoch: pendingEpoch,
		ExpiresAt: expiresAt, AckDeadline: proofDeadline,
	}
	s.recordCommandLocked(r.Context(), acct, cmd, now)
	acct.pending[cmd.CommandID] = cmd
	pb := acct.playbackDTO(now)
	// The transfer payload is the projected position as of now, re-anchored
	// to now, so the target loads at the right place.
	pb.PositionMs = tr.PositionMs
	pb.AnchoredAt = now
	pb.Playing = play
	payload := map[string]any{
		"entryId": acct.playback.CurrentEntry, "positionMs": tr.PositionMs,
		"anchoredAt": now, "playing": play, "pendingEpoch": pendingEpoch,
		"proofDeadline": proofDeadline, "expiresAt": expiresAt, "playback": pb,
	}
	if tr.Station != nil {
		payload = stationTransferPayload(tr)
	}
	s.dispatchCommandLocked(acct, cmd, payload)
	s.logConnect("transfer", targetID, acct.playback.Epoch, acct.playback.Revision, "pending")
	writeJSON(w, http.StatusAccepted, deviceDispatchResponse{
		CommandID: body.CommandID, TransferID: body.CommandID, Status: "pending",
		Epoch: acct.playback.Epoch, PendingEpoch: &pendingEpoch,
		Revision: acct.playback.Revision, ExpiresAt: expiresAt, Replayed: false,
	})
}

func (s *Server) deviceCommandCancel(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body struct {
		ClientID string `json:"clientId"`
	}
	_ = readOptionalPartyJSON(w, r, &body)
	commandID := r.PathValue("commandID")
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	tr := acct.transfer
	if tr == nil || tr.CommandID != commandID {
		if dto, found := s.commandPollLocked(r.Context(), acct, commandID, now); found {
			_ = dto
			writeAPIError(w, http.StatusConflict, "conflict", "That command can't be cancelled.", 0, "")
			return
		}
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	target := tr.TargetDeviceID
	pendingEpoch := tr.PendingEpoch
	cmd := acct.pending[commandID]
	s.settleCommandLocked(r.Context(), acct, commandID, "cancelled", "cancelled", acct.playback.Revision, now)
	acct.transfer = nil
	abort := &deviceCommand{
		CommandID: "cmd_" + randomToken(12), Kind: "transfer_abort", TargetDeviceID: target,
		Epoch: pendingEpoch, BaseEpoch: acct.playback.Epoch, BaseRevision: acct.playback.Revision,
		ExpiresAt: now.Add(deviceAckTimeout),
	}
	if tr.Station == nil {
		s.dispatchCommandLocked(acct, abort, map[string]any{
			"commandId": commandID, "pendingEpoch": pendingEpoch, "reason": "cancelled",
		})
	}
	s.logConnect("transfer", target, acct.playback.Epoch, acct.playback.Revision, "cancelled")
	cancelledReason := "cancelled"
	fallback := deviceCommandPollDTO{
		CommandID: commandID, Kind: "transfer", TargetDeviceID: target, Status: "cancelled",
		Epoch: acct.playback.Epoch, Revision: acct.playback.Revision,
		BaseEpoch: pendingEpoch - 1, BaseRevision: acct.playback.Revision, ExpiresAt: now,
		SettledAt: &now, Reason: &cancelledReason,
	}
	if cmd != nil {
		fallback.BaseEpoch = cmd.BaseEpoch
		fallback.BaseRevision = cmd.BaseRevision
		fallback.ExpiresAt = cmd.ExpiresAt
	}
	s.writeSettledPollLocked(w, r, acct, commandID, now, http.StatusOK, fallback)
}
