package download

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// TestWorkerMetadataTimeoutReleasesBlockedPreparation holds a write lock on
// the SQLite database and proves the preparation worker's BeginRendition call
// is bounded. Before the fix, context.Background let the busy handler pin the
// worker (and Close) for the full SQLite timeout.
func TestWorkerMetadataTimeoutReleasesBlockedPreparation(t *testing.T) {
	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	upstream := &stubUpstream{data: []byte("metadata-timeout-audio")}
	m, err := NewManager(st, upstream, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.dbTimeout = 200 * time.Millisecond

	dsn := "file:" + filepath.ToSlash(filepath.Join(dataDir, "music.db")) + "?_pragma=busy_timeout(0)"
	lock, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := lock.Exec(`CREATE TABLE IF NOT EXISTS lock_probe (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	tx, err := lock.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO lock_probe (id) VALUES (1)`); err != nil {
		t.Fatal(err)
	}

	in := testInput("metadata-timeout")
	in.TrackID = "trk-metadata-timeout"
	artifact, state, err := m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("Ensure = %v %v", state, err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.Lock()
		pending := len(m.pending)
		m.mu.Unlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("blocked metadata call pinned the preparation worker")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.store.GetRendition(context.Background(), artifact.ID); err == nil {
		t.Fatal("blocked BeginRendition created a row")
	}

	// The worker recovers after the lock is released and the same rendition
	// can still be prepared.
	artifact, state, err = m.Ensure(context.Background(), in)
	if err != nil || state != Preparing {
		t.Fatalf("second Ensure = %v %v", state, err)
	}
	waitState(t, m, artifact.ID, Ready, 3*time.Second)
}

func BenchmarkAlbumEnsure100Tracks1000Artifacts(b *testing.B) {
	dataDir := b.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		b.Fatal(err)
	}
	upstream := &gatedUpstream{started: make(chan struct{}, 64), release: make(chan struct{})}
	m, err := NewManager(st, upstream, b.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		close(upstream.release)
		m.Close()
		_ = st.Close()
	}()
	artifactsDir := m.artifactsDir
	ctx := context.Background()
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("rnd_%048x", i)
		if err := st.BeginRendition(ctx, store.RenditionInput{
			ID: id, TrackID: fmt.Sprintf("seed-%d", i), SourceID: "seed-source",
			SourceValidator: "seed-validator", Profile: Profile,
		}); err != nil {
			b.Fatal(err)
		}
		if err := st.MarkRenditionReady(ctx, id, "audio/mpeg", 1,
			strings.Repeat("a", 64), `"seed"`, filepath.Join("artifacts", id+".mp3")); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artifactsDir, id+".mp3"), []byte("x"), 0o600); err != nil {
			b.Fatal(err)
		}
	}

	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for i := 0; i < 100; i++ {
			unique := fmt.Sprintf("%d-%d", n, i)
			_, state, err := m.Ensure(ctx, Input{
				TrackID: "trk-bench-" + unique, UpstreamTrackID: "jf-bench-" + unique,
				SourceID: "src-bench-" + unique, SourceValidator: "val-bench-" + unique,
				ContentType: "audio/mpeg", Token: "token", DeviceID: "device", UserID: "user",
			})
			if err != nil || state != Preparing {
				b.Fatalf("Ensure(%s) = %v %v", unique, state, err)
			}
		}
	}
}
