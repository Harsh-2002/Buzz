package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

type deviceCapsIn struct {
	SupportsVolume  *bool `json:"supportsVolume"`
	ReadyForAudio   *bool `json:"readyForAudio"`
	SupportsStation *bool `json:"supportsStation"`
}

type deviceRegisterBody struct {
	BrowserKey   string       `json:"browserKey"`
	Name         *string      `json:"name"`
	Kind         *string      `json:"kind"`
	Standalone   *bool        `json:"standalone"`
	ClientID     string       `json:"clientId"`
	Mode         string       `json:"mode"`
	Capabilities deviceCapsIn `json:"capabilities"`
}

type deviceRegisterResponse struct {
	DeviceID   string    `json:"deviceId"`
	ClientID   string    `json:"clientId"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Epoch      int64     `json:"epoch"`
	Revision   int64     `json:"revision"`
	ServerTime time.Time `json:"serverTime"`
}

// parseDeviceLabel validates the client-derived label carried by register and
// heartbeat bodies. Absent name falls back to "This device"; absent kind
// falls back to "unknown". A present-but-invalid value is an error the
// caller writes.
func parseDeviceLabel(name, kind *string) (base, kindOut string, ok bool) {
	base = "This device"
	if name != nil {
		clean, valid := deviceValidName(*name)
		if !valid {
			return "", "", false
		}
		base = clean
	}
	kindOut = "unknown"
	if kind != nil && strings.TrimSpace(*kind) != "" {
		if !deviceValidKind(strings.TrimSpace(*kind)) {
			return "", "", false
		}
		kindOut = strings.TrimSpace(*kind)
	}
	return base, kindOut, true
}

func deviceLabelError(w http.ResponseWriter, name, kind *string) bool {
	// Distinguish which field failed for the error body.
	if kind != nil && strings.TrimSpace(*kind) != "" && !deviceValidKind(strings.TrimSpace(*kind)) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "kind")
		return true
	}
	if name != nil {
		if _, valid := deviceValidName(*name); !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_name", "Check the name.", 0, "name")
			return true
		}
	}
	return false
}

func deviceCapsJSON(caps deviceCapsIn, prev *bool, prevReady bool, hasPrev bool) string {
	supports := prev
	ready := prevReady
	if caps.SupportsVolume != nil {
		v := *caps.SupportsVolume
		supports = &v
	}
	if caps.ReadyForAudio != nil {
		ready = *caps.ReadyForAudio
	}
	if !hasPrev && caps.ReadyForAudio == nil {
		ready = true
	}
	data, _ := json.Marshal(map[string]any{"supportsVolume": supports, "readyForAudio": ready})
	return string(data)
}

// applyClientLabelLocked folds a client-derived label into a stored row and
// persists the derived display name (baseName plus stable ordinal). Names are
// never custom: a row renamed by an older build reverts here on its next
// registration/heartbeat, in place, with no new row. kindIn "" keeps the
// stored kind.
func (s *Server) applyClientLabelLocked(ctx context.Context, acct *deviceAccount, row *store.Device,
	base, kindIn string, standalone *bool) *store.Device {
	kind := row.Kind
	if kindIn != "" && kindIn != "unknown" {
		kind = kindIn
	}
	stand := row.Standalone
	if standalone != nil {
		stand = *standalone
	}
	rows, _ := s.store.ListDevices(ctx, acct.serverID, acct.userID)
	baseChanged := base != "" && base != row.BaseName && !(row.BaseName == "" && base == row.Name)
	if base != "" {
		row.BaseName = base
	}
	if row.BaseName == "" {
		row.BaseName = "This device"
	}
	ordinal := row.NameOrdinal
	if ordinal < 1 {
		ordinal = 1
	}
	// Re-number when the label moved, or when the kept ordinal would now
	// collide with another row's derived display name (legacy renamed rows
	// could hold a stale ordinal for the same base).
	display := deviceDisplayName(row.BaseName, ordinal)
	collides := baseChanged
	if !collides {
		for _, other := range rows {
			if other.ID == row.ID {
				continue
			}
			otherBase := other.BaseName
			if otherBase == "" {
				otherBase = other.Name
			}
			otherOrd := other.NameOrdinal
			if otherOrd < 1 {
				otherOrd = 1
			}
			if otherBase == row.BaseName && deviceDisplayName(otherBase, otherOrd) == display {
				collides = true
				break
			}
		}
	}
	if collides {
		ordinal = lowestOrdinalLocked(rows, row.BaseName, row.ID)
	}
	row.NameOrdinal = ordinal
	row.Name = deviceDisplayName(row.BaseName, ordinal)
	row.Kind, row.Standalone = kind, stand
	_ = s.store.UpdateDeviceLabel(ctx, acct.serverID, acct.userID, row.ID, row.Name, row.BaseName,
		ordinal, kind, stand)
	return row
}

func (s *Server) touchDeviceLocked(ctx context.Context, acct *deviceAccount, deviceID, capsJSON string, now time.Time) {
	if last, ok := acct.lastTouch[deviceID]; ok && now.Sub(last) < deviceSeenTouch {
		return
	}
	acct.lastTouch[deviceID] = now
	_ = s.store.TouchDeviceSeen(ctx, acct.serverID, acct.userID, deviceID, capsJSON, now)
}

func (s *Server) deviceRegister(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceRegisterBody
	if !readJSON(w, r, &body) {
		return
	}
	body.BrowserKey = strings.TrimSpace(body.BrowserKey)
	if !deviceBrowserKeyRe.MatchString(body.BrowserKey) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "browserKey")
		return
	}
	if deviceLabelError(w, body.Name, body.Kind) {
		return
	}
	base, kind, _ := parseDeviceLabel(body.Name, body.Kind)
	mode := body.Mode
	if mode == "" {
		mode = "controller"
	}
	if mode != "controller" && mode != "party" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "mode")
		return
	}
	clientID := strings.TrimSpace(body.ClientID)
	if clientID != "" && !deviceIDRe.MatchString(clientID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "clientId")
		return
	}
	if clientID == "" {
		clientID = "cli_" + randomToken(12)
	}
	hashSum := sha256.Sum256([]byte(body.BrowserKey))
	hash := hex.EncodeToString(hashSum[:])
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID

	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	// Retention sweep for this account (rows unseen >7 days), sparing active.
	_ = s.store.PruneDevicesSeenBefore(r.Context(), serverID, userID, now.Add(-deviceRetention))
	rows, err := s.store.ListDevices(r.Context(), serverID, userID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not register this device.", 0, "")
		return
	}
	var row *store.Device
	for i := range rows {
		if rows[i].BrowserKeyHash == hash {
			row = &rows[i]
			break
		}
	}
	if row == nil {
		// Ghost collapse: cleared storage or a fresh profile recreates the
		// same browser as a new row while the old one lingers away. Forget
		// away duplicates of the same derived label+kind unseen for at
		// least deviceGhostAge (never the active player, never online), so
		// the new row takes the plain label instead of an ordinal. Rows
		// seen recently are untouched: two live profiles keep both rows.
		for i := range rows {
			ghost := &rows[i]
			if ghost.ID == acct.playback.ActiveDevice || acct.deviceOnline(ghost.ID, now) {
				continue
			}
			ghostBase := ghost.BaseName
			if ghostBase == "" {
				ghostBase = ghost.Name
			}
			if ghostBase == base && ghost.Kind == kind && now.Sub(ghost.LastSeenAt) >= deviceGhostAge {
				_ = s.store.DeleteDevice(r.Context(), serverID, userID, ghost.ID)
				s.purgeDeviceRuntimeLocked(acct, ghost.ID)
				s.logConnect("register", ghost.ID, acct.playback.Epoch, acct.playback.Revision, "ghost_forgotten")
			}
		}
		rows, _ = s.store.ListDevices(r.Context(), serverID, userID)
		if len(rows) >= deviceMaxRows {
			// Evict the oldest-unseen evictable row (not active, not this new one).
			var victim *store.Device
			for i := range rows {
				if rows[i].ID == acct.playback.ActiveDevice {
					continue
				}
				if victim == nil || rows[i].LastSeenAt.Before(victim.LastSeenAt) {
					victim = &rows[i]
				}
			}
			if victim == nil {
				s.logConnect("register", "", acct.playback.Epoch, acct.playback.Revision, "conflict")
				writeAPIError(w, http.StatusConflict, "conflict", "Too many devices on this account.", 0, "")
				return
			}
			_ = s.store.DeleteDevice(r.Context(), serverID, userID, victim.ID)
			s.purgeDeviceRuntimeLocked(acct, victim.ID)
			rows = slicesDeleteDevice(rows, victim.ID)
		}
		ord := lowestOrdinalLocked(rows, base, "")
		row = &store.Device{
			ID: "dev_" + randomToken(16), ServerID: serverID, UserID: userID, BrowserKeyHash: hash,
			Name: deviceDisplayName(base, ord), BaseName: base, NameOrdinal: ord, Kind: kind,
			Standalone:       body.Standalone != nil && *body.Standalone,
			CapabilitiesJSON: deviceCapsJSON(body.Capabilities, nil, true, false),
			CreatedAt:        now, LastSeenAt: now,
		}
		if err := s.store.InsertDevice(r.Context(), *row); err != nil {
			writeAPIError(w, http.StatusInternalServerError, "internal", "Could not register this device.", 0, "")
			return
		}
		acct.lastTouch[row.ID] = now
	} else {
		row = s.applyClientLabelLocked(r.Context(), acct, row, base, kind, body.Standalone)
	}
	// Client registration (one row may host at most 4 live clients).
	client, exists := acct.clients[clientID]
	if exists && (client.DeviceID != row.ID ||
		(client.SessionID != auth.Session.ID && (client.SupportsStation || body.Capabilities.SupportsStation != nil))) {
		// A clientId minted for another device row of this account: refuse to
		// move it across rows.
		writeAPIError(w, http.StatusConflict, "conflict", "This tab is already registered elsewhere.", 0, "")
		return
	}
	if !exists {
		s.pruneStaleClientsLocked(acct, now)
		count := 0
		for _, c := range acct.clients {
			if c.DeviceID == row.ID {
				count++
			}
		}
		if count >= deviceMaxClients {
			writeAPIError(w, http.StatusConflict, "conflict", "Too many tabs for this device.", 0, "")
			return
		}
		client = &deviceClient{ID: clientID, DeviceID: row.ID, ReadyForAudio: true}
		acct.clients[clientID] = client
	}
	client.SessionID = auth.Session.ID
	client.Mode = mode
	client.LastBeat = now
	if body.Capabilities.SupportsStation != nil {
		client.SupportsStation = s.devices.stationEnabled && *body.Capabilities.SupportsStation
	}
	if body.Capabilities.SupportsVolume != nil {
		v := *body.Capabilities.SupportsVolume
		client.SupportsVolume = &v
		client.HasCaps = true
	}
	if body.Capabilities.ReadyForAudio != nil {
		client.ReadyForAudio = *body.Capabilities.ReadyForAudio
		client.HasCaps = true
	}
	if body.Capabilities.SupportsVolume != nil || body.Capabilities.ReadyForAudio != nil {
		client.HasCaps = true
	}
	var prevSupports *bool
	if client.SupportsVolume != nil {
		v := *client.SupportsVolume
		prevSupports = &v
	}
	s.touchDeviceLocked(r.Context(), acct, row.ID,
		deviceCapsJSON(body.Capabilities, prevSupports, client.ReadyForAudio, client.HasCaps), now)
	s.reconcileStationDevicesLocked(r.Context(), acct, now)
	s.refreshPresenceLocked(acct, now)
	s.logConnect("register", row.ID, acct.playback.Epoch, acct.playback.Revision, "ok")
	writeJSON(w, http.StatusOK, deviceRegisterResponse{
		DeviceID: row.ID, ClientID: clientID, Name: row.Name,
		Kind: row.Kind, Epoch: acct.playback.Epoch, Revision: acct.playback.Revision, ServerTime: now,
	})
}

func slicesDeleteDevice(rows []store.Device, id string) []store.Device {
	out := rows[:0]
	for _, row := range rows {
		if row.ID != id {
			out = append(out, row)
		}
	}
	return out
}

func (s *Server) purgeDeviceRuntimeLocked(acct *deviceAccount, deviceID string) {
	for id, c := range acct.clients {
		if c.DeviceID == deviceID {
			delete(acct.clients, id)
		}
	}
	for stream := range acct.streams {
		if stream.deviceID == deviceID {
			stream.cancel()
		}
	}
	delete(acct.volumes, deviceID)
	delete(acct.lastTouch, deviceID)
}

func (s *Server) pruneStaleClientsLocked(acct *deviceAccount, now time.Time) {
	for id, c := range acct.clients {
		if c.streams == 0 && now.Sub(c.LastBeat) > deviceOnlinePlaying {
			delete(acct.clients, id)
		}
	}
}

type deviceHeartbeatBody struct {
	ClientID       string       `json:"clientId"`
	Name           *string      `json:"name"`
	Kind           *string      `json:"kind"`
	Standalone     *bool        `json:"standalone"`
	Mode           string       `json:"mode"`
	AudiblePlaying *bool        `json:"audiblePlaying"`
	Capabilities   deviceCapsIn `json:"capabilities"`
	Epoch          *int64       `json:"epoch"`
	Revision       *int64       `json:"revision"`
}

type deviceHeartbeatResponse struct {
	ServerTime time.Time `json:"serverTime"`
	Epoch      int64     `json:"epoch"`
	Revision   int64     `json:"revision"`
	Fenced     bool      `json:"fenced"`
}

func (s *Server) deviceHeartbeat(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceHeartbeatBody
	if !readJSON(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.ClientID) == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "clientId")
		return
	}
	if deviceLabelError(w, body.Name, body.Kind) {
		return
	}
	if body.Mode != "" && body.Mode != "controller" && body.Mode != "party" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "mode")
		return
	}
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), serverID, userID)
	s.sweepLocked(r.Context(), acct, now)
	client, found := acct.clients[body.ClientID]
	if !found || (client.SupportsStation && client.SessionID != auth.Session.ID) {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	client.LastBeat = now
	client.SessionID = auth.Session.ID
	if body.Mode != "" {
		client.Mode = body.Mode
	}
	if client.Mode == "" {
		client.Mode = "controller"
	}
	if body.AudiblePlaying != nil {
		client.AudiblePlaying = *body.AudiblePlaying
	}
	if body.Capabilities.SupportsVolume != nil {
		v := *body.Capabilities.SupportsVolume
		client.SupportsVolume = &v
		client.HasCaps = true
	}
	if body.Capabilities.ReadyForAudio != nil {
		client.ReadyForAudio = *body.Capabilities.ReadyForAudio
		client.HasCaps = true
	}
	if body.Capabilities.SupportsStation != nil {
		client.SupportsStation = s.devices.stationEnabled && *body.Capabilities.SupportsStation
	}
	s.reconcileStationDevicesLocked(r.Context(), acct, now)
	if tr := acct.transfer; tr != nil && tr.TargetDeviceID == client.DeviceID &&
		(tr.TargetClientID == "" || tr.TargetClientID == client.ID) {
		s.extendTransferProofLocked(acct, now)
	}
	if body.Name != nil || body.Kind != nil || body.Standalone != nil {
		base, kind, _ := parseDeviceLabel(body.Name, body.Kind)
		if body.Name == nil {
			base = ""
		}
		if row, err := s.store.DeviceByID(r.Context(), serverID, userID, client.DeviceID); err == nil && row != nil {
			s.applyClientLabelLocked(r.Context(), acct, row, base, kind, body.Standalone)
		}
	}
	var prevSupports *bool
	if client.SupportsVolume != nil {
		v := *client.SupportsVolume
		prevSupports = &v
	}
	s.touchDeviceLocked(r.Context(), acct, client.DeviceID,
		deviceCapsJSON(body.Capabilities, prevSupports, client.ReadyForAudio, client.HasCaps), now)
	fenced := false
	if client.ID != acct.playback.ActiveClient {
		if client.ClaimedEpoch > 0 && client.ClaimedEpoch < acct.playback.Epoch {
			fenced = true
		}
		if body.Epoch != nil && *body.Epoch > 0 && *body.Epoch < acct.playback.Epoch {
			fenced = true
		}
	}
	s.refreshPresenceLocked(acct, now)
	writeJSON(w, http.StatusOK, deviceHeartbeatResponse{
		ServerTime: now, Epoch: acct.playback.Epoch, Revision: acct.playback.Revision, Fenced: fenced,
	})
}

type deviceUnregisterBody struct {
	ClientID string `json:"clientId"`
}

func (s *Server) deviceUnregister(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceUnregisterBody
	if !readJSON(w, r, &body) {
		return
	}
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	if client, found := acct.clients[body.ClientID]; found && (!client.SupportsStation || client.SessionID == auth.Session.ID) {
		deviceID := client.DeviceID
		for stream := range acct.streams {
			if stream.clientID == body.ClientID {
				stream.cancel()
			}
		}
		delete(acct.clients, body.ClientID)
		s.reconcileStationDevicesLocked(r.Context(), acct, now)
		_ = s.store.TouchDeviceSeen(r.Context(), acct.serverID, acct.userID, deviceID, "", now)
		acct.lastTouch[deviceID] = now
		s.refreshPresenceLocked(acct, now)
		s.logConnect("unregister", deviceID, acct.playback.Epoch, acct.playback.Revision, "ok")
	}
	writeNoContent(w)
}

// devicesForgetSession drops every client/stream bound to an app session. It
// runs when a session is deleted (sign-out, revocation): presence goes away,
// account playback state is deliberately kept (D6: stay, mark away).
func (s *Server) devicesForgetSession(sessionID string) {
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	if len(s.devices.accounts) == 0 {
		return
	}
	now := time.Now().UTC()
	if s.now != nil {
		now = s.now().UTC()
	}
	for _, acct := range s.devices.accounts {
		changed := false
		for id, c := range acct.clients {
			if c.SessionID == sessionID {
				delete(acct.clients, id)
				changed = true
			}
		}
		for stream := range acct.streams {
			// Streams carry no session id; cancel streams of removed clients by
			// checking membership after deletion.
			if stream.clientID != "" {
				if _, ok := acct.clients[stream.clientID]; !ok {
					stream.cancel()
				}
			}
		}
		if changed {
			s.reconcileStationDevicesLocked(context.Background(), acct, now)
			s.refreshPresenceLocked(acct, now)
		}
	}
}

// ---- snapshot ----

func (s *Server) buildSnapshotLocked(ctx context.Context, acct *deviceAccount, you *deviceYouDTO, now time.Time) deviceSnapshotDTO {
	rows, _ := s.store.ListDevices(ctx, acct.serverID, acct.userID)
	callerDevice := ""
	if you != nil {
		callerDevice = you.DeviceID
	}
	devices := make([]deviceDTO, 0, len(rows))
	for _, row := range rows {
		clients := acct.deviceClients(row.ID)
		online := acct.deviceOnline(row.ID, now)
		lastSeen := row.LastSeenAt
		for _, c := range clients {
			if c.LastBeat.After(lastSeen) {
				lastSeen = c.LastBeat
			}
		}
		mode := "controller"
		if acct.deviceParty(row.ID, now) {
			mode = "party"
		} else if acct.playback.ActiveDevice == row.ID && acct.playback.ActiveDevice != "" {
			mode = "player"
			if acct.station != nil {
				mode = deviceStationKind
			}
		}
		var supports *bool
		ready := false
		// Prefer the active client's caps, then any online client, then any.
		pick := func(c *deviceClient) {
			if supports == nil && c.SupportsVolume != nil {
				v := *c.SupportsVolume
				supports = &v
			}
			if c.ReadyForAudio {
				ready = true
			}
		}
		if active := acct.clients[acct.playback.ActiveClient]; active != nil && active.DeviceID == row.ID {
			pick(active)
		}
		for _, c := range clients {
			if acct.clientOnline(c, now) {
				pick(c)
			}
		}
		if supports == nil {
			for _, c := range clients {
				pick(c)
			}
		}
		if len(clients) == 0 && row.CapabilitiesJSON != "" {
			var stored struct {
				SupportsVolume *bool `json:"supportsVolume"`
				ReadyForAudio  bool  `json:"readyForAudio"`
			}
			if json.Unmarshal([]byte(row.CapabilitiesJSON), &stored) == nil {
				supports = stored.SupportsVolume
				ready = stored.ReadyForAudio
			}
		}
		var vol *int
		var volAt *time.Time
		if v, ok := acct.volumes[row.ID]; ok {
			val := v.Value
			vol = &val
			at := v.UpdatedAt
			volAt = &at
		}
		devices = append(devices, deviceDTO{
			ID: row.ID, Name: row.Name,
			Kind: row.Kind, Standalone: row.Standalone,
			ThisDevice: callerDevice != "" && row.ID == callerDevice,
			Online:     online, Away: !online, LastSeenAt: lastSeen,
			IsActivePlayer: acct.playback.ActiveDevice == row.ID && acct.playback.ActiveDevice != "",
			Mode:           mode, Clients: len(clients),
			Capabilities: deviceCapsDTO{SupportsVolume: supports, ReadyForAudio: ready,
				SupportsStation: mode != "party" && acct.stationTarget(row.ID, now) != nil},
			Volume0to100: vol, VolumeUpdatedAt: volAt,
		})
	}
	snap := deviceSnapshotDTO{
		Revision: acct.playback.Revision, Epoch: acct.playback.Epoch, ServerTime: now,
		You: you, ActiveDeviceID: acct.playback.ActiveDevice, ActiveClientID: acct.playback.ActiveClient,
		Devices: devices, Station: acct.station,
	}
	if acct.transfer != nil {
		snap.PendingTransfer = &devicePendingTransferDTO{
			CommandID: acct.transfer.CommandID, TargetDeviceID: acct.transfer.TargetDeviceID,
			PendingEpoch: acct.transfer.PendingEpoch, ExpiresAt: acct.transfer.ExpiresAt,
			Blocked: acct.transfer.Blocked,
		}
	}
	if acct.playback.Epoch > 0 || acct.playback.ActiveDevice != "" || len(acct.queue) > 0 || acct.playback.Revision > 0 {
		snap.Playback = acct.playbackDTO(now)
	}
	return snap
}

func (acct *deviceAccount) playbackDTO(now time.Time) *devicePlaybackDTO {
	queue := make([]deviceQueueDTO, 0, len(acct.queue))
	for _, e := range acct.queue {
		queue = append(queue, deviceQueueDTO{
			EntryID: e.EntryID, TrackID: e.TrackID, Title: e.Title, Subtitle: e.Subtitle,
			DurationMs: e.DurationMs, Source: e.Source,
		})
	}
	var entryID *string
	var duration int64
	if cur := deviceCurrentEntry(acct); cur != nil {
		id := cur.EntryID
		entryID = &id
		duration = cur.DurationMs
	} else if acct.playback.CurrentEntry != "" {
		id := acct.playback.CurrentEntry
		entryID = &id
	}
	var segment *string
	if acct.playback.HistorySegID != "" {
		seg := acct.playback.HistorySegID
		segment = &seg
	}
	repeat := acct.playback.RepeatMode
	if repeat == "" {
		repeat = "off"
	}
	return &devicePlaybackDTO{
		EntryID: entryID, Playing: acct.playback.Playing,
		PositionMs: acct.playback.PositionMs, AnchoredAt: acct.playback.AnchoredAt, ServerTime: now,
		DurationMs: duration, Shuffle: acct.playback.Shuffle, Repeat: repeat,
		AutoplayContinuation: acct.playback.Autoplay, Ended: acct.playback.Ended,
		HistorySegmentID: segment, Queue: queue, Context: acct.context,
	}
}

func (s *Server) deviceSnapshot(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	_ = s.store.PruneDevicesSeenBefore(r.Context(), acct.serverID, acct.userID, now.Add(-deviceRetention))
	var you *deviceYouDTO
	if cid := strings.TrimSpace(r.URL.Query().Get("clientId")); cid != "" {
		if c, found := acct.clients[cid]; found && (!c.SupportsStation || c.SessionID == auth.Session.ID) {
			you = &deviceYouDTO{DeviceID: c.DeviceID, ClientID: c.ID}
		}
	}
	writeJSON(w, http.StatusOK, s.buildSnapshotLocked(r.Context(), acct, you, now))
}

func (s *Server) deviceForget(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	deviceID := r.PathValue("deviceID")
	now := s.now().UTC()
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	acct := s.hubAccountLocked(r.Context(), auth.Session.ServerID, auth.Session.UserID)
	s.sweepLocked(r.Context(), acct, now)
	row, err := s.store.DeviceByID(r.Context(), acct.serverID, acct.userID, deviceID)
	if err != nil || row == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	// A device can never forget itself: when the caller's own session holds
	// a live client on the target row, forgetting it would strand the
	// acting tab without an identity (it would heartbeat 404 forever).
	// Another session of the same account may still forget this device.
	for _, c := range acct.clients {
		if c.DeviceID == deviceID && c.SessionID == auth.Session.ID {
			writeAPIError(w, http.StatusForbidden, "forbidden", "This device can't be forgotten here.", 0, "")
			return
		}
	}
	wasActive := acct.playback.ActiveDevice == deviceID
	projected := acct.projectedPosition(now)
	// A pending transfer to the forgotten device aborts; the old player stays.
	if acct.transfer != nil && acct.transfer.TargetDeviceID == deviceID {
		s.settleCommandLocked(r.Context(), acct, acct.transfer.CommandID, "failed", "device_forgotten", 0, now)
		acct.transfer = nil
	}
	_ = s.store.DeleteDevice(r.Context(), acct.serverID, acct.userID, deviceID)
	s.purgeDeviceRuntimeLocked(acct, deviceID)
	if wasActive {
		if acct.station != nil {
			s.clearStationLocked(r.Context(), acct, now)
			s.refreshPresenceLocked(acct, now)
			writeNoContent(w)
			return
		}
		acct.playback.Epoch++
		acct.playback.Revision++
		acct.playback.ActiveDevice = ""
		acct.playback.ActiveClient = ""
		acct.playback.Playing = false
		acct.playback.PositionMs = projected
		acct.playback.AnchoredAt = now
		acct.playback.Ended = false
		s.persistLocked(r.Context(), acct, now)
		s.broadcastRevisionLocked(acct)
	}
	s.refreshPresenceLocked(acct, now)
	s.logConnect("forget", deviceID, acct.playback.Epoch, acct.playback.Revision, "ok")
	writeNoContent(w)
}

// ---- claim ----

type deviceQueueEntryIn struct {
	EntryID    string `json:"entryId"`
	TrackID    string `json:"trackId"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	DurationMs int64  `json:"durationMs"`
	Source     string `json:"source"`
}

type deviceClaimBody struct {
	ClientID             string               `json:"clientId"`
	Mode                 string               `json:"mode"`
	Playing              *bool                `json:"playing"`
	PositionMs           *int64               `json:"positionMs"`
	Queue                []deviceQueueEntryIn `json:"queue"`
	HasQueue             bool                 `json:"-"`
	CurrentEntryID       *string              `json:"currentEntryId"`
	Shuffle              *bool                `json:"shuffle"`
	Repeat               *string              `json:"repeat"`
	AutoplayContinuation *bool                `json:"autoplayContinuation"`
	Context              *deviceContext       `json:"context"`
	BaseEpoch            *int64               `json:"baseEpoch"`
	Station              *deviceStationIn     `json:"station"`
}

type deviceClaimResponse struct {
	Epoch          int64                `json:"epoch"`
	Revision       int64                `json:"revision"`
	ServerTime     time.Time            `json:"serverTime"`
	ActiveDeviceID string               `json:"activeDeviceId"`
	ActiveClientID string               `json:"activeClientId"`
	Playback       *devicePlaybackDTO   `json:"playback"`
	Station        *deviceStationIntent `json:"station,omitempty"`
}

// sanitizeQueueIn converts client entries to stored entries: validates ids,
// cleans display strings, mints missing entryIds, assigns Seq by index
// (continuing after nextSeq). Returns nil,false on a malformed entry.
func sanitizeQueueIn(in []deviceQueueEntryIn, nextSeq int64) ([]deviceQueueEntry, bool) {
	if len(in) > deviceQueueMax {
		return nil, false
	}
	out := make([]deviceQueueEntry, 0, len(in))
	for i, e := range in {
		if !catalog.ValidID(e.TrackID) {
			return nil, false
		}
		entryID := strings.TrimSpace(e.EntryID)
		if entryID == "" {
			entryID = "ent_" + randomToken(12)
		} else if !deviceIDRe.MatchString(entryID) {
			return nil, false
		}
		duration := e.DurationMs
		if duration < 0 {
			duration = 0
		}
		if duration > maxPlaybackPositionMs {
			return nil, false
		}
		source := cleanDeviceComponent(e.Source)
		if len([]rune(source)) > 16 {
			source = ""
		}
		out = append(out, deviceQueueEntry{
			EntryID: entryID, TrackID: e.TrackID,
			Title: cleanDeviceComponent(e.Title), Subtitle: cleanDeviceComponent(e.Subtitle),
			DurationMs: duration, Source: source, Seq: nextSeq + int64(i) + 1,
		})
	}
	return out, true
}

var playContextKinds = map[string]bool{
	"album": true, "playlist": true, "search": true, "shelf": true, "songs": true,
	"liked": true, "artist": true, "genre": true, "download": true, "similar": true, "queue": true,
}

func cleanPlayContextHref(raw string) string {
	href := strings.TrimSpace(raw)
	if href == "" || len([]rune(href)) > deviceComponentMax {
		return ""
	}
	if !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") || strings.Contains(href, "\\") {
		return ""
	}
	for _, char := range href {
		if !partyNameRuneAllowed(char) || unicode.IsSpace(char) {
			return ""
		}
	}
	parsed, err := url.Parse(href)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Scheme != "" {
		return ""
	}
	return href
}

// sanitizeDeviceContext is the single play-context sanitizer for Devices and
// Party: an allowlisted kind, a bounded opaque id, a bounded display title, and
// a root-relative app href only.
func sanitizeDeviceContext(in *deviceContext) *deviceContext {
	if in == nil {
		return nil
	}
	kind := cleanDeviceComponent(in.Kind)
	if !playContextKinds[kind] {
		return nil
	}
	out := &deviceContext{
		Kind: kind, ID: strings.TrimSpace(in.ID),
		Title: cleanDeviceComponent(in.Title), Href: cleanPlayContextHref(in.Href),
	}
	if len([]rune(out.ID)) > 128 || (out.ID != "" && !deviceIDRe.MatchString(out.ID)) {
		out.ID = ""
	}
	return out
}

// resolveQueueVisibility checks entries against the caller's live projection
// (the Party visibility path). strict=true rejects the whole list on the
// first invisible track; strict=false filters invisible entries out. It
// writes the HTTP error itself and returns ok=false when it did.
func (s *Server) resolveQueueVisibility(w http.ResponseWriter, r *http.Request, auth *sessionAuth,
	entries []deviceQueueEntry, strict bool) ([]deviceQueueEntry, bool) {
	if len(entries) == 0 {
		return entries, true
	}
	partyEntries := make([]partyEntry, 0, len(entries))
	for _, e := range entries {
		partyEntries = append(partyEntries, partyEntry{trackID: e.TrackID})
	}
	ctx, cancel := context.WithTimeout(r.Context(), partyCheckTimeout)
	defer cancel()
	tracks, err := s.partyVisibleTracks(ctx, auth, partyEntries)
	if err != nil {
		s.handlePartyTracksError(w, auth, err)
		return nil, false
	}
	out := make([]deviceQueueEntry, 0, len(entries))
	for _, e := range entries {
		t := tracks[e.TrackID]
		if t.dto == nil || t.track == nil {
			if strict {
				writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "trackId")
				return nil, false
			}
			continue
		}
		e.Title = t.dto.Title
		e.Subtitle = strings.Join(nonEmpty(t.track.ArtistName, t.track.AlbumTitle), " · ")
		if e.DurationMs == 0 {
			e.DurationMs = t.durationMs
		}
		if e.DurationMs == 0 {
			e.DurationMs = t.track.DurationMs
		}
		out = append(out, e)
	}
	return out, true
}

func (s *Server) deviceClaim(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	var body deviceClaimBody
	// Raw presence of "queue" matters (replace with an empty queue clears).
	var raw map[string]json.RawMessage
	if !readJSON(w, r, &body) {
		return
	}
	// Re-read is impossible (body consumed); presence was captured by the
	// caller-side decode below via a second pass is not available, so treat a
	// nil Queue as absent and an explicit empty list as present-but-empty is
	// indistinguishable — clients send the full queue on replace.
	_ = raw
	mode := body.Mode
	if mode == "" {
		mode = "adopt"
	}
	if mode != "adopt" && mode != "replace" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "mode")
		return
	}
	if station := body.Station; station != nil && (!station.valid() || *station.Playing || mode != "adopt" ||
		body.Queue != nil || body.CurrentEntryID != nil || body.PositionMs != nil || body.Playing != nil ||
		body.Context != nil || body.Shuffle != nil || body.Repeat != nil || body.AutoplayContinuation != nil) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the station selection.", 0, "station")
		return
	}
	if strings.TrimSpace(body.ClientID) == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "clientId")
		return
	}
	if body.Repeat != nil && *body.Repeat != "off" && *body.Repeat != "all" && *body.Repeat != "one" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "repeat")
		return
	}
	if body.PositionMs != nil && *body.PositionMs < 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_range", "Check the request.", 0, "positionMs")
		return
	}
	now := s.now().UTC()
	serverID, userID := auth.Session.ServerID, auth.Session.UserID

	// Resolve queue visibility before touching hub state (network I/O).
	var resolvedQueue []deviceQueueEntry
	queueSupplied := body.Queue != nil
	if mode == "replace" && queueSupplied {
		sanitized, valid := sanitizeQueueIn(body.Queue, 0)
		if !valid {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the queue.", 0, "queue")
			return
		}
		resolved, visible := s.resolveQueueVisibility(w, r, auth, sanitized, true)
		if !visible {
			return
		}
		resolvedQueue = resolved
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
	client.LastBeat = now
	client.SessionID = auth.Session.ID
	if client.Mode == "party" {
		writeAPIError(w, http.StatusConflict, "device_in_party", "This device is playing in a room.", 0, "")
		return
	}
	if body.Station != nil {
		s.claimStationLocked(w, r, acct, client, &body, now)
		return
	}
	prevEntry := acct.playback.CurrentEntry
	prevPosition := acct.projectedPosition(now)
	oldDevice, oldClient := acct.playback.ActiveDevice, acct.playback.ActiveClient
	// A claim moves the epoch, so any pending transfer minted from the old
	// epoch is dead: abort it (its target fences itself on the abort command
	// the settle path... the target simply never commits).
	if acct.transfer != nil {
		s.settleCommandLocked(r.Context(), acct, acct.transfer.CommandID, "failed", "stale_epoch", acct.playback.Revision, now)
		acct.transfer = nil
	}

	// Determine the queue this claim installs.
	newQueue := acct.queue
	if mode == "replace" && queueSupplied {
		// Re-stamp Seq in submission order over the account mint.
		for i := range resolvedQueue {
			acct.seqNext++
			resolvedQueue[i].Seq = acct.seqNext
		}
		newQueue = resolvedQueue
	}
	// Current entry resolution.
	current := ""
	if body.CurrentEntryID != nil {
		current = *body.CurrentEntryID
		if current != "" && deviceEntryIndex(newQueue, current) < 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "currentEntryId")
			return
		}
	} else if mode == "replace" && queueSupplied {
		if len(newQueue) > 0 {
			current = newQueue[0].EntryID
		}
	} else {
		current = prevEntry
		if current != "" && deviceEntryIndex(newQueue, current) < 0 {
			current = ""
		}
	}

	acct.playback.Epoch++
	acct.playback.Revision++
	wasStation := acct.station != nil
	acct.station = nil
	acct.playback.ActiveDevice = client.DeviceID
	acct.playback.ActiveClient = client.ID
	client.ClaimedEpoch = acct.playback.Epoch
	acct.queue = newQueue
	acct.playback.CurrentEntry = current
	// Position: explicit wins; same entry keeps the projection; else 0.
	switch {
	case body.PositionMs != nil:
		acct.playback.PositionMs = *body.PositionMs
	case current != "" && current == prevEntry:
		acct.playback.PositionMs = prevPosition
	default:
		acct.playback.PositionMs = 0
	}
	if cur := deviceCurrentEntry(acct); cur != nil && cur.DurationMs > 0 && acct.playback.PositionMs > cur.DurationMs {
		acct.playback.PositionMs = cur.DurationMs
	}
	if body.Playing != nil {
		acct.playback.Playing = *body.Playing
	} else if mode == "replace" {
		acct.playback.Playing = false
	}
	acct.playback.AnchoredAt = now
	acct.playback.Ended = false
	if body.Shuffle != nil {
		acct.playback.Shuffle = *body.Shuffle
	}
	if body.Repeat != nil {
		acct.playback.RepeatMode = *body.Repeat
	}
	if body.AutoplayContinuation != nil {
		acct.playback.Autoplay = *body.AutoplayContinuation
	}
	if body.Context != nil {
		acct.context = sanitizeDeviceContext(body.Context)
	}
	// History segment: mint on a fresh audible listen of a different entry.
	playing := acct.playback.Playing
	if current != "" && playing && (acct.playback.HistorySegID == "" || (mode == "replace" && current != prevEntry)) {
		acct.playback.HistorySegID = "seg_" + randomToken(12)
	}
	if current == "" {
		acct.playback.Playing = false
	}
	s.persistLocked(r.Context(), acct, now)
	// Fence the previous player before the claimant starts audio.
	if oldClient != "" && oldClient != client.ID {
		reason := "taken_over"
		if oldDevice == client.DeviceID {
			reason = "replaced_client"
		}
		if wasStation {
			s.dispatchClientFenceLocked(acct, oldDevice, oldClient, acct.playback.Epoch, reason, client.DeviceID)
		} else {
			s.dispatchFenceLocked(acct, oldDevice, acct.playback.Epoch, reason, client.DeviceID)
		}
	}
	s.broadcastRevisionLocked(acct)
	s.refreshPresenceLocked(acct, now)
	s.logConnect("claim", client.DeviceID, acct.playback.Epoch, acct.playback.Revision, mode)
	writeJSON(w, http.StatusOK, deviceClaimResponse{
		Epoch: acct.playback.Epoch, Revision: acct.playback.Revision, ServerTime: now,
		ActiveDeviceID: acct.playback.ActiveDevice, ActiveClientID: acct.playback.ActiveClient,
		Playback: acct.playbackDTO(now),
	})
}
