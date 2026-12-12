package api

import (
	"net/http"
	"testing"
)

// A device must not be able to forget itself: the acting session owns a live
// client on the target row, so DELETE is refused and the row survives. A
// different session of the same account may still forget it.
func TestDevicesForgetOwnDeviceRefused(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-forget-self-a")
	ra := e.register(a, "browser-forget-a", "cli_fa", "Chrome on Windows", "computer", nil)
	b := e.member("Demo A", "fixture-usr-a", "dev-forget-other-a")
	rb := e.register(b, "browser-forget-b", "cli_fb", "Chrome on Mac", "computer", nil)

	// Own device (a registered ra and still holds its client): refused.
	resp, data := e.do(a, http.MethodDelete, "/api/v1/devices/"+ra.DeviceID, nil, true)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("forget own device: status = %d (%s), want 403", resp.StatusCode, data)
	}
	snap, _ := e.snapshot(a)
	found := false
	for _, d := range snap.Devices {
		if d.ID == ra.DeviceID {
			found = true
		}
	}
	if !found {
		t.Fatalf("own device row must survive a refused forget: %+v", snap.Devices)
	}
	// Another session's device: still forgettable by a.
	resp, data = e.do(a, http.MethodDelete, "/api/v1/devices/"+rb.DeviceID, nil, true)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("forget other device: status = %d (%s), want 204", resp.StatusCode, data)
	}
}

// When the server loses a tab's client record (session rotation, prune after
// a freeze, process restart), the tab re-registers with the same browserKey
// and must get the SAME device row back — never a duplicate.
func TestDevicesReregisterAfterUnregisterReusesRow(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-reregister-a")
	r1 := e.register(a, "browser-reregister", "cli_r1", "Brave on Windows", "computer", nil)

	st, data := e.call(a, http.MethodPost, "/api/v1/devices/me/unregister", map[string]any{"clientId": r1.ClientID}, true)
	if st != http.StatusNoContent {
		t.Fatalf("unregister: %d (%s)", st, data)
	}
	// The lost client now heartbeats to nowhere and snapshots carry no "you".
	hb, _ := e.heartbeat(a, map[string]any{"clientId": r1.ClientID})
	if hb != http.StatusNotFound {
		t.Fatalf("heartbeat of lost client: %d, want 404", hb)
	}
	// Re-registering the same browserKey (even from a new clientId) reuses
	// the row and its id.
	r2 := e.register(a, "browser-reregister", "cli_r2", "Brave on Windows", "computer", nil)
	if r2.DeviceID != r1.DeviceID {
		t.Fatalf("re-register must reuse the row: %s -> %s", r1.DeviceID, r2.DeviceID)
	}
	snap, _ := e.snapshot(a)
	count := 0
	for _, d := range snap.Devices {
		if d.ID == r1.DeviceID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("exactly one row for the browser, got %d: %+v", count, snap.Devices)
	}
	hb, _ = e.heartbeat(a, map[string]any{"clientId": r2.ClientID})
	if hb != http.StatusOK {
		t.Fatalf("heartbeat after re-register: %d, want 200", hb)
	}
}
