package recs

import (
	"sort"
	"time"
)

// PlaylistRankFunc ranks suggestions for one synthetic playlist.
type PlaylistRankFunc func(cat *Catalog, profile *Profile, userID string, playlist []string, exclude map[string]bool, limit int) []string

const (
	replayPlaylistMin      = 5
	replayPlaylistMax      = 15
	replayPlaylistRelevant = 3
)

// EvaluatePlaylist replays playlist suggestions. For each listener the theme
// is the genre of the artist they completed most in the training window; the
// synthetic playlist is up to fifteen tracks they completed in that genre; the
// relevant set is what they completed in that genre in the held-out window
// and had not put in the playlist. Only the playlist is withheld from the
// ranking, because suggesting a loved song that is not yet in the list is the
// point of the feature. Metrics reuse the Home definitions (graded NDCG@10
// over every held-out hit), so the numbers are comparable and the paired
// bootstrap applies unchanged.
//
// The corpus is synthetic: the lift shows the ranker uses a listener's
// history the way the generator makes listeners behave. It is not a claim
// about real listening.
func EvaluatePlaylist(ds *Dataset, rank PlaylistRankFunc, limit int) EvalResult {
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
		var train, heldout []Event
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
		trainTracks := make(map[string]bool)
		completes := make(map[string]int)
		artistCompletes := make(map[string]int)
		for _, e := range train {
			if e.Event == "start" || e.Event == "complete" {
				trainTracks[e.TrackID] = true
			}
			if e.Event == "complete" {
				completes[e.TrackID]++
				if track := cat.Tracks[e.TrackID]; track != nil {
					artistCompletes[track.ArtistID]++
				}
			}
		}
		theme := replayTheme(cat, artistCompletes)
		if theme == "" {
			continue
		}
		playlist := replayPlaylist(cat, completes, theme)
		if len(playlist) < replayPlaylistMin {
			continue
		}
		inPlaylist := make(map[string]bool, len(playlist))
		for _, id := range playlist {
			inPlaylist[id] = true
		}
		relevant := make(map[string]bool)
		for _, e := range heldout {
			if e.Event != "complete" || inPlaylist[e.TrackID] {
				continue
			}
			if track := cat.Tracks[e.TrackID]; track != nil && hasString(trackGenres(cat, track), theme) {
				relevant[e.TrackID] = true
			}
		}
		if len(relevant) < replayPlaylistRelevant {
			continue
		}
		favorites := make([]string, 0, len(user.Favorites))
		for _, id := range user.Favorites {
			if trainTracks[id] {
				favorites = append(favorites, id)
			}
		}
		profile := BuildProfile(user.ID, cat, train, favorites, nil, ds.Now, defaultHalfLife)
		ids := rank(cat, profile, user.ID, playlist, inPlaylist, limit)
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

// replayTheme is the most common genre of the most-completed artist.
func replayTheme(cat *Catalog, artistCompletes map[string]int) string {
	anchor, best := "", 0
	for artist, n := range artistCompletes {
		if artist != "" && (n > best || (n == best && artist < anchor)) {
			anchor, best = artist, n
		}
	}
	if anchor == "" {
		return ""
	}
	counts := make(map[string]int)
	for _, id := range cat.TrackIDs {
		track := cat.Tracks[id]
		if track.ArtistID != anchor {
			continue
		}
		for _, genre := range trackGenres(cat, track) {
			counts[genre]++
		}
	}
	theme, top := "", 0
	for genre, n := range counts {
		if n > top || (n == top && genre < theme) {
			theme, top = genre, n
		}
	}
	return theme
}

// replayPlaylist is the listener's most-completed training tracks in the theme.
func replayPlaylist(cat *Catalog, completes map[string]int, theme string) []string {
	type row struct {
		id string
		n  int
	}
	rows := make([]row, 0, len(completes))
	for id, n := range completes {
		if track := cat.Tracks[id]; track != nil && hasString(trackGenres(cat, track), theme) {
			rows = append(rows, row{id, n})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].id < rows[j].id
	})
	if len(rows) > replayPlaylistMax {
		rows = rows[:replayPlaylistMax]
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.id)
	}
	return out
}

func hasString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
