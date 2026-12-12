package api

import (
	"net/http"
	"testing"
	"time"
)

// A target that is alive but still loading extends the transfer proof
// deadline (heartbeat or a non-audible report naming the transfer), capped
// by the 30 s transfer window; a silent target still expires on schedule.
func TestTransferProofDeadlineExtendsOnTargetLiveness(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-h-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-h-b")
	ra := e.register(a, "browser-h-a", "cli_ha", "Laptop", "computer", nil)
	rb := e.register(b, "browser-h-b", "cli_hb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)

	st, data := e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_h1", "targetDeviceId": rb.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	if st != http.StatusAccepted {
		t.Fatalf("transfer: %d (%s)", st, data)
	}
	// t+9s: target heartbeat (still loading) -> deadline t+19s.
	e.clock.Advance(9 * time.Second)
	e.heartbeat(b, map[string]any{"clientId": rb.ClientID})
	// t+18s: past the original 10s proof deadline, still pending.
	e.clock.Advance(9 * time.Second)
	polled, _ := e.poll(a, "cmd_h1")
	if polled["status"] != "pending" {
		t.Fatalf("at t+18 poll = %v, want pending (deadline extended)", polled)
	}
	// A non-audible report naming the transfer also extends (now t+28s).
	st, why := e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": snap.Epoch + 1, "appliedCommandId": "cmd_h1",
		"audible": false, "playing": true, "origin": "remote",
	})
	if st != http.StatusOK {
		t.Fatalf("loading report: %d (%s)", st, why)
	}
	e.clock.Advance(9 * time.Second) // t+27s
	polled, _ = e.poll(a, "cmd_h1")
	if polled["status"] != "pending" {
		t.Fatalf("at t+27 poll = %v, want pending (report extended)", polled)
	}
	// Past the 30s window the transfer expires even though reports extended
	// the proof deadline only up to the window cap.
	e.clock.Advance(5 * time.Second) // t+32s
	polled, _ = e.poll(a, "cmd_h1")
	if polled["status"] != "expired" {
		t.Fatalf("at t+32 poll = %v, want expired", polled)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 1 || snap.ActiveDeviceID != ra.DeviceID {
		t.Fatalf("expired transfer moved the epoch: %+v", snap)
	}
}

// Server-side handoff latencies stay small: transfer create (request to
// command dispatch) and proof report to commit/fence both complete well
// inside a second against the in-process server under the race detector.
func TestTransferServerLatenciesSmall(t *testing.T) {
	e := newDevEnv(t)
	a := e.member("Demo A", "fixture-usr-a", "dev-lat-a")
	b := e.member("Demo A", "fixture-usr-a", "dev-lat-b")
	ra := e.register(a, "browser-lat-a", "cli_la", "Laptop", "computer", nil)
	rb := e.register(b, "browser-lat-b", "cli_lb", "Phone", "phone", nil)
	snap := e.seedClaim(a, ra.ClientID)
	if snap.ActiveDeviceID != ra.DeviceID {
		t.Fatalf("seed claim active = %+v", snap)
	}

	start := time.Now()
	st, data := e.call(b, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
		"commandId": "cmd_lat1", "targetDeviceId": rb.DeviceID,
		"baseEpoch": snap.Epoch, "baseRevision": snap.Revision,
	}, true)
	transferDur := time.Since(start)
	transferMs := transferDur.Milliseconds()
	if st != http.StatusAccepted {
		t.Fatalf("transfer: %d (%s)", st, data)
	}
	start = time.Now()
	st, why := e.stateReport(b, map[string]any{
		"clientId": rb.ClientID, "epoch": snap.Epoch + 1, "appliedCommandId": "cmd_lat1",
		"audible": true, "playing": true, "positionMs": 2000, "origin": "remote",
	})
	proofDur := time.Since(start)
	proofMs := proofDur.Milliseconds()
	if st != http.StatusOK {
		t.Fatalf("proof: %d (%s)", st, why)
	}
	snap, _ = e.snapshot(a)
	if snap.Epoch != 2 || snap.ActiveDeviceID != rb.DeviceID {
		t.Fatalf("after proof: %+v", snap)
	}
	t.Logf("transfer create %s, proof commit %s", transferDur, proofDur)
	if transferMs > 1_000 {
		t.Fatalf("transfer create took %dms, want < 1000ms", transferMs)
	}
	if proofMs > 1_000 {
		t.Fatalf("proof commit took %dms, want < 1000ms", proofMs)
	}
}
