package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// An unknown added date is null on the wire, never 0001-01-01.
func TestUnknownAddedDateIsNullOnTheWire(t *testing.T) {
	for _, value := range []any{albumSummary{AddedAt: addedAtOrNil(time.Time{})}, trackDTO{AddedAt: addedAtOrNil(time.Time{})}, albumDetail{AddedAt: addedAtOrNil(time.Time{})}} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"addedAt":null`) || strings.Contains(string(data), "0001-01-01") {
			t.Fatalf("%T unknown date = %s", value, data)
		}
	}
	known := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	data, _ := json.Marshal(trackDTO{AddedAt: addedAtOrNil(known)})
	if !strings.Contains(string(data), `"addedAt":"2026-06-01T00:00:00Z"`) {
		t.Fatalf("known date = %s", data)
	}
}

func TestUnknownAddedDateSortsLastInBothDirections(t *testing.T) {
	zero := time.Time{}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if decided, before := addedUnknownLast("added", zero, old); !decided || before {
		t.Fatal("an unknown date must sort after a dated item")
	}
	if decided, before := addedUnknownLast("added", old, zero); !decided || !before {
		t.Fatal("a dated item must sort before an unknown date")
	}
	if decided, _ := addedUnknownLast("added", zero, zero); decided {
		t.Fatal("two unknown dates are left to the normal tiebreak")
	}
	if decided, _ := addedUnknownLast("title", zero, old); decided {
		t.Fatal("other sort keys are untouched")
	}
}
