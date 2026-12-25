// Party room-visibility and guest contract (docs/API.md, "Room visibility" and
// "Public rooms and guests"). Imported by
// contract.mjs; every group runs on its own fixture server so state, rate
// limits and room caps never leak between groups.
import assert from 'node:assert/strict';
import { loadSeed } from '../seed.mjs';
import { createFixtureServer } from '../server.mjs';
import { limiterKey } from '../party.mjs';

const GUEST_COOKIE = '__Host-music_guest';
const IDENTITY_COOKIE = '__Host-music_guest_id';
const SESSION_COOKIE = '__Host-music_session';

class Browser {
	cookies = new Map();
	csrf = null;
	rawSetCookie = [];

	constructor(base) {
		this.base = base;
	}

	async request(method, path, { body, csrf, origin, cookies, forwardedFor, headers: extraHeaders } = {}) {
		const headers = new Headers();
		for (const [name, value] of Object.entries(extraHeaders ?? {})) headers.set(name, value);
		if (forwardedFor) headers.set('X-Forwarded-For', forwardedFor);
		if (body !== undefined) headers.set('Content-Type', 'application/json');
		if (origin !== false && method !== 'GET' && method !== 'HEAD') headers.set('Origin', origin ?? this.base);
		const token = csrf === undefined ? this.csrf : csrf;
		if (token) headers.set('X-CSRF-Token', token);
		const jar = cookies ?? this.cookies;
		if (jar.size > 0) headers.set('Cookie', [...jar].map(([name, value]) => `${name}=${value}`).join('; '));
		const response = await fetch(`${this.base}${path}`, {
			method, headers, redirect: 'manual',
			body: body === undefined ? undefined : JSON.stringify(body)
		});
		this.rawSetCookie = response.headers.getSetCookie();
		for (const raw of this.rawSetCookie) {
			const [pair] = raw.split(';');
			const index = pair.indexOf('=');
			const name = pair.slice(0, index).trim();
			if (/Max-Age=0/i.test(raw)) this.cookies.delete(name);
			else this.cookies.set(name, pair.slice(index + 1).trim());
		}
		const text = await response.text();
		let json = null;
		if (text) {
			try { json = JSON.parse(text); } catch { json = text; }
		}
		return { status: response.status, headers: response.headers, json, text };
	}

	async login(user) {
		const response = await this.request('POST', '/api/v1/auth/password', {
			body: { username: user.username, password: user.password, deviceId: 'party-guest-contract' }
		});
		assert.equal(response.status, 200);
		const state = await this.request('GET', '/api/v1/auth/state');
		this.csrf = state.json.csrfToken;
		this.member = state.json;
		return this;
	}

	// A guest browser: no Jellyfin session, only what join sets.
	async joinAs(roomPath, invite, name) {
		const response = await this.request('POST', `${roomPath}/guest/join`, { body: { invite, name } });
		assert.equal(response.status, 200, `join as ${name}: ${response.text}`);
		this.csrf = response.json.guest.csrfToken;
		return response.json;
	}
}

function events(browser, path, extraHeaders = {}) {
	const controller = new AbortController();
	const headers = {};
	if (browser.cookies.size > 0) headers.Cookie = [...browser.cookies].map(([n, v]) => `${n}=${v}`).join('; ');
	const stream = { revisions: [], presences: [], ends: [], status: 0, abort: () => controller.abort() };
	stream.ready = fetch(`${browser.base}${path}`, { headers: { ...headers, ...extraHeaders }, signal: controller.signal }).then(async (response) => {
		stream.status = response.status;
		stream.headers = response.headers;
		if (response.status !== 200) {
			stream.body = await response.json().catch(() => null);
			stream.closed = Promise.resolve();
			return;
		}
		stream.closed = (async () => {
			const reader = response.body.getReader();
			const decoder = new TextDecoder();
			let buffer = '';
			try {
				for (;;) {
					const { done, value } = await reader.read();
					if (done) return;
					buffer += decoder.decode(value, { stream: true });
					let index;
					while ((index = buffer.indexOf('\n\n')) >= 0) {
						const block = buffer.slice(0, index);
						buffer = buffer.slice(index + 2);
						const match = block.match(/^event: revision\ndata: (\d+)$/m);
						if (match) stream.revisions.push(Number(match[1]));
						const presence = block.match(/^event: presence\ndata: (\d+)$/m);
						if (presence) stream.presences.push(Number(presence[1]));
						const end = block.match(/^event: end\ndata: (.+)$/m);
						if (end) stream.ends.push(end[1]);
					}
				}
			} catch { /* aborted */ }
		})();
	});
	return stream;
}

async function until(check, label, timeoutMs = 2000) {
	for (let attempt = 0; attempt < timeoutMs / 10; attempt += 1) {
		if (check()) return;
		await new Promise((resolve) => setTimeout(resolve, 10));
	}
	assert.fail(`timed out waiting for ${label}`);
}

async function closesWithin(stream, label) {
	await Promise.race([
		stream.closed,
		new Promise((_, reject) => setTimeout(() => reject(new Error(`${label}: stream did not close`)), 3000))
	]);
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function withServer(options, run) {
	const model = loadSeed();
	const app = createFixtureServer(model, options);
	const address = await app.listen(0, '127.0.0.1');
	const base = `http://127.0.0.1:${address.port}`;
	const [userA, userB] = model.users;
	const userC = model.users.find((user) => user.username === 'demo-c');
	try {
		await run({ base, model, userA, userB, userC });
	} finally {
		await app.close();
	}
}

const ROOMS = '/api/v1/party/rooms';
const guestBody = (extra = {}) => ({ visibility: 'public', guestAcknowledgement: true, ...extra });
const keys = (value) => Object.keys(value).sort();

async function createGuestRoom(host, extra) {
	const created = await host.request('POST', ROOMS, { body: guestBody(extra) });
	assert.equal(created.status, 201, created.text);
	return { ...created.json, path: `${ROOMS}/${created.json.room.id}` };
}

function assertError(response, status, code) {
	assert.equal(response.status, status, response.text);
	assert.equal(response.json?.error?.code, code, response.text);
}

// A guest 401 carries the exact end reason only for the cookie whose own
// session ended; a missing or never-issued cookie gets no reason at all. The
// envelope never carries anything beyond code, message, retryable and reason.
function assertGuestEnd(response, status, code, reason) {
	assertError(response, status, code);
	assert.deepEqual(keys(response.json.error).filter((key) => key !== 'reason'), ['code', 'message', 'retryable'], response.text);
	if (reason === null) assert.equal('reason' in response.json.error, false, response.text);
	else assert.equal(response.json.error.reason, reason, response.text);
}

// 1. Private is the default and a private room has no guest surface at all.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const anon = new Browser(base);
	const caps = await anon.request('GET', '/api/v1/party/capabilities');
	assert.equal(caps.status, 200);
	assert.deepEqual(keys(caps.json), [
		'guestAudio', 'guestLinkMinutes', 'guestRooms', 'maxEntries', 'maxGuestLinkMinutes', 'maxGuests', 'minGuestLinkMinutes'
	]);
	assert.equal(caps.json.guestRooms, true, 'public rooms are a per-room choice, not a server switch');

	const host = await new Browser(base).login(userA);
	const member = await host.request('POST', ROOMS);
	assert.equal(member.status, 201);
	assert.deepEqual(keys(member.json), ['invite', 'room']);
	assert.deepEqual(keys(member.json.room), [
		'context', 'entries', 'host', 'id', 'limits', 'members', 'name', 'playback', 'radioListeningAllowed',
		'revision', 'settings', 'source', 'visibility', 'you'
	]);
	assert.equal(member.json.room.source, 'queue');
	assert.equal(member.json.room.radioListeningAllowed, false);
	assert.equal(member.json.room.visibility, 'private');
	assert.equal(member.json.room.members[0].kind, 'member');
	const roomPath = `${ROOMS}/${member.json.room.id}`;
	assertError(await host.request('PUT', `${roomPath}/settings`, {
		body: { revision: member.json.room.revision, source: 'radio' }
	}), 503, 'unavailable');
	// Every guest route answers a private room as it answers one that never existed.
	const wrong = await anon.request('POST', `${roomPath}/guest/join`, { body: { invite: member.json.invite, name: 'Sam' } });
	const unknown = await anon.request('POST', `${ROOMS}/room_nope/guest/join`, { body: { invite: member.json.invite, name: 'Sam' } });
	assertError(wrong, 404, 'not_found');
	assert.deepEqual(wrong.json, unknown.json);
	const cookie = new Map([[GUEST_COOKIE, 'whatever']]);
	for (const suffix of ['/guest/session', '/guest', '/guest/events', '/guest/entries/e/audio']) {
		assertError(await anon.request('GET', roomPath + suffix, { cookies: cookie }), 401, 'guest_session_expired');
	}
	assertGuestEnd(await anon.request('GET', `${roomPath}/guest`, { cookies: cookie }), 401, 'guest_session_expired', null);
	// The first design's fields fail loudly.
	assertError(await host.request('POST', ROOMS, { body: { access: 'guests', audio: 'host', guestAcknowledgement: true } }), 400, 'invalid_request');
});

await withServer({ partyRateLimit: false, partyRadioEnabled: true }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const member = await new Browser(base).login(userB);
	const guest = new Browser(base);
	const created = await createGuestRoom(host);
	const { path } = created;
	await member.request('POST', `${path}/join`, { body: { invite: created.invite } });
	await guest.joinAs(path, created.guestInvite, 'Sam');
	const eventsClient = events(member, `${path}/events`);
	try {
		await eventsClient.ready;
		const room = (await host.request('GET', path)).json;
		assert.equal(room.radioListeningAllowed, true);
		const body = { revision: room.revision, source: 'radio' };
		assertError(await member.request('PUT', `${path}/settings`, { body }), 403, 'forbidden');
		const radio = await host.request('PUT', `${path}/settings`, { body });
		assert.equal(radio.status, 200, radio.text);
		assert.equal(radio.json.source, 'radio');
		await until(() => eventsClient.revisions.includes(radio.json.revision), 'Radio source revision');
		const guestRoom = (await guest.request('GET', `${path}/guest`)).json;
		assert.equal(guestRoom.source, 'radio');
		assert.equal(guestRoom.radioListeningAllowed, false);
		assert.equal(guestRoom.guestAudio.enabled, false);
		const play = { entryId: null, playing: false, positionMs: 0, revision: radio.json.revision };
		assertError(await guest.request('PUT', `${path}/guest/playback`, { body: play }), 409, 'conflict');
		const queue = await host.request('PUT', `${path}/settings`, {
			body: { revision: radio.json.revision, source: 'queue' }
		});
		assert.equal(queue.status, 200, queue.text);
		assert.equal(queue.json.source, 'queue');
		assert.equal((await guest.request('GET', `${path}/guest`)).json.guestAudio.enabled, true);
	} finally {
		eventsClient.abort();
	}
});

// 2. Creating a guest room.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const anon = new Browser(base);
	const caps = await anon.request('GET', '/api/v1/party/capabilities');
	assert.deepEqual(caps.json, {
		guestRooms: true, guestAudio: { host: true, room: true, service: false }, maxGuests: 6, maxEntries: 500,
		minGuestLinkMinutes: 15, guestLinkMinutes: 120, maxGuestLinkMinutes: 240
	});
	const host = await new Browser(base).login(userA);
	for (const [label, body, status, code] of [
		['removed access field', { access: 'guests' }, 400, 'invalid_request'],
		['removed access (members)', { access: 'members' }, 400, 'invalid_request'],
		['removed audio field', { audio: 'host' }, 400, 'invalid_request'],
		['unknown visibility', { visibility: 'everyone' }, 400, 'invalid_request'],
		['visibility not a string', { visibility: true }, 400, 'invalid_request'],
		['private with a link lifetime', { guestLinkMinutes: 30 }, 400, 'invalid_request'],
		['private with an acknowledgement', { guestAcknowledgement: true }, 400, 'invalid_request'],
		['public without acknowledgement', { visibility: 'public' }, 400, 'guest_ack_required'],
		['false acknowledgement', guestBody({ guestAcknowledgement: false }), 400, 'guest_ack_required'],
		['short link', guestBody({ guestLinkMinutes: 14 }), 400, 'invalid_request'],
		['long link', guestBody({ guestLinkMinutes: 241 }), 400, 'invalid_request'],
		['fractional link', guestBody({ guestLinkMinutes: 1.5 }), 400, 'invalid_request'],
		['textual link', guestBody({ guestLinkMinutes: 'soon' }), 400, 'invalid_request']
	]) {
		const response = await host.request('POST', ROOMS, { body });
		assertError(response, status, code);
		assert.ok(label);
	}
	const created = await createGuestRoom(host);
	assert.deepEqual(keys(created), ['guestExpiresAt', 'guestInvite', 'guestUrl', 'invite', 'path', 'room']);
	const { room } = created;
	assert.equal(room.name, 'Listening room');
	assert.equal(room.visibility, 'public');
	assert.equal(room.settings.membersCanAdd, true);
	assert.equal(room.settings.membersCanControl, true);
	assert.equal(room.members.length, 1);
	assert.equal(room.members[0].kind, 'member');
	assert.deepEqual(keys(room.guest), ['expiresAt', 'joined', 'max']);
	assert.equal(room.guest.joined, 0);
	assert.equal(room.guest.max, 6);
	assert.ok(created.guestInvite.startsWith('pg_'));
	assert.notEqual(created.guestInvite, created.invite);
	const link = new URL(created.guestUrl);
	assert.equal(link.origin, base);
	assert.equal(link.pathname, '/party');
	assert.equal(link.searchParams.get('room'), room.id);
	assert.equal(link.searchParams.get('guest'), '1');
	assert.equal(link.hash, `#${created.guestInvite}`);
	assert.ok(!created.guestUrl.split('#')[0].includes(created.guestInvite));
	const minutes = (Date.parse(created.guestExpiresAt) - Date.now()) / 60000;
	assert.ok(minutes > 118 && minutes <= 120, `default link lifetime ${minutes}`);
	assert.equal(created.guestExpiresAt, room.guest.expiresAt);

	const short = await createGuestRoom(host, { name: ' Garden ', guestLinkMinutes: 15 });
	assert.equal(short.room.name, 'Garden');
	assert.ok(Date.parse(short.guestExpiresAt) - Date.now() <= 15 * 60000);

	// Neither the host's later snapshot nor a plain member room carries the invite.
	const view = await host.request('GET', created.path);
	assert.ok(!view.text.includes(created.guestInvite) && !view.text.includes(created.guestInvite.slice(3)));
	assert.ok(!view.text.includes(created.invite));
});

// 3. Join, snapshot privacy, cookie, CSRF, idempotence, leave.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	const track = 'trk-101';
	const added = await host.request('POST', `${path}/queue`, { body: { trackId: track, revision: created.room.revision } });
	assert.equal(added.status, 200, added.text);
	const entry = added.json.entries[0];
	assert.ok(entry.track.title);
	assert.equal((await other.request('POST', `${path}/join`, { body: { invite: created.invite } })).status, 200);

	const guest = new Browser(base);
	const joined = await guest.joinAs(path, created.guestInvite, '  Sam  ');
	assert.deepEqual(keys(joined), ['guest', 'room']);
	assert.deepEqual(keys(joined.guest), ['csrfToken', 'expiresAt', 'memberId', 'name', 'remembered']);
	assert.equal(joined.guest.remembered, true);
	assert.equal(joined.guest.name, 'Sam');
	assert.equal(joined.room.you, joined.guest.memberId);
	const setCookie = guest.rawSetCookie.find((raw) => raw.startsWith(`${GUEST_COOKIE}=`));
	assert.ok(setCookie, 'join sets the guest cookie');
	for (const attribute of ['Path=/', 'HttpOnly', 'SameSite=Lax', 'Secure']) {
		assert.ok(setCookie.includes(attribute), `${attribute} in ${setCookie}`);
	}
	assert.ok(!/Domain=/i.test(setCookie));
	assert.ok(Buffer.from(guest.cookies.get(GUEST_COOKIE), 'base64url').length === 32, 'a 256-bit token');
	assert.notEqual(guest.cookies.get(GUEST_COOKIE), created.guestInvite);
	assert.ok(!guest.cookies.has(SESSION_COOKIE));

	const snapshot = await guest.request('GET', `${path}/guest`);
	assert.equal(snapshot.status, 200);
	assert.deepEqual(keys(snapshot.json), [
		'entries', 'guestAudio', 'id', 'limits', 'members', 'name', 'permissions', 'playback', 'radioListeningAllowed',
		'revision', 'source', 'visibility', 'you'
	]);
	assert.equal(snapshot.json.visibility, 'public');
	assert.deepEqual(keys(snapshot.json.entries[0]), ['artist', 'by', 'durationMs', 'id', 'mine', 'title']);
	assert.deepEqual(keys(snapshot.json.members[0]), ['host', 'id', 'kind', 'name', 'online']);
	assert.equal(snapshot.json.members[0].host, true);
	assert.equal(snapshot.json.entries[0].title, entry.track.title);
	assert.equal(snapshot.json.entries[0].id, entry.id);
	assert.deepEqual(snapshot.json.limits, { members: 8, guests: 6, entries: 500 });
	assert.deepEqual(snapshot.json.permissions, { add: true, controlPlayback: true });
	// The guest sees who is in the room: the host, the member who joined, itself.
	assert.deepEqual(snapshot.json.members.map((member) => [member.name, member.kind]), [['Listener', 'member'], ['Listener', 'member'], ['Sam', 'guest']]);
	assert.deepEqual(snapshot.json.guestAudio, { enabled: true, mode: 'room', message: 'You can listen on this phone.' });
	for (const secret of [
		'Demo A', 'Demo B', host.member.user.id, other.member.user.id, track, entry.track.album?.id ?? 'no-album',
		'"favorite"', '"addedBy"', '"userId"', '"accountKey"', created.invite, created.guestInvite, guest.cookies.get(GUEST_COOKIE)
	]) {
		assert.ok(!snapshot.text.includes(secret), `guest snapshot leaks ${secret}`);
		assert.ok(!JSON.stringify(joined).includes(secret), `join response leaks ${secret}`);
	}
	assert.equal(snapshot.headers.get('cache-control'), 'private, no-store');
	assert.equal(snapshot.headers.get('referrer-policy'), 'no-referrer');

	const session = await guest.request('GET', `${path}/guest/session`);
	assert.deepEqual(session.json, {
		roomId: created.room.id, memberId: joined.guest.memberId, name: 'Sam', csrfToken: joined.guest.csrfToken,
		expiresAt: joined.guest.expiresAt
	});
	const again = await guest.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name: 'Other' } });
	assert.equal(again.status, 200);
	assert.equal(again.json.guest.memberId, joined.guest.memberId);
	assert.equal(again.json.guest.name, 'Sam');

	// Members see the guest, badged; only the host sees link metadata.
	const hostView = await host.request('GET', path);
	assert.deepEqual(hostView.json.members.map((member) => [member.name, member.kind]), [['Demo A', 'member'], ['Demo B', 'member'], ['Sam', 'guest']]);
	assert.equal(hostView.json.guest.joined, 1);
	const memberView = await other.request('GET', path);
	assert.ok(!('guest' in memberView.json));
	assert.ok(!memberView.text.includes(created.guestInvite));

	// CSRF and Origin on the one guest mutation.
	const bad = (csrf, origin) => guest.request('DELETE', `${path}/guest/session`, { csrf, origin });
	assertError(await bad('', undefined), 403, 'forbidden');
	assertError(await bad('wrong', undefined), 403, 'forbidden');
	assertError(await bad(host.csrf, undefined), 403, 'forbidden');
	assertError(await bad(joined.guest.csrfToken, 'https://evil.example'), 403, 'forbidden');
	assertError(await bad(joined.guest.csrfToken, false), 403, 'forbidden');
	assert.equal((await guest.request('GET', `${path}/guest`)).status, 200, 'failed leaves free nothing');
	const left = await guest.request('DELETE', `${path}/guest/session`, { csrf: joined.guest.csrfToken });
	assert.equal(left.status, 204);
	assert.ok(guest.rawSetCookie.some((raw) => raw.startsWith(`${GUEST_COOKIE}=;`) && /Max-Age=0/i.test(raw)));
	assertError(await guest.request('GET', `${path}/guest`), 401, 'guest_session_expired');
	assert.equal((await guest.request('DELETE', `${path}/guest/session`, { csrf: 'x' })).status, 204);
	assert.equal((await host.request('GET', path)).json.guest.joined, 0);
});

// 4. No oracle, names, and the cookie separation.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	const attempt = (target, invite, name) => new Browser(base).request('POST', `${target}/guest/join`, { body: { invite, name } });

	const wrong = await attempt(path, `pg_${'A'.repeat(43)}`, 'Sam');
	assertError(wrong, 404, 'not_found');
	for (const response of [
		await attempt(`${ROOMS}/room_${'Z'.repeat(22)}`, created.guestInvite, 'Sam'),
		await attempt(path, 'x', 'Sam'),
		await attempt(path, created.invite, 'Sam')
	]) {
		assert.deepEqual(response.json, wrong.json);
		assert.equal(response.status, 404);
	}
	for (const name of [
		'', '   ', 'x'.repeat(25), 'a<b', 'a>b', 'tab\tname', 'line\nbreak', 'zero\u200bwidth', '\u202eevil', 'bell\x07',
		'\u3164', '\u2800', '\u115f', '\u1160', '\u17b5', '\u17b4', '\uffa0', 'a\u034fb', 'a\ufe00', 'Z' + '\u0345'.repeat(8), '\u0301abc'
	]) {
		const good = await attempt(path, created.guestInvite, name);
		const bad = await attempt(path, 'pg_wrong', name);
		const unknown = await attempt(`${ROOMS}/room_nope`, 'pg_wrong', name);
		for (const response of [good, bad, unknown]) assertError(response, 400, 'invalid_name');
		assert.deepEqual(good.json, bad.json);
		assert.deepEqual(bad.json, unknown.json);
	}
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { name: 'Sam' } }), 400, 'invalid_request');
	assertError(await new Browser(base).request('POST', `${path}/guest/join?invite=${created.guestInvite}`, { body: { name: 'Sam' } }), 400, 'invalid_request');

	const first = new Browser(base);
	await first.joinAs(path, created.guestInvite, 'Sam');
	for (const name of ['Sam', 'SAM', ' sam ', 'Host', 'HOST', 'System', 'ｈｏｓｔ', 'Ηοst', 'Ηost', 'Hоst', 'h0st', 'H.o.s.t', 'Ѕystem', 'Yοu', 'You', 'аdmin', 'Admin', 'Оwner', 'Ѕam', 'Ｓａｍ']) {
		assertError(await attempt(path, created.guestInvite, name), 409, 'name_taken');
		assertError(await attempt(path, 'pg_wrong', name), 404, 'not_found');
	}
	// A Jellyfin member's name is not reserved: a guest cannot probe the roster.
	const probe = new Browser(base);
	assert.equal((await probe.joinAs(path, created.guestInvite, 'Demo A')).guest.name, 'Demo A');
	assert.equal((await new Browser(base).joinAs(path, created.guestInvite, '  Alex \u00a0 Lee ')).guest.name, 'Alex Lee');

	// A guest cookie opens no member route; a member cookie opens no guest route.
	const track = 'trk-101';
	for (const [method, route, body] of [
		['GET', '/api/v1/library'], ['GET', '/api/v1/tracks'], ['GET', `/api/v1/tracks/${track}`], ['GET', '/api/v1/search?q=a'],
		['GET', '/api/v1/home'], ['GET', '/api/v1/playlists'], ['GET', `/api/v1/tracks/${track}/stream`],
		['POST', '/api/v1/playback/start', { trackId: track }], ['POST', '/api/v1/history/events', { events: [] }],
		['GET', path], ['GET', `${path}/events`], ['POST', `${path}/queue`, { trackId: track, revision: 1 }],
		['PUT', `${path}/settings`, { revision: 1, name: 'x' }], ['POST', `${path}/invite`, {}],
		['DELETE', `${path}/members/me`, { revision: 1 }], ['DELETE', path], ['POST', ROOMS, guestBody()],
		['POST', `${path}/guest`, { revision: 1 }], ['POST', `${path}/guest/invite`, {}], ['DELETE', `${path}/guest`, { revision: 1 }]
	]) {
		const response = await first.request(method, route, { body, csrf: first.csrf });
		assertError(response, 401, 'unauthenticated');
	}
	const state = await first.request('GET', '/api/v1/auth/state');
	assert.equal(state.json.authenticated, false);
	for (const who of [host, other]) {
		for (const route of ['/guest/session', '/guest', '/guest/events']) {
			assertError(await who.request('GET', path + route), 401, 'guest_session_expired');
		}
	}
	assertError(await new Browser(base).request('GET', `${path}/guest`, { cookies: new Map([[GUEST_COOKIE, 'garbage']]) }), 401, 'guest_session_expired');
	assertError(await new Browser(base).request('GET', path, { cookies: new Map([[SESSION_COOKIE, first.cookies.get(GUEST_COOKIE)]]) }), 401, 'unauthenticated');
	assertError(await new Browser(base).request('GET', `${path}/guest`, { cookies: new Map([[GUEST_COOKIE, host.cookies.get(SESSION_COOKIE)]]) }), 401, 'guest_session_expired');
});

// 5. Lifecycle: rotate, remove, ban, disable, enable, end.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	await other.request('POST', `${path}/join`, { body: { invite: created.invite } });
	const ann = new Browser(base);
	const annJoin = await ann.joinAs(path, created.guestInvite, 'Ann');

	let revision = (await host.request('GET', path)).json.revision;
	assertError(await other.request('POST', `${path}/guest/invite`, { body: {} }), 403, 'forbidden');
	// Link changes are not revision-gated: a stale revision is ignored.
	const rotated = await host.request('POST', `${path}/guest/invite`, { body: { revision: revision - 1 } });
	assert.equal(rotated.status, 200);
	assert.deepEqual(keys(rotated.json), ['guestExpiresAt', 'guestInvite', 'guestUrl', 'revision']);
	assert.notEqual(rotated.json.guestInvite, created.guestInvite);
	assert.ok(rotated.json.guestUrl.endsWith(`#${rotated.json.guestInvite}`));
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name: 'Late' } }), 404, 'not_found');
	assert.equal((await ann.request('GET', `${path}/guest`)).status, 200, 'current guests stay');
	const bob = new Browser(base);
	await bob.joinAs(path, rotated.json.guestInvite, 'Bob');

	// Remove: the session dies, the browser keeps its cookie and stays out.
	const stream = events(ann, `${path}/guest/events`);
	await stream.ready;
	assert.equal(stream.status, 200);
	await until(() => stream.revisions.length > 0, 'initial revision');
	revision = (await host.request('GET', path)).json.revision;
	assertError(await other.request('DELETE', `${path}/members/${annJoin.guest.memberId}`, { body: { revision } }), 403, 'forbidden');
	assert.equal((await host.request('DELETE', `${path}/members/${annJoin.guest.memberId}`, { body: { revision } })).status, 204);
	await closesWithin(stream, 'removed guest');
	assert.deepEqual(stream.ends, ['{"reason":"removed"}'], 'a removed guest stream ends with its reason');
	for (const route of ['/guest', '/guest/session']) {
		const response = await ann.request('GET', path + route);
		assertGuestEnd(response, 401, 'guest_removed', 'removed');
		assert.deepEqual(ann.rawSetCookie, []);
	}
	assertError(await ann.request('POST', `${path}/guest/join`, { body: { invite: rotated.json.guestInvite, name: 'Ann' } }), 404, 'not_found');
	assert.equal((await ann.request('DELETE', `${path}/guest/session`, { csrf: 'x' })).status, 204);
	assert.ok(ann.cookies.has(GUEST_COOKIE), 'a removed guest keeps the cookie, so the ban holds');
	// A removed guest releases their name, so a later Ann is someone else; the ban
	// is on the removed person's identity and cookie, not on the name.
	for (const name of ['Ann', 'Anna']) {
		assertError(await ann.request('POST', `${path}/guest/join`, { body: { invite: rotated.json.guestInvite, name } }), 404, 'not_found');
	}
	await new Browser(base).joinAs(path, rotated.json.guestInvite, 'Ann');

	// Make private: every guest goes, the link dies, the room stays; making it public mints a new link.
	const cat = new Browser(base);
	await cat.joinAs(path, rotated.json.guestInvite, 'Cat');
	const bobStream = events(bob, `${path}/guest/events`);
	await bobStream.ready;
	revision = (await host.request('GET', path)).json.revision;
	assertError(await other.request('DELETE', `${path}/guest`, { body: { revision } }), 403, 'forbidden');
	assert.equal((await host.request('DELETE', `${path}/guest`, { body: { revision: revision - 1 } })).status, 204);
	await closesWithin(bobStream, 'disabled guest');
	assert.deepEqual(bobStream.ends, ['{"reason":"private"}'], 'a guest stream ends with the private-switch reason');
	assertGuestEnd(await bob.request('GET', `${path}/guest`), 401, 'guest_session_expired', 'private');
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: rotated.json.guestInvite, name: 'Dan' } }), 404, 'not_found');
	const disabled = (await host.request('GET', path)).json;
	assert.equal(disabled.visibility, 'private');
	assert.ok(!('guest' in disabled), 'a private room has no link metadata');
	assert.equal(disabled.members.length, 2);
	assertError(await host.request('DELETE', `${path}/guest`, { body: { revision: disabled.revision } }), 409, 'conflict');
	assertError(await host.request('POST', `${path}/guest/invite`, { body: {} }), 409, 'conflict');
	assertError(await host.request('POST', `${path}/guest`, { body: { guestLinkMinutes: 30 } }), 400, 'guest_ack_required');
	assertError(await host.request('POST', `${path}/guest`, { body: { guestAcknowledgement: true, guestLinkMinutes: 14 } }), 400, 'invalid_request');
	const enabled = await host.request('POST', `${path}/guest`, { body: { guestAcknowledgement: true, guestLinkMinutes: 30 } });
	assert.equal(enabled.status, 201);
	assert.ok(Date.parse(enabled.json.guestExpiresAt) - Date.now() <= 30 * 60000);
	assertError(await host.request('POST', `${path}/guest`, { body: { guestAcknowledgement: true } }), 409, 'conflict');
	const back = new Browser(base);
	await back.joinAs(path, enabled.json.guestInvite, 'Dan');

	// A private room has no public link to rotate or withdraw; going public needs the acknowledgement.
	const memberRoom = (await other.request('POST', ROOMS)).json.room;
	const memberPath = `${ROOMS}/${memberRoom.id}`;
	assertError(await other.request('POST', `${memberPath}/guest/invite`, { body: {} }), 409, 'conflict');
	assertError(await other.request('DELETE', `${memberPath}/guest`, { body: {} }), 409, 'conflict');
	assertError(await other.request('POST', `${memberPath}/guest`, { body: {} }), 400, 'guest_ack_required');
	assertError(await other.request('PUT', `${memberPath}/settings`, {
		body: { revision: memberRoom.revision, guestAudio: true }
	}), 400, 'invalid_request');

	// Ending the room closes guest streams and sessions.
	const backStream = events(back, `${path}/guest/events`);
	await backStream.ready;
	const hostStream = events(host, `${path}/events`);
	await hostStream.ready;
	assert.equal(hostStream.status, 200);
	const backCookie = back.cookies.get(GUEST_COOKIE);
	assert.equal((await host.request('DELETE', path)).status, 204);
	await closesWithin(backStream, 'ended room');
	await closesWithin(hostStream, 'ended member room');
	assert.deepEqual(backStream.ends, ['{"reason":"ended"}'], 'an ended room ends guest streams with its reason');
	assert.deepEqual(hostStream.ends, [], 'a member stream keeps the older silent close');
	const endedResponse = await back.request('GET', `${path}/guest`);
	assertGuestEnd(endedResponse, 401, 'guest_session_expired', 'ended');
	for (const secret of [backCookie, path.split('/').at(-1)]) {
		assert.ok(secret && !endedResponse.text.includes(secret), `end reason leaks ${secret}`);
	}
	// Once the room is gone a stranger's cookie still learns nothing: the ring
	// only knows tokens the server issued, and a missing cookie gets no reason.
	assertGuestEnd(
		await new Browser(base).request('GET', `${path}/guest`, { cookies: new Map([[GUEST_COOKIE, 'never-issued']]) }),
		401, 'guest_session_expired', null
	);
	assertGuestEnd(await new Browser(base).request('GET', `${path}/guest`), 401, 'guest_session_expired', null);
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: enabled.json.guestInvite, name: 'Eve' } }), 404, 'not_found');
});

// 6. Event streams, caps, audio and member rules.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	await other.request('POST', `${path}/join`, { body: { invite: created.invite } });
	const guest = new Browser(base);
	const joined = await guest.joinAs(path, created.guestInvite, 'Sam');

	const first = events(guest, `${path}/guest/events`);
	await first.ready;
	await until(() => first.revisions.length > 0, 'initial revision');
	const second = events(guest, `${path}/guest/events`);
	await second.ready;
	assert.equal(second.status, 200);
	const third = events(guest, `${path}/guest/events`);
	await third.ready;
	assert.equal(third.status, 503);
	assert.equal(third.body.error.code, 'unavailable');
	await until(() => {
		return first.revisions.length > 0;
	}, 'presence');
	const online = (await guest.request('GET', `${path}/guest`)).json.members.find((member) => member.kind === 'guest').online;
	assert.equal(online, true);
	const before = first.revisions.at(-1);
	const view = (await host.request('GET', path)).json;
	const queued = await host.request('POST', `${path}/queue`, { body: { trackId: 'trk-101', revision: view.revision } });
	assert.equal(queued.status, 200);
	await until(() => first.revisions.at(-1) > before, 'revision after a queue change');
	first.abort();
	second.abort();

	// Guest audio defaults on with the link, but only the current and next
	// entries resolve: nothing is current yet, so every path is the generic
	// 404. Members of a public room use their own session.
	const entryId = queued.json.entries[0].id;
	const fresh = async () => (await host.request('GET', path)).json.revision;
	for (const suffix of ['audio', 'stream']) {
		assertError(await guest.request('GET', `${path}/guest/entries/${entryId}/${suffix}`), 404, 'not_found');
		assertError(await guest.request('GET', `${path}/guest/entries/entry_nope/${suffix}`), 404, 'not_found');
	}
	const played = await host.request('PUT', `${path}/playback`, {
		body: { entryId, playing: true, positionMs: 0, revision: await fresh(), audioFormats: ['mp3'] }
	});
	assert.equal(played.status, 200, played.text);
	assert.equal((await other.request('GET', `${path}/entries/${entryId}/audio`)).status, 200);
	assert.equal((await host.request('GET', `${path}/entries/${entryId}/audio`)).status, 200);
	assertError(await guest.request('GET', `${path}/entries/${entryId}/audio`), 401, 'unauthenticated');
	// On by default: the current entry already negotiates for the guest.
	assert.equal((await guest.request('GET', `${path}/guest/entries/${entryId}/audio`)).status, 200);

	// The host opt-in: current and next entries only, negotiated by opaque
	// entry id, streamed with no upstream identifier, and off again on toggle.
	const secondQueued = await host.request('POST', `${path}/queue`, { body: { trackId: 'trk-102', revision: await fresh() } });
	assert.equal(secondQueued.status, 200, secondQueued.text);
	const nextEntryId = secondQueued.json.entries.at(-1).id;
	const turnedOn = await host.request('PUT', `${path}/settings`, { body: { revision: await fresh(), guestAudio: true } });
	assert.equal(turnedOn.status, 200, turnedOn.text);
	assert.equal(turnedOn.json.settings.guestAudio, true);
	const audioView = await guest.request('GET', `${path}/guest`);
	assert.deepEqual(audioView.json.guestAudio, { enabled: true, mode: 'room', message: 'You can listen on this phone.' });
	const plan = await guest.request('GET', `${path}/guest/entries/${entryId}/audio?formats=mp3&positionMs=0`);
	assert.equal(plan.status, 200, plan.text);
	assert.equal(plan.json.mode, 'direct');
	assert.ok(plan.json.streamUrl.includes(`/guest/entries/${entryId}/stream?`), plan.json.streamUrl);
	for (const secret of ['trk-101', 'trk-102', 'jf-', 'alb-1', 'art-1']) {
		assert.ok(!plan.text.includes(secret), `guest plan leaks ${secret}`);
	}
	assert.equal((await guest.request('GET', `${path}/guest/entries/${nextEntryId}/audio?formats=mp3&positionMs=0`)).status, 200, 'the next entry preloads');
	assertError(await guest.request('GET', `${path}/guest/entries/entry_nope/audio`), 404, 'not_found');
	assertError(await guest.request('GET', `${path}/guest/entries/trk-101/stream`), 404, 'not_found');
	const streamed = await guest.request('GET', `${path}/guest/entries/${entryId}/stream?formats=mp3&positionMs=0`);
	assert.equal(streamed.status, 200);
	assert.equal(streamed.headers.get('cache-control'), 'private, no-store');
	assert.equal(streamed.headers.get('x-party-playback-mode'), 'direct');
	assert.ok(!String(streamed.headers.get('etag') ?? '').includes('trk-'), 'no track id in the guest etag');
	assert.ok(Number(streamed.headers.get('content-length')) > 32);
	const ranged = await guest.request('GET', `${path}/guest/entries/${entryId}/stream?formats=mp3&positionMs=0`, {
		headers: { Range: 'bytes=10-31' }
	});
	assert.equal(ranged.status, 206, ranged.text);
	assert.ok(String(ranged.headers.get('content-range') ?? '').startsWith('bytes 10-31/'));
	assertError(await guest.request('GET', `${path}/guest/entries/${entryId}/audio`, { cookies: new Map() }), 401, 'guest_session_expired');
	assertError(await host.request('GET', `${path}/guest/entries/${entryId}/audio`), 401, 'guest_session_expired');
	const turnedOff = await host.request('PUT', `${path}/settings`, { body: { revision: await fresh(), guestAudio: false } });
	assert.equal(turnedOff.status, 200, turnedOff.text);
	assertError(await guest.request('GET', `${path}/guest/entries/${entryId}/audio`), 409, 'in_person_only');
	assert.equal((await host.request('PUT', `${path}/settings`, { body: { revision: await fresh(), guestAudio: true } })).status, 200);
	assert.equal((await guest.request('GET', `${path}/guest/entries/${entryId}/audio?formats=mp3&positionMs=0`)).status, 200);

	// Members keep every member right in a public room; a guest is never a host.
	let revision = await fresh();
	assert.equal((await other.request('POST', `${path}/queue`, { body: { trackId: 'trk-103', revision } })).status, 200);
	revision = await fresh();
	assertError(await host.request('PUT', `${path}/host`, { body: { revision, memberId: joined.guest.memberId } }), 400, 'invalid_request');
	const patio = await host.request('PUT', `${path}/settings`, { body: { revision, name: 'Patio', membersCanAdd: false } });
	assert.equal(patio.status, 200);
	assert.equal((await guest.request('GET', `${path}/guest`)).json.name, 'Patio');
	assertError(await other.request('POST', `${path}/queue`, { body: { trackId: 'trk-101', revision: await fresh() } }), 403, 'forbidden');
	revision = await fresh();
	const otherId = patio.json.members.find((member) => member.name === 'Demo B').id;
	assert.equal((await host.request('PUT', `${path}/host`, { body: { revision, memberId: otherId } })).status, 200);
	assert.ok((await other.request('GET', path)).json.guest, 'the new host gets the link controls');
	assert.ok(!('guest' in (await host.request('GET', path)).json), 'the old host loses them');

	// A kick under the new host ends phone listening for that guest at once.
	const late = new Browser(base);
	const lateJoined = await late.joinAs(path, created.guestInvite, 'Late');
	assert.equal((await late.request('GET', `${path}/guest/entries/${entryId}/audio?formats=mp3&positionMs=0`)).status, 200);
	assert.equal((await other.request('DELETE', `${path}/members/${lateJoined.guest.memberId}`, { body: {} })).status, 204);
	assertError(await late.request('GET', `${path}/guest/entries/${entryId}/audio`), 401, 'guest_removed');
});

// 7. Caps.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	const seats = [];
	for (let index = 0; index < 6; index += 1) {
		const guest = new Browser(base);
		await guest.joinAs(created.path, created.guestInvite, `G${index}`);
		seats.push(guest);
	}
	assertError(await new Browser(base).request('POST', `${created.path}/guest/join`, { body: { invite: created.guestInvite, name: 'G9' } }), 409, 'room_full');
	assertError(await new Browser(base).request('POST', `${created.path}/guest/join`, { body: { invite: 'pg_wrong', name: 'G9' } }), 404, 'not_found');
	assert.equal((await seats[2].request('DELETE', `${created.path}/guest/session`, { csrf: seats[2].csrf })).status, 204);
	await new Browser(base).joinAs(created.path, created.guestInvite, 'G9');
	assert.equal((await host.request('GET', created.path)).json.guest.joined, 6);
});

// 8. Join limits: failures are charged per source, valid invites never share a bucket
// with strangers, and a real and an unknown room limit identically.
await withServer({ partyTrustForwarded: true }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const second = await createGuestRoom(other);
	const attempt = (target, invite, name, ip) => new Browser(base).request('POST', `${target}/guest/join`, {
		body: { invite, name }, ...(ip ? { forwardedFor: ip } : {})
	});
	const joinFrom = async (target, invite, name, ip) => {
		const browser = new Browser(base);
		const response = await browser.request('POST', `${target}/guest/join`, { body: { invite, name }, forwardedFor: ip });
		return { browser, response };
	};

	// Many sources guessing an unknown room, then a real one, never starve a valid join.
	for (let source = 0; source < 6; source += 1) {
		for (let tries = 0; tries < 10; tries += 1) {
			await attempt(`${ROOMS}/room_nonexistent`, 'pg_wrong', 'Sam', `10.20.0.${source}`);
		}
	}
	for (let source = 0; source < 2; source += 1) {
		for (let tries = 0; tries < 10; tries += 1) await attempt(created.path, 'pg_wrong', 'Sam', `10.21.0.${source}`);
	}
	assert.equal((await joinFrom(created.path, created.guestInvite, 'Sam', '10.30.0.1')).response.status, 200);

	// Per source and per room+source; both windows are one minute.
	for (let tries = 0; tries < 6; tries += 1) {
		assertError((await joinFrom(created.path, 'pg_wrong', 'Sam', '10.23.0.1')).response, 404, 'not_found');
	}
	const limited = (await joinFrom(created.path, 'pg_wrong', 'Sam', '10.23.0.1')).response;
	assertError(limited, 429, 'rate_limited');
	assert.equal(limited.headers.get('retry-after'), '60');
	assertError((await joinFrom(second.path, 'pg_wrong', 'Sam', '10.23.0.1')).response, 404, 'not_found');
	assertError((await joinFrom(created.path, 'pg_wrong', 'Sam', '10.23.0.2')).response, 404, 'not_found');
	// A source past its budget is refused even with the real link, and only that source.
	assertError((await joinFrom(created.path, created.guestInvite, 'Bea', '10.23.0.1')).response, 429, 'rate_limited');
	assert.equal((await joinFrom(created.path, created.guestInvite, 'Bea', '10.23.0.9')).response.status, 200);

	// A real and an unknown room limit identically (status, body, Retry-After).
	const realRoom = [];
	const unknownRoom = [];
	for (let tries = 0; tries < 9; tries += 1) {
		for (const [target, ip, into] of [[second.path, '10.40.0.1', realRoom], [`${ROOMS}/room_${'Q'.repeat(22)}`, '10.40.0.2', unknownRoom]]) {
			const response = (await joinFrom(target, 'pg_wrong', 'Sam', ip)).response;
			into.push({ status: response.status, body: response.json, retry: response.headers.get('retry-after') });
		}
	}
	assert.deepEqual(realRoom, unknownRoom);
	assert.equal(realRoom.at(-1).status, 429);

	// IPv6 rotation inside one /64 shares a bucket; another /64 does not.
	let last = 0;
	for (let index = 0; index < 11; index += 1) {
		last = (await joinFrom(`${ROOMS}/room_v6_${index}`, 'pg_wrong', 'Sam', `2001:db8:1:2::${(0x1000 + index).toString(16)}`)).response.status;
	}
	assert.equal(last, 429);
	assert.equal((await joinFrom(created.path, 'pg_wrong', 'Sam', '2001:db8:1:3::1')).response.status, 404);
});

// 9. A flood past the global failure ceiling refuses failing guesses, never a valid invite.
await withServer({ partyTrustForwarded: true }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	const from = (invite, name, ip) => new Browser(base).request('POST', `${created.path}/guest/join`, {
		body: { invite, name }, forwardedFor: ip
	});
	for (let source = 0; source < 60; source += 1) {
		for (let tries = 0; tries < 6; tries += 1) await from('pg_wrong', 'Sam', `10.22.${source}.1`);
	}
	assertError(await from('pg_wrong', 'Sam', '10.22.250.1'), 429, 'rate_limited');
	assert.equal((await from(created.guestInvite, 'Ann', '10.32.0.1')).status, 200);
	// An IPv6 address is one source per /64 and an IPv4-mapped address is its IPv4.
	assert.equal(limiterKey('2001:db8:1:2::1'), limiterKey('2001:db8:1:2:ffff:ffff:ffff:ffff'));
	assert.notEqual(limiterKey('2001:db8:1:2::1'), limiterKey('2001:db8:1:3::1'));
	assert.notEqual(limiterKey('203.0.113.5'), limiterKey('203.0.113.6'));
	assert.equal(limiterKey('::ffff:203.0.113.5'), '203.0.113.5');
});

// 10. Presence never moves the revision and is announced as a coalesced event; stream
// connects are limited; moderation ignores revision drift.
await withServer({ partyTrustForwarded: true }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	await other.request('POST', `${path}/join`, { body: { invite: created.invite } });
	const ann = new Browser(base);
	const annJoin = await ann.joinAs(path, created.guestInvite, 'Ann');
	const bob = new Browser(base);
	await bob.joinAs(path, created.guestInvite, 'Bob');
	const cat = new Browser(base);
	await cat.joinAs(path, created.guestInvite, 'Cat');

	const hostStream = events(host, `${path}/events`);
	await hostStream.ready;
	const bobStream = events(bob, `${path}/guest/events`);
	await bobStream.ready;
	await until(() => hostStream.revisions.length > 0 && bobStream.revisions.length > 0, 'initial revisions');
	await sleep(100);
	const stale = (await host.request('GET', path)).json.revision;
	const hostRevisionEvents = hostStream.revisions.length;
	const bobRevisionEvents = bobStream.revisions.length;

	// A guest connecting and disconnecting never moves the revision; the limit applies
	// to that guest only.
	let limitedStreams = 0;
	for (let cycle = 0; cycle < 30; cycle += 1) {
		const stream = events(cat, `${path}/guest/events`);
		await stream.ready;
		if (stream.status === 429) {
			limitedStreams += 1;
			assert.equal(stream.body.error.code, 'rate_limited');
			assert.equal(stream.headers.get('retry-after'), '60');
		} else {
			assert.equal(stream.status, 200);
		}
		stream.abort();
		assert.equal((await bob.request('GET', `${path}/guest`)).status, 200, 'other guests are never limited by it');
		if (cycle === 10) {
			const rotated = await host.request('POST', `${path}/guest/invite`, { body: { revision: stale } });
			assert.equal(rotated.status, 200, rotated.text);
		}
		if (cycle === 20) {
			const removed = await host.request('DELETE', `${path}/members/${annJoin.guest.memberId}`, { body: { revision: stale } });
			assert.equal(removed.status, 204, removed.text);
		}
	}
	assert.equal(limitedStreams, 30 - 12, 'the churning guest is limited to 12 connects a minute');
	await sleep(200);
	const view = (await host.request('GET', path)).json;
	// Rotation and the removal are the only things that moved the revision.
	assert.ok(view.revision <= stale + 2, `presence moved the revision: ${stale} -> ${view.revision}`);
	assert.equal(bobStream.revisions.slice(bobRevisionEvents).every((value) => value > stale), true);
	assert.ok(hostStream.revisions.length - hostRevisionEvents <= 3, 'no revision event per cycle');
	assert.ok(bobStream.revisions.length - bobRevisionEvents <= 3, 'no revision event per cycle');
	// Presence is announced: coalesced to a leading and a trailing event, never one per cycle,
	// and the last one carries the final presence counter.
	await until(() => hostStream.presences.length >= 2 && hostStream.presences.at(-1) === bobStream.presences.at(-1), 'trailing presence', 6000);
	assert.ok(hostStream.presences.length <= 4, `host saw ${hostStream.presences.length} presence events`);
	assert.ok(bobStream.presences.length <= 4, `guest saw ${bobStream.presences.length} presence events`);
	hostStream.abort();
	bobStream.abort();

	// Moderation in a public room needs no revision at all, and never one that is current.
	assertError(await ann.request('GET', `${path}/guest`), 401, 'guest_removed');
	const danJoin = await new Browser(base).joinAs(path, (await host.request('POST', `${path}/guest/invite`, { body: {} })).json.guestInvite, 'Dan');
	assert.equal((await host.request('DELETE', `${path}/members/${danJoin.guest.memberId}`, { body: {} })).status, 204);
	assert.equal((await host.request('DELETE', `${path}/guest`)).status, 204);
	assert.equal((await host.request('POST', `${path}/guest`, { body: { guestAcknowledgement: true } })).status, 201);
	assertError(await other.request('POST', `${path}/guest/invite`, { body: {} }), 403, 'forbidden');
	assertError(await host.request('POST', `${path}/guest/invite`, { body: { revision: 'x' } }), 400, 'invalid_request');

	// A private room keeps the strict revision contract.
	const memberRoom = (await host.request('POST', ROOMS)).json;
	const memberPath = `${ROOMS}/${memberRoom.room.id}`;
	await other.request('POST', `${memberPath}/join`, { body: { invite: memberRoom.invite } });
	const memberView = (await host.request('GET', memberPath)).json;
	const target = memberView.members.find((member) => !member.host).id;
	assertError(await host.request('DELETE', `${memberPath}/members/${target}`, { body: {} }), 400, 'invalid_request');
	assertError(await host.request('DELETE', `${memberPath}/members/${target}`, { body: { revision: memberView.revision - 1 } }), 409, 'conflict');
	assert.equal((await host.request('DELETE', `${memberPath}/members/${target}`, { body: { revision: memberView.revision } })).status, 204);

	// HEAD on guest events is a 405 and holds no stream slot.
	const head = await bob.request('HEAD', `${path}/guest/events`);
	assert.equal(head.status, 405);
});

// 11. The ban list is bounded and evicts the oldest removal.
await withServer({ partyRateLimit: false, partyMaxGuests: 1 }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	const browsers = [];
	for (let index = 0; index < 70; index += 1) {
		const guest = new Browser(base);
		const joined = await guest.joinAs(created.path, created.guestInvite, `G${String(index).padStart(3, '0')}`);
		browsers.push(guest);
		const view = (await host.request('GET', created.path)).json;
		const removed = await host.request('DELETE', `${created.path}/members/${joined.guest.memberId}`, { body: { revision: view.revision } });
		assert.equal(removed.status, 204, removed.text);
	}
	assertGuestEnd(await browsers.at(-1).request('GET', `${created.path}/guest`), 401, 'guest_removed', 'removed');
	// The oldest ban was evicted, so its code is the generic expiry again; the
	// remembered reason still names the removal for this cookie alone.
	assertGuestEnd(await browsers[0].request('GET', `${created.path}/guest`), 401, 'guest_session_expired', 'removed');
});

// 12. Name rules and look-alikes.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	for (const [label, raw, want] of [
		['plain', 'Sam', 'Sam'],
		['decomposed accents are stored composed', 'Rene\u0301', 'René'],
		['non-breaking space collapses', '  Alex \u00a0 Lee ', 'Alex Lee'],
		['two marks on a base', 'Z\u0345\u0345', 'Z\u0345\u0345'],
		['Arabic', 'أحمد', 'أحمد'],
		['Han', '田中太郎', '田中太郎'],
		['Thai', 'สวัสดี', 'สวัสดี'],
		['Devanagari', 'नमस्ते', 'नमस्ते'],
		['emoji with presentation selector', '❤\ufe0f Ann', '❤\ufe0f Ann']
	]) {
		const guest = new Browser(base);
		assert.equal((await guest.joinAs(created.path, created.guestInvite, raw)).guest.name, want, label);
		assert.equal((await guest.request('DELETE', `${created.path}/guest/session`, { csrf: guest.csrf })).status, 204);
	}
	for (const [label, raw] of [
		['Hangul filler', '\u3164'], ['Braille blank', '\u2800'], ['Hangul choseong filler', '\u115f'],
		['Hangul jungseong filler', '\u1160'], ['Khmer vowel', '\u17b5'], ['Khmer vowel a', '\u17b4'],
		['halfwidth Hangul filler', '\uffa0'], ['grapheme joiner', 'a\u034fb'], ['blank inside', 'a\u3164b'],
		['variation selector', 'a\ufe00'], ['supplementary selector', 'a\u{e0100}'], ['leading mark', '\u0301abc'],
		['stacked marks', `Z${'\u0345'.repeat(8)}`], ['three marks', 'Z\u0345\u0345\u0345'], ['bidi isolate', '\u2066abc'],
		['tag character', 'a\u{e0041}'], ['private use', 'a\ue000']
	]) {
		const response = await new Browser(base).request('POST', `${created.path}/guest/join`, { body: { invite: created.guestInvite, name: raw } });
		assertError(response, 400, 'invalid_name');
		assert.ok(label);
	}
	const first = new Browser(base);
	await first.joinAs(created.path, created.guestInvite, 'José');
	for (const raw of ['Jose', 'JOSÉ', 'Jose\u0301', 'josé', 'Ｊosé', 'J.o.s.é']) {
		assertError(await new Browser(base).request('POST', `${created.path}/guest/join`, { body: { invite: created.guestInvite, name: raw } }), 409, 'name_taken');
	}
	assert.equal((await new Browser(base).joinAs(created.path, created.guestInvite, 'Josephine')).guest.name, 'Josephine');
	for (const raw of ['Host DJ', 'The Host', 'Ghost', 'Systematic']) {
		assert.equal((await new Browser(base).joinAs(created.path, created.guestInvite, raw)).guest.name, raw);
	}
});

// 13. The remembered device: mint, one-tap join, name change, forget me, no oracle.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const first = await createGuestRoom(host);
	const second = await createGuestRoom(host);

	const sam = new Browser(base);
	const joined = await sam.joinAs(first.path, first.guestInvite, 'Sam');
	assert.equal(joined.guest.remembered, true);
	const cookie = sam.rawSetCookie.find((raw) => raw.startsWith(`${IDENTITY_COOKIE}=`));
	assert.ok(cookie, 'the first join sets the identity cookie');
	for (const attribute of ['Path=/', 'HttpOnly', 'SameSite=Lax', 'Secure', `Max-Age=${180 * 24 * 3600}`]) {
		assert.ok(cookie.includes(attribute), `${attribute} in ${cookie}`);
	}
	assert.ok(!/Domain=/i.test(cookie));
	const identity = sam.cookies.get(IDENTITY_COOKIE);
	assert.match(identity, /^[A-Za-z0-9_-]{43}$/);
	assert.ok(identity !== sam.cookies.get(GUEST_COOKIE) && identity !== first.guestInvite);

	// GET identity: the name and nothing else.
	const device = () => {
		const browser = new Browser(base);
		browser.cookies.set(IDENTITY_COOKIE, identity);
		return browser;
	};
	const read = await device().request('GET', '/api/v1/party/guest/identity');
	assert.equal(read.status, 200);
	assert.deepEqual(read.json, { name: 'Sam' });
	assert.equal(read.headers.get('cache-control'), 'private, no-store');

	// One tap in another room, with no name; no second identity is minted.
	const tap = device();
	const tapped = await tap.request('POST', `${second.path}/guest/join`, { body: { invite: second.guestInvite } });
	assert.equal(tapped.status, 200, tapped.text);
	assert.equal(tapped.json.guest.name, 'Sam');
	assert.equal(tapped.json.guest.remembered, true);
	assert.equal(tap.cookies.get(IDENTITY_COOKIE), identity);
	// An empty name is an omitted name; with no identity it is a 400 whatever the invite.
	assert.equal((await device().request('POST', `${first.path}/guest/join`, { body: { invite: first.guestInvite, name: '' } })).status, 200);
	for (const invite of [first.guestInvite, 'pg_wrong']) {
		assertError(await new Browser(base).request('POST', `${first.path}/guest/join`, { body: { invite } }), 400, 'invalid_name');
	}

	// "Not you? Change name": the next join renames the remembered identity and
	// the other live seat; an identity holds one seat per room.
	const renamer = device();
	const renamed = await renamer.request('POST', `${first.path}/guest/join`, { body: { invite: first.guestInvite, name: 'Samantha' } });
	assert.equal(renamed.status, 200);
	assert.equal(renamed.json.guest.name, 'Samantha');
	assert.deepEqual((await device().request('GET', '/api/v1/party/guest/identity')).json, { name: 'Samantha' });
	assertError(await sam.request('GET', `${first.path}/guest`), 401, 'guest_session_expired');
	assert.equal((await host.request('GET', first.path)).json.guest.joined, 1);
	assert.ok((await tap.request('GET', `${second.path}/guest`)).json.members.some((member) => member.name === 'Samantha'));

	// PUT renames everywhere; a collision changes nothing; Origin is required.
	const lee = await new Browser(base).joinAs(first.path, first.guestInvite, 'Lee');
	assert.ok(lee);
	assertError(await renamer.request('PUT', '/api/v1/party/guest/identity', { body: { name: 'lee' } }), 409, 'name_taken');
	assertError(await renamer.request('PUT', '/api/v1/party/guest/identity', { body: { name: 'Ｈost' } }), 409, 'name_taken');
	assertError(await renamer.request('PUT', '/api/v1/party/guest/identity', { body: { name: 'bad\nname' } }), 400, 'invalid_name');
	assertError(await renamer.request('PUT', '/api/v1/party/guest/identity', { body: { name: 'Z' }, origin: 'https://evil.example' }), 403, 'forbidden');
	assertError(await new Browser(base).request('PUT', '/api/v1/party/guest/identity', { body: { name: 'Z' } }), 404, 'not_found');
	assert.deepEqual((await renamer.request('PUT', '/api/v1/party/guest/identity', { body: { name: 'Pat' } })).json, { name: 'Pat' });
	assert.deepEqual((await device().request('GET', '/api/v1/party/guest/identity')).json, { name: 'Pat' });

	// One answer for a missing, malformed, unknown and room-cookie "identity"; says nothing about any room.
	const missing = await new Browser(base).request('GET', '/api/v1/party/guest/identity');
	assertError(missing, 404, 'not_found');
	for (const value of ['x', 'a'.repeat(42), 'a'.repeat(44), 'A'.repeat(43), 'é'.repeat(22), sam.cookies.get(GUEST_COOKIE)]) {
		const browser = new Browser(base);
		browser.cookies.set(IDENTITY_COOKIE, encodeURIComponent(value));
		const answer = await browser.request('GET', '/api/v1/party/guest/identity');
		assert.equal(answer.status, 404);
		assert.deepEqual(answer.json, missing.json);
	}

	// Forget me: Origin required, idempotent, closes this identity's seats everywhere.
	const forget = device();
	assertError(await forget.request('DELETE', '/api/v1/party/guest/identity', { origin: 'https://evil.example' }), 403, 'forbidden');
	assert.equal((await forget.request('DELETE', '/api/v1/party/guest/identity')).status, 204);
	assert.ok(forget.rawSetCookie.some((raw) => raw.startsWith(`${IDENTITY_COOKIE}=;`) && /Max-Age=0/i.test(raw)));
	assertError(await renamer.request('GET', `${first.path}/guest`), 401, 'guest_session_expired');
	assertError(await tap.request('GET', `${second.path}/guest`), 401, 'guest_session_expired');
	assertError(await device().request('GET', '/api/v1/party/guest/identity'), 404, 'not_found');
	for (const who of [device(), new Browser(base)]) {
		assert.equal((await who.request('DELETE', '/api/v1/party/guest/identity')).status, 204);
	}
	// The host still has the record of who came.
	const list = (await host.request('GET', `${first.path}/joined`)).json;
	assert.ok(list.joined.some((person) => person.kind === 'guest' && person.name === 'Pat' && !person.present));
});

// 14. Visibility: switching, no-ops, members through the public link, bans that persist.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB, userC }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const third = await new Browser(base).login(userC);
	const made = await host.request('POST', ROOMS);
	const path = `${ROOMS}/${made.json.room.id}`;
	await other.request('POST', `${path}/join`, { body: { invite: made.json.invite } });

	// Going public needs the acknowledgement and a sane lifetime; only the host.
	assertError(await host.request('PUT', `${path}/settings`, { body: { visibility: 'public' } }), 400, 'guest_ack_required');
	assertError(await host.request('PUT', `${path}/settings`, { body: { visibility: 'public', guestAcknowledgement: true, guestLinkMinutes: 14 } }), 400, 'invalid_request');
	assertError(await host.request('PUT', `${path}/settings`, { body: { visibility: 'everyone' } }), 400, 'invalid_request');
	assertError(await host.request('PUT', `${path}/settings`, { body: { guestLinkMinutes: 30 } }), 400, 'invalid_request');
	assertError(await other.request('PUT', `${path}/settings`, { body: { visibility: 'public', guestAcknowledgement: true } }), 403, 'forbidden');
	assert.equal((await host.request('GET', path)).json.visibility, 'private');

	// Visibility alone needs no revision; a stale one is ignored.
	const before = (await host.request('GET', path)).json.revision;
	const publicRoom = await host.request('PUT', `${path}/settings`, {
		body: { visibility: 'public', guestAcknowledgement: true, guestLinkMinutes: 30, revision: 0 }
	});
	assert.equal(publicRoom.status, 200, publicRoom.text);
	assert.equal(publicRoom.json.visibility, 'public');
	assert.equal(publicRoom.json.name, 'Listening room');
	assert.ok(publicRoom.json.revision > before);
	assert.ok(publicRoom.json.guestInvite.startsWith('pg_'));
	assert.ok(publicRoom.json.guestUrl.endsWith(`#${publicRoom.json.guestInvite}`));
	assert.ok(Date.parse(publicRoom.json.guestExpiresAt) - Date.now() <= 30 * 60000);
	assert.ok(!(await host.request('GET', path)).text.includes(publicRoom.json.guestInvite.slice(3)));
	// Setting what it already is: a no-op 200 with no new link.
	const noop = await host.request('PUT', `${path}/settings`, { body: { visibility: 'public' } });
	assert.equal(noop.status, 200);
	assert.ok(!('guestInvite' in noop.json));
	assert.equal(noop.json.revision, publicRoom.json.revision);
	assertError(await host.request('PUT', `${path}/settings`, { body: { visibility: 'private', name: 'X' } }), 400, 'invalid_request');
	assertError(await host.request('PUT', `${path}/settings`, { body: { visibility: 'private', name: 'X', revision: 0 } }), 409, 'conflict');

	// A guest joins through the link; so does a signed-in user, as a member.
	const ann = new Browser(base);
	await ann.joinAs(path, publicRoom.json.guestInvite, 'Ann');
	const viaLink = await third.request('POST', `${path}/join`, { body: { invite: publicRoom.json.guestInvite } });
	assert.equal(viaLink.status, 200, viaLink.text);
	assert.ok(viaLink.json.members.some((member) => member.name === 'Demo C' && member.kind === 'member'));
	assert.equal((await host.request('GET', path)).json.guest.joined, 1, 'a signed-in member is not a guest');
	// The member invite is no guest credential, and the public link ends with the room.
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: made.json.invite, name: 'Zed' } }), 404, 'not_found');

	// Public -> private ends every guest session at once; members, including the
	// one who came through the link, stay.
	const stream = events(ann, `${path}/guest/events`);
	await stream.ready;
	const revision = (await host.request('GET', path)).json.revision;
	const back = await host.request('PUT', `${path}/settings`, { body: { visibility: 'private', name: 'Garden', revision } });
	assert.equal(back.status, 200);
	assert.ok(!('guestInvite' in back.json));
	assert.equal(back.json.visibility, 'private');
	assert.equal(back.json.name, 'Garden');
	assert.ok(!('guest' in back.json));
	await closesWithin(stream, 'guest stream after going private');
	assertError(await ann.request('GET', `${path}/guest`), 401, 'guest_session_expired');
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: publicRoom.json.guestInvite, name: 'Bo' } }), 404, 'not_found');
	assertError(await new Browser(base).login(userC).then((late) => late.request('POST', `${path}/join`, { body: { invite: publicRoom.json.guestInvite } })), 404, 'not_found');
	assert.equal((await third.request('GET', path)).status, 200, 'a member who came through the link stays');
	assert.equal(back.json.members.filter((member) => member.kind === 'guest').length, 0);

	// A new public period: a fresh link, the old one dead, the name kept (it was set by hand).
	const again = await host.request('PUT', `${path}/settings`, { body: { visibility: 'public', guestAcknowledgement: true } });
	assert.equal(again.status, 200);
	assert.notEqual(again.json.guestInvite, publicRoom.json.guestInvite);
	assert.equal(again.json.name, 'Garden');
	assertError(await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: publicRoom.json.guestInvite, name: 'Bo' } }), 404, 'not_found');

	// A guest banned while public stays banned when the room is public again.
	const bo = new Browser(base);
	const boJoin = await bo.joinAs(path, again.json.guestInvite, 'Bo');
	assert.equal((await host.request('DELETE', `${path}/members/${boJoin.guest.memberId}`, { body: {} })).status, 204);
	assert.equal((await host.request('DELETE', `${path}/guest`)).status, 204);
	const third2 = await host.request('POST', `${path}/guest`, { body: { guestAcknowledgement: true } });
	assert.equal(third2.status, 201);
	assertError(await bo.request('POST', `${path}/guest/join`, { body: { invite: third2.json.guestInvite } }), 404, 'not_found');
	await new Browser(base).joinAs(path, third2.json.guestInvite, 'Cy');
});

// 15. The joined list, bans on the identity, bans on accounts, profile names.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	await other.request('POST', `${path}/join`, { body: { invite: created.invite } });
	const ann = new Browser(base);
	const annJoin = await ann.joinAs(path, created.guestInvite, 'Ann');

	// The list: host only, shaped as the contract says.
	assertError(await other.request('GET', `${path}/joined`), 403, 'forbidden');
	assertError(await new Browser(base).request('GET', `${path}/joined`), 401, 'unauthenticated');
	assertError(await ann.request('GET', `${path}/joined`), 401, 'unauthenticated');
	const list = (await host.request('GET', `${path}/joined`)).json;
	assert.deepEqual(keys(list), ['joined', 'revision']);
	assert.deepEqual(keys(list.joined[0]), [
		'firstJoinedAt', 'host', 'id', 'kind', 'lastSeenAt', 'memberId', 'name', 'online', 'present', 'removed'
	]);
	assert.deepEqual(list.joined.map((person) => [person.kind, person.name, person.present, person.removed]), [
		['member', 'Demo A', true, false], ['member', 'Demo B', true, false], ['guest', 'Ann', true, false]
	]);
	assert.equal(list.joined[0].host, true);
	for (const secret of [host.member.user.id, other.member.user.id, created.invite, created.guestInvite, ann.cookies.get(GUEST_COOKIE), ann.cookies.get(IDENTITY_COOKIE)]) {
		assert.ok(!JSON.stringify(list).includes(secret), 'the joined list leaks a secret');
	}

	// Remove and bar the guest: a fresh room cookie with the same identity still fails.
	assert.equal((await host.request('DELETE', `${path}/members/${annJoin.guest.memberId}`, { body: {} })).status, 204);
	const device = new Browser(base);
	device.cookies.set(IDENTITY_COOKIE, ann.cookies.get(IDENTITY_COOKIE));
	for (const body of [{ invite: created.guestInvite, name: 'Ann' }, { invite: created.guestInvite }]) {
		assertError(await device.request('POST', `${path}/guest/join`, { body }), 404, 'not_found');
	}
	const wrong = await new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: 'pg_nope', name: 'Zed' } });
	assert.deepEqual((await device.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name: 'Zed' } })).json, wrong.json);
	assert.equal((await device.request('GET', '/api/v1/party/guest/identity')).status, 200, 'the identity route reveals no ban');
	const removed = (await host.request('GET', `${path}/joined`)).json.joined.find((person) => person.name === 'Ann');
	assert.deepEqual([removed.present, removed.removed, removed.memberId], [false, true, null]);

	// Lift the ban: no revision, 404 for an unknown person, 409 for one who is not barred.
	assertError(await host.request('DELETE', `${path}/joined/jn_unknown/ban`), 404, 'not_found');
	assertError(await host.request('DELETE', `${path}/joined/${list.joined[0].id}/ban`), 409, 'conflict');
	assertError(await other.request('DELETE', `${path}/joined/${removed.id}/ban`), 403, 'forbidden');
	assert.equal((await host.request('DELETE', `${path}/joined/${removed.id}/ban`)).status, 204);
	// Unbanning clears every key the ban was held under, including the
	// guest-end ring entry for the removed seat's room cookie: the very same
	// browser (identity cookie and that original room cookie) now gets the
	// generic session answer with no reason — like a cookie never issued —
	// and rejoins from that same jar.
	const sameJar = new Browser(base);
	sameJar.cookies.set(IDENTITY_COOKIE, ann.cookies.get(IDENTITY_COOKIE));
	sameJar.cookies.set(GUEST_COOKIE, ann.cookies.get(GUEST_COOKIE));
	assertGuestEnd(await sameJar.request('GET', `${path}/guest/session`), 401, 'guest_session_expired', null);
	const annBack = await ann.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite } });
	assert.equal(annBack.status, 200, annBack.text);
	assert.equal(annBack.json.guest.name, 'Ann');
	assertError(await host.request('DELETE', `${path}/joined/${removed.id}/ban`), 409, 'conflict');
	const back = await device.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite } });
	assert.equal(back.status, 200, back.text);
	assert.equal(back.json.guest.name, 'Ann');
	assert.equal((await host.request('GET', `${path}/joined`)).json.joined.filter((person) => person.name === 'Ann').length, 1);

	// A removed member is barred by account: a fresh sign-in of that account is refused too.
	const otherId = (await host.request('GET', path)).json.members.find((member) => member.name === 'Demo B').id;
	assert.equal((await host.request('DELETE', `${path}/members/${otherId}`, { body: {} })).status, 204);
	assertError(await other.request('GET', path), 404, 'not_found');
	assertError(await other.request('POST', `${path}/join`, { body: { invite: created.invite } }), 404, 'not_found');
	const fresh = await new Browser(base).login(userB);
	assertError(await fresh.request('POST', `${path}/join`, { body: { invite: created.invite } }), 404, 'not_found');
	assertError(await fresh.request('POST', `${path}/join`, { body: { invite: created.guestInvite } }), 404, 'not_found');
	const barred = (await host.request('GET', `${path}/joined`)).json.joined.find((person) => person.name === 'Demo B');
	assert.deepEqual([barred.kind, barred.removed, barred.present], ['member', true, false]);
	await host.request('DELETE', `${path}/joined/${barred.id}/ban`);
	assert.equal((await fresh.request('POST', `${path}/join`, { body: { invite: created.invite } })).status, 200);
	// Removing the host's own other session does not bar the host.
	const hostSecond = await new Browser(base).login(userA);
	const secondSeat = await hostSecond.request('POST', `${path}/join`, { body: { invite: created.invite } });
	assert.equal((await host.request('DELETE', `${path}/members/${secondSeat.json.you}`, { body: {} })).status, 204);
	assert.equal((await host.request('GET', path)).status, 200);
	assert.equal((await hostSecond.request('POST', `${path}/join`, { body: { invite: created.invite } })).status, 200);
});

// 16. People are shown under their profile name, never the Jellyfin name while one exists.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const set = await host.request('PUT', '/api/v1/preferences/profile', { body: { displayName: 'Hostess' } });
	assert.equal(set.status, 200, set.text);
	const created = await createGuestRoom(host);
	assert.equal(created.room.members[0].name, 'Hostess');
	await other.request('POST', `${created.path}/join`, { body: { invite: created.invite } });
	const guest = new Browser(base);
	await guest.joinAs(created.path, created.guestInvite, 'Sam');
	const snapshot = await guest.request('GET', `${created.path}/guest`);
	assert.deepEqual(snapshot.json.members.map((member) => member.name), ['Hostess', 'Listener', 'Sam']);
	assert.ok(!snapshot.text.includes('Demo A') && !snapshot.text.includes('Demo B'), 'a Jellyfin name reached a guest');
	assert.ok(!(await host.request('GET', `${created.path}/joined`)).text.includes('Demo A'));
	// A guest may share a member's display name: guest names are compared with guests only.
	assert.equal((await new Browser(base).joinAs(created.path, created.guestInvite, 'Hostess')).guest.name, 'Hostess');
});

// 17. Names belong to the people in the room: leaving, forgetting and removal release
// them; a ban stays on the identity and cookie whatever name is chosen.
await withServer({ partyRateLimit: false }, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	const { path } = created;
	const attempt = (name) => new Browser(base).request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name } });

	const ann = new Browser(base);
	await ann.joinAs(path, created.guestInvite, 'Ann');
	assertError(await attempt('ANN'), 409, 'name_taken');
	assert.equal((await ann.request('DELETE', `${path}/guest/session`, { csrf: ann.csrf })).status, 204);
	assert.equal((await attempt('Ann')).status, 200, 'leaving releases the name');

	const cy = new Browser(base);
	await cy.joinAs(path, created.guestInvite, 'Cy');
	assertError(await attempt('cy'), 409, 'name_taken');
	assert.equal((await cy.request('DELETE', '/api/v1/party/guest/identity')).status, 204);
	assert.equal((await attempt('Cy')).status, 200, 'forget me releases the name');

	const dee = new Browser(base);
	const deeJoin = await dee.joinAs(path, created.guestInvite, 'Dee');
	assert.equal((await host.request('DELETE', `${path}/members/${deeJoin.guest.memberId}`, { body: {} })).status, 204);
	assert.equal((await attempt('Dee')).status, 200, 'a removed guest releases the name');
	const device = new Browser(base);
	device.cookies.set(IDENTITY_COOKIE, dee.cookies.get(IDENTITY_COOKIE));
	for (const name of ['Dee', 'Deedee', 'Fresh Name']) {
		assertError(await device.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name } }), 404, 'not_found');
		assertError(await dee.request('POST', `${path}/guest/join`, { body: { invite: created.guestInvite, name } }), 404, 'not_found');
	}
	const list = (await host.request('GET', `${path}/joined`)).json.joined.filter((person) => person.name === 'Dee');
	assert.deepEqual(list.map((person) => [person.present, person.removed]).sort(), [[false, true], [true, false]]);
});

// 18. Jam parity for guests: search behind opaque tokens, queue add/delete,
// playback control, the duplicate rule, membersCanAdd, CSRF/Origin and bans.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	assert.equal((await other.request('POST', `${path}/join`, { body: { invite: created.invite } })).status, 200);
	const guest = new Browser(base);
	const joined = await guest.joinAs(path, created.guestInvite, 'Sam');
	const freshGuest = async () => (await guest.request('GET', `${path}/guest`)).json;

	// Search validation and shape. Tokens are opaque; nothing names a track.
	assertError(await guest.request('GET', `${path}/guest/search?q=a`), 400, 'invalid_request');
	assertError(await guest.request('GET', `${path}/guest/search?q=${'x'.repeat(81)}`), 400, 'invalid_request');
	assertError(await guest.request('GET', `${path}/guest/search?q=glass&limit=0`), 400, 'invalid_request');
	assertError(await guest.request('GET', `${path}/guest/search?q=glass&limit=abc`), 400, 'invalid_request');
	assertError(await host.request('GET', `${path}/guest/search?q=glass`), 401, 'guest_session_expired');
	const search = await guest.request('GET', `${path}/guest/search?q=glass&limit=20`);
	assert.equal(search.status, 200, search.text);
	assert.ok(search.json.items.length >= 1, search.text);
	for (const item of search.json.items) {
		assert.deepEqual(keys(item), ['album', 'artist', 'durationMs', 'title', 'token']);
		assert.ok(item.token.startsWith('gt_'));
	}
	for (const secret of ['trk-', 'jf-', '"trackId"', '"albumId"', '"artistId"']) {
		assert.ok(!search.text.includes(secret), `guest search leaks ${secret}`);
	}
	const clamped = await guest.request('GET', `${path}/guest/search?q=glass&limit=100`);
	assert.equal(clamped.status, 200);
	assert.ok(clamped.json.items.length <= 20);
	const token = search.json.items[0].token;

	// Queue add: CSRF and Origin gate it, an unknown token is the generic 404,
	// and a stale revision conflicts before anything lands.
	let view = await freshGuest();
	assertError(await guest.request('POST', `${path}/guest/queue`, {
		body: { token, revision: view.revision }, csrf: ''
	}), 403, 'forbidden');
	assertError(await guest.request('POST', `${path}/guest/queue`, {
		body: { token, revision: view.revision }, origin: 'https://evil.example'
	}), 403, 'forbidden');
	assertError(await guest.request('POST', `${path}/guest/queue`, {
		body: { token: 'gt_nope', revision: view.revision }
	}), 404, 'not_found');
	assertError(await guest.request('POST', `${path}/guest/queue`, {
		body: { token, revision: view.revision - 1 }
	}), 409, 'conflict');
	const added = await guest.request('POST', `${path}/guest/queue`, { body: { token, revision: view.revision } });
	assert.equal(added.status, 200, added.text);
	assert.equal(added.json.entries.length, 1);
	assert.equal(added.json.entries[0].title, search.json.items[0].title);
	const hostView = (await host.request('GET', path)).json;
	assert.equal(hostView.entries[0].addedBy, joined.guest.memberId);
	assert.equal(hostView.entries[0].addedByName, 'Sam');
	const guestEntry = added.json.entries[0].id;

	// The duplicate rule applies to guests.
	view = await freshGuest();
	const duplicate = await guest.request('POST', `${path}/guest/queue`, { body: { token, revision: view.revision } });
	assertError(duplicate, 409, 'already_queued');
	assert.equal(duplicate.json.error.field, 'token');

	// membersCanAdd=false blocks guests as well as members.
	const closed = await host.request('PUT', `${path}/settings`, {
		body: { revision: (await host.request('GET', path)).json.revision, membersCanAdd: false }
	});
	assert.equal(closed.status, 200);
	assertError(await guest.request('POST', `${path}/guest/queue`, {
		body: { token, revision: (await freshGuest()).revision }
	}), 403, 'forbidden');
	assert.equal((await host.request('PUT', `${path}/settings`, {
		body: { revision: (await host.request('GET', path)).json.revision, membersCanAdd: true }
	})).status, 200);

	// Delete: own entries only. The host's entry is forbidden, unknown is 404.
	const hostAdded = await host.request('POST', `${path}/queue`, {
		body: { trackId: 'trk-102', revision: (await host.request('GET', path)).json.revision }
	});
	assert.equal(hostAdded.status, 200, hostAdded.text);
	view = await freshGuest();
	assertError(await guest.request('DELETE', `${path}/guest/queue/${hostAdded.json.entries[1].id}`, {
		body: { revision: view.revision }
	}), 403, 'forbidden');
	assertError(await guest.request('DELETE', `${path}/guest/queue/entry_nope`, {
		body: { revision: view.revision }
	}), 404, 'not_found');
	const deleted = await guest.request('DELETE', `${path}/guest/queue/${guestEntry}`, { body: { revision: view.revision } });
	assert.equal(deleted.status, 200, deleted.text);
	assert.equal(deleted.json.entries.some((entry) => entry.id === guestEntry), false);

	// Playback parity: play, pause, skip, ended hint, and the error shapes.
	const entries = (await host.request('GET', path)).json.entries.map((entry) => entry.id);
	assert.ok(entries.length >= 1);
	view = await freshGuest();
	const played = await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: entries[0], playing: true, positionMs: 100, revision: view.revision }
	});
	assert.equal(played.status, 200, played.text);
	assert.equal(played.json.playback.entryId, entries[0]);
	assert.equal(played.json.playback.playing, true);
	// The guest cannot delete the current entry, even one it added itself
	// earlier (here the host's entry is current, so both rules forbid it).
	assertError(await guest.request('DELETE', `${path}/guest/queue/${entries[0]}`, {
		body: { revision: played.json.revision }
	}), 403, 'forbidden');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: entries[0], playing: false, positionMs: 0, revision: played.json.revision - 1 }
	}), 409, 'conflict');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: 'entry_nope', playing: true, positionMs: 0, revision: played.json.revision }
	}), 404, 'not_found');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: null, playing: true, positionMs: 0, revision: played.json.revision }
	}), 400, 'invalid_request');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: entries[0], playing: false, positionMs: 0, revision: played.json.revision }, csrf: ''
	}), 403, 'forbidden');
	// Ended on a non-current entry conflicts; on the current one it advances
	// (here: end of the queue, paused at the entry's end).
	if (entries.length > 1) {
		assertError(await guest.request('PUT', `${path}/guest/playback`, {
			body: { entryId: entries[1], playing: true, positionMs: 0, ended: true, revision: played.json.revision }
		}), 409, 'conflict');
	}
	const ended = await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: entries[0], playing: true, positionMs: 0, ended: true, revision: played.json.revision }
	});
	assert.equal(ended.status, 200, ended.text);
	if (entries.length > 1) {
		assert.equal(ended.json.playback.entryId, entries[1]);
		assert.equal(ended.json.playback.playing, true);
	} else {
		assert.equal(ended.json.playback.entryId, entries[0]);
		assert.equal(ended.json.playback.playing, false);
	}
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: null, playing: false, positionMs: 0, ended: true, revision: ended.json.revision }
	}), 400, 'invalid_request');
});

// 19. The server advances the queue itself: a member (not only the host) may
// write playback, and a playing room moves on at the entry's end with no
// client reporting "ended". Position at the duration arms an immediate
// advance, which the next snapshot observes.
await withServer({ partyRateLimit: false }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const other = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	assert.equal((await other.request('POST', `${path}/join`, { body: { invite: created.invite } })).status, 200);
	const guest = new Browser(base);
	await guest.joinAs(path, created.guestInvite, 'Sam');
	const trackId = 'trk-101';
	const trackResponse = await host.request('GET', `/api/v1/tracks/${trackId}`);
	assert.equal(trackResponse.status, 200, trackResponse.text);
	const duration = trackResponse.json.durationMs;
	let revision = (await host.request('GET', path)).json.revision;
	for (const id of ['trk-101', 'trk-102']) {
		const added = await host.request('POST', `${path}/queue`, { body: { trackId: id, revision } });
		assert.equal(added.status, 200, added.text);
		revision = added.json.revision;
	}
	const entries = (await host.request('GET', path)).json.entries.map((entry) => entry.id);

	// A non-host member writes playback (Jam), positioned at the very end.
	const seeking = await other.request('PUT', `${path}/playback`, {
		body: { entryId: entries[0], playing: true, positionMs: duration, revision }
	});
	assert.equal(seeking.status, 200, seeking.text);

	// The server advances on its own: within a moment the room is on the
	// next entry at position 0, still playing, with no client write.
	const deadline = Date.now() + 3000;
	let advanced = null;
	while (Date.now() < deadline) {
		const view = (await guest.request('GET', `${path}/guest`)).json;
		if (view.playback.entryId === entries[1] && view.playback.playing && view.playback.positionMs === 0) {
			advanced = view;
			break;
		}
		await sleep(25);
	}
	assert.ok(advanced, 'room did not auto-advance at the entry end');
	assert.ok(advanced.revision > seeking.json.revision, 'auto-advance bumps the revision');

	// A paused room does not advance: pause at the end, wait, still paused.
	const paused = await other.request('PUT', `${path}/playback`, {
		body: { entryId: entries[1], playing: false, positionMs: duration, revision: advanced.revision }
	});
	assert.equal(paused.status, 200, paused.text);
	await sleep(300);
	const still = (await guest.request('GET', `${path}/guest`)).json;
	assert.equal(still.playback.entryId, entries[1]);
	assert.equal(still.playback.playing, false);
	assert.equal(still.revision, paused.json.revision);

	// Resume by the guest with an ended hint at the last entry: the queue
	// ends, paused at its end position.
	const ended = await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: entries[1], playing: true, positionMs: duration, ended: true, revision: still.revision }
	});
	assert.equal(ended.status, 200, ended.text);
	assert.equal(ended.json.playback.entryId, entries[1]);
	assert.equal(ended.json.playback.playing, false);
});

// 20. Guest search is rate limited per guest session (30/min) with
// Retry-After, on a limiter-live server.
await withServer({}, async ({ base, userA }) => {
	const host = await new Browser(base).login(userA);
	const created = await createGuestRoom(host);
	const guest = new Browser(base);
	await guest.joinAs(created.path, created.guestInvite, 'Sam');
	for (let attempt = 0; attempt < 30; attempt += 1) {
		assert.equal((await guest.request('GET', `${created.path}/guest/search?q=glass`)).status, 200);
	}
	const limited = await guest.request('GET', `${created.path}/guest/search?q=glass`);
	assertError(limited, 429, 'rate_limited');
	assert.equal(limited.headers.get('retry-after'), '10');
});

// 21. Atomic create seeding, member play context privacy and radio seeds.
await withServer({ partyRateLimit: false, partyRadioEnabled: true }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const created = await host.request('POST', ROOMS, {
		body: {
			name: 'Seeded',
			visibility: 'public',
			guestAcknowledgement: true,
			queue: {
				trackIds: ['trk-101', 'trk-102', 'trk-101'],
				currentIndex: 1,
				positionMs: 1200,
				playing: true,
				context: { kind: 'playlist', id: 'pl-1', title: 'Road mix', href: '/playlist/pl-1' }
			}
		}
	});
	assert.equal(created.status, 201, created.text);
	const room = created.json.room;
	assert.equal(room.entries.length, 3);
	assert.notEqual(room.entries[0].id, room.entries[1].id);
	assert.notEqual(room.entries[1].id, room.entries[2].id);
	for (const [index, entry] of room.entries.entries()) {
		assert.equal(entry.track?.id, index === 1 ? 'trk-102' : 'trk-101');
		assert.equal(entry.addedBy, room.you);
		assert.equal(entry.addedByName, 'Demo A');
	}
	assert.deepEqual(room.context, { kind: 'playlist', id: 'pl-1', title: 'Road mix', href: '/playlist/pl-1' });
	assert.equal(room.playback.entryId, room.entries[1].id);
	assert.equal(room.playback.playing, true);
	assert.equal(room.settings.membersCanControl, true);
	assert.equal(room.limits.entries, 500);

	// Invalid seeds create nothing.
	const path = `${ROOMS}/${room.id}`;
	assertError(await host.request('POST', ROOMS, {
		body: { queue: { trackIds: ['trk_nope'] } }
	}), 404, 'not_found');
	assertError(await host.request('POST', ROOMS, {
		body: { queue: { trackIds: Array.from({ length: 501 }, () => 'trk-101') } }
	}), 400, 'invalid_request');
	assertError(await host.request('POST', ROOMS, {
		body: { queue: { trackIds: ['trk-101'], currentIndex: 2 } }
	}), 400, 'invalid_range');
	assertError(await host.request('POST', ROOMS, {
		body: { queue: { trackIds: ['trk-101'], currentIndex: null, playing: true } }
	}), 400, 'invalid_request');
	// A second room still fits because the failed seeds created none.
	const second = await host.request('POST', ROOMS, {
		body: {
			visibility: 'public',
			guestAcknowledgement: true,
			source: 'radio',
			queue: {
				trackIds: ['trk-101'], currentIndex: 0, playing: true, positionMs: 2500,
				context: { kind: 'album', title: 'Radio', href: 'https://evil.example/x' }
			}
		}
	});
	assert.equal(second.status, 201, second.text);
	assert.equal(second.json.room.source, 'radio');
	assert.equal(second.json.room.playback.playing, false);
	assert.equal(second.json.room.playback.entryId, second.json.room.entries[0].id);
	assert.equal(second.json.room.playback.positionMs, 2500);
	assert.deepEqual(second.json.room.context, { kind: 'album', id: '', title: 'Radio', href: '' });

	// Guests see permissions but never the member context.
	const member = await new Browser(base).login(userB);
	assert.equal((await member.request('POST', `${path}/join`, {
		body: { invite: created.json.invite }
	})).status, 200);
	const guest = new Browser(base);
	await guest.joinAs(path, created.json.guestInvite, 'Sam');
	const guestSnapshot = await guest.request('GET', `${path}/guest`);
	assert.equal(guestSnapshot.status, 200);
	assert.equal('context' in guestSnapshot.json, false);
	assert.deepEqual(guestSnapshot.json.permissions, { add: true, controlPlayback: true });
	assert.deepEqual(guestSnapshot.json.limits, { members: 8, guests: 6, entries: 500 });
	const radioGuest = new Browser(base);
	await radioGuest.joinAs(`${ROOMS}/${second.json.room.id}`, second.json.guestInvite, 'Kim');
	const radioView = (await radioGuest.request('GET', `${ROOMS}/${second.json.room.id}/guest`)).json;
	assert.equal(radioView.source, 'radio');
	assert.equal(radioView.radioListeningAllowed, false);
	assert.equal(radioView.guestAudio.enabled, false);
});

// 22. Queue batches, membersCanControl, atomic failures and radio switches.
await withServer({ partyRateLimit: false, partyRadioEnabled: true }, async ({ base, userA, userB }) => {
	const host = await new Browser(base).login(userA);
	const member = await new Browser(base).login(userB);
	const created = await createGuestRoom(host);
	const { path } = created;
	assert.equal((await member.request('POST', `${path}/join`, {
		body: { invite: created.invite }
	})).status, 200);
	const guest = new Browser(base);
	await guest.joinAs(path, created.guestInvite, 'Sam');
	let room = (await host.request('GET', path)).json;
	const batch = async (who, body, status = 200) => {
		const response = await who.request('POST', `${path}/queue/batch`, {
			body: { revision: room.revision, ...body }
		});
		assert.equal(response.status, status, response.text);
		if (status === 200) room = response.json;
		return response;
	};

	let replace = await batch(host, {
		mode: 'replace',
		trackIds: ['trk-101', 'trk-102'],
		currentIndex: 0,
		positionMs: 250,
		playing: true,
		context: { kind: 'album', id: 'alb-1', title: 'Album', href: '/album/alb-1' }
	});
	assert.equal(room.entries.length, 2);
	assert.equal(room.entries[0].track.id, 'trk-101');
	assert.equal(room.entries[1].track.id, 'trk-102');
	assert.equal(room.playback.entryId, room.entries[0].id);
	assert.equal(room.playback.playing, true);
	assert.equal(room.playback.positionMs, 250);
	assert.deepEqual(room.context, { kind: 'album', id: 'alb-1', title: 'Album', href: '/album/alb-1' });
	assert.equal(replace.json.revision, room.revision);

	await batch(member, { mode: 'append', trackIds: ['trk-103'] });
	assert.equal(room.entries.length, 3);
	assert.equal(room.entries[2].track.id, 'trk-103');
	assert.equal(room.entries[2].addedByName, 'Demo B');
	assert.equal(room.context.kind, 'album');
	const currentId = room.playback.entryId;
	await batch(member, {
		mode: 'next',
		trackIds: ['trk-101'],
		context: { kind: 'queue', title: 'Queue', href: '/queue' }
	});
	assert.equal(room.entries.length, 4);
	assert.equal(room.entries[1].track.id, 'trk-101');
	assert.equal(room.playback.entryId, currentId);
	assert.deepEqual(room.context, { kind: 'queue', id: '', title: 'Queue', href: '/queue' });

	const beforeFailure = room;
	assertError(await member.request('POST', `${path}/queue/batch`, {
		body: { revision: room.revision, mode: 'append', trackIds: ['trk-102', 'trk_nope'] }
	}), 404, 'not_found');
	assert.equal((await host.request('GET', path)).json.revision, beforeFailure.revision);
	assert.equal((await host.request('GET', path)).json.entries.length, beforeFailure.entries.length);

	// membersCanControl off blocks member/guest playback and member replace,
	// while append (membersCanAdd still on) and the host remain allowed.
	room = (await host.request('PUT', `${path}/settings`, {
		body: { revision: room.revision, membersCanControl: false }
	})).json;
	assert.equal(room.settings.membersCanControl, false);
	const guestView = (await guest.request('GET', `${path}/guest`)).json;
	assert.equal(guestView.permissions.controlPlayback, false);
	const entryId = room.entries[0].id;
	assertError(await member.request('PUT', `${path}/playback`, {
		body: { entryId: 'entry_missing', playing: true, positionMs: 0, revision: room.revision }
	}), 403, 'forbidden');
	assertError(await member.request('PUT', `${path}/playback`, {
		body: { entryId, playing: true, positionMs: 0, ended: true, revision: room.revision }
	}), 403, 'forbidden');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId: 'entry_missing', playing: true, positionMs: 0, revision: guestView.revision }
	}), 403, 'forbidden');
	assertError(await guest.request('PUT', `${path}/guest/playback`, {
		body: { entryId, playing: true, positionMs: 0, ended: true, revision: guestView.revision }
	}), 403, 'forbidden');
	await batch(member, { mode: 'replace', trackIds: ['trk-101'] }, 403);
	await batch(member, { mode: 'append', trackIds: ['trk-102'] });
	const hostPlay = await host.request('PUT', `${path}/playback`, {
		body: { entryId, playing: true, positionMs: 125, revision: room.revision }
	});
	assert.equal(hostPlay.status, 200, hostPlay.text);
	room = hostPlay.json;
	await batch(host, {
		mode: 'replace', trackIds: ['trk-101', 'trk-102'], currentIndex: 0, playing: false, positionMs: 0
	});
	assert.equal(room.context, null);

	room = (await host.request('PUT', `${path}/settings`, {
		body: { revision: room.revision, membersCanAdd: false }
	})).json;
	await batch(member, { mode: 'append', trackIds: ['trk-103'] }, 403);
	await batch(member, { mode: 'next', trackIds: ['trk-103'] }, 403);
	await batch(host, { mode: 'append', trackIds: ['trk-103'] });
	room = (await host.request('PUT', `${path}/settings`, {
		body: { revision: room.revision, membersCanAdd: true, membersCanControl: true }
	})).json;
	await batch(host, { mode: 'replace', trackIds: [] });
	assert.equal(room.entries.length, 0);
	assert.equal(room.playback.entryId, null);
	assert.equal(room.playback.playing, false);
	assert.equal(room.playback.positionMs, 0);
	assert.equal(room.context, null);

	// Radio source: any non-host batch conflicts; host replace can switch
	// atomically with source:'queue'.
	await batch(host, {
		mode: 'replace', trackIds: ['trk-101'], currentIndex: 0, playing: true, positionMs: 0
	});
	room = (await host.request('PUT', `${path}/settings`, {
		body: { revision: room.revision, source: 'radio' }
	})).json;
	await batch(member, { mode: 'append', trackIds: ['trk-102'] }, 409);
	await batch(host, { mode: 'replace', trackIds: ['trk-102'] }, 409);
	await batch(host, {
		mode: 'replace', trackIds: ['trk-102', 'trk-103'], currentIndex: 1,
		playing: true, positionMs: 0, source: 'queue'
	});
	assert.equal(room.source, 'queue');
	assert.equal(room.entries.length, 2);
	assert.equal(room.playback.entryId, room.entries[1].id);
	assert.equal(room.playback.playing, true);
	await batch(member, {
		mode: 'replace', trackIds: ['trk-101'], source: 'queue'
	}, 403);
});
