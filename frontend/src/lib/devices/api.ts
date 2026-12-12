import { ApiError, request } from '#lib/api/client.ts';
import type { PlayContext, RepeatMode } from '#lib/state/queue-order.ts';

/**
 * Devices ("Play on") wire contract — the ONE module that talks to
 * `/api/v1/devices*`. It follows the Devices section of docs/API.md as
 * designed (design §3.7/§3.8); every other file imports types and helpers
 * from here, so a contract change lands in this file alone. Normalisers
 * below tolerate the documented field names plus the obvious aliases
 * (snake_case, `deviceId`/`id`) so a backend naming drift is absorbed here
 * rather than in the UI.
 */

export type DeviceKind = 'phone' | 'tablet' | 'computer' | 'unknown';
export type DeviceMode = 'player' | 'controller' | 'party' | 'station' | 'idle';

export interface StationListenIntent {
	kind: 'station';
	playing: boolean;
}

export interface DeviceCapabilities {
	supportsVolume: boolean;
	supportsStation?: boolean;
	readyForAudio: boolean;
	/** Last volume the device reported for itself, 0–100. Never account state. */
	volumePercent: number | null;
}

export interface DeviceRow {
	id: string;
	name: string;
	kind: DeviceKind;
	thisDevice: boolean;
	online: boolean;
	lastSeenAt: string;
	isActivePlayer: boolean;
	activeClientId: string | null;
	mode: DeviceMode;
	capabilities: DeviceCapabilities;
	/** True when the device reported it needs a tap before audio can start. */
	blocked: boolean;
	standalone: boolean;
}

export interface DeviceQueueEntry {
	entryId: string;
	trackId: string;
	title: string;
	subtitle: string;
	durationMs: number | null;
	source: string;
}

export interface DevicePlayback {
	entryId: string | null;
	trackId: string | null;
	playing: boolean;
	positionMs: number;
	anchoredAt: string;
	serverTime: string;
	shuffle: boolean;
	repeat: RepeatMode;
	autoplayContinuation: boolean;
	queue: DeviceQueueEntry[];
	/** Index into `queue` of the current entry, or -1. */
	currentIndex: number;
	context: PlayContext | null;
	ended: boolean;
	blocked: boolean;
	audible: boolean;
	historySegmentId: string | null;
}

export interface PendingTransfer {
	commandId: string;
	targetDeviceId: string;
	pendingEpoch: number;
	expiresAt: string;
	blocked: boolean;
}

export interface DevicesSnapshot {
	revision: number;
	epoch: number;
	serverTime: string;
	devices: DeviceRow[];
	/** False for partial claim/state responses that carry no device list. */
	devicesProvided: boolean;
	playback: DevicePlayback | null;
	station?: StationListenIntent | null;
	/** Device id of the active player, '' when idle. */
	activeDeviceId: string;
	activeClientId: string;
	youDeviceId: string | null;
	youClientId: string | null;
	pendingTransfer: PendingTransfer | null;
}

export interface RegisterResult {
	device: DeviceRow;
	clientId: string;
	epoch: number;
	revision: number;
	snapshot: DevicesSnapshot | null;
}

export interface HeartbeatResult {
	epoch: number;
	revision: number;
	serverTime: string;
	fenced: boolean;
}

export type DeviceCommandKind =
	| 'play'
	| 'pause'
	| 'next'
	| 'previous'
	| 'seek'
	| 'play_entry'
	| 'set_shuffle'
	| 'set_repeat'
	| 'set_autoplay'
	| 'set_volume'
	| 'queue_add'
	| 'queue_remove'
	| 'queue_move'
	| 'queue_clear_upcoming'
	| 'transfer'
	| 'transfer_abort'
	| 'fence';

export interface DeviceCommand {
	commandId: string;
	kind: DeviceCommandKind;
	targetDeviceId: string;
	issuedByDeviceId: string;
	/** Epoch the command belongs to (pending epoch for transfer, new epoch for fence). */
	epoch: number;
	baseEpoch: number;
	baseRevision: number;
	expiresAt: string;
	payload: Record<string, unknown>;
}

export type DeviceCommandStatus =
	| 'pending'
	| 'applied'
	| 'rejected'
	| 'blocked'
	| 'failed'
	| 'expired'
	| 'superseded'
	| 'cancelled';

export interface CommandDispatch {
	commandId: string;
	status: DeviceCommandStatus;
	transferId?: string;
}

export interface CommandOutcome {
	commandId: string;
	status: DeviceCommandStatus;
	revision: number | null;
	reason: string | null;
}

export interface StateReport {
	clientId?: string;
	deviceId?: string;
	epoch: number;
	appliedCommandId?: string | null;
	revisionApplied?: number;
	origin: 'local' | 'remote' | 'auto';
	/** A drift correction: re-anchor the position only; no revision bump. */
	correction?: boolean;
	audible?: boolean;
	blocked?: boolean;
	entryId: string | null;
	playing: boolean;
	positionMs: number;
	shuffle: boolean;
	repeat: RepeatMode;
	autoplayContinuation: boolean;
	ended: boolean;
	queue: DeviceQueueEntry[];
	currentIndex: number;
	context: PlayContext | null;
}

export interface ClaimBody {
	clientId?: string;
	/** 'adopt' = play the server queue here; 'replace' = this device's queue wins. */
	mode: 'adopt' | 'replace';
	queue?: DeviceQueueEntry[];
	currentEntryId?: string | null;
	positionMs?: number;
	playing?: boolean;
	shuffle?: boolean;
	repeat?: RepeatMode;
	autoplayContinuation?: boolean;
	context?: PlayContext | null;
	station?: StationListenIntent;
	baseEpoch?: number;
}

function rec(value: unknown): Record<string, unknown> {
	return value && typeof value === 'object' && !Array.isArray(value)
		? (value as Record<string, unknown>)
		: {};
}
function str(value: unknown, fallback = ''): string {
	return typeof value === 'string' ? value : fallback;
}
function num(value: unknown, fallback = 0): number {
	return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}
function bool(value: unknown): boolean {
	return value === true;
}
function pick(r: Record<string, unknown>, ...keys: string[]): unknown {
	for (const key of keys) if (key in r) return r[key];
	return undefined;
}

export function repeatModeOf(value: unknown): RepeatMode {
	return value === 'all' || value === 'one' ? value : 'off';
}

function kindOf(value: unknown): DeviceKind {
	if (value === 'phone' || value === 'tablet' || value === 'computer') return value;
	if (value === 'desktop') return 'computer';
	return 'unknown';
}
function modeOf(value: unknown): DeviceMode {
	return value === 'player' || value === 'controller' || value === 'party' || value === 'station' ? value : 'idle';
}

export function normalizeStationIntent(value: unknown): StationListenIntent | null {
	const station = rec(value);
	return station.kind === 'station' && typeof station.playing === 'boolean'
		? { kind: 'station', playing: station.playing }
		: null;
}

export function normalizeDevice(value: unknown): DeviceRow | null {
	const r = rec(value);
	const id = str(pick(r, 'id', 'deviceId'));
	if (!id) return null;
	const caps = rec(pick(r, 'capabilities', 'caps'));
	const volume =
		pick(r, 'volume0to100', 'volumePercent') ??
		pick(caps, 'volumePercent', 'volume_percent', 'volume');
	return {
		id,
		name: str(pick(r, 'name'), 'This device') || 'This device',
		kind: kindOf(pick(r, 'kind', 'type')),
		thisDevice: bool(pick(r, 'thisDevice', 'this_device', 'isThisDevice')),
		online: bool(pick(r, 'online', 'isOnline')),
		lastSeenAt: str(pick(r, 'lastSeenAt', 'last_seen_at', 'lastSeen')),
		isActivePlayer: bool(pick(r, 'isActivePlayer', 'is_active', 'activePlayer')),
		activeClientId: str(pick(r, 'activeClientId')) || null,
		mode: modeOf(pick(r, 'mode')),
		capabilities: {
			supportsVolume: bool(pick(caps, 'supportsVolume', 'supports_volume')),
			supportsStation: bool(caps.supportsStation),
			readyForAudio: pick(caps, 'readyForAudio', 'ready_for_audio') !== false,
			volumePercent:
				typeof volume === 'number' && Number.isFinite(volume) ? Math.round(volume) : null
		},
		blocked:
			bool(pick(r, 'blocked', 'needsTap', 'tapToPlay')) ||
			pick(caps, 'readyForAudio', 'ready_for_audio') === false,
		standalone: bool(pick(r, 'standalone', 'installed'))
	};
}

export function normalizeQueueEntry(value: unknown): DeviceQueueEntry | null {
	const r = rec(value);
	const entryId = str(pick(r, 'entryId', 'id'));
	const trackId = str(pick(r, 'trackId', 'track_id'));
	if (!entryId || !trackId) return null;
	const duration = pick(r, 'durationMs', 'duration_ms');
	return {
		entryId,
		trackId,
		title: str(pick(r, 'title'), 'Song'),
		subtitle: str(pick(r, 'subtitle'), ''),
		durationMs: typeof duration === 'number' && Number.isFinite(duration) ? duration : null,
		source: str(pick(r, 'source'), 'queue')
	};
}

function normalizeContext(value: unknown): PlayContext | null {
	const r = rec(value);
	if (typeof r.title !== 'string' || !r.title.trim()) return null;
	const kinds = [
		'album', 'playlist', 'search', 'shelf', 'songs', 'liked',
		'artist', 'genre', 'download', 'similar', 'queue'
	];
	return {
		kind: kinds.includes(r.kind as string) ? (r.kind as PlayContext['kind']) : 'queue',
		title: r.title,
		...(typeof r.id === 'string' && r.id ? { id: r.id } : {}),
		...(typeof r.href === 'string' && r.href.startsWith('/') ? { href: r.href } : {})
	};
}

export function normalizePlayback(value: unknown): DevicePlayback | null {
	if (!value || typeof value !== 'object') return null;
	const r = rec(value);
	const queueRaw = pick(r, 'queue');
	const queue = (Array.isArray(queueRaw) ? queueRaw : [])
		.map(normalizeQueueEntry)
		.filter((e): e is DeviceQueueEntry => e !== null);
	const entryId = str(pick(r, 'entryId'));
	const trackId = str(pick(r, 'trackId'));
	let currentIndex = num(pick(r, 'currentIndex', 'current_index'), -1);
	if (currentIndex < 0 && entryId) {
		currentIndex = queue.findIndex((e) => e.entryId === entryId);
	}
	const current = currentIndex >= 0 ? queue[currentIndex] : undefined;
	return {
		entryId: entryId || current?.entryId || null,
		trackId: trackId || current?.trackId || null,
		playing: bool(pick(r, 'playing', 'isPlaying')),
		positionMs: Math.max(0, Math.round(num(pick(r, 'positionMs', 'position_ms')))),
		anchoredAt: str(pick(r, 'anchoredAt', 'anchored_at')),
		serverTime: str(pick(r, 'serverTime', 'server_time')),
		shuffle: bool(pick(r, 'shuffle')),
		repeat: repeatModeOf(pick(r, 'repeat', 'repeatMode', 'repeat_mode')),
		autoplayContinuation: pick(r, 'autoplayContinuation', 'autoplay') !== false,
		queue,
		currentIndex,
		context: normalizeContext(pick(r, 'context')),
		ended: bool(pick(r, 'ended', 'trackEnded')),
		blocked: bool(pick(r, 'blocked', 'tapToPlay')),
		audible: bool(pick(r, 'audible')),
		historySegmentId: str(pick(r, 'historySegmentId')) || null
	};
}

export function normalizeSnapshot(value: unknown): DevicesSnapshot | null {
	const r = rec(value);
	const devicesRaw = pick(r, 'devices');
	const devicesProvided = Array.isArray(devicesRaw);
	const devices = (devicesProvided ? (devicesRaw as unknown[]) : [])
		.map(normalizeDevice)
		.filter((d): d is DeviceRow => d !== null);
	const playback = normalizePlayback(pick(r, 'playback'));
	// The snapshot's own clock stands in for a record that carries none, so a
	// controller can always project the position.
	const snapshotServerTime = str(pick(r, 'serverTime', 'server_time'));
	if (playback && !Number.isFinite(Date.parse(playback.serverTime)) && snapshotServerTime) {
		playback.serverTime = snapshotServerTime;
	}
	const you = rec(pick(r, 'you'));
	const pendingRaw = pick(r, 'pendingTransfer', 'pending_transfer');
	const pending = rec(pendingRaw);
	return {
		revision: num(pick(r, 'revision')),
		epoch: num(pick(r, 'epoch')),
		serverTime: str(pick(r, 'serverTime', 'server_time')),
		devices,
		devicesProvided,
		playback,
		station: normalizeStationIntent(r.station),
		activeDeviceId: str(pick(r, 'activeDeviceId', 'active_device_id')),
		activeClientId: str(pick(r, 'activeClientId', 'active_client_id')),
		youDeviceId: str(pick(you, 'deviceId', 'device_id')) || null,
		youClientId: str(pick(you, 'clientId', 'client_id')) || null,
		pendingTransfer:
			pendingRaw && typeof pendingRaw === 'object' && str(pick(pending, 'commandId'))
				? {
						commandId: str(pick(pending, 'commandId', 'command_id')),
						targetDeviceId: str(pick(pending, 'targetDeviceId', 'target_device_id')),
						pendingEpoch: num(pick(pending, 'pendingEpoch', 'pending_epoch')),
						expiresAt: str(pick(pending, 'expiresAt', 'expires_at')),
						blocked: bool(pick(pending, 'blocked'))
					}
				: null
	};
}

export function normalizeCommand(value: unknown): DeviceCommand | null {
	const r = rec(value);
	const commandId = str(pick(r, 'commandId', 'command_id', 'id'));
	const kind = str(pick(r, 'kind'));
	if (!commandId || !kind) return null;
	return {
		commandId,
		kind: kind as DeviceCommandKind,
		targetDeviceId: str(pick(r, 'targetDeviceId', 'target_device_id', 'targetId')),
		issuedByDeviceId: str(pick(r, 'issuedByDeviceId', 'issued_by_device_id')),
		epoch: num(pick(r, 'epoch')),
		baseEpoch: num(pick(r, 'baseEpoch', 'base_epoch')),
		baseRevision: num(pick(r, 'baseRevision', 'base_revision')),
		expiresAt: str(pick(r, 'expiresAt', 'expires_at')),
		payload: rec(pick(r, 'payload', 'args'))
	};
}

export function normalizeOutcome(value: unknown): CommandOutcome | null {
	const r = rec(value);
	const commandId = str(pick(r, 'commandId', 'command_id', 'id'));
	if (!commandId) return null;
	const status = str(pick(r, 'status'), 'applied');
	const known: DeviceCommandStatus[] = [
		'pending', 'applied', 'rejected', 'blocked', 'failed', 'expired', 'superseded', 'cancelled'
	];
	return {
		commandId,
		status: (known.includes(status as DeviceCommandStatus)
			? status
			: 'failed') as DeviceCommandStatus,
		revision: typeof pick(r, 'revision') === 'number' ? num(pick(r, 'revision')) : null,
		reason: str(pick(r, 'reason')) || null
	};
}

export interface RegisterBody {
	/** The browser's music.deviceId; the server stores only its hash. */
	browserKey: string;
	clientId: string;
	/** Coarse client-derived label (see devices/identity.ts). Never a UA string. */
	name: string;
	kind: DeviceKind;
	standalone: boolean;
	capabilities: { supportsVolume: boolean; readyForAudio: boolean; supportsStation?: boolean };
	mode: DeviceMode;
}

export async function apiRegister(body: RegisterBody, csrf: string | null): Promise<RegisterResult> {
	const raw = await request<Record<string, unknown>>('/devices/register', {
		method: 'POST',
		csrf,
		body
	});
	const device = normalizeDevice(pick(raw, 'device'));
	const snapshot = normalizeSnapshot(raw);
	return {
		device: device ?? ({
			id: str(pick(raw, 'deviceId')),
			name: 'This device',
			kind: body.kind,
			thisDevice: true,
			online: true,
			lastSeenAt: '',
			isActivePlayer: false,
			activeClientId: null,
			mode: body.mode,
			capabilities: { ...body.capabilities, volumePercent: null },
			blocked: false,
			standalone: body.standalone
		} as DeviceRow),
		clientId: str(pick(raw, 'clientId', 'client_id'), body.clientId),
		epoch: num(pick(raw, 'epoch'), snapshot?.epoch ?? 0),
		revision: num(pick(raw, 'revision'), snapshot?.revision ?? 0),
		snapshot
	};
}

export async function apiHeartbeat(
	body: {
		clientId: string;
		name: string;
		kind: DeviceKind;
		standalone: boolean;
		epoch: number;
		revision: number;
		mode: DeviceMode;
		audiblePlaying: boolean;
		capabilities: RegisterBody['capabilities'];
	},
	csrf: string | null
): Promise<HeartbeatResult> {
	const raw = await request<Record<string, unknown>>('/devices/me/heartbeat', {
		method: 'POST',
		csrf,
		body
	});
	return {
		epoch: num(pick(raw, 'epoch')),
		revision: num(pick(raw, 'revision')),
		serverTime: str(pick(raw, 'serverTime', 'server_time')),
		fenced: bool(pick(raw, 'fenced'))
	};
}

export async function apiSnapshot(clientId?: string | null): Promise<DevicesSnapshot | null> {
	const raw = await request<unknown>(clientId ? `/devices?clientId=${encodeURIComponent(clientId)}` : '/devices');
	return normalizeSnapshot(raw);
}

export async function apiState(
	report: StateReport,
	csrf: string | null,
	opts: { keepalive?: boolean } = {}
): Promise<DevicesSnapshot | null> {
	const raw = await request<unknown>('/devices/me/state', {
		method: 'POST',
		csrf,
		body: report,
		keepalive: opts.keepalive ?? false
	});
	// The contract answers {revision, epoch, serverTime, historySegmentId} —
	// an acknowledgement, not a snapshot. Only apply a body that actually
	// carries a device list (older/mirror servers).
	const r = rec(raw);
	if (!Array.isArray(r.devices)) return null;
	return normalizeSnapshot(raw);
}

export async function apiCommandResult(
	body: {
		clientId: string;
		commandId: string;
		status: 'applied' | 'blocked' | 'failed' | 'rejected' | 'unsupported';
		epoch: number;
		revisionApplied?: number;
		audible?: boolean;
		volume0to100?: number | null;
		reason?: string;
	},
	csrf: string | null
): Promise<void> {
	await request<unknown>('/devices/me/command-result', { method: 'POST', csrf, body });
}

export async function apiStationState(
	body: {
		clientId: string;
		epoch: number;
		station: StationListenIntent;
		audible: boolean;
		appliedCommandId?: string;
	},
	csrf: string | null,
	signal?: AbortSignal
): Promise<number> {
	const raw = await request<Record<string, unknown>>('/devices/me/state', {
		method: 'POST', csrf, body, signal
	});
	return num(raw.epoch);
}

export async function apiCancelTransfer(commandId: string, csrf: string | null): Promise<void> {
	await request<unknown>(`/devices/commands/${encodeURIComponent(commandId)}/cancel`, {
		method: 'POST',
		csrf,
		body: {}
	});
}

export async function apiCommand(
	body: {
		commandId: string;
		kind: DeviceCommandKind;
		targetDeviceId: string;
		baseEpoch: number;
		baseRevision: number;
		payload: Record<string, unknown>;
	},
	csrf: string | null
): Promise<CommandDispatch> {
	const raw = await request<Record<string, unknown>>('/devices/commands', {
		method: 'POST',
		csrf,
		body
	});
	const outcome = normalizeOutcome(raw);
	return {
		commandId: outcome?.commandId ?? body.commandId,
		status: outcome?.status ?? 'pending',
		transferId: str(pick(raw, 'transferId', 'transfer_id')) || undefined
	};
}

export async function apiCommandStatus(commandId: string): Promise<CommandOutcome | null> {
	const raw = await request<unknown>(`/devices/commands/${encodeURIComponent(commandId)}`);
	return normalizeOutcome(raw);
}

export async function apiClaim(body: ClaimBody, csrf: string | null): Promise<DevicesSnapshot | null> {
	const raw = await request<unknown>('/devices/me/claim', {
		method: 'POST',
		csrf,
		body
	});
	return normalizeSnapshot(raw);
}

export async function apiTransfer(
	body: { commandId: string; targetDeviceId: string; baseEpoch: number; baseRevision: number; play: boolean },
	csrf: string | null
): Promise<CommandDispatch> {
	const raw = await request<Record<string, unknown>>('/devices/transfer', {
		method: 'POST',
		csrf,
		body
	});
	const outcome = normalizeOutcome(raw);
	return {
		commandId: str(pick(raw, 'commandId', 'command_id')) || outcome?.commandId || '',
		status: outcome?.status ?? 'pending',
		transferId: str(pick(raw, 'transferId', 'transfer_id')) || undefined
	};
}

export async function apiForget(deviceId: string, csrf: string | null): Promise<void> {
	await request<void>(`/devices/${encodeURIComponent(deviceId)}`, {
		method: 'DELETE',
		csrf
	});
}

export function apiEventsUrl(clientId: string): string {
	return `/api/v1/devices/me/events?clientId=${encodeURIComponent(clientId)}`;
}

export { ApiError };
