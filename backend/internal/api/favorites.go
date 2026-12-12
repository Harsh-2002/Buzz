package api

import (
	"net/http"
	"sort"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

func (s *Server) trackFavorite(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getFreshProjection(w, r, auth)
	if !ok {
		return
	}
	track := projection.Tracks[r.PathValue("trackID")]
	if track == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	favorite := r.Method == http.MethodPut
	if err := s.jellyfin.Favorite(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, track.SourceID, favorite); err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	projection.SetFavorite(track.ID, favorite)
	if s.recs != nil {
		// Publish the new favorite into the cached engine catalog before the
		// worker is woken; otherwise a fast rebuild reads stale favorites and
		// clears the dirty flag without the new affinity.
		s.recs.RefreshCatalog(projection)
		s.recs.Notify(auth.Session.UserID)
	}
	writeJSON(w, http.StatusOK, struct {
		Favorite bool     `json:"favorite"`
		Track    trackDTO `json:"track"`
	}{Favorite: favorite, Track: s.trackItem(projection, track)})
}

func (s *Server) albumFavorite(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.requireMutation(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getFreshProjection(w, r, auth)
	if !ok {
		return
	}
	album := projection.Albums[r.PathValue("albumID")]
	if album == nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	favorite := r.Method == http.MethodPut
	if err := s.jellyfin.Favorite(r.Context(), auth.Session.Token, auth.Session.DeviceID, auth.Session.UserID, album.SourceID, favorite); err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	projection.SetFavorite(album.ID, favorite)
	if s.recs != nil {
		s.recs.RefreshCatalog(projection)
		s.recs.Notify(auth.Session.UserID)
	}
	writeJSON(w, http.StatusOK, struct {
		Favorite bool         `json:"favorite"`
		Album    albumSummary `json:"album"`
	}{Favorite: favorite, Album: s.albumSummary(projection, album, 320)})
}

type artTarget struct {
	appID    string
	sourceID string
	tag      string
}

func (s *Server) art(w http.ResponseWriter, r *http.Request) {
	auth, ok := s.getSessionAuth(w, r)
	if !ok {
		return
	}
	projection, _, ok := s.getProjection(w, r, auth)
	if !ok {
		return
	}
	target, ok := s.resolveArt(projection, r.PathValue("itemID"))
	if !ok || target.tag == "" || target.sourceID == "" {
		writeAPIError(w, http.StatusNotFound, "not_found", "Not found.", 0, "")
		return
	}
	width, ok := artWidth(r)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "Invalid artwork width.", 0, "w")
		return
	}
	data, upstreamType, err := s.jellyfin.Image(r.Context(), auth.Session.Token, auth.Session.DeviceID, target.sourceID, target.tag, width)
	if err != nil {
		s.handleUpstreamError(w, auth, err)
		return
	}
	validatedType, err := validateImage(data, upstreamType)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, "server_bad_response", "The music server returned unusable artwork.", 0, "")
		return
	}
	etag := `"` + target.tag + "-" + itoa(width) + `"`
	if r.Header.Get("If-None-Match") == etag {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", validatedType)
	w.Header().Set("Content-Length", itoa(len(data)))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) resolveArt(p *catalog.Projection, itemID string) (artTarget, bool) {
	if album := p.Albums[itemID]; album != nil {
		return artTarget{appID: album.ID, sourceID: album.ArtSourceID, tag: album.ArtTag}, true
	}
	if track := p.Tracks[itemID]; track != nil {
		return artTarget{appID: track.ID, sourceID: track.ArtSourceID, tag: track.ArtTag}, true
	}
	if artist := p.Artists[itemID]; artist != nil {
		for _, albumID := range sortedArtistAlbums(p, artist) {
			album := p.Albums[albumID]
			if album != nil && album.ArtTag != "" {
				return artTarget{appID: artist.ID, sourceID: album.ArtSourceID, tag: album.ArtTag}, true
			}
		}
	}
	return artTarget{}, false
}

func sortedArtistAlbums(p *catalog.Projection, artist *catalog.Artist) []string {
	albums := make([]*catalog.Album, 0, len(artist.AlbumIDs)+len(artist.AppearsOnIDs))
	for _, id := range artist.AlbumIDs {
		if album := p.Albums[id]; album != nil {
			albums = append(albums, album)
		}
	}
	for _, id := range artist.AppearsOnIDs {
		if album := p.Albums[id]; album != nil {
			albums = append(albums, album)
		}
	}
	sort.SliceStable(albums, func(i, j int) bool {
		if albums[i].Title != albums[j].Title {
			return albums[i].Title < albums[j].Title
		}
		return albums[i].ID < albums[j].ID
	})
	out := make([]string, 0, len(albums))
	for _, album := range albums {
		out = append(out, album.ID)
	}
	return out
}
