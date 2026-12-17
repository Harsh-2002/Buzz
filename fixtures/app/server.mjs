import http from 'node:http';
import { createHash, randomBytes, timingSafeEqual } from 'node:crypto';
import { pathToFileURL } from 'node:url';
import { loadSeed, SeedError } from './seed.mjs';
import { artFor, audioFor, downloadAudioFor } from './media.mjs';
import { createPartyFixture } from './party.mjs';
import { createPlaylistFixture } from './playlists.mjs';
import { createProfileFixture } from './profile.mjs';
import { createLibraryPrefsFixture } from './library-prefs.mjs';
import { createDevicesFixture } from './devices.mjs';
import {
	albumDetail,
	albumSummary,
	albumTracks,
	artistDetail,
	artistSummary,
	fuzzyLast,
	genreDetail,
	genreSummary,
	home,
	libraryCounts,
	makeRenditionId,
	matchScore,
	recommend,
	search,
	stateFor,
	trackDto,
	trackVisible,
	visibleAlbums,
	visibleTracks
} from './model.mjs';

const API = '/api/v1';
const SESSION_COOKIE = '__Host-music_session';
const QC_COOKIE = '__Host-music_qc';
const SESSION_MAX_AGE = 30 * 24 * 60 * 60;
const QC_MAX_AGE = 10 * 60;
const BODY_LIMIT = 16 * 1024;
const SUPPORTED_TYPES = new Set(['audio/mpeg', 'audio/mp4', 'audio/aac']);

function containerHas(container, values) {
	return String(container ?? '')
		.toLowerCase()
		.split(',')
		.map((value) => value.trim())
		.some((value) => values.includes(value));
}

// Declared browser formats are an optional query list. Its absence keeps the
// legacy MP3/AAC-only prototype behavior for older clients.
function requestedAudioFormats(url) {
	if (!url.searchParams.has('audioFormats')) return null;
	return new Set(
		url.searchParams
			.getAll('audioFormats')
			.flatMap((value) => value.split(','))
			.map((value) => value.trim().toLowerCase())
			.filter(Boolean)
	);
}

function matchesPlaybackFormat(track, formats) {
	const container = track.playback.container;
	const codec = String(track.playback.codec ?? '').toLowerCase();
	const allows = (token) => formats.has(token);
	return (
		(allows('mp3') && containerHas(container, ['mp3']) && codec === 'mp3') ||
		(allows('aac-adts') && containerHas(container, ['aac', 'adts']) && codec === 'aac') ||
		(allows('aac-mp4') &&
			containerHas(container, ['m4a', 'm4b', 'mp4', 'mov', '3gp', '3g2', 'mj2']) &&
			codec === 'aac') ||
		(allows('alac-mp4') &&
			containerHas(container, ['m4a', 'm4b', 'mp4', 'mov', '3gp', '3g2', 'mj2']) &&
			codec === 'alac') ||
		(allows('flac') && containerHas(container, ['flac']) && codec === 'flac') ||
		(allows('opus-ogg') &&
			containerHas(container, ['ogg', 'oga', 'opus']) &&
			codec === 'opus') ||
		(allows('vorbis-ogg') &&
			containerHas(container, ['ogg', 'oga', 'vorbis']) &&
			codec === 'vorbis') ||
		(allows('opus-webm') && containerHas(container, ['webm']) && codec === 'opus') ||
		(allows('pcm-wav') &&
			containerHas(container, ['wav', 'wave', 'pcm']) &&
			codec.startsWith('pcm'))
	);
}

function downloadPlan(track, formats) {
	if (!track || !track.supported) return null;
	if (formats === null) {
		if (!SUPPORTED_TYPES.has(track.contentType)) return null;
		return { mode: 'original', contentType: track.contentType };
	}
	if (matchesPlaybackFormat(track, formats)) {
		return { mode: 'original', contentType: track.contentType };
	}
	if (formats.has('mp3')) return { mode: 'converted-mp3', contentType: 'audio/mpeg' };
	return null;
}

const collator = new Intl.Collator('en', { sensitivity: 'base', numeric: true });

class HttpError extends Error {
	constructor(status, code, message, extra = {}) {
		super(message);
		this.name = 'HttpError';
		this.status = status;
		this.code = code;
		this.extra = extra;
	}
}

function fail(status, code, message, extra = {}) {
	throw new HttpError(status, code, message, extra);
}

function compareText(a, b) {
	return collator.compare(a ?? '', b ?? '');
}

// The normalized names of the people in a ";"-joined credit ("A; B"), in order
// and without repeats; empty when the name is not such a credit. Only ";"
// splits ("&", "," and "feat." occur inside real names).
function creditMembers(name) {
	if (!name.includes(';')) return [];
	const members = [];
	for (const part of name.split(';')) {
		// The server's artist key: NFKC, trimmed, whitespace collapsed, lowercase.
		const key = part.normalize('NFKC').trim().replace(/\s+/gu, ' ').toLowerCase();
		if (key && !members.includes(key)) members.push(key);
	}
	return members.length >= 2 ? members : [];
}

function normalize(value) {
	return String(value ?? '')
		.normalize('NFKD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.trim();
}

function sha256(value) {
	return createHash('sha256').update(value).digest('hex');
}

function safeEqual(left, right) {
	const a = Buffer.from(left ?? '');
	const b = Buffer.from(right ?? '');
	return a.length === b.length && timingSafeEqual(a, b);
}

function parseCookies(header) {
	const cookies = {};
	for (const part of String(header ?? '').split(';')) {
		const index = part.indexOf('=');
		if (index < 0) continue;
		const name = part.slice(0, index).trim();
		const value = part.slice(index + 1).trim();
		if (!name) continue;
		try {
			cookies[name] = decodeURIComponent(value);
		} catch {
			cookies[name] = value;
		}
	}
	return cookies;
}

function expectedOrigin(req) {
	const forwardedProto = String(req.headers['x-forwarded-proto'] ?? '')
		.split(',')[0]
		.trim();
	const forwardedHost = String(req.headers['x-forwarded-host'] ?? '')
		.split(',')[0]
		.trim();
	const proto = forwardedProto || (req.socket.encrypted ? 'https' : 'http');
	const host = forwardedHost || req.headers.host;
	return host ? `${proto}://${host}` : null;
}

function requireOrigin(req) {
	const origin = req.headers.origin;
	const expected = expectedOrigin(req);
	if (!origin || !expected || origin !== expected) {
		fail(403, 'forbidden', 'Forbidden.');
	}
}

function retryableFor(status) {
	return [429, 500, 502, 503, 504].includes(status);
}

function writeJson(res, status, payload, headers = {}) {
	const body = Buffer.from(JSON.stringify(payload));
	res.statusCode = status;
	res.setHeader('Content-Type', 'application/json; charset=utf-8');
	res.setHeader('Content-Length', body.length);
	res.setHeader('Cache-Control', 'private, no-store');
	res.setHeader('X-Content-Type-Options', 'nosniff');
	res.setHeader('Referrer-Policy', 'no-referrer');
	for (const [name, value] of Object.entries(headers)) res.setHeader(name, value);
	res.end(body);
}

function writeEmpty(res, status, headers = {}) {
	res.statusCode = status;
	res.setHeader('Cache-Control', 'private, no-store');
	res.setHeader('X-Content-Type-Options', 'nosniff');
	res.setHeader('Referrer-Policy', 'no-referrer');
	for (const [name, value] of Object.entries(headers)) res.setHeader(name, value);
	res.end();
}

function writeError(res, error) {
	const status = error.status ?? 500;
	const extra = error.extra ?? {};
	const headers = { ...(extra.headers ?? {}) };
	if (status === 429 && !headers['Retry-After']) headers['Retry-After'] = '60';
	writeJson(
		res,
		status,
		{
			error: {
				code: error.code ?? 'internal',
				message: error.message ?? 'Something went wrong.',
				retryable: extra.retryable ?? retryableFor(status),
				...(extra.field ? { field: extra.field } : {}),
				...(extra.reason ? { reason: extra.reason } : {})
			}
		},
		headers
	);
}

function appendSetCookie(res, value) {
	const existing = res.getHeader('Set-Cookie');
	if (!existing) res.setHeader('Set-Cookie', value);
	else res.setHeader('Set-Cookie', Array.isArray(existing) ? [...existing, value] : [existing, value]);
}

function setCookie(res, name, value, maxAge) {
	const secure = process.env.FIXTURE_INSECURE_COOKIE === '1' ? '' : '; Secure';
	appendSetCookie(
		res,
		`${name}=${value}; Path=/; HttpOnly; SameSite=Lax; Max-Age=${maxAge}${secure}`
	);
}

function clearCookie(res, name) {
	const secure = process.env.FIXTURE_INSECURE_COOKIE === '1' ? '' : '; Secure';
	appendSetCookie(
		res,
		`${name}=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0${secure}`
	);
}

async function readJson(req) {
	const declared = Number(req.headers['content-length']);
	if (Number.isFinite(declared) && declared > BODY_LIMIT) {
		req.resume();
		fail(413, 'body_too_large', 'The request is too large.');
	}
	const chunks = [];
	let total = 0;
	await new Promise((resolve, reject) => {
		req.on('data', (chunk) => {
			total += chunk.length;
			if (total > BODY_LIMIT) {
				reject(new HttpError(413, 'body_too_large', 'The request is too large.'));
				req.destroy();
				return;
			}
			chunks.push(chunk);
		});
		req.on('end', resolve);
		req.on('error', reject);
	});
	if (total === 0) return {};
	const text = Buffer.concat(chunks).toString('utf8');
	try {
		const value = JSON.parse(text);
		if (value === null || typeof value !== 'object' || Array.isArray(value)) {
			fail(400, 'invalid_request', 'Check the request.');
		}
		return value;
	} catch (error) {
		if (error instanceof HttpError) throw error;
		fail(400, 'invalid_request', 'Check the request.');
	}
}

function pageParams(url) {
	const rawLimit = url.searchParams.get('limit');
	const rawOffset = url.searchParams.get('offset');
	const limit = rawLimit === null ? 60 : Number(rawLimit);
	const offset = rawOffset === null ? 0 : Number(rawOffset);
	if (!Number.isInteger(limit) || limit < 1) fail(400, 'invalid_request', 'Check the request.');
	if (!Number.isInteger(offset) || offset < 0) fail(400, 'invalid_request', 'Check the request.');
	return { limit: Math.min(limit, 100), offset: Math.min(offset, 10000) };
}

function paginate(items, url, syncedAt) {
	const { limit, offset } = pageParams(url);
	return {
		items: items.slice(offset, offset + limit),
		offset,
		limit,
		total: items.length,
		hasMore: offset + limit < items.length,
		syncedAt
	};
}

function decadeParam(url) {
	const value = url.searchParams.get('decade');
	if (value === null) return null;
	if (!/^\d{4}$/.test(value)) fail(400, 'invalid_request', 'Check the request.');
	const decade = Number(value);
	return { start: decade, end: decade + 9 };
}

function idParam(value, prefix) {
	if (typeof value !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(value)) {
		fail(400, 'invalid_id', 'Check the request.');
	}
	if (prefix && !value.startsWith(prefix)) fail(404, 'not_found', 'Not found.');
	return value;
}

function ensureMethod(req, methods) {
	if (!methods.includes(req.method)) {
		fail(405, 'method_not_allowed', 'Method not allowed.', {
			headers: { Allow: methods.join(', ') }
		});
	}
}

export function createFixtureServer(model, options = {}) {
	const sessions = new Map();
	const appearanceByUser = new Map();
	const flows = new Map();
	const playSessions = new Map();
	const feedback = new Map();
	const historyIds = new Set();
	const revokedUsers = new Set();
	const failures = new Map();
	const startedAt = new Date().toISOString();
	let quickStarts = 0;

	for (const state of model.userState.values()) {
		for (const event of state.history) historyIds.add(event.eventId);
	}

	const server = http.createServer();
	const handleParty = createPartyFixture(model, {
		currentSession(req) {
			const session = currentSession(req);
			return session && !revokedUsers.has(session.userId) ? session : null;
		},
		ensureMethod, fail, readJson, requireCsrf, sendMedia, sha256, safeEqual, writeEmpty, writeJson,
		parseCookies, setCookie, clearCookie, expectedOrigin, options,
		// The profile name other people see in Party, read lazily because the
		// profile fixture is created below.
		profileName: (userId) => handleProfile.displayNameFor?.(userId) ?? ''
	});
	const playlistFixture = createPlaylistFixture(model, {
		ensureMethod, fail, readJson, requireCsrf, writeEmpty, writeJson
	});
	const handleProfile = createProfileFixture({
		ensureMethod, fail, readJson, requireCsrf, writeJson
	});
	const libraryPrefs = createLibraryPrefsFixture({
		ensureMethod, fail, readJson, requireCsrf, writeJson
	});
	const handleDevices = createDevicesFixture(model, {
		ensureMethod, fail, readJson, requireCsrf, writeEmpty, writeJson,
		now: options.devicesNow
	});

	function currentSession(req) {
		const cookies = parseCookies(req.headers.cookie);
		const raw = cookies[SESSION_COOKIE];
		if (!raw) return null;
		const hash = sha256(raw);
		const session = sessions.get(hash);
		if (!session) return null;
		if (Date.parse(session.expiresAt) <= Date.now()) {
			sessions.delete(hash);
			return null;
		}
		if (Date.now() - session.lastSeenAt > 7 * 24 * 60 * 60 * 1000) {
			sessions.delete(hash);
			return null;
		}
		session.lastSeenAt = Date.now();
		return { ...session, hash };
	}

	function requireSession(req) {
		const session = currentSession(req);
		if (!session) fail(401, 'unauthenticated', 'Sign in to continue.');
		if (revokedUsers.has(session.userId)) {
			fail(401, 'session_revoked', 'Your session has expired. Sign in again.', {
				headers: { 'Set-Cookie': `${SESSION_COOKIE}=; Path=/; Max-Age=0${process.env.FIXTURE_INSECURE_COOKIE === '1' ? '' : '; Secure'}` }
			});
		}
		return session;
	}

	function requireCsrf(req, session) {
		const token = req.headers['x-csrf-token'];
		if (!token || !safeEqual(String(token), session.csrf)) {
			fail(403, 'forbidden', 'Forbidden.');
		}
	}

	function accountEventFor(method, route) {
		if (method === 'PUT' || method === 'DELETE') {
			let m = route.match(/^\/tracks\/([^/]+)\/favorite$/);
			if (m) return { kind: 'favorite-track', fields: { trackId: m[1], favorite: method === 'PUT' } };
			m = route.match(/^\/albums\/([^/]+)\/favorite$/);
			if (m) return { kind: 'favorite-album', fields: { albumId: m[1], favorite: method === 'PUT' } };
		}
		if (method !== 'GET' && method !== 'HEAD' && (route === '/playlists' || route.startsWith('/playlists/'))) {
			return { kind: 'playlists', fields: {} };
		}
		if (method === 'PUT') {
			if (route === '/preferences/appearance') return { kind: 'appearance', fields: {} };
			if (route === '/preferences/profile') return { kind: 'profile', fields: {} };
			if (route === '/preferences/library') return { kind: 'library', fields: {} };
		}
		return null;
	}

	function createSession(userId, deviceId) {
		const token = randomBytes(32).toString('base64url');
		const hash = sha256(token);
		const expiresAt = new Date(Date.now() + SESSION_MAX_AGE * 1000).toISOString();
		sessions.set(hash, {
			userId,
			deviceId,
			csrf: randomBytes(32).toString('base64url'),
			expiresAt,
			createdAt: new Date().toISOString(),
			lastSeenAt: Date.now()
		});
		return { token, hash, session: sessions.get(hash) };
	}

	function accountKey(userId) {
		return `acct_${sha256(`fixture:${model.library.id}:${userId}`).slice(0, 16)}`;
	}

	function userFromRequest(req) {
		const session = currentSession(req);
		if (!session) return null;
		if (revokedUsers.has(session.userId)) return null;
		const user = model.usersById.get(session.userId);
		return user ? { user, session } : null;
	}

	function authState(req) {
		const found = userFromRequest(req);
		if (!found) {
			return {
				authenticated: false,
				csrfToken: null,
				accountKey: null,
				expiresAt: null,
				user: null,
				server: {
					id: 'srv-fixture',
					name: 'Jellyfin',
					version: '12.4.0'
				},
				library: null,
				quickConnectEnabled: model.quickConnectEnabled !== false,
				oidc: { enabled: false, providerName: 'SSO' }
			};
		}
		const state = stateFor(model, found.user.id);
		const counts = libraryCounts(model, state);
		return {
			authenticated: true,
			csrfToken: found.session.csrf,
			accountKey: accountKey(found.user.id),
			expiresAt: found.session.expiresAt,
			user: { id: found.user.id, name: found.user.name },
			server: { id: 'srv-fixture', name: 'Jellyfin', version: '12.4.0' },
			library: {
				id: model.library.id,
				name: model.library.name,
				trackCount: counts.trackCount,
				albumCount: counts.albumCount
			},
			quickConnectEnabled: model.quickConnectEnabled !== false,
			oidc: { enabled: false, providerName: 'SSO' }
		};
	}

	function findUser(username) {
		const key = String(username ?? '').toLowerCase();
		const byUsername = model.usersByUsername.get(key);
		if (byUsername) return byUsername;
		const byId = model.usersById.get(String(username));
		if (byId) return byId;
		return model.users.find((user) => user.name.toLowerCase() === key) ?? null;
	}

	function loginKey(req, username) {
		return `${req.socket.remoteAddress ?? 'unknown'}:${String(username ?? '').toLowerCase()}`;
	}

	async function handleAuth(req, res, url, route) {
		if (req.method === 'POST') {
			requireOrigin(req);
			const session = currentSession(req);
			if (session) requireCsrf(req, session);
		}

		if (route === '/auth/state') {
			ensureMethod(req, ['GET']);
			const session = currentSession(req);
			if (session && revokedUsers.has(session.userId)) {
				clearCookie(res, SESSION_COOKIE);
			}
			writeJson(res, 200, authState(req));
			return;
		}

		if (route === '/auth/oidc/start') {
			ensureMethod(req, ['GET']);
			res.writeHead(302, { Location: '/setup?oidc_error=oidc_unavailable', 'Cache-Control': 'no-store' });
			res.end();
			return;
		}
		if (route === '/auth/oidc/callback') {
			ensureMethod(req, ['GET']);
			res.writeHead(302, { Location: '/setup?oidc_error=oidc_state', 'Cache-Control': 'no-store' });
			res.end();
			return;
		}
		if (route === '/auth/oidc/settings') {
			ensureMethod(req, ['GET', 'PUT']);
			const session = requireSession(req);
			if (req.method === 'PUT') {
				requireOrigin(req);
				requireCsrf(req, session);
			}
			// Fixture accounts do not model Jellyfin administrator status.
			fail(403, 'forbidden', 'Only Jellyfin administrators can manage single sign-on.');
		}
		if (route === '/auth/oidc/link') {
			ensureMethod(req, ['GET', 'DELETE']);
			const session = requireSession(req);
			if (req.method === 'DELETE') {
				requireOrigin(req);
				requireCsrf(req, session);
				writeEmpty(res, 204);
				return;
			}
			writeJson(res, 200, { enabled: false, providerName: 'SSO', linked: false, email: '', linkedAt: null });
			return;
		}
		if (route === '/auth/oidc/link/start') {
			ensureMethod(req, ['POST']);
			const session = requireSession(req);
			requireOrigin(req);
			requireCsrf(req, session);
			fail(409, 'oidc_unavailable', 'Single sign-on is not configured.');
		}

		if (route === '/auth/password') {
			ensureMethod(req, ['POST']);
			const body = await readJson(req);
			const username = String(body.username ?? '');
			const password = String(body.password ?? '');
			const deviceId = String(body.deviceId ?? '');
			if (!/^[A-Za-z0-9._-]{8,64}$/.test(deviceId)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'deviceId' });
			}
			const key = loginKey(req, username);
			const limit = failures.get(key);
			if (limit && limit.reset > Date.now() && limit.count >= 20) {
				fail(429, 'rate_limited', 'Too many attempts. Wait a moment and try again.');
			}
			const user = findUser(username);
			if (!user || !safeEqual(password, user.password)) {
				const value = limit && limit.reset > Date.now() ? limit : { count: 0, reset: Date.now() + 15 * 60 * 1000 };
				value.count += 1;
				failures.set(key, value);
				fail(401, 'invalid_credentials', 'Check your username and password.');
			}
			failures.delete(key);
			revokedUsers.delete(user.id);
			// Fixture-only: each spec signs in to a clean account playback
			// state (docs/FIXTURES.md). No-op while a device stream is open.
			handleDevices.resetPlaybackForLogin?.(user.id);
			const created = createSession(user.id, deviceId);
			setCookie(res, SESSION_COOKIE, created.token, SESSION_MAX_AGE);
			writeJson(res, 200, { authenticated: true });
			return;
		}

		if (route === '/auth/quick-connect/start') {
			ensureMethod(req, ['POST']);
			if (model.quickConnectEnabled === false) {
				fail(409, 'quick_connect_disabled', 'Quick Connect is off.');
			}
			const body = await readJson(req);
			const deviceId = String(body.deviceId ?? '');
			if (!/^[A-Za-z0-9._-]{8,64}$/.test(deviceId)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'deviceId' });
			}
			const scenario = model.scenarios?.quickConnect;
			const useScenario = quickStarts === 0 && scenario?.flowId;
			quickStarts += 1;
			const flowId = useScenario ? scenario.flowId : `qc-flow-${randomBytes(8).toString('hex')}`;
			const code = useScenario ? scenario.code : String(100000 + (randomBytes(4).readUInt32BE(0) % 900000));
			const qcSecret = randomBytes(32).toString('base64url');
			const expiresAt = new Date(Date.now() + QC_MAX_AGE * 1000).toISOString();
			const flow = {
				flowId,
				code,
				qcHash: sha256(qcSecret),
				deviceId,
				userId: scenario?.userId ?? model.quickConnectUserId,
				createdAt: Date.now(),
				expiresAt,
				sessionHash: null,
				completing: null
			};
			flows.set(flowId, flow);
			setCookie(res, QC_COOKIE, qcSecret, QC_MAX_AGE);
			writeJson(res, 201, { flowId, code, expiresAt });
			return;
		}

		const qcStatus = route.match(/^\/auth\/quick-connect\/([^/]+)$/);
		if (qcStatus) {
			ensureMethod(req, ['GET']);
			const flow = flows.get(qcStatus[1]);
			if (!flow) fail(404, 'not_found', 'Not found.');
			const qc = parseCookies(req.headers.cookie)[QC_COOKIE];
			if (!qc || !safeEqual(sha256(qc), flow.qcHash)) fail(403, 'forbidden', 'Forbidden.');
			let state = 'pending';
			if (model.quickConnectEnabled === false) state = 'disabled';
			else if (Date.now() >= Date.parse(flow.expiresAt)) state = 'expired';
			else if (Date.now() - flow.createdAt >= 1000) state = 'authorized';
			writeJson(res, 200, { state, expiresAt: flow.expiresAt });
			return;
		}

		const qcComplete = route.match(/^\/auth\/quick-connect\/([^/]+)\/complete$/);
		if (qcComplete) {
			ensureMethod(req, ['POST']);
			const flow = flows.get(qcComplete[1]);
			if (!flow) fail(404, 'not_found', 'Not found.');
			const qc = parseCookies(req.headers.cookie)[QC_COOKIE];
			if (!qc || !safeEqual(sha256(qc), flow.qcHash)) fail(403, 'forbidden', 'Forbidden.');
			if (Date.now() >= Date.parse(flow.expiresAt)) fail(410, 'expired', 'This code has expired.');
			if (Date.now() - flow.createdAt < 1000) fail(409, 'conflict', 'Approve the code first.');
			if (!flow.completing) {
				flow.completing = (async () => {
					if (flow.sessionHash && sessions.has(flow.sessionHash)) {
						return { authenticated: true };
					}
					const created = createSession(flow.userId, flow.deviceId);
					flow.sessionHash = created.hash;
					flow.sessionToken = created.token;
					return { authenticated: true };
				})();
			}
			const result = await flow.completing;
			if (flow.sessionToken) setCookie(res, SESSION_COOKIE, flow.sessionToken, SESSION_MAX_AGE);
			clearCookie(res, QC_COOKIE);
			writeJson(res, 200, result);
			return;
		}

		if (route === '/auth/logout') {
			ensureMethod(req, ['POST']);
			const session = requireSession(req);
			sessions.delete(session.hash);
			clearCookie(res, SESSION_COOKIE);
			clearCookie(res, QC_COOKIE);
			writeEmpty(res, 204);
			return;
		}

		fail(404, 'not_found', 'Not found.');
	}

	function requireVisibleArtist(state, id) {
		const artist = model.artists.get(id);
		if (!artist) fail(404, 'not_found', 'Not found.');
		const { albumCount, trackCount } = artistSummary(model, state, artist);
		if (albumCount === 0 && trackCount === 0) fail(404, 'not_found', 'Not found.');
		return artist;
	}

	function requireVisibleGenre(state, id) {
		const genre = model.genres.get(id);
		if (!genre) fail(404, 'not_found', 'Not found.');
		const { albumCount, trackCount } = genreSummary(model, state, genre);
		if (albumCount === 0 && trackCount === 0) fail(404, 'not_found', 'Not found.');
		return genre;
	}

	function resolveArtAlbum(state, itemId) {
		const album = model.albums.get(itemId);
		if (album && !state.hidden.has(album.id)) return album;
		const track = model.tracks.get(itemId);
		if (track && trackVisible(track, state) && track.albumId) {
			return model.albums.get(track.albumId) ?? null;
		}
		const artist = model.artists.get(itemId);
		if (!artist) return null;
		const direct = model.albums.get(artist.artAlbumId);
		if (direct && !state.hidden.has(direct.id) && direct.artTag !== null) return direct;
		return (
			visibleAlbums(model, state)
				.filter((candidate) => candidate.artistId === artist.id && candidate.artTag !== null)
				.sort((a, b) => compareText(a.title, b.title) || compareText(a.id, b.id))[0] ?? null
		);
	}

	function sendMedia(req, res, { buffer, etag, contentType, extraHeaders = {} }) {
		const total = buffer.length;
		res.setHeader('Accept-Ranges', 'bytes');
		res.setHeader('ETag', etag);
		res.setHeader('Content-Type', contentType);
		res.setHeader('Cache-Control', 'private, no-store');
		res.setHeader('X-Content-Type-Options', 'nosniff');
		res.setHeader('Referrer-Policy', 'no-referrer');
		for (const [name, value] of Object.entries(extraHeaders)) res.setHeader(name, value);

		let rangeHeader = req.headers.range;
		const ifRange = req.headers['if-range'];
		if (rangeHeader && ifRange && ifRange !== etag && ifRange !== '*') rangeHeader = undefined;

		if (!rangeHeader) {
			res.statusCode = 200;
			res.setHeader('Content-Length', total);
			if (req.method === 'HEAD') {
				res.end();
				return;
			}
			res.end(buffer);
			return;
		}

		const match = /^bytes=(\d*)-(\d*)$/.exec(String(rangeHeader).trim());
		if (!match || (match[1] === '' && match[2] === '')) {
			res.statusCode = 416;
			res.setHeader('Content-Range', `bytes */${total}`);
			res.setHeader('Content-Length', 0);
			res.end();
			return;
		}
		let start;
		let end;
		if (match[1] === '') {
			const suffix = Number(match[2]);
			if (!Number.isInteger(suffix) || suffix <= 0) {
				res.statusCode = 416;
				res.setHeader('Content-Range', `bytes */${total}`);
				res.setHeader('Content-Length', 0);
				res.end();
				return;
			}
			start = Math.max(0, total - suffix);
			end = total - 1;
		} else {
			start = Number(match[1]);
			end = match[2] === '' ? total - 1 : Number(match[2]);
		}
		if (!Number.isInteger(start) || !Number.isInteger(end) || start >= total || end < start) {
			res.statusCode = 416;
			res.setHeader('Content-Range', `bytes */${total}`);
			res.setHeader('Content-Length', 0);
			res.end();
			return;
		}
		end = Math.min(end, total - 1);
		res.statusCode = 206;
		res.setHeader('Content-Range', `bytes ${start}-${end}/${total}`);
		res.setHeader('Content-Length', end - start + 1);
		if (req.method === 'HEAD') {
			res.end();
			return;
		}
		res.end(buffer.subarray(start, end + 1));
	}

	function activePlaySession(sessionHash) {
		for (const play of playSessions.values()) {
			if (play.sessionHash === sessionHash && !play.stopped && !play.replaced) return play;
		}
		return null;
	}

	function appMediaSourceId(trackId) {
		const source = model.fakeUpstream?.tracks?.[trackId];
		return (
			source?.appMediaSourceId ??
			source?.sourceAlias ??
			`src-${String(trackId).replace(/^trk-/, '')}`
		);
	}

	function playbackResponse(play) {
		return {
			trackId: play.trackId,
			playSessionId: play.playSessionId,
			mediaSourceId: play.mediaSourceId,
			streamUrl: `${API}/tracks/${play.trackId}/stream?ps=${encodeURIComponent(play.playSessionId)}`,
			durationMs: play.durationMs,
			playMethod: 'DirectPlay',
			rangeSupported: true,
			serverTimeMs: Date.now(),
			timebase: play.timebase,
			replaced: play.startReplaced ?? false
		};
	}

	function recordHistory(state, event) {
		if (historyIds.has(event.eventId)) return;
		historyIds.add(event.eventId);
		state.history.push(event);
		const play = state.plays.get(event.trackId) ?? {
			playCount: 0,
			lastPlayedAt: null,
			played: false,
			completed: 0,
			started: 0,
			completionRate: 0
		};
		if (event.event === 'complete') {
			play.completed += 1;
			play.playCount += 1;
		}
		if (event.event === 'start') play.started += 1;
		if (event.event !== 'skip') play.played = true;
		play.lastPlayedAt = event.at;
		play.completionRate = play.started > 0 ? play.completed / play.started : play.completed > 0 ? 1 : 0;
		state.plays.set(event.trackId, play);
	}

	async function handle(req, res, url, route) {
		if (url.pathname === '/healthz') {
			ensureMethod(req, ['GET']);
			writeJson(res, 200, { status: 'ok' }, { 'Cache-Control': 'no-store' });
			return;
		}
		if (url.pathname === '/readyz') {
			ensureMethod(req, ['GET']);
			writeJson(
				res,
				200,
				{ status: 'ok', checks: { database: 'ok', jellyfin: 'ok' } },
				{ 'Cache-Control': 'no-store' }
			);
			return;
		}
		if (!url.pathname.startsWith(API)) fail(404, 'not_found', 'Not found.');
		if (!route.startsWith('/auth')) requireOriginIfUnsafe(req);

		if (route === '/radio/availability') {
			ensureMethod(req, ['GET']);
			writeJson(res, 200, { enabled: false, public: false }, { 'Cache-Control': 'no-store' });
			return;
		}

		if (route.startsWith('/auth')) {
			await handleAuth(req, res, url, route);
			return;
		}

		if (route.startsWith('/party/') && (await handleParty.guest(req, res, route))) return;

		const session = requireSession(req);

		if (route === '/devices' || route.startsWith('/devices/')) {
			await handleDevices.handle(req, res, url, route, session);
			return;
		}

		if (route.startsWith('/party/')) {
			await handleParty(req, res, route, session);
			return;
		}

		// Announce a successful change to the account's other live devices.
		{
			const announce = accountEventFor(req.method, route);
			if (announce) {
				res.once('finish', () => {
					if (res.statusCode >= 200 && res.statusCode < 300) {
						const origin = String(req.headers['x-music-client'] ?? '');
						handleDevices.publishAccount?.(session.userId, announce.kind, {
							...announce.fields,
							...(/^[A-Za-z0-9_-]{1,128}$/.test(origin) ? { origin } : {})
						});
					}
				});
			}
		}

		if (route === '/playlists' || route.startsWith('/playlists/')) {
			await playlistFixture.handle(req, res, url, route, session);
			return;
		}

		if (route === '/preferences/profile') {
			await handleProfile(req, res, session);
			return;
		}

		if (route === '/preferences/library') {
			await libraryPrefs.handlePreferences(req, res, session);
			return;
		}

		if (route === '/library/refresh') {
			await libraryPrefs.handleRefresh(req, res, session);
			return;
		}

		if (route === '/preferences/appearance') {
			ensureMethod(req, ['GET', 'PUT']);
			const defaultAppearance = { day: 'mono', night: 'mono', mode: 'system', modeSet: false };
			if (req.method === 'PUT') {
				requireCsrf(req, session);
				const body = await readJson(req);
				const entries = Object.entries(body ?? {});
				if (!entries.length || entries.some(([slot, value]) =>
					(slot === 'mode' && !['system', 'light', 'dark'].includes(value)) ||
					(['day', 'night'].includes(slot) && !['classic', 'mono', 'ocean', 'lilac'].includes(value)) ||
					(!['day', 'night', 'mode'].includes(slot))
				)) fail(400, 'invalid_request', 'Choose a valid palette or theme mode.');
				const current = appearanceByUser.get(session.userId) ?? defaultAppearance;
				appearanceByUser.set(session.userId, {
					...defaultAppearance, ...current, ...body,
					// Only an explicit mode makes the choice explicit; a
					// palette-only write keeps the previous flag.
					modeSet: Object.hasOwn(body, 'mode') ? true : current.modeSet
				});
			}
			writeJson(res, 200, appearanceByUser.get(session.userId) ?? defaultAppearance);
			return;
		}

		if (process.env.FIXTURE_PROJECTION_BUILDING === '1' && isCatalogRoute(route)) {
			fail(503, 'projection_building', 'Preparing your music…', {
				headers: { 'Retry-After': '2' }
			});
		}

		if (route === '/library') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const counts = libraryCounts(model, state);
			const artists = [...model.artists.values()].filter(
				(artist) => artistSummary(model, state, artist).trackCount > 0
			);
			const genres = [...model.genres.values()].filter(
				(genre) => genreSummary(model, state, genre).albumCount > 0
			);
			writeJson(res, 200, {
				library: {
					id: model.library.id,
					name: model.library.name,
					trackCount: counts.trackCount,
					albumCount: counts.albumCount
				},
				projection: {
					state: 'ready',
					truncated: false,
					artistCount: artists.length,
					genreCount: genres.length,
					updatedAt: model.syncedAt
				},
				syncedAt: model.syncedAt
			});
			return;
		}

		if (route === '/albums') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const artistId = url.searchParams.get('artistId');
			if (artistId) requireVisibleArtist(state, artistId);
			const genreId = url.searchParams.get('genreId');
			if (genreId) requireVisibleGenre(state, genreId);
			const decade = decadeParam(url);
			const favorite = url.searchParams.get('favorite') === 'true';
			const query = normalize(url.searchParams.get('q') ?? '');
			const sort = url.searchParams.get('sort') ?? 'title';
			const order = url.searchParams.get('order') === 'desc' ? 'desc' : 'asc';
			if (!['title', 'artist', 'year', 'added', 'played'].includes(sort)) {
				fail(400, 'invalid_request', 'Check the request.');
			}
			const entries = visibleAlbums(model, state)
				.map((album) => {
					const summary = albumSummary(model, state, album);
					const score = query ? matchScore([
						summary.title, summary.artist?.name, ...summary.genres.map((genre) => genre.name)
					], query) : 0;
					return { album, summary, score };
				})
				.filter(({ album, summary }) => {
					if (artistId && album.artistId !== artistId) return false;
					if (genreId && !album.genreIds.includes(genreId)) return false;
					if (decade && (!album.year || album.year < decade.start || album.year > decade.end)) return false;
					if (favorite && !summary.favorite) return false;
					return true;
				})
				.filter(({ score }) => Number.isFinite(score));
			entries.sort((a, b) => {
				let value = 0;
				if (sort === 'title') value = compareText(a.summary.title, b.summary.title);
				else if (sort === 'artist') value = compareText(a.summary.artist?.name, b.summary.artist?.name);
				else if (sort === 'year') value = (a.summary.year ?? 0) - (b.summary.year ?? 0);
				else if (sort === 'added') value = a.summary.addedAt.localeCompare(b.summary.addedAt);
				else value = a.summary.playCount - b.summary.playCount;
				if (order === 'desc') value = -value;
				return fuzzyLast(a, b) || value || compareText(a.album.id, b.album.id);
			});
			writeJson(res, 200, paginate(entries.map((entry) => entry.summary), url, model.syncedAt));
			return;
		}

		const favoriteAlbumMatch = route.match(/^\/albums\/([^/]+)\/favorite$/);
		if (favoriteAlbumMatch) {
			ensureMethod(req, ['PUT', 'DELETE']);
			requireCsrf(req, session);
			const state = stateFor(model, session.userId);
			const album = model.albums.get(idParam(favoriteAlbumMatch[1], 'alb-'));
			if (!album || state.hidden.has(album.id)) fail(404, 'not_found', 'Not found.');
			if (req.method === 'PUT') state.favoriteAlbums.add(album.id);
			else state.favoriteAlbums.delete(album.id);
			writeJson(res, 200, {
				favorite: state.favoriteAlbums.has(album.id),
				album: albumSummary(model, state, album)
			});
			return;
		}

		const albumMatch = route.match(/^\/albums\/([^/]+)$/);
		if (albumMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const album = model.albums.get(idParam(albumMatch[1], 'alb-'));
			if (!album || state.hidden.has(album.id)) fail(404, 'not_found', 'Not found.');
			writeJson(res, 200, albumDetail(model, state, album));
			return;
		}

		if (route === '/artists') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const genreId = url.searchParams.get('genreId');
			if (genreId) requireVisibleGenre(state, genreId);
			const query = normalize(url.searchParams.get('q') ?? '');
			const order = url.searchParams.get('order') === 'desc' ? 'desc' : 'asc';
			const albumArtistsValues = url.searchParams.getAll('albumArtists');
			const albumArtistsRaw = (albumArtistsValues[0] ?? '').trim().toLowerCase();
			if (
				albumArtistsValues.length > 1 ||
				!['', 'true', 'false'].includes(albumArtistsRaw)
			) {
				fail(400, 'invalid_request', 'Invalid albumArtists.', { field: 'albumArtists' });
			}
			const albumArtistsOnly = albumArtistsRaw === 'true';
			const summaries = [...model.artists.values()].map((artist) => ({
				artist,
				summary: artistSummary(model, state, artist)
			}));
			// Normalized names the album-artists list shows before joined credits
			// are hidden; independent of q and genreId.
			const albumArtistKeys = new Set(
				summaries
					.filter(({ summary }) => summary.albumCount > 0 && summary.trackCount > 0)
					.map(({ artist }) => artist.normalizedName)
			);
			const items = summaries
				.filter(({ summary }) => summary.trackCount > 0 || summary.albumCount > 0)
				.filter(({ summary }) => !albumArtistsOnly || summary.albumCount > 0)
				// A ";"-joined credit whose every person is listed is left out of the
				// album-artists list (same rule as the Go server).
				.filter(({ summary }) => {
					if (!albumArtistsOnly) return true;
					const members = creditMembers(summary.name);
					return !(members.length > 0 && members.every((key) => albumArtistKeys.has(key)));
				})
				.filter(({ summary }) => !genreId || summary.genres.some((genre) => genre.id === genreId))
				.map((entry) => ({
					...entry, score: query ? matchScore([entry.summary.name], query) : 0
				}))
				.filter(({ score }) => Number.isFinite(score))
				.sort((a, b) => {
					const left = a.artist.normalizedName;
					const right = b.artist.normalizedName;
					const value = compareText(left, right);
					return fuzzyLast(a, b) || (order === 'desc'
						? -value || compareText(b.artist.id, a.artist.id)
						: value || compareText(a.artist.id, b.artist.id));
				})
				.map((entry) => entry.summary);
			writeJson(res, 200, paginate(items, url, model.syncedAt));
			return;
		}

		const artistMatch = route.match(/^\/artists\/([^/]+)$/);
		if (artistMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const artist = model.artists.get(idParam(artistMatch[1], 'art-'));
			if (!artist) fail(404, 'not_found', 'Not found.');
			const detail = artistDetail(model, state, artist);
			if (detail.albumCount === 0 && detail.trackCount === 0) fail(404, 'not_found', 'Not found.');
			writeJson(res, 200, detail);
			return;
		}

		if (route === '/genres') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const query = normalize(url.searchParams.get('q') ?? '');
			const items = [...model.genres.values()]
				.map((genre) => genreSummary(model, state, genre))
				.filter((summary) => summary.albumCount > 0 || summary.trackCount > 0)
				.map((summary) => ({ summary, score: query ? matchScore([summary.name], query) : 0 }))
				.filter(({ score }) => Number.isFinite(score))
				.sort((a, b) => fuzzyLast(a, b) ||
					compareText(normalize(a.summary.name), normalize(b.summary.name)) ||
					compareText(a.summary.id, b.summary.id))
				.map(({ summary }) => summary);
			writeJson(res, 200, paginate(items, url, model.syncedAt));
			return;
		}

		const genreMatch = route.match(/^\/genres\/([^/]+)$/);
		if (genreMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const genre = model.genres.get(idParam(genreMatch[1], 'gen-'));
			if (!genre) fail(404, 'not_found', 'Not found.');
			const detail = genreDetail(model, state, genre);
			if (detail.albumCount === 0 && detail.trackCount === 0) fail(404, 'not_found', 'Not found.');
			writeJson(res, 200, detail);
			return;
		}

		if (route === '/tracks') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const artistId = url.searchParams.get('artistId');
			if (artistId) requireVisibleArtist(state, artistId);
			const genreId = url.searchParams.get('genreId');
			if (genreId) requireVisibleGenre(state, genreId);
			const albumId = url.searchParams.get('albumId');
			if (albumId) {
				const album = model.albums.get(albumId);
				if (!album || state.hidden.has(album.id)) fail(404, 'not_found', 'Not found.');
			}
			const decade = decadeParam(url);
			const favorite = url.searchParams.get('favorite') === 'true';
			const query = normalize(url.searchParams.get('q') ?? '');
			const sort = url.searchParams.get('sort') ?? 'title';
			const order = url.searchParams.get('order') === 'desc' ? 'desc' : 'asc';
			if (!['title', 'artist', 'album', 'added', 'played', 'duration'].includes(sort)) {
				fail(400, 'invalid_request', 'Check the request.');
			}
			const entries = visibleTracks(model, state)
				.map((track) => {
					const dto = trackDto(model, state, track);
					const album = track.albumId ? model.albums.get(track.albumId) : null;
					const score = query ? matchScore([
						dto.title, dto.artist?.name, dto.album?.title, ...dto.genres.map((genre) => genre.name)
					], query) : 0;
					return { track, dto, album, score };
				})
				.filter(({ track, dto, album }) => {
					if (albumId && track.albumId !== albumId) return false;
					if (artistId && dto.artist?.id !== artistId) return false;
					if (genreId && !dto.genres.some((genre) => genre.id === genreId)) return false;
					if (decade && (!album?.year || album.year < decade.start || album.year > decade.end)) return false;
					if (favorite && !dto.favorite) return false;
					return true;
				})
				.filter(({ score }) => Number.isFinite(score));
			entries.sort((a, b) => {
				let value = 0;
				if (sort === 'title') value = compareText(a.dto.title, b.dto.title);
				else if (sort === 'artist') value = compareText(a.dto.artist?.name, b.dto.artist?.name);
				else if (sort === 'album') value = compareText(a.dto.album?.title, b.dto.album?.title);
				else if (sort === 'added') value = a.dto.addedAt.localeCompare(b.dto.addedAt);
				else if (sort === 'played') value = a.dto.playCount - b.dto.playCount;
				else value = a.dto.durationMs - b.dto.durationMs;
				if (order === 'desc') value = -value;
				return fuzzyLast(a, b) || value || compareText(a.dto.id, b.dto.id);
			});
			writeJson(res, 200, paginate(entries.map((entry) => entry.dto), url, model.syncedAt));
			return;
		}

		const favoriteTrackMatch = route.match(/^\/tracks\/([^/]+)\/favorite$/);
		if (favoriteTrackMatch) {
			ensureMethod(req, ['PUT', 'DELETE']);
			requireCsrf(req, session);
			const state = stateFor(model, session.userId);
			const track = model.tracks.get(idParam(favoriteTrackMatch[1], 'trk-'));
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			if (req.method === 'PUT') state.favoriteTracks.add(track.id);
			else state.favoriteTracks.delete(track.id);
			writeJson(res, 200, { favorite: state.favoriteTracks.has(track.id), track: trackDto(model, state, track) });
			return;
		}

		const streamMatch = route.match(/^\/tracks\/([^/]+)\/stream$/);
		if (streamMatch) {
			ensureMethod(req, ['GET', 'HEAD']);
			const state = stateFor(model, session.userId);
			const trackId = idParam(streamMatch[1], 'trk-');
			const track = model.tracks.get(trackId);
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			const ps = url.searchParams.get('ps');
			if (!ps) fail(403, 'forbidden', 'Forbidden.');
			const play = playSessions.get(ps);
			if (!play || play.sessionHash !== session.hash) fail(403, 'forbidden', 'Forbidden.');
			if (play.replaced) fail(409, 'playback_replaced', 'Playback moved to another track.');
			if (play.stopped) fail(403, 'forbidden', 'Forbidden.');
			if (play.trackId !== trackId) fail(403, 'forbidden', 'Forbidden.');
			const audio = audioFor(track);
			sendMedia(req, res, {
				buffer: audio.buffer,
				etag: audio.etag,
				contentType: audio.contentType
			});
			return;
		}

		const trackMatch = route.match(/^\/tracks\/([^/]+)$/);
		if (trackMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const track = model.tracks.get(idParam(trackMatch[1], 'trk-'));
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			writeJson(res, 200, trackDto(model, state, track));
			return;
		}

		if (route === '/search') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const query = (url.searchParams.get('q') ?? '').trim();
			if (query.length < 1 || query.length > 120) fail(400, 'invalid_request', 'Check the request.');
			const type = url.searchParams.get('type') ?? 'all';
			if (!['all', 'songs', 'albums', 'artists', 'genres'].includes(type)) {
				fail(400, 'invalid_request', 'Check the request.');
			}
			const rawLimit = Number(url.searchParams.get('limit') ?? 12);
			const limit = Math.min(Number.isFinite(rawLimit) && rawLimit > 0 ? Math.floor(rawLimit) : 12, 20);
			writeJson(res, 200, search(model, state, query, type, limit));
			return;
		}

		const artMatch = route.match(/^\/art\/([^/]+)$/);
		if (artMatch) {
			ensureMethod(req, ['GET', 'HEAD']);
			const state = stateFor(model, session.userId);
			const itemId = idParam(artMatch[1]);
			const album = resolveArtAlbum(state, itemId);
			if (!album || album.artTag === null) fail(404, 'not_found', 'Not found.');
			const rawWidth = Number(url.searchParams.get('w') ?? 320);
			if (![160, 320, 640, 1024].includes(rawWidth)) fail(400, 'invalid_request', 'Check the request.');
			const art = artFor(album, rawWidth);
			res.setHeader('Content-Type', 'image/png');
			res.setHeader('Cache-Control', 'private, no-store');
			res.setHeader('ETag', art.etag);
			res.setHeader('X-Content-Type-Options', 'nosniff');
			res.setHeader('Referrer-Policy', 'no-referrer');
			const ifNoneMatch = req.headers['if-none-match'];
			if (ifNoneMatch && (ifNoneMatch === art.etag || ifNoneMatch === '*')) {
				res.statusCode = 304;
				res.end();
				return;
			}
			res.statusCode = 200;
			res.setHeader('Content-Length', art.buffer.length);
			if (req.method === 'HEAD') {
				res.end();
				return;
			}
			res.end(art.buffer);
			return;
		}

		if (route === '/playback/start') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const state = stateFor(model, session.userId);
			const body = await readJson(req);
			const trackId = idParam(String(body.trackId ?? ''), 'trk-');
			const track = model.tracks.get(trackId);
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			if (!track.supported || !SUPPORTED_TYPES.has(track.contentType)) {
				fail(415, 'unsupported_media', "This format can't play here.");
			}
			const requestId = body.requestId ? String(body.requestId) : null;
			if (requestId) {
				const existing = [...playSessions.values()].find(
					(entry) =>
						entry.sessionHash === session.hash &&
						entry.requestId === requestId &&
						entry.trackId === trackId &&
						!entry.stopped &&
						!entry.replaced
				);
				if (existing) {
					writeJson(res, 200, playbackResponse(existing));
					return;
				}
			}
			const previous = activePlaySession(session.hash);
			const replacedPrevious = Boolean(previous);
			if (previous) {
				previous.replaced = true;
				previous.stopped = true;
			}
			const positionMs = Math.max(0, Math.min(Number(body.positionMs ?? 0) || 0, track.durationMs));
			const playSessionId = `ps_${randomBytes(10).toString('hex')}`;
			const timebaseId = `tb_${randomBytes(10).toString('hex')}`;
			const mediaSourceId = appMediaSourceId(trackId);
			const play = {
				sessionHash: session.hash,
				playSessionId,
				trackId,
				mediaSourceId,
				durationMs: track.durationMs,
				timebase: {
					id: timebaseId,
					startedAt: new Date().toISOString(),
					basePositionMs: positionMs
				},
				requestId,
				lastSequence: 0,
				positionMs,
				isPaused: false,
				stopped: false,
				replaced: false,
				startReplaced: replacedPrevious,
				createdAt: Date.now()
			};
			playSessions.set(playSessionId, play);
			writeJson(res, 200, playbackResponse(play));
			return;
		}

		if (route === '/playback/progress') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const play = playSessions.get(String(body.playSessionId ?? ''));
			if (!play) fail(403, 'forbidden', 'Forbidden.');
			if (play.sessionHash !== session.hash) fail(403, 'forbidden', 'Forbidden.');
			if (play.replaced) fail(409, 'playback_replaced', 'Playback moved to another track.');
			if (play.stopped) fail(409, 'conflict', 'Playback session changed.');
			const sequence = Number(body.sequence);
			if (!Number.isInteger(sequence) || sequence < 1) fail(400, 'invalid_request', 'Check the request.');
			const positionMs = Math.max(0, Math.min(Number(body.positionMs ?? 0) || 0, play.durationMs));
			const isPaused = body.isPaused === true;
			if (sequence > play.lastSequence) {
				play.lastSequence = sequence;
				play.positionMs = positionMs;
				play.isPaused = isPaused;
				writeEmpty(res, 204);
				return;
			}
			if (
				sequence === play.lastSequence &&
				positionMs === play.positionMs &&
				isPaused === play.isPaused
			) {
				writeEmpty(res, 204);
				return;
			}
			fail(409, 'conflict', 'Playback progress is out of order.');
		}

		if (route === '/playback/stop') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const play = playSessions.get(String(body.playSessionId ?? ''));
			if (!play) fail(403, 'forbidden', 'Forbidden.');
			if (play.sessionHash !== session.hash) fail(403, 'forbidden', 'Forbidden.');
			if (play.replaced) {
				writeEmpty(res, 204);
				return;
			}
			if (!play.stopped) {
				const sequence = Number(body.sequence);
				const stale = sequence > 0 && sequence < play.lastSequence;
				if (!stale) {
					play.positionMs = Math.max(0, Math.min(Number(body.positionMs ?? play.positionMs) || 0, play.durationMs));
				}
				play.stopped = true;
				const state = stateFor(model, session.userId);
				recordHistory(state, {
					eventId: `stop_${play.playSessionId}`,
					trackId: play.trackId,
					event: body.completed === true && play.positionMs >= play.durationMs - 5000 ? 'complete' : 'skip',
					positionMs: play.positionMs,
					at: new Date().toISOString()
				});
			}
			writeEmpty(res, 204);
			return;
		}

		if (route === '/home') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			writeJson(res, 200, home(model, state, session.userId));
			return;
		}

		if (route === '/recommendations/similar' || route === '/recommendations/next') {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const seedId =
				route === '/recommendations/similar'
					? url.searchParams.get('trackId')
					: url.searchParams.get('seedTrackId');
			if (!seedId) fail(400, 'invalid_request', 'Check the request.');
			const seed = model.tracks.get(idParam(seedId, 'trk-'));
			if (!seed || !trackVisible(seed, state)) fail(404, 'not_found', 'Not found.');
			const excludeParts = (url.searchParams.get('exclude') ?? '')
				.split(',')
				.map((value) => value.trim())
				.filter(Boolean);
			if (excludeParts.length > 100) {
				fail(400, 'invalid_request', 'Too many exclusions.', { field: 'exclude' });
			}
			const exclude = excludeParts.filter((value) => /^[A-Za-z0-9_-]{1,128}$/.test(value));
			const rawLimit = url.searchParams.get('limit');
			let limit = 10;
			if (rawLimit !== null) {
				const parsed = Number(rawLimit);
				if (!Number.isInteger(parsed) || parsed < 1) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'limit' });
				}
				limit = Math.min(parsed, 10);
			}
			const include = url.searchParams.get('include');
			if (include !== null) {
				if (route.endsWith('/next') || include !== 'tracks') {
					fail(400, 'invalid_request', 'Check the request.', { field: 'include' });
				}
			}
			writeJson(
				res,
				200,
				recommend(
					model, state, seed, exclude, limit,
					route.endsWith('/next') ? 'next' : 'similar',
					include === 'tracks'
				)
			);
			return;
		}

		if (route === '/recommendations/feedback') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const feedbackId = String(body.feedbackId ?? '');
			if (!feedbackId) fail(400, 'invalid_request', 'Check the request.', { field: 'feedbackId' });
			if (!['less_like_this', 'dismiss_shelf'].includes(body.action)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'action' });
			}
			if (!feedback.has(feedbackId)) {
				feedback.set(feedbackId, {
					shelfId: String(body.shelfId ?? ''),
					itemId: String(body.itemId ?? ''),
					action: String(body.action ?? ''),
					at: new Date().toISOString()
				});
			}
			writeEmpty(res, 204);
			return;
		}

		if (route === '/history/events') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const events = Array.isArray(body.events) ? body.events : [];
			if (events.length < 1 || events.length > 50) fail(400, 'invalid_request', 'Check the request.');
			const state = stateFor(model, session.userId);
			for (const event of events) {
				const eventId = String(event?.eventId ?? '');
				if (!eventId) fail(400, 'invalid_request', 'Check the request.');
				if (event?.historySegmentId !== undefined && event.historySegmentId !== '' &&
					!/^[A-Za-z0-9_-]{1,128}$/.test(String(event.historySegmentId))) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'historySegmentId' });
				}
				const track = model.tracks.get(String(event?.trackId ?? ''));
				if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
				if (!['start', 'complete', 'skip'].includes(event?.event)) {
					fail(400, 'invalid_request', 'Check the request.');
				}
				if (event?.source !== undefined && !['album', 'search', 'queue', 'shelf', 'download'].includes(event.source)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'source' });
				}
				let at;
				if (event?.at !== undefined) {
					const parsed = new Date(event.at);
					if (Number.isNaN(parsed.getTime())) {
						fail(400, 'invalid_request', 'Check the request.', { field: 'at' });
					}
					at = parsed.toISOString();
				} else {
					at = new Date().toISOString();
				}
				recordHistory(state, {
					eventId,
					trackId: track.id,
					event: event.event,
					positionMs: Math.max(0, Math.min(Number(event.positionMs ?? 0) || 0, track.durationMs)),
					segmentId: typeof event.historySegmentId === 'string' ? event.historySegmentId : '',
					at
				});
			}
			writeEmpty(res, 204);
			return;
		}

		const downloadTrackMatch = route.match(/^\/downloads\/tracks\/([^/]+)$/);
		if (downloadTrackMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const track = model.tracks.get(idParam(downloadTrackMatch[1], 'trk-'));
			if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.');
			const plan = downloadPlan(track, requestedAudioFormats(url));
			if (!plan) fail(415, 'unsupported_media', "This format can't be downloaded here.");
			const audio = downloadAudioFor(track, plan.mode);
			const renditionId = makeRenditionId(track, plan.mode);
			const album = track.albumId ? model.albums.get(track.albumId) : null;
			writeJson(res, 200, {
				state: 'ready',
				trackId: track.id,
				renditionId,
				title: track.title,
				artist: trackDto(model, state, track).artist,
				albumId: track.albumId,
				disc: track.discNumber,
				no: track.trackNumber,
				durationMs: track.durationMs,
				art:
					album && album.artTag !== null
						? { id: album.id, version: album.artTag, url: `/api/v1/art/${album.id}?w=640&v=${encodeURIComponent(album.artTag)}` }
						: null,
				bytes: audio.bytes,
				sha256: audio.sha256,
				etag: audio.etag,
				contentType: audio.contentType,
				url: `/api/v1/downloads/renditions/${renditionId}/file`
			});
			return;
		}

		const downloadAlbumMatch = route.match(/^\/downloads\/albums\/([^/]+)$/);
		if (downloadAlbumMatch) {
			ensureMethod(req, ['GET']);
			const state = stateFor(model, session.userId);
			const album = model.albums.get(idParam(downloadAlbumMatch[1], 'alb-'));
			if (!album || state.hidden.has(album.id)) fail(404, 'not_found', 'Not found.');
			const formats = requestedAudioFormats(url);
			const allTracks = album.trackIds.map((trackId) => model.tracks.get(trackId)).filter(Boolean);
			const available = allTracks
				.filter((track) => trackVisible(track, state))
				.map((track) => ({ track, plan: downloadPlan(track, formats) }))
				.filter((entry) => entry.plan);
			const missing = allTracks
				.filter(
					(track) =>
						!trackVisible(track, state) ||
						downloadPlan(track, formats) === null
				)
				.map((track) => ({
					trackId: track.id,
					disc: track.discNumber,
					no: track.trackNumber,
					title: track.title,
					durationMs: track.durationMs,
					reason: 'unavailable'
				}));
			writeJson(res, 200, {
				state: missing.length > 0 ? 'partial' : 'complete',
				albumId: album.id,
				title: album.title,
				artist: model.artists.get(album.artistId)
					? { id: album.artistId, name: model.artists.get(album.artistId).name }
					: null,
				year: album.year,
				art:
					album.artTag !== null
						? { id: album.id, version: album.artTag, url: `/api/v1/art/${album.id}?w=640&v=${encodeURIComponent(album.artTag)}` }
						: null,
				tracks: available.map(({ track, plan }) => {
					const audio = downloadAudioFor(track, plan.mode);
					const renditionId = makeRenditionId(track, plan.mode);
					return {
						trackId: track.id,
						renditionId,
						disc: track.discNumber,
						no: track.trackNumber,
						title: track.title,
						artist: trackDto(model, state, track).artist,
						durationMs: track.durationMs,
						bytes: audio.bytes,
						sha256: audio.sha256,
						etag: audio.etag,
						contentType: audio.contentType,
						url: `/api/v1/downloads/renditions/${renditionId}/file`
					};
				}),
				missing
			});
			return;
		}

		const renditionMatch = route.match(/^\/downloads\/renditions\/([^/]+)\/file$/);
		if (renditionMatch) {
			ensureMethod(req, ['GET', 'HEAD']);
			const state = stateFor(model, session.userId);
			const renditionId = idParam(renditionMatch[1]);
			let found = null;
			for (const track of model.tracks.values()) {
				for (const mode of ['original', 'converted-mp3']) {
					if (makeRenditionId(track, mode) !== renditionId) continue;
					found = { track, mode };
					break;
				}
				if (found) break;
			}
			if (!found || !trackVisible(found.track, state)) fail(404, 'not_found', 'Not found.');
			if (!found.track.supported) fail(410, 'track_unavailable', "This track isn't available.");
			const audio = downloadAudioFor(found.track, found.mode);
			sendMedia(req, res, {
				buffer: audio.buffer,
				etag: audio.etag,
				contentType: audio.contentType,
				extraHeaders: { 'X-Music-SHA256': audio.sha256 }
			});
			return;
		}

		fail(404, 'not_found', 'Not found.');
	}

	function isCatalogRoute(route) {
		return (
			route === '/library' ||
			route === '/albums' ||
			route.startsWith('/albums/') ||
			route === '/artists' ||
			route.startsWith('/artists/') ||
			route === '/genres' ||
			route.startsWith('/genres/') ||
			route === '/tracks' ||
			route.startsWith('/tracks/') ||
			route === '/search' ||
			route.startsWith('/art/') ||
			route === '/home' ||
			route.startsWith('/recommendations/')
		);
	}

	function requireOriginIfUnsafe(req) {
		if (!['GET', 'HEAD'].includes(req.method)) requireOrigin(req);
	}

	async function handleRequest(req, res) {
		const url = new URL(req.url, 'http://fixture.local');
		const pathname = url.pathname.replace(/\/+$/, '') || '/';
		const route = pathname.startsWith(API) ? pathname.slice(API.length) || '/' : pathname;
		try {
			await handle(req, res, url, route);
		} catch (error) {
			if (res.headersSent) {
				res.end();
				return;
			}
			if (error instanceof HttpError) {
				writeError(res, error);
				return;
			}
			console.error('[fixture] unexpected', error);
			writeError(res, new HttpError(500, 'internal', 'Something went wrong.'));
		}
	}

	server.removeAllListeners('request');
	server.on('request', (req, res) => {
		handleRequest(req, res);
	});

	return {
		server,
		model,
		sessions,
		flows,
		playSessions,
		startedAt,
		sharePlaylist(playlistId, userId, canEdit = false) {
			return playlistFixture.sharePlaylist(playlistId, userId, canEdit);
		},
		revokeUser(userId) {
			revokedUsers.add(userId);
		},
		unrevokeUser(userId) {
			revokedUsers.delete(userId);
		},
		listen(port = 0, host = '127.0.0.1') {
			return new Promise((resolve, reject) => {
				server.once('error', reject);
				server.listen(port, host, () => {
					server.off('error', reject);
					resolve(server.address());
				});
			});
		},
		close() {
			return new Promise((resolve) => server.close(resolve));
		}
	};
}

async function main() {
	const model = loadSeed();
	const roomCap = (name) => {
		const value = Number(process.env[name]);
		return Number.isInteger(value) && value > 0 ? value : undefined;
	};
	const app = createFixtureServer(model, {
		partyMaxRooms: roomCap('FIXTURE_PARTY_MAX_ROOMS'),
		partyMaxPublicRooms: roomCap('FIXTURE_PARTY_MAX_PUBLIC_ROOMS'),
		partyRateLimit: process.env.FIXTURE_PARTY_RATE_LIMIT === '0' ? false : undefined
	});
	const port = Number(process.env.FIXTURE_PORT ?? 4310);
	const host = process.env.FIXTURE_HOST ?? '127.0.0.1';
	const address = await app.listen(port, host);
	console.log(`fixture app listening on http://${host}:${address.port}`);
	console.log(`seed: ${model.path}`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
	main().catch((error) => {
		if (error instanceof SeedError) console.error(error.message);
		else console.error(error);
		process.exitCode = 1;
	});
}
