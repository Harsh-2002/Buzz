package api

import (
	"context"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/recs"
	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestNewForYouClaimRequiresComputedProfileContribution(t *testing.T) {
	without := newForYouSignals([]recs.Scored{{
		Contributions: []recs.Contribution{{Code: "novelty", Value: 0.1, Text: "New to you"}},
	}})
	if len(without) != 1 || without[0] != "Added in the last 30 days" {
		t.Fatalf("claims without profile contribution: %v", without)
	}
	with := newForYouSignals([]recs.Scored{{
		Contributions: []recs.Contribution{{Code: "profile_similarity", Value: 0.2, Text: "Fits your listening"}},
	}})
	if len(with) != 2 || with[1] != "Fits your listening" {
		t.Fatalf("profile contribution not claimed: %v", with)
	}
}

func TestHistoryStatsUsesProfileWithoutAStoreQuery(t *testing.T) {
	now := time.Date(2026, 12, 9, 18, 0, 0, 0, time.UTC)
	profile := &recs.Profile{
		Starts:      map[string]int{"trk-1": 3},
		Completes:   map[string]int{"trk-1": 2, "trk-2": 1},
		LastEventAt: now.Add(-time.Hour),
	}
	// A nil store would panic if the profile path queried history.
	server := &Server{}
	stats := historyStats(context.Background(), server, "usr-a", profile, []store.HistoryEvent{
		{EventID: "new", TrackID: "trk-1", Event: "start", At: now.Add(-time.Minute)},
		{EventID: "new-complete", TrackID: "trk-2", Event: "complete", At: now.Add(-time.Minute)},
	})
	if stats["trk-1"].Starts != 4 || stats["trk-1"].Completes != 2 {
		t.Fatalf("profile stats = %+v", stats["trk-1"])
	}
	if stats["trk-2"].Completes != 2 {
		t.Fatalf("overlay stats = %+v", stats["trk-2"])
	}
}
