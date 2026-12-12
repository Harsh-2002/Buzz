package recs

import (
	"math"
	"time"
)

// Engine is the stateless scorer. Profiles and catalogs are passed in so a
// caller can hot-swap a rebuilt profile without locking the request path.
type Engine struct {
	cfg Config
}

// NewEngine returns a validated engine.
func NewEngine(cfg Config) *Engine { return &Engine{cfg: NormalizeConfig(cfg)} }

// Config returns the normalized configuration.
func (e *Engine) Config() Config { return e.cfg }

// contributions computes every explainable term for one candidate. It is the
// only place that decides what the engine is allowed to claim in the API.
func (c *Catalog) contributions(profile *Profile, view *profileView, sims map[string]float64, seedSims map[string]float64, coopcur map[string]float64, track *Track, seed *Track, seeds []string, collect bool) (float64, bool, bool, []Contribution) {
	if track == nil {
		return 0, false, false, nil
	}
	total := 0.0
	hasAny := false
	hasSeed := false
	var out []Contribution
	if collect {
		out = make([]Contribution, 0, 10)
	}
	add := func(code string, value float64, text string) {
		if value <= 0.0005 {
			return
		}
		value = clamp01(value)
		total += value * contributionWeight(code, seed != nil)
		hasAny = true
		switch code {
		case "baseline_prior":
			if value >= 0.25 {
				hasSeed = true
			}
		case "seed_similarity":
			if value >= 0.05 {
				hasSeed = true
			}
		case "seed_genre", "seed_album_artist", "seed_artist", "cooccurrence":
			hasSeed = true
		}
		if collect {
			out = append(out, Contribution{Code: code, Value: value, Text: text})
		}
	}
	negative := func(code string, value float64) {
		if value <= 0.0005 {
			return
		}
		value = clamp01(value)
		total -= value * -contributionWeight(code, seed != nil)
		if collect {
			out = append(out, Contribution{Code: code, Value: -value})
		}
	}

	// The profile projected into content space. This is the single strongest
	// Home term and a strong seed-request term.
	profileSim := sims[track.ID]
	if profileSim > 0 {
		text := ""
		if collect && profile != nil {
			switch {
			case profile.PlayCount > 0:
				text = "Fits your listening"
			case len(profile.FavoriteItems) > 0:
				text = "Fits your favorites"
			}
		}
		add("profile_similarity", profileSim, text)
	}

	favorite := c.Favorite(track.ID)
	favoriteValue := 0.0
	if favorite {
		favoriteValue = 1
	}
	var plays int
	var lastPlayed time.Time
	completion := 0.0
	if profile != nil {
		plays = profile.Plays(track.ID)
		lastPlayed = profile.LastPlayed(track.ID)
		if plays > 0 {
			completion = profile.CompletionOf(track.ID)
		}
	}

	seedSim := 0.0
	seedFactText := ""
	if seed != nil && seed.ID != track.ID {
		seedSim = seedSims[track.ID]
		seedGenres := seed.GenreIDs
		if len(seedGenres) == 0 {
			seedGenres = c.AlbumGenreIDs(seed.AlbumID)
		}
		candidateGenres := track.GenreIDs
		if len(candidateGenres) == 0 {
			candidateGenres = c.AlbumGenreIDs(track.AlbumID)
		}
		genre := genreOverlap(seedGenres, candidateGenres)
		era := eraProximity(c.seedYear(seed), c.trackYear(track))
		albumArtist := 0.0
		if seed.AlbumArtistID != "" && seed.AlbumArtistID == track.AlbumArtistID {
			albumArtist = 1
		}
		trackArtist := 0.0
		if sharesArtist(seed, track) {
			trackArtist = 1
		}
		if profile != nil {
			prior := 0.40*genre + 0.20*era + 0.15*albumArtist + 0.10*trackArtist +
				0.10*favoriteValue + 0.05*completion
			add("baseline_prior", clamp01(prior/0.9), "")
		}
		if genre > 0 {
			text := ""
			if collect {
				if name := c.sharedGenreName(seed, track); name != "" {
					text = "Shared genre: " + name
				} else {
					text = "Shares a genre with this track"
				}
				seedFactText = text
			}
			add("seed_genre", genre, text)
		}
		if era > 0 {
			text := ""
			if collect && era >= 0.8 {
				text = "Same era"
				seedFactText = "Same era"
			}
			add("seed_era", era, text)
		}
		if albumArtist > 0 {
			text := ""
			if collect {
				text = "Same album artist"
				seedFactText = text
			}
			add("seed_album_artist", albumArtist, text)
		}
		if trackArtist > 0 {
			text := ""
			if collect {
				text = "Same artist"
				seedFactText = text
			}
			add("seed_artist", trackArtist, text)
		}
		if seedSim > 0 {
			text := ""
			if collect && seedFactText == "" && seedSim >= 0.15 {
				text = "Similar to “" + seed.Title + "”"
			}
			add("seed_similarity", seedSim, text)
		}
	}
	if view != nil && view.profile != nil {
		artistID := track.ArtistID
		artistRaw := view.artistRaw(artistID)
		for _, id := range track.ArtistIDs {
			if id != artistID {
				if value := view.artistRaw(id); value > artistRaw {
					artistID, artistRaw = id, value
				}
			}
		}
		if track.AlbumArtistID != artistID {
			if value := view.artistRaw(track.AlbumArtistID); value > artistRaw {
				artistID, artistRaw = track.AlbumArtistID, value
			}
		}
		artistValue := math.Sqrt(artistRaw)
		if artistValue > 0 {
			text := ""
			if collect {
				text = "One of your artists"
				if profile.ArtistPlays[artistID] > 0 {
					text = "Because you play " + c.ArtistName(artistID)
					if text == "Because you play " {
						text = "Because you play this artist"
					}
				}
			}
			add("artist_affinity", artistValue, text)
		}

		genreID, genreRaw := "", 0.0
		for _, id := range track.GenreIDs {
			if value := view.genreRaw(id); value > genreRaw {
				genreID, genreRaw = id, value
			}
		}
		if genreRaw == 0 && track.AlbumID != "" {
			for _, id := range c.AlbumGenreIDs(track.AlbumID) {
				if value := view.genreRaw(id); value > genreRaw {
					genreID, genreRaw = id, value
				}
			}
		}
		genreValue := math.Sqrt(genreRaw)
		if genreValue > 0 {
			text := ""
			if collect {
				text = "In a genre you listen to"
				if name := c.GenreName(genreID); name != "" {
					text = "You often play " + name
				}
			}
			add("genre_affinity", genreValue, text)
		}

		if value := view.album(track.AlbumID); value > 0 {
			text := ""
			if collect {
				text = "From an album you play"
			}
			add("album_affinity", value, text)
		}
		if value := c.yearAffinity(view, track); value > 0 {
			text := ""
			if collect {
				text = yearText(c, track)
			}
			add("year_affinity", value, text)
		}
		if completion > 0 {
			text := ""
			if collect {
				text = "You usually finish this"
				if profile.OftenPlayedThrough(track.ID) {
					text = "Often played through"
				}
			}
			add("completion", completion, text)
		}
		if !lastPlayed.IsZero() {
			age := view.now.Sub(lastPlayed)
			if age > 90*24*time.Hour && profile.ItemAffinity(track.ID) > 0.15 {
				text := ""
				if collect {
					text = "Not played in " + monthsText(age) + " months"
				}
				add("rediscovery", 1, text)
			}
		}
	}

	if favorite {
		text := ""
		if collect {
			text = "In your favorites"
		}
		add("favorite", 1, text)
	}
	if profile == nil || plays == 0 {
		text := ""
		if collect {
			text = "New to you"
		}
		add("novelty", 1, text)
	}
	if cooccur := coopcur[track.ID]; cooccur > 0 {
		text := ""
		if collect {
			text = "Played in the same session"
			if profile != nil && profile.Cooccur.Count(seeds, track.ID) >= 2 {
				text = "Often played together"
			}
		}
		add("cooccurrence", cooccur, text)
	}
	if view != nil {
		if profile != nil && (len(profile.Negatives) > 0 || len(profile.NegativeArtists) > 0) {
			penalty := view.negative(track.ID)
			if artistPenalty := view.negativeArtist(track.ArtistID); artistPenalty > penalty {
				penalty = artistPenalty
			}
			negative("skip_penalty", penalty)
		}
		if !lastPlayed.IsZero() && view.now.Sub(lastPlayed) < 7*24*time.Hour {
			negative("repetition_penalty", 1)
		}
	}
	return total, hasAny, hasSeed, out
}

func (c *Catalog) seedYear(track *Track) int {
	if year := c.AlbumYear(track.AlbumID); year > 0 {
		return year
	}
	return track.Year
}

func (c *Catalog) trackYear(track *Track) int {
	if track.Year > 0 {
		return track.Year
	}
	return c.AlbumYear(track.AlbumID)
}

func (c *Catalog) yearAffinity(view *profileView, track *Track) float64 {
	year := c.AlbumYear(track.AlbumID)
	if year == 0 {
		year = track.Year
	}
	if year == 0 || view == nil {
		return 0
	}
	return view.year(year / 10 * 10)
}

func yearText(c *Catalog, track *Track) string {
	year := c.AlbumYear(track.AlbumID)
	if year == 0 {
		year = track.Year
	}
	if year == 0 {
		return ""
	}
	return "From the " + itoa(year/10*10) + "s"
}

func monthsText(age time.Duration) string {
	months := int(age.Hours() / (24 * 30))
	if months < 3 {
		months = 3
	}
	return itoa(months)
}

func sharesArtist(a, b *Track) bool {
	if a == nil || b == nil {
		return false
	}
	if a.ArtistID != "" && a.ArtistID == b.ArtistID {
		return true
	}
	for _, id := range a.ArtistIDs {
		for _, other := range b.ArtistIDs {
			if id == other {
				return true
			}
		}
	}
	return a.AlbumArtistID != "" && a.AlbumArtistID == b.AlbumArtistID
}

func sameEra(c *Catalog, a, b *Track) bool {
	ay := c.AlbumYear(a.AlbumID)
	by := c.AlbumYear(b.AlbumID)
	if ay == 0 {
		ay = a.Year
	}
	if by == 0 {
		by = b.Year
	}
	if ay == 0 || by == 0 {
		return false
	}
	diff := ay - by
	if diff < 0 {
		diff = -diff
	}
	return diff <= 3
}

func (c *Catalog) sharedGenreName(a, b *Track) string {
	for _, id := range a.GenreIDs {
		for _, other := range b.GenreIDs {
			if id == other {
				if name := c.GenreName(id); name != "" {
					return name
				}
			}
		}
	}
	// Missing track genres are common; the album genre is a legitimate
	// fallback for an explanation only when it actually exists.
	for _, id := range c.AlbumGenreIDs(a.AlbumID) {
		for _, other := range b.GenreIDs {
			if id == other {
				if name := c.GenreName(id); name != "" {
					return name
				}
			}
		}
	}
	return ""
}

func cooccurScore(profile *Profile, seeds []string, candidate string) float64 {
	if profile == nil || profile.Cooccur == nil {
		return 0
	}
	return profile.Cooccur.Score(seeds, candidate)
}

// RankSimilar is a convenience wrapper for the API's seed surfaces.
func (e *Engine) RankSimilar(req RankRequest) []Scored {
	req.Surface = "similar"
	return e.Rank(req)
}

// RankHome is a convenience wrapper for profile-only Home slots.
func (e *Engine) RankHome(req RankRequest) []Scored {
	req.Surface = "home"
	return e.Rank(req)
}

// TopArtists is exposed through the engine so the API does not duplicate the
// decay clock.
func (e *Engine) TopArtists(profile *Profile, now time.Time, limit int) []ArtistScore {
	return profile.TopArtists(now, limit)
}
