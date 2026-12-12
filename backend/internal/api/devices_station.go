package api

import (
	"context"
	"net/http"
	"time"
)

const deviceStationKind = "station"

// A station selection is live account state, not a saved track or a position.
type deviceStationIntent struct {
	Kind    string `json:"kind"`
	Playing bool   `json:"playing"`
}

type deviceStationIn struct {
	Kind    string `json:"kind"`
	Playing *bool  `json:"playing"`
}

func (in *deviceStationIn) valid() bool {
	return in.Kind == deviceStationKind && in.Playing != nil
}

// EnableStationDevices is called when the app installs the Live Radio routes.
func (s *Server) EnableStationDevices() {
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	s.devices.stationEnabled = true
}

func (acct *deviceAccount) stationTarget(deviceID string, now time.Time) *deviceClient {
	var target *deviceClient
	for _, client := range acct.deviceClients(deviceID) {
		if !client.SupportsStation || client.Mode == "party" || !acct.clientOnline(client, now) {
			continue
		}
		if target == nil || (target.streams == 0 && client.streams > 0) {
			target = client
		}
	}
	return target
}

func (s *Server) reconcileStationDevicesLocked(ctx context.Context, acct *deviceAccount, now time.Time) {
	if acct.station == nil {
		return
	}
	owner := acct.clients[acct.playback.ActiveClient]
	if owner == nil || !owner.SupportsStation || acct.deviceParty(owner.DeviceID, now) {
		s.clearStationLocked(ctx, acct, now)
		return
	}
	if tr := acct.transfer; tr != nil && tr.Station != nil {
		target := acct.clients[tr.TargetClientID]
		if target == nil || !target.SupportsStation || acct.deviceParty(tr.TargetDeviceID, now) {
			s.settleCommandLocked(ctx, acct, tr.CommandID, "failed", "target_unavailable", 0, now)
		}
	}
}

func (s *Server) clearStationLocked(ctx context.Context, acct *deviceAccount, now time.Time) {
	if acct.transfer != nil {
		s.settleCommandLocked(ctx, acct, acct.transfer.CommandID, "failed", "source_changed", 0, now)
	}
	oldDevice, oldClient := acct.playback.ActiveDevice, acct.playback.ActiveClient
	acct.station = nil
	acct.playback.Epoch++
	acct.playback.Revision++
	acct.playback.ActiveDevice = ""
	acct.playback.ActiveClient = ""
	if oldClient != "" {
		s.dispatchClientFenceLocked(acct, oldDevice, oldClient, acct.playback.Epoch, "station_left", "")
	}
	s.persistLocked(ctx, acct, now)
	s.broadcastRevisionLocked(acct)
}

func (s *Server) claimStationLocked(w http.ResponseWriter, r *http.Request, acct *deviceAccount,
	client *deviceClient, body *deviceClaimBody, now time.Time) {
	if !s.devices.stationEnabled || !client.SupportsStation {
		writeAPIError(w, http.StatusConflict, "station_unavailable", "Live Radio is unavailable on this device.", 0, "")
		return
	}
	if acct.deviceParty(client.DeviceID, now) {
		writeAPIError(w, http.StatusConflict, "device_in_party", "This device is playing in a room.", 0, "")
		return
	}
	if body.BaseEpoch != nil && *body.BaseEpoch != acct.playback.Epoch {
		writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
		return
	}
	if acct.transfer != nil {
		s.settleCommandLocked(r.Context(), acct, acct.transfer.CommandID, "failed", "source_changed", 0, now)
	}
	oldDevice, oldClient := acct.playback.ActiveDevice, acct.playback.ActiveClient
	acct.playback.PositionMs = acct.projectedPosition(now)
	acct.playback.AnchoredAt = now
	acct.playback.Playing = false
	acct.playback.Epoch++
	acct.playback.Revision++
	acct.playback.ActiveDevice = client.DeviceID
	acct.playback.ActiveClient = client.ID
	client.ClaimedEpoch = acct.playback.Epoch
	client.AudiblePlaying = false
	acct.station = &deviceStationIntent{Kind: deviceStationKind}
	if oldClient != "" && oldClient != client.ID {
		s.dispatchClientFenceLocked(acct, oldDevice, oldClient, acct.playback.Epoch, "taken_over", client.DeviceID)
	}
	s.persistLocked(r.Context(), acct, now)
	s.broadcastRevisionLocked(acct)
	s.refreshPresenceLocked(acct, now)
	writeJSON(w, http.StatusOK, deviceClaimResponse{
		Epoch: acct.playback.Epoch, Revision: acct.playback.Revision, ServerTime: now,
		ActiveDeviceID: client.DeviceID, ActiveClientID: client.ID,
		Playback: acct.playbackDTO(now), Station: acct.station,
	})
}

func (s *Server) stationStateLocked(w http.ResponseWriter, r *http.Request, acct *deviceAccount,
	client *deviceClient, body *deviceStateBody, now time.Time) {
	if !client.SupportsStation || acct.deviceParty(client.DeviceID, now) {
		writeAPIError(w, http.StatusConflict, "station_unavailable", "Live Radio is unavailable on this device.", 0, "")
		return
	}
	if !body.Station.valid() || body.Audible == nil || *body.Audible != *body.Station.Playing {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Report the station and its audible state.", 0, "station")
		return
	}
	if acct.station == nil || body.Epoch == nil {
		writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
		return
	}
	playing := *body.Station.Playing
	if body.AppliedCommandID != "" {
		tr := acct.transfer
		if tr == nil || tr.Station == nil || tr.TargetClientID != client.ID ||
			tr.CommandID != body.AppliedCommandID || tr.PendingEpoch != *body.Epoch || tr.Play != playing {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "That station transfer is no longer pending.", 0, "")
			return
		}
		if !s.commitTransferLocked(r.Context(), acct, now, client.ID) {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
			return
		}
	} else {
		if client.ID != acct.playback.ActiveClient || *body.Epoch != acct.playback.Epoch {
			writeAPIError(w, http.StatusConflict, "stale_epoch", "Playback moved to another device.", 0, "")
			return
		}
		if acct.station.Playing != playing {
			if acct.transfer != nil {
				s.settleCommandLocked(r.Context(), acct, acct.transfer.CommandID, "failed", "source_changed", 0, now)
			}
			acct.station = &deviceStationIntent{Kind: deviceStationKind, Playing: playing}
			acct.playback.Revision++
			s.persistLocked(r.Context(), acct, now)
			s.broadcastRevisionLocked(acct)
		}
	}
	client.AudiblePlaying = playing
	writeJSON(w, http.StatusOK, deviceStateResponse{
		Revision: acct.playback.Revision, Epoch: acct.playback.Epoch,
		ServerTime: now, HistorySegmentID: deviceSegmentPtr(acct),
	})
}

func stationTransferPayload(tr *deviceTransfer) map[string]any {
	return map[string]any{
		"station": tr.Station, "pendingEpoch": tr.PendingEpoch,
		"proofDeadline": tr.ProofDeadline, "expiresAt": tr.ExpiresAt,
	}
}
