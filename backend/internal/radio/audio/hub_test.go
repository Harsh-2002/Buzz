package audio

import "testing"

func TestSegmentRingBoundsAndDelayed(t *testing.T) {
	ring, err := NewSegmentRing(3)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		segment, err := ring.Append(int64(i*SegmentSamples), SegmentSamples, []byte{byte(i)})
		if err != nil {
			t.Fatal(err)
		}
		if segment.Sequence != int64(i+1) {
			t.Errorf("sequence = %d", segment.Sequence)
		}
	}
	if _, ok := ring.Get(1); ok {
		t.Error("evicted segment is still present")
	}
	if segment, ok := ring.Get(4); !ok || segment.StartSample != 3*SegmentSamples {
		t.Errorf("latest segment = %+v ok=%v", segment, ok)
	}
	delayed := ring.Delayed(4*SegmentSamples, 0, 10)
	if len(delayed) != 3 {
		t.Errorf("delayed = %d", len(delayed))
	}
	if got := ring.Latest(2); len(got) != 2 || got[1].Sequence != 4 {
		t.Errorf("latest = %+v", got)
	}
}

func TestHubFanoutAndSlowDrop(t *testing.T) {
	hub := NewHub(1)
	slow, cancelSlow := hub.Subscribe()
	defer cancelSlow()
	fast, cancelFast := hub.Subscribe()
	defer cancelFast()

	hub.Publish(Segment{Sequence: 1})
	if got := <-fast.C; got.Sequence != 1 {
		t.Errorf("fast first = %+v", got)
	}
	hub.Publish(Segment{Sequence: 2})
	if got := <-fast.C; got.Sequence != 2 {
		t.Errorf("fast second = %+v", got)
	}
	if hub.Dropped() != 1 {
		t.Errorf("dropped = %d", hub.Dropped())
	}
	if got := <-slow.C; got.Sequence != 1 {
		t.Errorf("slow buffered = %+v", got)
	}
	if _, ok := <-slow.C; ok {
		t.Error("slow subscriber channel was not closed")
	}
}

func TestHubFanoutToAll(t *testing.T) {
	hub := NewHub(2)
	one, cancelOne := hub.Subscribe()
	two, cancelTwo := hub.Subscribe()
	defer cancelOne()
	defer cancelTwo()
	hub.Publish(Segment{Sequence: 7})
	if (<-one.C).Sequence != 7 || (<-two.C).Sequence != 7 {
		t.Error("fan-out did not reach both subscribers")
	}
	if hub.Subscribers() != 2 {
		t.Errorf("subscribers = %d", hub.Subscribers())
	}
}
