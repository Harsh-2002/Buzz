package api

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Harsh-2002/Buzz/backend/internal/catalog"
)

const (
	fuzzySearchScore = 4
	noSearchMatch    = 99
)

type searchQuery struct {
	text  string
	words []string
}

func searchWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	})
}

func newSearchQuery(raw string) searchQuery {
	text := catalog.NormalizeName(raw)
	return searchQuery{text: text, words: searchWords(text)}
}

func (q searchQuery) score(values ...string) int {
	best := noSearchMatch
	for _, value := range values {
		text := catalog.NormalizeName(value)
		if text == "" {
			continue
		}
		switch {
		case text == q.text:
			return 0
		case strings.HasPrefix(text, q.text):
			best = min(best, 1)
		case hasWordPrefix(text, q.text):
			best = min(best, 2)
		case strings.Contains(text, q.text):
			best = min(best, 3)
		case best == noSearchMatch && q.fuzzyMatch(text):
			best = fuzzySearchScore
		}
	}
	return best
}

func hasWordPrefix(text, query string) bool {
	for word := range strings.SplitSeq(text, " ") {
		if strings.HasPrefix(word, query) {
			return true
		}
	}
	return false
}

func (q searchQuery) fuzzyMatch(text string) bool {
	if len(q.words) == 0 || len(q.text) > 480 || len(q.text) < 4 {
		return false
	}
	words := searchWords(text)
	for start := 0; start+len(q.words) <= len(words); start++ {
		if matchesWithTypo(q.words, words[start:start+len(q.words)]) {
			return true
		}
	}
	return false
}

// Match ordered words in one field with at most one edit across the phrase.
// The last word can be an exact prefix while the listener is still typing.
func matchesWithTypo(query, words []string) bool {
	edited := false
	for i, word := range query {
		candidate := words[i]
		if word == candidate || (i == len(query)-1 && strings.HasPrefix(candidate, word)) {
			continue
		}
		if edited || !oneSearchEdit(word, candidate) {
			return false
		}
		edited = true
	}
	return edited
}

func oneSearchEdit(query, candidate string) bool {
	length := utf8.RuneCountInString(query)
	otherLength := utf8.RuneCountInString(candidate)
	if length < 4 || otherLength < length-1 || otherLength > length+1 {
		return false
	}
	a, b := []rune(query), []rune(candidate)
	if len(a) > len(b) {
		a, b = b, a
	}
	for i, char := range a {
		if char == b[i] {
			continue
		}
		if len(a) != len(b) {
			return slices.Equal(a[i:], b[i+1:])
		}
		return slices.Equal(a[i+1:], b[i+1:]) ||
			(i+1 < len(a) && char == b[i+1] && a[i+1] == b[i] && slices.Equal(a[i+2:], b[i+2:]))
	}
	return len(a) != len(b)
}
