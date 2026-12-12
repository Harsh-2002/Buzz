package download

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// Bounded lifecycle defaults. The artifacts directory is app-owned; cleanup
// only considers files named by this manager. Media rows stay in the store.
const (
	// DefaultDiskCap bounds all regular files under the artifacts directory
	// (512 MiB for the first release-hardening pass).
	DefaultDiskCap int64 = 512 << 20
	// DefaultPlaybackDiskCap bounds compatible playback renditions (256 MiB),
	// which are cheaper to regenerate than user-requested downloads.
	DefaultPlaybackDiskCap int64 = 256 << 20
	// DefaultPlaybackMaxAge expires an unused compatible playback rendition.
	DefaultPlaybackMaxAge = 7 * 24 * time.Hour
	// DefaultDownloadMaxAge expires an unused direct-download rendition.
	DefaultDownloadMaxAge = 30 * 24 * time.Hour

	defaultFailedMaxAge        = 24 * time.Hour
	defaultOrphanMaxAge        = 7 * 24 * time.Hour
	defaultOrphanEvictAge      = time.Hour
	defaultPartMaxAge          = 15 * time.Minute
	defaultPlaybackMinEvictAge = 10 * time.Minute
	defaultDownloadMinEvictAge = 6 * time.Hour
	defaultJanitorInterval     = 15 * time.Minute
	defaultCleanupTimeout      = 30 * time.Second
	defaultMakeRoomInterval    = 5 * time.Second
	defaultDBTimeout           = 5 * time.Second
)

const (
	maxInt64      = int64(^uint64(0) >> 1)
	evictedPrefix = "artifact evicted: "
)

var errStoragePressure = errors.New("download storage pressure")

func renditionEvicted(row *store.Rendition) bool {
	return row != nil && State(row.State) == Failed && strings.HasPrefix(row.Error, evictedPrefix)
}

type artifactEntry struct {
	path    string
	id      string
	size    int64
	part    bool
	row     *store.Rendition
	rowErr  bool
	lastUse time.Time
}

func (e artifactEntry) profile() string {
	if e.row == nil {
		return ""
	}
	return e.row.Profile
}

func (e artifactEntry) playback() bool {
	return e.profile() == PlaybackProfile
}

func (e artifactEntry) readyValid() bool {
	if e.part || e.row == nil || e.row.State != string(Ready) {
		return false
	}
	return rowPathMatchesName(e.row, e.path) && e.row.Bytes > 0 && e.row.Bytes == e.size
}

// rowPathMatchesName verifies that the row points at the artifact file found on
// disk, without assuming a single extension. Newer originals use .audio while
// legacy direct-MP3 renditions keep .mp3.
func rowPathMatchesName(row *store.Rendition, path string) bool {
	if row == nil {
		return false
	}
	clean := filepath.Clean(row.Path)
	if !strings.HasPrefix(clean, "artifacts"+string(os.PathSeparator)) || strings.HasPrefix(clean, "..") {
		return false
	}
	return filepath.Base(clean) == filepath.Base(path)
}

func artifactIDFromName(name string) (string, bool) {
	const prefix = "rnd_"
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	id, ok := strings.CutSuffix(name, ".mp3")
	if !ok {
		id, ok = strings.CutSuffix(name, ".audio")
	}
	if !ok {
		return "", false
	}
	if len(id) != len(prefix)+48 || !lowerHex(id[len(prefix):]) {
		return "", false
	}
	return id, true
}

func partIDFromName(name string) (string, bool) {
	const prefix = ".part-rnd_"
	if !strings.HasPrefix(name, prefix) {
		return "", false
	}
	idEnd := len(".part-") + len("rnd_") + 48
	if len(name) < idEnd+1 || name[idEnd] != '-' {
		return "", false
	}
	id := name[len(".part-"):idEnd]
	if !strings.HasPrefix(id, "rnd_") || !lowerHex(id[len("rnd_"):]) {
		return "", false
	}
	return id, true
}

func lowerHex(value string) bool {
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return value != ""
}

func (m *Manager) janitor() {
	defer m.wg.Done()
	interval := m.janitorInterval
	if interval <= 0 {
		interval = defaultJanitorInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(m.ctx, defaultCleanupTimeout)
			if _, _, err := m.cleanup(ctx, ""); err != nil && !errors.Is(err, context.Canceled) {
				m.logger.Warn("download cleanup did not finish", "reason", err.Error())
			}
			cancel()
		}
	}
}

// cleanup removes expired files and evicts to the configured hard caps. It is
// serialized with other sweeps but not with preparation; pending IDs and open
// files are protected by the pending set and artifactMu.
func (m *Manager) cleanup(ctx context.Context, excludeID string) (int64, int64, error) {
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	return m.cleanupLocked(ctx, excludeID, m.diskCap, m.playbackDiskCap)
}

func (m *Manager) makeRoom(ctx context.Context, profile, excludeID string) error {
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	now := m.now()
	totalTarget := m.target(m.diskCap, m.maxBytes)
	playbackTarget := m.target(m.playbackDiskCap, m.maxBytes)
	var usage, playbackUsage int64
	if m.makeRoomInterval > 0 && !m.lastSweepAt.IsZero() &&
		now.Sub(m.lastSweepAt) < m.makeRoomInterval {
		// A recent sweep already evicted to its target. Reusing its totals
		// keeps an album manifest from scanning the same directory once per
		// track; final publication still checks the hard cap.
		usage, playbackUsage = m.lastSweepTotal, m.lastSweepPlayback
	} else {
		var err error
		usage, playbackUsage, err = m.cleanupLocked(ctx, excludeID, totalTarget, playbackTarget)
		if err != nil {
			return err
		}
	}
	if m.diskCap > 0 && (usage >= m.diskCap || usage > totalTarget) {
		return fmt.Errorf("%w: usage=%d cap=%d", errStoragePressure, usage, m.diskCap)
	}
	if profile == PlaybackProfile && m.playbackDiskCap > 0 &&
		(playbackUsage >= m.playbackDiskCap || playbackUsage > playbackTarget) {
		return fmt.Errorf("%w: playback usage=%d cap=%d", errStoragePressure, playbackUsage, m.playbackDiskCap)
	}
	return nil
}

func (m *Manager) enforceFinal(ctx context.Context, excludeID, profile string) error {
	m.cleanupMu.Lock()
	defer m.cleanupMu.Unlock()
	usage, playbackUsage, err := m.cleanupLocked(ctx, excludeID, m.diskCap, m.playbackDiskCap)
	if err != nil {
		return err
	}
	if m.diskCap > 0 && usage > m.diskCap {
		return fmt.Errorf("%w: usage=%d cap=%d", errStoragePressure, usage, m.diskCap)
	}
	if profile == PlaybackProfile && m.playbackDiskCap > 0 && playbackUsage > m.playbackDiskCap {
		return fmt.Errorf("%w: playback usage=%d cap=%d", errStoragePressure, playbackUsage, m.playbackDiskCap)
	}
	return nil
}

// target leaves a small preflight reserve below a hard cap. The reserve is
// 1/16 of the cap, capped at one maximum artifact. Final publication still
// checks the hard cap with the completed temporary file included.
func (m *Manager) target(capacity, maxArtifact int64) int64 {
	if capacity <= 0 {
		return maxInt64
	}
	reserve := capacity / 16
	if maxArtifact > 0 && reserve > maxArtifact {
		reserve = maxArtifact
	}
	if reserve < 1 {
		reserve = 1
	}
	target := capacity - reserve
	if target < 1 {
		target = 1
	}
	return target
}

func (m *Manager) cleanupLocked(ctx context.Context, excludeID string, targetTotal, targetPlayback int64) (int64, int64, error) {
	entries, total, playback, err := m.scanArtifacts(ctx)
	if err != nil {
		return 0, 0, err
	}
	now := m.now().UTC()
	pending := m.pendingSnapshot()

	kept := entries[:0]
	for _, entry := range entries {
		reason, remove := m.expiryReason(entry, now, pending)
		if !remove || !m.removeEntry(entry, reason) {
			kept = append(kept, entry)
			continue
		}
		total -= entry.size
		if entry.playback() {
			playback -= entry.size
		}
	}
	entries = kept

	if targetPlayback <= 0 {
		targetPlayback = maxInt64
	}
	for playback > targetPlayback {
		index := m.evictCandidate(entries, now, pending, excludeID, true)
		if index < 0 {
			break
		}
		entry := entries[index]
		if !m.removeEntry(entry, "playback storage cap") {
			break
		}
		total -= entry.size
		playback -= entry.size
		entries = append(entries[:index], entries[index+1:]...)
	}

	if targetTotal <= 0 {
		targetTotal = maxInt64
	}
	for total > targetTotal {
		index := m.evictCandidate(entries, now, pending, excludeID, false)
		if index < 0 {
			break
		}
		entry := entries[index]
		if !m.removeEntry(entry, "storage cap") {
			break
		}
		total -= entry.size
		if entry.playback() {
			playback -= entry.size
		}
		entries = append(entries[:index], entries[index+1:]...)
	}

	m.pruneUse(entries)
	m.lastSweepAt = m.now()
	m.lastSweepTotal = total
	m.lastSweepPlayback = playback
	return total, playback, nil
}

func (m *Manager) expiryReason(entry artifactEntry, now time.Time, pending map[string]bool) (string, bool) {
	if entry.part {
		if pending[entry.id] {
			return "", false
		}
		if m.partMaxAge > 0 && now.Sub(entry.lastUse) > m.partMaxAge {
			return "stale partial", true
		}
		return "", false
	}
	if entry.rowErr {
		return "", false
	}
	if entry.row == nil {
		if m.orphanMaxAge > 0 && now.Sub(entry.lastUse) > m.orphanMaxAge {
			return "orphaned artifact", true
		}
		return "", false
	}
	if !rowPathMatchesName(entry.row, entry.path) {
		// The file is in the app-owned directory but the persisted row points
		// somewhere else. Do not guess which one is authoritative.
		return "", false
	}
	switch State(entry.row.State) {
	case Ready:
		if !entry.readyValid() {
			return "missing or damaged", true
		}
		if entry.playback() {
			if m.playbackMaxAge > 0 && now.Sub(entry.lastUse) > m.playbackMaxAge {
				return "expired playback", true
			}
		} else if m.downloadMaxAge > 0 && now.Sub(entry.lastUse) > m.downloadMaxAge {
			return "expired download", true
		}
	case Preparing:
		if !pending[entry.id] && m.timeout > 0 && now.Sub(entry.lastUse) > m.timeout {
			return "stale preparation", true
		}
	case Failed:
		if m.failedMaxAge > 0 && now.Sub(entry.lastUse) > m.failedMaxAge {
			return "failed artifact", true
		}
	}
	return "", false
}

func (m *Manager) evictCandidate(entries []artifactEntry, now time.Time, pending map[string]bool, excludeID string, playbackOnly bool) int {
	candidates := make([]int, 0, len(entries))
	for i, entry := range entries {
		if !m.canEvict(entry, now, pending, excludeID, playbackOnly) {
			continue
		}
		candidates = append(candidates, i)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := entries[candidates[i]], entries[candidates[j]]
		leftRank, rightRank := evictRank(left), evictRank(right)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		return left.lastUse.Before(right.lastUse)
	})
	if len(candidates) > 0 {
		return candidates[0]
	}
	return -1
}

func (m *Manager) canEvict(entry artifactEntry, now time.Time, pending map[string]bool, excludeID string, playbackOnly bool) bool {
	if pending[entry.id] || entry.id == excludeID || entry.rowErr {
		return false
	}
	if playbackOnly && !entry.playback() {
		return false
	}
	if entry.part {
		return true
	}
	if entry.row == nil {
		if playbackOnly {
			return false
		}
		return m.orphanEvictAge >= 0 && now.Sub(entry.lastUse) >= m.orphanEvictAge
	}
	if !rowPathMatchesName(entry.row, entry.path) {
		return false
	}
	switch State(entry.row.State) {
	case Failed:
		return true
	case Preparing:
		return m.timeout <= 0 || now.Sub(entry.lastUse) > m.timeout
	case Ready:
		age := now.Sub(entry.lastUse)
		if !entry.readyValid() {
			return true
		}
		if entry.playback() {
			return m.playbackMinEvictAge <= 0 || age >= m.playbackMinEvictAge
		}
		return m.downloadMinEvictAge <= 0 || age >= m.downloadMinEvictAge
	default:
		return false
	}
}

func evictRank(entry artifactEntry) int {
	if entry.part {
		return 0
	}
	if entry.row == nil {
		return 2
	}
	switch State(entry.row.State) {
	case Failed:
		return 1
	case Preparing:
		return 1
	case Ready:
		if !entry.readyValid() {
			return 1
		}
		if entry.playback() {
			return 3
		}
		return 4
	default:
		return 5
	}
}

func (m *Manager) scanArtifacts(ctx context.Context) ([]artifactEntry, int64, int64, error) {
	dirEntries, err := os.ReadDir(m.artifactsDir)
	if err != nil {
		return nil, 0, 0, err
	}
	uses := m.useSnapshot()
	entries := make([]artifactEntry, 0, len(dirEntries))
	ids := make([]string, 0, len(dirEntries))
	var total, playback int64
	for _, dirEntry := range dirEntries {
		if dirEntry.IsDir() || dirEntry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := dirEntry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		total += info.Size()
		name := dirEntry.Name()
		id, ok := artifactIDFromName(name)
		part := false
		if !ok {
			partID, isPart := partIDFromName(name)
			if !isPart {
				// Unknown files are counted in total usage but never deleted.
				continue
			}
			id, part = partID, true
		}
		entry := artifactEntry{
			path: filepath.Join(m.artifactsDir, name), id: id, size: info.Size(),
			part: part, lastUse: info.ModTime().UTC(),
		}
		if use, ok := uses[id]; ok && use.After(entry.lastUse) {
			entry.lastUse = use
		}
		entries = append(entries, entry)
		ids = append(ids, id)
	}
	rows, err := m.store.GetRenditions(ctx, ids)
	if err != nil {
		// Preserve the previous per-file tolerance: a failed lookup must not
		// make the scan delete artifacts it cannot identify. Mark the whole
		// batch unreadable and keep them.
		m.logger.Debug("download rendition batch lookup failed", "count", len(ids), "reason", err.Error())
		for index := range entries {
			entries[index].rowErr = true
			if entries[index].playback() {
				playback += entries[index].size
			}
		}
		return entries, total, playback, nil
	}
	for index := range entries {
		entry := &entries[index]
		if row, ok := rows[entry.id]; ok {
			entry.row = row
			if row.UpdatedAt.After(entry.lastUse) {
				entry.lastUse = row.UpdatedAt.UTC()
			}
		}
		if entry.playback() {
			playback += entry.size
		}
	}
	return entries, total, playback, nil
}

func (m *Manager) removeEntry(entry artifactEntry, reason string) bool {
	// Re-check the authoritative pending set while holding m.mu, so a job
	// cannot be queued between the snapshot scan and the unlink. A pending ID
	// may be about to publish this exact path.
	m.mu.Lock()
	_, pending := m.pending[entry.id]
	// A valid final Ready artifact may still be pending for the few
	// instructions between MarkRenditionReady and the worker's pending-map
	// cleanup. It is complete, so age/cap policy may remove it. Partial files,
	// failed rows, and retries stay protected.
	readyPublished := !entry.part && entry.row != nil &&
		State(entry.row.State) == Ready && entry.readyValid()
	if pending && !readyPublished {
		m.mu.Unlock()
		return false
	}
	m.artifactMu.Lock()
	err := os.Remove(entry.path)
	m.artifactMu.Unlock()
	m.mu.Unlock()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		m.logger.Warn("download artifact could not be removed", "rendition", entry.id, "reason", err.Error())
		return false
	}
	metaCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if entry.row != nil {
		if entry.part {
			if State(entry.row.State) == Preparing {
				_ = m.store.AbandonRendition(metaCtx, entry.id, "artifact evicted: "+reason)
			}
		} else {
			switch State(entry.row.State) {
			case Ready:
				_ = m.store.MarkRenditionFailed(metaCtx, entry.id, evictedPrefix+reason)
			case Preparing:
				_ = m.store.AbandonRendition(metaCtx, entry.id, "artifact evicted: "+reason)
			}
		}
	}
	m.forgetUse(entry.id)
	m.logger.Info("download artifact removed", "rendition", entry.id, "reason", reason, "bytes", entry.size)
	return true
}

func (m *Manager) pendingSnapshot() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.pending))
	for id := range m.pending {
		out[id] = true
	}
	return out
}

func (m *Manager) useSnapshot() map[string]time.Time {
	m.useMu.Lock()
	defer m.useMu.Unlock()
	out := make(map[string]time.Time, len(m.lastUsed))
	for id, used := range m.lastUsed {
		out[id] = used
	}
	return out
}

func (m *Manager) recordUse(id string) {
	if id == "" {
		return
	}
	now := m.now().UTC()
	m.useMu.Lock()
	m.lastUsed[id] = now
	m.useMu.Unlock()
	// Persist a coarse access time across restarts without a store schema
	// change. The strong ETag and digest live in the row, not the mtime. Try
	// both artifact names so a legacy MP3 and a newer original are covered.
	_ = os.Chtimes(filepath.Join(m.artifactsDir, id+".mp3"), now, now)
	_ = os.Chtimes(filepath.Join(m.artifactsDir, id+".audio"), now, now)
}

func (m *Manager) forgetUse(id string) {
	m.useMu.Lock()
	delete(m.lastUsed, id)
	m.useMu.Unlock()
}

func (m *Manager) pruneUse(entries []artifactEntry) {
	keep := make(map[string]bool, len(entries))
	for _, entry := range entries {
		keep[entry.id] = true
	}
	m.useMu.Lock()
	for id := range m.lastUsed {
		if !keep[id] {
			delete(m.lastUsed, id)
		}
	}
	m.useMu.Unlock()
}

func (m *Manager) logPressure(profile string, err error) {
	now := m.now().UTC()
	m.pressureMu.Lock()
	if !m.lastPressureLog.IsZero() && now.Sub(m.lastPressureLog) < time.Minute {
		m.pressureMu.Unlock()
		return
	}
	m.lastPressureLog = now
	m.pressureMu.Unlock()
	m.logger.Warn("download storage pressure", "profile", profile, "reason", err.Error())
}
