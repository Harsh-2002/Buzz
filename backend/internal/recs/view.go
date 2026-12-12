package recs

import (
	"sort"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

// LibraryView is the immutable Home ordering of one account's visible
// projection. Building it is a full-library sort; Home reuses it until the
// projection pointer changes, so a request does not re-sort 20,000 tracks for
// Recently added, Liked, Genres, and top-artist slots.
type LibraryView struct {
	// RecentAdded is ordered by album added time, then album/disc/track/title/id.
	RecentAdded []*catalog.Track
	// ByTitle is ordered by track title, then id. Callers filter live state.
	ByTitle []*catalog.Track
	// Genres contains only genres with at least one album, ordered by id.
	Genres []*catalog.Genre
	// TracksByArtist is ordered newest-added first, then by id.
	TracksByArtist map[string][]*catalog.Track
}

// BuildLibraryView computes the orderings once for a projection.
func BuildLibraryView(p *catalog.Projection) *LibraryView {
	if p == nil {
		return nil
	}
	v := &LibraryView{
		RecentAdded:    make([]*catalog.Track, 0, len(p.Tracks)),
		ByTitle:        make([]*catalog.Track, 0, len(p.Tracks)),
		Genres:         make([]*catalog.Genre, 0, len(p.Genres)),
		TracksByArtist: make(map[string][]*catalog.Track),
	}
	for _, track := range p.Tracks {
		v.RecentAdded = append(v.RecentAdded, track)
		v.ByTitle = append(v.ByTitle, track)
		if track.ArtistID != "" {
			v.TracksByArtist[track.ArtistID] = append(v.TracksByArtist[track.ArtistID], track)
		}
	}
	sort.SliceStable(v.RecentAdded, func(i, j int) bool {
		a, b := v.RecentAdded[i], v.RecentAdded[j]
		aa, ba := p.Albums[a.AlbumID], p.Albums[b.AlbumID]
		var at, bt = a.AddedAt, b.AddedAt
		if aa != nil {
			at = aa.AddedAt
		}
		if ba != nil {
			bt = ba.AddedAt
		}
		if !at.Equal(bt) {
			return at.After(bt)
		}
		if a.AlbumID != b.AlbumID {
			return a.AlbumID < b.AlbumID
		}
		if a.Disc != b.Disc {
			return a.Disc < b.Disc
		}
		if a.No != b.No {
			return a.No < b.No
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
	sort.SliceStable(v.ByTitle, func(i, j int) bool {
		if v.ByTitle[i].Title != v.ByTitle[j].Title {
			return v.ByTitle[i].Title < v.ByTitle[j].Title
		}
		return v.ByTitle[i].ID < v.ByTitle[j].ID
	})
	for _, genre := range p.Genres {
		if len(genre.AlbumIDs) > 0 {
			v.Genres = append(v.Genres, genre)
		}
	}
	sort.SliceStable(v.Genres, func(i, j int) bool { return v.Genres[i].ID < v.Genres[j].ID })
	for id := range v.TracksByArtist {
		tracks := v.TracksByArtist[id]
		sort.SliceStable(tracks, func(i, j int) bool {
			if !tracks[i].AddedAt.Equal(tracks[j].AddedAt) {
				return tracks[i].AddedAt.After(tracks[j].AddedAt)
			}
			return tracks[i].ID < tracks[j].ID
		})
	}
	return v
}
