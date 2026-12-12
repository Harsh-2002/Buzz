// Package download prepares stable, verified download artifacts. An original
// source is delivered unchanged when the browser can play it; otherwise a
// bounded MP3 rendition is prepared through Jellyfin for a source the browser
// cannot play directly. A lifecycle sweep bounds the app-owned artifacts
// directory, expires stale partials, and evicts playback renditions before
// user-requested downloads.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	// Profile is the original-source download profile. The historical value is
	// retained so an already-prepared direct MP3 rendition keeps its ID; the
	// artifact may now hold any browser-playable original format.
	Profile = "direct-mp3-v1"
	// ConvertedProfile stores a Jellyfin-prepared MP3 rendition for a source
	// the requesting browser cannot play offline.
	ConvertedProfile = "converted-mp3-v1"
	// PlaybackProfile stores a bounded progressive-playback rendition. It is
	// never exposed as a download.
	PlaybackProfile = "compatible-mp3-v1"
	DefaultMaxBytes = 128 << 20
	DefaultAttempts = 3
	defaultTimeout  = 2 * time.Minute
)

var (
	ErrExhausted = errors.New("download preparation exhausted")
	ErrClosed    = errors.New("download manager closed")
)

const (
	prepWorkers = 2
	prepPending = 8
	lockStripes = 64
)

type State string

const (
	Preparing State = "preparing"
	Ready     State = "ready"
	Failed    State = "failed"
)

type Upstream interface {
	Stream(ctx context.Context, token, deviceID, userID, trackID, sourceID, playSessionID, rangeHeader, ifRange string, head bool) (*http.Response, error)
}

type compatibleUpstream interface {
	CompatibleMP3(ctx context.Context, token, deviceID, userID, trackID, sourceID string) (*http.Response, error)
}

type Manager struct {
	store        *store.Store
	upstream     Upstream
	dataDir      string
	artifactsDir string
	maxBytes     int64
	maxAttempts  int
	timeout      time.Duration
	logger       *slog.Logger
	now          func() time.Time

	diskCap             int64
	playbackDiskCap     int64
	playbackMaxAge      time.Duration
	downloadMaxAge      time.Duration
	failedMaxAge        time.Duration
	orphanMaxAge        time.Duration
	orphanEvictAge      time.Duration
	partMaxAge          time.Duration
	playbackMinEvictAge time.Duration
	downloadMinEvictAge time.Duration
	janitorInterval     time.Duration
	makeRoomInterval    time.Duration
	dbTimeout           time.Duration
	// lastSweepAt and the totals bound repeated storage checks while a large
	// album queues many tracks. They are guarded by cleanupMu.
	lastSweepAt       time.Time
	lastSweepTotal    int64
	lastSweepPlayback int64

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	jobs      chan prepJob
	pending   map[string]struct{}
	closed    bool
	closeOnce sync.Once
	mu        sync.Mutex
	locks     [lockStripes]sync.Mutex

	cleanupMu       sync.Mutex
	artifactMu      sync.RWMutex
	useMu           sync.Mutex
	lastUsed        map[string]time.Time
	pressureMu      sync.Mutex
	lastPressureLog time.Time
}

type prepJob struct {
	input            Input
	id               string
	preserveAttempts bool
}

type Input struct {
	// Converted asks Jellyfin for an MP3 rendition of a source the requesting
	// browser cannot play offline. CompatiblePlayback keeps the separate,
	// bounded playback artifact path.
	Converted          bool
	CompatiblePlayback bool
	TrackID            string
	UpstreamTrackID    string
	SourceID           string
	SourceValidator    string
	ContentType        string
	Token              string
	DeviceID           string
	UserID             string
}

func (in Input) profile() string {
	switch {
	case in.Converted:
		return ConvertedProfile
	case in.CompatiblePlayback:
		return PlaybackProfile
	default:
		return Profile
	}
}

// IsDownloadProfile reports whether a rendition profile is safe to expose on a
// download-manifest or download-file route. Playback artifacts stay private.
func IsDownloadProfile(profile string) bool {
	switch profile {
	case Profile, ConvertedProfile:
		return true
	default:
		return false
	}
}

type Artifact struct {
	ID              string
	TrackID         string
	SourceID        string
	SourceValidator string
	Profile         string
	State           State
	ContentType     string
	Bytes           int64
	SHA256          string
	ETag            string
	Path            string
	Attempts        int
}

func NewManager(st *store.Store, upstream Upstream, dataDir string, logger *slog.Logger) (*Manager, error) {
	if st == nil || upstream == nil || dataDir == "" {
		return nil, errors.New("download: store, upstream, and data directory are required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	artifactsDir := filepath.Join(dataDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		return nil, fmt.Errorf("download: create artifacts directory: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		store: st, upstream: upstream, dataDir: dataDir, artifactsDir: artifactsDir,
		maxBytes: DefaultMaxBytes, maxAttempts: DefaultAttempts, timeout: defaultTimeout,
		logger: logger, now: time.Now, ctx: ctx, cancel: cancel,
		jobs: make(chan prepJob, prepPending), pending: make(map[string]struct{}),
		diskCap: DefaultDiskCap, playbackDiskCap: DefaultPlaybackDiskCap,
		playbackMaxAge: DefaultPlaybackMaxAge, downloadMaxAge: DefaultDownloadMaxAge,
		failedMaxAge: defaultFailedMaxAge, orphanMaxAge: defaultOrphanMaxAge,
		orphanEvictAge: defaultOrphanEvictAge, partMaxAge: defaultPartMaxAge,
		playbackMinEvictAge: defaultPlaybackMinEvictAge,
		downloadMinEvictAge: defaultDownloadMinEvictAge,
		janitorInterval:     defaultJanitorInterval,
		makeRoomInterval:    defaultMakeRoomInterval,
		dbTimeout:           defaultDBTimeout,
		lastUsed:            make(map[string]time.Time),
	}
	// Clean up files left by a previous process before serving new work. A
	// cleanup failure must not prevent the service from starting; the janitor
	// and the pre-preparation check retry it.
	initCtx, initCancel := context.WithTimeout(context.Background(), defaultCleanupTimeout)
	if _, _, err := m.cleanup(initCtx, ""); err != nil && !errors.Is(err, context.Canceled) {
		logger.Warn("initial download cleanup did not finish", "reason", err.Error())
	}
	initCancel()
	for i := 0; i < prepWorkers; i++ {
		m.wg.Add(1)
		go m.worker()
	}
	m.wg.Add(1)
	go m.janitor()
	return m, nil
}

// Close cancels active preparation, drops queued work that has not started,
// drains workers, and prevents new work. Because queued jobs never create a
// rendition row or consume an attempt, dropping them is safe. App shutdown
// must call this before closing the store or fake upstream.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		m.cancel()
		m.wg.Wait()
	})
}

// FindSource returns the current source with the requested upstream ID. It is
// used to revalidate a stored rendition without choosing a format for the
// requesting browser.
func FindSource(track *catalog.Track, sourceID string) (catalog.MediaSource, bool) {
	if track == nil || sourceID == "" {
		return catalog.MediaSource{}, false
	}
	for _, source := range track.MediaSources {
		if source.SourceID == sourceID {
			return source, true
		}
	}
	return catalog.MediaSource{}, false
}

// SourceValidator prefers the upstream MediaSource ETag. Jellyfin's field is
// optional and may be absent for local files; the metadata fallback detects
// most replacements but cannot detect a content swap that preserves source ID,
// size, bitrate, container, codec, and duration.
func SourceValidator(track *catalog.Track, source catalog.MediaSource) string {
	if source.ETag != "" {
		return source.ETag
	}
	sum := sha256.Sum256([]byte("download-source\x00" + source.SourceID + "\x00" +
		strconv.FormatInt(source.Size, 10) + "\x00" + strconv.Itoa(source.Bitrate) + "\x00" +
		source.ContentType + "\x00" + source.Container + "\x00" + source.Codec + "\x00" +
		strconv.FormatInt(track.DurationMs, 10)))
	return "derived:" + hex.EncodeToString(sum[:16])
}

func RenditionID(trackID, sourceID, validator string) string {
	return renditionID(Profile, trackID, sourceID, validator)
}

func renditionID(profile, trackID, sourceID, validator string) string {
	sum := sha256.Sum256([]byte("download-rendition\x00" + profile + "\x00" + trackID + "\x00" + sourceID + "\x00" + validator))
	return "rnd_" + hex.EncodeToString(sum[:24])
}

func (m *Manager) Ensure(ctx context.Context, in Input) (*Artifact, State, error) {
	if in.TrackID == "" || in.SourceID == "" || in.SourceValidator == "" {
		return nil, Failed, errors.New("download: incomplete source")
	}
	id := renditionID(in.profile(), in.TrackID, in.SourceID, in.SourceValidator)
	lock := m.lockFor(id)
	lock.Lock()
	defer lock.Unlock()

	row, err := m.store.GetRendition(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, Failed, err
	}
	preserveAttempts := false
	if row != nil {
		artifact := artifactFrom(row)
		switch State(row.State) {
		case Ready:
			if m.fileMatches(row) {
				m.recordUse(id)
				return artifact, Ready, nil
			}
			// The file was evicted or removed externally. Regenerate without
			// spending the normal attempt budget; the persisted row still has
			// the source identity and digest fields.
			preserveAttempts = true
		case Preparing:
			if m.now().UTC().Sub(row.UpdatedAt) < m.timeout {
				return artifact, Preparing, nil
			}
			preserveAttempts = true
		case Failed:
			preserveAttempts = renditionEvicted(row)
		}
		if row.Attempts >= m.maxAttempts && !preserveAttempts {
			artifact.State = Failed
			return artifact, Failed, ErrExhausted
		}
	}

	// Check whether this rendition is already queued, and whether the small
	// preparation queue can accept work at all, before touching storage. A
	// manifest poll for an album whose tracks are already preparing must not
	// trigger a directory-wide sweep.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, Failed, ErrClosed
	}
	if _, queued := m.pending[id]; queued {
		m.mu.Unlock()
		return preparingArtifact(in, id, row), Preparing, nil
	}
	queueFull := len(m.jobs) >= cap(m.jobs)
	m.mu.Unlock()
	if queueFull {
		// Backpressure: do not create or advance a rendition attempt until a
		// worker can actually start. The caller retries with a preparing
		// response.
		return preparingArtifact(in, id, row), Preparing, nil
	}

	if err := m.makeRoom(ctx, in.profile(), id); err != nil {
		if errors.Is(err, errStoragePressure) {
			m.logPressure(in.profile(), err)
			// Storage pressure is retryable: do not create a rendition row or
			// consume an attempt. The caller sees the same bounded preparing
			// state as queue backpressure.
			return preparingArtifact(in, id, row), Preparing, nil
		}
		m.logger.Warn("download storage check failed", "rendition", id, "reason", err.Error())
	}

	// Recheck after the sweep. Another request may have queued this ID while
	// makeRoom released the room lock, and the queue may have filled.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, Failed, ErrClosed
	}
	if _, queued := m.pending[id]; queued {
		m.mu.Unlock()
		return preparingArtifact(in, id, row), Preparing, nil
	}
	select {
	case m.jobs <- prepJob{input: in, id: id, preserveAttempts: preserveAttempts}:
		m.pending[id] = struct{}{}
		m.mu.Unlock()
		return preparingArtifact(in, id, row), Preparing, nil
	default:
		// Backpressure: do not create or advance a rendition attempt until a
		// worker actually starts. The caller retries with a preparing response.
		m.mu.Unlock()
		return preparingArtifact(in, id, row), Preparing, nil
	}
}

func preparingArtifact(in Input, id string, row *store.Rendition) *Artifact {
	contentType := in.ContentType
	if in.Converted || in.CompatiblePlayback {
		contentType = "audio/mpeg"
	}
	if row != nil {
		artifact := artifactFrom(row)
		artifact.State = Preparing
		return artifact
	}
	return &Artifact{
		ID: id, TrackID: in.TrackID, SourceID: in.SourceID,
		SourceValidator: in.SourceValidator, Profile: in.profile(), State: Preparing,
		ContentType: contentType,
	}
}

func (m *Manager) worker() {
	defer m.wg.Done()
	for {
		select {
		case <-m.ctx.Done():
			return
		case job, ok := <-m.jobs:
			if !ok {
				return
			}
			m.run(job)
		}
	}
}

func (m *Manager) run(job prepJob) {
	defer func() {
		m.mu.Lock()
		delete(m.pending, job.id)
		m.mu.Unlock()
	}()
	if m.ctx.Err() != nil {
		return
	}
	if !job.preserveAttempts {
		ctx, cancel := context.WithTimeout(m.ctx, m.dbTimeout)
		err := m.store.BeginRendition(ctx, store.RenditionInput{
			ID: job.id, TrackID: job.input.TrackID, SourceID: job.input.SourceID,
			SourceValidator: job.input.SourceValidator, Profile: job.input.profile(),
		})
		cancel()
		if err != nil {
			// A blocked or failed metadata write must release the worker and
			// the pending ID; otherwise Close and the queue can stall forever.
			m.logger.Warn("download preparation could not start", "rendition", job.id, "reason", err.Error())
			return
		}
	}
	m.prepare(job.input, job.id)
}

func (m *Manager) Get(ctx context.Context, id string) (*Artifact, error) {
	row, err := m.store.GetRendition(ctx, id)
	if err != nil {
		return nil, err
	}
	return artifactFrom(row), nil
}

func (m *Manager) Open(artifact *Artifact) (*os.File, error) {
	if artifact == nil || artifact.Path == "" {
		return nil, store.ErrNotFound
	}
	clean := filepath.Clean(artifact.Path)
	if !strings.HasPrefix(clean, "artifacts"+string(os.PathSeparator)) || strings.HasPrefix(clean, "..") {
		return nil, store.ErrNotFound
	}
	// Cleanup takes the write side. This prevents a file from being removed
	// between the readiness check and the open; once open, Unix unlink
	// semantics keep the existing reader valid.
	m.artifactMu.RLock()
	file, err := os.Open(filepath.Join(m.dataDir, clean))
	m.artifactMu.RUnlock()
	if err != nil {
		return nil, err
	}
	m.recordUse(artifact.ID)
	return file, nil
}

func (m *Manager) lockFor(id string) *sync.Mutex {
	var hash uint32 = 2166136261
	for i := 0; i < len(id); i++ {
		hash ^= uint32(id[i])
		hash *= 16777619
	}
	return &m.locks[hash%lockStripes]
}

func (m *Manager) fileMatches(row *store.Rendition) bool {
	if row.Bytes <= 0 || row.Path == "" {
		return false
	}
	clean := filepath.Clean(row.Path)
	if !strings.HasPrefix(clean, "artifacts"+string(os.PathSeparator)) || strings.HasPrefix(clean, "..") {
		return false
	}
	m.artifactMu.RLock()
	info, err := os.Stat(filepath.Join(m.dataDir, clean))
	m.artifactMu.RUnlock()
	return err == nil && info.Mode().IsRegular() && info.Size() == row.Bytes
}

func artifactFrom(row *store.Rendition) *Artifact {
	return &Artifact{
		ID: row.ID, TrackID: row.TrackID, SourceID: row.SourceID,
		SourceValidator: row.SourceValidator, Profile: row.Profile, State: State(row.State),
		ContentType: row.ContentType, Bytes: row.Bytes, SHA256: row.SHA256, ETag: row.ETag,
		Path: row.Path, Attempts: row.Attempts,
	}
}

func (m *Manager) prepare(in Input, id string) {
	ctx, cancel := context.WithTimeout(m.ctx, m.timeout)
	defer cancel()
	converted := in.Converted || in.CompatiblePlayback
	var response *http.Response
	var err error
	if converted {
		upstream, ok := m.upstream.(compatibleUpstream)
		if !ok {
			m.fail(id, "Jellyfin conversion is unavailable")
			return
		}
		response, err = upstream.CompatibleMP3(ctx, in.Token, in.DeviceID, in.UserID, in.UpstreamTrackID, in.SourceID)
	} else {
		// static=true returns the source file itself rather than a transcode.
		response, err = m.upstream.Stream(ctx, in.Token, in.DeviceID, in.UserID,
			in.UpstreamTrackID, in.SourceID, "", "", "", false)
	}
	if err != nil {
		if converted {
			m.fail(id, "upstream compatibility request failed")
		} else {
			m.fail(id, "upstream stream failed")
		}
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		m.fail(id, fmt.Sprintf("upstream returned status %d", response.StatusCode))
		return
	}
	contentType, _, parseErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
	contentType = normalizeAudioType(contentType)
	if parseErr != nil || !strings.HasPrefix(contentType, "audio/") {
		m.fail(id, "upstream did not return audio")
		return
	}
	if converted {
		if contentType != "audio/mpeg" {
			m.fail(id, "upstream did not return MP3 audio")
			return
		}
		contentType = "audio/mpeg"
	} else if in.ContentType != "" && !sameAudioType(in.ContentType, contentType) {
		// A static source must stay the source the catalog selected. Silently
		// storing a transcode under the original profile would break the
		// rendition ID's meaning and the manifest's content type.
		m.fail(id, "upstream returned a different audio format")
		return
	}
	if response.ContentLength > m.maxBytes {
		m.fail(id, "artifact exceeds size limit")
		return
	}
	if err := os.MkdirAll(m.artifactsDir, 0o700); err != nil {
		m.fail(id, "artifact directory unavailable")
		return
	}
	temp, err := os.CreateTemp(m.artifactsDir, ".part-"+id+"-*")
	if err != nil {
		m.fail(id, "artifact temporary file unavailable")
		return
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	hash := sha256.New()
	written, err := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(response.Body, m.maxBytes+1))
	if err != nil {
		cleanup()
		m.fail(id, "artifact write failed")
		return
	}
	if written == 0 || written > m.maxBytes {
		cleanup()
		m.fail(id, "artifact exceeds size limit")
		return
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		m.fail(id, "artifact sync failed")
		return
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		m.fail(id, "artifact close failed")
		return
	}
	if err := os.Chmod(tempName, 0o600); err != nil {
		_ = os.Remove(tempName)
		m.fail(id, "artifact permissions failed")
		return
	}
	if (m.diskCap > 0 && written > m.diskCap) ||
		(in.profile() == PlaybackProfile && m.playbackDiskCap > 0 && written > m.playbackDiskCap) {
		cleanup()
		m.fail(id, "artifact exceeds storage cap")
		return
	}
	if err := m.enforceFinal(ctx, id, in.profile()); err != nil {
		if errors.Is(err, errStoragePressure) {
			m.logPressure(in.profile(), err)
			cleanup()
			m.abandon(id, "storage cap reached")
			return
		}
		m.logger.Warn("download storage check failed before publish", "rendition", id, "reason", err.Error())
	}
	name := artifactFileName(id, contentType)
	finalName := filepath.Join(m.artifactsDir, name)
	if err := os.Rename(tempName, finalName); err != nil {
		_ = os.Remove(tempName)
		m.fail(id, "artifact rename failed")
		return
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	etag := `"` + in.TrackID + "-" + digest[:16] + `"`
	relative := filepath.Join("artifacts", name)
	metaCtx, stopMeta := context.WithTimeout(m.ctx, m.dbTimeout)
	err = m.store.MarkRenditionReady(metaCtx, id, contentType, written, digest, etag, relative)
	stopMeta()
	if err != nil {
		_ = os.Remove(finalName)
		m.fail(id, "artifact metadata failed")
	}
}

func normalizeAudioType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if index := strings.IndexByte(value, ';'); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	switch value {
	case "audio/x-wav", "audio/wave", "audio/vnd.wave":
		return "audio/wav"
	case "audio/x-flac":
		return "audio/flac"
	case "audio/x-m4a", "audio/m4a", "audio/x-mp4":
		return "audio/mp4"
	case "audio/x-ogg", "application/ogg":
		return "audio/ogg"
	case "audio/x-opus":
		return "audio/opus"
	case "audio/x-mpeg", "audio/mp3":
		return "audio/mpeg"
	}
	return value
}

func sameAudioType(expected, actual string) bool {
	expected, actual = normalizeAudioType(expected), normalizeAudioType(actual)
	if expected == actual {
		return true
	}
	// Opus is carried in Ogg; Jellyfin and browsers disagree on whether the
	// MIME type names the container or the codec.
	return (expected == "audio/ogg" && actual == "audio/opus") ||
		(expected == "audio/opus" && actual == "audio/ogg")
}

// artifactFileName keeps legacy direct-MP3 artifacts on their historical .mp3
// name while non-MP3 originals use one neutral extension. The content type is
// recorded separately and is what clients see.
func artifactFileName(id, contentType string) string {
	if normalizeAudioType(contentType) == "audio/mpeg" {
		return id + ".mp3"
	}
	return id + ".audio"
}

func (m *Manager) fail(id, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.ctx.Err() != nil {
		// Shutdown cancellation is not a preparation failure: release the
		// attempt so the next run can retry with the full budget.
		m.logger.Info("download preparation interrupted", "rendition", id)
		_ = m.store.AbandonRendition(ctx, id, message)
		return
	}
	m.logger.Warn("download preparation failed", "rendition", id, "reason", message)
	_ = m.store.MarkRenditionFailed(ctx, id, message)
}

// abandon releases a preparation that could not start or publish without
// consuming an attempt. It is used for shutdown and storage backpressure,
// both of which are retryable rather than a source or encoder failure.
func (m *Manager) abandon(id, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.logger.Info("download preparation deferred", "rendition", id, "reason", message)
	_ = m.store.AbandonRendition(ctx, id, message)
}
