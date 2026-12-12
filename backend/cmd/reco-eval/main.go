// Command reco-eval replays the local recommendation harness offline.
//
// It never contacts Jellyfin and never reads the production database. The
// synthetic personas approximate taste clusters; the stored-history path is
// exercised by the package tests with real store rows.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/Harsh-2002/Buzz/backend/internal/recs"
)

func main() {
	seed := flag.Int64("seed", 42, "deterministic corpus seed")
	users := flag.Int("users", 64, "synthetic users")
	tracks := flag.Int("tracks", 1600, "catalog tracks")
	artists := flag.Int("artists", 160, "catalog artists")
	genres := flag.Int("genres", 10, "catalog genres")
	sparse := flag.Float64("sparse", 0.12, "fraction of tracks with missing genre tags")
	jsonOut := flag.Bool("json", false, "print JSON instead of a table")
	flag.Parse()

	ds := recs.GenerateDataset(recs.EvalConfig{
		Seed: *seed, Users: *users, Tracks: *tracks, Artists: *artists,
		Genres: *genres, SparseGenreRate: *sparse,
	})
	stats := func(profile *recs.Profile) map[string]recs.TrackStat {
		out := make(map[string]recs.TrackStat, len(profile.Starts))
		for id, starts := range profile.Starts {
			out[id] = recs.TrackStat{Starts: starts, Completes: profile.Completes[id]}
		}
		return out
	}
	ids := func(scored []recs.Scored) []string {
		out := make([]string, 0, len(scored))
		for _, s := range scored {
			out = append(out, s.Track.ID)
		}
		return out
	}
	now := ds.Now
	engine := recs.NewEngine(recs.Config{Mode: recs.ModeHybrid})

	nextCurrent := func(cat *recs.Catalog, profile *recs.Profile, _, seed string, exclude map[string]bool, limit int) []string {
		return ids(recs.BaselineSeedRank(cat, seed, exclude, stats(profile), limit, recs.BaselineOptions{}))
	}
	nextHybrid := func(cat *recs.Catalog, profile *recs.Profile, _, seed string, exclude map[string]bool, limit int) []string {
		base := recs.BaselineSeedRank(cat, seed, exclude, stats(profile), limit*3,
			recs.BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true})
		candidates := make([]string, 0, len(base))
		for _, item := range base {
			candidates = append(candidates, item.Track.ID)
		}
		personal := engine.Rank(recs.RankRequest{Catalog: cat, Profile: profile, SeedID: seed,
			Exclude: exclude, Candidates: candidates, Limit: limit * 3, Now: now})
		return ids(recs.Fuse(base, personal, limit))
	}
	homeCurrent := func(cat *recs.Catalog, profile *recs.Profile, _, _ string, exclude map[string]bool, limit int) []string {
		return ids(recs.CurrentHomeAffinityRank(cat, profile, exclude, now, limit))
	}
	homeHybrid := func(cat *recs.Catalog, profile *recs.Profile, _, _ string, exclude map[string]bool, limit int) []string {
		return ids(engine.Rank(recs.RankRequest{Catalog: cat, Profile: profile, Exclude: exclude, Limit: limit, Now: now}))
	}

	// Playlist suggestions. The existing seed scorer seeded from the playlist's
	// last track is what a listener could already get; the playlist centroid is
	// the non-personal ranker; the hybrid adds the listener's own profile.
	playlistLast := func(cat *recs.Catalog, profile *recs.Profile, _ string, playlist []string, exclude map[string]bool, limit int) []string {
		return ids(recs.BaselineSeedRank(cat, playlist[len(playlist)-1], exclude, stats(profile), limit,
			recs.BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true}))
	}
	playlistRank := func(contentOnly bool) recs.PlaylistRankFunc {
		return func(cat *recs.Catalog, profile *recs.Profile, _ string, playlist []string, exclude map[string]bool, limit int) []string {
			return ids(engine.RankPlaylist(recs.PlaylistRequest{Catalog: cat, Profile: profile, SeedIDs: playlist,
				Exclude: exclude, Limit: limit, Now: now, ContentOnly: contentOnly}))
		}
	}

	nextBase := recs.Evaluate(ds, nextCurrent, 20)
	nextHyb := recs.Evaluate(ds, nextHybrid, 20)
	homeBase := recs.EvaluateHome(ds, homeCurrent, 20)
	homeHyb := recs.EvaluateHome(ds, homeHybrid, 20)
	plLast := recs.EvaluatePlaylist(ds, playlistLast, 20)
	plContent := recs.EvaluatePlaylist(ds, playlistRank(true), 20)
	plHybrid := recs.EvaluatePlaylist(ds, playlistRank(false), 20)
	plCentroidLift := recs.ComparePaired(plContent, plLast, *seed)
	plPersonalLift := recs.ComparePaired(plHybrid, plContent, *seed)
	nextLift := recs.ComparePaired(nextHyb, nextBase, *seed)
	homeLift := recs.ComparePaired(homeHyb, homeBase, *seed)

	if *jsonOut {
		payload := map[string]any{
			"config": ds.Config,
			"next": map[string]any{
				"current": nextBase.Metrics, "hybrid": nextHyb.Metrics, "lift": nextLift,
			},
			"home": map[string]any{
				"currentAffinity": homeBase.Metrics, "hybrid": homeHyb.Metrics, "lift": homeLift,
			},
			"playlist": map[string]any{
				"lastTrackSeed": plLast.Metrics, "centroid": plContent.Metrics, "hybrid": plHybrid.Metrics,
				"centroidVsLastTrack": plCentroidLift, "profileVsCentroid": plPersonalLift,
			},
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	fmt.Printf("corpus: seed=%d users=%d tracks=%d artists=%d genres=%d sparse=%.2f queries(next)=%d queries(home)=%d\n",
		ds.Config.Seed, ds.Config.Users, ds.Config.Tracks, ds.Config.Artists, ds.Config.Genres,
		ds.Config.SparseGenreRate, nextBase.Metrics.Queries, homeBase.Metrics.Queries)
	fmt.Printf("\nnext-track replay\n")
	fmt.Printf("  %-8s %8s %8s %8s %8s %8s\n", "rank", "NDCG@10", "Recall@20", "Hit@5", "MAP@10", "coverage")
	printRow("current", nextBase.Metrics)
	printRow("hybrid", nextHyb.Metrics)
	fmt.Printf("  lift NDCG@10 mean %.4f, 95%% CI [%.4f, %.4f]\n", nextLift.Mean, nextLift.Lower, nextLift.Upper)
	fmt.Printf("\nHome affinity replay\n")
	fmt.Printf("  %-8s %8s %8s %8s %8s %8s\n", "rank", "NDCG@10", "Recall@20", "Hit@1", "Hit@5", "coverage")
	printRow("current", homeBase.Metrics)
	printRow("hybrid", homeHyb.Metrics)
	fmt.Printf("  lift NDCG@10 mean %.4f, 95%% CI [%.4f, %.4f]\n", homeLift.Mean, homeLift.Lower, homeLift.Upper)
	fmt.Printf("\nplaylist suggestions replay (queries=%d)\n", plHybrid.Metrics.Queries)
	fmt.Printf("  %-8s %8s %8s %8s %8s %8s\n", "rank", "NDCG@10", "Recall@20", "Hit@5", "MAP@10", "coverage")
	printRow("last-trk", plLast.Metrics)
	printRow("centroid", plContent.Metrics)
	printRow("hybrid", plHybrid.Metrics)
	fmt.Printf("  centroid vs last-track seed scorer: NDCG@10 mean %.4f, 95%% CI [%.4f, %.4f]\n", plCentroidLift.Mean, plCentroidLift.Lower, plCentroidLift.Upper)
	fmt.Printf("  profile term vs centroid alone:     NDCG@10 mean %.4f, 95%% CI [%.4f, %.4f] (no lift is claimed)\n", plPersonalLift.Mean, plPersonalLift.Lower, plPersonalLift.Upper)
}

func printRow(name string, m recs.Metrics) {
	fmt.Printf("  %-8s %8.4f %8.4f %8.4f %8.4f %8.4f\n", name, m.NDCG10, m.Recall20, m.Hit5, m.MAP10, m.Coverage)
}
