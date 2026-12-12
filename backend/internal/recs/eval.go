package recs

import (
	"math"
	"math/rand"
	"sort"
	"time"
)

// EvalConfig controls the deterministic synthetic replay corpus.
type EvalConfig struct {
	Seed            int64
	Users           int
	Tracks          int
	Artists         int
	Genres          int
	Days            int
	HeldOut         float64
	SparseGenreRate float64
}

func (c EvalConfig) normalized() EvalConfig {
	if c.Seed == 0 {
		c.Seed = 1
	}
	if c.Users <= 0 {
		c.Users = 8
	}
	if c.Tracks <= 0 {
		c.Tracks = 800
	}
	if c.Artists <= 0 {
		c.Artists = 80
	}
	if c.Genres <= 0 {
		c.Genres = 10
	}
	if c.Days <= 0 {
		c.Days = 120
	}
	if c.HeldOut <= 0 || c.HeldOut >= 0.6 {
		c.HeldOut = 0.2
	}
	if c.SparseGenreRate < 0 {
		c.SparseGenreRate = 0
	}
	if c.SparseGenreRate > 0.9 {
		c.SparseGenreRate = 0.9
	}
	if c.SparseGenreRate == 0 {
		c.SparseGenreRate = 0.12
	}
	if c.Artists > c.Tracks {
		c.Artists = c.Tracks
	}
	return c
}

// Dataset is a catalog plus per-user histories and favorites.
type Dataset struct {
	Config  EvalConfig
	Catalog *Catalog
	Users   []EvalUser
	Now     time.Time
}

// EvalUser is one replay persona.
type EvalUser struct {
	ID        string
	Events    []Event
	Favorites []string
	Cold      bool
}

// QueryMetric is one held-out next-track query.
type QueryMetric struct {
	UserID   string
	Target   string
	Rank     int
	NDCG10   float64
	Recall20 float64
	Hit1     float64
	Hit5     float64
	Hit10    float64
	MAP10    float64
	ILD      float64
	Novelty  float64
	Repeat   bool
}

// Metrics is the aggregate replay report.
type Metrics struct {
	Queries      int
	Recall20     float64
	NDCG10       float64
	MAP10        float64
	Hit1         float64
	Hit5         float64
	Hit10        float64
	Coverage     float64
	ILD          float64
	Novelty      float64
	Repetition   float64
	MinNDCG10    float64
	MedianNDCG10 float64
}

// EvalResult is deterministic output for one ranker.
type EvalResult struct {
	Metrics Metrics
	PerUser []UserMetrics
	Queries []QueryMetric
}

// UserMetrics is per-user fairness reporting.
type UserMetrics struct {
	UserID   string
	Queries  int
	NDCG10   float64
	Recall20 float64
}

// RankFunc returns ranked item IDs. Implementations must not mutate history.
type RankFunc func(cat *Catalog, profile *Profile, userID, seedID string, exclude map[string]bool, limit int) []string

// GenerateDataset creates per-user taste clusters with honest noise. It does
// not encode the hybrid scoring formula; it encodes listening behaviour:
// a few preferred genres/artists, occasional adjacent exploration, skips, and
// sparse metadata.
func GenerateDataset(cfg EvalConfig) *Dataset {
	cfg = cfg.normalized()
	rng := rand.New(rand.NewSource(cfg.Seed))
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)

	genres := make([]string, cfg.Genres)
	genreNames := make(map[string]string, cfg.Genres)
	for i := range genres {
		genres[i] = "gen-" + itoa(i+1)
		genreNames[genres[i]] = "Genre " + itoa(i+1)
	}
	artists := make([]string, cfg.Artists)
	artistNames := make(map[string]string, cfg.Artists)
	artistGenres := make(map[string][]string, cfg.Artists)
	for i := range artists {
		artists[i] = "art-" + itoa(i+1)
		artistNames[artists[i]] = "Artist " + itoa(i+1)
		primary := genres[i%len(genres)]
		artistGenres[artists[i]] = []string{primary}
		if i%3 == 0 {
			artistGenres[artists[i]] = append(artistGenres[artists[i]], genres[(i+1)%len(genres)])
		}
	}
	const albumsPerArtist = 4
	albums := make([]*Album, 0, cfg.Artists*albumsPerArtist)
	for i, artist := range artists {
		for a := 0; a < albumsPerArtist; a++ {
			year := 1980 + rng.Intn(47)
			if (i*albumsPerArtist+a)%11 == 0 {
				year = 0 // missing metadata is neutral
			}
			id := "alb-" + itoa(i*albumsPerArtist+a+1)
			albums = append(albums, &Album{ID: id, Title: "Album " + itoa(i*albumsPerArtist+a+1),
				ArtistID: artist, Year: year, GenreIDs: artistGenres[artist]})
		}
	}
	tracks := make([]*Track, 0, cfg.Tracks)
	for i := 0; i < cfg.Tracks; i++ {
		artistIndex := i % len(artists)
		artist := artists[artistIndex]
		albumIndex := (i / len(artists)) % albumsPerArtist
		album := "alb-" + itoa(artistIndex*albumsPerArtist+albumIndex+1)
		albumYear := 0
		for _, a := range albums {
			if a.ID == album {
				albumYear = a.Year
				break
			}
		}
		genresForTrack := append([]string(nil), artistGenres[artist]...)
		if rng.Float64() < cfg.SparseGenreRate {
			genresForTrack = nil // missing genre is common in real tags
		}
		title := "Track " + itoa(i+1)
		if i%17 == 0 {
			title = "Лунный " + itoa(i+1)
		}
		duration := int64(120_000 + rng.Intn(180_000))
		tracks = append(tracks, &Track{
			ID: "trk-" + itoa(i+1), AlbumID: album, AlbumTitle: "Album " + itoa(artistIndex*albumsPerArtist+albumIndex+1),
			ArtistID: artist, ArtistIDs: []string{artist}, ArtistName: artistNames[artist],
			AlbumArtistID: artist, AlbumArtist: artistNames[artist], Title: title,
			GenreIDs: genresForTrack, Year: albumYear, DurationMs: duration,
			AddedAt: now.Add(-time.Duration(rng.Intn(365*4)) * 24 * time.Hour),
		})
	}
	cat := NewCatalogFromParts("synthetic", tracks, albums, artistNames, genreNames, "synthetic-"+itoa(int(cfg.Seed)))

	users := make([]EvalUser, 0, cfg.Users)
	for ui := 0; ui < cfg.Users; ui++ {
		user := EvalUser{ID: "usr-" + itoa(ui+1)}
		// Two deliberately cold personas, then active listeners with
		// different breadth. This mirrors the product's cold-start tiers.
		if ui == 0 {
			user.Cold = true
			users = append(users, user)
			continue
		}
		if ui == 1 {
			// Favorites only: no play history, a few explicit likes.
			for j := 0; j < 6; j++ {
				user.Favorites = append(user.Favorites, tracks[rng.Intn(len(tracks))].ID)
			}
			users = append(users, user)
			continue
		}
		breadth := 1 + rng.Intn(3)
		if ui%5 == 0 {
			breadth = len(genres) // eclectic
		}
		preferred := make(map[string]bool, breadth)
		for j := 0; j < breadth; j++ {
			preferred[genres[rng.Intn(len(genres))]] = true
		}
		prefArtists := make([]string, 0, 12)
		for _, artist := range artists {
			for _, g := range artistGenres[artist] {
				if preferred[g] {
					prefArtists = append(prefArtists, artist)
					break
				}
			}
		}
		if len(prefArtists) == 0 {
			prefArtists = append(prefArtists, artists[rng.Intn(len(artists))])
		}
		core := append([]string(nil), prefArtists...)
		if len(core) > 6 {
			rng.Shuffle(len(core), func(i, j int) { core[i], core[j] = core[j], core[i] })
			core = core[:6]
		}
		sessions := 30 + rng.Intn(25)
		windowStart := now.Add(-time.Duration(cfg.Days) * 24 * time.Hour)
		for s := 0; s < sessions; s++ {
			// Spread sessions across the whole window, then sort events. A
			// monotonic cursor with fixed gaps would compress a year of
			// listening into a few weeks and make a time split meaningless.
			cursor := windowStart.Add(time.Duration(rng.Float64() * float64(cfg.Days) * 24 * float64(time.Hour)))
			if cursor.After(now.Add(-3 * time.Hour)) {
				continue
			}
			count := 3 + rng.Intn(7)
			used := make(map[string]bool)
			sessionArtist := core[rng.Intn(len(core))]
			for e := 0; e < count; e++ {
				var track *Track
				switch n := rng.Float64(); {
				case n < 0.62:
					// Most listening stays with one artist for the session.
					track = trackByArtist(cat, sessionArtist, used, rng)
				case n < 0.90:
					track = trackByArtist(cat, core[rng.Intn(len(core))], used, rng)
				case n < 0.98:
					track = trackByGenre(cat, genres[rng.Intn(len(genres))], used, rng)
				default:
					track = tracks[rng.Intn(len(tracks))]
				}
				if track == nil || used[track.ID] {
					continue
				}
				used[track.ID] = true
				at := cursor.Add(time.Duration(e) * time.Duration(track.DurationMs) * time.Millisecond / 2)
				user.Events = append(user.Events, Event{EventID: user.ID + "-" + itoa(len(user.Events)+1),
					TrackID: track.ID, AlbumID: track.AlbumID, ArtistID: track.ArtistID,
					Event: "start", Source: "queue", At: at})
				roll := rng.Float64()
				switch {
				case roll < 0.70:
					user.Events = append(user.Events, Event{EventID: user.ID + "-" + itoa(len(user.Events)+1),
						TrackID: track.ID, AlbumID: track.AlbumID, ArtistID: track.ArtistID,
						Event: "complete", PositionMs: track.DurationMs, Source: "queue",
						At: at.Add(time.Duration(track.DurationMs) * time.Millisecond)})
				case roll < 0.85:
					user.Events = append(user.Events, Event{EventID: user.ID + "-" + itoa(len(user.Events)+1),
						TrackID: track.ID, AlbumID: track.AlbumID, ArtistID: track.ArtistID,
						Event: "skip", PositionMs: track.DurationMs / 8, Source: "queue",
						At: at.Add(5 * time.Second)})
				}
			}
		}
		// Favorites are derived from the most-completed tracks, which is the
		// strongest real signal a local library has.
		counts := make(map[string]int)
		for _, e := range user.Events {
			if e.Event == "complete" {
				counts[e.TrackID]++
			}
		}
		type pair struct {
			id string
			n  int
		}
		pairs := make([]pair, 0, len(counts))
		for id, n := range counts {
			pairs = append(pairs, pair{id, n})
		}
		sort.SliceStable(pairs, func(i, j int) bool {
			if pairs[i].n != pairs[j].n {
				return pairs[i].n > pairs[j].n
			}
			return pairs[i].id < pairs[j].id
		})
		for i := 0; i < len(pairs) && i < 6; i++ {
			user.Favorites = append(user.Favorites, pairs[i].id)
		}
		users = append(users, user)
	}
	return &Dataset{Config: cfg, Catalog: cat, Users: users, Now: now}
}

func trackByArtist(cat *Catalog, artist string, used map[string]bool, rng *rand.Rand) *Track {
	var choices []*Track
	for _, id := range cat.TrackIDs {
		t := cat.Tracks[id]
		if t.ArtistID == artist && !used[id] {
			choices = append(choices, t)
		}
	}
	if len(choices) == 0 {
		return nil
	}
	return choices[rng.Intn(len(choices))]
}

func trackByGenre(cat *Catalog, genre string, used map[string]bool, rng *rand.Rand) *Track {
	var choices []*Track
	for _, id := range cat.TrackIDs {
		t := cat.Tracks[id]
		if used[id] {
			continue
		}
		for _, g := range t.GenreIDs {
			if g == genre {
				choices = append(choices, t)
				break
			}
		}
	}
	if len(choices) == 0 {
		return nil
	}
	return choices[rng.Intn(len(choices))]
}

// Evaluate runs a time-based replay. For each user the last 20% of events by
// time are held out. Each held-out complete is a query whose seed is the last
// played track before it; the full catalog is ranked, never sampled negatives.
func Evaluate(ds *Dataset, rank RankFunc, limit int) EvalResult {
	if ds == nil || ds.Catalog == nil || rank == nil {
		return EvalResult{}
	}
	if limit <= 0 {
		limit = 20
	}
	cfg := ds.Config.normalized()
	cat := ds.Catalog
	// Popularity is computed from training events only. Doing it before the
	// split would leak the held-out answer into the novelty metric.
	trainCounts := make(map[string]int)
	splitTime := ds.Now.Add(-time.Duration(float64(cfg.Days)*cfg.HeldOut*24) * time.Hour)
	for _, user := range ds.Users {
		for _, event := range user.Events {
			if event.Event != "start" && event.Event != "complete" {
				continue
			}
			if event.At.Before(splitTime) {
				trainCounts[event.TrackID]++
			}
		}
	}
	cat.SetPopularity(trainCounts)

	var queries []QueryMetric
	perUser := make(map[string][]QueryMetric)
	recommended := make(map[string]bool)
	for _, user := range ds.Users {
		events := sortedEvents(user.Events)
		if len(events) < 12 {
			continue
		}
		train := make([]Event, 0, len(events))
		heldout := make([]Event, 0, len(events))
		for _, event := range events {
			if event.At.Before(splitTime) {
				train = append(train, event)
			} else {
				heldout = append(heldout, event)
			}
		}
		if len(train) < 6 || len(heldout) < 6 {
			continue
		}
		// Favorites must be known at training time. A favorite that only
		// appears in the held-out tail is not available to the replay.
		trainTracks := make(map[string]bool)
		for _, e := range train {
			trainTracks[e.TrackID] = true
		}
		favorites := make([]string, 0, len(user.Favorites))
		for _, id := range user.Favorites {
			if trainTracks[id] {
				favorites = append(favorites, id)
			}
		}
		profile := BuildProfile(user.ID, cat, train, favorites, nil, ds.Now, defaultHalfLife)
		prefix := append([]Event(nil), train...)
		seed := lastPlayed(prefix)
		for i, event := range heldout {
			// A start is the decision point: the listener has not yet seen
			// this track. Evaluate it when the play completes, so a skip is
			// not treated as a positive. Using the start avoids excluding the
			// query's own start from the recent-history policy.
			if event.Event == "start" && seed != "" && startsAComplete(heldout, i) {
				exclude := replayExclusions(cat, seed, prefix, event.At)
				if !exclude[event.TrackID] {
					ids := rank(cat, profile, user.ID, seed, exclude, limit)
					metric := scoreQuery(cat, user.ID, event.TrackID, ids, trainTracks)
					queries = append(queries, metric)
					perUser[user.ID] = append(perUser[user.ID], metric)
					for j, id := range ids {
						if j >= 10 {
							break
						}
						recommended[id] = true
					}
				}
			}
			prefix = append(prefix, event)
			if event.Event != "skip" {
				seed = event.TrackID
			}
		}
	}
	result := EvalResult{Queries: queries}
	result.Metrics = aggregateMetrics(cat, queries, recommended)
	result.PerUser = aggregatePerUser(perUser)
	return result
}

func startsAComplete(events []Event, index int) bool {
	target := events[index].TrackID
	for j := index + 1; j < len(events); j++ {
		e := events[j]
		if e.TrackID != target {
			if e.Event == "start" {
				return false
			}
			continue
		}
		switch e.Event {
		case "complete":
			return true
		case "skip":
			return false
		}
	}
	return false
}

func lastPlayed(events []Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Event != "skip" && events[i].TrackID != "" {
			return events[i].TrackID
		}
	}
	return ""
}

func replayExclusions(cat *Catalog, seed string, prefix []Event, at time.Time) map[string]bool {
	out := make(map[string]bool)
	out[seed] = true
	if seed == "" {
		return out
	}
	track := cat.Tracks[seed]
	if track != nil && track.AlbumID != "" {
		for _, id := range cat.TrackIDs {
			if cat.Tracks[id].AlbumID == track.AlbumID {
				out[id] = true
			}
		}
	}
	seen := make(map[string]bool)
	distinct := 0
	for i := len(prefix) - 1; i >= 0; i-- {
		e := prefix[i]
		if e.TrackID == "" {
			continue
		}
		if (e.Event == "start" || e.Event == "complete") && !seen[e.TrackID] && distinct < 10 {
			seen[e.TrackID] = true
			distinct++
			out[e.TrackID] = true
		}
		if !e.At.IsZero() && at.Sub(e.At) < 6*time.Hour {
			out[e.TrackID] = true
		}
	}
	return out
}

func scoreQuery(cat *Catalog, userID, target string, ids []string, trainTracks map[string]bool) QueryMetric {
	m := QueryMetric{UserID: userID, Target: target, Rank: 0}
	top := ids
	if len(top) > 20 {
		top = top[:20]
	}
	for i, id := range top {
		if id == target {
			m.Rank = i + 1
			break
		}
	}
	if m.Rank > 0 {
		if m.Rank <= 10 {
			m.NDCG10 = 1 / math.Log2(float64(m.Rank)+1)
			m.MAP10 = 1 / float64(m.Rank)
		}
		m.Recall20 = 1
		switch {
		case m.Rank <= 1:
			m.Hit1 = 1
		}
		switch {
		case m.Rank <= 5:
			m.Hit5 = 1
		}
		switch {
		case m.Rank <= 10:
			m.Hit10 = 1
		}
	}
	m.Novelty = queryNovelty(cat, top)
	m.ILD = queryILD(cat, top)
	for _, id := range top {
		if trainTracks[id] {
			m.Repeat = true
			break
		}
	}
	return m
}

func queryNovelty(cat *Catalog, ids []string) float64 {
	if len(ids) == 0 {
		return 0
	}
	sum := 0.0
	for _, id := range ids {
		sum += 1 - clamp01(cat.Popularity(id)*10)
	}
	return sum / float64(len(ids))
}

func queryILD(cat *Catalog, ids []string) float64 {
	if len(ids) < 2 {
		return 0
	}
	sum, pairs := 0.0, 0
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			sum += 1 - cat.Similarity(ids[i], ids[j])
			pairs++
		}
	}
	if pairs == 0 {
		return 0
	}
	return sum / float64(pairs)
}

func aggregateMetrics(cat *Catalog, queries []QueryMetric, recommended map[string]bool) Metrics {
	m := Metrics{Queries: len(queries)}
	if len(queries) == 0 {
		return m
	}
	perUser := make(map[string][]float64)
	for _, q := range queries {
		m.Recall20 += q.Recall20
		m.NDCG10 += q.NDCG10
		m.MAP10 += q.MAP10
		m.Hit1 += q.Hit1
		m.Hit5 += q.Hit5
		m.Hit10 += q.Hit10
		m.ILD += q.ILD
		m.Novelty += q.Novelty
		if q.Repeat {
			m.Repetition++
		}
		perUser[q.UserID] = append(perUser[q.UserID], q.NDCG10)
	}
	n := float64(len(queries))
	m.Recall20 /= n
	m.NDCG10 /= n
	m.MAP10 /= n
	m.Hit1 /= n
	m.Hit5 /= n
	m.Hit10 /= n
	m.ILD /= n
	m.Novelty /= n
	m.Repetition /= n
	if len(cat.TrackIDs) > 0 {
		m.Coverage = float64(len(recommended)) / float64(len(cat.TrackIDs))
	}
	m.MinNDCG10 = 1
	medians := make([]float64, 0, len(perUser))
	for _, values := range perUser {
		avg := 0.0
		for _, v := range values {
			avg += v
		}
		avg /= float64(len(values))
		if avg < m.MinNDCG10 {
			m.MinNDCG10 = avg
		}
		medians = append(medians, avg)
	}
	sort.Float64s(medians)
	if len(medians) > 0 {
		m.MedianNDCG10 = medians[len(medians)/2]
	}
	return m
}

func aggregatePerUser(perUser map[string][]QueryMetric) []UserMetrics {
	out := make([]UserMetrics, 0, len(perUser))
	for id, queries := range perUser {
		u := UserMetrics{UserID: id, Queries: len(queries)}
		for _, q := range queries {
			u.NDCG10 += q.NDCG10
			u.Recall20 += q.Recall20
		}
		if len(queries) > 0 {
			u.NDCG10 /= float64(len(queries))
			u.Recall20 /= float64(len(queries))
		}
		out = append(out, u)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UserID < out[j].UserID })
	return out
}

// Bootstrap is a paired percentile bootstrap over per-query NDCG@10.
type Bootstrap struct {
	Mean   float64
	Lower  float64
	Upper  float64
	Rounds int
}

// ComparePaired compares two results evaluated on the same queries. The lower
// bound is the meaningful gate: a positive mean with a lower bound at or below
// zero is not evidence of a lift.
func ComparePaired(a, b EvalResult, seed int64) Bootstrap {
	n := len(a.Queries)
	if n == 0 || n != len(b.Queries) {
		return Bootstrap{}
	}
	diff := make([]float64, n)
	mean := 0.0
	for i := range a.Queries {
		diff[i] = a.Queries[i].NDCG10 - b.Queries[i].NDCG10
		mean += diff[i]
	}
	mean /= float64(n)
	rng := rand.New(rand.NewSource(seed))
	samples := make([]float64, 1000)
	for round := range samples {
		sum := 0.0
		for i := 0; i < n; i++ {
			sum += diff[rng.Intn(n)]
		}
		samples[round] = sum / float64(n)
	}
	sort.Float64s(samples)
	return Bootstrap{Mean: mean, Lower: samples[25], Upper: samples[974], Rounds: len(samples)}
}

// SetPopularity lets the harness install training-only popularity before a
// replay and keeps the catalog's cached share in sync.
func (c *Catalog) SetPopularity(counts map[string]int) {
	if c == nil {
		return
	}
	snapshot := make(map[string]int, len(c.TrackIDs))
	total := 0
	for _, id := range c.TrackIDs {
		count := counts[id]
		if count < 0 {
			count = 0
		}
		snapshot[id] = count
		total += count
	}
	c.popularity.Store(&popularitySnapshot{counts: snapshot, total: total})
}

// EvaluateHome replays the Home affinity surface: rank the user's next-period
// completed tracks from the profile, excluding tracks already played in the
// training window. It uses graded NDCG over every held-out track, so multiple
// correct discoveries count.
func EvaluateHome(ds *Dataset, rank RankFunc, limit int) EvalResult {
	if ds == nil || ds.Catalog == nil || rank == nil {
		return EvalResult{}
	}
	if limit <= 0 {
		limit = 20
	}
	cfg := ds.Config.normalized()
	cat := ds.Catalog
	splitTime := ds.Now.Add(-time.Duration(float64(cfg.Days)*cfg.HeldOut*24) * time.Hour)
	var queries []QueryMetric
	perUser := make(map[string][]QueryMetric)
	recommended := make(map[string]bool)
	for _, user := range ds.Users {
		events := sortedEvents(user.Events)
		train := make([]Event, 0, len(events))
		heldout := make([]Event, 0, len(events))
		for _, event := range events {
			if event.At.Before(splitTime) {
				train = append(train, event)
			} else {
				heldout = append(heldout, event)
			}
		}
		if len(train) < 6 {
			continue
		}
		exclude := make(map[string]bool)
		trainTracks := make(map[string]bool)
		for _, e := range train {
			if e.Event == "start" || e.Event == "complete" {
				exclude[e.TrackID] = true
				trainTracks[e.TrackID] = true
			}
		}
		favorites := make([]string, 0, len(user.Favorites))
		for _, id := range user.Favorites {
			if trainTracks[id] {
				favorites = append(favorites, id)
			}
		}
		relevant := make(map[string]bool)
		for _, e := range heldout {
			if e.Event == "complete" {
				relevant[e.TrackID] = true
			}
		}
		if len(relevant) < 3 {
			continue
		}
		profile := BuildProfile(user.ID, cat, train, favorites, nil, ds.Now, defaultHalfLife)
		ids := rank(cat, profile, user.ID, "", exclude, limit)
		metric := scoreHomeQuery(cat, user.ID, ids, relevant, trainTracks)
		queries = append(queries, metric)
		perUser[user.ID] = append(perUser[user.ID], metric)
		for i, id := range ids {
			if i >= 10 {
				break
			}
			recommended[id] = true
		}
	}
	result := EvalResult{Queries: queries}
	result.Metrics = aggregateHomeMetrics(cat, queries, recommended)
	result.PerUser = aggregatePerUser(perUser)
	return result
}

func scoreHomeQuery(cat *Catalog, userID string, ids []string, relevant map[string]bool, trainTracks map[string]bool) QueryMetric {
	m := QueryMetric{UserID: userID}
	dcg, hits := 0.0, 0
	for i, id := range ids {
		if i >= 20 {
			break
		}
		if relevant[id] {
			hits++
			if i < 10 {
				dcg += 1 / math.Log2(float64(i)+2)
			}
		}
	}
	ideal := 0.0
	for i := 0; i < len(relevant) && i < 10; i++ {
		ideal += 1 / math.Log2(float64(i)+2)
	}
	if ideal > 0 {
		m.NDCG10 = dcg / ideal
	}
	if len(relevant) > 0 {
		m.Recall20 = float64(hits) / float64(len(relevant))
	}
	if hits > 0 {
		m.Hit10 = 1
		m.Hit5 = 1
		if len(ids) > 0 && relevant[ids[0]] {
			m.Hit1 = 1
		}
	}
	top := ids
	if len(top) > 10 {
		top = top[:10]
	}
	m.ILD = queryILD(cat, top)
	m.Novelty = queryNovelty(cat, top)
	for _, id := range top {
		if trainTracks[id] {
			m.Repeat = true
			break
		}
	}
	return m
}

func aggregateHomeMetrics(cat *Catalog, queries []QueryMetric, recommended map[string]bool) Metrics {
	m := Metrics{Queries: len(queries)}
	if len(queries) == 0 {
		return m
	}
	perUser := make(map[string][]float64)
	for _, q := range queries {
		m.Recall20 += q.Recall20
		m.NDCG10 += q.NDCG10
		m.Hit1 += q.Hit1
		m.Hit5 += q.Hit5
		m.Hit10 += q.Hit10
		m.ILD += q.ILD
		m.Novelty += q.Novelty
		if q.Repeat {
			m.Repetition++
		}
		perUser[q.UserID] = append(perUser[q.UserID], q.NDCG10)
	}
	n := float64(len(queries))
	m.Recall20 /= n
	m.NDCG10 /= n
	m.Hit1 /= n
	m.Hit5 /= n
	m.Hit10 /= n
	m.ILD /= n
	m.Novelty /= n
	m.Repetition /= n
	if len(cat.TrackIDs) > 0 {
		m.Coverage = float64(len(recommended)) / float64(len(cat.TrackIDs))
	}
	m.MinNDCG10 = 1
	medians := make([]float64, 0, len(perUser))
	for _, values := range perUser {
		avg := 0.0
		for _, v := range values {
			avg += v
		}
		avg /= float64(len(values))
		if avg < m.MinNDCG10 {
			m.MinNDCG10 = avg
		}
		medians = append(medians, avg)
	}
	sort.Float64s(medians)
	if len(medians) > 0 {
		m.MedianNDCG10 = medians[len(medians)/2]
	}
	return m
}
