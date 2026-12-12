package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Device is one registered browser profile for an account. The browser key is
// stored only as its SHA-256 (browser_key_hash); the raw music.deviceId never
// reaches the database. Names are purely client-derived (baseName + ordinal);
// the legacy name_custom column is retained for additive-only migrations but
// is never read for naming and never written with a custom value (see
// docs/OPERATIONS.md).
type Device struct {
	ID               string
	ServerID         string
	UserID           string
	BrowserKeyHash   string
	Name             string
	BaseName         string
	NameOrdinal      int64
	Kind             string
	Standalone       bool
	CapabilitiesJSON string
	CreatedAt        time.Time
	LastSeenAt       time.Time
}

// AccountPlayback is the persisted account playback authority for Devices.
// QueueJSON holds the server queue (thin entries); ContextJSON the sanitized
// play context (” when none).
type AccountPlayback struct {
	ServerID     string
	UserID       string
	Epoch        int64
	Revision     int64
	ActiveDevice string
	ActiveClient string
	HistorySegID string
	QueueJSON    string
	CurrentEntry string
	Playing      bool
	PositionMs   int64
	AnchoredAt   time.Time
	Shuffle      bool
	RepeatMode   string
	Autoplay     bool
	ContextJSON  string
	Ended        bool
	UpdatedAt    time.Time
}

// CommandLog is the idempotency log: one row per (account, commandId).
type CommandLog struct {
	ServerID        string
	UserID          string
	CommandID       string
	TargetDeviceID  string
	Kind            string
	Status          string
	Reason          string
	BaseEpoch       int64
	BaseRevision    int64
	AppliedRevision int64
	CreatedAt       time.Time
	ExpiresAt       time.Time
	SettledAt       time.Time
}

func scanDevice(row interface{ Scan(...any) error }) (*Device, error) {
	var d Device
	var created, seen int64
	var caps sql.NullString
	var legacyCustom, standalone int
	// legacyCustom is scanned only to consume the retained column; its value
	// is deliberately discarded — names are derived, never custom.
	err := row.Scan(&d.ID, &d.ServerID, &d.UserID, &d.BrowserKeyHash, &d.Name, &d.BaseName, &legacyCustom,
		&d.NameOrdinal, &d.Kind, &standalone, &caps, &created, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = legacyCustom
	d.Standalone = standalone != 0
	d.CapabilitiesJSON = caps.String
	d.CreatedAt = fromMillis(created)
	d.LastSeenAt = fromMillis(seen)
	return &d, nil
}

const deviceColumns = `id, server_id, user_id, browser_key_hash, name, base_name, name_custom, name_ordinal, kind, standalone, capabilities_json, created_at, last_seen_at`

func (s *Store) DeviceByBrowserKey(ctx context.Context, serverID, userID, hash string) (*Device, error) {
	return scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+`
		FROM devices WHERE server_id = ? AND user_id = ? AND browser_key_hash = ?`, serverID, userID, hash))
}

func (s *Store) DeviceByID(ctx context.Context, serverID, userID, id string) (*Device, error) {
	return scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+`
		FROM devices WHERE server_id = ? AND user_id = ? AND id = ?`, serverID, userID, id))
}

func (s *Store) ListDevices(ctx context.Context, serverID, userID string) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceColumns+`
		FROM devices WHERE server_id = ? AND user_id = ? ORDER BY created_at ASC, id ASC`, serverID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) InsertDevice(ctx context.Context, d Device) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO devices
		(id, server_id, user_id, browser_key_hash, name, base_name, name_custom, name_ordinal, kind,
		 standalone, capabilities_json, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.ServerID, d.UserID, d.BrowserKeyHash, d.Name, d.BaseName, 0,
		d.NameOrdinal, d.Kind, boolInt(d.Standalone), d.CapabilitiesJSON,
		nowMillis(d.CreatedAt), nowMillis(d.LastSeenAt))
	return err
}

// UpdateDeviceLabel stores the latest client-derived label for a device. The
// effective display name is recomputed by the caller (the ordinal rule lives
// in the API layer). It also clears the legacy name_custom column, so a row
// renamed by an older build reverts to its derived name on re-registration.
func (s *Store) UpdateDeviceLabel(ctx context.Context, serverID, userID, id, name, baseName string,
	ordinal int64, kind string, standalone bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET name = ?, base_name = ?, name_custom = 0,
		name_ordinal = ?, kind = ?, standalone = ? WHERE server_id = ? AND user_id = ? AND id = ?`,
		name, baseName, ordinal, kind, boolInt(standalone), serverID, userID, id)
	return err
}

// TouchDeviceSeen updates last_seen_at (and the stored capabilities when
// capsJSON is non-empty). Callers throttle it to at most once per 5 minutes.
func (s *Store) TouchDeviceSeen(ctx context.Context, serverID, userID, id, capsJSON string, at time.Time) error {
	if capsJSON != "" {
		_, err := s.db.ExecContext(ctx, `UPDATE devices SET last_seen_at = ?, capabilities_json = ?
			WHERE server_id = ? AND user_id = ? AND id = ?`, nowMillis(at), capsJSON, serverID, userID, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE devices SET last_seen_at = ?
		WHERE server_id = ? AND user_id = ? AND id = ?`, nowMillis(at), serverID, userID, id)
	return err
}

func (s *Store) DeleteDevice(ctx context.Context, serverID, userID, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE server_id = ? AND user_id = ? AND id = ?`,
		serverID, userID, id)
	return err
}

// PruneDevicesSeenBefore deletes rows of one account unseen since before.
func (s *Store) PruneDevicesSeenBefore(ctx context.Context, serverID, userID string, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices
		WHERE server_id = ? AND user_id = ? AND last_seen_at < ?`, serverID, userID, nowMillis(before))
	return err
}

func (s *Store) GetAccountPlayback(ctx context.Context, serverID, userID string) (*AccountPlayback, error) {
	var p AccountPlayback
	var anchored, updated int64
	var playing, shuffle, autoplay, ended int
	err := s.db.QueryRowContext(ctx, `SELECT server_id, user_id, epoch, revision, active_device_id,
		active_client_id, history_segment_id, queue_json, current_entry_id, playing, position_ms,
		anchored_at, shuffle, repeat_mode, autoplay_continuation, context_json, ended, updated_at
		FROM account_playback WHERE server_id = ? AND user_id = ?`, serverID, userID).
		Scan(&p.ServerID, &p.UserID, &p.Epoch, &p.Revision, &p.ActiveDevice, &p.ActiveClient,
			&p.HistorySegID, &p.QueueJSON, &p.CurrentEntry, &playing, &p.PositionMs, &anchored,
			&shuffle, &p.RepeatMode, &autoplay, &p.ContextJSON, &ended, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Playing = playing != 0
	p.Shuffle = shuffle != 0
	p.Autoplay = autoplay != 0
	p.Ended = ended != 0
	p.AnchoredAt = fromMillis(anchored)
	p.UpdatedAt = fromMillis(updated)
	return &p, nil
}

func (s *Store) SaveAccountPlayback(ctx context.Context, p AccountPlayback) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO account_playback
		(server_id, user_id, epoch, revision, active_device_id, active_client_id, history_segment_id,
		 queue_json, current_entry_id, playing, position_ms, anchored_at, shuffle, repeat_mode,
		 autoplay_continuation, context_json, ended, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(server_id, user_id) DO UPDATE SET epoch = excluded.epoch, revision = excluded.revision,
		active_device_id = excluded.active_device_id, active_client_id = excluded.active_client_id,
		history_segment_id = excluded.history_segment_id, queue_json = excluded.queue_json,
		current_entry_id = excluded.current_entry_id, playing = excluded.playing,
		position_ms = excluded.position_ms, anchored_at = excluded.anchored_at, shuffle = excluded.shuffle,
		repeat_mode = excluded.repeat_mode, autoplay_continuation = excluded.autoplay_continuation,
		context_json = excluded.context_json, ended = excluded.ended, updated_at = excluded.updated_at`,
		p.ServerID, p.UserID, p.Epoch, p.Revision, p.ActiveDevice, p.ActiveClient, p.HistorySegID,
		p.QueueJSON, p.CurrentEntry, boolInt(p.Playing), p.PositionMs, nowMillis(p.AnchoredAt),
		boolInt(p.Shuffle), p.RepeatMode, boolInt(p.Autoplay), p.ContextJSON, boolInt(p.Ended),
		nowMillis(p.UpdatedAt))
	return err
}

func (s *Store) RecordCommand(ctx context.Context, c CommandLog) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO connect_command_log
		(server_id, user_id, command_id, target_device_id, kind, status, reason, base_epoch,
		 base_revision, applied_revision, created_at, expires_at, settled_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ServerID, c.UserID, c.CommandID, c.TargetDeviceID, c.Kind, c.Status, c.Reason,
		c.BaseEpoch, c.BaseRevision, c.AppliedRevision, nowMillis(c.CreatedAt), nowMillis(c.ExpiresAt),
		nowMillis(c.SettledAt))
	return err
}

func (s *Store) GetCommand(ctx context.Context, serverID, userID, commandID string) (*CommandLog, error) {
	var c CommandLog
	var created, expires, settled int64
	err := s.db.QueryRowContext(ctx, `SELECT server_id, user_id, command_id, target_device_id, kind, status,
		reason, base_epoch, base_revision, applied_revision, created_at, expires_at, settled_at
		FROM connect_command_log WHERE server_id = ? AND user_id = ? AND command_id = ?`,
		serverID, userID, commandID).
		Scan(&c.ServerID, &c.UserID, &c.CommandID, &c.TargetDeviceID, &c.Kind, &c.Status, &c.Reason,
			&c.BaseEpoch, &c.BaseRevision, &c.AppliedRevision, &created, &expires, &settled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.CreatedAt = fromMillis(created)
	c.ExpiresAt = fromMillis(expires)
	c.SettledAt = fromMillis(settled)
	return &c, nil
}

func (s *Store) UpdateCommandStatus(ctx context.Context, serverID, userID, commandID, status, reason string, appliedRevision int64, settledAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE connect_command_log
		SET status = ?, reason = ?, applied_revision = ?, settled_at = ?
		WHERE server_id = ? AND user_id = ? AND command_id = ?`,
		status, reason, appliedRevision, nowMillis(settledAt), serverID, userID, commandID)
	return err
}

// PruneCommands drops log rows older than before, keeping at most keep newest
// per account (lazy sweep on access, Party style).
func (s *Store) PruneCommands(ctx context.Context, serverID, userID string, before time.Time, keep int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM connect_command_log
		WHERE server_id = ? AND user_id = ? AND created_at < ?`, serverID, userID, nowMillis(before)); err != nil {
		return err
	}
	if keep < 0 {
		keep = 0
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM connect_command_log
		WHERE server_id = ? AND user_id = ? AND command_id NOT IN (
			SELECT command_id FROM connect_command_log WHERE server_id = ? AND user_id = ?
			ORDER BY created_at DESC LIMIT ?)`, serverID, userID, serverID, userID, keep)
	return err
}
