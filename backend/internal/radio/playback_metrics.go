package radio

import (
	"net/http"
	"sync"
	"time"
)

type playbackMetric struct {
	Transport string `json:"transport"`
	Event     string `json:"event"`
	MS        int    `json:"ms"`
}

type playbackAggregate struct {
	count int64
	total int64
	max   int
}

type playbackMetrics struct {
	mu    sync.Mutex
	since time.Time
	bins  map[[2]string]playbackAggregate
}

func (a *api) recordPlaybackMetric(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.requireMutation(w, r); !ok || !requireJSON(w, r) {
		return
	}
	var metric playbackMetric
	if !decodeJSON(w, r, &metric) {
		return
	}
	switch metric.Transport {
	case "aac-native", "aac-mse", "mp3":
	default:
		http.Error(w, "invalid transport", http.StatusBadRequest)
		return
	}
	switch metric.Event {
	case "startup", "buffering", "fallback", "drift":
	default:
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	if metric.MS < 0 || metric.MS > 60_000 {
		http.Error(w, "invalid duration", http.StatusBadRequest)
		return
	}
	m := &a.playbackMetrics
	now := time.Now()
	m.mu.Lock()
	var completed map[[2]string]playbackAggregate
	if m.bins == nil || now.Sub(m.since) >= time.Minute {
		completed = m.bins
		m.bins = make(map[[2]string]playbackAggregate, 12)
		m.since = now
	}
	key := [2]string{metric.Transport, metric.Event}
	bin := m.bins[key]
	bin.count++
	bin.total += int64(metric.MS)
	bin.max = max(bin.max, metric.MS)
	m.bins[key] = bin
	m.mu.Unlock()
	for category, aggregate := range completed {
		if category[1] == "fallback" {
			a.logger.Info("Listeners switched audio format", "transport", category[0], "switches", aggregate.count)
			continue
		}
		a.logger.Info("Playback timing", "transport", category[0], "measurement", category[1],
			"samples", aggregate.count, "average_ms", aggregate.total/aggregate.count, "max_ms", aggregate.max)
	}
	w.WriteHeader(http.StatusNoContent)
}
