package recs

import (
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestDatasetFromStoredHistory(t *testing.T) {
	cat := testCatalog(30)
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	ds := DatasetFromStoredHistory(cat, []StoredUserHistory{{
		ID: "jf-user-a",
		Events: []store.HistoryEvent{
			{EventID: "e1", TrackID: "trk-1", Event: "start", At: now.Add(-time.Hour)},
			{EventID: "e2", TrackID: "trk-1", Event: "complete", At: now.Add(-50 * time.Minute)},
		},
		Favorites: []string{"trk-2"},
	}}, now, EvalConfig{Seed: 1, Users: 1})
	if len(ds.Users) != 1 || len(ds.Users[0].Events) != 2 || ds.Users[0].ID != "jf-user-a" {
		t.Fatalf("dataset = %+v", ds)
	}
	if ds.Users[0].Favorites[0] != "trk-2" {
		t.Fatalf("favorites = %+v", ds.Users[0].Favorites)
	}
}
