package recs

import (
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// StoredUserHistory is the replay input taken from the production history
// tables. It is converted, never mutated.
type StoredUserHistory struct {
	ID        string
	Events    []store.HistoryEvent
	Favorites []string
}

// DatasetFromStoredHistory lets the offline harness replay real local history
// without a Jellyfin call. The catalog must already be built from the visible
// projection; event rows from another account are never merged.
func DatasetFromStoredHistory(cat *Catalog, users []StoredUserHistory, now time.Time, cfg EvalConfig) *Dataset {
	cfg = cfg.normalized()
	ds := &Dataset{Config: cfg, Catalog: cat, Now: now}
	for _, user := range users {
		events := make([]Event, 0, len(user.Events))
		for _, event := range user.Events {
			events = append(events, Event{
				EventID: event.EventID, TrackID: event.TrackID, AlbumID: event.AlbumID,
				ArtistID: event.ArtistID, Event: event.Event, PositionMs: event.PositionMs,
				Source: event.Source, At: event.At,
			})
		}
		ds.Users = append(ds.Users, EvalUser{ID: user.ID, Events: events, Favorites: user.Favorites})
	}
	return ds
}
