package playout

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Harsh-2002/Buzz/backend/internal/radio/audio"
	"github.com/Harsh-2002/Buzz/backend/internal/radio/store"
)

type emptyFetcher struct{}

func (emptyFetcher) Fetch(context.Context, audio.Profile, string) ([]byte, error) {
	return nil, errors.New("no audio")
}

func limitEngine(t *testing.T, now *time.Time) *Engine {
	t.Helper()
	st, err := store.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, err := New(st, emptyFetcher{}, "epoch", Options{
		Now: func() time.Time { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func TestHLSLeaseLimitsAndIdleExpiry(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	first, err := engine.AcquireHLSLease("session")
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.AcquireHLSLease("session")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Error("lease IDs are not unique")
	}
	if _, err := engine.AcquireHLSLease("session"); err == nil {
		t.Fatal("third lease was accepted")
	} else {
		var limit *LimitError
		if !errors.As(err, &limit) || limit.RetryAfter <= 0 {
			t.Errorf("third lease error = %v", err)
		}
	}
	now = now.Add(HLSLeaseIdle + time.Second)
	if _, err := engine.AcquireHLSLease("session"); err != nil {
		t.Errorf("lease after idle expiry: %v", err)
	}
}

func TestHLSGlobalLeaseCap(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	for i := 0; i < HLSMaxLeasesGlobal/2; i++ {
		session := "session-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		if _, err := engine.AcquireHLSLease(session); err != nil {
			t.Fatalf("lease %d/1: %v", i, err)
		}
		if _, err := engine.AcquireHLSLease(session); err != nil {
			t.Fatalf("lease %d/2: %v", i, err)
		}
	}
	if _, err := engine.AcquireHLSLease("overflow"); err == nil {
		t.Fatal("global cap was not enforced")
	}
}

func TestHLSRequestBudgetAndRecovery(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	lease, err := engine.AcquireHLSLease("session")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		if err := engine.HLSRequest("session", lease, HLSSegment); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	err = engine.HLSRequest("session", lease, HLSSegment)
	var limit *LimitError
	if !errors.As(err, &limit) || limit.RetryAfter <= 0 {
		t.Fatalf("budget error = %v", err)
	}
	now = now.Add(limit.RetryAfter)
	if err := engine.HLSRequest("session", lease, HLSSegment); err != nil {
		t.Fatalf("budget did not recover: %v", err)
	}
	if err := engine.HLSRequest("other", lease, HLSSegment); !errors.Is(err, ErrLeaseInvalid) {
		t.Errorf("wrong session error = %v", err)
	}
}

func TestHLSPlaybackSurvivesWaveformAndOtherTabBursts(t *testing.T) {
	now := time.Unix(0, 0)
	engine := limitEngine(t, &now)
	first, err := engine.AcquireHLSLease("session")
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.AcquireHLSLease("session")
	if err != nil {
		t.Fatal(err)
	}
	for range 24 {
		if err := engine.HLSRequest("session", first, HLSSegment); err != nil {
			t.Fatal(err)
		}
	}
	for range 6 {
		if err := engine.HLSRequest("session", second, HLSWaveform); err != nil {
			t.Fatal(err)
		}
	}
	var limit *LimitError
	if err := engine.HLSRequest("session", second, HLSWaveform); !errors.As(err, &limit) {
		t.Fatalf("waveform flood was not limited: %v", err)
	}
	if err := engine.HLSRequest("session", first, HLSPlaylist); err != nil {
		t.Fatalf("segment burst starved the playlist: %v", err)
	}
	for range 60 {
		if err := engine.HLSRequest("session", second, HLSPlaylist); err != nil {
			t.Fatalf("playlist refresh starved: %v", err)
		}
		for range 3 {
			if err := engine.HLSRequest("session", second, HLSSegment); err != nil {
				t.Fatalf("native range requests starved: %v", err)
			}
		}
		now = now.Add(time.Second)
	}
}

func TestMP3HandleBudgetAndExpiry(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	engine.current = &program{}
	for range HLSMaxPerSession {
		if _, _, err := engine.NegotiateMP3("listener"); err != nil {
			t.Fatal(err)
		}
	}
	var limit *LimitError
	if _, _, err := engine.NegotiateMP3("listener"); !errors.As(err, &limit) {
		t.Fatalf("MP3 request past session limit: %v", err)
	}
	now = now.Add(time.Minute + time.Second)
	if _, _, err := engine.NegotiateMP3("listener"); err != nil {
		t.Fatalf("MP3 handle capacity did not recover: %v", err)
	}
}

func TestListenersCountRecentAudioOncePerSession(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	first, err := engine.AcquireHLSLease("listener")
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.AcquireHLSLease("listener")
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.HLSRequest("listener", first, HLSPlaylist); err != nil {
		t.Fatal(err)
	}
	if got := engine.Listeners(); got != 0 {
		t.Fatalf("playlist-only session counted: %d", got)
	}
	engine.ObserveHLSSegment("listener", first)
	engine.ObserveHLSSegment("listener", second)
	if got := engine.Listeners(); got != 1 {
		t.Fatalf("multiple tabs counted more than once: %d", got)
	}
	now = now.Add(25 * time.Second)
	if got := engine.Listeners(); got != 0 {
		t.Fatalf("inactive session still counted: %d", got)
	}
}

func TestListenerPresenceRequiresPlayingAndMedia(t *testing.T) {
	now := time.Now()
	engine := limitEngine(t, &now)
	lease, err := engine.AcquireHLSLease("listener")
	if err != nil {
		t.Fatal(err)
	}
	const handle = "aac_player"
	engine.EnableHLSPresence("listener", lease, handle)
	checkCount := func(want int) {
		t.Helper()
		if got := engine.Listeners(); got != want {
			t.Fatalf("listeners = %d, want %d", got, want)
		}
	}

	engine.SetListenerPlaying("listener", handle, 1, true)
	checkCount(0)
	changed := engine.StationChanges()
	engine.ObserveHLSSegment("listener", lease)
	select {
	case <-changed:
	default:
		t.Fatal("first audio segment did not notify station subscribers")
	}
	checkCount(1)
	changed = engine.StationChanges()
	engine.ObserveHLSSegment("listener", lease)
	select {
	case <-changed:
		t.Fatal("continuing audio notified station subscribers")
	default:
	}
	engine.SetListenerPlaying("another-session", handle, 2, false)
	checkCount(1)
	engine.SetListenerPlaying("listener", handle, 3, false)
	select {
	case <-changed:
	default:
		t.Fatal("pause did not notify station subscribers")
	}
	engine.SetListenerPlaying("listener", handle, 2, true)
	engine.ObserveHLSSegment("listener", lease)
	checkCount(0)
	engine.SetListenerPlaying("listener", handle, 4, true)
	checkCount(1)
	now = now.Add(10 * time.Second)
	checkCount(0)
}
