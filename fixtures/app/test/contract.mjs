import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { loadSeed } from '../seed.mjs';
import { createFixtureServer } from '../server.mjs';
import { CREDIT_ARTIST, JOINED_CREDIT, writeCreditSeed } from './credit-seed.mjs';
import './party-guest-contract.mjs';
import './devices-contract.mjs';

class Client {
	cookies = new Map();
	csrf = null;

	constructor(base) {
		this.base = base;
	}

	async request(method, path, { body, csrf = false, origin = true, range } = {}) {
		const headers = new Headers();
		if (body !== undefined) headers.set('Content-Type', 'application/json');
		if (origin) headers.set('Origin', this.base);
		if (range) headers.set('Range', range);
		if (csrf && this.csrf) headers.set('X-CSRF-Token', this.csrf);
		if (this.cookies.size > 0) {
			headers.set(
				'Cookie',
				[...this.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
			);
		}
		const response = await fetch(`${this.base}${path}`, {
			method,
			headers,
			body: body === undefined ? undefined : JSON.stringify(body),
			redirect: 'manual'
		});
		const rawCookies =
			typeof response.headers.getSetCookie === 'function'
				? response.headers.getSetCookie()
				: [];
		for (const raw of rawCookies) {
			const [pair] = raw.split(';');
			const index = pair.indexOf('=');
			const name = pair.slice(0, index).trim();
			const value = pair.slice(index + 1).trim();
			if (/Max-Age=0/i.test(raw)) this.cookies.delete(name);
			else this.cookies.set(name, value);
		}
		let json = null;
		const text = await response.text();
		if (text) {
			try {
				json = JSON.parse(text);
			} catch {
				json = text;
			}
		}
		return { status: response.status, headers: response.headers, json };
	}

	async login(user) {
		const response = await this.request('POST', '/api/v1/auth/password', {
			body: { username: user.username, password: user.password, deviceId: 'music-contract-device' }
		});
		assert.equal(response.status, 200, `login for ${user.id}`);
		const state = await this.request('GET', '/api/v1/auth/state');
		assert.equal(state.status, 200);
		assert.equal(state.json.authenticated, true);
		this.csrf = state.json.csrfToken;
		return state.json;
	}
}

const model = loadSeed();
const app = createFixtureServer(model);
const address = await app.listen(0, '127.0.0.1');
const base = `http://127.0.0.1:${address.port}`;
const [userA, userB] = model.users;
const SESSION_COOKIE = '__Host-music_session';
const QC_COOKIE = '__Host-music_qc';

const HOME_ITEM_KEYS = ['artUrl', 'id', 'subtitle', 'title', 'type'];
const RECOMMENDATION_KEYS = ['artUrl', 'id', 'reason', 'signals', 'subtitle', 'title', 'type'];

function assertIso(value, label) {
	assert.equal(typeof value, 'string', label);
	assert.ok(!Number.isNaN(Date.parse(value)), label);
}

function typeForId(model, itemId) {
	if (model.tracks.has(itemId)) return 'track';
	if (model.albums.has(itemId)) return 'album';
	if (model.artists.has(itemId)) return 'artist';
	if (model.genres.has(itemId)) return 'genre';
	return null;
}

function assertHomeItem(item) {
	assert.deepEqual(Object.keys(item).sort(), HOME_ITEM_KEYS);
	assert.ok(['album', 'track', 'artist', 'genre'].includes(item.type));
	assert.equal(typeof item.id, 'string');
	assert.equal(typeof item.title, 'string');
	assert.equal(typeof item.subtitle, 'string');
	assert.ok(item.artUrl === null || /^\/api\/v1\/art\//.test(item.artUrl));
}

function assertHome(home, scenario, model) {
	assertIso(home.generatedAt, 'generatedAt');
	assert.ok(Array.isArray(home.shelves) && home.shelves.length <= 7);
	if (scenario?.fallback) assert.deepEqual(home.fallback, scenario.fallback);

	const seen = new Set();
	for (const shelf of home.shelves) {
		assert.equal(typeof shelf.id, 'string');
		assert.equal(typeof shelf.kind, 'string');
		assert.equal(typeof shelf.title, 'string');
		assert.ok(shelf.reason === null || typeof shelf.reason === 'string');
		assert.ok(Array.isArray(shelf.signals));
		assert.equal(typeof shelf.dismissible, 'boolean');
		assert.ok(shelf.items.length >= 4 && shelf.items.length <= 24, `shelf ${shelf.id} size`);
		for (const item of shelf.items) {
			assertHomeItem(item);
			const key = `${item.type}:${item.id}`;
			assert.ok(!seen.has(key), `duplicate ${key} across Home`);
			seen.add(key);
		}
	}

	if (scenario?.continue === null) {
		assert.equal(home.continue, null);
	} else if (scenario?.continue) {
		const current = home.continue;
		assert.ok(current);
		assert.equal(current.type, 'track');
		assert.equal(current.trackId, scenario.continue.trackId);
		assert.equal(current.id, current.trackId);
		assert.equal(current.positionMs, scenario.continue.positionMs);
		assert.equal(current.durationMs, scenario.continue.durationMs);
		assert.ok(Object.prototype.hasOwnProperty.call(current, 'albumId'));
		assert.ok(current.albumId === null || typeof current.albumId === 'string');
		const track = model.tracks.get(current.trackId);
		assert.ok(track);
		assert.equal(current.albumId, track.albumId ?? null);
		assert.equal(current.title, track.title);
		assert.equal(typeof current.subtitle, 'string');
		assert.ok(current.artUrl === null || /^\/api\/v1\/art\//.test(current.artUrl));
		for (const key of ['albumId', 'title', 'subtitle', 'artUrl']) {
			if (Object.prototype.hasOwnProperty.call(scenario.continue, key)) {
				assert.deepEqual(current[key], scenario.continue[key]);
			}
		}
	} else {
		assert.ok(
			home.continue === null ||
				(home.continue.type === 'track' && typeof home.continue.trackId === 'string')
		);
	}

	// Scenario itemIds are the ordering prefix each shelf must start with;
	// shelves now fill up to 24 (state) or 16 (personal/genres) items. A
	// scenario shelf may be absent only when the wider earlier shelves already
	// rendered every one of its items (cross-shelf dedupe, earlier wins) —
	// on the 24-track canonical library recently_added takes them all.
	const expectedById = new Map(scenario.shelves.map((shelf) => [shelf.id, shelf]));
	const earlier = new Set();
	for (const shelf of home.shelves) {
		const expected = expectedById.get(shelf.id);
		assert.ok(expected, `unexpected shelf ${shelf.id}`);
		assert.equal(shelf.kind, expected.kind, `shelf ${shelf.id} kind`);
		assert.equal(shelf.reason, expected.reason, `shelf ${shelf.id} reason`);
		assert.equal(shelf.dismissible, expected.dismissible, `shelf ${shelf.id} dismissible`);
		assert.deepEqual(
			shelf.items.slice(0, expected.itemIds.length).map(({ type, id }) => `${type}:${id}`),
			expected.itemIds.map((id) => `${typeForId(model, id)}:${id}`),
			`shelf ${shelf.id} ordering prefix`
		);
		for (const item of shelf.items) earlier.add(`${item.type}:${item.id}`);
	}
	for (const expected of scenario.shelves) {
		if (home.shelves.some((shelf) => shelf.id === expected.id)) continue;
		for (const id of expected.itemIds) {
			assert.ok(
				earlier.has(`${typeForId(model, id)}:${id}`),
				`shelf ${expected.id} missing without dedupe cover for ${id}`
			);
		}
	}
}

function excludedForRecommendation(model, state, seed, excludeIds) {
	const excluded = new Set([seed.id, ...excludeIds]);
	for (const sibling of model.albums.get(seed.albumId)?.trackIds ?? []) excluded.add(sibling);
	const recentTracks = [];
	for (let index = state.history.length - 1; index >= 0 && recentTracks.length < 10; index -= 1) {
		const trackId = state.history[index].trackId;
		if (!recentTracks.includes(trackId)) recentTracks.push(trackId);
	}
	for (const trackId of recentTracks) excluded.add(trackId);
	return excluded;
}

function assertRecommendations(response, scenario, model, state, seed, excludeIds, limit) {
	assert.deepEqual(Object.keys(response).sort(), ['generatedAt', 'items']);
	assertIso(response.generatedAt, 'generatedAt');
	assert.ok(Array.isArray(response.items));
	assert.ok(response.items.length <= limit);
	const excluded = excludedForRecommendation(model, state, seed, excludeIds);
	const seen = new Set();
	for (const item of response.items) {
		assert.deepEqual(Object.keys(item).sort(), RECOMMENDATION_KEYS);
		assert.equal(item.type, 'track');
		assert.ok(model.tracks.has(item.id));
		assert.ok(!excluded.has(item.id), `excluded candidate ${item.id}`);
		assert.ok(!seen.has(item.id), `duplicate recommendation ${item.id}`);
		seen.add(item.id);
		assert.equal(typeof item.title, 'string');
		assert.equal(typeof item.subtitle, 'string');
		assert.equal(typeof item.reason, 'string');
		assert.ok(item.reason.length > 0);
		assert.ok(Array.isArray(item.signals));
		assert.ok(item.signals.every((signal) => typeof signal === 'string'));
		assert.ok(item.artUrl === null || /^\/api\/v1\/art\//.test(item.artUrl));
	}
	assert.deepEqual(response.items.map((item) => item.id), scenario.expect.itemIds);
	for (const item of response.items) assert.equal(item.reason, scenario.expect.reason);
}

function parityLookup(value, path) {
	let current = value;
	for (const part of path.split('.')) {
		if (Array.isArray(current)) {
			const index = Number(part);
			if (!Number.isInteger(index) || index < 0 || index >= current.length) return undefined;
			current = current[index];
			continue;
		}
		if (current === null || typeof current !== 'object' || !(part in current)) return undefined;
		current = current[part];
	}
	return current;
}

const PARITY_PLACEHOLDER = /\{([A-Za-z0-9_]+)\}/g;

// paritySubstitute expands {name} captures in paths, bodies, and expected
// values so a scenario can address runtime playlist and entry IDs.
function paritySubstitute(value, vars) {
	if (typeof value === 'string') {
		return value.replace(PARITY_PLACEHOLDER, (match, name) =>
			Object.hasOwn(vars, name) ? vars[name] : match
		);
	}
	if (Array.isArray(value)) return value.map((item) => paritySubstitute(item, vars));
	if (value && typeof value === 'object') {
		return Object.fromEntries(
			Object.entries(value).map(([key, item]) => [key, paritySubstitute(item, vars)])
		);
	}
	return value;
}

const parityTable = JSON.parse(
	readFileSync(new URL('./playlist-parity.json', import.meta.url), 'utf8')
);

async function runParity(client) {
	assert.ok(Array.isArray(parityTable.steps) && parityTable.steps.length > 0);
	const vars = {};
	for (const step of parityTable.steps) {
		const response = await client.request(
			step.method,
			paritySubstitute(step.path, vars),
			{
				csrf: step.method !== 'GET',
				body: step.body === undefined ? undefined : paritySubstitute(step.body, vars)
			}
		);
		assert.equal(response.status, step.status, `${step.name}: ${JSON.stringify(response.json)}`);
		for (const [path, want] of Object.entries(step.expect ?? {})) {
			assert.deepEqual(
				parityLookup(response.json, path),
				paritySubstitute(want, vars),
				`${step.name}: ${path}`
			);
		}
		for (const path of step.absent ?? []) {
			assert.equal(parityLookup(response.json, path), undefined, `${step.name}: ${path} must be absent`);
		}
		for (const [name, path] of Object.entries(step.capture ?? {})) {
			const value = parityLookup(response.json, path);
			assert.equal(typeof value, 'string', `${step.name}: capture ${name} is not a string`);
			assert.notEqual(value, '', `${step.name}: capture ${name} is empty`);
			vars[name] = value;
		}
	}
}

try {
	const health = await fetch(`${base}/healthz`);
	assert.equal(health.status, 200);
	assert.deepEqual(await health.json(), { status: 'ok' });

	const anonymous = new Client(base);
	const coldState = await anonymous.request('GET', '/api/v1/auth/state');
	assert.equal(coldState.status, 200);
	assert.equal(coldState.json.authenticated, false);
	assert.equal(coldState.json.csrfToken, null);

	const wrong = await anonymous.request('POST', '/api/v1/auth/password', {
		body: { username: userA.username, password: 'wrong', deviceId: 'music-contract-device' }
	});
	assert.equal(wrong.status, 401);
	assert.equal(wrong.json.error.code, 'invalid_credentials');

	const noOrigin = new Client(base);
	const noOriginLogin = await noOrigin.request('POST', '/api/v1/auth/password', {
		origin: false,
		body: { username: userA.username, password: userA.password, deviceId: 'music-contract-device' }
	});
	assert.equal(noOriginLogin.status, 403);
	assert.equal(noOriginLogin.json.error.code, 'forbidden');

	const clientA = new Client(base);
	const stateA = await clientA.login(userA);
	assert.equal(stateA.library.id, 'lib-music');
	assert.equal(stateA.library.trackCount, 24);
	assert.equal(stateA.library.albumCount, 6);

	await runParity(clientA);

	const homeA = await clientA.request('GET', '/api/v1/home');
	assert.equal(homeA.status, 200);
	assertHome(homeA.json, model.scenarios.home.positive, model);
	// On the 24-track canonical library the 24-item recently_added shelf takes
	// every track, so recently_played dedupes away entirely; its newest-first
	// ordering is covered by the Go unit test and the derived wide seed.
	const addedShelf = homeA.json.shelves.find((shelf) => shelf.id === 'recently_added');
	assert.equal(addedShelf.items.length, 24, 'positive Home recently_added fills 24');
	assert.equal(
		homeA.json.shelves.find((shelf) => shelf.id === 'recently_played'),
		undefined,
		'recently_played dedupes away behind the full recently_added shelf'
	);
	const recentOrder = [...model.userState.get(userA.id).history]
		.sort(
			(a, b) =>
				b.at.localeCompare(a.at) ||
				(a.eventId < b.eventId ? 1 : a.eventId > b.eventId ? -1 : 0)
		)
		.filter((event) => event.event !== 'skip')
		.map((event) => event.trackId);
	for (const trackId of new Set(recentOrder)) {
		assert.ok(
			addedShelf.items.some((item) => item.id === trackId),
			`played track ${trackId} is covered by recently_added dedupe`
		);
	}

	const albumsA = await clientA.request('GET', '/api/v1/albums?limit=100');
	assert.equal(albumsA.status, 200);
	assert.equal(albumsA.json.total, 6);
	const albumOne = await clientA.request('GET', '/api/v1/albums/alb-1');
	assert.equal(albumOne.status, 200);
	assert.equal(albumOne.json.tracks.length, 4);
	assert.equal(albumOne.json.discCount, 1);
	const albumSix = await clientA.request('GET', '/api/v1/albums/alb-6');
	assert.equal(albumSix.json.discCount, 2);
	assert.equal(
		albumSix.json.tracks.filter((track) => track.discNumber === 2 && track.trackNumber === 1).length,
		2
	);

	const userStateA = model.userState.get(userA.id);
	const similarSeed = model.tracks.get('trk-101');
	const similar = await clientA.request('GET', '/api/v1/recommendations/similar?trackId=trk-101');
	assert.equal(similar.status, 200);
	assertRecommendations(
		similar.json,
		model.scenarios.similar['trk-101'],
		model,
		userStateA,
		similarSeed,
		[],
		10
	);

	const nextScenario = model.scenarios.next['trk-101'];
	const nextExclude = nextScenario.request.exclude;
	const next = await clientA.request(
		'GET',
		`/api/v1/recommendations/next?seedTrackId=${nextScenario.request.seedTrackId}&exclude=${encodeURIComponent(nextExclude.join(','))}`
	);
	assert.equal(next.status, 200);
	assertRecommendations(
		next.json,
		nextScenario,
		model,
		userStateA,
		similarSeed,
		nextExclude,
		10
	);

	const allOtherTracks = [...model.tracks.keys()].filter((trackId) => trackId !== 'trk-101');
	const emptySimilar = await clientA.request(
		'GET',
		`/api/v1/recommendations/similar?trackId=trk-101&exclude=${encodeURIComponent(allOtherTracks.join(','))}`
	);
	assert.equal(emptySimilar.status, 200);
	assert.deepEqual(emptySimilar.json.items, []);
	assertIso(emptySimilar.json.generatedAt, 'generatedAt');

	const art = await clientA.request('GET', '/api/v1/art/alb-1?w=320');
	assert.equal(art.status, 200);
	assert.equal(art.headers.get('content-type'), 'image/png');
	const etag = art.headers.get('etag');
	assert.ok(etag);
	const cached = await clientA.request('GET', '/api/v1/art/alb-1?w=320', {
		body: undefined
	});
	assert.equal(cached.status, 200);
	assert.equal(cached.headers.get('etag'), etag);
	const missingArt = await clientA.request('GET', '/api/v1/art/alb-4?w=320');
	assert.equal(missingArt.status, 404);
	const artistArt = await clientA.request('GET', '/api/v1/art/art-1?w=320');
	assert.equal(artistArt.status, 200);
	const trackArt = await clientA.request('GET', '/api/v1/art/trk-101?w=320');
	assert.equal(trackArt.status, 200);

	const noCsrf = await clientA.request('PUT', '/api/v1/tracks/trk-101/favorite');
	assert.equal(noCsrf.status, 403);
	assert.equal(noCsrf.json.error.code, 'forbidden');

	const favorite = await clientA.request('PUT', '/api/v1/tracks/trk-101/favorite', { csrf: true });
	assert.equal(favorite.status, 200);
	assert.equal(favorite.json.favorite, true);
	const liked = await clientA.request('GET', '/api/v1/tracks?favorite=true&limit=100');
	assert.ok(liked.json.items.some((track) => track.id === 'trk-101'));
	const unfavorite = await clientA.request('DELETE', '/api/v1/tracks/trk-101/favorite', {
		csrf: true
	});
	assert.equal(unfavorite.json.favorite, false);

	const albumFavorite = await clientA.request('PUT', '/api/v1/albums/alb-1/favorite', {
		csrf: true
	});
	assert.equal(albumFavorite.status, 200);
	assert.equal(albumFavorite.json.favorite, true);
	const favoriteAlbums = await clientA.request('GET', '/api/v1/albums?favorite=true&limit=100');
	assert.ok(favoriteAlbums.json.items.some((album) => album.id === 'alb-1'));
	const albumUnfavorite = await clientA.request('DELETE', '/api/v1/albums/alb-1/favorite', {
		csrf: true
	});
	assert.equal(albumUnfavorite.json.favorite, false);

	const badHistory = await clientA.request('POST', '/api/v1/history/events', {
		csrf: true,
		body: {
			events: [
				{
					eventId: 'evt-contract-bad',
					trackId: 'trk-101',
					event: 'start',
					source: 'elsewhere'
				}
			]
		}
	});
	assert.equal(badHistory.status, 400);
	const history = await clientA.request('POST', '/api/v1/history/events', {
		csrf: true,
		body: {
			events: [
				{
					eventId: 'evt-contract-1',
					trackId: 'trk-101',
					event: 'start',
					source: 'album',
					positionMs: 1000,
					at: '2026-12-08T12:00:00Z'
				}
			]
		}
	});
	assert.equal(history.status, 204);
	const historyRepeat = await clientA.request('POST', '/api/v1/history/events', {
		csrf: true,
		body: {
			events: [
				{
					eventId: 'evt-contract-1',
					trackId: 'trk-101',
					event: 'start',
					source: 'album',
					positionMs: 1000
				}
			]
		}
	});
	assert.equal(historyRepeat.status, 204);

	const badFeedback = await clientA.request('POST', '/api/v1/recommendations/feedback', {
		csrf: true,
		body: {
			feedbackId: 'fb-contract-bad',
			shelfId: 'recently_added',
			itemId: 'alb-1',
			action: 'ignore'
		}
	});
	assert.equal(badFeedback.status, 400);

	const start = await clientA.request('POST', '/api/v1/playback/start', {
		csrf: true,
		body: { trackId: 'trk-101', positionMs: 0, requestId: 'req-contract-1' }
	});
	assert.equal(start.status, 200);
	assert.equal(start.json.playMethod, 'DirectPlay');
	assert.match(start.json.mediaSourceId, /^src-/);
	assert.ok(!start.json.mediaSourceId.startsWith('jf-'));
	const directExpect = model.scenarios.playback.direct.expect;
	if (directExpect.mediaSourceId.startsWith('src-')) {
		assert.equal(start.json.mediaSourceId, directExpect.mediaSourceId);
	}
	assert.equal(start.json.rangeSupported, true);
	const ps = start.json.playSessionId;
	const streamUrl = start.json.streamUrl;

	const partial = await clientA.request('GET', streamUrl, { origin: false, csrf: false });
	assert.equal(partial.status, 200);
	assert.ok(Number(partial.headers.get('content-length')) > 0);

	const range = await fetch(`${base}${streamUrl}`, {
		headers: {
			Range: 'bytes=0-99',
			Cookie: [...clientA.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		}
	});
	assert.equal(range.status, 206);
	assert.equal(range.headers.get('content-length'), '100');
	assert.match(range.headers.get('content-range'), /^bytes 0-99\/\d+$/);
	assert.equal((await range.arrayBuffer()).byteLength, 100);

	const badRange = await fetch(`${base}${streamUrl}`, {
		headers: {
			Range: 'bytes=999999999-',
			Cookie: [...clientA.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		}
	});
	assert.equal(badRange.status, 416);

	const ifRange = await fetch(`${base}${streamUrl}`, {
		headers: {
			Range: 'bytes=0-9',
			'If-Range': '"stale"',
			Cookie: [...clientA.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		}
	});
	assert.equal(ifRange.status, 200);
	assert.equal(ifRange.headers.get('content-range'), null);

	const head = await fetch(`${base}${streamUrl}`, {
		method: 'HEAD',
		headers: {
			Cookie: [...clientA.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		}
	});
	assert.equal(head.status, 200);

	const missingProgress = await clientA.request('POST', '/api/v1/playback/progress', {
		csrf: true,
		body: { playSessionId: 'ps-missing', sequence: 1, positionMs: 0, isPaused: false }
	});
	assert.equal(missingProgress.status, 403);
	assert.equal(missingProgress.json.error.code, 'forbidden');
	const missingStop = await clientA.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: 'ps-missing', completed: false }
	});
	assert.equal(missingStop.status, 403);
	assert.equal(missingStop.json.error.code, 'forbidden');

	const sequence = [
		{ sequence: 1, positionMs: 1000, isPaused: false, status: 204 },
		{ sequence: 2, positionMs: 5000, isPaused: false, status: 204 },
		{ sequence: 3, positionMs: 2000, isPaused: false, status: 204 },
		{ sequence: 3, positionMs: 2000, isPaused: false, status: 204 },
		{ sequence: 3, positionMs: 2000, isPaused: true, status: 409 },
		{ sequence: 2, positionMs: 3000, isPaused: false, status: 409 }
	];
	for (const event of sequence) {
		const progress = await clientA.request('POST', '/api/v1/playback/progress', {
			csrf: true,
			body: {
				playSessionId: ps,
				sequence: event.sequence,
				positionMs: event.positionMs,
				isPaused: event.isPaused
			}
		});
		assert.equal(progress.status, event.status, `sequence ${event.sequence}`);
		if (event.status === 409) assert.equal(progress.json.error.code, 'conflict');
	}

	const stop = await clientA.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: ps, sequence: 4, positionMs: 4000, completed: false }
	});
	assert.equal(stop.status, 204);
	const stopAgain = await clientA.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: ps, sequence: 5, positionMs: 4000, completed: false }
	});
	assert.equal(stopAgain.status, 204);

	const unsupported = await clientA.request('POST', '/api/v1/playback/start', {
		csrf: true,
		body: { trackId: 'trk-124' }
	});
	assert.equal(unsupported.status, 415);
	assert.equal(unsupported.json.error.code, 'unsupported_media');

	const first = await clientA.request('POST', '/api/v1/playback/start', {
		csrf: true,
		body: { trackId: 'trk-101', requestId: 'req-contract-idem' }
	});
	const firstAgain = await clientA.request('POST', '/api/v1/playback/start', {
		csrf: true,
		body: { trackId: 'trk-101', requestId: 'req-contract-idem' }
	});
	assert.equal(firstAgain.json.playSessionId, first.json.playSessionId);
	const second = await clientA.request('POST', '/api/v1/playback/start', {
		csrf: true,
		body: { trackId: 'trk-102' }
	});
	assert.equal(first.json.replaced, false);
	assert.equal(second.json.replaced, true);
	const oldStream = await clientA.request('GET', first.json.streamUrl, { origin: false });
	assert.equal(oldStream.status, 409);
	assert.equal(oldStream.json.error.code, 'playback_replaced');
	const oldProgress = await clientA.request('POST', '/api/v1/playback/progress', {
		csrf: true,
		body: { playSessionId: first.json.playSessionId, sequence: 1, positionMs: 1000, isPaused: false }
	});
	assert.equal(oldProgress.status, 409);
	assert.equal(oldProgress.json.error.code, 'playback_replaced');
	const oldStop = await clientA.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: first.json.playSessionId, completed: false }
	});
	assert.equal(oldStop.status, 204);

	const clientB = new Client(base);
	await clientB.login(userB);
	const thirdListener = model.users.find((user) => user.username === 'demo-c');
	assert.ok(thirdListener, 'party fixture adds a third listener');
	const clientC = new Client(base);
	await clientC.login(thirdListener);
	const clientC2 = new Client(base);
	await clientC2.login(thirdListener);

	const createdRoom = await clientA.request('POST', '/api/v1/party/rooms', { csrf: true });
	assert.equal(createdRoom.status, 201);
	let { room, invite } = createdRoom.json;
	const roomPath = `/api/v1/party/rooms/${room.id}`;
	assert.deepEqual(Object.keys(room).sort(), [
		'context', 'entries', 'host', 'id', 'limits', 'members', 'name', 'playback',
		'radioListeningAllowed', 'revision', 'settings', 'source', 'visibility', 'you'
	].sort());
	assert.equal(room.visibility, 'private');
	assert.equal(typeof room.name, 'string');
	assert.ok(room.name.length > 0);
	assert.equal(room.host, true);
	assert.equal(room.revision, 1);
	assert.equal(typeof room.you, 'string');
	assert.equal(room.members.length, 1);
	assert.deepEqual(room.members[0], {
		id: room.you, name: userA.name, host: true, online: false, kind: 'member'
	});
	assert.deepEqual(room.settings, { membersCanAdd: true, membersCanControl: true, guestAudio: false });
	assert.deepEqual(room.limits, { members: 8, entries: 500 });
	assert.equal(room.context, null);
	assert.deepEqual(room.entries, []);
	assert.equal(room.playback.entryId, null);
	assert.equal(room.playback.playing, false);
	assert.equal(room.playback.positionMs, 0);
	assertIso(room.playback.anchoredAt, 'party anchoredAt');
	assertIso(room.playback.serverTime, 'party serverTime');
	const renamedRoom = await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: '  Listening room  ', revision: room.revision }
	});
	assert.equal(renamedRoom.status, 200);
	assert.equal(renamedRoom.json.name, 'Listening room');
	room = renamedRoom.json;
	assert.equal((await anonymous.request('GET', roomPath)).status, 401);
	assert.equal((await clientB.request('GET', roomPath)).status, 404);
	assert.equal((await clientB.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: 'wrong' }
	})).status, 404);
	const joinedRoom = await clientB.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite }
	});
	assert.equal(joinedRoom.status, 200);
	assert.equal(joinedRoom.json.host, false);
	assert.equal(joinedRoom.json.revision, room.revision + 1);
	assert.equal(joinedRoom.json.members.length, 2);
	assert.deepEqual(joinedRoom.json.members[1], {
		id: joinedRoom.json.you, name: userB.name, host: false, online: false, kind: 'member'
	});
	assert.equal(Object.hasOwn(joinedRoom.json, 'invite'), false);
	assert.equal((await clientB.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: 'rotated-away' }
	})).status, 200);

	const eventsResponse = await fetch(`${base}${roomPath}/events`, {
		headers: { Cookie: `${SESSION_COOKIE}=${clientB.cookies.get(SESSION_COOKIE)}` },
		signal: AbortSignal.timeout(60_000)
	});
	assert.equal(eventsResponse.status, 200);
	assert.equal(eventsResponse.headers.get('content-type'), 'text/event-stream');
	const eventsReader = eventsResponse.body.getReader();
	const decode = new TextDecoder();
	let eventBuffer = '';
	async function nextRevision() {
		for (;;) {
			const split = eventBuffer.indexOf('\n\n');
			if (split >= 0) {
				const chunk = eventBuffer.slice(0, split).trim();
				eventBuffer = eventBuffer.slice(split + 2);
				const match = /^event: revision\ndata: (0|[1-9]\d*)$/.exec(chunk);
				if (match) return Number(match[1]);
				continue;
			}
			const { value, done } = await eventsReader.read();
			if (done) throw new Error('room events closed');
			eventBuffer += decode.decode(value, { stream: true });
		}
	}
	async function nextRevisionAtLeast(revision) {
		for (;;) {
			const next = await nextRevision();
			if (next >= revision) return next;
		}
	}
	assert.equal(await nextRevision(), joinedRoom.json.revision);

	// Presence is room state: opening the event stream marks the member online.
	const presenceRevision = await nextRevision();
	assert.ok(presenceRevision > joinedRoom.json.revision);
	const presenceRoom = await clientB.request('GET', roomPath);
	assert.equal(presenceRoom.json.revision, presenceRevision);
	assert.equal(presenceRoom.json.members[1].online, true);
	let addedTrack = await clientA.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-121', revision: presenceRoom.json.revision }
	});
	assert.equal(addedTrack.status, 200);
	assert.equal(await nextRevisionAtLeast(addedTrack.json.revision), addedTrack.json.revision);
	const entryId = addedTrack.json.entries[0].id;
	assert.deepEqual(addedTrack.json.entries[0], {
		id: entryId, addedBy: room.you, addedByName: userA.name,
		track: addedTrack.json.entries[0].track
	});
	assert.equal(addedTrack.json.entries[0].track.id, 'trk-121');
	const guestRoom = await clientB.request('GET', roomPath);
	assert.equal(guestRoom.json.entries[0].id, entryId);
	assert.equal(guestRoom.json.entries[0].addedBy, room.you);
	assert.equal(guestRoom.json.entries[0].track, null);
	assert.equal((await clientB.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-101', revision: room.revision }
	})).status, 409);

	const memberTrack = await clientB.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-101', revision: addedTrack.json.revision }
	});
	assert.equal(memberTrack.status, 200);
	const memberEntry = memberTrack.json.entries[1];
	assert.equal(memberEntry.addedBy, joinedRoom.json.you);
	assert.equal(memberEntry.addedByName, userB.name);
	// Jam: playback is not host-only. Any member writes the shared anchor
	// (checked against that member's own visibility, so clientB starts its
	// own visible entry trk-101; trk-121 above is hidden to clientB).
	const memberStarted = await clientB.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: { entryId: memberEntry.id, playing: true, positionMs: 500, revision: memberTrack.json.revision }
	});
	assert.equal(memberStarted.status, 200, memberStarted.text);
	assert.equal(memberStarted.json.playback.entryId, memberEntry.id);
	const startedRoom = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: { entryId, playing: true, positionMs: 500, revision: memberStarted.json.revision }
	});
	assert.equal(startedRoom.status, 200);
	assert.equal(startedRoom.json.playback.positionMs, 500);
	assert.equal(startedRoom.json.playback.playing, true);
	assert.equal((await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: { entryId: null, playing: true, positionMs: 0, revision: startedRoom.json.revision }
	})).status, 400);
	const roomStream = `${roomPath}/entries/${entryId}/stream`;
	assert.equal((await anonymous.request('HEAD', roomStream)).status, 401);
	assert.equal((await clientB.request('HEAD', roomStream)).status, 404);
	const roomRange = await clientA.request('GET', roomStream, { range: 'bytes=0-15' });
	assert.equal(roomRange.status, 206);
	assert.match(roomRange.headers.get('content-range'), /^bytes 0-15\/\d+$/);
	assert.equal(roomRange.headers.get('cache-control'), 'private, no-store');

	// Settings, the member add gate, and host-only queue controls.
	assert.equal((await clientB.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: 'Guest rename', revision: startedRoom.json.revision }
	})).status, 403);
	const closedAdds = await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { membersCanAdd: false, revision: startedRoom.json.revision }
	});
	assert.equal(closedAdds.status, 200);
	assert.equal(closedAdds.json.settings.membersCanAdd, false);
	assert.equal((await clientB.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-102', revision: closedAdds.json.revision }
	})).status, 403);
	const hostAdd = await clientA.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-102', revision: closedAdds.json.revision }
	});
	assert.equal(hostAdd.status, 200);
	const openAdds = await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { membersCanAdd: true, revision: hostAdd.json.revision }
	});
	assert.equal(openAdds.status, 200);
	assert.equal((await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: '', revision: openAdds.json.revision }
	})).status, 400);
	assert.equal((await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: 'x'.repeat(41), revision: openAdds.json.revision }
	})).status, 400);
	assert.equal((await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { member: true, revision: openAdds.json.revision }
	})).status, 400);
	const renamed = await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: '  Listening room  ', revision: openAdds.json.revision }
	});
	assert.equal(renamed.status, 200);
	assert.equal(renamed.json.name, 'Listening room');

	assert.equal((await clientB.request('PUT', `${roomPath}/queue/${entryId}/position`, {
		csrf: true, body: { index: 2, revision: renamed.json.revision }
	})).status, 403);
	const moved = await clientA.request('PUT', `${roomPath}/queue/${entryId}/position`, {
		csrf: true, body: { index: 2, revision: renamed.json.revision }
	});
	assert.equal(moved.status, 200);
	assert.deepEqual(moved.json.entries.map((entry) => entry.id), [
		memberEntry.id, hostAdd.json.entries[2].id, entryId
	]);
	assert.equal((await clientA.request('PUT', `${roomPath}/queue/${entryId}/position`, {
		csrf: true, body: { index: 3, revision: moved.json.revision }
	})).status, 400);
	const movedBack = await clientA.request('PUT', `${roomPath}/queue/${entryId}/position`, {
		csrf: true, body: { index: 0, revision: moved.json.revision }
	});
	assert.equal(movedBack.status, 200);
	assert.equal((await clientB.request('DELETE', `${roomPath}/queue/${hostAdd.json.entries[2].id}`, {
		csrf: true, body: { revision: movedBack.json.revision }
	})).status, 403);
	const memberRemoved = await clientB.request('DELETE', `${roomPath}/queue/${memberEntry.id}`, {
		csrf: true, body: { revision: movedBack.json.revision }
	});
	assert.equal(memberRemoved.status, 200);
	assert.equal(memberRemoved.json.entries.some((entry) => entry.id === memberEntry.id), false);
	assert.equal((await clientB.request('DELETE', `${roomPath}/queue/${entryId}`, {
		csrf: true, body: { revision: memberRemoved.json.revision }
	})).status, 403);
	const clearedCurrent = await clientA.request('DELETE', `${roomPath}/queue/${entryId}`, {
		csrf: true, body: { revision: memberRemoved.json.revision }
	});
	assert.equal(clearedCurrent.status, 200);
	assert.equal(clearedCurrent.json.playback.entryId, null);
	assert.equal(clearedCurrent.json.playback.playing, false);
	assert.equal(clearedCurrent.json.playback.positionMs, 0);

	// Rename and host transfer, then hand control back for the audio checks.
	const rename = await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { name: 'Listening room', revision: clearedCurrent.json.revision }
	});
	assert.equal(rename.status, 200);
	const transferred = await clientA.request('PUT', `${roomPath}/host`, {
		csrf: true, body: { memberId: joinedRoom.json.you, revision: rename.json.revision }
	});
	assert.equal(transferred.status, 200);
	assert.equal(transferred.json.host, false);
	assert.deepEqual(transferred.json.members.map((member) => member.host), [false, true]);
	assert.equal((await clientA.request('PUT', `${roomPath}/settings`, {
		csrf: true, body: { membersCanAdd: false, revision: transferred.json.revision }
	})).status, 403);
	const guestHost = await clientB.request('GET', roomPath);
	assert.equal(guestHost.json.host, true);
	const granted = await clientB.request('PUT', `${roomPath}/host`, {
		csrf: true, body: { memberId: room.you, revision: guestHost.json.revision }
	});
	assert.equal(granted.status, 200);
	assert.equal(granted.json.host, false);
	assert.equal((await clientB.request('PUT', `${roomPath}/host`, {
		csrf: true, body: { memberId: room.you, revision: granted.json.revision }
	})).status, 403);
	const hostView = await clientA.request('GET', roomPath);
	assert.equal(hostView.json.host, true);
	assert.equal((await clientA.request('PUT', `${roomPath}/host`, {
		csrf: true, body: { memberId: 'missing', revision: hostView.json.revision }
	})).status, 404);

	// Invite rotation keeps current members but refuses the old link.
	const rotated = await clientA.request('POST', `${roomPath}/invite`, { csrf: true });
	assert.equal(rotated.status, 200);
	assert.equal(typeof rotated.json.invite, 'string');
	assert.notEqual(rotated.json.invite, invite);
	assert.equal((await clientC.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite }
	})).status, 404);
	const joinedThird = await clientC.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: rotated.json.invite }
	});
	assert.equal(joinedThird.status, 200);
	assert.equal(joinedThird.json.members.length, 3);
	const thirdMemberId = joinedThird.json.you;
	const currentBeforeLeave = await clientA.request('GET', roomPath);
	assert.equal((await clientC.request('DELETE', `${roomPath}/members/me`, {
		csrf: true, body: { revision: currentBeforeLeave.json.revision }
	})).status, 204);
	assert.equal((await clientC.request('GET', roomPath)).status, 404);
	// Leaving does not ban the session; the current invite still admits it.
	const rejoinedThird = await clientC.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: rotated.json.invite }
	});
	assert.equal(rejoinedThird.status, 200);
	assert.equal(rejoinedThird.json.members.length, 3);
	const currentBeforeSecondLeave = await clientA.request('GET', roomPath);
	assert.equal((await clientC.request('DELETE', `${roomPath}/members/me`, {
		csrf: true, body: { revision: currentBeforeSecondLeave.json.revision }
	})).status, 204);

	const joinedFourth = await clientC2.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: rotated.json.invite }
	});
	assert.equal(joinedFourth.status, 200);
	const beforeRemoval = await clientA.request('GET', roomPath);
	assert.equal(beforeRemoval.json.members.length, 3);
	assert.equal((await clientA.request('DELETE', `${roomPath}/members/${joinedFourth.json.you}`, {
		csrf: true, body: { revision: beforeRemoval.json.revision }
	})).status, 204);
	assert.equal((await clientC2.request('GET', roomPath)).status, 404);
	assert.equal((await clientC2.request('POST', `${roomPath}/join`, {
		csrf: true, body: { invite: rotated.json.invite }
	})).status, 404);

	// Re-select the direct MP3 entry for the stream checks.
	const readyRoom = await clientA.request('GET', roomPath);
	assert.equal(typeof readyRoom.json.you, 'string');
	const visibleTrack = await clientB.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-101', revision: readyRoom.json.revision }
	});
	assert.equal(visibleTrack.status, 200);
	const visibleEntry = visibleTrack.json.entries[visibleTrack.json.entries.length - 1].id;
	const hostEntry = visibleTrack.json.entries.find((entry) => entry.track?.id === 'trk-102');
	const switched = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: { entryId: hostEntry.id, playing: false, positionMs: 0, revision: visibleTrack.json.revision }
	});
	assert.equal(switched.status, 200);
	assert.equal((await clientA.request('HEAD', roomStream)).status, 404);
	assert.equal((await clientA.request('HEAD', `${roomPath}/entries/${hostEntry.id}/stream`)).status, 200);
	const switchedSecond = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: { entryId: visibleEntry, playing: false, positionMs: 0, revision: switched.json.revision }
	});
	assert.equal(switchedSecond.status, 200);
	assert.equal((await clientB.request('HEAD', `${roomPath}/entries/${hostEntry.id}/stream`)).status, 404);
	assert.equal((await clientB.request('HEAD', `${roomPath}/entries/${visibleEntry}/stream`)).status, 200);

	// Each member negotiates their own best path: direct when their device
	// supports the source, otherwise a progressive MP3 from an absolute offset.
	const audioRoom = await clientA.request('GET', roomPath);
	const mp3Entry = audioRoom.json.entries.find((entry) => entry.track?.id === 'trk-101').id;
	const selectedMp3 = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: {
			entryId: mp3Entry, playing: false, positionMs: 0,
			revision: audioRoom.json.revision, audioFormats: ['mp3']
		}
	});
	assert.equal(selectedMp3.status, 200);
	const mp3Plan = await clientB.request('GET', `${roomPath}/entries/${mp3Entry}/audio?formats=mp3&positionMs=0`);
	assert.equal(mp3Plan.status, 200);
	assert.equal(mp3Plan.json.mode, 'direct');
	assert.equal(mp3Plan.json.contentType, 'audio/mpeg');
	assert.equal(mp3Plan.json.basePositionMs, 0);
	assert.ok(mp3Plan.json.streamUrl.startsWith(`${roomPath}/entries/${mp3Entry}/stream?`));
	const mp3Head = await clientB.request('HEAD', mp3Plan.json.streamUrl);
	assert.equal(mp3Head.status, 200);
	assert.equal(mp3Head.headers.get('x-party-playback-mode'), 'direct');
	assert.equal(mp3Head.headers.get('accept-ranges'), 'bytes');

	const convertedPlan = await clientB.request('GET', `${roomPath}/entries/${mp3Entry}/audio?formats=aac-mp4&positionMs=30000`);
	assert.equal(convertedPlan.status, 200);
	assert.equal(convertedPlan.json.mode, 'progressive');
	assert.equal(convertedPlan.json.contentType, 'audio/mpeg');
	assert.equal(convertedPlan.json.basePositionMs, 30000);
	const convertedHead = await clientB.request('HEAD', convertedPlan.json.streamUrl);
	assert.equal(convertedHead.status, 200);
	assert.equal(convertedHead.headers.get('accept-ranges'), 'none');
	assert.equal(convertedHead.headers.get('x-party-base-position-ms'), '30000');
	const convertedStream = await clientB.request('GET', convertedPlan.json.streamUrl);
	assert.equal(convertedStream.status, 200);
	assert.equal(convertedStream.headers.get('content-type'), 'audio/mpeg');
	assert.equal(convertedStream.headers.get('accept-ranges'), 'none');

	const opusAdded = await clientA.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-party-opus', revision: selectedMp3.json.revision }
	});
	assert.equal(opusAdded.status, 200);
	const opusEntry = opusAdded.json.entries.at(-1).id;
	assert.equal(opusAdded.json.entries.at(-1).track.id, 'trk-party-opus');
	const opusSelected = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: {
			entryId: opusEntry, playing: false, positionMs: 0,
			revision: opusAdded.json.revision, audioFormats: ['opus-ogg']
		}
	});
	assert.equal(opusSelected.status, 200);
	const opusPlan = await clientB.request('GET', `${roomPath}/entries/${opusEntry}/audio?formats=opus-ogg&positionMs=0`);
	assert.equal(opusPlan.status, 200);
	assert.equal(opusPlan.json.mode, 'direct');
	assert.equal(opusPlan.json.contentType, 'audio/ogg');
	const opusHead = await clientB.request('HEAD', opusPlan.json.streamUrl);
	assert.equal(opusHead.status, 200);
	assert.equal(opusHead.headers.get('x-party-playback-mode'), 'direct');
	const opusConverted = await clientB.request('GET', `${roomPath}/entries/${opusEntry}/audio?formats=mp3&positionMs=1000`);
	assert.equal(opusConverted.status, 200);
	assert.equal(opusConverted.json.mode, 'progressive');
	assert.equal(opusConverted.json.basePositionMs, 1000);
	// A host without Opus support can still select it because it converts.
	const opusPlayable = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: {
			entryId: opusEntry, playing: false, positionMs: 0,
			revision: opusSelected.json.revision, audioFormats: ['mp3']
		}
	});
	assert.equal(opusPlayable.status, 200);

	// A track the fixture cannot convert is selectable only by a device whose
	// formats match; another member gets a per-member 415 instead.
	const lockedAdded = await clientA.request('POST', `${roomPath}/queue`, {
		csrf: true, body: { trackId: 'trk-party-flac', revision: opusPlayable.json.revision }
	});
	assert.equal(lockedAdded.status, 200);
	const lockedEntry = lockedAdded.json.entries.at(-1).id;
	const lockedSelected = await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: {
			entryId: lockedEntry, playing: false, positionMs: 0,
			revision: lockedAdded.json.revision, audioFormats: ['flac']
		}
	});
	assert.equal(lockedSelected.status, 200);
	const lockedPlan = await clientB.request('GET', `${roomPath}/entries/${lockedEntry}/audio?formats=mp3&positionMs=0`);
	assert.equal(lockedPlan.status, 415);
	assert.equal(lockedPlan.json.error.code, 'unsupported_media');
	const lockedStream = await clientB.request('GET', `${roomPath}/entries/${lockedEntry}/stream?formats=mp3&positionMs=0`);
	assert.equal(lockedStream.status, 415);
	const lockedDirect = await clientB.request('GET', `${roomPath}/entries/${lockedEntry}/audio?formats=flac&positionMs=0`);
	assert.equal(lockedDirect.status, 200);
	assert.equal(lockedDirect.json.mode, 'direct');
	assert.equal(lockedDirect.json.contentType, 'audio/flac');

	const restoreRoom = await clientA.request('GET', roomPath);
	assert.equal((await clientA.request('PUT', `${roomPath}/playback`, {
		csrf: true,
		body: {
			entryId: mp3Entry, playing: false, positionMs: 0,
			revision: restoreRoom.json.revision, audioFormats: ['mp3']
		}
	})).status, 200);

	// Closing the event stream flips presence without ending the room.
	await eventsReader.cancel();
	let offlineRoom = null;
	for (let attempt = 0; attempt < 20; attempt += 1) {
		await new Promise((resolve) => setTimeout(resolve, 25));
		offlineRoom = await clientA.request('GET', roomPath);
		const friend = offlineRoom.json.members.find((member) => member.id === joinedRoom.json.you);
		if (friend && friend.online === false) break;
	}
	assert.equal(
		offlineRoom.json.members.find((member) => member.id === joinedRoom.json.you).online,
		false
	);

	assert.equal((await clientA.request('DELETE', roomPath, { csrf: true })).status, 204);
	assert.equal((await clientB.request('GET', roomPath)).status, 404);
	assert.equal((await clientB.request('HEAD', `${roomPath}/entries/${visibleEntry}/stream`)).status, 404);

	// The room cap is real: eight members fit and the ninth is refused.
	const capRoom = await clientA.request('POST', '/api/v1/party/rooms', {
		csrf: true, body: { name: 'Cap room' }
	});
	assert.equal(capRoom.status, 201);
	const capPath = `/api/v1/party/rooms/${capRoom.json.room.id}`;
	const capClients = [clientB, clientC, clientC2];
	for (let index = 0; index < 4; index += 1) {
		const extra = new Client(base);
		await extra.login(thirdListener);
		capClients.push(extra);
	}
	for (const client of capClients) {
		const joined = await client.request('POST', `${capPath}/join`, {
			csrf: true, body: { invite: capRoom.json.invite }
		});
		assert.equal(joined.status, 200);
	}
	const overflow = new Client(base);
	await overflow.login(thirdListener);
	assert.equal((await overflow.request('POST', `${capPath}/join`, {
		csrf: true, body: { invite: capRoom.json.invite }
	})).status, 409);
	assert.equal((await clientA.request('DELETE', capPath, { csrf: true })).status, 204);

	const foreignStream = await clientB.request('GET', second.json.streamUrl, { origin: false });
	assert.equal(foreignStream.status, 403);
	assert.equal(foreignStream.json.error.code, 'forbidden');
	const foreignProgress = await clientB.request('POST', '/api/v1/playback/progress', {
		csrf: true,
		body: { playSessionId: second.json.playSessionId, sequence: 1, positionMs: 1000, isPaused: false }
	});
	assert.equal(foreignProgress.status, 403);
	assert.equal(foreignProgress.json.error.code, 'forbidden');
	const foreignStop = await clientB.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: second.json.playSessionId, completed: false }
	});
	assert.equal(foreignStop.status, 403);
	assert.equal(foreignStop.json.error.code, 'forbidden');
	const finalStop = await clientA.request('POST', '/api/v1/playback/stop', {
		csrf: true,
		body: { playSessionId: second.json.playSessionId, completed: false }
	});
	assert.equal(finalStop.status, 204);
	const missingPs = await clientA.request(
		'GET',
		'/api/v1/tracks/trk-101/stream?ps=missing',
		{ origin: false }
	);
	assert.equal(missingPs.status, 403);
	const hiddenTrack = await clientB.request('GET', '/api/v1/tracks/trk-121');
	assert.equal(hiddenTrack.status, 404);
	const hiddenAlbum = await clientB.request('GET', '/api/v1/albums/alb-5');
	assert.equal(hiddenAlbum.status, 404);
	for (const path of ['/artists/art-5', '/albums?artistId=art-5', '/tracks?artistId=art-5']) {
		const response = await clientB.request('GET', `/api/v1${path}`);
		assert.equal(response.status, 404, path);
		assert.equal(response.json.error.code, 'not_found', path);
	}
	const albumsB = await clientB.request('GET', '/api/v1/albums?limit=100');
	assert.equal(albumsB.json.total, 5);
	const homeB = await clientB.request('GET', '/api/v1/home');
	assert.equal(homeB.status, 200);
	assertHome(homeB.json, model.scenarios.home.cold, model);
	const searchB = await clientB.request('GET', '/api/v1/search?q=Лунный');
	assert.equal(searchB.status, 200);
	assert.equal(searchB.json.groups.songs.length, 0);

	const quick = new Client(base);
	const beforeSessions = app.sessions.size;
	const qcStart = await quick.request('POST', '/api/v1/auth/quick-connect/start', {
		body: { deviceId: 'music-quick-device' }
	});
	assert.equal(qcStart.status, 201);
	if (model.scenarios.quickConnect?.flowId) {
		assert.equal(qcStart.json.flowId, model.scenarios.quickConnect.flowId);
		assert.equal(qcStart.json.code, model.scenarios.quickConnect.code);
	}
	const qcCookie = quick.cookies.get(QC_COOKIE);
	assert.ok(qcCookie);
	const pending = await quick.request('GET', `/api/v1/auth/quick-connect/${qcStart.json.flowId}`);
	assert.equal(pending.status, 200);
	assert.equal(pending.json.state, 'pending');
	await new Promise((resolve) => setTimeout(resolve, 1100));
	const authorized = await quick.request('GET', `/api/v1/auth/quick-connect/${qcStart.json.flowId}`);
	assert.equal(authorized.json.state, 'authorized');

	quick.cookies.set(QC_COOKIE, 'wrong-flow-cookie');
	const wrongQc = await quick.request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(wrongQc.status, 403);
	assert.equal(wrongQc.json.error.code, 'forbidden');
	quick.cookies.delete(QC_COOKIE);
	const missingQc = await quick.request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(missingQc.status, 403);
	assert.equal(missingQc.json.error.code, 'forbidden');
	quick.cookies.set(QC_COOKIE, qcCookie);

	const completed = await quick.request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(completed.status, 200);
	assert.equal(app.sessions.size, beforeSessions + 1);
	const completedSession = quick.cookies.get(SESSION_COOKIE);
	assert.ok(completedSession);
	const quickState = await quick.request('GET', '/api/v1/auth/state');
	assert.equal(quickState.json.authenticated, true);

	const completedMissingQc = await new Client(base).request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(completedMissingQc.status, 403);
	assert.equal(completedMissingQc.json.error.code, 'forbidden');
	quick.cookies.set(QC_COOKIE, qcCookie);
	const completedAgain = await quick.request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(completedAgain.status, 403);
	assert.equal(completedAgain.json.error.code, 'forbidden');
	assert.equal(app.sessions.size, beforeSessions + 1);

	const lostHeaders = new Client(base);
	lostHeaders.cookies.set(QC_COOKIE, qcCookie);
	const lostState = await lostHeaders.request('GET', '/api/v1/auth/state');
	assert.equal(lostState.json.authenticated, false);
	const recoveredComplete = await lostHeaders.request(
		'POST',
		`/api/v1/auth/quick-connect/${qcStart.json.flowId}/complete`
	);
	assert.equal(recoveredComplete.status, 200);
	assert.equal(lostHeaders.cookies.get(SESSION_COOKIE), completedSession);
	assert.equal(app.sessions.size, beforeSessions + 1);
	const recoveredState = await lostHeaders.request('GET', '/api/v1/auth/state');
	assert.equal(recoveredState.json.authenticated, true);

	const concurrentA = new Client(base);
	const concurrentB = new Client(base);
	const concurrentStart = await concurrentA.request(
		'POST',
		'/api/v1/auth/quick-connect/start',
		{ body: { deviceId: 'music-quick-concurrent' } }
	);
	assert.equal(concurrentStart.status, 201);
	const concurrentQc = concurrentA.cookies.get(QC_COOKIE);
	assert.ok(concurrentQc);
	concurrentB.cookies.set(QC_COOKIE, concurrentQc);
	await new Promise((resolve) => setTimeout(resolve, 1100));
	const beforeConcurrent = app.sessions.size;
	const [completeOne, completeTwo] = await Promise.all([
		concurrentA.request(
			'POST',
			`/api/v1/auth/quick-connect/${concurrentStart.json.flowId}/complete`
		),
		concurrentB.request(
			'POST',
			`/api/v1/auth/quick-connect/${concurrentStart.json.flowId}/complete`
		)
	]);
	assert.equal(completeOne.status, 200);
	assert.equal(completeTwo.status, 200);
	assert.equal(app.sessions.size, beforeConcurrent + 1);

	const trackDownload = await clientA.request('GET', '/api/v1/downloads/tracks/trk-101');
	assert.equal(trackDownload.status, 200);
	assert.equal(trackDownload.json.state, 'ready');
	assert.ok(trackDownload.json.bytes > 0);
	const rendition = await fetch(`${base}${trackDownload.json.url}`, {
		headers: {
			Range: 'bytes=0-31',
			Cookie: [...clientA.cookies.entries()].map(([name, value]) => `${name}=${value}`).join('; ')
		}
	});
	assert.equal(rendition.status, 206);
	assert.equal(rendition.headers.get('content-length'), '32');
	assert.ok(rendition.headers.get('x-music-sha256'));
	const albumDownload = await clientA.request('GET', '/api/v1/downloads/albums/alb-6');
	assert.equal(albumDownload.status, 200);
	assert.equal(albumDownload.json.state, 'partial');
	assert.equal(albumDownload.json.missing.length, 1);

	// Playlists are runtime user data and are written through, exactly like the
	// Go API. The same statuses and shape are asserted on both sides.
	const emptyPlaylists = await clientA.request('GET', '/api/v1/playlists');
	assert.equal(emptyPlaylists.status, 200);
	assert.equal(emptyPlaylists.json.total, 0);
	assert.deepEqual(emptyPlaylists.json.items, []);

	const createdPrivate = await clientA.request('POST', '/api/v1/playlists', {
		csrf: true,
		body: { name: '  Late Night  ' }
	});
	assert.equal(createdPrivate.status, 201);
	assert.match(createdPrivate.json.id, /^pl-[0-9a-f]{12}$/);
	assert.equal(createdPrivate.json.name, 'Late Night');
	assert.equal(createdPrivate.json.trackCount, 0);
	assert.equal(createdPrivate.json.owner, 'editable');
	assert.equal(createdPrivate.json.isPublic, false);
	assert.equal(createdPrivate.json.canEdit, true);
	assert.equal(createdPrivate.json.canDelete, true);
	assert.deepEqual(createdPrivate.json.artUrls, []);
	const privateId = createdPrivate.json.id;
	const privateDetail = await clientA.request('GET', `/api/v1/playlists/${privateId}`);
	assert.equal(privateDetail.status, 200);
	assert.equal(privateDetail.json.isPublic, false);
	assert.match(privateDetail.json.revision, /^rev-[0-9a-f]{12}$/);
	assert.deepEqual(privateDetail.json.tracks, []);

	assert.equal((await anonymous.request('GET', '/api/v1/playlists')).status, 401);
	const tooManyCreate = Array.from({ length: 501 }, () => 'trk-101');
	assert.equal((await clientA.request('POST', '/api/v1/playlists', {
		csrf: true, body: { name: 'Too big', trackIds: tooManyCreate }
	})).status, 413);
	const tooManyAdd = Array.from({ length: 101 }, () => 'trk-101');
	assert.equal((await clientA.request('POST', `/api/v1/playlists/${privateId}/tracks`, {
		csrf: true, body: { trackIds: tooManyAdd }
	})).status, 413);
	assert.equal((await clientA.request('POST', `/api/v1/playlists/${privateId}/tracks`, {
		csrf: true, body: { trackIds: ['trk-101'], position: 1 }
	})).status, 400);
	assert.equal((await clientA.request('POST', `/api/v1/playlists/${privateId}/tracks`, {
		body: { trackIds: ['trk-101'] }
	})).status, 403);
	assert.equal((await clientA.request('PUT', `/api/v1/playlists/${privateId}`, {
		csrf: true, body: { name: 'X', revision: 'rev-nope' }
	})).status, 400);
	const fiveHundred = Array.from({ length: 500 }, () => 'trk-101');
	const fullPlaylist = await clientA.request('POST', '/api/v1/playlists', {
		csrf: true, body: { name: 'Full', trackIds: fiveHundred }
	});
	assert.equal(fullPlaylist.status, 201);
	assert.equal(fullPlaylist.json.trackCount, 500);
	assert.equal((await clientA.request('POST', `/api/v1/playlists/${fullPlaylist.json.id}/tracks`, {
		csrf: true, body: { trackIds: ['trk-101'] }
	})).status, 400);

	const savedQueue = await clientA.request('POST', '/api/v1/playlists', {
		csrf: true,
		body: { name: 'Saved queue', trackIds: ['trk-101', 'trk-102', 'trk-101'] }
	});
	assert.equal(savedQueue.status, 201);
	assert.equal(savedQueue.json.trackCount, 3);
	assert.equal(savedQueue.json.artUrls.length, 1);
	const savedId = savedQueue.json.id;

	let savedDetail = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	assert.equal(savedDetail.status, 200);
	assert.equal(savedDetail.json.total, 3);
	assert.equal(savedDetail.json.unavailableCount, 0);
	assert.deepEqual(savedDetail.json.tracks.map((track) => track.id), ['trk-101', 'trk-102', 'trk-101']);
	assert.deepEqual(savedDetail.json.tracks.map((track) => track.position), [0, 1, 2]);
	for (const track of savedDetail.json.tracks) assert.match(track.entryId, /^ple-[0-9a-f]{12}$/);
	assert.notEqual(savedDetail.json.tracks[0].entryId, savedDetail.json.tracks[2].entryId);
	assert.equal(
		savedDetail.json.durationMs,
		savedDetail.json.tracks.reduce((sum, track) => sum + track.durationMs, 0)
	);

	// Entry IDs may change after a mutation. Removing an entry shifts ordinals,
	// so the previous ID is a stale refresh rather than a generic failure.
	const playlistAdd = await clientA.request('POST', `/api/v1/playlists/${savedId}/tracks`, {
		csrf: true,
		body: { trackIds: ['trk-105'] }
	});
	assert.equal(playlistAdd.status, 200);
	assert.deepEqual(playlistAdd.json, { added: 1, trackCount: 4 });
	savedDetail = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	const staleEntry = savedDetail.json.tracks[0].entryId;
	assert.equal((await clientA.request('DELETE', `/api/v1/playlists/${savedId}/tracks/${staleEntry}`, {
		csrf: true
	})).status, 204);
	const staleRemove = await clientA.request('DELETE', `/api/v1/playlists/${savedId}/tracks/${staleEntry}`, {
		csrf: true
	});
	assert.equal(staleRemove.status, 404);
	assert.equal(staleRemove.json.error.code, 'not_found');

	const addedFirst = await clientA.request('POST', `/api/v1/playlists/${savedId}/tracks`, {
		csrf: true,
		body: { trackIds: ['trk-106'], position: 0 }
	});
	assert.equal(addedFirst.status, 200);
	savedDetail = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	assert.equal(savedDetail.json.total, 4);
	assert.equal(savedDetail.json.tracks[0].id, 'trk-106');
	const playlistMove = await clientA.request(
		'PUT',
		`/api/v1/playlists/${savedId}/tracks/${savedDetail.json.tracks[0].entryId}/position`,
		{ csrf: true, body: { index: 3 } }
	);
	assert.equal(playlistMove.status, 204);
	savedDetail = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	assert.equal(savedDetail.json.tracks[3].id, 'trk-106');
	const movedOut = await clientA.request(
		'PUT',
		`/api/v1/playlists/${savedId}/tracks/${savedDetail.json.tracks[0].entryId}/position`,
		{ csrf: true, body: { index: 4 } }
	);
	assert.equal(movedOut.status, 400);

	const duplicate = await clientA.request('POST', '/api/v1/playlists', {
		csrf: true,
		body: { name: 'Duplicate', trackIds: ['trk-101', 'trk-101'] }
	});
	const duplicateDetail = await clientA.request('GET', `/api/v1/playlists/${duplicate.json.id}`);
	assert.equal(duplicateDetail.json.total, 2);
	const removedDuplicate = await clientA.request(
		'DELETE',
		`/api/v1/playlists/${duplicate.json.id}/tracks/${duplicateDetail.json.tracks[1].entryId}`,
		{ csrf: true }
	);
	assert.equal(removedDuplicate.status, 204);
	assert.equal((await clientA.request('GET', `/api/v1/playlists/${duplicate.json.id}`)).json.total, 1);

	// Rename with a matching revision; a stale revision conflicts.
	const playlistRename = await clientA.request('PUT', `/api/v1/playlists/${savedId}`, {
		csrf: true,
		body: { name: 'Renamed queue', revision: savedDetail.json.revision }
	});
	assert.equal(playlistRename.status, 200);
	assert.equal(playlistRename.json.name, 'Renamed queue');
	const staleRename = await clientA.request('PUT', `/api/v1/playlists/${savedId}`, {
		csrf: true,
		body: { name: 'Stale', revision: savedDetail.json.revision }
	});
	assert.equal(staleRename.status, 409);
	assert.equal(staleRename.json.error.code, 'conflict');

	// A private playlist is invisible to user B; a public one is read-only.
	assert.equal((await clientB.request('GET', `/api/v1/playlists/${privateId}`)).status, 404);
	assert.equal((await clientB.request('DELETE', `/api/v1/playlists/${privateId}`, { csrf: true })).status, 404);
	let playlistCurrent = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	const madePublic = await clientA.request('PUT', `/api/v1/playlists/${savedId}`, {
		csrf: true,
		body: { isPublic: true, revision: playlistCurrent.json.revision }
	});
	assert.equal(madePublic.status, 200);
	assert.equal(madePublic.json.isPublic, true);
	const listB = await clientB.request('GET', '/api/v1/playlists?limit=100');
	assert.equal(listB.status, 200);
	const visibleB = listB.json.items.find((item) => item.id === savedId);
	assert.ok(visibleB);
	assert.equal(visibleB.owner, 'shared');
	assert.equal(visibleB.canEdit, false);
	assert.equal(visibleB.canDelete, false);
	assert.equal(visibleB.isPublic, null);
	const detailB = await clientB.request('GET', `/api/v1/playlists/${savedId}`);
	assert.equal(detailB.status, 200);
	assert.equal(detailB.json.canEdit, false);
	assert.equal(detailB.json.canDelete, false);
	assert.equal(detailB.json.isPublic, true);
	assert.equal((await clientB.request('POST', `/api/v1/playlists/${savedId}/tracks`, {
		csrf: true, body: { trackIds: ['trk-105'] }
	})).status, 403);
	assert.equal((await clientB.request('PUT', `/api/v1/playlists/${savedId}`, {
		csrf: true, body: { name: 'Guest rename' }
	})).status, 403);
	const guestDelete = await clientB.request('DELETE', `/api/v1/playlists/${savedId}`, { csrf: true });
	assert.equal(guestDelete.status, 403);
	assert.equal(guestDelete.json.error.code, 'forbidden');
	assert.equal((await clientB.request('GET', '/api/v1/auth/state')).json.authenticated, true);

	// A shared playlist is visible but stays read-only in Phase 1.5.
	assert.equal(app.sharePlaylist(savedId, userB.id, true), true);
	const sharedDetail = await clientB.request('GET', `/api/v1/playlists/${savedId}`);
	assert.equal(sharedDetail.json.canEdit, false);
	assert.equal(sharedDetail.json.canDelete, false);
	assert.equal((await clientB.request('POST', `/api/v1/playlists/${savedId}/tracks`, {
		csrf: true, body: { trackIds: ['trk-105'] }
	})).status, 403);
	// B can never create or edit a playlist containing a track it cannot see.
	assert.equal((await clientB.request('POST', '/api/v1/playlists', {
		csrf: true, body: { name: 'Hidden for B', trackIds: ['trk-121'] }
	})).status, 404);

	// A hidden track stays hidden: no title, no rows, one unavailable entry.
	const hiddenPlaylist = await clientA.request('POST', '/api/v1/playlists', {
		csrf: true,
		body: { name: 'Hidden', trackIds: ['trk-121'] }
	});
	assert.equal(hiddenPlaylist.status, 201);
	const hiddenOwner = await clientA.request('GET', `/api/v1/playlists/${hiddenPlaylist.json.id}`);
	assert.equal(hiddenOwner.json.total, 1);
	const hiddenPublic = await clientA.request('PUT', `/api/v1/playlists/${hiddenPlaylist.json.id}`, {
		csrf: true,
		body: { isPublic: true, revision: hiddenOwner.json.revision }
	});
	assert.equal(hiddenPublic.status, 200);
	const hiddenB = await clientB.request('GET', `/api/v1/playlists/${hiddenPlaylist.json.id}?limit=100`);
	assert.equal(hiddenB.status, 200);
	assert.equal(hiddenB.json.total, 0);
	// Jellyfin filters entries by item visibility before returning them, so a
	// hidden entry is absent rather than counted as unavailable.
	assert.equal(hiddenB.json.unavailableCount, 0);
	assert.equal(hiddenB.json.trackCount, 1);
	assert.deepEqual(hiddenB.json.tracks, []);
	assert.ok(!JSON.stringify(hiddenB.json).includes('Circuit Bloom'));

	playlistCurrent = await clientA.request('GET', `/api/v1/playlists/${savedId}?limit=100`);
	assert.equal((await clientA.request('DELETE', `/api/v1/playlists/${savedId}?revision=${playlistCurrent.json.revision}`, {
		csrf: true
	})).status, 204);
	assert.equal((await clientA.request('GET', `/api/v1/playlists/${savedId}`)).status, 404);

	app.revokeUser(userA.id);
	const revoked = await clientA.request('GET', '/api/v1/library');
	assert.equal(revoked.status, 401);
	assert.equal(revoked.json.error.code, 'session_revoked');
	app.unrevokeUser(userA.id);

	// albumArtists: the canonical seed has no track-only artist, so a derived
	// library adds a credit-string artist that owns a track but no album.
	await clientA.login(userA);
	const albumArtistsDefault = await clientA.request('GET', '/api/v1/artists?limit=100');
	assert.equal(albumArtistsDefault.json.total, 6);
	for (const query of ['albumArtists=true', 'albumArtists=false', 'albumArtists=']) {
		const same = await clientA.request('GET', `/api/v1/artists?limit=100&${query}`);
		assert.equal(same.json.total, 6, `${query} keeps the six album artists`);
	}
	const invalidAlbumArtists = [
		'albumArtists=yes',
		'albumArtists=1',
		'albumArtists=true&albumArtists=false'
	];
	for (const query of invalidAlbumArtists) {
		const rejected = await clientA.request('GET', `/api/v1/artists?${query}`);
		assert.equal(rejected.status, 400, query);
		assert.equal(rejected.json.error.code, 'invalid_request');
		assert.equal(rejected.json.error.field, 'albumArtists');
	}

	const creditModel = loadSeed(writeCreditSeed());
	const creditApp = createFixtureServer(creditModel);
	const creditAddress = await creditApp.listen(0, '127.0.0.1');
	try {
		const creditClient = new Client(`http://127.0.0.1:${creditAddress.port}`);
		await creditClient.login(creditModel.users[0]);
		const everyone = await creditClient.request('GET', '/api/v1/artists?limit=100');
		assert.equal(everyone.json.total, 8, 'default list keeps track-only and joined artists');
		const credit = everyone.json.items.find((item) => item.id === CREDIT_ARTIST.id);
		assert.ok(credit, 'credit artist is in the default list');
		assert.equal(credit.name, CREDIT_ARTIST.name);
		assert.equal(credit.albumCount, 0);
		assert.equal(credit.trackCount, 1);

		const only = await creditClient.request('GET', '/api/v1/artists?limit=100&albumArtists=true');
		assert.equal(only.status, 200);
		assert.equal(only.json.total, 6, 'total reflects the filter');
		assert.equal(only.json.items.length, 6);
		assert.equal(only.json.hasMore, false);
		assert.ok(only.json.items.every((item) => item.albumCount > 0));
		assert.ok(!only.json.items.some((item) => item.id === CREDIT_ARTIST.id));
		assert.deepEqual(
			only.json.items.map((item) => item.id),
			everyone.json.items
				.map((item) => item.id)
				.filter((id) => id !== CREDIT_ARTIST.id && id !== JOINED_CREDIT.id),
			'sort order is unchanged'
		);
		assert.ok(
			everyone.json.items.some((item) => item.id === JOINED_CREDIT.id),
			'the joined credit is still in the default list'
		);
		assert.ok(
			!only.json.items.some((item) => item.id === JOINED_CREDIT.id),
			'a joined credit whose people are all listed is not in the album-artists list'
		);
		const joinedDetail = await creditClient.request('GET', `/api/v1/artists/${JOINED_CREDIT.id}`);
		assert.equal(joinedDetail.status, 200, 'the joined credit keeps its page');
		assert.equal(joinedDetail.json.name, JOINED_CREDIT.name);
		const filteredPage = await creditClient.request(
			'GET',
			'/api/v1/artists?albumArtists=true&limit=4&offset=4'
		);
		assert.equal(filteredPage.json.total, 6);
		assert.equal(filteredPage.json.items.length, 2);
		assert.equal(filteredPage.json.hasMore, false);
		const firstPage = await creditClient.request('GET', '/api/v1/artists?albumArtists=true&limit=4');
		assert.equal(firstPage.json.hasMore, true);
		const filteredSearch = await creditClient.request(
			'GET',
			'/api/v1/artists?albumArtists=true&q=brine+harbor'
		);
		assert.deepEqual(filteredSearch.json.items.map((item) => item.id), ['art-2']);

		const detail = await creditClient.request('GET', `/api/v1/artists/${CREDIT_ARTIST.id}`);
		assert.equal(detail.status, 200, 'credit artist detail stays reachable');
		const searched = await creditClient.request(
			'GET',
			'/api/v1/search?q=feat.+brine&type=artists'
		);
		assert.ok(
			searched.json.groups.top?.id === CREDIT_ARTIST.id ||
				searched.json.groups.artists.some((item) => item.id === CREDIT_ARTIST.id),
			'search still finds the credit artist'
		);
		const creditTrack = await creditClient.request('GET', `/api/v1/tracks/${CREDIT_ARTIST.trackId}`);
		assert.equal(creditTrack.json.artist.id, CREDIT_ARTIST.id, 'track artist link is unchanged');
		const library = await creditClient.request('GET', '/api/v1/library');
		assert.equal(library.json.projection.artistCount, 8, 'library artistCount is unchanged');
	} finally {
		await creditApp.close();
	}

	// Appearance: palette pair plus the synced theme mode. Same matrix as
	// backend/internal/api/appearance_test.go.
	{
		const APPEARANCE = '/api/v1/preferences/appearance';
		const appA = new Client(base);
		await appA.login(userA);
		const appA2 = new Client(base);
		await appA2.login(userA);
		const appB = new Client(base);
		await appB.login(userB);
		const put = (client, body, options = {}) =>
			client.request('PUT', APPEARANCE, { body, csrf: true, ...options });
		const appearance = { day: 'mono', night: 'mono', mode: 'system', modeSet: false };

		assert.equal((await anonymous.request('GET', APPEARANCE)).status, 401);
		assert.equal((await anonymous.request('PUT', APPEARANCE, { body: { mode: 'dark' } })).status, 401);
		assert.equal((await appA.request('PUT', APPEARANCE, { body: { mode: 'dark' } })).status, 403, 'CSRF');
		assert.equal((await put(appA, { mode: 'dark' }, { origin: false })).status, 403, 'Origin');

		let got = await appA.request('GET', APPEARANCE);
		assert.equal(got.status, 200);
		assert.equal(got.headers.get('cache-control'), 'private, no-store');
		assert.deepEqual(got.json, appearance, 'Mono pair, System mode, nothing explicit yet');

		got = await put(appA, { day: 'ocean' });
		assert.deepEqual(got.json, { ...appearance, day: 'ocean' }, 'a palette alone does not set the mode');
		got = await put(appA2, { mode: 'dark' });
		assert.deepEqual(got.json, { day: 'ocean', night: 'mono', mode: 'dark', modeSet: true });
		assert.deepEqual((await appA.request('GET', APPEARANCE)).json, got.json, 'mode syncs across devices');
		got = await put(appA, { night: 'lilac' });
		assert.deepEqual(got.json, { day: 'ocean', night: 'lilac', mode: 'dark', modeSet: true },
			'an omitted mode keeps the saved one');
		assert.deepEqual((await appB.request('GET', APPEARANCE)).json, appearance, 'per account');
		got = await put(appB, { mode: 'light' });
		assert.deepEqual(got.json, { ...appearance, mode: 'light', modeSet: true },
			'a mode alone creates the row with Mono palettes');

		for (const body of [
			{}, null, [], { day: 'invalid' }, { day: 42 }, { mode: 'auto' }, { mode: '' },
			{ mode: 42 }, { mode: null }, { mode: 'dark', modeSet: true }, { day: 'mono', extra: 'dark' }
		]) {
			const bad = await put(appA, body);
			assert.equal(bad.status, 400, JSON.stringify(body));
			assert.equal(bad.json.error.code, 'invalid_request', JSON.stringify(body));
		}
		assert.deepEqual((await appA.request('GET', APPEARANCE)).json,
			{ day: 'ocean', night: 'lilac', mode: 'dark', modeSet: true },
			'refused writes change nothing');
	}

	// Profile name: same matrix as backend/internal/api/profile_test.go.
	{
		const PROFILE = '/api/v1/preferences/profile';
		const profileA = new Client(base);
		await profileA.login(userA);
		const profileA2 = new Client(base);
		await profileA2.login(userA);
		const profileB = new Client(base);
		await profileB.login(userB);
		const put = (client, body, options = {}) =>
			client.request('PUT', PROFILE, { body, csrf: true, ...options });

		assert.equal((await anonymous.request('GET', PROFILE)).status, 401);
		assert.equal((await anonymous.request('PUT', PROFILE, { body: { displayName: 'x' } })).status, 401);
		assert.equal((await profileA.request('PUT', PROFILE, { body: { displayName: 'Sam' } })).status, 403, 'CSRF');
		assert.equal((await put(profileA, { displayName: 'Sam' }, { origin: false })).status, 403, 'Origin');
		assert.equal((await profileA.request('DELETE', PROFILE, { csrf: true })).status, 405);

		let got = await profileA.request('GET', PROFILE);
		assert.equal(got.status, 200);
		assert.equal(got.headers.get('cache-control'), 'private, no-store');
		assert.deepEqual(got.json, { displayName: null, revision: 0 });

		got = await put(profileA, { displayName: '  Harsh   K  ', revision: 0 });
		assert.deepEqual(got.json, { displayName: 'Harsh K', revision: 1 });
		assert.deepEqual((await profileA2.request('GET', PROFILE)).json, { displayName: 'Harsh K', revision: 1 });
		assert.deepEqual((await profileB.request('GET', PROFILE)).json, { displayName: null, revision: 0 });
		assert.deepEqual((await put(profileB, { displayName: 'Bee' })).json, { displayName: 'Bee', revision: 1 });
		assert.deepEqual((await profileA.request('GET', PROFILE)).json, { displayName: 'Harsh K', revision: 1 });

		for (const body of [{ displayName: 'Stale', revision: 0 }, { displayName: null, revision: 9 }]) {
			const stale = await put(profileA, body);
			assert.equal(stale.status, 409);
			assert.equal(stale.json.error.code, 'conflict');
		}
		assert.deepEqual((await put(profileA, { displayName: 'Two', revision: 1 })).json, { displayName: 'Two', revision: 2 });
		assert.deepEqual((await put(profileA, { displayName: 'Three' })).json, { displayName: 'Three', revision: 3 });
		for (const clear of [null, '', '  　 ']) {
			const cleared = await put(profileA, { displayName: clear });
			assert.equal(cleared.json.displayName, null);
			await put(profileA, { displayName: 'Again' });
		}
		await put(profileA, { displayName: null });

		for (const body of [
			{}, null, [], 'x', 7, { displayName: 42 }, { displayName: true }, { displayName: ['x'] }, { name: 'Sam' },
			{ displayName: 'Sam', extra: 1 }, { displayName: 'Sam', revision: -1 }, { displayName: 'Sam', revision: '1' },
			{ displayName: 'Sam', revision: 1.5 }, { displayName: 'Sam', revision: null }
		]) {
			const bad = await put(profileA, body);
			assert.equal(bad.status, 400, JSON.stringify(body));
			assert.equal(bad.json.error.code, 'invalid_request', JSON.stringify(body));
		}
		const refused = [
			'é'.repeat(41), '😀'.repeat(41), 'Sam\u0000', 'Sam\t2', 'Sam\n2', 'Sam\u0085', 'Sam\u007f',
			'‮Sam', 'Sam​', 'Sam‍', 'Sam⁦', 'Sam‎', '﻿Sam', 'Sam­', 'Sam⁠',
			'Sam ', 'Sam ', 'ㅤ', 'Saㅤm', '⠀', 'Sa⠀', 'Sa͏m', 'Saᅟm',
			'Sa឴m', 'Saﾠm', 'Sa︀m', 'Sam\u{e0101}', 'Sam', 'Sa\u{f0000}m', 'Sa͸m',
			'́Sam', 'Sam ́', `Za${'ͅ'.repeat(4)}`
		];
		for (const name of refused) {
			const bad = await put(profileA, { displayName: name });
			assert.equal(bad.status, 400, JSON.stringify(name));
			assert.equal(bad.json.error.code, 'invalid_name', JSON.stringify(name));
			assert.equal(bad.json.error.field, 'displayName');
		}
		const accepted = {
			Sam: 'Sam',
			'José Pérez': 'José  Pérez',
			Amélie: 'Amélie',
			'李小龍': '李小龍',
			'김 철수': '김　철수',
			'Zoë ❤️': 'Zoë ❤️',
			'\u{1f469}\u{1f3fd} Dev': '\u{1f469}\u{1f3fd} Dev',
			['é'.repeat(40)]: 'é'.repeat(40),
			"a@b.example ·o'neil-smith_1": "  a@b.example ·o'neil-smith_1 "
		};
		for (const [want, input] of Object.entries(accepted)) {
			const ok = await put(profileA, { displayName: input });
			assert.equal(ok.json?.displayName, want, JSON.stringify(input));
		}
		const state = await profileA.request('GET', '/api/v1/auth/state');
		assert.equal(state.json.user.name, 'Demo A', 'Jellyfin name is unchanged');
		assert.ok(!JSON.stringify(state.json).includes("o'neil"), 'auth state never carries the profile name');
		await put(profileA, { displayName: null });
	}

	// Library refresh preference: same matrix as backend/internal/api/library_prefs_test.go.
	{
		const PREFS = '/api/v1/preferences/library';
		const REFRESH = '/api/v1/library/refresh';
		const libA = new Client(base);
		await libA.login(userA);
		const libA2 = new Client(base);
		await libA2.login(userA);
		const libB = new Client(base);
		await libB.login(userB);
		const put = (client, body, options = {}) => client.request('PUT', PREFS, { body, csrf: true, ...options });
		const shape = (json) => assert.deepEqual(
			Object.keys(json).sort(),
			['lastRefreshedAt', 'nextRefreshAt', 'refreshMinutes', 'refreshing', 'revision']
		);

		assert.equal((await anonymous.request('GET', PREFS)).status, 401);
		assert.equal((await anonymous.request('PUT', PREFS, { body: { refreshMinutes: 20 } })).status, 401);
		assert.equal((await anonymous.request('POST', REFRESH)).status, 401);
		assert.equal((await libA.request('PUT', PREFS, { body: { refreshMinutes: 20 } })).status, 403, 'CSRF');
		assert.equal((await put(libA, { refreshMinutes: 20 }, { origin: false })).status, 403, 'Origin');
		assert.equal((await libA.request('POST', REFRESH)).status, 403, 'CSRF on refresh');

		let got = await libA.request('GET', PREFS);
		assert.equal(got.status, 200);
		shape(got.json);
		assert.equal(got.json.refreshMinutes, 15);
		assert.equal(got.json.revision, 0);
		assert.equal(
			Date.parse(got.json.nextRefreshAt) - Date.parse(got.json.lastRefreshedAt),
			15 * 60_000,
			'the next refresh is one interval after the last'
		);

		got = await put(libA, { refreshMinutes: 45, revision: 0 });
		assert.equal(got.status, 200);
		assert.equal(got.json.refreshMinutes, 45);
		assert.equal(got.json.revision, 1);
		assert.equal((await libA2.request('GET', PREFS)).json.refreshMinutes, 45, 'shared across devices');
		assert.equal((await libB.request('GET', PREFS)).json.refreshMinutes, 15, 'per account');
		for (const minutes of [1, 1440]) {
			assert.equal((await put(libA, { refreshMinutes: minutes })).json.refreshMinutes, minutes);
		}
		const revision = (await libA.request('GET', PREFS)).json.revision;
		const stale = await put(libA, { refreshMinutes: 60, revision: revision - 1 });
		assert.equal(stale.status, 409);
		assert.equal(stale.json.error.code, 'conflict');

		for (const body of [
			{}, null, [], { refreshMinutes: 0 }, { refreshMinutes: -5 }, { refreshMinutes: 1441 }, { refreshMinutes: 2.5 },
			{ refreshMinutes: '15' }, { refreshMinutes: null }, { refreshMinutes: true }, { refreshMinutes: 15, extra: 1 },
			{ refreshMinutes: 15, revision: -1 }, { refreshMinutes: 15, revision: '1' }, { refreshMinutes: 15, revision: null }
		]) {
			const bad = await put(libA, body);
			assert.equal(bad.status, 400, JSON.stringify(body));
			assert.equal(bad.json.error.code, 'invalid_request', JSON.stringify(body));
		}
		assert.equal((await libA.request('GET', PREFS)).json.refreshMinutes, 1440, 'refused writes change nothing');

		// "Refresh now": accepted once, then rate limited per account (30 s).
		const first = await libA.request('POST', REFRESH, { csrf: true });
		assert.equal(first.status, 202);
		shape(first.json);
		assert.equal(first.json.refreshing, true);
		const second = await libA.request('POST', REFRESH, { csrf: true });
		assert.equal(second.status, 429);
		assert.equal(second.json.error.code, 'rate_limited');
		assert.equal(second.headers.get('retry-after'), '30');
		assert.equal((await libB.request('POST', REFRESH, { csrf: true })).status, 202, 'another account is not limited');
	}

	console.log('fixture contract ok');
} finally {
	await app.close();
}
