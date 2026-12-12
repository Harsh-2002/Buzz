package recs

import (
	"math"
	"time"
)

// Playlist suggestions: songs that fit a playlist and the person looking at
// it. The seed is the playlist's own visible tracks, summarised as a content
// centroid (the same TF-IDF space the other surfaces use), the artists and
// genres it already holds, and the caller's own co-listening graph. The
// caller's taste profile adds a personal term. No other account's profile,
// playlist taste, or history is read: the only inputs are the playlist's
// tracks as this account may see them and this account's own profile.

const (
	// playlistSeedSample bounds the centroid. A 500-track playlist is
	// summarised by 120 evenly spaced tracks; the centroid of a sample is
	// indistinguishable from the full one for ranking, and the cost no longer
	// grows with the playlist.
	playlistSeedSample = 120
	// playlistPool is the relevance pool MMR works over.
	playlistPool = 96

	// The playlist itself carries the ranking. The personal term is a small
	// tie-breaker: on the synthetic replay it measured no lift over the
	// playlist alone (see docs/ARCHITECTURE.md), because a listener's own
	// playlist already encodes their taste. It stays because it is the only
	// route for a skip, a favorite, or own-session co-listening to change the
	// order, and every suggestion it touches states why.
	playlistWeightCentroid = 0.46
	playlistWeightArtist   = 0.12
	playlistWeightGenre    = 0.10
	playlistWeightPersonal = 0.10
	// playlistWeightSkip is applied at full strength, outside the small
	// personal term, to the square of this song's skip evidence: one skip
	// barely moves it, repeated skips take it out of the list. A song a
	// listener keeps skipping must not be offered because it matches the
	// others in the playlist. Artist-level skips are left to the small term.
	playlistWeightSkip = 0.5
)

// PlaylistRequest is one request for playlist suggestions.
type PlaylistRequest struct {
	Catalog *Catalog
	// Profile is the caller's own stored profile. It may be nil, and it is
	// ignored when ContentOnly is set.
	Profile *Profile
	// SeedIDs are the playlist's tracks that this account can see, in
	// playlist order. IDs absent from Catalog are ignored, so a hidden track
	// can never seed or leak into a result.
	SeedIDs []string
	// Exclude holds extra IDs to withhold. SeedIDs are always withheld.
	Exclude map[string]bool

	Limit     int
	PerArtist int
	Now       time.Time
	// ContentOnly scores by the playlist alone: no profile, no co-listening.
	// It is the non-personal baseline for the replay harness.
	ContentOnly bool
}

// RankPlaylist returns diverse, explained suggestions for a playlist. The
// result is deterministic for a fixed catalog, profile, playlist, and clock;
// it uses no randomness and no exploration slot.
func (e *Engine) RankPlaylist(req PlaylistRequest) []Scored {
	cat := req.Catalog
	if cat == nil || req.Limit <= 0 {
		return nil
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if req.PerArtist <= 0 {
		req.PerArtist = 2
	}

	inPlaylist := make(map[string]bool, len(req.SeedIDs))
	seeds := make([]string, 0, len(req.SeedIDs))
	for _, id := range req.SeedIDs {
		if cat.Tracks[id] == nil || inPlaylist[id] {
			continue
		}
		inPlaylist[id] = true
		seeds = append(seeds, id)
	}
	if len(seeds) == 0 {
		return nil
	}
	sample := sampleEvenly(seeds, playlistSeedSample)

	// What the playlist already holds, over every seed (cheap counts).
	artistCount := make(map[string]int)
	genreCount := make(map[string]int)
	for _, id := range seeds {
		track := cat.Tracks[id]
		for _, artist := range trackArtists(track) {
			artistCount[artist]++
		}
		for _, genre := range trackGenres(cat, track) {
			genreCount[genre]++
		}
	}
	maxArtist, maxGenre := maxCount(artistCount), maxCount(genreCount)

	weights := make(map[string]float64, len(sample))
	for _, id := range sample {
		weights[id] = 1
	}
	centroid := cat.buildSpace(weights, 1)
	centroidSims := make(map[string]float64, len(cat.TrackIDs))
	if len(centroid) > 0 {
		for _, id := range cat.TrackIDs {
			if value := cat.VectorDot(id, centroid); value > 0 {
				centroidSims[id] = value
			}
		}
	}

	var (
		profile *Profile
		view    *profileView
		sims    map[string]float64
		cooccur map[string]float64
	)
	if !req.ContentOnly && req.Profile != nil {
		profile = req.Profile
		view = newProfileView(profile, now, e.cfg.HalfLife)
		sims = cat.profileSimilarities(view, cat.profileSpace(view))
		if profile.Cooccur != nil {
			cooccur = profile.Cooccur.ScoresForSeeds(sample)
		}
	}

	candidates := make([]rankCandidate, 0, 256)
	for _, id := range cat.TrackIDs {
		if inPlaylist[id] || req.Exclude[id] {
			continue
		}
		track := cat.Tracks[id]
		if track == nil {
			continue
		}
		cs := centroidSims[id]
		artist := presence(artistCount, trackArtists(track), maxArtist)
		genre := presence(genreCount, trackGenres(cat, track), maxGenre)
		personal, hasPersonal := 0.0, false
		if profile != nil {
			total, any, _, _ := cat.contributions(profile, view, sims, nil, cooccur, track, nil, sample, false)
			personal, hasPersonal = total, any
		}
		// A suggestion must relate to the playlist. A song that only fits the
		// listener's taste is a Home recommendation, not a fit for this list.
		related := cs >= 0.05 || artist > 0 || genre > 0 || cooccur[id] > 0
		if !related {
			continue
		}
		score := playlistWeightCentroid*cs + playlistWeightArtist*artist + playlistWeightGenre*genre
		if hasPersonal {
			score += playlistWeightPersonal * math.Max(-0.3, math.Min(1, personal))
		}
		if view != nil && (len(profile.Negatives) > 0 || len(profile.NegativeArtists) > 0) {
			skip := view.negative(id)
			score -= playlistWeightSkip * skip * skip
		}
		if score <= 0 {
			continue
		}
		candidates = append(candidates, rankCandidate{track: track, score: score})
	}
	if len(candidates) == 0 {
		return nil
	}
	pool := req.Limit * 8
	if pool < playlistPool {
		pool = playlistPool
	}
	candidates = selectTopCandidates(candidates, pool)

	lambda := e.cfg.MMRLambda
	picked := make([]*Track, 0, req.Limit)
	pickedScore := make([]float64, 0, req.Limit)
	perArtist := make(map[string]int)
	perAlbum := make(map[string]int)
	top := candidates[0].score
	for len(picked) < req.Limit {
		best, bestMMR := -1, math.Inf(-1)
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
			if c.track.AlbumID != "" && perAlbum[c.track.AlbumID] >= 2 {
				continue
			}
			penalty := 0.0
			for _, p := range picked {
				if sim := cat.Similarity(c.track.ID, p.ID); sim > penalty {
					penalty = sim
				}
			}
			mmr := lambda*(c.score/top) - (1-lambda)*penalty
			if best < 0 || mmr > bestMMR || (mmr == bestMMR && c.track.ID < candidates[best].track.ID) {
				best, bestMMR = i, mmr
			}
		}
		if best < 0 {
			break
		}
		c := candidates[best]
		artistKey := c.track.ArtistID
		if artistKey == "" {
			artistKey = c.track.ID
		}
		perArtist[artistKey]++
		if c.track.AlbumID != "" {
			perAlbum[c.track.AlbumID]++
		}
		picked = append(picked, c.track)
		pickedScore = append(pickedScore, c.score)
		candidates[best].score = -1
	}

	out := make([]Scored, 0, len(picked))
	for i, track := range picked {
		terms := playlistTerms(cat, track, centroidSims[track.ID], artistCount, genreCount, maxArtist, maxGenre)
		if profile != nil {
			_, _, _, personal := cat.contributions(profile, view, sims, nil, cooccur, track, nil, sample, true)
			terms = append(terms, personal...)
		}
		out = append(out, Scored{Track: track, Score: pickedScore[i], Contributions: terms})
	}
	return out
}

// playlistTerms are the explainable terms that come from the playlist itself.
// Every text states a fact the engine computed from the playlist's tracks.
func playlistTerms(cat *Catalog, track *Track, centroid float64, artistCount, genreCount map[string]int, maxArtist, maxGenre int) []Contribution {
	var out []Contribution
	if centroid >= 0.05 {
		text := ""
		if centroid >= 0.2 {
			text = "Similar to songs in this playlist"
		}
		out = append(out, Contribution{Code: "playlist_similarity", Value: clamp01(centroid), Text: text})
	}
	if best, id := presenceID(artistCount, trackArtists(track), maxArtist); best > 0 {
		text := "Same artist as songs in this playlist"
		if name := cat.ArtistName(id); name != "" {
			text = "More from " + name
		}
		out = append(out, Contribution{Code: "playlist_artist", Value: best, Text: text})
	}
	if best, id := presenceID(genreCount, trackGenres(cat, track), maxGenre); best > 0 {
		text := "Shares a genre with this playlist"
		if name := cat.GenreName(id); name != "" {
			text = "Shared genre: " + name
		}
		out = append(out, Contribution{Code: "playlist_genre", Value: best, Text: text})
	}
	return out
}

func trackArtists(track *Track) []string {
	if track == nil {
		return nil
	}
	if len(track.ArtistIDs) > 0 {
		return track.ArtistIDs
	}
	if track.ArtistID != "" {
		return []string{track.ArtistID}
	}
	return nil
}

func trackGenres(cat *Catalog, track *Track) []string {
	if track == nil {
		return nil
	}
	if len(track.GenreIDs) > 0 {
		return track.GenreIDs
	}
	return cat.AlbumGenreIDs(track.AlbumID)
}

func maxCount(m map[string]int) int {
	max := 0
	for _, v := range m {
		if v > max {
			max = v
		}
	}
	return max
}

func presence(counts map[string]int, ids []string, max int) float64 {
	value, _ := presenceID(counts, ids, max)
	return value
}

// presenceID returns the strongest share of the playlist that any of ids
// holds, normalised by the largest share, and the id that gave it.
func presenceID(counts map[string]int, ids []string, max int) (float64, string) {
	if max <= 0 {
		return 0, ""
	}
	best, bestID := 0, ""
	for _, id := range ids {
		if n := counts[id]; n > best || (n == best && n > 0 && id < bestID) {
			best, bestID = n, id
		}
	}
	return float64(best) / float64(max), bestID
}

// sampleEvenly keeps at most limit ids, evenly spaced and in order. It is
// deterministic, so the same playlist always yields the same centroid.
func sampleEvenly(ids []string, limit int) []string {
	if limit <= 0 || len(ids) <= limit {
		return ids
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, ids[i*len(ids)/limit])
	}
	return out
}
