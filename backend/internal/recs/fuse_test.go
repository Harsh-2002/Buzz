package recs

import (
	"strings"
	"testing"
)

func TestFuseKeepsSeedTopFiveAndDeduplicates(t *testing.T) {
	base := make([]Scored, 0, 10)
	personal := make([]Scored, 0, 10)
	for i := 0; i < 10; i++ {
		id := "trk-" + itoa(i)
		base = append(base, Scored{Track: &Track{ID: id}})
		personal = append(personal, Scored{Track: &Track{ID: "trk-" + itoa(9-i)}})
	}
	fused := Fuse(base, personal, 8)
	if len(fused) != 8 {
		t.Fatalf("fused = %d", len(fused))
	}
	seen := make(map[string]bool)
	for _, item := range fused {
		if seen[item.Track.ID] {
			t.Fatalf("duplicate %s", item.Track.ID)
		}
		seen[item.Track.ID] = true
	}
	got := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		got = append(got, fused[i].Track.ID)
	}
	if strings.Join(got, ",") != "trk-0,trk-1,trk-2,trk-3,trk-4" {
		t.Fatalf("baseline top five moved: %s", strings.Join(got, ","))
	}
}
