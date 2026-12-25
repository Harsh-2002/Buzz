import { createHash, randomBytes } from 'node:crypto';
import { stateFor, trackDto, trackVisible } from './model.mjs';

// Devices ("Play on") fixture, mirroring the Go service and docs/API.md
// "Devices (Play on)": device registry with client-derived naming, presence,
// account playback authority, commands with acks, claim/take-over, and
// transfer with proof-before-fence. In-memory only, like Party rooms.

const MAX_ROWS = 16;
const MAX_CLIENTS = 4;
const MAX_STREAMS_ACCOUNT = 8;
const MAX_STREAMS_PROCESS = 64;
const RETENTION_MS = 7 * 24 * 60 * 60 * 1000;
const GHOST_MS = 24 * 60 * 60 * 1000;
const ONLINE_MS = 45 * 1000;
const ONLINE_PLAYING_MS = 90 * 1000;
const ACK_MS = 5 * 1000;
const PROOF_MS = 10 * 1000;
const TRANSFER_WINDOW_MS = 30 * 1000;
const QUEUE_MAX = 500;
const NAME_MAX = 40;
const ID_RE = /^[A-Za-z0-9_-]{1,128}$/;
const BROWSER_KEY_RE = /^[A-Za-z0-9._-]{8,128}$/;
const KINDS = new Set(['phone', 'tablet', 'computer']);
const CONTEXT_KINDS = new Set([
	'album', 'playlist', 'search', 'shelf', 'songs', 'liked', 'artist', 'genre', 'download', 'similar', 'queue'
]);
const CONTROL_OR_FORMAT = /[\u0000-\u001f\u007f-\u009f\p{Cf}]/u;
const SERVER_APPLIED = new Set([
	'set_shuffle', 'set_repeat', 'set_autoplay',
	'queue_add', 'queue_remove', 'queue_move', 'queue_clear_upcoming'
]);
const QUEUE_EDITS = new Set(['queue_add', 'queue_remove', 'queue_move', 'queue_clear_upcoming']);
const KINDS_SET = new Set([
	'play', 'pause', 'next', 'previous', 'seek', 'play_entry', 'set_volume',
	'set_shuffle', 'set_repeat', 'set_autoplay',
	'queue_add', 'queue_remove', 'queue_move', 'queue_clear_upcoming'
]);

function sha256(value) {
	return createHash('sha256').update(value).digest('hex');
}

function randomId(prefix, bytes = 12) {
	return `${prefix}_${randomBytes(bytes).toString('base64url')}`;
}

function validName(raw) {
	if (typeof raw !== 'string') return null;
	const name = raw.trim();
	if (!name || [...name].length > NAME_MAX) return null;
	for (const ch of name) {
		if (CONTROL_OR_FORMAT.test(ch)) return null;
	}
	return name;
}

function cleanComponent(raw) {
	if (typeof raw !== 'string') return '';
	let out = '';
	for (const ch of raw) {
		if (!CONTROL_OR_FORMAT.test(ch)) out += ch;
	}
	out = out.trim();
	return [...out].slice(0, 200).join('');
}

function iso(ms) {
	return new Date(ms).toISOString();
}

export function createDevicesFixture(model, deps) {
	const { ensureMethod, fail, readJson, requireCsrf, writeEmpty, writeJson } = deps;
	const now = deps.now ?? (() => Date.now());
	const accounts = new Map(); // userId -> account state (fixture is one library)
	let processStreams = 0;

	function account(userId) {
		let acct = accounts.get(userId);
		if (!acct) {
			acct = {
				userId,
				devices: new Map(), // browserKeyHash -> row
				clients: new Map(), // clientId -> client
				streams: new Set(),
				pending: new Map(),
				log: new Map(), // commandId -> settled outcome (poll shape fields)
				transfer: null,
				station: null,
				presence: 0,
				onlineDevices: new Map(),
				volumes: new Map(),
				seqNext: 0,
				playback: {
					epoch: 0, revision: 0, activeDeviceId: '', activeClientId: '',
					historySegmentId: '', queue: [], currentEntryId: '', playing: false,
					positionMs: 0, anchoredAtMs: 0, shuffle: false, repeat: 'off',
					autoplayContinuation: true, context: null, ended: false, hasPlayback: false
				},
				cmdTimes: [], // rate limit (account, minute window)
				connectTimes: new Map()
			};
			accounts.set(userId, acct);
		}
		return acct;
	}

	function sessionKey(session) {
		return session.hash ?? session.userId ?? '';
	}

	function touchSession(client, session) {
		if (client && session) client.sessionHash = sessionKey(session);
	}

	function callerClient(acct, clientId, session) {
		const client = acct.clients.get(clientId);
		return client && (!client.supportsStation || client.sessionHash === sessionKey(session)) ? client : null;
	}

	function callerDeviceId(acct, session) {
		const key = sessionKey(session);
		const ids = [...acct.clients.values()]
			.filter((c) => c.sessionHash === key && key !== '')
			.map((c) => c.deviceId)
			.sort();
		return ids[0] ?? null;
	}

	function deviceById(acct, id) {
		for (const row of acct.devices.values()) {
			if (row.id === id) return row;
		}
		return null;
	}

	function clientOnline(acct, client, at) {
		if (!client) return false;
		const window = client.audiblePlaying ? ONLINE_PLAYING_MS : ONLINE_MS;
		return at - client.lastBeatMs <= window;
	}

	function deviceOnline(acct, deviceId, at) {
		for (const c of acct.clients.values()) {
			if (c.deviceId === deviceId && clientOnline(acct, c, at)) return true;
		}
		return false;
	}

	function deviceParty(acct, deviceId, at) {
		for (const c of acct.clients.values()) {
			if (c.deviceId === deviceId && c.mode === 'party' && clientOnline(acct, c, at)) return true;
		}
		return false;
	}

	function stationTarget(acct, deviceId, at) {
		return [...acct.clients.values()]
			.filter((c) => c.deviceId === deviceId && c.supportsStation && c.mode !== 'party' && clientOnline(acct, c, at))
			.sort((a, b) => Number(b.streams > 0) - Number(a.streams > 0) || (a.id < b.id ? -1 : 1))[0];
	}

	function stationPayload(tr) {
		return { station: tr.station, pendingEpoch: tr.pendingEpoch,
			proofDeadline: iso(tr.proofDeadlineMs), expiresAt: iso(tr.expiresAtMs) };
	}

	function reconcileStation(acct, at) {
		if (!acct.station) return;
		const pb = acct.playback;
		const owner = acct.clients.get(pb.activeClientId);
		const tr = acct.transfer;
		if (!owner?.supportsStation || deviceParty(acct, owner.deviceId, at)) {
			if (tr) settle(acct, tr.commandId, 'failed', 'source_changed', at);
			acct.station = null;
			pb.epoch += 1;
			pb.revision += 1;
			fence(acct, pb.activeDeviceId, pb.epoch, 'station_left', '', at, pb.activeClientId);
			pb.activeDeviceId = '';
			pb.activeClientId = '';
			broadcastRevision(acct);
		} else if (tr?.station && (!acct.clients.get(tr.targetClientId)?.supportsStation || deviceParty(acct, tr.targetDeviceId, at))) {
			settle(acct, tr.commandId, 'failed', 'target_unavailable', at);
		}
	}

	function currentEntry(acct) {
		return acct.playback.queue.find((e) => e.entryId === acct.playback.currentEntryId) ?? null;
	}

	function projected(acct, at) {
		let pos = acct.playback.positionMs;
		if (acct.playback.playing && acct.playback.anchoredAtMs) {
			pos += at - acct.playback.anchoredAtMs;
		}
		const cur = currentEntry(acct);
		if (pos < 0) pos = 0;
		if (cur && cur.durationMs > 0 && pos > cur.durationMs) pos = cur.durationMs;
		return pos;
	}

	function frame(event, data) {
		return `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
	}

	function enqueue(acct, text, onlyDevice = null, onlyClient = null) {
		for (const stream of acct.streams) {
			if (onlyDevice && stream.deviceId !== onlyDevice) continue;
			if (onlyClient && stream.clientId !== onlyClient) continue;
			stream.res.write(text);
		}
	}

	function refreshPresence(acct, at) {
		const seen = new Map();
		for (const c of acct.clients.values()) {
			if (clientOnline(acct, c, at)) {
				seen.set(c.deviceId, (seen.get(c.deviceId) ?? 0) | (c.mode === 'party' ? 1 : 0) | (c.supportsStation ? 2 : 0));
			}
		}
		let changed = seen.size !== acct.onlineDevices.size;
		if (!changed) {
			for (const [id, flags] of seen) {
				if (acct.onlineDevices.get(id) !== flags) changed = true;
			}
		}
		if (changed) {
			acct.onlineDevices = seen;
			acct.presence += 1;
			enqueue(acct, `event: presence\ndata: ${acct.presence}\n\n`);
		}
	}

	function settle(acct, commandId, status, reason, at) {
		const cmd = acct.pending.get(commandId);
		if (!cmd) return false;
		acct.pending.delete(commandId);
		if (acct.transfer?.commandId === commandId && status !== 'applied') {
			const tr = acct.transfer;
			acct.transfer = null;
			if (tr.station) abortTransfer(acct, tr, reason, at);
		}
		const row = {
			commandId, kind: cmd.kind, targetDeviceId: cmd.targetDeviceId, status,
			epoch: acct.playback.epoch, revision: acct.playback.revision,
			baseEpoch: cmd.baseEpoch, baseRevision: cmd.baseRevision,
			pendingEpoch: null, expiresAt: iso(cmd.expiresAtMs),
			settledAt: iso(at), reason: reason || null
		};
		acct.log.set(commandId, row);
		enqueue(acct, frame('command_result', {
			commandId, kind: cmd.kind, targetDeviceId: cmd.targetDeviceId, status,
			revision: row.revision, epoch: row.epoch, reason: reason || null
		}));
		return true;
	}

	function sweep(acct, at) {
		reconcileStation(acct, at);
		for (const [id, cmd] of [...acct.pending.entries()]) {
			if (acct.transfer?.commandId === id) {
				const tr = acct.transfer;
				if (tr.blocked && at >= tr.expiresAtMs) settle(acct, id, 'expired', 'transfer_timeout', at);
				else if (!tr.blocked && at >= tr.proofDeadlineMs) settle(acct, id, 'expired', 'proof_timeout', at);
				continue;
			}
			if (at > cmd.ackDeadlineMs) settle(acct, id, 'expired', 'ack_timeout', at);
		}
		refreshPresence(acct, at);
		// Lazy command-log prune: 24 h (fixture keeps it simple and bounded).
		for (const [id, row] of acct.log) {
			if (!row.settledAt || Date.parse(row.settledAt) < at - 24 * 60 * 60 * 1000) acct.log.delete(id);
		}
	}

	function broadcastRevision(acct) {
		enqueue(acct, `event: revision\ndata: ${acct.playback.revision}\n\n`);
	}

	function dispatch(acct, cmd, payload) {
		enqueue(acct, commandFrame(cmd, payload), cmd.targetDeviceId, cmd.targetClientId);
	}

	function commandFrame(cmd, payload) {
		return frame('command', {
			commandId: cmd.commandId, kind: cmd.kind, targetDeviceId: cmd.targetDeviceId,
			epoch: cmd.epoch, issuedByDeviceId: cmd.issuedBy || null,
			baseEpoch: cmd.baseEpoch, baseRevision: cmd.baseRevision,
			expiresAt: iso(cmd.expiresAtMs), payload: payload ?? {}
		});
	}

	function abortTransfer(acct, tr, reason, at) {
		dispatch(acct, {
			commandId: randomId('cmd'), kind: 'transfer_abort', targetDeviceId: tr.targetDeviceId,
			targetClientId: tr.targetClientId, epoch: tr.pendingEpoch, issuedBy: '',
			baseEpoch: acct.playback.epoch, baseRevision: acct.playback.revision, expiresAtMs: at + ACK_MS
		}, { commandId: tr.commandId, pendingEpoch: tr.pendingEpoch, reason });
	}

	function fence(acct, targetDeviceId, newEpoch, reason, newDeviceId, at, targetClientId) {
		dispatch(acct, {
			commandId: randomId('cmd'), kind: 'fence', targetDeviceId, targetClientId,
			epoch: newEpoch, issuedBy: '', baseEpoch: acct.playback.epoch,
			baseRevision: acct.playback.revision, expiresAtMs: at + ACK_MS
		}, { reason, newEpoch, newDeviceId, recordHistory: false });
	}

	function pollDto(acct, commandId) {
		const cmd = acct.pending.get(commandId);
		if (cmd) {
			const dto = {
				commandId, kind: cmd.kind, targetDeviceId: cmd.targetDeviceId, status: 'pending',
				epoch: acct.playback.epoch,
				revision: cmd.appliedRevision || acct.playback.revision,
				baseEpoch: cmd.baseEpoch, baseRevision: cmd.baseRevision,
				pendingEpoch: null, expiresAt: iso(cmd.expiresAtMs), settledAt: null, reason: null
			};
			if (acct.transfer?.commandId === commandId) {
				dto.pendingEpoch = acct.transfer.pendingEpoch;
				if (acct.transfer.blocked) dto.status = 'blocked';
			}
			return dto;
		}
		return acct.log.get(commandId) ?? null;
	}

	function recordPending(acct, cmd) {
		acct.pending.set(cmd.commandId, cmd);
	}

	function recordRejected(acct, commandId, kind, targetDeviceId, reason, baseEpoch, baseRevision, at) {
		acct.log.set(commandId, {
			commandId, kind, targetDeviceId, status: 'rejected',
			epoch: acct.playback.epoch, revision: acct.playback.revision,
			baseEpoch, baseRevision, pendingEpoch: null,
			expiresAt: iso(at), settledAt: iso(at), reason
		});
	}

	function playbackDto(acct, at) {
		const pb = acct.playback;
		const cur = currentEntry(acct);
		return {
			entryId: pb.currentEntryId || null,
			playing: pb.playing,
			// The raw anchor: positionMs is measured at anchoredAt and serverTime is
			// when the record was built, so clients project it themselves.
			positionMs: pb.positionMs,
			anchoredAt: iso(pb.anchoredAtMs || at),
			serverTime: iso(at),
			durationMs: cur ? cur.durationMs : 0,
			shuffle: pb.shuffle,
			repeat: pb.repeat,
			autoplayContinuation: pb.autoplayContinuation,
			ended: pb.ended,
			historySegmentId: pb.historySegmentId || null,
			queue: pb.queue.map((e) => ({
				entryId: e.entryId, trackId: e.trackId, title: e.title,
				...(e.subtitle !== undefined ? { subtitle: e.subtitle } : {}),
				durationMs: e.durationMs, source: e.source
			})),
			context: pb.context
		};
	}

	function snapshot(acct, you, at) {
		const devices = [];
		for (const row of acct.devices.values()) {
			const clients = [...acct.clients.values()].filter((c) => c.deviceId === row.id);
			const online = deviceOnline(acct, row.id, at);
			let lastSeen = row.lastSeenAtMs;
			let supportsVolume = null;
			let ready = false;
			for (const c of clients) {
				if (c.lastBeatMs > lastSeen) lastSeen = c.lastBeatMs;
				if (c.id === acct.playback.activeClientId && c.supportsVolume !== undefined) supportsVolume = c.supportsVolume;
				if (c.readyForAudio) ready = true;
			}
			if (supportsVolume === null) {
				for (const c of clients) {
					if (c.supportsVolume !== undefined) { supportsVolume = c.supportsVolume; break; }
				}
			}
			if (clients.length === 0) ready = !!row.caps?.readyForAudio;
			else if (supportsVolume === null && row.caps?.supportsVolume !== undefined) supportsVolume = row.caps.supportsVolume;
			const vol = acct.volumes.get(row.id);
			devices.push({
				id: row.id, name: row.name,
				kind: row.kind, standalone: row.standalone,
				thisDevice: !!you && you.deviceId === row.id,
				online, away: !online, lastSeenAt: iso(lastSeen),
				isActivePlayer: acct.playback.activeDeviceId === row.id && acct.playback.activeDeviceId !== '',
				mode: deviceParty(acct, row.id, at) ? 'party'
					: (acct.playback.activeDeviceId === row.id ? (acct.station ? 'station' : 'player') : 'controller'),
				clients: clients.length,
				capabilities: { supportsVolume, readyForAudio: ready,
					...(!deviceParty(acct, row.id, at) && stationTarget(acct, row.id, at) ? { supportsStation: true } : {}) },
				volume0to100: vol ? vol.value : null,
				volumeUpdatedAt: vol ? iso(vol.updatedAtMs) : null
			});
		}
		devices.sort((a, b) => a.id < b.id ? -1 : 1);
		return {
			revision: acct.playback.revision, epoch: acct.playback.epoch, serverTime: iso(at),
			you: you ?? null,
			activeDeviceId: acct.playback.activeDeviceId,
			activeClientId: acct.playback.activeClientId,
			...(acct.station ? { station: acct.station } : {}),
			pendingTransfer: acct.transfer ? {
				commandId: acct.transfer.commandId, targetDeviceId: acct.transfer.targetDeviceId,
				pendingEpoch: acct.transfer.pendingEpoch, expiresAt: iso(acct.transfer.expiresAtMs),
				blocked: acct.transfer.blocked
			} : null,
			devices,
			playback: acct.playback.hasPlayback ? playbackDto(acct, at) : null
		};
	}

	function lowestOrdinal(acct, base, excludeId) {
		const used = new Set();
		for (const row of acct.devices.values()) {
			if (row.id === excludeId) continue;
			if (row.baseName === base) used.add(row.ordinal || 1);
		}
		let ord = 1;
		while (used.has(ord)) ord += 1;
		return ord;
	}

	function displayName(base, ord) {
		return ord <= 1 ? base : `${base} (${ord})`;
	}

	// Applies the naming rules for a (possibly new) client label. Names are
	// purely derived (base + stable ordinal) and updated in place; there is
	// no custom-name state. kind '' keeps the stored kind.
	function applyLabel(acct, row, base, kind, standalone) {
		const nextKind = kind && KINDS.has(kind) ? kind : row.kind;
		const nextStandalone = standalone === undefined ? row.standalone : !!standalone;
		row.kind = nextKind;
		row.standalone = nextStandalone;
		if (base) {
			const changed = row.baseName && base !== row.baseName;
			row.baseName = base;
			if (changed || !row.ordinal) {
				// Re-number only on collision with another row's base.
				row.ordinal = lowestOrdinal(acct, base, row.id);
			}
			if (!row.ordinal) row.ordinal = 1;
			row.name = displayName(base, row.ordinal);
		}
		if (!row.baseName) row.baseName = row.name || 'This device';
		if (!row.name) row.name = row.baseName;
		return row;
	}

	function parseLabel(body) {
		let base = body.name === undefined ? null : validName(body.name);
		if (body.name !== undefined && base === null) {
			fail(400, 'invalid_name', 'Check the name.', { field: 'name' });
		}
		let kind = 'unknown';
		if (body.kind !== undefined && body.kind !== null && body.kind !== '') {
			if (!KINDS.has(body.kind)) fail(400, 'invalid_request', 'Check the request.', { field: 'kind' });
			kind = body.kind;
		}
		return { base, kind };
	}

	function sanitizeContextHref(raw) {
		if (typeof raw !== 'string') return '';
		const href = raw.trim();
		if (!href || [...href].length > 200) return '';
		if (!href.startsWith('/') || href.startsWith('//') || href.includes('\\')) return '';
		for (const ch of href) {
			if (CONTROL_OR_FORMAT.test(ch) || /\s/u.test(ch)) return '';
		}
		return href;
	}

	function sanitizeContext(input) {
		if (!input || typeof input !== 'object' || Array.isArray(input)) return null;
		const kind = cleanComponent(input.kind ?? '');
		if (!CONTEXT_KINDS.has(kind)) return null;
		return {
			kind,
			id: typeof input.id === 'string' && ID_RE.test(input.id.trim()) ? input.id.trim() : '',
			title: cleanComponent(input.title ?? ''),
			href: sanitizeContextHref(input.href)
		};
	}

	function sanitizeQueue(acct, entries, state, strict) {
		if (!Array.isArray(entries) || entries.length > QUEUE_MAX) {
			fail(400, 'invalid_request', 'Check the queue.', { field: 'queue' });
		}
		// Malformed ids are a 400 on the whole list (the Go sanitize path);
		// a well-formed but unknown/hidden track is the strict-mode 404 below.
		// Non-strict seeding drops the whole queue rather than failing.
		const malformed = entries.some(
			(e) =>
				!e ||
				typeof e !== 'object' ||
				typeof e.trackId !== 'string' ||
				!ID_RE.test(e.trackId) ||
				(e.entryId !== undefined && e.entryId !== null && e.entryId !== '' && !ID_RE.test(e.entryId))
		);
		if (malformed) {
			if (strict) fail(400, 'invalid_request', 'Check the queue.', { field: 'queue' });
			return null;
		}
		const out = [];
		for (const e of entries) {
			const track = model.tracks.get(e.trackId);
			if (!track || !trackVisible(track, state)) {
				if (strict) fail(404, 'not_found', 'Not found.', { field: 'trackId' });
				continue;
			}
			const dto = trackDto(model, state, track);
			const subtitle = [track.artistName ?? dto.artist?.name ?? '', track.albumTitle ?? dto.album?.title ?? '']
				.filter(Boolean).join(' · ');
			out.push({
				entryId: e.entryId || randomId('ent'),
				trackId: track.id,
				title: dto.title ?? track.title,
				subtitle,
				durationMs: Number(e.durationMs ?? dto.durationMs ?? track.durationMs ?? 0) || 0,
				source: cleanComponent(e.source ?? '').slice(0, 16),
				seq: 0
			});
		}
		return out;
	}

	function stampSeq(acct, entries) {
		for (const e of entries) {
			acct.seqNext += 1;
			e.seq = acct.seqNext;
		}
		return entries;
	}

	function rateLimitedCommand(acct, at) {
		acct.cmdTimes = acct.cmdTimes.filter((t) => at - t < 60 * 1000);
		if (acct.cmdTimes.length >= 60) return true;
		acct.cmdTimes.push(at);
		return false;
	}

	function commitTransfer(acct, clientId, at) {
		const tr = acct.transfer;
		if (!tr) return;
		const pos = projected(acct, at);
		const oldDevice = acct.playback.activeDeviceId;
		const oldClient = acct.playback.activeClientId;
		acct.playback.epoch = tr.pendingEpoch;
		acct.playback.revision += 1;
		acct.playback.activeDeviceId = tr.targetDeviceId;
		acct.playback.activeClientId = clientId;
		const c = acct.clients.get(clientId);
		if (c) {
			c.claimedEpoch = tr.pendingEpoch;
			c.lastBeatMs = at;
		}
		if (tr.station) acct.station = tr.station;
		else {
			acct.playback.playing = tr.play;
			acct.playback.positionMs = pos;
			acct.playback.anchoredAtMs = at;
			acct.playback.ended = false;
		}
		acct.transfer = null;
		settle(acct, tr.commandId, 'applied', '', at);
		if (oldClient && oldClient !== clientId) {
			fence(acct, oldDevice, acct.playback.epoch, 'transfer', tr.targetDeviceId, at, tr.station ? oldClient : undefined);
		}
		broadcastRevision(acct);
	}

	// A target still loading (heartbeat or non-audible report naming the
	// transfer) extends the proof deadline by one window, capped at the
	// transfer window — mirrors the Go service's adaptive deadline.
	function extendProof(acct, at) {
		const tr = acct.transfer;
		if (!tr || tr.blocked) return;
		const ext = Math.min(tr.expiresAtMs, at + PROOF_MS);
		if (ext > tr.proofDeadlineMs) tr.proofDeadlineMs = ext;
	}

	function applyStateFields(acct, body, seeded, at, isTransfer) {
		const pb = acct.playback;
		if (pb.queue.length === 0 && seeded) {
			pb.queue = stampSeq(acct, seeded);
		}
		let changed = false;
		if (body.entryId !== undefined && body.entryId !== pb.currentEntryId) {
			changed = true;
			pb.currentEntryId = body.entryId || '';
		}
		if (typeof body.playing === 'boolean') pb.playing = body.playing;
		if (Number.isFinite(body.positionMs)) pb.positionMs = Math.max(0, body.positionMs);
		const cur = currentEntry(acct);
		if (cur && cur.durationMs > 0 && pb.positionMs > cur.durationMs) pb.positionMs = cur.durationMs;
		pb.anchoredAtMs = at;
		if (typeof body.shuffle === 'boolean') pb.shuffle = body.shuffle;
		if (['off', 'all', 'one'].includes(body.repeat)) pb.repeat = body.repeat;
		if (typeof body.autoplayContinuation === 'boolean') pb.autoplayContinuation = body.autoplayContinuation;
		if (typeof body.ended === 'boolean') pb.ended = body.ended;
		if (body.context !== undefined) {
			const ctx = sanitizeContext(body.context);
			if (ctx) pb.context = ctx;
		}
		let mint = false;
		if (pb.currentEntryId && pb.playing) {
			if (body.newHistorySegment === true) mint = true;
			else if (changed && !isTransfer) mint = true;
			else if (!pb.historySegmentId) mint = true;
		}
		if (mint) pb.historySegmentId = randomId('seg');
		return changed;
	}

	async function handle(req, res, url, route, session) {
		const at = now();
		const acct = account(session.userId);
		const state = stateFor(model, session.userId);

		if (route === '/devices/register') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (typeof body.browserKey !== 'string' || !BROWSER_KEY_RE.test(body.browserKey)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'browserKey' });
			}
			const { base, kind } = parseLabel(body);
			const mode = body.mode || 'controller';
			if (mode !== 'controller' && mode !== 'party') {
				fail(400, 'invalid_request', 'Check the request.', { field: 'mode' });
			}
			let clientId = typeof body.clientId === 'string' ? body.clientId.trim() : '';
			if (clientId && !ID_RE.test(clientId)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'clientId' });
			}
			if (!clientId) clientId = randomId('cli');
			sweep(acct, at);
			for (const [hash, row] of acct.devices) {
				if (at - row.lastSeenAtMs > RETENTION_MS && row.id !== acct.playback.activeDeviceId) {
					acct.devices.delete(hash);
				}
			}
			const hash = sha256(body.browserKey);
			let row = acct.devices.get(hash);
			const caps = body.capabilities && typeof body.capabilities === 'object' ? {
				supportsVolume: typeof body.capabilities.supportsVolume === 'boolean' ? body.capabilities.supportsVolume : undefined,
				readyForAudio: typeof body.capabilities.readyForAudio === 'boolean' ? body.capabilities.readyForAudio : true
			} : { readyForAudio: true };
			if (!row) {
				// Ghost collapse, mirroring the backend: forget away
				// duplicates of the same label+kind unseen >= GHOST_MS.
				const ghostBase = base ?? 'This device';
				for (const candidate of [...acct.devices.values()]) {
					if (candidate.id === acct.playback.activeDeviceId) continue;
					if (deviceOnline(acct, candidate.id, at)) continue;
					if ((candidate.baseName || candidate.name) === ghostBase && candidate.kind === kind
						&& at - candidate.lastSeenAtMs >= GHOST_MS) {
						acct.devices.delete(candidate.browserKeyHash);
						for (const [cid, c] of acct.clients) {
							if (c.deviceId === candidate.id) acct.clients.delete(cid);
						}
					}
				}
				if (acct.devices.size >= MAX_ROWS) {
					let victim = null;
					for (const candidate of acct.devices.values()) {
						if (candidate.id === acct.playback.activeDeviceId) continue;
						if (!victim || candidate.lastSeenAtMs < victim.lastSeenAtMs) victim = candidate;
					}
					if (!victim) fail(409, 'conflict', 'Too many devices on this account.');
					acct.devices.delete(victim.browserKeyHash);
					for (const [cid, c] of acct.clients) {
						if (c.deviceId === victim.id) acct.clients.delete(cid);
					}
				}
				const effectiveBase = base ?? 'This device';
				const ord = lowestOrdinal(acct, effectiveBase, null);
				row = {
					id: randomId('dev', 16), browserKeyHash: hash,
					name: displayName(effectiveBase, ord), baseName: effectiveBase,
					ordinal: ord, kind, standalone: !!body.standalone,
					caps, lastSeenAtMs: at
				};
				acct.devices.set(hash, row);
			} else {
				applyLabel(acct, row, base, kind, body.standalone);
				row.caps = { ...(row.caps ?? {}), ...Object.fromEntries(Object.entries(caps).filter(([, v]) => v !== undefined)) };
			}
			row.lastSeenAtMs = at;
			let client = acct.clients.get(clientId);
			if (client && (client.deviceId !== row.id || (client.sessionHash !== sessionKey(session) &&
				(client.supportsStation || body.capabilities?.supportsStation !== undefined)))) {
				fail(409, 'conflict', 'This tab is already registered elsewhere.');
			}
			if (!client) {
				for (const [cid, c] of acct.clients) {
					if (c.streams === 0 && at - c.lastBeatMs > ONLINE_PLAYING_MS) acct.clients.delete(cid);
				}
				const count = [...acct.clients.values()].filter((c) => c.deviceId === row.id).length;
				if (count >= MAX_CLIENTS) fail(409, 'conflict', 'Too many tabs for this device.');
				client = { id: clientId, deviceId: row.id, mode: 'controller', supportsVolume: undefined, readyForAudio: true, lastBeatMs: at, audiblePlaying: false, claimedEpoch: 0, streams: 0, sessionHash: sessionKey(session) };
				acct.clients.set(clientId, client);
			}
			client.mode = mode;
			client.sessionHash = sessionKey(session);
			client.lastBeatMs = at;
			if (typeof body.capabilities?.supportsVolume === 'boolean') client.supportsVolume = body.capabilities.supportsVolume;
			if (typeof body.capabilities?.readyForAudio === 'boolean') client.readyForAudio = body.capabilities.readyForAudio;
			if (typeof body.capabilities?.supportsStation === 'boolean') client.supportsStation = body.capabilities.supportsStation;
			reconcileStation(acct, at);
			refreshPresence(acct, at);
			writeJson(res, 200, {
				deviceId: row.id, clientId, name: row.name,
				kind: row.kind, epoch: acct.playback.epoch, revision: acct.playback.revision,
				serverTime: iso(at)
			});
			return;
		}

		if (route === '/devices/me/heartbeat') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (!body.clientId) fail(400, 'invalid_request', 'Check the request.', { field: 'clientId' });
			if (body.name !== undefined || body.kind !== undefined) parseLabel(body);
			if (body.mode && body.mode !== 'controller' && body.mode !== 'party') {
				fail(400, 'invalid_request', 'Check the request.', { field: 'mode' });
			}
			sweep(acct, at);
			const client = callerClient(acct, body.clientId, session);
			if (!client) fail(404, 'not_found', 'Not found.');
			client.lastBeatMs = at;
			touchSession(client, session);
			if (body.mode) client.mode = body.mode;
			if (typeof body.audiblePlaying === 'boolean') client.audiblePlaying = body.audiblePlaying;
			if (typeof body.capabilities?.supportsVolume === 'boolean') client.supportsVolume = body.capabilities.supportsVolume;
			if (typeof body.capabilities?.readyForAudio === 'boolean') client.readyForAudio = body.capabilities.readyForAudio;
			if (typeof body.capabilities?.supportsStation === 'boolean') client.supportsStation = body.capabilities.supportsStation;
			reconcileStation(acct, at);
			if (acct.transfer?.targetDeviceId === client.deviceId &&
				(!acct.transfer.targetClientId || acct.transfer.targetClientId === client.id)) extendProof(acct, at);
			if (body.name !== undefined || body.kind !== undefined || body.standalone !== undefined) {
				const { base, kind } = body.name !== undefined || body.kind !== undefined
					? parseLabel(body) : { base: null, kind: 'unknown' };
				const row = deviceById(acct, client.deviceId);
				if (row) {
					applyLabel(acct, row, body.name !== undefined ? base : null, kind, body.standalone);
					row.lastSeenAtMs = at;
				}
			}
			let fenced = false;
			if (client.id !== acct.playback.activeClientId) {
				if (client.claimedEpoch > 0 && client.claimedEpoch < acct.playback.epoch) fenced = true;
				if (Number.isInteger(body.epoch) && body.epoch > 0 && body.epoch < acct.playback.epoch) fenced = true;
			}
			refreshPresence(acct, at);
			writeJson(res, 200, {
				serverTime: iso(at), epoch: acct.playback.epoch,
				revision: acct.playback.revision, fenced
			});
			return;
		}

		if (route === '/devices/me/unregister') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			sweep(acct, at);
			const client = callerClient(acct, body.clientId, session);
			if (client) {
				for (const stream of [...acct.streams]) {
					if (stream.clientId === body.clientId) {
						stream.res.end();
						acct.streams.delete(stream);
						processStreams -= 1;
					}
				}
				acct.clients.delete(body.clientId);
				reconcileStation(acct, at);
				const row = deviceById(acct, client.deviceId);
				if (row) row.lastSeenAtMs = at;
				refreshPresence(acct, at);
			}
			writeEmpty(res, 204);
			return;
		}

		if (route === '/devices') {
			ensureMethod(req, ['GET']);
			sweep(acct, at);
			for (const [hash, row] of acct.devices) {
				if (at - row.lastSeenAtMs > RETENTION_MS) acct.devices.delete(hash);
			}
			let you = null;
			const cid = url.searchParams.get('clientId');
			const client = callerClient(acct, cid, session);
			if (client) you = { deviceId: client.deviceId, clientId: cid };
			writeJson(res, 200, snapshot(acct, you, at));
			return;
		}

		if (route === '/devices/me/events') {
			ensureMethod(req, ['GET']);
			const clientId = url.searchParams.get('clientId') ?? '';
			sweep(acct, at);
			let client = null;
			if (clientId) {
				client = callerClient(acct, clientId, session);
				if (!client) fail(404, 'not_found', 'Not found.', { field: 'clientId' });
			}
			// 12 connects/min per client (per session+client in the fixture).
			const bucketKey = `${session.hash ?? session.userId}:${clientId}`;
			const times = (acct.connectTimes.get(bucketKey) ?? []).filter((t) => at - t < 60 * 1000);
			if (times.length >= 12) {
				fail(429, 'rate_limited', 'Too many connections. Wait a moment.', { headers: { 'Retry-After': '60' } });
			}
			times.push(at);
			acct.connectTimes.set(bucketKey, times);
			if (processStreams >= MAX_STREAMS_PROCESS || acct.streams.size >= MAX_STREAMS_ACCOUNT) {
				fail(503, 'unavailable', 'Device streams are temporarily unavailable.', { headers: { 'Retry-After': '2' } });
			}
			res.writeHead(200, {
				'Content-Type': 'text/event-stream; charset=utf-8',
				'Cache-Control': 'private, no-store',
				'X-Accel-Buffering': 'no',
				'X-Content-Type-Options': 'nosniff'
			});
			const stream = {
				res, clientId: clientId || null,
				deviceId: client ? client.deviceId : (acct.playback.activeDeviceId || '')
			};
			acct.streams.add(stream);
			processStreams += 1;
			if (client) {
				client.streams += 1;
				client.lastBeatMs = at;
			}
			const you = client ? { deviceId: client.deviceId, clientId: client.id } : null;
			res.write(frame('snapshot', snapshot(acct, you, at)));
			const tr = acct.transfer;
			if (tr?.station && tr.targetClientId === clientId) {
				res.write(commandFrame(acct.pending.get(tr.commandId), stationPayload(tr)));
			}
			refreshPresence(acct, at);
			const timer = setInterval(() => {
				try {
					sweep(acct, now());
					res.write(': keepalive\n\n');
				} catch {
					clearInterval(timer);
				}
			}, 15000);
			req.on('close', () => {
				clearInterval(timer);
				if (acct.streams.delete(stream)) processStreams -= 1;
				if (client) client.streams = Math.max(0, client.streams - 1);
			});
			return;
		}

		if (route === '/devices/me/claim') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const mode = body.mode || 'adopt';
			if (mode !== 'adopt' && mode !== 'replace') {
				fail(400, 'invalid_request', 'Check the request.', { field: 'mode' });
			}
			if (!body.clientId) fail(400, 'invalid_request', 'Check the request.', { field: 'clientId' });
			if (body.repeat !== undefined && !['off', 'all', 'one'].includes(body.repeat)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'repeat' });
			}
			if (body.positionMs !== undefined && body.positionMs < 0) {
				fail(400, 'invalid_range', 'Check the request.', { field: 'positionMs' });
			}
			sweep(acct, at);
			const client = callerClient(acct, body.clientId, session);
			if (!client) fail(404, 'not_found', 'Not found.');
			client.lastBeatMs = at;
			touchSession(client, session);
			if (client.mode === 'party') fail(409, 'device_in_party', 'This device is playing in a room.');
			if (body.station != null) {
				if (body.station.kind !== 'station' || body.station.playing !== false || mode !== 'adopt' ||
					['queue', 'currentEntryId', 'positionMs', 'playing', 'context', 'shuffle', 'repeat', 'autoplayContinuation']
						.some((key) => body[key] != null)) {
					fail(400, 'invalid_request', 'Check the station selection.', { field: 'station' });
				}
				if (!client.supportsStation) fail(409, 'station_unavailable', 'Live Radio is unavailable on this device.');
				if (deviceParty(acct, client.deviceId, at)) fail(409, 'device_in_party', 'This device is playing in a room.');
				const pb = acct.playback;
				if (body.baseEpoch != null && body.baseEpoch !== pb.epoch) fail(409, 'stale_epoch', 'Playback moved to another device.');
				if (acct.transfer) settle(acct, acct.transfer.commandId, 'failed', 'source_changed', at);
				const oldDevice = pb.activeDeviceId;
				const oldClient = pb.activeClientId;
				pb.positionMs = projected(acct, at);
				pb.anchoredAtMs = at;
				pb.playing = false;
				pb.epoch += 1;
				pb.revision += 1;
				pb.hasPlayback = true;
				pb.activeDeviceId = client.deviceId;
				pb.activeClientId = client.id;
				client.claimedEpoch = pb.epoch;
				client.audiblePlaying = false;
				acct.station = { kind: 'station', playing: false };
				if (oldClient && oldClient !== client.id) {
					fence(acct, oldDevice, pb.epoch, 'taken_over', client.deviceId, at, oldClient);
				}
				broadcastRevision(acct);
				refreshPresence(acct, at);
				writeJson(res, 200, {
					epoch: pb.epoch, revision: pb.revision, serverTime: iso(at),
					activeDeviceId: pb.activeDeviceId, activeClientId: pb.activeClientId,
					playback: playbackDto(acct, at), station: acct.station
				});
				return;
			}
			let resolved = null;
			if (mode === 'replace' && body.queue !== undefined) {
				resolved = sanitizeQueue(acct, body.queue, state, true);
			}
			if (acct.transfer) {
				settle(acct, acct.transfer.commandId, 'failed', 'stale_epoch', at);
				acct.transfer = null;
			}
			const pb = acct.playback;
			const prevEntry = pb.currentEntryId;
			const prevPos = projected(acct, at);
			const oldDevice = pb.activeDeviceId;
			const oldClient = pb.activeClientId;
			let newQueue = pb.queue;
			if (resolved) newQueue = stampSeq(acct, resolved);
			let current = '';
			if (body.currentEntryId !== undefined && body.currentEntryId !== null) {
				current = body.currentEntryId;
				if (current && !newQueue.some((e) => e.entryId === current)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'currentEntryId' });
				}
			} else if (mode === 'replace' && resolved) {
				current = newQueue[0]?.entryId ?? '';
			} else {
				current = prevEntry && newQueue.some((e) => e.entryId === prevEntry) ? prevEntry : '';
			}
			pb.epoch += 1;
			pb.revision += 1;
			const wasStation = Boolean(acct.station);
			acct.station = null;
			pb.hasPlayback = true;
			pb.activeDeviceId = client.deviceId;
			pb.activeClientId = client.id;
			client.claimedEpoch = pb.epoch;
			pb.queue = newQueue;
			pb.currentEntryId = current;
			if (Number.isFinite(body.positionMs)) pb.positionMs = body.positionMs;
			else if (current && current === prevEntry) pb.positionMs = prevPos;
			else pb.positionMs = 0;
			const cur = currentEntry(acct);
			if (cur && cur.durationMs > 0 && pb.positionMs > cur.durationMs) pb.positionMs = cur.durationMs;
			if (typeof body.playing === 'boolean') pb.playing = body.playing;
			else if (mode === 'replace') pb.playing = false;
			pb.anchoredAtMs = at;
			pb.ended = false;
			if (typeof body.shuffle === 'boolean') pb.shuffle = body.shuffle;
			if (body.repeat) pb.repeat = body.repeat;
			if (typeof body.autoplayContinuation === 'boolean') pb.autoplayContinuation = body.autoplayContinuation;
			if (body.context !== undefined) {
				const ctx = sanitizeContext(body.context);
				if (ctx) pb.context = ctx;
			}
			if (current && pb.playing && (!pb.historySegmentId || (mode === 'replace' && current !== prevEntry))) {
				pb.historySegmentId = randomId('seg');
			}
			if (!current) pb.playing = false;
			if (oldClient && oldClient !== client.id) {
				fence(acct, oldDevice, pb.epoch, oldDevice === client.deviceId ? 'replaced_client' : 'taken_over',
					client.deviceId, at, wasStation ? oldClient : undefined);
			}
			broadcastRevision(acct);
			refreshPresence(acct, at);
			writeJson(res, 200, {
				epoch: pb.epoch, revision: pb.revision, serverTime: iso(at),
				activeDeviceId: pb.activeDeviceId, activeClientId: pb.activeClientId,
				playback: playbackDto(acct, at)
			});
			return;
		}

		if (route === '/devices/me/state') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (!body.clientId) fail(400, 'invalid_request', 'Check the request.', { field: 'clientId' });
			if (body.positionMs !== undefined && body.positionMs < 0) {
				fail(400, 'invalid_range', 'Check the request.', { field: 'positionMs' });
			}
			if (body.repeat !== undefined && !['off', 'all', 'one'].includes(body.repeat)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'repeat' });
			}
			sweep(acct, at);
			const client = callerClient(acct, body.clientId, session);
			if (!client) fail(404, 'not_found', 'Not found.');
			if (body.deviceId && body.deviceId !== client.deviceId) fail(404, 'not_found', 'Not found.');
			client.lastBeatMs = at;
			touchSession(client, session);
			if (body.station != null) {
				const pb = acct.playback;
				const { kind, playing } = body.station;
				if (!client.supportsStation || deviceParty(acct, client.deviceId, at)) {
					fail(409, 'station_unavailable', 'Live Radio is unavailable on this device.');
				}
				if (kind !== 'station' || typeof playing !== 'boolean' || body.audible !== playing) {
					fail(400, 'invalid_request', 'Report the station and its audible state.', { field: 'station' });
				}
				if (!acct.station || !Number.isInteger(body.epoch)) fail(409, 'stale_epoch', 'Playback moved to another device.');
				if (body.appliedCommandId) {
					const tr = acct.transfer;
					if (!tr?.station || tr.targetClientId !== client.id || tr.commandId !== body.appliedCommandId ||
						tr.pendingEpoch !== body.epoch || tr.play !== playing) {
						fail(409, 'stale_epoch', 'That station transfer is no longer pending.');
					}
					commitTransfer(acct, client.id, at);
				} else {
					if (pb.activeClientId !== client.id || pb.epoch !== body.epoch) fail(409, 'stale_epoch', 'Playback moved to another device.');
					if (acct.station.playing !== playing) {
						if (acct.transfer) settle(acct, acct.transfer.commandId, 'failed', 'source_changed', at);
						acct.station = { kind, playing };
						pb.revision += 1;
						broadcastRevision(acct);
					}
				}
				client.audiblePlaying = playing;
				writeJson(res, 200, {
					revision: pb.revision, epoch: pb.epoch, serverTime: iso(at), historySegmentId: pb.historySegmentId || null
				});
				return;
			}
			if (acct.station) fail(409, 'station_selected', 'Live Radio is selected.');
			if (typeof body.audible === 'boolean') {
				client.audiblePlaying = body.audible && acct.playback.playing;
			}
			let seeded = null;
			if (body.queue !== undefined && acct.playback.queue.length === 0) {
				seeded = sanitizeQueue(acct, body.queue, state, false);
			}
			const pb = acct.playback;
			// Transfer proof path.
			if (acct.transfer && client.deviceId === acct.transfer.targetDeviceId &&
				(body.appliedCommandId === acct.transfer.commandId ||
					body.epoch === acct.transfer.pendingEpoch)) {
				if (body.epoch !== undefined && body.epoch !== acct.transfer.pendingEpoch) {
					fail(409, 'stale_epoch', 'Playback moved to another device.');
				}
				if (body.blocked === true) {
					acct.transfer.blocked = true;
					const row = acct.log.get(acct.transfer.commandId) ?? {
						commandId: acct.transfer.commandId, kind: 'transfer',
						targetDeviceId: acct.transfer.targetDeviceId, baseEpoch: pb.epoch,
						baseRevision: pb.revision, pendingEpoch: acct.transfer.pendingEpoch,
						expiresAt: iso(acct.transfer.expiresAtMs)
					};
					Object.assign(row, {
						status: 'blocked', epoch: pb.epoch, revision: pb.revision,
						settledAt: null, reason: 'needs_gesture'
					});
					acct.log.set(acct.transfer.commandId, row);
					enqueue(acct, frame('command_result', {
						commandId: acct.transfer.commandId, kind: 'transfer',
						targetDeviceId: acct.transfer.targetDeviceId, status: 'blocked',
						revision: pb.revision, epoch: pb.epoch, reason: 'needs_gesture'
					}));
					writeJson(res, 200, {
						revision: pb.revision, epoch: pb.epoch, serverTime: iso(at),
						historySegmentId: pb.historySegmentId || null
					});
					return;
				}
				if (acct.transfer.play && body.audible !== true) {
					extendProof(acct, at);
					writeJson(res, 200, {
						revision: pb.revision, epoch: pb.epoch, serverTime: iso(at),
						historySegmentId: pb.historySegmentId || null
					});
					return;
				}
				const targetClient = client.id;
				commitTransfer(acct, targetClient, at);
				applyStateFields(acct, body, seeded, at, true);
				if (body.entryId !== undefined && body.entryId !== '' &&
					!acct.playback.queue.some((e) => e.entryId === body.entryId)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'entryId' });
				}
				writeJson(res, 200, {
					revision: pb.revision, epoch: pb.epoch, serverTime: iso(at),
					historySegmentId: pb.historySegmentId || null
				});
				return;
			}
			if (!pb.activeClientId || client.id !== pb.activeClientId) {
				fail(409, 'stale_epoch', 'Playback moved to another device.');
			}
			if (body.epoch !== pb.epoch) {
				fail(409, 'stale_epoch', 'Playback moved to another device.');
			}
			const prevPlaying = pb.playing;
			const changed = applyStateFields(acct, body, seeded, at, false);
			if (changed && body.entryId && !pb.queue.some((e) => e.entryId === body.entryId)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'entryId' });
			}
			const correction = body.correction === true && !changed &&
				(body.playing === undefined || body.playing === prevPlaying);
			if (correction) {
				enqueue(acct, frame('position', {
					positionMs: pb.positionMs, anchoredAt: iso(pb.anchoredAtMs),
					serverTime: iso(at), epoch: pb.epoch, revision: pb.revision
				}));
			} else {
				pb.revision += 1;
				broadcastRevision(acct);
			}
			if (body.appliedCommandId) {
				const cmd = acct.pending.get(body.appliedCommandId);
				if (cmd && cmd.targetDeviceId === client.deviceId) {
					const staleAck = cmd.appliedRevision > 0 &&
						Number.isInteger(body.revisionApplied) && body.revisionApplied < cmd.appliedRevision;
					if (!staleAck) {
						settle(acct, body.appliedCommandId,
							body.blocked === true ? 'blocked' : 'applied',
							body.blocked === true ? 'needs_gesture' : '', at);
					}
				}
			}
			if (Number.isInteger(body.revisionApplied)) {
				for (const [id, cmd] of [...acct.pending.entries()]) {
					if (cmd.targetDeviceId === client.deviceId && cmd.appliedRevision > 0 &&
						body.revisionApplied >= cmd.appliedRevision) {
						settle(acct, id, 'applied', '', at);
					}
				}
			}
			writeJson(res, 200, {
				revision: pb.revision, epoch: pb.epoch, serverTime: iso(at),
				historySegmentId: pb.historySegmentId || null
			});
			return;
		}

		if (route === '/devices/me/command-result') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			if (!['applied', 'blocked', 'failed', 'rejected', 'unsupported'].includes(body.status)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'status' });
			}
			if (body.volume0to100 !== undefined &&
				(!Number.isInteger(body.volume0to100) || body.volume0to100 < 0 || body.volume0to100 > 100)) {
				fail(400, 'invalid_range', 'Check the request.', { field: 'volume0to100' });
			}
			sweep(acct, at);
			const client = callerClient(acct, body.clientId, session);
			if (!client) fail(404, 'not_found', 'Not found.');
			client.lastBeatMs = at;
			touchSession(client, session);
			const cmd = acct.pending.get(body.commandId);
			if (!cmd) {
				const dto = pollDto(acct, body.commandId);
				if (!dto) fail(404, 'not_found', 'Not found.');
				writeJson(res, 200, dto);
				return;
			}
			if (cmd.targetDeviceId !== client.deviceId || (cmd.targetClientId && cmd.targetClientId !== client.id)) {
				fail(403, 'forbidden', 'That command is not for this device.');
			}
			const pb = acct.playback;
			if (cmd.kind === 'transfer') {
				const tr = acct.transfer;
				if (!tr) fail(404, 'not_found', 'Not found.');
				if (tr.station && body.epoch !== tr.pendingEpoch) fail(409, 'stale_epoch', 'Playback moved to another device.');
				if (tr.station && (body.status === 'applied' || (body.status === 'blocked' && !tr.play))) {
					fail(400, 'invalid_request', 'Report station proof as device state.', { field: 'status' });
				}
				if (body.epoch !== undefined && body.epoch !== tr.pendingEpoch) {
					fail(409, 'stale_epoch', 'Playback moved to another device.');
				}
				if (body.status === 'blocked') {
					tr.blocked = true;
					enqueue(acct, frame('command_result', {
						commandId: body.commandId, kind: 'transfer', targetDeviceId: tr.targetDeviceId,
						status: 'blocked', revision: pb.revision, epoch: pb.epoch, reason: 'needs_gesture'
					}));
					writeJson(res, 200, {
						commandId: body.commandId, kind: 'transfer', targetDeviceId: tr.targetDeviceId,
						status: 'blocked', epoch: pb.epoch, revision: pb.revision,
						baseEpoch: cmd.baseEpoch, baseRevision: cmd.baseRevision,
						pendingEpoch: tr.pendingEpoch, expiresAt: iso(cmd.expiresAtMs),
						settledAt: null, reason: 'needs_gesture'
					});
					return;
				}
				if (body.status === 'applied') {
					if (tr.play && body.audible !== true) {
						fail(400, 'invalid_request', 'Audible proof is required.', { field: 'audible' });
					}
					commitTransfer(acct, client.id, at);
					writeJson(res, 200, {
						commandId: body.commandId, kind: 'transfer', targetDeviceId: cmd.targetDeviceId,
						status: 'applied', epoch: pb.epoch, revision: pb.revision,
						baseEpoch: cmd.baseEpoch, baseRevision: cmd.baseRevision,
						pendingEpoch: null, expiresAt: iso(cmd.expiresAtMs), settledAt: iso(at), reason: null
					});
					return;
				}
				settle(acct, body.commandId, body.status, body.reason ?? '', at);
				writeJson(res, 200, pollDto(acct, body.commandId));
				return;
			}
			if (body.epoch !== undefined && body.epoch !== pb.epoch) {
				fail(409, 'stale_epoch', 'Playback moved to another device.');
			}
			if (body.volume0to100 !== undefined) {
				acct.volumes.set(client.deviceId, { value: body.volume0to100, updatedAtMs: at });
			}
			settle(acct, body.commandId, body.status, body.reason ?? '', at);
			writeJson(res, 200, pollDto(acct, body.commandId));
			return;
		}

		if (route === '/devices/commands' || route === '/devices/transfer') {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			const body = await readJson(req);
			const isTransfer = route === '/devices/transfer';
			if (typeof body.commandId !== 'string' || !ID_RE.test(body.commandId)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'commandId' });
			}
			if (!Number.isInteger(body.baseEpoch)) {
				fail(400, 'invalid_request', 'Check the request.', { field: 'baseEpoch' });
			}
			const baseRevision = Number.isInteger(body.baseRevision) ? body.baseRevision : 0;
			let kind = body.kind;
			let payload = body.payload && typeof body.payload === 'object' && !Array.isArray(body.payload) ? body.payload : {};
			if (isTransfer) {
				kind = 'transfer';
				if (!body.targetDeviceId) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'targetDeviceId' });
				}
			} else {
				if (!KINDS_SET.has(kind)) fail(400, 'invalid_request', 'Unknown command.', { field: 'kind' });
				if (QUEUE_EDITS.has(kind) && !Number.isInteger(body.baseRevision)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'baseRevision' });
				}
				// Payload validation.
				if (kind === 'seek' && (!Number.isFinite(payload.positionMs) || payload.positionMs < 0)) {
					fail(400, 'invalid_range', 'Check the request.', { field: 'positionMs' });
				}
				if ((kind === 'play_entry' || kind === 'queue_remove') && !payload.entryId) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'entryId' });
				}
				if (kind === 'queue_add') {
					if (!payload.trackId || !ID_RE.test(payload.trackId)) {
						fail(400, 'invalid_id', 'Check the request.', { field: 'trackId' });
					}
					if (payload.at !== undefined && payload.at !== 'end' && payload.at !== 'next') {
						fail(400, 'invalid_request', 'Check the request.', { field: 'at' });
					}
					const track = model.tracks.get(payload.trackId);
					if (!track || !trackVisible(track, state)) fail(404, 'not_found', 'Not found.', { field: 'trackId' });
				}
				if (kind === 'queue_move' && (!payload.entryId || !Number.isInteger(payload.index) || payload.index < 0)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'index' });
				}
				if (kind === 'set_volume' && (!Number.isInteger(payload.value) || payload.value < 0 || payload.value > 100)) {
					fail(400, 'invalid_range', 'Check the request.', { field: 'value' });
				}
				if ((kind === 'set_shuffle' || kind === 'set_autoplay') && typeof payload.value !== 'boolean') {
					fail(400, 'invalid_request', 'Check the request.', { field: 'value' });
				}
				if (kind === 'set_repeat' && !['off', 'all', 'one'].includes(payload.value)) {
					fail(400, 'invalid_request', 'Check the request.', { field: 'value' });
				}
			}
			sweep(acct, at);
			const existing = pollDto(acct, body.commandId);
			if (existing) {
				writeJson(res, 200, {
					commandId: body.commandId,
					...(isTransfer ? { transferId: body.commandId } : {}),
					status: existing.status, epoch: existing.epoch,
					pendingEpoch: existing.pendingEpoch ?? undefined,
					revision: existing.revision, expiresAt: existing.expiresAt, replayed: true
				});
				return;
			}
			if (rateLimitedCommand(acct, at)) {
				fail(429, 'rate_limited', 'Too many commands. Wait a moment.', { headers: { 'Retry-After': '5' } });
			}
			const pb = acct.playback;
			const issuer = typeof body.issuedByDeviceId === 'string' && body.issuedByDeviceId
				? body.issuedByDeviceId : '';
			const reject = (status, code, message, reason, field) => {
				recordRejected(acct, body.commandId, kind, body.targetDeviceId ?? pb.activeDeviceId,
					reason, body.baseEpoch, baseRevision, at);
				fail(status, code, message, field ? { field } : {});
			};

			if (isTransfer) {
				const targetId = body.targetDeviceId;
				const row = deviceById(acct, targetId);
				if (!row) reject(404, 'not_found', 'Not found.', 'unknown_device');
				if (!deviceOnline(acct, targetId, at)) reject(409, 'device_away', 'That device is away.', 'device_away');
				if (deviceParty(acct, targetId, at)) reject(409, 'device_in_party', 'That device is playing in a room.', 'device_in_party');
				if (body.baseEpoch !== pb.epoch) reject(409, 'stale_epoch', 'Playback moved to another device.', 'stale_epoch');
				if (acct.transfer) reject(409, 'conflict', 'A transfer is already in progress.', 'transfer_pending');
				if (targetId === pb.activeDeviceId) reject(409, 'conflict', 'Playback is already there.', 'already_active');
				if (!acct.station && (!pb.currentEntryId || !currentEntry(acct))) reject(409, 'conflict', 'Nothing is playing.', 'no_current_entry');
				const target = acct.station ? stationTarget(acct, targetId, at) : null;
				if (acct.station && !target) {
					reject(409, 'station_unavailable', 'Live Radio is unavailable on that device.', 'station_unavailable');
				}
				const play = acct.station?.playing ?? (typeof body.play === 'boolean' ? body.play : pb.playing);
				const pendingEpoch = pb.epoch + 1;
				const tr = {
					commandId: body.commandId, targetDeviceId: targetId,
					targetClientId: target?.id, station: acct.station,
					oldDeviceId: pb.activeDeviceId, oldClientId: pb.activeClientId,
					pendingEpoch, play, positionMs: projected(acct, at),
					expiresAtMs: at + TRANSFER_WINDOW_MS, proofDeadlineMs: at + PROOF_MS, blocked: false
				};
				acct.transfer = tr;
				const cmd = {
					commandId: body.commandId, kind, targetDeviceId: targetId, issuedBy: issuer, targetClientId: tr.targetClientId,
					baseEpoch: body.baseEpoch, baseRevision, epoch: pendingEpoch,
					expiresAtMs: tr.expiresAtMs, ackDeadlineMs: tr.proofDeadlineMs, appliedRevision: 0
				};
				recordPending(acct, cmd);
				const pbDto = playbackDto(acct, at);
				// The transfer payload: the projected position as of now, anchored now.
				pbDto.positionMs = tr.positionMs;
				pbDto.anchoredAt = iso(at);
				pbDto.playing = play;
				dispatch(acct, cmd, tr.station ? stationPayload(tr) : {
					entryId: pb.currentEntryId, positionMs: tr.positionMs,
					anchoredAt: iso(at), playing: play, pendingEpoch,
					proofDeadline: iso(tr.proofDeadlineMs), expiresAt: iso(tr.expiresAtMs),
					playback: pbDto
				});
				writeJson(res, 202, {
					commandId: body.commandId, transferId: body.commandId, status: 'pending',
					epoch: pb.epoch, pendingEpoch, revision: pb.revision,
					expiresAt: iso(tr.expiresAtMs), replayed: false
				});
				return;
			}

			let targetId = body.targetDeviceId || pb.activeDeviceId;
			const row = deviceById(acct, targetId);
			if (!targetId || !row) reject(404, 'not_found', 'Not found.', 'unknown_device');
			if (!deviceOnline(acct, targetId, at)) reject(409, 'device_away', 'That device is away.', 'device_away');
			if (deviceParty(acct, targetId, at)) reject(409, 'device_in_party', 'That device is playing in a room.', 'device_in_party');
			if (body.baseEpoch !== pb.epoch) reject(409, 'stale_epoch', 'Playback moved to another device.', 'stale_epoch');
			if (!pb.activeDeviceId || targetId !== pb.activeDeviceId) {
				reject(409, 'device_not_active', 'Playback is not on that device.', 'device_not_active');
			}
			if (acct.station && kind !== 'set_volume') reject(409, 'station_selected', 'Live Radio is selected.', 'station_selected');
			if (QUEUE_EDITS.has(kind) && baseRevision !== pb.revision) {
				reject(409, 'conflict', 'The queue has changed.', 'conflict');
			}
			if (kind === 'play_entry' && !pb.queue.some((e) => e.entryId === payload.entryId)) {
				reject(404, 'not_found', 'Not found.', 'unknown_entry');
			}
			if (kind === 'set_volume') {
				let supports;
				for (const c of acct.clients.values()) {
					if (c.deviceId === targetId && c.supportsVolume !== undefined) supports = c.supportsVolume;
				}
				if (supports === false) {
					acct.log.set(body.commandId, {
						commandId: body.commandId, kind, targetDeviceId: targetId, status: 'unsupported',
						epoch: pb.epoch, revision: pb.revision, baseEpoch: body.baseEpoch,
						baseRevision, pendingEpoch: null, expiresAt: iso(at), settledAt: iso(at),
						reason: 'unsupported_on_device'
					});
					fail(422, 'unsupported_on_device', "Volume can't be changed on that device.", { field: 'value' });
				}
			}

			const expiresAtMs = at + ACK_MS;
			const cmd = {
				commandId: body.commandId, kind, targetDeviceId: targetId, issuedBy: issuer,
				targetClientId: acct.station ? pb.activeClientId : undefined,
				baseEpoch: body.baseEpoch, baseRevision, epoch: pb.epoch,
				expiresAtMs, ackDeadlineMs: expiresAtMs, appliedRevision: 0
			};
			if (kind === 'seek' || kind === 'set_volume') {
				for (const [id, other] of [...acct.pending.entries()]) {
					if (other.kind === kind && other.targetDeviceId === targetId) {
						settle(acct, id, 'superseded', 'superseded', at);
					}
				}
			}
			let outPayload = { ...payload };
			if (kind === 'seek') {
				const cur = currentEntry(acct);
				if (cur && cur.durationMs > 0 && payload.positionMs > cur.durationMs) {
					outPayload = { positionMs: cur.durationMs };
				}
			}
			if (SERVER_APPLIED.has(kind)) {
				const applied = applyServerCommand(acct, kind, payload, state, at);
				if (!applied.ok) {
					reject(applied.status, applied.code, applied.message, applied.reason);
				}
				pb.revision += 1;
				cmd.appliedRevision = pb.revision;
				recordPending(acct, cmd);
				outPayload = { ...outPayload, revision: pb.revision };
				dispatch(acct, cmd, outPayload);
				broadcastRevision(acct);
			} else {
				recordPending(acct, cmd);
				dispatch(acct, cmd, outPayload);
			}
			writeJson(res, 202, {
				commandId: body.commandId, status: 'pending', epoch: pb.epoch,
				revision: pb.revision, expiresAt: iso(expiresAtMs), replayed: false
			});
			return;
		}

		const pollMatch = route.match(/^\/devices\/commands\/([^/]+)$/);
		if (pollMatch) {
			ensureMethod(req, ['GET']);
			sweep(acct, at);
			const dto = pollDto(acct, pollMatch[1]);
			if (!dto) fail(404, 'not_found', 'Not found.');
			writeJson(res, 200, dto);
			return;
		}

		const cancelMatch = route.match(/^\/devices\/commands\/([^/]+)\/cancel$/);
		if (cancelMatch) {
			ensureMethod(req, ['POST']);
			requireCsrf(req, session);
			await readJson(req).catch(() => ({}));
			sweep(acct, at);
			const commandId = cancelMatch[1];
			if (!acct.transfer || acct.transfer.commandId !== commandId) {
				if (pollDto(acct, commandId)) fail(409, 'conflict', "That command can't be cancelled.");
				fail(404, 'not_found', 'Not found.');
			}
			const tr = acct.transfer;
			const cmd = acct.pending.get(commandId);
			settle(acct, commandId, 'cancelled', 'cancelled', at);
			acct.transfer = null;
			if (!tr.station) abortTransfer(acct, tr, 'cancelled', at);
			writeJson(res, 200, pollDto(acct, commandId) ?? {
				commandId, kind: 'transfer', targetDeviceId: tr.targetDeviceId, status: 'cancelled',
				epoch: acct.playback.epoch, revision: acct.playback.revision,
				baseEpoch: cmd?.baseEpoch ?? 0, baseRevision: cmd?.baseRevision ?? 0,
				pendingEpoch: null, expiresAt: iso(at), settledAt: iso(at), reason: 'cancelled'
			});
			return;
		}

		const deviceMatch = route.match(/^\/devices\/([^/]+)$/);
		if (deviceMatch) {
			const deviceId = deviceMatch[1];
			if (req.method === 'DELETE') {
				requireCsrf(req, session);
				sweep(acct, at);
				const row = deviceById(acct, deviceId);
				if (!row) fail(404, 'not_found', 'Not found.');
				// A device can never forget itself (mirrors the backend): the
				// caller's session holding a client on the target row refuses.
				const mine = [...acct.clients.values()].some(
					(c) => c.deviceId === deviceId && c.sessionHash === sessionKey(session)
				);
				if (mine) fail(403, 'forbidden', "This device can't be forgotten here.");
				const wasActive = acct.playback.activeDeviceId === deviceId;
				const pos = projected(acct, at);
				if (acct.transfer?.targetDeviceId === deviceId) {
					settle(acct, acct.transfer.commandId, 'failed', 'device_forgotten', at);
					acct.transfer = null;
				}
				acct.devices.delete(row.browserKeyHash);
				for (const [cid, c] of acct.clients) {
					if (c.deviceId === deviceId) acct.clients.delete(cid);
				}
				for (const stream of [...acct.streams]) {
					if (stream.deviceId === deviceId) {
						stream.res.end();
						acct.streams.delete(stream);
						processStreams -= 1;
					}
				}
				acct.volumes.delete(deviceId);
				if (wasActive && acct.station) reconcileStation(acct, at);
				else if (wasActive) {
					acct.playback.epoch += 1;
					acct.playback.revision += 1;
					acct.playback.activeDeviceId = '';
					acct.playback.activeClientId = '';
					acct.playback.playing = false;
					acct.playback.positionMs = pos;
					acct.playback.anchoredAtMs = at;
					acct.playback.ended = false;
					broadcastRevision(acct);
				}
				refreshPresence(acct, at);
				writeEmpty(res, 204);
				return;
			}
			fail(405, 'method_not_allowed', 'Method not allowed.', { headers: { Allow: 'DELETE' } });
		}

		fail(404, 'not_found', 'Not found.');
	}

	function applyServerCommand(acct, kind, payload, state, at) {
		const pb = acct.playback;
		const bad = (status, code, message, reason) => ({ ok: false, status, code, message, reason });
		switch (kind) {
			case 'set_shuffle': {
				if (payload.value !== pb.shuffle) {
					pb.shuffle = payload.value;
					const idx = pb.queue.findIndex((e) => e.entryId === pb.currentEntryId);
					const prefix = idx >= 0 ? idx + 1 : 0;
					const upcoming = pb.queue.slice(prefix);
					if (payload.value) {
						for (let i = upcoming.length - 1; i > 0; i--) {
							const j = Math.floor(Math.random() * (i + 1));
							[upcoming[i], upcoming[j]] = [upcoming[j], upcoming[i]];
						}
					} else {
						upcoming.sort((a, b) => a.seq - b.seq || (a.entryId < b.entryId ? -1 : 1));
					}
					pb.queue = [...pb.queue.slice(0, prefix), ...upcoming];
				}
				break;
			}
			case 'set_repeat':
				pb.repeat = payload.value;
				break;
			case 'set_autoplay':
				pb.autoplayContinuation = payload.value;
				break;
			case 'queue_add': {
				if (pb.queue.length >= QUEUE_MAX) return bad(409, 'conflict', 'The queue is full.', 'queue_full');
				const sanitized = sanitizeQueue(acct, [{ trackId: payload.trackId }], state, true);
				const entry = stampSeq(acct, sanitized)[0];
				let insertAt = pb.queue.length;
				if (payload.at === 'next') {
					const idx = pb.queue.findIndex((e) => e.entryId === pb.currentEntryId);
					insertAt = idx >= 0 ? idx + 1 : 0;
				}
				pb.queue.splice(insertAt, 0, entry);
				break;
			}
			case 'queue_remove': {
				const idx = pb.queue.findIndex((e) => e.entryId === payload.entryId);
				if (idx < 0) return bad(404, 'not_found', 'Not found.', 'unknown_entry');
				const wasCurrent = pb.queue[idx].entryId === pb.currentEntryId;
				pb.queue.splice(idx, 1);
				if (wasCurrent) {
					pb.currentEntryId = pb.queue[idx]?.entryId ?? '';
					pb.playing = pb.currentEntryId !== '' && pb.playing;
					pb.positionMs = 0;
					pb.anchoredAtMs = at;
					if (pb.currentEntryId && pb.playing) pb.historySegmentId = randomId('seg');
				}
				break;
			}
			case 'queue_move': {
				const idx = pb.queue.findIndex((e) => e.entryId === payload.entryId);
				if (idx < 0) return bad(404, 'not_found', 'Not found.', 'unknown_entry');
				if (payload.index >= pb.queue.length) return bad(400, 'invalid_range', 'Check the request.', 'invalid_index');
				const [entry] = pb.queue.splice(idx, 1);
				pb.queue.splice(payload.index, 0, entry);
				break;
			}
			case 'queue_clear_upcoming': {
				const idx = pb.queue.findIndex((e) => e.entryId === pb.currentEntryId);
				pb.queue = idx >= 0 ? pb.queue.slice(0, idx + 1) : [];
				break;
			}
		}
		return { ok: true };
	}

	/**
	 * Fixture-only deterministic reset (see docs/FIXTURES.md): a fresh
	 * password login starts that account from no playback when no device
	 * stream is currently open, so browser specs that reuse one fixture
	 * account do not inherit the previous spec's server-held queue, active
	 * device, or flags. A second context signing in while the first is
	 * still connected (real multi-device tests) never resets. Epoch and
	 * revision stay monotonic; clients and device rows are kept.
	 */
	function resetPlaybackForLogin(userId) {
		const acct = accounts.get(userId);
		if (!acct || acct.streams.size > 0) return false;
		const pb = acct.playback;
		const { epoch, revision } = pb;
		acct.playback = {
			epoch,
			revision,
			activeDeviceId: '',
			activeClientId: '',
			historySegmentId: '',
			queue: [],
			currentEntryId: '',
			playing: false,
			positionMs: 0,
			anchoredAtMs: 0,
			shuffle: false,
			repeat: 'off',
			autoplayContinuation: true,
			context: null,
			ended: false,
			hasPlayback: false
		};
		acct.transfer = null;
		acct.station = null;
		acct.pending.clear();
		acct.volumes.clear();
		return true;
	}

	/**
	 * Account events: a like, playlist, profile, appearance or library change on
	 * one device is announced to every open device stream of that account as
	 * `event: account` (same payloads as the Go service).
	 */
	function publishAccount(userId, kind, fields = {}) {
		const acct = accounts.get(userId);
		if (!acct || acct.streams.size === 0) return;
		enqueue(acct, frame('account', { kind, ...fields }));
	}

	return { handle, accounts, resetPlaybackForLogin, publishAccount };
}
