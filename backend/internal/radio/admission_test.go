package radio

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestClientNetworkUsesTrustedMusicAddress(t *testing.T) {
	app := &api{}
	req := httptest.NewRequest("GET", "/api/v1/radio/state", nil)
	req.RemoteAddr = "192.0.2.20:4567"
	req.Header.Set("X-Forwarded-For", "2001:db8:23::12")
	if network, ok := app.clientNetwork(req); !ok || network.String() != "192.0.2.20/32" {
		t.Fatalf("direct connection = %v, %v", network, ok)
	}
	app.clientAddress = func(*http.Request) (netip.Addr, bool) { return netip.MustParseAddr("2001:db8:23::12"), true }
	if network, ok := app.clientNetwork(req); !ok || network.String() != "2001:db8:23::/64" {
		t.Fatalf("trusted proxy connection = %v, %v", network, ok)
	}
	app.clientAddress = func(*http.Request) (netip.Addr, bool) { return netip.Addr{}, false }
	if _, ok := app.clientNetwork(req); ok {
		t.Fatal("accepted an ambiguous forwarded address")
	}
}

func TestNetworkBudgetOutlivesGuestSession(t *testing.T) {
	var limits admission
	now := time.Now().Truncate(guestNetworkWindow)
	network := netip.MustParsePrefix("2001:db8:23::/64")
	for range guestsPerNetwork {
		if retry := limits.guest(now, network); retry != 0 {
			t.Fatal("guest refused below source limit")
		}
	}
	if retry := limits.guest(now, network); retry != guestNetworkWindow {
		t.Fatalf("retry = %v, want %v", retry, guestNetworkWindow)
	}
	if retry := limits.guest(now, netip.MustParsePrefix("192.0.2.20/32")); retry != 0 {
		t.Fatalf("different network refused: retry %v", retry)
	}
	if retry := limits.guest(now.Add(guestNetworkWindow), network); retry != 0 {
		t.Fatalf("expired source window did not recover: %v", retry)
	}
}

func TestGuestAdmissionBudget(t *testing.T) {
	var limits admission
	now := time.Now()
	for i := range guestBurst {
		if limits.guest(now, netip.Prefix{}) != 0 {
			t.Fatalf("guest %d was refused", i)
		}
	}
	if limits.guest(now, netip.Prefix{}) == 0 {
		t.Fatal("guest admitted past burst")
	}
	if limits.guest(now.Add(guestRefill), netip.Prefix{}) != 0 ||
		limits.guest(now.Add(guestRefill), netip.Prefix{}) == 0 {
		t.Fatal("refill did not admit exactly one guest")
	}
}

func TestEventAdmissionReleasesCapacity(t *testing.T) {
	var limits admission
	releases := make([]func(), 0, maxStreamsPerMember)
	for range maxStreamsPerMember {
		release, ok := limits.openEvents("listener")
		if !ok {
			t.Fatal("event stream refused below limit")
		}
		releases = append(releases, release)
	}
	if _, ok := limits.openEvents("listener"); ok {
		t.Fatal("event stream admitted past member limit")
	}
	for _, release := range releases {
		release()
	}
	if limits.streams != 0 || len(limits.perUser) != 0 {
		t.Fatal("released streams retained resources")
	}
}
