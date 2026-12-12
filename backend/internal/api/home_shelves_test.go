package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

// On a catalog larger than the shelf caps, Home fills its rows: state shelves
// carry up to 24 items, personalized shelves up to 16, with no duplicates
// across shelves, and the decision log contains exactly the rendered
// personalized items. The canonical 24-track fixture library cannot show
// this: its wider recently_added shelf consumes every track.
func TestBuildHomeFillsShelvesAndLogsOnlyRendered(t *testing.T) {
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	projection := syntheticProjection(4000, now)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	manager := recs.NewManager(recs.Options{
		Store:  st,
		Config: recs.Config{Mode: recs.ModeHybrid, HalfLife: 90},
		Now:    func() time.Time { return now },
	})
	defer manager.Close()
	cat := manager.Catalog(projection)

	// Recent plays across eight artists (top-artist counts, more-like seed)
	// and old plays from 120 days ago (rediscover candidates).
	var history []store.HistoryEvent
	addPlay := func(trackID, eventID string, at time.Time) {
		history = append(history,
			store.HistoryEvent{EventID: eventID + "-start", TrackID: trackID, Event: "start", Source: "queue", At: at},
			store.HistoryEvent{EventID: eventID + "-done", TrackID: trackID, Event: "complete", PositionMs: 190000, Source: "queue", At: at.Add(3 * time.Minute)},
		)
	}
	for i := 0; i < 8; i++ {
		addPlay(fmt.Sprintf("trk-%05d", i*10+1), fmt.Sprintf("evt-recent-%d", i), now.Add(-time.Duration(i+1)*24*time.Hour))
	}
	for i := 0; i < 8; i++ {
		addPlay(fmt.Sprintf("trk-%05d", (20+i)*10+1), fmt.Sprintf("evt-old-%d", i), now.Add(-time.Duration(120+i)*24*time.Hour))
	}
	if err := manager.RebuildNow(context.Background(), "shelf-user", cat, history, nil); err != nil {
		t.Fatal(err)
	}
	server := &Server{recs: manager, now: func() time.Time { return now }}
	response := server.buildHome("shelf-user", projection, history, nil, nil)

	byKind := make(map[string]homeShelf)
	seen := make(map[string]bool)
	renderedTracks := make(map[string]bool)
	for _, shelf := range response.Shelves {
		byKind[shelf.Kind] = shelf
		if len(shelf.Items) < homeShelfMinItems {
			t.Fatalf("shelf %s has %d items, want at least %d", shelf.ID, len(shelf.Items), homeShelfMinItems)
		}
		for _, item := range shelf.Items {
			key := item.Type + ":" + item.ID
			if seen[key] {
				t.Fatalf("duplicate item across shelves: %s", key)
			}
			seen[key] = true
			if item.Type == "track" {
				renderedTracks[item.ID] = true
			}
		}
	}
	for _, shelf := range response.Shelves {
		t.Logf("shelf %s (%s): %d items", shelf.ID, shelf.Kind, len(shelf.Items))
	}
	added, ok := byKind["recently_added"]
	if !ok || len(added.Items) != homeStateShelfLimit {
		t.Fatalf("recently_added = %+v, want %d items", added, homeStateShelfLimit)
	}
	personal := map[string]bool{
		"more_like": true, "rediscover": true, "top_artists": true, "new_for_you": true,
	}
	personalSeen := 0
	for kind := range personal {
		shelf, present := byKind[kind]
		if !present {
			continue
		}
		personalSeen++
		if len(shelf.Items) > homePersonalShelfLimit {
			t.Fatalf("%s has %d items, want at most %d", kind, len(shelf.Items), homePersonalShelfLimit)
		}
		if shelf.Reason == nil || *shelf.Reason == "" || len(shelf.Signals) == 0 {
			t.Fatalf("personal shelf %s lacks reason/signals: %+v", kind, shelf)
		}
	}
	if personalSeen == 0 {
		t.Fatalf("no personalized shelves on a 4000-track catalog: %+v", response.Shelves)
	}

	// Decision logging: every Home row the worker persists must be an item
	// that was actually rendered, stamped with the ranking profile version.
	profile := manager.Profile("shelf-user")
	if profile == nil {
		t.Fatal("profile missing after rebuild")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var rows []store.RecDecision
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ = st.RecentRecDecisions(ctx, "shelf-user", 500)
		found := false
		for _, row := range rows {
			if row.Surface == "home" {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logged := 0
	for _, row := range rows {
		if row.Surface != "home" {
			continue
		}
		logged++
		if !renderedTracks[row.ItemID] {
			t.Fatalf("Home logged %s, which is not in the rendered shelves", row.ItemID)
		}
		if row.ModelVersion != profile.Version {
			t.Fatalf("Home decision version %d != profile %d", row.ModelVersion, profile.Version)
		}
	}
	if logged == 0 {
		t.Fatal("personalized shelves rendered but no Home impressions were logged")
	}
}
