package api

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

const (
	recommendationRecentPlayed    = 10
	recommendationRecentWindow    = 6 * time.Hour
	recommendationTracksPerArtist = 2
	recommendationPersonalMin     = 5   // distinct starts before affinity shelves
	recommendationNewForYouLimit  = 600 // newest additions ranked for New for you
)

// Home shelf sizes. A shelf appears once it has homeShelfMinItems eligible
// items and then fills up to its cap, so a wide window can show a full row of
// whole cards and scroll the rest sideways instead of ending mid-window.
const (
	homeShelfMinItems      = 4
	homeStateShelfLimit    = 24 // recently_added, recently_played, liked
	homePersonalShelfLimit = 16 // more_like, rediscover, top_artists, new_for_you, because_artist
	homeGenreShelfLimit    = 16
	homeRankedLimit        = 16 // ranker output; the shelf cap applies after cross-shelf exclusions
)

type homeItem struct {
	Type     string  `json:"type"`
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Subtitle string  `json:"subtitle"`
	ArtURL   *string `json:"artUrl"`
}

type homeShelf struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Reason      *string    `json:"reason"`
	Signals     []string   `json:"signals"`
	Dismissible bool       `json:"dismissible"`
	SeeAll      *string    `json:"seeAll"`
	Items       []homeItem `json:"items"`

	// log carries the scored candidates for this shelf. Home logs only the
	// items that survive shelf caps, dedupe, and less_like_this filtering.
	log []recs.Scored
	// logProfile is the profile snapshot that ranked log, so the decision
	// rows carry the model version that produced them.
	logProfile *recs.Profile
}

type homeContinue struct {
	Type       string  `json:"type"`
	ID         string  `json:"id"`
	TrackID    string  `json:"trackId"`
	AlbumID    *string `json:"albumId"`
	Title      string  `json:"title"`
	Subtitle   string  `json:"subtitle"`
	ArtURL     *string `json:"artUrl"`
	PositionMs int64   `json:"positionMs"`
	DurationMs int64   `json:"durationMs"`
}

type homeFallback struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

type homeResponse struct {
	GeneratedAt time.Time     `json:"generatedAt"`
	Revision    string        `json:"revision"`
	Continue    *homeContinue `json:"continue"`
	Shelves     []homeShelf   `json:"shelves"`
	Fallback    homeFallback  `json:"fallback"`
}

type recommendationItem struct {
	Type     string    `json:"type"`
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Subtitle string    `json:"subtitle"`
	ArtURL   *string   `json:"artUrl"`
	Reason   string    `json:"reason"`
	Signals  []string  `json:"signals"`
	Track    *trackDTO `json:"track,omitempty"`
}

type recommendationResponse struct {
	Items       []recommendationItem `json:"items"`
	GeneratedAt time.Time            `json:"generatedAt"`
}

type feedbackBody struct {
	FeedbackID string `json:"feedbackId"`
	ShelfID    string `json:"shelfId"`
	ItemID     string `json:"itemId"`
	Action     string `json:"action"`
}

type historyBody struct {
	Events []historyEventBody `json:"events"`
}

type historyEventBody struct {
	EventID    string `json:"eventId"`
	TrackID    string `json:"trackId"`
	AlbumID    string `json:"albumId"`
	ArtistID   string `json:"artistId"`
	Event      string `json:"event"`
	PositionMs int64  `json:"positionMs"`
	Source     string `json:"source"`
	At         string `json:"at"`
	// HistorySegmentID optionally names the Devices continuous listen this
	// event belongs to (one segment across a transfer). Validated when present.
	HistorySegmentID string `json:"historySegmentId"`
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	userID := auth.Session.UserID
	history, _ := s.store.RecentHistory(r.Context(), userID, recs.RequestHistoryWindow)
	feedback, _ := s.store.ActiveFeedback(r.Context(), userID, s.now().UTC())
	resume, _ := s.store.GetResume(r.Context(), userID)
	writeJSON(w, http.StatusOK, s.buildHome(userID, projection, history, feedback, resume))
}

// buildHome assembles the Home response from already-loaded account inputs.
// It is separate from HTTP and storage so the recommendation cost can be
// benchmarked on a synthetic catalog without a live Jellyfin server.
func (s *Server) buildHome(userID string, projection *catalog.Projection, history []store.HistoryEvent, feedback []store.Feedback, resume *store.Resume) homeResponse {
	state := homeState{projection: projection, feedback: feedback}
	response := homeResponse{
		GeneratedAt: s.now().UTC(),
		Revision:    "cat-" + projection.SyncedAt.UTC().Format(time.RFC3339),
		Continue:    s.homeContinue(projection, resume),
		Shelves:     []homeShelf{},
		Fallback:    homeFallback{Label: "All albums", Href: "/library/albums"},
	}
	seen := make(map[string]bool)
	addShelf := func(shelf homeShelf, limit int) {
		if shelf.ID == "" || state.dismissed(shelf.ID) || len(response.Shelves) >= 7 {
			return
		}
		local := make(map[string]bool)
		items := make([]homeItem, 0, limit)
		for _, item := range shelf.Items {
			key := item.Type + ":" + item.ID
			if local[key] || seen[key] || state.hidden(item.Type, item.ID) {
				continue
			}
			local[key] = true
			items = append(items, item)
			if len(items) == limit {
				break
			}
		}
		if len(items) < homeShelfMinItems {
			return
		}
		shelf.Items = items
		if shelf.Signals == nil {
			shelf.Signals = []string{}
		}
		if shelf.Reason != nil && len(shelf.Signals) == 0 {
			shelf.Reason = nil
		}
		for _, item := range items {
			seen[item.Type+":"+item.ID] = true
		}
		response.Shelves = append(response.Shelves, shelf)
	}

	view := s.libraryView(projection)
	recentlyAdded := takeTracks(view.RecentAdded, homeStateShelfLimit)
	if len(recentlyAdded) >= homeShelfMinItems {
		addShelf(homeShelf{
			ID: "recently_added", Kind: "recently_added", Title: "Recently added",
			Reason: nil, Signals: []string{}, Dismissible: false, SeeAll: ptr("/library/albums?sort=added&order=desc"),
			Items: homeTrackItems(projection, recentlyAdded),
		}, homeStateShelfLimit)
	}
	recentlyPlayed := recentlyPlayedTracks(projection, history, homeStateShelfLimit)
	if len(recentlyPlayed) >= homeShelfMinItems {
		addShelf(homeShelf{
			ID: "recently_played", Kind: "recently_played", Title: "Recently played",
			Reason: ptr("Played recently."), Signals: []string{"Played recently"}, Dismissible: true,
			Items: homeTrackItems(projection, recentlyPlayed),
		}, homeStateShelfLimit)
	}
	liked := likedTracks(projection, view, homeStateShelfLimit)
	if len(liked) >= homeShelfMinItems {
		addShelf(homeShelf{
			ID: "liked", Kind: "liked", Title: "Liked Songs", Reason: nil, Signals: []string{},
			Dismissible: false, SeeAll: ptr("/library/liked"), Items: homeTrackItems(projection, liked),
		}, homeStateShelfLimit)
	}
	var profile *recs.Profile
	if s.recs != nil && s.recs.Mode() != recs.ModeOff {
		profile = s.recs.Profile(userID)
		if shelf, ok := s.becauseArtistShelf(projection, history, profile); ok {
			addShelf(shelf, homePersonalShelfLimit)
		}
	}
	for _, shelf := range s.personalizedShelves(userID, projection, view, history, feedback, seen) {
		addShelf(shelf, homePersonalShelfLimit)
	}
	genres := takeGenres(view.Genres, homeGenreShelfLimit)
	if len(genres) >= homeShelfMinItems {
		addShelf(homeShelf{
			ID: "genres", Kind: "genres", Title: "Genres", Reason: nil, Signals: []string{},
			Dismissible: false, SeeAll: ptr("/library/genres"), Items: homeGenreItems(projection, genres),
		}, homeGenreShelfLimit)
	}
	if s.recs != nil {
		for _, shelf := range response.Shelves {
			if len(shelf.log) == 0 {
				continue
			}
			rendered := make([]string, 0, len(shelf.Items))
			for _, item := range shelf.Items {
				if item.Type == "track" {
					rendered = append(rendered, item.ID)
				}
			}
			if logged := renderedScored(rendered, shelf.log); len(logged) > 0 {
				s.recs.LogImpressions(userID, "home", shelf.logProfile, logged)
			}
		}
	}
	return response
}

type homeState struct {
	projection *catalog.Projection
	feedback   []store.Feedback
}

func (h homeState) dismissed(shelfID string) bool {
	for _, fb := range h.feedback {
		if fb.Action == "dismiss_shelf" && fb.ShelfID == shelfID {
			return true
		}
	}
	return false
}

func (h homeState) hidden(itemType, itemID string) bool {
	for _, fb := range h.feedback {
		if fb.Action != "less_like_this" {
			continue
		}
		if fb.ItemID == itemID {
			return true
		}
		if itemType == "track" {
			if track := h.projection.Tracks[itemID]; track != nil && track.AlbumID == fb.ItemID {
				return true
			}
		}
	}
	return false
}

func (s *Server) homeContinue(p *catalog.Projection, resume *store.Resume) *homeContinue {
	if resume == nil {
		return nil
	}
	track := p.Tracks[resume.TrackID]
	if track == nil {
		return nil
	}
	position := resume.PositionMs
	if position < 0 {
		position = 0
	}
	if track.DurationMs > 0 && position > track.DurationMs {
		position = track.DurationMs
	}
	out := &homeContinue{
		Type: "track", ID: track.ID, TrackID: track.ID, Title: track.Title,
		Subtitle:   strings.Join(nonEmpty(track.ArtistName, track.AlbumTitle), " · "),
		PositionMs: position, DurationMs: track.DurationMs,
	}
	if out.Subtitle == "" {
		out.Subtitle = "Song"
	}
	if track.AlbumID != "" {
		out.AlbumID = ptr(track.AlbumID)
		if album := p.Albums[track.AlbumID]; album != nil {
			out.ArtURL = s.artURL(album.ID, 320, album.ArtTag)
		}
	}
	return out
}

func takeTracks(tracks []*catalog.Track, limit int) []*catalog.Track {
	if len(tracks) > limit {
		return tracks[:limit]
	}
	return tracks
}

func takeGenres(genres []*catalog.Genre, limit int) []*catalog.Genre {
	if len(genres) > limit {
		return genres[:limit]
	}
	return genres
}

// recentlyPlayedTracks returns newest-first. The earlier implementation sorted
// ascending, so any account with more than four events saw its oldest plays.
func recentlyPlayedTracks(p *catalog.Projection, history []store.HistoryEvent, limit int) []*catalog.Track {
	seen := make(map[string]bool)
	out := make([]*catalog.Track, 0, limit)
	ordered := append([]store.HistoryEvent(nil), history...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if !ordered[i].At.Equal(ordered[j].At) {
			return ordered[i].At.After(ordered[j].At)
		}
		return ordered[i].EventID > ordered[j].EventID
	})
	for _, event := range ordered {
		if event.Event == "skip" || seen[event.TrackID] {
			continue
		}
		track := p.Tracks[event.TrackID]
		if track == nil {
			continue
		}
		seen[event.TrackID] = true
		out = append(out, track)
		if len(out) == limit {
			break
		}
	}
	return out
}

func likedTracks(p *catalog.Projection, view *recs.LibraryView, limit int) []*catalog.Track {
	out := make([]*catalog.Track, 0, limit)
	if view == nil {
		return out
	}
	for _, track := range view.ByTitle {
		if p.StateForTrack(track).Favorite {
			out = append(out, track)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

func homeTrackItems(p *catalog.Projection, tracks []*catalog.Track) []homeItem {
	out := make([]homeItem, 0, len(tracks))
	for _, track := range tracks {
		item := homeItem{Type: "track", ID: track.ID, Title: track.Title, Subtitle: track.ArtistName}
		if item.Subtitle == "" {
			item.Subtitle = "Song"
		}
		if track.AlbumID != "" {
			if album := p.Albums[track.AlbumID]; album != nil {
				item.ArtURL = pArtURL(album.ID, album.ArtTag, 320)
			}
		}
		out = append(out, item)
	}
	return out
}

func homeGenreItems(p *catalog.Projection, genres []*catalog.Genre) []homeItem {
	out := make([]homeItem, 0, len(genres))
	for _, genre := range genres {
		out = append(out, homeItem{
			Type: "genre", ID: genre.ID, Title: genre.Name,
			Subtitle: plural(len(genre.AlbumIDs), "album"), ArtURL: nil,
		})
	}
	return out
}

func pArtURL(itemID, tag string, width int) *string {
	if itemID == "" || tag == "" {
		return nil
	}
	value := "/api/v1/art/" + url.PathEscape(itemID) + "?w=" + strconv.Itoa(width) + "&v=" + url.QueryEscape(tag)
	return &value
}

func (s *Server) libraryView(p *catalog.Projection) *recs.LibraryView {
	if s.recs != nil {
		if view := s.recs.LibraryView(p); view != nil {
			return view
		}
	}
	return recs.BuildLibraryView(p)
}

// artistCompletes30 supplies the "last 30 days" claim. A rebuilt profile
// already has full-window counts; the recent request window only overlays
// events newer than the build. Without a profile (cold or heuristic fallback)
// the bounded newest-event window remains the only local evidence.
func artistCompletes30(p *catalog.Projection, history []store.HistoryEvent, profile *recs.Profile, cutoff time.Time) map[string]int {
	if profile == nil {
		plays := make(map[string]int)
		for _, event := range history {
			if event.Event != "complete" || event.At.Before(cutoff) {
				continue
			}
			track := p.Tracks[event.TrackID]
			if track == nil || track.ArtistID == "" {
				continue
			}
			plays[track.ArtistID]++
		}
		return plays
	}
	plays := make(map[string]int, len(profile.ArtistCompletes30))
	for id, count := range profile.ArtistCompletes30 {
		plays[id] = count
	}
	for _, event := range history {
		if event.Event != "complete" || !event.At.After(profile.LastEventAt) || event.At.Before(cutoff) {
			continue
		}
		artistID := event.ArtistID
		if track := p.Tracks[event.TrackID]; track != nil && track.ArtistID != "" {
			artistID = track.ArtistID
		}
		if artistID != "" {
			plays[artistID]++
		}
	}
	return plays
}

func (s *Server) becauseArtistShelf(p *catalog.Projection, history []store.HistoryEvent, profile *recs.Profile) (homeShelf, bool) {
	now := s.now().UTC()
	cutoff := now.Add(-30 * 24 * time.Hour)
	plays := artistCompletes30(p, history, profile, cutoff)
	if len(plays) == 0 {
		return homeShelf{}, false
	}
	type artistPlay struct {
		id    string
		plays int
	}
	ranked := make([]artistPlay, 0, len(plays))
	for id, count := range plays {
		ranked = append(ranked, artistPlay{id: id, plays: count})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].plays != ranked[j].plays {
			return ranked[i].plays > ranked[j].plays
		}
		return ranked[i].id < ranked[j].id
	})
	top := ranked[0]
	artist := p.Artists[top.id]
	if artist == nil {
		return homeShelf{}, false
	}
	artistGenres := make(map[string]bool, len(artist.GenreIDs))
	for _, id := range artist.GenreIDs {
		artistGenres[id] = true
	}
	var adjacent []*catalog.Artist
	for _, candidate := range p.Artists {
		if candidate.ID == artist.ID {
			continue
		}
		for _, genreID := range candidate.GenreIDs {
			if artistGenres[genreID] {
				adjacent = append(adjacent, candidate)
				break
			}
		}
	}
	sort.SliceStable(adjacent, func(i, j int) bool { return adjacent[i].ID < adjacent[j].ID })
	items := make([]homeItem, 0, homePersonalShelfLimit)
	chosenAlbums := make([]*catalog.Album, 0, homePersonalShelfLimit)
	for _, candidate := range adjacent {
		var albums []*catalog.Album
		for _, albumID := range candidate.AlbumIDs {
			if album := p.Albums[albumID]; album != nil {
				albums = append(albums, album)
			}
		}
		sort.SliceStable(albums, func(i, j int) bool {
			if !albums[i].AddedAt.Equal(albums[j].AddedAt) {
				return albums[i].AddedAt.After(albums[j].AddedAt)
			}
			if albums[i].Title != albums[j].Title {
				return albums[i].Title < albums[j].Title
			}
			return albums[i].ID < albums[j].ID
		})
		if len(albums) == 0 {
			continue
		}
		album := albums[0]
		items = append(items, homeItem{
			Type: "album", ID: album.ID, Title: album.Title, Subtitle: album.ArtistName,
			ArtURL: pArtURL(album.ID, album.ArtTag, 320),
		})
		chosenAlbums = append(chosenAlbums, album)
		if len(items) == homePersonalShelfLimit {
			break
		}
	}
	if len(items) < homeShelfMinItems {
		return homeShelf{}, false
	}
	reason := "Because you played " + artist.Name + "."
	signals := []string{plural(top.plays, "play") + " in the last 30 days"}
	if shared := firstSharedGenre(p, artist, chosenAlbums); shared != "" {
		signals = append(signals, "Shares "+shared)
	}
	return homeShelf{
		ID: "because-artist-" + artist.ID, Kind: "because_artist",
		Title: "Because you played " + artist.Name, Reason: &reason, Signals: signals,
		Dismissible: true, SeeAll: ptr("/artist/" + artist.ID), Items: items,
	}, true
}

func firstSharedGenre(p *catalog.Projection, artist *catalog.Artist, albums []*catalog.Album) string {
	artistGenres := make(map[string]bool, len(artist.GenreIDs))
	for _, id := range artist.GenreIDs {
		artistGenres[id] = true
	}
	for _, album := range albums {
		for _, id := range album.GenreIDs {
			if artistGenres[id] {
				if genre := p.Genres[id]; genre != nil {
					return genre.Name
				}
			}
		}
	}
	return ""
}

// personalizedShelves builds the hybrid affinity shelves. Every shelf is
// computed from stored history/profile facts; none is emitted for a cold
// profile or with a fabricated reason.
func (s *Server) personalizedShelves(userID string, projection *catalog.Projection, view *recs.LibraryView, history []store.HistoryEvent, feedback []store.Feedback, exclude map[string]bool) []homeShelf {
	if s.recs == nil || s.recs.Mode() != recs.ModeHybrid || userID == "" {
		return nil
	}
	cat := s.recs.Catalog(projection)
	if cat == nil {
		return nil
	}
	s.recs.Observe(userID, cat, history, feedback)
	profile := s.recs.Profile(userID)
	if profile == nil || profile.PlayCount < recommendationPersonalMin {
		return nil
	}
	now := s.now().UTC()
	engine := s.recs.Engine()
	var out []homeShelf

	// More like the newest played track. If there is no playable seed, the
	// shelf is omitted rather than invented. The profile-scored candidate set
	// is reused from the manager; a full-library retry happens only when that
	// bounded retrieval cannot fill the shelf.
	if seedID := newestPlayedTrack(projection, history); seedID != "" {
		seed := projection.Tracks[seedID]
		candidateIDs := s.recs.HomeCandidates(userID, cat, profile, now)
		makeRequest := func(candidates []string) recs.RankRequest {
			return recs.RankRequest{
				Catalog: cat, Profile: profile, SeedID: seedID, Candidates: candidates,
				Limit: homeRankedLimit, Now: now, PerArtist: 2, PerAlbum: 2, Exploration: true,
			}
		}
		scored := engine.Rank(makeRequest(candidateIDs))
		if len(candidateIDs) > 0 && len(scoredHomeItems(projection, scored, homePersonalShelfLimit, exclude)) < homeShelfMinItems {
			scored = engine.Rank(makeRequest(nil))
		}
		items := scoredHomeItems(projection, scored, homePersonalShelfLimit, exclude)
		if len(items) >= homeShelfMinItems && seed != nil {
			rendered := renderedScored(homeTrackIDs(items), scored)
			signals := scoredSignals(rendered, 2)
			if len(signals) > 0 {
				title := "More like " + seed.Title
				reason := "More like “" + seed.Title + "”."
				out = append(out, homeShelf{
					ID: "more-like", Kind: "more_like", Title: title, Reason: &reason,
					Signals: signals, Dismissible: true, Items: items, log: rendered,
				})
			}
		}
	}

	// Back into: stored affinity, not played for at least 90 days. The
	// candidate set is the profile itself, so this never scans the library.
	rediscoverIDs := make([]string, 0, len(profile.Items))
	for id := range profile.Items {
		last := profile.LastPlayed(id)
		if !last.IsZero() && now.Sub(last) >= 90*24*time.Hour && profile.ItemAffinity(id) > 0.05 {
			rediscoverIDs = append(rediscoverIDs, id)
		}
	}
	sort.Strings(rediscoverIDs)
	scored := engine.Rank(recs.RankRequest{
		Catalog: cat, Profile: profile, Limit: homeRankedLimit, Now: now, PerArtist: 1, PerAlbum: 2, Exploration: true,
		Candidates: rediscoverIDs,
		Filter: func(track *recs.Track) bool {
			last := profile.LastPlayed(track.ID)
			return !last.IsZero() && now.Sub(last) >= 90*24*time.Hour && profile.ItemAffinity(track.ID) > 0.05
		},
	})
	items := scoredHomeItems(projection, scored, homePersonalShelfLimit, exclude)
	if len(items) >= homeShelfMinItems {
		reason := "Back into your library."
		out = append(out, homeShelf{
			ID: "rediscover", Kind: "rediscover", Title: "Back into", Reason: &reason,
			Signals:     []string{"Not played in at least 3 months", "From tracks you played before"},
			Dismissible: true, Items: items, log: renderedScored(homeTrackIDs(items), scored),
		})
	}

	// Top artists this month: one track each, based on real 30-day counts.
	if shelf, logged, ok := s.topArtistShelf(projection, view, profile, now, exclude); ok {
		shelf.log = logged
		out = append(out, shelf)
	}

	// New for you: recently added and profile-ranked. This is honest only when
	// the catalog actually has recent additions.
	if shelf, ok := s.newForYouShelf(projection, view, cat, profile, now, exclude); ok {
		out = append(out, shelf)
	}
	// Every shelf above ranked with this one profile snapshot.
	for i := range out {
		out[i].logProfile = profile
	}
	return out
}

func (s *Server) topArtistShelf(projection *catalog.Projection, view *recs.LibraryView, profile *recs.Profile, now time.Time, exclude map[string]bool) (homeShelf, []recs.Scored, bool) {
	artists := profile.TopArtists(now, homePersonalShelfLimit)
	selected := make([]recs.ArtistScore, 0, homePersonalShelfLimit)
	for _, artist := range artists {
		if artist.Plays30 > 0 {
			selected = append(selected, artist)
		}
		if len(selected) == homePersonalShelfLimit {
			break
		}
	}
	if len(selected) < homeShelfMinItems {
		return homeShelf{}, nil, false
	}
	items := make([]homeItem, 0, homePersonalShelfLimit)
	logged := make([]recs.Scored, 0, homePersonalShelfLimit)
	used := make(map[string]bool)
	totalPlays := 0
	for _, artist := range selected {
		// The cached view is newest-first, so the first eligible unplayed
		// track wins; otherwise the newest eligible track is the fallback.
		var best, fallback *catalog.Track
		for _, track := range view.TracksByArtist[artist.ID] {
			if used[track.ID] || exclude["track:"+track.ID] {
				continue
			}
			if profile.Plays(track.ID) == 0 {
				best = track
				break
			}
			if fallback == nil {
				fallback = track
			}
		}
		if best == nil {
			best = fallback
		}
		if best == nil {
			continue
		}
		used[best.ID] = true
		items = append(items, homeItem{
			Type: "track", ID: best.ID, Title: best.Title, Subtitle: best.ArtistName,
			ArtURL: homeArtURL(projection, best),
		})
		logged = append(logged, recs.Scored{Track: &recs.Track{ID: best.ID},
			Contributions: []recs.Contribution{{Code: "artist_affinity", Value: artist.Score, Text: "Your most played this month"}}})
		totalPlays += artist.Plays30
	}
	if len(items) < homeShelfMinItems || totalPlays == 0 {
		return homeShelf{}, nil, false
	}
	reason := "Your top artists this month."
	return homeShelf{
		ID: "top-artists", Kind: "top_artists", Title: "Your top artists", Reason: &reason,
		Signals: []string{plural(totalPlays, "play") + " in the last 30 days"}, Dismissible: true,
		Items: items,
	}, logged, true
}

func (s *Server) newForYouShelf(projection *catalog.Projection, view *recs.LibraryView, cat *recs.Catalog, profile *recs.Profile, now time.Time, exclude map[string]bool) (homeShelf, bool) {
	cutoff := now.Add(-30 * 24 * time.Hour)
	recentIDs := make([]string, 0, recommendationNewForYouLimit)
	for _, track := range view.RecentAdded {
		if len(recentIDs) == recommendationNewForYouLimit {
			break
		}
		added := track.AddedAt
		if added.IsZero() {
			if album := projection.Albums[track.AlbumID]; album != nil {
				added = album.AddedAt
			}
		}
		if added.IsZero() || !added.After(cutoff) {
			break
		}
		recentIDs = append(recentIDs, track.ID)
	}
	scored := s.recs.Engine().Rank(recs.RankRequest{
		Catalog: cat, Profile: profile, Limit: homeRankedLimit, Now: now, PerArtist: 1, PerAlbum: 1, Exploration: true,
		Candidates: recentIDs,
		Filter: func(track *recs.Track) bool {
			added := track.AddedAt
			if added.IsZero() {
				if album := projection.Albums[track.AlbumID]; album != nil {
					added = album.AddedAt
				}
			}
			return !added.IsZero() && added.After(cutoff)
		},
	})
	items := scoredHomeItems(projection, scored, homePersonalShelfLimit, exclude)
	if len(items) < homeShelfMinItems {
		return homeShelf{}, false
	}
	reason := "New for you."
	rendered := renderedScored(homeTrackIDs(items), scored)
	return homeShelf{
		ID: "new-for-you", Kind: "new_for_you", Title: "New for you", Reason: &reason,
		Signals: newForYouSignals(rendered), Dismissible: true,
		Items: items, log: rendered,
	}, true
}

func scoredHomeItems(p *catalog.Projection, scored []recs.Scored, limit int, exclude map[string]bool) []homeItem {
	out := make([]homeItem, 0, limit)
	seen := make(map[string]bool)
	for _, item := range scored {
		if len(out) >= limit {
			break
		}
		track := p.Tracks[item.Track.ID]
		if track == nil || seen[track.ID] || exclude["track:"+track.ID] {
			continue
		}
		seen[track.ID] = true
		out = append(out, homeItem{
			Type: "track", ID: track.ID, Title: track.Title, Subtitle: track.ArtistName,
			ArtURL: homeArtURL(p, track),
		})
	}
	return out
}

func homeArtURL(p *catalog.Projection, track *catalog.Track) *string {
	if track.AlbumID != "" {
		if album := p.Albums[track.AlbumID]; album != nil {
			return pArtURL(album.ID, album.ArtTag, 320)
		}
	}
	return nil
}

// renderedScored returns the scored rows that actually made it into the
// response, in rendered order. The decision log must never record items that
// a signal filter, a shelf cap, or less_like_this removed.
func renderedScored(ids []string, scored []recs.Scored) []recs.Scored {
	if len(ids) == 0 || len(scored) == 0 {
		return nil
	}
	byID := make(map[string]recs.Scored, len(scored))
	for _, item := range scored {
		if item.Track != nil {
			byID[item.Track.ID] = item
		}
	}
	out := make([]recs.Scored, 0, len(ids))
	for _, id := range ids {
		if item, ok := byID[id]; ok {
			out = append(out, item)
		}
	}
	return out
}

// newForYouSignals claims profile fit only when the ranker actually computed a
// positive profile contribution for a rendered candidate.
func newForYouSignals(scored []recs.Scored) []string {
	signals := []string{"Added in the last 30 days"}
	for _, item := range scored {
		for _, contribution := range item.Contributions {
			if contribution.Code == "profile_similarity" && contribution.Value > 0 {
				return append(signals, "Fits your listening")
			}
		}
	}
	return signals
}

func homeTrackIDs(items []homeItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item.Type == "track" {
			out = append(out, item.ID)
		}
	}
	return out
}

func head(scored []recs.Scored, limit int) []recs.Scored {
	if len(scored) <= limit {
		return scored
	}
	return scored[:limit]
}

func scoredSignals(scored []recs.Scored, limit int) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, limit)
	for _, item := range scored {
		for _, signal := range item.SignalTexts(3) {
			if seen[signal] {
				continue
			}
			seen[signal] = true
			out = append(out, signal)
			if len(out) == limit {
				return out
			}
		}
	}
	return out
}

func newestPlayedTrack(p *catalog.Projection, history []store.HistoryEvent) string {
	for _, event := range history {
		if event.Event == "skip" {
			continue
		}
		if p.Tracks[event.TrackID] != nil {
			return event.TrackID
		}
	}
	return ""
}

func (s *Server) similar(w http.ResponseWriter, r *http.Request) {
	s.recommend(w, r, false)
}

func (s *Server) next(w http.ResponseWriter, r *http.Request) {
	s.recommend(w, r, true)
}

func (s *Server) recommend(w http.ResponseWriter, r *http.Request, next bool) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	key := "trackId"
	if next {
		key = "seedTrackId"
	}
	seedID := stringQuery(r, key)
	if seedID == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "A seed track is required.", 0, key)
		return
	}
	if !catalog.ValidID(seedID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid seed track.", 0, key)
		return
	}
	seed := projection.Tracks[seedID]
	if seed == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	limit, err := intQuery(r, "limit", 10)
	if err != nil || limit < 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid limit.", 0, "limit")
		return
	}
	if limit > 10 {
		limit = 10
	}
	exclude := parseExclude(r)
	if len(exclude) > 100 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Too many exclusions.", 0, "exclude")
		return
	}
	includeTracks := false
	if r.URL.Query().Has("include") {
		if next || strings.TrimSpace(r.URL.Query().Get("include")) != "tracks" {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown include value.", 0, "include")
			return
		}
		includeTracks = true
	}
	now := s.now().UTC()
	userID := auth.Session.UserID
	history, _ := s.store.RecentHistory(r.Context(), userID, recs.RequestHistoryWindow)
	feedback, _ := s.store.ActiveFeedback(r.Context(), userID, now)
	excluded := recommendationExclusions(projection, seed, exclude, history, feedback, now)

	var scored []recs.Scored
	var profile *recs.Profile
	surface := ""
	if s.recs != nil {
		cat := s.recs.Catalog(projection)
		mode := s.recs.Mode()
		var stats map[string]recs.TrackStat
		if mode != recs.ModeOff {
			s.recs.Observe(userID, cat, history, feedback)
			profile = s.recs.Profile(userID)
			stats = historyStats(r.Context(), s, userID, profile, history)
		}
		baseOpts := recs.BaselineOptions{TrackSeedGenres: true, RemoveHardGate: true, RepeatEvidence: true}
		switch mode {
		case recs.ModeOff:
			scored = nil
		case recs.ModeHeuristic:
			scored = recs.BaselineSeedRank(cat, seedID, excluded, stats, limit, baseOpts)
		default:
			retrievalLimit := limit * 3
			base := recs.BaselineSeedRank(cat, seedID, excluded, stats, retrievalLimit, baseOpts)
			if profile == nil {
				scored = head(base, limit)
			} else {
				candidates := make([]string, 0, len(base))
				for _, item := range base {
					if item.Track != nil {
						candidates = append(candidates, item.Track.ID)
					}
				}
				personal := s.recs.Engine().Rank(recs.RankRequest{
					Catalog: cat, Profile: profile, SeedID: seedID, Exclude: excluded,
					Candidates: candidates, Limit: retrievalLimit, Now: now,
					PerArtist: recommendationTracksPerArtist, PerAlbum: 1, Exploration: true,
				})
				// Keep the seed scorer's proven top five and let the stored
				// profile reorder the tail. Home carries the full profile
				// ranker; seed surfaces must not regress to a weaker blend.
				scored = recs.Fuse(base, personal, limit)
			}
		}
		surface = "similar"
		if next {
			surface = "next"
		}
	}
	out := s.recommendationItems(projection, seed, scored, limit, next, includeTracks)
	if s.recs != nil && surface != "" {
		rendered := make([]string, 0, len(out))
		for _, item := range out {
			if item.Type == "track" {
				rendered = append(rendered, item.ID)
			}
		}
		if logged := renderedScored(rendered, scored); len(logged) > 0 {
			s.recs.LogImpressions(userID, surface, profile, logged)
		}
	}
	writeJSON(w, http.StatusOK, recommendationResponse{Items: out, GeneratedAt: now})
}

// historyStats supplies the seed scorer's repeat/completion evidence without a
// lifetime GROUP BY on the request path. A rebuilt profile already holds the
// lifetime counters; the recent window overlays events newer than that build so
// a just-finished play is counted immediately. Accounts without a profile fall
// back to the store's bounded newest-window aggregate.
func historyStats(ctx context.Context, s *Server, userID string, profile *recs.Profile, history []store.HistoryEvent) map[string]recs.TrackStat {
	if profile != nil {
		out := make(map[string]recs.TrackStat, len(profile.Starts)+len(profile.Completes))
		for id, starts := range profile.Starts {
			out[id] = recs.TrackStat{Starts: starts, Completes: profile.Completes[id]}
		}
		for id, completes := range profile.Completes {
			if _, ok := out[id]; !ok {
				out[id] = recs.TrackStat{Completes: completes}
			}
		}
		for _, event := range history {
			if event.TrackID == "" || !event.At.After(profile.LastEventAt) {
				continue
			}
			stat, ok := out[event.TrackID]
			if !ok {
				stat = recs.TrackStat{}
			}
			switch event.Event {
			case "start":
				stat.Starts++
			case "complete":
				stat.Completes++
			default:
				continue
			}
			out[event.TrackID] = stat
		}
		return out
	}
	stats, _ := s.store.HistoryStats(ctx, userID)
	out := make(map[string]recs.TrackStat, len(stats))
	for id, stat := range stats {
		out[id] = recs.TrackStat{Starts: stat.Starts, Completes: stat.Completes}
	}
	return out
}

// recommendationExclusions is the shared exclusion set for similar and next.
// It mirrors the API contract: the seed, the seed album, the caller's queue,
// the last ten distinct played tracks, anything heard in the last six hours,
// and explicit "show less like this" feedback.
func recommendationExclusions(projection *catalog.Projection, seed *catalog.Track, requested []string, history []store.HistoryEvent, feedback []store.Feedback, now time.Time) map[string]bool {
	excluded := make(map[string]bool)
	add := func(id string) {
		if id != "" {
			excluded[id] = true
		}
	}
	add(seed.ID)
	if seed.AlbumID != "" {
		for _, track := range projection.TracksByAlbum[seed.AlbumID] {
			add(track.ID)
		}
	}
	for _, id := range requested {
		add(id)
	}

	// RecentHistory is already newest-first. A stable sort keeps the store's
	// insertion-order tie-break for callers that build the slice themselves.
	ordered := append([]store.HistoryEvent(nil), history...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].At.After(ordered[j].At)
	})
	recentCutoff := now.UTC().Add(-recommendationRecentWindow)
	played := 0
	seenPlayed := make(map[string]bool)
	for _, event := range ordered {
		if event.TrackID == "" {
			continue
		}
		if (event.Event == "start" || event.Event == "complete") && !seenPlayed[event.TrackID] && played < recommendationRecentPlayed {
			seenPlayed[event.TrackID] = true
			played++
			add(event.TrackID)
		}
		// A skip is not a completed play, but it is still too recent to offer
		// straight back to the listener.
		if !event.At.IsZero() && event.At.After(recentCutoff) {
			add(event.TrackID)
		}
	}

	for _, fb := range feedback {
		if fb.Action != "less_like_this" {
			continue
		}
		add(fb.ItemID)
		for _, track := range projection.TracksByAlbum[fb.ItemID] {
			add(track.ID)
		}
	}
	return excluded
}

func (s *Server) recommendationItems(projection *catalog.Projection, seed *catalog.Track, scored []recs.Scored, limit int, next bool, includeTracks bool) []recommendationItem {
	out := make([]recommendationItem, 0, limit)
	for _, candidate := range scored {
		if len(out) >= limit {
			break
		}
		track := projection.Tracks[candidate.Track.ID]
		if track == nil {
			// The ranked item vanished between ranking and DTO construction.
			continue
		}
		var fullTrack *trackDTO
		if includeTracks {
			dto := s.trackItem(projection, track)
			fullTrack = &dto
		}
		item := recommendationItem{
			Type: "track", ID: track.ID, Title: track.Title,
			Subtitle: strings.Join(nonEmpty(track.ArtistName, track.AlbumTitle), " · "),
			Signals:  candidate.SignalTexts(3), Track: fullTrack,
		}
		if item.Subtitle == "" {
			item.Subtitle = "Song"
		}
		if track.AlbumID != "" {
			if album := projection.Albums[track.AlbumID]; album != nil {
				item.ArtURL = s.artURL(album.ID, 320, album.ArtTag)
			}
		}
		// A candidate with no real signal is not a recommendation. Drop it
		// before it consumes an artist or album slot from a valid item.
		if len(item.Signals) == 0 {
			continue
		}
		if candidate.Exploration {
			item.Reason = "Something different."
		} else if next {
			item.Reason = "Keeps the same sound."
		} else {
			seedAlbum := projection.Albums[seed.AlbumID]
			title := seed.Title
			if seedAlbum != nil {
				title = seedAlbum.Title
			}
			item.Reason = "More like “" + title + "”."
		}
		out = append(out, item)
	}
	return out
}

func parseExclude(r *http.Request) []string {
	raw := strings.TrimSpace(r.URL.Query().Get("exclude"))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (s *Server) feedback(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	var body feedbackBody
	if !readJSON(w, r, &body) {
		return
	}
	body.FeedbackID = strings.TrimSpace(body.FeedbackID)
	body.ShelfID = strings.TrimSpace(body.ShelfID)
	body.ItemID = strings.TrimSpace(body.ItemID)
	if body.FeedbackID == "" || body.ShelfID == "" || (body.Action != "less_like_this" && body.Action != "dismiss_shelf") {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the feedback.", 0, "")
		return
	}
	if body.Action == "less_like_this" && body.ItemID == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Choose an item.", 0, "itemId")
		return
	}
	if body.ItemID != "" && !catalog.ValidID(body.ItemID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid item.", 0, "itemId")
		return
	}
	if body.ItemID != "" && projection.Albums[body.ItemID] == nil && projection.Tracks[body.ItemID] == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	now := s.now().UTC()
	if err := s.store.InsertFeedback(r.Context(), auth.Session.UserID, store.Feedback{
		FeedbackID: body.FeedbackID, ShelfID: body.ShelfID, ItemID: body.ItemID, Action: body.Action,
		CreatedAt: now, ExpiresAt: now.Add(30 * 24 * time.Hour),
	}); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save feedback.", 0, "")
		return
	}
	if s.recs != nil {
		s.recs.Notify(auth.Session.UserID)
	}
	writeNoContent(w)
}

func (s *Server) historyEvents(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	var body historyBody
	if !readJSON(w, r, &body) {
		return
	}
	if len(body.Events) == 0 || len(body.Events) > 50 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Send 1–50 events.", 0, "events")
		return
	}
	events := make([]store.HistoryEvent, 0, len(body.Events))
	for _, event := range body.Events {
		if event.EventID == "" || !catalog.ValidID(event.EventID) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Event ID is required.", 0, "eventId")
			return
		}
		switch event.Event {
		case "start", "complete", "skip":
		default:
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown history event.", 0, "event")
			return
		}
		switch event.Source {
		case "album", "search", "queue", "shelf", "download":
		default:
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Unknown history source.", 0, "source")
			return
		}
		if event.PositionMs < 0 {
			writeAPIError(w, http.StatusBadRequest, "invalid_range", "Position cannot be negative.", 0, "positionMs")
			return
		}
		if event.HistorySegmentID != "" && !catalog.ValidID(event.HistorySegmentID) {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "Check the request.", 0, "historySegmentId")
			return
		}
		track := projection.Tracks[event.TrackID]
		if track == nil {
			writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
			return
		}
		at := time.Time{}
		if event.At != "" {
			parsed, err := time.Parse(time.RFC3339, event.At)
			if err != nil {
				writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid event time.", 0, "at")
				return
			}
			at = parsed
		}
		events = append(events, store.HistoryEvent{
			EventID: event.EventID, TrackID: track.ID, AlbumID: track.AlbumID, ArtistID: track.ArtistID,
			Event: event.Event, PositionMs: event.PositionMs, Source: event.Source, At: at,
			SegmentID: event.HistorySegmentID,
		})
	}
	if err := s.store.InsertHistory(r.Context(), auth.Session.UserID, events); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal", "Could not save history.", 0, "")
		return
	}
	if s.recs != nil {
		for _, event := range events {
			at := event.At
			if at.IsZero() {
				at = s.now().UTC()
			}
			s.recs.LogOutcome(auth.Session.UserID, event.TrackID, event.Event, at)
		}
		s.recs.Notify(auth.Session.UserID)
	}
	writeNoContent(w)
}
