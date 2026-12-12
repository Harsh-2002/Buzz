import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
	applyDecision,
	CommandDeduper,
	commandExpired,
	compareDevices,
	deviceReconcileDecision,
	deviceStateMismatch,
	deviceStateTag,
	deviceSubline,
	isControllable,
	isRetryableStateFailure,
	lastSeenLabel,
	leadCompensatedPositionMs,
	playbackAdoptionDecision,
	projectedAtReceiptMs,
	playingOnLabel,
	projectedPositionMs,
	queueSignature,
	registerRetryDelayMs,
	REGISTER_RETRY_DELAYS_MS,
	selfDeviceRow,
	snapshotIdentityLost,
	stateRetryDelayMs,
	STATE_REPORT_RETRY_DELAYS_MS,
	supportsRemoteVolume,
	transferPositionMs,
	updatedLeadMs,
	type PlaybackAdoptionInput
} from '../src/lib/devices/state.ts';
import {
	normalizeCommand,
	normalizeOutcome,
	normalizePlayback,
	normalizeSnapshot
} from '../src/lib/devices/api.ts';
import type { DevicePlayback, DeviceRow } from '../src/lib/devices/api.ts';

function playback(patch: Partial<DevicePlayback> = {}): DevicePlayback {
	return {
		entryId: 'ent_1',
		trackId: 'trk-101',
		playing: true,
		positionMs: 10_000,
		anchoredAt: '2026-12-11T10:00:00.000Z',
		serverTime: '2026-12-11T10:00:05.000Z',
		shuffle: false,
		repeat: 'off',
		autoplayContinuation: true,
		queue: [
			{
				entryId: 'ent_1',
				trackId: 'trk-101',
				title: 'One',
				subtitle: 'Artist',
				durationMs: 200_000,
				source: 'album'
			}
		],
		currentIndex: 0,
		context: null,
		ended: false,
		blocked: false,
		audible: true,
		historySegmentId: null,
		...patch
	};
}

function device(patch: Partial<DeviceRow> = {}): DeviceRow {
	return {
		id: 'dev_a',
		name: 'Chrome on Mac',
		kind: 'computer',
		thisDevice: false,
		online: true,
		lastSeenAt: '2026-12-11T10:00:00.000Z',
		isActivePlayer: false,
		activeClientId: null,
		mode: 'controller',
		capabilities: { supportsVolume: true, readyForAudio: true, volumePercent: 50 },
		blocked: false,
		standalone: false,
		...patch
	};
}

test('applyDecision: revision monotonicity and epoch fencing', () => {
	assert.equal(applyDecision(3, 10, 3, 11), 'apply');
	assert.equal(applyDecision(3, 10, 3, 10), 'settle-only');
	assert.equal(applyDecision(3, 10, 3, 9), 'settle-only');
	assert.equal(applyDecision(3, 10, 4, 1), 'fenced-newer-epoch');
	assert.equal(applyDecision(4, 1, 3, 99), 'ignore');
	assert.equal(applyDecision(0, 0, 0, 0), 'settle-only');
});

test('CommandDeduper applies each commandId at most once, bounded', () => {
	const d = new CommandDeduper();
	assert.equal(d.tryApply('cmd_1'), true);
	assert.equal(d.tryApply('cmd_1'), false);
	assert.equal(d.tryApply(''), false);
	for (let i = 2; i < 600; i += 1) assert.equal(d.tryApply(`cmd_${i}`), true);
	// The oldest ids were evicted by the bound; recent ones still dedupe.
	assert.equal(d.tryApply('cmd_599'), false);
	d.clear();
	assert.equal(d.tryApply('cmd_599'), true);
});

test('projectedPositionMs advances only while playing, clamped to duration', () => {
	const pb = playback();
	// Anchored 10s in, serverTime 5s later, caller asks at serverTime+2s.
	assert.equal(projectedPositionMs(pb, Date.parse('2026-12-11T10:00:07.000Z'), 200_000), 17_000);
	const paused = playback({ playing: false });
	assert.equal(projectedPositionMs(paused, Date.parse('2026-12-11T10:10:00.000Z'), 200_000), 10_000);
	assert.equal(projectedPositionMs(pb, Date.parse('2026-12-11T10:10:00.000Z'), 200_000), 200_000);
});

test('transferPositionMs carries the projected position', () => {
	const pb = playback({ positionMs: 30_000, anchoredAt: '2026-12-11T10:00:00.000Z', serverTime: '2026-12-11T10:00:00.000Z' });
	assert.equal(transferPositionMs(pb, Date.parse('2026-12-11T10:00:01.500Z')), 31_500);
});

test('lastSeenLabel renders away lines', () => {
	assert.match(lastSeenLabel('2026-12-11T09:58:00.000Z', Date.parse('2026-12-11T10:00:00.000Z')), /^Away · last seen 2 min ago$/);
	assert.equal(lastSeenLabel(''), 'Away');
});

test('playingOnLabel covers playing/paused/blocked/away-epoch', () => {
	const active = device({ isActivePlayer: true });
	assert.equal(playingOnLabel(active, playback()), 'Playing on Chrome on Mac');
	assert.equal(playingOnLabel(active, playback({ playing: false })), 'Paused on Chrome on Mac');
	assert.equal(playingOnLabel(active, playback({ blocked: true })), 'Tap Play on Chrome on Mac');
	assert.equal(playingOnLabel(device({ thisDevice: true }), playback()), null);
	assert.equal(playingOnLabel(null, playback()), null);
	assert.equal(playingOnLabel(active, null), null);
});

test('controllability and remote volume capability', () => {
	assert.equal(isControllable(device()), true);
	assert.equal(isControllable(device({ online: false })), false);
	assert.equal(isControllable(device({ mode: 'party' })), false);
	assert.equal(supportsRemoteVolume(device()), true);
	assert.equal(supportsRemoteVolume(device({ capabilities: { supportsVolume: false, readyForAudio: true, volumePercent: null } })), false);
	assert.equal(supportsRemoteVolume(null), false);
});

test('compareDevices puts this device first, then the active player', () => {
	const rows = [
		device({ id: 'dev_b', name: 'B' }),
		device({ id: 'dev_a', name: 'A', isActivePlayer: true }),
		device({ id: 'dev_me', name: 'Z', thisDevice: true })
	];
	assert.deepEqual([...rows].sort(compareDevices).map((r) => r.id), ['dev_me', 'dev_a', 'dev_b']);
});

test('commandExpired uses the server expiry', () => {
	assert.equal(commandExpired('2026-12-11T09:59:00.000Z', Date.parse('2026-12-11T10:00:00.000Z')), true);
	assert.equal(commandExpired('2026-12-11T10:05:00.000Z', Date.parse('2026-12-11T10:00:00.000Z')), false);
	assert.equal(commandExpired('not-a-date'), false);
});

test('normalizeSnapshot tolerates snake_case and desktop kind aliases', () => {
	const snap = normalizeSnapshot({
		revision: 7,
		epoch: 2,
		serverTime: '2026-12-11T10:00:00.000Z',
		active_device_id: 'dev_a',
		devices: [
			{
				deviceId: 'dev_a',
				name: 'Chrome on Mac (2)',
				kind: 'desktop',
				this_device: false,
				online: true,
				last_seen_at: '2026-12-11T10:00:00.000Z',
				is_active: true,
				mode: 'player',
				capabilities: { supports_volume: true, volume_percent: 42 }
			}
		],
		playback: {
			entryId: 'ent_1',
			playing: true,
			positionMs: 1000,
			anchoredAt: '2026-12-11T09:59:00.000Z',
			serverTime: '2026-12-11T10:00:00.000Z',
			repeat_mode: 'all',
			queue: [{ entryId: 'ent_1', trackId: 'trk-101', title: 'One', subtitle: 'A', durationMs: 200000, source: 'album' }],
			current_index: 0
		}
	});
	assert.ok(snap);
	assert.equal(snap.revision, 7);
	assert.equal(snap.devices[0].kind, 'computer');
	assert.equal(snap.devices[0].capabilities.volumePercent, 42);
	assert.equal(snap.playback?.repeat, 'all');
	assert.equal(snap.playback?.currentIndex, 0);
});

test('normalizePlayback resolves current entry/index from the queue', () => {
	const pb = normalizePlayback({
		entryId: 'ent_2',
		playing: false,
		positionMs: 5,
		anchoredAt: '2026-12-11T10:00:00.000Z',
		serverTime: '2026-12-11T10:00:00.000Z',
		queue: [
			{ entryId: 'ent_1', trackId: 'trk-1', title: 'A', subtitle: '', durationMs: 1000, source: 'queue' },
			{ entryId: 'ent_2', trackId: 'trk-2', title: 'B', subtitle: '', durationMs: 2000, source: 'queue' }
		]
	});
	assert.ok(pb);
	assert.equal(pb.currentIndex, 1);
	assert.equal(pb.trackId, 'trk-2');
	assert.equal(pb.autoplayContinuation, true);
});

test('normalizeCommand/Outcome reject malformed frames', () => {
	assert.equal(normalizeCommand({ foo: 1 }), null);
	assert.equal(normalizeCommand(null), null);
	const cmd = normalizeCommand({
		commandId: 'cmd_1',
		kind: 'seek',
		targetDeviceId: 'dev_a',
		baseEpoch: 3,
		baseRevision: 9,
		expiresAt: '2026-12-11T10:00:10.000Z',
		payload: { positionMs: 123 }
	});
	assert.ok(cmd);
	assert.equal(cmd.kind, 'seek');
	assert.equal(cmd.payload.positionMs, 123);
	const out = normalizeOutcome({ commandId: 'cmd_1', status: 'weird' });
	assert.equal(out?.status, 'failed');
});

test('queueSignature joins entry and track identity in order', () => {
	const a = [
		{ entryId: 'ent_1', trackId: 'trk-1' },
		{ entryId: 'ent_2', trackId: 'trk-2' }
	];
	assert.equal(queueSignature(a), 'ent_1:trk-1|ent_2:trk-2');
	assert.equal(queueSignature([]), '');
	assert.notEqual(queueSignature([...a].reverse()), queueSignature(a));
});

function adoptionInput(patch: Partial<PlaybackAdoptionInput> = {}): PlaybackAdoptionInput {
	return {
		serverSignature: 'server',
		localSignature: 'local',
		syncedSignature: 'synced',
		localDirty: false,
		bootPending: false,
		bootLocalUpdatedAtMs: 0,
		bootServerAnchoredAtMs: 0,
		hasLocalQueue: true,
		...patch
	};
}

test('playbackAdoptionDecision: boot keeps a fresher restored queue', () => {
	assert.equal(
		playbackAdoptionDecision(
			adoptionInput({ bootPending: true, bootLocalUpdatedAtMs: 2000, bootServerAnchoredAtMs: 1000 })
		),
		'keep-local'
	);
	// A restore that has not applied yet defers instead of adopting empty.
	assert.equal(
		playbackAdoptionDecision(
			adoptionInput({ bootPending: true, hasLocalQueue: false, bootLocalUpdatedAtMs: 2000, bootServerAnchoredAtMs: 1000 })
		),
		'defer-local'
	);
	// Server newer at boot: adopt (falls through to the in-session rules).
	assert.equal(
		playbackAdoptionDecision(
			adoptionInput({ bootPending: true, bootLocalUpdatedAtMs: 1000, bootServerAnchoredAtMs: 2000 })
		),
		'adopt-server'
	);
});

test('playbackAdoptionDecision: dirty, converged, stale-echo, and remote-change cases', () => {
	// Unreported local change: wait for the report.
	assert.equal(playbackAdoptionDecision(adoptionInput({ localDirty: true })), 'defer-local');
	// Identical queues converge (flags/context adoption).
	assert.equal(
		playbackAdoptionDecision(adoptionInput({ localSignature: 'server' })),
		'adopt-server'
	);
	// Server unchanged since sync, local diverged: the snapshot is a stale
	// echo and must not regress the local queue.
	assert.equal(
		playbackAdoptionDecision(adoptionInput({ serverSignature: 'synced' })),
		'keep-local'
	);
	// Server moved since sync (remote edit): adopt even over a diverged local.
	assert.equal(playbackAdoptionDecision(adoptionInput()), 'adopt-server');
	// No baseline yet (pre-first-sync): adopt.
	assert.equal(
		playbackAdoptionDecision(adoptionInput({ syncedSignature: '' })),
		'adopt-server'
	);
});

test('a playing record without a usable serverTime never projects NaN', () => {
	// This is the shape the Go service used to send: no serverTime inside the
	// playback record. It rendered as 0:00 with the scrubber thumb mid-bar.
	for (const serverTime of ['', 'not a date']) {
		const pb = playback({ playing: true, positionMs: 42_000, serverTime });
		const pos = projectedPositionMs(pb, Date.now(), 230_000);
		assert.ok(Number.isFinite(pos), `serverTime ${JSON.stringify(serverTime)} gave ${pos}`);
		assert.equal(pos, 42_000);
	}
	const at = '2026-12-11T10:00:00.000Z';
	const bad = playback({ playing: true, positionMs: Number.NaN, anchoredAt: at, serverTime: at });
	assert.equal(projectedPositionMs(bad, Date.parse(at), 230_000), 0);
});

test('the projection follows the server clock, not the local one', () => {
	// Anchored at T, record built 4s later, 6s of local time since receipt:
	// 30s + 4s (anchor age) + 6s (local advance) = 40s, regardless of any
	// skew between this device's clock and the server's.
	const pb = playback({
		playing: true,
		positionMs: 30_000,
		anchoredAt: '2026-12-11T10:00:00.000Z',
		serverTime: '2026-12-11T10:00:04.000Z'
	});
	const serverNow = Date.parse('2026-12-11T10:00:04.000Z') + 6_000;
	assert.equal(projectedPositionMs(pb, serverNow, 230_000), 40_000);
	// Paused: nothing advances.
	assert.equal(projectedPositionMs({ ...pb, playing: false }, serverNow, 230_000), 30_000);
});

test('the snapshot clock stands in for a playback record with no serverTime', () => {
	const snap = normalizeSnapshot({
		revision: 3,
		epoch: 1,
		serverTime: '2026-12-11T10:00:09.000Z',
		activeDeviceId: 'dev_a',
		devices: [],
		playback: {
			entryId: 'ent_1',
			playing: true,
			positionMs: 5000,
			anchoredAt: '2026-12-11T10:00:00.000Z',
			queue: [{ entryId: 'ent_1', trackId: 'trk-101', title: 'T', durationMs: 200_000 }],
			currentIndex: 0
		}
	});
	assert.ok(snap?.playback);
	assert.equal(snap!.playback!.serverTime, '2026-12-11T10:00:09.000Z');
	// 5s at anchor + 9s anchor age, nothing locally yet.
	assert.equal(
		projectedPositionMs(snap!.playback!, Date.parse('2026-12-11T10:00:09.000Z'), 200_000),
		14_000
	);
});

test('this device active player: local state overrides a lagging server record', () => {
	const me = device({ thisDevice: true, isActivePlayer: true, mode: 'player' });
	const serverPaused = playback({ playing: false });
	const serverPlaying = playback({ playing: true });
	// Server still says paused, the local player is audibly playing.
	assert.equal(deviceStateTag(me, serverPaused, { playing: true, blocked: false }), 'Playing');
	assert.equal(
		deviceSubline(me, { playback: serverPaused, isControllerForActive: false, localState: { playing: true, blocked: false } }),
		'Playing'
	);
	// Server still says playing, locally paused.
	assert.equal(deviceStateTag(me, serverPlaying, { playing: false, blocked: false }), 'Paused');
	// Locally blocked wins over both.
	assert.equal(deviceStateTag(me, serverPlaying, { playing: false, blocked: true }), 'Tap to play here');
	// deviceBlocked on the row itself also blocks without local state.
	assert.equal(deviceStateTag(device({ thisDevice: true, isActivePlayer: true, blocked: true }), serverPlaying, null), 'Tap to play here');
});

test('other devices and controllers keep showing the server truth', () => {
	const other = device({ thisDevice: false, isActivePlayer: true, mode: 'player' });
	assert.equal(deviceStateTag(other, playback({ playing: false }), { playing: true, blocked: false }), 'Paused');
	assert.equal(deviceStateTag(other, playback({ playing: true }), null), 'Playing');
	assert.equal(deviceStateTag(device({ thisDevice: true, isActivePlayer: false }), playback(), { playing: true, blocked: false }), '');
	assert.equal(deviceStateTag(device({ online: false }), playback(), null), 'Away');
	assert.equal(deviceStateTag(device({ mode: 'party', online: true }), playback(), null), 'In a party');
});

test('isRetryableStateFailure: transport/5xx/timeout only, never contract errors', () => {
	assert.equal(isRetryableStateFailure({ status: 0, code: 'network' }), true);
	assert.equal(isRetryableStateFailure({ status: 503, code: 'server_starting' }), true);
	assert.equal(isRetryableStateFailure({ status: 500 }), true);
	assert.equal(isRetryableStateFailure({ status: 408 }), true);
	assert.equal(isRetryableStateFailure({ status: 409, code: 'stale_epoch' }), false);
	assert.equal(isRetryableStateFailure({ status: 400, code: 'invalid_request' }), false);
	assert.equal(isRetryableStateFailure({ status: 403, code: 'forbidden' }), false);
	assert.equal(isRetryableStateFailure({ status: 404, code: 'not_found' }), false);
	assert.equal(isRetryableStateFailure(null), false);
	assert.deepEqual([...STATE_REPORT_RETRY_DELAYS_MS], [500, 1_500, 4_000, 10_000]);
	assert.equal(stateRetryDelayMs(0), 500);
	assert.equal(stateRetryDelayMs(3), 10_000);
	assert.equal(stateRetryDelayMs(99), 10_000);
});

test('deviceReconcileDecision heals a persistent split and never fights a server change', () => {
	const base = {
		localPlaying: true,
		localEntryId: 'ent_1',
		localQueueSignature: 'ent_1:trk-101',
		serverPlaying: false,
		serverEntryId: 'ent_1',
		serverQueueSignature: 'ent_1:trk-101',
		serverRevisionUnchanged: true,
		serverRevisionAgeMs: 5_000,
		consecutiveMismatches: 2,
		localDirty: false,
		applyingRemote: false,
		reportHold: false,
		isPlayer: true
	};
	assert.equal(deviceStateMismatch(base), true);
	assert.equal(deviceReconcileDecision(base), 'send-full-report');
	// Reverse split (paused here, playing there) heals the same way.
	assert.equal(
		deviceReconcileDecision({ ...base, localPlaying: false, serverPlaying: true }),
		'send-full-report'
	);
	// Queue/entry splits count too.
	assert.equal(
		deviceReconcileDecision({ ...base, serverPlaying: true, localQueueSignature: 'ent_2:trk-102' }),
		'send-full-report'
	);
	// Not persistent yet: one sighting, or a revision that just moved.
	assert.equal(deviceReconcileDecision({ ...base, consecutiveMismatches: 1 }), 'none');
	assert.equal(deviceReconcileDecision({ ...base, serverRevisionAgeMs: 2_999 }), 'none');
	assert.equal(deviceReconcileDecision({ ...base, serverRevisionUnchanged: false }), 'none');
	// A local change pending, a remote command applying, or a hold owns the
	// next report — reconciliation must not fight it.
	assert.equal(deviceReconcileDecision({ ...base, localDirty: true }), 'none');
	assert.equal(deviceReconcileDecision({ ...base, applyingRemote: true }), 'none');
	assert.equal(deviceReconcileDecision({ ...base, reportHold: true }), 'none');
	assert.equal(deviceReconcileDecision({ ...base, isPlayer: false }), 'none');
	// In agreement: nothing to heal (position drift alone is not a mismatch).
	assert.equal(
		deviceReconcileDecision({ ...base, serverPlaying: true }),
		'none'
	);
});

test('lead EMA and compensated load position are bounded', () => {
	assert.equal(updatedLeadMs(null, 1_000), 1_000);
	assert.equal(updatedLeadMs(1_000, 1_000), 1_000);
	const moved = updatedLeadMs(1_000, 3_000);
	assert.ok(moved !== null && moved > 1_000 && moved < 3_000, `ema ${moved}`);
	assert.equal(updatedLeadMs(500, Number.NaN), 500);
	assert.equal(updatedLeadMs(null, -1), null);
	// A huge sample is capped at the 8 s lead bound.
	assert.ok((updatedLeadMs(null, 60_000) ?? 0) <= 8_000);
	assert.equal(leadCompensatedPositionMs(10_000, 2_000, 200_000), 12_000);
	assert.equal(leadCompensatedPositionMs(199_000, 8_000, 200_000), 200_000);
	assert.equal(leadCompensatedPositionMs(10_000, null, 200_000), 10_000);
	assert.equal(leadCompensatedPositionMs(Number.NaN, 1_000, null), 1_000);
	// Receipt projection: server age + local age while playing, frozen paused.
	const pb = playback({
		positionMs: 30_000,
		anchoredAt: '2026-12-11T10:00:00.000Z',
		serverTime: '2026-12-11T10:00:02.000Z'
	});
	assert.equal(projectedAtReceiptMs(pb, 5_000, 5_000, 200_000), 32_000);
	assert.equal(projectedAtReceiptMs(pb, 5_000, 6_500, 200_000), 33_500);
	assert.equal(projectedAtReceiptMs({ ...pb, playing: false }, 5_000, 9_000, 200_000), 30_000);

});

test('snapshotIdentityLost detects a lost client record, nothing else', () => {
	const known = { deviceId: 'dev_1', clientId: 'cli_1' };
	// Full snapshot, no "you", we hold an identity: the server lost us.
	assert.equal(
		snapshotIdentityLost({ devicesProvided: true, youDeviceId: null }, known),
		true
	);
	// "you" present: identity intact.
	assert.equal(
		snapshotIdentityLost({ devicesProvided: true, youDeviceId: 'dev_1' }, known),
		false
	);
	// Before first registration we hold nothing to lose (boot bare fetch).
	assert.equal(
		snapshotIdentityLost(
			{ devicesProvided: true, youDeviceId: null },
			{ deviceId: null, clientId: null }
		),
		false
	);
	assert.equal(
		snapshotIdentityLost(
			{ devicesProvided: true, youDeviceId: null },
			{ deviceId: 'dev_1', clientId: null }
		),
		false
	);
	// Partial claim/state snapshots carry no device list: never a signal.
	assert.equal(
		snapshotIdentityLost({ devicesProvided: false, youDeviceId: null }, known),
		false
	);
});

test('registerRetryDelayMs walks the bounded backoff and caps', () => {
	assert.equal(registerRetryDelayMs(0), REGISTER_RETRY_DELAYS_MS[0]);
	assert.equal(registerRetryDelayMs(1), REGISTER_RETRY_DELAYS_MS[1]);
	assert.equal(
		registerRetryDelayMs(99),
		REGISTER_RETRY_DELAYS_MS[REGISTER_RETRY_DELAYS_MS.length - 1]
	);
	assert.equal(registerRetryDelayMs(-3), REGISTER_RETRY_DELAYS_MS[0]);
});

test('selfDeviceRow degrades to this device and never disappears', () => {
	const row = selfDeviceRow({
		name: 'Brave on Windows',
		kind: 'computer',
		standalone: false,
		deviceId: 'dev_elf',
		online: true
	});
	assert.equal(row.id, 'dev_elf');
	assert.equal(row.thisDevice, true);
	assert.equal(row.name, 'Brave on Windows');
	const anonymous = selfDeviceRow({
		name: '',
		kind: 'unknown',
		standalone: false,
		deviceId: null,
		online: false
	});
	assert.equal(anonymous.name, 'This device');
	assert.equal(anonymous.thisDevice, true);
	assert.equal(deviceSubline(anonymous, { playback: null, isControllerForActive: false }), 'Away');
	assert.equal(
		deviceSubline(row, { playback: null, isControllerForActive: false }),
		'This device'
	);
});
