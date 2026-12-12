package recs

import (
	"math"
	"sort"
	"time"
)

// TrackStat is the minimal aggregate the old seed scorer used.
type TrackStat struct {
	Starts    int
	Completes int
}

// BaselineOptions toggles the defects the hybrid phase fixes. The zero value
// reproduces the pre-hybrid engine exactly, which is what the replay harness
// measures. Production's heuristic fallback sets all three to true.
type BaselineOptions struct {
	TrackSeedGenres bool
	RemoveHardGate  bool
	RepeatEvidence  bool
}

// BaselineSeedRank is a faithful reimplementation of the original seed
// scorer: 0.40 genre + 0.20 era + 0.15 album artist + 0.10 track artist +
// 0.10 favorite + 0.05 completion, with a hard genre/artist gate and 2-per-
// artist/1-per-album caps. It exists for the harness and the explicit
// heuristic fallback; the hybrid ranker does not use it.
func BaselineSeedRank(cat *Catalog, seedID string, excluded map[string]bool, stats map[string]TrackStat, limit int, opts BaselineOptions) []Scored {
	if cat == nil || limit <= 0 {
		return nil
	}
	seed := cat.Tracks[seedID]
	if seed == nil {
		return nil
	}
	seedGenres := seed.GenreIDs
	seedYear := seed.Year
	if opts.TrackSeedGenres {
		// Track genres first; the album is only a fallback when the track has
		// none. This is the compilation and multi-genre fix.
		if len(seedGenres) == 0 {
			seedGenres = cat.AlbumGenreIDs(seed.AlbumID)
		}
		if seedYear == 0 {
			seedYear = cat.AlbumYear(seed.AlbumID)
		}
	} else {
		if albumGenres := cat.AlbumGenreIDs(seed.AlbumID); len(albumGenres) > 0 {
			seedGenres = albumGenres
		}
		if year := cat.AlbumYear(seed.AlbumID); year > 0 {
			seedYear = year
		}
	}
	type candidate struct {
		track         *Track
		score         float64
		genreScore    float64
		albumArtist   float64
		trackArtist   float64
		favorite      float64
		completion    float64
		playedThrough bool
		unheard       bool
		sharedGenre   string
	}
	items := make([]candidate, 0, len(cat.TrackIDs))
	for _, id := range cat.TrackIDs {
		track := cat.Tracks[id]
		if id == seedID || excluded[id] {
			continue
		}
		if seed.AlbumID != "" && track.AlbumID == seed.AlbumID {
			continue
		}
		genreScore := genreOverlap(seedGenres, track.GenreIDs)
		sameAlbumArtist := 0.0
		if seed.AlbumArtistID != "" && track.AlbumArtistID == seed.AlbumArtistID {
			sameAlbumArtist = 1
		}
		sharedTrackArtist := 0.0
		for _, id := range seed.ArtistIDs {
			for _, other := range track.ArtistIDs {
				if id == other {
					sharedTrackArtist = 1
					break
				}
			}
		}
		if !opts.RemoveHardGate && genreScore == 0 && sameAlbumArtist == 0 && sharedTrackArtist == 0 {
			continue
		}
		era := eraProximity(seedYear, track.Year)
		favorite := 0.0
		if cat.Favorite(track.ID) {
			favorite = 1
		}
		completion := 0.5
		playedThrough := false
		unheard := true
		if stat, ok := stats[id]; ok {
			switch {
			case stat.Starts > 0:
				unheard = false
				completion = math.Min(1, float64(stat.Completes)/float64(stat.Starts))
				if opts.RepeatEvidence {
					playedThrough = stat.Completes >= 2 && completion >= 0.5
				} else {
					playedThrough = stat.Completes > 0 && completion >= 0.5
				}
			case stat.Completes > 0:
				unheard = false
				if opts.RepeatEvidence {
					playedThrough = stat.Completes >= 2
				} else {
					playedThrough = true
				}
			}
		} else {
			completion = 0
		}
		score := 0.40*genreScore + 0.20*era + 0.15*sameAlbumArtist + 0.10*sharedTrackArtist + 0.10*favorite + 0.05*completion
		items = append(items, candidate{
			track: track, score: score, genreScore: genreScore, albumArtist: sameAlbumArtist,
			trackArtist: sharedTrackArtist, favorite: favorite, completion: completion,
			playedThrough: playedThrough, unheard: unheard,
			sharedGenre: sharedGenreName(cat, seedGenres, track.GenreIDs),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		if items[i].unheard != items[j].unheard {
			return items[i].unheard
		}
		return items[i].track.ID < items[j].track.ID
	})
	perArtist := make(map[string]int)
	seenAlbums := make(map[string]bool)
	out := make([]Scored, 0, limit)
	for _, item := range items {
		if len(out) >= limit {
			break
		}
		artistID := item.track.ArtistID
		if artistID == "" {
			artistID = item.track.ID
		}
		if perArtist[artistID] >= 2 {
			continue
		}
		if item.track.AlbumID != "" && seenAlbums[item.track.AlbumID] {
			continue
		}
		contributions := make([]Contribution, 0, 4)
		if item.sharedGenre != "" {
			contributions = append(contributions, Contribution{Code: "seed_genre", Value: item.genreScore, Text: "Shared genre: " + item.sharedGenre})
		}
		if item.albumArtist > 0 || item.trackArtist > 0 {
			contributions = append(contributions, Contribution{Code: "seed_artist", Value: 1, Text: "Same artist"})
		}
		if item.favorite > 0 {
			contributions = append(contributions, Contribution{Code: "favorite", Value: 1, Text: "In your favorites"})
		}
		if item.playedThrough {
			contributions = append(contributions, Contribution{Code: "completion", Value: item.completion, Text: "Often played through"})
		}
		if len(contributions) == 0 {
			continue
		}
		perArtist[artistID]++
		if item.track.AlbumID != "" {
			seenAlbums[item.track.AlbumID] = true
		}
		out = append(out, Scored{Track: item.track, Score: item.score, Contributions: contributions})
	}
	return out
}

func genreOverlap(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	intersection := 0
	for _, id := range a {
		for _, other := range b {
			if id == other {
				intersection++
				break
			}
		}
	}
	if intersection == 0 {
		return 0
	}
	return float64(intersection) / float64(len(a)+len(b)-intersection)
}

func sharedGenreName(cat *Catalog, a, b []string) string {
	for _, id := range a {
		for _, other := range b {
			if id == other {
				return cat.GenreName(id)
			}
		}
	}
	return ""
}

func eraProximity(seedYear, year int) float64 {
	if seedYear <= 0 || year <= 0 {
		return 0.35
	}
	distance := seedYear - year
	if distance < 0 {
		distance = -distance
	}
	if distance <= 3 {
		return 1
	}
	if distance >= 15 {
		return 0
	}
	return 1 - float64(distance-3)/12
}

// PopularityRank is a competent non-personal baseline for Home replay.
func PopularityRank(cat *Catalog, excluded map[string]bool, limit int) []Scored {
	if cat == nil || limit <= 0 {
		return nil
	}
	type row struct {
		track *Track
		score float64
	}
	rows := make([]row, 0, len(cat.TrackIDs))
	for _, id := range cat.TrackIDs {
		if excluded[id] {
			continue
		}
		rows = append(rows, row{cat.Tracks[id], cat.Popularity(id)})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].score != rows[j].score {
			return rows[i].score > rows[j].score
		}
		return rows[i].track.ID < rows[j].track.ID
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]Scored, 0, len(rows))
	for _, r := range rows {
		out = append(out, Scored{Track: r.track, Score: r.score,
			Contributions: []Contribution{{Code: "popularity", Value: r.score, Text: "Popular in your library"}}})
	}
	return out
}

// CurrentHomeRank approximates the pre-hybrid Home affinity shelf: it takes
// the most-completed artist, finds other artists sharing any genre, sorts
// those artists by ID, and takes each one's newest album. It then fills the
// remaining slots with recently added tracks. This is the surface the old
// engine actually had, not an invented straw man.
func CurrentHomeRank(cat *Catalog, training []Event, limit int) []Scored {
	if cat == nil || limit <= 0 {
		return nil
	}
	completes := make(map[string]int)
	for _, e := range training {
		if e.Event != "complete" {
			continue
		}
		if track := cat.Tracks[e.TrackID]; track != nil {
			completes[track.ArtistID]++
		}
	}
	type artistPlay struct {
		id    string
		plays int
	}
	ranked := make([]artistPlay, 0, len(completes))
	for id, plays := range completes {
		ranked = append(ranked, artistPlay{id, plays})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].plays != ranked[j].plays {
			return ranked[i].plays > ranked[j].plays
		}
		return ranked[i].id < ranked[j].id
	})
	out := make([]Scored, 0, limit)
	seenTrack := make(map[string]bool)
	seenAlbum := make(map[string]bool)
	perArtist := make(map[string]int)
	add := func(track *Track, reason string) {
		if track == nil || len(out) >= limit || seenTrack[track.ID] {
			return
		}
		artist := track.ArtistID
		if artist == "" {
			artist = track.ID
		}
		if perArtist[artist] >= 2 || (track.AlbumID != "" && seenAlbum[track.AlbumID]) {
			return
		}
		seenTrack[track.ID] = true
		if track.AlbumID != "" {
			seenAlbum[track.AlbumID] = true
		}
		perArtist[artist]++
		out = append(out, Scored{Track: track, Score: 1, Contributions: []Contribution{{Code: "because_artist", Value: 1, Text: reason}}})
	}
	if len(ranked) > 0 {
		top := ranked[0].id
		topGenres := make(map[string]bool)
		for _, id := range cat.TrackIDs {
			t := cat.Tracks[id]
			if t.ArtistID != top {
				continue
			}
			for _, g := range t.GenreIDs {
				topGenres[g] = true
			}
		}
		adjacent := make([]string, 0)
		for _, id := range cat.TrackIDs {
			t := cat.Tracks[id]
			if t.ArtistID == top {
				continue
			}
			for _, g := range t.GenreIDs {
				if topGenres[g] {
					adjacent = append(adjacent, t.ArtistID)
					break
				}
			}
		}
		sort.Strings(adjacent)
		for _, artist := range adjacent {
			var newest *Track
			for _, id := range cat.TrackIDs {
				t := cat.Tracks[id]
				if t.ArtistID != artist || t.AlbumID == "" {
					continue
				}
				if newest == nil || t.AddedAt.After(newest.AddedAt) {
					newest = t
				}
			}
			add(newest, "Because you played "+cat.ArtistName(top))
			if len(out) >= limit {
				break
			}
		}
	}
	// Fill with recently added catalog order.
	recent := append([]*Track(nil), cat.TrackIDsSlice()...)
	sort.SliceStable(recent, func(i, j int) bool {
		if !recent[i].AddedAt.Equal(recent[j].AddedAt) {
			return recent[i].AddedAt.After(recent[j].AddedAt)
		}
		return recent[i].ID < recent[j].ID
	})
	for _, t := range recent {
		add(t, "New in your library")
		if len(out) >= limit {
			break
		}
	}
	return out
}

// TrackIDsSlice returns tracks in deterministic catalog order.
func (c *Catalog) TrackIDsSlice() []*Track {
	out := make([]*Track, 0, len(c.TrackIDs))
	for _, id := range c.TrackIDs {
		out = append(out, c.Tracks[id])
	}
	return out
}

// CurrentHomeRankProfile is the pre-hybrid Home shelf with the profile's top
// artist as its only personal input. It uses adjacent-artist albums, then
// recently added filler, and never the profile's own ranking.
func CurrentHomeRankProfile(cat *Catalog, profile *Profile, exclude map[string]bool, now time.Time, limit int) []Scored {
	return currentHomeRank(cat, profile, exclude, now, limit, true)
}

// CurrentHomeAffinityRank is the affinity shelf alone: the most-played
// artist's genre neighbours, newest album first, without the recent-added
// filler. It is the current engine's personalization quality, isolated from
// the non-personal filler shelf.
func CurrentHomeAffinityRank(cat *Catalog, profile *Profile, exclude map[string]bool, now time.Time, limit int) []Scored {
	return currentHomeRank(cat, profile, exclude, now, limit, false)
}

func currentHomeRank(cat *Catalog, profile *Profile, exclude map[string]bool, now time.Time, limit int, filler bool) []Scored {
	if cat == nil || limit <= 0 {
		return nil
	}
	out := make([]Scored, 0, limit)
	seenTrack := make(map[string]bool)
	seenAlbum := make(map[string]bool)
	perArtist := make(map[string]int)
	add := func(track *Track, reason string) {
		if track == nil || len(out) >= limit || seenTrack[track.ID] || exclude[track.ID] {
			return
		}
		artist := track.ArtistID
		if artist == "" {
			artist = track.ID
		}
		if perArtist[artist] >= 2 || (track.AlbumID != "" && seenAlbum[track.AlbumID]) {
			return
		}
		seenTrack[track.ID] = true
		if track.AlbumID != "" {
			seenAlbum[track.AlbumID] = true
		}
		perArtist[artist]++
		out = append(out, Scored{Track: track, Score: 1, Contributions: []Contribution{{Code: "because_artist", Value: 1, Text: reason}}})
	}
	top := ""
	if profile != nil {
		// The current Because-you-played shelf counts completes in the last
		// 30 days. Match that exactly rather than using the hybrid affinity.
		best := 0
		for id, count := range profile.ArtistCompletes30 {
			if count > best || (count == best && (top == "" || id < top)) {
				top, best = id, count
			}
		}
		if top == "" {
			if artists := profile.TopArtists(now, 1); len(artists) > 0 {
				top = artists[0].ID
			}
		}
	}
	if top != "" {
		topGenres := make(map[string]bool)
		for _, id := range cat.TrackIDs {
			t := cat.Tracks[id]
			if t.ArtistID != top {
				continue
			}
			for _, g := range t.GenreIDs {
				topGenres[g] = true
			}
		}
		adjacent := make([]string, 0)
		seenArtist := make(map[string]bool)
		for _, id := range cat.TrackIDs {
			t := cat.Tracks[id]
			if t.ArtistID == top || seenArtist[t.ArtistID] {
				continue
			}
			for _, g := range t.GenreIDs {
				if topGenres[g] {
					adjacent = append(adjacent, t.ArtistID)
					seenArtist[t.ArtistID] = true
					break
				}
			}
		}
		sort.Strings(adjacent)
		for _, artist := range adjacent {
			best := (*Track)(nil)
			for _, id := range cat.TrackIDs {
				t := cat.Tracks[id]
				if t.ArtistID != artist || exclude[t.ID] {
					continue
				}
				if best == nil || t.AddedAt.After(best.AddedAt) || (t.AddedAt.Equal(best.AddedAt) && t.ID < best.ID) {
					best = t
				}
			}
			add(best, "Because you played "+cat.ArtistName(top))
		}
	}
	if filler {
		recent := append([]*Track(nil), cat.TrackIDsSlice()...)
		sort.SliceStable(recent, func(i, j int) bool {
			if !recent[i].AddedAt.Equal(recent[j].AddedAt) {
				return recent[i].AddedAt.After(recent[j].AddedAt)
			}
			return recent[i].ID < recent[j].ID
		})
		for _, t := range recent {
			add(t, "New in your library")
		}
	}
	return out
}

// Fuse combines a seed-led base ranking with a personalized ranking by
// reciprocal-rank fusion. The base list keeps the proven ordering; the
// personal list can only lift items it ranks strongly. It is the safe bridge
// for similar/next while Home uses the full profile ranker.
func Fuse(base, personal []Scored, limit int) []Scored {
	if limit <= 0 {
		return nil
	}
	type entry struct {
		item     Scored
		score    float64
		baseRank int
		persRank int
	}
	items := make(map[string]*entry, len(base)+len(personal))
	for i, item := range base {
		if item.Track == nil {
			continue
		}
		e := items[item.Track.ID]
		if e == nil {
			e = &entry{item: item, baseRank: i + 1, persRank: 1 << 20}
			items[item.Track.ID] = e
		}
	}
	for i, item := range personal {
		if item.Track == nil {
			continue
		}
		e := items[item.Track.ID]
		if e == nil {
			e = &entry{item: item, baseRank: 1 << 20, persRank: i + 1}
			items[item.Track.ID] = e
			continue
		}
		e.persRank = i + 1
		if len(item.Contributions) > 0 {
			e.item.Contributions = item.Contributions
		}
	}
	for _, e := range items {
		baseScore := 0.0
		if e.baseRank < 1<<20 {
			baseScore = 0.98 / (60 + float64(e.baseRank))
		}
		personalScore := 0.0
		if e.persRank < 1<<20 {
			personalScore = 0.02 / (60 + float64(e.persRank))
		}
		e.score = baseScore + personalScore
	}
	ordered := make([]*entry, 0, len(items))
	for _, e := range items {
		ordered = append(ordered, e)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		return ordered[i].item.Track.ID < ordered[j].item.Track.ID
	})
	// Keep the proven seed top five fixed. Profile can reorder the tail and
	// lift a strong personal match from 6–20, but it cannot displace a
	// baseline top hit with a weaker personal one.
	out := make([]Scored, 0, limit)
	chosen := make(map[string]bool)
	perArtist := make(map[string]int)
	perAlbum := make(map[string]bool)
	accept := func(item Scored) bool {
		if item.Track == nil || chosen[item.Track.ID] {
			return false
		}
		artist := item.Track.ArtistID
		if artist == "" {
			artist = item.Track.ID
		}
		if perArtist[artist] >= 2 {
			return false
		}
		if item.Track.AlbumID != "" && perAlbum[item.Track.AlbumID] {
			return false
		}
		chosen[item.Track.ID] = true
		perArtist[artist]++
		if item.Track.AlbumID != "" {
			perAlbum[item.Track.AlbumID] = true
		}
		return true
	}
	fixed := 5
	if fixed > limit {
		fixed = limit
	}
	for i := 0; i < fixed && i < len(base); i++ {
		if accept(base[i]) {
			out = append(out, base[i])
		}
	}
	for _, e := range ordered {
		if len(out) >= limit {
			break
		}
		item := e.item
		item.Score = e.score
		if accept(item) {
			out = append(out, item)
		}
	}
	return out
}
