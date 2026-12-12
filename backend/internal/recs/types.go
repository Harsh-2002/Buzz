// Package recs is the local, explainable recommendation engine for Music.
//
// It turns the per-account catalog projection and listening history into a
// decaying taste profile, content similarities, own-session co-occurrence,
// diversity re-ranking, and bounded exploration. Ranking is deterministic for
// a fixed clock, profile, catalog, and seed. It performs no network I/O and
// reads no other account's history.
package recs

import (
	"math"
	"math/rand"
	"slices"
	"sort"
	"time"
)

// Event is one local history event. It mirrors the API history contract but
// deliberately does not import the API or store packages, so the engine can be
// replayed offline.
type Event struct {
	// Seq is the store's insertion order, zero when unknown (the synthetic
	// replay). It lets the profile tell a late, backfilled event from one it
	// has already absorbed; see Profile.HistorySeq.
	Seq        int64
	EventID    string
	TrackID    string
	AlbumID    string
	ArtistID   string
	Event      string // start, complete, skip
	PositionMs int64
	Source     string
	At         time.Time
}

// Feedback is one active explicit recommendation feedback record.
type Feedback struct {
	ItemID    string
	Action    string // less_like_this, dismiss_shelf
	CreatedAt time.Time
}

// Track is the subset of the catalog projection that the engine is allowed to
// use. It is built only from an already per-user-visible projection; a hidden
// track is never present here.
type Track struct {
	ID            string
	AlbumID       string
	AlbumTitle    string
	ArtistID      string
	ArtistIDs     []string
	ArtistName    string
	AlbumArtistID string
	AlbumArtist   string
	Title         string
	GenreIDs      []string
	Year          int
	DurationMs    int64
	AddedAt       time.Time
}

// Album is the album metadata the engine needs for era and genre fallback.
type Album struct {
	ID       string
	Title    string
	ArtistID string
	Year     int
	GenreIDs []string
}

// Contribution is one scored, explainable reason term. Value is normalized to
// [0,1] for positive terms; negative terms carry a negative value. Text must
// describe a fact the engine actually computed.
type Contribution struct {
	Code  string
	Value float64
	Text  string
}

// Scored is a ranked track plus the contributions that produced its position.
type Scored struct {
	Track         *Track
	Score         float64
	Contributions []Contribution
	Exploration   bool
}

// SignalTexts returns up to limit distinct positive contribution texts in
// descending contribution order. Negative or empty terms are never shown.
func (s Scored) SignalTexts(limit int) []string {
	if limit <= 0 {
		return nil
	}
	ordered := append([]Contribution(nil), s.Contributions...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Value != ordered[j].Value {
			return ordered[i].Value > ordered[j].Value
		}
		return ordered[i].Code < ordered[j].Code
	})
	out := make([]string, 0, limit)
	seen := make(map[string]bool, limit)
	for _, c := range ordered {
		if c.Value <= 0 || c.Text == "" || seen[c.Text] {
			continue
		}
		seen[c.Text] = true
		out = append(out, c.Text)
		if len(out) == limit {
			break
		}
	}
	return out
}

// TopContribution returns the strongest positive contribution, or nil.
func (s Scored) TopContribution() *Contribution {
	var best *Contribution
	for i := range s.Contributions {
		c := s.Contributions[i]
		if c.Value <= 0 || c.Text == "" {
			continue
		}
		if best == nil || c.Value > best.Value || (c.Value == best.Value && c.Code < best.Code) {
			copy := c
			best = &copy
		}
	}
	return best
}

// Config is the deterministic engine configuration. All values are local.
type Config struct {
	Mode        string  // off, heuristic, hybrid
	Exploration float64 // fraction of eligible slots; 0 disables
	HalfLife    float64 // days for long-term taste decay
	MMRLambda   float64
	Seed        int64
}

const (
	ModeOff       = "off"
	ModeHeuristic = "heuristic"
	ModeHybrid    = "hybrid"

	defaultHalfLife  = 90.0
	defaultMMRLambda = 0.92
)

// NormalizeConfig validates and fills safe defaults.
func NormalizeConfig(cfg Config) Config {
	switch cfg.Mode {
	case ModeOff, ModeHeuristic, ModeHybrid:
	default:
		cfg.Mode = ModeHybrid
	}
	if cfg.HalfLife <= 0 {
		cfg.HalfLife = defaultHalfLife
	}
	if cfg.MMRLambda <= 0 || cfg.MMRLambda > 1 {
		cfg.MMRLambda = defaultMMRLambda
	}
	if cfg.Exploration < 0 {
		cfg.Exploration = 0
	}
	if cfg.Exploration > 0.25 {
		cfg.Exploration = 0.25
	}
	return cfg
}

// RankRequest is one request for ranked tracks. Exclude is checked before any
// scoring so a hidden, queued, or recently played track can never consume a
// slot. Filter is an optional shelf-specific predicate (for example only
// tracks not played for 90 days).
type RankRequest struct {
	Catalog *Catalog
	Profile *Profile
	SeedID  string
	Seed    *Track
	Exclude map[string]bool
	Filter  func(*Track) bool
	// Candidates optionally restricts scoring to a pre-retrieved set. This is
	// the two-stage path: the seed scorer retrieves, the hybrid re-ranks.
	Candidates []string

	Limit       int
	PerArtist   int
	PerAlbum    int
	Surface     string
	Now         time.Time
	Exploration bool
	// RandomSeed makes exploration deterministic in tests. Zero derives a
	// stable seed from the user, surface, and day.
	RandomSeed   int64
	ExcludeAlbum string
}

// Rank produces a diverse, explained list. A nil or empty profile is a valid
// cold-start profile: content similarity still works, but nothing is claimed
// that the profile did not observe.
func (e *Engine) Rank(req RankRequest) []Scored {
	if req.Catalog == nil || req.Limit <= 0 {
		return nil
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	req.Now = now
	seed := req.Seed
	if seed == nil && req.SeedID != "" {
		seed = req.Catalog.Tracks[req.SeedID]
	}
	if seed != nil && req.SeedID == "" {
		req.SeedID = seed.ID
	}
	if req.PerArtist <= 0 {
		req.PerArtist = 2
	}
	if req.PerAlbum <= 0 {
		req.PerAlbum = 1
	}
	if req.ExcludeAlbum == "" && seed != nil {
		req.ExcludeAlbum = seed.AlbumID
	}
	view := newProfileView(req.Profile, now, e.cfg.HalfLife)
	space := req.Catalog.profileSpace(view)
	seeds := view.recentSeeds(5)
	if req.SeedID != "" {
		seeds = append([]string{req.SeedID}, seeds...)
	}
	var cooccurScores map[string]float64
	if req.Profile != nil && req.Profile.Cooccur != nil {
		cooccurScores = req.Profile.Cooccur.ScoresForSeeds(seeds)
	}
	sims := req.Catalog.profileSimilarities(view, space)
	var seedSims map[string]float64
	if seed != nil {
		seedSims = req.Catalog.seedSimilarities(seed, req.Candidates)
	}

	candidates := make([]rankCandidate, 0, len(req.Catalog.TrackIDs))
	ids := req.Catalog.TrackIDs
	if len(req.Candidates) > 0 {
		ids = req.Candidates
	}
	for _, id := range ids {
		if id == req.SeedID || req.Exclude[id] {
			continue
		}
		track := req.Catalog.Tracks[id]
		if track == nil {
			continue
		}
		if req.ExcludeAlbum != "" && track.AlbumID == req.ExcludeAlbum {
			continue
		}
		if req.Filter != nil && !req.Filter(track) {
			continue
		}
		score, hasAny, hasSeedSlot, _ := req.Catalog.contributions(req.Profile, view, sims, seedSims, cooccurScores, track, seed, seeds, false)
		if score <= 0 || !hasAny {
			continue
		}
		if seed != nil && !hasSeedSlot {
			// Seed surfaces must have some relation to the seed. A pure
			// profile/novelty match is a Home recommendation, not "more like
			// this"; allowing it here would drown the seed in global taste.
			continue
		}
		candidates = append(candidates, rankCandidate{track: track, score: score})
	}
	if len(candidates) == 0 {
		return nil
	}
	// MMR runs over a relevance pool, not the full long tail. At 2,325 items
	// this keeps the request inside the latency budget; a candidate outside
	// the top pool was already thousands of positions away from a slot.
	poolSize := req.Limit * 20
	if poolSize < 120 {
		poolSize = 120
	}
	candidates = selectTopCandidates(candidates, poolSize)

	// MMR with per-artist/album caps. Similarity uses the same content space
	// as retrieval, so diversity is measured with the features that ranked the
	// items rather than an unrelated proxy.
	type selected struct {
		track *Track
		terms []Contribution
		score float64
	}
	picked := make([]selected, 0, req.Limit)
	perArtist := make(map[string]int)
	perAlbum := make(map[string]int)
	lambda := e.cfg.MMRLambda
	if seed != nil && lambda < 1.0 {
		// Queue continuation is transition prediction: the seed scorer's
		// ordering is the relevance signal. Keep MMR as a gentle de-clumper,
		// not a re-ranker that can bury the right next track.
		lambda = 1.0
	}
	for len(picked) < req.Limit {
		bestIndex := -1
		bestMMR := math.Inf(-1)
		topScore := candidates[0].score
		for i := range candidates {
			c := &candidates[i]
			if c.score < 0 {
				continue
			}
			artistKey := c.track.ArtistID
			if artistKey == "" {
				artistKey = c.track.ID
			}
			if perArtist[artistKey] >= req.PerArtist {
				continue
			}
			if c.track.AlbumID != "" && perAlbum[c.track.AlbumID] >= req.PerAlbum {
				continue
			}
			relevance := 0.0
			if topScore > 0 {
				relevance = c.score / topScore
			}
			penalty := 0.0
			if lambda < 1.0 {
				for _, p := range picked {
					if sim := req.Catalog.Similarity(c.track.ID, p.track.ID); sim > penalty {
						penalty = sim
					}
				}
			}
			mmr := lambda*relevance - (1-lambda)*penalty
			if bestIndex < 0 || mmr > bestMMR ||
				(mmr == bestMMR && c.track.ID < candidates[bestIndex].track.ID) {
				bestIndex, bestMMR = i, mmr
			}
		}
		if bestIndex < 0 {
			break
		}
		c := candidates[bestIndex]
		artistKey := c.track.ArtistID
		if artistKey == "" {
			artistKey = c.track.ID
		}
		perArtist[artistKey]++
		if c.track.AlbumID != "" {
			perAlbum[c.track.AlbumID]++
		}
		_, _, _, terms := req.Catalog.contributions(req.Profile, view, sims, seedSims, cooccurScores, c.track, seed, seeds, true)
		picked = append(picked, selected{track: c.track, terms: terms, score: c.score})
		candidates[bestIndex].score = -1
	}

	out := make([]Scored, 0, len(picked))
	for _, p := range picked {
		out = append(out, Scored{Track: p.track, Score: p.score, Contributions: p.terms})
	}
	if req.Exploration && e.shouldExplore(req, len(candidates)) && len(out) >= 5 {
		e.explore(req, out, candidates)
	}
	return out
}

// selectTopCandidates keeps the k best scored candidates without sorting the
// whole library. The relevance pool is only 120-240 items, so a bounded
// max-heap avoids an O(n log n) sort over 20,000 tracks on every Home shelf.
func selectTopCandidates(all []rankCandidate, k int) []rankCandidate {
	if k <= 0 || len(all) <= k {
		slices.SortFunc(all, rankCandidateOrder)
		return all
	}
	heap := make([]rankCandidate, 0, k+1)
	push := func(c rankCandidate) {
		heap = append(heap, c)
		i := len(heap) - 1
		for i > 0 {
			parent := (i - 1) / 2
			if !rankCandidateWorse(heap[i], heap[parent]) {
				break
			}
			heap[i], heap[parent] = heap[parent], heap[i]
			i = parent
		}
	}
	replaceRoot := func(c rankCandidate) {
		heap[0] = c
		i := 0
		for {
			left, right := 2*i+1, 2*i+2
			worst := i
			if left < len(heap) && rankCandidateWorse(heap[left], heap[worst]) {
				worst = left
			}
			if right < len(heap) && rankCandidateWorse(heap[right], heap[worst]) {
				worst = right
			}
			if worst == i {
				return
			}
			heap[i], heap[worst] = heap[worst], heap[i]
			i = worst
		}
	}
	for _, candidate := range all {
		switch {
		case len(heap) < k:
			push(candidate)
		case rankCandidateWorse(heap[0], candidate):
			replaceRoot(candidate)
		}
	}
	slices.SortFunc(heap, rankCandidateOrder)
	return heap
}

func rankCandidateOrder(a, b rankCandidate) int {
	if a.score != b.score {
		if a.score > b.score {
			return -1
		}
		return 1
	}
	switch {
	case a.track.ID < b.track.ID:
		return -1
	case a.track.ID > b.track.ID:
		return 1
	default:
		return 0
	}
}

// rankCandidateWorse reports whether a ranks after b: lower score, then a
// larger ID (the tie-break ordering is ascending ID).
func rankCandidateWorse(a, b rankCandidate) bool {
	if a.score != b.score {
		return a.score < b.score
	}
	return a.track.ID > b.track.ID
}

func hasSeedSignal(terms []Contribution) bool {
	for _, term := range terms {
		switch term.Code {
		case "baseline_prior":
			if term.Value >= 0.25 {
				return true
			}
		case "seed_similarity":
			if term.Value >= 0.05 {
				return true
			}
		case "seed_genre", "seed_album_artist", "seed_artist", "cooccurrence":
			if term.Value > 0 {
				return true
			}
		}
	}
	return false
}

func hasAnySignal(terms []Contribution) bool {
	for _, term := range terms {
		if term.Value > 0 && term.Text != "" {
			return true
		}
	}
	return false
}

// contributionWeight is the single table of ranks used by the hybrid. Every
// term is normalized to [0,1] before it is multiplied here. There are two
// tables because Home has no seed: inventing a seed term would be dishonest.
func contributionWeight(code string, hasSeed bool) float64 {
	if hasSeed {
		// Seed surfaces are transition predictions. The current six-term
		// scorer is the proven prior; profile and own-session co-occurrence
		// are deliberately small tie-breakers, not a replacement. Home is
		// where the stored taste profile carries most of the weight.
		switch code {
		case "baseline_prior":
			return 0.95
		case "seed_genre":
			return 0.005
		case "seed_era":
			return 0.005
		case "seed_album_artist":
			return 0.005
		case "seed_artist":
			return 0.005
		case "seed_similarity":
			return 0.02
		case "profile_similarity":
			return 0.02
		case "cooccurrence":
			return 0.03
		case "artist_affinity":
			return 0.005
		case "genre_affinity":
			return 0.005
		case "year_affinity":
			return 0.002
		case "album_affinity":
			return 0.005
		case "favorite":
			return 0.005
		case "completion":
			return 0.005
		case "novelty":
			return 0.04
		case "rediscovery":
			return 0.002
		case "skip_penalty":
			return -0.05
		case "repetition_penalty":
			return -0.05
		}
		return 0
	}
	switch code {
	case "profile_similarity":
		return 0.18
	case "cooccurrence":
		return 0.05
	case "artist_affinity":
		return 0.30
	case "genre_affinity":
		return 0.20
	case "year_affinity":
		return 0.01
	case "album_affinity":
		return 0.03
	case "favorite":
		return 0.05
	case "completion":
		return 0.03
	case "novelty":
		return 0.10
	case "rediscovery":
		return 0.05
	case "skip_penalty":
		return -0.12
	case "repetition_penalty":
		return -0.06
	}
	return 0
}

func (e *Engine) shouldExplore(req RankRequest, pool int) bool {
	if req.Limit < 5 || pool < 8 || e.cfg.Exploration <= 0 {
		return false
	}
	return e.random(req).Float64() < e.cfg.Exploration
}

// TopCandidates returns the strongest profile-scored track IDs without MMR.
// Home uses this once per profile version as a bounded candidate set, so the
// seed shelf does not rescore the whole library on every request.
func (e *Engine) TopCandidates(req RankRequest, limit int) []string {
	if req.Catalog == nil || req.Profile == nil || limit <= 0 {
		return nil
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	req.Now = now
	view := newProfileView(req.Profile, now, e.cfg.HalfLife)
	space := req.Catalog.profileSpace(view)
	sims := req.Catalog.profileSimilarities(view, space)
	seeds := view.recentSeeds(5)
	var cooccurScores map[string]float64
	if req.Profile.Cooccur != nil {
		cooccurScores = req.Profile.Cooccur.ScoresForSeeds(seeds)
	}
	candidates := make([]rankCandidate, 0, min(limit*4, len(req.Catalog.TrackIDs)))
	for _, id := range req.Catalog.TrackIDs {
		if req.Exclude[id] {
			continue
		}
		track := req.Catalog.Tracks[id]
		if track == nil {
			continue
		}
		if req.ExcludeAlbum != "" && track.AlbumID == req.ExcludeAlbum {
			continue
		}
		if req.Filter != nil && !req.Filter(track) {
			continue
		}
		score, hasAny, _, _ := req.Catalog.contributions(req.Profile, view, sims, nil, cooccurScores, track, nil, seeds, false)
		if score <= 0 || !hasAny {
			continue
		}
		candidates = append(candidates, rankCandidate{track: track, score: score})
	}
	candidates = selectTopCandidates(candidates, limit)
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, candidate.track.ID)
	}
	return out
}

// rankCandidate is one scored candidate retained through MMR so exploration
// can select from the genuine lower score band instead of an unrelated ID
// order.
type rankCandidate struct {
	track *Track
	score float64
}

// explore swaps the last slot for a bounded random candidate from the lower
// half of the scored candidate list. It never overrides the top relevance
// slots and never invents a reason: the item carries an explicit "Something
// different" contribution.
func (e *Engine) explore(req RankRequest, out []Scored, candidates []rankCandidate) {
	if len(candidates) < 8 {
		return
	}
	// Candidates are sorted by score descending. The lower half is the
	// documented exploration band; picked entries are marked at -1.
	start := len(candidates) / 2
	band := make([]rankCandidate, 0, len(candidates)-start)
	for _, candidate := range candidates[start:] {
		if candidate.score < 0 {
			continue
		}
		band = append(band, candidate)
	}
	if len(band) == 0 {
		return
	}
	local := e.random(req)
	for attempt := 0; attempt < 8; attempt++ {
		chosen := band[local.Intn(len(band))]
		selected := false
		for _, item := range out {
			if item.Track.ID == chosen.track.ID || item.Track.AlbumID == chosen.track.AlbumID ||
				(item.Track.ArtistID != "" && item.Track.ArtistID == chosen.track.ArtistID) {
				selected = true
				break
			}
		}
		if selected {
			continue
		}
		out[len(out)-1] = Scored{
			Track: chosen.track,
			Score: chosen.score,
			Contributions: []Contribution{{
				Code: "explore", Value: 0.01, Text: "Something different",
			}},
			Exploration: true,
		}
		return
	}
}

func (e *Engine) random(req RankRequest) *rand.Rand {
	seed := req.RandomSeed
	if seed == 0 {
		seed = hashString(req.Surface + "\x00" + req.SeedID + "\x00" + req.Now.Format("2006-01-02"))
		if req.Profile != nil {
			seed = hashString(req.Profile.UserID + "\x00" + req.Surface + "\x00" + req.Now.Format("2006-01-02"))
		}
	}
	if seed == 0 {
		seed = 1
	}
	return rand.New(rand.NewSource(seed))
}

func hashString(value string) int64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(value); i++ {
		h ^= uint64(value[i])
		h *= 1099511628211
	}
	return int64(h & math.MaxInt64)
}
