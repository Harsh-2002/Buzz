package api_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestDecisionLogMatchesRenderedRecommendations(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	var events []map[string]any
	for i, id := range []string{"trk-101", "trk-105", "trk-109", "trk-113", "trk-117", "trk-102"} {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		events = append(events, event(fmt.Sprintf("evt-log-%d-start", i), id, "start", at))
		events = append(events, event(fmt.Sprintf("evt-log-%d-done", i), id, "complete", at.Add(2*time.Minute)))
	}
	h.addHistory("fixture-usr-a", events)
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-a", 5)
	h.waitProfileSettled("jf-user-a")

	start := time.Now().UTC().Add(-time.Millisecond)
	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101&limit=10")
	h.waitProfileSettled("jf-user-a")
	if len(response.Items) == 0 {
		t.Fatal("no recommendations to log")
	}
	expected := make(map[string]bool, len(response.Items))
	for _, item := range response.Items {
		expected[item.ID] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var rows []store.RecDecision
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ = h.app.Store.RecentRecDecisions(ctx, "jf-user-a", 100)
		count := 0
		for _, row := range rows {
			if row.Surface == "similar" && !row.CreatedAt.Before(start) {
				count++
			}
		}
		if count >= len(expected) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	profile := h.app.Recs.Profile("jf-user-a")
	if profile == nil {
		t.Fatal("profile missing")
	}
	logged := make(map[string]bool)
	for _, row := range rows {
		if row.Surface != "similar" || row.CreatedAt.Before(start) {
			continue
		}
		if !expected[row.ItemID] {
			t.Fatalf("logged unseen item %s; rendered %v", row.ItemID, expected)
		}
		if row.ModelVersion != profile.Version {
			t.Fatalf("decision used model version %d, user's profile is %d", row.ModelVersion, profile.Version)
		}
		logged[row.ItemID] = true
	}
	if len(logged) != len(expected) {
		t.Fatalf("logged %d rendered items, response had %d: %v", len(logged), len(expected), logged)
	}
}

func TestFavoriteRebuildUsesFreshCatalogAndAlbumTracks(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	h.homeShelves()
	h.waitProfile("jf-user-a")

	// A track favorite must reach the profile even when the worker wakes
	// immediately after the write.
	resp, data := h.do(http.MethodPut, "/api/v1/tracks/trk-102/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("track favorite = %d: %s", resp.StatusCode, string(data))
	}
	waitFavorite := func(itemID string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if profile := h.app.Recs.Profile("jf-user-a"); profile != nil && profile.FavoriteItems[itemID] {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("favorite %s never reached the recommendation profile", itemID)
	}
	waitFavorite("trk-102")
	if profile := h.app.Recs.Profile("jf-user-a"); profile == nil || profile.Items["trk-102"] <= 0 {
		t.Fatalf("favorite track has no affinity: %+v", profile)
	}

	// Album favorites are expanded to their tracks.
	resp, data = h.do(http.MethodPut, "/api/v1/albums/alb-3/favorite", h.csrf, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("album favorite = %d: %s", resp.StatusCode, string(data))
	}
	waitFavorite("trk-110")
	if profile := h.app.Recs.Profile("jf-user-a"); profile == nil || profile.Items["trk-110"] <= 0 {
		t.Fatalf("album favorite track has no affinity: %+v", profile)
	}
}

func TestBecauseArtistUsesFullProfileWindowBeyondFiveHundredEvents(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	// Observe the catalog so the worker has one, then write a full month of
	// history directly and let the profile build from all of it.
	h.homeShelves()
	now := time.Now().UTC()
	events := make([]store.HistoryEvent, 0, 1300)
	for i := 0; i < 800; i++ {
		events = append(events, store.HistoryEvent{
			EventID: fmt.Sprintf("review-a-%d", i), TrackID: "trk-101", AlbumID: "alb-1", ArtistID: "art-1",
			Event: "complete", PositionMs: 200000, Source: "queue", At: now.Add(-3*time.Hour + time.Duration(i)*time.Second),
		})
	}
	for i := 0; i < 500; i++ {
		events = append(events, store.HistoryEvent{
			EventID: fmt.Sprintf("review-b-%d", i), TrackID: "trk-105", AlbumID: "alb-2", ArtistID: "art-2",
			Event: "complete", PositionMs: 200000, Source: "queue", At: now.Add(-10*time.Minute + time.Duration(i)*time.Second),
		})
	}
	if err := h.app.Store.InsertHistory(context.Background(), "jf-user-a", events); err != nil {
		t.Fatal(err)
	}
	h.app.Recs.Notify("jf-user-a")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if profile := h.app.Recs.Profile("jf-user-a"); profile != nil && profile.ArtistCompletes30["art-1"] >= 800 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	profile := h.app.Recs.Profile("jf-user-a")
	if profile == nil || profile.ArtistCompletes30["art-1"] < 800 {
		t.Fatalf("profile did not count the full 30-day window: %+v", profile)
	}
	found := false
	for _, shelf := range h.homeShelves() {
		if shelf.Kind != "because_artist" {
			continue
		}
		found = true
		if !strings.Contains(shelf.Title, "Aster Vale") {
			t.Fatalf("because_artist chose %q, want the artist with 800 completes", shelf.Title)
		}
	}
	if !found {
		t.Fatal("because_artist shelf missing")
	}
}

func TestDecisionLogUsesTheListenersProfileVersion(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	for i, id := range []string{"trk-101", "trk-105", "trk-109", "trk-113", "trk-117", "trk-102"} {
		h.addHistory("fixture-usr-a", []map[string]any{
			event(fmt.Sprintf("evt-a-version-%d-start", i), id, "start", now.Add(-time.Duration(i+1)*time.Hour)),
			event(fmt.Sprintf("evt-a-version-%d-done", i), id, "complete", now.Add(-time.Duration(i+1)*time.Hour+2*time.Minute)),
		})
	}
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-a", 5)
	h.waitProfileSettled("jf-user-a")
	aVersion := h.app.Recs.Profile("jf-user-a").Version

	// A second account rebuild bumps the global manager version. The log must
	// still carry the listener's own profile version.
	h.login("Demo B", "fixture-usr-b", "device-b")
	for i, id := range []string{"trk-101", "trk-105", "trk-109", "trk-113", "trk-102", "trk-106"} {
		h.addHistory("fixture-usr-b", []map[string]any{
			event(fmt.Sprintf("evt-b-version-%d-start", i), id, "start", now.Add(-time.Duration(i+1)*time.Hour)),
			event(fmt.Sprintf("evt-b-version-%d-done", i), id, "complete", now.Add(-time.Duration(i+1)*time.Hour+2*time.Minute)),
		})
	}
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-b", 5)
	h.waitProfileSettled("jf-user-b")

	h.login("Demo A", "fixture-usr-a", "device-a")
	start := time.Now().UTC().Add(-time.Millisecond)
	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-102&limit=5")
	if len(response.Items) == 0 {
		t.Fatal("no recommendations")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline := time.Now().Add(3 * time.Second)
	var rows []store.RecDecision
	for time.Now().Before(deadline) {
		rows, _ = h.app.Store.RecentRecDecisions(ctx, "jf-user-a", 100)
		found := false
		for _, row := range rows {
			if row.Surface == "similar" && !row.CreatedAt.Before(start) {
				found = true
			}
		}
		if found {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	logged := 0
	for _, row := range rows {
		if row.Surface != "similar" || row.CreatedAt.Before(start) {
			continue
		}
		logged++
		if row.ModelVersion != aVersion {
			t.Fatalf("decision version %d, listener A profile is %d", row.ModelVersion, aVersion)
		}
	}
	if logged == 0 {
		t.Fatal("no decision rows logged")
	}
}
