import { ApiError, request } from '#lib/api/client.ts';
import type {
	HomeContinue,
	PlaybackStartRequest,
	PlaybackStartResponse,
	RecommendationItem,
	RecommendationResponse,
	Track
} from '#lib/api/types.ts';
import { preloadArt, resolveMediaArtwork } from '#lib/art/cache.ts';
import { detectAudioFormats } from '#lib/audio/formats.ts';
import { downloads } from '#lib/downloads/manager.svelte.ts';
import { broadcast } from '#lib/state/broadcast.ts';
import { stopStationPlayback } from '#lib/radio/index.ts';
import { getPartyPlaybackBridge } from '#lib/state/party-bridge.ts';
import { network } from '#lib/state/network.svelte.ts';
import {
	canAdvanceQueue,
	clampVolume,
	defaultPlayContext,
	ensureEntryId,
	findStableQueueIndex,
	isRepeatMode,
	nextRepeatMode,
	sanitizePlayContext,
	sanitizeStoredQueue,
	shuffleUpcoming,
	upcomingMatches,
	type PlayContext,
	type QueueItem,
	type RepeatMode,
	type TrackSource
} from '#lib/state/queue-order.ts';
import { favorites } from '#lib/state/favorites.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';
import {
	devices,
	type DeviceCommandOutcome
} from '#lib/devices/store.svelte.ts';
import type {
	DeviceCommand,
	DeviceMode,
	DevicePlayback,
	DeviceQueueEntry,
	StateReport
} from '#lib/devices/api.ts';
import {
	deviceReconcileDecision,
	deviceStateMismatch,
	handoffMark,
	leadCompensatedPositionMs,
	playbackAdoptionDecision,
	projectedAtReceiptMs,
	queueSignature,
	updatedLeadMs
} from '#lib/devices/state.ts';
import { normalizePlayback } from '#lib/devices/api.ts';

export type { PlayContext, QueueItem, RepeatMode, TrackSource } from '#lib/state/queue-order.ts';

/**
 * The shared audio element handed to another owner. While a lease is held the
 * personal player is suspended: its element listeners, media-session handlers,
 * reports, history, stall recovery, warmups, and queue advance stay inert.
 */
export interface PlayerAudioLease {
	readonly audio: HTMLAudioElement;
	/** Commit a deferred lease so it owns the element; no-op for an active lease. */
	activate(): boolean;
	/** Drop a deferred lease without disturbing current playback. */
	cancel(): void;
	release(): void;
}

/** A negotiated personal playback start that can be committed after a lease ends. */
export interface PersonalHandoff {
	commit(options: { playing: boolean }): void;
	cancel(): void;
}

type AudioLeaseOwner = { mode: 'party' | 'station'; token: symbol };

type PlaybackErrorKind =
	| 'unsupported'
	| 'not_found'
	| 'session'
	| 'offline'
	| 'network'
	| 'replaced'
	| 'unavailable'
	| 'queue_unavailable'
	| 'recommendations'
	| 'resume'
	| 'generic';

interface StartAttempt {
	trackId: string;
	requestId: string;
	generation: number;
	controller: AbortController;
}

interface UpcomingPreparation {
	accountKey: string;
	item: QueueItem;
	controller: AbortController;
	timer: ReturnType<typeof setTimeout> | null;
	track?: Track;
}

type StreamProbe = 'valid' | 'invalid' | 'unknown';
type RecoveryReason = 'stall' | 'decoder' | 'network' | 'unknown';

const SEEK_FLUSH_MS = 200;
const AUTOPLAY_KEY = 'music.autoplayContinuation';
const SHUFFLE_KEY = 'music.shuffle';
const REPEAT_KEY = 'music.repeat';
const VOLUME_KEY = 'music.volume';
const MUTED_KEY = 'music.muted';
const VOLUME_BEFORE_MUTE_KEY = 'music.volumeBeforeMute';
const PROGRESSIVE_STARTUP_GRACE_MS = 20_000;
const STALL_RECOVERY_MS = 6_000;
const STALL_HEALTHY_PROGRESS_MS = 5_000;
/** Controllers extrapolate; the playing device corrects the anchor past this. */
const DEVICE_DRIFT_MS = 750;
const DEVICE_DRIFT_CHECK_MS = 5_000;
const MAX_STALL_RECOVERIES = 2;
const PROGRESSIVE_SEEK_MS = 300;

function enablePlaybackAudioSession(): void {
	if (typeof navigator === 'undefined') return;
	const audioSession = (
		navigator as Navigator & { audioSession?: { type?: string } }
	).audioSession;
	if (!audioSession) return;
	try {
		audioSession.type = 'playback';
	} catch {
		// Older or restricted browsers may expose a read-only stub.
	}
}

export { detectAudioFormats };

interface StoredQueue {
	items: QueueItem[];
	index: number;
	positionMs: number;
	trackEnded?: boolean;
	context?: PlayContext | null;
	updatedAt: string;
}

interface HistoryEvent {
	eventId: string;
	trackId: string;
	albumId: string | null;
	artistId: string | null;
	event: 'start' | 'complete' | 'skip';
	positionMs: number;
	source: TrackSource;
	at: string;
	/** Server-minted segment for one continuous listen across devices. */
	historySegmentId?: string | null;
}

/**
 * The cover for a song: its album's art when it has an album, otherwise the
 * track id itself. The server's art route resolves a track id to the track's
 * own primary image (or its album's when it has one) and 404s when the track
 * has neither, so an album-less song still gets a cover attempt instead of
 * an empty slot. One helper for the queue item, the mini player, Now Playing
 * and track rows, so they cannot disagree.
 */
export function trackArtUrl(albumId: string | null, trackId?: string | null): string | null {
	const id = albumId ?? trackId ?? null;
	return id ? `/api/v1/art/${id}?w=320` : null;
}

/**
 * Downloaded queue items carry a thin song built from the local manifest:
 * just enough for the heart (and the credits) to render at all, offline
 * included — `favorite` is the last state this device saw until the full read.
 * Online, `enrichItemArt` replaces it with the full server read — including
 * the real favorite state — in place. This set remembers which downloaded
 * songs have had that full read this session, so enrichment runs once per
 * song and again after a reload.
 */
const enrichedDownloadTracks = new Set<string>();

function downloadedQueueTrack(
	known: Pick<Track, 'id' | 'title' | 'artist' | 'album' | 'durationMs'>,
	disc: number,
	no: number
): Track {
	enrichedDownloadTracks.delete(known.id);
	return {
		id: known.id,
		title: known.title,
		artist: known.artist,
		album: known.album,
		discNumber: disc,
		trackNumber: no,
		durationMs: known.durationMs,
		genres: [],
		favorite: favorites.knownLiked(known.id),
		played: false,
		playCount: 0,
		lastPlayedAt: null,
		addedAt: null
	};
}

function needsTrackEnrich(item: QueueItem): boolean {
	if (!item.track) return true;
	return item.source === 'download' && !enrichedDownloadTracks.has(item.id);
}

export function queueItemFromTrack(track: Track, source: TrackSource): QueueItem {
	return {
		entryId: `ent_${crypto.randomUUID()}`,
		id: track.id,
		title: track.title,
		subtitle: [track.artist?.name, track.album?.title].filter(Boolean).join(' · ') || 'Song',
		artUrl: trackArtUrl(track.album?.id ?? null, track.id),
		durationMs: track.durationMs,
		artistId: track.artist?.id ?? null,
		albumId: track.album?.id ?? null,
		track,
		source,
		disc: track.discNumber,
		no: track.trackNumber
	};
}

export function queueItemFromRecommendation(
	item: RecommendationItem,
	source: TrackSource = 'queue'
): QueueItem {
	return {
		entryId: `ent_${crypto.randomUUID()}`,
		id: item.id,
		title: item.title,
		subtitle: item.subtitle,
		artUrl: item.artUrl,
		// Included only when the request asked for tracks; otherwise the queue
		// total stays honest by omitting the duration (see formatUpNextSummary).
		durationMs: item.track?.durationMs ?? null,
		artistId: null,
		albumId: null,
		track: null,
		source
	};
}

function storageKey(accountKey: string): string {
	return `music.queue.${accountKey}`;
}

function historyKey(accountKey: string): string {
	return `music.history.${accountKey}`;
}

function historyEventPrefix(accountKey: string): string {
	return `${historyKey(accountKey)}.event.`;
}

function storedHistory(accountKey: string): HistoryEvent[] {
	const legacy = readJson<HistoryEvent[]>(historyKey(accountKey));
	const events = new Map<string, HistoryEvent>();
	for (const event of Array.isArray(legacy) ? legacy : []) {
		if (typeof event?.eventId === 'string' && typeof event.at === 'string') events.set(event.eventId, event);
	}
	try {
		const prefix = historyEventPrefix(accountKey);
		for (const key of Object.keys(localStorage)) {
			if (!key.startsWith(prefix)) continue;
			const event = readJson<HistoryEvent>(key);
			if (event && key === prefix + event.eventId && typeof event.at === 'string') {
				events.set(event.eventId, event);
			}
		}
	} catch {
		// History still works in memory when storage is unavailable.
	}
	return [...events.values()].sort((left, right) => left.at.localeCompare(right.at));
}

function removeStoredHistory(accountKey: string, uploaded?: HistoryEvent[]): void {
	try {
		const prefix = historyEventPrefix(accountKey);
		const key = historyKey(accountKey);
		if (!uploaded) {
			for (const name of Object.keys(localStorage)) {
				if (name.startsWith(prefix)) localStorage.removeItem(name);
			}
			localStorage.removeItem(key);
			return;
		}
		for (const event of uploaded) localStorage.removeItem(prefix + event.eventId);
		const legacy = readJson<HistoryEvent[]>(key);
		if (Array.isArray(legacy)) {
			const sent = new Set(uploaded.map((event) => event.eventId));
			const remaining = legacy.filter((event) => event && !sent.has(event.eventId));
			if (remaining.length) writeJson(key, remaining);
			else localStorage.removeItem(key);
		}
	} catch {
		// Replaying an acknowledged event is safe; the server deduplicates it.
	}
}

function readJson<T>(key: string): T | null {
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(key);
		return raw ? (JSON.parse(raw) as T) : null;
	} catch {
		return null;
	}
}

function writeJson(key: string, value: unknown): void {
	try {
		if (typeof localStorage !== 'undefined') localStorage.setItem(key, JSON.stringify(value));
	} catch {
		// Queue continuity is best effort if storage is full.
	}
}

function readAutoplayContinuation(): boolean {
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(AUTOPLAY_KEY);
		return raw === null ? true : raw === 'true';
	} catch {
		return true;
	}
}

function readStoredBoolean(key: string, fallback: boolean): boolean {
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(key);
		return raw === null ? fallback : raw === 'true';
	} catch {
		return fallback;
	}
}

function readStoredVolume(key: string, fallback: number): number {
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(key);
		if (raw === null || raw.trim() === '') return fallback;
		const value = Number(raw);
		return Number.isFinite(value) ? clampVolume(value) : fallback;
	} catch {
		return fallback;
	}
}

function readRepeatMode(): RepeatMode {
	try {
		const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(REPEAT_KEY);
		return isRepeatMode(raw) ? raw : 'off';
	} catch {
		return 'off';
	}
}

function writeStoredValue(key: string, value: string): void {
	try {
		if (typeof localStorage !== 'undefined') localStorage.setItem(key, value);
	} catch {
		// Device-local preferences still apply for this session.
	}
}

class PlayerStore {
	audio = $state<HTMLAudioElement | null>(null);
	queue = $state<QueueItem[]>([]);
	index = $state(-1);
	playing = $state(false);
	buffering = $state(false);
	userPaused = $state(true);
	positionMs = $state(0);
	durationMs = $state(0);
	error = $state<string | null>(null);
	errorDetail = $state<string | null>(null);
	errorKind = $state<PlaybackErrorKind | null>(null);
	notice = $state<string | null>(null);
	playSession = $state<PlaybackStartResponse | null>(null);
	autoplayContinuation = $state(readAutoplayContinuation());
	trackEnded = $state(false);
	/** Device-local queue preferences. They never travel with the account. */
	shuffle = $state(readStoredBoolean(SHUFFLE_KEY, false));
	repeat = $state<RepeatMode>(readRepeatMode());
	volume = $state(readStoredVolume(VOLUME_KEY, 1));
	muted = $state(readStoredBoolean(MUTED_KEY, false));
	volumeBeforeMute = $state(readStoredVolume(VOLUME_BEFORE_MUTE_KEY, 1));
	/** What the queue came from, for the Now Playing crumb. */
	playContext = $state<PlayContext | null>(null);
	bufferedEndMs = $state(0);

	private sequence = 0;
	private lastReportAt = 0;
	private reportInFlight = false;
	private reportQueued = false;
	private retryCount = 0;
	private stopInFlight: object | null = null;
	private continuing = $state(false);
	private ending: Promise<void> | null = null;
	private accountKey: string | null = null;
	private shuffleRestore: QueueItem[] | null = null;
	private pendingHistory: HistoryEvent[] = [];
	private historyUpload: { events: HistoryEvent[]; task: Promise<void> } | null = null;
	private upcoming: UpcomingPreparation | null = null;
	private bound = false;
	private leaseOwner = $state.raw<AudioLeaseOwner | null>(null);
	/** A party handoff waiting for its stream plan before taking the element. */
	private pendingLease: AudioLeaseOwner | null = null;
	private startAttempt: StartAttempt | null = null;
	private intentGeneration = 0;
	private similarRequest = 0;
	private seekTimer: ReturnType<typeof setTimeout> | null = null;
	private seekPending = false;
	private stallTimer: ReturnType<typeof setTimeout> | null = null;
	private streamHasPlayed = false;
	private stallRecoveries = 0;
	private recoveryPositionMs = -1;
	private recoveryInFlight = false;
	private playRequestId: string | null = null;
	private basePositionMs = 0;
	private decoderDowngradeAttempted = false;
	private preferCompatibleStream = false;
	private progressiveSeekTimer: ReturnType<typeof setTimeout> | null = null;
	private progressiveSeekPending = false;
	private progressiveSeekGeneration = 0;
	private progressiveReleased = false;
	private progressiveRelease: Promise<void> | null = null;
	// Devices ("Play on"): this client as a commanded local output.
	private deviceApplyingRemote = false;
	private deviceBlocked = $state(false);
	private deviceReportTimer: ReturnType<typeof setTimeout> | null = null;
	private lastDriftCheckAt = 0;
	private devicePendingApplied: string | null = null;
	private deviceReportHold = false;
	/** A server-applied upcoming replacement is dispatching its queue_add
	 * loop; a re-entrant call must not start a parallel loop (production
	 * burst: two loops, one revision, half the commands conflicted). */
	private upcomingReplacement = false;
	/** Persist/report generations for the adoption freshness rule: a persist
	 * generation ahead of the acknowledged report is unreported local state. */
	private devicePersistGeneration = 0;
	private deviceReportedGeneration = 0;
	/** Queue signature both sides last agreed on (claim/adoption/boot sync). */
	private deviceSyncedSignature = '';
	/** A snapshot adoption was deferred behind an unreported local change. */
	private deviceAdoptionDeferred = false;
	/** First snapshot after a restore still has to arbitrate by freshness. */
	private deviceBootPending = false;
	private deviceBootLocalUpdatedAtMs = 0;
	private deviceSuppressHistoryStart = 0;
	private deviceSupportsVolume: boolean | null = null;
	/** Handoff timeline tracing (performance marks only) while a start or
	 * resume that a test may be timing is in flight. */
	private handoffTrace = false;
	/** A state-report retry loop is in flight (reconciliation waits for it). */
	private deviceReportInFlight = false;
	/** Reconciliation bookkeeping: consecutive mismatching checks, the server
	 * revision they were seen against, and when that revision was first seen. */
	private deviceReconcileSeen = 0;
	private deviceReconcileRevision = -1;
	private deviceReconcileSinceMs = 0;
	private lastReconcileCheckAt = 0;
	private reconcileTimer: ReturnType<typeof setInterval> | null = null;
	/** Pre-negotiated paused plan for the current entry (see prewarm). */
	private pausedPrewarm: {
		trackId: string;
		entryId: string | null;
		positionMs: number;
		requestId: string;
		started: PlaybackStartResponse | null;
		token: number;
	} | null = null;
	private prewarmToken = 0;
	/** Playing-transfer ledger for the lead-latency sample. */
	private transferLedger: { commandId: string; receiptAt: number } | null = null;
	private deviceTransferCommandId: string | null = null;

	get current(): QueueItem | null {
		return this.index >= 0 ? (this.queue[this.index] ?? null) : null;
	}

	get hasTrack(): boolean {
		return this.current !== null;
	}

	get hasQueue(): boolean {
		return this.queue.length > 0;
	}

	/** True while Radio or a Party holds the shared audio element. */
	get leased(): boolean {
		return this.leaseOwner !== null;
	}
	/**
	 * True once the element is actually running, including the short window
	 * between audio.play() flipping paused and the async `play` event.
	 */
	get playbackActive(): boolean {
		if (this.leaseOwner) return false;
		return this.playing || Boolean(this.audio && !this.audio.paused && !this.audio.ended);
	}

	get leaseMode(): 'party' | 'station' | null {
		return this.leaseOwner?.mode ?? null;
	}

	get partyActive(): boolean {
		return Boolean(getPartyPlaybackBridge()?.active());
	}

	/**
	 * Personal play actions are blocked when Party owns playback without
	 * permission to replace the shared queue. With permission, the public
	 * player methods delegate to the shared queue instead.
	 */
	get lockedByParty(): boolean {
		const bridge = getPartyPlaybackBridge();
		if (bridge?.active()) return !bridge.canReplaceQueue();
		return this.leaseOwner?.mode === 'party';
	}

	/** Whether a queue-add action (single/multi) currently has somewhere to go. */
	get canAddToQueue(): boolean {
		const bridge = getPartyPlaybackBridge();
		if (bridge?.active()) return bridge.canAppendQueue();
		return !this.leaseOwner && !devices.remoteLive;
	}

	/** Personal queue edits and transport stay frozen under any lease. */
	get personalQueueLocked(): boolean {
		return this.leaseOwner !== null || devices.remoteLive;
	}

	get upNext(): QueueItem[] {
		return this.queue.slice(this.index + 1);
	}

	isQueueItemAvailable(item: QueueItem): boolean {
		return !item.unavailable && (
			(network.online && !session.offline) || Boolean(downloads.recordFor(item.id, item.renditionId))
		);
	}

	get canAdvanceQueue(): boolean {
		return canAdvanceQueue({
			hasTrack: this.hasTrack,
			upNext: this.upNext.length,
			autoplay: this.autoplayContinuation,
			online: network.online && !session.offline,
			repeat: this.repeat,
			queueLength: this.queue.length
		});
	}

	/** Fraction of the track the browser has buffered, for the seek strip. */
	get bufferedPercent(): number {
		if (this.playSession?.rangeSupported === false) return 0;
		if (!this.durationMs || this.bufferedEndMs <= this.positionMs) return 0;
		return Math.min(100, (this.bufferedEndMs / this.durationMs) * 100);
	}

	get queueEndText(): string {
		if (this.continuing) return 'Finding similar tracks…';
		if (this.repeat === 'all') return 'Repeating the queue.';
		if (this.repeat === 'one') return 'Repeating this track.';
		if (this.trackEnded) return 'Nothing else queued. Replay to listen again.';
		if (!this.autoplayContinuation) return 'Nothing else queued. Autoplay is off.';
		return 'Nothing else queued.';
	}

	get displayTitle(): string {
		return this.current?.title ?? 'Nothing playing';
	}

	get displaySubtitle(): string {
		return this.current?.subtitle ?? 'Choose a track';
	}

	get errorTitle(): string {
		switch (this.errorKind) {
			case 'unsupported':
				return "Can't play this track";
			case 'not_found':
				return "This track isn't available";
			case 'session':
				return 'Session expired';
			case 'offline':
				return 'Connect to listen';
			case 'network':
				return "Can't reach your server";
			case 'replaced':
				return 'Playback moved';
			case 'unavailable':
				return "This track isn't downloaded";
			case 'queue_unavailable':
				return 'Nothing here is downloaded';
			case 'recommendations':
				return "Couldn't load recommendations";
			case 'resume':
				return "Couldn't resume this track";
			default:
				return 'Playback stopped';
		}
	}

	get canRetry(): boolean {
		return Boolean(this.error) && this.current !== null && session.signedIn;
	}

	get statusText(): string {
		if (this.error) return this.errorTitle;
		if (this.buffering) return 'Buffering…';
		if (this.trackEnded) return 'Track ended';
		if (this.current && !this.playing) return 'Paused';
		if (this.current) return 'Playing';
		return 'Choose a track';
	}

	attach(audio: HTMLAudioElement): void {
		this.audio = audio;
		this.applyVolume();
		if (this.deviceSupportsVolume === null) {
			try {
				const probe = new Audio();
				probe.volume = 0.5;
				this.deviceSupportsVolume = Math.abs(probe.volume - 0.5) < 0.01;
			} catch {
				this.deviceSupportsVolume = false;
			}
		}
		this.bindDevices();
		this.startReconcileTimer();
		if (this.bound) return;
		this.bound = true;
		enablePlaybackAudioSession();
		audio.addEventListener('play', () => {
			if (this.leaseOwner) return;
			this.deviceBlocked = false;
			this.playing = true;
			this.userPaused = false;
			this.cancelStallRecovery();
			if (this.playSession?.rangeSupported === false && audio.readyState < audio.HAVE_FUTURE_DATA) {
				this.armStallRecovery();
			}
			this.clearFailure();
			if (!this.notice?.startsWith('Skipped ')) this.notice = null;
			this.syncMediaSession();
		});
		audio.addEventListener('pause', () => {
			if (this.leaseOwner) return;
			this.playing = false;
			this.cancelStallRecovery();
			if (!this.stopInFlight) void this.report(true);
			this.syncMediaSession();
		});
		audio.addEventListener('waiting', () => {
			if (this.leaseOwner) return;
			this.buffering = true;
			this.armStallRecovery();
		});
		audio.addEventListener('stalled', () => {
			if (this.leaseOwner) return;
			this.buffering = true;
			this.armStallRecovery();
		});
		audio.addEventListener('playing', () => {
			if (this.leaseOwner) return;
			if (this.handoffTrace) handoffMark('audio.playing');
			if (!audio.paused && this.transferLedger) {
				// First audible moment of a playing transfer: learn this
				// device's command-to-audible latency for the next handoff.
				this.recordLeadSample(Date.now() - this.transferLedger.receiptAt);
				this.transferLedger = null;
			}
			if (!audio.paused) this.streamHasPlayed = true;
			this.buffering = false;
			this.retryCount = 0;
			this.cancelStallRecovery();
			// Audio just resumed (a stall may have cost time): let the next
			// timeupdate compare against the server's projection at once.
			this.lastDriftCheckAt = 0;
			this.syncMediaSession();
		});
		audio.addEventListener('canplay', () => {
			if (this.leaseOwner) return;
			if (this.handoffTrace) handoffMark('audio.canplay');
			this.buffering = false;
		});
		audio.addEventListener('timeupdate', () => {
			if (this.leaseOwner) return;
			const base = this.playSession?.rangeSupported === false ? this.basePositionMs : 0;
			this.positionMs = Math.max(0, Math.round(base + audio.currentTime * 1000));
			if (!this.buffering && (this.streamHasPlayed || this.playSession?.rangeSupported !== false)) {
				this.cancelStallRecovery();
			}
			if (
				this.stallRecoveries > 0 &&
				this.playing &&
				!this.buffering &&
				this.recoveryPositionMs >= 0 &&
				this.positionMs > this.recoveryPositionMs + STALL_HEALTHY_PROGRESS_MS
			) {
				this.resetRecoveryCounters();
			}
			if (this.playing && Date.now() - this.lastReportAt >= 10_000) void this.report(false);
			this.maybeCorrectDeviceDrift();
			this.syncPositionState();
		});
		audio.addEventListener('durationchange', () => {
			if (this.leaseOwner) return;
			if (this.playSession?.rangeSupported === false) return;
			if (Number.isFinite(audio.duration)) this.durationMs = Math.round(audio.duration * 1000);
		});
		audio.addEventListener('progress', () => {
			if (this.leaseOwner) return;
			this.syncBuffered(audio);
		});
		audio.addEventListener('loadedmetadata', () => {
			if (this.leaseOwner) return;
			this.syncBuffered(audio);
		});
		audio.addEventListener('ended', () => {
			if (this.leaseOwner) return;
			void this.handleEnded();
		});
		audio.addEventListener('error', () => {
			if (this.leaseOwner) return;
			void this.handleAudioError();
		});
		if (typeof navigator !== 'undefined' && 'mediaSession' in navigator) {
			this.bindMediaSession();
		}
	}

	detach(): void {
		this.cancelDeviceReport();
		if (this.reconcileTimer) {
			clearInterval(this.reconcileTimer);
			this.reconcileTimer = null;
		}
		this.leaseOwner = null;
		this.pendingLease = null;
		this.audio = null;
		this.cancelUpcomingPreparation();
		this.discardSeekFlush();
		this.cancelStallRecovery();
		this.resetProgressiveSeek();
	}

	prepareUpcoming(item: QueueItem | null, accountKey: string | null, stable: boolean): void {
		if (this.leaseOwner) return;
		if (!item || item.unavailable || !accountKey ||
			this.upcoming?.item !== item || this.upcoming?.accountKey !== accountKey ||
			(!stable && !this.upcoming?.track)) {
			this.cancelUpcomingPreparation();
		}
		if (!stable || !item || item.unavailable || !accountKey || this.upcoming) return;
		const work: UpcomingPreparation = {
			accountKey,
			item,
			controller: new AbortController(),
			timer: setTimeout(() => {
				work.timer = null;
				void this.warmUpcoming(work);
			}, 750)
		};
		this.upcoming = work;
	}

	private async warmUpcoming(work: UpcomingPreparation): Promise<void> {
		const { accountKey, controller, item } = work;
		const current = () =>
			!controller.signal.aborted && session.accountKey === accountKey && !this.leaseOwner;
		// The timer that called us is spent. If we bail before warming, drop
		// this preparation so the next stable effect can arm a fresh one
		// instead of leaving a dead entry that blocks every later attempt.
		const abandon = () => {
			if (this.upcoming === work) this.upcoming = null;
		};
		if (!current() || !this.playing || this.buffering) {
			abandon();
			return;
		}
		if ((item.offline || !network.online || session.offline) &&
			downloads.recordFor(item.id, item.renditionId)) {
			await downloads.resolveAudio(item.id, item.renditionId);
		}
		if (!current() || item.offline || !network.online || session.offline) {
			abandon();
			return;
		}
		const connection = (navigator as Navigator & {
			connection?: { saveData?: boolean; effectiveType?: string };
		}).connection;
		if (connection?.saveData || connection?.effectiveType?.endsWith('2g')) {
			abandon();
			return;
		}
		try {
			if (!item.track) {
				const track = await request<Track>(`/tracks/${encodeURIComponent(item.id)}`, {
					signal: controller.signal
				});
				if (!current()) return;
				work.track = track;
			}
			if (item.artUrl && current() && this.playing && !this.buffering) {
				await preloadArt(item.artUrl, accountKey);
			} else if (item.artUrl) {
				// Playback stopped being stable while warming; let a later
				// stable effect try again.
				abandon();
			}
		} catch {
			// A speculative read never changes playback or its error state.
			abandon();
		}
	}

	private cancelUpcomingPreparation(): void {
		const work = this.upcoming;
		if (!work) return;
		if (work.timer !== null) clearTimeout(work.timer);
		work.controller.abort();
		this.upcoming = null;
	}

	setAutoplayContinuation(enabled: boolean): void {
		if (devices.remoteLive && !this.deviceApplyingRemote && !this.leaseOwner) {
			void devices.dispatch('set_autoplay', { value: enabled });
			return;
		}
		this.autoplayContinuation = enabled;
		try {
			if (typeof localStorage !== 'undefined') {
				localStorage.setItem(AUTOPLAY_KEY, String(enabled));
			}
		} catch {
			// The setting still applies for this session if storage is unavailable.
		}
		// Autoplay is account state (the active player's reports carry it):
		// persist so the debounced report syncs the new value to the server
		// instead of waiting for the next unrelated queue change.
		this.persist();
	}

	/**
	 * Turn shuffle on for the upcoming items only. The played prefix and the
	 * current track stay in place. Turning it off restores the captured order
	 * when the upcoming set has not been edited in the meantime.
	 */
	setShuffle(enabled: boolean): void {
		if (getPartyPlaybackBridge()?.active()) return;
		if (this.leaseMode === 'station') {
			// While Radio plays, remember the preference without touching the
			// frozen queue. The next play action preempts Radio and applies it.
			if (this.shuffle === enabled) return;
			this.shuffle = enabled;
			writeStoredValue(SHUFFLE_KEY, String(enabled));
			this.persist();
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && !this.deviceApplyingRemote) {
			void devices.dispatch('set_shuffle', { value: enabled });
			return;
		}
		if (this.shuffle === enabled) return;
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			// Apply locally now (the device in hand stays instant); the
			// server shuffles its authoritative order to match and the next
			// snapshot adoption converges both queues.
			void devices.dispatch('set_shuffle', { value: enabled });
		}
		const upcoming = this.queue.slice(this.index + 1);
		if (enabled) {
			this.shuffleRestore = upcoming.length > 0 ? upcoming : null;
			if (upcoming.length > 1) {
				this.queue = [
					...this.queue.slice(0, this.index + 1),
					...shuffleUpcoming(upcoming)
				];
				this.broadcastQueue();
			}
		} else {
			if (this.shuffleRestore && upcomingMatches(upcoming, this.shuffleRestore)) {
				this.queue = [...this.queue.slice(0, this.index + 1), ...this.shuffleRestore];
				this.broadcastQueue();
			}
			this.shuffleRestore = null;
		}
		this.shuffle = enabled;
		writeStoredValue(SHUFFLE_KEY, String(enabled));
		this.persist();
	}

	toggleShuffle(): void {
		this.setShuffle(!this.shuffle);
	}

	/** Repeat cycles off → all → one → off. */
	setRepeat(mode: RepeatMode): void {
		if (getPartyPlaybackBridge()?.active()) return;
		if (this.leaseOwner) return;
		if (devices.remoteLive && !this.deviceApplyingRemote) {
			void devices.dispatch('set_repeat', { value: mode });
			return;
		}
		if (this.repeat === mode) return;
		this.repeat = mode;
		writeStoredValue(REPEAT_KEY, mode);
		// Repeat is account state in the player's report: persist so the new
		// value syncs promptly instead of being reverted by the next snapshot
		// adoption (the freshness rule defers adoption until it is reported).
		this.persist();
	}

	cycleRepeat(): void {
		this.setRepeat(nextRepeatMode(this.repeat));
	}

	/** Volume and mute are properties of the one shared audio element. They
	 * stay usable during a Party lease so the listener controls local output. */
	setVolume(value: number): void {
		if (devices.remoteLive && !this.deviceApplyingRemote && !this.leaseOwner) {
			void devices.dispatch('set_volume', { value: Math.round(clampVolume(value) * 100) });
			return;
		}
		const volume = clampVolume(value);
		if (volume > 0) this.volumeBeforeMute = volume;
		this.volume = volume;
		this.muted = volume === 0;
		writeStoredValue(VOLUME_KEY, String(this.volume));
		writeStoredValue(MUTED_KEY, String(this.muted));
		writeStoredValue(VOLUME_BEFORE_MUTE_KEY, String(this.volumeBeforeMute));
		this.applyVolume();
	}

	toggleMute(): void {
		if (devices.remoteLive && !this.deviceApplyingRemote && !this.leaseOwner) {
			void devices.dispatch('set_volume', { value: this.muted ? 80 : 0 });
			return;
		}
		if (this.muted) {
			this.muted = false;
			if (this.volume === 0) this.volume = this.volumeBeforeMute || 1;
		} else {
			if (this.volume > 0) this.volumeBeforeMute = this.volume;
			this.muted = true;
		}
		writeStoredValue(VOLUME_KEY, String(this.volume));
		writeStoredValue(MUTED_KEY, String(this.muted));
		writeStoredValue(VOLUME_BEFORE_MUTE_KEY, String(this.volumeBeforeMute));
		this.applyVolume();
	}

	private applyVolume(): void {
		const audio = this.audio;
		if (!audio) return;
		try {
			audio.volume = this.volume;
			audio.muted = this.muted;
		} catch {
			// iOS exposes a read-only volume; mute still works.
		}
	}

	private syncBuffered(audio: HTMLAudioElement): void {
		if (this.playSession?.rangeSupported === false) {
			this.bufferedEndMs = 0;
			return;
		}
		try {
			const ranges = audio.buffered;
			this.bufferedEndMs = ranges.length > 0 ? Math.round(ranges.end(ranges.length - 1) * 1000) : 0;
		} catch {
			this.bufferedEndMs = 0;
		}
	}

	private broadcastQueue(): void {
		broadcast({ type: 'queue', accountKey: this.accountKey ?? '' });
	}

	private scheduleSeekFlush(): void {
		this.seekPending = true;
		if (this.seekTimer !== null) clearTimeout(this.seekTimer);
		this.seekTimer = setTimeout(() => {
			this.seekTimer = null;
			this.flushSeek();
		}, SEEK_FLUSH_MS);
	}

	private flushSeek(): boolean {
		if (!this.seekPending) return false;
		this.seekPending = false;
		if (this.seekTimer !== null) {
			clearTimeout(this.seekTimer);
			this.seekTimer = null;
		}
		void this.report(true);
		this.persist();
		return true;
	}

	private discardSeekFlush(): void {
		this.seekPending = false;
		if (this.seekTimer !== null) {
			clearTimeout(this.seekTimer);
			this.seekTimer = null;
		}
	}

	private cancelStallRecovery(): void {
		if (this.stallTimer !== null) {
			clearTimeout(this.stallTimer);
			this.stallTimer = null;
		}
	}

	private armStallRecovery(): void {
		if (this.leaseOwner) return;
		if (this.stallTimer !== null || this.recoveryInFlight) return;
		if (this.userPaused || !this.playSession || !this.current) return;
		if (this.audio?.paused) return;
		const delay = this.playSession.rangeSupported === false && !this.streamHasPlayed
			? PROGRESSIVE_STARTUP_GRACE_MS
			: STALL_RECOVERY_MS;
		this.stallTimer = setTimeout(() => {
			this.stallTimer = null;
			void this.recoverInterruption();
		}, delay);
	}

	private resetRecoveryCounters(): void {
		this.stallRecoveries = 0;
		this.recoveryPositionMs = -1;
	}

	private shouldPreferCompatible(): boolean {
		return this.preferCompatibleStream || this.playSession?.rangeSupported === false;
	}

	private async probeStream(play: PlaybackStartResponse): Promise<StreamProbe> {
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		try {
			const response = await fetch(play.streamUrl, {
				method: 'HEAD',
				credentials: 'same-origin',
				cache: 'no-store'
			});
			if (response.status === 401) {
				if (
					!this.leaseOwner &&
					accountKey !== null &&
					session.accountKey === accountKey &&
					session.csrf === csrf
				) {
					session.markSignedOut();
				}
				return 'invalid';
			}
			if (response.status === 403 || response.status === 409) return 'invalid';
			if (response.status === 200 || response.status === 206) return 'valid';
			return 'unknown';
		} catch {
			return 'unknown';
		}
	}

	private loadStream(play: PlaybackStartResponse, positionMs: number): void {
		const audio = this.audio;
		if (!audio || this.leaseOwner) return;
		const playId = play.playSessionId;
		this.buffering = true;
		this.userPaused = false;
		this.streamHasPlayed = false;
		audio.src = play.streamUrl;
		audio.load();
		const seek = () => {
			if (this.audio !== audio || this.playSession?.playSessionId !== playId) return;
			// A progressive stream's element clock starts at its timebase:
			// seeking is relative to basePositionMs, not absolute.
			const offsetMs =
				play.rangeSupported === false ? Math.max(0, positionMs - this.basePositionMs) : positionMs;
			if (offsetMs > 0) {
				try {
					audio.currentTime = offsetMs / 1000;
				} catch {
					// Metadata may still be loading.
				}
			}
		};
		if (audio.readyState >= 1) seek();
		else audio.addEventListener('loadedmetadata', seek, { once: true });
		const streamSrc = audio.src;
		void audio
			.play()
			.then(() => {
				if (this.audio !== audio || this.playSession?.playSessionId !== playId) {
					if (audio.src === streamSrc) audio.pause();
				}
			})
			.catch((error) => {
				if (this.audio !== audio || this.playSession?.playSessionId !== playId) return;
				this.handlePlaybackFailure(error);
			});
	}

	private classifyAudioError(): RecoveryReason {
		const code = this.audio?.error?.code;
		if (code === 3 || code === 4) return 'decoder';
		if (code === 2) return 'network';
		return 'unknown';
	}

	private handlePlaybackFailure(error: unknown): void {
		if (this.leaseOwner || this.userPaused || this.stopInFlight) return;
		if (error instanceof DOMException) {
			if (error.name === 'NotAllowedError') {
				this.deviceBlocked = true;
				this.userPaused = true;
				this.cancelStallRecovery();
				this.notice = 'Tap to play.';
				this.playing = false;
				this.buffering = false;
				return;
			}
			if (error.name === 'AbortError') return;
			if (error.name === 'NotSupportedError') {
				this.buffering = false;
				void this.recoverInterruption('decoder');
				return;
			}
		}
		this.buffering = false;
		void this.recoverInterruption(this.classifyAudioError());
	}

	private failRecovery(reason: RecoveryReason): void {
		if (this.leaseOwner) return;
		this.cancelStallRecovery();
		this.buffering = false;
		this.playing = false;
		if (reason === 'decoder') {
			this.setFailure(
				"Can't play this audio.",
				'unsupported',
				'Jellyfin could not provide a compatible stream. Try another track.'
			);
			return;
		}
		if (reason === 'network') {
			this.setFailure(
				'Playback was interrupted.',
				'network',
				'The stream kept disconnecting. Retry to reconnect.'
			);
			return;
		}
		this.setFailure(
			'Playback stalled.',
			'generic',
			'The stream stopped responding. Retry to reconnect.'
		);
	}

	private async recoverInterruption(reason: RecoveryReason = 'stall'): Promise<void> {
		if (this.leaseOwner || this.recoveryInFlight || this.userPaused || this.stopInFlight) return;
		const fromFailure = reason !== 'stall';
		const play = this.playSession;
		const item = this.current;
		if (!play || !item) {
			if (fromFailure) this.failRecovery(reason);
			return;
		}
		if (!fromFailure && this.audio?.paused) return;
		if (!network.online || session.offline) return;
		if (this.stallRecoveries >= MAX_STALL_RECOVERIES) {
			this.failRecovery(reason);
			return;
		}
		const trackId = item.id;
		const positionMs = this.positionMs;
		const requestId = this.playRequestId ?? undefined;
		const playId = play.playSessionId;
		const generation = this.intentGeneration;
		this.recoveryInFlight = true;
		try {
			this.stallRecoveries += 1;
			this.recoveryPositionMs = positionMs;
			if (play.rangeSupported === false) {
				await this.startCurrent(positionMs, requestId, true, false);
				return;
			}
			const probe = await this.probeStream(play);
			if (
				this.leaseOwner ||
				this.playSession?.playSessionId !== playId ||
				this.current?.id !== trackId ||
				this.userPaused ||
				this.stopInFlight ||
				this.intentGeneration !== generation
			) {
				return;
			}
			if (
				reason === 'decoder' &&
				probe === 'valid' &&
				play.playMethod === 'DirectPlay' &&
				!this.decoderDowngradeAttempted
			) {
				this.decoderDowngradeAttempted = true;
				await this.startCurrent(positionMs, requestId, true, false);
				return;
			}
			if (probe === 'invalid') {
				await this.startCurrent(positionMs, requestId, this.shouldPreferCompatible(), false);
				return;
			}
			this.loadStream(play, positionMs);
		} finally {
			this.recoveryInFlight = false;
		}
	}

	private cancelProgressiveSeekRestart(): void {
		if (this.progressiveSeekTimer !== null) {
			clearTimeout(this.progressiveSeekTimer);
			this.progressiveSeekTimer = null;
		}
	}

	private resetProgressiveSeek(): void {
		this.cancelProgressiveSeekRestart();
		this.progressiveSeekPending = false;
		this.progressiveSeekGeneration += 1;
		this.progressiveReleased = false;
	}

	private scheduleProgressiveSeekRestart(positionMs: number): void {
		this.progressiveSeekPending = true;
		this.cancelProgressiveSeekRestart();
		this.progressiveSeekGeneration += 1;
		const generation = this.progressiveSeekGeneration;
		if (this.userPaused) return;
		const trackId = this.current?.id ?? null;
		const playId = this.playSession?.playSessionId ?? null;
		this.progressiveSeekTimer = setTimeout(() => {
			this.progressiveSeekTimer = null;
			if (!trackId || this.current?.id !== trackId) return;
			if (
				this.userPaused ||
				this.playSession?.playSessionId !== playId ||
				!playId ||
				this.playSession?.rangeSupported !== false
			) {
				return;
			}
			void this.startProgressiveSeek(positionMs, generation);
		}, PROGRESSIVE_SEEK_MS);
	}

	private async startProgressiveSeek(positionMs: number, generation: number): Promise<void> {
		if (this.leaseOwner) return;
		if (!this.current || this.userPaused || generation !== this.progressiveSeekGeneration) return;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.buffering = true;
		await this.startCurrent(
			positionMs,
			this.playRequestId ?? undefined,
			true,
			false
		);
		if (
			generation === this.progressiveSeekGeneration &&
			!this.userPaused &&
			!this.error &&
			this.playSession
		) {
			this.progressiveSeekPending = false;
		}
	}

	private releaseProgressiveSession(): Promise<void> {
		if (this.progressiveRelease) return this.progressiveRelease;
		this.progressiveReleased = true;
		this.progressiveSeekPending = false;
		const audio = this.audio;
		if (audio) {
			audio.removeAttribute('src');
			audio.load();
		}
		const task = this.stopSession(false, false);
		this.progressiveRelease = task;
		void task.finally(() => {
			if (this.progressiveRelease === task) this.progressiveRelease = null;
		});
		return task;
	}

	private setFailure(
		message: string,
		kind: PlaybackErrorKind = 'generic',
		detail: string | null = null
	): void {
		this.error = message;
		this.errorKind = kind;
		this.errorDetail = detail;
	}

	private clearFailure(): void {
		this.error = null;
		this.errorKind = null;
		this.errorDetail = null;
	}

	private cancelPendingStart(): void {
		this.startAttempt?.controller.abort();
		this.intentGeneration += 1;
		this.startAttempt = null;
		this.continuing = false;
	}

	private beginStartAttempt(item: QueueItem, requestIdOverride?: string): StartAttempt {
		this.cancelPendingStart();
		const attempt: StartAttempt = {
			trackId: item.id,
			requestId: requestIdOverride ?? crypto.randomUUID(),
			generation: this.intentGeneration,
			controller: new AbortController()
		};
		this.startAttempt = attempt;
		return attempt;
	}

	private attemptIsCurrent(attempt: StartAttempt): boolean {
		return (
			this.startAttempt === attempt &&
			this.intentGeneration === attempt.generation &&
			this.current?.id === attempt.trackId
		);
	}

	private beginLease(owner: AudioLeaseOwner, clearElement: boolean): void {
		this.leaseOwner = owner;
		this.clearPausedPrewarm();
		this.transferLedger = null;
		this.cancelPendingStart();
		this.cancelStallRecovery();
		this.cancelUpcomingPreparation();
		this.discardSeekFlush();
		this.resetProgressiveSeek();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.userPaused = true;
		this.playing = false;
		this.buffering = false;
		const audio = this.audio;
		if (clearElement && audio) {
			audio.pause();
			audio.removeAttribute('src');
			audio.load();
		}
		this.applyVolume();
		this.persist();
		this.clearMediaSession();
		// A clean personal stop, not a room report. History stays pending until
		// the lease is released.
		void this.stopSession(false, false);
	}

	/**
	 * Suspend personal playback and hand the shared element to another owner.
	 * The element is cleared and the personal stream is stopped first; all
	 * personal listeners ignore this element until release. A deferred lease
	 * reserves the handoff while the caller resolves a replacement plan, so
	 * the previous source stays audible until {@link PlayerAudioLease.activate}
	 * commits the swap. Returns null when another owner already holds the
	 * lease or the player is not attached.
	 */
	acquireAudioLease(
		mode: 'party' | 'station' = 'party',
		options: { deferred?: boolean } = {}
	): PlayerAudioLease | null {
		const audio = this.audio;
		if (!audio || this.pendingLease) return null;
		const deferred = options.deferred === true;
		if (this.leaseOwner && !(deferred && this.leaseOwner.mode === 'station')) return null;
		const owner: AudioLeaseOwner = { mode, token: Symbol(mode) };
		if (!deferred) {
			this.beginLease(owner, true);
			return {
				audio,
				activate: () => this.leaseOwner?.token === owner.token,
				cancel: () => {},
				release: () => this.releaseAudioLease(owner)
			};
		}
		this.pendingLease = owner;
		let activated = false;
		const cancel = () => {
			if (!activated && this.pendingLease === owner) this.pendingLease = null;
		};
		return {
			audio,
			activate: () => {
				if (activated) return this.leaseOwner?.token === owner.token;
				if (this.pendingLease !== owner || this.leaseOwner) return false;
				this.pendingLease = null;
				activated = true;
				this.beginLease(owner, false);
				return true;
			},
			cancel,
			release: () => {
				if (activated || this.leaseOwner?.token === owner.token) {
					this.releaseAudioLease(owner);
					return;
				}
				cancel();
			}
		};
	}

	/** Re-label an active lease without releasing the shared element. */
	retagLeaseMode(mode: 'party' | 'station'): void {
		const owner = this.leaseOwner;
		if (!owner || owner.mode === mode) return;
		this.leaseOwner = { mode, token: owner.token };
	}

	private releaseAudioLease(owner: AudioLeaseOwner): void {
		if (this.leaseOwner?.token !== owner.token) return;
		this.cancelPendingStart();
		this.cancelStallRecovery();
		this.cancelUpcomingPreparation();
		this.discardSeekFlush();
		this.resetProgressiveSeek();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.playSession = null;
		this.playRequestId = null;
		this.playing = false;
		this.buffering = false;
		this.userPaused = true;
		const audio = this.audio;
		if (audio) {
			audio.pause();
			audio.removeAttribute('src');
			audio.load();
		}
		this.leaseOwner = null;
		this.durationMs = this.current?.durationMs || this.durationMs;
		this.applyVolume();
		if ('mediaSession' in navigator) this.bindMediaSession();
		this.syncMediaSession();
		this.persist();
		void this.flushHistory();
	}

	async restore(accountKey: string): Promise<void> {
		const generation = this.intentGeneration;
		const stillRestoring = () =>
			this.accountKey === accountKey && this.intentGeneration === generation;
		this.accountKey = accountKey;
		// Capture the stored queue's freshness before any await: a Devices
		// snapshot may land while downloads activate, and the boot adoption
		// decision compares this timestamp with the server's anchor.
		const captured = readJson<StoredQueue>(storageKey(accountKey));
		const capturedMs = captured ? Date.parse(captured.updatedAt ?? '') : Number.NaN;
		this.deviceBootLocalUpdatedAtMs = Number.isFinite(capturedMs) ? capturedMs : 0;
		this.deviceBootPending = true;
		this.deviceSyncedSignature = '';
		this.deviceAdoptionDeferred = false;
		this.pendingHistory = storedHistory(accountKey);
		void this.flushHistory();
		await downloads.activate(accountKey);
		if (!stillRestoring()) return;
		const stored = sanitizeStoredQueue(readJson<unknown>(storageKey(accountKey)));
		if (!stored) return;
		const items = await Promise.all(
			stored.items.map(async (item) => {
				const localArt = item.albumId
					? await downloads.ensureArtUrl(item.albumId, item.artVersion)
					: null;
				const record = item.renditionId
					? downloads.recordForRendition(item.renditionId)
					: downloads.recordFor(item.id);
				return {
					...item,
					offline: Boolean(record) || item.offline,
					artUrl: localArt ?? (record ? null : item.artUrl)
				};
			})
		);
		if (!stillRestoring()) return;
		// A snapshot may already have adopted server playback while this
		// restore was awaiting downloads. When this device is the active
		// player and the server anchor is newer than the stored queue, the
		// adopted state is fresher: keep it instead of regressing to storage.
		const adopted = devices.playback;
		if (
			devices.isPlayer &&
			adopted &&
			adopted.queue.length > 0 &&
			this.deviceBootLocalUpdatedAtMs > 0 &&
			Date.parse(adopted.anchoredAt) > this.deviceBootLocalUpdatedAtMs
		) {
			this.deviceBootPending = false;
			this.deviceSyncedSignature = queueSignature(adopted.queue);
			return;
		}
		const index = stored.index;
		this.queue = items;
		this.index = index;
		this.positionMs = stored.positionMs;
		this.durationMs = items[index]?.durationMs ?? 0;
		this.trackEnded = stored.trackEnded;
		this.playContext = stored.context;
		this.shuffleRestore = null;
		this.playing = false;
		this.buffering = false;
		this.userPaused = true;
		this.playSession = null;
		this.syncMediaSession();
		// If a snapshot arrived before this restore applied (and deferred its
		// boot decision for lack of a local queue), decide now with the
		// restored queue in place.
		if (this.deviceBootPending && devices.playback) {
			this.adoptServerQueue(devices.playback);
		}
		// A queue saved from a transferred state has entries without their song
		// read; fill the current one's track and cover once.
		this.enrichCurrentIfThin();
		// A restored paused queue pays its negotiation now, in the
		// background, so the first Play press is the stream start only.
		this.prewarmPausedCurrent('restore');
	}

	async playFromTracks(
		tracks: Track[],
		startIndex = 0,
		source: TrackSource = 'album',
		positionMs = 0,
		context?: PlayContext,
		shuffle = false
	): Promise<void> {
		const items = tracks.map((track) => queueItemFromTrack(track, source));
		const album = source === 'album' ? tracks[0]?.album : null;
		const inferred =
			context ??
			(album
				? {
						kind: 'album' as const,
						id: album.id,
						title: album.title,
						href: `/album/${album.id}`
					}
				: defaultPlayContext(source));
		await this.playQueue(items, startIndex, positionMs, inferred, { shuffle });
	}

	/**
	 * Negotiate personal playback for a queue handoff (ending a Party) while
	 * another source is still audible. The returned handoff installs the
	 * already-resolved source synchronously on commit, avoiding a network wait
	 * between stopping the Party stream and starting the personal stream.
	 */
	async prepareQueueHandoff(
		items: QueueItem[],
		startIndex: number,
		positionMs: number,
		context?: PlayContext
	): Promise<PersonalHandoff | null> {
		const audio = this.audio;
		if (!audio || items.length === 0 || !session.signedIn) return null;
		const index = Math.max(0, Math.min(startIndex, items.length - 1));
		const item = items[index];
		if (!item || item.unavailable) return null;
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		const position = Math.max(0, positionMs);
		let local: { url: string; durationMs: number } | null = null;
		if (item.offline || !network.online || session.offline) {
			const download = await downloads.resolveAudio(item.id, item.renditionId);
			if (download) local = { url: download.url, durationMs: download.durationMs };
		}
		let started: PlaybackStartResponse | null = null;
		let requestId: string | null = null;
		if (!local) {
			if (!network.online || session.offline) return null;
			requestId = crypto.randomUUID();
			try {
				started = await request<PlaybackStartResponse>('/playback/start', {
					method: 'POST',
					csrf,
					body: {
						trackId: item.id,
						positionMs: position,
						requestId,
						audioFormats: detectAudioFormats()
					}
				});
			} catch {
				return null;
			}
		}
		if (session.accountKey !== accountKey || session.csrf !== csrf) {
			if (started) this.stopStagedSession(started.playSessionId, position);
			return null;
		}
		let finished = false;
		const cancel = () => {
			if (finished) return;
			finished = true;
			if (started) this.stopStagedSession(started.playSessionId, position);
		};
		const commit = ({ playing }: { playing: boolean }) => {
			if (finished) return;
			finished = true;
			if (this.leaseOwner) {
				if (started) this.stopStagedSession(started.playSessionId, position);
				return;
			}
			if (!local && !started) return;
			this.cancelPendingStart();
			this.cancelStallRecovery();
			this.cancelUpcomingPreparation();
			this.discardSeekFlush();
			this.resetProgressiveSeek();
			this.resetRecoveryCounters();
			this.decoderDowngradeAttempted = false;
			this.preferCompatibleStream = false;
			this.playSession = null;
			this.playRequestId = null;
			this.sequence = 0;
			this.lastReportAt = 0;
			this.bufferedEndMs = 0;
			this.queue = items;
			this.index = index;
			this.trackEnded = false;
			this.playContext = context ?? defaultPlayContext('queue');
			this.shuffleRestore = null;
			this.clearFailure();
			this.notice = null;
			this.durationMs = local?.durationMs || started?.durationMs || item.durationMs || 0;
			this.positionMs = position;
			this.playSession = started;
			this.playRequestId = requestId;
			const progressive = started?.rangeSupported === false;
			if (progressive) this.preferCompatibleStream = true;
			this.progressiveReleased = false;
			const basePositionMs = progressive ? started!.timebase.basePositionMs : 0;
			this.basePositionMs = basePositionMs;
			if (progressive) this.positionMs = basePositionMs;
			this.streamHasPlayed = false;
			this.buffering = false;
			this.playing = false;
			this.userPaused = !playing;
			this.deviceBlocked = false;
			const streamUrl = local?.url ?? started!.streamUrl;
			const offsetMs = local
				? position
				: progressive
					? Math.max(0, position - basePositionMs)
					: position;
			const playId = started?.playSessionId ?? null;
			audio.pause();
			audio.src = streamUrl;
			audio.load();
			const seek = () => {
				if (this.audio !== audio || (playId && this.playSession?.playSessionId !== playId)) return;
				if (offsetMs > 0) {
					try {
						audio.currentTime = offsetMs / 1000;
					} catch {
						// Metadata may still be loading.
					}
				}
			};
			if (audio.readyState >= 1) seek();
			else audio.addEventListener('loadedmetadata', seek, { once: true });
			this.applyVolume();
			this.persist();
			this.syncMediaSession();
			if (!playing) {
				void this.report(true);
				return;
			}
			this.userPaused = false;
			void audio.play().then(
				() => {
					if (playId && this.playSession?.playSessionId === playId) {
						this.recordHistory('start');
						void this.flushHistory();
					}
				},
				(error: unknown) => {
					if (error instanceof DOMException && error.name === 'NotAllowedError') {
						this.deviceBlocked = true;
						this.userPaused = true;
						this.notice = 'Tap to play.';
						this.playing = false;
						return;
					}
					this.handlePlaybackFailure(error);
				}
			);
		};
		return { commit, cancel };
	}

	private stopStagedSession(playSessionId: string, positionMs: number): void {
		if (!session.csrf || !session.signedIn) return;
		void request<void>('/playback/stop', {
			method: 'POST',
			csrf: session.csrf,
			timeoutMs: 3_000,
			body: {
				playSessionId,
				sequence: 1,
				positionMs: Math.max(0, positionMs),
				completed: false
			}
		}).catch(() => {
			// Idempotent cleanup for an abandoned handoff.
		});
	}

	async playQueue(
		items: QueueItem[],
		startIndex = 0,
		positionMs = 0,
		context?: PlayContext,
		options: { shuffle?: boolean } = {}
	): Promise<void> {
		if (items.length === 0) return;
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			if (!party.canReplaceQueue()) {
				this.notice = 'Only the host controls playback.';
				return;
			}
			const playable = items
				.map((item, index) => ({ item, index }))
				.filter(({ item }) => !item.unavailable);
			if (playable.length === 0) {
				this.notice = 'No playable songs.';
				return;
			}
			const requested = Math.max(0, Math.min(startIndex, items.length - 1));
			let selected = playable.findIndex(({ index }) => index >= requested);
			if (selected < 0) selected = 0;
			await party.playTracks(
				playable.map(({ item }) => item.id),
				{
					startIndex: selected,
					positionMs,
					context,
					shuffle: options.shuffle ?? false
				}
			);
			return;
		}
		if (options.shuffle) this.setShuffle(true);
		stopStationPlayback();
		if (this.leaseOwner) return;
		if (!(await this.ensureDevicePlayer('replace', { items, startIndex, context, positionMs }))) return;
		if (this.leaseOwner) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.flushSeek();
		this.audio?.pause();
		this.playing = false;
		const requested = Math.max(0, Math.min(startIndex, items.length - 1));
		await (this.ending ?? this.stopSession(false, true));
		if (generation !== this.intentGeneration) return;
		const index = await this.findPlayable(requested, 1, items);
		if (generation !== this.intentGeneration) return;
		this.queue = items;
		this.trackEnded = false;
		if (index < 0) {
			this.index = requested;
			this.positionMs = 0;
			this.durationMs = 0;
			this.playing = false;
			this.buffering = false;
			this.userPaused = true;
			this.notice = null;
			this.shuffleRestore = null;
			this.playContext = context ?? defaultPlayContext('queue');
			// The selected queue still has to survive a reload even though this
			// start cannot play; persist before returning.
			this.persist();
			this.setFailure('Nothing here is downloaded.', 'queue_unavailable');
			return;
		}
		this.playContext = context ?? defaultPlayContext('queue');
		this.index = index;
		this.positionMs = Math.max(0, positionMs);
		this.durationMs = items[index].durationMs ?? 0;
		this.applyShuffleToQueue(index);
		this.clearFailure();
		this.notice = index > requested ? this.skippedNotice(index - requested) : null;
		this.userPaused = false;
		// Persist as soon as the queue and selection exist. Start can take a
		// while (network, buffering, or a blocked autoplay attempt), and a
		// reload during that window must not restore the previous empty queue.
		this.persist();
		await this.startCurrent(positionMs);
	}

	/**
	 * Keep the chosen current item at its index and randomize only what follows.
	 * Called when a new queue starts while shuffle is already on.
	 */
	private applyShuffleToQueue(index: number): void {
		if (!this.shuffle || index < 0) {
			this.shuffleRestore = null;
			return;
		}
		const upcoming = this.queue.slice(index + 1);
		this.shuffleRestore = upcoming.length > 0 ? upcoming : null;
		if (upcoming.length > 1) {
			this.queue = [...this.queue.slice(0, index + 1), ...shuffleUpcoming(upcoming)];
		}
	}

	/**
	 * Replace only the items after the current one, keeping the active stream,
	 * its position and the played prefix. Used by Play similar / Related Play all.
	 */
	/**
	 * Server-applied upcoming replacement for the active player: clear and
	 * re-add through the account queue so local and server order agree.
	 * Returns false when this client is not the active player (local path).
	 */
	private async dispatchReplaceUpcoming(trackIds: string[]): Promise<boolean> {
		// A re-entrant call (double-tap) joins the in-flight replacement
		// instead of dispatching a second queue_add loop against the same
		// revision: the burst this caused conflicted half its commands
		// and duplicated the queue.
		if (this.upcomingReplacement) return true;
		if (this.leaseOwner || !devices.isPlayer || !devices.canControl) return false;
		this.upcomingReplacement = true;
		try {
			// Hold snapshot adoption until the whole replacement has landed, so
			// intermediate server snapshots never churn the visible queue.
			this.deviceReportHold = true;
			try {
				await devices.dispatch('queue_clear_upcoming');
				for (const trackId of trackIds) {
					await devices.dispatch('queue_add', { trackId, at: 'end' });
				}
			} finally {
				this.deviceReportHold = false;
			}
			await devices.fetchSnapshot();
			this.adoptServerQueue(devices.playback);
			return true;
		} finally {
			this.upcomingReplacement = false;
		}
	}

	async replaceUpcoming(tracks: Track[], context?: PlayContext): Promise<void> {
		if (this.leaseOwner || tracks.length === 0) return;
		if (!(await this.ensureDevicePlayer('replace'))) return;
		if (!this.current) {
			await this.playFromTracks(tracks, 0, 'queue', 0, context);
			return;
		}
		if (await this.dispatchReplaceUpcoming(tracks.map((track) => track.id))) {
			if (context) {
				this.playContext = context;
				this.persist();
			}
			return;
		}
		const upcoming = tracks.map((track) => queueItemFromTrack(track, 'queue'));
		this.queue = [...this.queue.slice(0, this.index + 1), ...upcoming];
		if (context) this.playContext = context;
		this.shuffleRestore = null;
		this.persist();
		this.broadcastQueue();
	}

	async playUpcoming(item: QueueItem): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			if (item.entryId) await party.playEntry(item.entryId);
			return;
		}
		if (this.leaseOwner) return;
		if (!(await this.ensureDevicePlayer('replace'))) return;
		if (this.queue.indexOf(item) <= this.index || !this.isQueueItemAvailable(item)) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		if ((!network.online || session.offline) && !(await downloads.resolveAudio(item.id, item.renditionId))) {
			return;
		}
		if (generation !== this.intentGeneration || this.queue.indexOf(item) <= this.index) return;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.flushSeek();
		this.audio?.pause();
		this.playing = false;
		await (this.ending ?? this.stopSession(false, true));
		if (generation !== this.intentGeneration) return;
		const index = this.queue.indexOf(item);
		if (index <= this.index) return;
		this.index = index;
		this.positionMs = 0;
		this.durationMs = item.durationMs ?? 0;
		this.notice = null;
		this.userPaused = false;
		await this.startCurrent(0);
	}

	private async findPlayable(
		from: number,
		direction: 1 | -1 = 1,
		queue: readonly QueueItem[] = this.queue
	): Promise<number> {
		const offline = !network.online || session.offline;
		const start = direction === 1 ? Math.max(0, from) : Math.min(from, queue.length - 1);
		if (direction === 1 && start >= queue.length) return -1;
		if (direction === -1 && start < 0) return -1;
		for (
			let index = start;
			index >= 0 && index < queue.length;
			index += direction
		) {
			const item = queue[index];
			if (!item || item.unavailable) continue;
			if (offline) {
				const local = await downloads.resolveAudio(item.id, item.renditionId);
				if (!local) continue;
			}
			return index;
		}
		return -1;
	}

	private async findQueueNeighbor(step: -1 | 1, generation: number): Promise<{
		from: number;
		index: number;
	} | null> {
		const selection = await findStableQueueIndex(
			() => ({ queue: this.queue, from: this.index + step }),
			(queue, from) => this.findPlayable(from, step, queue),
			() => generation === this.intentGeneration
		);
		return selection ? { from: selection.from, index: selection.index } : null;
	}

	/**
	 * Repeat-all wraps from the top. The offline scan can await, so the queue
	 * must still be the same snapshot before its index is applied.
	 */
	private async findQueueWrap(generation: number): Promise<number | null> {
		const selection = await findStableQueueIndex(
			() => ({ queue: this.queue, from: 0 }),
			(queue) => this.findPlayable(0, 1, queue),
			() => generation === this.intentGeneration
		);
		return selection ? selection.index : null;
	}

	async playTrack(track: Track, source: TrackSource = 'queue', positionMs = 0): Promise<void> {
		const context =
			source === 'album' && track.album
				? {
						kind: 'album' as const,
						id: track.album.id,
						title: track.album.title,
						href: `/album/${track.album.id}`
					}
				: defaultPlayContext(source);
		await this.playQueue([queueItemFromTrack(track, source)], 0, positionMs, context);
	}

	async playDownloadedAlbum(albumId: string, startTrackId?: string): Promise<void> {
		const album = downloads.album(albumId);
		if (!album) {
			this.notice = 'This album is not downloaded.';
			return;
		}
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		const artUrl = await downloads.ensureArtUrl(album.albumId, album.artVersion);
		if (generation !== this.intentGeneration) return;
		const items: QueueItem[] = [];
		for (const track of album.tracks) {
			const record = downloads.recordForRendition(track.renditionId);
			items.push({
				id: track.trackId,
				title: track.title,
				subtitle:
					[track.artist?.name ?? album.artist?.name, album.title].filter(Boolean).join(' · ') ||
					'Song',
				artUrl,
				durationMs: track.durationMs,
				artistId: track.artist?.id ?? album.artist?.id ?? null,
				albumId: album.albumId,
				track: downloadedQueueTrack(
					{
						id: track.trackId,
						title: track.title,
						artist: track.artist ?? album.artist,
						album: { id: album.albumId, title: album.title },
						durationMs: track.durationMs
					},
					track.disc,
					track.no
				),
				source: 'download',
				renditionId: track.renditionId,
				artVersion: album.artVersion,
				offline: true,
				unavailable: !record,
				disc: track.disc,
				no: track.no
			});
		}
		for (const missing of album.missing) {
			items.push({
				id: missing.trackId,
				title: missing.title,
				subtitle: 'Not downloaded',
				artUrl,
				durationMs: missing.durationMs,
				artistId: album.artist?.id ?? null,
				albumId: album.albumId,
				track: null,
				source: 'download',
				renditionId: null,
				artVersion: album.artVersion,
				offline: true,
				unavailable: true,
				disc: missing.disc,
				no: missing.no
			});
		}
		items.sort(
			(a, b) =>
				(a.disc ?? 0) - (b.disc ?? 0) ||
				(a.no ?? 0) - (b.no ?? 0) ||
				a.title.localeCompare(b.title) ||
				a.id.localeCompare(b.id)
		);
		let start = startTrackId
			? items.findIndex((item) => item.id === startTrackId && !item.unavailable)
			: -1;
		if (start < 0) start = items.findIndex((item) => !item.unavailable);
		if (start < 0) {
			this.notice = 'No downloaded songs in this album.';
			return;
		}
		await this.playQueue(items, start, 0, {
			kind: 'album',
			id: album.albumId,
			title: album.title,
			href: `/album/${album.albumId}`
		});
		this.enrichDownloadedQueue();
	}

	async playDownloadedTrack(trackId: string): Promise<void> {
		const direct = downloads.trackDownload(trackId);
		if (direct) {
			const record = downloads.recordForRendition(direct.renditionId);
			if (!record) {
				this.setFailure(
					"This download isn't available.",
					'unavailable',
					'Download it again or choose another track.'
				);
				return;
			}
			this.cancelPendingStart();
			const generation = this.intentGeneration;
			const artUrl = await downloads.ensureArtUrl(direct.albumId ?? '', direct.artVersion);
			if (generation !== this.intentGeneration) return;
			// The track manifest names no album title; one is only known when
			// the album itself is downloaded too. Online enrichment replaces
			// this thin song with the full read either way.
			const albumManifest = direct.albumId ? downloads.album(direct.albumId) : null;
			await this.playQueue(
				[
					{
						id: direct.trackId,
						title: direct.title,
						subtitle: direct.artist?.name ?? 'Song',
						artUrl,
						durationMs: direct.durationMs,
						artistId: direct.artist?.id ?? null,
						albumId: direct.albumId,
						track: downloadedQueueTrack(
							{
								id: direct.trackId,
								title: direct.title,
								artist: direct.artist,
								album: albumManifest
									? { id: albumManifest.albumId, title: albumManifest.title }
									: null,
								durationMs: direct.durationMs
							},
							direct.disc,
							direct.no
						),
						source: 'download',
						renditionId: direct.renditionId,
						artVersion: direct.artVersion,
						offline: true,
						disc: direct.disc,
						no: direct.no
					}
				],
				0,
				0,
				defaultPlayContext('download')
			);
			this.enrichDownloadedQueue();
			return;
		}
		const album = downloads.albumManifests.find((entry) =>
			entry.tracks.some((track) => track.trackId === trackId)
		);
		if (album) {
			await this.playDownloadedAlbum(album.albumId, trackId);
			return;
		}
		this.notice = 'This song is not downloaded.';
	}

	async resume(): Promise<void> {
		if (this.leaseMode === 'station') stopStationPlayback();
		if (this.leaseOwner) return;
		this.handoffTrace = true;
		handoffMark('resume.press');
		if (!(await this.ensureDevicePlayer('adopt'))) return;
		if (this.leaseOwner) return;
		const audio = this.audio;
		if (!this.current) return;
		if (this.trackEnded) {
			// Replay is a new intent: cancel the finished track's report flow so
			// an autoplay-off queue end cannot override it while stop resolves.
			this.cancelPendingStart();
			this.positionMs = 0;
		}
		const generation = this.intentGeneration;
		const stillResuming = () => !this.userPaused && this.intentGeneration === generation;
		this.userPaused = false;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.notice = null;
		if (this.ending) {
			await this.ending;
			if (!stillResuming()) return;
		}
		if (this.progressiveRelease) {
			await this.progressiveRelease;
			if (!stillResuming()) return;
		}
		if (!network.online || session.offline) {
			const from = this.index;
			const queue = this.queue;
			const playable = await this.findPlayable(from, 1, queue);
			if (!stillResuming() || queue !== this.queue) return;
			if (playable < 0) {
				this.userPaused = true;
				this.playing = false;
				this.buffering = false;
				this.setFailure(
					'Nothing in the queue is downloaded.',
					'queue_unavailable',
					'Connect to play, or download tracks first.'
				);
				return;
			}
			if (playable !== from) {
				await this.stopSession(false, true);
				if (!stillResuming() || queue !== this.queue) return;
				this.index = playable;
				this.positionMs = 0;
				this.durationMs = this.current?.durationMs ?? 0;
				this.notice = this.skippedNotice(playable - from);
			}
			this.userPaused = false;
			this.progressiveSeekPending = false;
			await this.startCurrent(this.positionMs);
			return;
		}
		// The pre-warmed fast paths below do not read the song: fill a
		// transferred or restored current (no track, no cover) in the background.
		if (this.current && !this.current.track) this.enrichItemArt(this.current);
		if (
			this.playSession &&
			audio &&
			!audio.src &&
			this.playSession.rangeSupported === false &&
			this.progressiveReleased &&
			!this.progressiveSeekPending
		) {
			// Pre-warmed paused progressive plan: the negotiation already
			// happened in the background, so Play pays only the stream start.
			this.userPaused = false;
			this.loadStream(this.playSession, this.positionMs);
			return;
		}
		if (this.playSession && audio?.src) {
			if (this.playSession.rangeSupported === false && this.progressiveSeekPending) {
				this.resetProgressiveSeek();
				await this.startCurrent(
					this.positionMs,
					this.playRequestId ?? undefined,
					true,
					false
				);
				return;
			}
			// The attached stream already holds its pause or explicit seek position.
			// Writing currentTime on resume can interrupt playback to fetch a range.
			const playId = this.playSession.playSessionId;
			const attemptedSrc = audio.src;
			this.userPaused = false;
			try {
				await audio.play();
				if (
					this.userPaused ||
					this.playSession?.playSessionId !== playId
				) {
					if (audio.src === attemptedSrc) audio.pause();
				}
			} catch (error) {
				if (this.playSession?.playSessionId !== playId) return;
				this.handlePlaybackFailure(error);
			}
			return;
		}
		this.progressiveSeekPending = false;
		const released = this.progressiveReleased;
		await this.startCurrent(
			this.positionMs,
			released ? this.playRequestId ?? undefined : undefined,
			this.shouldPreferCompatible(),
			!released
		);
	}

	async toggle(): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			party.toggleForListener();
			return;
		}
		if (!this.audio || !this.current) return;
		stopStationPlayback();
		if (this.leaseOwner) return;
		if (this.playing) {
			this.pause();
		} else {
			await this.resume();
		}
	}

	pause(): void {
		if (this.leaseOwner) return;
		this.userPaused = true;
		this.cancelPendingStart();
		this.cancelStallRecovery();
		this.cancelProgressiveSeekRestart();
		const progressiveOnly = this.playSession?.rangeSupported === false;
		this.audio?.pause();
		this.buffering = false;
		if (!this.flushSeek()) {
			void this.report(true);
			this.persist();
		}
		if (progressiveOnly) void this.releaseProgressiveSession();
	}

	async next(): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			await party.next();
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && !this.deviceApplyingRemote) {
			await devices.dispatch('next');
			return;
		}
		if (!this.canAdvanceQueue) return;
		if (!(await this.ensureDevicePlayer('replace'))) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.flushSeek();
		this.audio?.pause();
		this.playing = false;
		await (this.ending ?? this.stopSession(false, true));
		const selection = await this.findQueueNeighbor(1, generation);
		if (!selection || generation !== this.intentGeneration) return;
		const { from, index: next } = selection;
		if (next >= 0) {
			this.index = next;
			this.positionMs = 0;
			this.durationMs = this.current?.durationMs ?? 0;
			this.userPaused = false;
			this.notice = next > from ? this.skippedNotice(next - from) : null;
			await this.startCurrent(0);
			return;
		}
		if (from < this.queue.length) {
			this.notice = this.skippedNotice(this.queue.length - from);
		}
		if (this.repeat === 'all' && this.queue.length > 1) {
			// Manual Next honours repeat all as a wrap over the current order.
			const wrap = await this.findQueueWrap(generation);
			if (wrap === null) return;
			if (wrap >= 0) {
				this.index = wrap;
				this.positionMs = 0;
				this.durationMs = this.current?.durationMs ?? 0;
				this.userPaused = false;
				this.notice = wrap > 0 ? this.skippedNotice(wrap) : null;
				await this.startCurrent(0);
				return;
			}
			this.playing = false;
			this.userPaused = true;
			this.notice = 'Queue finished.';
			return;
		}
		await this.continueQueue();
	}

	async previous(): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			await party.previous();
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && !this.deviceApplyingRemote) {
			await devices.dispatch('previous');
			return;
		}
		if (!(await this.ensureDevicePlayer('replace'))) return;
		if (this.positionMs > 3000 || this.index <= 0) {
			this.seek(0);
			return;
		}
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.flushSeek();
		this.audio?.pause();
		this.playing = false;
		await (this.ending ?? this.stopSession(false, true));
		const selection = await this.findQueueNeighbor(-1, generation);
		if (!selection || generation !== this.intentGeneration) return;
		const { from, index: previous } = selection;
		if (previous < 0) {
			this.seek(0);
			return;
		}
		this.index = previous;
		this.positionMs = 0;
		this.durationMs = this.current?.durationMs ?? 0;
		this.userPaused = false;
		this.notice = previous < from ? this.skippedNotice(from - previous) : null;
		await this.startCurrent(0);
	}

	private skippedNotice(count: number): string {
		return `Skipped ${count} track${count === 1 ? '' : 's'} not downloaded`;
	}

	private recommendationExclude(): string {
		const ids = [...new Set(this.queue.map((entry) => entry.id))];
		return ids.slice(-100).join(',');
	}

	seek(positionMs: number): void {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			void party.seek(positionMs);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && !this.deviceApplyingRemote) {
			void devices.dispatch('seek', { positionMs: Math.max(0, Math.round(positionMs)) });
			return;
		}
		const audio = this.audio;
		if (!audio || !this.current) return;
		const duration = this.durationMs || this.current.durationMs || 0;
		const clamped = Math.max(0, duration > 0 ? Math.min(positionMs, duration) : positionMs);
		if (this.playSession?.rangeSupported === false || this.progressiveReleased) {
			if (this.pausedPrewarm?.started?.rangeSupported === false && this.userPaused) {
				// The cached plan is anchored at the old position: a paused
				// seek before it cannot be expressed as a stream offset, so
				// drop the plan and let resume negotiate at the new spot.
				this.clearPausedPrewarm();
				this.playSession = null;
				this.progressiveReleased = false;
			}
			this.positionMs = clamped;
			this.syncPositionState();
			this.scheduleSeekFlush();
			this.scheduleProgressiveSeekRestart(clamped);
			return;
		}
		try {
			audio.currentTime = clamped / 1000;
		} catch {
			return;
		}
		this.positionMs = clamped;
		this.syncPositionState();
		this.scheduleSeekFlush();
	}

	async playNextTrack(track: Track): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			if (!party.canAppendQueue()) return;
			await party.insertNextTracks([track.id]);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			await devices.dispatch('queue_add', { trackId: track.id, at: 'next' });
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_add', { trackId: track.id, at: 'next' });
		}
		const item = queueItemFromTrack(track, 'queue');
		const at = this.index + 1;
		this.queue = [...this.queue.slice(0, at), item, ...this.queue.slice(at)];
		this.shuffleRestore = null;
		this.settleIdleSelection();
		this.persist();
		this.broadcastQueue();
	}

	async addToQueue(track: Track): Promise<void> {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			await party.appendTracks([track.id]);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			await devices.dispatch('queue_add', { trackId: track.id, at: 'end' });
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_add', { trackId: track.id, at: 'end' });
		}
		this.queue = [...this.queue, queueItemFromTrack(track, 'queue')];
		this.shuffleRestore = null;
		this.settleIdleSelection();
		this.persist();
		this.broadcastQueue();
	}

	addQueueItem(item: QueueItem): void {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			void party.appendTracks([item.id]);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_add', { trackId: item.id, at: 'end' });
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_add', { trackId: item.id, at: 'end' });
		}
		this.queue = [...this.queue, item];
		this.shuffleRestore = null;
		this.settleIdleSelection();
		this.persist();
	}

	/**
	 * A queue edit made with nothing current must make its first item the
	 * visible, paused selection. Otherwise the queue exists only in storage:
	 * Queue says it is empty, Now Playing says nothing is playing, and reload
	 * silently promotes the item. No autoplay: the player bar offers Play.
	 */
	private settleIdleSelection(): void {
		if (this.current || this.queue.length === 0) return;
		const item = this.queue[0];
		this.index = 0;
		this.positionMs = 0;
		this.durationMs = item.durationMs ?? 0;
		this.trackEnded = false;
		this.playing = false;
		this.buffering = false;
		this.userPaused = true;
		this.bufferedEndMs = 0;
		this.playContext ??= defaultPlayContext('queue');
		this.clearFailure();
		this.notice = null;
		this.syncMediaSession();
	}

	removeAt(at: number): void {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			void party.removeAt(at);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			const item = this.queue[at];
			if (item) void devices.dispatch('queue_remove', { entryId: ensureEntryId(item) });
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			const item = this.queue[at];
			if (item) void devices.dispatch('queue_remove', { entryId: ensureEntryId(item) });
		}
		if (at < 0 || at >= this.queue.length || at === this.index) return;
		const next = [...this.queue];
		next.splice(at, 1);
		if (at < this.index) this.index -= 1;
		this.queue = next;
		this.shuffleRestore = null;
		this.persist();
	}

	move(at: number, direction: -1 | 1): void {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			void party.moveAt(at, direction);
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			const item = this.queue[at];
			if (item) void devices.dispatch('queue_move', { entryId: ensureEntryId(item), index: at + direction });
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			const item = this.queue[at];
			if (item) void devices.dispatch('queue_move', { entryId: ensureEntryId(item), index: at + direction });
		}
		const target = at + direction;
		if (at < 0 || target < 0 || at >= this.queue.length || target >= this.queue.length) return;
		const next = [...this.queue];
		const [item] = next.splice(at, 1);
		next.splice(target, 0, item);
		if (this.index === at) this.index = target;
		else if (this.index === target) this.index = at;
		this.queue = next;
		this.shuffleRestore = null;
		this.persist();
	}

	clearUpcoming(): void {
		const party = getPartyPlaybackBridge();
		if (party?.active()) {
			void party.clearUpcoming();
			return;
		}
		if (this.leaseOwner) return;
		if (devices.remoteLive && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_clear_upcoming');
			return;
		}
		if (devices.isPlayer && devices.canControl && !this.deviceApplyingRemote) {
			void devices.dispatch('queue_clear_upcoming');
		}
		this.queue = this.queue.slice(0, this.index + 1);
		this.shuffleRestore = null;
		this.persist();
	}

	async playSimilar(item: QueueItem): Promise<void> {
		if (getPartyPlaybackBridge()?.active()) return;
		if (this.leaseMode === 'station') stopStationPlayback();
		if (this.leaseOwner) return;
		if (!(await this.ensureDevicePlayer('replace'))) return;
		const requestNumber = ++this.similarRequest;
		if (!network.online) {
			this.notice = 'Connect to play similar tracks.';
			return;
		}
		const generation = this.intentGeneration;
		const keepCurrent = this.current?.id === item.id;
		const isLatest = () =>
			this.similarRequest === requestNumber && this.intentGeneration === generation;
		try {
			const exclude = this.recommendationExclude();
			const result = await request<RecommendationResponse>(
				`/recommendations/similar?trackId=${encodeURIComponent(item.id)}&limit=10${
					exclude ? `&exclude=${encodeURIComponent(exclude)}` : ''
				}`
			);
			if (!isLatest()) return;
			const upcoming = result.items.map((entry) => queueItemFromRecommendation(entry, 'queue'));
			const context: PlayContext = {
				kind: 'similar',
				title: `Similar to “${item.title}”`
			};
			if (keepCurrent) {
				if (upcoming.length === 0) {
					this.notice = 'No similar tracks found.';
					return;
				}
				if (await this.dispatchReplaceUpcoming(result.items.map((entry) => entry.id))) {
					if (!isLatest()) return;
					this.playContext = context;
					this.persist();
					this.broadcastQueue();
					return;
				}
				this.queue = [...this.queue.slice(0, this.index + 1), ...upcoming];
				this.playContext = context;
				this.shuffleRestore = null;
				this.persist();
				this.broadcastQueue();
				return;
			}
			const seedTrack = item.track ?? (await request<Track>(`/tracks/${item.id}`));
			if (!isLatest()) return;
			const seed = queueItemFromTrack(seedTrack, item.source);
			await this.playQueue([seed, ...upcoming], 0, 0, context);
		} catch (error) {
			if (!isLatest()) return;
			if (keepCurrent) {
				this.notice = "Couldn't load similar tracks.";
				return;
			}
			this.setFailure(
				error instanceof ApiError ? error.message : "Couldn't load similar tracks.",
				error instanceof ApiError && (error.code === 'network' || error.status === 0)
					? 'network'
					: 'recommendations',
				'Try again in a moment.'
			);
		}
	}

	async resumeContinue(current: HomeContinue): Promise<void> {
		if (this.leaseMode === 'station') stopStationPlayback();
		if (this.leaseOwner) return;
		const accountKey = session.accountKey;
		if (!accountKey) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		const stillResuming = () =>
			generation === this.intentGeneration && session.accountKey === accountKey;
		try {
			const track = await request<Track>(`/tracks/${encodeURIComponent(current.trackId)}`);
			if (!stillResuming()) return;
			let tracks = [track];
			let index = 0;
			if (current.albumId) {
				const album = await request<{ tracks: Track[] }>(
					`/albums/${encodeURIComponent(current.albumId)}`
				).catch((error: unknown) => {
					if (error instanceof ApiError && error.status === 401) throw error;
					return null;
				});
				if (!stillResuming()) return;
				const found = album?.tracks.findIndex((entry) => entry.id === current.trackId) ?? -1;
				if (album && found >= 0) {
					tracks = album.tracks;
					index = found;
				}
			}
			await this.playFromTracks(tracks, index, 'shelf', current.positionMs, {
				kind: 'shelf',
				title: 'Continue listening',
				href: '/'
			});
		} catch (error) {
			if (!stillResuming()) return;
			if (error instanceof ApiError && error.status === 401) {
				session.markSignedOut();
				return;
			}
			this.setFailure(
				error instanceof ApiError ? error.message : "Couldn't resume this track.",
				error instanceof ApiError && (error.code === 'network' || error.status === 0)
					? 'network'
					: 'resume',
				'Try again in a moment.'
			);
		}
	}

	private async startCurrent(
		positionMs: number,
		requestIdOverride?: string,
		preferCompatible = false,
		recordStart = true
	): Promise<void> {
		if (this.leaseOwner) return;
		const item = this.current;
		const audio = this.audio;
		if (!item || !audio) return;
		this.handoffTrace = true;
		this.trackEnded = false;
		this.bufferedEndMs = 0;
		const warmed = this.upcoming;
		const warmedTrack = warmed?.item === item && warmed.accountKey === session.accountKey
			? warmed.track : undefined;
		this.cancelUpcomingPreparation();
		this.cancelStallRecovery();
		audio.pause();
		this.playing = false;
		if (!session.signedIn) {
			this.setFailure('Sign in to listen.', 'session');
			return;
		}
		if (item.unavailable) {
			this.setFailure("This track isn't downloaded.", 'unavailable');
			return;
		}
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		const attempt = this.beginStartAttempt(item, requestIdOverride);
		const preferLocal = item.offline || !network.online || session.offline;
		if (preferLocal) {
			const local = await downloads.resolveAudio(item.id, item.renditionId);
			if (!this.attemptIsCurrent(attempt)) return;
			if (local) {
				await this.startLocal(item, local.url, local.durationMs, positionMs, attempt);
				return;
			}
		}
		if (!network.online || session.offline) {
			this.startAttempt = null;
			this.setFailure('Connect to play.', 'offline', 'Reconnect, then retry the track.');
			return;
		}
		this.clearFailure();
		try {
			// A pre-warmed paused plan for this exact start (same requestId)
			// is reused as-is: no second negotiation, and its session must NOT
			// be stopped by the parallel stop below.
			const precached =
				requestIdOverride !== undefined &&
				this.pausedPrewarm?.started &&
				this.pausedPrewarm.trackId === item.id &&
				this.pausedPrewarm.requestId === requestIdOverride
					? this.pausedPrewarm.started
					: null;
			if (!precached && this.pausedPrewarm && this.pausedPrewarm.trackId !== item.id) {
				this.clearPausedPrewarm();
			}
			// Track metadata and stopping the previous session are independent
			// round trips: run them together, not one after the other.
			const trackTask = item.track
				? Promise.resolve(item.track)
				: (async () => {
						const track =
							warmedTrack ??
							(await request<Track>(`/tracks/${encodeURIComponent(item.id)}`, {
								signal: attempt.controller.signal
							}));
						if (this.attemptIsCurrent(attempt)) {
							item.track = track;
							item.durationMs = track.durationMs;
							item.artistId = track.artist?.id ?? item.artistId;
							item.albumId = track.album?.id ?? item.albumId;
							// A transferred (materialised) item has no cover until this read.
							item.artUrl ??= trackArtUrl(track.album?.id ?? null, track.id);
							this.queue = [...this.queue];
						}
						return track;
					})();
			const stopTask = precached ? Promise.resolve() : this.stopSession(false, false);
			await Promise.all([trackTask, stopTask]);
			if (!this.attemptIsCurrent(attempt)) return;
			if (!session.signedIn) {
				this.setFailure('Session expired. Sign in again.', 'session');
				return;
			}
			this.buffering = true;
			let started: PlaybackStartResponse;
			if (precached) {
				started = precached;
				handoffMark('playback.precached');
			} else {
				const body: PlaybackStartRequest = {
					trackId: item.id,
					positionMs: Math.max(0, positionMs),
					requestId: attempt.requestId,
					audioFormats: detectAudioFormats()
				};
				if (preferCompatible) body.preferCompatible = true;
				handoffMark('playback.negotiate');
				started = await request<PlaybackStartResponse>('/playback/start', {
					method: 'POST',
					csrf: session.csrf,
					body,
					signal: attempt.controller.signal
				});
			}
			this.pausedPrewarm = null;
			if (!this.attemptIsCurrent(attempt)) return;
			handoffMark('playback.negotiated');
			this.playSession = started;
			this.playRequestId = attempt.requestId;
			this.sequence = 0;
			this.lastReportAt = Date.now();
			const progressive = started.rangeSupported === false;
			if (preferCompatible || progressive) this.preferCompatibleStream = true;
			this.progressiveReleased = false;
			this.basePositionMs = progressive ? started.timebase.basePositionMs : 0;
			this.durationMs = started.durationMs;
			this.positionMs = progressive ? this.basePositionMs : Math.max(0, positionMs);
			this.queue = [...this.queue];
			this.streamHasPlayed = false;
			audio.src = started.streamUrl;
			audio.load();
			handoffMark('playback.src');
			const attemptedSrc = audio.src;
			const offsetMs = progressive
				? Math.max(0, positionMs - this.basePositionMs)
				: Math.max(0, positionMs);
			const playId = started.playSessionId;
			const seek = () => {
				if (this.audio !== audio || this.playSession?.playSessionId !== playId) return;
				if (offsetMs > 0) {
					try {
						audio.currentTime = offsetMs / 1000;
					} catch {
						// The loaded metadata event retries below.
					}
				}
			};
			if (audio.readyState >= 1) seek();
			else audio.addEventListener('loadedmetadata', seek, { once: true });
			this.userPaused = false;
			handoffMark('playback.play');
			try {
				await audio.play();
			} catch (error) {
				if (!this.attemptIsCurrent(attempt)) return;
				if (error instanceof DOMException && error.name === 'NotAllowedError') {
					this.deviceBlocked = true;
					this.userPaused = true;
					this.notice = 'Tap to play.';
					this.playing = false;
				} else {
					this.handlePlaybackFailure(error);
					return;
				}
			}
			if (!this.attemptIsCurrent(attempt)) {
				if (audio.src === attemptedSrc) audio.pause();
				return;
			}
			this.startAttempt = null;
			this.persist();
			this.syncMediaSession();
			if (recordStart) {
				this.recordHistory('start');
				void this.flushHistory();
			}
		} catch (error) {
			if (!this.attemptIsCurrent(attempt)) return;
			this.playRequestId = null;
			const local = await downloads.resolveAudio(item.id, item.renditionId);
			if (!this.attemptIsCurrent(attempt)) return;
			if (local) {
				await this.startLocal(item, local.url, local.durationMs, positionMs, attempt);
				return;
			}
			this.startAttempt = null;
			this.buffering = false;
			this.playing = false;
			if (error instanceof ApiError) {
				if (error.status === 401) {
					if (
						accountKey !== null &&
						session.accountKey === accountKey &&
						session.csrf === csrf
					) {
						session.markSignedOut();
					}
					this.setFailure('Session expired. Sign in again.', 'session');
				} else if (error.status === 415) {
					const serverCopy = error.message?.trim();
					const message =
						serverCopy && !/this format can't play here/i.test(serverCopy)
							? serverCopy
							: "Jellyfin couldn't play or convert this track.";
					this.setFailure(message, 'unsupported', 'Try again, or choose another track.');
				} else if (error.status === 404 || error.status === 403) {
					this.setFailure(
						"This track isn't available.",
						'not_found',
						'It may have been moved or hidden in Jellyfin.'
					);
				} else if (error.code === 'network' || error.status === 0) {
					this.setFailure("Can't reach your server.", 'network', 'Check your connection, then retry.');
				} else {
					this.setFailure(error.message, 'generic');
				}
			} else {
				this.setFailure(
					"Couldn't start playback.",
					'generic',
					'Playback stopped before audio began. Try again.'
				);
			}
		}
	}

	private async startLocal(
		item: QueueItem,
		url: string,
		durationMs: number,
		positionMs: number,
		attempt?: StartAttempt
	): Promise<void> {
		if (this.leaseOwner) return;
		const audio = this.audio;
		if (!audio) return;
		if (attempt && !this.attemptIsCurrent(attempt)) return;
		this.cancelStallRecovery();
		this.buffering = true;
		this.playRequestId = null;
		this.basePositionMs = 0;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.clearFailure();
		try {
			await this.stopSession(false, false);
			if (attempt && !this.attemptIsCurrent(attempt)) return;
			this.playSession = null;
			this.sequence = 0;
			this.lastReportAt = 0;
			this.durationMs = durationMs || item.durationMs || 0;
			this.positionMs = Math.max(0, positionMs);
			this.queue = [...this.queue];
			audio.src = url;
			audio.load();
			const localSrc = audio.src;
			const seek = () => {
				if (positionMs > 0) {
					try {
						audio.currentTime = positionMs / 1000;
					} catch {
						// Metadata may still be loading.
					}
				}
			};
			if (audio.readyState >= 1) seek();
			else audio.addEventListener('loadedmetadata', seek, { once: true });
			this.userPaused = false;
			try {
				await audio.play();
			} catch (playError) {
				if (attempt && !this.attemptIsCurrent(attempt)) return;
				if (playError instanceof DOMException && playError.name === 'NotAllowedError') {
					this.deviceBlocked = true;
					this.userPaused = true;
					this.notice = 'Tap to play.';
					this.playing = false;
					this.buffering = false;
					this.startAttempt = null;
					return;
				}
				throw playError;
			}
			if (attempt && !this.attemptIsCurrent(attempt)) {
				if (audio.src === localSrc) audio.pause();
				return;
			}
			this.startAttempt = null;
			this.recordHistory('start');
			void this.flushHistory();
			this.persist();
			this.syncMediaSession();
			// A downloaded song's thin manifest song is replaced by the full
			// read here, so advancing the downloaded queue refreshes each
			// heart online; offline the thin song (and its heart) remains.
			this.enrichCurrentIfThin();
		} catch {
			if (attempt && !this.attemptIsCurrent(attempt)) return;
			this.startAttempt = null;
			this.buffering = false;
			this.playing = false;
			this.setFailure(
				"Couldn't play this download.",
				'generic',
				'The saved file is unavailable. Try again or download it again.'
			);
		}
	}

	private async handleEnded(): Promise<void> {
		if (this.leaseOwner || !this.current || this.trackEnded) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.flushSeek();
		this.trackEnded = true;
		this.playing = false;
		this.buffering = false;
		this.userPaused = true;
		this.persist();
		this.syncMediaSession();
		const ending = this.stopSession(true, true);
		this.ending = ending;
		await ending;
		if (this.ending === ending) this.ending = null;
		if (generation !== this.intentGeneration) return;
		// Repeat is read after stop resolves: toggling it while the stop is in
		// flight still decides this natural end.
		if (this.repeat === 'one') {
			if (!this.current) return;
			this.positionMs = 0;
			this.durationMs = this.current.durationMs ?? 0;
			this.userPaused = false;
			this.notice = null;
			await this.startCurrent(0);
			return;
		}
		if (this.repeat === 'all') {
			const wrap = await this.findQueueWrap(generation);
			if (wrap === null) return;
			if (wrap < 0) {
				this.playing = false;
				this.userPaused = true;
				this.notice = 'Queue finished.';
				this.persist();
				return;
			}
			this.index = wrap;
			this.positionMs = 0;
			this.durationMs = this.current?.durationMs ?? 0;
			this.userPaused = false;
			this.notice = wrap > 0 ? this.skippedNotice(wrap) : null;
			await this.startCurrent(0);
			return;
		}
		const selection = await this.findQueueNeighbor(1, generation);
		if (!selection || generation !== this.intentGeneration) return;
		const { from, index: next } = selection;
		if (next >= 0) {
			this.index = next;
			this.positionMs = 0;
			this.durationMs = this.current?.durationMs ?? 0;
			this.userPaused = false;
			this.notice = next > from ? this.skippedNotice(next - from) : null;
			await this.startCurrent(0);
			return;
		}
		if (from < this.queue.length) {
			this.notice = this.skippedNotice(this.queue.length - from);
		}
		await this.continueQueue();
	}

	private async continueQueue(): Promise<void> {
		if (this.leaseOwner) return;
		const item = this.current;
		if (!item || this.continuing) return;
		// Repeat all/one handle the natural end themselves; continuation only
		// belongs to an ordinary end with repeat off.
		if (this.repeat !== 'off') return;
		this.cancelStallRecovery();
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		const skipped = this.notice?.startsWith('Skipped') ? this.notice : null;
		if (!this.autoplayContinuation || !network.online || session.offline || !session.signedIn) {
			this.playing = false;
			this.userPaused = true;
			this.notice = skipped ? `${skipped}. Queue finished.` : 'Queue finished.';
			return;
		}
		this.continuing = true;
		try {
			const exclude = this.recommendationExclude();
			const result = await request<RecommendationResponse>(
				`/recommendations/next?seedTrackId=${encodeURIComponent(item.id)}&limit=10${
					exclude ? `&exclude=${encodeURIComponent(exclude)}` : ''
				}`
			);
			if (generation !== this.intentGeneration || !this.autoplayContinuation) return;
			if (result.items.length === 0) {
				this.playing = false;
				this.notice = 'Queue finished.';
				this.persist();
				return;
			}
			const additions = result.items.map((entry) =>
				queueItemFromRecommendation(entry, 'queue')
			);
			if (devices.isPlayer && devices.canControl) {
				let dispatched = true;
				this.deviceReportHold = true;
				try {
					for (const addition of additions) {
						const outcome = await devices.dispatch('queue_add', { trackId: addition.id, at: 'end' });
						if (outcome.status !== 'applied') dispatched = false;
					}
				} finally {
					this.deviceReportHold = false;
				}
				await devices.fetchSnapshot();
				this.adoptServerQueue(devices.playback);
				if (dispatched && generation === this.intentGeneration && this.autoplayContinuation) {
					const start = Math.max(0, this.queue.length - additions.length);
					this.index = start;
					this.positionMs = 0;
					this.durationMs = this.current?.durationMs ?? 0;
					this.userPaused = false;
					this.resetRecoveryCounters();
					this.decoderDowngradeAttempted = false;
					this.preferCompatibleStream = false;
					this.resetProgressiveSeek();
					await this.startCurrent(0);
					return;
				}
			}
			const continuationStart = this.queue.length;
			this.queue = [...this.queue, ...additions];
			// Appends are never scattered into the shuffled order.
			this.shuffleRestore = null;
			this.index = continuationStart;
			this.positionMs = 0;
			this.durationMs = this.current?.durationMs ?? 0;
			this.userPaused = false;
			this.resetRecoveryCounters();
			this.decoderDowngradeAttempted = false;
			this.preferCompatibleStream = false;
			this.resetProgressiveSeek();
			await this.startCurrent(0);
		} catch (error) {
			if (generation !== this.intentGeneration) return;
			this.playing = false;
			this.setFailure(
				error instanceof ApiError ? error.message : "Couldn't continue the queue.",
				error instanceof ApiError && (error.code === 'network' || error.status === 0)
					? 'network'
					: 'generic',
				'Try again, or choose another track.'
			);
		} finally {
			if (generation === this.intentGeneration) this.continuing = false;
		}
	}

	private async handleAudioError(): Promise<void> {
		if (this.leaseOwner || !this.current || this.userPaused || this.stopInFlight) return;
		if (this.audio?.error?.code === 1) return;
		this.cancelStallRecovery();
		this.buffering = false;
		if (!this.playSession) {
			this.playing = false;
			this.setFailure(
				'Playback stopped.',
				'generic',
				'The audio stream was interrupted. Try again.'
			);
			return;
		}
		await this.recoverInterruption(this.classifyAudioError());
	}

	async retry(): Promise<void> {
		if (this.leaseOwner) return;
		const item = this.current;
		const audio = this.audio;
		if (!item || !audio) return;
		if (this.trackEnded) {
			await this.resume();
			return;
		}
		this.cancelPendingStart();
		this.cancelStallRecovery();
		this.cancelProgressiveSeekRestart();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.progressiveSeekPending = false;
		this.clearFailure();
		this.notice = null;
		this.buffering = true;
		const attempt = this.beginStartAttempt(item, this.playRequestId ?? undefined);
		const offline = !network.online || session.offline;
		try {
			const local = await downloads.resolveAudio(item.id, item.renditionId);
			if (!this.attemptIsCurrent(attempt)) return;
			if (local && (item.offline || offline)) {
				await this.startLocal(item, local.url, local.durationMs, this.positionMs, attempt);
				return;
			}
			if (offline) {
				this.startAttempt = null;
				this.buffering = false;
				this.playing = false;
				this.setFailure('Connect to play.', 'offline', 'Reconnect, then retry the track.');
				return;
			}
			const play = this.playSession;
			if (play) {
				if (play.rangeSupported === false) {
					await this.startCurrent(
						this.positionMs,
						this.playRequestId ?? undefined,
						true,
						false
					);
					return;
				}
				const probe = await this.probeStream(play);
				if (!this.attemptIsCurrent(attempt)) return;
				if (this.playSession?.playSessionId !== play.playSessionId || this.current?.id !== item.id) return;
				if (probe === 'invalid') {
					await this.startCurrent(
						this.positionMs,
						this.playRequestId ?? undefined,
						this.shouldPreferCompatible(),
						false
					);
					return;
				}
				this.startAttempt = null;
				this.loadStream(play, this.positionMs);
				return;
			}
			await this.startCurrent(
				this.positionMs,
				undefined,
				this.shouldPreferCompatible(),
				true
			);
		} catch {
			if (!this.attemptIsCurrent(attempt)) return;
			this.startAttempt = null;
			this.buffering = false;
			this.playing = false;
			this.setFailure(
				"Playback didn't resume.",
				'generic',
				'The player could not reconnect to the audio. Try again.'
			);
		}
	}

	private async stopSession(completed: boolean, record: boolean): Promise<void> {
		this.cancelStallRecovery();
		const play = this.playSession;
		if (!play) return;
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		const playId = play.playSessionId;
		const stop = {};
		let revoked = false;
		this.stopInFlight = stop;
		try {
			this.sequence += 1;
			await request<void>('/playback/stop', {
				method: 'POST',
				csrf: session.csrf,
				timeoutMs: 3_000,
				body: {
					playSessionId: play.playSessionId,
					sequence: this.sequence,
					positionMs: this.positionMs,
					completed
				}
			});
		} catch (error) {
			// Stop is idempotent; local playback still clears. A revoked app
			// session is different: mirror progress and clear auth only if the
			// same account/session is still current.
			if (
				error instanceof ApiError &&
				error.status === 401 &&
				accountKey !== null &&
				session.accountKey === accountKey &&
				session.csrf === csrf
			) {
				revoked = true;
			}
		} finally {
			if (this.playSession?.playSessionId === playId) {
				this.playSession = null;
				if (!this.progressiveReleased) this.playRequestId = null;
				this.basePositionMs = 0;
				this.playing = false;
				this.buffering = false;
				if (record) this.recordHistory(completed ? 'complete' : 'skip');
				this.persist();
				void this.flushHistory();
			}
			if (this.stopInFlight === stop) this.stopInFlight = null;
			if (revoked && session.accountKey === accountKey && session.csrf === csrf) {
				session.markSignedOut();
			}
		}
	}

	private async report(force: boolean, keepalive = false): Promise<void> {
		if (this.leaseOwner) return;
		const play = this.playSession;
		if (!play) return;
		const accountKey = session.accountKey;
		const csrf = session.csrf;
		const now = Date.now();
		if (this.reportInFlight) {
			if (force && !keepalive) this.reportQueued = true;
			return;
		}
		if (!force && now - this.lastReportAt < 10_000) return;
		this.lastReportAt = now;
		this.sequence += 1;
		this.reportInFlight = true;
		try {
			await request<void>('/playback/progress', {
				method: 'POST',
				csrf: session.csrf,
				keepalive,
				timeoutMs: 4_000,
				body: {
					playSessionId: play.playSessionId,
					sequence: this.sequence,
					positionMs: this.positionMs,
					isPaused: this.audio?.paused ?? true
				}
			});
		} catch (error) {
			if (error instanceof ApiError) {
				if (
					error.status === 401 &&
					!this.leaseOwner &&
					accountKey !== null &&
					session.accountKey === accountKey &&
					session.csrf === csrf
				) {
					session.markSignedOut();
				} else if (
					error.code === 'playback_replaced' &&
					!this.leaseOwner &&
					this.playSession?.playSessionId === play.playSessionId &&
					session.accountKey === accountKey &&
					session.csrf === csrf
				) {
					this.playSession = null;
					this.audio?.pause();
					this.setFailure(
						'Playback moved to another device.',
						'replaced',
						'This track is now playing somewhere else. Play it here to take over.'
					);
				}
			}
		} finally {
			this.reportInFlight = false;
			if (this.reportQueued && !this.leaseOwner) {
				this.reportQueued = false;
				void this.report(true, false);
			}
		}
	}

	private recordHistory(event: 'start' | 'complete' | 'skip'): void {
		if (this.leaseOwner) return;
		if (event === 'start' && this.deviceSuppressHistoryStart > 0) {
			// A transfer continues the same listen on the new device.
			this.deviceSuppressHistoryStart -= 1;
			return;
		}
		const item = this.current;
		if (!item || !this.accountKey) return;
		const entry: HistoryEvent = {
			eventId: `evt-${crypto.randomUUID()}`,
			trackId: item.id,
			albumId: item.albumId,
			artistId: item.artistId,
			event,
			positionMs: this.positionMs,
			source: item.source,
			at: new Date().toISOString(),
			historySegmentId: devices.playback?.historySegmentId ?? null
		};
		this.pendingHistory.push(entry);
		writeJson(historyEventPrefix(this.accountKey) + entry.eventId, entry);
	}

	async flushHistory(): Promise<void> {
		if (this.leaseOwner) return;
		const key = this.accountKey;
		const csrf = session.csrf;
		const events = this.pendingHistory;
		if (!key || !csrf || !network.online || !events.length) return;
		if (this.historyUpload?.events === events) return this.historyUpload.task;
		const task = this.uploadHistory(key, csrf, events);
		this.historyUpload = { events, task };
		try {
			await task;
		} finally {
			if (this.historyUpload?.task === task) this.historyUpload = null;
		}
	}

	private async uploadHistory(key: string, csrf: string, events: HistoryEvent[]): Promise<void> {
		const current = () =>
			this.accountKey === key && session.accountKey === key && session.csrf === csrf &&
			this.pendingHistory === events && !this.leaseOwner;
		while (current() && network.online && events.length > 0) {
			const batch = events.slice(0, 50);
			try {
				await request<void>('/history/events', {
					method: 'POST',
					csrf,
					body: { events: batch }
				});
				if (!current()) return;
				events.splice(0, batch.length);
				removeStoredHistory(key, batch);
			} catch {
				return;
			}
		}
	}

	persist(): void {
		if (!this.accountKey) return;
		this.devicePersistGeneration += 1;
		writeJson(storageKey(this.accountKey), {
			items: this.queue,
			index: this.index,
			positionMs: this.positionMs,
			trackEnded: this.trackEnded,
			context: this.playContext,
			updatedAt: new Date().toISOString()
		} satisfies StoredQueue);
		this.scheduleDeviceReport();
	}

	// ---- Devices ("Play on") ------------------------------------------------
	// This player is a commanded local output: it reports discrete state to
	// the account authority, executes remote commands through the same public
	// methods a tap uses, fences itself silent on a newer epoch, and claims
	// the epoch before starting audio on an explicit local play.

	/** This device's learned transfer start latency (EMA, persisted). */
	private leadStorageKey(): string {
		return `music.handoffLead.${this.accountKey ?? session.accountKey ?? devices.deviceId ?? 'device'}`;
	}

	private readLeadMs(): number | null {
		try {
			const raw = typeof localStorage === 'undefined' ? null : localStorage.getItem(this.leadStorageKey());
			if (raw === null) return null;
			const value = Number(raw);
			return Number.isFinite(value) && value >= 0 ? value : null;
		} catch {
			return null;
		}
	}

	private recordLeadSample(sampleMs: number): void {
		const next = updatedLeadMs(this.readLeadMs(), sampleMs);
		if (next === null) return;
		try {
			if (typeof localStorage !== 'undefined') localStorage.setItem(this.leadStorageKey(), String(next));
		} catch {
			// The lead is an optimisation; losing it only costs the next
			// transfer its head start.
		}
	}

	private startReconcileTimer(): void {
		if (this.reconcileTimer || typeof window === 'undefined') return;
		this.reconcileTimer = setInterval(() => this.checkDeviceReconcile(), 5_000);
	}

	private bindDevices(): void {
		devices.provider = {
			mode: (): DeviceMode =>
				this.leaseOwner?.mode ?? (devices.isPlayer ? 'player' : 'controller'),
			blocked: () => this.deviceBlocked,
			audible: () => Boolean(this.playing && !this.audio?.paused),
			playing: () => this.playing,
			supportsVolume: () => this.deviceSupportsVolume ?? false,
			volumePercent: () =>
				this.deviceSupportsVolume ? Math.round(this.volume * 100) : null,
			buildReport: (applied, origin) => this.buildDeviceReport(applied, origin),
			reconcile: () => this.checkDeviceReconcile()
		};
		devices.onCommand = (cmd) => this.applyDeviceCommand(cmd);
		devices.onFenced = () => void this.fenceToController();
		devices.onPlaybackApplied = (pb) => {
			this.adoptServerQueue(pb);
			// Every snapshot (including the one after an SSE reconnect) is a
			// reconciliation check: a lost report heals here at once.
			this.checkDeviceReconcile();
		};
	}

	get deviceIsBlocked(): boolean {
		return this.deviceBlocked;
	}

	private thinQueue(items: readonly QueueItem[]): DeviceQueueEntry[] {
		return items.slice(0, 500).map((item) => ({
			entryId: ensureEntryId(item),
			trackId: item.id,
			title: item.title,
			subtitle: item.subtitle,
			durationMs: item.durationMs,
			source: item.source
		}));
	}

	private buildDeviceReport(
		appliedCommandId: string | null,
		origin: StateReport['origin']
	): StateReport | null {
		const epoch = devices.holdingEpoch || devices.epoch;
		if (!epoch) return null;
		const current = this.current;
		return {
			clientId: devices.clientId ?? undefined,
			deviceId: devices.deviceId ?? undefined,
			epoch,
			appliedCommandId,
			revisionApplied: devices.revision,
			origin,
			audible: Boolean(this.playing && !this.audio?.paused),
			blocked: this.deviceBlocked,
			entryId: current ? ensureEntryId(current) : null,
			playing: this.playing,
			positionMs: Math.max(0, Math.round(this.positionMs)),
			shuffle: this.shuffle,
			repeat: this.repeat,
			autoplayContinuation: this.autoplayContinuation,
			ended: this.trackEnded,
			queue: this.thinQueue(this.queue),
			currentIndex: this.index,
			context: this.playContext
		};
	}

	private scheduleDeviceReport(): void {
		if (this.leaseOwner || this.deviceReportHold) return;
		if (!devices.available || !devices.deviceId) return;
		if (this.deviceReportTimer) clearTimeout(this.deviceReportTimer);
		this.deviceReportTimer = setTimeout(() => {
			this.deviceReportTimer = null;
			void this.reportDeviceState();
		}, 400);
	}

	private async reportDeviceState(opts: { keepalive?: boolean } = {}): Promise<void> {
		const applied = this.devicePendingApplied;
		this.devicePendingApplied = null;
		const report = this.buildDeviceReport(applied, this.deviceApplyingRemote ? 'remote' : 'local');
		if (!report) return;
		const generation = this.devicePersistGeneration;
		const isTransferProof = applied !== null && applied === this.deviceTransferCommandId;
		if (isTransferProof) handoffMark('transfer.proof-sent');
		this.deviceReportInFlight = true;
		try {
			// The store retries a retryable failure (same report, by
			// generation) with bounded backoff; a newer persist cancels it.
			const acked = await devices.reportState(report, {
				keepalive: opts.keepalive ?? false,
				generation
			});
			if (isTransferProof) handoffMark(acked ? 'transfer.proof-acked' : 'transfer.proof-failed');
			if (acked && isTransferProof) this.deviceTransferCommandId = null;
			if (!acked) return;
			if (generation > this.deviceReportedGeneration) {
				this.deviceReportedGeneration = generation;
			}
			// A snapshot deferred behind this now-reported change applies with
			// fresh eyes: the server may have moved while we were reporting.
			if (this.deviceAdoptionDeferred && this.deviceReportedGeneration >= this.devicePersistGeneration) {
				this.deviceAdoptionDeferred = false;
				await devices.fetchSnapshot();
				await this.adoptServerQueue(devices.playback);
			}
		} finally {
			this.deviceReportInFlight = false;
		}
	}

	/**
	 * Send the pending device report now instead of at the debounce deadline.
	 * Pagehide/visibility-hidden call this with keepalive so a reload inside
	 * the debounce window cannot strand the newest local state server-side.
	 */
	private flushDeviceReport(): void {
		this.cancelDeviceReport();
		void this.reportDeviceState({ keepalive: true });
	}

	/**
	 * Controllers extrapolate the position from the last report, so a stall or
	 * buffering on the playing device would otherwise leave them ahead of the
	 * audio until the next event. While audibly playing, compare the audio with
	 * the server's own projection and send a correction when they differ by
	 * more than DEVICE_DRIFT_MS. A correction re-anchors the position only: it
	 * does not bump the revision or touch the queue.
	 */
	/**
	 * Heal a split between the audible truth here and the server record.
	 * A lost play/pause report used to strand the server on the wrong state
	 * forever (the drift check below only ran when the SERVER said playing).
	 * Now the active player compares itself with the server record on every
	 * heartbeat, drift check, snapshot and 5 s tick: when they persistently
	 * disagree — server revision unchanged for >= 3 s, seen twice in a row,
	 * and no local change pending — it sends one full report. A
	 * server-originated change bumps the revision and resets the clock, so
	 * a controller's pause/next (adopted locally) always wins until applied.
	 */
	private checkDeviceReconcile(): void {
		if (this.leaseOwner || !devices.available || !devices.isPlayer) {
			this.deviceReconcileSeen = 0;
			return;
		}
		const now = Date.now();
		if (now - this.lastReconcileCheckAt < 1_000) return;
		this.lastReconcileCheckAt = now;
		const pb = devices.playback;
		if (!pb) {
			this.deviceReconcileSeen = 0;
			return;
		}
		// Mid-start states are transient: the report at the end of the start
		// owns the truth, not a reconciliation mid-flight.
		if (this.startAttempt || this.buffering) return;
		const revisionChanged = devices.revision !== this.deviceReconcileRevision;
		if (revisionChanged) {
			this.deviceReconcileRevision = devices.revision;
			this.deviceReconcileSinceMs = now;
		}
		const localPlaying = this.playing;
		const localEntryId = this.current ? ensureEntryId(this.current) : null;
		const localSignature = this.localDeviceSignature();
		const serverSignature = queueSignature(pb.queue);
		const mismatch = deviceStateMismatch({
			localPlaying,
			localEntryId,
			localQueueSignature: localSignature,
			serverPlaying: pb.playing,
			serverEntryId: pb.entryId,
			serverQueueSignature: serverSignature
		});
		if (!mismatch) {
			this.deviceReconcileSeen = 0;
			return;
		}
		this.deviceReconcileSeen = revisionChanged ? 1 : this.deviceReconcileSeen + 1;
		const decision = deviceReconcileDecision({
			localPlaying,
			localEntryId,
			localQueueSignature: localSignature,
			serverPlaying: pb.playing,
			serverEntryId: pb.entryId,
			serverQueueSignature: serverSignature,
			serverRevisionUnchanged: !revisionChanged,
			serverRevisionAgeMs: now - this.deviceReconcileSinceMs,
			consecutiveMismatches: this.deviceReconcileSeen,
			localDirty: this.deviceReportTimer !== null || this.deviceReportInFlight,
			applyingRemote: this.deviceApplyingRemote,
			reportHold: this.deviceReportHold,
			isPlayer: true
		});
		if (decision === 'send-full-report') {
			this.deviceReconcileSeen = 0;
			handoffMark('reconcile.send');
			void this.reportDeviceState();
		}
	}

	private maybeCorrectDeviceDrift(): void {
		this.checkDeviceReconcile();
		if (this.leaseOwner || this.buffering || !this.playing || this.audio?.paused) return;
		if (!devices.available || !devices.isPlayer || this.deviceReportHold || this.deviceApplyingRemote) return;
		const pb = devices.playback;
		if (!pb || !pb.playing) return;
		const now = Date.now();
		if (now - this.lastDriftCheckAt < DEVICE_DRIFT_CHECK_MS) return;
		this.lastDriftCheckAt = now;
		const expected = devices.projectPosition(pb, this.durationMs || null);
		if (Math.abs(this.positionMs - expected) <= DEVICE_DRIFT_MS) return;
		const report = this.buildDeviceReport(null, 'auto');
		if (!report) return;
		void devices.reportState({ ...report, correction: true });
	}

	private localDeviceSignature(): string {
		return queueSignature(
			this.queue.map((item) => ({ entryId: ensureEntryId(item), trackId: item.id }))
		);
	}

	private cancelDeviceReport(): void {
		if (this.deviceReportTimer) clearTimeout(this.deviceReportTimer);
		this.deviceReportTimer = null;
	}

	private materializeQueue(entries: readonly DeviceQueueEntry[]): QueueItem[] {
		return entries.map((entry) => ({
			entryId: entry.entryId,
			id: entry.trackId,
			title: entry.title,
			subtitle: entry.subtitle || 'Song',
			artUrl: null,
			durationMs: entry.durationMs,
			artistId: null,
			albumId: null,
			track: null,
			source:
				entry.source === 'album' || entry.source === 'search' || entry.source === 'shelf' ||
				entry.source === 'download' || entry.source === 'queue'
					? entry.source
					: 'queue'
		}));
	}

	/**
	 * Fill every downloaded queue entry's thin manifest song with the full
	 * server read (the real favorite state for its heart). Fire-and-forget
	 * after playback starts, and only online: offline the thin songs stay
	 * until the next start enriches them.
	 */
	private enrichDownloadedQueue(): void {
		if (this.leaseOwner || !network.online || session.offline) return;
		for (const item of this.queue) {
			if (item.source === 'download' && !item.unavailable && needsTrackEnrich(item)) {
				this.enrichItemArt(item);
			}
		}
	}

	private enrichItemArt(item: QueueItem, attempt = 0): void {
		if (!item || !needsTrackEnrich(item) || !session.signedIn) return;
		void request<Track>(`/tracks/${encodeURIComponent(item.id)}`)
			.then((track) => {
				// this.queue holds $state proxies, so the raw item passed in never
				// matches includes(): find the live entry by its stable ids.
				const live = this.queue.find(
					(entry) => entry.id === item.id && (entry.entryId ?? null) === (item.entryId ?? null)
				);
				if (this.leaseOwner || !live) return;
				live.track = track;
				if (live.source === 'download') {
					enrichedDownloadTracks.add(live.id);
					favorites.remember(track.id, track.favorite);
				}
				live.durationMs = track.durationMs;
				live.artistId = track.artist?.id ?? live.artistId;
				live.albumId = track.album?.id ?? live.albumId;
				live.artUrl ??= trackArtUrl(track.album?.id ?? null, track.id);
				this.queue = [...this.queue];
			})
			.catch(() => {
				// A device switch is exactly when reads fail: retry quietly a few
				// times; the thin display strings render meanwhile.
				if (attempt >= 3) return;
				setTimeout(() => {
					const live = this.queue.find(
						(entry) => entry.id === item.id && (entry.entryId ?? null) === (item.entryId ?? null)
					);
					if (live && needsTrackEnrich(live) && !this.leaseOwner) {
						this.enrichItemArt(live, attempt + 1);
					}
				}, [1200, 3000, 8000][attempt] ?? 8000);
			});
	}

	/** Adopt the server queue locally (claim-adopt and transfer share this). */
	private adoptRemotePlayback(
		pb: DevicePlayback | null,
		opts: { atProjectedPosition: boolean; positionMsOverride?: number }
	): boolean {
		if (!pb || pb.queue.length === 0) return false;
		const items = this.materializeQueue(pb.queue);
		const index = pb.currentIndex >= 0 && pb.currentIndex < items.length ? pb.currentIndex : 0;
		this.queue = items;
		this.index = index;
		this.positionMs =
			opts.positionMsOverride !== undefined
				? Math.max(0, Math.round(opts.positionMsOverride))
				: opts.atProjectedPosition
					? devices.projectPosition(pb, items[index]?.durationMs ?? null)
					: pb.positionMs;
		this.durationMs = items[index]?.durationMs ?? 0;
		this.trackEnded = pb.ended;
		this.playContext = sanitizePlayContext(pb.context) ?? pb.context;
		this.shuffle = pb.shuffle;
		this.repeat = pb.repeat;
		this.autoplayContinuation = pb.autoplayContinuation;
		writeStoredValue(SHUFFLE_KEY, String(pb.shuffle));
		writeStoredValue(REPEAT_KEY, pb.repeat);
		writeStoredValue(AUTOPLAY_KEY, String(pb.autoplayContinuation));
		this.shuffleRestore = null;
		this.playSession = null;
		this.playRequestId = null;
		this.deviceBlocked = pb.blocked;
		this.deviceSyncedSignature = queueSignature(pb.queue);
		this.deviceBootPending = false;
		if (items[index]) this.enrichItemArt(items[index]);
		return true;
	}

	private prewarmIsCurrent(token: number, trackId: string, entryId: string | null): boolean {
		return (
			token === this.prewarmToken &&
			!this.leaseOwner &&
			!this.playing &&
			this.current?.id === trackId &&
			(this.current ? ensureEntryId(this.current) : null) === entryId
		);
	}

	private clearPausedPrewarm(): void {
		this.pausedPrewarm = null;
		this.prewarmToken += 1;
	}

	/**
	 * Pre-warm a PAUSED current entry so the next Play is instant: negotiate
	 * now (in the background) instead of at the press. A direct plan attaches
	 * the source paused with preload, so Play is just `play()` on a buffered
	 * element. A progressive (transcoded) plan is only cached — no live
	 * encoder slot is held while paused (the pause-release rule) — so Play
	 * pays the stream start (the encode spin-up) but not the negotiation.
	 * No history is recorded: that still happens in startCurrent on play.
	 */
	private prewarmPausedCurrent(reason: 'transfer' | 'restore' = 'transfer'): void {
		if (this.leaseOwner || this.playing || !this.current || !this.userPaused) return;
		// An ended track replays from zero as a fresh start; pre-warming it
		// at the end position would strand that replay on the old stream.
		if (this.trackEnded) return;
		// A transfer load happens while the server record still names the OLD
		// device (proof not yet committed), so remoteLive is true here: the
		// pending epoch is ours, and that is exactly when to pre-warm.
		if (devices.remoteLive && !(reason === 'transfer' && devices.pendingTransferEpoch > 0)) return;
		// At boot, only the server's active player pre-warms: an idle or
		// controller device's restored queue must not negotiate a stream
		// nobody asked for (and must not look like autoplay on launch).
		if (reason === 'restore' && !devices.isPlayer) return;
		const item = this.current;
		const audio = this.audio;
		if (!audio || item.unavailable) return;
		if (!network.online || session.offline || !session.signedIn) return;
		const entryId = ensureEntryId(item);
		// Already warm for this entry (attached direct stream, or a cached
		// progressive plan reusing the same requestId).
		if (this.pausedPrewarm?.trackId === item.id && this.pausedPrewarm.entryId === entryId) return;
		if (this.playSession?.trackId === item.id && audio.src) return;
		const token = ++this.prewarmToken;
		const requestId = crypto.randomUUID();
		const positionMs = Math.max(0, Math.round(this.positionMs));
		this.pausedPrewarm = { trackId: item.id, entryId, positionMs, requestId, started: null, token };
		handoffMark('prewarm.start');
		const attemptAudio = audio;
		void (async () => {
			// Downloaded rendition: attach it paused; resume plays it locally.
			if (item.offline) {
				const local = await downloads.resolveAudio(item.id, item.renditionId).catch(() => null);
				if (!this.prewarmIsCurrent(token, item.id, entryId)) return;
				if (local && this.audio === attemptAudio) {
					attemptAudio.pause();
					attemptAudio.src = local.url;
					attemptAudio.load();
					const seek = () => {
						if (positionMs > 0) {
							try {
								attemptAudio.currentTime = positionMs / 1000;
							} catch {
								// Metadata may still be loading.
							}
						}
					};
					if (attemptAudio.readyState >= 1) seek();
					else attemptAudio.addEventListener('loadedmetadata', seek, { once: true });
					handoffMark('prewarm.attached-local');
				}
				return;
			}
			try {
				const started = await request<PlaybackStartResponse>('/playback/start', {
					method: 'POST',
					csrf: session.csrf,
					body: {
						trackId: item.id,
						positionMs,
						requestId,
						audioFormats: detectAudioFormats()
					}
				});
				if (!this.prewarmIsCurrent(token, item.id, entryId) || !this.pausedPrewarm) return;
				this.pausedPrewarm.started = started;
				this.playSession = started;
				this.playRequestId = requestId;
				this.sequence = 0;
				this.lastReportAt = Date.now();
				const progressive = started.rangeSupported === false;
				this.basePositionMs = progressive ? started.timebase.basePositionMs : 0;
				if (started.durationMs) this.durationMs = started.durationMs;
				if (progressive) {
					// Cache only: attaching would hold a live encoder slot
					// while paused. Resume streams from this plan directly.
					this.preferCompatibleStream = true;
					this.progressiveReleased = true;
					handoffMark('prewarm.cached-progressive');
					return;
				}
				this.progressiveReleased = false;
				this.preferCompatibleStream = false;
				if (this.audio !== attemptAudio) return;
				attemptAudio.pause();
				attemptAudio.preload = 'auto';
				attemptAudio.src = started.streamUrl;
				attemptAudio.load();
				handoffMark('prewarm.attached-src');
				attemptAudio.addEventListener(
					'canplay',
					() => {
						if (
							this.pausedPrewarm?.token === token &&
							this.playSession?.playSessionId === started.playSessionId &&
							!this.playing
						) {
							handoffMark('prewarm.ready');
						}
					},
					{ once: true }
				);
				const seek = () => {
					if (this.audio !== attemptAudio || this.playSession?.playSessionId !== started.playSessionId) return;
					if (positionMs > 0) {
						try {
							attemptAudio.currentTime = positionMs / 1000;
						} catch {
							// Metadata may still be loading.
						}
					}
				};
				if (attemptAudio.readyState >= 1) seek();
				else attemptAudio.addEventListener('loadedmetadata', seek, { once: true });
			} catch {
				if (this.pausedPrewarm?.token === token) this.pausedPrewarm = null;
				handoffMark('prewarm.failed');
			}
		})();
	}

	private claimBodyFor(
		mode: 'adopt' | 'replace',
		items: readonly QueueItem[],
		index: number,
		context?: PlayContext | null,
		positionMs = 0,
		playing = true
	) {
		const at = Math.max(0, Math.min(index, Math.max(0, items.length - 1)));
		return {
			mode,
			queue: this.thinQueue(items),
			currentEntryId: items[at] ? ensureEntryId(items[at]) : null,
			positionMs,
			playing,
			shuffle: this.shuffle,
			repeat: this.repeat,
			autoplayContinuation: this.autoplayContinuation,
			context: context ?? this.playContext
		};
	}

	/** Claim-replace with adoption held, recording the synced signature. */
	private async claimQueue(
		items: readonly QueueItem[],
		index: number,
		context?: PlayContext | null,
		positionMs = 0,
		playing = true
	): Promise<boolean> {
		this.deviceReportHold = true;
		try {
			const ok = await devices.claim(
				this.claimBodyFor('replace', items, index, context, positionMs, playing)
			);
			if (ok) {
				this.deviceSyncedSignature = queueSignature(
					items.map((item) => ({ entryId: ensureEntryId(item), trackId: item.id }))
				);
				this.deviceBootPending = false;
			}
			return ok;
		} finally {
			this.deviceReportHold = false;
		}
	}

	/** Push a boot-winning local queue back as the synced server queue. */
	private async syncBootLocalQueue(): Promise<void> {
		if (!devices.available || !devices.isPlayer || this.queue.length === 0 || this.leaseOwner) {
			return;
		}
		const ok = await this.claimQueue(
			this.queue,
			this.index,
			this.playContext,
			this.positionMs,
			this.playing
		);
		if (ok) void this.reportDeviceState();
	}

	/**
	 * Gate an explicit local play: claim the epoch before any audio starts.
	 * Returns false when the claim lost and this device must stay a controller.
	 */
	private async ensureDevicePlayer(
		intent: 'adopt' | 'replace',
		opts: { items?: QueueItem[]; startIndex?: number; context?: PlayContext | null; positionMs?: number } = {}
	): Promise<boolean> {
		if (this.leaseOwner || this.deviceApplyingRemote) return true;
		if (!devices.available || !devices.deviceId) return true;
		if (devices.pendingTransferEpoch) return true;
		if (devices.isPlayer) {
			// Already the player: a new queue still has to become the server
			// queue. State reports only seed an empty server queue, so
			// without a claim-replace the server keeps the previous queue
			// and the next snapshot adoption would regress this device to
			// it. A failed claim (offline) never blocks local playback: the
			// synced-signature baseline keeps the stale server queue from
			// being adopted over the local one.
			if (intent === 'replace' && opts.items && opts.items.length > 0) {
				const claimedSignature = queueSignature(
					opts.items.map((item) => ({ entryId: ensureEntryId(item), trackId: item.id }))
				);
				const serverSignature = devices.playback ? queueSignature(devices.playback.queue) : '';
				if (claimedSignature !== serverSignature) {
					await this.claimQueue(
						opts.items,
						opts.startIndex ?? this.index,
						opts.context,
						opts.positionMs ?? 0
					);
				}
			}
			return true;
		}
		const otherActive = devices.isOtherActive || Boolean(devices.activeDeviceId);
		if (otherActive && intent === 'adopt') {
			// Adopting plays the server queue. When this device's restored
			// queue is a different track, an explicit Play is a takeover with
			// the local queue instead (design §2.4 rules 1-2).
			const serverPb = devices.playback;
			const serverTrackId =
				serverPb && serverPb.currentIndex >= 0
					? serverPb.queue[serverPb.currentIndex]?.trackId
					: null;
			const localTrackId = this.current?.id ?? null;
			if (localTrackId && serverTrackId && localTrackId !== serverTrackId) {
				return this.claimQueue(
					this.queue,
					this.index,
					opts.context,
					opts.positionMs ?? this.positionMs
				);
			}
			const ok = await devices.claim({ mode: 'adopt', context: devices.playback?.context ?? undefined });
			if (!ok || this.leaseOwner) return false;
			const pb = devices.playback;
			if (pb && pb.queue.length > 0) {
				this.cancelPendingStart();
				this.audio?.pause();
				await this.stopSession(false, false);
				this.adoptRemotePlayback(pb, { atProjectedPosition: true });
				this.userPaused = false;
				this.playing = false;
				this.persist();
			}
			return true;
		}
		if (otherActive && intent === 'replace') {
			const items = opts.items ?? this.queue;
			if (items.length === 0) return true;
			return this.claimQueue(items, opts.startIndex ?? this.index, opts.context, opts.positionMs ?? 0);
		}
		// Idle account: become the player so every other device can control us.
		const items = opts.items ?? this.queue;
		if (items.length === 0) return true;
		await this.claimQueue(items, opts.startIndex ?? this.index, opts.context, opts.positionMs ?? 0);
		return true;
	}

	/**
	 * Adopt server-authoritative queue/flag edits (server-applied commands)
	 * while this device keeps playing. Playback of the current entry is not
	 * restarted unless the server moved the current entry itself.
	 */
	private adoptServerQueue(pb: DevicePlayback | null): void {
		if (!devices.isPlayer && pb && devices.activeDeviceId && devices.activeDeviceId !== devices.deviceId) {
			// Another device is the player: a paused pre-warm on this device
			// must not hold a stream slot or resurrect on a later claim.
			if (this.pausedPrewarm) {
				this.clearPausedPrewarm();
				void this.stopSession(false, false);
			}
		}
		if (this.leaseOwner || this.deviceReportHold || !devices.isPlayer || !pb) return;
		if (pb.queue.length === 0) return;
		// Freshness first: never regress fresher local state to an older
		// server queue (see playbackAdoptionDecision). A boot winner is
		// pushed back as a claim so the server converges to the local queue.
		const decision = playbackAdoptionDecision({
			serverSignature: queueSignature(pb.queue),
			localSignature: this.localDeviceSignature(),
			syncedSignature: this.deviceSyncedSignature,
			localDirty: this.devicePersistGeneration > this.deviceReportedGeneration,
			bootPending: this.deviceBootPending,
			bootLocalUpdatedAtMs: this.deviceBootLocalUpdatedAtMs,
			bootServerAnchoredAtMs: Date.parse(pb.anchoredAt),
			hasLocalQueue: this.queue.length > 0
		});
		if (decision === 'defer-local') {
			// Before a restore applies there is no report to wait for: the
			// restore re-drives this decision once its queue is in place.
			if (!(this.deviceBootPending && this.queue.length === 0)) {
				this.deviceAdoptionDeferred = true;
			}
			return;
		}
		if (decision === 'keep-local') {
			if (this.deviceBootPending) {
				this.deviceBootPending = false;
				void this.syncBootLocalQueue();
			}
			return;
		}
		const wasBootPending = this.deviceBootPending;
		this.deviceBootPending = false;
		const serverIds = pb.queue.map((e) => e.entryId);
		const localIds = this.queue.map((e) => ensureEntryId(e));
		const sameQueue =
			serverIds.length === localIds.length && serverIds.every((id, i) => id === localIds[i]);
		const serverCurrent = pb.currentIndex >= 0 ? pb.queue[pb.currentIndex] : undefined;
		const localCurrentId = this.current ? ensureEntryId(this.current) : null;
		const currentMoved = Boolean(serverCurrent && localCurrentId && serverCurrent.entryId !== localCurrentId);
		if (sameQueue && !currentMoved) {
			this.shuffle = pb.shuffle;
			this.repeat = pb.repeat;
			this.autoplayContinuation = pb.autoplayContinuation;
			writeStoredValue(SHUFFLE_KEY, String(pb.shuffle));
			writeStoredValue(REPEAT_KEY, pb.repeat);
			writeStoredValue(AUTOPLAY_KEY, String(pb.autoplayContinuation));
			this.playContext = sanitizePlayContext(pb.context) ?? pb.context;
			this.deviceSyncedSignature = queueSignature(pb.queue);
			// First adoption after a boot restore of a paused queue we own:
			// pre-warm it so the first Play press is immediate. (Later
			// snapshots never trigger this — only the boot decision does.)
			if (wasBootPending && !pb.playing && !this.playing) this.prewarmPausedCurrent('restore');
			return;
		}
		const byId = new Map(this.queue.map((item) => [ensureEntryId(item), item]));
		const items = pb.queue.map((entry, at) => {
			// Prefer identity by entryId; fall back to the same position with
			// the same track (server-minted ids for just-added entries) so
			// open row menus and focus survive adoption.
			const existing =
				byId.get(entry.entryId) ??
				(this.queue[at]?.id === entry.trackId ? this.queue[at] : undefined) ??
				this.queue.find((item) => item.id === entry.trackId);
			if (existing && existing.id === entry.trackId) {
				existing.entryId = entry.entryId;
				existing.title = entry.title;
				existing.subtitle = entry.subtitle || existing.subtitle;
				existing.durationMs = entry.durationMs ?? existing.durationMs;
				return existing;
			}
			return this.materializeQueue([entry])[0];
		});
		const newIndex = serverCurrent
			? items.findIndex((item) => item.entryId === serverCurrent.entryId)
			: -1;
		this.deviceSyncedSignature = queueSignature(pb.queue);
		this.queue = items;
		this.shuffle = pb.shuffle;
		this.repeat = pb.repeat;
		this.autoplayContinuation = pb.autoplayContinuation;
		writeStoredValue(SHUFFLE_KEY, String(pb.shuffle));
		writeStoredValue(REPEAT_KEY, pb.repeat);
		writeStoredValue(AUTOPLAY_KEY, String(pb.autoplayContinuation));
		this.playContext = sanitizePlayContext(pb.context) ?? pb.context;
		this.shuffleRestore = null;
		if (currentMoved && newIndex >= 0) {
			this.cancelPendingStart();
			this.audio?.pause();
			this.playing = false;
			void this.stopSession(false, false).then(async () => {
				if (this.leaseOwner || !devices.isPlayer) return;
				this.index = newIndex;
				this.positionMs = Math.max(0, Math.round(pb.positionMs));
				this.durationMs = items[newIndex]?.durationMs ?? 0;
				this.trackEnded = pb.ended;
				this.deviceSuppressHistoryStart += 1;
				if (pb.playing) {
					this.userPaused = false;
					await this.startCurrent(this.positionMs, undefined, false, false);
				} else {
					this.userPaused = true;
					this.persist();
				}
				this.syncMediaSession();
				this.enrichCurrentIfThin();
			});
			return;
		}
		if (newIndex >= 0) this.index = newIndex;
		this.persist();
		this.enrichCurrentIfThin();
	}

	/** A queue adopted from the server carries strings only: the current song
	 * needs its full read for the cover, the blended background and the heart. */
	private enrichCurrentIfThin(): void {
		const current = this.current;
		if (current && needsTrackEnrich(current)) this.enrichItemArt(current);
	}

	private async fenceToController(): Promise<void> {
		if (this.leaseOwner || this.deviceApplyingRemote) return;
		handoffMark('transfer.fence');
		this.deviceApplyingRemote = true;
		try {
			this.cancelDeviceReport();
			this.deviceSyncedSignature = '';
			this.deviceAdoptionDeferred = false;
			this.deviceReportedGeneration = this.devicePersistGeneration;
			this.cancelPendingStart();
			this.cancelStallRecovery();
			this.clearPausedPrewarm();
			this.transferLedger = null;
			this.audio?.pause();
			handoffMark('transfer.fence-paused');
			this.playing = false;
			this.buffering = false;
			this.userPaused = true;
			this.deviceBlocked = false;
			await this.stopSession(false, false);
			const name = devices.activeDevice?.name;
			this.notice = name ? `Playing on ${name}` : null;
			this.clearMediaSession();
		} finally {
			this.deviceApplyingRemote = false;
		}
	}

	private supportsLocalVolume(): boolean {
		return this.deviceSupportsVolume ?? false;
	}

	private async applyDeviceCommand(cmd: DeviceCommand): Promise<DeviceCommandOutcome> {
		if (this.leaseMode === 'party') return { status: 'rejected', reason: 'device_in_party' };
		if (cmd.kind === 'fence') {
			await this.fenceToController();
			return { status: 'applied' };
		}
		this.deviceApplyingRemote = true;
		this.devicePendingApplied = cmd.commandId;
		if (cmd.kind === 'transfer') this.deviceReportHold = true;
		try {
			let outcome: DeviceCommandOutcome = { status: 'applied' };
			const p = cmd.payload;
			switch (cmd.kind) {
				case 'play': {
					if (!this.current) {
						const pb = devices.playback;
						if (!pb || !this.adoptRemotePlayback(pb, { atProjectedPosition: true })) {
							outcome = { status: 'failed', reason: 'nothing_to_play' };
							break;
						}
					}
					await this.resume();
					if (this.deviceBlocked) outcome = { status: 'blocked' };
					else if (this.error) outcome = { status: 'failed', reason: this.errorKind ?? 'failed' };
					break;
				}
				case 'pause':
					this.pause();
					break;
				case 'next':
					await this.next();
					if (this.deviceBlocked) outcome = { status: 'blocked' };
					break;
				case 'previous':
					await this.previous();
					if (this.deviceBlocked) outcome = { status: 'blocked' };
					break;
				case 'seek':
					this.seek(Number(p.positionMs ?? 0));
					this.flushSeek();
					break;
				case 'play_entry': {
					const entryId = typeof p.entryId === 'string' ? p.entryId : null;
					const trackId = typeof p.trackId === 'string' ? p.trackId : null;
					let item = this.queue.find(
						(e) => (entryId && ensureEntryId(e) === entryId) || (trackId && e.id === trackId)
					);
					if (!item) {
						const pb = devices.playback;
						if (pb && this.adoptRemotePlayback(pb, { atProjectedPosition: false })) {
							this.audio?.pause();
							await this.stopSession(false, false);
							item = this.queue.find(
								(e) => (entryId && e.entryId === entryId) || (trackId && e.id === trackId)
							);
						}
					}
					if (!item || item === this.current) {
						outcome = item ? { status: 'applied' } : { status: 'failed', reason: 'entry_not_found' };
						break;
					}
					if (this.queue.indexOf(item) > this.index) await this.playUpcoming(item);
					else {
						const at = this.queue.indexOf(item);
						await this.playQueue([...this.queue], at, 0, this.playContext ?? undefined);
					}
					if (this.deviceBlocked) outcome = { status: 'blocked' };
					break;
				}
				case 'set_shuffle':
				case 'set_repeat':
				case 'set_autoplay':
				case 'queue_add':
				case 'queue_remove':
				case 'queue_move':
				case 'queue_clear_upcoming': {
					// Server-applied kinds: the server already changed the account
					// state before dispatching. Adopt it from a fresh snapshot;
					// the finally-block report (revisionApplied) settles the ack.
					await devices.fetchSnapshot();
					this.adoptServerQueue(devices.playback);
					break;
				}
				case 'set_volume': {
					if (!this.supportsLocalVolume()) {
						outcome = { status: 'rejected', reason: 'unsupported_on_device' };
						await devices.reportVolume(cmd.commandId, 'unsupported', null);
						break;
					}
					const v = Number(p.value ?? p.value0to100 ?? 100);
					const pct = Number.isFinite(v) ? Math.max(0, Math.min(100, Math.round(v))) : Math.round(this.volume * 100);
					this.setVolume(pct / 100);
					await devices.reportVolume(cmd.commandId, 'applied', pct);
					break;
				}
				case 'transfer': {
					outcome = await this.applyTransfer(cmd);
					break;
				}
				default:
					outcome = { status: 'rejected', reason: 'unsupported_on_device' };
			}
			return outcome;
		} finally {
			// Only a transfer owns the hold it set; an outside holder (a
			// multi-command queue replacement) keeps its hold across acks.
			if (cmd.kind === 'transfer') this.deviceReportHold = false;
			this.deviceApplyingRemote = false;
			await this.reportDeviceState();
		}
	}

	private async applyTransfer(cmd: DeviceCommand): Promise<DeviceCommandOutcome> {
		this.handoffTrace = true;
		const receiptAt = Date.now();
		handoffMark('transfer.apply');
		this.deviceTransferCommandId = cmd.commandId;
		const p = cmd.payload;
		const newEpoch = Number(cmd.epoch || p.epoch || cmd.baseEpoch || 0);
		if (newEpoch > 0) devices.adoptEpoch(newEpoch);
		// Critical path: the command payload already carries the anchored
		// playback (position, anchoredAt, queue). Normalise it and start
		// immediately — no snapshot fetch in front of negotiation. A snapshot
		// is fetched only when the payload carries nothing usable (legacy).
		const payloadPb =
			p.playback && typeof p.playback === 'object' ? normalizePlayback(p.playback) : null;
		let pb: DevicePlayback | null =
			payloadPb && payloadPb.queue.length > 0 ? payloadPb : null;
		if (!pb) {
			await devices.fetchSnapshot();
			handoffMark('transfer.snapshot');
			pb = devices.playback;
		}
		if (!pb || pb.queue.length === 0) return { status: 'failed', reason: 'nothing_to_transfer' };
		const wantPlaying =
			typeof p.play === 'boolean' ? p.play : typeof p.playing === 'boolean' ? p.playing : pb.playing;
		this.cancelPendingStart();
		this.audio?.pause();
		// Stopping this device's previous local session is a network round
		// trip the audible start does not need: run it in parallel (the new
		// /playback/start replaces the old session server-side regardless)
		// instead of serialising it in front of negotiation.
		const oldStop = this.stopSession(false, false);
		void oldStop.then(() => handoffMark('transfer.old-stopped'));
		this.clearPausedPrewarm();
		const durationMs = pb.queue[pb.currentIndex]?.durationMs ?? pb.queue[0]?.durationMs ?? null;
		// Load where the source will be when this device becomes audible:
		// the projection at receipt plus the learned start latency (lead),
		// bounded by the track end. A paused transfer loads at the anchor.
		const loadPositionMs = wantPlaying
			? leadCompensatedPositionMs(
					projectedAtReceiptMs(pb, receiptAt, Date.now(), durationMs),
					this.readLeadMs(),
					durationMs
				)
			: Math.max(0, Math.round(pb.positionMs));
		if (!this.adoptRemotePlayback(pb, { atProjectedPosition: false, positionMsOverride: loadPositionMs })) {
			return { status: 'failed', reason: 'nothing_to_transfer' };
		}
		this.shuffle = pb.shuffle;
		this.repeat = pb.repeat;
		this.autoplayContinuation = pb.autoplayContinuation;
		if (wantPlaying) {
			this.deviceSuppressHistoryStart += 1;
			this.transferLedger = { commandId: cmd.commandId, receiptAt };
			// While negotiation/stream-start runs (a slow upstream can take
			// seconds), tell the server this target is alive and loading:
			// a non-audible report naming the transfer extends the proof
			// deadline adaptively (server-side, capped by the 30 s window)
			// instead of expiring a healthy slow start at a fixed 10 s.
			const loadingTimer = setInterval(() => {
				const loading = this.buildDeviceReport(cmd.commandId, 'remote');
				if (loading) void devices.reportState({ ...loading, audible: false });
			}, 3_000);
			try {
				await this.startCurrent(loadPositionMs, undefined, false, false);
			} finally {
				clearInterval(loadingTimer);
			}
			handoffMark('transfer.started');
			if (this.deviceBlocked) {
				this.transferLedger = null;
				return { status: 'blocked', reason: 'needs_gesture' };
			}
			if (this.error) {
				this.transferLedger = null;
				return { status: 'failed', reason: this.errorKind ?? 'failed' };
			}
			this.syncMediaSession();
			return { status: 'applied' };
		}
		this.transferLedger = null;
		this.userPaused = true;
		this.playing = false;
		this.persist();
		this.syncMediaSession();
		// Paused load: negotiate in the background now, so the first Play
		// press on this device pays only the stream start.
		this.prewarmPausedCurrent();
		return { status: 'applied' };
	}

	async purgeAccount(accountKey: string): Promise<void> {
		this.deviceBlocked = false;
		this.deviceApplyingRemote = false;
		this.clearPausedPrewarm();
		this.transferLedger = null;
		this.deviceTransferCommandId = null;
		this.deviceReportInFlight = false;
		this.cancelDeviceReport();
		this.deviceSyncedSignature = '';
		this.deviceAdoptionDeferred = false;
		this.deviceBootPending = false;
		this.deviceBootLocalUpdatedAtMs = 0;
		this.deviceReportedGeneration = this.devicePersistGeneration;
		if (this.accountKey === accountKey) {
			const owner = this.leaseOwner;
			if (owner) this.releaseAudioLease(owner);
			this.cancelUpcomingPreparation();
			this.cancelPendingStart();
			this.stopInFlight = null;
			this.ending = null;
			this.cancelStallRecovery();
			this.resetRecoveryCounters();
			this.decoderDowngradeAttempted = false;
			this.preferCompatibleStream = false;
			this.resetProgressiveSeek();
			this.discardSeekFlush();
			this.audio?.pause();
			if (this.audio) {
				this.audio.removeAttribute('src');
				this.audio.load();
			}
			this.queue = [];
			this.index = -1;
			this.trackEnded = false;
			this.positionMs = 0;
			this.durationMs = 0;
			this.playing = false;
			this.buffering = false;
			this.userPaused = true;
			this.playSession = null;
			this.playRequestId = null;
			this.playContext = null;
			this.shuffleRestore = null;
			this.bufferedEndMs = 0;
			this.clearFailure();
			this.notice = null;
			this.accountKey = null;
			this.pendingHistory = [];
		}
		try {
			if (typeof localStorage !== 'undefined') {
				localStorage.removeItem(storageKey(accountKey));
				removeStoredHistory(accountKey);
			}
		} catch {
			// Ignore unavailable storage.
		}
		if ('mediaSession' in navigator) navigator.mediaSession.metadata = null;
	}

	async stopAndClear(): Promise<void> {
		if (this.leaseOwner) return;
		this.cancelPendingStart();
		const generation = this.intentGeneration;
		this.cancelStallRecovery();
		this.resetRecoveryCounters();
		this.decoderDowngradeAttempted = false;
		this.preferCompatibleStream = false;
		this.resetProgressiveSeek();
		this.discardSeekFlush();
		await (this.ending ?? this.stopSession(false, true));
		if (generation !== this.intentGeneration) return;
		if (this.audio) {
			this.audio.pause();
			this.audio.removeAttribute('src');
			this.audio.load();
		}
		this.queue = [];
		this.index = -1;
		this.trackEnded = false;
		this.positionMs = 0;
		this.durationMs = 0;
		this.playing = false;
		this.buffering = false;
		this.userPaused = true;
		this.playContext = null;
		this.shuffleRestore = null;
		this.bufferedEndMs = 0;
		this.clearFailure();
		this.notice = null;
		if (this.accountKey) {
			try {
				localStorage.removeItem(storageKey(this.accountKey));
			} catch {
				// Ignore unavailable storage.
			}
		}
		if ('mediaSession' in navigator) navigator.mediaSession.metadata = null;
	}

	onResumeAudio(): void {
		if (this.leaseOwner || this.userPaused || !this.current) return;
		if (this.audio?.error || (!this.playing && this.playSession)) {
			void this.retry();
			return;
		}
		if (this.buffering) this.armStallRecovery();
	}

	onPageHide(): void {
		if (this.leaseOwner) return;
		this.discardSeekFlush();
		this.persist();
		// The debounce timer dies with the page: flush both reports with
		// keepalive so the server holds this device's newest state (the
		// freshness rule on the next load is the safety net if this is lost).
		this.flushDeviceReport();
		void this.report(true, true);
		this.syncPositionState();
	}

	private syncMediaSession(): void {
		if (this.leaseOwner) return;
		if (devices.remoteLive) {
			// A controller never claims the OS media session.
			this.clearMediaSession();
			return;
		}
		if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
		const item = this.current;
		if (!item) {
			navigator.mediaSession.metadata = null;
			navigator.mediaSession.playbackState = 'none';
			return;
		}
		const mediaSession = navigator.mediaSession;
		mediaSession.playbackState = this.playing ? 'playing' : 'paused';
		const metadata = new MediaMetadata({
			title: item.title,
			artist: item.subtitle,
			album: item.track?.album?.title ?? ''
		});
		mediaSession.metadata = metadata;
		// The lock screen and Control Centre load this themselves, so it is a few
		// small embedded JPEGs with their sizes, not a page-only blob URL.
		void resolveMediaArtwork(item.artUrl, this.accountKey).then((artwork) => {
			if (artwork && !this.leaseOwner && mediaSession.metadata === metadata) {
				mediaSession.metadata = new MediaMetadata({
					title: item.title,
					artist: item.subtitle,
					album: item.track?.album?.title ?? '',
					artwork
				});
			}
		});
		this.syncPositionState();
	}

	private clearMediaSession(): void {
		if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
		navigator.mediaSession.metadata = null;
		navigator.mediaSession.playbackState = 'none';
	}

	private syncPositionState(): void {
		if (this.leaseOwner) return;
		if (typeof navigator === 'undefined' || !('mediaSession' in navigator)) return;
		if (!this.durationMs || this.durationMs <= 0) return;
		try {
			navigator.mediaSession.setPositionState({
				duration: this.durationMs / 1000,
				playbackRate: 1,
				position: Math.min(this.positionMs / 1000, this.durationMs / 1000)
			});
		} catch {
			// Older browsers may reject position state.
		}
	}

	private bindMediaSession(): void {
		const mediaSession = navigator.mediaSession;
		const handlers: Array<[MediaSessionAction, MediaSessionActionHandler]> = [
			['play', () => {
				if (!this.leaseOwner && !devices.remoteLive) void this.resume();
			}],
			['pause', () => {
				if (!this.leaseOwner && !devices.remoteLive) this.pause();
			}],
			['previoustrack', () => {
				if (!this.leaseOwner && !devices.remoteLive) void this.previous();
			}],
			['nexttrack', () => {
				if (!this.leaseOwner && !devices.remoteLive) void this.next();
			}],
			['seekto', (details) => {
				if (this.leaseOwner) return;
				if (typeof details.seekTime === 'number') this.seek(details.seekTime * 1000);
			}],
			['seekbackward', (details) => {
				if (this.leaseOwner) return;
				this.seek(this.positionMs - (details.seekOffset ?? 10) * 1000);
			}],
			['seekforward', (details) => {
				if (this.leaseOwner) return;
				this.seek(this.positionMs + (details.seekOffset ?? 10) * 1000);
			}],
			['stop', () => {
				if (this.leaseOwner) return;
				this.pause();
				void this.stopAndClear();
			}]
		];
		for (const [action, handler] of handlers) {
			try {
				mediaSession.setActionHandler(action, handler);
			} catch {
				// Unsupported actions are not errors.
			}
		}
	}
}

export const player = new PlayerStore();
