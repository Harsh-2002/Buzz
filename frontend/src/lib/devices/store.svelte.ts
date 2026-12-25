import { ApiError, request } from '#lib/api/client.ts';
import type { Track } from '#lib/api/types.ts';
import {
	apiCancelTransfer,
	apiClaim,
	apiCommand,
	apiCommandResult,
	apiCommandStatus,
	apiEventsUrl,
	apiForget,
	apiHeartbeat,
	apiRegister,
	apiSnapshot,
	apiStationState,
	apiState,
	apiTransfer,
	normalizeCommand,
	normalizeOutcome,
	normalizeSnapshot,
	normalizeStationIntent,
	type ClaimBody,
	type DeviceCommand,
	type DeviceCommandStatus,
	type DeviceKind,
	type DeviceMode,
	type DevicePlayback,
	type DeviceRow,
	type DevicesSnapshot,
	type DeviceQueueEntry,
	type RegisterBody,
	type StationListenIntent,
	type StateReport
} from './api.ts';
import {
	androidModel,
	deviceIdentity,
	registrationIdentity,
	type DeviceIdentity
} from './identity.ts';
import {
	applyDecision,
	CommandDeduper,
	compareDevices,
	handoffMark,
	isControllable,
	isRetryableStateFailure,
	lastSeenLabel,
	projectedPositionMs,
	registerRetryDelayMs,
	selfDeviceRow,
	snapshotIdentityLost,
	stateRetryDelayMs,
	STATE_REPORT_RETRY_DELAYS_MS,
	supportsRemoteVolume
} from './state.ts';
import { ensureDeviceId } from '#lib/state/session.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import { network } from '#lib/state/network.svelte.ts';

export interface DeviceHostProvider {
	mode: () => DeviceMode;
	blocked: () => boolean;
	audible: () => boolean;
	playing: () => boolean;
	supportsVolume: () => boolean;
	volumePercent: () => number | null;
	buildReport: (appliedCommandId: string | null, origin: StateReport['origin']) => StateReport | null;
	/** Called after each successful heartbeat: the player reconciles its
	 * audible truth against the server record (heals a lost report). */
	reconcile?: () => void;
}

export interface StationDeviceHost {
	/** True after availability is known and the signed-in tab can use Radio. */
	available: () => boolean;
	/** Select paused without autoplay, or negotiate and start a fresh live stream.
	 * Resolve ready only after the requested local output is established.
	 * Abort must release only resources acquired by this attempt. */
	prepare: (playing: boolean, signal: AbortSignal) => Promise<'ready' | 'blocked' | 'failed'>;
	/** Release the current local Radio listener without restoring or starting music. */
	stop: () => void;
}

interface StationAttempt {
	command: DeviceCommand;
	intent: StationListenIntent;
	abort: AbortController;
	timer: ReturnType<typeof setTimeout>;
}

export type DeviceCommandOutcome = { status: DeviceCommandStatus; reason?: string | null };

interface PendingCommand {
	commandId: string;
	kind: string;
	targetDeviceId: string;
	baseRevision: number;
	resolve: (outcome: DeviceCommandOutcome) => void;
	timer: ReturnType<typeof setTimeout> | null;
}

const CLIENT_KEY = 'music.clientId';

export interface AccountEvent {
	kind:
		| 'favorite-track'
		| 'favorite-album'
		| 'playlists'
		| 'profile'
		| 'appearance'
		| 'library'
		/** The stream reopened: anything may have changed while it was down. */
		| 'resync';
	trackId?: string;
	albumId?: string;
	favorite?: boolean;
	/** clientId of the tab that made the change. */
	origin?: string;
}
const HEARTBEAT_IDLE_MS = 30_000;
const HEARTBEAT_PLAYING_MS = 60_000;
const COMMAND_TIMEOUT_MS = 5_000;
/** The server proof window is 30 s (adaptive for a slow upstream); the
 * controller waits past it, then polls once for the settled outcome. */
const TRANSFER_TIMEOUT_MS = 32_000;

// Per-tab client id, memoised for the tab's lifetime: when sessionStorage
// throws (blocked storage, Brave Shields) every call used to mint a fresh
// id, so concurrent registrations leaked server clients until the
// per-device cap refused registration outright. The memo keeps one client
// id per tab even if storage is cleared mid-session.
let memoClientId: string | null = null;

function randomClientSuffix(): string {
	try {
		return crypto.randomUUID();
	} catch {
		return `${Date.now().toString(36)}${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`;
	}
}

function sessionClientId(): string {
	if (memoClientId) return memoClientId;
	try {
		const existing = sessionStorage.getItem(CLIENT_KEY);
		if (existing && /^[A-Za-z0-9._-]{8,128}$/.test(existing)) {
			memoClientId = existing;
			return memoClientId;
		}
		const created = `cli_${randomClientSuffix()}`;
		memoClientId = created;
		try {
			sessionStorage.setItem(CLIENT_KEY, created);
		} catch {
			// The memo above still holds this tab's id for its lifetime.
		}
		return memoClientId;
	} catch {
		memoClientId = `cli_${randomClientSuffix()}`;
		return memoClientId;
	}
}

/** Mint a fresh client id (a 409 may mean this id is bound to another row). */
function rotateSessionClientId(): string {
	memoClientId = null;
	try {
		sessionStorage.removeItem(CLIENT_KEY);
	} catch {
		// The memo reset above is what matters.
	}
	return sessionClientId();
}

function probeSupportsVolume(): boolean {
	try {
		const audio = new Audio();
		audio.volume = 0.5;
		return Math.abs(audio.volume - 0.5) < 0.01;
	} catch {
		return false;
	}
}

class DevicesStore {
	available = $state(false);
	deviceId = $state<string | null>(null);
	clientId = $state<string | null>(null);
	identity = $state<DeviceIdentity | null>(null);
	epoch = $state(0);
	revision = $state(0);
	devices = $state<DeviceRow[]>([]);
	playback = $state.raw<DevicePlayback | null>(null);
	station = $state.raw<StationListenIntent | null>(null);
	stationNeedsGesture = $state(false);
	activeDeviceId = $state('');
	activeClientId = $state('');
	connection = $state<'live' | 'reconnecting' | 'off'>('off');
	/** One inline notice for the last failed/timed-out command. */
	notice = $state<string | null>(null);
	pickerOpen = $state(false);
	renamingId = $state<string | null>(null);
	/** Bumped by a 1 s tick while a remote track plays; drives projection only. */
	tick = $state(0);
	/** Set by the layout: applies an account event to the matching store. */
	onAccountEvent: ((event: AccountEvent) => void) | null = null;
	private streamOpenedBefore = false;
	/** Enriched current remote track (art, album, favorite target), if fetched. */
	remoteTrack = $state.raw<Track | null>(null);
	remoteArtUrl = $state<string | null>(null);
	private enrichedFor: string | null = null;
	/** Songs already fetched for the cover and the heart, newest last. */
	private trackMemo = new Map<string, Track>();
	private enrichRetry: ReturnType<typeof setTimeout> | null = null;
	private enrichAttempts = 0;
	private enrichTarget: string | null = null;

	/** Epoch this client claims to hold (set by claim/transfer adoption). */
	holdingEpoch = $state(0);
	pendingTransferEpoch = $state(0);

	pendingTransfer = $state<import('./api.ts').PendingTransfer | null>(null);

	provider: DeviceHostProvider | null = null;
	onCommand: ((cmd: DeviceCommand) => Promise<DeviceCommandOutcome>) | null = null;
	onFenced: ((newEpoch: number) => void) | null = null;
	/** Called after a snapshot's playback is patched in (player adopts server queue edits). */
	onPlaybackApplied: ((pb: DevicePlayback | null) => void) | null = null;

	private events: EventSource | null = null;
	private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
	private tickTimer: ReturnType<typeof setInterval> | null = null;
	private lastHeartbeatAt = 0;
	private lastHeartbeatMode: string = '';
	private startedFor: string | null = null;
	/** Registration health: 'retrying' must never read as unavailable-forever. */
	identityState = $state<'unknown' | 'registering' | 'live' | 'retrying' | 'unsupported'>('unknown');
	private startPromise: Promise<void> | null = null;
	private healPromise: Promise<void> | null = null;
	private registerRetryTimer: ReturnType<typeof setTimeout> | null = null;
	private registerAttempts = 0;
	private clientRotated = false;
	private lastHealAt = 0;
	private lastAuthRefreshAt = 0;
	private lastIdentityProbeAt = 0;
	private deduper = new CommandDeduper();
	private pending = new Map<string, PendingCommand>();
	private optimistic = $state<{ playing?: boolean; positionMs?: number; commandId: string; baseRevision: number } | null>(null);
	private receivedAtMs = 0;
	private presenceTimer: ReturnType<typeof setTimeout> | null = null;
	private lastPresenceFetch = 0;
	private noticeTimer: ReturnType<typeof setTimeout> | null = null;
	private pickerTrigger: HTMLElement | null = null;
	private aborted = false;
	private listenersBound = false;
	/** In-flight state-report retry loop, keyed by the player's persist
	 * generation. A newer generation cancels the older loop; online /
	 * visibility / SSE reconnect wakes the sleep between attempts. */
	private stateRetry: { generation: number; cancelled: boolean; wake: (() => void) | null } | null = null;
	private latestStateGeneration = 0;
	private stationHost: StationDeviceHost | null = null;
	private stationAttempt: StationAttempt | null = null;
	private stationLeaseEpoch = 0;
	private heartbeatInFlight = false;
	private stationDesiredPlaying = false;
	private stationReport = Promise.resolve(false);
	private serverClockOffset = 0;
	private lastHeartbeatStationSupport = false;

	get me(): DeviceRow | null {
		return this.devices.find((d) => d.id === this.deviceId) ?? null;
	}

	/**
	 * Degraded this-device row for when the server list cannot (yet) name
	 * this tab's own device — null once the real row is known. Surfaces
	 * render this instead of letting this device disappear.
	 */
	get selfRow(): DeviceRow | null {
		if (!this.startedFor || this.me) return null;
		return selfDeviceRow({
			name: this.identity?.name ?? 'This device',
			kind: (this.identity?.kind as DeviceKind | undefined) ?? 'unknown',
			standalone: this.identity?.standalone ?? false,
			deviceId: this.deviceId,
			online: this.connection !== 'off'
		});
	}

	get activeDevice(): DeviceRow | null {
		return this.devices.find((d) => d.id === this.activeDeviceId) ?? null;
	}

	get isPlayer(): boolean {
		return Boolean(!this.station && this.deviceId && this.activeDeviceId === this.deviceId);
	}

	get isOtherActive(): boolean {
		return Boolean(!this.station && this.playback && this.activeDeviceId && this.deviceId && this.activeDeviceId !== this.deviceId);
	}

	get isStationHere(): boolean {
		return Boolean(this.station && this.clientId && this.activeClientId === this.clientId);
	}

	get isController(): boolean {
		return this.isOtherActive;
	}

	/**
	 * True only while another device is the active player AND live. An away
	 * active device does not hijack this client's display or transport: the
	 * local restored queue shows, and an explicit local play claims silently.
	 */
	get remoteLive(): boolean {
		return this.isOtherActive && this.activeDevice?.online === true;
	}

	get remotePlayback(): DevicePlayback | null {
		return this.isOtherActive ? this.playback : null;
	}

	get remoteQueue(): DeviceQueueEntry[] {
		return this.remotePlayback?.queue ?? [];
	}

	get remoteCurrent(): DeviceQueueEntry | null {
		const pb = this.remotePlayback;
		if (!pb || pb.currentIndex < 0) return null;
		return pb.queue[pb.currentIndex] ?? null;
	}

	/** Project any anchored playback (e.g. an incoming transfer) to now. */
	projectPosition(pb: DevicePlayback, durationMs?: number | null): number {
		const serverTime = Date.parse(pb.serverTime || '');
		const serverNow = Number.isFinite(serverTime)
			? serverTime + Math.max(0, Date.now() - this.receivedAtMs)
			: Date.now();
		return projectedPositionMs(pb, serverNow, durationMs ?? pb.queue[pb.currentIndex]?.durationMs ?? null);
	}

	get remotePositionMs(): number {
		const pb = this.remotePlayback;
		if (!pb) return 0;
		void this.tick;
		const serverNow = Date.parse(pb.serverTime || '') + Math.max(0, Date.now() - this.receivedAtMs);
		const base = Number.isFinite(serverNow) ? serverNow : Date.now();
		let pos = projectedPositionMs(pb, base, this.remoteCurrent?.durationMs ?? null);
		if (this.optimistic && this.optimistic.positionMs !== undefined && this.optimistic.baseRevision >= this.revision) {
			pos = this.optimistic.positionMs;
		}
		return pos;
	}

	get remotePlaying(): boolean {
		const pb = this.remotePlayback;
		if (!pb) return false;
		if (this.optimistic && this.optimistic.baseRevision >= this.revision) {
			return this.optimistic.playing ?? pb.playing;
		}
		return pb.playing;
	}

	get remoteBlocked(): boolean {
		return Boolean(
			this.remotePlayback?.blocked || this.activeDevice?.blocked || this.pendingTransfer?.blocked
		);
	}

	get activeSupportsVolume(): boolean {
		return supportsRemoteVolume(this.activeDevice);
	}

	get activeVolumePercent(): number | null {
		return this.activeDevice?.capabilities.volumePercent ?? null;
	}

	get canControl(): boolean {
		return this.available && session.canMutate && network.online && !session.offline;
	}

	lastSeenText(device: DeviceRow): string {
		void this.tick;
		return lastSeenLabel(device.lastSeenAt);
	}

	isControllable(device: DeviceRow): boolean {
		return isControllable(device) && (!this.station || device.capabilities.supportsStation === true);
	}

	// ---- lifecycle -------------------------------------------------------

	start(accountKey: string): Promise<void> {
		// A different account restarts revision/epoch from zero: retaining
		// the old account's baseline would settle-only its snapshots.
		if (this.startedFor !== null && this.startedFor !== accountKey) this.stop(true);
		if (this.startedFor === accountKey) {
			if (this.identityState === 'live' && this.deviceId) return Promise.resolve();
			if (this.startPromise) return this.startPromise;
			if (this.identityState === 'unsupported') return Promise.resolve();
			if (this.identityState === 'retrying') {
				this.kickRegisterRetry();
				return Promise.resolve();
			}
			if (this.deviceId) {
				// Registered before but no longer live (lost client record):
				// heal instead of trusting the early return.
				this.noteIdentityLost();
				return Promise.resolve();
			}
		}
		// One in-flight start per tab: the layout effect, a sign-in
		// revalidation and a visibility resume can all land together, and
		// two racing registrations must never mint two client records.
		if (this.startPromise) return this.startPromise;
		this.startPromise = this.beginStart(accountKey).finally(() => {
			this.startPromise = null;
		});
		return this.startPromise;
	}

	private async beginStart(accountKey: string): Promise<void> {
		this.startedFor = accountKey;
		this.aborted = false;
		this.bindListeners();
		const nav = typeof navigator === 'undefined' ? {} : navigator;
		const mm = typeof window === 'undefined' ? null : window.matchMedia.bind(window);
		let identity = deviceIdentity(nav, mm as never);
		this.identity = identity;
		// Android model arrives async; a later heartbeat carries the refined
		// label and the server updates the same row in place.
		void androidModel(nav).then((model) => {
			if (this.aborted || !model) return;
			let refined = deviceIdentity(nav, mm as never, model);
			// Keep a Brave-refined label Brave after the model refinement.
			if (this.identity?.name.startsWith('Brave on ') && refined.name.startsWith('Chrome on ')) {
				refined = { ...refined, name: `Brave on ${refined.name.slice('Chrome on '.length)}` };
			}
			if (refined.name !== this.identity?.name) this.identity = refined;
		});
		// Brave is indistinguishable from Chrome in the UA string; wait
		// (bounded, feature-detect only) for its async probe so the very
		// first registration already carries the final label.
		identity = await registrationIdentity(nav, mm as never);
		if (this.aborted || this.startedFor !== accountKey) return;
		// Preserve an Android-model refinement that landed during the await.
		const landed = this.identity;
		if (landed && landed.name !== identity.name) {
			identity =
				landed.name.startsWith('Chrome on ') && identity.name.startsWith('Brave on ')
					? { ...landed, name: `Brave on ${landed.name.slice('Chrome on '.length)}` }
					: landed;
		}
		this.identity = identity;
		await this.runRegistration(accountKey, identity);
	}

	/**
	 * One registration attempt. Only the register call itself can fail the
	 * identity: everything after it (snapshot, events, heartbeat) is
	 * isolated so no post-register throw can null deviceId or disable
	 * Devices for the tab. A transient failure leaves any known deviceId
	 * untouched and schedules a bounded-backoff retry; a 404/405 from the
	 * register route itself means an older server without Devices, which
	 * stays silently unsupported with no retry storm.
	 */
	private async runRegistration(accountKey: string, identity: DeviceIdentity): Promise<void> {
		this.identityState = 'registering';
		let result: Awaited<ReturnType<typeof apiRegister>>;
		try {
			result = await apiRegister(this.registerBody(identity), session.csrf);
		} catch (error) {
			if (this.aborted || this.startedFor !== accountKey) return;
			this.noteRegisterFailure(error, accountKey, identity);
			return;
		}
		if (this.aborted || this.startedFor !== accountKey) return;
		this.deviceId = result.device.id;
		this.clientId = result.clientId;
		this.available = true;
		this.identityState = 'live';
		this.registerAttempts = 0;
		this.clientRotated = false;
		this.holdingEpoch = result.epoch;
		try {
			if (result.snapshot && (result.snapshot.devices.length > 0 || result.snapshot.playback)) {
				this.applySnapshot(result.snapshot);
			} else {
				// Do not baseline epoch/revision from the register ack: the
				// following snapshot carries the same revision and must apply.
				await this.fetchSnapshot();
			}
		} catch {
			// Snapshot application must never cost us the identity above.
		}
		if (this.aborted || this.startedFor !== accountKey) return;
		// (Re)open events under the current client id: after a heal the old
		// stream may be 404-looping against the lost client record.
		this.closeEvents();
		this.openEvents();
		this.startHeartbeat();
		this.startTick();
	}

	private noteRegisterFailure(error: unknown, accountKey: string, identity: DeviceIdentity): void {
		if (error instanceof ApiError) {
			if (error.status === 404 || error.status === 405) {
				// No Devices surface on this server (older build): stay
				// silent and keep local playback exactly as before.
				this.identityState = 'unsupported';
				this.available = false;
				return;
			}
			if (error.status === 401) this.refreshAuthThrottled();
			if (error.status === 409 && !this.clientRotated) {
				// This tab's client id may be bound to a different row
				// (storage cleared under a surviving sessionStorage).
				// Rotate once per registration sequence and retry.
				this.clientRotated = true;
				rotateSessionClientId();
			}
		}
		this.identityState = 'retrying';
		this.scheduleRegisterRetry(accountKey, identity);
	}

	private scheduleRegisterRetry(accountKey: string, identity: DeviceIdentity): void {
		if (this.registerRetryTimer || this.aborted) return;
		const delay = registerRetryDelayMs(this.registerAttempts);
		this.registerAttempts += 1;
		this.registerRetryTimer = setTimeout(() => {
			this.registerRetryTimer = null;
			if (this.aborted || this.startedFor !== accountKey) return;
			this.startPromise = this.runRegistration(accountKey, identity).finally(() => {
				this.startPromise = null;
			});
		}, delay);
	}

	/** Retry registration now (visibility/online/resume wake-ups). */
	private kickRegisterRetry(): void {
		if (this.registerRetryTimer) {
			clearTimeout(this.registerRetryTimer);
			this.registerRetryTimer = null;
		}
		const accountKey = this.startedFor;
		const identity = this.identity;
		if (!accountKey || !identity || this.aborted) return;
		if (this.startPromise || this.healPromise) return;
		this.lastHealAt = Date.now();
		this.healPromise = this.runRegistration(accountKey, identity).finally(() => {
			this.healPromise = null;
		});
	}

	/**
	 * The server no longer knows this tab's client (heartbeat/snapshot/
	 * state 404, or a snapshot whose "you" is null): re-register with the
	 * same browserKey and client id, which reuses the same device row.
	 * Coalesced and throttled so no detector can storm the register route.
	 */
	private noteIdentityLost(): void {
		this.connection = 'reconnecting';
		this.clearStationAttempt();
		this.stopStationLease();
		if (!this.startedFor || this.aborted || this.identityState === 'unsupported') return;
		if (this.identityState === 'retrying') {
			this.kickRegisterRetry();
			return;
		}
		if (this.startPromise || this.healPromise) return;
		const accountKey = this.startedFor;
		const identity = this.identity;
		if (!identity) return;
		const now = Date.now();
		if (now - this.lastHealAt < 3_000) {
			this.identityState = 'retrying';
			this.scheduleRegisterRetry(accountKey, identity);
			return;
		}
		this.lastHealAt = now;
		this.healPromise = this.runRegistration(accountKey, identity).finally(() => {
			this.healPromise = null;
		});
	}

	private refreshAuthThrottled(): void {
		const now = Date.now();
		if (now - this.lastAuthRefreshAt < 30_000) return;
		this.lastAuthRefreshAt = now;
		void session.refresh(true).catch(() => {});
	}

	stop(clear = true): void {
		this.aborted = true;
		this.clearStationAttempt();
		this.stopStationLease();
		if (this.registerRetryTimer) clearTimeout(this.registerRetryTimer);
		this.registerRetryTimer = null;
		this.startPromise = null;
		this.healPromise = null;
		if (this.stateRetry) {
			this.stateRetry.cancelled = true;
			this.stateRetry.wake?.();
			this.stateRetry = null;
		}
		if (clear) this.latestStateGeneration = 0;
		this.closeEvents();
		if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
		if (this.tickTimer) clearInterval(this.tickTimer);
		if (this.presenceTimer) clearTimeout(this.presenceTimer);
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.heartbeatTimer = null;
		this.tickTimer = null;
		for (const pending of this.pending.values()) {
			if (pending.timer) clearTimeout(pending.timer);
			pending.resolve({ status: 'expired' });
		}
		this.pending.clear();
		this.deduper.clear();
		if (clear) {
			this.available = false;
			this.identityState = 'unknown';
			this.registerAttempts = 0;
			this.clientRotated = false;
			this.deviceId = null;
			this.clientId = null;
			this.epoch = 0;
			this.revision = 0;
			this.holdingEpoch = 0;
			this.pendingTransferEpoch = 0;
			this.devices = [];
			this.playback = null;
			this.station = null;
			this.activeDeviceId = '';
			this.activeClientId = '';
			this.connection = 'off';
			this.notice = null;
			this.pickerOpen = false;
			this.optimistic = null;
			this.pendingTransfer = null;
			this.startedFor = null;
			this.streamOpenedBefore = false;
			this.remoteTrack = null;
			this.remoteArtUrl = null;
			this.enrichedFor = null;
			this.clearEnrichRetry();
		}
	}

	/** Best-effort claim release before sign-out; never blocks logout. */
	async releaseClaim(): Promise<void> {
		if (this.isStationHere) {
			this.stationHost?.stop();
			await this.reportStationPlaying(false);
			return;
		}
		if (!this.available || !this.provider || !this.isPlayer) return;
		try {
			const report = this.provider.buildReport(null, 'local');
			if (report) {
				report.playing = false;
				await apiState(report, session.csrf);
			}
		} catch {
			// Presence expiry covers a failed release.
		}
	}

	private registerBody(identity: DeviceIdentity): RegisterBody {
		return {
			browserKey: ensureDeviceId(),
			clientId: sessionClientId(),
			name: identity.name,
			kind: identity.kind as DeviceKind,
			standalone: identity.standalone,
			capabilities: {
				supportsVolume: this.provider?.supportsVolume() ?? probeSupportsVolume(),
				readyForAudio: this.provider ? !this.provider.blocked() : true,
				supportsStation: this.stationHost?.available() ?? false
			},
			mode: this.provider?.mode() === 'party' ? 'party' : 'controller'
		};
	}

	private bindListeners(): void {
		if (this.listenersBound || typeof window === 'undefined') return;
		this.listenersBound = true;
		const resume = () => {
			if (this.aborted || !this.startedFor) return;
			this.wakeStateRetry();
			if (this.identityState === 'retrying') this.kickRegisterRetry();
			void this.heartbeat(true);
			this.closeEvents();
			this.openEvents();
			void this.fetchSnapshot();
			this.startTick();
		};
		const onVisibility = () => {
			if (document.visibilityState === 'visible') resume();
			else this.stopTickUnlessPlaying();
		};
		const onPageShow = (event: PageTransitionEvent) => {
			if (event.persisted) resume();
		};
		const onOnline = () => resume();
		// Page Lifecycle freeze/resume: a visible tab can be frozen and
		// resumed (memory pressure, Energy Saver) with no visibilitychange
		// at all, its timers and SSE stream suspended meanwhile.
		const onResume = () => resume();
		document.addEventListener('visibilitychange', onVisibility);
		window.addEventListener('pageshow', onPageShow);
		window.addEventListener('online', onOnline);
		document.addEventListener('resume', onResume);
	}

	private startTick(): void {
		if (this.tickTimer || typeof window === 'undefined') return;
		this.tickTimer = setInterval(() => {
			const remotePlaying = Boolean(this.remotePlayback?.playing);
			const audible = Boolean(this.provider?.audible());
			if (remotePlaying || this.pickerOpen || audible) this.tick += 1;
			if (!remotePlaying && !this.pickerOpen && !audible) this.stopTickUnlessPlaying();
		}, 1000);
	}

	private stopTickUnlessPlaying(): void {
		// The heartbeat interval above owns liveness; the 1s tick only drives
		// projection and picker labels, so it may stop when nothing moves.
		if (this.remotePlayback?.playing) return;
		this.tick += 0; // keep dependency graph stable; interval checks again
	}

	private startHeartbeat(): void {
		if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
		this.heartbeatTimer = setInterval(() => void this.heartbeat(false), 5000);
		void this.heartbeat(true);
	}

	private async heartbeat(force: boolean): Promise<void> {
		if (!this.available || !this.deviceId || !this.clientId || !this.identity) return;
		const visible = typeof document === 'undefined' || document.visibilityState === 'visible';
		const audible = this.stationLeaseEpoch > 0 ? this.stationDesiredPlaying : Boolean(this.provider?.audible());
		const cadence = audible ? HEARTBEAT_PLAYING_MS : HEARTBEAT_IDLE_MS;
		const mode = this.provider?.mode() ?? 'controller';
		const stationSupport = this.stationHost?.available() ?? false;
		const modeChanged = mode !== this.lastHeartbeatMode;
		const supportChanged = stationSupport !== this.lastHeartbeatStationSupport;
		if (!visible && !audible && !this.stationAttempt && !modeChanged && !supportChanged) return;
		if (!force && !modeChanged && !supportChanged && !this.stationAttempt && Date.now() - this.lastHeartbeatAt < cadence) return;
		// One heartbeat at a time: a hanging request must not accumulate a new
		// pending fetch every 5 seconds.
		if (this.heartbeatInFlight) return;
		if (!stationSupport || mode === 'party') {
			this.clearStationAttempt();
			this.stopStationLease();
		}
		this.lastHeartbeatMode = mode;
		this.lastHeartbeatStationSupport = stationSupport;
		this.lastHeartbeatAt = Date.now();
		this.heartbeatInFlight = true;
		try {
			const result = await apiHeartbeat(
				{
					clientId: this.clientId,
					name: this.identity.name,
					kind: this.identity.kind as DeviceKind,
					standalone: this.identity.standalone,
					epoch: this.holdingEpoch || this.epoch,
					revision: this.revision,
					mode: this.provider?.mode() === 'party' ? 'party' : 'controller',
					audiblePlaying: audible,
					capabilities: {
						supportsVolume: this.provider?.supportsVolume() ?? probeSupportsVolume(),
						readyForAudio: !this.provider?.blocked(),
						supportsStation: stationSupport
					}
				},
				session.csrf
			);
			if (result.fenced || result.epoch > this.epoch) {
				await this.fetchSnapshot();
			}
			if (!this.station) this.provider?.reconcile?.();
		} catch (error) {
			this.connection = 'reconnecting';
			// A 404 means the server lost this tab's client record: heal by
			// re-registering instead of beating against a dead client for
			// the tab's whole lifetime. A 401 is a stale CSRF/session:
			// refresh auth and let the next beat retry.
			if (error instanceof ApiError && error.status === 404) this.noteIdentityLost();
			else if (error instanceof ApiError && error.status === 401) this.refreshAuthThrottled();
		} finally {
			this.heartbeatInFlight = false;
		}
	}

	/** Wake a sleeping state-report retry now (reconnect paths). */
	private wakeStateRetry(): void {
		this.stateRetry?.wake?.();
	}

	private sleepStateRetry(
		ms: number,
		token: { generation: number; cancelled: boolean; wake: (() => void) | null }
	): Promise<void> {
		return new Promise((resolve) => {
			const done = () => {
				clearTimeout(timer);
				if (token.wake === done) token.wake = null;
				resolve();
			};
			const timer = setTimeout(done, ms);
			token.wake = done;
		});
	}

	private openEvents(): void {
		if (this.events || !this.clientId || typeof window === 'undefined') return;
		let stream: EventSource;
		try {
			stream = new EventSource(apiEventsUrl(this.clientId));
		} catch {
			return;
		}
		this.events = stream;
		stream.addEventListener('open', () => {
			if (this.events !== stream) return;
			this.connection = 'live';
			this.wakeStateRetry();
			this.enrichAttempts = 0;
			void this.fetchSnapshot();
			void this.heartbeat(true);
			// Account events are not replayed: after a drop (a phone waking
			// up, a network change) the stores catch up once, in place.
			if (this.streamOpenedBefore) this.onAccountEvent?.({ kind: 'resync' });
			this.streamOpenedBefore = true;
		});
		stream.addEventListener('snapshot', (event) => {
			if (this.events !== stream) return;
			try {
				const snap = normalizeSnapshot(JSON.parse((event as MessageEvent<string>).data));
				if (snap) this.applySnapshot(snap);
			} catch { /* snapshot events are an optimisation; revision refetches */ }
		});
		stream.addEventListener('revision', (event) => {
			if (this.events !== stream) return;
			const data = (event as MessageEvent<string>).data?.trim();
			if (!/^(0|[1-9]\d*)$/.test(data ?? '')) return;
			const revision = Number(data);
			if (revision <= this.revision) return;
			void this.fetchSnapshot();
		});
		// A drift correction from the playing device: same epoch, no revision
		// bump. It only re-anchors the position; the queue and flags are
		// untouched, so nothing remounts.
		stream.addEventListener('position', (event) => {
			if (this.events !== stream) return;
			try {
				this.applyPositionCorrection(JSON.parse((event as MessageEvent<string>).data));
			} catch { /* dropped */ }
		});
		// Something this account owns changed on another device (a like, a
		// playlist, the profile name, the appearance, the library settings).
		// The layout applies it to the matching store in place.
		stream.addEventListener('account', (event) => {
			if (this.events !== stream) return;
			try {
				const data = JSON.parse((event as MessageEvent<string>).data) as AccountEvent;
				if (!data || typeof data.kind !== 'string') return;
				// The tab that made the change already applied it.
				if (data.origin && data.origin === this.clientId) return;
				this.onAccountEvent?.(data);
			} catch { /* dropped */ }
		});
		stream.addEventListener('command', (event) => {
			if (this.events !== stream) return;
			try {
				const cmd = normalizeCommand(JSON.parse((event as MessageEvent<string>).data));
				if (cmd) void this.handleCommand(cmd);
			} catch { /* malformed frames are dropped */ }
		});
		stream.addEventListener('command_result', (event) => {
			if (this.events !== stream) return;
			try {
				const outcome = normalizeOutcome(JSON.parse((event as MessageEvent<string>).data));
				if (outcome) {
					if (this.stationAttempt?.command.commandId === outcome.commandId &&
						outcome.status !== 'pending' && outcome.status !== 'blocked' && outcome.status !== 'applied') {
						this.clearStationAttempt();
					}
					this.settle(outcome.commandId, outcome);
				}
			} catch { /* dropped */ }
		});
		stream.addEventListener('presence', () => {
			if (this.events !== stream || this.presenceTimer) return;
			const wait = Math.max(0, this.lastPresenceFetch + 3000 - Date.now());
			this.presenceTimer = setTimeout(() => {
				this.presenceTimer = null;
				this.lastPresenceFetch = Date.now();
				void this.fetchSnapshot();
			}, wait);
		});
		stream.addEventListener('error', () => {
			if (this.events === stream) this.connection = 'reconnecting';
			// A dead stream against a lost client record 404-loops in the
			// browser's own retry. Probe occasionally: the snapshot's
			// "you" tells applySnapshot whether identity needs healing.
			const now = Date.now();
			if (now - this.lastIdentityProbeAt > 15_000) {
				this.lastIdentityProbeAt = now;
				void this.fetchSnapshot();
			}
		});
	}

	applyPositionCorrection(raw: unknown): void {
		const pb = this.playback;
		if (!pb || !raw || typeof raw !== 'object') return;
		const d = raw as Record<string, unknown>;
		const epoch = Number(d.epoch);
		const revision = Number(d.revision);
		if (Number.isFinite(epoch) && epoch !== this.epoch) return;
		if (Number.isFinite(revision) && revision < this.revision) return;
		const positionMs = Number(d.positionMs);
		const serverTime = typeof d.serverTime === 'string' ? d.serverTime : '';
		const anchoredAt = typeof d.anchoredAt === 'string' ? d.anchoredAt : pb.anchoredAt;
		if (!Number.isFinite(positionMs) || !Number.isFinite(Date.parse(serverTime))) return;
		this.playback = {
			...pb,
			positionMs: Math.max(0, Math.round(positionMs)),
			anchoredAt,
			serverTime
		};
		this.receivedAtMs = Date.now();
		this.tick += 1;
	}

	private closeEvents(): void {
		this.events?.close();
		this.events = null;
	}

	async fetchSnapshot(): Promise<void> {
		if (!this.startedFor || this.aborted) return;
		const account = this.startedFor;
		const clientId = this.clientId;
		try {
			const snap = await apiSnapshot(clientId);
			if (this.aborted || account !== this.startedFor || clientId !== this.clientId) return;
			if (snap) this.applySnapshot(snap);
			this.connection = 'live';
		} catch {
			this.connection = 'reconnecting';
		}
	}

	applySnapshot(snap: DevicesSnapshot): void {
		// Judge identity loss against what we held BEFORE this snapshot:
		// a full snapshot with no "you" means the server lost our client.
		const identityLost = snapshotIdentityLost(snap, {
			deviceId: this.deviceId,
			clientId: this.clientId
		});
		if (snap.youDeviceId) this.deviceId = snap.youDeviceId;
		if (snap.youClientId) this.clientId = snap.youClientId;
		let decision = applyDecision(this.epoch, this.revision, snap.epoch, snap.revision);
		if (decision === 'settle-only' && snap.devicesProvided && this.station &&
			!snap.station && !snap.activeDeviceId && !snap.activeClientId) {
			// A process restart forgets the station lease while retaining the
			// saved personal revision. The full idle snapshot is authoritative.
			decision = 'apply';
		}
		if (decision === 'ignore') {
			if (identityLost) this.noteIdentityLost();
			return;
		}
		const serverTime = Date.parse(snap.serverTime);
		if (Number.isFinite(serverTime)) this.serverClockOffset = serverTime - Date.now();
		const ownsStation = Boolean(snap.station && this.clientId && snap.activeClientId === this.clientId);
		if (this.stationLeaseEpoch && snap.epoch >= this.stationLeaseEpoch &&
			(!ownsStation || snap.epoch !== this.stationLeaseEpoch)) {
			this.stopStationLease();
		}
		const attempt = this.stationAttempt;
		if (attempt && snap.epoch > attempt.command.baseEpoch &&
			(!ownsStation || snap.epoch !== attempt.command.epoch)) {
			this.clearStationAttempt();
		}
		const wasPlayer = this.isPlayer;
		if (decision === 'fenced-newer-epoch') {
			this.epoch = snap.epoch;
			this.revision = snap.revision;
			this.holdingEpoch = snap.activeDeviceId === this.deviceId ? snap.epoch : 0;
			if (wasPlayer && snap.activeDeviceId !== this.deviceId) {
				this.onFenced?.(snap.epoch);
			}
			if (this.pendingTransferEpoch && snap.epoch >= this.pendingTransferEpoch) {
				this.pendingTransferEpoch = 0;
			}
		} else if (decision === 'apply') {
			this.epoch = snap.epoch;
			this.revision = snap.revision;
			if (this.isPlayer || snap.activeDeviceId === this.deviceId) {
				this.holdingEpoch = snap.epoch;
			}
			if (this.optimistic && snap.revision > this.optimistic.baseRevision) {
				this.optimistic = null;
			}
		} else {
			// settle-only: presence fields may move without a revision bump.
			if (snap.devicesProvided) {
				this.patchDevices(snap.devices, true);
				this.pendingTransfer = snap.pendingTransfer;
			}
			// A same-revision reconnect must be able to retry an exhausted song read.
			this.enrichRemoteCurrent();
			this.enforceSelfRow();
			if (identityLost) this.noteIdentityLost();
			return;
		}
		this.activeDeviceId = snap.activeDeviceId || this.activeDeviceOf(snap);
		this.activeClientId = snap.activeClientId;
		this.station = snap.station ?? null;
		if (snap.devicesProvided) {
			this.patchDevices(snap.devices, false);
			this.pendingTransfer = snap.pendingTransfer;
		} else {
			// Partial (claim) snapshot: keep the device list, patch my row's
			// active flags in place so rows keep identity.
			for (const row of this.devices) {
				const active = row.id === this.activeDeviceId;
				row.isActivePlayer = active;
				if (row.thisDevice && row.mode !== 'party') {
					row.mode = active ? (this.station ? 'station' : 'player') : 'controller';
				}
			}
		}
		this.enforceSelfRow();
		this.patchPlayback(snap.playback);
		this.enrichRemoteCurrent();
		// A throwing consumer (player adoption) must never propagate into
		// registration or snapshot handling and cost us our identity.
		try {
			if (!this.station) this.onPlaybackApplied?.(this.playback);
		} catch {
			// Adoption is retried by the next snapshot/reconcile.
		}
		this.receivedAtMs = Date.now();
		if (!this.receivedAtMs) this.receivedAtMs = Date.now();
		this.startTick();
		if (identityLost) this.noteIdentityLost();
	}

	/**
	 * Our own row is thisDevice by local identity, whatever a snapshot's
	 * "you" said. A you-less snapshot (lost client record, a bare fetch
	 * during boot) must never demote this device for every surface; the
	 * heal that re-registers follows separately.
	 */
	private enforceSelfRow(): void {
		if (!this.deviceId) return;
		for (const row of this.devices) row.thisDevice = row.id === this.deviceId;
	}

	private activeDeviceOf(snap: DevicesSnapshot): string {
		return snap.devices.find((d) => d.isActivePlayer)?.id ?? '';
	}

	private patchDevices(incoming: DeviceRow[], presenceOnly: boolean): void {
		const byId = new Map(this.devices.map((d) => [d.id, d]));
		const next: DeviceRow[] = [];
		for (const row of incoming) {
			const existing = byId.get(row.id);
			if (existing) {
				if (presenceOnly) {
					existing.online = row.online;
					existing.lastSeenAt = row.lastSeenAt;
					existing.mode = row.mode;
					existing.blocked = row.blocked;
					existing.isActivePlayer = row.isActivePlayer;
					existing.capabilities.supportsStation = row.capabilities.supportsStation;
				} else {
					const caps = existing.capabilities;
					Object.assign(existing, row);
					Object.assign(caps, row.capabilities);
					existing.capabilities = caps;
				}
				next.push(existing);
				byId.delete(row.id);
			} else {
				next.push({ ...row, capabilities: { ...row.capabilities } });
			}
		}
		next.sort(compareDevices);
		// Patch the array in place where possible so keyed rows keep identity.
		this.devices.length = 0;
		this.devices.push(...next);
	}

	private clearEnrichRetry(): void {
		if (this.enrichRetry !== null) clearTimeout(this.enrichRetry);
		this.enrichRetry = null;
		this.enrichAttempts = 0;
	}

	private applyRemoteTrack(track: Track): void {
		this.remoteTrack = track;
		// An album-less song falls back to its track id: the art route resolves
		// a track to its own primary image (404 when it has none).
		this.remoteArtUrl = `/api/v1/art/${track.album?.id ?? track.id}?w=320`;
	}

	/**
	 * Fetch the full song for the remote current entry: the cover, the blended
	 * background and the heart all hang on it, and the queue entries carry only
	 * strings. A failed read is retried (a device switch is exactly when the
	 * connection is busy) instead of being remembered as done, so a lost
	 * request can never leave a controller without its cover until the next
	 * song. A song fetched before is reused without a request.
	 */
	private enrichRemoteCurrent(): void {
		if (!this.remoteLive) {
			if (this.enrichedFor !== null) {
				this.enrichedFor = null;
				this.remoteTrack = null;
				this.remoteArtUrl = null;
			}
			this.clearEnrichRetry();
			return;
		}
		const pb = this.playback;
		const current = pb && pb.currentIndex >= 0 ? pb.queue[pb.currentIndex] : undefined;
		if (!current) {
			if (this.enrichedFor !== null) {
				this.enrichedFor = null;
				this.remoteTrack = null;
				this.remoteArtUrl = null;
			}
			this.clearEnrichRetry();
			return;
		}
		const trackId = current.trackId;
		// Fetched (or being fetched) for this song: nothing to do. A failed
		// attempt clears `enrichedFor`, so the next snapshot or the retry timer
		// comes back here.
		if (trackId === this.enrichedFor) return;
		if (this.remoteTrack && this.remoteTrack.id !== trackId) {
			this.remoteTrack = null;
			this.remoteArtUrl = null;
		}
		if (this.enrichTarget !== trackId) {
			this.clearEnrichRetry();
			this.enrichTarget = trackId;
		}
		const known = this.trackMemo.get(trackId);
		if (known) {
			this.enrichedFor = trackId;
			this.applyRemoteTrack(known);
			return;
		}
		this.enrichedFor = trackId;
		void request<Track>(`/tracks/${encodeURIComponent(trackId)}`)
			.then((track) => {
				this.trackMemo.delete(trackId);
				this.trackMemo.set(trackId, track);
				while (this.trackMemo.size > 12) {
					const oldest = this.trackMemo.keys().next().value;
					if (oldest === undefined) break;
					this.trackMemo.delete(oldest);
				}
				this.clearEnrichRetry();
				if (this.enrichedFor !== trackId) return;
				this.applyRemoteTrack(track);
			})
			.catch(() => {
				if (this.enrichedFor !== trackId) return;
				// Not done: forget it so a snapshot can try again, and try on a
				// short backoff meanwhile (thin entry strings still render).
				this.enrichedFor = null;
				if (this.enrichRetry !== null || this.enrichAttempts >= 5) return;
				const wait = [800, 2000, 5000, 12000, 25000][this.enrichAttempts] ?? 25000;
				this.enrichAttempts += 1;
				this.enrichRetry = setTimeout(() => {
					this.enrichRetry = null;
					this.enrichRemoteCurrent();
				}, wait);
			});
	}

	private patchPlayback(incoming: DevicePlayback | null): void {
		if (!incoming) {
			this.playback = null;
			return;
		}
		const current = this.playback;
		const queue: DeviceQueueEntry[] = incoming.queue.map((entry) => {
			const existing = current?.queue.find((e) => e.entryId === entry.entryId);
			if (existing) {
				Object.assign(existing, entry);
				return existing;
			}
			return { ...entry };
		});
		this.playback = { ...incoming, queue };
	}

	// ---- commands --------------------------------------------------------

	private async handleCommand(cmd: DeviceCommand): Promise<void> {
		if (cmd.kind === 'transfer') handoffMark('transfer.command');
		if (!this.deduper.tryApply(cmd.commandId)) return;
		if (cmd.kind === 'transfer_abort' && this.stationAttempt?.command.commandId === cmd.payload.commandId) {
			this.clearStationAttempt();
			return;
		}
		if (cmd.kind === 'fence' && this.stationLeaseEpoch && cmd.epoch > this.stationLeaseEpoch) {
			this.stopStationLease();
		}
		if (cmd.kind === 'transfer' && 'station' in cmd.payload) {
			const intent = normalizeStationIntent(cmd.payload.station);
			if (intent) this.startStationTransfer(cmd, intent);
			return;
		}
		if (cmd.kind !== 'transfer' && cmd.kind !== 'fence' && cmd.baseEpoch !== 0 && cmd.baseEpoch < this.epoch) {
			return; // stale epoch: never execute late (I2)
		}
		if (!this.onCommand) return;
		try {
			const outcome = await this.onCommand(cmd);
			// The player's state report settles the command server-side; when
			// this device issued it to itself there is no other listener.
			if (cmd.issuedByDeviceId === this.deviceId) {
				this.settle(cmd.commandId, { status: outcome.status, revision: this.revision, reason: outcome.reason ?? null });
			}
		} catch {
			this.settle(cmd.commandId, { status: 'failed', revision: null, reason: 'target_error' });
		}
	}

	private settle(commandId: string, outcome: { status: DeviceCommandStatus; revision?: number | null; reason?: string | null }): void {
		const pending = this.pending.get(commandId);
		if (!pending) return;
		this.pending.delete(commandId);
		if (pending.timer) clearTimeout(pending.timer);
		if (this.optimistic?.commandId === commandId) this.optimistic = null;
		if (pending.kind === 'transfer') handoffMark('transfer.settled');
		pending.resolve({ status: outcome.status, reason: outcome.reason ?? null });
		if (outcome.status === 'applied') {
			this.clearNoticeIf('Switching to ');
		} else if (outcome.status !== 'pending') {
			this.showNotice(this.failureText(pending.kind, pending.targetDeviceId, outcome));
		}
	}

	private failureText(kind: string, targetDeviceId: string, outcome: { status: DeviceCommandStatus; reason?: string | null }): string {
		const target = this.devices.find((d) => d.id === targetDeviceId);
		const name = target?.name ?? 'that device';
		if (outcome.status === 'blocked') return `Tap Play on ${name}`;
		if (outcome.reason === 'device_away') return `${name} is away`;
		if (outcome.reason === 'device_in_party') return `${name} is in a room`;
		if (outcome.reason === 'unsupported_on_device') return `Volume isn't available on ${name}`;
		if (outcome.reason === 'station_unavailable') return `Live Radio isn't available on ${name}`;
		const verb = kind === 'pause' ? 'pause' : kind === 'next' ? 'skip' : kind === 'seek' ? 'seek' : 'control';
		return `Couldn't ${verb} ${name}`;
	}

	showNotice(text: string, timeoutMs = 6000): void {
		this.notice = text;
		if (this.noticeTimer) clearTimeout(this.noticeTimer);
		this.noticeTimer = setTimeout(() => {
			this.notice = null;
			this.noticeTimer = null;
		}, timeoutMs);
	}

	private clearNoticeIf(prefix: string): void {
		if (!this.notice?.startsWith(prefix)) return;
		this.notice = null;
		if (this.noticeTimer) {
			clearTimeout(this.noticeTimer);
			this.noticeTimer = null;
		}
	}

	private waitFor(commandId: string, kind: string, targetDeviceId: string, timeoutMs: number, baseRevision: number): Promise<DeviceCommandOutcome> {
		return new Promise((resolve) => {
			const timer = setTimeout(() => {
				this.pending.delete(commandId);
				if (this.optimistic?.commandId === commandId) this.optimistic = null;
				// One status read as the fallback; SSE is the primary path.
				void apiCommandStatus(commandId)
					.then((outcome) => {
						if (outcome && outcome.status !== 'pending') {
							resolve({ status: outcome.status, reason: outcome.reason });
							if (outcome.status !== 'applied') this.showNotice(this.failureText(kind, targetDeviceId, outcome));
						} else {
							this.showNotice(`Couldn't ${kind === 'pause' ? 'pause' : 'control'} ${this.devices.find((d) => d.id === targetDeviceId)?.name ?? 'that device'}`);
							resolve({ status: 'failed', reason: 'timeout' });
						}
					})
					.catch(() => {
						this.showNotice('Command timed out');
						resolve({ status: 'failed', reason: 'timeout' });
					});
			}, timeoutMs);
			this.pending.set(commandId, { commandId, kind, targetDeviceId, baseRevision, resolve, timer });
		});
	}

	async dispatch(
		kind: DeviceCommand['kind'],
		payload: Record<string, unknown> = {},
		opts: { targetDeviceId?: string; timeoutMs?: number; optimistic?: { playing?: boolean; positionMs?: number }; retried?: boolean } = {}
	): Promise<DeviceCommandOutcome> {
		if (!this.canControl || !this.deviceId) return { status: 'failed', reason: 'unavailable' };
		if (this.station && kind !== 'set_volume') return { status: 'failed', reason: 'station_selected' };
		const targetDeviceId = opts.targetDeviceId ?? this.activeDeviceId;
		if (!targetDeviceId) return { status: 'failed', reason: 'no_active_device' };
		const target = this.devices.find((d) => d.id === targetDeviceId);
		if (target && !isControllable(target)) {
			this.showNotice(target.mode === 'party' ? `${target.name} is in a room` : `${target.name} is away`);
			return { status: 'failed', reason: target.mode === 'party' ? 'device_in_party' : 'device_away' };
		}
		// Coalesce pending seek/volume per target: settle the older one.
		if (kind === 'seek' || kind === 'set_volume') {
			for (const pending of [...this.pending.values()]) {
				if (pending.kind === kind && pending.targetDeviceId === targetDeviceId) {
					this.settle(pending.commandId, { status: 'superseded', revision: this.revision });
				}
			}
		}
		const commandId = `cmd_${crypto.randomUUID()}`;
		const baseRevision = this.revision;
		if (opts.optimistic) {
			this.optimistic = { ...opts.optimistic, commandId, baseRevision };
		}
		try {
			const sent = await apiCommand(
				{ commandId, kind, targetDeviceId, baseEpoch: this.epoch, baseRevision, payload },
				session.csrf
			);
			if (sent.status !== 'pending') {
				if (this.optimistic?.commandId === commandId) this.optimistic = null;
				return { status: sent.status };
			}
		} catch (error) {
			if (this.optimistic?.commandId === commandId) this.optimistic = null;
			if (error instanceof ApiError && error.code === 'stale_epoch') {
				void this.fetchSnapshot();
				return { status: 'rejected', reason: 'stale_epoch' };
			}
			if (
				error instanceof ApiError &&
				error.code === 'conflict' &&
				!opts.retried &&
				(kind.startsWith('queue_') || kind.startsWith('set_'))
			) {
				// Strict-revision queue/flag edits: refetch and retry once
				// with the fresh revision under a new commandId.
				await this.fetchSnapshot();
				return this.dispatch(kind, payload, { ...opts, retried: true });
			}
			this.showNotice(this.failureText(kind, targetDeviceId, {
				status: 'failed',
				reason: error instanceof ApiError ? error.code : null
			}));
			return { status: 'failed', reason: error instanceof ApiError ? error.code : 'network' };
		}
		const outcome = await this.waitFor(
			commandId,
			kind,
			targetDeviceId,
			opts.timeoutMs ?? COMMAND_TIMEOUT_MS,
			baseRevision
		);
		// Strict-revision edits (queue_*/set_*): the applied command bumped
		// the server revision, and the revision frame's refetch is async —
		// a caller looping sequential edits (replace-upcoming) would race
		// it, capture a revision one behind, conflict, and retry every
		// single command (the production queue_add burst: applied +
		// rejected pairs). Land the fresh revision before resolving so
		// the next sequential dispatch starts current.
		if (
			outcome.status === 'applied' &&
			(kind.startsWith('queue_') || kind.startsWith('set_'))
		) {
			await this.fetchSnapshot();
		}
		return outcome;
	}

	async transferTo(targetDeviceId: string): Promise<DeviceCommandOutcome> {
		handoffMark('transfer.tap');
		if (!this.canControl) return { status: 'failed', reason: 'unavailable' };
		const target = this.devices.find((d) => d.id === targetDeviceId);
		if (target && !this.isControllable(target)) {
			const reason = target.mode === 'party' ? 'device_in_party' : target.online ? 'station_unavailable' : 'device_away';
			this.showNotice(this.failureText('transfer', targetDeviceId, { status: 'failed', reason }));
			return { status: 'failed', reason };
		}
		const commandId = `cmd_${crypto.randomUUID()}`;
		// Immediate optimistic line in the sheet/strip (the reserved notice
		// line, so nothing shifts): it resolves to the real state on settle,
		// to "Tap Play on …" when blocked, or to a clear failure.
		this.showNotice(`Switching to ${target?.name ?? 'that device'}…`, 30_000);
		const waiting = this.waitFor(commandId, 'transfer', targetDeviceId, TRANSFER_TIMEOUT_MS, this.revision);
		try {
			handoffMark('transfer.request');
			const sent = await apiTransfer(
				{
					commandId,
					targetDeviceId,
					baseEpoch: this.epoch,
					baseRevision: this.revision,
					play: this.station?.playing ?? this.playback?.playing ?? false
				},
				session.csrf
			);
			handoffMark('transfer.accepted');
			if (sent.status !== 'pending') this.settle(commandId, { status: sent.status });
			else if (this.station) void this.fetchSnapshot();
		} catch (error) {
			this.settle(commandId, { status: 'failed', reason: error instanceof ApiError ? error.code : 'network' });
			this.showNotice(`Couldn't play on ${target?.name ?? 'that device'}`);
		}
		return waiting;
	}

	bindStation(host: StationDeviceHost): void {
		this.stationHost = host;
		void this.heartbeat(true);
	}

	/** Claim on an explicit listen action, before starting local station audio. */
	async selectStation(): Promise<boolean> {
		const clientId = this.clientId;
		const account = this.startedFor;
		const csrf = session.csrf;
		if (!clientId || !this.canControl || !this.stationHost?.available() || this.provider?.mode() === 'party') {
			return false;
		}
		if (this.isStationHere && this.stationLeaseEpoch === this.epoch) return true;
		if (this.stationAttempt) return false; // the station button should retry that attempt instead
		if (!this.me?.capabilities.supportsStation) await this.heartbeat(true);
		if (this.aborted || account !== this.startedFor || clientId !== this.clientId) return false;
		try {
			const snap = await apiClaim({
				clientId, mode: 'adopt', baseEpoch: this.epoch, station: { kind: 'station', playing: false }
			}, csrf);
			if (!snap?.station || snap.activeClientId !== clientId ||
				this.aborted || account !== this.startedFor || clientId !== this.clientId) return false;
			this.applySnapshot(snap);
			if (!this.isStationHere || this.epoch !== snap.epoch) return false;
			this.stationLeaseEpoch = snap.epoch;
			this.stationDesiredPlaying = false;
			return true;
		} catch {
			void this.fetchSnapshot();
			return false;
		}
	}

	reportStationPlaying(playing: boolean): Promise<boolean> {
		const epoch = this.stationLeaseEpoch;
		const clientId = this.clientId;
		const csrf = session.csrf;
		if (!epoch || !clientId || !this.isStationHere) return Promise.resolve(false);
		this.stationDesiredPlaying = playing;
		const report = this.stationReport.then(async () => {
			if (this.stationLeaseEpoch !== epoch || this.clientId !== clientId || this.aborted) return false;
			try {
				return await apiStationState({
					clientId, epoch, station: { kind: 'station', playing }, audible: playing
				}, csrf) === epoch;
			} catch {
				void this.fetchSnapshot();
				return false;
			}
		});
		this.stationReport = report;
		return report;
	}

	private stopStationLease(): void {
		if (!this.stationLeaseEpoch) return;
		this.stationLeaseEpoch = 0;
		this.stationDesiredPlaying = false;
		this.stationHost?.stop();
	}

	private clearStationAttempt(committed = false): void {
		const attempt = this.stationAttempt;
		if (!attempt) return;
		this.stationAttempt = null;
		this.stationNeedsGesture = false;
		clearTimeout(attempt.timer);
		if (!committed) attempt.abort.abort();
	}

	private startStationTransfer(command: DeviceCommand, intent: StationListenIntent): void {
		if (command.targetDeviceId !== this.deviceId || command.epoch !== command.baseEpoch + 1 ||
			command.baseEpoch < this.epoch || !this.clientId) return;
		const timeout = Date.parse(command.expiresAt) - Date.now() - this.serverClockOffset;
		if (!Number.isFinite(timeout) || timeout <= 0) return;
		this.clearStationAttempt();
		const attempt: StationAttempt = {
			command, intent, abort: new AbortController(),
			timer: setTimeout(() => {
				if (this.stationAttempt === attempt) this.clearStationAttempt();
			}, Math.min(timeout, TRANSFER_TIMEOUT_MS))
		};
		this.stationAttempt = attempt;
		void this.prepareStationTransfer(attempt);
	}

	/** Call directly in the target's user gesture after autoplay was blocked. */
	retryStationTransfer(): Promise<boolean> {
		const attempt = this.stationAttempt;
		if (!attempt || !this.stationNeedsGesture) return Promise.resolve(false);
		this.stationNeedsGesture = false;
		return this.prepareStationTransfer(attempt);
	}

	private async prepareStationTransfer(attempt: StationAttempt): Promise<boolean> {
		const { command, intent, abort } = attempt;
		const clientId = this.clientId;
		const csrf = session.csrf;
		if (!clientId) return false;
		let status: 'ready' | 'blocked' | 'failed' = 'failed';
		try {
			if (Date.now() + this.serverClockOffset < Date.parse(command.expiresAt) &&
				this.stationHost?.available() && this.provider?.mode() !== 'party') {
				status = await this.stationHost.prepare(intent.playing, abort.signal);
			}
		} catch {
			// The adapter may throw on negotiation or audio failure.
		}
		if (this.stationAttempt !== attempt || this.clientId !== clientId) return false;
		if (status !== 'ready') {
			try {
				await apiCommandResult({ clientId, commandId: command.commandId, status, epoch: command.epoch }, csrf);
			} catch {
				this.clearStationAttemptIfCurrent(attempt);
				return false;
			}
			if (this.stationAttempt === attempt && status === 'blocked') this.stationNeedsGesture = true;
			else this.clearStationAttemptIfCurrent(attempt);
			return false;
		}
		let acknowledged = false;
		try {
			acknowledged = await apiStationState({
				clientId, epoch: command.epoch, station: intent, audible: intent.playing,
				appliedCommandId: command.commandId
			}, csrf, abort.signal) === command.epoch;
		} catch {
			// A lost proof response may still have promoted this target.
			if (this.stationAttempt === attempt) await this.fetchSnapshot();
		}
		if (this.stationAttempt !== attempt || this.clientId !== clientId) return false;
		const ownsEpoch = this.isStationHere && this.epoch === command.epoch;
		if (!ownsEpoch && (!acknowledged || this.epoch !== command.baseEpoch)) {
			this.clearStationAttempt();
			return false;
		}
		this.stationLeaseEpoch = command.epoch;
		this.stationDesiredPlaying = intent.playing;
		this.clearStationAttempt(true);
		void this.fetchSnapshot();
		return true;
	}

	private clearStationAttemptIfCurrent(attempt: StationAttempt): void {
		if (this.stationAttempt === attempt) this.clearStationAttempt();
	}

	async claim(body: ClaimBody): Promise<boolean> {
		if (!this.available) return true;
		try {
			const snap = await apiClaim({ clientId: this.clientId ?? undefined, ...body }, session.csrf);
			if (snap) {
				this.applySnapshot(snap);
				this.holdingEpoch = snap.epoch;
				return true;
			}
			await this.fetchSnapshot();
			return this.holdingEpoch === this.epoch || this.isPlayer;
		} catch (error) {
			if (error instanceof ApiError && error.code === 'stale_epoch') {
				await this.fetchSnapshot();
				return false;
			}
			if (error instanceof ApiError && error.status === 404) {
				// The server lost this tab's client record: heal by
				// re-registering, then claim once against the restored
				// identity. Devices must never be disabled by this.
				this.noteIdentityLost();
				if (this.healPromise) {
					try {
						await this.healPromise;
					} catch {
						// Fall through to the snapshot check below.
					}
				}
				if (this.identityState === 'live' && this.clientId) {
					try {
						const snap = await apiClaim(
							{ clientId: this.clientId ?? undefined, ...body },
							session.csrf
						);
						if (snap) {
							this.applySnapshot(snap);
							this.holdingEpoch = snap.epoch;
							return true;
						}
					} catch {
						// Fall through to the snapshot check below.
					}
				}
				await this.fetchSnapshot();
				return this.holdingEpoch === this.epoch || this.isPlayer;
			}
			if (error instanceof ApiError && error.status === 401) this.refreshAuthThrottled();
			// Older servers without claim: local playback proceeds untouched.
			return true;
		}
	}

	adoptEpoch(epoch: number): void {
		if (epoch > 0) {
			this.holdingEpoch = epoch;
			this.pendingTransferEpoch = epoch;
		}
	}

	/**
	 * Report this player's state. Resolves true only when the server
	 * acknowledged the report, so the player can tell a synced change from
	 * one still only in its local persist (see the adoption freshness rule).
	 * `keepalive` carries the request across page unload for pagehide flushes
	 * (single attempt: the page is going away).
	 *
	 * A failed report is retried here — the same report object, idempotent by
	 * generation — with bounded backoff (0.5 s, 1.5 s, 4 s, 10 s) for
	 * transport failures, timeouts and 5xx only; a stale epoch or other 4xx
	 * is a contract answer and is never retried. A newer generation cancels
	 * the older loop. After the last attempt the player's reconciliation
	 * (heartbeat / drift / reconnect) owns healing. Reports without a
	 * generation (drift corrections) are single-attempt.
	 */
	async reportState(
		report: StateReport,
		opts: { keepalive?: boolean; generation?: number } = {}
	): Promise<boolean> {
		if (!this.available || !this.deviceId || this.station) return false;
		const holds = report.epoch === this.holdingEpoch && report.epoch > 0;
		const active = this.activeDeviceId === this.deviceId;
		const transferring = this.pendingTransferEpoch === report.epoch && report.epoch > 0;
		if (!holds && !active && !transferring) return false;
		const generation = opts.generation ?? 0;
		if (generation > 0) {
			if (generation < this.latestStateGeneration) return false;
			this.latestStateGeneration = Math.max(this.latestStateGeneration, generation);
			if (this.stateRetry && this.stateRetry.generation !== generation) {
				this.stateRetry.cancelled = true;
				this.stateRetry.wake?.();
			}
		}
		const token =
			generation > 0 && !opts.keepalive
				? { generation, cancelled: false, wake: null as (() => void) | null }
				: null;
		if (token) this.stateRetry = token;
		try {
			let attempt = 0;
			for (;;) {
				if (token?.cancelled || this.aborted) return false;
				if (generation > 0 && generation < this.latestStateGeneration) return false;
				try {
					const snap = await apiState(report, session.csrf, opts);
					if (snap) this.applySnapshot(snap);
					return true;
				} catch (error) {
					if (error instanceof ApiError && error.code === 'stale_epoch') {
						await this.fetchSnapshot();
						return false;
					}
					if (error instanceof ApiError && error.status === 404) this.noteIdentityLost();
					else if (error instanceof ApiError && error.status === 401)
						this.refreshAuthThrottled();
					const failure =
						error instanceof ApiError
							? { status: error.status, code: error.code }
							: { status: 0, code: 'network' };
					if (
						!token ||
						attempt >= STATE_REPORT_RETRY_DELAYS_MS.length ||
						!isRetryableStateFailure(failure)
					) {
						return false;
					}
					const delay = stateRetryDelayMs(attempt);
					attempt += 1;
					await this.sleepStateRetry(delay, token);
				}
			}
		} finally {
			if (token && this.stateRetry === token) this.stateRetry = null;
		}
	}

	/** Settle a volume command by command-result so the server learns the value. */
	async reportVolume(commandId: string, status: 'applied' | 'unsupported', volume0to100: number | null): Promise<void> {
		if (!this.available || !this.clientId) return;
		try {
			await apiCommandResult(
				{
					clientId: this.clientId,
					commandId,
					status,
					epoch: this.holdingEpoch || this.epoch,
					volume0to100,
					audible: this.provider?.audible() ?? false
				},
				session.csrf
			);
		} catch {
			// The state report in the command finally-block still settles it.
		}
	}

	async cancelTransfer(commandId: string): Promise<void> {
		if (!this.canControl) return;
		try {
			await apiCancelTransfer(commandId, session.csrf);
			this.pendingTransfer = null;
			void this.fetchSnapshot();
		} catch {
			this.showNotice("Couldn't cancel that transfer");
		}
	}

	// ---- picker / settings ------------------------------------------------

	openPicker(trigger?: HTMLElement | null): void {
		this.pickerTrigger = trigger ?? (typeof document !== 'undefined' ? (document.activeElement as HTMLElement | null) : null);
		this.pickerOpen = true;
		this.tick += 1;
		void this.fetchSnapshot();
	}

	closePicker(): void {
		this.pickerOpen = false;
		const trigger = this.pickerTrigger;
		this.pickerTrigger = null;
		trigger?.focus?.({ preventScroll: true });
	}

	async forget(deviceId: string): Promise<boolean> {
		if (!this.canControl) return false;
		// This device can never forget itself: the server refuses it too,
		// and a forgotten-own-row would strand this tab without identity.
		if (deviceId === this.deviceId) {
			this.showNotice("This device can't be removed here.");
			return false;
		}
		try {
			await apiForget(deviceId, session.csrf);
			this.devices = this.devices.filter((d) => d.id !== deviceId);
			void this.fetchSnapshot();
			return true;
		} catch (error) {
			this.showNotice(
				error instanceof ApiError && error.status === 403
					? "This device can't be removed here."
					: "Couldn't remove that device"
			);
			return false;
		}
	}
}

export const devices = new DevicesStore();
