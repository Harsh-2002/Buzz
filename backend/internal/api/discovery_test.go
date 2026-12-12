package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHistoryAndFeedbackAreIdempotent(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	body := map[string]any{"events": []map[string]any{{
		"eventId": "evt-test-1", "trackId": "trk-101", "albumId": "alb-1",
		"artistId": "art-1", "event": "start", "positionMs": 0, "source": "album",
	}}}
	resp, data := h.do(http.MethodPost, "/api/v1/history/events", h.csrf, body)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("history status = %d: %s", resp.StatusCode, string(data))
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/history/events", h.csrf, body)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("duplicate history status = %d", resp.StatusCode)
	}
	// A hidden track is not a valid history write for user B.
	b := newHarness(t)
	b.login("Demo B", "fixture-usr-b", "device-b")
	resp, _ = b.do(http.MethodPost, "/api/v1/history/events", b.csrf, map[string]any{"events": []map[string]any{{
		"eventId": "evt-hidden", "trackId": "trk-121", "event": "start", "positionMs": 0, "source": "album",
	}}})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden history status = %d, want 404", resp.StatusCode)
	}

	// A repeated feedback ID is a no-op.
	feedback := map[string]any{
		"feedbackId": "fb-test-1", "shelfId": "because-artist-art-1",
		"itemId": "alb-2", "action": "less_like_this",
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/recommendations/feedback", h.csrf, feedback)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("feedback status = %d", resp.StatusCode)
	}
	resp, _ = h.do(http.MethodPost, "/api/v1/recommendations/feedback", h.csrf, feedback)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("duplicate feedback status = %d", resp.StatusCode)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/home", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("home after feedback = %d", resp.StatusCode)
	}
	var home struct {
		Shelves []struct {
			ID string `json:"id"`
		} `json:"shelves"`
	}
	if err := json.Unmarshal(data, &home); err != nil {
		t.Fatal(err)
	}
	for _, shelf := range home.Shelves {
		if shelf.ID == "because-artist-art-1" {
			t.Fatal("shelf with a hidden item was not omitted")
		}
	}

	// Dismiss the genres shelf; it stays gone for 30 days.
	resp, _ = h.do(http.MethodPost, "/api/v1/recommendations/feedback", h.csrf, map[string]any{
		"feedbackId": "fb-test-2", "shelfId": "genres", "itemId": "", "action": "dismiss_shelf",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("dismiss feedback status = %d", resp.StatusCode)
	}
	resp, data = h.do(http.MethodGet, "/api/v1/home", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("home after dismiss = %d", resp.StatusCode)
	}
	home.Shelves = nil
	if err := json.Unmarshal(data, &home); err != nil {
		t.Fatal(err)
	}
	for _, shelf := range home.Shelves {
		if shelf.ID == "genres" {
			t.Fatal("dismissed genres shelf returned")
		}
	}
}

type recommendationTestItem struct {
	ID      string   `json:"id"`
	Reason  string   `json:"reason"`
	Signals []string `json:"signals"`
}

type recommendationTestResponse struct {
	Items []recommendationTestItem `json:"items"`
}

func (h *harness) recommendations(path string) recommendationTestResponse {
	h.t.Helper()
	resp, data := h.do(http.MethodGet, path, "", nil)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("recommendations status = %d: %s", resp.StatusCode, string(data))
	}
	var out recommendationTestResponse
	if err := json.Unmarshal(data, &out); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func recommendationIDs(items []recommendationTestItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func TestSimilarDoesNotClaimUnheardTracksWerePlayedThrough(t *testing.T) {
	h := newHarness(t)
	h.login("Demo B", "fixture-usr-b", "device-b")

	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if len(response.Items) == 0 {
		t.Fatal("similar returned no items")
	}
	for _, item := range response.Items {
		if item.Reason == "" || len(item.Signals) == 0 {
			t.Fatalf("recommendation lacks explanation: %+v", item)
		}
		for _, signal := range item.Signals {
			if signal == "Often played through" {
				t.Fatalf("%s claims completion without listening history: %+v", item.ID, item.Signals)
			}
		}
	}
}

func TestRecommendationsRespectFeedbackAndRequestedExclusions(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "device-a")

	baseline := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if got := strings.Join(recommendationIDs(baseline.Items), ","); got != "trk-106,trk-110,trk-113,trk-117" {
		t.Fatalf("baseline similar = %s", got)
	}

	resp, data := h.do(http.MethodPost, "/api/v1/recommendations/feedback", h.csrf, map[string]any{
		"feedbackId": "fb-similar-album", "shelfId": "similar",
		"itemId": "alb-3", "action": "less_like_this",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("feedback status = %d: %s", resp.StatusCode, string(data))
	}

	filtered := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	if got := strings.Join(recommendationIDs(filtered.Items), ","); got != "trk-106,trk-113,trk-117" {
		t.Fatalf("similar after album feedback = %s", got)
	}

	withExclusions := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101&exclude=trk-106,trk-113")
	if got := strings.Join(recommendationIDs(withExclusions.Items), ","); got != "trk-107,trk-114,trk-117" {
		t.Fatalf("similar with requested exclusions = %s", got)
	}
	for _, id := range recommendationIDs(withExclusions.Items) {
		switch id {
		case "trk-106", "trk-109", "trk-110", "trk-111", "trk-112", "trk-113":
			t.Fatalf("excluded track %s returned", id)
		}
	}
}

func TestRecommendationHistoryUsesLastTenDistinctPlays(t *testing.T) {
	h := newHarness(t)
	h.login("Demo B", "fixture-usr-b", "device-b")

	now := time.Now().UTC()
	at := func(offset time.Duration) string { return now.Add(-offset).Format(time.RFC3339) }
	events := []map[string]any{
		{"eventId": "evt-window-1", "trackId": "trk-106", "event": "start", "positionMs": 0, "source": "queue", "at": at(1 * time.Minute)},
		{"eventId": "evt-window-2", "trackId": "trk-107", "event": "start", "positionMs": 0, "source": "queue", "at": at(2 * time.Minute)},
		{"eventId": "evt-window-3", "trackId": "trk-108", "event": "start", "positionMs": 0, "source": "queue", "at": at(3 * time.Minute)},
		{"eventId": "evt-window-4", "trackId": "trk-110", "event": "start", "positionMs": 0, "source": "queue", "at": at(4 * time.Minute)},
		{"eventId": "evt-window-5", "trackId": "trk-111", "event": "start", "positionMs": 0, "source": "queue", "at": at(5 * time.Minute)},
		{"eventId": "evt-window-6", "trackId": "trk-112", "event": "start", "positionMs": 0, "source": "queue", "at": at(6 * time.Minute)},
		{"eventId": "evt-window-7", "trackId": "trk-114", "event": "start", "positionMs": 0, "source": "queue", "at": at(7 * time.Minute)},
		{"eventId": "evt-window-8", "trackId": "trk-122", "event": "start", "positionMs": 0, "source": "queue", "at": at(8 * time.Minute)},
		{"eventId": "evt-window-9", "trackId": "trk-123", "event": "start", "positionMs": 0, "source": "queue", "at": at(9 * time.Minute)},
		{"eventId": "evt-window-10", "trackId": "trk-124", "event": "start", "positionMs": 0, "source": "queue", "at": at(10 * time.Minute)},
		{"eventId": "evt-window-11", "trackId": "trk-105", "event": "start", "positionMs": 0, "source": "queue", "at": at(7 * time.Hour)},
		{"eventId": "evt-window-12", "trackId": "trk-109", "event": "start", "positionMs": 0, "source": "queue", "at": at(8 * time.Hour)},
		{"eventId": "evt-window-13", "trackId": "trk-113", "event": "skip", "positionMs": 5000, "source": "queue", "at": at(1 * time.Hour)},
		{"eventId": "evt-window-14", "trackId": "trk-116", "event": "skip", "positionMs": 5000, "source": "queue", "at": at(9 * time.Hour)},
	}
	resp, data := h.do(http.MethodPost, "/api/v1/history/events", h.csrf, map[string]any{"events": events})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("history status = %d: %s", resp.StatusCode, string(data))
	}

	response := h.recommendations("/api/v1/recommendations/similar?trackId=trk-101")
	got := strings.Join(recommendationIDs(response.Items), ",")
	if got != "trk-109,trk-116,trk-105" {
		t.Fatalf("similar after more than ten events = %s", got)
	}
	for _, id := range recommendationIDs(response.Items) {
		switch id {
		case "trk-106", "trk-107", "trk-108", "trk-110", "trk-111", "trk-112",
			"trk-114", "trk-122", "trk-123", "trk-124", "trk-113":
			t.Fatalf("recently played or skipped track %s returned", id)
		}
	}
	for _, want := range []string{"trk-105", "trk-109"} {
		found := false
		for _, id := range recommendationIDs(response.Items) {
			if id == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("track %s older than the last ten plays was excluded: %s", want, got)
		}
	}
}
