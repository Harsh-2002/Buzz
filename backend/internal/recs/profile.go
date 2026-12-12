package recs

import (
	"encoding/json"
	"math"
	"sort"
	"time"
)

// Profile is the stored, decaying per-user taste state. Items, artists, albums,
// genres, scripts, and years are positive affinities in [0,1] relative to the
// user's strongest signal. Negatives are separate so a single skip cannot
// erase a long positive history.
type Profile struct {
	UserID             string    `json:"userId"`
	Version            int64     `json:"version"`
	BuiltAt            time.Time `json:"builtAt"`
	CatalogFingerprint string    `json:"catalogFingerprint"`
	HalfLifeDays       float64   `json:"halfLifeDays"`

	Items           map[string]float64 `json:"items,omitempty"`
	Artists         map[string]float64 `json:"artists,omitempty"`
	Albums          map[string]float64 `json:"albums,omitempty"`
	Genres          map[string]float64 `json:"genres,omitempty"`
	Scripts         map[string]float64 `json:"scripts,omitempty"`
	Years           map[int]float64    `json:"years,omitempty"`
	Negatives       map[string]float64 `json:"negatives,omitempty"`
	NegativeArtists map[string]float64 `json:"negativeArtists,omitempty"`

	Completion    map[string]float64   `json:"completion,omitempty"`
	Starts        map[string]int       `json:"starts,omitempty"`
	Completes     map[string]int       `json:"completes,omitempty"`
	Skips         map[string]int       `json:"skips,omitempty"`
	LastStarted   map[string]time.Time `json:"lastStarted,omitempty"`
	LastCompleted map[string]time.Time `json:"lastCompleted,omitempty"`
	LastSkipped   map[string]time.Time `json:"lastSkipped,omitempty"`

	FavoriteItems     map[string]bool `json:"favoriteItems,omitempty"`
	FeedbackKeys      map[string]bool `json:"feedbackKeys,omitempty"`
	ArtistPlays       map[string]int  `json:"artistPlays,omitempty"`
	GenrePlays        map[string]int  `json:"genrePlays,omitempty"`
	ArtistCompletes30 map[string]int  `json:"artistCompletes30,omitempty"`
	ArtistPlays30     map[string]int  `json:"artistPlays30,omitempty"`
	GenrePlays30      map[string]int  `json:"genrePlays30,omitempty"`

	RecentItems  []string    `json:"recentItems,omitempty"`
	RecentAt     []time.Time `json:"recentAt,omitempty"`
	SessionItems []string    `json:"sessionItems,omitempty"`
	SessionAt    []time.Time `json:"sessionAt,omitempty"`

	Space       map[string]float64 `json:"space,omitempty"`
	Cooccur     *Cooccur           `json:"cooccur,omitempty"`
	LastEventAt time.Time          `json:"lastEventAt"`
	// HistorySeq is the highest history insertion order the profile has
	// counted. An event above it whose timestamp is not newer than LastEventAt
	// is a late (backfilled or offline-flushed) event: the incremental path
	// would skip it forever, so the update falls back to a full rebuild.
	HistorySeq    int64 `json:"historySeq,omitempty"`
	PlayCount     int   `json:"playCount"`
	PositiveCount int   `json:"positiveCount"`
	SkipCount     int   `json:"skipCount"`
	EventCount    int   `json:"eventCount"`
}

func newProfile(userID string, halfLife float64) *Profile {
	return &Profile{
		UserID: userID, HalfLifeDays: halfLife,
		Items: make(map[string]float64), Artists: make(map[string]float64),
		Albums: make(map[string]float64), Genres: make(map[string]float64),
		Scripts: make(map[string]float64), Years: make(map[int]float64),
		Negatives: make(map[string]float64), NegativeArtists: make(map[string]float64),
		Completion: make(map[string]float64), Starts: make(map[string]int),
		Completes: make(map[string]int), Skips: make(map[string]int),
		LastStarted: make(map[string]time.Time), LastCompleted: make(map[string]time.Time),
		LastSkipped: make(map[string]time.Time), FavoriteItems: make(map[string]bool),
		FeedbackKeys: make(map[string]bool),
		ArtistPlays:  make(map[string]int), GenrePlays: make(map[string]int),
		ArtistPlays30: make(map[string]int), GenrePlays30: make(map[string]int),
		Cooccur: newCooccur(userID),
	}
}

// BuildProfile computes a full profile from local history, current favorites,
// and active feedback. The result is deterministic for the same inputs, clock,
// and catalog.
func BuildProfile(userID string, cat *Catalog, history []Event, favorites []string, feedback []Feedback, now time.Time, halfLifeDays float64) *Profile {
	if halfLifeDays <= 0 {
		halfLifeDays = defaultHalfLife
	}
	now = now.UTC()
	p := newProfile(userID, halfLifeDays)
	p.BuiltAt = now
	if cat != nil {
		p.CatalogFingerprint = cat.Fingerprint
	}
	ordered := sortedEvents(history)
	for _, event := range ordered {
		p.applyEvent(cat, event, now, 1)
	}
	for _, id := range favorites {
		p.applyFavorite(cat, id, now, 1)
	}
	for _, fb := range feedback {
		p.applyFeedback(cat, fb, now, 1)
	}
	p.finish(cat, ordered, now)
	return p
}

// UpdateProfile applies only events newer than the previous profile and then
// decays the old state to now. It falls back to a full rebuild when the
// catalog changed, feedback changed, or the gap is too large to be worth an
// incremental path. The background manager calls this; requests never do.
func UpdateProfile(prev *Profile, cat *Catalog, history []Event, favorites []string, feedback []Feedback, now time.Time, halfLifeDays float64) *Profile {
	if fullRebuildReason(prev, cat, history, feedback) != "" {
		return BuildProfile(prevUserID(prev), cat, history, favorites, feedback, now, halfLifeDays)
	}
	now = now.UTC()
	p := cloneProfile(prev)
	elapsedDays := now.Sub(p.BuiltAt).Hours() / 24
	if elapsedDays < 0 {
		elapsedDays = 0
	}
	factor := decayFactor(elapsedDays, p.HalfLifeDays)
	decayMaps(p, factor)
	p.BuiltAt = now
	applied := 0
	for _, event := range sortedEvents(history) {
		if !event.At.IsZero() && event.At.After(prev.LastEventAt) {
			p.applyEvent(cat, event, now, 1)
			applied++
		}
	}
	// Favorites are a small current-state set. Apply the diff so a removal
	// reduces affinity instead of being ignored forever.
	current := make(map[string]bool, len(favorites))
	for _, id := range favorites {
		current[id] = true
		if !prev.FavoriteItems[id] {
			p.applyFavorite(cat, id, now, 1)
		}
	}
	for id := range prev.FavoriteItems {
		if !current[id] {
			p.applyFavorite(cat, id, now, -1)
			delete(p.FavoriteItems, id)
		}
	}
	p.finish(cat, sortedEvents(history), now)
	if applied == 0 {
		p.LastEventAt = prev.LastEventAt
	}
	return p
}

// Reasons a profile update cannot be incremental.
const (
	rebuildLateEvents = "late_events"
	rebuildLegacySeq  = "legacy_watermark"
)

// fullRebuildReason reports why UpdateProfile must rebuild from the whole
// history instead of applying only newer events, or "" when the incremental
// path is exact. A late event is one inserted after the last build whose
// timestamp is not newer than the profile's newest event: the incremental
// path compares timestamps only, so without this check it would be ignored
// until the catalog or feedback happened to force a rebuild. A profile stored
// before the watermark existed gets one rebuild to establish it.
func fullRebuildReason(prev *Profile, cat *Catalog, history []Event, feedback []Feedback) string {
	switch {
	case prev == nil || cat == nil:
		return "no_profile"
	case prev.CatalogFingerprint != cat.Fingerprint:
		return "catalog_changed"
	case len(feedback) > 0 || len(prev.FeedbackKeys) > 0:
		return "feedback"
	}
	for _, event := range history {
		if event.Seq <= prev.HistorySeq || event.Seq <= 0 {
			continue
		}
		if prev.HistorySeq == 0 {
			return rebuildLegacySeq
		}
		if !event.At.IsZero() && !event.At.After(prev.LastEventAt) {
			return rebuildLateEvents
		}
	}
	return ""
}

func ensureProfileMaps(p *Profile) {
	if p.Items == nil {
		p.Items = make(map[string]float64)
	}
	if p.Artists == nil {
		p.Artists = make(map[string]float64)
	}
	if p.Albums == nil {
		p.Albums = make(map[string]float64)
	}
	if p.Genres == nil {
		p.Genres = make(map[string]float64)
	}
	if p.Scripts == nil {
		p.Scripts = make(map[string]float64)
	}
	if p.Years == nil {
		p.Years = make(map[int]float64)
	}
	if p.Negatives == nil {
		p.Negatives = make(map[string]float64)
	}
	if p.NegativeArtists == nil {
		p.NegativeArtists = make(map[string]float64)
	}
	if p.Completion == nil {
		p.Completion = make(map[string]float64)
	}
	if p.Starts == nil {
		p.Starts = make(map[string]int)
	}
	if p.Completes == nil {
		p.Completes = make(map[string]int)
	}
	if p.Skips == nil {
		p.Skips = make(map[string]int)
	}
	if p.LastStarted == nil {
		p.LastStarted = make(map[string]time.Time)
	}
	if p.LastCompleted == nil {
		p.LastCompleted = make(map[string]time.Time)
	}
	if p.LastSkipped == nil {
		p.LastSkipped = make(map[string]time.Time)
	}
	if p.FavoriteItems == nil {
		p.FavoriteItems = make(map[string]bool)
	}
	if p.ArtistPlays == nil {
		p.ArtistPlays = make(map[string]int)
	}
	if p.GenrePlays == nil {
		p.GenrePlays = make(map[string]int)
	}
	if p.ArtistPlays30 == nil {
		p.ArtistPlays30 = make(map[string]int)
	}
	if p.GenrePlays30 == nil {
		p.GenrePlays30 = make(map[string]int)
	}
	if p.Cooccur == nil {
		p.Cooccur = newCooccur(p.UserID)
	}
}

func prevUserID(prev *Profile) string {
	if prev == nil {
		return ""
	}
	return prev.UserID
}

func sortedEvents(history []Event) []Event {
	out := append([]Event(nil), history...)
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].EventID < out[j].EventID
	})
	return out
}

func decayFactor(days, halfLife float64) float64 {
	if days <= 0 || halfLife <= 0 {
		return 1
	}
	return math.Pow(0.5, days/halfLife)
}

func (p *Profile) applyEvent(cat *Catalog, event Event, now time.Time, multiplier float64) {
	track := trackFor(cat, event.TrackID)
	if track == nil || p == nil {
		return
	}
	age := now.Sub(event.At)
	if age < 0 {
		age = 0
	}
	decay := decayFactor(age.Hours()/24, p.HalfLifeDays) * multiplier
	base := 0.0
	switch event.Event {
	case "start":
		base = 0.2
		p.Starts[track.ID]++
		p.PlayCount++
		p.LastStarted[track.ID] = laterTime(p.LastStarted[track.ID], event.At)
	case "complete":
		base = 1.0
		previous := p.LastCompleted[track.ID]
		p.Completes[track.ID]++
		p.PositiveCount++
		p.LastCompleted[track.ID] = laterTime(previous, event.At)
		// A repeat inside seven days is repetition fatigue, not a new
		// discovery. Music is repeat-heavy, so this is a small reduction and
		// never a ban.
		if !previous.IsZero() && event.At.Sub(previous) > 0 && event.At.Sub(previous) < 7*24*time.Hour {
			base -= 0.2
		}
	case "skip":
		ratio := 0.0
		if track.DurationMs > 0 {
			ratio = float64(event.PositionMs) / float64(track.DurationMs)
		}
		switch {
		case ratio < 0.2:
			base = -0.6
		case ratio > 0.8:
			base = -0.1
		default:
			base = -0.3
		}
		p.Skips[track.ID]++
		p.SkipCount++
		p.LastSkipped[track.ID] = laterTime(p.LastSkipped[track.ID], event.At)
	default:
		return
	}
	if base < 0 {
		p.Negatives[track.ID] += -base * decay
		p.NegativeArtists[track.ArtistID] += -base * decay * 0.5
		return
	}
	if event.Event == "start" || event.Event == "complete" {
		p.ArtistPlays[track.ArtistID]++
		for _, id := range track.GenreIDs {
			p.GenrePlays[id]++
		}
		if len(track.GenreIDs) == 0 {
			for _, id := range cat.AlbumGenreIDs(track.AlbumID) {
				p.GenrePlays[id]++
			}
		}
	}
	p.addTrackAffinity(cat, track, base*decay, event.At, now)
}

func (p *Profile) applyFavorite(cat *Catalog, id string, now time.Time, sign float64) {
	track := trackFor(cat, id)
	if track == nil {
		return
	}
	if sign > 0 {
		p.FavoriteItems[id] = true
	}
	p.addTrackAffinity(cat, track, 2.0*sign, time.Time{}, now)
}

func (p *Profile) applyFeedback(cat *Catalog, fb Feedback, now time.Time, sign float64) {
	if fb.Action != "less_like_this" || cat == nil {
		return
	}
	age := now.Sub(fb.CreatedAt)
	if age < 0 {
		age = 0
	}
	weight := 1.5 * sign * decayFactor(age.Hours()/24, p.HalfLifeDays)
	if p.FeedbackKeys == nil {
		p.FeedbackKeys = make(map[string]bool)
	}
	p.FeedbackKeys[fb.ItemID+"\x00"+fb.Action+"\x00"+itoa(int(fb.CreatedAt.Unix()))] = true
	track := trackFor(cat, fb.ItemID)
	if track != nil {
		p.Negatives[track.ID] += weight
		p.NegativeArtists[track.ArtistID] += weight * 0.5
		return
	}
	// An album dismissal is applied to its tracks, but the album stays the
	// unit of explicit feedback so the API can still hide the whole album.
	if album := cat.Albums[fb.ItemID]; album != nil {
		for _, id := range cat.TrackIDs {
			if cat.Tracks[id].AlbumID == fb.ItemID {
				p.Negatives[id] += weight
				p.NegativeArtists[album.ArtistID] += weight * 0.2
			}
		}
	}
}

func (p *Profile) addTrackAffinity(cat *Catalog, track *Track, weight float64, at, now time.Time) {
	if weight == 0 {
		return
	}
	p.Items[track.ID] += weight
	artistIDs := track.ArtistIDs
	if len(artistIDs) == 0 && track.ArtistID != "" {
		artistIDs = []string{track.ArtistID}
	}
	for _, id := range artistIDs {
		p.Artists[id] += weight
	}
	if track.AlbumArtistID != "" {
		p.Artists[track.AlbumArtistID] += weight * 0.4
	}
	if track.AlbumID != "" {
		p.Albums[track.AlbumID] += weight
	}
	genres := track.GenreIDs
	if len(genres) == 0 && cat != nil {
		genres = cat.AlbumGenreIDs(track.AlbumID)
	}
	for _, id := range genres {
		p.Genres[id] += weight
	}
	if script := scriptOf(track.Title + " " + track.ArtistName + " " + track.AlbumTitle); script != "" {
		p.Scripts[script] += weight
	}
	if cat != nil {
		if year := cat.AlbumYear(track.AlbumID); year > 0 {
			p.Years[year/10*10] += weight
		} else if track.Year > 0 {
			p.Years[track.Year/10*10] += weight
		}
	} else if track.Year > 0 {
		p.Years[track.Year/10*10] += weight
	}
	if weight > 0 && !at.IsZero() && now.Sub(at) <= 30*24*time.Hour {
		if track.ArtistID != "" {
			p.ArtistPlays30[track.ArtistID]++
		}
		genres = track.GenreIDs
		if len(genres) == 0 && cat != nil {
			genres = cat.AlbumGenreIDs(track.AlbumID)
		}
		for _, id := range genres {
			p.GenrePlays30[id]++
		}
	}
}

func (p *Profile) finish(cat *Catalog, ordered []Event, now time.Time) {
	normalizeMap(p.Items)
	normalizeMap(p.Artists)
	normalizeMap(p.Albums)
	normalizeMap(p.Genres)
	normalizeMap(p.Scripts)
	normalizeYears(p.Years)
	scale := maxPositive(p.Items)
	normalizeNegative(p.Negatives, scale)
	normalizeNegative(p.NegativeArtists, scale)
	for id, starts := range p.Starts {
		if starts > 0 {
			completes := p.Completes[id]
			p.Completion[id] = clamp01(float64(completes+1) / float64(starts+2))
		}
	}
	// The 30-day counts are recomputed from the event window, not carried
	// forward: an incremental update must not report a play that is now 31
	// days old.
	p.ArtistPlays30 = make(map[string]int)
	p.GenrePlays30 = make(map[string]int)
	p.ArtistCompletes30 = make(map[string]int)
	cutoff := now.Add(-30 * 24 * time.Hour)
	for _, event := range ordered {
		if event.At.Before(cutoff) || (event.Event != "start" && event.Event != "complete") {
			continue
		}
		track := trackFor(cat, event.TrackID)
		if track == nil {
			continue
		}
		if track.ArtistID != "" {
			p.ArtistPlays30[track.ArtistID]++
			if event.Event == "complete" {
				p.ArtistCompletes30[track.ArtistID]++
			}
		}
		genres := track.GenreIDs
		if len(genres) == 0 && cat != nil {
			genres = cat.AlbumGenreIDs(track.AlbumID)
		}
		for _, id := range genres {
			p.GenrePlays30[id]++
		}
	}
	p.recentAndSession(ordered, now)
	p.Cooccur = buildCooccur(p.UserID, ordered, now, p.HalfLifeDays)
	if cat != nil {
		p.Space = cat.buildSpace(p.Items, 1)
	}
	if len(ordered) > 0 {
		p.LastEventAt = ordered[len(ordered)-1].At
	}
	for _, event := range ordered {
		if event.Seq > p.HistorySeq {
			p.HistorySeq = event.Seq
		}
	}
	p.EventCount = len(ordered)
}

func (p *Profile) recentAndSession(ordered []Event, now time.Time) {
	seen := make(map[string]bool)
	p.RecentItems = nil
	p.RecentAt = nil
	for i := len(ordered) - 1; i >= 0 && len(p.RecentItems) < 20; i-- {
		event := ordered[i]
		if event.Event == "skip" || seen[event.TrackID] {
			continue
		}
		if event.At.After(now.Add(24 * time.Hour)) {
			continue
		}
		seen[event.TrackID] = true
		p.RecentItems = append(p.RecentItems, event.TrackID)
		p.RecentAt = append(p.RecentAt, event.At)
	}
	// Session: the newest run of listening with no gap over 30 minutes.
	last := time.Time{}
	if len(ordered) > 0 {
		last = ordered[len(ordered)-1].At
	}
	start := len(ordered)
	for i := len(ordered) - 1; i >= 0; i-- {
		event := ordered[i]
		if last.Sub(event.At) > 30*time.Minute {
			break
		}
		last = event.At
		start = i
	}
	sessionSeen := make(map[string]bool)
	for i := start; i < len(ordered); i++ {
		event := ordered[i]
		if event.Event == "skip" || sessionSeen[event.TrackID] {
			continue
		}
		sessionSeen[event.TrackID] = true
		p.SessionItems = append(p.SessionItems, event.TrackID)
		p.SessionAt = append(p.SessionAt, event.At)
	}
}

func trackFor(cat *Catalog, id string) *Track {
	if cat == nil {
		return nil
	}
	return cat.Tracks[id]
}

func laterTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func maxPositive(m map[string]float64) float64 {
	max := 0.0
	for _, value := range m {
		if value > max {
			max = value
		}
	}
	return max
}

func normalizeMap(m map[string]float64) {
	max := maxPositive(m)
	if max <= 0 {
		for key, value := range m {
			if value < 0 {
				m[key] = 0
			}
		}
		return
	}
	for key, value := range m {
		if value <= 0 {
			delete(m, key)
			continue
		}
		m[key] = clamp01(value / max)
	}
}

func normalizeYears(m map[int]float64) {
	max := 0.0
	for _, value := range m {
		if value > max {
			max = value
		}
	}
	if max <= 0 {
		return
	}
	for key, value := range m {
		if value <= 0 {
			delete(m, key)
			continue
		}
		m[key] = clamp01(value / max)
	}
}

func normalizeNegative(m map[string]float64, scale float64) {
	if scale <= 0 {
		scale = 1
	}
	for key, value := range m {
		if value <= 0 {
			delete(m, key)
			continue
		}
		m[key] = clamp01(value / scale)
	}
}

func decayMaps(p *Profile, factor float64) {
	if factor == 1 || factor <= 0 {
		return
	}
	for _, m := range []map[string]float64{p.Items, p.Artists, p.Albums, p.Genres, p.Scripts, p.Negatives, p.NegativeArtists} {
		for key, value := range m {
			m[key] = value * factor
		}
	}
	for key, value := range p.Years {
		p.Years[key] = value * factor
	}
	if p.Cooccur != nil {
		for i := range p.Cooccur.Edges {
			p.Cooccur.Edges[i].Weight *= factor
		}
		p.Cooccur.rebuildIndex()
	}
}

func cloneProfile(p *Profile) *Profile {
	if p == nil {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return nil
	}
	var out Profile
	if err := json.Unmarshal(data, &out); err != nil {
		return nil
	}
	if out.Cooccur != nil {
		out.Cooccur.rebuildIndex()
	}
	ensureProfileMaps(&out)
	return &out
}

// Encode serializes a profile for the single-writer store.
func (p *Profile) Encode() ([]byte, error) { return json.Marshal(p) }

// DecodeProfile restores a stored profile.
func DecodeProfile(data []byte) (*Profile, error) {
	var p Profile
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	if p.Cooccur != nil {
		p.Cooccur.rebuildIndex()
	}
	ensureProfileMaps(&p)
	return &p, nil
}

// profileView applies the time elapsed since the profile was built. It never
// mutates the shared profile, so concurrent readers are safe.
type profileView struct {
	profile      *Profile
	now          time.Time
	decay        float64
	sessionDecay float64
}

func newProfileView(p *Profile, now time.Time, halfLife float64) *profileView {
	if p == nil {
		return &profileView{now: now, decay: 1, sessionDecay: 1}
	}
	if halfLife <= 0 {
		halfLife = p.HalfLifeDays
	}
	if halfLife <= 0 {
		halfLife = defaultHalfLife
	}
	elapsed := now.Sub(p.BuiltAt).Hours() / 24
	if elapsed < 0 {
		elapsed = 0
	}
	decay := decayFactor(elapsed, halfLife)
	sessionElapsed := now.Sub(p.BuiltAt).Hours()
	if sessionElapsed < 0 {
		sessionElapsed = 0
	}
	return &profileView{profile: p, now: now, decay: decay, sessionDecay: math.Pow(0.5, sessionElapsed/2)}
}

func (v *profileView) item(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return v.profile.Items[id] * v.decay
}

func (v *profileView) artist(id string) float64 {
	return math.Sqrt(v.artistRaw(id))
}

func (v *profileView) artistRaw(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return clamp01(v.profile.Artists[id] * v.decay)
}

func (v *profileView) album(id string) float64 {
	return math.Sqrt(v.albumRaw(id))
}

func (v *profileView) albumRaw(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return clamp01(v.profile.Albums[id] * v.decay)
}

func (v *profileView) genre(id string) float64 {
	return math.Sqrt(v.genreRaw(id))
}

func (v *profileView) genreRaw(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return clamp01(v.profile.Genres[id] * v.decay)
}

func (v *profileView) script(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return math.Sqrt(clamp01(v.profile.Scripts[id] * v.decay))
}

func (v *profileView) year(decade int) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return math.Sqrt(clamp01(v.profile.Years[decade] * v.decay))
}

func (v *profileView) negative(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return clamp01(v.profile.Negatives[id] * v.decay)
}

func (v *profileView) negativeArtist(id string) float64 {
	if v == nil || v.profile == nil {
		return 0
	}
	return clamp01(v.profile.NegativeArtists[id] * v.decay)
}

func (v *profileView) recentSeeds(limit int) []string {
	if v == nil || v.profile == nil || limit <= 0 {
		return nil
	}
	out := make([]string, 0, limit)
	seen := make(map[string]bool)
	for i, id := range v.profile.RecentItems {
		if seen[id] {
			continue
		}
		if i < len(v.profile.RecentAt) {
			age := v.now.Sub(v.profile.RecentAt[i])
			if age < 0 {
				age = 0
			}
			if age > 7*24*time.Hour {
				continue
			}
		}
		seen[id] = true
		out = append(out, id)
		if len(out) == limit {
			break
		}
	}
	return out
}

// Plays returns the lifetime start count for a track.
func (p *Profile) Plays(id string) int {
	if p == nil {
		return 0
	}
	if p.Starts[id] > 0 {
		return p.Starts[id]
	}
	return p.Completes[id]
}

// OftenPlayedThrough reports real repeat evidence. One complete is not
// "often": it requires at least two completes and a majority completion rate.
func (p *Profile) OftenPlayedThrough(id string) bool {
	if p == nil {
		return false
	}
	completes := p.Completes[id]
	starts := p.Starts[id]
	return completes >= 2 && starts > 0 && float64(completes)/float64(starts) >= 0.5
}

// LastPlayed returns the latest start/complete time for a track.
func (p *Profile) LastPlayed(id string) time.Time {
	if p == nil {
		return time.Time{}
	}
	return laterTime(p.LastStarted[id], p.LastCompleted[id])
}

// CompletionOf returns the smoothed completion affinity in [0,1].
func (p *Profile) CompletionOf(id string) float64 {
	if p == nil {
		return 0
	}
	return clamp01(p.Completion[id])
}

// ItemAffinity returns the stored long-term affinity for one track.
func (p *Profile) ItemAffinity(id string) float64 {
	if p == nil {
		return 0
	}
	return clamp01(p.Items[id])
}

// TopArtists returns artists ordered by decayed long-term affinity. It is used
// for the "top artists" shelf and for choosing a because-artist seed without
// inventing a 30-day play count.
func (p *Profile) TopArtists(now time.Time, limit int) []ArtistScore {
	if p == nil {
		return nil
	}
	view := newProfileView(p, now, p.HalfLifeDays)
	out := make([]ArtistScore, 0, len(p.Artists))
	for id := range p.Artists {
		out = append(out, ArtistScore{ID: id, Score: view.artist(id), Plays30: p.ArtistPlays30[id]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ArtistScore is one artist affinity row.
type ArtistScore struct {
	ID      string
	Score   float64
	Plays30 int
}

// TopGenres returns genres ordered by decayed affinity.
func (p *Profile) TopGenres(now time.Time, limit int) []GenreScore {
	if p == nil {
		return nil
	}
	view := newProfileView(p, now, p.HalfLifeDays)
	out := make([]GenreScore, 0, len(p.Genres))
	for id := range p.Genres {
		out = append(out, GenreScore{ID: id, Score: view.genre(id), Plays30: p.GenrePlays30[id]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// GenreScore is one genre affinity row.
type GenreScore struct {
	ID      string
	Score   float64
	Plays30 int
}
