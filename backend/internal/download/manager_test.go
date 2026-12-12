package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

type stubUpstream struct {
	mu        sync.Mutex
	calls     int
	failFirst int
	data      []byte
	status    int
	content   string
}

func (s *stubUpstream) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type stubCompatibleUpstream struct {
	*stubUpstream
	compatibleMu      sync.Mutex
	compatibleCalls   int
	compatibleData    []byte
	compatibleContent string
	compatibleStatus  int
}

func (s *stubCompatibleUpstream) CompatibleMP3(context.Context, string, string, string, string, string) (*http.Response, error) {
	s.compatibleMu.Lock()
	s.compatibleCalls++
	data := append([]byte(nil), s.compatibleData...)
	content := s.compatibleContent
	status := s.compatibleStatus
	s.compatibleMu.Unlock()
	if content == "" {
		content = "audio/mpeg"
	}
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{content}},
		ContentLength: int64(len(data)),
		Body:          io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func (s *stubCompatibleUpstream) compatibleCallCount() int {
	s.compatibleMu.Lock()
	defer s.compatibleMu.Unlock()
	return s.compatibleCalls
}

func (s *stubUpstream) Stream(context.Context, string, string, string, string, string, string, string, string, bool) (*http.Response, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	data := append([]byte(nil), s.data...)
	failFirst := s.failFirst
	status := s.status
	content := s.content
	s.mu.Unlock()
	if call <= failFirst {
		return nil, errors.New("transient upstream failure")
	}
	if status == 0 {
		status = http.StatusOK
	}
	if content == "" {
		content = "audio/mpeg"
	}
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{content}},
		ContentLength: int64(len(data)),
		Body:          io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func newManager(t *testing.T, upstream Upstream) (*Manager, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m, err := NewManager(st, upstream, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, st
}

// gatedUpstream blocks every stream until release is closed, so tests can
// inspect bounded queue and shutdown behavior deterministically.
type gatedUpstream struct {
	mu      sync.Mutex
	calls   int
	started chan struct{}
	release chan struct{}
}

func (g *gatedUpstream) Stream(ctx context.Context, _, _, _, _, _, _, _, _ string, _ bool) (*http.Response, error) {
	g.mu.Lock()
	g.calls++
	g.mu.Unlock()
	select {
	case g.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.release:
	}
	data := []byte("audio")
	return &http.Response{
		StatusCode:    http.StatusOK,
		Header:        http.Header{"Content-Type": []string{"audio/mpeg"}},
		ContentLength: int64(len(data)),
		Body:          io.NopCloser(bytes.NewReader(data)),
	}, nil
}

func testInput(validator string) Input {
	return Input{
		TrackID: "trk-1", UpstreamTrackID: "jf-track-1", SourceID: "jf-source-1",
		SourceValidator: validator, ContentType: "audio/mpeg", Token: "token",
		DeviceID: "device", UserID: "jf-user-a",
	}
}

func waitState(t *testing.T, m *Manager, id string, want State, timeout time.Duration) *Artifact {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		artifact, err := m.Get(context.Background(), id)
		if err == nil && artifact.State == want {
			return artifact
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("rendition %s did not become %s", id, want)
	return nil
}

func TestEnsurePreparesVerifiedArtifact(t *testing.T) {
	data := []byte("synthetic-mp3-artifact")
	upstream := &stubUpstream{data: data}
	m, _ := newManager(t, upstream)
	in := testInput("v1")
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	if artifact.ID == "" {
		t.Fatal("missing rendition ID")
	}
	ready := waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if ready.Bytes != int64(len(data)) {
		t.Fatalf("bytes = %d, want %d", ready.Bytes, len(data))
	}
	sum := sha256.Sum256(data)
	if ready.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %q", ready.SHA256)
	}
	if ready.ETag == "" || ready.ETag[0] != '"' {
		t.Fatalf("etag = %q", ready.ETag)
	}
	file, err := m.Open(ready)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(file)
	file.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("artifact bytes differ")
	}
}

func TestSourceChangeCreatesOnlyTheAffectedRendition(t *testing.T) {
	upstream := &stubUpstream{data: []byte("audio")}
	m, _ := newManager(t, upstream)
	a := testInput("v1")
	b := Input{TrackID: "trk-2", UpstreamTrackID: "jf-track-2", SourceID: "jf-source-2",
		SourceValidator: "v1", ContentType: "audio/mpeg", Token: "token", DeviceID: "device", UserID: "jf-user-a"}
	a1, _, err := m.Ensure(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	b1, _, err := m.Ensure(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, a1.ID, Ready, 2*time.Second)
	waitState(t, m, b1.ID, Ready, 2*time.Second)
	before := upstream.callCount()

	a2Input := a
	a2Input.SourceValidator = "v2"
	a2, state, err := m.Ensure(context.Background(), a2Input)
	if err != nil || state != Preparing {
		t.Fatalf("changed source Ensure = %v %v", state, err)
	}
	if a2.ID == a1.ID {
		t.Fatal("source change reused the old rendition ID")
	}
	waitState(t, m, a2.ID, Ready, 2*time.Second)
	if upstream.callCount() != before+1 {
		t.Fatalf("upstream calls = %d, want %d", upstream.callCount(), before+1)
	}

	// The unaffected track remains ready and does not regenerate.
	b2, state, err := m.Ensure(context.Background(), b)
	if err != nil || state != Ready || b2.ID != b1.ID {
		t.Fatalf("unaffected track Ensure = %+v %v %v", b2, state, err)
	}
	if upstream.callCount() != before+1 {
		t.Fatalf("unaffected track triggered a new upstream call: %d", upstream.callCount())
	}
	if _, err := m.Get(context.Background(), a1.ID); err != nil {
		t.Fatalf("old rendition disappeared before manifest refresh: %v", err)
	}
}

func TestPreparationRetriesAfterTransientFailure(t *testing.T) {
	upstream := &stubUpstream{data: []byte("audio"), failFirst: 1}
	m, _ := newManager(t, upstream)
	in := testInput("retry")
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("first Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Failed, 2*time.Second)
	// A caller can observe Failed before the worker releases its pending slot.
	// Keep asking while Ensure reports the retryable Preparing state.
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, state, err := m.Ensure(context.Background(), in)
		if err != nil || (state != Ready && state != Preparing) {
			t.Fatalf("retry Ensure = %v %v", state, err)
		}
		if state == Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rendition %s did not become ready after retry", artifact.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if upstream.callCount() < 2 {
		t.Fatalf("upstream calls = %d, want at least 2", upstream.callCount())
	}
}

func TestArtifactSizeBoundAndExhaustion(t *testing.T) {
	upstream := &stubUpstream{data: bytes.Repeat([]byte("x"), 64)}
	m, _ := newManager(t, upstream)
	m.maxBytes = 32
	m.maxAttempts = 1
	in := testInput("too-large")
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	failed := waitState(t, m, artifact.ID, Failed, 2*time.Second)
	if failed.Bytes != 0 {
		t.Fatalf("failed artifact bytes = %d", failed.Bytes)
	}
	if _, _, err := m.Ensure(context.Background(), in); !errors.Is(err, ErrExhausted) {
		t.Fatalf("exhausted Ensure error = %v", err)
	}
}

func TestBackpressureQueuesWithoutConsumingAttempts(t *testing.T) {
	g := &gatedUpstream{release: make(chan struct{}), started: make(chan struct{}, 4)}
	m, st := newManager(t, g)
	ctx := context.Background()

	workerIDs := make([]string, 0, prepWorkers)
	for i := 0; i < prepWorkers; i++ {
		in := testInput(fmt.Sprintf("worker-%d", i))
		in.TrackID = fmt.Sprintf("trk-worker-%d", i)
		in.SourceID = fmt.Sprintf("src-worker-%d", i)
		if _, state, err := m.Ensure(ctx, in); err != nil || state != Preparing {
			t.Fatalf("worker Ensure = %v %v", state, err)
		}
		workerIDs = append(workerIDs, RenditionID(in.TrackID, in.SourceID, in.SourceValidator))
	}
	for i := 0; i < prepWorkers; i++ {
		select {
		case <-g.started:
		case <-time.After(2 * time.Second):
			t.Fatal("workers did not reach the upstream")
		}
	}
	queuedIDs := make([]string, 0, prepPending)
	for i := 0; len(m.jobs) < prepPending; i++ {
		if i > prepPending*2 {
			t.Fatalf("queue only reached %d", len(m.jobs))
		}
		in := testInput("queued")
		in.TrackID = fmt.Sprintf("trk-queued-%d", i)
		in.SourceID = fmt.Sprintf("src-queued-%d", i)
		if _, state, err := m.Ensure(ctx, in); err != nil || state != Preparing {
			t.Fatalf("queued Ensure = %v %v", state, err)
		}
		queuedIDs = append(queuedIDs, RenditionID(in.TrackID, in.SourceID, in.SourceValidator))
	}
	if len(m.jobs) != prepPending {
		t.Fatalf("queue = %d, want %d", len(m.jobs), prepPending)
	}
	for _, id := range workerIDs {
		row, err := st.GetRendition(ctx, id)
		if err != nil || row.State != string(Preparing) || row.Attempts != 1 {
			t.Fatalf("active worker row = %+v, err %v", row, err)
		}
	}
	for _, id := range queuedIDs {
		if _, err := st.GetRendition(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("queued work consumed an attempt before a worker started: %v", err)
		}
	}

	extra := testInput("backpressure")
	extra.TrackID, extra.SourceID = "trk-extra", "src-extra"
	artifact, state, err := m.Ensure(ctx, extra)
	if err != nil || state != Preparing {
		t.Fatalf("backpressured Ensure = %v %v", state, err)
	}
	if _, err := st.GetRendition(ctx, artifact.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("backpressured work created a rendition row: %v", err)
	}
	m.mu.Lock()
	_, queued := m.pending[artifact.ID]
	m.mu.Unlock()
	if queued {
		t.Fatal("backpressured work was inserted into a full queue")
	}
	// Workers were blocked after Begin, so their rows already consumed one
	// attempt each; queued and backpressured work must not have begun.
	close(g.release)

	deadline := time.Now().Add(5 * time.Second)
	for {
		got, state, err := m.Ensure(ctx, extra)
		if err != nil {
			t.Fatal(err)
		}
		if state == Ready {
			if got.Bytes <= 0 {
				t.Fatalf("ready bytes = %d", got.Bytes)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backpressured rendition did not become ready")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCloseInterruptsWithoutConsumingAttempts(t *testing.T) {
	g := &gatedUpstream{release: make(chan struct{}), started: make(chan struct{}, 1)}
	m, st := newManager(t, g)
	in := testInput("interrupt")
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	select {
	case <-g.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not start")
	}
	m.Close()

	row, err := st.GetRendition(context.Background(), artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.State != string(Failed) || row.Attempts != 0 {
		t.Fatalf("row after shutdown = state %q attempts %d, want failed/0", row.State, row.Attempts)
	}
	if _, _, err := m.Ensure(context.Background(), in); !errors.Is(err, ErrClosed) {
		t.Fatalf("Ensure after Close = %v", err)
	}
}

func TestCompatiblePlaybackUsesBoundedMP3Rendition(t *testing.T) {
	data := []byte("compatible-mp3-artifact")
	upstream := &stubCompatibleUpstream{
		stubUpstream:   &stubUpstream{data: []byte("direct-mp3-artifact")},
		compatibleData: data,
	}
	m, _ := newManager(t, upstream)
	in := testInput("alac-v1")
	in.CompatiblePlayback = true
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	ready := waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if ready.Profile != PlaybackProfile || ready.ContentType != "audio/mpeg" || ready.Bytes != int64(len(data)) {
		t.Fatalf("ready artifact = %+v", ready)
	}
	if upstream.compatibleCallCount() != 1 || upstream.callCount() != 0 {
		t.Fatalf("compatible=%d direct=%d", upstream.compatibleCallCount(), upstream.callCount())
	}
	file, err := m.Open(ready)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(file)
	info, _ := file.Stat()
	file.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("compatible artifact bytes differ")
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("artifact mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Dir(filepath.Join(m.dataDir, ready.Path)))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("artifact directory mode = %o, want 700", dirInfo.Mode().Perm())
	}

	// The same source keeps a separate direct-download rendition and does not
	// reuse the playback artifact.
	direct := in
	direct.CompatiblePlayback = false
	directArtifact, _, err := m.Ensure(context.Background(), direct)
	if err != nil {
		t.Fatal(err)
	}
	if directArtifact.ID == ready.ID {
		t.Fatal("playback and download renditions share an ID")
	}
	waitState(t, m, directArtifact.ID, Ready, 2*time.Second)
	if upstream.callCount() != 1 || upstream.compatibleCallCount() != 1 {
		t.Fatalf("rendition profiles were not isolated: direct=%d compatible=%d",
			upstream.callCount(), upstream.compatibleCallCount())
	}
}

func TestCompatiblePlaybackRejectsNonMP3AndExhausts(t *testing.T) {
	upstream := &stubCompatibleUpstream{
		stubUpstream:      &stubUpstream{},
		compatibleData:    []byte("not-mp3"),
		compatibleContent: "audio/mp4",
	}
	m, _ := newManager(t, upstream)
	m.maxAttempts = 1
	in := testInput("alac-v1")
	in.CompatiblePlayback = true
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Failed, 2*time.Second)
	if _, _, err := m.Ensure(context.Background(), in); !errors.Is(err, ErrExhausted) {
		t.Fatalf("exhausted Ensure error = %v", err)
	}
}

func TestOriginalSourceDeliveryAndValidator(t *testing.T) {
	track := &catalog.Track{
		DurationMs: 1000,
		MediaSources: []catalog.MediaSource{{
			SourceID: "jf-source-1", Container: "ogg", Codec: "opus",
			ContentType: "audio/ogg", SupportsDirectPlay: true, ETag: `"v1"`,
		}},
	}
	source, ok := FindSource(track, "jf-source-1")
	if !ok || source.SourceID != "jf-source-1" {
		t.Fatalf("source = %+v %v", source, ok)
	}
	if got := SourceValidator(track, source); got != `"v1"` {
		t.Fatalf("validator = %q", got)
	}
	if _, ok := FindSource(track, "jf-source-missing"); ok {
		t.Fatal("missing source was found")
	}
	// Without an upstream ETag the validator falls back to stable source
	// metadata and changes when that metadata changes.
	track.MediaSources[0].ETag = ""
	track.MediaSources[0].Size = 100
	first := SourceValidator(track, track.MediaSources[0])
	if !strings.HasPrefix(first, "derived:") || first != SourceValidator(track, track.MediaSources[0]) {
		t.Fatalf("derived validator = %q", first)
	}
	track.MediaSources[0].Size = 101
	if second := SourceValidator(track, track.MediaSources[0]); second == first {
		t.Fatal("derived validator ignored a source size change")
	}
}

func TestOriginalOpusArtifactIsDeliveredUnchanged(t *testing.T) {
	data := []byte("synthetic-ogg-opus-bytes")
	upstream := &stubUpstream{data: data, content: "audio/ogg"}
	m, _ := newManager(t, upstream)
	in := testInput("opus-v1")
	in.ContentType = "audio/ogg"
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	ready := waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if ready.ContentType != "audio/ogg" || ready.Profile != Profile || ready.Bytes != int64(len(data)) {
		t.Fatalf("ready artifact = %+v", ready)
	}
	if !strings.HasSuffix(ready.Path, ".audio") {
		t.Fatalf("artifact path = %q, want .audio", ready.Path)
	}
	sum := sha256.Sum256(data)
	if ready.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %q", ready.SHA256)
	}
	file, err := m.Open(ready)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(file)
	file.Close()
	if !bytes.Equal(got, data) {
		t.Fatal("original artifact bytes differ")
	}
}

func TestOriginalFormatMismatchFailsWithoutPublishing(t *testing.T) {
	upstream := &stubUpstream{data: []byte("not-opus"), content: "audio/mpeg"}
	m, _ := newManager(t, upstream)
	m.maxAttempts = 1
	in := testInput("opus-v1")
	in.ContentType = "audio/ogg"
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Failed, 2*time.Second)
	if _, _, err := m.Ensure(context.Background(), in); !errors.Is(err, ErrExhausted) {
		t.Fatalf("exhausted Ensure error = %v", err)
	}
}

func TestConvertedDownloadUsesMP3Rendition(t *testing.T) {
	data := []byte("converted-download-mp3")
	upstream := &stubCompatibleUpstream{
		stubUpstream:   &stubUpstream{data: []byte("original")},
		compatibleData: data,
	}
	m, _ := newManager(t, upstream)
	in := testInput("alac-v1")
	in.ContentType = "audio/mp4"
	in.Converted = true
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}
	ready := waitState(t, m, artifact.ID, Ready, 2*time.Second)
	if ready.Profile != ConvertedProfile || ready.ContentType != "audio/mpeg" ||
		ready.Bytes != int64(len(data)) {
		t.Fatalf("ready artifact = %+v", ready)
	}
	if upstream.compatibleCallCount() != 1 || upstream.callCount() != 0 {
		t.Fatalf("compatible=%d direct=%d", upstream.compatibleCallCount(), upstream.callCount())
	}

	// The same source keeps a separate original rendition ID.
	original := in
	original.Converted = false
	originalArtifact, _, err := m.Ensure(context.Background(), original)
	if err != nil {
		t.Fatal(err)
	}
	if originalArtifact.ID == ready.ID {
		t.Fatal("original and converted downloads share an ID")
	}
}
