package radio

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

const (
	maxEventReplay = 4096
	eventPollEvery = time.Second
	heartbeatEvery = 15 * time.Second
	sseWriteLimit  = 2 * time.Second
)

func (a *api) events(w http.ResponseWriter, r *http.Request) {
	identity, token, ok := a.requireIdentity(w, r)
	if !ok {
		return
	}
	release, ok := a.admission.openEvents(identity.User.ID)
	if !ok {
		rejectCapacity(w, "events_capacity", "too many event connections", 5*time.Second)
		return
	}
	defer release()
	a.streamEvents(w, r, token)
}

func (a *api) streamEvents(w http.ResponseWriter, r *http.Request, token string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal_error", "streaming unavailable")
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "private, no-store")
	header.Set("X-Accel-Buffering", "no")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	oldest, latest, count, err := a.store.EventBounds(r.Context(), a.epoch)
	if err != nil {
		a.logger.Error("read event bounds failed", "error", err)
		return
	}

	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	after := latest
	if cursor != "" {
		epoch, seq, valid := parseEventCursor(cursor)
		if !valid {
			_ = writeSSEReset(w, flusher, a.epoch, latest, "out_of_range")
			return
		}
		if epoch != a.epoch {
			_ = writeSSEReset(w, flusher, a.epoch, latest, "epoch_mismatch")
			return
		}
		if seq < 0 || seq > latest {
			_ = writeSSEReset(w, flusher, a.epoch, latest, "out_of_range")
			return
		}
		if count > 0 && seq+1 < oldest {
			_ = writeSSEReset(w, flusher, a.epoch, latest, "out_of_range")
			return
		}
		if latest-seq > maxEventReplay {
			_ = writeSSEReset(w, flusher, a.epoch, latest, "out_of_range")
			return
		}
		after = seq
	}

	if cursor != "" {
		events, err := a.store.EventsAfter(r.Context(), a.epoch, after, maxEventReplay)
		if err != nil {
			a.logger.Error("replay events failed", "error", err)
			return
		}
		for _, event := range events {
			if event.Seq <= after {
				continue
			}
			if err := writeSSEEvent(w, flusher, event); err != nil {
				return
			}
			after = event.Seq
		}
	}

	heartbeat := time.NewTicker(heartbeatEvery)
	defer heartbeat.Stop()
	poll := time.NewTicker(eventPollEvery)
	defer poll.Stop()

	lastListeners, lastStatus := -1, ""
	var stationChanged <-chan struct{}
	sendStationStatus := func() error {
		if a.playout == nil {
			return nil
		}
		stationChanged = a.playout.StationChanges()
		listeners, status := a.playout.Listeners(), a.playout.Status()
		if listeners == lastListeners && status == lastStatus {
			return nil
		}
		if err := setSSEWriteDeadline(w); err != nil {
			return err
		}
		// No SSE id: presence does not advance the durable cursor.
		data, err := json.Marshal(map[string]any{
			"epoch": a.epoch, "seq": after, "serverTimeMs": time.Now().UTC().UnixMilli(),
			"data": map[string]any{"listeners": listeners, "status": status},
		})
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: station.status\ndata: %s\n\n", data); err != nil {
			return err
		}
		flusher.Flush()
		lastListeners, lastStatus = listeners, status
		return nil
	}
	if err := sendStationStatus(); err != nil {
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-stationChanged:
			if err := sendStationStatus(); err != nil {
				return
			}
		case <-heartbeat.C:
			if _, err := a.authenticate(r, token); err != nil {
				return
			}
			if err := setSSEWriteDeadline(w); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-poll.C:
			events, err := a.store.EventsAfter(r.Context(), a.epoch, after, 256)
			if err != nil {
				continue
			}
			for _, event := range events {
				if event.Seq <= after {
					continue
				}
				if err := writeSSEEvent(w, flusher, event); err != nil {
					return
				}
				after = event.Seq
			}
		}
	}
}

func parseEventCursor(value string) (string, int64, bool) {
	epoch, rawSeq, ok := strings.Cut(value, ":")
	if !ok || epoch == "" || rawSeq == "" {
		return "", 0, false
	}
	seq, err := strconv.ParseInt(rawSeq, 10, 64)
	if err != nil || seq < 0 {
		return "", 0, false
	}
	return epoch, seq, true
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event store.Event) error {
	envelope := struct {
		Epoch        string          `json:"epoch"`
		Seq          int64           `json:"seq"`
		ServerTimeMs int64           `json:"serverTimeMs"`
		Data         json.RawMessage `json:"data"`
	}{
		Epoch:        event.Epoch,
		Seq:          event.Seq,
		ServerTimeMs: event.AtMS,
		Data:         json.RawMessage(event.DataJSON),
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}
	if err := setSSEWriteDeadline(w); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "id: %s:%d\nevent: %s\ndata: %s\n\n", event.Epoch, event.Seq, event.Type, body); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeSSEReset(w http.ResponseWriter, flusher http.Flusher, epoch string, seq int64, reason string) error {
	envelope := struct {
		Epoch        string `json:"epoch"`
		Seq          int64  `json:"seq"`
		ServerTimeMs int64  `json:"serverTimeMs"`
		Data         struct {
			Reason string `json:"reason"`
		} `json:"data"`
	}{
		Epoch:        epoch,
		Seq:          seq,
		ServerTimeMs: time.Now().UTC().UnixMilli(),
	}
	envelope.Data.Reason = reason
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	if err := setSSEWriteDeadline(w); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: reset\ndata: %s\n\n", body); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func setSSEWriteDeadline(w http.ResponseWriter) error {
	return http.NewResponseController(w).SetWriteDeadline(time.Now().Add(sseWriteLimit))
}
