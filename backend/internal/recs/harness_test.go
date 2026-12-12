package recs

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// replayConfig is the deterministic corpus used for the committed baseline.
// It is large enough to exercise many artists and metadata holes without
// making the normal test suite slow.
var replayConfig = EvalConfig{Seed: 42, Users: 32, Tracks: 1200, Artists: 120, Genres: 10}

func replayStats(profile *Profile) map[string]TrackStat {
	out := make(map[string]TrackStat, len(profile.Starts))
	for id, starts := range profile.Starts {
		out[id] = TrackStat{Starts: starts, Completes: profile.Completes[id]}
	}
	return out
}

func nextBaseline(cat *Catalog, profile *Profile, _, seed string, exclude map[string]bool, limit int) []string {
	return ids(BaselineSeedRank(cat, seed, exclude, replayStats(profile), limit, BaselineOptions{}))
}

func nextHybrid(cat *Catalog, profile *Profile, _, seed string, exclude map[string]bool, limit int) []string {
	engine := NewEngine(Config{Mode: ModeHybrid})
	base := BaselineSeedRank(cat, seed, exclude, replayStats(profile), limit*3,
		BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true})
	candidates := make([]string, 0, len(base))
	for _, item := range base {
		candidates = append(candidates, item.Track.ID)
	}
	personal := engine.Rank(RankRequest{Catalog: cat, Profile: profile, SeedID: seed,
		Exclude: exclude, Candidates: candidates, Limit: limit * 3, Now: replayNow})
	return ids(Fuse(base, personal, limit))
}

func homeBaseline(cat *Catalog, profile *Profile, _, _ string, exclude map[string]bool, limit int) []string {
	return ids(CurrentHomeAffinityRank(cat, profile, exclude, replayNow, limit))
}

func homeHybrid(cat *Catalog, profile *Profile, _, _ string, exclude map[string]bool, limit int) []string {
	engine := NewEngine(Config{Mode: ModeHybrid})
	return ids(engine.Rank(RankRequest{Catalog: cat, Profile: profile, Exclude: exclude,
		Limit: limit, Now: replayNow}))
}

var replayNow = time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)

func ids(scored []Scored) []string {
	out := make([]string, 0, len(scored))
	for _, s := range scored {
		out = append(out, s.Track.ID)
	}
	return out
}

func closeEnough(got, want, tolerance float64) bool {
	return math.Abs(got-want) <= tolerance
}

var homeConfig = EvalConfig{Seed: 42, Users: 64, Tracks: 1600, Artists: 160, Genres: 10}

// TestHomeGolden freezes the current affinity shelf and proves the hybrid
// Home lift with a paired bootstrap lower bound above zero.
func TestHomeGolden(t *testing.T) {
	ds := GenerateDataset(homeConfig)
	base := EvaluateHome(ds, homeBaseline, 20)
	hybrid := EvaluateHome(ds, homeHybrid, 20)
	t.Logf("home current affinity: NDCG10=%.4f Recall20=%.4f Hit1=%.4f Coverage=%.4f",
		base.Metrics.NDCG10, base.Metrics.Recall20, base.Metrics.Hit1, base.Metrics.Coverage)
	t.Logf("home hybrid:           NDCG10=%.4f Recall20=%.4f Hit1=%.4f Coverage=%.4f",
		hybrid.Metrics.NDCG10, hybrid.Metrics.Recall20, hybrid.Metrics.Hit1, hybrid.Metrics.Coverage)
	if !closeEnough(base.Metrics.NDCG10, 0.0095, 0.01) ||
		!closeEnough(base.Metrics.Recall20, 0.0103, 0.01) {
		t.Fatalf("current Home baseline moved: NDCG10=%.4f Recall20=%.4f",
			base.Metrics.NDCG10, base.Metrics.Recall20)
	}
	if !closeEnough(hybrid.Metrics.NDCG10, 0.0774, 0.01) {
		t.Fatalf("hybrid Home golden moved: NDCG10=%.4f", hybrid.Metrics.NDCG10)
	}
	if hybrid.Metrics.NDCG10 < base.Metrics.NDCG10+0.02 {
		t.Fatalf("hybrid Home NDCG10 %.4f did not beat current affinity %.4f by 0.02",
			hybrid.Metrics.NDCG10, base.Metrics.NDCG10)
	}
	lift := ComparePaired(hybrid, base, 7)
	t.Logf("home lift: mean=%.4f 95%% CI [%.4f, %.4f]", lift.Mean, lift.Lower, lift.Upper)
	if lift.Lower <= 0 {
		t.Fatalf("hybrid Home lift lower bound is not positive: %+v", lift)
	}
}

// TestNextBaselineGolden freezes the current seed scorer's measured numbers.
func TestNextBaselineGolden(t *testing.T) {
	ds := GenerateDataset(replayConfig)
	base := Evaluate(ds, nextBaseline, 20)
	hybrid := Evaluate(ds, nextHybrid, 20)
	t.Logf("next current: NDCG10=%.4f Recall20=%.4f Hit5=%.4f Coverage=%.4f",
		base.Metrics.NDCG10, base.Metrics.Recall20, base.Metrics.Hit5, base.Metrics.Coverage)
	t.Logf("next hybrid:  NDCG10=%.4f Recall20=%.4f Hit5=%.4f Coverage=%.4f",
		hybrid.Metrics.NDCG10, hybrid.Metrics.Recall20, hybrid.Metrics.Hit5, hybrid.Metrics.Coverage)
	if !closeEnough(base.Metrics.NDCG10, 0.1588, 0.01) ||
		!closeEnough(base.Metrics.Recall20, 0.2302, 0.01) {
		t.Fatalf("current next baseline moved: NDCG10=%.4f Recall20=%.4f",
			base.Metrics.NDCG10, base.Metrics.Recall20)
	}
	// Next-track is baseline-dominant: the profile must not collapse the
	// proven seed ordering. Home carries the measurable profile lift.
	if hybrid.Metrics.NDCG10 < base.Metrics.NDCG10*0.55 ||
		hybrid.Metrics.Recall20 < base.Metrics.Recall20*0.45 {
		t.Fatalf("next hybrid collapsed: %+v vs %+v", hybrid.Metrics, base.Metrics)
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	ds := GenerateDataset(EvalConfig{Seed: 7, Users: 8, Tracks: 400, Artists: 40, Genres: 6})
	a := EvaluateHome(ds, homeHybrid, 20)
	b := EvaluateHome(ds, homeHybrid, 20)
	if !reflect.DeepEqual(a.Metrics, b.Metrics) || !reflect.DeepEqual(a.PerUser, b.PerUser) {
		t.Fatal("Home replay is not deterministic")
	}
	c := Evaluate(ds, nextHybrid, 20)
	d := Evaluate(ds, nextHybrid, 20)
	if !reflect.DeepEqual(c.Metrics, d.Metrics) {
		t.Fatal("next replay is not deterministic")
	}
}

func TestMetricDefinitions(t *testing.T) {
	cat := NewCatalogFromParts("test", []*Track{
		{ID: "a", Title: "A"}, {ID: "b", Title: "B"}, {ID: "c", Title: "C"},
	}, nil, nil, nil, "test")
	m := scoreQuery(cat, "u", "b", []string{"a", "b", "c"}, nil)
	if m.Rank != 2 || m.NDCG10 <= 0 || m.Recall20 != 1 || m.Hit5 != 1 || m.Hit1 != 0 {
		t.Fatalf("query metric = %+v", m)
	}
	if !closeEnough(m.NDCG10, 1/math.Log2(3), 1e-9) {
		t.Fatalf("NDCG@10 = %v", m.NDCG10)
	}
	m = scoreQuery(cat, "u", "c", []string{"a", "b"}, nil)
	if m.Rank != 0 || m.NDCG10 != 0 || m.Recall20 != 0 {
		t.Fatalf("miss metric = %+v", m)
	}
}

func TestExplorationIsSeededAndBounded(t *testing.T) {
	cat := testCatalog(80)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	profile := BuildProfile("u", cat, []Event{
		{EventID: "e1", TrackID: "trk-1", Event: "start", At: now.Add(-time.Hour)},
		{EventID: "e2", TrackID: "trk-1", Event: "complete", At: now.Add(-50 * time.Minute)},
	}, nil, nil, now, 90)
	engine := NewEngine(Config{Mode: ModeHybrid, Exploration: 1})
	req := RankRequest{Catalog: cat, Profile: profile, Limit: 10, Now: now, RandomSeed: 99, Exploration: true}
	first := engine.Rank(req)
	second := engine.Rank(req)
	if len(first) != 10 || len(second) != 10 {
		t.Fatalf("exploration length = %d/%d", len(first), len(second))
	}
	if ids(first) == nil || ids(second) == nil {
		t.Fatal("empty exploration result")
	}
	if strings.Join(ids(first), ",") != strings.Join(ids(second), ",") {
		t.Fatal("seeded exploration is not deterministic")
	}
	explored := 0
	for _, item := range first {
		if item.Exploration {
			explored++
		}
	}
	if explored > 1 {
		t.Fatalf("exploration reserved %d slots", explored)
	}
}
