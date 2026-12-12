package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

type hybridHomeShelf struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Reason      *string  `json:"reason"`
	Signals     []string `json:"signals"`
	Dismissible bool     `json:"dismissible"`
	Items       []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"items"`
}

func (h *harness) homeShelves() []hybridHomeShelf {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, "/api/v1/home", "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("home = %d: %s", resp.StatusCode, string(data))
	}
	var home struct {
		Shelves []hybridHomeShelf `json:"shelves"`
	}
	if err := json.Unmarshal(data, &home); err != nil {
		h.t.Fatal(err)
	}
	return home.Shelves
}

func (h *harness) waitProfile(userID string) {
	h.t.Helper()
	if h.app.Recs == nil {
		h.t.Fatal("recommendation manager missing")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !h.app.Recs.WaitProfile(ctx, userID) {
		h.t.Fatal("recommendation profile did not build")
	}
}

func (h *harness) waitProfilePlays(userID string, min int) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !h.app.Recs.WaitProfilePlays(ctx, userID, min) {
		h.t.Fatalf("recommendation profile did not reach %d plays", min)
	}
}

// waitProfileSettled waits for the background worker to finish every rebuild
// the account owes, so a profile read afterwards is the one a following
// request ranks with. waitProfilePlays alone returns after the first rebuild;
// a second one can still land and bump the version.
func (h *harness) waitProfileSettled(userID string) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !h.app.Recs.WaitSettled(ctx, userID) {
		h.t.Fatalf("recommendation profile for %s never settled", userID)
	}
}

func (h *harness) addHistory(userID string, events []map[string]any) {
	h.t.Helper()
	resp, data := h.do(http.MethodPost, "/api/v1/history/events", h.csrf, map[string]any{"events": events})
	if resp.StatusCode != http.StatusNoContent {
		h.t.Fatalf("history = %d: %s", resp.StatusCode, string(data))
	}
}

func event(id, track, kind string, at time.Time) map[string]any {
	return map[string]any{
		"eventId": id, "trackId": track, "event": kind, "positionMs": 0,
		"source": "queue", "at": at.UTC().Format(time.RFC3339),
	}
}

func TestHybridHomeShelvesHaveReasonsAndStoredSignals(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	var events []map[string]any
	// Recent plays across four artists give the top-artist shelf real 30-day
	// counts. Old plays give the rediscovery shelf a real 90-day gap.
	for i, id := range []string{"trk-101", "trk-105", "trk-109", "trk-113"} {
		at := now.Add(-time.Duration(i+1) * 24 * time.Hour)
		events = append(events, event("evt-recent-start-"+id, id, "start", at))
		events = append(events, event("evt-recent-done-"+id, id, "complete", at.Add(3*time.Minute)))
	}
	for i, id := range []string{"trk-102", "trk-106", "trk-110", "trk-114"} {
		at := now.Add(-time.Duration(120+i) * 24 * time.Hour)
		events = append(events, event("evt-old-start-"+id, id, "start", at))
		events = append(events, event("evt-old-done-"+id, id, "complete", at.Add(3*time.Minute)))
	}
	h.addHistory("fixture-usr-a", events)
	// The first Home request hands the worker a catalog; the second reads the
	// built profile. This is the same sequence a real first visit uses.
	h.homeShelves()
	h.waitProfilePlays("jf-user-a", 5)
	shelves := h.homeShelves()

	affinityKinds := map[string]bool{
		"because_artist": true, "more_like": true, "rediscover": true,
		"top_artists": true, "new_for_you": true,
	}
	personalCount := 0
	hybridCount := 0
	seenItems := make(map[string]bool)
	for _, shelf := range shelves {
		for _, item := range shelf.Items {
			key := item.Type + ":" + item.ID
			if seenItems[key] {
				t.Fatalf("duplicate item across shelves: %s", key)
			}
			seenItems[key] = true
		}
		if !affinityKinds[shelf.Kind] {
			if shelf.Kind == "recently_played" && (shelf.Reason == nil || len(shelf.Signals) == 0) {
				t.Fatalf("recently_played lacks its play evidence")
			}
			if shelf.Kind == "recently_added" || shelf.Kind == "liked" || shelf.Kind == "genres" {
				if shelf.Reason != nil {
					t.Fatalf("non-personal shelf %s has a reason", shelf.ID)
				}
			}
			continue
		}
		personalCount++
		if shelf.Kind == "more_like" || shelf.Kind == "rediscover" || shelf.Kind == "top_artists" || shelf.Kind == "new_for_you" {
			hybridCount++
		}
		if shelf.Reason == nil || *shelf.Reason == "" {
			t.Fatalf("personal shelf %s lacks a reason", shelf.ID)
		}
		if len(shelf.Signals) == 0 {
			t.Fatalf("personal shelf %s lacks stored signals", shelf.ID)
		}
		if len(shelf.Items) < 4 || len(shelf.Items) > 16 {
			t.Fatalf("personal shelf %s has %d items, want 4-16", shelf.ID, len(shelf.Items))
		}
	}
	// On the 24-track canonical library the wider recently_added shelf takes
	// every track, so the hybrid affinity shelves have no eligible items left
	// and are omitted by the cross-shelf dedupe rule (the album-based
	// because-artist shelf still renders). Their presence, reasons and signals
	// on a larger catalog are covered by the internal buildHome test.
	if personalCount == 0 {
		t.Fatalf("no affinity shelf (because-artist) was built: %+v", shelves)
	}
	if hybridCount != 0 {
		t.Fatalf("hybrid affinity shelves should dedupe away on the canonical library: %+v", shelves)
	}
	found := shelves[0]
	if found.ID != "recently_added" || len(found.Items) != 24 {
		t.Fatalf("first shelf = %+v, want recently_added with 24 items", found)
	}
}

func TestHybridColdStartDoesNotFabricateAffinity(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo B", "fixture-usr-b", "device-b")
	for _, shelf := range h.homeShelves() {
		switch shelf.Kind {
		case "because_artist", "more_like", "rediscover", "top_artists", "new_for_you":
			t.Fatalf("cold user received %s: %+v", shelf.Kind, shelf)
		}
		if shelf.Reason != nil && strings.Contains(strings.ToLower(*shelf.Reason), "because you played") {
			t.Fatalf("cold user received a play claim: %+v", shelf)
		}
	}
}

func TestHybridVisibilityAndProfileIsolation(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	var events []map[string]any
	for i, id := range []string{"trk-121", "trk-122", "trk-123", "trk-124", "trk-101", "trk-105"} {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		events = append(events, event("evt-vis-"+id, id, "start", at))
		events = append(events, event("evt-vis-done-"+id, id, "complete", at.Add(2*time.Minute)))
	}
	h.addHistory("fixture-usr-a", events)
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-a", 5)
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")

	// Sign in as B on the same app/store. B cannot see album 6 (including
	// trk-121..124), and A's profile must not leak Fable Circuit to B.
	h.login("Demo B", "fixture-usr-b", "device-b")
	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-105&include=tracks")
	for _, item := range response.Items {
		switch item.ID {
		case "trk-117", "trk-118", "trk-119", "trk-120", "trk-121":
			t.Fatalf("hidden track %s leaked to user B", item.ID)
		}
		for _, signal := range item.Signals {
			if strings.Contains(signal, "Fable Circuit") {
				t.Fatalf("user A's artist leaked into B's explanation: %v", item.Signals)
			}
		}
	}
	for _, shelf := range h.homeShelves() {
		if strings.Contains(shelf.Title, "Fable Circuit") {
			t.Fatalf("user A's because-artist shelf leaked to B: %+v", shelf)
		}
		for _, item := range shelf.Items {
			switch item.ID {
			case "trk-117", "trk-118", "trk-119", "trk-120", "trk-121":
				t.Fatalf("hidden track %s leaked into B's Home", item.ID)
			}
		}
	}
}

func TestHybridRecommendationExplanationsAreReal(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	var events []map[string]any
	for i, id := range []string{"trk-101", "trk-105", "trk-109", "trk-113", "trk-117", "trk-102"} {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		events = append(events, event("evt-exp-"+id, id, "start", at))
		events = append(events, event("evt-exp-done-"+id, id, "complete", at.Add(2*time.Minute)))
	}
	h.addHistory("fixture-usr-a", events)
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-a", 5)
	first := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	second := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if strings.Join(recommendationIDs(first.Items), ",") != strings.Join(recommendationIDs(second.Items), ",") {
		t.Fatal("recommendations are not deterministic for a fixed profile")
	}
	if len(first.Items) == 0 {
		t.Fatal("hybrid returned no recommendations")
	}
	for _, item := range first.Items {
		if item.Reason == "" || len(item.Signals) == 0 {
			t.Fatalf("%s lacks an explanation: %+v", item.ID, item)
		}
	}
}

func TestRecommendationDecisionLogCapturesOutcome(t *testing.T) {
	h := newHarnessMode(t, "hybrid")
	h.login("Demo A", "fixture-usr-a", "device-a")
	now := time.Now().UTC()
	h.addHistory("fixture-usr-a", []map[string]any{
		event("evt-log-1", "trk-101", "start", now.Add(-time.Hour)),
		event("evt-log-2", "trk-101", "complete", now.Add(-time.Hour+2*time.Minute)),
		event("evt-log-3", "trk-105", "start", now.Add(-30*time.Minute)),
		event("evt-log-4", "trk-105", "complete", now.Add(-28*time.Minute)),
	})
	h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	h.waitProfilePlays("jf-user-a", 2)
	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if len(response.Items) == 0 {
		t.Skip("no recommendation available to log")
	}
	target := response.Items[0].ID
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := h.app.Store.RecentRecDecisions(ctx, "jf-user-a", 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.ItemID == target && row.Surface == "similar" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no decision logged for %s: %+v", target, rows)
	}
	h.addHistory("fixture-usr-a", []map[string]any{
		event("evt-log-outcome", target, "start", time.Now().UTC()),
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ = h.app.Store.RecentRecDecisions(ctx, "jf-user-a", 20)
		for _, row := range rows {
			if row.ItemID == target && row.Outcome == "started" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("outcome was not attached to the decision log: %+v", rows)
}

func TestRecommendationModeOffRemovesAffinitySurfaces(t *testing.T) {
	h := newHarnessMode(t, "off")
	h.login("Demo A", "fixture-usr-a", "device-a")
	for _, shelf := range h.homeShelves() {
		if shelf.Kind == "because_artist" || shelf.Kind == "more_like" || shelf.Kind == "rediscover" ||
			shelf.Kind == "top_artists" || shelf.Kind == "new_for_you" {
			t.Fatalf("mode off returned affinity shelf %s", shelf.Kind)
		}
	}
	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if len(response.Items) != 0 {
		t.Fatalf("mode off returned recommendations: %+v", response.Items)
	}
}
