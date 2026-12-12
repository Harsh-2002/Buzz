/**
 * Pure Devices state logic: position projection, revision/epoch decisions,
 * command idempotency, presence labels. No DOM, no timers — unit-testable.
 * The one exception is handoffMark below, and even it only writes
 * performance entries (plus a recorder array a test installs itself).
 */
import type { DeviceKind, DevicePlayback, DeviceRow } from './api.ts';
import { timeAgoLabel } from '#lib/state/party.ts';

export type ApplyDecision = 'apply' | 'settle-only' | 'ignore' | 'fenced-newer-epoch';

/**
 * Monotonic revision rule (I3): equal or older revisions in the same epoch
 * never re-apply content; a newer epoch always applies and fences the old
 * holder; an older epoch is ignored entirely.
 */
export function applyDecision(
	lastEpoch: number,
	lastRevision: number,
	incomingEpoch: number,
	incomingRevision: number
): ApplyDecision {
	if (incomingEpoch < lastEpoch) return 'ignore';
	if (incomingEpoch > lastEpoch) return 'fenced-newer-epoch';
	if (incomingRevision <= lastRevision) return 'settle-only';
	return 'apply';
}

const MAX_SEEN_COMMANDS = 512;

/** Bounded commandId dedupe (I4): a command applies at most once. */
export class CommandDeduper {
	private seen = new Set<string>();
	private order: string[] = [];

	/** True the first time an id is seen, false on every redelivery. */
	tryApply(commandId: string): boolean {
		if (!commandId || this.seen.has(commandId)) return false;
		this.seen.add(commandId);
		this.order.push(commandId);
		while (this.order.length > MAX_SEEN_COMMANDS) {
			const oldest = this.order.shift();
			if (oldest) this.seen.delete(oldest);
		}
		return true;
	}

	has(commandId: string): boolean {
		return this.seen.has(commandId);
	}

	clear(): void {
		this.seen.clear();
		this.order = [];
	}
}

/**
 * Project the anchored position to a server "now". Mirrors Party's
 * roomPosition: the anchor advances from anchoredAt to serverTime on the
 * server clock, then by local elapsed time since the snapshot arrived.
 */
export function projectedPositionMs(
	playback: Pick<DevicePlayback, 'positionMs' | 'playing' | 'anchoredAt' | 'serverTime'>,
	serverNowMs: number,
	durationMs?: number | null
): number {
	const anchoredAt = Date.parse(playback.anchoredAt);
	const serverTime = Date.parse(playback.serverTime);
	const anchorAge =
		Number.isFinite(anchoredAt) && Number.isFinite(serverTime)
			? Math.max(0, serverTime - anchoredAt)
			: 0;
	// Without a usable serverTime there is no clock to advance from: show the
	// anchored position as is. A NaN here used to render as 0:00 with the
	// scrubber thumb in the middle while a track played.
	const localAdvance =
		playback.playing && Number.isFinite(serverTime) && Number.isFinite(serverNowMs)
			? Math.max(0, serverNowMs - serverTime)
			: 0;
	const position = Number.isFinite(playback.positionMs) ? playback.positionMs : 0;
	const projected = position + (playback.playing ? anchorAge + localAdvance : 0);
	const cap = durationMs && durationMs > 0 ? durationMs : Number.POSITIVE_INFINITY;
	const clamped = Math.round(Math.min(cap, Math.max(0, projected)));
	return Number.isFinite(clamped) ? clamped : 0;
}

/** Position a transfer target should load at, from the old device's anchor. */
export function transferPositionMs(
	playback: DevicePlayback,
	serverNowMs: number
): number {
	const current = playback.queue[playback.currentIndex];
	return projectedPositionMs(playback, serverNowMs, current?.durationMs ?? null);
}

export function lastSeenLabel(iso: string, nowMs = Date.now()): string {
	if (!iso) return 'Away';
	const label = timeAgoLabel(iso, nowMs);
	return label ? `Away · last seen ${label}` : 'Away';
}

export function deviceKindWord(kind: string): string {
	if (kind === 'phone') return 'Phone';
	if (kind === 'tablet') return 'Tablet';
	if (kind === 'computer') return 'Computer';
	return 'Device';
}

export interface DeviceSublineContext {
	playback: DevicePlayback | null;
	isControllerForActive: boolean;
	nowMs?: number;
	/**
	 * This device's own local audible state, supplied only when this device
	 * is the active player. The local player is the truth for its own audio:
	 * a lagging server record must never make this device's row say "Paused"
	 * while the player bar is playing (or vice versa).
	 */
	localState?: { playing: boolean; blocked: boolean } | null;
}

/** One quiet sub-line per picker row; the only explanation a row ever needs. */
export function deviceSubline(device: DeviceRow, ctx: DeviceSublineContext): string {
	if (device.mode === 'party') return 'In a party';
	if (!device.online) return lastSeenLabel(device.lastSeenAt, ctx.nowMs);
	if (device.isActivePlayer && device.thisDevice && ctx.localState) {
		if (ctx.localState.blocked) return 'Tap Play there';
		return ctx.localState.playing ? 'Playing' : 'Paused';
	}
	if (device.isActivePlayer) {
		const pb = ctx.playback;
		if (device.blocked || pb?.blocked) return 'Tap Play there';
		if (pb?.playing) {
			const cur = pb.queue[pb.currentIndex];
			const pos = projectedPositionMs(pb, ctx.nowMs ?? Date.now(), cur?.durationMs);
			if (cur?.durationMs) {
				return `Playing · ${formatClock(pos)} of ${formatClock(cur.durationMs)}`;
			}
			return 'Playing';
		}
		return 'Paused';
	}
	const parts: string[] = [];
	if (device.thisDevice) parts.push('This device');
	else parts.push(deviceKindWord(device.kind));
	if (device.blocked) parts.push('Tap Play there');
	return parts.join(' · ');
}

export function formatClock(ms: number): string {
	if (!Number.isFinite(ms) || ms < 0) return '0:00';
	const total = Math.floor(ms / 1000);
	const s = total % 60;
	const m = Math.floor(total / 60) % 60;
	const h = Math.floor(total / 3600);
	const ss = String(s).padStart(2, '0');
	return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${m}:${ss}`;
}

/**
 * The state tag for a device card. For THIS device while it is the active
 * player, the local player's real state wins over the server playback
 * record (which can lag a report by a beat); controllers and other devices
 * keep showing the server truth. '' means no tag.
 */
export function deviceStateTag(
	device: DeviceRow,
	playback: DevicePlayback | null,
	localState?: { playing: boolean; blocked: boolean } | null
): string {
	if (device.mode === 'party') return 'In a party';
	if (!device.online) return 'Away';
	if (!device.isActivePlayer) return '';
	if (device.mode === 'station') return 'Live Radio';
	if (device.thisDevice && localState) {
		if (localState.blocked) return 'Tap to play here';
		return localState.playing ? 'Playing' : 'Paused';
	}
	if (device.blocked || playback?.blocked) return 'Tap to play here';
	return playback?.playing ? 'Playing' : 'Paused';
}

/** Controllable = online and not holding the Party lease. Away is never a target. */
export function isControllable(device: DeviceRow): boolean {
	return device.online && device.mode !== 'party';
}

export function supportsRemoteVolume(device: DeviceRow | null | undefined): boolean {
	return Boolean(device?.capabilities?.supportsVolume);
}

/** Sort: this device first, then the active player, then name. */
export function compareDevices(a: DeviceRow, b: DeviceRow): number {
	if (a.thisDevice !== b.thisDevice) return a.thisDevice ? -1 : 1;
	if (a.isActivePlayer !== b.isActivePlayer) return a.isActivePlayer ? -1 : 1;
	return a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
}

/** "Playing on X" / "Paused on X" — null when this device is the player or idle. */
export function playingOnLabel(
	active: DeviceRow | null | undefined,
	playback: DevicePlayback | null
): string | null {
	if (!active || active.thisDevice || !playback) return null;
	if (playback.blocked) return `Tap Play on ${active.name}`;
	if (playback.ended) return `Ended on ${active.name}`;
	return playback.playing ? `Playing on ${active.name}` : `Paused on ${active.name}`;
}

export function commandExpired(expiresAt: string, nowMs = Date.now()): boolean {
	const at = Date.parse(expiresAt);
	return Number.isFinite(at) && at <= nowMs;
}

/**
 * Stable signature of a queue's entry order for adoption decisions. Entry
 * ids are the identity; track ids ride along so a server-minted entry for
 * the same track at the same place still compares by content where the
 * caller has already reconciled ids.
 */
export function queueSignature(
	entries: readonly { entryId: string; trackId: string }[]
): string {
	return entries.map((entry) => `${entry.entryId}:${entry.trackId}`).join('|');
}

export type PlaybackAdoption = 'adopt-server' | 'keep-local' | 'defer-local';

export interface PlaybackAdoptionInput {
	/** Signature of the server playback queue in the incoming snapshot. */
	serverSignature: string;
	/** Signature of this device's current local queue. */
	localSignature: string;
	/** Signature both sides last agreed on (claim, adoption, or boot sync). */
	syncedSignature: string;
	/** A local persist has not been acknowledged by the server yet. */
	localDirty: boolean;
	/** This is the first snapshot decision after a restore from storage. */
	bootPending: boolean;
	/** `updatedAt` of the restored local queue (0 when unknown). */
	bootLocalUpdatedAtMs: number;
	/** Server anchor time of the incoming playback (`anchoredAt`). */
	bootServerAnchoredAtMs: number;
	/** The local queue currently holds entries (restore has applied). */
	hasLocalQueue: boolean;
}

/**
 * Freshness rule for adopting server playback into the local player
 * (three-way compare against the last synced signature):
 *
 * - Boot: a restored local queue newer than the server's last anchor wins
 *   and is pushed back as the sync; the server state must never regress a
 *   device that was the active player when it last persisted. A boot
 *   decision with no local queue applied yet defers to the restore.
 * - In session: while a local change is unreported, adoption defers (the
 *   caller re-adopts after its report lands). When the server queue is
 *   unchanged since the last sync but the local queue has diverged, the
 *   server snapshot is an echo of stale state — keep local. Any other
 *   server change (remote queue/flag edits) adopts.
 */
/**
 * Record one handoff-timeline point. Always a Performance mark (readable via
 * performance.getEntriesByType from any test); when a test has installed
 * `window.__musicHandoff = []` it also appends `{event, atMs, perfMs}` there
 * so two pages can be compared on the shared wall clock. No network, no env
 * vars, no production surface beyond the standard performance buffer.
 */
export function handoffMark(event: string): void {
	try {
		if (typeof performance !== 'undefined') performance.mark(`music-handoff:${event}`);
		const host = globalThis as unknown as { __musicHandoff?: unknown };
		if (Array.isArray(host.__musicHandoff)) {
			host.__musicHandoff.push({
				event,
				atMs: Date.now(),
				perfMs: typeof performance !== 'undefined' ? performance.now() : 0
			});
		}
	} catch {
		// Instrumentation must never reach playback.
	}
}

/**
 * Retry policy for a failed state report: transport failures, timeouts and
 * 5xx only. A stale epoch or any other 4xx is a contract answer — retrying
 * the same report cannot help and would only storm a fenced client.
 */
export function isRetryableStateFailure(
	failure: { status?: unknown; code?: unknown } | null | undefined
): boolean {
	if (!failure) return false;
	const status = typeof failure.status === 'number' && Number.isFinite(failure.status) ? failure.status : 0;
	const code = typeof failure.code === 'string' ? failure.code : '';
	if (code === 'stale_epoch') return false;
	if (status === 0) return true;
	if (status >= 500) return true;
	if (status === 408) return true;
	return false;
}

/** Bounded backoff between state-report attempts (then reconciliation owns it). */
export const STATE_REPORT_RETRY_DELAYS_MS = [500, 1_500, 4_000, 10_000] as const;

/**
 * Backoff between registration attempts. Registration is the root of a
 * tab's device identity, so a transient failure (network, 5xx, a 409 while
 * stale clients drain) must retry quietly rather than disabling Devices
 * for the tab's lifetime; a definitive "no such route" (404/405) is never
 * retried — the store marks itself unsupported instead.
 */
export const REGISTER_RETRY_DELAYS_MS = [1_000, 3_000, 8_000, 20_000, 45_000] as const;

export function registerRetryDelayMs(attempt: number): number {
	const index = Math.max(0, Math.min(REGISTER_RETRY_DELAYS_MS.length - 1, Math.floor(attempt)));
	return REGISTER_RETRY_DELAYS_MS[index];
}

/**
 * True when a full snapshot says "you: null" although this tab holds a
 * registered device id and client id: the server has lost this tab's
 * client record (session rotation, a prune while the tab was frozen, a
 * restart), so its rows would otherwise patch in with thisDevice=false
 * everywhere and the tab would forget itself for good. The store heals by
 * re-registering the same browserKey, which reuses the same server row.
 */
export function snapshotIdentityLost(
	snap: { devicesProvided: boolean; youDeviceId: string | null },
	known: { deviceId: string | null; clientId: string | null }
): boolean {
	return Boolean(snap.devicesProvided && !snap.youDeviceId && known.deviceId && known.clientId);
}

/**
 * The degraded "this device" row shown when the server list cannot (yet)
 * name this tab's own device. Identity state that cannot be computed must
 * degrade to showing this device, never to the row disappearing.
 */
export function selfDeviceRow(input: {
	name: string;
	kind: DeviceKind;
	standalone: boolean;
	deviceId: string | null;
	online: boolean;
}): DeviceRow {
	return {
		id: input.deviceId ?? 'this-device',
		name: input.name || 'This device',
		kind: input.kind,
		thisDevice: true,
		online: input.online,
		lastSeenAt: '',
		isActivePlayer: false,
		activeClientId: null,
		mode: 'controller',
		capabilities: { supportsVolume: false, readyForAudio: true, volumePercent: null },
		blocked: false,
		standalone: input.standalone
	};
}

export function stateRetryDelayMs(attempt: number): number {
	const index = Math.max(0, Math.min(STATE_REPORT_RETRY_DELAYS_MS.length - 1, Math.floor(attempt)));
	return STATE_REPORT_RETRY_DELAYS_MS[index];
}

export const DEVICE_RECONCILE_MIN_REVISION_AGE_MS = 3_000;
export const DEVICE_RECONCILE_MIN_CONSECUTIVE = 2;

export interface DeviceReconcileInput {
	/** What this player is really doing right now. */
	localPlaying: boolean;
	localEntryId: string | null;
	localQueueSignature: string;
	/** The server record for this player. */
	serverPlaying: boolean;
	serverEntryId: string | null;
	serverQueueSignature: string;
	/** The server revision is the one seen at the previous check. */
	serverRevisionUnchanged: boolean;
	/** How long the current server revision has been observed, ms. */
	serverRevisionAgeMs: number;
	/** Consecutive checks (including this one) that saw the mismatch. */
	consecutiveMismatches: number;
	/** A local change is already scheduled or a report is in flight. */
	localDirty: boolean;
	/** A remote command is being applied locally right now. */
	applyingRemote: boolean;
	/** Snapshot adoption is held (claim/transfer multi-step). */
	reportHold: boolean;
	isPlayer: boolean;
}

/** The audible truth vs the server record: play state, entry, queue order. */
export function deviceStateMismatch(
	input: Pick<
		DeviceReconcileInput,
		'localPlaying' | 'localEntryId' | 'localQueueSignature' | 'serverPlaying' | 'serverEntryId' | 'serverQueueSignature'
	>
): boolean {
	return (
		input.localPlaying !== input.serverPlaying ||
		(input.localEntryId ?? '') !== (input.serverEntryId ?? '') ||
		input.localQueueSignature !== input.serverQueueSignature
	);
}

export type DeviceReconcileDecision = 'send-full-report' | 'none';

/**
 * Heal a split where a lost report left the server record disagreeing with
 * the player (playing here, paused there). Send only when the mismatch is
 * persistent — the server revision has not moved for at least 3 s and two
 * consecutive checks saw it — and never while a local change is pending or a
 * remote command is being applied: those own the next report, and a
 * server-originated change (a revision bump) always wins until applied.
 */
export function deviceReconcileDecision(input: DeviceReconcileInput): DeviceReconcileDecision {
	if (!input.isPlayer || input.applyingRemote || input.reportHold || input.localDirty) return 'none';
	if (!deviceStateMismatch(input)) return 'none';
	if (!input.serverRevisionUnchanged) return 'none';
	if (!(input.serverRevisionAgeMs >= DEVICE_RECONCILE_MIN_REVISION_AGE_MS)) return 'none';
	if (input.consecutiveMismatches < DEVICE_RECONCILE_MIN_CONSECUTIVE) return 'none';
	return 'send-full-report';
}

export const HANDOFF_LEAD_MAX_MS = 8_000;
export const HANDOFF_LEAD_ALPHA = 0.35;

/** EMA of measured command-to-audible start latencies, capped. Pure. */
export function updatedLeadMs(prevMs: number | null | undefined, sampleMs: number): number | null {
	if (!Number.isFinite(sampleMs) || sampleMs < 0) {
		return prevMs != null && Number.isFinite(prevMs) ? Math.round(prevMs) : null;
	}
	const sample = Math.min(sampleMs, HANDOFF_LEAD_MAX_MS);
	if (prevMs == null || !Number.isFinite(prevMs)) return Math.round(sample);
	const blended = prevMs + HANDOFF_LEAD_ALPHA * (sample - prevMs);
	return Math.round(Math.max(0, Math.min(HANDOFF_LEAD_MAX_MS, blended)));
}

/**
 * Load this far ahead of the projected position so the audio lands in step
 * with the still-playing source when it becomes audible. Bounded by the
 * track end; the lead itself is capped, so nothing is ever skipped by more
 * than the learned latency.
 */
export function leadCompensatedPositionMs(
	projectedMs: number,
	leadMs: number | null | undefined,
	durationMs?: number | null
): number {
	const lead =
		leadMs != null && Number.isFinite(leadMs) ? Math.max(0, Math.min(leadMs, HANDOFF_LEAD_MAX_MS)) : 0;
	const base = Number.isFinite(projectedMs) ? projectedMs : 0;
	const pos = Math.max(0, Math.round(base + lead));
	if (durationMs != null && Number.isFinite(durationMs) && durationMs > 0) {
		return Math.min(pos, Math.round(durationMs));
	}
	return pos;
}

/**
 * Project an anchored record to a local receipt instant: server-clock age
 * (serverTime − anchoredAt) plus local elapsed since the record arrived.
 * For a transfer payload the record arrives with the command, so the local
 * age is ~0 and the projection is exact at receipt.
 */
export function projectedAtReceiptMs(
	playback: Pick<DevicePlayback, 'positionMs' | 'playing' | 'anchoredAt' | 'serverTime'>,
	arrivedAtLocalMs: number,
	receiptLocalMs: number,
	durationMs?: number | null
): number {
	const anchoredAt = Date.parse(playback.anchoredAt);
	const serverTime = Date.parse(playback.serverTime);
	const serverAge =
		Number.isFinite(anchoredAt) && Number.isFinite(serverTime) ? Math.max(0, serverTime - anchoredAt) : 0;
	const localAge = Math.max(0, receiptLocalMs - arrivedAtLocalMs);
	const base = Number.isFinite(playback.positionMs) ? playback.positionMs : 0;
	const projected = base + (playback.playing ? serverAge + localAge : 0);
	const cap = durationMs != null && Number.isFinite(durationMs) && durationMs > 0 ? durationMs : Number.POSITIVE_INFINITY;
	const clamped = Math.round(Math.min(cap, Math.max(0, projected)));
	return Number.isFinite(clamped) ? clamped : 0;
}

export function playbackAdoptionDecision(input: PlaybackAdoptionInput): PlaybackAdoption {
	if (input.bootPending) {
		if (!input.hasLocalQueue) return 'defer-local';
		if (
			input.bootLocalUpdatedAtMs > 0 &&
			input.bootLocalUpdatedAtMs > input.bootServerAnchoredAtMs
		) {
			return 'keep-local';
		}
	}
	if (input.localDirty) return 'defer-local';
	if (input.serverSignature === input.localSignature) return 'adopt-server';
	if (
		input.syncedSignature &&
		input.serverSignature === input.syncedSignature &&
		input.localSignature !== input.syncedSignature
	) {
		return 'keep-local';
	}
	return 'adopt-server';
}
