// Package store owns the single SQLite writer and the app's secret keys.
package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const (
	SessionAbsoluteTTL = 30 * 24 * time.Hour
	SessionIdleTTL     = 7 * 24 * time.Hour
	QuickFlowTTL       = 10 * time.Minute
)

var (
	ErrNotFound       = errors.New("not found")
	ErrSessionExpired = errors.New("session expired")
	ErrForbidden      = errors.New("forbidden")
	ErrConflict       = errors.New("conflict")
	ErrReplaced       = errors.New("playback replaced")
)

type Store struct {
	db               *sql.DB
	secretKey        []byte
	tokenKey         []byte
	playbackMu       sync.Mutex
	playbackCommands map[string]*playbackCommandLock
	sessionReleaser  atomic.Pointer[func(token, deviceID string)]
}

type Session struct {
	ID            string
	UserID        string
	UserName      string
	ServerID      string
	ServerName    string
	ServerVersion string
	DeviceID      string
	Token         string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	IdleExpiresAt time.Time
	LastSeenAt    time.Time
}

type SessionInput struct {
	UserID        string
	UserName      string
	ServerID      string
	ServerName    string
	ServerVersion string
	DeviceID      string
	Token         string
}

type QuickFlow struct {
	ID                  string
	QCCookieHash        string
	Code                string
	DeviceID            string
	Secret              string
	CreatedAt           time.Time
	ExpiresAt           time.Time
	AuthorizedAt        *time.Time
	CompletedAt         *time.Time
	CompletedSessionID  string
	CompletedSessionRaw string
}

type QuickFlowInput struct {
	ID           string
	QCCookieHash string
	Code         string
	DeviceID     string
	Secret       string
	ExpiresAt    time.Time
}

type HistoryEvent struct {
	// SegmentID is the optional Devices history segment the event belongs to
	// (one continuous listen across a transfer). Empty for pre-Devices events.
	SegmentID string
	// Seq is the store's monotonic insertion order (the row id). It is zero
	// for events built outside the store. The recommendation profile keeps the
	// highest Seq it absorbed, which is how a late or backfilled event with an
	// old timestamp is told apart from one that was already counted.
	Seq        int64
	EventID    string
	TrackID    string
	AlbumID    string
	ArtistID   string
	Event      string
	PositionMs int64
	Source     string
	At         time.Time
}

type HistoryStat struct {
	TrackID    string
	Starts     int
	Completes  int
	LastPlayed time.Time
}

type Feedback struct {
	FeedbackID string
	ShelfID    string
	ItemID     string
	Action     string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

type Resume struct {
	UserID     string
	TrackID    string
	AlbumID    string
	PositionMs int64
	DurationMs int64
	UpdatedAt  time.Time
}

type PlaySession struct {
	ID                    string
	AppSessionID          string
	UserID                string
	TrackID               string
	UpstreamTrackID       string
	UpstreamMediaSourceID string
	AppMediaSourceID      string
	UpstreamPlaySessionID string
	TimebaseID            string
	RequestID             string
	StartedAt             time.Time
	BasePositionMs        int64
	Sequence              int64
	PositionMs            int64
	IsPaused              bool
	Stopped               bool
	Replaced              bool
	Completed             bool
	LastReportAt          time.Time
}

type PlayInput struct {
	ID                    string
	AppSessionID          string
	UserID                string
	TrackID               string
	UpstreamTrackID       string
	UpstreamMediaSourceID string
	AppMediaSourceID      string
	UpstreamPlaySessionID string
	TimebaseID            string
	RequestID             string
	StartedAt             time.Time
	BasePositionMs        int64
}

type Rendition struct {
	ID              string
	TrackID         string
	SourceID        string
	SourceValidator string
	Profile         string
	State           string
	ContentType     string
	Bytes           int64
	SHA256          string
	ETag            string
	Path            string
	Attempts        int
	Error           string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type RenditionInput struct {
	ID              string
	TrackID         string
	SourceID        string
	SourceValidator string
	Profile         string
}

type ProgressResult int

const (
	ProgressAccepted ProgressResult = iota
	ProgressIdempotent
	ProgressConflict
	ProgressReplaced
	ProgressForbidden
)

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	secretKey, err := ensureKey(filepath.Join(dataDir, "secret.key"))
	if err != nil {
		return nil, err
	}
	tokenKey, err := ensureKey(filepath.Join(dataDir, "token.key"))
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dataDir, "music.db")
	dsn := "file:" + filepath.ToSlash(dbPath) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db, secretKey: secretKey, tokenKey: tokenKey}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("store is not open")
	}
	return s.db.PingContext(ctx)
}

func ensureKey(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		if len(data) != 32 {
			return nil, fmt.Errorf("%s must contain 32 bytes", filepath.Base(path))
		}
		return data, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return ensureKey(path)
		}
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return data, nil
}

func (s *Store) migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			token_hash TEXT NOT NULL UNIQUE,
			user_id TEXT NOT NULL,
			user_name TEXT NOT NULL,
			server_id TEXT NOT NULL,
			server_name TEXT NOT NULL,
			server_version TEXT NOT NULL,
			device_id TEXT NOT NULL,
			token_blob BLOB NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			idle_expires_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS quick_connect_flows (
			id TEXT PRIMARY KEY,
			qc_hash TEXT NOT NULL,
			code TEXT NOT NULL,
			device_id TEXT NOT NULL,
			secret_blob BLOB NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			authorized_at INTEGER,
			completed_at INTEGER,
			completed_session_id TEXT NOT NULL DEFAULT '',
			completed_session_blob BLOB
		)`,
		`CREATE TABLE IF NOT EXISTS history_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			event_id TEXT NOT NULL,
			track_id TEXT NOT NULL,
			album_id TEXT NOT NULL DEFAULT '',
			artist_id TEXT NOT NULL DEFAULT '',
			event TEXT NOT NULL,
			position_ms INTEGER NOT NULL,
			source TEXT NOT NULL,
			at INTEGER NOT NULL,
			received_at INTEGER NOT NULL,
			UNIQUE(user_id, event_id)
		)`,
		`CREATE INDEX IF NOT EXISTS history_user_at ON history_events(user_id, at DESC)`,
		`CREATE TABLE IF NOT EXISTS feedback (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			feedback_id TEXT NOT NULL,
			shelf_id TEXT NOT NULL,
			item_id TEXT NOT NULL,
			action TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			UNIQUE(user_id, feedback_id)
		)`,
		`CREATE INDEX IF NOT EXISTS feedback_user_expiry ON feedback(user_id, expires_at)`,
		`CREATE TABLE IF NOT EXISTS play_sessions (
			id TEXT PRIMARY KEY,
			app_session_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			track_id TEXT NOT NULL,
			upstream_track_id TEXT NOT NULL,
			upstream_media_source_id TEXT NOT NULL,
			app_media_source_id TEXT NOT NULL,
			upstream_play_session_id TEXT NOT NULL DEFAULT '',
			timebase_id TEXT NOT NULL,
			request_id TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL,
			base_position_ms INTEGER NOT NULL,
			sequence INTEGER NOT NULL DEFAULT 0,
			position_ms INTEGER NOT NULL DEFAULT 0,
			is_paused INTEGER NOT NULL DEFAULT 0,
			stopped INTEGER NOT NULL DEFAULT 0,
			replaced INTEGER NOT NULL DEFAULT 0,
			completed INTEGER NOT NULL DEFAULT 0,
			last_report_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS play_app_active ON play_sessions(app_session_id, stopped, replaced)`,
		`CREATE TABLE IF NOT EXISTS resume (
			user_id TEXT PRIMARY KEY,
			track_id TEXT NOT NULL,
			album_id TEXT NOT NULL DEFAULT '',
			position_ms INTEGER NOT NULL,
			duration_ms INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS download_renditions (
			id TEXT PRIMARY KEY,
			track_id TEXT NOT NULL,
			source_id TEXT NOT NULL,
			source_validator TEXT NOT NULL,
			profile TEXT NOT NULL,
			state TEXT NOT NULL,
			content_type TEXT NOT NULL DEFAULT '',
			bytes INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			etag TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS download_renditions_track ON download_renditions(track_id, source_validator)`,
		`CREATE TABLE IF NOT EXISTS catalog_snapshots (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			library_key TEXT NOT NULL,
			library_id TEXT NOT NULL,
			library_source_id TEXT NOT NULL,
			built_at INTEGER NOT NULL,
			synced_at INTEGER NOT NULL,
			data BLOB NOT NULL,
			bytes INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (server_id, user_id, library_key)
		)`,
		`CREATE INDEX IF NOT EXISTS catalog_snapshots_updated ON catalog_snapshots(updated_at)`,
		`CREATE INDEX IF NOT EXISTS catalog_snapshots_user ON catalog_snapshots(user_id)`,
		`CREATE TABLE IF NOT EXISTS appearance_preferences (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			day TEXT NOT NULL CHECK (day IN ('classic', 'mono', 'ocean', 'lilac')),
			night TEXT NOT NULL CHECK (night IN ('classic', 'mono', 'ocean', 'lilac')),
			-- Additive: the account's theme mode. mode_set distinguishes an
			-- explicit choice from the System default a pre-mode row gained.
			mode TEXT NOT NULL DEFAULT 'system' CHECK (mode IN ('system', 'light', 'dark')),
			mode_set INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (server_id, user_id)
		)`,
		// Additive: an optional display name per Jellyfin account. It is a
		// preference only; Jellyfin stays authoritative for identity.
		`CREATE TABLE IF NOT EXISTS profile_preferences (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			display_name TEXT NOT NULL DEFAULT '',
			revision INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (server_id, user_id)
		)`,
		// Additive: how often the account's library projection may be
		// refreshed from Jellyfin, in minutes.
		`CREATE TABLE IF NOT EXISTS library_preferences (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			refresh_minutes INTEGER NOT NULL DEFAULT 15 CHECK (refresh_minutes BETWEEN 1 AND 1440),
			revision INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (server_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS radio_settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			public INTEGER NOT NULL CHECK (public IN (0, 1))
		)`,
		// Additive: external OIDC relying-party configuration and explicit
		// Jellyfin account links. Secrets/tokens are encrypted with token.key.
		`CREATE TABLE IF NOT EXISTS oidc_settings (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
			provider_name TEXT NOT NULL DEFAULT 'SSO',
			issuer_url TEXT NOT NULL DEFAULT '',
			client_id TEXT NOT NULL DEFAULT '',
			client_secret_blob BLOB,
			scopes TEXT NOT NULL DEFAULT 'openid profile email groups',
			allowed_emails TEXT NOT NULL DEFAULT '[]',
			allowed_groups TEXT NOT NULL DEFAULT '[]',
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS oidc_links (
			issuer TEXT NOT NULL,
			subject TEXT NOT NULL,
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			user_name TEXT NOT NULL,
			email TEXT NOT NULL DEFAULT '',
			link_device_id TEXT NOT NULL,
			link_token_blob BLOB NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (issuer, subject),
			UNIQUE (issuer, server_id, user_id)
		)`,
		// Additive: remembered Party guest devices. Only the SHA-256 of the
		// identity cookie is stored, with the chosen display name.
		`CREATE TABLE IF NOT EXISTS party_guest_identity (
			id_hash TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			last_seen INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS party_guest_identity_seen ON party_guest_identity(last_seen)`,
		// Additive Party room persistence (Jam rooms survive a restart).
		// Hashes only — the same values the in-memory rooms kept. An older
		// binary ignores these tables; ending a room deletes its rows.
		`CREATE TABLE IF NOT EXISTS party_rooms (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			host_member_id TEXT NOT NULL,
			revision INTEGER NOT NULL,
			presence INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL,
			members_can_add INTEGER NOT NULL DEFAULT 1,
			members_can_control INTEGER NOT NULL DEFAULT 1,
			guest_audio INTEGER NOT NULL DEFAULT 0,
			playback_entry_id TEXT NOT NULL DEFAULT '',
			playback_playing INTEGER NOT NULL DEFAULT 0,
			playback_position_ms INTEGER NOT NULL DEFAULT 0,
			playback_anchored_at INTEGER NOT NULL DEFAULT 0,
			invite_hash TEXT NOT NULL DEFAULT '',
			public INTEGER NOT NULL DEFAULT 0,
			auto_name INTEGER NOT NULL DEFAULT 0,
			host_label TEXT NOT NULL DEFAULT '',
			guest_hash TEXT NOT NULL DEFAULT '',
			guest_expires_at INTEGER NOT NULL DEFAULT 0,
			guest_minted_at INTEGER NOT NULL DEFAULT 0,
			guest_max INTEGER NOT NULL DEFAULT 6,
			saved_at INTEGER NOT NULL DEFAULT 0,
			down_at INTEGER NOT NULL DEFAULT 0,
			context_json TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS party_rooms_expires ON party_rooms(expires_at)`,
		`CREATE TABLE IF NOT EXISTS party_room_members (
			room_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			member_id TEXT NOT NULL,
			session_id TEXT NOT NULL,
			user_id TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			guest INTEGER NOT NULL DEFAULT 0,
			joined_id TEXT NOT NULL DEFAULT '',
			profile INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (room_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS party_room_entries (
			room_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			entry_id TEXT NOT NULL,
			track_id TEXT NOT NULL,
			added_by TEXT NOT NULL DEFAULT '',
			added_by_name TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			artist TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (room_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS party_room_joined (
			room_id TEXT NOT NULL,
			seq INTEGER NOT NULL,
			joined_id TEXT NOT NULL,
			guest INTEGER NOT NULL DEFAULT 0,
			name TEXT NOT NULL DEFAULT '',
			user_id TEXT NOT NULL DEFAULT '',
			identity_hash TEXT NOT NULL DEFAULT '',
			first_at INTEGER NOT NULL,
			last_at INTEGER NOT NULL,
			banned INTEGER NOT NULL DEFAULT 0,
			ban_seq INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (room_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS party_room_joined_cookies (
			room_id TEXT NOT NULL,
			joined_id TEXT NOT NULL,
			cookie_hash TEXT NOT NULL,
			seq INTEGER NOT NULL,
			PRIMARY KEY (room_id, joined_id, seq)
		)`,
		`CREATE TABLE IF NOT EXISTS party_room_guest_sessions (
			room_id TEXT NOT NULL,
			token_hash TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			member_id TEXT NOT NULL,
			expires_at INTEGER NOT NULL,
			idle_expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS party_room_guest_sessions_room ON party_room_guest_sessions(room_id)`,
		// Additive Devices (Play on) tables: device registry, account playback
		// authority and the command idempotency log. An older binary ignores
		// them; presence itself is runtime state and is never persisted.
		`CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			browser_key_hash TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			base_name TEXT NOT NULL DEFAULT '',
			name_custom INTEGER NOT NULL DEFAULT 0,
			name_ordinal INTEGER NOT NULL DEFAULT 1,
			kind TEXT NOT NULL DEFAULT 'unknown',
			standalone INTEGER NOT NULL DEFAULT 0,
			capabilities_json TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			last_seen_at INTEGER NOT NULL,
			UNIQUE (server_id, user_id, browser_key_hash)
		)`,
		`CREATE INDEX IF NOT EXISTS devices_user_seen ON devices(server_id, user_id, last_seen_at)`,
		`CREATE TABLE IF NOT EXISTS account_playback (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			epoch INTEGER NOT NULL DEFAULT 0,
			revision INTEGER NOT NULL DEFAULT 0,
			active_device_id TEXT NOT NULL DEFAULT '',
			active_client_id TEXT NOT NULL DEFAULT '',
			history_segment_id TEXT NOT NULL DEFAULT '',
			queue_json TEXT NOT NULL DEFAULT '',
			current_entry_id TEXT NOT NULL DEFAULT '',
			playing INTEGER NOT NULL DEFAULT 0,
			position_ms INTEGER NOT NULL DEFAULT 0,
			anchored_at INTEGER NOT NULL DEFAULT 0,
			shuffle INTEGER NOT NULL DEFAULT 0,
			repeat_mode TEXT NOT NULL DEFAULT 'off',
			autoplay_continuation INTEGER NOT NULL DEFAULT 1,
			context_json TEXT NOT NULL DEFAULT '',
			ended INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (server_id, user_id)
		)`,
		`CREATE TABLE IF NOT EXISTS connect_command_log (
			server_id TEXT NOT NULL,
			user_id TEXT NOT NULL,
			command_id TEXT NOT NULL,
			target_device_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending',
			reason TEXT NOT NULL DEFAULT '',
			base_epoch INTEGER NOT NULL DEFAULT 0,
			base_revision INTEGER NOT NULL DEFAULT 0,
			applied_revision INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			settled_at INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (server_id, user_id, command_id)
		)`,
		`CREATE INDEX IF NOT EXISTS connect_command_log_created ON connect_command_log(server_id, user_id, created_at)`,
		// Recommendation tables are additive. They are derived from
		// history_events/feedback and can be rebuilt; no existing table or
		// column changes meaning.
		`CREATE TABLE IF NOT EXISTS rec_item_stat (
			user_id TEXT NOT NULL,
			track_id TEXT NOT NULL,
			starts INTEGER NOT NULL DEFAULT 0,
			completes INTEGER NOT NULL DEFAULT 0,
			skips INTEGER NOT NULL DEFAULT 0,
			last_started_at INTEGER NOT NULL DEFAULT 0,
			last_completed_at INTEGER NOT NULL DEFAULT 0,
			last_skipped_at INTEGER NOT NULL DEFAULT 0,
			affinity REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, track_id)
		) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS rec_item_stat_aff ON rec_item_stat(user_id, affinity DESC)`,
		`CREATE TABLE IF NOT EXISTS rec_artist_stat (
			user_id TEXT NOT NULL,
			artist_id TEXT NOT NULL,
			starts INTEGER NOT NULL DEFAULT 0,
			completes INTEGER NOT NULL DEFAULT 0,
			skips INTEGER NOT NULL DEFAULT 0,
			affinity REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, artist_id)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS rec_genre_stat (
			user_id TEXT NOT NULL,
			genre_id TEXT NOT NULL,
			starts INTEGER NOT NULL DEFAULT 0,
			completes INTEGER NOT NULL DEFAULT 0,
			skips INTEGER NOT NULL DEFAULT 0,
			affinity REAL NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (user_id, genre_id)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS rec_profile (
			user_id TEXT PRIMARY KEY,
			version INTEGER NOT NULL,
			dim INTEGER NOT NULL,
			long_vec BLOB NOT NULL,
			session_vec BLOB NOT NULL DEFAULT X'',
			updated_at INTEGER NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS rec_cooccur (
			scope TEXT NOT NULL,
			track_a TEXT NOT NULL,
			track_b TEXT NOT NULL,
			count INTEGER NOT NULL,
			weight REAL NOT NULL,
			last_seen INTEGER NOT NULL,
			PRIMARY KEY (scope, track_a, track_b),
			CHECK (track_a < track_b)
		) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS rec_cooccur_b ON rec_cooccur(scope, track_b)`,
		`CREATE TABLE IF NOT EXISTS rec_decision (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id TEXT NOT NULL,
			surface TEXT NOT NULL,
			item_id TEXT NOT NULL,
			model_version INTEGER NOT NULL,
			score REAL NOT NULL,
			signals TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			outcome TEXT NOT NULL DEFAULT '',
			outcome_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS rec_decision_user_time ON rec_decision(user_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS rec_decision_item_time ON rec_decision(user_id, item_id, created_at DESC)`,
		// Retention purges by age across all users; the user-prefixed indexes
		// cannot serve that predicate.
		`CREATE INDEX IF NOT EXISTS rec_decision_created ON rec_decision(created_at)`,
		`CREATE TABLE IF NOT EXISTS rec_model (
			version INTEGER PRIMARY KEY,
			kind TEXT NOT NULL,
			trained_at INTEGER NOT NULL,
			params TEXT NOT NULL,
			metrics TEXT NOT NULL,
			status TEXT NOT NULL CHECK (status IN ('ready', 'failed'))
		)`,
	}
	for _, statement := range statements {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	// Additive column: the Devices history segment on existing history rows.
	// CREATE TABLE IF NOT EXISTS cannot add it to a pre-Devices database.
	if err := s.addHistorySegmentColumn(ctx); err != nil {
		return err
	}
	if err := s.addAppearanceModeColumns(ctx); err != nil {
		return err
	}
	if err := s.addPartyRadioSourceColumn(ctx); err != nil {
		return err
	}
	if err := s.addPartyMembersCanControlColumn(ctx); err != nil {
		return err
	}
	return s.addPartyContextColumn(ctx)
}

// addAppearanceModeColumns adds appearance_preferences.mode/mode_set when a
// database from before synced theme modes lacks them. Existing palette rows
// gain the System default with mode_set=0, so no saved pair changes and a
// browser may still seed its legacy local choice once. It is a no-op once
// present, so rollback to an older binary (which ignores the columns) stays
// safe.
func (s *Store) addAppearanceModeColumns(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM pragma_table_info('appearance_preferences')`)
	if err != nil {
		return err
	}
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !present["mode"] {
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE appearance_preferences ADD COLUMN mode TEXT NOT NULL DEFAULT 'system' CHECK (mode IN ('system', 'light', 'dark'))`); err != nil {
			return err
		}
	}
	if !present["mode_set"] {
		if _, err := s.db.ExecContext(ctx, `ALTER TABLE appearance_preferences ADD COLUMN mode_set INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

// addHistorySegmentColumn adds history_events.segment_id when a database from
// before Devices lacks it. It is a no-op once present, so rollback to an older
// binary (which ignores the column) stays safe.
func (s *Store) addHistorySegmentColumn(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM pragma_table_info('history_events')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == "segment_id" {
			return rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	_, err = s.db.ExecContext(ctx, `ALTER TABLE history_events ADD COLUMN segment_id TEXT NOT NULL DEFAULT ''`)
	return err
}

func nowMillis(t time.Time) int64 { return t.UnixMilli() }
func fromMillis(v int64) time.Time {
	return time.UnixMilli(v).UTC()
}

func (s *Store) CreateSession(ctx context.Context, in SessionInput) (string, string, error) {
	raw := randomToken(32)
	hash := tokenHash(raw)
	now := time.Now().UTC()
	blob, err := s.encrypt([]byte(in.Token), sessionAAD(in.ServerID, in.UserID, in.DeviceID))
	if err != nil {
		return "", "", err
	}
	id := "ses_" + randomToken(18)
	_, err = s.db.ExecContext(ctx, `INSERT INTO sessions
		(id, token_hash, user_id, user_name, server_id, server_name, server_version, device_id,
		 token_blob, created_at, expires_at, idle_expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, hash, in.UserID, in.UserName, in.ServerID, in.ServerName, in.ServerVersion, in.DeviceID,
		blob, nowMillis(now), nowMillis(now.Add(SessionAbsoluteTTL)), nowMillis(now.Add(SessionIdleTTL)), nowMillis(now))
	if err != nil {
		return "", "", err
	}
	return raw, id, nil
}

// GetSession reads a browser session by its raw cookie token and refreshes the
// idle TTL. A missing, expired, or idle-expired row is ErrNotFound or
// ErrSessionExpired respectively.
func (s *Store) GetSession(ctx context.Context, raw string) (*Session, error) {
	return s.session(ctx, `WHERE token_hash = ?`, tokenHash(raw), true)
}

// GetSessionByID reads a session by its app-owned ID without touching the idle
// TTL. Party host checks use it to revalidate an otherwise idle session.
func (s *Store) GetSessionByID(ctx context.Context, id string) (*Session, error) {
	return s.session(ctx, `WHERE id = ?`, id, false)
}

func (s *Store) session(ctx context.Context, where string, arg any, touch bool) (*Session, error) {
	var sess Session
	var tokenBlob []byte
	var created, expires, idle, lastSeen int64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, user_name, server_id, server_name, server_version,
		device_id, token_blob, created_at, expires_at, idle_expires_at, last_seen_at FROM sessions `+where, arg).
		Scan(&sess.ID, &sess.UserID, &sess.UserName, &sess.ServerID, &sess.ServerName, &sess.ServerVersion,
			&sess.DeviceID, &tokenBlob, &created, &expires, &idle, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if now.After(fromMillis(expires)) || now.After(fromMillis(idle)) {
		s.releaseExpired(sess, tokenBlob)
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sess.ID)
		return nil, ErrSessionExpired
	}
	plain, err := s.decrypt(tokenBlob, sessionAAD(sess.ServerID, sess.UserID, sess.DeviceID))
	if err != nil {
		return nil, err
	}
	sess.Token = string(plain)
	sess.CreatedAt = fromMillis(created)
	sess.ExpiresAt = fromMillis(expires)
	sess.IdleExpiresAt = fromMillis(idle)
	sess.LastSeenAt = fromMillis(lastSeen)
	// Touch the idle TTL at most once every five minutes.
	if touch && now.Sub(sess.LastSeenAt) > 5*time.Minute {
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ?, idle_expires_at = ? WHERE id = ?`,
			nowMillis(now), nowMillis(now.Add(SessionIdleTTL)), sess.ID)
		sess.LastSeenAt = now
		sess.IdleExpiresAt = now.Add(SessionIdleTTL)
	}
	return &sess, nil
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

func (s *Store) ClearUserData(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range []string{
		`DELETE FROM history_events WHERE user_id = ?`,
		`DELETE FROM feedback WHERE user_id = ?`,
		`DELETE FROM play_sessions WHERE user_id = ?`,
		`DELETE FROM resume WHERE user_id = ?`,
		`DELETE FROM rec_item_stat WHERE user_id = ?`,
		`DELETE FROM rec_artist_stat WHERE user_id = ?`,
		`DELETE FROM rec_genre_stat WHERE user_id = ?`,
		`DELETE FROM rec_profile WHERE user_id = ?`,
		`DELETE FROM rec_decision WHERE user_id = ?`,
		`DELETE FROM devices WHERE user_id = ?`,
		`DELETE FROM account_playback WHERE user_id = ?`,
		`DELETE FROM connect_command_log WHERE user_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, statement, userID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM rec_cooccur WHERE scope = ?`, "user:"+userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CreateQuickFlow(ctx context.Context, in QuickFlowInput) error {
	blob, err := s.encrypt([]byte(in.Secret), flowAAD(in.ID))
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO quick_connect_flows
		(id, qc_hash, code, device_id, secret_blob, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		in.ID, in.QCCookieHash, in.Code, in.DeviceID, blob, nowMillis(now), nowMillis(in.ExpiresAt))
	return err
}

func (s *Store) GetQuickFlow(ctx context.Context, id string) (*QuickFlow, error) {
	var flow QuickFlow
	var secretBlob []byte
	var completedBlob []byte
	var created, expires int64
	var authorized, completed sql.NullInt64
	var completedSessionID sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, qc_hash, code, device_id, secret_blob,
		created_at, expires_at, authorized_at, completed_at, completed_session_id, completed_session_blob
		FROM quick_connect_flows WHERE id = ?`, id).
		Scan(&flow.ID, &flow.QCCookieHash, &flow.Code, &flow.DeviceID, &secretBlob,
			&created, &expires, &authorized, &completed, &completedSessionID, &completedBlob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	secret, err := s.decrypt(secretBlob, flowAAD(id))
	if err != nil {
		return nil, err
	}
	flow.Secret = string(secret)
	flow.CreatedAt = fromMillis(created)
	flow.ExpiresAt = fromMillis(expires)
	if authorized.Valid {
		t := fromMillis(authorized.Int64)
		flow.AuthorizedAt = &t
	}
	if completed.Valid {
		t := fromMillis(completed.Int64)
		flow.CompletedAt = &t
	}
	flow.CompletedSessionID = completedSessionID.String
	if len(completedBlob) > 0 {
		plain, err := s.decrypt(completedBlob, flowSessionAAD(id))
		if err != nil {
			return nil, err
		}
		flow.CompletedSessionRaw = string(plain)
	}
	return &flow, nil
}

func (s *Store) SetQuickAuthorized(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE quick_connect_flows SET authorized_at = ? WHERE id = ?`, nowMillis(at), id)
	return err
}

func (s *Store) SetQuickCompleted(ctx context.Context, id, sessionID, rawSession string, at time.Time) error {
	blob, err := s.encrypt([]byte(rawSession), flowSessionAAD(id))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE quick_connect_flows
		SET completed_at = ?, completed_session_id = ?, completed_session_blob = ?
		WHERE id = ?`, nowMillis(at), sessionID, blob, id)
	return err
}

// PurgeQuickFlows deletes flows whose ten-minute lifetime has elapsed. A
// completed flow is kept until expiry so a lost completion response can be
// retried with the same qc cookie.
func (s *Store) PurgeQuickFlows(ctx context.Context, now time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM quick_connect_flows WHERE expires_at <= ?`, nowMillis(now))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// CompleteQuickFlow creates the app session and records the completed flow in
// one SQLite transaction. A retry can then return the stored session without
// creating a second local session.
func (s *Store) CompleteQuickFlow(ctx context.Context, flowID string, in SessionInput) (string, string, error) {
	raw := randomToken(32)
	hash := tokenHash(raw)
	now := time.Now().UTC()
	tokenBlob, err := s.encrypt([]byte(in.Token), sessionAAD(in.ServerID, in.UserID, in.DeviceID))
	if err != nil {
		return "", "", err
	}
	completedBlob, err := s.encrypt([]byte(raw), flowSessionAAD(flowID))
	if err != nil {
		return "", "", err
	}
	id := "ses_" + randomToken(18)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions
		(id, token_hash, user_id, user_name, server_id, server_name, server_version, device_id,
		 token_blob, created_at, expires_at, idle_expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, hash, in.UserID, in.UserName, in.ServerID, in.ServerName, in.ServerVersion, in.DeviceID,
		tokenBlob, nowMillis(now), nowMillis(now.Add(SessionAbsoluteTTL)), nowMillis(now.Add(SessionIdleTTL)), nowMillis(now)); err != nil {
		return "", "", err
	}
	result, err := tx.ExecContext(ctx, `UPDATE quick_connect_flows
		SET completed_at = ?, completed_session_id = ?, completed_session_blob = ?
		WHERE id = ? AND completed_at IS NULL`, nowMillis(now), id, completedBlob, flowID)
	if err != nil {
		return "", "", err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return "", "", err
	}
	if rows != 1 {
		return "", "", ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return raw, id, nil
}

func (s *Store) InsertHistory(ctx context.Context, userID string, events []HistoryEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	for _, event := range events {
		at := event.At.UTC()
		if at.IsZero() {
			at = now
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO history_events
			(user_id, event_id, track_id, album_id, artist_id, event, position_ms, source, at, received_at, segment_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			userID, event.EventID, event.TrackID, event.AlbumID, event.ArtistID,
			event.Event, event.PositionMs, event.Source, nowMillis(at), nowMillis(now), event.SegmentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RecentHistory(ctx context.Context, userID string, limit int) ([]HistoryEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, event_id, track_id, album_id, artist_id, event, position_ms, source, at, segment_id
		FROM history_events WHERE user_id = ? ORDER BY at DESC, id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanHistory(rows)
}

func (s *Store) OldestHistory(ctx context.Context, userID string, limit int) ([]HistoryEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, event_id, track_id, album_id, artist_id, event, position_ms, source, at, segment_id
		FROM history_events WHERE user_id = ? ORDER BY at ASC, id ASC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanHistory(rows)
}

func scanHistory(rows *sql.Rows) ([]HistoryEvent, error) {
	var out []HistoryEvent
	for rows.Next() {
		var event HistoryEvent
		var at int64
		if err := rows.Scan(&event.Seq, &event.EventID, &event.TrackID, &event.AlbumID, &event.ArtistID,
			&event.Event, &event.PositionMs, &event.Source, &at, &event.SegmentID); err != nil {
			return nil, err
		}
		event.At = fromMillis(at)
		out = append(out, event)
	}
	return out, rows.Err()
}

// historyStatsWindow bounds the aggregate scan on the request path. Repeat and
// completion evidence only needs a recent, representative slice; grouping a
// lifetime of history on the single SQLite connection blocked every request.
const historyStatsWindow = 1000

// HistoryStats returns per-track start/complete counts over the newest bounded
// window of one account's history. It is a request-path fallback for accounts
// without a rebuilt profile; callers with a profile should use its lifetime
// counters instead.
func (s *Store) HistoryStats(ctx context.Context, userID string) (map[string]HistoryStat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT track_id,
		SUM(CASE WHEN event = 'start' THEN 1 ELSE 0 END),
		SUM(CASE WHEN event = 'complete' THEN 1 ELSE 0 END),
		MAX(at)
		FROM (
			SELECT track_id, event, at FROM history_events
			WHERE user_id = ? ORDER BY at DESC, id DESC LIMIT ?
		) GROUP BY track_id`, userID, historyStatsWindow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]HistoryStat)
	for rows.Next() {
		var stat HistoryStat
		var last int64
		if err := rows.Scan(&stat.TrackID, &stat.Starts, &stat.Completes, &last); err != nil {
			return nil, err
		}
		stat.LastPlayed = fromMillis(last)
		out[stat.TrackID] = stat
	}
	return out, rows.Err()
}

func (s *Store) InsertFeedback(ctx context.Context, userID string, fb Feedback) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO feedback
		(user_id, feedback_id, shelf_id, item_id, action, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, userID, fb.FeedbackID, fb.ShelfID, fb.ItemID, fb.Action,
		nowMillis(fb.CreatedAt), nowMillis(fb.ExpiresAt))
	return err
}

func (s *Store) ActiveFeedback(ctx context.Context, userID string, now time.Time) ([]Feedback, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT feedback_id, shelf_id, item_id, action, created_at, expires_at
		FROM feedback WHERE user_id = ? AND expires_at > ? ORDER BY created_at ASC, id ASC`, userID, nowMillis(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Feedback
	for rows.Next() {
		var fb Feedback
		var created, expires int64
		if err := rows.Scan(&fb.FeedbackID, &fb.ShelfID, &fb.ItemID, &fb.Action, &created, &expires); err != nil {
			return nil, err
		}
		fb.CreatedAt = fromMillis(created)
		fb.ExpiresAt = fromMillis(expires)
		out = append(out, fb)
	}
	return out, rows.Err()
}

func (s *Store) UpsertResume(ctx context.Context, userID, trackID, albumID string, positionMs, durationMs int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO resume
		(user_id, track_id, album_id, position_ms, duration_ms, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET track_id=excluded.track_id, album_id=excluded.album_id,
		position_ms=excluded.position_ms, duration_ms=excluded.duration_ms, updated_at=excluded.updated_at`,
		userID, trackID, albumID, positionMs, durationMs, nowMillis(at))
	return err
}

func (s *Store) SeedResumeIfMissing(ctx context.Context, userID, trackID, albumID string, positionMs, durationMs int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO resume
		(user_id, track_id, album_id, position_ms, duration_ms, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`, userID, trackID, albumID, positionMs, durationMs, nowMillis(at))
	return err
}

func (s *Store) GetResume(ctx context.Context, userID string) (*Resume, error) {
	var resume Resume
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT user_id, track_id, album_id, position_ms, duration_ms, updated_at
		FROM resume WHERE user_id = ?`, userID).
		Scan(&resume.UserID, &resume.TrackID, &resume.AlbumID, &resume.PositionMs, &resume.DurationMs, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	resume.UpdatedAt = fromMillis(updated)
	return &resume, nil
}

func (s *Store) DeleteResume(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM resume WHERE user_id = ?`, userID)
	return err
}

func (s *Store) GetRendition(ctx context.Context, id string) (*Rendition, error) {
	var r Rendition
	var created, updated int64
	err := s.db.QueryRowContext(ctx, `SELECT id, track_id, source_id, source_validator, profile, state,
		content_type, bytes, sha256, etag, path, attempts, error, created_at, updated_at
		FROM download_renditions WHERE id = ?`, id).
		Scan(&r.ID, &r.TrackID, &r.SourceID, &r.SourceValidator, &r.Profile, &r.State,
			&r.ContentType, &r.Bytes, &r.SHA256, &r.ETag, &r.Path, &r.Attempts, &r.Error,
			&created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.CreatedAt = fromMillis(created)
	r.UpdatedAt = fromMillis(updated)
	return &r, nil
}

// BeginRendition creates a preparing row or retries a previous failed/missing
// artifact, incrementing its attempt counter.
func (s *Store) BeginRendition(ctx context.Context, in RenditionInput) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `INSERT INTO download_renditions
		(id, track_id, source_id, source_validator, profile, state, created_at, updated_at, attempts)
		VALUES (?, ?, ?, ?, ?, 'preparing', ?, ?, 1)
		ON CONFLICT(id) DO UPDATE SET
			state = 'preparing',
			attempts = download_renditions.attempts + 1,
			error = '',
			updated_at = excluded.updated_at`,
		in.ID, in.TrackID, in.SourceID, in.SourceValidator, in.Profile, nowMillis(now), nowMillis(now))
	return err
}

func (s *Store) MarkRenditionReady(ctx context.Context, id, contentType string, bytes int64, sha256Value, etag, path string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download_renditions
		SET state = 'ready', content_type = ?, bytes = ?, sha256 = ?, etag = ?, path = ?,
			error = '', updated_at = ?
		WHERE id = ?`, contentType, bytes, sha256Value, etag, path, nowMillis(time.Now().UTC()), id)
	return err
}

func (s *Store) MarkRenditionFailed(ctx context.Context, id, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download_renditions
		SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`,
		message, nowMillis(time.Now().UTC()), id)
	return err
}

// AbandonRendition releases an interrupted preparation without consuming an
// attempt, so a shutdown cannot exhaust a rendition's retry budget.
func (s *Store) AbandonRendition(ctx context.Context, id, message string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download_renditions
		SET state = 'failed', error = ?, updated_at = ?,
			attempts = CASE WHEN attempts > 0 THEN attempts - 1 ELSE 0 END
		WHERE id = ? AND state = 'preparing'`,
		message, nowMillis(time.Now().UTC()), id)
	return err
}

func (s *Store) CreatePlaySession(ctx context.Context, in PlayInput) error {
	return insertPlaySession(ctx, s.db, in)
}

func insertPlaySession(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, in PlayInput) error {
	_, err := db.ExecContext(ctx, `INSERT INTO play_sessions
		(id, app_session_id, user_id, track_id, upstream_track_id, upstream_media_source_id,
		 app_media_source_id, upstream_play_session_id, timebase_id, request_id, started_at,
		 base_position_ms, sequence, position_ms, last_report_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		in.ID, in.AppSessionID, in.UserID, in.TrackID, in.UpstreamTrackID, in.UpstreamMediaSourceID,
		in.AppMediaSourceID, in.UpstreamPlaySessionID, in.TimebaseID, in.RequestID,
		nowMillis(in.StartedAt), in.BasePositionMs, in.BasePositionMs, nowMillis(in.StartedAt))
	return err
}

func (s *Store) GetPlaySession(ctx context.Context, id string) (*PlaySession, error) {
	var p PlaySession
	var started, last int64
	var paused, stopped, replaced, completed int
	err := s.db.QueryRowContext(ctx, `SELECT id, app_session_id, user_id, track_id, upstream_track_id,
		upstream_media_source_id, app_media_source_id, upstream_play_session_id, timebase_id, request_id,
		started_at, base_position_ms, sequence, position_ms, is_paused, stopped, replaced, completed, last_report_at
		FROM play_sessions WHERE id = ?`, id).
		Scan(&p.ID, &p.AppSessionID, &p.UserID, &p.TrackID, &p.UpstreamTrackID,
			&p.UpstreamMediaSourceID, &p.AppMediaSourceID, &p.UpstreamPlaySessionID, &p.TimebaseID, &p.RequestID,
			&started, &p.BasePositionMs, &p.Sequence, &p.PositionMs, &paused, &stopped, &replaced, &completed, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.StartedAt = fromMillis(started)
	p.LastReportAt = fromMillis(last)
	p.IsPaused = paused != 0
	p.Stopped = stopped != 0
	p.Replaced = replaced != 0
	p.Completed = completed != 0
	return &p, nil
}

func (s *Store) ActivePlaySession(ctx context.Context, appSessionID string) (*PlaySession, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM play_sessions
		WHERE app_session_id = ? AND stopped = 0 AND replaced = 0 ORDER BY started_at DESC LIMIT 1`, appSessionID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetPlaySession(ctx, id)
}

// ReplaceActivePlaySessions marks every active session for an app session as
// replaced/stopped and returns them for upstream stop reports.
func (s *Store) ReplaceActivePlaySessions(ctx context.Context, appSessionID string) ([]PlaySession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	old, err := replaceActivePlaySessions(ctx, tx, appSessionID)
	if err != nil {
		return nil, err
	}
	return old, tx.Commit()
}

// SwapPlaySession installs a replacement and retires the previous playback
// in the same transaction. An insert failure leaves the old session playable.
func (s *Store) SwapPlaySession(ctx context.Context, in PlayInput) ([]PlaySession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var userID string
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE id = ?`, in.AppSessionID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && userID != in.UserID {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	old, err := replaceActivePlaySessions(ctx, tx, in.AppSessionID)
	if err != nil {
		return nil, err
	}
	if err := insertPlaySession(ctx, tx, in); err != nil {
		return nil, err
	}
	return old, tx.Commit()
}

func replaceActivePlaySessions(ctx context.Context, tx *sql.Tx, appSessionID string) ([]PlaySession, error) {
	rows, err := tx.QueryContext(ctx, `UPDATE play_sessions SET stopped = 1, replaced = 1
		WHERE app_session_id = ? AND stopped = 0 AND replaced = 0 RETURNING id`, appSessionID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var out []PlaySession
	for _, id := range ids {
		session, err := getPlayTx(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *session)
	}
	return out, nil
}

func (s *Store) AcceptProgress(ctx context.Context, userID, appSessionID, playID string, sequence, positionMs int64, paused bool, at time.Time) (ProgressResult, *PlaySession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProgressForbidden, nil, err
	}
	defer tx.Rollback()
	p, err := getPlayTx(ctx, tx, playID)
	if err != nil {
		return ProgressForbidden, nil, err
	}
	if p.UserID != userID || p.AppSessionID != appSessionID {
		return ProgressForbidden, p, nil
	}
	if p.Replaced {
		return ProgressReplaced, p, nil
	}
	if p.Stopped {
		return ProgressConflict, p, nil
	}
	if sequence < p.Sequence {
		return ProgressConflict, p, nil
	}
	if sequence == p.Sequence {
		if positionMs == p.PositionMs && paused == p.IsPaused {
			return ProgressIdempotent, p, nil
		}
		return ProgressConflict, p, nil
	}
	if positionMs < 0 {
		positionMs = 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE play_sessions SET sequence = ?, position_ms = ?, is_paused = ?, last_report_at = ? WHERE id = ?`,
		sequence, positionMs, boolInt(paused), nowMillis(at), playID); err != nil {
		return ProgressForbidden, nil, err
	}
	if err := tx.Commit(); err != nil {
		return ProgressForbidden, nil, err
	}
	p.Sequence = sequence
	p.PositionMs = positionMs
	p.IsPaused = paused
	p.LastReportAt = at
	return ProgressAccepted, p, nil
}

func (s *Store) StopPlaySession(ctx context.Context, userID, appSessionID, playID string, sequence, positionMs int64, completed bool, at time.Time) (ProgressResult, *PlaySession, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ProgressForbidden, nil, err
	}
	defer tx.Rollback()
	p, err := getPlayTx(ctx, tx, playID)
	if err != nil {
		return ProgressForbidden, nil, err
	}
	if p.UserID != userID || p.AppSessionID != appSessionID {
		return ProgressForbidden, p, nil
	}
	if p.Replaced {
		return ProgressReplaced, p, nil
	}
	if p.Stopped {
		return ProgressIdempotent, p, nil
	}
	if positionMs < 0 {
		positionMs = 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE play_sessions
		SET sequence = MAX(sequence, ?), position_ms = ?, stopped = 1, completed = ?, last_report_at = ? WHERE id = ?`,
		sequence, positionMs, boolInt(completed), nowMillis(at), playID); err != nil {
		return ProgressForbidden, nil, err
	}
	if err := tx.Commit(); err != nil {
		return ProgressForbidden, nil, err
	}
	p.Sequence = sequence
	p.PositionMs = positionMs
	p.Stopped = true
	p.Completed = completed
	p.LastReportAt = at
	return ProgressAccepted, p, nil
}

func getPlayTx(ctx context.Context, tx *sql.Tx, id string) (*PlaySession, error) {
	var p PlaySession
	var started, last int64
	var paused, stopped, replaced, completed int
	err := tx.QueryRowContext(ctx, `SELECT id, app_session_id, user_id, track_id, upstream_track_id,
		upstream_media_source_id, app_media_source_id, upstream_play_session_id, timebase_id, request_id,
		started_at, base_position_ms, sequence, position_ms, is_paused, stopped, replaced, completed, last_report_at
		FROM play_sessions WHERE id = ?`, id).
		Scan(&p.ID, &p.AppSessionID, &p.UserID, &p.TrackID, &p.UpstreamTrackID,
			&p.UpstreamMediaSourceID, &p.AppMediaSourceID, &p.UpstreamPlaySessionID, &p.TimebaseID, &p.RequestID,
			&started, &p.BasePositionMs, &p.Sequence, &p.PositionMs, &paused, &stopped, &replaced, &completed, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.StartedAt = fromMillis(started)
	p.LastReportAt = fromMillis(last)
	p.IsPaused = paused != 0
	p.Stopped = stopped != 0
	p.Replaced = replaced != 0
	p.Completed = completed != 0
	return &p, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) CSRF(rawSession string) string {
	mac := hmac.New(sha256.New, s.secretKey)
	mac.Write([]byte("csrf\x00"))
	mac.Write([]byte(rawSession))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Store) VerifyCSRF(rawSession, token string) bool {
	expected := s.CSRF(rawSession)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(token)) == 1
}

// Derive returns a keyed, domain-separated digest of value under the server
// secret. A distinct label gives an unrelated function, so a token derived for
// one purpose (for example the guest CSRF) never validates for another (the
// member CSRF, whose label is "csrf"). Labels must be fixed program constants.
func (s *Store) Derive(label, value string) string {
	mac := hmac.New(sha256.New, s.secretKey)
	mac.Write([]byte(label))
	mac.Write([]byte{0})
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func AccountKey(serverID, userID string) string {
	sum := sha256.Sum256([]byte("account\x00" + serverID + "\x00" + userID))
	return "acct_" + hex.EncodeToString(sum[:12])
}

func tokenHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic("crypto/rand unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func sessionAAD(serverID, userID, deviceID string) []byte {
	return []byte(serverID + "\x00" + userID + "\x00" + deviceID)
}

func flowAAD(id string) []byte        { return []byte("quick-flow\x00" + id) }
func flowSessionAAD(id string) []byte { return []byte("quick-session\x00" + id) }

func (s *Store) encrypt(plain, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.tokenKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, aad), nil
}

func (s *Store) decrypt(blob, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.tokenKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(blob) < gcm.NonceSize() {
		return nil, errors.New("encrypted token is too short")
	}
	return gcm.Open(nil, blob[:gcm.NonceSize()], blob[gcm.NonceSize():], aad)
}
