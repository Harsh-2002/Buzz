package store

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func historySeedLarge(tb testing.TB, st *Store, user string, rows int) {
	tb.Helper()
	tx, err := st.db.BeginTx(context.Background(), nil)
	if err != nil {
		tb.Fatal(err)
	}
	stmt, err := tx.PrepareContext(context.Background(), `INSERT OR IGNORE INTO history_events
		(user_id, event_id, track_id, album_id, artist_id, event, position_ms, source, at, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		tb.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < rows; i++ {
		kind := "start"
		if i%3 == 0 {
			kind = "complete"
		}
		track := fmt.Sprintf("trk-%d", i%2000)
		at := now.Add(-time.Duration(i) * time.Minute)
		if _, err := stmt.Exec(user, fmt.Sprintf("evt-%d", i), track, "alb-1", "art-1", kind, 0, "queue", nowMillis(at), nowMillis(now)); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
}

// TestHistoryStatsIsBounded proves the aggregate reads only the newest window:
// 6,001 events cannot all be counted into one track.
func TestHistoryStatsIsBounded(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	now := time.Now().UTC()
	rows := make([]HistoryEvent, 0, historyStatsWindow+1001)
	for i := 0; i < historyStatsWindow+1000; i++ {
		rows = append(rows, HistoryEvent{
			EventID: fmt.Sprintf("old-%d", i), TrackID: "trk-old", Event: "start",
			Source: "queue", At: now.Add(-time.Duration(i+2) * time.Minute),
		})
	}
	rows = append(rows, HistoryEvent{
		EventID: "new-1", TrackID: "trk-new", Event: "start", Source: "queue", At: now,
	})
	if err := st.InsertHistory(ctx, "u", rows); err != nil {
		t.Fatal(err)
	}
	stats, err := st.HistoryStats(ctx, "u")
	if err != nil {
		t.Fatal(err)
	}
	if stats["trk-old"].Starts != historyStatsWindow-1 {
		t.Fatalf("old track starts = %d, want bounded %d", stats["trk-old"].Starts, historyStatsWindow-1)
	}
	if stats["trk-new"].Starts != 1 {
		t.Fatalf("new track starts = %+v", stats["trk-new"])
	}
}

// TestHistoryStats200kBudget is the request-path guard: the old unbounded
// aggregate took ~275 ms at this size on the same host.
func TestHistoryStats200kBudget(t *testing.T) {
	if storeRaceEnabled || testing.Short() {
		t.Skip("large history budget is not meaningful under the race detector")
	}
	if load, cpus := loadAverage(), runtime.NumCPU(); load > float64(cpus) {
		t.Skipf("host load %.2f exceeds %d CPUs; wall-clock budget is not meaningful", load, cpus)
	}
	st := openTest(t)
	historySeedLarge(t, st, "u", 200000)
	ctx := context.Background()
	samples := make([]time.Duration, 12)
	for i := range samples {
		start := time.Now()
		if _, err := st.HistoryStats(ctx, "u"); err != nil {
			t.Fatal(err)
		}
		samples[i] = time.Since(start)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	p50, p95 := samples[len(samples)/2], samples[len(samples)*95/100]
	t.Logf("200k history aggregate p50=%v p95=%v", p50, p95)
	if p95 > 20*time.Millisecond {
		t.Fatalf("200k aggregate p95 %v exceeds the 20ms request budget", p95)
	}
}

func loadAverage() float64 {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0
	}
	value, _ := strconv.ParseFloat(fields[0], 64)
	return value
}

func BenchmarkHistoryStats200k(b *testing.B) {
	st, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	historySeedLarge(b, st, "u", 200000)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.HistoryStats(ctx, "u"); err != nil {
			b.Fatal(err)
		}
	}
}
