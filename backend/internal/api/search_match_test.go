package api

import "testing"

func TestSearchQueryScoresTyposBehindLiteralMatches(t *testing.T) {
	for _, test := range []struct {
		query string
		field string
		want  int
	}{
		{"Glass Meridian", "Glass Meridian", 0},
		{"glass", "Glass Meridian", 1},
		{"merid", "Glass Meridian", 2},
		{"ridian", "Glass Meridian", 3},
		{"glaas meridian", "Glass Meridian", fuzzySearchScore},
		{"glass meridan", "Glass Meridian", fuzzySearchScore},
		{"glass meridiann", "Glass Meridian", fuzzySearchScore},
		{"glass meridain", "Glass Meridian", fuzzySearchScore},
		{"glaas merid", "Glass Meridian", fuzzySearchScore},
		{"aster valee", "Aster Vale", fuzzySearchScore},
		{"ambient ppo", "Ambient Pop", noSearchMatch},
		{"glaas meridain", "Glass Meridian", noSearchMatch},
		{"meridain glass", "Glass Meridian", noSearchMatch},
		{"xxxyyyyy", "Glass Meridian", noSearchMatch},
		{"beyonce", "Beyoncé", fuzzySearchScore},
	} {
		t.Run(test.query, func(t *testing.T) {
			if got := newSearchQuery(test.query).score(test.field); got != test.want {
				t.Fatalf("score for %q: got %d, want %d", test.field, got, test.want)
			}
		})
	}
	if got := newSearchQuery("glass").score("Glars", "Glass Meridian"); got != 1 {
		t.Fatalf("literal prefix should outrank typo match: got %d", got)
	}
}
