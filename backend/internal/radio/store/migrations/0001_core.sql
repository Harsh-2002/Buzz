-- Initial schema aligned with the reviewed PLAN.md data model.
--
-- IDs are opaque application-generated text. Timestamps are UTC Unix
-- milliseconds. Audio positions are integer samples at the station rate.
-- Cross-table invariants that SQLite cannot express (per-user vote caps,
-- stage transitions, attempt limits) are enforced by short writer
-- transactions.

CREATE TABLE users (
  id TEXT PRIMARY KEY,
  principal TEXT NOT NULL UNIQUE,
  display_name TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('listener', 'moderator', 'admin')),
  banned_at_ms INTEGER,
  muted_until_ms INTEGER,
  created_at_ms INTEGER NOT NULL
) STRICT;

CREATE TABLE invites (
  id TEXT PRIMARY KEY,
  token_hash BLOB NOT NULL UNIQUE,
  kind TEXT NOT NULL CHECK (kind IN ('member', 'device')),
  role TEXT NOT NULL CHECK (role IN ('listener', 'moderator', 'admin')),
  created_by TEXT REFERENCES users(id),
  bound_user_id TEXT REFERENCES users(id),
  created_at_ms INTEGER NOT NULL,
  expires_at_ms INTEGER NOT NULL,
  redeemed_at_ms INTEGER,
  redeemed_by TEXT REFERENCES users(id),
  revoked_at_ms INTEGER,
  attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  CHECK (kind <> 'device' OR bound_user_id IS NOT NULL),
  CHECK (expires_at_ms > created_at_ms)
) STRICT;

CREATE INDEX invites_bound_user ON invites(bound_user_id);
CREATE INDEX invites_expiry ON invites(expires_at_ms);

CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  token_hash BLOB NOT NULL UNIQUE,
  user_id TEXT NOT NULL REFERENCES users(id),
  invite_id TEXT REFERENCES invites(id) ON DELETE SET NULL,
  csrf_hash BLOB NOT NULL,
  device_label TEXT,
  auth_source TEXT NOT NULL CHECK (auth_source IN ('invite', 'device', 'proxy')),
  expires_at_ms INTEGER NOT NULL,
  last_seen_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expiry ON sessions(expires_at_ms);

CREATE TABLE tracks (
  id TEXT PRIMARY KEY,
  jellyfin_id TEXT NOT NULL UNIQUE,
  source_id TEXT,
  catalog_revision TEXT NOT NULL,
  media_revision TEXT NOT NULL,
  title TEXT NOT NULL,
  album_key TEXT,
  album_name TEXT,
  artists_json TEXT NOT NULL,
  genres_json TEXT NOT NULL,
  image_json TEXT,
  runtime_ms INTEGER NOT NULL CHECK (runtime_ms > 0),
  catalog_active INTEGER NOT NULL CHECK (catalog_active IN (0, 1)),
  missed_scans INTEGER NOT NULL DEFAULT 0,
  suppressed_at_ms INTEGER,
  retry_after_ms INTEGER,
  last_seen_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX tracks_catalog ON tracks(catalog_active, suppressed_at_ms);
CREATE INDEX tracks_last_seen ON tracks(last_seen_ms);

CREATE TABLE track_artists (
  track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  artist_key TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('primary', 'featured', 'album', 'composer')),
  PRIMARY KEY (track_id, artist_key, role)
) STRICT;

CREATE INDEX track_artists_artist ON track_artists(artist_key, track_id);

CREATE TABLE track_genres (
  track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  genre_key TEXT NOT NULL,
  weight REAL NOT NULL DEFAULT 1 CHECK (weight > 0 AND weight <= 1),
  PRIMARY KEY (track_id, genre_key)
) STRICT;

CREATE INDEX track_genres_genre ON track_genres(genre_key, track_id);

CREATE TABLE renditions (
  track_id TEXT NOT NULL REFERENCES tracks(id),
  media_revision TEXT NOT NULL,
  profile TEXT NOT NULL,
  profile_version INTEGER NOT NULL,
  object_key TEXT NOT NULL UNIQUE,
  sample_count INTEGER NOT NULL CHECK (sample_count > 0),
  bytes INTEGER NOT NULL CHECK (bytes > 0),
  last_access_ms INTEGER NOT NULL,
  PRIMARY KEY (track_id, media_revision, profile, profile_version)
) STRICT;

CREATE INDEX renditions_prune ON renditions(last_access_ms);

CREATE TABLE shows (
  id TEXT PRIMARY KEY,
  label TEXT NOT NULL,
  schedule_json TEXT NOT NULL,
  revision INTEGER NOT NULL
) STRICT;

CREATE TABLE station (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  epoch TEXT NOT NULL,
  install_id TEXT NOT NULL UNIQUE,
  epoch_start_ms INTEGER NOT NULL,
  config_rev INTEGER NOT NULL
) STRICT;

CREATE TABLE rounds (
  id TEXT PRIMARY KEY,
  epoch TEXT NOT NULL,
  opened_at_ms INTEGER NOT NULL,
  cutoff_sample INTEGER NOT NULL CHECK (cutoff_sample > 0),
  cutoff_at_ms INTEGER NOT NULL CHECK (cutoff_at_ms > opened_at_ms),
  closed_at_ms INTEGER,
  block_id TEXT REFERENCES shows(id),
  algorithm_version INTEGER NOT NULL,
  details_json TEXT NOT NULL,
  CHECK (closed_at_ms IS NULL OR closed_at_ms >= opened_at_ms)
) STRICT;

CREATE UNIQUE INDEX one_open_round ON rounds((1)) WHERE closed_at_ms IS NULL;
CREATE INDEX rounds_opened ON rounds(opened_at_ms);
CREATE INDEX rounds_closed ON rounds(closed_at_ms);

CREATE TABLE entries (
  id TEXT PRIMARY KEY,
  round_id TEXT NOT NULL REFERENCES rounds(id) ON DELETE CASCADE,
  track_id TEXT NOT NULL REFERENCES tracks(id),
  rank INTEGER NOT NULL CHECK (rank BETWEEN 1 AND 10),
  score REAL NOT NULL CHECK (score BETWEEN 0 AND 1),
  reason_json TEXT NOT NULL,
  invalidated_at_ms INTEGER,
  revision INTEGER NOT NULL DEFAULT 0 CHECK (revision >= 0),
  UNIQUE (round_id, track_id),
  UNIQUE (round_id, rank)
) STRICT;

CREATE INDEX entries_track ON entries(track_id);
CREATE INDEX entries_invalidated ON entries(round_id, invalidated_at_ms);

CREATE TABLE votes (
  entry_id TEXT NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id),
  first_cast_ms INTEGER NOT NULL,
  expires_at_ms INTEGER NOT NULL,
  withdrawn_at_ms INTEGER,
  invalidated_at_ms INTEGER,
  PRIMARY KEY (entry_id, user_id),
  CHECK (expires_at_ms >= first_cast_ms)
) STRICT;

CREATE INDEX votes_user ON votes(user_id, entry_id);
CREATE INDEX votes_expiry ON votes(expires_at_ms);

CREATE TABLE slots (
  id TEXT PRIMARY KEY,
  epoch TEXT NOT NULL,
  start_sample INTEGER NOT NULL CHECK (start_sample >= 0),
  end_sample INTEGER NOT NULL CHECK (end_sample > start_sample),
  start_at_ms INTEGER NOT NULL CHECK (start_at_ms >= 0),
  track_id TEXT REFERENCES tracks(id),
  entry_id TEXT REFERENCES entries(id) ON DELETE SET NULL,
  media_revision TEXT,
  state TEXT NOT NULL CHECK (state IN ('planned', 'playing', 'ended', 'aborted')),
  decision_json TEXT NOT NULL,
  UNIQUE (epoch, start_sample)
) STRICT;

CREATE UNIQUE INDEX one_playing_slot ON slots((1)) WHERE state = 'playing';
CREATE UNIQUE INDEX one_planned_slot ON slots((1)) WHERE state = 'planned';
CREATE INDEX slots_recent ON slots(start_at_ms);
CREATE INDEX slots_track ON slots(track_id, start_at_ms);

CREATE TABLE likes (
  user_id TEXT NOT NULL REFERENCES users(id),
  track_id TEXT NOT NULL REFERENCES tracks(id),
  created_at_ms INTEGER NOT NULL,
  withdrawn_at_ms INTEGER,
  first_credited_at_ms INTEGER,
  PRIMARY KEY (user_id, track_id)
) STRICT;

CREATE INDEX likes_track ON likes(track_id, created_at_ms);

CREATE TABLE reactions (
  slot_id TEXT NOT NULL REFERENCES slots(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id),
  kind TEXT NOT NULL CHECK (kind IN ('fire', 'heart', 'dance', 'wow')),
  cue_sample INTEGER NOT NULL CHECK (cue_sample >= 0),
  at_ms INTEGER NOT NULL,
  hidden_at_ms INTEGER,
  PRIMARY KEY (slot_id, user_id, kind)
) STRICT;

CREATE INDEX reactions_slot_time ON reactions(slot_id, at_ms);

-- Playback telemetry is untrusted. The sequence/position/heartbeat fields let
-- the writer reject regressions and stale delivery; heard_ms is still capped
-- against slot duration and elapsed server time by the application.
CREATE TABLE feedback (
  slot_id TEXT NOT NULL REFERENCES slots(id) ON DELETE CASCADE,
  user_id TEXT NOT NULL REFERENCES users(id),
  handle_id TEXT NOT NULL,
  heard_ms INTEGER NOT NULL DEFAULT 0 CHECK (heard_ms >= 0),
  joined_early INTEGER NOT NULL CHECK (joined_early IN (0, 1)),
  completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1)),
  skipped INTEGER NOT NULL DEFAULT 0 CHECK (skipped IN (0, 1)),
  last_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
  last_position_ms INTEGER NOT NULL DEFAULT 0 CHECK (last_position_ms >= 0),
  last_heartbeat_at_ms INTEGER CHECK (last_heartbeat_at_ms >= 0),
  signal REAL CHECK (signal BETWEEN -1 AND 1),
  finalized_at_ms INTEGER,
  PRIMARY KEY (slot_id, user_id)
) STRICT;

CREATE INDEX feedback_heartbeat ON feedback(last_heartbeat_at_ms);
CREATE INDEX feedback_finalized ON feedback(finalized_at_ms);

CREATE TABLE affinity (
  kind TEXT NOT NULL CHECK (kind IN ('track', 'genre')),
  key TEXT NOT NULL,
  value REAL NOT NULL CHECK (value BETWEEN -1 AND 1),
  effective_n REAL NOT NULL CHECK (effective_n >= 0),
  calculated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (kind, key)
) STRICT;

CREATE TABLE analysis (
  track_id TEXT NOT NULL REFERENCES tracks(id),
  media_revision TEXT NOT NULL,
  algorithm_version INTEGER NOT NULL,
  duration_ms INTEGER NOT NULL CHECK (duration_ms > 0),
  peaks_json TEXT NOT NULL,
  bpm REAL,
  beats_json TEXT,
  confidence REAL CHECK (confidence BETWEEN 0 AND 1),
  PRIMARY KEY (track_id, media_revision, algorithm_version)
) STRICT;

-- Durable SSE outbox. AUTOINCREMENT prevents integer reuse within a deployment
-- database; restored snapshots rotate the station epoch.
CREATE TABLE events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  epoch TEXT NOT NULL,
  type TEXT NOT NULL,
  data_json TEXT NOT NULL,
  at_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX events_recent ON events(at_ms);
CREATE INDEX events_epoch_seq ON events(epoch, seq);

CREATE TABLE audit (
  id INTEGER PRIMARY KEY,
  actor_id TEXT REFERENCES users(id),
  action TEXT NOT NULL,
  target TEXT,
  at_ms INTEGER NOT NULL,
  detail_json TEXT NOT NULL
) STRICT;
