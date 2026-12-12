package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
	"github.com/Harsh-2002/Buzz/backend/internal/jellyfin"
)

type partyTrack struct {
	dto        *trackDTO
	track      *catalog.Track
	durationMs int64
}

// Use the caller's projection to resolve app IDs and build DTOs. Only IDs
// confirmed by a live, user-and-library-scoped query can appear in the DTO.
// Includes related albums because the Track DTO can contain album metadata.
func (s *Server) partyVisibleTracks(ctx context.Context, auth *sessionAuth, entries []partyEntry) (map[string]partyTrack, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	user := s.catalogUser(auth)
	projection, _, err := s.projections.GetCached(user)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{})
	for _, entry := range entries {
		if track := projection.Tracks[entry.trackID]; track != nil {
			ids[track.SourceID] = struct{}{}
			if album := projection.Albums[track.AlbumID]; album != nil {
				ids[album.SourceID] = struct{}{}
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	if err := s.projections.AuthorizeLibrary(ctx, user, projection.Library.SourceID); err != nil {
		return nil, err
	}
	page, err := s.jellyfin.Items(ctx, user.Token, user.DeviceID, jellyfin.ItemsParams{
		UserID: user.ID, ParentID: projection.Library.SourceID, Recursive: true,
		IncludeItemTypes: "MusicAlbum,Audio", Limit: len(ids), ItemIDs: slices.Sorted(maps.Keys(ids)),
	})
	if err != nil {
		return nil, err
	}
	visible := make(map[string]jellyfin.BaseItem)
	for _, item := range page.Items {
		if _, known := ids[item.ID]; known {
			visible[item.ID] = item
		}
	}
	tracks := make(map[string]partyTrack)
	for _, entry := range entries {
		track := projection.Tracks[entry.trackID]
		if track == nil || tracks[entry.trackID].dto != nil {
			continue
		}
		item := visible[track.SourceID]
		if item.Type != "Audio" {
			continue
		}
		if track.AlbumID != "" {
			album := projection.Albums[track.AlbumID]
			if album == nil || visible[album.SourceID].Type != "MusicAlbum" || item.AlbumID != album.SourceID {
				continue
			}
		}
		dto := s.trackItem(projection, track)
		tracks[entry.trackID] = partyTrack{
			dto: &dto, track: track, durationMs: max(0, item.RunTimeTicks/10_000),
		}
	}
	return tracks, nil
}

func (s *Server) requirePartyTrack(w http.ResponseWriter, auth *sessionAuth, track partyTrack, err error) bool {
	switch {
	case errors.Is(err, catalog.ErrNoMusicLibrary), errors.Is(err, catalog.ErrLibraryNotVisible):
		partyError(w, http.StatusNotFound)
	case errors.Is(err, catalog.ErrBuilding):
		s.handleCatalogError(w, err)
	case err != nil:
		s.handleUpstreamError(w, auth, err)
	case track.dto == nil:
		partyError(w, http.StatusNotFound)
	default:
		return true
	}
	return false
}

// partyPlayable confirms that the host can play the selected entry either
// directly in one of its declared formats or through Jellyfin's MP3 encoder.
// It never starts an encode.
func (s *Server) partyPlayable(w http.ResponseWriter, ctx context.Context, auth *sessionAuth, track partyTrack, formats playbackFormats) bool {
	plan, err := s.resolvePartyAudio(ctx, auth, track, formats, 0)
	if s.handleUpstreamError(w, auth, err) {
		return false
	}
	if plan.Source.SourceID == "" {
		partyUnsupportedMedia(w)
		return false
	}
	return true
}
