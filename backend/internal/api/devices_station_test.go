package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestDevicesStationProofPreservesPersonalPlayback(t *testing.T) {
	e := newDevEnv(t)
	e.srv.EnableStationDevices()
	source := e.member("Demo A", "fixture-usr-a", "station-source")
	target := e.member("Demo A", "fixture-usr-a", "station-target")
	other := e.member("Demo B", "fixture-usr-b", "station-other")
	caps := map[string]any{"supportsStation": true}
	a := e.register(source, "station-source-browser", "cli_station_a", "Laptop", "computer", caps)
	b := e.register(target, "station-target-browser", "cli_station_b", "Phone", "phone", caps)
	sibling := e.register(target, "station-target-browser", "cli_station_b2", "Phone", "phone", caps)
	legacy := e.register(target, "station-legacy-browser", "cli_station_old", "Tablet", "tablet", nil)
	initial := e.seedClaim(source, a.ClientID)
	e.clock.Advance(2 * time.Second)

	intentionallyPaused := map[string]any{"kind": "station", "playing": false}
	must := func(status, want int, data []byte) {
		t.Helper()
		if status != want {
			t.Fatalf("status = %d, want %d: %s", status, want, data)
		}
	}
	status, data := e.claim(source, a.ClientID, map[string]any{
		"baseEpoch": initial.Epoch, "station": intentionallyPaused,
	})
	must(status, 200, data)
	read := func(actor devActor) deviceSnapshotDTO {
		t.Helper()
		status, data := e.call(actor, http.MethodGet, "/api/v1/devices", nil, false)
		must(status, 200, data)
		var snap deviceSnapshotDTO
		if err := json.Unmarshal(data, &snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	paused := read(source)
	if paused.Station == nil || paused.Station.Playing || paused.Playback.Playing ||
		paused.Playback.PositionMs != initial.Playback.PositionMs+2000 {
		t.Fatalf("station selection did not freeze the personal anchor: %+v / %+v", paused.Station, paused.Playback)
	}
	state := func(actor devActor, client, command string, epoch int64, playing, audible bool, want int) {
		t.Helper()
		status, data := e.state(actor, map[string]any{
			"clientId": client, "appliedCommandId": command, "epoch": epoch, "audible": audible,
			"station": map[string]any{"kind": "station", "playing": playing},
			// A station proof must never write personal fields.
			"positionMs": 99999, "entryId": "radio_entry",
		})
		must(status, want, data)
	}
	state(source, a.ClientID, "", paused.Epoch, true, true, 200)
	if snap := read(other); snap.Station != nil || snap.ActiveDeviceID != "" {
		t.Fatalf("another account saw station state: %+v", snap)
	}
	transfer := func(actor devActor, command, device string, base int64, hint bool, want int) {
		t.Helper()
		status, data := e.call(actor, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
			"commandId": command, "targetDeviceId": device, "baseEpoch": base, "play": hint,
		}, true)
		must(status, want, data)
	}
	transfer(other, "cmd_cross_account", b.DeviceID, paused.Epoch, true, 404)
	transfer(source, "cmd_legacy", legacy.DeviceID, paused.Epoch, true, 409)
	srcResponse, srcEvents := e.openEvents(source, a.ClientID)
	defer srcResponse.Body.Close()
	readSSEFrame(t, srcEvents, time.Second)
	targetResponse, targetEvents := e.openEvents(target, b.ClientID)
	defer targetResponse.Body.Close()
	readSSEFrame(t, targetEvents, time.Second)
	transfer(source, "cmd_station_live", b.DeviceID, paused.Epoch, false, 202)
	frame := readSSEFrame(t, targetEvents, time.Second)
	var cmd deviceCommandEnvelope
	if err := json.Unmarshal([]byte(frame.Data), &cmd); err != nil || frame.Event != "command" || cmd.Kind != "transfer" {
		t.Fatalf("station transfer frame: %+v (%v)", frame, err)
	}
	if len(cmd.Payload) != 4 || !reflect.DeepEqual(cmd.Payload["station"], map[string]any{"kind": "station", "playing": true}) {
		t.Fatalf("station command leaked other payload fields: %+v", cmd.Payload)
	}
	state(other, b.ClientID, cmd.CommandID, cmd.Epoch, true, true, 404)
	state(source, b.ClientID, cmd.CommandID, cmd.Epoch, true, true, 404)
	state(target, sibling.ClientID, cmd.CommandID, cmd.Epoch, true, true, 409)
	state(target, b.ClientID, cmd.CommandID, cmd.Epoch, true, false, 400)
	resultStatus, result := e.commandResult(target, map[string]any{
		"clientId": b.ClientID, "commandId": cmd.CommandID, "epoch": cmd.Epoch, "status": "applied", "audible": true,
	})
	if resultStatus != 400 {
		t.Fatalf("legacy ack accepted as station proof: %d %+v", resultStatus, result)
	}
	resultStatus, result = e.commandResult(target, map[string]any{
		"clientId": b.ClientID, "commandId": cmd.CommandID, "epoch": cmd.Epoch, "status": "blocked",
	})
	if resultStatus != 200 || result["status"] != "blocked" {
		t.Fatalf("blocked transfer: %d %+v", resultStatus, result)
	}
	if snap := read(source); snap.ActiveDeviceID != a.DeviceID || snap.Epoch != paused.Epoch || !snap.Station.Playing {
		t.Fatalf("source lost lease before proof: %+v", snap)
	}
	state(target, b.ClientID, cmd.CommandID, cmd.Epoch, true, true, 200)
	for range 3 {
		frame = readSSEFrame(t, srcEvents, time.Second)
		if frame.Event == "command" {
			break
		}
	}
	if err := json.Unmarshal([]byte(frame.Data), &cmd); err != nil || frame.Event != "command" || cmd.Kind != "fence" {
		t.Fatalf("expected source fence after proof: %+v / %v", frame, err)
	}
	playing := read(target)
	if playing.ActiveClientID != b.ClientID || !playing.Station.Playing ||
		playing.Playback.PositionMs != paused.Playback.PositionMs || !reflect.DeepEqual(playing.Playback.Queue, paused.Playback.Queue) ||
		*playing.Playback.HistorySegmentID != *paused.Playback.HistorySegmentID {
		t.Fatalf("proof did not preserve personal state: %+v", playing.Playback)
	}
	state(target, b.ClientID, "", playing.Epoch, false, false, 200)
	transfer(target, "cmd_station_paused", a.DeviceID, playing.Epoch, true, 202)
	state(source, a.ClientID, "cmd_station_paused", playing.Epoch+1, true, true, 409)
	state(source, a.ClientID, "cmd_station_paused", playing.Epoch+1, false, false, 200)
	restored := read(source)
	if restored.ActiveClientID != a.ClientID || restored.Station == nil || restored.Station.Playing {
		t.Fatalf("station did not transfer paused: %+v", restored)
	}
	status, data = e.claim(source, a.ClientID, map[string]any{"mode": "adopt", "playing": false})
	must(status, 200, data)
	personal := read(source)
	if personal.Station != nil || personal.Playback.PositionMs != paused.Playback.PositionMs ||
		!reflect.DeepEqual(personal.Playback.Queue, paused.Playback.Queue) {
		t.Fatalf("personal restore changed the account queue/position: %+v", personal.Playback)
	}
	status, data = e.claim(source, a.ClientID, map[string]any{"station": intentionallyPaused})
	must(status, 200, data)
	srcResponse.Body.Close()
	targetResponse.Body.Close()
	e.restart(t)
	restarted := read(source)
	if restarted.Station != nil || restarted.ActiveClientID != "" || restarted.Playback.Playing ||
		restarted.Playback.PositionMs != paused.Playback.PositionMs ||
		!reflect.DeepEqual(restarted.Playback.Queue, paused.Playback.Queue) {
		t.Fatalf("restart restored an ephemeral station lease or lost personal state: %+v", restarted)
	}
}

func TestDevicesStationAbortRetryAndParty(t *testing.T) {
	e := newDevEnv(t)
	e.srv.EnableStationDevices()
	a := e.member("Demo A", "fixture-usr-a", "station-abort-a")
	b := e.member("Demo A", "fixture-usr-a", "station-abort-b")
	caps := map[string]any{"supportsStation": true}
	source := e.register(a, "station-abort-source", "cli_abort_a", "Laptop", "computer", caps)
	target := e.register(b, "station-abort-target", "cli_abort_b", "Phone", "phone", caps)
	station := map[string]any{"kind": "station", "playing": false}
	if status, data := e.claim(a, source.ClientID, map[string]any{"station": station}); status != 200 {
		t.Fatalf("station claim with empty personal queue failed: %d %s", status, data)
	}
	snap, _ := e.snapshot(a)
	transfer := func(command string, want int) {
		t.Helper()
		status, data := e.call(a, http.MethodPost, "/api/v1/devices/transfer", map[string]any{
			"commandId": command, "targetDeviceId": target.DeviceID, "baseEpoch": snap.Epoch,
		}, true)
		if status != want {
			t.Fatalf("transfer %s = %d, want %d: %s", command, status, want, data)
		}
	}
	lateProof := func(command string) {
		t.Helper()
		status, data := e.state(b, map[string]any{
			"clientId": target.ClientID, "epoch": snap.Epoch + 1, "station": station, "audible": false, "appliedCommandId": command,
		})
		if status != 409 {
			t.Fatalf("late proof = %d: %s", status, data)
		}
	}
	transfer("cmd_station_cancel", 202)
	status, data := e.call(a, http.MethodPost, "/api/v1/devices/commands/cmd_station_cancel/cancel", nil, true)
	if status != 200 {
		t.Fatalf("cancel = %d: %s", status, data)
	}
	transfer("cmd_station_cancel", 200) // replay, never dispatch again
	transfer("cmd_station_retry", 202)
	lateProof("cmd_station_cancel")
	e.clock.Advance(deviceProofTimeout)
	lateProof("cmd_station_retry")
	if outcome, _ := e.poll(a, "cmd_station_retry"); outcome["status"] != "expired" {
		t.Fatalf("proof window did not expire: %+v", outcome)
	}
	transfer("cmd_station_party", 202)
	if status, hb := e.heartbeat(b, map[string]any{"clientId": target.ClientID, "mode": "party"}); status != 200 {
		t.Fatalf("target entering Party = %d: %+v", status, hb)
	}
	lateProof("cmd_station_party")
	transfer("cmd_station_no_party_target", 409)
	if now, _ := e.snapshot(a); now.ActiveClientID != source.ClientID || now.Epoch != snap.Epoch || now.PendingTransfer != nil {
		t.Fatalf("abort or expiry moved source lease: %+v", now)
	}
}
