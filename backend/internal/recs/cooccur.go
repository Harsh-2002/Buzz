package recs

import (
	"sort"
	"time"
)

// Cooccur is the per-user, own-session item co-occurrence graph. It is built
// only from the target user's events. It is not a household or cross-user
// aggregate; no other account's listening can influence these edges.
type Cooccur struct {
	Scope string                      `json:"scope"`
	Edges []CooccurEdge               `json:"edges,omitempty"`
	index map[cooccurKey]*CooccurEdge `json:"-"`
}

// CooccurEdge is one undirected co-listening edge. A and B are stored in
// lexicographic order so one pair has one row.
type CooccurEdge struct {
	A        string    `json:"a"`
	B        string    `json:"b"`
	Count    int       `json:"count"`
	Weight   float64   `json:"weight"`
	LastSeen time.Time `json:"lastSeen"`
}

const (
	maxCooccurNeighbors = 32
	maxCooccurEdges     = 6000
)

type cooccurKey struct {
	a string
	b string
}

func newCooccur(scope string) *Cooccur {
	return &Cooccur{Scope: scope, index: make(map[cooccurKey]*CooccurEdge)}
}

func edgeKey(a, b string) cooccurKey {
	if a > b {
		a, b = b, a
	}
	return cooccurKey{a: a, b: b}
}

func (c *Cooccur) rebuildIndex() {
	c.index = make(map[cooccurKey]*CooccurEdge, len(c.Edges))
	for i := range c.Edges {
		e := &c.Edges[i]
		c.index[edgeKey(e.A, e.B)] = e
	}
}

// buildCooccur sessionizes the user's own events with a 30-minute inactivity
// boundary, then counts pairs within a five-track window. Adjacent tracks
// weigh most; a repeated pair decays with the 90-day half-life.
func buildCooccur(scope string, ordered []Event, now time.Time, halfLifeDays float64) *Cooccur {
	c := newCooccur(scope)
	if len(ordered) < 2 {
		return c
	}
	if halfLifeDays <= 0 {
		halfLifeDays = defaultHalfLife
	}
	type session struct {
		items []string
		at    []time.Time
	}
	var sessions []session
	var current session
	last := time.Time{}
	for _, event := range ordered {
		if event.Event == "skip" {
			continue
		}
		if event.TrackID == "" {
			continue
		}
		if !last.IsZero() && event.At.Sub(last) > 30*time.Minute {
			if len(current.items) > 1 {
				sessions = append(sessions, current)
			}
			current = session{}
		}
		// Repeated plays in one session should not inflate every pair.
		duplicate := false
		for _, id := range current.items {
			if id == event.TrackID {
				duplicate = true
				break
			}
		}
		if !duplicate {
			current.items = append(current.items, event.TrackID)
			current.at = append(current.at, event.At)
		}
		last = event.At
	}
	if len(current.items) > 1 {
		sessions = append(sessions, current)
	}
	aggregate := make(map[cooccurKey]*CooccurEdge)
	for _, session := range sessions {
		for i := 0; i < len(session.items); i++ {
			for j := i + 1; j < len(session.items) && j <= i+5; j++ {
				a, b := session.items[i], session.items[j]
				if a == b {
					continue
				}
				distance := j - i
				weight := 1 / float64(distance)
				ageDays := now.Sub(session.at[j]).Hours() / 24
				if ageDays < 0 {
					ageDays = 0
				}
				weight *= decayFactor(ageDays, halfLifeDays)
				key := edgeKey(a, b)
				edge := aggregate[key]
				if edge == nil {
					edge = &CooccurEdge{A: minString(a, b), B: maxString(a, b), LastSeen: session.at[j]}
					aggregate[key] = edge
				}
				edge.Count++
				edge.Weight += weight
				if session.at[j].After(edge.LastSeen) {
					edge.LastSeen = session.at[j]
				}
			}
		}
	}
	c.Edges = make([]CooccurEdge, 0, len(aggregate))
	for _, edge := range aggregate {
		c.Edges = append(c.Edges, *edge)
	}
	sort.SliceStable(c.Edges, func(i, j int) bool {
		if c.Edges[i].Weight != c.Edges[j].Weight {
			return c.Edges[i].Weight > c.Edges[j].Weight
		}
		if c.Edges[i].A != c.Edges[j].A {
			return c.Edges[i].A < c.Edges[j].A
		}
		return c.Edges[i].B < c.Edges[j].B
	})
	c.trim(maxCooccurNeighbors, maxCooccurEdges)
	c.rebuildIndex()
	return c
}

// trim keeps the strongest edges with a bounded degree per item and a bounded
// total. Co-occurrence is a sparse affinity hint, not a full pair archive; the
// cap keeps the JSON profile and its persistence bounded for long histories.
func (c *Cooccur) trim(perItem, maxEdges int) {
	if c == nil || len(c.Edges) == 0 || perItem <= 0 || maxEdges <= 0 {
		return
	}
	degree := make(map[string]int, perItem*2)
	kept := c.Edges[:0]
	for _, edge := range c.Edges {
		if len(kept) >= maxEdges {
			break
		}
		if degree[edge.A] >= perItem || degree[edge.B] >= perItem {
			continue
		}
		degree[edge.A]++
		degree[edge.B]++
		kept = append(kept, edge)
	}
	c.Edges = kept
}

func minString(a, b string) string {
	if a < b {
		return a
	}
	return b
}

func maxString(a, b string) string {
	if a > b {
		return a
	}
	return b
}

// Score returns a bounded, shrunk conditional association between seeds and
// candidate. One shared session is weak evidence, not "often"; the shrinkage
// constant keeps a single pair from dominating.
func (c *Cooccur) Score(seeds []string, candidate string) float64 {
	if c == nil || len(seeds) == 0 || candidate == "" {
		return 0
	}
	best := 0.0
	for _, seed := range seeds {
		if seed == "" || seed == candidate {
			continue
		}
		edge := c.index[edgeKey(seed, candidate)]
		if edge == nil {
			continue
		}
		// Use the decayed, distance-weighted association that the graph
		// stores. Lifetime Count is kept only for the "often played together"
		// explanation threshold; it must not make an old pair score like a
		// recent one.
		score := edge.Weight / (float64(edge.Count) + 6)
		if score > best {
			best = score
		}
	}
	return clamp01(best)
}

// ScoresForSeeds precomputes the best decayed association from any seed to
// each candidate in one pass over the sparse graph. Ranking calls this once
// per request instead of rebuilding six keys for every candidate.
func (c *Cooccur) ScoresForSeeds(seeds []string) map[string]float64 {
	if c == nil || len(seeds) == 0 || len(c.Edges) == 0 {
		return nil
	}
	seedSet := make(map[string]bool, len(seeds))
	for _, seed := range seeds {
		if seed != "" {
			seedSet[seed] = true
		}
	}
	if len(seedSet) == 0 {
		return nil
	}
	out := make(map[string]float64, len(seedSet)*4)
	record := func(candidate string, edge *CooccurEdge) {
		score := edge.Weight / (float64(edge.Count) + 6)
		if score > out[candidate] {
			out[candidate] = score
		}
	}
	for i := range c.Edges {
		edge := &c.Edges[i]
		if seedSet[edge.A] {
			record(edge.B, edge)
		}
		if seedSet[edge.B] {
			record(edge.A, edge)
		}
	}
	return out
}

// Count returns the observed pair count for explanation integrity.
func (c *Cooccur) Count(seeds []string, candidate string) int {
	if c == nil {
		return 0
	}
	best := 0
	for _, seed := range seeds {
		if edge := c.index[edgeKey(seed, candidate)]; edge != nil && edge.Count > best {
			best = edge.Count
		}
	}
	return best
}

// topNeighbors returns the strongest neighbours of one item.
func (c *Cooccur) topNeighbors(item string, limit int) []string {
	if c == nil || limit <= 0 {
		return nil
	}
	type pair struct {
		id     string
		weight float64
	}
	var pairs []pair
	for i := range c.Edges {
		e := &c.Edges[i]
		if e.A == item {
			pairs = append(pairs, pair{e.B, e.Weight})
		} else if e.B == item {
			pairs = append(pairs, pair{e.A, e.Weight})
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		if pairs[i].weight != pairs[j].weight {
			return pairs[i].weight > pairs[j].weight
		}
		return pairs[i].id < pairs[j].id
	})
	if len(pairs) > limit {
		pairs = pairs[:limit]
	}
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.id)
	}
	return out
}
