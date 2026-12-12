// Devices ("Play on") contract (docs/API.md, "Devices (Play on)"). Mirrors
// the Go behaviours: naming/ordinals, claim/fencing, command acks and
// replay, server queue edits, transfer proof-before-fence, volume
// capability, party refusal, presence TTL and cross-account isolation.
// Imported by contract.mjs; also runnable standalone:
//   node fixtures/app/test/devices-contract.mjs
import assert from 'node:assert/strict';
import { loadSeed } from '../seed.mjs';
import { createFixtureServer } from '../server.mjs';

class Browser {
	cookies = new Map();
	csrf = null;
	constructor(base) {
		this.base = base;
	}
	async request(method, path, { body, csrf = true, cookie = true } = {}) {
		const headers = new Headers();
		if (body !== undefined) headers.set('Content-Type', 'application/json');
		if (method !== 'GET' && method !== 'HEAD') headers.set('Origin', this.base);
		if (csrf && this.csrf) headers.set('X-CSRF-Token', this.csrf);
		if (cookie && this.cookies.size > 0) {
			headers.set('Cookie', [...this.cookies.entries()].map(([n, v]) => `${n}=${v}`).join('; '));
		}
		const response = await fetch(`${this.base}${path}`, {
			method, headers, redirect: 'manual',
			body: body === undefined ? undefined : JSON.stringify(body)
		});
		for (const raw of response.headers.getSetCookie?.() ?? []) {
			const [pair] = raw.split(';');
			const i = pair.indexOf('=');
			const name = pair.slice(0, i).trim();
			const value = pair.slice(i + 1).trim();
			if (/Max-Age=0/i.test(raw)) this.cookies.delete(name);
			else this.cookies.set(name, value);
		}
		const text = await response.text();
		let json = null;
		try { json = text ? JSON.parse(text) : null; } catch { json = null; }
		return { status: response.status, headers: response.headers, json, text };
	}
	async login(user) {
		const r = await this.request('POST', '/api/v1/auth/password', {
			body: { username: user.username, password: user.password, deviceId: 'devices-contract-device' },
			csrf: false
		});
		assert.equal(r.status, 200, `login ${user.id}`);
		const state = await this.request('GET', '/api/v1/auth/state');
		this.csrf = state.json.csrfToken;
		this.user = state.json.user;
		return state.json;
	}
	register(browserKey, clientId, name, kind, capabilities) {
		return this.request('POST', '/api/v1/devices/register', {
			body: {
				browserKey, clientId, name, kind, standalone: false,
				...(capabilities ? { capabilities } : {})
			}
		});
	}
	async registerOk(...args) {
		const r = await this.register(...args);
		assert.equal(r.status, 200, `register: ${r.text}`);
		return r.json;
	}
	heartbeat(body) {
		return this.request('POST', '/api/v1/devices/me/heartbeat', { body });
	}
	snapshot() {
		return this.request('GET', '/api/v1/devices');
	}
	claim(body) {
		return this.request('POST', '/api/v1/devices/me/claim', { body });
	}
	state(body) {
		return this.request('POST', '/api/v1/devices/me/state', { body });
	}
	commandResult(body) {
		return this.request('POST', '/api/v1/devices/me/command-result', { body });
	}
	dispatch(body) {
		return this.request('POST', '/api/v1/devices/commands', { body });
	}
	transfer(body) {
		return this.request('POST', '/api/v1/devices/transfer', { body });
	}
	poll(commandId) {
		return this.request('GET', `/api/v1/devices/commands/${commandId}`);
	}
}

async function withDevices(fn) {
	const model = loadSeed();
	let fakeNow = Date.now();
	const app = createFixtureServer(model, { devicesNow: () => fakeNow });
	const address = await app.listen(0, '127.0.0.1');
	const base = `http://127.0.0.1:${address.port}`;
	const env = {
		model, base,
		advance: (ms) => { fakeNow += ms; },
		browser: () => new Browser(base),
	};
	try {
		await fn(env);
	} finally {
		await app.close();
	}
}

function entries(...pairs) {
	const out = [];
	for (let i = 0; i + 1 < pairs.length; i += 2) out.push({ entryId: pairs[i], trackId: pairs[i + 1] });
	return out;
}

await withDevices(async ({ model, browser }) => {
	const [userA, userB] = model.users;
	// --- Naming: derived names + ordinals, no rename route, validation ---
	const a1 = browser(); await a1.login(userA);
	const a2 = browser(); await a2.login(userA);
	const a3 = browser(); await a3.login(userA);
	const r1 = await a1.registerOk('browser-fx-1', 'cli_f1', 'This iPhone', 'phone');
	assert.equal(r1.name, 'This iPhone');
	assert.equal('nameCustom' in r1, false, 'register response carries no nameCustom');
	const r2 = await a2.registerOk('browser-fx-2', 'cli_f2', 'This iPhone', 'phone');
	assert.equal(r2.name, 'This iPhone (2)');
	const r3 = await a3.registerOk('browser-fx-3', 'cli_f3', 'This iPhone', 'phone');
	assert.equal(r3.name, 'This iPhone (3)');
	// There is no rename route: PUT is refused and the derived name stands.
	const renamed = await a1.request('PUT', `/api/v1/devices/${r1.deviceId}`, { body: { name: 'Kitchen iPhone' } });
	assert.equal(renamed.status, 405);
	// Label drift updates the same row in place (no duplicate).
	const r1b = await a1.registerOk('browser-fx-1', 'cli_f1', 'Music on iPhone', 'phone');
	assert.equal(r1b.deviceId, r1.deviceId, 'label drift keeps the same device row');
	assert.equal(r1b.name, 'Music on iPhone', 'derived name follows the latest label');
	const r2b = await a2.registerOk('browser-fx-2', 'cli_f2', 'Music on iPhone', 'phone');
	assert.equal(r2b.name, 'Music on iPhone (2)');
	// A device can never forget itself: a2's own session holds r2's client,
	// so a2 is refused; a1's session may forget it (mirrors the backend).
	assert.equal((await a2.request('DELETE', `/api/v1/devices/${r2.deviceId}`, { body: {} })).status, 403);
	// Removal then re-registration reuses the lowest unused ordinal.
	assert.equal((await a1.request('DELETE', `/api/v1/devices/${r2.deviceId}`, { body: {} })).status, 204);
	const r4 = await a3.registerOk('browser-fx-4', 'cli_f4', 'Music on iPhone', 'phone');
	assert.equal(r4.name, 'Music on iPhone (2)');
	// Renaming another device is equally refused (no rename route at all).
	const renamedOther = await a1.request('PUT', `/api/v1/devices/${r3.deviceId}`, { body: { name: 'Hall iPhone' } });
	assert.equal(renamedOther.status, 405);
	// Validation.
	let bad = await a1.register('browser-fx-x', 'cli_fx', 'This iPhone', 'smarttv');
	assert.equal(bad.status, 400);
	assert.equal(bad.json.error.field, 'kind');
	bad = await a1.register('browser-fx-y', 'cli_fy', 'x'.repeat(41), 'phone');
	assert.equal(bad.status, 400);
	assert.equal(bad.json.error.code, 'invalid_name');
	const uaLike = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15';
	bad = await a1.register('browser-fx-z', 'cli_fz', uaLike, 'phone');
	assert.equal(bad.status, 400);
	assert.equal(bad.json.error.code, 'invalid_name');
	// Cross-account isolation of names and snapshots.
	const b1 = browser(); await b1.login(userB);
	const rb = await b1.registerOk('browser-fx-9', 'cli_fb', 'Kitchen iPhone', 'phone');
	assert.equal(rb.name, 'Kitchen iPhone');
	const snapB = (await b1.snapshot()).json;
	assert.equal(snapB.devices.length, 1);
	assert.equal(snapB.playback, null);
	assert.equal((await b1.request('PUT', `/api/v1/devices/${r1.deviceId}`, { body: { name: 'Nope' } })).status, 405);
});

await withDevices(async ({ model, browser, advance }) => {
	const [userA, userB] = model.users;
	const a = browser(); await a.login(userA);
	const b = browser(); await b.login(userA);
	const c = browser(); await c.login(userA);
	const ra = await a.registerOk('browser-fx-a', 'cli_fa', 'Laptop', 'computer');
	const rb = await b.registerOk('browser-fx-b', 'cli_fb2', 'Phone', 'phone');
	const rc = await c.registerOk('browser-fx-c', 'cli_fc', 'Tablet', 'tablet');

	// Opening never takes over.
	let snap = (await a.snapshot()).json;
	assert.equal(snap.epoch, 0);
	assert.equal(snap.playback, null);

	// Claim with a queue replaces and starts audible playback.
	let r = await a.claim({
		clientId: ra.clientId, mode: 'replace', playing: true, positionMs: 1000,
		queue: entries('ent_a1', 'trk-101', 'ent_a2', 'trk-102'), currentEntryId: 'ent_a1'
	});
	assert.equal(r.status, 200, r.text);
	snap = (await a.snapshot()).json;
	assert.equal(snap.epoch, 1);
	assert.equal(snap.activeDeviceId, ra.deviceId);
	assert.equal(snap.playback.entryId, 'ent_a1');
	assert.ok(snap.playback.historySegmentId, 'segment minted');
	const segment = snap.playback.historySegmentId;
	// The record is the raw anchor plus serverTime (a missing serverTime made
	// controllers project NaN and show 0:00 while a track played).
	assert.equal(snap.playback.positionMs, 1000, 'positionMs is measured at anchoredAt, not advanced');
	assert.ok(Number.isFinite(Date.parse(snap.playback.anchoredAt)), 'anchoredAt');
	assert.ok(Number.isFinite(Date.parse(snap.playback.serverTime)), 'playback.serverTime');
	assert.ok(Date.parse(snap.playback.serverTime) >= Date.parse(snap.playback.anchoredAt));

	// Remote pause acked by a state report; replay is idempotent.
	r = await b.dispatch({
		commandId: 'cmd_fx_pause', kind: 'pause', targetDeviceId: ra.deviceId,
		baseEpoch: snap.epoch, baseRevision: snap.revision, payload: {}
	});
	assert.equal(r.status, 202, r.text);
	r = await a.state({ clientId: ra.clientId, epoch: snap.epoch, appliedCommandId: 'cmd_fx_pause', playing: false, positionMs: 1500 });
	assert.equal(r.status, 200, r.text);
	assert.equal((await b.poll('cmd_fx_pause')).json.status, 'applied');
	const revBefore = (await b.snapshot()).json.revision;
	r = await b.dispatch({
		commandId: 'cmd_fx_pause', kind: 'pause', targetDeviceId: ra.deviceId,
		baseEpoch: snap.epoch, baseRevision: snap.revision, payload: {}
	});
	assert.equal(r.status, 200);
	assert.equal(r.json.replayed, true);
	assert.equal(r.json.status, 'applied');
	assert.equal((await b.snapshot()).json.revision, revBefore);
	// Resume.
	await a.state({ clientId: ra.clientId, epoch: snap.epoch, appliedCommandId: null, playing: true, positionMs: 1500 });

	// Ack timeout via injected clock.
	snap = (await b.snapshot()).json;
	r = await b.dispatch({
		commandId: 'cmd_fx_seek', kind: 'seek', targetDeviceId: ra.deviceId,
		baseEpoch: snap.epoch, baseRevision: snap.revision, payload: { positionMs: 5000 }
	});
	assert.equal(r.status, 202);
	advance(6 * 1000);
	assert.equal((await b.poll('cmd_fx_seek')).json.status, 'expired');
	r = await a.commandResult({ clientId: ra.clientId, commandId: 'cmd_fx_seek', status: 'applied', epoch: snap.epoch });
	assert.equal(r.status, 200);
	assert.equal(r.json.status, 'expired', 'late ack settles nothing');

	// Server queue edits: strict revision, server-applied, player ack by revision.
	snap = (await b.snapshot()).json;
	r = await b.dispatch({
		commandId: 'cmd_fx_add', kind: 'queue_add', baseEpoch: snap.epoch, baseRevision: snap.revision,
		payload: { trackId: 'trk-103', at: 'next' }
	});
	assert.equal(r.status, 202, r.text);
	snap = (await b.snapshot()).json;
	assert.equal(snap.playback.queue.length, 3);
	assert.equal(snap.playback.queue[2].entryId, 'ent_a2');
	const added = snap.playback.queue[1].entryId;
	r = await b.dispatch({
		commandId: 'cmd_fx_add2', kind: 'queue_remove', baseEpoch: snap.epoch, baseRevision: snap.revision - 1,
		payload: { entryId: added }
	});
	assert.equal(r.status, 409);
	assert.equal(r.json.error.code, 'conflict');
	r = await a.state({ clientId: ra.clientId, epoch: snap.epoch, revisionApplied: snap.revision, playing: true, entryId: 'ent_a1' });
	assert.equal(r.status, 200, r.text);
	assert.equal((await b.poll('cmd_fx_add')).json.status, 'applied');

	// Transfer: failed target leaves the old player untouched.
	snap = (await b.snapshot()).json;
	r = await b.transfer({ commandId: 'cmd_fx_tr1', targetDeviceId: rb.deviceId, baseEpoch: snap.epoch, baseRevision: snap.revision });
	assert.equal(r.status, 202, r.text);
	assert.equal(r.json.pendingEpoch, snap.epoch + 1);
	r = await b.commandResult({ clientId: rb.clientId, commandId: 'cmd_fx_tr1', status: 'failed', epoch: snap.epoch + 1, reason: 'unsupported_media' });
	assert.equal(r.status, 200, r.text);
	assert.equal((await a.poll('cmd_fx_tr1')).json.status, 'failed');
	snap = (await a.snapshot()).json;
	assert.equal(snap.activeDeviceId, ra.deviceId);
	assert.equal(snap.pendingTransfer, null);

	// Transfer: proof commits, segment kept, old player fenced.
	r = await b.transfer({ commandId: 'cmd_fx_tr2', targetDeviceId: rc.deviceId, baseEpoch: snap.epoch, baseRevision: snap.revision });
	assert.equal(r.status, 202, r.text);
	r = await c.state({
		clientId: rc.clientId, epoch: snap.epoch + 1, appliedCommandId: 'cmd_fx_tr2',
		audible: true, playing: true, positionMs: 3000, origin: 'remote'
	});
	assert.equal(r.status, 200, r.text);
	snap = (await a.snapshot()).json;
	assert.equal(snap.activeDeviceId, rc.deviceId);
	assert.equal(snap.playback.historySegmentId, segment, 'segment survives transfer');
	// Fenced old player's report is stale.
	r = await a.state({ clientId: ra.clientId, epoch: 1, playing: false });
	assert.equal(r.status, 409);
	assert.equal(r.json.error.code, 'stale_epoch');
	const hb = await a.heartbeat({ clientId: ra.clientId, epoch: 1 });
	assert.equal(hb.json.fenced, true);

	// Blocked transfer stays pending; cancel leaves the player untouched.
	snap = (await c.snapshot()).json;
	r = await c.transfer({ commandId: 'cmd_fx_tr3', targetDeviceId: rb.deviceId, baseEpoch: snap.epoch, baseRevision: snap.revision });
	assert.equal(r.status, 202, r.text);
	r = await b.state({ clientId: rb.clientId, epoch: snap.epoch + 1, appliedCommandId: 'cmd_fx_tr3', blocked: true, playing: false });
	assert.equal(r.status, 200, r.text);
	snap = (await c.snapshot()).json;
	assert.equal(snap.pendingTransfer.blocked, true);
	assert.equal(snap.activeDeviceId, rc.deviceId);
	r = await b.request('POST', '/api/v1/devices/commands/cmd_fx_tr3/cancel', { body: {} });
	assert.equal(r.status, 200, r.text);
	assert.equal(r.json.status, 'cancelled');
	assert.equal(r.json.reason, 'cancelled');
	assert.ok(r.json.settledAt, 'cancel response carries settledAt');
	snap = (await c.snapshot()).json;
	assert.equal(snap.activeDeviceId, rc.deviceId);
	assert.equal(snap.pendingTransfer, null);

	// A claim while a transfer is pending aborts it (the pending epoch is
	// dead); the claimer becomes the player and the target never commits.
	snap = (await c.snapshot()).json;
	r = await c.transfer({ commandId: 'cmd_fx_tr4', targetDeviceId: rb.deviceId, baseEpoch: snap.epoch, baseRevision: snap.revision });
	assert.equal(r.status, 202, r.text);
	r = await a.claim({ clientId: ra.clientId, mode: 'adopt', playing: false });
	assert.equal(r.status, 200, r.text);
	const aborted = (await b.poll('cmd_fx_tr4')).json;
	assert.equal(aborted.status, 'failed');
	assert.equal(aborted.reason, 'stale_epoch');
	snap = (await a.snapshot()).json;
	assert.equal(snap.pendingTransfer, null);
	assert.equal(snap.activeDeviceId, ra.deviceId);

	// Volume capability: unsupported is a 422 once known; supported acks back.
	const a2 = browser(); await a2.login(userA);
	const ra2 = await a2.registerOk('browser-fx-a2', 'cli_fa2', 'Phone', 'phone', { supportsVolume: false });
	snap = (await c.snapshot()).json;
	r = await c.claim({ clientId: rc.clientId, mode: 'adopt', playing: false });
	assert.equal(r.status, 200, r.text);
	snap = (await b.snapshot()).json;
	// Transfer playback to the volume-less phone via claim-adopt by it.
	r = await a2.claim({ clientId: ra2.clientId, mode: 'adopt', playing: true });
	assert.equal(r.status, 200, r.text);
	snap = (await b.snapshot()).json;
	r = await b.dispatch({
		commandId: 'cmd_fx_vol', kind: 'set_volume', targetDeviceId: ra2.deviceId,
		baseEpoch: snap.epoch, baseRevision: snap.revision, payload: { value: 40 }
	});
	assert.equal(r.status, 422, r.text);
	assert.equal(r.json.error.code, 'unsupported_on_device');
	assert.equal((await b.poll('cmd_fx_vol')).json.status, 'unsupported');

	// Party-mode device refuses transfers and claims.
	const p = browser(); await p.login(userA);
	const rp = await p.registerOk('browser-fx-p', 'cli_fp', 'Laptop', 'computer');
	await p.heartbeat({ clientId: rp.clientId, mode: 'party' });
	snap = (await b.snapshot()).json;
	r = await b.transfer({ commandId: 'cmd_fx_trp', targetDeviceId: rp.deviceId, baseEpoch: snap.epoch, baseRevision: snap.revision });
	assert.equal(r.status, 409);
	assert.equal(r.json.error.code, 'device_in_party');
	r = await p.claim({ clientId: rp.clientId, mode: 'adopt', playing: true });
	assert.equal(r.status, 409);
	assert.equal(r.json.error.code, 'device_in_party');

	// Auth: anon 401, no CSRF 403, cross-account command 404.
	const anon = browser();
	assert.equal((await anon.snapshot()).status, 401);
	assert.equal((await a.request('POST', '/api/v1/devices/register', { body: { browserKey: 'browser-fx-nope' }, csrf: false })).status, 403);
	const bb = browser(); await bb.login(userB);
	r = await bb.dispatch({
		commandId: 'cmd_fx_x', kind: 'pause', targetDeviceId: ra.deviceId,
		baseEpoch: 1, baseRevision: 1, payload: {}
	});
	assert.equal(r.status, 404);
	// Hidden track (usr-b cannot see trk-121) cannot be queued or claimed.
	const rbb = await bb.registerOk('browser-fx-bb', 'cli_fbb', 'Phone', 'phone');
	r = await bb.claim({
		clientId: rbb.clientId, mode: 'replace', playing: false,
		queue: entries('ent_bb1', 'trk-109'), currentEntryId: 'ent_bb1'
	});
	assert.equal(r.status, 200, r.text);
	const snapBB = (await bb.snapshot()).json;
	r = await bb.dispatch({
		commandId: 'cmd_fx_hidden', kind: 'queue_add', baseEpoch: snapBB.epoch, baseRevision: snapBB.revision,
		payload: { trackId: 'trk-121', at: 'end' }
	});
	assert.equal(r.status, 404);
	// Malformed track id is a 400 on the queue; a well-formed unknown id is 404.
	r = await bb.claim({
		clientId: rbb.clientId, mode: 'replace', playing: false,
		queue: entries('ent_bb2', '!!bad'), currentEntryId: 'ent_bb2'
	});
	assert.equal(r.status, 400, r.text);
	assert.equal(r.json.error.code, 'invalid_request');
	assert.equal(r.json.error.field, 'queue');
	r = await bb.claim({
		clientId: rbb.clientId, mode: 'replace', playing: false,
		queue: entries('ent_bb3', 'trk-999'), currentEntryId: 'ent_bb3'
	});
	assert.equal(r.status, 404, r.text);
	assert.equal(r.json.error.field, 'trackId');

	// History: one segment, deduped by eventId across the transfer.
	const hist = await a.request('POST', '/api/v1/history/events', {
		body: {
			events: [{
				eventId: 'fx_hist_start', trackId: 'trk-101', event: 'start', positionMs: 10,
				source: 'queue', historySegmentId: segment
			}]
		}
	});
	assert.equal(hist.status, 204, hist.text);
	const hist2 = await a.request('POST', '/api/v1/history/events', {
		body: {
			events: [{
				eventId: 'fx_hist_start', trackId: 'trk-101', event: 'start', positionMs: 10,
				source: 'queue', historySegmentId: segment
			}]
		}
	});
	assert.equal(hist2.status, 204);
});

await withDevices(async ({ model, browser, advance }) => {
	const [userA] = model.users;
	const a = browser(); await a.login(userA);
	const ra = await a.registerOk('browser-fx-pres', 'cli_pres', 'Laptop', 'computer');
	const claim = await a.claim({
		clientId: ra.clientId, mode: 'replace', playing: true,
		queue: entries('ent_p1', 'trk-101'), currentEntryId: 'ent_p1'
	});
	assert.equal(claim.status, 200, claim.text);
	let snap = (await a.snapshot()).json;
	assert.equal(snap.devices[0].online, true);
	advance(46 * 1000);
	snap = (await a.snapshot()).json;
	assert.equal(snap.devices.length, 1);
	assert.equal(snap.devices[0].online, false);
	assert.equal(snap.devices[0].away, true);
	assert.equal(snap.playback.playing, true, 'away never rewrites playing');
	advance(8 * 24 * 60 * 60 * 1000);
	snap = (await a.snapshot()).json;
	assert.equal(snap.devices.length, 0, '7-day retention sweep');
});

// Account events: a like, playlist, profile, appearance or library change on
// one device reaches the account's other open device streams, and never
// another account's.
await withDevices(async ({ model, browser }) => {
	const [userA, userB] = model.users;
	const a = browser(); await a.login(userA);
	const b = browser(); await b.login(userA);
	const other = browser(); await other.login(userB);
	await a.registerOk('browser-fx-acct-a', 'cli_acct_a', 'Laptop', 'computer');
	const rb = await b.registerOk('browser-fx-acct-b', 'cli_acct_b', 'Phone', 'phone');
	const ro = await other.registerOk('browser-fx-acct-o', 'cli_acct_o', 'Other', 'computer');

	async function openStream(who, clientId) {
		const cookie = [...who.cookies.entries()].map(([n, v]) => `${n}=${v}`).join('; ');
		const controller = new AbortController();
		const response = await fetch(`${who.base}/api/v1/devices/me/events?clientId=${clientId}`, {
			headers: { Cookie: cookie, Accept: 'text/event-stream' }, signal: controller.signal
		});
		assert.equal(response.status, 200);
		const reader = response.body.getReader();
		const decoder = new TextDecoder();
		let buffer = '';
		const frames = [];
		(async () => {
			try {
				for (;;) {
					const { value, done } = await reader.read();
					if (done) return;
					buffer += decoder.decode(value, { stream: true });
					let i;
					while ((i = buffer.indexOf('\n\n')) >= 0) {
						const raw = buffer.slice(0, i); buffer = buffer.slice(i + 2);
						const ev = /^event: (.*)$/m.exec(raw)?.[1];
						const data = /^data: (.*)$/m.exec(raw)?.[1];
						if (ev) frames.push({ event: ev, data: data ? JSON.parse(data) : null });
					}
				}
			} catch { /* aborted */ }
		})();
		return { frames, close: () => controller.abort() };
	}
	const waitFor = async (frames, kind) => {
		for (let i = 0; i < 40; i += 1) {
			const hit = frames.find((f) => f.event === 'account' && f.data?.kind === kind);
			if (hit) return hit.data;
			await new Promise((r) => setTimeout(r, 50));
		}
		assert.fail(`no account frame of kind ${kind}`);
	};
	const sb = await openStream(b, rb.clientId);
	const so = await openStream(other, ro.clientId);
	try {
		let r = await a.request('PUT', '/api/v1/tracks/trk-101/favorite');
		assert.equal(r.status, 200, r.text);
		const like = await waitFor(sb.frames, 'favorite-track');
		assert.equal(like.trackId, 'trk-101');
		assert.equal(like.favorite, true);
		r = await a.request('DELETE', '/api/v1/tracks/trk-101/favorite');
		assert.equal(r.status, 200, r.text);
		await new Promise((res) => setTimeout(res, 150));
		assert.equal(sb.frames.filter((f) => f.event === 'account' && f.data.favorite === false).length, 1);
		r = await a.request('PUT', '/api/v1/preferences/profile', { body: { displayName: 'Live Name' } });
		assert.equal(r.status, 200, r.text);
		await waitFor(sb.frames, 'profile');
		r = await a.request('PUT', '/api/v1/preferences/appearance', { body: { mode: 'light' } });
		assert.equal(r.status, 200, r.text);
		await waitFor(sb.frames, 'appearance');
		r = await a.request('POST', '/api/v1/playlists', { body: { name: 'Live list' } });
		assert.ok(r.status === 200 || r.status === 201, r.text);
		await waitFor(sb.frames, 'playlists');
		// A rejected change announces nothing.
		const before = sb.frames.filter((f) => f.event === 'account').length;
		r = await a.request('PUT', '/api/v1/tracks/trk-does-not-exist/favorite');
		assert.ok(r.status >= 400, r.text);
		await new Promise((res) => setTimeout(res, 200));
		assert.equal(sb.frames.filter((f) => f.event === 'account').length, before);
		assert.equal(so.frames.filter((f) => f.event === 'account').length, 0, 'another account sees nothing');
	} finally {
		sb.close(); so.close();
	}
});

console.log('devices fixture contract ok');
