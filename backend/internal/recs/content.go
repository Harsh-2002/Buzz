package recs

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// contentVector is a sparse TF-IDF vector over Jellyfin metadata tokens. At
// our catalog size exact cosine is cheaper and more deterministic than ANN.
type contentVector struct {
	weights map[string]float64
	keys    []string
	norm    float64
}

func newContentVector(weights map[string]float64) *contentVector {
	keys := make([]string, 0, len(weights))
	for key := range weights {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	norm := 0.0
	for _, key := range keys {
		norm += weights[key] * weights[key]
	}
	norm = math.Sqrt(norm)
	if norm == 0 {
		return &contentVector{weights: weights, keys: keys}
	}
	for _, key := range keys {
		weights[key] /= norm
	}
	return &contentVector{weights: weights, keys: keys, norm: 1}
}

func (v *contentVector) dot(other *contentVector) float64 {
	if v == nil || other == nil {
		return 0
	}
	a, b := v, other
	if len(a.keys) > len(b.keys) {
		a, b = b, a
	}
	sum, i, j := 0.0, 0, 0
	for i < len(a.keys) && j < len(b.keys) {
		switch {
		case a.keys[i] < b.keys[j]:
			i++
		case a.keys[i] > b.keys[j]:
			j++
		default:
			sum += a.weights[a.keys[i]] * b.weights[b.keys[j]]
			i++
			j++
		}
	}
	if sum < 0 {
		return 0
	}
	if sum > 1 {
		return 1
	}
	return sum
}

func (v *contentVector) dotMap(other map[string]float64) float64 {
	if v == nil || len(other) == 0 {
		return 0
	}
	sum := 0.0
	for _, key := range v.keys {
		if value, ok := other[key]; ok {
			sum += v.weights[key] * value
		}
	}
	return clamp01(sum)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// trackTokens builds one document. Weights are hand-set because they express
// identity strength, not statistical importance: an artist is a stronger
// signal than a duration bucket. IDF is applied later over the catalog.
func trackTokens(t *Track, album *Album) map[string]float64 {
	out := make(map[string]float64, 24)
	add := func(key string, weight float64) {
		if key == "" || weight <= 0 {
			return
		}
		out[key] += weight
	}
	artistIDs := t.ArtistIDs
	if len(artistIDs) == 0 && t.ArtistID != "" {
		artistIDs = []string{t.ArtistID}
	}
	for _, id := range artistIDs {
		add("ar:"+id, 2.5)
	}
	add("aa:"+t.AlbumArtistID, 1.6)
	if t.AlbumID != "" {
		add("al:"+t.AlbumID, 1.2)
	}
	genres := t.GenreIDs
	if len(genres) == 0 && album != nil {
		genres = album.GenreIDs
	}
	for _, id := range genres {
		add("g:"+id, 1.8)
	}
	if album != nil && album.Year > 0 {
		add("y:"+decadeToken(album.Year), 0.8)
	} else if t.Year > 0 {
		add("y:"+decadeToken(t.Year), 0.8)
	}
	if script := scriptOf(t.Title + " " + t.ArtistName + " " + t.AlbumTitle); script != "" {
		add("s:"+script, 1.0)
	}
	add("d:"+durationBucket(t.DurationMs), 0.35)
	for _, token := range titleTokens(t.Title) {
		add("t:"+token, 0.45)
	}
	return out
}

func decadeToken(year int) string {
	decade := (year / 10) * 10
	switch {
	case decade < 1950:
		return "pre1950"
	case decade > 2020:
		return "2020s"
	}
	return itoa(decade) + "s"
}

func durationBucket(ms int64) string {
	switch {
	case ms <= 0:
		return ""
	case ms < 150_000:
		return "short"
	case ms < 300_000:
		return "mid"
	default:
		return "long"
	}
}

func titleTokens(title string) []string {
	fields := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make([]string, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, field := range fields {
		if len([]rune(field)) < 3 || titleStopwords[field] || seen[field] {
			continue
		}
		seen[field] = true
		out = append(out, field)
	}
	sort.Strings(out)
	return out
}

var titleStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "you": true, "your": true,
	"with": true, "from": true, "that": true, "this": true, "into": true,
	"are": true, "was": true, "has": true, "have": true, "not": true,
}

// scriptOf returns a coarse Unicode-script proxy. It is deliberately called a
// script, not a language: a title cannot prove a spoken language. The proxy is
// useful for the mixed Latin/Devanagari/Cyrillic library and never excludes a
// track whose title has no recognizable script.
func scriptOf(value string) string {
	latin := false
	for _, r := range value {
		switch {
		case unicode.In(r, unicode.Devanagari):
			return "devanagari"
		case unicode.In(r, unicode.Arabic):
			return "arabic"
		case unicode.In(r, unicode.Tamil):
			return "tamil"
		case unicode.In(r, unicode.Telugu):
			return "telugu"
		case unicode.In(r, unicode.Bengali):
			return "bengali"
		case unicode.In(r, unicode.Gurmukhi):
			return "gurmukhi"
		case unicode.In(r, unicode.Cyrillic):
			return "cyrillic"
		case unicode.In(r, unicode.Han):
			return "han"
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			return "japanese"
		case unicode.In(r, unicode.Hangul):
			return "hangul"
		case unicode.In(r, unicode.Thai):
			return "thai"
		case unicode.Is(unicode.Latin, r):
			latin = true
		}
	}
	if latin {
		return "latin"
	}
	return ""
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var buf [20]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// BuildTFIDF fills every catalog document and its smoothed inverse document
// frequency. Documents with no metadata still receive an empty vector; they
// are never excluded solely for missing fields, they simply rely on other
// signals.
func (c *Catalog) buildTFIDF() {
	n := len(c.TrackIDs)
	if n == 0 {
		return
	}
	raw := make([]map[string]float64, n)
	df := make(map[string]int)
	for i, id := range c.TrackIDs {
		track := c.Tracks[id]
		album := c.Albums[track.AlbumID]
		tokens := trackTokens(track, album)
		raw[i] = tokens
		for key := range tokens {
			df[key]++
		}
	}
	c.vectors = make(map[string]*contentVector, n)
	for i, id := range c.TrackIDs {
		weights := raw[i]
		for key, value := range weights {
			// Smoothed IDF keeps frequent artist/genre tokens useful while
			// still rewarding a rare one.
			idf := math.Log(1 + float64(n)/(1+float64(df[key])))
			weights[key] = value * (1 + idf)
		}
		c.vectors[id] = newContentVector(weights)
	}
}

func (c *Catalog) similarityVector(id string) *contentVector {
	return c.vectors[id]
}
