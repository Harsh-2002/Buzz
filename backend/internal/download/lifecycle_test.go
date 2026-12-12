package download

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func lifecycleUpstream() *stubCompatibleUpstream {
	return &stubCompatibleUpstream{stubUpstream: &stubUpstream{}}
}

func prepareLifecycleArtifact(t *testing.T, m *Manager, upstream *stubCompatibleUpstream, suffix string, playback bool, data []byte) *Artifact {
	t.Helper()
	in := testInput("validator-" + suffix)
	in.TrackID = "trk-" + suffix
	in.UpstreamTrackID = "jf-" + suffix
	in.SourceID = "src-" + suffix
	in.CompatiblePlayback = playback
	if playback {
		upstream.compatibleMu.Lock()
		upstream.compatibleData = append([]byte(nil), data...)
		upstream.compatibleMu.Unlock()
	} else {
		upstream.mu.Lock()
		upstream.data = append([]byte(nil), data...)
		upstream.mu.Unlock()
	}
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure(%s) = %v %v", suffix, state, err)
	}
	return waitState(t, m, artifact.ID, Ready, 2*time.Second)
}

func artifactPath(m *Manager, artifact *Artifact) string {
	return filepath.Join(m.dataDir, artifact.Path)
}

func TestCleanupExpiresNonMP3Original(t *testing.T) {
	upstream := &stubUpstream{data: []byte("original-ogg-bytes"), content: "audio/ogg"}
	m, st := newManager(t, upstream)
	base := time.Now().UTC()
	m.now = func() time.Time { return base }
	in := testInput("opus-original-v1")
	in.ContentType = "audio/ogg"
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	ready := waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if !strings.HasSuffix(ready.Path, ".audio") {
		t.Fatalf("artifact path = %q, want .audio", ready.Path)
	}
	if _, err := os.Stat(artifactPath(m, ready)); err != nil {
		t.Fatalf("original artifact missing: %v", err)
	}

	m.now = func() time.Time { return base.Add(31 * 24 * time.Hour) }
	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(artifactPath(m, ready)); !os.IsNotExist(err) {
		t.Fatalf("expired original artifact still exists: %v", err)
	}
	row, err := st.GetRendition(context.Background(), ready.ID)
	if err != nil || row.State != string(Failed) {
		t.Fatalf("expired original row = %+v, err %v", row, err)
	}
}

func TestNewManagerRemovesStalePartOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	artifactsDir := filepath.Join(dataDir, "artifacts")
	if err := os.MkdirAll(artifactsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleID := renditionID(Profile, "trk-startup-part", "src-startup-part", "v1")
	stalePath := filepath.Join(artifactsDir, ".part-"+staleID+"-stale")
	if err := os.WriteFile(stalePath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stalePath, old, old); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m, err := NewManager(st, lifecycleUpstream(), dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale part survived startup cleanup: %v", err)
	}
}

func TestCleanupExpiresPlaybackBeforeDownload(t *testing.T) {
	upstream := lifecycleUpstream()
	m, st := newManager(t, upstream)
	base := time.Now().UTC()
	m.now = func() time.Time { return base }

	playback := prepareLifecycleArtifact(t, m, upstream, "playback-age", true, []byte("playback-audio"))
	download := prepareLifecycleArtifact(t, m, upstream, "download-age", false, []byte("download-audio"))

	m.now = func() time.Time { return base.Add(8 * 24 * time.Hour) }
	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(artifactPath(m, playback)); !os.IsNotExist(err) {
		t.Fatalf("expired playback artifact still exists: %v", err)
	}
	if _, err := os.Stat(artifactPath(m, download)); err != nil {
		t.Fatalf("download artifact was removed too early: %v", err)
	}
	playbackRow, err := st.GetRendition(context.Background(), playback.ID)
	if err != nil || playbackRow.State != string(Failed) {
		t.Fatalf("expired playback row = %+v, err %v", playbackRow, err)
	}

	m.now = func() time.Time { return base.Add(31 * 24 * time.Hour) }
	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(artifactPath(m, download)); !os.IsNotExist(err) {
		t.Fatalf("expired download artifact still exists: %v", err)
	}
	downloadRow, err := st.GetRendition(context.Background(), download.ID)
	if err != nil || downloadRow.State != string(Failed) {
		t.Fatalf("expired download row = %+v, err %v", downloadRow, err)
	}
}

func TestCleanupEvictsOldestPlaybackUnderPlaybackCap(t *testing.T) {
	upstream := lifecycleUpstream()
	m, st := newManager(t, upstream)
	m.playbackMinEvictAge = 0
	base := time.Now().UTC()
	m.now = func() time.Time { return base }

	first := prepareLifecycleArtifact(t, m, upstream, "playback-1", true, bytes.Repeat([]byte("a"), 40))
	second := prepareLifecycleArtifact(t, m, upstream, "playback-2", true, bytes.Repeat([]byte("b"), 40))
	third := prepareLifecycleArtifact(t, m, upstream, "playback-3", true, bytes.Repeat([]byte("c"), 40))
	download := prepareLifecycleArtifact(t, m, upstream, "download-keep", false, bytes.Repeat([]byte("d"), 40))

	m.useMu.Lock()
	m.lastUsed[first.ID] = base.Add(-3 * time.Hour)
	m.lastUsed[second.ID] = base.Add(-2 * time.Hour)
	m.lastUsed[third.ID] = base.Add(-time.Hour)
	m.lastUsed[download.ID] = base.Add(-time.Hour)
	m.useMu.Unlock()

	// Lower the playback cap only for the sweep so preparation itself does
	// not evict the oldest rendition before the cleanup assertion.
	m.playbackDiskCap = 100
	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(artifactPath(m, first)); !os.IsNotExist(err) {
		t.Fatalf("oldest playback artifact still exists: %v", err)
	}
	for _, artifact := range []*Artifact{second, third, download} {
		if _, err := os.Stat(artifactPath(m, artifact)); err != nil {
			t.Fatalf("unexpected eviction of %s: %v", artifact.ID, err)
		}
	}
	firstRow, err := st.GetRendition(context.Background(), first.ID)
	if err != nil || firstRow.State != string(Failed) {
		t.Fatalf("evicted playback row = %+v, err %v", firstRow, err)
	}
}

func TestCleanupEvictsDownloadOnlyAfterMinimumAge(t *testing.T) {
	upstream := lifecycleUpstream()
	m, st := newManager(t, upstream)
	m.diskCap = 100
	m.downloadMinEvictAge = 0
	m.now = func() time.Time { return time.Now().UTC() }

	first := prepareLifecycleArtifact(t, m, upstream, "download-cap-1", false, bytes.Repeat([]byte("x"), 60))
	second := prepareLifecycleArtifact(t, m, upstream, "download-cap-2", false, bytes.Repeat([]byte("y"), 60))

	if _, err := os.Stat(artifactPath(m, first)); !os.IsNotExist(err) {
		t.Fatalf("oldest download artifact still exists: %v", err)
	}
	if _, err := os.Stat(artifactPath(m, second)); err != nil {
		t.Fatalf("new download artifact missing: %v", err)
	}
	firstRow, err := st.GetRendition(context.Background(), first.ID)
	if err != nil || firstRow.State != string(Failed) {
		t.Fatalf("evicted download row = %+v, err %v", firstRow, err)
	}
}

func TestDiskCapMaintainsTotalUsage(t *testing.T) {
	upstream := lifecycleUpstream()
	m, _ := newManager(t, upstream)
	m.diskCap = 300
	m.playbackDiskCap = 1 << 20
	m.playbackMinEvictAge = 0
	m.now = func() time.Time { return time.Now().UTC() }

	for i := 0; i < 10; i++ {
		prepareLifecycleArtifact(t, m, upstream, fmt.Sprintf("cap-series-%d", i), true, bytes.Repeat([]byte("z"), 80))
		usage := directoryUsage(t, m.artifactsDir)
		if usage > m.diskCap {
			t.Fatalf("artifact usage after %d rendezvous = %d, cap = %d", i+1, usage, m.diskCap)
		}
	}
	if usage := directoryUsage(t, m.artifactsDir); usage == 0 {
		t.Fatal("cap enforcement removed every artifact")
	}
}

func directoryUsage(t *testing.T, dir string) int64 {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		total += info.Size()
	}
	return total
}

func TestArtifactLargerThanCapFailsPermanently(t *testing.T) {
	upstream := lifecycleUpstream()
	m, _ := newManager(t, upstream)
	m.diskCap = 10
	m.maxAttempts = 1
	m.now = func() time.Time { return time.Now().UTC() }

	in := testInput("larger-than-cap")
	in.TrackID, in.UpstreamTrackID, in.SourceID = "trk-larger-than-cap", "jf-larger-than-cap", "src-larger-than-cap"
	upstream.mu.Lock()
	upstream.data = bytes.Repeat([]byte("x"), 20)
	upstream.mu.Unlock()
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Failed, 2*time.Second)
	if _, _, err := m.Ensure(context.Background(), in); !errors.Is(err, ErrExhausted) {
		t.Fatalf("oversized cap retry = %v, want exhausted", err)
	}
}

func TestStoragePressureIsRetryableWithoutConsumingAttempt(t *testing.T) {
	upstream := lifecycleUpstream()
	m, st := newManager(t, upstream)
	m.diskCap = 100
	m.playbackDiskCap = 1 << 20
	m.downloadMinEvictAge = 24 * time.Hour
	m.now = func() time.Time { return time.Now().UTC() }

	download := prepareLifecycleArtifact(t, m, upstream, "protected-download", false, bytes.Repeat([]byte("d"), 60))
	in := testInput("storage-pressure")
	in.TrackID, in.UpstreamTrackID, in.SourceID = "trk-storage-pressure", "jf-storage-pressure", "src-storage-pressure"
	in.CompatiblePlayback = true
	upstream.compatibleMu.Lock()
	upstream.compatibleData = bytes.Repeat([]byte("p"), 60)
	upstream.compatibleMu.Unlock()

	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("pressure Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Failed, 2*time.Second)
	row, err := st.GetRendition(context.Background(), artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != string(Failed) || row.Attempts != 0 {
		t.Fatalf("pressure row = %+v, want failed/0", row)
	}
	if _, err := os.Stat(artifactPath(m, download)); err != nil {
		t.Fatalf("protected download was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.artifactsDir, artifact.ID+".mp3")); !os.IsNotExist(err) {
		t.Fatalf("pressure artifact was published: %v", err)
	}

	// Retrying must queue again rather than returning exhausted, and the
	// failed attempt must not have consumed the budget.
	if _, retryState, retryErr := m.Ensure(context.Background(), in); retryErr != nil || retryState != Preparing {
		t.Fatalf("retry Ensure = %v %v, want preparing", retryState, retryErr)
	}
}

func TestCleanupRemovesStalePartsButNotUnknownFiles(t *testing.T) {
	upstream := lifecycleUpstream()
	m, _ := newManager(t, upstream)
	base := time.Now().UTC()
	m.now = func() time.Time { return base }

	staleID := renditionID(Profile, "trk-stale-part", "src-stale-part", "v1")
	activeID := renditionID(PlaybackProfile, "trk-active-part", "src-active-part", "v1")
	stalePath := filepath.Join(m.artifactsDir, ".part-"+staleID+"-stale")
	activePath := filepath.Join(m.artifactsDir, ".part-"+activeID+"-active")
	unknownPath := filepath.Join(m.artifactsDir, "keep-me.txt")
	for path, data := range map[string][]byte{
		stalePath:   []byte("stale"),
		activePath:  []byte("active"),
		unknownPath: []byte("not ours"),
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := base.Add(-time.Hour)
	for _, path := range []string{stalePath, activePath, unknownPath} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	m.mu.Lock()
	m.pending[activeID] = struct{}{}
	m.mu.Unlock()

	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale part still exists: %v", err)
	}
	for _, path := range []string{activePath, unknownPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("file was removed unexpectedly: %s: %v", path, err)
		}
	}
}

func TestEvictedExhaustedRenditionCanRegenerateWithoutAttempt(t *testing.T) {
	upstream := lifecycleUpstream()
	m, st := newManager(t, upstream)
	base := time.Now().UTC()
	m.now = func() time.Time { return base }
	artifact := prepareLifecycleArtifact(t, m, upstream, "exhausted", true, []byte("exhausted-audio"))

	// Model a rendition that succeeded on its third preparation attempt.
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := st.BeginRendition(ctx, store.RenditionInput{
			ID: artifact.ID, TrackID: artifact.TrackID, SourceID: artifact.SourceID,
			SourceValidator: artifact.SourceValidator, Profile: artifact.Profile,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.MarkRenditionReady(ctx, artifact.ID, artifact.ContentType, artifact.Bytes,
		artifact.SHA256, artifact.ETag, artifact.Path); err != nil {
		t.Fatal(err)
	}

	m.now = func() time.Time { return base.Add(8 * 24 * time.Hour) }
	if _, _, err := m.cleanup(ctx, ""); err != nil {
		t.Fatal(err)
	}
	row, err := st.GetRendition(ctx, artifact.ID)
	if err != nil || row.State != string(Failed) || row.Attempts != 3 {
		t.Fatalf("evicted exhausted row = %+v, err %v", row, err)
	}
	if !renditionEvicted(row) {
		t.Fatal("evicted row is missing the regeneration marker")
	}

	m.now = func() time.Time { return base }
	in := testInput("validator-exhausted")
	in.TrackID, in.UpstreamTrackID, in.SourceID = "trk-exhausted", "jf-exhausted", "src-exhausted"
	in.CompatiblePlayback = true
	before := upstream.compatibleCallCount()
	if _, state, err := m.Ensure(ctx, in); err != nil || state != Preparing {
		t.Fatalf("regeneration Ensure = %v %v, want preparing", state, err)
	}
	waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if upstream.compatibleCallCount() != before+1 {
		t.Fatalf("regeneration calls = %d, want %d", upstream.compatibleCallCount(), before+1)
	}
	row, err = st.GetRendition(ctx, artifact.ID)
	if err != nil || row.State != string(Ready) || row.Attempts != 3 {
		t.Fatalf("regenerated row = %+v, err %v", row, err)
	}
}

func TestCleanupNeverDeletesUnknownFilesUnderCapPressure(t *testing.T) {
	upstream := lifecycleUpstream()
	m, _ := newManager(t, upstream)
	m.diskCap = 10
	unknownPath := filepath.Join(m.artifactsDir, "keep-me.txt")
	if err := os.WriteFile(unknownPath, bytes.Repeat([]byte("u"), 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if usage, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	} else if usage < 32 {
		t.Fatalf("cleanup usage = %d, want at least the unknown file size", usage)
	}
	if _, err := os.Stat(unknownPath); err != nil {
		t.Fatalf("unknown file was removed: %v", err)
	}
	if err := m.makeRoom(context.Background(), Profile, ""); !errors.Is(err, errStoragePressure) {
		t.Fatalf("makeRoom error = %v, want retryable storage pressure", err)
	}
}

func TestCleanupKeepsOpenArtifactReadable(t *testing.T) {
	upstream := lifecycleUpstream()
	m, _ := newManager(t, upstream)
	base := time.Now().UTC()
	m.now = func() time.Time { return base }
	data := []byte("open-artifact-data")
	artifact := prepareLifecycleArtifact(t, m, upstream, "open-file", true, data)

	file, err := m.Open(artifact)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	m.now = func() time.Time { return base.Add(8 * 24 * time.Hour) }
	if _, _, err := m.cleanup(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(artifactPath(m, artifact)); !os.IsNotExist(err) {
		t.Fatalf("expired open artifact still exists: %v", err)
	}
	got, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("open descriptor data changed after unlink: %q", got)
	}
}
