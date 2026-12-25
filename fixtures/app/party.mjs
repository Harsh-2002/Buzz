import { createHmac, randomBytes } from 'node:crypto';
import { audioFor, MP3_FRAME_BYTES, MP3_FRAME_MS } from './media.mjs';
import { stateFor, trackDto, trackVisible } from './model.mjs';

const ROOM_TTL_MS = 4 * 60 * 60 * 1000;
const MAX_ROOMS = 16;
const MAX_MEMBERS = 8;
const MAX_ENTRIES = 500;
const MAX_NAME = 40;
const DEFAULT_NAME = 'Party room';
const CONTROL_CHARS = /[\u0000-\u001f\u007f-\u009f]/u;

// Public rooms and guests (docs/API.md, Room visibility and Public rooms and
// guests). Mirrors the Go service.
const GUEST_COOKIE = '__Host-music_guest';
const IDENTITY_COOKIE = '__Host-music_guest_id';
const PUBLIC_ROOM_NAME = 'Listening room';
const GUEST_IDLE_MS = 10 * 60 * 1000;
// A guest that loses its seat can still learn why for a short while. The ring
// keeps hashes only, is bounded, and expires; an unknown cookie never matches.
const GUEST_END_TTL_MS = 10 * 60 * 1000;
const MAX_GUEST_ENDS = 128;
const GUEST_END = Object.freeze({
	private: 'private',
	ended: 'ended',
	idle: 'idle',
	removed: 'removed',
	restartOrUnknown: 'restart_or_unknown'
});
const MAX_PUBLIC_ROOMS = 8;
const MAX_GUEST_SESSIONS = 64;
const MAX_GUEST_STREAMS = 32;
const MAX_GUEST_STREAMS_PER_GUEST = 2;
const MAX_GUESTS = 6;
const MAX_JOINED = 64;
const MAX_JOINED_COOKIE_KEYS = 4;
const IDENTITY_TTL_MS = 180 * 24 * 60 * 60 * 1000;
const MAX_IDENTITIES = 5000;
const IDENTITY_MINT_IP_HOUR = 5;
const IDENTITY_MINT_ALL_HOUR = 200;
const IDENTITY_GET_MINUTE = 30;
const IDENTITY_WRITE_MINUTE = 20;
const IDENTITY_VALUE = /^[A-Za-z0-9_-]{43}$/;
const MAX_GUEST_NAME = 24;
const MAX_GUEST_DISPLAY = 200;
const MAX_RATE_ENTRIES = 4096;
const PRESENCE_INTERVAL_MS = 2000;
const JOIN_FAIL_IP_MINUTE = 10;
const JOIN_FAIL_ROOM_IP = 6;
const JOIN_FAIL_GLOBAL = 300;
const JOIN_IP_MINUTE = 20;
const JOIN_IP_HOUR = 60;
const EVENTS_SESSION_MINUTE = 12;
const EVENTS_IP_MINUTE = 60;
const MIN_LINK_MINUTES = 15;
const MAX_LINK_MINUTES = 240;
const DEFAULT_LINK_MINUTES = 120;
// Guest phone listening caps, mirroring the Go service: per guest, per room
// and process-wide admitted streams, plus a per-guest negotiation limit.
const MAX_GUEST_AUDIO_PER_GUEST = 2;
const MAX_GUEST_AUDIO_PER_ROOM = 12;
const MAX_GUEST_AUDIO_STREAMS = 32;
const GUEST_AUDIO_NEGOTIATE_MINUTE = 20;
// Jam parity (docs/API.md): guest search tokens, bounded per room and
// expiring with it; search is rate limited per guest session and per room;
// guest writes share one per-session budget. Auto-advance waits a generous
// fallback for an entry whose duration was never captured.
const MAX_GUEST_TOKENS = 200;
const GUEST_SEARCH_SESSION_MINUTE = 30;
const GUEST_SEARCH_ROOM_MINUTE = 120;
const GUEST_WRITE_SESSION_MINUTE = 60;
const UNKNOWN_DURATION_MS = 30 * 60 * 1000;
const FORMAT_OR_CONTROL = /[\p{Cc}\p{Cf}]/u;
const MAX_POSITION_MS = 922337203685477;
const ID_PATTERN = /^[A-Za-z0-9_-]{1,128}$/;
const CONTEXT_KINDS = new Set([
	'album', 'playlist', 'search', 'shelf', 'songs', 'liked', 'artist', 'genre', 'download', 'similar', 'queue'
]);

// Guest display names mirror backend/internal/api/party_guest_names.go: NFC,
// collapsed whitespace, 1-24 characters; no control or format characters, angle
// brackets, variation selectors (except the two emoji ones), default-ignorable
// or blank-glyph letters, private-use or unassigned code points; a combining
// mark needs a visible base and a base carries at most two. Uniqueness and the
// reserved words use a confusable "skeleton".
const MAX_GUEST_NAME_MARKS = 2;
const BLANK_GLYPHS = new Set([0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x2800, 0x3164, 0xffa0]);
const GUEST_SPACE = /[\p{Zs}\p{Zl}\p{Zp}]/u;
const GUEST_PRINTABLE = /[\p{L}\p{M}\p{N}\p{P}\p{S}]/u;
const DEFAULT_IGNORABLE = /\p{Default_Ignorable_Code_Point}/u;
const GUEST_MARK = /\p{M}/u;
const RESERVED_WORDS = ['host', 'system', 'you', 'admin', 'owner'];

// Look-alikes of a Latin letter, applied case-sensitively before lower-casing.
const CONFUSABLES = new Map(Object.entries({
	I: 'i', l: 'i', 1: 'i', '|': 'i', 0: 'o', 3: 'e', 5: 's', '@': 'a', $: 's'
}).concat([
	[0x0131, 'i'], [0x0269, 'i'], [0x01c0, 'i'],
	[0x0410, 'a'], [0x0430, 'a'], [0x0412, 'b'], [0x0415, 'e'], [0x0435, 'e'], [0x041a, 'k'], [0x043a, 'k'],
	[0x041c, 'm'], [0x041d, 'h'], [0x043d, 'h'], [0x041e, 'o'], [0x043e, 'o'], [0x0420, 'p'], [0x0440, 'p'],
	[0x0421, 'c'], [0x0441, 'c'], [0x0422, 't'], [0x0442, 't'], [0x0423, 'y'], [0x0443, 'y'], [0x0425, 'x'], [0x0445, 'x'],
	[0x0406, 'i'], [0x0456, 'i'], [0x0408, 'j'], [0x0458, 'j'], [0x0405, 's'], [0x0455, 's'], [0x04ba, 'h'], [0x04bb, 'h'],
	[0x0501, 'd'], [0x051b, 'q'], [0x051d, 'w'], [0x04c0, 'i'], [0x04cf, 'i'],
	[0x0391, 'a'], [0x03b1, 'a'], [0x0392, 'b'], [0x0395, 'e'], [0x03b5, 'e'], [0x0396, 'z'], [0x0397, 'h'], [0x03b7, 'n'],
	[0x0399, 'i'], [0x03b9, 'i'], [0x039a, 'k'], [0x03ba, 'k'], [0x039c, 'm'], [0x039d, 'n'], [0x03bd, 'v'], [0x039f, 'o'],
	[0x03bf, 'o'], [0x03a1, 'p'], [0x03c1, 'p'], [0x03a4, 't'], [0x03c4, 't'], [0x03a5, 'y'], [0x03c5, 'u'], [0x03a7, 'x'],
	[0x03c7, 'x'], [0x03c9, 'w'], [0x03b3, 'y'], [0x03bc, 'u'],
	[0x0585, 'o'], [0x057d, 'u']
].map(([key, value]) => [typeof key === 'number' ? String.fromCodePoint(key) : key, value])));

function guestNameRuneAllowed(char) {
	const point = char.codePointAt(0);
	if (point === 0xfe0e || point === 0xfe0f) return true;
	if (char === '<' || char === '>' || BLANK_GLYPHS.has(point)) return false;
	if (FORMAT_OR_CONTROL.test(char)) return false;
	if (GUEST_SPACE.test(char)) return true;
	if (DEFAULT_IGNORABLE.test(char)) return false;
	return GUEST_PRINTABLE.test(char);
}

// Names are judged on their own, never against the invite or the room.
function cleanGuestName(value) {
	if (typeof value !== 'string' || Buffer.byteLength(value, 'utf8') > 192) return null;
	if (!value.isWellFormed()) return null;
	const nfc = value.normalize('NFC');
	for (const char of nfc) {
		if (!guestNameRuneAllowed(char)) return null;
	}
	const name = nfc.split(/[\p{Zs}\p{Zl}\p{Zp}]+/u).filter(Boolean).join(' ');
	const length = Array.from(name).length;
	if (length < 1 || length > MAX_GUEST_NAME) return null;
	let base = '';
	let marks = 0;
	for (const char of name) {
		if (char === ' ') {
			base = ' ';
			marks = 0;
		} else if (GUEST_MARK.test(char)) {
			if (base === '' || base === ' ') return null;
			marks += 1;
			if (marks > MAX_GUEST_NAME_MARKS) return null;
		} else {
			base = char;
			marks = 0;
		}
	}
	return name;
}

function guestSeparator(char) {
	return char === '.' || char === "'" || char === '\u2019' || char === '\u00b7' || char === '\u2022' ||
		GUEST_SPACE.test(char) || /[\p{Pd}\p{Pc}]/u.test(char);
}

function foldGuestName(input) {
	let mapped = '';
	for (const char of input.normalize('NFKC')) mapped += CONFUSABLES.get(char) ?? char;
	let kept = '';
	let all = '';
	for (const char of mapped.toLowerCase().normalize('NFKD')) {
		if (/\p{Mn}/u.test(char)) continue;
		all += char;
		if (!guestSeparator(char)) kept += char;
	}
	return (kept.length > 0 ? kept : all).normalize('NFKC');
}

function guestNameSkeleton(name) {
	let skeleton = name;
	for (let pass = 0; pass < 4; pass += 1) {
		const next = foldGuestName(skeleton);
		if (next === skeleton) break;
		skeleton = next;
	}
	return skeleton;
}

const RESERVED_SKELETONS = new Set(RESERVED_WORDS.map(guestNameSkeleton));

function cleanDisplay(value) {
	let out = '';
	let count = 0;
	for (const char of String(value ?? '').trim()) {
		if (count >= MAX_GUEST_DISPLAY) break;
		if (/\s/u.test(char)) out += ' ';
		else if (FORMAT_OR_CONTROL.test(char)) continue;
		else out += char;
		count += 1;
	}
	return out.split(/\s+/u).filter(Boolean).join(' ');
}

function opaqueId() {
	return randomBytes(24).toString('base64url');
}

function cleanName(value) {
	if (typeof value !== 'string') return null;
	const name = value.normalize('NFC').trim();
	if (!name || Array.from(name).length > MAX_NAME || CONTROL_CHARS.test(name)) return null;
	return name;
}

function cleanContextText(value) {
	if (typeof value !== 'string') return '';
	let out = '';
	let count = 0;
	for (const char of value.trim()) {
		if (count >= 200) break;
		if (FORMAT_OR_CONTROL.test(char)) continue;
		out += char;
		count += 1;
	}
	return out.trim();
}

function cleanContextHref(value) {
	if (typeof value !== 'string') return '';
	const href = value.trim();
	if (!href || Array.from(href).length > 200) return '';
	if (!href.startsWith('/') || href.startsWith('//') || href.includes('\\')) return '';
	for (const char of href) {
		if (FORMAT_OR_CONTROL.test(char) || /\s/u.test(char)) return '';
	}
	return href;
}

function sanitizePartyContext(value) {
	if (value === null || typeof value !== 'object' || Array.isArray(value)) return null;
	const kind = cleanContextText(value.kind);
	if (!CONTEXT_KINDS.has(kind)) return null;
	let id = typeof value.id === 'string' ? value.id.trim() : '';
	if (!ID_PATTERN.test(id)) id = '';
	return {
		kind,
		id,
		title: cleanContextText(value.title),
		href: cleanContextHref(value.href)
	};
}

function readPartyContext(body, fail) {
	if (body.context === undefined) return { present: false, value: null };
	if (body.context === null) return { present: true, value: null };
	if (typeof body.context !== 'object' || Array.isArray(body.context)) {
		fail(400, 'invalid_request', 'Check the play context.', { field: 'context' });
	}
	for (const key of ['kind', 'id', 'title', 'href']) {
		if (body.context[key] !== undefined && typeof body.context[key] !== 'string') {
			fail(400, 'invalid_request', 'Check the play context.', { field: 'context' });
		}
	}
	return { present: true, value: sanitizePartyContext(body.context) };
}

function readTrackIdList(raw, fail) {
	if (!Array.isArray(raw) || !raw.every((id) => typeof id === 'string')) {
		fail(400, 'invalid_request', 'Check the request.', { field: 'trackIds' });
	}
	if (raw.length > MAX_ENTRIES) {
		fail(400, 'invalid_request', 'A party queue holds at most 500 songs.', { field: 'trackIds' });
	}
	for (const id of raw) {
		if (!ID_PATTERN.test(id)) fail(400, 'invalid_id', 'Invalid track.', { field: 'trackIds' });
	}
	return raw;
}

function resolveQueueAnchor(trackIds, currentIndex, positionMs, playing, fail) {
	if (positionMs !== undefined) {
		if (!Number.isSafeInteger(positionMs) || positionMs < 0 || positionMs > MAX_POSITION_MS) {
			fail(400, 'invalid_range', 'Invalid playback anchor.', { field: 'positionMs' });
		}
	}
	const position = positionMs ?? 0;
	if (playing !== undefined && typeof playing !== 'boolean') {
		fail(400, 'invalid_request', 'Check the playback anchor.', { field: 'playing' });
	}
	const play = playing === true;
	let current = null;
	if (currentIndex === null) {
		current = null;
	} else if (currentIndex === undefined) {
		current = trackIds.length > 0 ? 0 : null;
	} else {
		if (!Number.isSafeInteger(currentIndex) || currentIndex < 0 || currentIndex >= trackIds.length) {
			fail(400, 'invalid_range', 'Invalid playback anchor.', { field: 'currentIndex' });
		}
		current = currentIndex;
	}
	if (current === null) {
		if (play) fail(400, 'invalid_request', 'Playback needs a current song.', { field: 'playing' });
		if (position !== 0) fail(400, 'invalid_request', 'Playback without a current song must be at 0.', { field: 'positionMs' });
	}
	return { currentIndex: current, positionMs: position, playing: play };
}

// An IPv6 address is reduced to its /64, an IPv4-mapped address to its IPv4.
export function limiterKey(raw) {
	let address = String(raw).split('%')[0].toLowerCase();
	const mapped = address.match(/^::ffff:(\d+\.\d+\.\d+\.\d+)$/);
	if (mapped) return mapped[1];
	if (!address.includes(':')) return address;
	const [head, tail] = address.split('::');
	const first = head === '' ? [] : head.split(':');
	const last = tail === undefined || tail === '' ? [] : tail.split(':');
	const groups = tail === undefined
		? first
		: [...first, ...Array(Math.max(0, 8 - first.length - last.length)).fill('0'), ...last];
	if (groups.length !== 8) return address;
	return `${groups.slice(0, 4).map((group) => Number.parseInt(group || '0', 16).toString(16)).join(':')}::/64`;
}

export function createPartyFixture(model, {
	currentSession, ensureMethod, fail, readJson, requireCsrf, sendMedia, sha256, safeEqual, writeEmpty, writeJson,
	parseCookies, setCookie, clearCookie, expectedOrigin, profileName = () => '', options = {}
}) {
	// NOTE: this fixture stays in-memory. Room persistence across a
	// restart is a Go-service behaviour (SQLite write-through in
	// backend/internal/api/party_persist.go); the fixture mirrors the
	// wire contract only, so contract tests here do not cover restart
	// restore — the Go tests and the tear model test do.
	const rooms = new Map();
	// Public rooms are a per-room host choice: there is no server switch. The
	// guest cap and the room caps are test hooks (options.partyMaxGuests,
	// options.partyMaxRooms, options.partyMaxPublicRooms): browser specs run
	// many rooms against one long-lived fixture, and rooms a spec leaves open
	// would otherwise exhaust the production caps mid-run.
	const maxGuests = options.partyMaxGuests ?? MAX_GUESTS;
	const maxRooms = options.partyMaxRooms ?? MAX_ROOMS;
	const maxPublicRooms = options.partyMaxPublicRooms ?? MAX_PUBLIC_ROOMS;
	const radioEnabled = options.partyRadioEnabled === true;
	const guests = new Map(); // SHA-256 of the room-cookie token -> session
	let guestAudioTotal = 0; // admitted guest audio streams, process-wide
	// End reasons for sessions that just left: `${sha256(roomId)}.${tokenHash}`
	// -> { reason, expiresAt, seq }. No raw room ID or cookie token is kept.
	const guestEnds = new Map();
	let guestEndSeq = 0;
	// Remembered devices: SHA-256 of the identity cookie value -> {name, created, lastSeen}.
	const identities = new Map();
	const limiter = new Map();

	// The shared seed has two listeners. Party needs further browser identities
	// to cover multi-member presence, host transfer and an unbroken email-style
	// display name (`demo-long`) without forking the seed.
	for (const extra of [
		{ id: 'usr-c', name: 'Demo C', username: 'demo-c' },
		{
			id: 'usr-long',
			name: 'a.very.long.household.member.name.without.any.breaks@music-server.example.invalid',
			username: 'demo-long'
		}
	]) {
		if (model.usersByUsername.has(extra.username)) continue;
		const user = { ...extra, password: 'fixture', favorites: [] };
		model.users.push(user);
		model.usersById.set(user.id, user);
		model.usersByUsername.set(user.username, user);
		model.userState.set(user.id, {
			favoriteTracks: new Set(),
			favoriteAlbums: new Set(),
			hidden: new Set(),
			history: [],
			plays: new Map(),
			continueEvent: null
		});
	}

	// Party-only sources keep the shared catalog untouched while proving both
	// negotiation paths: a direct Opus file and a track the fixture cannot
	// convert. They are reachable by track ID, not by search or catalog reads.
	const partyExtras = [
		{
			id: 'trk-party-opus',
			albumId: 'alb-1',
			artistIds: ['art-1'],
			title: 'Party Opus Test',
			discNumber: 1,
			trackNumber: 90,
			durationMs: 180000,
			genreIds: ['gen-1'],
			addedAt: model.syncedAt,
			supported: true,
			playback: {
				container: 'ogg',
				codec: 'opus',
				bitrateKbps: 160,
				sampleRateHz: 48000,
				channels: 2
			},
			contentType: 'audio/ogg',
			hiddenFor: []
		},
		{
			id: 'trk-party-flac',
			albumId: 'alb-1',
			artistIds: ['art-1'],
			title: 'Party Locked Test',
			discNumber: 1,
			trackNumber: 91,
			durationMs: 120000,
			genreIds: ['gen-1'],
			addedAt: model.syncedAt,
			supported: true,
			playback: {
				container: 'flac',
				codec: 'flac',
				bitrateKbps: 900,
				sampleRateHz: 44100,
				channels: 2
			},
			contentType: 'audio/flac',
			hiddenFor: []
		}
	];
	const unconvertible = new Set(['trk-party-flac']);
	const partyModel = {
		...model,
		tracks: new Map([...model.tracks, ...partyExtras.map((track) => [track.id, track])])
	};

	function recordGuestEnd(roomId, tokenHash, reason) {
		if (!tokenHash || !reason) return;
		const now = Date.now();
		for (const [key, entry] of guestEnds) {
			if (now >= entry.expiresAt) guestEnds.delete(key);
		}
		const key = `${sha256(roomId)}.${tokenHash}`;
		const existing = guestEnds.get(key);
		if (existing) {
			existing.reason = reason;
			existing.expiresAt = now + GUEST_END_TTL_MS;
			return;
		}
		if (guestEnds.size >= MAX_GUEST_ENDS) {
			let oldestKey = null;
			let oldestSeq = Infinity;
			for (const [other, entry] of guestEnds) {
				if (entry.seq < oldestSeq) {
					oldestKey = other;
					oldestSeq = entry.seq;
				}
			}
			if (oldestKey !== null) guestEnds.delete(oldestKey);
		}
		guestEndSeq += 1;
		guestEnds.set(key, { reason, expiresAt: now + GUEST_END_TTL_MS, seq: guestEndSeq });
	}

	// Lifting a ban deletes the ring entries for the ban's recorded room
	// cookies, so a browser let back in is not told "removed" again by its
	// stale cookie on the next landing.
	function forgetGuestEnds(roomId, tokenHashes) {
		const roomHash = sha256(roomId);
		for (const tokenHash of tokenHashes ?? []) guestEnds.delete(`${roomHash}.${tokenHash}`);
	}

	function guestEndReason(roomId, tokenHash) {
		if (!tokenHash) return '';
		const key = `${sha256(roomId)}.${tokenHash}`;
		const entry = guestEnds.get(key);
		if (!entry) return '';
		if (Date.now() >= entry.expiresAt) {
			guestEnds.delete(key);
			return '';
		}
		return entry.reason;
	}

	function closeRoom(room) {
		room.closed = true;
		if (room.advanceTimer) {
			clearTimeout(room.advanceTimer);
			room.advanceTimer = null;
		}
		rooms.delete(room.id);
		for (const member of room.members.values()) {
			if (member.guest) recordGuestEnd(room.id, member.tokenHash, GUEST_END.ended);
		}
		for (const listener of room.listeners) {
			// A guest learns why; a member stream keeps the older silent close.
			listener.end(listener.guest ? GUEST_END.ended : '');
		}
		room.listeners.clear();
		for (const [hash, session] of guests) {
			if (session.roomId === room.id) guests.delete(hash);
		}
	}

	function guestCount(room) {
		let count = 0;
		for (const member of room.members.values()) if (member.guest) count += 1;
		return count;
	}

	function guestMeta(room) {
		return {
			expiresAt: new Date(room.guestExpiresAt).toISOString(),
			joined: guestCount(room),
			max: room.guestMax
		};
	}

	function sweepGuests() {
		const now = Date.now();
		for (const session of [...guests.values()]) {
			if (now >= session.expiresAt) revokeGuest(session, { reason: GUEST_END.ended });
			else if (now >= session.idleExpiresAt) revokeGuest(session, { reason: GUEST_END.idle });
		}
	}

	function pruneRooms() {
		for (const room of rooms.values()) {
			if (room.expiresAt <= Date.now()) closeRoom(room);
		}
		sweepGuests();
	}

	// A guest seat is its session: revoking one removes both.
	function revokeGuest(session, { ban = false, reason = '' } = {}) {
		const room = rooms.get(session.roomId);
		const member = room?.members.get(session.memberId);
		if (room && member?.guest) {
			removeMember(room, member, ban, reason);
			publish(room);
		} else {
			if (reason) recordGuestEnd(session.roomId, session.hash, reason);
			guests.delete(session.hash);
		}
	}

	// --- the joined list ---------------------------------------------------
	// One record per person who ever sat in the room, for the life of the room.
	// Bans live on these records, so a ban follows the person and not the
	// session or cookie: a member by Jellyfin account, a guest by identity
	// hash and by the room cookie whose seat was removed.
	let banSeq = 0;

	function recordOf(room, member) {
		return room.joined.find((rec) => rec.id === member.joinedId) ?? null;
	}

	// The person's current seat; the host's seat wins when an account holds two.
	function seatOf(room, rec) {
		let found = null;
		for (const member of room.members.values()) {
			if (member.joinedId !== rec.id) continue;
			if (member.id === room.hostId) return member;
			found ??= member;
		}
		return found;
	}

	function addJoined(room, rec) {
		if (room.joined.length >= MAX_JOINED) {
			let victim = room.joined.findIndex((other) => !seatOf(room, other) && !other.banned);
			if (victim < 0) {
				for (const [index, other] of room.joined.entries()) {
					if (!seatOf(room, other) && (victim < 0 || other.banSeq < room.joined[victim].banSeq)) victim = index;
				}
			}
			room.joined.splice(victim < 0 ? 0 : victim, 1);
		}
		room.joined.push(rec);
	}

	function seatMemberRecord(room, userId, name) {
		let rec = userId ? room.joined.find((item) => !item.guest && item.userId === userId) : null;
		if (!rec) {
			rec = { id: `jn_${randomBytes(9).toString('base64url')}`, guest: false, userId, cookieHashes: [], first: Date.now(), banned: false, banSeq: 0 };
			addJoined(room, rec);
		}
		rec.name = name;
		rec.last = Date.now();
		return rec;
	}

	function seatGuestRecord(room, identityHash, name) {
		let rec = identityHash ? room.joined.find((item) => item.guest && item.identityHash === identityHash) : null;
		if (!rec) {
			rec = {
				id: `jn_${randomBytes(9).toString('base64url')}`, guest: true, identityHash: identityHash || '',
				cookieHashes: [], first: Date.now(), banned: false, banSeq: 0
			};
			addJoined(room, rec);
		}
		rec.name = name;
		rec.last = Date.now();
		return rec;
	}

	function memberBarred(room, userId) {
		return Boolean(userId) && room.joined.some((rec) => !rec.guest && rec.userId === userId && rec.banned);
	}

	function guestBarred(room, identityHash, cookieHash) {
		return room.joined.some((rec) => rec.guest && rec.banned &&
			((identityHash && rec.identityHash === identityHash) || (cookieHash && rec.cookieHashes.includes(cookieHash))));
	}

	// Unique among the guests currently in the room (a guest who left, was
	// forgotten or was removed releases their name; a ban is on the identity and
	// cookie, never on a name), and never against member names, so a guess can
	// never confirm who is signed in.
	function guestNameTaken(room, name, except = null) {
		const skeleton = guestNameSkeleton(name);
		return room.joined.some((rec) => rec.guest && rec !== except && seatOf(room, rec) !== null &&
			guestNameSkeleton(rec.name) === skeleton);
	}

	function trackFor(state, trackId) {
		const track = partyModel.tracks.get(trackId);
		return track && trackVisible(track, state) ? track : null;
	}

	function trackFormat(track) {
		const container = String(track.playback.container).toLowerCase();
		const codec = String(track.playback.codec).toLowerCase();
		if (container === 'mp3' && codec === 'mp3') return 'mp3';
		if ((container === 'aac' || container === 'adts') && codec === 'aac') return 'aac-adts';
		if (['m4a', 'm4b', 'mp4', 'mov', '3gp', '3g2', 'mj2'].includes(container)) {
			if (codec === 'aac') return 'aac-mp4';
			if (codec === 'alac') return 'alac-mp4';
		}
		if (container === 'flac' && codec === 'flac') return 'flac';
		if (['ogg', 'oga', 'opus'].includes(container) && codec === 'opus') return 'opus-ogg';
		if (['ogg', 'oga', 'vorbis'].includes(container) && codec === 'vorbis') return 'vorbis-ogg';
		if (container === 'webm' && codec === 'opus') return 'opus-webm';
		if (['wav', 'wave', 'pcm'].includes(container) && codec.startsWith('pcm')) return 'pcm-wav';
		return null;
	}

	function requestedFormats(query) {
		if (!query.has('formats')) return { tokens: null, explicit: false };
		const tokens = new Set(
			(query.get('formats') ?? '')
				.split(',')
				.map((token) => token.trim().toLowerCase())
				.filter(Boolean)
		);
		return { tokens, explicit: true };
	}

	function directAllowed(track, formats) {
		const token = trackFormat(track);
		if (formats.tokens === null) return token === 'mp3';
		return token !== null && formats.tokens.has(token);
	}

	function convertible(track) {
		return !unconvertible.has(track.id);
	}

	function requestedPosition(query, track) {
		const raw = query.get('positionMs');
		if (raw === null) return 0;
		const value = Number(raw);
		if (!Number.isSafeInteger(value) || value < 0) {
			fail(400, 'invalid_range', 'Invalid audio position.');
		}
		return Math.min(value, track.durationMs);
	}

	function progressiveBase(track, positionMs) {
		return Math.max(0, Math.min(positionMs, track.durationMs - 5000));
	}

	const partyMp3Cache = new Map();

	function partyMP3(track) {
		const cached = partyMp3Cache.get(track.id);
		if (cached && cached.durationMs === track.durationMs) return cached;
		const frames = Math.max(1, Math.round(track.durationMs / MP3_FRAME_MS));
		const buffer = Buffer.alloc(frames * MP3_FRAME_BYTES);
		const header = Buffer.from([0xff, 0xfb, 0x90, 0x00]);
		for (let frame = 0; frame < frames; frame += 1) {
			header.copy(buffer, frame * MP3_FRAME_BYTES);
		}
		const value = {
			buffer,
			etag: `"party-${track.id}-${buffer.length}"`,
			contentType: 'audio/mpeg',
			durationMs: track.durationMs
		};
		partyMp3Cache.set(track.id, value);
		return value;
	}

	function sendProgressive(req, res, track, positionMs) {
		const base = progressiveBase(track, positionMs);
		const media = track.contentType === 'audio/mpeg' ? audioFor(track) : partyMP3(track);
		const frames = Math.floor(base / MP3_FRAME_MS);
		const offset = Math.min(media.buffer.length, frames * MP3_FRAME_BYTES);
		const body = media.buffer.subarray(offset);
		res.statusCode = 200;
		res.setHeader('Content-Type', 'audio/mpeg');
		res.setHeader('Accept-Ranges', 'none');
		res.setHeader('Cache-Control', 'private, no-store');
		res.setHeader('X-Content-Type-Options', 'nosniff');
		res.setHeader('X-Party-Playback-Mode', 'progressive');
		res.setHeader('X-Party-Base-Position-Ms', String(base));
		if (req.method === 'HEAD') {
			res.end();
			return;
		}
		res.end(body);
	}

	function partyStreamQuery(formats, positionMs) {
		const query = new URLSearchParams();
		if (formats.explicit) query.set('formats', [...formats.tokens].join(','));
		query.set('positionMs', String(positionMs));
		return `?${query}`;
	}

	function audioPlan(track, formats, positionMs) {
		if (directAllowed(track, formats)) {
			return { mode: 'direct', contentType: track.contentType, basePositionMs: 0 };
		}
		if (!convertible(track)) {
			fail(415, 'unsupported_media', "This song wasn't playable with this device.");
		}
		return {
			mode: 'progressive',
			contentType: 'audio/mpeg',
			basePositionMs: progressiveBase(track, positionMs)
		};
	}

	// The name others see: the profile name when there is one, and only then
	// the sign-in name. Captured when a member creates or joins a room.
	function displayName(session) {
		return profileName(session.userId) || model.usersById.get(session.userId)?.name || 'Listener';
	}

	// What a guest is shown for a seat: a guest's own name, a member's profile
	// name, and "Listener" for a member without one, so a Jellyfin username
	// (often an email address) never reaches a guest.
	function guestVisibleName(item) {
		return item.guest || item.hasProfile ? item.name : 'Listener';
	}

	function isHost(room, member) {
		return Boolean(member) && room.hostId === member.id;
	}

	function memberOnline(room, member) {
		for (const listener of room.listeners) {
			if (listener.memberId === member.id) return true;
		}
		return false;
	}

	function snapshot(room, member) {
		const state = stateFor(model, member.userId);
		return {
			id: room.id,
			name: room.name,
			source: room.source,
			radioListeningAllowed: radioEnabled,
			visibility: room.public ? 'public' : 'private',
			revision: room.revision,
			host: isHost(room, member),
			you: member.id,
			members: [...room.members.values()].map((item) => ({
				id: item.id,
				name: item.name,
				host: item.id === room.hostId,
				online: memberOnline(room, item),
				kind: item.guest ? 'guest' : 'member'
			})),
			...(room.public && isHost(room, member) ? { guest: guestMeta(room) } : {}),
			settings: {
				membersCanAdd: room.membersCanAdd,
				membersCanControl: room.membersCanControl,
				guestAudio: Boolean(room.guestAudioEnabled)
			},
			context: room.context ? { ...room.context } : null,
			limits: { members: MAX_MEMBERS, entries: MAX_ENTRIES },
			entries: room.entries.map((entry) => {
				const track = trackFor(state, entry.trackId);
				return {
					id: entry.id,
					addedBy: room.members.has(entry.addedById) ? entry.addedById : null,
					addedByName: entry.addedByName,
					track: track ? trackDto(partyModel, state, track) : null
				};
			}),
			playback: { ...room.playback, serverTime: new Date().toISOString() }
		};
	}

	function makePartyEntry(room, member, trackId) {
		const state = stateFor(model, member.userId);
		const track = trackFor(state, trackId);
		if (!track) fail(404, 'not_found', 'Track not found.');
		const dto = trackDto(partyModel, state, track);
		return {
			id: opaqueId(),
			trackId: track.id,
			addedById: member.id,
			addedByName: member.name,
			title: cleanDisplay(dto.title) || 'Untitled',
			artist: cleanDisplay(dto.artist?.name) || null,
			durationMs: Math.max(0, dto.durationMs)
		};
	}

	function requestedAudioFormats(value) {
		if (value === undefined || value === null) return { tokens: null, explicit: false };
		if (!Array.isArray(value) || !value.every((token) => typeof token === 'string')) {
			fail(400, 'invalid_request', 'Check the playback formats.');
		}
		return {
			tokens: new Set(value.map((token) => token.trim().toLowerCase()).filter(Boolean)),
			explicit: true
		};
	}

	function publish(room) {
		if (room.closed) return;
		room.revision += 1;
		for (const listener of room.listeners) listener.sendRevision();
		// Every room change re-arms the server-side auto-advance timer, so
		// no client device has to report the end of a song.
		armAdvance(room);
	}

	// --- server-side auto-advance -------------------------------------------
	// While playing, when the projected position reaches the current
	// entry's duration the room moves on by itself: the next entry at 0, or
	// at the end of the queue the last entry paused at its end position.

	function entryDuration(entry) {
		return entry.durationMs > 0 ? entry.durationMs : UNKNOWN_DURATION_MS;
	}

	function advanceDelay(room) {
		const playback = room.playback;
		if (room.source !== 'queue' || !playback.playing || !playback.entryId) return null;
		const index = room.entries.findIndex((entry) => entry.id === playback.entryId);
		if (index < 0) return null;
		const anchored = Date.parse(playback.anchoredAt ?? '');
		const elapsed = Number.isFinite(anchored) ? Math.max(0, Date.now() - anchored) : 0;
		return entryDuration(room.entries[index]) - (playback.positionMs + elapsed);
	}

	function setSource(room, source) {
		if (room.source === source) return;
		if (source === 'radio' && room.playback.playing) {
			const remaining = advanceDelay(room);
			const entry = room.entries.find((item) => item.id === room.playback.entryId);
			if (entry && remaining !== null) {
				room.playback.positionMs = entryDuration(entry) - Math.max(0, remaining);
			}
			room.playback.playing = false;
			room.playback.anchoredAt = new Date().toISOString();
		}
		room.source = source;
	}

	function armAdvance(room) {
		if (room.advanceTimer) {
			clearTimeout(room.advanceTimer);
			room.advanceTimer = null;
		}
		if (room.closed || rooms.get(room.id) !== room) return;
		const delay = advanceDelay(room);
		if (delay === null) return;
		room.advanceTimer = setTimeout(() => {
			room.advanceTimer = null;
			if (advanceDue(room)) publish(room);
			else armAdvance(room);
		}, Math.max(0, delay));
		// A long song must not keep a test process (or the fixture) alive.
		room.advanceTimer.unref?.();
	}

	function advanceDue(room) {
		if (room.closed || rooms.get(room.id) !== room) return false;
		const delay = advanceDelay(room);
		if (delay === null || delay > 0) return false;
		applyAdvance(room);
		return true;
	}

	function applyAdvance(room) {
		const index = room.entries.findIndex((entry) => entry.id === room.playback.entryId);
		if (index < 0) return;
		const now = new Date().toISOString();
		if (index + 1 < room.entries.length) {
			room.playback = { entryId: room.entries[index + 1].id, playing: true, positionMs: 0, anchoredAt: now };
		} else {
			room.playback = {
				entryId: room.entries[index].id,
				playing: false,
				positionMs: entryDuration(room.entries[index]),
				anchoredAt: now
			};
		}
	}

	// Guest presence (a guest's first stream opening or its last one closing)
	// is visible state but not room content: it never moves the revision. Each
	// stream is told with a coalesced presence event instead, the first change
	// after a quiet period at once and later ones folded into one event.
	function presenceChanged(room) {
		if (room.closed) return;
		room.presence += 1;
		for (const listener of room.listeners) listener.notifyPresence();
	}

	function events(room, req, res, member, guestSession = null) {
		res.writeHead(200, {
			'Content-Type': 'text/event-stream',
			'Cache-Control': 'private, no-store',
			'X-Accel-Buffering': 'no'
		});
		const first = !memberOnline(room, member);
		const guest = guestSession !== null;
		let lastPresence = 0;
		let presenceTimer = null;
		const sendPresence = () => {
			presenceTimer = null;
			if (res.writableEnded) return;
			lastPresence = Date.now();
			res.write(`event: presence\ndata: ${room.presence}\n\n`);
		};
		const listener = {
			memberId: member.id,
			guest,
			response: res,
			// end writes the final guest reason before closing. Members keep the
			// older silent close, so no end event ever reaches them.
			end(reason) {
				if (res.writableEnded) return;
				if (reason) res.write(`event: end\ndata: ${JSON.stringify({ reason })}\n\n`);
				res.end();
			},
			sendRevision() {
				if (res.writableEnded) return;
				if (room.closed || room.members.get(member.id) !== member) {
					listener.end(guest ? (room.closed ? GUEST_END.ended : guestEndReason(room.id, member.tokenHash)) : '');
					return;
				}
				res.write(`event: revision\ndata: ${room.revision}\n\n`);
			},
			notifyPresence() {
				if (res.writableEnded) return;
				const wait = PRESENCE_INTERVAL_MS - (Date.now() - lastPresence);
				if (wait <= 0) sendPresence();
				else if (presenceTimer === null) presenceTimer = setTimeout(sendPresence, wait);
			}
		};
		const heartbeat = setInterval(() => {
			if (guestSession && !res.writableEnded) {
				// An open stream is an active guest.
				if (guests.get(guestSession.hash) === guestSession) {
					guestSession.idleExpiresAt = Date.now() + GUEST_IDLE_MS;
				}
			}
			pruneRooms();
			if (res.writableEnded) return;
			if (room.closed) listener.end(guest ? GUEST_END.ended : '');
			else if (room.members.get(member.id) !== member) {
				listener.end(guest ? guestEndReason(room.id, member.tokenHash) : '');
			} else res.write(': keepalive\n\n');
		}, 15_000);
		room.listeners.add(listener);
		let detached = false;
		res.once('close', () => {
			if (detached) return;
			detached = true;
			clearInterval(heartbeat);
			clearTimeout(presenceTimer);
			room.listeners.delete(listener);
			// Presence is visible room state: let the remaining members know.
			if (!room.closed && rooms.get(room.id) === room && !memberOnline(room, member)) {
				if (guest) presenceChanged(room);
				else publish(room);
			}
		});
		listener.sendRevision();
		if (first) {
			if (guest) presenceChanged(room);
			else publish(room);
		}
	}

	function removeMember(room, target, ban, reason = '') {
		if (ban && !target.guest) {
			// Removing the host's own other session must not bar the host.
			const host = room.members.get(room.hostId);
			if (host?.userId && host.userId === target.userId) ban = false;
		}
		room.members.delete(target.id);
		const rec = recordOf(room, target);
		if (target.guest) {
			// Banning a guest keeps the room-cookie hash on its record, so that
			// browser stays out whatever its identity.
			if (ban && rec && !rec.cookieHashes.includes(target.tokenHash)) {
				if (rec.cookieHashes.length >= MAX_JOINED_COOKIE_KEYS) rec.cookieHashes.shift();
				rec.cookieHashes.push(target.tokenHash);
			}
			if (reason) recordGuestEnd(room.id, target.tokenHash, reason);
			guests.delete(target.tokenHash);
		} else {
			room.membersByHash.delete(target.hash);
		}
		let sameAccount = [];
		if (rec) {
			rec.last = Date.now();
			if (ban) {
				banSeq += 1;
				rec.banned = true;
				rec.banSeq = banSeq;
				// A removed account loses every seat it holds, not just this one.
				if (!target.guest && target.userId) {
					sameAccount = [...room.members.values()].filter((item) => !item.guest && item.userId === target.userId);
				}
			}
		}
		for (const listener of [...room.listeners]) {
			if (listener.memberId !== target.id) continue;
			room.listeners.delete(listener);
			listener.end(target.guest ? reason : '');
		}
		for (const other of sameAccount) {
			removeMember(room, other, false);
			}
	}

	function requireRevision(room, body) {
		if (!Number.isSafeInteger(body?.revision)) fail(400, 'invalid_request', 'A room revision is required.');
		if (body.revision !== room.revision) fail(409, 'conflict', 'The room changed. Refresh and try again.');
	}

	function playbackValid(body, entries) {
		const { entryId, playing, positionMs } = body ?? {};
		if (typeof playing !== 'boolean' || !Number.isSafeInteger(positionMs) || positionMs < 0) return false;
		if (entryId === null) return !playing && positionMs === 0;
		return typeof entryId === 'string' && entries.some((entry) => entry.id === entryId);
	}

	// --- guest links -------------------------------------------------------

	// The guest CSRF is an HMAC under a label no member token uses.
	const guestSecret = randomBytes(32);

	function guestCsrf(raw) {
		return createHmac('sha256', guestSecret).update(`guest-csrf\0${raw}`).digest('base64url');
	}

	function limiterOff() {
		// options.partyRateLimit=false lets contract tests make many joins from
		// one address; production behavior is covered by a dedicated server.
		return options.partyRateLimit === false || process.env.FIXTURE_PARTY_RATE_LIMIT === '0';
	}

	// Charges one request to the bucket. The map is bounded: at the cap, expired
	// buckets go first, then a quarter of the map, soonest-to-expire first.
	function allow(key, limit, windowMs) {
		if (limiterOff()) return true;
		const now = Date.now();
		const state = limiter.get(key);
		if (!state || now >= state.reset) {
			if (!state && limiter.size >= MAX_RATE_ENTRIES) evictLimiter(now);
			limiter.set(key, { count: 1, reset: now + windowMs });
			return true;
		}
		if (state.count >= limit) return false;
		state.count += 1;
		return true;
	}

	// Peeks without charging, so a source past its failure budget is refused
	// while only failing attempts are charged.
	function exceeded(key, limit) {
		if (limiterOff()) return false;
		const state = limiter.get(key);
		return Boolean(state) && Date.now() < state.reset && state.count >= limit;
	}

	function evictLimiter(now) {
		for (const [name, state] of limiter) if (now >= state.reset) limiter.delete(name);
		if (limiter.size < MAX_RATE_ENTRIES) return;
		const byExpiry = [...limiter].sort((a, b) => a[1].reset - b[1].reset);
		for (const [name] of byExpiry.slice(0, byExpiry.length - Math.floor(MAX_RATE_ENTRIES * 3 / 4))) {
			limiter.delete(name);
		}
	}

	// The rate-limit identity of the caller, as in Go: an IPv4 address is its
	// own key; an IPv6 address is reduced to its /64. The fixture has no proxy
	// chain, so X-Forwarded-For is believed only when a test opts in with
	// options.partyTrustForwarded (to stand in for several sources).
	function clientKey(req) {
		let address = req.socket.remoteAddress ?? 'unknown';
		const forwarded = options.partyTrustForwarded === true ? req.headers['x-forwarded-for'] : undefined;
		if (typeof forwarded === 'string' && forwarded.trim() !== '') address = forwarded.split(',').at(-1).trim();
		return limiterKey(address);
	}

	function tooMany(retryAfter = '60') {
		fail(429, 'rate_limited', 'Too many attempts. Try again soon.', { headers: { 'Retry-After': retryAfter } });
	}

	function validCreateVisibility(body) {
		// The first guest design's fields fail loudly: an older client must not
		// silently get a private room.
		if (body.access !== undefined) fail(400, 'invalid_request', 'Check the request.', { field: 'access' });
		if (body.audio !== undefined) fail(400, 'invalid_request', 'Check the request.', { field: 'audio' });
		let isPublic = false;
		if (body.visibility !== undefined) {
			if (body.visibility !== 'private' && body.visibility !== 'public') {
				fail(400, 'invalid_request', 'Check the request.', { field: 'visibility' });
			}
			isPublic = body.visibility === 'public';
		}
		if (!isPublic) {
			if (body.guestLinkMinutes !== undefined || body.guestAcknowledgement !== undefined) {
				fail(400, 'invalid_request', 'Check the request.');
			}
			return { public: false };
		}
		requireAck(body);
		return { public: true, minutes: linkMinutes(body.guestLinkMinutes) };
	}

	function requireAck(body) {
		if (body.guestAcknowledgement !== true) {
			fail(400, 'guest_ack_required', 'Confirm this is a private gathering before sharing a public link.', {
				field: 'guestAcknowledgement'
			});
		}
	}

	function linkMinutes(value) {
		if (value == null) return DEFAULT_LINK_MINUTES;
		if (!Number.isInteger(value) || value < MIN_LINK_MINUTES || value > MAX_LINK_MINUTES) {
			fail(400, 'invalid_request', 'Use a link lifetime between 15 and 240 minutes.', { field: 'guestLinkMinutes' });
		}
		return value;
	}

	// Stores only the invite's hash; the raw value is returned once to the host.
	function issueGuestLink(room, minutes, req) {
		const invite = `pg_${randomBytes(32).toString('base64url')}`;
		room.guestHash = sha256(invite);
		room.guestExpiresAt = Math.min(room.expiresAt, Date.now() + minutes * 60_000);
		return {
			guestInvite: invite,
			guestUrl: `${expectedOrigin(req)}/party?room=${encodeURIComponent(room.id)}&guest=1#${invite}`,
			guestExpiresAt: new Date(room.guestExpiresAt).toISOString()
		};
	}

	function makePublic(room, minutes, req) {
		room.public = true;
		// Phone listening defaults ON for every new public period; the host
		// turns it off in settings to keep guests on the host's speaker.
		room.guestAudioEnabled = true;
		if (room.autoName) room.name = PUBLIC_ROOM_NAME;
		return issueGuestLink(room, minutes, req);
	}

	// Ends every guest session and withdraws the link. Members stay; bans are kept.
	function makePrivate(room) {
		room.public = false;
		room.guestAudioEnabled = false;
		room.guestHash = '';
		room.guestExpiresAt = 0;
		for (const item of [...room.members.values()]) {
			if (item.guest) removeMember(room, item, false, GUEST_END.private);
		}
		if (room.autoName) room.name = DEFAULT_NAME;
	}

	function publicRoomCount() {
		return [...rooms.values()].filter((room) => room.public).length;
	}

	// A separate DTO, built from room state alone: no Jellyfin ids or track
	// identity can reach a guest. Names follow the display-name rules.
	function guestSnapshot(room, member) {
		return {
			id: room.id,
			name: room.name,
			source: room.source,
			radioListeningAllowed: false,
			visibility: 'public',
			revision: room.revision,
			you: member.id,
			members: [...room.members.values()].map((item) => ({
				id: item.id,
				name: guestVisibleName(item),
				kind: item.guest ? 'guest' : 'member',
				host: item.id === room.hostId,
				online: memberOnline(room, item)
			})),
			limits: { members: MAX_MEMBERS, guests: room.guestMax, entries: MAX_ENTRIES },
			permissions: { add: room.membersCanAdd, controlPlayback: room.membersCanControl },
			entries: room.entries.map((entry) => ({
				id: entry.id,
				title: entry.title ?? 'Untitled',
				artist: entry.artist ?? null,
				durationMs: entry.durationMs ?? 0,
				by: room.members.has(entry.addedById)
					? guestVisibleName(room.members.get(entry.addedById))
					: '',
				mine: Boolean(entry.addedById) && entry.addedById === member.id
			})),
			playback: { ...room.playback, serverTime: new Date().toISOString() },
			guestAudio: room.source === 'radio'
				? { enabled: false, mode: 'host', message: 'Live Radio is unavailable to Party guests.' }
				: room.guestAudioEnabled
				? { enabled: true, mode: 'room', message: 'You can listen on this phone.' }
				: { enabled: false, mode: 'host', message: "Playing on the host's speaker." }
		};
	}

	function guestCookieValue(req) {
		const raw = parseCookies(req.headers.cookie)[GUEST_COOKIE];
		return typeof raw === 'string' && raw.length > 0 && raw.length <= 128 ? raw : '';
	}

	function clearGuestCookieHeader() {
		const secure = process.env.FIXTURE_INSECURE_COOKIE === '1' ? '' : '; Secure';
		return `${GUEST_COOKIE}=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0${secure}`;
	}

	// 'found' | 'expired' | 'removed' | 'wrongRoom', with the reason its own
	// cookie carries, if any. Only an exact previously issued cookie can match
	// an end reason; an unknown token learns nothing.
	function guestLookup(raw, roomId, touch) {
		const hash = sha256(raw);
		const now = Date.now();
		const session = guests.get(hash);
		if (!session) {
			const room = rooms.get(roomId);
			if (room && guestBarred(room, '', hash)) return { result: 'removed', reason: GUEST_END.removed };
			return { result: 'expired', reason: guestEndReason(roomId, hash) };
		}
		if (now >= session.expiresAt) {
			revokeGuest(session, { reason: GUEST_END.ended });
			return { result: 'expired', reason: GUEST_END.ended };
		}
		if (now >= session.idleExpiresAt) {
			revokeGuest(session, { reason: GUEST_END.idle });
			return { result: 'expired', reason: GUEST_END.idle };
		}
		if (session.roomId !== roomId) return { result: 'wrongRoom' };
		const room = rooms.get(roomId);
		if (!room) {
			recordGuestEnd(roomId, hash, GUEST_END.ended);
			guests.delete(hash);
			return { result: 'expired', reason: GUEST_END.ended };
		}
		const member = room.members.get(session.memberId);
		if (!member?.guest || member.sessionId !== session.id) {
			const reason = guestBarred(room, '', hash) ? GUEST_END.removed : guestEndReason(roomId, hash);
			guests.delete(hash);
			return { result: 'expired', reason };
		}
		if (touch) session.idleExpiresAt = now + GUEST_IDLE_MS;
		return { result: 'found', session, room, member, raw };
	}

	function guestAuth(req, roomId, unsafe) {
		const raw = guestCookieValue(req);
		const expired = (reason) =>
			fail(401, 'guest_session_expired', 'This guest session has ended.', {
				reason,
				headers: { 'Set-Cookie': clearGuestCookieHeader() }
			});
		if (!raw) fail(401, 'guest_session_expired', 'This guest session has ended.');
		const found = guestLookup(raw, roomId, true);
		if (found.result === 'expired') expired(found.reason);
		if (found.result === 'removed') {
			fail(401, 'guest_removed', 'The host removed you from this room.', { reason: GUEST_END.removed });
		}
		if (found.result === 'wrongRoom') fail(404, 'not_found', 'Not found.');
		if (unsafe && !safeEqual(String(req.headers['x-csrf-token'] ?? ''), guestCsrf(raw))) {
			fail(403, 'forbidden', 'Missing or invalid CSRF token.');
		}
		return found;
	}

	function guestReadAllowed(found) {
		if (!allow(`read:${found.session.id}`, 60, 60_000)) tooMany('10');
	}

	function joinResponse(room, session, member, raw, remembered) {
		return {
			room: guestSnapshot(room, member),
			guest: {
				memberId: member.id,
				name: member.name,
				csrfToken: guestCsrf(raw),
				expiresAt: new Date(session.expiresAt).toISOString(),
				remembered
			}
		};
	}

	// --- remembered identity -----------------------------------------------
	// Only the hash of a 256-bit value the server minted is kept, with the
	// chosen name. A cookie value from a client is only ever looked up by hash.

	function identityFromRequest(req) {
		const raw = parseCookies(req.headers.cookie)[IDENTITY_COOKIE];
		if (typeof raw !== 'string') return { present: false, live: false, hash: '', raw: '', name: '' };
		const state = { present: true, live: false, hash: '', raw: '', name: '' };
		if (!IDENTITY_VALUE.test(raw)) return state;
		state.raw = raw;
		state.hash = sha256(raw);
		const row = identities.get(state.hash);
		if (row && Date.now() - row.lastSeen >= IDENTITY_TTL_MS) {
			identities.delete(state.hash);
			return state;
		}
		if (row) {
			state.live = true;
			state.name = row.name;
		}
		return state;
	}

	function sendIdentityCookie(res, raw) {
		setCookie(res, IDENTITY_COOKIE, raw, Math.floor(IDENTITY_TTL_MS / 1000));
	}

	function touchIdentity(hash) {
		const row = identities.get(hash);
		if (row) row.lastSeen = Date.now();
	}

	function mintIdentity(name) {
		const raw = randomBytes(32).toString('base64url');
		const hash = sha256(raw);
		const now = Date.now();
		for (const [key, row] of identities) if (now - row.lastSeen >= IDENTITY_TTL_MS) identities.delete(key);
		if (identities.size >= MAX_IDENTITIES) {
			const oldest = [...identities].sort((a, b) => a[1].lastSeen - b[1].lastSeen)[0];
			identities.delete(oldest[0]);
		}
		identities.set(hash, { name, created: now, lastSeen: now });
		return { raw, hash };
	}

	// Renames this identity's record in every live room. Strict: a collision (or
	// a reserved name) anywhere refuses everything; otherwise colliding rooms are skipped.
	function applyIdentityName(hash, name, strict) {
		const reserved = RESERVED_SKELETONS.has(guestNameSkeleton(name));
		if (strict && reserved) return false;
		const targets = [];
		for (const room of rooms.values()) {
			const rec = room.joined.find((item) => item.guest && item.identityHash === hash);
			if (!rec || rec.name === name) continue;
			if (guestNameTaken(room, name, rec)) {
				if (strict) return false;
				continue;
			}
			targets.push([room, rec]);
		}
		for (const [room, rec] of targets) {
			rec.name = name;
			const seat = seatOf(room, rec);
			if (seat?.guest) seat.name = name;
			publish(room);
		}
		return true;
	}

	function closeIdentitySeats(hash) {
		for (const room of rooms.values()) {
			const rec = room.joined.find((item) => item.guest && item.identityHash === hash);
			const seat = rec && seatOf(room, rec);
			if (seat) {
				removeMember(room, seat, false);
				publish(room);
			}
		}
	}

	function identityLimited() {
		fail(429, 'rate_limited', 'Try again in a moment.', { headers: { 'Retry-After': '60' } });
	}

	async function identityRoute(req, res) {
		ensureMethod(req, ['GET', 'PUT', 'DELETE']);
		const ip = clientKey(req);
		if (req.method === 'GET') {
			if (!allow(`id-get:${ip}`, IDENTITY_GET_MINUTE, 60_000)) identityLimited();
			const ident = identityFromRequest(req);
			if (!ident.live) {
				// One answer for a missing, malformed, unknown or expired cookie.
				if (ident.present) clearCookie(res, IDENTITY_COOKIE);
				fail(404, 'not_found', 'Not found.');
			}
			touchIdentity(ident.hash);
			sendIdentityCookie(res, ident.raw);
			writeJson(res, 200, { name: ident.name });
			return;
		}
		if (!allow(`id-write:${ip}`, IDENTITY_WRITE_MINUTE, 60_000)) identityLimited();
		if (req.method === 'DELETE') {
			// Forget me: idempotent, and it says nothing about whether one existed.
			const raw = parseCookies(req.headers.cookie)[IDENTITY_COOKIE];
			if (typeof raw === 'string' && IDENTITY_VALUE.test(raw)) {
				const hash = sha256(raw);
				identities.delete(hash);
				closeIdentitySeats(hash);
			}
			clearCookie(res, IDENTITY_COOKIE);
			writeEmpty(res, 204);
			return;
		}
		const body = await readJson(req);
		const name = cleanGuestName(body?.name);
		if (name === null) fail(400, 'invalid_name', 'Use 1 to 24 plain characters for your name.', { field: 'name' });
		const ident = identityFromRequest(req);
		if (!ident.live) {
			if (ident.present) clearCookie(res, IDENTITY_COOKIE);
			fail(404, 'not_found', 'Not found.');
		}
		if (!applyIdentityName(ident.hash, name, true)) {
			fail(409, 'name_taken', 'That name is taken in a party you are in.', { field: 'name' });
		}
		identities.get(ident.hash).name = name;
		touchIdentity(ident.hash);
		sendIdentityCookie(res, ident.raw);
		writeJson(res, 200, { name });
	}

	// --- join ----------------------------------------------------------------

	async function guestJoin(req, res, roomId) {
		ensureMethod(req, ['POST']);
		const ip = clientKey(req);
		const failIp = `join-fail-ip:${ip}`;
		const failRoom = `join-fail-room:${ip}|${sha256(roomId)}`;
		// A source past its failure budget is refused before any work, valid
		// invite or not: that bounds guessing per source. Failed attempts are
		// charged to the source, the source+room pair and a global ceiling that
		// gates only other failing requests; the room key is a hash of the ID
		// as written, so a real and an unknown room limit identically.
		if (exceeded(failIp, JOIN_FAIL_IP_MINUTE) || exceeded(failRoom, JOIN_FAIL_ROOM_IP)) tooMany();
		const failed = () => {
			if (!(allow(failIp, JOIN_FAIL_IP_MINUTE, 60_000) && allow(failRoom, JOIN_FAIL_ROOM_IP, 60_000) &&
				allow('join-fail-all', JOIN_FAIL_GLOBAL, 60_000))) {
				tooMany();
			}
		};
		let body;
		try {
			body = await readJson(req);
		} catch (error) {
			failed();
			throw error;
		}
		if (typeof body.invite !== 'string' || body.invite === '' || body.invite.length > 256) {
			failed();
			fail(400, 'invalid_request', 'Check the request.');
		}
		// The name is judged before the invite, so a 400 never says whether
		// the invite was valid. An omitted (or empty) name is the remembered one.
		let name = null;
		if (body.name !== undefined && body.name !== '') {
			name = cleanGuestName(body.name);
			if (name === null) {
				failed();
				fail(400, 'invalid_name', 'Use 1 to 24 plain characters for your name.', { field: 'name' });
			}
		}
		const ident = identityFromRequest(req);
		if (name === null) {
			if (!ident.live) {
				failed();
				fail(400, 'invalid_name', 'Use 1 to 24 plain characters for your name.', { field: 'name' });
			}
			name = ident.name;
		}
		const room = rooms.get(roomId);
		const raw = guestCookieValue(req);
		const now = Date.now();
		let old = null;
		let cookieHash = '';
		if (raw) {
			cookieHash = sha256(raw);
			const held = guests.get(cookieHash);
			if (held && now < held.expiresAt && now < held.idleExpiresAt) {
				const seat = room?.members.get(held.memberId);
				if (room && held.roomId === roomId && seat?.guest) {
					held.idleExpiresAt = now + GUEST_IDLE_MS;
					if (!allow(`read:${held.id}`, 60, 60_000)) tooMany('10');
					const rec = recordOf(room, seat);
					const remembered = Boolean(rec?.identityHash);
					if (ident.live && remembered) sendIdentityCookie(res, ident.raw);
					writeJson(res, 200, joinResponse(room, held, seat, raw, remembered));
					return;
				}
				old = held;
			}
		}
		if (room && guestBarred(room, ident.hash, cookieHash)) {
			failed();
			fail(404, 'not_found', 'This link is not active.');
		}
		// Only the public link admits a guest: the member invite is not a guest credential.
		const valid = Boolean(room) && room.public && now < room.guestExpiresAt &&
			safeEqual(room.guestHash, sha256(body.invite));
		if (!valid) {
			failed();
			fail(404, 'not_found', 'This link is not active.');
		}
		// A valid invite: attempts (a new seat, a full room, a taken name) are
		// bounded per source apart from the failure budget.
		if (!allow(`join-ip-min:${ip}`, JOIN_IP_MINUTE, 60_000) || !allow(`join-ip-hour:${ip}`, JOIN_IP_HOUR, 3_600_000)) {
			tooMany();
		}
		// An identity holds at most one seat in a room; its earlier record (and
		// seat) is the one reused.
		const rec = ident.live ? room.joined.find((item) => item.guest && item.identityHash === ident.hash) ?? null : null;
		const replacing = (old && old.roomId === roomId) || (rec && seatOf(room, rec));
		const freed = replacing ? 1 : 0;
		if (room.members.size - freed >= MAX_MEMBERS || guestCount(room) - freed >= room.guestMax) {
			fail(409, 'room_full', 'This party is full. Ask the host for a new link.');
		}
		if (guests.size - (old ? 1 : 0) >= MAX_GUEST_SESSIONS) {
			fail(503, 'unavailable', 'Party rooms are temporarily unavailable.', { headers: { 'Retry-After': '2' } });
		}
		if (RESERVED_SKELETONS.has(guestNameSkeleton(name)) || guestNameTaken(room, name, rec)) {
			fail(409, 'name_taken', 'That name is taken. Pick another.', { field: 'name' });
		}
		// One seat per browser and per identity: this join replaces the old one.
		if (old) revokeGuest(old);
		const earlier = rec && seatOf(room, rec);
		if (earlier?.guest) {
			const held = guests.get(earlier.tokenHash);
			if (held) revokeGuest(held);
		}
		const token = randomBytes(32).toString('base64url');
		const tokenHash = sha256(token);
		const session = {
			id: `gst_${randomBytes(16).toString('base64url')}`,
			hash: tokenHash,
			roomId: room.id,
			memberId: opaqueId(),
			expiresAt: room.expiresAt,
			idleExpiresAt: now + GUEST_IDLE_MS
		};
		const record = seatGuestRecord(room, ident.live ? ident.hash : '', name);
		const member = {
			id: session.memberId,
			guest: true,
			sessionId: session.id,
			tokenHash,
			name,
			joinedId: record.id,
			joinedAt: new Date(now).toISOString()
		};
		guests.set(tokenHash, session);
		room.members.set(member.id, member);
		publish(room);
		let remembered = false;
		if (ident.live) {
			remembered = true;
			sendIdentityCookie(res, ident.raw);
			if (name !== ident.name) {
				// "Not you? Change name": the remembered name follows.
				applyIdentityName(ident.hash, name, false);
				identities.get(ident.hash).name = name;
			}
			touchIdentity(ident.hash);
		} else if (allow(`id-mint:${ip}`, IDENTITY_MINT_IP_HOUR, 3_600_000) &&
			allow('id-mint-all', IDENTITY_MINT_ALL_HOUR, 3_600_000)) {
			const minted = mintIdentity(name);
			record.identityHash = minted.hash;
			remembered = true;
			sendIdentityCookie(res, minted.raw);
		}
		setCookie(res, GUEST_COOKIE, token, Math.max(1, Math.floor((session.expiresAt - now) / 1000)));
		writeJson(res, 200, joinResponse(room, session, member, token, remembered));
	}

	// Guest phone listening, mirroring the Go service: the guest cookie
	// alone authorises, only the current and next entries resolve, the host's
	// visibility decides, and no upstream identifier (the fixture etags embed
	// track ids) is forwarded. Off is the former 409 for every entry.
	function guestAudioRoute(req, res, roomId, entryId, kind) {
		const found = guestAuth(req, roomId, false);
		const { room, session } = found;
		if (!room.guestAudioEnabled) {
			fail(409, 'in_person_only', "This room plays on the host's speaker.");
		}
		if (room.source !== 'queue') fail(404, 'not_found', 'Not found.');
		const currentIndex = room.entries.findIndex((entry) => entry.id === room.playback.entryId);
		const entryIndex = room.entries.findIndex((entry) => entry.id === entryId);
		if (currentIndex < 0 || entryIndex < 0 || (entryIndex !== currentIndex && entryIndex !== currentIndex + 1)) {
			fail(404, 'not_found', 'Not found.');
		}
		const entry = room.entries[entryIndex];
		const hostMember = room.members.get(room.hostId);
		const track = hostMember && trackFor(stateFor(model, hostMember.userId), entry.trackId);
		if (!track) fail(404, 'not_found', 'Not found.');
		const query = new URL(req.url, 'http://fixture').searchParams;
		const formats = requestedFormats(query);
		const positionMs = requestedPosition(query, track);
		const plan = audioPlan(track, formats, positionMs);
		if (kind === 'audio') {
			if (!allow(`guest-audio:${session.id}`, GUEST_AUDIO_NEGOTIATE_MINUTE, 60_000)) tooMany('10');
			writeJson(res, 200, {
				entryId,
				mode: plan.mode,
				contentType: plan.contentType,
				basePositionMs: plan.basePositionMs,
				durationMs: track.durationMs,
				streamUrl: `/api/v1/party/rooms/${roomId}/guest/entries/${entryId}/stream${partyStreamQuery(formats, plan.basePositionMs)}`
			});
			return;
		}
		const perGuest = room.guestAudioByGuest.get(session.id) ?? 0;
		let perRoom = 0;
		for (const count of room.guestAudioByGuest.values()) perRoom += count;
		if (perGuest >= MAX_GUEST_AUDIO_PER_GUEST || perRoom >= MAX_GUEST_AUDIO_PER_ROOM ||
			guestAudioTotal >= MAX_GUEST_AUDIO_STREAMS) {
			fail(503, 'unavailable', 'Party rooms are temporarily unavailable.', { headers: { 'Retry-After': '2' } });
		}
		room.guestAudioByGuest.set(session.id, perGuest + 1);
		guestAudioTotal += 1;
		try {
			if (plan.mode === 'direct') {
				const media = track.contentType === 'audio/mpeg' ? audioFor(track) : partyMP3(track);
				sendMedia(req, res, {
					buffer: media.buffer,
					etag: `"${sha256(media.buffer)}"`,
					contentType: 'audio/mpeg',
					extraHeaders: {
						'X-Party-Playback-Mode': 'direct',
						'X-Party-Base-Position-Ms': '0'
					}
				});
				return;
			}
			sendProgressive(req, res, track, plan.basePositionMs);
		} finally {
			const left = (room.guestAudioByGuest.get(session.id) ?? 1) - 1;
			if (left > 0) room.guestAudioByGuest.set(session.id, left);
			else room.guestAudioByGuest.delete(session.id);
			guestAudioTotal = Math.max(0, guestAudioTotal - 1);
		}
	}

	function guestLeave(req, res, roomId) {
		ensureMethod(req, ['DELETE']);
		const raw = guestCookieValue(req);
		if (!raw) {
			clearCookie(res, GUEST_COOKIE);
			writeEmpty(res, 204);
			return;
		}
		const found = guestLookup(raw, roomId, false);
		if (found.result === 'expired') {
			clearCookie(res, GUEST_COOKIE);
			writeEmpty(res, 204);
			return;
		}
		if (found.result === 'removed') {
			writeEmpty(res, 204);
			return;
		}
		if (found.result === 'wrongRoom') fail(404, 'not_found', 'Not found.');
		if (!safeEqual(String(req.headers['x-csrf-token'] ?? ''), guestCsrf(raw))) {
			fail(403, 'forbidden', 'Missing or invalid CSRF token.');
		}
		revokeGuest(found.session);
		clearCookie(res, GUEST_COOKIE);
		writeEmpty(res, 204);
	}

	// --- Jam parity: guest search, queue and playback ----------------------
	// A guest seat is a full participant. Search runs with the host seat's
	// visibility and names every result only by an opaque room-scoped token;
	// queue adds resolve the token server-side and capture display strings
	// from the host's view, exactly like a member add. No track, album,
	// artist or library identifier ever reaches a guest.

	function guestWriteAllowed(found) {
		if (!allow(`guest-write:${found.session.id}`, GUEST_WRITE_SESSION_MINUTE, 60_000)) tooMany('10');
	}

	function guestTokenMint(room, trackId) {
		const now = Date.now();
		for (const [key, token] of room.guestTokens) {
			if (now >= token.expiresAt) room.guestTokens.delete(key);
		}
		while (room.guestTokens.size >= MAX_GUEST_TOKENS) {
			let oldestKey = null;
			let oldestSeq = Infinity;
			for (const [key, token] of room.guestTokens) {
				if (token.seq < oldestSeq) {
					oldestSeq = token.seq;
					oldestKey = key;
				}
			}
			if (oldestKey === null) break;
			room.guestTokens.delete(oldestKey);
		}
		const raw = `gt_${randomBytes(32).toString('base64url')}`;
		room.guestTokenSeq += 1;
		room.guestTokens.set(sha256(raw), { trackId, expiresAt: room.expiresAt, seq: room.guestTokenSeq });
		return raw;
	}

	function normalizeSearchText(value) {
		return String(value ?? '')
			.normalize('NFKD')
			.replace(/[\u0300-\u036f]/g, '')
			.toLowerCase()
			.trim();
	}

	// A small mirror of the Go search scoring for songs: exact whole-field
	// matches first, then prefixes and word prefixes, then substrings.
	function guestTrackScore(query, track, dto) {
		const needle = normalizeSearchText(query);
		if (!needle) return null;
		let best = null;
		const consider = (rank) => {
			best = best === null ? rank : Math.min(best, rank);
		};
		for (const field of [track.title, dto?.artist?.name ?? '', dto?.album?.title ?? '']) {
			const value = normalizeSearchText(field);
			if (!value) continue;
			if (value === needle) consider(0);
			else if (value.startsWith(needle)) consider(1);
			else if (value.split(/\s+/u).some((word) => word.startsWith(needle))) consider(2);
			else if (value.includes(needle)) consider(3);
		}
		return best;
	}

	function hostTrack(room, trackId) {
		const hostMember = room.members.get(room.hostId);
		if (!hostMember) return null;
		return trackFor(stateFor(model, hostMember.userId), trackId);
	}

	function guestSearch(req, res, roomId) {
		ensureMethod(req, ['GET']);
		const found = guestAuth(req, roomId, false);
		const { room } = found;
		if (!allow(`guest-search:${found.session.id}`, GUEST_SEARCH_SESSION_MINUTE, 60_000) ||
			!allow(`guest-search-room:${roomId}`, GUEST_SEARCH_ROOM_MINUTE, 60_000)) {
			tooMany('10');
		}
		const query = new URL(req.url, 'http://fixture').searchParams;
		const term = (query.get('q') ?? '').trim();
		const runes = Array.from(term).length;
		if (runes < 2 || runes > 80) {
			fail(400, 'invalid_request', 'Search needs 2–80 characters.', { field: 'q' });
		}
		let limit = 20;
		const rawLimit = query.get('limit');
		if (rawLimit !== null) {
			const value = Number(rawLimit);
			if (!Number.isSafeInteger(value) || value < 1) {
				fail(400, 'invalid_request', 'Invalid search limit.', { field: 'limit' });
			}
			limit = Math.min(value, 20);
		}
		const hostMember = room.members.get(room.hostId);
		if (!hostMember) fail(404, 'not_found', 'Not found.');
		const hostState = stateFor(model, hostMember.userId);
		const hits = [];
		// The shared catalog only: the Party-only extra tracks stay reachable
		// by ID for room tests, never by search (docs/FIXTURES.md).
		for (const track of model.tracks.values()) {
			const visible = trackFor(hostState, track.id);
			if (!visible) continue;
			const dto = trackDto(partyModel, hostState, track);
			const score = guestTrackScore(term, track, dto);
			if (score !== null) hits.push({ score, track, dto });
		}
		hits.sort((a, b) => a.score - b.score || (a.track.id < b.track.id ? -1 : 1));
		const items = hits.slice(0, limit).map(({ track, dto }) => ({
			token: guestTokenMint(room, track.id),
			title: cleanDisplay(dto.title) || 'Untitled',
			artist: cleanDisplay(dto.artist?.name) || null,
			album: dto.album ? cleanDisplay(dto.album.title) || null : null,
			durationMs: Math.max(0, dto.durationMs)
		}));
		writeJson(res, 200, { items });
	}

	async function guestQueueAdd(req, res, roomId) {
		ensureMethod(req, ['POST']);
		const found = guestAuth(req, roomId, true);
		const { room, member } = found;
		const body = await readJson(req);
		if (!Number.isSafeInteger(body?.revision)) fail(400, 'invalid_request', 'A room revision is required.');
		if (typeof body?.token !== 'string' || body.token === '') {
			fail(400, 'invalid_request', 'Check the request.', { field: 'token' });
		}
		guestWriteAllowed(found);
		if (body.revision !== room.revision) fail(409, 'conflict', 'The room changed. Refresh and try again.');
		if (!room.membersCanAdd) fail(403, 'forbidden', 'The host has turned off song requests.');
		if (room.entries.length >= MAX_ENTRIES) fail(409, 'conflict', 'The party queue is full.');
		const token = body.token.startsWith('gt_') ? room.guestTokens.get(sha256(body.token)) : null;
		if (!token || Date.now() >= token.expiresAt) fail(404, 'not_found', 'Not found.');
		const hostMember = room.members.get(room.hostId);
		const track = hostMember && trackFor(stateFor(model, hostMember.userId), token.trackId);
		if (!track) fail(404, 'not_found', 'Not found.');
		const at = room.entries.findIndex((entry) => entry.id === room.playback.entryId);
		if (room.entries.slice(Math.max(0, at)).some((entry) => entry.trackId === track.id)) {
			fail(409, 'already_queued', 'That song is already in the queue.', { field: 'token' });
		}
		const dto = trackDto(partyModel, stateFor(model, hostMember.userId), track);
		room.entries.push({
			id: opaqueId(),
			trackId: track.id,
			addedById: member.id,
			addedByName: member.name,
			title: cleanDisplay(dto.title) || 'Untitled',
			artist: cleanDisplay(dto.artist?.name) || null,
			durationMs: Math.max(0, dto.durationMs)
		});
		publish(room);
		writeJson(res, 200, guestSnapshot(room, member));
	}

	async function guestQueueDelete(req, res, roomId, entryId) {
		ensureMethod(req, ['DELETE']);
		const found = guestAuth(req, roomId, true);
		const { room, member } = found;
		const body = await readJson(req);
		if (!Number.isSafeInteger(body?.revision)) fail(400, 'invalid_request', 'A room revision is required.');
		guestWriteAllowed(found);
		if (body.revision !== room.revision) fail(409, 'conflict', 'The room changed. Refresh and try again.');
		const index = room.entries.findIndex((entry) => entry.id === entryId);
		if (index < 0) fail(404, 'not_found', 'Not found.');
		if (room.entries[index].addedById !== member.id) {
			fail(403, 'forbidden', 'You can only remove songs you added.');
		}
		if (room.playback.entryId === entryId) {
			fail(403, 'forbidden', 'You can only remove songs you added.');
		}
		room.entries.splice(index, 1);
		publish(room);
		writeJson(res, 200, guestSnapshot(room, member));
	}

	async function guestPlayback(req, res, roomId) {
		ensureMethod(req, ['PUT']);
		const found = guestAuth(req, roomId, true);
		const { room, member } = found;
		const body = await readJson(req);
		if (!Number.isSafeInteger(body?.revision)) fail(400, 'invalid_request', 'A room revision is required.');
		const ended = body.ended === true;
		if (ended && body.entryId === null) {
			fail(400, 'invalid_request', 'Check the request.', { field: 'ended' });
		}
		guestWriteAllowed(found);
		if (body.revision !== room.revision) fail(409, 'conflict', 'The room changed. Refresh and try again.');
		if (!room.membersCanControl) {
			fail(403, 'forbidden', 'The host has turned off member playback control.');
		}
		if (room.source !== 'queue') fail(409, 'conflict', 'The room changed. Refresh and try again.');
		if (typeof body.entryId === 'string' && typeof body.playing === 'boolean' &&
			Number.isSafeInteger(body.positionMs) && body.positionMs >= 0 &&
			!room.entries.some((entry) => entry.id === body.entryId)) {
			fail(404, 'not_found', 'Not found.');
		}
		if (!playbackValid(body, room.entries)) {
			fail(400, 'invalid_request', 'Check the room playback state.');
		}
		const { entryId, playing, positionMs } = body;
		const entry = room.entries.find((item) => item.id === entryId);
		const track = entry && hostTrack(room, entry.trackId);
		if (entryId !== null && !track) fail(404, 'not_found', 'Not found.');
		const formats = body.audioFormats === undefined || body.audioFormats === null
			? { tokens: null, explicit: false }
			: Array.isArray(body.audioFormats) && body.audioFormats.every((token) => typeof token === 'string')
				? { tokens: new Set(body.audioFormats.map((token) => token.trim().toLowerCase()).filter(Boolean)), explicit: true }
				: null;
		if (!formats) fail(400, 'invalid_request', 'Check the playback formats.');
		if (track && !directAllowed(track, formats) && !convertible(track)) {
			fail(415, 'unsupported_media', "Jellyfin couldn't play or convert this track.");
		}
		if (ended) {
			if (room.playback.entryId !== entryId) fail(409, 'conflict', 'The room changed. Refresh and try again.');
			applyAdvance(room);
		} else {
			room.playback = {
				entryId,
				playing,
				positionMs: Math.min(positionMs, track?.durationMs ?? 0),
				anchoredAt: new Date().toISOString()
			};
		}
		publish(room);
		writeJson(res, 200, guestSnapshot(room, member));
	}

	function guestEvents(req, res, roomId) {
		ensureMethod(req, ['GET']);
		const found = guestAuth(req, roomId, false);
		const { room, member, session } = found;
		// A reconnect loop must not churn the room: connects are limited per
		// guest session and per source (the source is charged only when the
		// session limit allowed the connect).
		if (!allow(`events:${session.id}`, EVENTS_SESSION_MINUTE, 60_000) ||
			!allow(`events-ip:${clientKey(req)}`, EVENTS_IP_MINUTE, 60_000)) {
			tooMany();
		}
		let own = 0;
		let total = 0;
		for (const candidate of rooms.values()) {
			for (const listener of candidate.listeners) {
				if (!listener.guest) continue;
				total += 1;
				if (candidate === room && listener.memberId === member.id) own += 1;
			}
		}
		if (total >= MAX_GUEST_STREAMS || own >= MAX_GUEST_STREAMS_PER_GUEST) {
			fail(503, 'unavailable', 'Party rooms are temporarily unavailable.', { headers: { 'Retry-After': '2' } });
		}
		events(room, req, res, member, session);
	}

	// Host-only visibility routes: make public (POST /guest), rotate the link
	// (POST /guest/invite) and make private (DELETE /guest).
	async function guestLink(req, res, roomId, op) {
		const session = currentSession(req);
		if (!session) fail(401, 'unauthenticated', 'Sign in to continue.');
		requireCsrf(req, session);
		const body = await readJson(req);
		// Visibility changes are not optimistic edits: link state decides
		// conflicts, so a stale or missing revision never blocks the host. A
		// `revision` is still accepted (and must be an integer), but ignored.
		if (body.revision != null && !Number.isSafeInteger(body.revision)) {
			fail(400, 'invalid_request', 'A room revision is required.');
		}
		if (op === 'disable' && (body.guestLinkMinutes != null || body.guestAcknowledgement != null)) {
			fail(400, 'invalid_request', 'Check the request.');
		}
		if (op === 'enable') requireAck(body);
		const minutes = op === 'disable' ? DEFAULT_LINK_MINUTES : linkMinutes(body.guestLinkMinutes);
		const room = rooms.get(roomId);
		const member = room?.membersByHash.get(session.hash);
		if (!room || !member) fail(404, 'not_found', 'Room not found.');
		if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can change the room.');
		if (op === 'enable' && room.public) fail(409, 'conflict', 'The room is already public.');
		if (op !== 'enable' && !room.public) fail(409, 'conflict', 'The room is private.');
		if (op === 'disable') {
			makePrivate(room);
			publish(room);
			writeEmpty(res, 204);
			return;
		}
		if (op === 'enable' && publicRoomCount() >= maxPublicRooms) {
			fail(503, 'unavailable', 'No room is available right now.');
		}
		const link = op === 'enable' ? makePublic(room, minutes, req) : issueGuestLink(room, minutes, req);
		publish(room);
		writeJson(res, op === 'enable' ? 201 : 200, { ...link, revision: room.revision });
	}

	async function handleGuest(req, res, route) {
		if (route === '/party/capabilities') {
			ensureMethod(req, ['GET']);
			writeJson(res, 200, {
				guestRooms: true,
				guestAudio: { host: true, room: true, service: false },
				maxGuests,
				maxEntries: MAX_ENTRIES,
				minGuestLinkMinutes: MIN_LINK_MINUTES,
				guestLinkMinutes: DEFAULT_LINK_MINUTES,
				maxGuestLinkMinutes: MAX_LINK_MINUTES
			});
			return true;
		}
		if (route === '/party/guest/identity') {
			await identityRoute(req, res);
			return true;
		}
		const match = route.match(/^\/party\/rooms\/([A-Za-z0-9_-]+)\/guest(\/.*)?$/);
		if (!match) return false;
		pruneRooms();
		const roomId = match[1];
		const rest = match[2] ?? '';
		if (rest === '/join') {
			await guestJoin(req, res, roomId);
			return true;
		}
		if (rest === '/session') {
			ensureMethod(req, ['GET', 'DELETE']);
			if (req.method === 'DELETE') {
				guestLeave(req, res, roomId);
				return true;
			}
			const found = guestAuth(req, roomId, false);
			guestReadAllowed(found);
			writeJson(res, 200, {
				roomId,
				memberId: found.member.id,
				name: found.member.name,
				csrfToken: guestCsrf(found.raw),
				expiresAt: new Date(found.session.expiresAt).toISOString()
			});
			return true;
		}
		if (rest === '') {
			ensureMethod(req, ['GET', 'POST', 'DELETE']);
			if (req.method === 'GET') {
				const found = guestAuth(req, roomId, false);
				guestReadAllowed(found);
				writeJson(res, 200, guestSnapshot(found.room, found.member));
				return true;
			}
			await guestLink(req, res, roomId, req.method === 'POST' ? 'enable' : 'disable');
			return true;
		}
		if (rest === '/invite') {
			ensureMethod(req, ['POST']);
			await guestLink(req, res, roomId, 'rotate');
			return true;
		}
		if (rest === '/events') {
			guestEvents(req, res, roomId);
			return true;
		}
		if (rest === '/search') {
			guestSearch(req, res, roomId);
			return true;
		}
		if (rest === '/queue') {
			await guestQueueAdd(req, res, roomId);
			return true;
		}
		const guestQueueMatch = rest.match(/^\/queue\/([A-Za-z0-9_-]+)$/);
		if (guestQueueMatch) {
			await guestQueueDelete(req, res, roomId, guestQueueMatch[1]);
			return true;
		}
		if (rest === '/playback') {
			await guestPlayback(req, res, roomId);
			return true;
		}
		const guestAudioMatch = rest.match(/^\/entries\/([A-Za-z0-9_-]+)\/(audio|stream)$/);
		if (guestAudioMatch) {
			ensureMethod(req, ['GET', 'HEAD']);
			guestAudioRoute(req, res, roomId, guestAudioMatch[1], guestAudioMatch[2]);
			return true;
		}
		fail(404, 'not_found', 'Not found.');
	}

	async function handleParty(req, res, route, session) {
		pruneRooms();
		const negotiation = route.match(/^\/party\/rooms\/([A-Za-z0-9_-]+)\/entries\/([A-Za-z0-9_-]+)\/audio$/);
		if (negotiation) {
			ensureMethod(req, ['GET']);
			const room = rooms.get(negotiation[1]);
			const member = room?.membersByHash.get(session.hash);
			if (!room || !member || room.source !== 'queue' || room.playback.entryId !== negotiation[2]) {
				fail(404, 'not_found', 'Track not found.');
			}
			const entry = room.entries.find((item) => item.id === negotiation[2]);
			const track = entry && trackFor(stateFor(model, session.userId), entry.trackId);
			if (!track) fail(404, 'not_found', 'Track not found.');
			const formats = requestedFormats(new URL(req.url, 'http://fixture').searchParams);
			const positionMs = requestedPosition(new URL(req.url, 'http://fixture').searchParams, track);
			const plan = audioPlan(track, formats, positionMs);
			const streamUrl = `/api/v1${route.slice(0, -'/audio'.length)}/stream${partyStreamQuery(formats, plan.basePositionMs)}`;
			writeJson(res, 200, {
				entryId: negotiation[2],
				mode: plan.mode,
				contentType: plan.contentType,
				basePositionMs: plan.basePositionMs,
				durationMs: track.durationMs,
				streamUrl
			});
			return;
		}
		const media = route.match(/^\/party\/rooms\/([A-Za-z0-9_-]+)\/entries\/([A-Za-z0-9_-]+)\/stream$/);
		if (media) {
			ensureMethod(req, ['GET', 'HEAD']);
			const room = rooms.get(media[1]);
			const member = room?.membersByHash.get(session.hash);
			if (!room || !member || room.source !== 'queue' || room.playback.entryId !== media[2]) {
				fail(404, 'not_found', 'Track not found.');
			}
			const entry = room.entries.find((item) => item.id === media[2]);
			const track = entry && trackFor(stateFor(model, session.userId), entry.trackId);
			if (!track) fail(404, 'not_found', 'Track not found.');
			const query = new URL(req.url, 'http://fixture').searchParams;
			const formats = requestedFormats(query);
			const positionMs = requestedPosition(query, track);
			const plan = audioPlan(track, formats, positionMs);
			if (plan.mode === 'direct') {
				// Fixtures synthesize MP3 bytes for every track. Use the MP3
				// rendition so the browser can actually decode a non-MP3 source;
				// the Go fake covers the original container/codec MIME types.
				const media = track.contentType === 'audio/mpeg'
					? audioFor(track)
					: partyMP3(track);
				sendMedia(req, res, {
					...media,
					contentType: 'audio/mpeg',
					extraHeaders: {
						'X-Party-Playback-Mode': 'direct',
						'X-Party-Base-Position-Ms': '0'
					}
				});
				return;
			}
			sendProgressive(req, res, track, plan.basePositionMs);
			return;
		}

		if (route === '/party/rooms') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (body.name !== undefined && cleanName(body.name) === null) {
				fail(400, 'invalid_request', 'Use a room name between 1 and 40 characters.');
			}
			const mode = validCreateVisibility(body);
			let source = 'queue';
			if (body.source !== undefined) {
				if (body.source !== 'queue' && body.source !== 'radio') {
					fail(400, 'invalid_request', 'Choose Queue or Live Radio.', { field: 'source' });
				}
				source = body.source;
			}
			if (source === 'radio' && !radioEnabled) {
				fail(503, 'unavailable', 'Live Radio is unavailable.');
			}
			let seed = null;
			if (body.queue !== undefined && body.queue !== null) {
				if (typeof body.queue !== 'object' || Array.isArray(body.queue)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'queue' });
				}
				const queueBody = body.queue;
				const trackIds = readTrackIdList(queueBody.trackIds, fail);
				const anchor = resolveQueueAnchor(trackIds, queueBody.currentIndex, queueBody.positionMs, queueBody.playing, fail);
				const contextField = readPartyContext({ context: queueBody.context }, fail);
				const hostState = stateFor(model, session.userId);
				for (const id of trackIds) {
					if (!trackFor(hostState, id)) fail(404, 'not_found', 'Track not found.');
				}
				seed = { trackIds, context: contextField.value, ...anchor };
			}
			if (rooms.size >= maxRooms) fail(503, 'unavailable', 'No room is available right now.');
			if (mode.public && publicRoomCount() >= maxPublicRooms) {
				fail(503, 'unavailable', 'No room is available right now.');
			}
			const now = new Date().toISOString();
			const member = {
				id: opaqueId(),
				hash: session.hash,
				userId: session.userId,
				name: displayName(session),
				hasProfile: Boolean(profileName(session.userId)),
				joinedAt: now
			};
			const invite = opaqueId();
			const room = {
				id: opaqueId(),
				name: body.name === undefined ? DEFAULT_NAME : cleanName(body.name),
				autoName: body.name === undefined,
				inviteHash: sha256(invite),
				hostId: member.id,
				members: new Map([[member.id, member]]),
				membersByHash: new Map([[member.hash, member]]),
				joined: [],
				expiresAt: Date.now() + ROOM_TTL_MS,
				revision: 1,
				presence: 0,
				closed: false,
				membersCanAdd: true,
				membersCanControl: true,
				source,
				context: seed ? seed.context : null,
				entries: [],
				listeners: new Set(),
				public: false,
				guestHash: '',
				guestExpiresAt: 0,
				guestMax: maxGuests,
				guestAudioEnabled: false,
				guestAudioByGuest: new Map(),
				advanceTimer: null,
				guestTokens: new Map(),
				guestTokenSeq: 0,
				playback: {
					entryId: null, playing: false, positionMs: 0, anchoredAt: now
				}
			};
			member.joinedId = seatMemberRecord(room, session.userId, member.name).id;
			if (seed) {
				for (const id of seed.trackIds) {
					room.entries.push(makePartyEntry(room, member, id));
				}
				if (seed.currentIndex !== null && room.entries.length > 0) {
					const entry = room.entries[seed.currentIndex];
					const playing = seed.playing && source === 'queue';
					room.playback = {
						entryId: entry.id,
						playing,
						positionMs: Math.min(seed.positionMs, entry.durationMs),
						anchoredAt: now
					};
				}
			}
			rooms.set(room.id, room);
			armAdvance(room);
			if (!mode.public) {
				writeJson(res, 201, { room: snapshot(room, member), invite });
				return;
			}
			const link = makePublic(room, mode.minutes, req);
			writeJson(res, 201, {
				room: snapshot(room, member),
				invite,
				guestInvite: link.guestInvite,
				guestUrl: link.guestUrl,
				guestExpiresAt: link.guestExpiresAt
			});
			return;
		}

		const match = route.match(/^\/party\/rooms\/([A-Za-z0-9_-]+)(\/.*)?$/);
		const room = match && rooms.get(match[1]);
		if (!room) fail(404, 'not_found', 'Room not found.');
		const rest = match[2] ?? '';

		if (rest === '/join') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const existing = room.membersByHash.get(session.hash);
			if (existing) {
				writeJson(res, 200, snapshot(room, existing));
				return;
			}
			const body = await readJson(req);
			// The member invite, or while the room is public and the link unexpired
			// the public link's: a signed-in user who opens a public link joins as a member.
			const publicLive = room.public && Date.now() < room.guestExpiresAt;
			const accepted = typeof body?.invite === 'string' &&
				(safeEqual(room.inviteHash, sha256(body.invite)) ||
					(publicLive && safeEqual(room.guestHash, sha256(body.invite))));
			if (!accepted || memberBarred(room, session.userId)) {
				fail(404, 'not_found', 'This invite is invalid or has expired.');
			}
			if (rooms.get(room.id) !== room) fail(404, 'not_found', 'Room not found.');
			if (room.members.size >= MAX_MEMBERS) {
				fail(409, 'conflict', 'This party is full.');
			}
			const member = {
				id: opaqueId(),
				hash: session.hash,
				userId: session.userId,
				name: displayName(session),
				hasProfile: Boolean(profileName(session.userId)),
				joinedAt: new Date().toISOString()
			};
			member.joinedId = seatMemberRecord(room, session.userId, member.name).id;
			room.members.set(member.id, member);
			room.membersByHash.set(member.hash, member);
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}

		const member = room.membersByHash.get(session.hash);
		if (!member) fail(404, 'not_found', 'Room not found.');

		if (rest === '' && req.method === 'GET') {
			writeJson(res, 200, snapshot(room, member));
			return;
		}
		if (rest === '/events') {
			ensureMethod(req, ['GET']);
			events(room, req, res, member);
			return;
		}
		if (rest === '') {
			ensureMethod(req, ['GET', 'DELETE']);
			requireCsrf(req, session);
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can end the room.');
			closeRoom(room);
			writeEmpty(res, 204);
			return;
		}
		if (rest === '/playback') {
			ensureMethod(req, ['PUT']);
			requireCsrf(req, session);
			// Jam: any member may write the shared playback anchor. The
			// selected entry is checked against the caller's own visibility
			// and formats below, exactly as a queue add is.
			const body = await readJson(req);
			requireRevision(room, body);
			if (!isHost(room, member) && !room.membersCanControl) {
				fail(403, 'forbidden', 'The host has turned off member playback control.');
			}
			if (room.source !== 'queue') fail(409, 'conflict', 'The room changed. Refresh and try again.');
			const ended = body.ended === true;
			if (ended && body.entryId === null) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'ended' });
			}
			if (typeof body.entryId === 'string' && typeof body.playing === 'boolean' &&
				Number.isSafeInteger(body.positionMs) && body.positionMs >= 0 &&
				!room.entries.some((entry) => entry.id === body.entryId)) {
				fail(404, 'not_found', 'Track not found.');
			}
			if (!playbackValid(body, room.entries)) {
				fail(400, 'invalid_request', 'Check the room playback state.');
			}
			const { entryId, playing, positionMs } = body;
			const entry = room.entries.find((item) => item.id === entryId);
			const track = entry && trackFor(stateFor(model, member.userId), entry.trackId);
			if (entryId !== null && !track) fail(404, 'not_found', 'Track not found.');
			const formats = body.audioFormats === undefined || body.audioFormats === null
				? { tokens: null, explicit: false }
				: Array.isArray(body.audioFormats) && body.audioFormats.every((token) => typeof token === 'string')
					? { tokens: new Set(body.audioFormats.map((token) => token.trim().toLowerCase()).filter(Boolean)), explicit: true }
					: null;
			if (!formats) fail(400, 'invalid_request', 'Check the playback formats.');
			if (track && !directAllowed(track, formats) && !convertible(track)) {
				fail(415, 'unsupported_media', "Jellyfin couldn't play or convert this track.");
			}
			if (ended) {
				// A listener's end-of-stream hint, accepted from any seat as
				// a correction: it must name the current entry.
				if (room.playback.entryId !== entryId) fail(409, 'conflict', 'The room changed. Refresh and try again.');
				applyAdvance(room);
			} else {
				room.playback = {
					entryId,
					playing,
					positionMs: Math.min(positionMs, track?.durationMs ?? 0),
					anchoredAt: new Date().toISOString()
				};
			}
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}
		if (rest === '/queue/batch') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (!Number.isSafeInteger(body.revision)) fail(400, 'invalid_request', 'A room revision is required.');
			if (body.mode !== 'replace' && body.mode !== 'append' && body.mode !== 'next') {
				fail(400, 'invalid_request', 'Choose a queue change.', { field: 'mode' });
			}
			const trackIds = readTrackIdList(body.trackIds, fail);
			if (body.mode !== 'replace' && trackIds.length === 0) {
				fail(400, 'invalid_request', 'Choose songs to add.', { field: 'trackIds' });
			}
			let wantsQueueSource = false;
			if (body.source !== undefined) {
				if (body.source !== 'queue') fail(400, 'invalid_request', 'Choose Queue.', { field: 'source' });
				wantsQueueSource = true;
			}
			const contextField = readPartyContext(body, fail);
			let anchor = null;
			if (body.mode === 'replace') {
				anchor = resolveQueueAnchor(trackIds, body.currentIndex, body.positionMs, body.playing, fail);
			} else {
				if (body.positionMs !== undefined &&
					(!Number.isSafeInteger(body.positionMs) || body.positionMs < 0 || body.positionMs > MAX_POSITION_MS)) {
					fail(400, 'invalid_range', 'Invalid playback anchor.', { field: 'positionMs' });
				}
				if (body.currentIndex !== undefined && body.currentIndex !== null && !Number.isSafeInteger(body.currentIndex)) {
					fail(400, 'invalid_range', 'Invalid playback anchor.', { field: 'currentIndex' });
				}
				if (body.playing !== undefined && typeof body.playing !== 'boolean') {
					fail(400, 'invalid_request', 'Check the playback anchor.', { field: 'playing' });
				}
			}
			if (body.revision !== room.revision) fail(409, 'conflict', 'The room changed. Refresh and try again.');
			const host = isHost(room, member);
			if (room.source !== 'queue') {
				if (!(host && body.mode === 'replace' && wantsQueueSource)) {
					fail(409, 'conflict', 'The room changed. Refresh and try again.');
				}
			} else if (wantsQueueSource && !host) {
				fail(403, 'forbidden', 'Only the host can change the source.');
			}
			if (!host) {
				if (body.mode === 'replace') {
					if (!room.membersCanAdd || !room.membersCanControl) {
						fail(403, 'forbidden', 'The host has turned off changes to the queue.');
					}
				} else if (!room.membersCanAdd) {
					fail(403, 'forbidden', 'The host has turned off member queue changes.');
				}
			}
			if (body.mode !== 'replace' && room.entries.length + trackIds.length > MAX_ENTRIES) {
				fail(409, 'conflict', 'The party queue is full.');
			}
			const state = stateFor(model, member.userId);
			for (const id of trackIds) {
				if (!trackFor(state, id)) fail(404, 'not_found', 'Track not found.');
			}
			if (body.mode === 'replace' && anchor.currentIndex !== null) {
				const selected = trackFor(state, trackIds[anchor.currentIndex]);
				audioPlan(selected, requestedAudioFormats(body.audioFormats), 0);
			}
			const now = new Date().toISOString();
			if (wantsQueueSource && host && room.source === 'radio') setSource(room, 'queue');
			if (body.mode === 'replace') {
				const entries = trackIds.map((id) => makePartyEntry(room, member, id));
				room.entries = entries;
				room.context = entries.length > 0 && contextField.present ? contextField.value : null;
				if (anchor.currentIndex !== null) {
					const selected = entries[anchor.currentIndex];
					room.playback = {
						entryId: selected.id,
						playing: anchor.playing,
						positionMs: Math.min(anchor.positionMs, selected.durationMs),
						anchoredAt: now
					};
				} else {
					room.playback = { entryId: null, playing: false, positionMs: 0, anchoredAt: now };
				}
			} else {
				const entries = trackIds.map((id) => makePartyEntry(room, member, id));
				if (body.mode === 'append') {
					room.entries.push(...entries);
				} else {
					const current = room.entries.findIndex((entry) => entry.id === room.playback.entryId);
					room.entries.splice(current >= 0 ? current + 1 : 0, 0, ...entries);
				}
				if (contextField.present) room.context = contextField.value;
			}
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}
		if (rest === '/queue') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			if (!isHost(room, member) && !room.membersCanAdd) {
				fail(403, 'forbidden', 'The host is choosing the songs right now.');
			}
			const body = await readJson(req);
			requireRevision(room, body);
			const track = trackFor(stateFor(model, member.userId), body.trackId);
			if (!track) fail(404, 'not_found', 'Track not found.');
			if (room.entries.length >= MAX_ENTRIES) fail(409, 'conflict', 'The party queue is full.');
			// A song that is the current one or still waiting is not queued twice;
			// one the room has moved past can be queued again.
			{
				const at = room.entries.findIndex((entry) => entry.id === room.playback.entryId);
				if (room.entries.slice(Math.max(0, at)).some((entry) => entry.trackId === track.id)) {
					fail(409, 'already_queued', 'That song is already in the queue.');
				}
			}
			const entry = {
				id: opaqueId(),
				trackId: track.id,
				addedById: member.id,
				addedByName: member.name
			};
			{
				// Guests (now or later) see only strings captured from the adding
				// member's view, never the track.
				const dto = trackDto(partyModel, stateFor(model, member.userId), track);
				entry.title = cleanDisplay(dto.title) || 'Untitled';
				entry.artist = cleanDisplay(dto.artist?.name) || null;
				entry.durationMs = Math.max(0, dto.durationMs);
			}
			room.entries.push(entry);
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}
		if (rest === '/settings') {
			ensureMethod(req, ['PUT']);
			requireCsrf(req, session);
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can change the room.');
			const body = await readJson(req);
			const hasOther = body.name !== undefined || body.membersCanAdd !== undefined ||
				body.membersCanControl !== undefined || body.guestAudio !== undefined || body.source !== undefined;
			if ((body.visibility === undefined && !hasOther) || (hasOther && !Number.isSafeInteger(body.revision)) ||
				(body.visibility === undefined && (body.guestAcknowledgement !== undefined || body.guestLinkMinutes !== undefined))) {
				fail(400, 'invalid_request', 'Choose a setting to change.');
			}
			if (body.revision !== undefined && !Number.isSafeInteger(body.revision)) {
				fail(400, 'invalid_request', 'A room revision is required.');
			}
			// A visibility change alone is not an optimistic edit; anything else is.
			if (hasOther) requireRevision(room, body);
			let name;
			if (body.name !== undefined) {
				name = cleanName(body.name);
				if (name === null) fail(400, 'invalid_request', 'Use a room name between 1 and 40 characters.');
			}
			if (body.membersCanAdd !== undefined && typeof body.membersCanAdd !== 'boolean') {
				fail(400, 'invalid_request', 'Choose who can add songs.');
			}
			if (body.membersCanControl !== undefined && typeof body.membersCanControl !== 'boolean') {
				fail(400, 'invalid_request', 'Choose who can control playback.');
			}
			if (body.guestAudio !== undefined && typeof body.guestAudio !== 'boolean') {
				fail(400, 'invalid_request', 'Choose whether guests can listen on their phones.', { field: 'guestAudio' });
			}
			if (body.source !== undefined && body.source !== 'queue' && body.source !== 'radio') {
				fail(400, 'invalid_request', 'Choose Queue or Live Radio.', { field: 'source' });
			}
			if (body.source === 'radio' && !radioEnabled) {
				fail(503, 'unavailable', 'Live Radio is unavailable.');
			}
			let wantPublic = room.public;
			if (body.visibility !== undefined) {
				if (body.visibility !== 'private' && body.visibility !== 'public') {
					fail(400, 'invalid_request', 'Check the request.', { field: 'visibility' });
				}
				wantPublic = body.visibility === 'public';
			}
			const goingPublic = body.visibility !== undefined && wantPublic && !room.public;
			const goingPrivate = body.visibility !== undefined && !wantPublic && room.public;
			let minutes = DEFAULT_LINK_MINUTES;
			if (goingPublic) {
				requireAck(body);
				minutes = linkMinutes(body.guestLinkMinutes);
			} else if (body.visibility !== undefined &&
				(body.guestAcknowledgement !== undefined || body.guestLinkMinutes !== undefined)) {
				fail(400, 'invalid_request', 'Check the request.');
			}
			if (body.guestAudio === true) {
				// Phone listening exists only in a public room; turning it
				// off is always allowed.
				const finalPublic = goingPrivate ? false : goingPublic || room.public;
				if (!finalPublic) {
					fail(400, 'invalid_request', 'Guest phone listening needs a public room.', { field: 'guestAudio' });
				}
			}
			if (!hasOther && !goingPublic && !goingPrivate) {
				writeJson(res, 200, snapshot(room, member));
				return;
			}
			if (goingPublic && publicRoomCount() >= maxPublicRooms) {
				fail(503, 'unavailable', 'No room is available right now.');
			}
			if (name !== undefined) {
				room.name = name;
				room.autoName = false;
			}
			if (body.membersCanAdd !== undefined) room.membersCanAdd = body.membersCanAdd;
			if (body.membersCanControl !== undefined) room.membersCanControl = body.membersCanControl;
			if (body.source !== undefined) setSource(room, body.source);
			let link = null;
			if (goingPublic) link = makePublic(room, minutes, req);
			else if (goingPrivate) makePrivate(room);
			// After a visibility change (which resets it), as in Go.
			if (body.guestAudio !== undefined) room.guestAudioEnabled = body.guestAudio;
			publish(room);
			// The only settings response that carries the new public link.
			writeJson(res, 200, link ? { ...snapshot(room, member), ...link } : snapshot(room, member));
			return;
		}
		if (rest === '/invite' || rest === '/host') {
			ensureMethod(req, [rest === '/invite' ? 'POST' : 'PUT']);
			requireCsrf(req, session);
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can change the room.');
			if (rest === '/invite') {
				const body = await readJson(req);
				// Optional revision: a stale rotation must not invalidate a
				// link another host tab just minted.
				if (body?.revision !== undefined) {
					if (!Number.isSafeInteger(body.revision)) {
						fail(400, 'invalid_request', 'A room revision is required.');
					}
					if (body.revision !== room.revision) {
						fail(409, 'conflict', 'The room changed. Refresh and try again.');
					}
				}
				const invite = opaqueId();
				room.inviteHash = sha256(invite);
				publish(room);
				writeJson(res, 200, { invite, revision: room.revision });
				return;
			}
			const body = await readJson(req);
			requireRevision(room, body);
			const target = room.members.get(body.memberId);
			if (!target) fail(404, 'not_found', 'Member not found.');
			if (target.id === member.id || target.guest) fail(400, 'invalid_request', 'Choose another member.');
			room.hostId = target.id;
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}

		if (rest === '/joined') {
			ensureMethod(req, ['GET']);
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can do that.');
			writeJson(res, 200, {
				revision: room.revision,
				joined: room.joined.map((rec) => {
					const seat = seatOf(room, rec);
					return {
						id: rec.id,
						kind: rec.guest ? 'guest' : 'member',
						name: rec.name,
						host: Boolean(seat) && seat.id === room.hostId,
						present: Boolean(seat),
						online: Boolean(seat) && memberOnline(room, seat),
						memberId: seat ? seat.id : null,
						firstJoinedAt: new Date(rec.first).toISOString(),
						lastSeenAt: new Date(seat && memberOnline(room, seat) ? Date.now() : rec.last).toISOString(),
						removed: rec.banned
					};
				})
			});
			return;
		}
		const liftBan = rest.match(/^\/joined\/([A-Za-z0-9_-]+)\/ban$/);
		if (liftBan) {
			ensureMethod(req, ['DELETE']);
			requireCsrf(req, session);
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can do that.');
			const rec = room.joined.find((item) => item.id === liftBan[1]);
			if (!rec) fail(404, 'not_found', 'Not found.');
			if (!rec.banned) fail(409, 'conflict', 'That person is not barred.');
			if (rec.guest) forgetGuestEnds(room.id, rec.cookieHashes);
			rec.banned = false;
			rec.cookieHashes = [];
			publish(room);
			writeEmpty(res, 204);
			return;
		}

		const queueEntry = rest.match(/^\/queue\/([A-Za-z0-9_-]+)(\/position)?$/);
		if (queueEntry) {
			ensureMethod(req, [queueEntry[2] ? 'PUT' : 'DELETE']);
			requireCsrf(req, session);
			const entry = room.entries.find((item) => item.id === queueEntry[1]);
			if (!entry) fail(404, 'not_found', 'Song not found.');
			const body = await readJson(req);
			requireRevision(room, body);
			const index = room.entries.indexOf(entry);
			if (queueEntry[2]) {
				if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can reorder the queue.');
				if (!Number.isSafeInteger(body.index) || body.index < 0 || body.index >= room.entries.length) {
					fail(400, 'invalid_request', 'Choose a valid queue position.');
				}
				const moved = [...room.entries];
				moved.splice(index, 1);
				moved.splice(body.index, 0, entry);
				room.entries = moved;
			} else {
				const current = room.playback.entryId === entry.id;
				if (current && !isHost(room, member)) {
					fail(403, 'forbidden', 'Only the host can remove the current song.');
				}
				if (!isHost(room, member) && entry.addedById !== member.id) {
					fail(403, 'forbidden', 'You can only remove songs you added.');
				}
				room.entries.splice(index, 1);
				if (current) {
					room.playback = {
						entryId: null,
						playing: false,
						positionMs: 0,
						anchoredAt: new Date().toISOString()
					};
				}
			}
			publish(room);
			writeJson(res, 200, snapshot(room, member));
			return;
		}

		const memberMatch = rest.match(/^\/members\/([A-Za-z0-9_-]+)$/);
		if (memberMatch) {
			ensureMethod(req, ['DELETE']);
			requireCsrf(req, session);
			const body = await readJson(req);
			// Removing someone is moderation, not an optimistic edit: in a public
			// room it neither requires nor checks the revision. A private room
			// keeps the strict contract.
			if (!room.public) requireRevision(room, body);
			if (memberMatch[1] === 'me') {
				if (isHost(room, member)) {
					closeRoom(room);
					writeEmpty(res, 204);
					return;
				}
				removeMember(room, member, false);
				publish(room);
				writeEmpty(res, 204);
				return;
			}
			if (!isHost(room, member)) fail(403, 'forbidden', 'Only the host can remove members.');
			const target = room.members.get(memberMatch[1]);
			if (!target) fail(404, 'not_found', 'Member not found.');
			if (target.id === member.id) fail(400, 'invalid_request', 'End the room to leave.');
			removeMember(room, target, true, GUEST_END.removed);
			publish(room);
			writeEmpty(res, 204);
			return;
		}

		fail(404, 'not_found', 'Not found.');
	}

	// Guest routes authenticate the guest cookie (or, for the host's link
	// controls, the member session) themselves, so the server dispatches them
	// before its member-session check.
	handleParty.guest = handleGuest;
	return handleParty;
}
