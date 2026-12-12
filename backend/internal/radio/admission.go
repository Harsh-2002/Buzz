package radio

import (
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

const (
	guestBurst          = 24
	guestRefill         = time.Second
	maxEventStreams     = 128
	maxStreamsPerMember = 3
	maxRateKeys         = 4096
	guestsPerNetwork    = 12
	guestNetworkWindow  = 10 * time.Minute
	actionsPerUser      = 36
	actionsPerNetwork   = 120
	actionWindow        = time.Minute
)

// Admission protects resources shared by all listeners. Playback and event
// subscriptions for existing sessions do not consume new-guest capacity.
type admission struct {
	mu              sync.Mutex
	guestTokens     int
	refilledAt      time.Time
	streams         int
	perUser         map[string]int
	guestByNetwork  windowBudget[netip.Prefix]
	actionByUser    windowBudget[string]
	actionByNetwork windowBudget[netip.Prefix]
}

type windowBudget[K comparable] struct {
	start time.Time
	uses  map[K]int
}

// Called with the admission mutex held. Fixed windows keep memory bounded
// even when many clients present new source addresses.
func (b *windowBudget[K]) allow(now time.Time, key K, window time.Duration, limit int) bool {
	if start := now.Truncate(window); start.After(b.start) || b.uses == nil {
		b.start = start
		b.uses = make(map[K]int)
	}
	used, exists := b.uses[key]
	if used >= limit || (!exists && len(b.uses) >= maxRateKeys) {
		return false
	}
	b.uses[key] = used + 1
	return true
}

func (a *admission) guest(now time.Time, network netip.Prefix) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refilledAt.IsZero() {
		a.guestTokens = guestBurst
		a.refilledAt = now
	} else if refill := now.Sub(a.refilledAt) / guestRefill; refill > 0 {
		a.guestTokens = min(guestBurst, a.guestTokens+int(refill))
		a.refilledAt = a.refilledAt.Add(refill * guestRefill)
	}
	if a.guestTokens == 0 {
		return guestRefill
	}
	if network.IsValid() && !a.guestByNetwork.allow(now, network, guestNetworkWindow, guestsPerNetwork) {
		return a.guestByNetwork.start.Add(guestNetworkWindow).Sub(now)
	}
	a.guestTokens--
	return 0
}

func (a *admission) action(now time.Time, user string, network netip.Prefix) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.actionByUser.allow(now, user, actionWindow, actionsPerUser) ||
		(network.IsValid() && !a.actionByNetwork.allow(now, network, actionWindow, actionsPerNetwork)) {
		return now.Truncate(actionWindow).Add(actionWindow).Sub(now)
	}
	return 0
}

// Use Music's trusted-proxy policy for the station's independent quotas.
func (a *api) clientNetwork(r *http.Request) (netip.Prefix, bool) {
	var addr netip.Addr
	if a.clientAddress != nil {
		var ok bool
		addr, ok = a.clientAddress(r)
		if !ok {
			return netip.Prefix{}, false
		}
	} else {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return netip.Prefix{}, false
		}
		addr, err = netip.ParseAddr(peer)
		if err != nil {
			return netip.Prefix{}, false
		}
	}
	addr = addr.Unmap().WithZone("")
	bits := 64
	if addr.Is4() {
		bits = 32
	}
	return netip.PrefixFrom(addr, bits).Masked(), true
}

func (a *admission) openEvents(user string) (release func(), ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.streams >= maxEventStreams || a.perUser[user] >= maxStreamsPerMember {
		return nil, false
	}
	if a.perUser == nil {
		a.perUser = make(map[string]int)
	}
	a.streams++
	a.perUser[user]++
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.streams--
		a.perUser[user]--
		if a.perUser[user] == 0 {
			delete(a.perUser, user)
		}
	}, true
}

func rejectCapacity(w http.ResponseWriter, code, message string, retry time.Duration) {
	w.Header().Set("Retry-After", retryAfterSeconds(retry))
	writeError(w, http.StatusTooManyRequests, code, message)
}
