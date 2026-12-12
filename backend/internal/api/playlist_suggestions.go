package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/recs"
)

const (
	playlistSuggestionDefault  = 12
	playlistSuggestionMax      = 20
	playlistSuggestionExcludes = 100
	playlistSuggestionSurface  = "playlist"
)

// suggestionCacheValue is the cached, ranked outcome for one account,
// playlist, limit, and exclusion set. It holds IDs and explanations only; the
// track DTOs are rebuilt from the current projection on every response, so a
// favorite change or a track that left the library is reflected immediately.
type suggestionCacheValue struct {
	reason string
	items  []cachedSuggestion
}

type cachedSuggestion struct {
	id      string
	signals []string
}

// playlistSuggestions serves GET /playlists/{playlistID}/suggestions. It reads
// the playlist exactly as the detail route does (a playlist this account
// cannot read is a 404/403 before anything is ranked), seeds the ranker with
// the playlist's tracks that this account can see, and uses only this
// account's own taste profile.
func (s *Server) playlistSuggestions(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	appID := r.PathValue("playlistID")
	if !playlistIDPattern.MatchString(appID) {
		writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid playlist.", 0, "")
		return
	}
	limit, err := intQuery(r, "limit", playlistSuggestionDefault)
	if err != nil || limit < 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid limit.", 0, "limit")
		return
	}
	if limit > playlistSuggestionMax {
		limit = playlistSuggestionMax
	}
	exclude := parseExclude(r)
	if len(exclude) > playlistSuggestionExcludes {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Too many exclusions.", 0, "exclude")
		return
	}
	for _, id := range exclude {
		if !catalog.ValidID(id) {
			writeAPIError(w, http.StatusBadRequest, "invalid_id", "Invalid exclusion.", 0, "exclude")
			return
		}
	}
	now := s.now().UTC()
	userID := auth.Session.UserID

	cacheKey := suggestionCacheKey(s.playlistAccountKey(auth), appID, limit, exclude)
	if cached, ok := s.playlists.cachedRead(cacheKey, now); ok {
		if value, ok := cached.(suggestionCacheValue); ok {
			if projection, _, err := s.projections.GetCached(s.catalogUser(auth)); err == nil {
				writeJSON(w, http.StatusOK, s.suggestionResponse(projection, value, now))
				return
			}
		}
	}

	snapshot, err := s.readPlaylist(r.Context(), auth, appID, true)
	if err != nil {
		s.handlePlaylistReadError(w, auth, err)
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	visible, _ := s.playlistVisibleTracks(projection, snapshot)

	value := suggestionCacheValue{reason: suggestionReason(snapshot.Item.Name)}
	var scored []recs.Scored
	var profile *recs.Profile
	if s.recs != nil && s.recs.Mode() != recs.ModeOff && len(visible) > 0 {
		cat := s.recs.Catalog(projection)
		seeds := make([]string, 0, len(visible))
		skip := make(map[string]bool, len(visible)+len(exclude))
		for _, entry := range visible {
			seeds = append(seeds, entry.track.ID)
			skip[entry.track.ID] = true
		}
		for _, id := range exclude {
			skip[id] = true
		}
		history, _ := s.store.RecentHistory(r.Context(), userID, recs.RequestHistoryWindow)
		feedback, _ := s.store.ActiveFeedback(r.Context(), userID, now)
		for _, fb := range feedback {
			// "Show less like this" applies here as it does everywhere else.
			if fb.Action != "less_like_this" {
				continue
			}
			skip[fb.ItemID] = true
			for _, track := range projection.TracksByAlbum[fb.ItemID] {
				skip[track.ID] = true
			}
		}
		mode := s.recs.Mode()
		if mode == recs.ModeHybrid {
			s.recs.Observe(userID, cat, history, feedback)
			profile = s.recs.Profile(userID)
		}
		scored = s.recs.Engine().RankPlaylist(recs.PlaylistRequest{
			Catalog: cat, Profile: profile, SeedIDs: seeds, Exclude: skip,
			Limit: limit, PerArtist: recommendationTracksPerArtist, Now: now,
			// Heuristic mode is the non-personal formula: the playlist alone.
			ContentOnly: mode != recs.ModeHybrid,
		})
		for _, item := range scored {
			value.items = append(value.items, cachedSuggestion{id: item.Track.ID, signals: item.SignalTexts(3)})
		}
	}
	response := s.suggestionResponse(projection, value, now)
	if s.recs != nil && len(response.Items) > 0 {
		// Log what was rendered, once per computation. A cache hit re-serves
		// the same impressions and is not logged again.
		rendered := make([]string, 0, len(response.Items))
		for _, item := range response.Items {
			rendered = append(rendered, item.ID)
		}
		if logged := renderedScored(rendered, scored); len(logged) > 0 {
			s.recs.LogImpressions(userID, playlistSuggestionSurface, profile, logged)
		}
	}
	// Cache only what was rendered, so a hit cannot resurface an item that a
	// DTO filter dropped.
	kept := suggestionCacheValue{reason: value.reason}
	for _, item := range response.Items {
		for _, cached := range value.items {
			if cached.id == item.ID {
				kept.items = append(kept.items, cached)
				break
			}
		}
	}
	s.playlists.keepRead(cacheKey, kept, now)
	writeJSON(w, http.StatusOK, response)
}

// suggestionResponse turns ranked IDs into the same item shape as Related,
// always with the full track. A song absent from the current visible
// projection, or one with no computed signal, is not a suggestion.
func (s *Server) suggestionResponse(projection *catalog.Projection, value suggestionCacheValue, now time.Time) recommendationResponse {
	items := make([]recommendationItem, 0, len(value.items))
	reason := value.reason
	for _, entry := range value.items {
		track := projection.Tracks[entry.id]
		if track == nil || len(entry.signals) == 0 {
			continue
		}
		dto := s.trackItem(projection, track)
		item := recommendationItem{
			Type: "track", ID: track.ID, Title: track.Title,
			Subtitle: strings.Join(nonEmpty(track.ArtistName, track.AlbumTitle), " · "),
			Reason:   reason, Signals: entry.signals, Track: &dto,
		}
		if item.Subtitle == "" {
			item.Subtitle = "Song"
		}
		if track.AlbumID != "" {
			if album := projection.Albums[track.AlbumID]; album != nil {
				item.ArtURL = s.artURL(album.ID, 320, album.ArtTag)
			}
		}
		items = append(items, item)
	}
	return recommendationResponse{Items: items, GeneratedAt: now}
}

func suggestionCacheKey(account, playlistID string, limit int, exclude []string) string {
	sorted := append([]string(nil), exclude...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(strings.Join(sorted, ",")))
	return strings.Join([]string{
		"suggest", account, playlistID, strconv.Itoa(limit), hex.EncodeToString(sum[:8]),
	}, "\x00")
}

func suggestionReason(playlistName string) string {
	if name := strings.TrimSpace(playlistName); name != "" {
		return "Fits “" + name + "”."
	}
	return "Fits this playlist."
}
