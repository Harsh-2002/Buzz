package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeNameContract(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"  Aster\u00a0 Vale  ", "aster vale"},
		{"ＡＭＢＩＥＮＴ　ＰＯＰ", "ambient pop"},
		{"Beyoncé", "beyoncé"},
		{"Aster, Vale / & feat. Someone", "aster, vale / & feat. someone"},
	}
	for _, tc := range cases {
		if got := NormalizeName(tc.in); got != tc.want {
			t.Fatalf("NormalizeName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeMatchesCanonicalSeed(t *testing.T) {
	path := seedPath(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Artists []struct {
			Name           string `json:"name"`
			NormalizedName string `json:"normalizedName"`
		} `json:"artists"`
		Genres []struct {
			Name           string `json:"name"`
			NormalizedName string `json:"normalizedName"`
		} `json:"genres"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, artist := range doc.Artists {
		if got := NormalizeName(artist.Name); got != artist.NormalizedName {
			t.Fatalf("artist %q normalized to %q, want %q", artist.Name, got, artist.NormalizedName)
		}
	}
	for _, genre := range doc.Genres {
		if got := NormalizeName(genre.Name); got != genre.NormalizedName {
			t.Fatalf("genre %q normalized to %q, want %q", genre.Name, got, genre.NormalizedName)
		}
	}
}

func TestOpaqueIDsAreDeterministic(t *testing.T) {
	first := ArtistID("lib-music", "aster vale")
	second := ArtistID("lib-music", "aster vale")
	if first != second || !strings.HasPrefix(first, "art-") || len(first) != 16 {
		t.Fatalf("artist ID = %q / %q", first, second)
	}
	if first == "art-1" {
		t.Fatal("production hash must not pretend to be a fixture alias")
	}
	if !ValidID(first) || !ValidID(GenreID("lib-music", "ambient pop")) {
		t.Fatal("generated IDs are not opaque-ID safe")
	}
}

func seedPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		candidate := filepath.Join(dir, "fixtures", "seed", "library.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			if os.Getenv("MUSIC_REQUIRE_FIXTURE_SEED") == "1" {
				t.Fatal("MUSIC_REQUIRE_FIXTURE_SEED=1 but the shared fixture seed is missing")
			}
			t.Skip("shared fixture seed is not present")
		}
		dir = parent
	}
}
