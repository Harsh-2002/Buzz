import type HlsType from 'hls.js';
import { RadioApi, RadioApiError, retryAfterMs } from '../api/client.ts';
import type {
	PlaybackSession,
	ProgramSlot,
	RadioState,
	Transport
} from '../api/types.ts';
import { detectPlaybackCapabilities, transportLabel } from './capabilities.ts';

export type PlayerStatus =
	| 'idle'
	| 'negotiating'
	| 'loading'
	| 'playing'
	| 'paused'
	| 'blocked'
	| 'buffering'
	| 'reconnecting'
	| 'unsupported'
	| 'error';

export interface PlayerDeps {
	api: RadioApi;
	getState: () => RadioState | null;
	getServerNow: () => number;
	onAuthFailure: (error: unknown) => void;
	onNotice: (message: string) => void;
}

const DEFAULT_TARGET_DELAY_MS = 13_500;
const HEARTBEAT_INTERVAL_MS = 15_000;
const MAX_NETWORK_RETRIES = 3;
const STALL_RECOVERY_MS = 8_000;
/**
 * While playing, the displayed playhead may legitimately sit behind the
 * station target by at most the join/buffer window. A larger disagreement
 * means the media anchor no longer describes the audio (for example the
 * element's timeline was reset by a reload, or a dated origin does not
 * match the element's currentTime origin), so the display re-anchors to
 * the station clock instead of staying clamped at the track start.
 */
const MAX_PLAYHEAD_SKEW_MS = 30_000;
const SEEKING_STUCK_MS = 3_000;
const LIVE_EDGE_MARGIN_SECONDS = 2.8;
const JOIN_ALIGNMENT_THRESHOLD_SECONDS = 2;
const PLAYBACK_DEBUG = import.meta.env.VITE_RADIO_PLAYBACK_DEBUG === 'true';

class CapabilityError extends Error {
	constructor(message: string) {
		super(message);
		this.name = 'CapabilityError';
	}
}

function record(value: unknown): Record<string, unknown> | null {
	return typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : null;
}

function finite(value: unknown, fallback: number): number {
	return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function optionalFinite(value: unknown): number | undefined {
	return typeof value === 'number' && Number.isFinite(value) ? value : undefined;
}

function clamp(value: number, min: number, max: number): number {
	return Math.min(max, Math.max(min, value));
}

function normalizedTransport(value: unknown): Transport | null {
	if (typeof value !== 'string') return null;
	const key = value.trim().toLowerCase();
	switch (key) {
		case 'aac-native':
		case 'aac_native':
		case 'native-aac':
		case 'native-hls':
		case 'hls-native':
		case 'native':
			return 'aac-native';
		case 'aac-mse':
		case 'aac_mse':
		case 'aac-hls':
		case 'hls':
		case 'hlsjs':
		case 'mse':
			return 'aac-mse';
		case 'mp3':
		case 'mp3-progressive':
		case 'mp3_progressive':
			return 'mp3';
		default:
			return null;
	}
}

function normalizeSession(raw: unknown, fallbackEpoch: string, targetDelayMs = DEFAULT_TARGET_DELAY_MS): PlaybackSession | null {
	const value = record(raw);
	if (!value) return null;
	const transport = normalizedTransport(value.transport);
	const rawURL = value.url ?? value.playlistUrl;
	const epoch = typeof value.epoch === 'string' && value.epoch ? value.epoch : fallbackEpoch;
	if (!transport || typeof rawURL !== 'string' || !rawURL || !epoch) return null;

	let url: URL;
	try {
		url = new URL(rawURL, window.location.origin);
	} catch {
		return null;
	}
	if (url.origin !== window.location.origin || !url.pathname.startsWith('/radio/live/')) return null;

	const handle =
		typeof value.handle === 'string'
			? value.handle
			: typeof value.playbackHandle === 'string'
				? value.playbackHandle
				: undefined;

	return {
		transport,
		url: url.pathname + url.search,
		epoch,
		serverTimeMs: finite(value.serverTimeMs, Date.now()),
		liveSample: finite(value.liveSample, 0),
		targetDelayMs: finite(
			value.targetDelayMs ?? value.target_delay_ms ?? value.targetDelay,
			targetDelayMs
		),
		handle,
		startSample: optionalFinite(value.startSample ?? value.start_sample),
		primingSamples: optionalFinite(value.primingSamples ?? value.priming_samples)
	};
}

/**
 * One live audio transport. This deliberately keeps the media element and the
 * negotiated session across transient network errors: a retry reuses the
 * existing HLS playlist or MP3 handle unless the epoch or handle has expired.
 */
export class RadioPlayer {
	status = $state<PlayerStatus>('idle');
	playing = $state(false);
	positionMs = $state(0);
	playheadTimeMs = $state<number>();
	errorMessage = $state('');
	hasStarted = $state(false);
	session = $state<PlaybackSession | null>(null);

	private readonly deps: PlayerDeps;
	private audio = $state<HTMLAudioElement | null>(null);
	private negotiation: AbortController | null = null;
	private audioAbort: AbortController | null = null;
	private hls: HlsType | null = null;
	private hlsLoading = false;
	private wantPlay = false;
	private resumeAfterRestart = false;
	private suppressPause = false;
	private presenceHandle: string | null = null;
	private presenceSequence = 0;
	private needsReanchor = false;
	private retryCount = 0;
	private negotiatedAt = 0;
	private reloadSeq = 0;
	private hlsRecoveryCount = 0;
	private stallSince = 0;
	private tickTimer: ReturnType<typeof setInterval> | null = null;
	private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
	private retryTimer: ReturnType<typeof setTimeout> | null = null;
	private pagehideFlushed = false;
	private resumeOnReturn = false;

	private anchorSlotId: string | null = null;
	private anchorMediaTime = 0;
	private anchorSlotPositionMs = 0;
	private mediaEpochMs: number | undefined;
	private seekingSinceMs = 0;
	private mp3ClockReady = false;
	private alignOnStart = false;
	private startupAt = 0;
	private lastDriftReportMs = 0;
	private lastNativeInterruptionMs: number | undefined;
	private negotiationRetryAt = 0;

	private feedbackSlotId: string | null = null;
	private feedbackDurationMs = 0;
	private feedbackHandle: string | null = null;
	private feedbackSeq = 0;
	private feedbackLastSentMs = -1;
	private feedbackObservedMs = 0;
	private feedbackJoinedEarly = false;
	private feedbackStopped = false;
	private feedbackInFlight = false;
	private pausedAtMs = 0;

	constructor(deps: PlayerDeps) {
		this.deps = deps;
	}

	get audioElement(): HTMLAudioElement | null {
		return this.audio;
	}

	get transport(): Transport | null {
		return this.session?.transport ?? null;
	}

	/**
	 * How far behind the station clock listeners actually hear. The
	 * pre-join timer uses it so the number shown before "Tap to listen"
	 * is the position the listener will join at, not the live edge.
	 */
	get joinDelayMs(): number {
		return this.targetDelayMs();
	}

	get audibleDateMs(): number | undefined {
		const hlsDate = this.hls?.playingDate?.getTime();
		if (hlsDate !== undefined && Number.isFinite(hlsDate)) return hlsDate;
		const audio = this.audio as (HTMLAudioElement & { getStartDate?: () => Date }) | null;
		const nativeDate = this.transport === 'aac-native' ? audio?.getStartDate?.()?.getTime() : undefined;
		if (nativeDate !== undefined && Number.isFinite(nativeDate) && audio) return nativeDate + audio.currentTime * 1000;
		return undefined;
	}

	get hasSession(): boolean {
		return this.session !== null;
	}

	get transportLabel(): string {
		return transportLabel(this.transport);
	}

	get stateLabel(): string {
		switch (this.status) {
			case 'playing':
				return 'On air';
			case 'paused':
				return 'Paused';
			case 'negotiating':
			case 'loading':
				return 'Connecting';
			case 'buffering':
				return 'Buffering';
			case 'reconnecting':
				return 'Reconnecting';
			case 'blocked':
				return 'Tap to listen';
			case 'unsupported':
				return 'Unsupported';
			case 'error':
				return 'Audio unavailable';
			default:
				return 'Ready';
		}
	}

	get stateTone(): 'live' | 'warn' | 'idle' {
		if (this.status === 'playing') return 'live';
		if (
			this.status === 'error' ||
			this.status === 'unsupported' ||
			this.status === 'blocked' ||
			this.status === 'reconnecting'
		) {
			return 'warn';
		}
		return 'idle';
	}

	get hintText(): string {
		switch (this.status) {
			case 'unsupported':
				return this.errorMessage || 'This browser cannot play the station audio.';
			case 'error':
				return this.errorMessage || 'Audio is unavailable. Press play to retry.';
			case 'blocked':
				return 'Your browser needs a tap to start sound.';
			case 'negotiating':
				return 'Joining the live audio stream…';
			case 'loading':
			case 'buffering':
				return 'Buffering live audio…';
			case 'reconnecting':
				return 'Audio connection lost. Reconnecting…';
			case 'playing':
				return `Playing live · ${this.transportLabel}.`;
			case 'paused':
				return 'Paused on this device · the station keeps playing.';
			default:
				return this.hasSession ? 'Ready to listen.' : 'Tap play to listen live.';
		}
	}

	private returnAudio: (() => void) | null = null;

	attach(audio: HTMLAudioElement, returnAudio?: () => void): void {
		if (this.audio === audio) return;
		if (this.audio) this.release();
		this.audio = audio;
		this.returnAudio = returnAudio ?? null;
		audio.preload = 'none';
		this.audioAbort = new AbortController();
		const options = { signal: this.audioAbort.signal };
		audio.addEventListener('playing', this.onPlaying, options);
		audio.addEventListener('pause', this.onPause, options);
		audio.addEventListener('waiting', this.onWaiting, options);
		audio.addEventListener('stalled', this.onWaiting, options);
		audio.addEventListener('ended', this.onEnded, options);
		audio.addEventListener('error', this.onError, options);
		audio.addEventListener('seeked', this.onSeeked, options);
		audio.addEventListener('emptied', this.onEmptied, options);
		audio.addEventListener('timeupdate', this.updatePosition, options);
		window.addEventListener('online', this.onOnline);
		window.addEventListener('pagehide', this.onPageHide);
		window.addEventListener('pageshow', this.onPageShow);
		document.addEventListener('visibilitychange', this.onVisibility);
		this.startTick();
	}

	/** Stop and clear the negotiated session, e.g. on logout or station reset. */
	reset(): void {
		this.negotiation?.abort();
		this.negotiation = null;
		this.setPresence(false);
		this.wantPlay = false;
		this.resumeAfterRestart = false;
		this.resumeOnReturn = false;
		this.playing = false;
		this.hasStarted = false;
		this.status = 'idle';
		this.errorMessage = '';
		this.positionMs = 0;
		this.playheadTimeMs = undefined;
		this.mediaEpochMs = undefined;
		this.seekingSinceMs = 0;
		this.startupAt = 0;
		this.alignOnStart = false;
		this.lastNativeInterruptionMs = undefined;
		this.negotiationRetryAt = 0;
		this.stopHeartbeat();
		this.clearRetry();
		this.teardownHls();
		this.resetFeedback();
		this.session = null;
		this.anchorSlotId = null;
		this.anchorMediaTime = 0;
		this.anchorSlotPositionMs = 0;
		this.needsReanchor = false;
		this.retryCount = 0;
		this.stallSince = 0;
		this.mp3ClockReady = false;
		this.lastDriftReportMs = 0;
		this.pausedAtMs = 0;

		if (this.audio) {
			this.suppressPause = true;
			this.audio.pause();
			this.audio.preload = 'none';
			this.audio.removeAttribute('src');
			this.audio.load();
			this.suppressPause = false;
		}
	}

	/** Hand the element back synchronously; pending Radio work cannot reclaim it. */
	release(): void {
		if (!this.audio) return;
		const returnAudio = this.returnAudio;
		this.returnAudio = null;
		this.flushOnUnload();
		this.reset();
		this.detachAudio();
		this.stopTick();
		this.pagehideFlushed = false;
		returnAudio?.();
	}

	/** Called whenever the authoritative station state changes. */
	syncState(state: RadioState): void {
		if (this.session && state.epoch !== this.session.epoch) {
			const resume = this.wantPlay && this.hasStarted;
			this.presenceHandle = null;
			this.wantPlay = resume;
			this.resumeAfterRestart = resume;
			this.playing = false;
			this.hasStarted = false;
			this.status = resume ? 'reconnecting' : 'paused';
			this.errorMessage = '';
			this.stopHeartbeat();
			this.clearRetry();
			this.teardownHls();
			this.resetFeedback();
			this.session = null;
			this.playheadTimeMs = undefined;
			this.mediaEpochMs = undefined;
			this.seekingSinceMs = 0;
			this.lastNativeInterruptionMs = undefined;
			this.alignOnStart = false;
			if (this.audio) {
				this.suppressPause = true;
				this.audio.pause();
				this.audio.preload = 'none';
				this.audio.removeAttribute('src');
				this.audio.load();
				this.suppressPause = false;
			}
		}

		if (this.resumeAfterRestart && state.current && state.station.status === 'on_air') {
			this.resumeAfterRestart = false;
			void this.negotiateAndStart();
		}
	}

	toggle(): void {
		if (!this.audio) return;
		if (this.playing || (this.wantPlay &&
			['negotiating', 'loading', 'buffering', 'reconnecting'].includes(this.status))) {
			this.pause();
			return;
		}

		if (!this.session) {
			void this.negotiateAndStart();
			return;
		}
		if (this.status === 'error' || this.status === 'unsupported') {
			this.retryCount = 0;
			void this.retry();
			return;
		}
		if (this.status === 'reconnecting') {
			this.retryCount = 0;
			void this.retry();
			return;
		}
		if (this.status === 'paused' || this.status === 'blocked' || this.status === 'idle') {
			if (this.transport === 'mp3' && this.hasStarted) {
				void this.reconnect('resume');
				return;
			}
			if (this.transport !== 'mp3' && this.pausedAtMs && Date.now() - this.pausedAtMs > 5_000) {
				// The old HLS buffer/lease may be outside the live window or
				// expired after a longer pause: rejoin fresh instead of resuming stale edge.
				this.session = null;
				this.negotiatedAt = 0;
				this.pausedAtMs = 0;
				void this.negotiateAndStart();
				return;
			}
			if (this.transport === 'aac-mse' && !this.hls) {
				void this.reconnect('resume');
				return;
			}
			this.wantPlay = true;
			if (this.status === 'paused') this.alignOnStart = true;
			this.status = 'loading';
			void this.attemptPlay();
			return;
		}
		this.wantPlay = true;
		void this.attemptPlay();
	}

	pause(): void {
		this.negotiation?.abort();
		this.negotiation = null;
		this.setPresence(false);
		this.resumeAfterRestart = false;
		this.wantPlay = false;
		this.resumeOnReturn = false;
		this.clearRetry();
		this.pausedAtMs = Date.now();
		if (!this.audio) return;
		const wasPlaying = this.playing;
		this.audio.pause();
		this.playing = false;
		this.stopHeartbeat();
		if (this.hlsLoading) {
			this.hls?.stopLoad();
			this.hlsLoading = false;
		}
		if (!this.hasStarted && this.transport !== 'aac-mse') {
			this.audio.removeAttribute('src');
			this.audio.load();
		}
		if (this.status !== 'error') this.status = 'paused';
		if (wasPlaying) {
			this.updatePosition();
			this.flushFeedback(false);
		}
	}

	/* ---- negotiation and transport -------------------------------------- */

	private async negotiateAndStart(transports?: Transport[]): Promise<void> {
		if (!this.audio || this.negotiation) return;
		if (Date.now() < this.negotiationRetryAt) {
			this.status = 'error';
			return;
		}
		const state = this.deps.getState();
		if (!state?.current) {
			this.deps.onNotice('The station has no current program yet.');
			return;
		}

		this.wantPlay = true;
		this.status = 'negotiating';
		this.errorMessage = '';
		if (!this.hasStarted && !this.startupAt) this.startupAt = performance.now();

		const capabilities = detectPlaybackCapabilities();
		const order = transports ?? capabilities.transports;
		if (order.length === 0) {
			this.status = 'unsupported';
			this.errorMessage = 'This browser does not support any station audio format.';
			return;
		}

		const negotiation = new AbortController();
		this.negotiation = negotiation;
		try {
			const raw = await this.deps.api.negotiatePlayback({ transports: order, presence: true }, negotiation.signal);
			if (this.negotiation !== negotiation || !this.wantPlay) return;
			if (state.epoch !== this.deps.getState()?.epoch) {
				this.negotiation = null;
				await this.negotiateAndStart(transports);
				return;
			}
			const session = normalizeSession(raw, state.epoch, state.clock.targetDelayMs);
			if (!session) {
				throw new CapabilityError('The station returned an unsupported audio transport.');
			}

			this.session = session;
			this.logPlayback('info', 'playback.negotiated', { targetDelayMs: session.targetDelayMs });
			this.negotiatedAt = Date.now();
			this.needsReanchor = true;
			this.status = 'loading';
			await this.attachSession(this.session);
			if (session.transport !== 'aac-mse') await this.attemptPlay();
		} catch (error) {
			if (this.negotiation === negotiation) {
				this.negotiation = null;
				await this.handleNegotiationError(error);
			}
		} finally {
			if (this.negotiation === negotiation) this.negotiation = null;
		}
	}

	private async attachSession(session: PlaybackSession): Promise<void> {
		const audio = this.audio;
		if (!audio) throw new Error('audio element is not mounted');

		this.setPresence(false);
		this.teardownHls();
		this.stopHeartbeat();
		this.negotiatedAt = Date.now();
		this.alignOnStart = true;
		this.mediaEpochMs = undefined;
		this.seekingSinceMs = 0;
		this.mp3ClockReady = false;
		audio.playbackRate = 1;
		this.stallSince = 0;
		this.hlsRecoveryCount = 0;

		// This pause is internal and must not count as a user pause.
		const hadSource = !!audio.currentSrc || audio.hasAttribute('src');
		this.suppressPause = true;
		audio.pause();
		this.suppressPause = false;

		audio.preload = 'none';

		const mediaUrl = hadSource ? this.reloadUrl(session.url) : session.url;

		if (session.transport === 'aac-mse') {
			this.suppressPause = true;
			audio.removeAttribute('src');
			audio.load();
			this.suppressPause = false;
			let module: typeof import('hls.js');
			try {
				module = await import('hls.js/light');
			} catch {
				throw new CapabilityError('The HLS media engine is unavailable.');
			}
			const HlsCtor = module.default;
			if (this.session !== session || this.audio !== audio || !this.wantPlay) return;
			if (!HlsCtor.isSupported()) {
				throw new CapabilityError('Media Source Extensions are unavailable.');
			}

			const hls = new HlsCtor({
				autoStartLoad: false,
				enableWorker: true,
				// Station metadata follows the audible playhead, not text tracks.
				enableID3MetadataCues: false,
				enableEmsgMetadataCues: false,
				enableDateRangeMetadataCues: false,
				lowLatencyMode: false,
				// A live HLS MediaSource has no finite duration. Without this,
				// hls.js can hit the playlist's last segment and "end" at a
				// track seam, replaying the tail on retry.
				liveDurationInfinity: true,
				liveSyncDuration: LIVE_EDGE_MARGIN_SECONDS,
				maxBufferLength: 15,
				backBufferLength: 30
			});
			this.hls = hls;
			hls.on(HlsCtor.Events.ERROR, (_event, data) => {
				if (this.hls === hls) this.handleHlsError(data);
			});
			hls.on(HlsCtor.Events.MANIFEST_PARSED, () => {
				if (this.hls === hls && this.wantPlay && audio.paused) {
					void this.attemptPlay();
				}
			});
			hls.once(HlsCtor.Events.MEDIA_ATTACHED, () => hls.loadSource(mediaUrl));
			hls.attachMedia(audio);
			return;
		}

		this.suppressPause = true;
		audio.src = mediaUrl;
		audio.load();
		this.suppressPause = false;
	}

	/**
	 * Reusing an audio URL can be served from the element's media cache without
	 * a new request. A query buster keeps the backend path/handle identical while
	 * forcing a fresh GET on controlled recovery.
	 */
	private reloadUrl(url: string): string {
		this.reloadSeq += 1;
		const separator = url.includes('?') ? '&' : '?';
		return `${url}${separator}reconnect=${this.reloadSeq}`;
	}

	private async attemptPlay(): Promise<void> {
		if (!this.audio || !this.wantPlay) return;
		if (!this.startupAt && !this.hasStarted) this.startupAt = performance.now();
		const session = this.session;
		const audio = this.audio;
		if (session && session.transport !== 'aac-mse' && !audio.hasAttribute('src')) {
			audio.src = this.reloadUrl(session.url);
		}
		try {
			const playback = audio.play();
			const hls = this.hls;
			if (hls && !this.hlsLoading) {
				setTimeout(() => {
					if (this.hls !== hls || this.hlsLoading || !this.wantPlay || this.status === 'blocked') return;
					this.hlsLoading = true;
					hls.startLoad();
				}, 0);
			}
			await playback;
		} catch (error) {
			if (!this.wantPlay || this.session !== session) return;
			if (error instanceof DOMException && error.name === 'NotAllowedError') {
				this.startupAt = 0;
				this.playing = false;
				this.status = 'blocked';
				this.stopHeartbeat();
				if (this.hls) {
					this.hls.stopLoad();
					this.hlsLoading = false;
				} else {
					audio.removeAttribute('src');
					audio.load();
				}
				return;
			}
			if (error instanceof DOMException && error.name === 'AbortError') return;
			if (error instanceof DOMException && error.name === 'NotSupportedError') {
				await this.tryNextTransport();
				return;
			}
			this.status = 'error';
			this.errorMessage = 'Audio could not start. Tap play to retry.';
			this.playing = false;
		}
	}

	private async handleNegotiationError(error: unknown): Promise<void> {
		this.logApiFailure('playback.negotiation-failed', error);
		if (error instanceof RadioApiError) {
			if (error.status === 429) {
				const wait = Math.max(1_000, error.retryAfterMs ?? 5_000);
				this.negotiationRetryAt = Date.now() + wait;
				this.status = 'error';
				this.errorMessage = `Radio is limiting retries. Try again in ${Math.ceil(wait / 1000)} seconds.`;
				this.playing = false;
				return;
			}
			if (error.status === 401 || (error.status === 403 && error.code === 'forbidden')) {
				this.deps.onAuthFailure(error);
				return;
			}
			if (error.status === 406) {
				this.status = 'error';
				this.errorMessage = 'The station has no audio format available for this player. Tap to retry.';
				return;
			}
			if (error.status === 503) {
				this.status = 'error';
				this.errorMessage = 'The station audio is not ready yet. Try again in a moment.';
				this.deps.onNotice(this.errorMessage);
				return;
			}
			if (error.status === 410) {
				this.reset();
				this.errorMessage = 'The station epoch changed. Press play to rejoin.';
				this.status = 'error';
				return;
			}
		}

		if (error instanceof CapabilityError) {
			if (this.session) await this.tryNextTransport();
			else {
				this.status = 'error';
				this.errorMessage = 'The station returned an invalid audio stream. Tap to retry.';
			}
			return;
		}

		this.status = 'error';
		this.errorMessage = 'Could not reach the station audio. Press play to retry.';
		this.playing = false;
	}

	private async tryNextTransport(preferMP3 = false): Promise<void> {
		const failed = this.session?.transport;
		if (!failed || !this.wantPlay) return;
		this.setPresence(false);
		const order: Transport[] = ['aac-native', 'aac-mse', 'mp3'];
		const supported = detectPlaybackCapabilities().transports;
		const remaining = order.slice(order.indexOf(failed) + 1).filter((transport) => supported.includes(transport));
		if (preferMP3 && remaining.includes('mp3')) remaining.splice(0, remaining.length, 'mp3');
		this.logPlayback('warn', 'playback.fallback', { nextTransport: remaining[0] ?? null });
		if (remaining[0] === 'mp3') this.reportPlayback('mp3', 'fallback', 0);
		this.playing = false;
		this.clearRetry();
		this.stopHeartbeat();
		if (!remaining.length) {
			this.status = 'error';
			this.errorMessage = 'The audio stream did not start. Tap to retry.';
			return;
		}
		this.status = 'reconnecting';
		this.teardownHls();
		this.session = null;
		await this.negotiateAndStart(remaining);
	}

	private async reconnect(reason: 'resume' | 'retry'): Promise<void> {
		const session = this.session;
		if (!session) {
			await this.negotiateAndStart();
			return;
		}

		this.wantPlay = true;
		this.status = 'reconnecting';
		this.errorMessage = '';
		this.stopHeartbeat();

		if (session.handle && session.transport === 'mp3') {
			try {
				await this.deps.api.getPlaybackHandle(session.handle);
			} catch (error) {
				if (!this.wantPlay || this.session !== session) return;
				if (error instanceof RadioApiError && (error.status === 410 || error.status === 404)) {
					this.session = null;
					this.negotiatedAt = 0;
					await this.negotiateAndStart(['mp3']);
					return;
				}
				if (error instanceof RadioApiError && error.status === 401) {
					this.deps.onAuthFailure(error);
					return;
				}
				// A transient status-read failure must not discard the handle.
			}
		}

		if (!this.wantPlay || this.session !== session) return;
		try {
			this.needsReanchor = true;
			this.negotiatedAt = Date.now();
			await this.attachSession(session);
			if (this.session?.transport !== 'aac-mse') await this.attemptPlay();
		} catch (error) {
			if (error instanceof CapabilityError) {
				await this.tryNextTransport();
				return;
			}
			this.scheduleRetry(reason);
		}
	}

	private async retry(): Promise<void> {
		this.clearRetry();
		this.wantPlay = true;
		if (!this.session) {
			await this.negotiateAndStart();
			return;
		}
		if (this.session.transport === 'mp3') {
			if (this.status === 'error') {
				this.session = null;
				await this.negotiateAndStart(['mp3']);
				return;
			}
			await this.reconnect('retry');
			return;
		}
		const manualRecovery = this.status === 'error';
		const checkLease = manualRecovery || this.retryCount >= 2;
		try {
			this.needsReanchor = true;
			this.status = 'reconnecting';
			if (checkLease && await this.checkHlsLease(this.session)) return;
			if (manualRecovery && detectPlaybackCapabilities().transports.includes('mp3')) {
				await this.tryNextTransport(true);
				return;
			}
			await this.attachSession(this.session);
			if (this.session?.transport !== 'aac-mse') await this.attemptPlay();
		} catch (error) {
			if (error instanceof CapabilityError) {
				await this.tryNextTransport();
				return;
			}
			this.scheduleRetry('retry');
		}
	}

	private async checkHlsLease(session: PlaybackSession): Promise<boolean> {
		const controller = new AbortController();
		const timeout = setTimeout(() => controller.abort(), 3_000);
		try {
			const response = await fetch(session.url, { method: 'HEAD', signal: controller.signal });
			if (this.session !== session || !this.wantPlay) return true;
			if (!response.ok) {
				this.logPlayback('warn', 'hls.lease-check', {
					httpStatus: response.status, retryAfterMs: retryAfterMs(response)
				});
			}
			if (response.status === 429) {
				this.scheduleRetry('hls-rate-limit', retryAfterMs(response));
				return true;
			}
			if (response.status === 403 || response.status === 404 || response.status === 410) {
				this.session = null;
				await this.negotiateAndStart();
				return true;
			}
			return false;
		} catch {
			return this.session !== session || !this.wantPlay;
		} finally {
			clearTimeout(timeout);
		}
	}

	private scheduleRetry(reason: string, minimumDelayMs = 0): void {
		this.setPresence(false);
		if (!this.session) {
			this.status = 'error';
			return;
		}
		this.playing = false;
		this.retryCount += 1;
		if (this.retryCount > MAX_NETWORK_RETRIES) {
			this.logPlayback('warn', 'playback.retry-exhausted', { reason, attempt: this.retryCount });
			if (this.session.transport !== 'mp3' && detectPlaybackCapabilities().transports.includes('mp3')) {
				this.retryCount = 0;
				void this.tryNextTransport(true);
				return;
			}
			this.status = 'error';
			this.errorMessage = 'Audio could not recover. Press play to retry.';
			this.playing = false;
			return;
		}
		this.status = 'reconnecting';
		this.stopHeartbeat();
		const delay = Math.max(minimumDelayMs, Math.min(8_000, 700 * 2 ** (this.retryCount - 1))) +
			Math.round(Math.random() * 250);
		this.logPlayback('info', 'playback.retry-scheduled', { reason, attempt: this.retryCount, delayMs: delay });
		this.clearRetry();
		this.retryTimer = setTimeout(() => {
			this.retryTimer = null;
			void this.retry();
		}, delay);
	}

	private clearRetry(): void {
		if (this.retryTimer) clearTimeout(this.retryTimer);
		this.retryTimer = null;
	}

	/* ---- media events ---------------------------------------------------- */

	private onPlaying = (): void => {
		if (!this.session || !this.wantPlay) {
			return;
		}
		const transport = this.session?.transport;
		if (this.alignOnStart) {
			this.alignOnStart = false;
			this.alignBufferedJoin();
		}
		if (this.startupAt || this.stallSince || this.status !== 'playing') {
			this.logPlayback('info', 'playback.playing', {
				startupMs: this.startupAt ? Math.round(performance.now() - this.startupAt) : undefined,
				bufferingMs: this.stallSince ? Date.now() - this.stallSince : undefined
			});
		}
		if (transport && this.startupAt) {
			this.reportPlayback(transport, 'startup', performance.now() - this.startupAt);
		} else if (transport && this.stallSince && Date.now() - this.stallSince >= 300) {
			this.reportPlayback(transport, 'buffering', Date.now() - this.stallSince);
		}
		this.startupAt = 0;
		this.playing = true;
		this.hasStarted = true;
		this.wantPlay = true;
		this.status = 'playing';
		this.pausedAtMs = 0;
		this.setPresence(true);
		this.errorMessage = '';
		this.retryCount = 0;
		this.stallSince = 0;
		this.pagehideFlushed = false;
		if (this.mediaEpochMs === undefined && this.audio) {
			this.mediaEpochMs = this.deps.getServerNow() - this.targetDelayMs() - this.audio.currentTime * 1000;
			if (this.session?.transport === 'mp3' && this.session.handle) void this.anchorMP3(this.session);
		}
		const state = this.deps.getState();
		const slot = state?.current ?? null;
		if (slot && (this.needsReanchor || this.anchorSlotId !== slot.id)) {
			this.anchorSlot(slot);
		}
		this.updatePosition();
		this.ensureFeedbackSlot();
		this.startHeartbeat();
	};

	private onPause = (): void => {
		if (this.suppressPause) return;
		this.setPresence(false);
		const wasPlaying = this.playing;
		this.playing = false;
		if (this.audio) this.audio.playbackRate = 1;
		if (this.audio?.ended || this.status === 'negotiating' || this.status === 'loading' ||
			this.status === 'reconnecting' || this.status === 'error') return;
		this.wantPlay = false;
		this.stopHeartbeat();
		if (this.status !== 'blocked') this.status = 'paused';
		if (wasPlaying) {
			this.updatePosition();
			this.flushFeedback(false);
		}
	};

	private onWaiting = (event: Event): void => {
		if (!this.wantPlay || this.status === 'blocked' || this.status === 'reconnecting' || this.status === 'error') return;
		// A stalled download can still have playable audio in the buffer.
		if (event.type === 'stalled' && (this.audio?.readyState ?? 0) >= 3) return;
		if (!this.stallSince) this.logPlayback('info', 'playback.buffering', { browserEvent: event.type });
		this.status = 'buffering';
		if (this.audio) this.audio.playbackRate = 1;
		this.stopHeartbeat();
		if (!this.stallSince) this.stallSince = Date.now();
	};

	private onEnded = (): void => {
		this.setPresence(false);
		if (!this.session || !this.wantPlay || this.status === 'reconnecting' || this.status === 'negotiating') return;
		this.logPlayback('warn', 'playback.ended', {
			durationMs: this.audio && Number.isFinite(this.audio.duration) ? Math.round(this.audio.duration * 1000) : undefined
		});
		this.playing = false;
		this.stopHeartbeat();
		this.updatePosition();
		this.flushFeedback(false);
		if (this.recoverNativeInterruption('ended')) return;
		if (this.session && this.session.transport !== 'mp3') {
			// Do not reload the same expired/stale HLS edge; re-negotiate a
			// fresh lease and live target instead.
			this.session = null;
			this.negotiatedAt = 0;
			this.status = 'reconnecting';
			void this.negotiateAndStart();
			return;
		}
		this.status = 'reconnecting';
		this.scheduleRetry('ended');
	};

	private recoverNativeInterruption(reason: 'ended' | 'buffering'): boolean {
		if (this.transport !== 'aac-native' || !navigator.onLine) return false;
		const now = performance.now();
		const previous = this.lastNativeInterruptionMs;
		this.lastNativeInterruptionMs = now;
		// A brief return to "playing" must not erase an earlier native failure.
		if (previous === undefined || now - previous >= 60_000 ||
			!detectPlaybackCapabilities().transports.some((transport) => transport !== 'aac-native')) return false;
		this.logPlayback('warn', 'hls.native-interrupted', { reason, sincePreviousMs: Math.round(now - previous) });
		void this.tryNextTransport();
		return true;
	}

	private onError = (): void => {
		this.setPresence(false);
		this.handleMediaError();
	};

	private onSeeked = (): void => {
		if (!this.wantPlay || !this.audio || this.audio.paused) return;
		this.anchorSlot(this.deps.getState()?.current ?? null);
		this.updatePosition();
		if (this.status === 'loading') this.status = 'playing';
	};

	/**
	 * The element dropped its media (emptied) without going through
	 * attachSession, e.g. a WebKit reload after the page was frozen in the
	 * background. Its currentTime origin is no longer the one the anchor
	 * was built from, so the next playing/tick re-estimates it from the
	 * station clock instead of trusting the stale epoch.
	 */
	private onEmptied = (): void => {
		this.mediaEpochMs = undefined;
		this.seekingSinceMs = 0;
	};

	private async anchorMP3(session: PlaybackSession): Promise<void> {
		try {
			const handle = await this.deps.api.getPlaybackHandle(session.handle!);
			const first = handle.audibleStartSample;
			if (this.session !== session || first == null || this.mediaEpochMs === undefined) return;
			const epochMs = session.serverTimeMs - session.liveSample * 1000 / 44_100;
			this.mediaEpochMs = epochMs + first * 1000 / 44_100;
			this.mp3ClockReady = true;
			this.updatePosition();
		} catch {
			// Keep the station-clock estimate when the handle status is unavailable.
		}
	}

	private onOnline = (): void => {
		// Timers may have been suspended while offline; re-arm the tick and
		// refresh the display position from absolute timestamps right away.
		this.startTick();
		this.updatePosition();
		if (this.wantPlay && (this.status === 'reconnecting' || this.status === 'error')) {
			this.retryCount = 0;
			void this.retry();
		}
	};

	private onPageHide = (): void => {
		this.flushOnUnload();
	};

	private onPageShow = (event: PageTransitionEvent): void => {
		if (!event.persisted) return;
		this.pagehideFlushed = false;
		// A bfcache/freeze restore must not leave the display clock relying
		// on intervals that may not have resumed: restart the tick and
		// recompute the position from absolute time now.
		this.startTick();
		this.updatePosition();
		if (this.audio && !this.audio.paused && !this.audio.ended && this.status === 'playing') {
			this.setPresence(true);
			this.startHeartbeat();
		}
	};

	private setPresence(playing: boolean): void {
		const handle = playing ? this.session?.handle : this.presenceHandle;
		if (!handle || (playing && this.presenceHandle === handle)) return;
		this.presenceHandle = playing ? handle : null;
		const sequence = ++this.presenceSequence;
		void this.deps.api.setPlaybackPresence(handle, sequence, playing).catch(() => {
			// Retry a lost transition once, unless a newer transition superseded it.
			if (sequence === this.presenceSequence) {
				void this.deps.api.setPlaybackPresence(handle, sequence, playing).catch(() => {});
			}
		});
	}

	private onVisibility = (): void => {
		if (document.hidden) {
			this.resumeOnReturn = this.wantPlay && this.hasStarted;
			return;
		}
		this.startTick();
		this.updatePosition();
		const resume = this.resumeOnReturn;
		this.resumeOnReturn = false;
		if (resume && this.audio?.paused && this.status === 'paused') this.toggle();
	};

	private handleMediaError(): void {
		const mediaError = this.audio?.error;
		if (!this.session || !mediaError || !this.wantPlay) return;
		this.logPlayback('warn', 'playback.media-error', { mediaErrorCode: mediaError.code });

		if (this.session.transport === 'aac-native' && this.hasStarted &&
			mediaError.code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED && this.retryCount < 2) {
			// Safari can report a rejected playlist as an unsupported source.
			// Check the existing lease once before deciding to change codecs.
			this.retryCount = 1;
			this.scheduleRetry('native-hls-source');
			return;
		}
		if (
			mediaError.code === MediaError.MEDIA_ERR_DECODE ||
			mediaError.code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED
		) {
			void this.tryNextTransport();
			return;
		}

		if (mediaError.code === MediaError.MEDIA_ERR_NETWORK) {
			this.scheduleRetry('network');
			return;
		}

		if (this.session.transport === 'mp3' && this.retryCount < 2) {
			// A 409/410 busy/expired handle (or a media error after reconnect)
			// needs a fresh handle, not the permanent transport-error state.
			this.retryCount += 1;
			this.session = null;
			this.negotiatedAt = 0;
			this.status = 'reconnecting';
			void this.negotiateAndStart(['mp3']);
			return;
		}
		this.status = 'error';
		this.errorMessage = 'Audio playback failed. Press play to retry.';
	}

	private handleHlsError(data: {
		fatal: boolean;
		type: string;
		details?: string;
		response?: { code?: number };
	}): void {
		if (data.fatal || (data.response?.code ?? 0) >= 400) {
			this.logPlayback('warn', 'hls.error', {
				fatal: data.fatal, type: data.type, detail: data.details, httpStatus: data.response?.code
			});
		}
		if (!data.fatal) return;
		if (data.response?.code === 429) {
			this.scheduleRetry('hls-rate-limit', 5_000);
			return;
		}
		if (data.type === 'networkError') {
			if (data.response?.code === 410) {
				this.reset();
				this.errorMessage = 'The station epoch changed. Press play to rejoin.';
				this.status = 'error';
				return;
			}
			this.scheduleRetry('hls-network');
			return;
		}
		if (data.type === 'mediaError' || data.type === 'muxError') {
			if (this.hls && this.hlsRecoveryCount < 1) {
				this.hlsRecoveryCount += 1;
				this.status = 'loading';
				this.negotiatedAt = Date.now();
				try {
					this.hls.recoverMediaError();
					return;
				} catch {
					// Fall through to transport fallback.
				}
			}
			void this.tryNextTransport();
			return;
		}
		this.scheduleRetry('hls');
	}

	/* ---- live position and drift ---------------------------------------- */

	private targetDelayMs(): number {
		const state = this.deps.getState();
		return this.session?.targetDelayMs ?? state?.clock.targetDelayMs ?? DEFAULT_TARGET_DELAY_MS;
	}

	private slotDuration(slot: ProgramSlot): number {
		return slot.track.durationMs > 0
			? slot.track.durationMs
			: Math.max(0, Math.round(((slot.endSample - slot.startSample) / 44_100) * 1_000));
	}

	private anchorSlot(slot: ProgramSlot | null): void {
		if (!slot || !this.audio) {
			this.anchorSlotId = null;
			this.anchorMediaTime = 0;
			this.anchorSlotPositionMs = 0;
			return;
		}
		const duration = this.slotDuration(slot);
		const clockPosition = this.deps.getServerNow() - slot.startAtMs - this.targetDelayMs();
		this.anchorSlotId = slot.id;
		this.anchorMediaTime = Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : 0;
		this.anchorSlotPositionMs = clamp(clockPosition, 0, duration);
		this.needsReanchor = false;
	}

	private currentSlotPosition(slot: ProgramSlot | null): number {
		if (!slot || !this.audio) return 0;
		if (this.anchorSlotId !== slot.id) {
			if (!this.playing) return 0;
			this.anchorSlot(slot);
		}
		const media = Number.isFinite(this.audio.currentTime) ? this.audio.currentTime : this.anchorMediaTime;
		const delta = (media - this.anchorMediaTime) * 1_000;
		return clamp(this.anchorSlotPositionMs + delta, 0, this.slotDuration(slot));
	}

	private updatePosition = (): void => {
		const audio = this.audio;
		if (audio) {
			const nowMs = Date.now();
			if (audio.seeking) {
				if (!this.seekingSinceMs) this.seekingSinceMs = nowMs;
			} else {
				this.seekingSinceMs = 0;
			}
			const mediaMs = audio.currentTime * 1000;
			const stationTargetMs = this.deps.getServerNow() - this.targetDelayMs();
			if (this.mediaEpochMs === undefined && this.playing && Number.isFinite(mediaMs)) {
				this.mediaEpochMs = stationTargetMs - mediaMs;
			}
			const seekingStuck = this.playing && this.seekingSinceMs !== 0 &&
				nowMs - this.seekingSinceMs > SEEKING_STUCK_MS;
			if (this.mediaEpochMs !== undefined && Number.isFinite(mediaMs) &&
				(!audio.seeking || seekingStuck)) {
				let candidate = this.mediaEpochMs + mediaMs;
				const datedPlayhead = this.audibleDateMs;
				if (datedPlayhead !== undefined && Number.isFinite(datedPlayhead)) {
					this.mediaEpochMs = datedPlayhead - mediaMs;
					candidate = datedPlayhead;
				}
				// The audio itself is never seeked or rate-adjusted here; this
				// only re-anchors the displayed metadata to the station clock
				// when the media-derived anchor has clearly stopped describing
				// the playing audio (which would otherwise clamp the track
				// timer at 0:00 or at the full duration indefinitely).
				const anchorBroken = seekingStuck || !Number.isFinite(candidate) ||
					Math.abs(candidate - stationTargetMs) > MAX_PLAYHEAD_SKEW_MS;
				if (this.playing && anchorBroken) {
					this.mediaEpochMs = stationTargetMs - mediaMs;
					candidate = stationTargetMs;
				}
				if (Number.isFinite(candidate)) this.playheadTimeMs = candidate;
			}
		}
		const state = this.deps.getState();
		const slot = state?.current ?? null;
		if (!slot || !this.session) {
			this.positionMs = 0;
			return;
		}

		if (this.anchorSlotId !== slot.id && this.playing) this.anchorSlot(slot);
		const position = this.currentSlotPosition(slot);
		this.positionMs = position;
		if (this.feedbackSlotId === slot.id) this.feedbackObservedMs = position;

	};

	private startTick(): void {
		this.stopTick();
		this.tickTimer = setInterval(() => this.tick(), 1_000);
	}

	private stopTick(): void {
		if (this.tickTimer) clearInterval(this.tickTimer);
		this.tickTimer = null;
	}

	private tick(): void {
		const state = this.deps.getState();
		const slot = state?.current ?? null;
		if (!this.session) return;

		if (!slot) {
			if (this.feedbackSlotId) {
				this.flushFeedback(false);
				this.resetFeedback();
			}
		}

		if (this.feedbackSlotId && this.feedbackSlotId !== slot?.id) {
			this.flushFeedback(false);
			this.resetFeedback();
			this.needsReanchor = true;
		}
		if (slot && this.anchorSlotId !== slot.id && this.playing) {
			this.anchorSlot(slot);
		}
		this.updatePosition();
		this.reportDrift();
		if (this.playing) this.ensureFeedbackSlot();

		if (this.wantPlay && this.status === 'loading' && Date.now() - this.negotiatedAt > STALL_RECOVERY_MS) {
			this.scheduleRetry('startup-timeout');
		}
		if (this.status === 'buffering' && this.stallSince && Date.now() - this.stallSince > STALL_RECOVERY_MS) {
			const now = Date.now();
			this.reportPlayback(this.session.transport, 'buffering', now - this.stallSince);
			this.stallSince = 0;
			if (this.recoverNativeInterruption('buffering')) return;
			this.scheduleRetry('buffering');
		}
	}

	private reportDrift(): void {
		if (!this.session || this.status !== 'playing' || this.audio?.seeking) return;
		const now = Date.now();
		if (now - this.lastDriftReportMs < 60_000) return;
		const { seconds, dated } = this.syncOffset(this.audibleDateMs);
		if (!dated) return;
		this.lastDriftReportMs = now;
		this.reportPlayback(this.session.transport, 'drift', seconds * 1000);
	}

	private syncOffset(audibleDate?: number): { seconds: number; dated: boolean } {
		const date = this.transport === 'mp3'
			? this.mp3ClockReady ? this.playheadTimeMs : undefined
			: audibleDate;
		const targetTime = this.deps.getServerNow() - this.targetDelayMs();
		const datedSeconds = date === undefined ? undefined : (targetTime - date) / 1000;
		const audio = this.audio;
		if (this.transport === 'aac-native' && audio?.seekable.length) {
			const end = audio.seekable.end(audio.seekable.length - 1);
			const relativeSeconds = end - LIVE_EDGE_MARGIN_SECONDS - audio.currentTime;
			// Safari's media date can jump when it slides the playlist.
			if (Number.isFinite(relativeSeconds) &&
				(datedSeconds === undefined || Math.abs(datedSeconds - relativeSeconds) > 3)) {
				return { seconds: relativeSeconds, dated: false };
			}
		}
		return { seconds: datedSeconds ?? 0, dated: datedSeconds !== undefined };
	}

	private alignBufferedJoin(): void {
		const audio = this.audio;
		// Progressive MP3 already joins at a sample chosen by the server.
		if (!audio || !this.session || this.transport === 'mp3' || audio.seeking) return;
		const { seconds } = this.syncOffset(this.audibleDateMs);
		if (Math.abs(seconds) < JOIN_ALIGNMENT_THRESHOLD_SECONDS) return;
		const target = audio.currentTime + seconds;
		for (let i = 0; i < audio.buffered.length; i++) {
			if (target < audio.buffered.start(i) || target + 1.25 > audio.buffered.end(i)) continue;
			try {
				audio.currentTime = target;
			} catch {
				return;
			}
			this.logPlayback('info', 'playback.join-aligned', { offsetMs: Math.round(seconds * 1000) });
			return;
		}
	}

	private reportPlayback(transport: Transport, event: 'startup' | 'buffering' | 'fallback' | 'drift', ms: number): void {
		void this.deps.api.reportPlayback(transport, event, ms).catch(() => {});
	}

	private logPlayback(
		level: 'info' | 'warn',
		event: string,
		details: Record<string, string | number | boolean | null | undefined> = {}
	): void {
		if (!PLAYBACK_DEBUG) return;
		const audio = this.audio;
		// One copyable line. Never include request URLs, headers, raw errors or playback handles.
		console[level](`[Radio] ${JSON.stringify({
			time: new Date().toISOString(),
			event,
			transport: this.transport,
			playerState: this.status,
			readyState: audio?.readyState,
			networkState: audio?.networkState,
			mediaTimeMs: audio ? Math.round(audio.currentTime * 1000) : undefined,
			...details
		})}`);
	}

	private logApiFailure(event: string, error: unknown): void {
		if (error instanceof RadioApiError) {
			this.logPlayback('warn', event, {
				httpStatus: error.status,
				code: /^[a-z0-9_]{1,48}$/.test(error.code) ? error.code : 'unknown',
				retryAfterMs: error.retryAfterMs
			});
		} else {
			this.logPlayback('warn', event, { code: 'request_failed' });
		}
	}

	/* ---- feedback -------------------------------------------------------- */

	private ensureFeedbackSlot(): void {
		const state = this.deps.getState();
		const slot = state?.current;
		const handle = this.session?.handle;
		if (!slot || !handle) {
			this.feedbackHandle = null;
			return;
		}

		if (this.feedbackSlotId === slot.id) {
			this.feedbackHandle = handle;
			return;
		}

		if (this.feedbackSlotId) this.flushFeedback(false);
		const position = this.currentSlotPosition(slot);
		this.feedbackSlotId = slot.id;
		this.feedbackDurationMs = this.slotDuration(slot);
		this.feedbackHandle = handle;
		this.feedbackSeq = 0;
		this.feedbackLastSentMs = -1;
		this.feedbackObservedMs = position;
		this.feedbackJoinedEarly = position <= this.feedbackDurationMs * 0.2;
		this.feedbackStopped = false;
	}

	private startHeartbeat(): void {
		this.stopHeartbeat();
		if (!this.playing || !this.session?.handle) return;
		this.ensureFeedbackSlot();
		this.sendHeartbeat(false);
		this.heartbeatTimer = setInterval(() => {
			if (this.playing && this.status === 'playing') this.sendHeartbeat(false);
		}, HEARTBEAT_INTERVAL_MS);
	}

	private stopHeartbeat(): void {
		if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
		this.heartbeatTimer = null;
	}

	private sendHeartbeat(
		final: boolean,
		keepalive = false,
		slotIdOverride: string | null = null
	): void {
		const state = this.deps.getState();
		const slotId = slotIdOverride ?? state?.current?.id ?? null;
		const handle = this.feedbackHandle;
		if (!slotId || !handle || this.feedbackStopped) return;
		if (this.feedbackSlotId !== slotId) return;
		if (this.feedbackInFlight && !final) return;

		const position = clamp(
			Math.max(this.feedbackLastSentMs, Math.floor(this.feedbackObservedMs), 0),
			0,
			this.feedbackDurationMs
		);
		const completed =
			this.feedbackJoinedEarly && position >= this.feedbackDurationMs * 0.8;
		const sequence = this.feedbackSeq;
		this.feedbackSeq += 1;
		this.feedbackLastSentMs = position;

		this.feedbackInFlight = true;
		void this.deps.api
			.sendFeedback(
				slotId,
				{
					handle,
					sequence,
					positionMs: position,
					completed,
					skip: false
				},
				{ keepalive }
			)
			.then((result) => {
				if (!result?.alreadyTracked || this.feedbackSlotId !== slotId || this.feedbackHandle !== handle) return;
				this.feedbackStopped = true;
				this.logPlayback('info', 'feedback.already-tracked');
			})
			.catch((error: unknown) => this.handleFeedbackError(error, slotId))
			.finally(() => {
				this.feedbackInFlight = false;
			});
	}

	private flushFeedback(keepalive: boolean): void {
		if (!this.feedbackSlotId || !this.feedbackHandle) return;
		this.sendHeartbeat(true, keepalive, this.feedbackSlotId);
	}

	private resetFeedback(): void {
		this.feedbackSlotId = null;
		this.feedbackDurationMs = 0;
		this.feedbackHandle = null;
		this.feedbackSeq = 0;
		this.feedbackLastSentMs = -1;
		this.feedbackObservedMs = 0;
		this.feedbackJoinedEarly = false;
		this.feedbackStopped = false;
		this.feedbackInFlight = false;
	}

	private handleFeedbackError(error: unknown, slotId: string): void {
		if (error instanceof RadioApiError) {
			if (error.status === 401 || (error.status === 403 && error.code === 'forbidden')) {
				this.deps.onAuthFailure(error);
				return;
			}
			if (error.status === 409) {
				this.logApiFailure('feedback.conflict', error);
				// Do not spam a slot after a handle or sequence conflict.
				if (this.feedbackSlotId === slotId) this.feedbackStopped = true;
			}
		}
	}

	private flushOnUnload(): void {
		this.setPresence(false);
		if (this.pagehideFlushed) return;
		this.pagehideFlushed = true;
		this.updatePosition();
		this.sendHeartbeat(true, true);
		this.stopHeartbeat();
	}

	/* ---- teardown -------------------------------------------------------- */

	private teardownHls(): void {
		this.hlsLoading = false;
		if (!this.hls) return;
		try {
			this.hls.destroy();
		} catch {
			// If the instance is already destroyed, there is nothing to recover.
		}
		this.hls = null;
	}

	private detachAudio(): void {
		if (this.audioAbort) this.audioAbort.abort();
		this.audioAbort = null;
		if (typeof window !== 'undefined') {
			window.removeEventListener('online', this.onOnline);
			window.removeEventListener('pagehide', this.onPageHide);
			window.removeEventListener('pageshow', this.onPageShow);
			document.removeEventListener('visibilitychange', this.onVisibility);
		}
		this.audio = null;
	}
}
