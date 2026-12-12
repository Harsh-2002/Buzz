package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// Devices ("Play on"): one active player per account, every other signed-in
// device a controller. The server owns queue/current/anchor/flags; the player
// owns the audible element and confirms transport. See docs/API.md
// "Devices (Play on)" for the contract this implements.
const (
	deviceMaxRows        = 16
	deviceMaxClients     = 4
	deviceMaxStreamsAcct = 8
	deviceMaxStreamsProc = 64
	deviceRetention      = 7 * 24 * time.Hour
	// A brand-new registration forgets an away row with the same derived
	// label+kind unseen for at least this long (cleared storage / a fresh
	// profile recreating the same device). See docs/ARCHITECTURE.md.
	deviceGhostAge        = 24 * time.Hour
	deviceOnlineWindow    = 45 * time.Second
	deviceOnlinePlaying   = 90 * time.Second
	deviceSeenTouch       = 5 * time.Minute
	deviceQueueMax        = 500
	deviceQueueMaxBytes   = 64 << 10
	deviceAckTimeout      = 5 * time.Second
	deviceProofTimeout    = 10 * time.Second
	deviceTransferWindow  = 30 * time.Second
	deviceCmdPerAcctMin   = 60
	deviceCmdPerDeviceMin = 20
	deviceEventsPerMin    = 12
	deviceStreamBuffer    = 64
	deviceLogKeep         = 1000
	deviceLogMaxAge       = 24 * time.Hour
	deviceMaxNameRunes    = 40
	deviceComponentMax    = 200
)

var (
	deviceBrowserKeyRe = regexp.MustCompile(`^[A-Za-z0-9._-]{8,128}$`)
	deviceIDRe         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

type deviceHub struct {
	mu             sync.Mutex
	accounts       map[string]*deviceAccount
	totalStreams   int
	stationEnabled bool
}

type deviceAccount struct {
	serverID string
	userID   string

	playback store.AccountPlayback
	queue    []deviceQueueEntry
	context  *deviceContext
	station  *deviceStationIntent

	clients  map[string]*deviceClient // by clientId
	streams  map[*deviceStream]struct{}
	pending  map[string]*deviceCommand
	transfer *deviceTransfer

	presence        uint64
	lastPrune       time.Time
	presenceDevices map[string]devicePresence
	volumes         map[string]deviceVolume
	lastTouch       map[string]time.Time // deviceId -> persisted last-seen touch
	seqNext         int64
}

type deviceClient struct {
	ID              string
	DeviceID        string
	SessionID       string
	Mode            string // controller | party
	SupportsVolume  *bool
	ReadyForAudio   bool
	SupportsStation bool
	HasCaps         bool
	AudiblePlaying  bool
	LastBeat        time.Time
	ClaimedEpoch    int64
	streams         int
}

type deviceStream struct {
	ch       chan string
	deviceID string
	clientID string
	cancel   context.CancelFunc
}

type deviceCommand struct {
	CommandID       string
	Kind            string
	TargetDeviceID  string
	TargetClientID  string
	IssuedBy        string
	BaseEpoch       int64
	BaseRevision    int64
	Epoch           int64 // epoch the command belongs to (pendingEpoch for transfer)
	AppliedRevision int64 // revision minted by a server-applied command
	ExpiresAt       time.Time
	AckDeadline     time.Time
}

type deviceTransfer struct {
	CommandID      string
	TargetDeviceID string
	TargetClientID string // assigned at dispatch for station transfers
	OldDeviceID    string
	OldClientID    string
	PendingEpoch   int64
	Play           bool
	PositionMs     int64
	ExpiresAt      time.Time
	ProofDeadline  time.Time
	Blocked        bool
	Station        *deviceStationIntent
}

type deviceVolume struct {
	Value     int
	UpdatedAt time.Time
}

// deviceQueueEntry is the stored thin queue entry. Seq is the account order
// mint (used to restore order on unshuffle) and is never sent to clients.
type deviceQueueEntry struct {
	EntryID    string `json:"entryId"`
	TrackID    string `json:"trackId"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	DurationMs int64  `json:"durationMs"`
	Source     string `json:"source"`
	Seq        int64  `json:"seq"`
}

type deviceContext struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
	Href  string `json:"href"`
}

// ---- DTOs ----

type deviceCapsDTO struct {
	SupportsVolume  *bool `json:"supportsVolume"`
	ReadyForAudio   bool  `json:"readyForAudio"`
	SupportsStation bool  `json:"supportsStation,omitempty"`
}

type deviceDTO struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Kind            string        `json:"kind"`
	Standalone      bool          `json:"standalone"`
	ThisDevice      bool          `json:"thisDevice"`
	Online          bool          `json:"online"`
	Away            bool          `json:"away"`
	LastSeenAt      time.Time     `json:"lastSeenAt"`
	IsActivePlayer  bool          `json:"isActivePlayer"`
	Mode            string        `json:"mode"`
	Clients         int           `json:"clients"`
	Capabilities    deviceCapsDTO `json:"capabilities"`
	Volume0to100    *int          `json:"volume0to100"`
	VolumeUpdatedAt *time.Time    `json:"volumeUpdatedAt"`
}

type deviceQueueDTO struct {
	EntryID    string `json:"entryId"`
	TrackID    string `json:"trackId"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	DurationMs int64  `json:"durationMs"`
	Source     string `json:"source"`
}

type devicePlaybackDTO struct {
	EntryID *string `json:"entryId"`
	Playing bool    `json:"playing"`
	// PositionMs is measured at AnchoredAt (never pre-advanced): clients
	// project it forward with ServerTime while Playing. ServerTime is the
	// server clock when this record was built.
	PositionMs           int64            `json:"positionMs"`
	AnchoredAt           time.Time        `json:"anchoredAt"`
	ServerTime           time.Time        `json:"serverTime"`
	DurationMs           int64            `json:"durationMs"`
	Shuffle              bool             `json:"shuffle"`
	Repeat               string           `json:"repeat"`
	AutoplayContinuation bool             `json:"autoplayContinuation"`
	Ended                bool             `json:"ended"`
	HistorySegmentID     *string          `json:"historySegmentId"`
	Queue                []deviceQueueDTO `json:"queue"`
	Context              *deviceContext   `json:"context"`
}

type deviceYouDTO struct {
	DeviceID string `json:"deviceId"`
	ClientID string `json:"clientId"`
}

type devicePendingTransferDTO struct {
	CommandID      string    `json:"commandId"`
	TargetDeviceID string    `json:"targetDeviceId"`
	PendingEpoch   int64     `json:"pendingEpoch"`
	ExpiresAt      time.Time `json:"expiresAt"`
	Blocked        bool      `json:"blocked"`
}

type deviceSnapshotDTO struct {
	Revision        int64                     `json:"revision"`
	Epoch           int64                     `json:"epoch"`
	ServerTime      time.Time                 `json:"serverTime"`
	You             *deviceYouDTO             `json:"you"`
	ActiveDeviceID  string                    `json:"activeDeviceId"`
	ActiveClientID  string                    `json:"activeClientId"`
	PendingTransfer *devicePendingTransferDTO `json:"pendingTransfer"`
	Devices         []deviceDTO               `json:"devices"`
	Playback        *devicePlaybackDTO        `json:"playback"`
	Station         *deviceStationIntent      `json:"station,omitempty"`
}

func (s *Server) registerDeviceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/devices/register", s.deviceRegister)
	mux.HandleFunc("POST /api/v1/devices/me/heartbeat", s.deviceHeartbeat)
	mux.HandleFunc("POST /api/v1/devices/me/unregister", s.deviceUnregister)
	mux.HandleFunc("GET /api/v1/devices", s.deviceSnapshot)
	mux.HandleFunc("GET /api/v1/devices/me/events", s.deviceEvents)
	mux.HandleFunc("POST /api/v1/devices/me/claim", s.deviceClaim)
	mux.HandleFunc("POST /api/v1/devices/me/state", s.deviceState)
	mux.HandleFunc("POST /api/v1/devices/me/command-result", s.deviceCommandResult)
	mux.HandleFunc("POST /api/v1/devices/commands", s.deviceCommandDispatch)
	mux.HandleFunc("GET /api/v1/devices/commands/{commandID}", s.deviceCommandPoll)
	mux.HandleFunc("POST /api/v1/devices/commands/{commandID}/cancel", s.deviceCommandCancel)
	mux.HandleFunc("POST /api/v1/devices/transfer", s.deviceTransferCreate)
	mux.HandleFunc("DELETE /api/v1/devices/{deviceID}", s.deviceForget)
}

func deviceAccountKey(serverID, userID string) string { return serverID + "\x00" + userID }

func (s *Server) hubAccountLocked(ctx context.Context, serverID, userID string) *deviceAccount {
	if s.devices.accounts == nil {
		s.devices.accounts = make(map[string]*deviceAccount)
	}
	key := deviceAccountKey(serverID, userID)
	if acct, ok := s.devices.accounts[key]; ok {
		return acct
	}
	acct := &deviceAccount{
		serverID: serverID, userID: userID,
		clients: make(map[string]*deviceClient), streams: make(map[*deviceStream]struct{}),
		pending: make(map[string]*deviceCommand), presenceDevices: make(map[string]devicePresence),
		volumes: make(map[string]deviceVolume), lastTouch: make(map[string]time.Time),
	}
	row, err := s.store.GetAccountPlayback(ctx, serverID, userID)
	if err == nil && row != nil {
		acct.playback = *row
		if row.QueueJSON != "" {
			var queue []deviceQueueEntry
			if json.Unmarshal([]byte(row.QueueJSON), &queue) == nil {
				acct.queue = queue
				for _, e := range queue {
					if e.Seq > acct.seqNext {
						acct.seqNext = e.Seq
					}
				}
			}
		}
		if row.ContextJSON != "" {
			var dc deviceContext
			if json.Unmarshal([]byte(row.ContextJSON), &dc) == nil && (dc.Kind != "" || dc.ID != "") {
				cp := dc
				acct.context = &cp
			}
		}
	} else {
		acct.playback = store.AccountPlayback{
			ServerID: serverID, UserID: userID, RepeatMode: "off", Autoplay: true,
		}
	}
	if acct.playback.RepeatMode == "" {
		acct.playback.RepeatMode = "off"
	}
	s.devices.accounts[key] = acct
	return acct
}

// persistLocked writes the account playback row. Caller holds hub lock.
func (s *Server) persistLocked(ctx context.Context, acct *deviceAccount, now time.Time) {
	p := acct.playback
	p.ServerID, p.UserID = acct.serverID, acct.userID
	queueJSON, _ := json.Marshal(acct.queue)
	if acct.queue == nil {
		queueJSON = []byte("[]")
	}
	p.QueueJSON = string(queueJSON)
	if acct.context == nil {
		p.ContextJSON = ""
	} else {
		data, _ := json.Marshal(*acct.context)
		p.ContextJSON = string(data)
	}
	p.UpdatedAt = now
	acct.playback = p
	if acct.station != nil {
		// The station lease is ephemeral. Save the parked personal queue as
		// idle so a restart cannot present the station tab as its player.
		p.ActiveDevice = ""
		p.ActiveClient = ""
	}
	if err := s.store.SaveAccountPlayback(ctx, p); err != nil && s.logger != nil {
		s.logger.Warn("connect.playback.save_failed")
	}
}

func deviceEntryIndex(queue []deviceQueueEntry, entryID string) int {
	return slices.IndexFunc(queue, func(e deviceQueueEntry) bool { return e.EntryID == entryID })
}

func deviceCurrentEntry(acct *deviceAccount) *deviceQueueEntry {
	if acct.playback.CurrentEntry == "" {
		return nil
	}
	if idx := deviceEntryIndex(acct.queue, acct.playback.CurrentEntry); idx >= 0 {
		return &acct.queue[idx]
	}
	return nil
}

func (acct *deviceAccount) projectedPosition(now time.Time) int64 {
	pos := acct.playback.PositionMs
	if acct.playback.Playing && !acct.playback.AnchoredAt.IsZero() {
		pos += now.Sub(acct.playback.AnchoredAt).Milliseconds()
	}
	if pos < 0 {
		pos = 0
	}
	if cur := deviceCurrentEntry(acct); cur != nil && cur.DurationMs > 0 && pos > cur.DurationMs {
		pos = cur.DurationMs
	}
	return pos
}

func (acct *deviceAccount) clientOnline(c *deviceClient, now time.Time) bool {
	if c == nil {
		return false
	}
	window := deviceOnlineWindow
	if c.AudiblePlaying {
		window = deviceOnlinePlaying
	}
	return !c.LastBeat.IsZero() && now.Sub(c.LastBeat) <= window
}

func (acct *deviceAccount) deviceOnline(deviceID string, now time.Time) bool {
	for _, c := range acct.clients {
		if c.DeviceID == deviceID && acct.clientOnline(c, now) {
			return true
		}
	}
	return false
}

// deviceParty reports whether any online client of the device is in a Party
// room (mode reported by the client under its audio lease).
func (acct *deviceAccount) deviceParty(deviceID string, now time.Time) bool {
	for _, c := range acct.clients {
		if c.DeviceID == deviceID && c.Mode == "party" && acct.clientOnline(c, now) {
			return true
		}
	}
	return false
}

func (acct *deviceAccount) deviceClients(deviceID string) []*deviceClient {
	var out []*deviceClient
	for _, c := range acct.clients {
		if c.DeviceID == deviceID {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b *deviceClient) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func (acct *deviceAccount) callerDeviceID(sessionID string) string {
	var ids []string
	for _, c := range acct.clients {
		if c.SessionID == sessionID {
			ids = append(ids, c.DeviceID)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	slices.Sort(ids)
	return ids[0]
}

// ---- frame helpers (enqueue only; never block under the hub lock) ----

func (s *Server) enqueueLocked(acct *deviceAccount, frame string, onlyDevice string) {
	s.enqueueDeviceClientLocked(acct, frame, onlyDevice, "")
}

func (s *Server) enqueueDeviceClientLocked(acct *deviceAccount, frame, onlyDevice, onlyClient string) {
	for stream := range acct.streams {
		if (onlyDevice != "" && stream.deviceID != onlyDevice) || (onlyClient != "" && stream.clientID != onlyClient) {
			continue
		}
		select {
		case stream.ch <- frame:
		default:
			// A full buffer means a stuck client; closing forces its reconnect
			// through a fresh snapshot instead of silently dropping events.
			stream.cancel()
		}
	}
}

func deviceRevisionFrame(revision int64) string {
	return fmt.Sprintf("event: revision\ndata: %d\n\n", revision)
}

func devicePresenceFrame(n uint64) string {
	return fmt.Sprintf("event: presence\ndata: %d\n\n", n)
}

func (s *Server) broadcastRevisionLocked(acct *deviceAccount) {
	s.enqueueLocked(acct, deviceRevisionFrame(acct.playback.Revision), "")
}

type devicePresence struct {
	party           bool
	supportsStation bool
}

func (s *Server) refreshPresenceLocked(acct *deviceAccount, now time.Time) {
	seen := make(map[string]devicePresence)
	for _, c := range acct.clients {
		if acct.clientOnline(c, now) {
			status := seen[c.DeviceID]
			status.party = status.party || c.Mode == "party"
			status.supportsStation = status.supportsStation || c.SupportsStation
			seen[c.DeviceID] = status
		}
	}
	if !maps.Equal(acct.presenceDevices, seen) {
		acct.presenceDevices = seen
		acct.presence++
		s.enqueueLocked(acct, devicePresenceFrame(acct.presence), "")
	}
}

func (s *Server) logConnect(event, deviceID string, epoch, revision int64, result string) {
	if s.logger == nil {
		return
	}
	s.logger.Info("connect."+event, "device", deviceID, "epoch", epoch, "revision", revision, "result", result)
}

// ---- naming ----

func deviceValidName(raw string) (string, bool) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > deviceMaxNameRunes {
		return "", false
	}
	for _, char := range name {
		if !partyNameRuneAllowed(char) {
			return "", false
		}
	}
	return name, true
}

func deviceDisplayName(base string, ordinal int64) string {
	if ordinal <= 1 {
		return base
	}
	return fmt.Sprintf("%s (%d)", base, ordinal)
}

// lowestOrdinalLocked returns the lowest ordinal >=1 not used by another row
// of this account with the same base name (excluding excludeID).
func lowestOrdinalLocked(rows []store.Device, base, excludeID string) int64 {
	used := make(map[int64]bool)
	for _, r := range rows {
		if r.ID == excludeID {
			continue
		}
		rowBase := r.BaseName
		if rowBase == "" {
			rowBase = r.Name
		}
		if rowBase == base {
			ord := r.NameOrdinal
			if ord < 1 {
				ord = 1
			}
			used[ord] = true
		}
	}
	for ord := int64(1); ; ord++ {
		if !used[ord] {
			return ord
		}
	}
}

func deviceValidKind(kind string) bool {
	switch kind {
	case "phone", "tablet", "computer":
		return true
	}
	return false
}

func cleanDeviceComponent(raw string) string {
	var b strings.Builder
	for _, char := range raw {
		if partyNameRuneAllowed(char) {
			b.WriteRune(char)
		}
	}
	name := strings.TrimSpace(b.String())
	runes := []rune(name)
	if len(runes) > deviceComponentMax {
		name = string(runes[:deviceComponentMax])
	}
	return name
}
