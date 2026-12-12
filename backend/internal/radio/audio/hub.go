package audio

import (
	"errors"
	"fmt"
	"sync"
)

// SegmentRing is a bounded store of recent live segments. Capacity is sized to
// exceed the advertised HLS window plus the retention period.
type SegmentRing struct {
	mu       sync.RWMutex
	capacity int
	segments []Segment
	next     int64
}

// NewSegmentRing creates a ring with capacity complete segments.
func NewSegmentRing(capacity int) (*SegmentRing, error) {
	if capacity < 1 {
		return nil, errors.New("audio: segment ring capacity must be positive")
	}
	return &SegmentRing{
		capacity: capacity,
		segments: make([]Segment, 0, capacity),
		next:     1,
	}, nil
}

// Append adds a segment and returns its assigned sequence.
func (r *SegmentRing) Append(startSample int64, sampleCount int, data []byte) (Segment, error) {
	if sampleCount <= 0 || len(data) == 0 {
		return Segment{}, errors.New("audio: invalid segment")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	segment := Segment{
		Sequence:    r.next,
		StartSample: startSample,
		SampleCount: sampleCount,
		Bytes:       data,
	}
	if n := len(r.segments); n > 0 {
		previous := r.segments[n-1]
		segment.Discontinuity = previous.Discontinuity
		if startSample != previous.StartSample+int64(previous.SampleCount) {
			segment.Discontinuity++
		}
	}
	r.next++
	r.segments = append(r.segments, segment)
	if len(r.segments) > r.capacity {
		copy(r.segments, r.segments[len(r.segments)-r.capacity:])
		r.segments = r.segments[:r.capacity]
	}
	return segment, nil
}

// Get returns a segment by sequence.
func (r *SegmentRing) Get(sequence int64) (Segment, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.segments) > 0 {
		index := sequence - r.segments[0].Sequence
		if index >= 0 && index < int64(len(r.segments)) {
			return r.segments[index], true
		}
	}
	return Segment{}, false
}

// Delayed returns up to max complete segments whose end is at least delay
// samples behind live.
func (r *SegmentRing) Delayed(liveSample, delaySamples int64, max int) []Segment {
	if max <= 0 {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	edge := liveSample - delaySamples
	end := 0
	for _, segment := range r.segments {
		if int64(segment.StartSample)+int64(segment.SampleCount) > edge {
			break
		}
		end++
	}
	start := end - min(max, end)
	return append([]Segment(nil), r.segments[start:end]...)
}

// Latest returns up to limit newest segments.
func (r *SegmentRing) Latest(limit int) []Segment {
	if limit <= 0 {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	start := len(r.segments) - limit
	if start < 0 {
		start = 0
	}
	return append([]Segment(nil), r.segments[start:]...)
}

// Len returns the retained segment count.
func (r *SegmentRing) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.segments)
}

// Subscription receives immutable segments.
type Subscription struct {
	ID int64
	C  <-chan Segment
}

// Hub fans out live segments to bounded per-subscriber channels. Publishing is
// non-blocking: a full subscriber is dropped with a closed channel.
type Hub struct {
	mu      sync.Mutex
	buffer  int
	nextID  int64
	subs    map[int64]chan Segment
	dropped int64
}

// NewHub creates a hub with a per-subscriber buffer.
func NewHub(buffer int) *Hub {
	if buffer < 1 {
		buffer = 4
	}
	return &Hub{
		buffer: buffer,
		subs:   make(map[int64]chan Segment),
	}
}

// Subscribe registers a listener. Cancel must be called when done; it is safe
// after a drop.
func (h *Hub) Subscribe() (Subscription, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextID++
	id := h.nextID
	ch := make(chan Segment, h.buffer)
	h.subs[id] = ch
	return Subscription{ID: id, C: ch}, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if existing, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(existing)
		}
	}
}

// Publish delivers a segment without blocking the producer.
func (h *Hub) Publish(segment Segment) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, ch := range h.subs {
		select {
		case ch <- segment:
		default:
			delete(h.subs, id)
			close(ch)
			h.dropped++
		}
	}
}

// Subscribers returns the current subscriber count.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Dropped returns the number of slow subscribers dropped.
func (h *Hub) Dropped() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dropped
}

func (h *Hub) String() string {
	return fmt.Sprintf("hub(subscribers=%d dropped=%d)", h.Subscribers(), h.Dropped())
}
